package attachment_svc

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
)

// 手机慢速传大文件时，同账号的其他上传不能等它传完（锁等待上限只有 30 秒）。
func TestUpload_SlowBodyDoesNotBlockOtherUploadsOfTheAccount(t *testing.T) {
	svc, repo, _, _ := setupAttachmentSvc(t, 1<<20)
	ctx := context.Background()
	slow, fast := []byte("slow body"), []byte("fast body")
	pr, pw := io.Pipe()
	slowDone := make(chan error, 1)
	go func() {
		_, err := svc.Upload(ctx, 7, sha256Hex(slow), int64(len(slow)), pr)
		slowDone <- err
	}()
	_, err := pw.Write(slow[:1]) // 返回时慢的那次已经在读正文
	require.NoError(t, err)

	fastDone := make(chan error, 1)
	go func() {
		_, err := svc.Upload(ctx, 7, sha256Hex(fast), int64(len(fast)), bytes.NewReader(fast))
		fastDone <- err
	}()
	select {
	case err := <-fastDone:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Error("慢上传挡住了同账号的另一次上传")
	}

	_, _ = pw.Write(slow[1:])
	_ = pw.Close()
	require.NoError(t, <-slowDone)
	assert.Equal(t, 2, repo.count())
}

// 进程在上传中途被杀，临时文件没有数据库行、不计配额，只能靠每日清理收走；正在写的不能碰。
func TestReclaim_RemovesAbandonedTempFiles(t *testing.T) {
	prev := sync_repo.SyncObject()
	syncMock := mock_sync_repo.NewMockSyncObjectRepo(gomock.NewController(t))
	syncMock.EXPECT().ListAllByKindAfter(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	sync_repo.RegisterSyncObject(syncMock)
	t.Cleanup(func() { sync_repo.RegisterSyncObject(prev) })
	svc, _, _, dir := setupAttachmentSvc(t, 1<<20)
	tmpDir := filepath.Join(dir, ".tmp")
	require.NoError(t, os.MkdirAll(tmpDir, 0o750))
	old, fresh := filepath.Join(tmpDir, "upload-old"), filepath.Join(tmpDir, "upload-fresh")
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	for path, at := range map[string]time.Time{old: now.Add(-25 * time.Hour), fresh: now.Add(-time.Hour)} {
		require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
		require.NoError(t, os.Chtimes(path, at, at))
	}

	_, err := svc.ReclaimUnreferenced(context.Background())

	require.NoError(t, err)
	assert.NoFileExists(t, old)
	assert.FileExists(t, fresh)
}

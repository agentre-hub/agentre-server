package attachment_svc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/attachment_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo/mock_attachment_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
)

func TestReclaimUnreferenced_RefreshesLiveAndDeletesStaleSafely(t *testing.T) {
	ctrl := gomock.NewController(t)
	syncMock := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	attMock := mock_attachment_repo.NewMockAttachmentRepo(ctrl)

	prevSync := sync_repo.SyncObject()
	prevAtt := attachment_repo.Attachment()
	sync_repo.RegisterSyncObject(syncMock)
	attachment_repo.RegisterAttachment(attMock)
	t.Cleanup(func() {
		sync_repo.RegisterSyncObject(prevSync)
		attachment_repo.RegisterAttachment(prevAtt)
	})

	now := time.Date(2026, 12, 14, 4, 30, 0, 0, time.UTC)
	nowMs := now.UnixMilli()
	cutoffMs := now.Add(-RetentionWindow).UnixMilli()

	dir := t.TempDir()
	hAct := strings.Repeat("a", 64)
	hComment := strings.Repeat("b", 64)
	hDeletedObj := strings.Repeat("c", 64)
	hStale := strings.Repeat("d", 64)
	hMissingFile := strings.Repeat("e", 64)
	hRaced := strings.Repeat("f", 64)

	// 在磁盘上放好 hStale 和 hRaced 的文件；hMissingFile 刻意不放文件以验证容忍缺失。
	for _, h := range []string{hStale, hRaced} {
		p := filepath.Join(dir, "7", h[:2], h)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte("data"), 0o600))
	}

	// Phase 1: 扫 review_activity（包含 1 条存活、1 条已删除墓碑）和 review_comment（1 条草稿存活）
	syncMock.EXPECT().ListAllByKindAfter(gomock.Any(), syncwire.KindReviewActivity, int64(0), reclaimBatchSize).
		Return([]*sync_entity.SyncObject{
			{ID: 1, UserID: 7, Kind: syncwire.KindReviewActivity, DeletedAt: 0, Payload: `{"attachments":[{"sha256":"` + hAct + `"}]}`},
			{ID: 2, UserID: 7, Kind: syncwire.KindReviewActivity, DeletedAt: nowMs - 1000, Payload: `{"attachments":[{"sha256":"` + hDeletedObj + `"}]}`},
		}, nil)
	attMock.EXPECT().TouchReferencedBatch(gomock.Any(), int64(7), []string{hAct}, nowMs).Return(nil)

	syncMock.EXPECT().ListAllByKindAfter(gomock.Any(), syncwire.KindReviewComment, int64(0), reclaimBatchSize).
		Return([]*sync_entity.SyncObject{
			{ID: 10, UserID: 7, Kind: syncwire.KindReviewComment, DeletedAt: 0, Payload: `{"draft":true,"attachments":[{"sha256":"` + hComment + `"}]}`},
		}, nil)
	attMock.EXPECT().TouchReferencedBatch(gomock.Any(), int64(7), []string{hComment}, nowMs).Return(nil)

	// Phase 2: 查到 3 条超期候选：
	// - id=101 (hStale): 正常删除行与文件
	// - id=102 (hMissingFile): 正常删除行，磁盘文件不存在不报错
	// - id=103 (hRaced): 执行期间被重新引用/重传，DeleteIfStale 返回 0，文件必须保留！
	attMock.EXPECT().ListStaleAfter(gomock.Any(), cutoffMs, int64(0), reclaimBatchSize).
		Return([]*attachment_entity.ReviewAttachment{
			{ID: 101, AccountID: 7, SHA256: hStale, Size: 4, Createtime: cutoffMs - 1000},
			{ID: 102, AccountID: 7, SHA256: hMissingFile, Size: 4, Createtime: cutoffMs - 1000},
			{ID: 103, AccountID: 7, SHA256: hRaced, Size: 4, Createtime: cutoffMs - 1000},
		}, nil)

	attMock.EXPECT().DeleteIfStale(gomock.Any(), int64(101), cutoffMs).Return(int64(1), nil)
	attMock.EXPECT().DeleteIfStale(gomock.Any(), int64(102), cutoffMs).Return(int64(1), nil)
	attMock.EXPECT().DeleteIfStale(gomock.Any(), int64(103), cutoffMs).Return(int64(0), nil)

	svc := New(Config{
		DataDir: dir,
		Now:     func() int64 { return nowMs },
	})

	stats, err := svc.ReclaimUnreferenced(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, stats.RefreshedHashes)
	assert.Equal(t, 2, stats.DeletedRows)
	assert.Equal(t, 1, stats.RemovedFiles)
	assert.Equal(t, 1, stats.MissingFiles)

	_, err = os.Stat(filepath.Join(dir, "7", hStale[:2], hStale))
	assert.True(t, os.IsNotExist(err), "超期文件应已删除")

	_, err = os.Stat(filepath.Join(dir, "7", hRaced[:2], hRaced))
	assert.NoError(t, err, "并发重传/引用的文件不能被删除")
}

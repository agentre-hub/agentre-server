package plugin_ui_svc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/plugin_ui_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_ui_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_ui_repo/mock_plugin_ui_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

func TestReclaimUnreferenced_RefreshesInstalledAndDeletesAfter24h(t *testing.T) {
	testutils.Redis(t)
	ctrl := gomock.NewController(t)
	fileMock := mock_plugin_ui_repo.NewMockFileRepo(ctrl)
	syncMock := mock_sync_repo.NewMockSyncObjectRepo(ctrl)

	prevFile := plugin_ui_repo.File()
	prevSync := sync_repo.SyncObject()
	plugin_ui_repo.RegisterFile(fileMock)
	sync_repo.RegisterSyncObject(syncMock)
	t.Cleanup(func() {
		plugin_ui_repo.RegisterFile(prevFile)
		sync_repo.RegisterSyncObject(prevSync)
	})

	dataDir := t.TempDir()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	nowMs := now.UnixMilli()
	cutoffMs := nowMs - FileRetentionWindow.Milliseconds()

	svc := newService(Config{
		DataDir: dataDir,
		Now:     func() int64 { return nowMs },
	})

	hEnabled := strings.Repeat("1", 64)
	hDisabled := strings.Repeat("2", 64)
	hDeleted := strings.Repeat("3", 64)
	hStale := strings.Repeat("4", 64)
	hConcurrent := strings.Repeat("5", 64)
	hShadowed := strings.Repeat("6", 64)

	// 在磁盘上放好待删与并发保活两份文件，以及一新一旧两个临时文件。
	stalePath := svc.filePath(7, hStale)
	concurrentPath := svc.filePath(7, hConcurrent)
	for _, p := range []string{stalePath, concurrentPath} {
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte("payload"), 0o600))
	}
	require.NoError(t, os.MkdirAll(svc.tempDir(), 0o750))
	oldTmp := filepath.Join(svc.tempDir(), "ui-old")
	freshTmp := filepath.Join(svc.tempDir(), "ui-fresh")
	require.NoError(t, os.WriteFile(oldTmp, []byte("x"), 0o600))
	require.NoError(t, os.WriteFile(freshTmp, []byte("y"), 0o600))
	oldTime := now.Add(-25 * time.Hour)
	freshTime := now.Add(-1 * time.Hour)
	require.NoError(t, os.Chtimes(oldTmp, oldTime, oldTime))
	// 预装解包到一半时退出，留下的是一个目录。
	oldUnpack := filepath.Join(svc.tempDir(), "bundled-old")
	require.NoError(t, os.MkdirAll(filepath.Join(oldUnpack, "ui"), 0o750))
	require.NoError(t, os.Chtimes(oldUnpack, oldTime, oldTime))
	require.NoError(t, os.Chtimes(freshTmp, freshTime, freshTime))

	pluginPayload := func(enabled bool, sha string, claimedAt int64) string {
		b, err := json.Marshal(syncwire.PluginPayload{
			Key: "p", Enabled: enabled, ClaimedAt: claimedAt,
			Manifest: syncwire.PluginManifest{
				UI: &syncwire.PluginManifestUI{
					API:    1,
					Entry:  syncwire.PluginUIFile{Path: "ui/index.html", SHA256: sha, Size: 7},
					Claims: []syncwire.PluginUIClaim{tagDemo},
				},
			},
		})
		require.NoError(t, err)
		return string(b)
	}

	syncMock.EXPECT().ListAllByKindAfter(gomock.Any(), sync_entity.KindPlugin, int64(0), reclaimBatchSize).Return([]*sync_entity.SyncObject{
		{ID: 1, UserID: 7, Kind: sync_entity.KindPlugin, Payload: pluginPayload(true, hEnabled, 2)},
		{ID: 2, UserID: 7, Kind: sync_entity.KindPlugin, Payload: pluginPayload(false, hDisabled, 3)}, // 已停用但仍安装：不得回收
		{ID: 3, UserID: 7, Kind: sync_entity.KindPlugin, DeletedAt: nowMs - 1000, Payload: pluginPayload(true, hDeleted, 4)},
		{ID: 4, UserID: 7, Kind: sync_entity.KindPlugin, Payload: pluginPayload(true, hShadowed, 1)}, // 内容都由别的插件显示：不得回收
	}, nil)

	fileMock.EXPECT().TouchReferencedBatch(gomock.Any(), int64(7), []string{hEnabled, hDisabled, hShadowed}, nowMs).Return(nil)

	fileMock.EXPECT().ListStaleAfter(gomock.Any(), cutoffMs, int64(0), reclaimBatchSize).Return([]*plugin_ui_entity.PluginUIFile{
		{ID: 10, UserID: 7, SHA256: hStale, Size: 7, LastReferencedAt: cutoffMs - 1, Createtime: cutoffMs - 1000},
		{ID: 11, UserID: 7, SHA256: hConcurrent, Size: 7, LastReferencedAt: cutoffMs - 1, Createtime: cutoffMs - 1000},
	}, nil)

	fileMock.EXPECT().DeleteIfStale(gomock.Any(), int64(10), cutoffMs).Return(int64(1), nil)
	// 并发安装刚刚刷新了 last_referenced_at，条件删除命中 0 行，磁盘文件必须保留。
	fileMock.EXPECT().DeleteIfStale(gomock.Any(), int64(11), cutoffMs).Return(int64(0), nil)

	stats, err := svc.ReclaimUnreferenced(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, stats.RefreshedAccounts)
	assert.Equal(t, 3, stats.RefreshedHashes)
	assert.Equal(t, 1, stats.DeletedRows)
	assert.Equal(t, 1, stats.RemovedFiles)
	assert.Equal(t, 0, stats.MissingFiles)

	assert.NoFileExists(t, stalePath)
	assert.FileExists(t, concurrentPath, "并发安装刚引用同一哈希时不得删除磁盘文件")
	assert.NoFileExists(t, oldTmp)
	assert.NoDirExists(t, oldUnpack)
	assert.FileExists(t, freshTmp)
}

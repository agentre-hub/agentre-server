package plugin_ui_svc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/plugin_ui_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_ui_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_ui_repo/mock_plugin_ui_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

type installFixture struct {
	*fixture
	files       *mock_plugin_ui_repo.MockFileRepo
	states      *mock_sync_repo.MockSyncStateRepo
	sqlMock     sqlmock.Sqlmock
	dataDir     string
	nowMs       int64
	broadcasted []int64
}

func newInstallFixture(t *testing.T, h *hub) *installFixture {
	t.Helper()
	f := newFixture(t, h)
	ctrl := gomock.NewController(t)
	files := mock_plugin_ui_repo.NewMockFileRepo(ctrl)
	prevFiles := plugin_ui_repo.File()
	plugin_ui_repo.RegisterFile(files)
	t.Cleanup(func() { plugin_ui_repo.RegisterFile(prevFiles) })

	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	prevStates := sync_repo.SyncState()
	sync_repo.RegisterSyncState(states)
	t.Cleanup(func() { sync_repo.RegisterSyncState(prevStates) })

	_, gormDB, sqlMock := testutils.Database(t)
	db.SetDefault(gormDB)

	dataDir := t.TempDir()
	nowMs := int64(1700000000000)
	inf := &installFixture{
		fixture: f,
		files:   files,
		states:  states,
		sqlMock: sqlMock,
		dataDir: dataDir,
		nowMs:   nowMs,
	}
	f.svc = newReplicaWithConfig(h, Config{
		DataDir: dataDir,
		Now:     func() int64 { return inf.nowMs },
	})

	orgwrite.SetBroadcaster(func(_ context.Context, userID, version int64) {
		if userID == testUserID {
			inf.broadcasted = append(inf.broadcasted, version)
		}
	})
	t.Cleanup(func() { orgwrite.SetBroadcaster(nil) })
	return inf
}

func newReplicaWithConfig(h *hub, cfg Config) *pluginUISvc {
	base := newReplica(h)
	cfg.LookupIP = base.cfg.LookupIP
	cfg.Dial = base.cfg.Dial
	cfg.RootCAs = base.cfg.RootCAs
	cfg.SSLCAInfo = base.cfg.SSLCAInfo
	return newService(cfg)
}

func (f *installFixture) expectWriteTx(version int64) {
	f.sqlMock.ExpectBegin()
	f.states.EXPECT().LockAccountSeq(gomock.Any(), testUserID).Return(nil)
	f.states.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(version, nil)
	f.sqlMock.ExpectCommit()
}

func TestInstall_NewUIPluginFromGitStoresFilesBeforeSyncObjectAndBroadcasts(t *testing.T) {
	h := newHub(t)
	f := newInstallFixture(t, h)
	logs := testutils.Logs(t)
	r := h.repo("demo")
	r.commit(pluginFiles("demo-chart", "1.2.0", map[string]any{
		"actions": []string{"expand", "message"},
		"domains": []string{"tiles.example.org"},
	}))

	prev, err := f.preview(syncwire.PluginPreviewRequest{Source: gitSource(r)})
	require.NoError(t, err)
	require.NotNil(t, prev.Manifest.UI)

	libSHA := prev.Manifest.UI.Assets[0].SHA256
	expectedHashes := []string{entrySHA, libSHA}

	var savedObj *sync_entity.SyncObject
	var filesExistedAtSave bool

	f.files.EXPECT().FindBatch(gomock.Any(), testUserID, expectedHashes).
		Return(map[string]*plugin_ui_entity.PluginUIFile{}, nil)
	f.files.EXPECT().SumSizeByUser(gomock.Any(), testUserID).Return(int64(0), nil)
	f.files.EXPECT().Create(gomock.Any(), gomock.Any()).Times(2).Return(nil)

	f.expectWriteTx(10)
	f.objects.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindPlugin}).Return(nil, nil).Times(2)
	f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
		savedObj = obj
		_, err1 := os.Stat(f.svc.filePath(testUserID, entrySHA))
		_, err2 := os.Stat(f.svc.filePath(testUserID, libSHA))
		filesExistedAtSave = err1 == nil && err2 == nil
		return nil
	})

	got, err := f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
		Key:    prev.Key,
		Source: prev.Source,
		Files:  prev.Manifest.UI.Files(),
	})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Empty(t, got.Conflicts)
	assert.NotEmpty(t, got.SyncID)
	assert.Equal(t, int64(10), got.Version)
	require.NotNil(t, got.Payload)
	assert.Equal(t, "demo-chart", got.Payload.Key)
	assert.Equal(t, "Demo Chart", got.Payload.Name)
	assert.Equal(t, "1.2.0", got.Payload.Version)
	assert.True(t, got.Payload.Enabled)
	assert.Equal(t, syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession}, got.Payload.Placement)
	assert.Equal(t, prev.Source, got.Payload.Source)
	assert.Equal(t, prev.Manifest, got.Payload.Manifest)

	assert.True(t, filesExistedAtSave, "界面文件必须先于插件定义落盘")
	require.NotNil(t, savedObj)
	assert.Equal(t, got.SyncID, savedObj.SyncID)
	assert.Equal(t, sync_entity.KindPlugin, savedObj.Kind)
	assert.Equal(t, []int64{10}, f.broadcasted)

	// 核对磁盘文件内容无损。
	body, err := os.ReadFile(f.svc.filePath(testUserID, entrySHA))
	require.NoError(t, err)
	assert.Equal(t, entryHTML, string(body))

	// 日志记录插件标识、版本、哈希、大小、耗时与结果，不含正文内容。
	var found bool
	for _, entry := range logs.All() {
		if entry.Message == "plugin_ui_svc: plugin installed" {
			found = true
			fields := entry.ContextMap()
			assert.Equal(t, "demo-chart", fields["pluginKey"])
			assert.Equal(t, "1.2.0", fields["version"])
			assert.Equal(t, "installed", fields["outcome"])
			assert.Contains(t, fmt.Sprint(fields["hashes"]), entrySHA)
			assert.NotContains(t, fmt.Sprint(fields), "<p>chart</p>")
		}
	}
	assert.True(t, found, "安装成功应记录结构化日志")
}

func TestInstall_NewPluginWithCallerSyncIDAndDisabled(t *testing.T) {
	h := newHub(t)
	f := newInstallFixture(t, h)
	url, sha := h.serve("/demo.tar.gz", archiveOf(t, pluginFiles("demo-chart", "1.0.0", nil)))
	prev, err := f.preview(syncwire.PluginPreviewRequest{
		Key:    "demo-chart",
		Source: syncwire.PluginSourceRef{Type: "index", Archive: url, SHA256: sha},
	})
	require.NoError(t, err)

	f.objects.EXPECT().Find(gomock.Any(), testUserID, "local-sync-1").Return(nil, nil)
	f.files.EXPECT().FindBatch(gomock.Any(), testUserID, gomock.Any()).Return(map[string]*plugin_ui_entity.PluginUIFile{}, nil)
	f.files.EXPECT().SumSizeByUser(gomock.Any(), testUserID).Return(int64(0), nil)
	f.files.EXPECT().Create(gomock.Any(), gomock.Any()).Times(2).Return(nil)

	f.expectWriteTx(11)
	f.objects.EXPECT().FindForUpdate(gomock.Any(), testUserID, "local-sync-1").Return(nil, nil)
	f.objects.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindPlugin}).Return(nil, nil).Times(2)
	f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

	got, err := f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
		SyncID:   "local-sync-1",
		Key:      prev.Key,
		Source:   prev.Source,
		Files:    prev.Manifest.UI.Files(),
		Disabled: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "local-sync-1", got.SyncID)
	require.NotNil(t, got.Payload)
	assert.False(t, got.Payload.Enabled)
	assert.Equal(t, []int64{11}, f.broadcasted)
}

func TestInstall_PluginWithoutUI(t *testing.T) {
	h := newHub(t)
	f := newInstallFixture(t, h)
	url, sha := h.serve("/plain.tar.gz", archiveOf(t, map[string]string{
		"plugin.json": `{"name":"plain","version":"0.1.0"}`,
	}))
	prev, err := f.preview(syncwire.PluginPreviewRequest{
		Key:    "plain",
		Source: syncwire.PluginSourceRef{Type: "index", Archive: url, SHA256: sha},
	})
	require.NoError(t, err)
	require.Nil(t, prev.Manifest.UI)

	f.expectWriteTx(12)
	f.objects.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindPlugin}).Return(nil, nil)
	f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

	got, err := f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
		Key:    prev.Key,
		Source: prev.Source,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(12), got.Version)
	assert.Nil(t, got.Payload.Manifest.UI)
}

func TestInstall_UpdateExistingPluginPreservesUserFields(t *testing.T) {
	h := newHub(t)
	f := newInstallFixture(t, h)
	r := h.repo("demo")
	files := pluginFiles("demo-chart", "2.0.0", map[string]any{
		"actions": []string{"expand", "message"},
	})
	var manifestDoc map[string]any
	require.NoError(t, json.Unmarshal([]byte(files["plugin.json"]), &manifestDoc))
	manifestDoc["extensions"].(map[string]any)["com.agentrehub"].(map[string]any)["config"] = map[string]any{
		"theme": map[string]any{"type": "string"},
	}
	patched, err := json.Marshal(manifestDoc)
	require.NoError(t, err)
	files["plugin.json"] = string(patched)
	r.commit(files)

	oldPayload := syncwire.PluginPayload{
		Key:          "demo-chart",
		Name:         "Demo Chart",
		Version:      "1.0.0",
		Enabled:      false,
		Source:       syncwire.PluginSourceRef{Type: "git", URL: r.url},
		Placement:    syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
		Config:       map[string]string{"theme": "compact", "dropped": "old"},
		ToolModes:    map[string]string{"render": "allow"},
		AgentSyncIDs: []string{"agent-1"},
	}
	oldRaw, err := json.Marshal(oldPayload)
	require.NoError(t, err)
	existingRow := &sync_entity.SyncObject{
		UserID:  testUserID,
		SyncID:  "plug-1",
		Kind:    sync_entity.KindPlugin,
		Version: 5,
		Payload: string(oldRaw),
	}

	f.objects.EXPECT().Find(gomock.Any(), testUserID, "plug-1").Return(existingRow, nil)
	prev, err := f.preview(syncwire.PluginPreviewRequest{SyncID: "plug-1", Source: gitSource(r)})
	require.NoError(t, err)

	f.objects.EXPECT().Find(gomock.Any(), testUserID, "plug-1").Return(existingRow, nil)
	f.files.EXPECT().FindBatch(gomock.Any(), testUserID, gomock.Any()).Return(map[string]*plugin_ui_entity.PluginUIFile{}, nil)
	f.files.EXPECT().SumSizeByUser(gomock.Any(), testUserID).Return(int64(0), nil)
	f.files.EXPECT().Create(gomock.Any(), gomock.Any()).Times(2).Return(nil)

	f.expectWriteTx(15)
	rowCopy := *existingRow
	f.objects.EXPECT().FindForUpdate(gomock.Any(), testUserID, "plug-1").Return(&rowCopy, nil)
	f.objects.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindPlugin}).Return([]*sync_entity.SyncObject{&rowCopy}, nil)
	f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

	got, err := f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
		SyncID:   "plug-1",
		Key:      prev.Key,
		Source:   prev.Source,
		Files:    prev.Manifest.UI.Files(),
		Disabled: false, // 更新时应忽略 Disabled，保持原来的启停状态。
	})
	require.NoError(t, err)
	assert.Equal(t, "plug-1", got.SyncID)
	assert.Equal(t, int64(15), got.Version)
	require.NotNil(t, got.Payload)
	assert.Equal(t, "2.0.0", got.Payload.Version)
	assert.False(t, got.Payload.Enabled, "更新不得改变原有启停状态")
	assert.Equal(t, map[string]string{"theme": "compact"}, got.Payload.Config)
	assert.Equal(t, map[string]string{"render": "allow"}, got.Payload.ToolModes)
	assert.Equal(t, []string{"agent-1"}, got.Payload.AgentSyncIDs)
	assert.Equal(t, []int64{15}, f.broadcasted)
}

func TestInstall_RejectsStalePreviewAndChangesNothing(t *testing.T) {
	t.Run("archive mutated after preview", func(t *testing.T) {
		h := newHub(t)
		f := newInstallFixture(t, h)
		url, sha := h.serve("/demo.tar.gz", archiveOf(t, pluginFiles("demo-chart", "1.0.0", nil)))
		prev, err := f.preview(syncwire.PluginPreviewRequest{
			Key:    "demo-chart",
			Source: syncwire.PluginSourceRef{Type: "index", Archive: url, SHA256: sha},
		})
		require.NoError(t, err)

		// 来源在预览与确认之间被替换。
		h.serve("/demo.tar.gz", archiveOf(t, pluginFiles("demo-chart", "1.0.1", nil)))

		_, err = f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
			Key:    prev.Key,
			Source: prev.Source,
			Files:  prev.Manifest.UI.Files(),
		})
		assert.Equal(t, code.PluginPreviewStale, bizCode(err))
		assert.Empty(t, f.broadcasted)
		assert.NoDirExists(t, f.svc.accountDir(testUserID))
	})

	t.Run("file hash differs from fetched plugin", func(t *testing.T) {
		h := newHub(t)
		f := newInstallFixture(t, h)
		r := h.repo("demo")
		r.commit(pluginFiles("demo-chart", "1.0.0", nil))
		prev, err := f.preview(syncwire.PluginPreviewRequest{Source: gitSource(r)})
		require.NoError(t, err)

		tampered := prev.Manifest.UI.Files()
		tampered[0].SHA256 = "0000000000000000000000000000000000000000000000000000000000000000"

		_, err = f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
			Key:    prev.Key,
			Source: prev.Source,
			Files:  tampered,
		})
		assert.Equal(t, code.PluginPreviewStale, bizCode(err))
		assert.Empty(t, f.broadcasted)
		assert.NoDirExists(t, f.svc.accountDir(testUserID))
	})

	t.Run("missing files list when plugin has UI", func(t *testing.T) {
		h := newHub(t)
		f := newInstallFixture(t, h)
		r := h.repo("demo")
		r.commit(pluginFiles("demo-chart", "1.0.0", nil))
		prev, err := f.preview(syncwire.PluginPreviewRequest{Source: gitSource(r)})
		require.NoError(t, err)

		_, err = f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
			Key:    prev.Key,
			Source: prev.Source,
			Files:  nil,
		})
		assert.Equal(t, code.PluginPreviewStale, bizCode(err))
	})
}

func TestInstall_RejectsUnpinnedSourceDeletedOrDuplicateKey(t *testing.T) {
	t.Run("unpinned git and unpinned index", func(t *testing.T) {
		h := newHub(t)
		f := newInstallFixture(t, h)

		_, err := f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
			Key:    "demo-chart",
			Source: syncwire.PluginSourceRef{Type: "git", URL: hubURL + "/demo.git"},
		})
		assert.Equal(t, code.InvalidParameter, bizCode(err))

		_, err = f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
			Key:    "demo-chart",
			Source: syncwire.PluginSourceRef{Type: "index", URL: hubURL + "/index.json"},
		})
		assert.Equal(t, code.InvalidParameter, bizCode(err))

		reqs, _, _ := h.stats()
		assert.Zero(t, reqs, "未钉版本的确认请求不应触网")
	})

	t.Run("tombstoned sync_id cannot resurrect", func(t *testing.T) {
		h := newHub(t)
		f := newInstallFixture(t, h)
		f.objects.EXPECT().Find(gomock.Any(), testUserID, "plug-del").Return(&sync_entity.SyncObject{
			UserID: testUserID, SyncID: "plug-del", Kind: sync_entity.KindPlugin, DeletedAt: 100, Payload: `{"key":"demo-chart"}`,
		}, nil)

		_, err := f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
			SyncID: "plug-del",
			Key:    "demo-chart",
			Source: syncwire.PluginSourceRef{Type: "git", URL: hubURL + "/demo.git", Commit: "0123456789abcdef0123456789abcdef01234567"},
		})
		assert.Equal(t, code.OrgObjectDeleted, bizCode(err))
		var httpErr *httputils.Error
		require.ErrorAs(t, err, &httpErr)
		assert.Equal(t, http.StatusConflict, httpErr.Status)
	})

	t.Run("duplicate key on new install", func(t *testing.T) {
		h := newHub(t)
		f := newInstallFixture(t, h)
		url, sha := h.serve("/plain.tar.gz", archiveOf(t, map[string]string{
			"plugin.json": `{"name":"plain","version":"0.1.0"}`,
		}))
		prev, err := f.preview(syncwire.PluginPreviewRequest{
			Key:    "plain",
			Source: syncwire.PluginSourceRef{Type: "index", Archive: url, SHA256: sha},
		})
		require.NoError(t, err)

		f.sqlMock.ExpectBegin()
		f.states.EXPECT().LockAccountSeq(gomock.Any(), testUserID).Return(nil)
		f.objects.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindPlugin}).Return([]*sync_entity.SyncObject{
			{UserID: testUserID, SyncID: "other-1", Kind: sync_entity.KindPlugin, Payload: `{"key":"plain"}`},
		}, nil)
		f.sqlMock.ExpectRollback()

		_, err = f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
			Key:    prev.Key,
			Source: prev.Source,
		})
		assert.Equal(t, code.PluginKeyExists, bizCode(err))
		var httpErr *httputils.Error
		require.ErrorAs(t, err, &httpErr)
		assert.Equal(t, http.StatusConflict, httpErr.Status)
	})
}

func TestInstall_PerAccountQuotaCountedOncePerHash(t *testing.T) {
	h := newHub(t)
	f := newInstallFixture(t, h)
	// 两个附带文件内容相同：应只按唯一哈希计一次配额。
	files := pluginFiles("demo-chart", "1.0.0", map[string]any{
		"assets": []string{"ui/a.js", "ui/b.js"},
	})
	delete(files, "ui/lib.js")
	files["ui/a.js"] = "same-asset-bytes"
	files["ui/b.js"] = "same-asset-bytes"

	url, sha := h.serve("/dedup.tar.gz", archiveOf(t, files))
	prev, err := f.preview(syncwire.PluginPreviewRequest{
		Key:    "demo-chart",
		Source: syncwire.PluginSourceRef{Type: "index", Archive: url, SHA256: sha},
	})
	require.NoError(t, err)
	assetSum := sha256.Sum256([]byte("same-asset-bytes"))
	assetSHA := hex.EncodeToString(assetSum[:])

	uniqueTotal := int64(len(entryHTML) + len("same-asset-bytes"))

	t.Run("exact limit succeeds when duplicate asset is counted once", func(t *testing.T) {
		f.svc = newReplicaWithConfig(h, Config{
			DataDir:         f.dataDir,
			MaxAccountBytes: uniqueTotal,
			Now:             func() int64 { return f.nowMs },
		})
		f.files.EXPECT().FindBatch(gomock.Any(), testUserID, []string{entrySHA, assetSHA}).
			Return(map[string]*plugin_ui_entity.PluginUIFile{}, nil)
		f.files.EXPECT().SumSizeByUser(gomock.Any(), testUserID).Return(int64(0), nil)
		f.files.EXPECT().Create(gomock.Any(), gomock.Any()).Times(2).Return(nil)
		f.expectWriteTx(20)
		f.objects.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindPlugin}).Return(nil, nil).Times(2)
		f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

		got, err := f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
			Key:    prev.Key,
			Source: prev.Source,
			Files:  prev.Manifest.UI.Files(),
		})
		require.NoError(t, err)
		assert.Equal(t, int64(20), got.Version)
	})

	t.Run("existing hash does not double-count against quota", func(t *testing.T) {
		f.svc = newReplicaWithConfig(h, Config{
			DataDir:         f.dataDir,
			MaxAccountBytes: uniqueTotal,
			Now:             func() int64 { return f.nowMs },
		})
		f.files.EXPECT().FindBatch(gomock.Any(), testUserID, []string{entrySHA, assetSHA}).
			Return(map[string]*plugin_ui_entity.PluginUIFile{
				entrySHA: {UserID: testUserID, SHA256: entrySHA, Size: int64(len(entryHTML))},
				assetSHA: {UserID: testUserID, SHA256: assetSHA, Size: int64(len("same-asset-bytes"))},
			}, nil)
		f.files.EXPECT().TouchReferenced(gomock.Any(), testUserID, entrySHA, f.nowMs).Return(nil)
		f.files.EXPECT().TouchReferenced(gomock.Any(), testUserID, assetSHA, f.nowMs).Return(nil)
		f.expectWriteTx(21)
		f.objects.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindPlugin}).Return(nil, nil).Times(2)
		f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

		got, err := f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
			Key:    prev.Key,
			Source: prev.Source,
			Files:  prev.Manifest.UI.Files(),
		})
		require.NoError(t, err)
		assert.Equal(t, int64(21), got.Version)
	})

	t.Run("exceeding quota fails with PluginStorageFull and writes nothing", func(t *testing.T) {
		freshDir := t.TempDir()
		f.svc = newReplicaWithConfig(h, Config{
			DataDir:         freshDir,
			MaxAccountBytes: uniqueTotal - 1,
			Now:             func() int64 { return f.nowMs },
		})
		f.files.EXPECT().FindBatch(gomock.Any(), testUserID, []string{entrySHA, assetSHA}).
			Return(map[string]*plugin_ui_entity.PluginUIFile{}, nil)
		f.files.EXPECT().SumSizeByUser(gomock.Any(), testUserID).Return(int64(0), nil)
		f.objects.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindPlugin}).Return(nil, nil)

		_, err := f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
			Key:    prev.Key,
			Source: prev.Source,
			Files:  prev.Manifest.UI.Files(),
		})
		assert.Equal(t, code.PluginStorageFull, bizCode(err))
		assert.NoDirExists(t, filepath.Join(freshDir, "7"))
	})
}

func TestInstall_FileStoreFailureLeavesNoHalfInstalledPlugin(t *testing.T) {
	h := newHub(t)
	f := newInstallFixture(t, h)
	url, sha := h.serve("/demo.tar.gz", archiveOf(t, pluginFiles("demo-chart", "1.0.0", nil)))
	prev, err := f.preview(syncwire.PluginPreviewRequest{
		Key:    "demo-chart",
		Source: syncwire.PluginSourceRef{Type: "index", Archive: url, SHA256: sha},
	})
	require.NoError(t, err)

	boom := errors.New("db write failed")
	f.files.EXPECT().FindBatch(gomock.Any(), testUserID, gomock.Any()).Return(map[string]*plugin_ui_entity.PluginUIFile{}, nil)
	f.files.EXPECT().SumSizeByUser(gomock.Any(), testUserID).Return(int64(0), nil)
	f.files.EXPECT().Create(gomock.Any(), gomock.Any()).Return(boom)
	f.objects.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindPlugin}).Return(nil, nil)

	_, err = f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
		Key:    prev.Key,
		Source: prev.Source,
		Files:  prev.Manifest.UI.Files(),
	})
	require.ErrorIs(t, err, boom)
	assert.Empty(t, f.broadcasted)
}

func TestInstall_TwoReplicasShareStoredFiles(t *testing.T) {
	h := newHub(t)
	f := newInstallFixture(t, h)
	replicaB := newReplicaWithConfig(h, Config{DataDir: f.dataDir})

	url, sha := h.serve("/demo.tar.gz", archiveOf(t, pluginFiles("demo-chart", "1.0.0", nil)))
	prev, err := f.preview(syncwire.PluginPreviewRequest{
		Key:    "demo-chart",
		Source: syncwire.PluginSourceRef{Type: "index", Archive: url, SHA256: sha},
	})
	require.NoError(t, err)

	f.files.EXPECT().FindBatch(gomock.Any(), testUserID, gomock.Any()).Return(map[string]*plugin_ui_entity.PluginUIFile{}, nil)
	f.files.EXPECT().SumSizeByUser(gomock.Any(), testUserID).Return(int64(0), nil)
	f.files.EXPECT().Create(gomock.Any(), gomock.Any()).Times(2).Return(nil)
	f.expectWriteTx(30)
	f.objects.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindPlugin}).Return(nil, nil).Times(2)
	f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

	_, err = f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
		Key:    prev.Key,
		Source: prev.Source,
		Files:  prev.Manifest.UI.Files(),
	})
	require.NoError(t, err)

	// 副本 B 从共享目录按哈希读回副本 A 写入的文件。
	f.files.EXPECT().Find(gomock.Any(), testUserID, entrySHA).Return(&plugin_ui_entity.PluginUIFile{
		UserID: testUserID, SHA256: entrySHA, Size: int64(len(entryHTML)), Createtime: f.nowMs,
	}, nil)
	opened, err := replicaB.OpenFile(context.Background(), testUserID, entrySHA)
	require.NoError(t, err)
	defer func() { _ = opened.File.Close() }()
	assert.Equal(t, entrySHA, opened.SHA256)
	assert.Equal(t, int64(len(entryHTML)), opened.Size)
}

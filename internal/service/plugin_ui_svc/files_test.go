package plugin_ui_svc

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
)

func TestOpenFile_OwnershipValidationAndIntegrity(t *testing.T) {
	ctrl := gomock.NewController(t)
	files := mock_plugin_ui_repo.NewMockFileRepo(ctrl)
	prev := plugin_ui_repo.File()
	plugin_ui_repo.RegisterFile(files)
	t.Cleanup(func() { plugin_ui_repo.RegisterFile(prev) })

	dataDir := t.TempDir()
	svc := newService(Config{DataDir: dataDir})
	diskPath := svc.filePath(testUserID, entrySHA)
	require.NoError(t, os.MkdirAll(filepath.Dir(diskPath), 0o750))
	require.NoError(t, os.WriteFile(diskPath, []byte(entryHTML), 0o600))

	t.Run("owner reads verified file", func(t *testing.T) {
		files.EXPECT().Find(gomock.Any(), testUserID, entrySHA).Return(&plugin_ui_entity.PluginUIFile{
			UserID: testUserID, SHA256: entrySHA, Size: int64(len(entryHTML)), Createtime: 1700000000000,
		}, nil)
		opened, err := svc.OpenFile(context.Background(), testUserID, entrySHA)
		require.NoError(t, err)
		defer func() { _ = opened.File.Close() }()
		body, err := io.ReadAll(opened.File)
		require.NoError(t, err)
		assert.Equal(t, entryHTML, string(body))
		assert.Equal(t, int64(len(entryHTML)), opened.Size)
	})

	t.Run("other account gets not found", func(t *testing.T) {
		files.EXPECT().Find(gomock.Any(), int64(99), entrySHA).Return(nil, nil)
		_, err := svc.OpenFile(context.Background(), 99, entrySHA)
		assert.ErrorIs(t, err, ErrFileNotFound)
	})

	t.Run("invalid hash rejected without touching repo", func(t *testing.T) {
		for _, bad := range []string{"", "abc", strings.ToUpper(entrySHA), "../etc/passwd"} {
			_, err := svc.OpenFile(context.Background(), testUserID, bad)
			assert.ErrorIs(t, err, ErrInvalidHash, "hash=%q", bad)
		}
	})

	t.Run("corrupted disk file fails hash verification", func(t *testing.T) {
		tampered := strings.Repeat("x", len(entryHTML))
		require.NoError(t, os.WriteFile(diskPath, []byte(tampered), 0o600))
		files.EXPECT().Find(gomock.Any(), testUserID, entrySHA).Return(&plugin_ui_entity.PluginUIFile{
			UserID: testUserID, SHA256: entrySHA, Size: int64(len(entryHTML)), Createtime: 1700000000000,
		}, nil)
		opened, err := svc.OpenFile(context.Background(), testUserID, entrySHA)
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrFileNotFound)
		assert.Nil(t, opened)
	})

	t.Run("missing disk file returns not found", func(t *testing.T) {
		require.NoError(t, os.Remove(diskPath))
		files.EXPECT().Find(gomock.Any(), testUserID, entrySHA).Return(&plugin_ui_entity.PluginUIFile{
			UserID: testUserID, SHA256: entrySHA, Size: int64(len(entryHTML)), Createtime: 1700000000000,
		}, nil)
		_, err := svc.OpenFile(context.Background(), testUserID, entrySHA)
		assert.ErrorIs(t, err, ErrFileNotFound)
	})
}

func TestListEnabledUI_FiltersDisabledNonUIAndStripsSecrets(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	prev := sync_repo.SyncObject()
	sync_repo.RegisterSyncObject(objects)
	t.Cleanup(func() { sync_repo.RegisterSyncObject(prev) })

	svc := newService(Config{})

	marshal := func(p syncwire.PluginPayload) string {
		b, err := json.Marshal(p)
		require.NoError(t, err)
		return string(b)
	}
	ui := &syncwire.PluginManifestUI{
		API:     1,
		Entry:   syncwire.PluginUIFile{Path: "ui/index.html", SHA256: entrySHA, Size: int64(len(entryHTML))},
		Claims:  []syncwire.PluginUIClaim{{Placement: "tag", Name: "demo-chart"}},
		Actions: []string{"expand"},
	}

	objects.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindPlugin}).Return([]*sync_entity.SyncObject{
		{
			UserID: testUserID, SyncID: "p-enabled", Kind: sync_entity.KindPlugin,
			Payload: marshal(syncwire.PluginPayload{
				Key: "demo-chart", Name: "Demo Chart", Version: "1.2.0", Enabled: true,
				Manifest: syncwire.PluginManifest{
					UI: ui,
					Config: []syncwire.PluginConfigItem{
						{Key: "theme", Secret: false},
						{Key: "api_key", Secret: true},
					},
				},
				Config: map[string]string{"theme": "compact", "api_key": "should-never-leak"},
			}),
		},
		{
			UserID: testUserID, SyncID: "p-disabled", Kind: sync_entity.KindPlugin,
			Payload: marshal(syncwire.PluginPayload{
				Key: "off-chart", Name: "Off Chart", Version: "1.0.0", Enabled: false,
				Manifest: syncwire.PluginManifest{UI: ui},
			}),
		},
		{
			UserID: testUserID, SyncID: "p-deleted", Kind: sync_entity.KindPlugin, DeletedAt: 100,
			Payload: marshal(syncwire.PluginPayload{
				Key: "del-chart", Name: "Del Chart", Version: "1.0.0", Enabled: true,
				Manifest: syncwire.PluginManifest{UI: ui},
			}),
		},
		{
			UserID: testUserID, SyncID: "p-noui", Kind: sync_entity.KindPlugin,
			Payload: marshal(syncwire.PluginPayload{
				Key: "tool-only", Name: "Tool Only", Version: "1.0.0", Enabled: true,
			}),
		},
	}, nil)

	list, err := svc.ListEnabledUI(context.Background(), testUserID)
	require.NoError(t, err)
	require.Len(t, list.Plugins, 1)
	assert.Equal(t, "p-enabled", list.Plugins[0].SyncID)
	assert.Equal(t, "demo-chart", list.Plugins[0].Key)
	assert.Equal(t, "Demo Chart", list.Plugins[0].Name)
	assert.Equal(t, "1.2.0", list.Plugins[0].Version)
	assert.Equal(t, *ui, list.Plugins[0].UI)
	assert.Equal(t, map[string]string{"theme": "compact"}, list.Plugins[0].Config)

	// 空结果必须返回空切片而不是 nil（JSON 序列化为 []）。
	objects.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindPlugin}).Return(nil, nil)
	empty, err := svc.ListEnabledUI(context.Background(), testUserID)
	require.NoError(t, err)
	require.NotNil(t, empty.Plugins)
	assert.Empty(t, empty.Plugins)
}

func TestPurgeAccountDir_RemovesFilesAndIsIdempotent(t *testing.T) {
	dataDir := t.TempDir()
	svc := newService(Config{DataDir: dataDir})
	p := svc.filePath(testUserID, entrySHA)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
	require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))

	require.NoError(t, svc.PurgeAccountDir(context.Background(), testUserID))
	assert.NoDirExists(t, svc.accountDir(testUserID))
	require.NoError(t, svc.PurgeAccountDir(context.Background(), testUserID))
}

func TestDataDirFromGitDir(t *testing.T) {
	assert.Equal(t, "data/plugin-ui", DataDirFromGitDir(""))
	assert.Equal(t, "data/plugin-ui", DataDirFromGitDir("data/git"))
	assert.Equal(t, "/app/data/plugin-ui", DataDirFromGitDir("/app/data/git"))
	assert.Equal(t, "/srv/custom/plugin-ui", DataDirFromGitDir("/srv/custom"))
}

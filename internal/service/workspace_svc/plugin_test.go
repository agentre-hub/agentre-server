package workspace_svc

import (
	"encoding/json"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

func setupPluginSvcTest(t *testing.T) (*mock_sync_repo.MockSyncObjectRepo, *mock_sync_repo.MockSyncStateRepo, *stubAccountChan) {
	t.Helper()
	ctrl := gomock.NewController(t)
	objRepo := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	stateRepo := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objRepo)
	sync_repo.RegisterSyncState(stateRepo)
	chanStub := registerAccountChanStub(t)
	return objRepo, stateRepo, chanStub
}

func validPluginPayload() syncwire.PluginPayload {
	return syncwire.PluginPayload{
		Key:         "github",
		Name:        "GitHub",
		Version:     "1.0.0",
		Description: "GitHub MCP plugin",
		Enabled:     true,
		Source: syncwire.PluginSourceRef{
			Type:   syncwire.PluginSourceGit,
			URL:    "https://github.com/agentre-hub/extensions",
			Commit: "abc1234",
			Path:   "plugins/github",
		},
		Manifest: syncwire.PluginManifest{
			DisplayName: "GitHub",
			Servers: []syncwire.PluginManifestServer{
				{Name: "main", Type: "http", URL: "https://mcp.example/github", HeaderKeys: []string{"Authorization"}},
			},
			Config: []syncwire.PluginConfigItem{
				{Key: "API_BASE", Title: "API Base", Type: "string", Secret: false},
				{Key: "TOKEN", Title: "Token", Type: "string", Secret: true, Required: true},
			},
			Permissions: []string{"network"},
		},
		Config:    map[string]string{"API_BASE": "https://api.github.com"},
		Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
		ToolModes: map[string]string{"list_issues": "allow"},
	}
}

func TestListPlugins_ReturnsActiveRowsSortedAndSkipsDeleted(t *testing.T) {
	ctx, _, _ := hubtest.Database(t)
	objRepo, _, _ := setupPluginSvcTest(t)

	p1, _ := json.Marshal(validPluginPayload())
	p2Payload := validPluginPayload()
	p2Payload.Key = "alpha"
	p2Payload.Name = "Alpha"
	p2, _ := json.Marshal(p2Payload)

	objRepo.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindPlugin}).Return([]*sync_entity.SyncObject{
		{SyncID: "plug-1", Kind: sync_entity.KindPlugin, Version: 10, SyncUpdatedAt: 1000, Payload: string(p1)},
		{SyncID: "plug-2", Kind: sync_entity.KindPlugin, Version: 12, SyncUpdatedAt: 2000, Payload: string(p2)},
		{SyncID: "plug-dead", Kind: sync_entity.KindPlugin, Version: 13, DeletedAt: 1, Payload: string(p1)},
		{SyncID: "plug-bad", Kind: sync_entity.KindPlugin, Version: 14, Payload: "{bad json"},
	}, nil)

	list, err := New().ListPlugins(ctx, 7)
	require.NoError(t, err)
	assert.Empty(t, list.UIOwners)
	got := list.Plugins
	require.Len(t, got, 2)
	assert.Equal(t, "plug-2", got[0].SyncID)
	assert.Equal(t, int64(12), got[0].Version)
	assert.Equal(t, "alpha", got[0].Payload.Key)
	assert.Equal(t, "plug-1", got[1].SyncID)
	assert.Equal(t, "github", got[1].Payload.Key)
}

// 控制台不自己算归属：每一项内容此刻由谁显示随列表返回，规则只有 syncwire 那一份。
func TestListPlugins_TellsWhichPluginShowsEachContent(t *testing.T) {
	ctx, _, _ := hubtest.Database(t)
	objRepo, _, _ := setupPluginSvcTest(t)

	row := func(id string, claimedAt int64, enabled bool, names ...string) *sync_entity.SyncObject {
		p := validPluginPayload()
		p.Key, p.Name, p.Enabled, p.ClaimedAt = id, id, enabled, claimedAt
		p.Manifest.UI = &syncwire.PluginManifestUI{API: syncwire.PluginUIAPIVersion, Entry: syncwire.PluginUIFile{Path: "ui/index.html", SHA256: "aa"}}
		for _, name := range names {
			p.Manifest.UI.Claims = append(p.Manifest.UI.Claims, syncwire.PluginUIClaim{Placement: syncwire.PluginUIPlacementTag, Name: name})
		}
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		return &sync_entity.SyncObject{SyncID: id, Kind: sync_entity.KindPlugin, Payload: string(raw)}
	}
	objRepo.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindPlugin}).Return([]*sync_entity.SyncObject{
		row("early", 1, true, "quill", "Ink"),
		row("late", 2, true, "quill"),
		row("off", 9, false, "quill", "blot"),
	}, nil)

	got, err := New().ListPlugins(ctx, 7)
	require.NoError(t, err)
	assert.Len(t, got.Plugins, 3)
	tag := func(name string) syncwire.PluginUIClaim {
		return syncwire.PluginUIClaim{Placement: syncwire.PluginUIPlacementTag, Name: name}
	}
	assert.Equal(t, []PluginUIOwnerView{
		{Claim: tag("ink"), SyncID: "early"},
		{Claim: tag("quill"), SyncID: "late"},
	}, got.UIOwners)
}

func TestCreatePlugin_HappyPathWritesSyncObjectAndBroadcasts(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	objRepo, stateRepo, chanStub := setupPluginSvcTest(t)

	mock.ExpectBegin()
	stateRepo.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
	objRepo.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindPlugin}).Return(nil, nil)
	stateRepo.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(21), nil)
	var saved *sync_entity.SyncObject
	objRepo.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ any, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})
	mock.ExpectCommit()

	res, err := New().CreatePlugin(ctx, PluginCreateInput{
		UserID:  7,
		Payload: validPluginPayload(),
	})
	require.NoError(t, err)
	require.NotEmpty(t, res.SyncID)
	assert.Equal(t, int64(21), res.Version)
	require.NotNil(t, saved)
	assert.Equal(t, sync_entity.KindPlugin, saved.Kind)
	assert.Equal(t, int64(7), saved.UserID)
	assert.NoError(t, syncwire.GuardPayload(syncwire.KindPlugin, []byte(saved.Payload)))
	var stored syncwire.PluginPayload
	require.NoError(t, json.Unmarshal([]byte(saved.Payload), &stored))
	assert.Equal(t, saved.Createtime, stored.ClaimedAt, "以后更新出界面时，按用户安装它的时间算")

	calls := chanStub.recordedCalls()
	require.Len(t, calls, 1)
	assert.Equal(t, accountchan_svc.FrameTypeSyncVersion, calls[0].frameType)
	assert.Equal(t, int64(21), calls[0].version)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCreatePlugin_RejectsSecretInConfigAndDirectorySourceAndInvalidLink(t *testing.T) {
	ctx, _, _ := hubtest.Database(t)
	setupPluginSvcTest(t)

	t.Run("secret key in config rejected by syncwire guard", func(t *testing.T) {
		p := validPluginPayload()
		p.Config["TOKEN"] = "ghp_secret_value"
		_, err := New().CreatePlugin(ctx, PluginCreateInput{UserID: 7, Payload: p})
		require.Error(t, err)
		var httpErr *httputils.Error
		require.ErrorAs(t, err, &httpErr)
		assert.Equal(t, code.InvalidParameter, httpErr.Code)
	})

	t.Run("undeclared key in config rejected by syncwire guard", func(t *testing.T) {
		p := validPluginPayload()
		p.Config["UNDECLARED"] = "value"
		_, err := New().CreatePlugin(ctx, PluginCreateInput{UserID: 7, Payload: p})
		require.Error(t, err)
		var httpErr *httputils.Error
		require.ErrorAs(t, err, &httpErr)
		assert.Equal(t, code.InvalidParameter, httpErr.Code)
	})

	t.Run("directory source rejected", func(t *testing.T) {
		p := validPluginPayload()
		p.Source = syncwire.PluginSourceRef{Type: "directory", Path: "/tmp/local"}
		_, err := New().CreatePlugin(ctx, PluginCreateInput{UserID: 7, Payload: p})
		require.Error(t, err)
		var httpErr *httputils.Error
		require.ErrorAs(t, err, &httpErr)
		assert.Equal(t, code.InvalidParameter, httpErr.Code)
	})

	t.Run("event plugin requires device placement with fingerprint", func(t *testing.T) {
		p := validPluginPayload()
		p.Manifest.Events = []string{"turn.ended"}
		p.Placement = syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession}
		_, err := New().CreatePlugin(ctx, PluginCreateInput{UserID: 7, Payload: p})
		require.Error(t, err)
		var httpErr *httputils.Error
		require.ErrorAs(t, err, &httpErr)
		assert.Equal(t, code.InvalidParameter, httpErr.Code)
	})

	t.Run("link can.create requires default_agent_sync_id in create_agent_sync_ids", func(t *testing.T) {
		p := validPluginPayload()
		p.Manifest.Callbacks = []string{"create"}
		p.Placement = syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "fp-1"}
		p.Link = &syncwire.PluginLink{
			Can:                syncwire.PluginLinkCapabilities{Create: true},
			CreateAgentSyncIDs: []string{"ag-1"},
			DefaultAgentSyncID: "ag-other",
		}
		_, err := New().CreatePlugin(ctx, PluginCreateInput{UserID: 7, Payload: p})
		require.Error(t, err)
		var httpErr *httputils.Error
		require.ErrorAs(t, err, &httpErr)
		assert.Equal(t, code.InvalidParameter, httpErr.Code)
	})

	t.Run("index source rejects unsafe url, plain http archive, and flag-like ref", func(t *testing.T) {
		for _, src := range []syncwire.PluginSourceRef{
			{Type: syncwire.PluginSourceIndex, URL: "file:///etc/passwd"},
			{Type: syncwire.PluginSourceIndex, URL: "ext::sh -c id"},
			{Type: syncwire.PluginSourceIndex, URL: "-oProxyCommand=id"},
			{Type: syncwire.PluginSourceIndex, Archive: "http://example.com/pkg.tar.gz"},
			{Type: syncwire.PluginSourceGit, URL: "https://github.com/acme/plugins", Ref: "--upload-pack=evil"},
		} {
			p := validPluginPayload()
			p.Source = src
			_, err := New().CreatePlugin(ctx, PluginCreateInput{UserID: 7, Payload: p})
			require.Errorf(t, err, "source %+v should be rejected", src)
			var httpErr *httputils.Error
			require.ErrorAs(t, err, &httpErr)
			assert.Equal(t, code.InvalidParameter, httpErr.Code)
		}
	})
}

func TestCreatePlugin_DuplicateKeyRejectedWithConflict(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	objRepo, stateRepo, _ := setupPluginSvcTest(t)

	existing, _ := json.Marshal(validPluginPayload())
	mock.ExpectBegin()
	stateRepo.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
	objRepo.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindPlugin}).Return([]*sync_entity.SyncObject{
		{SyncID: "plug-1", Kind: sync_entity.KindPlugin, Payload: string(existing)},
	}, nil)
	mock.ExpectRollback()

	_, err := New().CreatePlugin(ctx, PluginCreateInput{UserID: 7, Payload: validPluginPayload()})
	require.Error(t, err)
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, code.PluginKeyExists, httpErr.Code)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdatePlugin_VersionConflictRejected(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	objRepo, stateRepo, _ := setupPluginSvcTest(t)

	existing, _ := json.Marshal(validPluginPayload())
	mock.ExpectBegin()
	stateRepo.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
	objRepo.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plug-1").Return(&sync_entity.SyncObject{
		SyncID: "plug-1", UserID: 7, Kind: sync_entity.KindPlugin, Version: 15, Payload: string(existing),
	}, nil)
	mock.ExpectRollback()

	staleVersion := int64(14)
	enabled := false
	_, err := New().UpdatePlugin(ctx, PluginUpdateInput{
		UserID:          7,
		SyncID:          "plug-1",
		ExpectedVersion: &staleVersion,
		Enabled:         &enabled,
	})
	require.Error(t, err)
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, code.PluginVersionConflict, httpErr.Code)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdatePlugin_MergesPartialFieldsPreservesUnknownKeysAndPeople(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	objRepo, stateRepo, chanStub := setupPluginSvcTest(t)

	rawWithFutureAndPeople := `{
		"key":"telegram","name":"Telegram","version":"1.0.0","enabled":true,
		"source":{"type":"git","url":"https://github.com/agentre-hub/extensions","commit":"aaa"},
		"manifest":{"events":["turn.ended"],"callbacks":["reply"],"config":[{"key":"API_BASE","secret":false},{"key":"TOKEN","secret":true}]},
		"config":{"API_BASE":"https://api.telegram.org"},
		"placement":{"mode":"device","device_fingerprint":"fp-1"},
		"link":{"events":{"turn.ended":true},"can":{"reply":true,"approve":true,"create":false},"people":[{"external_id":"u-1","name":"Alice","bound_at":1700000000000}]},
		"future_field":"keep-me"
	}`

	mock.ExpectBegin()
	stateRepo.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
	objRepo.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plug-tg").Return(&sync_entity.SyncObject{
		SyncID: "plug-tg", UserID: 7, Kind: sync_entity.KindPlugin, Version: 15, Payload: rawWithFutureAndPeople,
	}, nil)
	stateRepo.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(16), nil)
	var saved *sync_entity.SyncObject
	objRepo.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ any, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})
	mock.ExpectCommit()

	expectedVersion := int64(15)
	res, err := New().UpdatePlugin(ctx, PluginUpdateInput{
		UserID:          7,
		SyncID:          "plug-tg",
		ExpectedVersion: &expectedVersion,
		Link: &syncwire.PluginLink{
			Events: map[string]bool{"turn.ended": false},
			Can:    syncwire.PluginLinkCapabilities{Reply: false, Approve: true, Create: false},
			People: nil, // 表单里的空列表不能抹掉服务端已绑定的成员
		},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(16), res.Version)
	require.NotNil(t, saved)

	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(saved.Payload), &doc))
	assert.Equal(t, "keep-me", doc["future_field"])
	var parsed syncwire.PluginPayload
	require.NoError(t, json.Unmarshal([]byte(saved.Payload), &parsed))
	require.NotNil(t, parsed.Link)
	assert.False(t, parsed.Link.Can.Reply)
	require.Len(t, parsed.Link.People, 1)
	assert.Equal(t, "u-1", parsed.Link.People[0].ExternalID)

	calls := chanStub.recordedCalls()
	require.Len(t, calls, 1)
	assert.Equal(t, int64(16), calls[0].version)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdatePlugin_RemovePersonExternalIDRemovesOnlyTargetPerson(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	objRepo, stateRepo, _ := setupPluginSvcTest(t)

	raw := `{
		"key":"telegram","name":"Telegram","version":"1.0.0","enabled":true,
		"source":{"type":"git","url":"https://github.com/agentre-hub/extensions"},
		"manifest":{"events":["turn.ended"],"callbacks":["reply"]},
		"placement":{"mode":"device","device_fingerprint":"fp-1"},
		"link":{"can":{"reply":true,"approve":true,"create":false},"people":[{"external_id":"u-1","name":"Alice","bound_at":1},{"external_id":"u-2","name":"Bob","bound_at":2}]}
	}`

	mock.ExpectBegin()
	stateRepo.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
	objRepo.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plug-tg").Return(&sync_entity.SyncObject{
		SyncID: "plug-tg", UserID: 7, Kind: sync_entity.KindPlugin, Version: 20, Payload: raw,
	}, nil)
	stateRepo.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(21), nil)
	var saved *sync_entity.SyncObject
	objRepo.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ any, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})
	mock.ExpectCommit()

	extID := "u-1"
	res, err := New().UpdatePlugin(ctx, PluginUpdateInput{
		UserID:                 7,
		SyncID:                 "plug-tg",
		RemovePersonExternalID: &extID,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(21), res.Version)
	var parsed syncwire.PluginPayload
	require.NoError(t, json.Unmarshal([]byte(saved.Payload), &parsed))
	require.Len(t, parsed.Link.People, 1)
	assert.Equal(t, "u-2", parsed.Link.People[0].ExternalID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdatePlugin_LinkAndRemovePersonExternalIDBothApply(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	objRepo, stateRepo, _ := setupPluginSvcTest(t)

	raw := `{
		"key":"telegram","name":"Telegram","version":"1.0.0","enabled":true,
		"source":{"type":"git","url":"https://github.com/agentre-hub/extensions"},
		"manifest":{"events":["turn.ended"],"callbacks":["reply"]},
		"placement":{"mode":"device","device_fingerprint":"fp-1"},
		"link":{"can":{"reply":true,"approve":true,"create":false},"people":[{"external_id":"u-1","name":"Alice","bound_at":1},{"external_id":"u-2","name":"Bob","bound_at":2}]}
	}`

	mock.ExpectBegin()
	stateRepo.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
	objRepo.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plug-tg").Return(&sync_entity.SyncObject{
		SyncID: "plug-tg", UserID: 7, Kind: sync_entity.KindPlugin, Version: 20, Payload: raw,
	}, nil)
	stateRepo.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(21), nil)
	var saved *sync_entity.SyncObject
	objRepo.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ any, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})
	mock.ExpectCommit()

	extID := "u-1"
	_, err := New().UpdatePlugin(ctx, PluginUpdateInput{
		UserID: 7,
		SyncID: "plug-tg",
		Link: &syncwire.PluginLink{
			Can: syncwire.PluginLinkCapabilities{Reply: false, Approve: true, Create: false},
		},
		RemovePersonExternalID: &extID,
	})
	require.NoError(t, err)
	var parsed syncwire.PluginPayload
	require.NoError(t, json.Unmarshal([]byte(saved.Payload), &parsed))
	require.NotNil(t, parsed.Link)
	assert.False(t, parsed.Link.Can.Reply)
	require.Len(t, parsed.Link.People, 1)
	assert.Equal(t, "u-2", parsed.Link.People[0].ExternalID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDeletePlugin_TombstonesAndBroadcasts(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	objRepo, stateRepo, chanStub := setupPluginSvcTest(t)

	existing, _ := json.Marshal(validPluginPayload())
	mock.ExpectBegin()
	stateRepo.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
	objRepo.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plug-1").Return(&sync_entity.SyncObject{
		SyncID: "plug-1", UserID: 7, Kind: sync_entity.KindPlugin, Version: 10, Payload: string(existing),
	}, nil)
	stateRepo.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(11), nil)
	var saved *sync_entity.SyncObject
	objRepo.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ any, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})
	mock.ExpectCommit()

	res, err := New().DeletePlugin(ctx, 7, "plug-1")
	require.NoError(t, err)
	assert.Equal(t, "plug-1", res.SyncID)
	assert.Equal(t, int64(11), res.Version)
	require.NotNil(t, saved)
	assert.True(t, saved.IsDeleted())
	require.Len(t, chanStub.recordedCalls(), 1)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPluginSources_ListCreateDuplicateAndDelete(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	objRepo, stateRepo, chanStub := setupPluginSvcTest(t)

	t.Run("create derives default name when omitted and broadcasts", func(t *testing.T) {
		mock.ExpectBegin()
		stateRepo.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
		objRepo.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindPluginSource}).Return(nil, nil)
		stateRepo.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(30), nil)
		var saved *sync_entity.SyncObject
		objRepo.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ any, row *sync_entity.SyncObject) error {
			saved = row
			return nil
		})
		mock.ExpectCommit()

		res, err := New().CreatePluginSource(ctx, PluginSourceCreateInput{
			UserID: 7,
			URL:    "https://github.com/acme/plugins",
			Ref:    "main",
		})
		require.NoError(t, err)
		assert.Equal(t, int64(30), res.Version)
		var p syncwire.PluginSourcePayload
		require.NoError(t, json.Unmarshal([]byte(saved.Payload), &p))
		assert.Equal(t, "acme/plugins", p.Name)
		assert.Equal(t, "https://github.com/acme/plugins", p.URL)
		assert.Equal(t, "main", p.Ref)
		require.Len(t, chanStub.recordedCalls(), 1)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects unsafe url", func(t *testing.T) {
		for _, bad := range []string{
			"file:///etc/passwd",
			"http://example.com/index.json",
			"http://example.com/plugins.JSON",
			"http://example.com/repo.git",
			"ext::sh -c id",
			"-https://github.com/acme/plugins",
		} {
			_, err := New().CreatePluginSource(ctx, PluginSourceCreateInput{
				UserID: 7,
				URL:    bad,
			})
			require.Errorf(t, err, "url %q should be rejected", bad)
			var httpErr *httputils.Error
			require.ErrorAs(t, err, &httpErr)
			assert.Equal(t, code.InvalidParameter, httpErr.Code)
		}
		_, err := New().CreatePluginSource(ctx, PluginSourceCreateInput{
			UserID: 7,
			URL:    "https://github.com/acme/plugins",
			Ref:    "--upload-pack=evil",
		})
		require.Error(t, err)
		var httpErr *httputils.Error
		require.ErrorAs(t, err, &httpErr)
		assert.Equal(t, code.InvalidParameter, httpErr.Code)
	})

	t.Run("rejects duplicate url and ref", func(t *testing.T) {
		existing, _ := json.Marshal(syncwire.PluginSourcePayload{
			Name: "Acme",
			URL:  "https://github.com/acme/plugins",
			Ref:  "main",
		})
		mock.ExpectBegin()
		stateRepo.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
		objRepo.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindPluginSource}).Return([]*sync_entity.SyncObject{
			{SyncID: "src-1", Kind: sync_entity.KindPluginSource, Payload: string(existing)},
		}, nil)
		mock.ExpectRollback()

		_, err := New().CreatePluginSource(ctx, PluginSourceCreateInput{
			UserID: 7,
			URL:    "https://github.com/acme/plugins",
			Ref:    "main",
		})
		require.Error(t, err)
		var httpErr *httputils.Error
		require.ErrorAs(t, err, &httpErr)
		assert.Equal(t, code.PluginSourceExists, httpErr.Code)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

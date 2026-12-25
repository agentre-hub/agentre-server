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
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

func uiPluginPayload() syncwire.PluginPayload {
	p := validPluginPayload()
	p.ClaimedAt = 1700000000123
	p.Manifest.UI = &syncwire.PluginManifestUI{
		API: 1, Entry: syncwire.PluginUIFile{Path: "ui/index.html", SHA256: "aa", Size: 1},
		Claims: []syncwire.PluginUIClaim{{Placement: syncwire.PluginUIPlacementTag, Name: "demo-chart"}},
	}
	return p
}

// updateStoredPlugin 对库里的 stored 跑一次 UpdatePlugin；没有落库时 saved 为 nil。
func updateStoredPlugin(
	t *testing.T, stored syncwire.PluginPayload, agents []*sync_entity.SyncObject, in PluginUpdateInput,
) (saved *syncwire.PluginPayload, err error) {
	t.Helper()
	ctx, _, mock := hubtest.Database(t)
	objRepo, stateRepo, chanStub := setupPluginSvcTest(t)
	raw, err := json.Marshal(stored)
	require.NoError(t, err)
	mock.ExpectBegin()
	stateRepo.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
	objRepo.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plug-1").Return(&sync_entity.SyncObject{
		SyncID: "plug-1", UserID: 7, Kind: sync_entity.KindPlugin, Version: 15, Payload: string(raw),
	}, nil)
	if agents != nil {
		objRepo.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindAgent}).Return(agents, nil)
	}
	stateRepo.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(16), nil).MaxTimes(1)
	objRepo.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ any, row *sync_entity.SyncObject) error {
		saved = &syncwire.PluginPayload{}
		return json.Unmarshal([]byte(row.Payload), saved)
	}).MaxTimes(1)
	mock.MatchExpectationsInOrder(false)
	mock.ExpectCommit()
	mock.ExpectRollback()

	in.UserID, in.SyncID = 7, "plug-1"
	_, err = New().UpdatePlugin(ctx, in)
	if err != nil {
		assert.Empty(t, chanStub.recordedCalls())
	}
	return saved, err
}

func wantInvalidParameter(t *testing.T, err error) {
	t.Helper()
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, code.InvalidParameter, httpErr.Code)
}

func TestCreatePlugin_GivenAUIPart_ThenRefused(t *testing.T) {
	ctx, _, _ := hubtest.Database(t)
	setupPluginSvcTest(t)
	_, err := New().CreatePlugin(ctx, PluginCreateInput{UserID: 7, Payload: uiPluginPayload()})
	wantInvalidParameter(t, err)
}

func TestUpdatePlugin_GivenAUIPlugin_ThenUserFieldsAreMerged(t *testing.T) {
	stored := uiPluginPayload()
	in := PluginUpdateInput{
		Enabled:              new(false),
		Config:               &map[string]string{"API_BASE": "https://ghe.example"},
		ToolModes:            &map[string]string{"list_issues": "off"},
		Placement:            &syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "fp-1"},
		AgentSyncIDs:         &[]string{"agent-1"},
		AutoGrant:            new(true),
		ExcludedAgentSyncIDs: &[]string{" agent-2 ", "agent-2", ""},
		// 与库里相同的来源不算修改。
		Version: new(stored.Version),
		Source:  &stored.Source,
	}
	saved, err := updateStoredPlugin(t, stored, nil, in)
	require.NoError(t, err)
	require.NotNil(t, saved)

	want := stored
	want.Enabled, want.Config, want.ToolModes, want.Placement = false, *in.Config, *in.ToolModes, *in.Placement
	want.AgentSyncIDs, want.AutoGrant, want.ExcludedAgentSyncIDs = []string{"agent-1"}, true, []string{"agent-2"}
	assert.Equal(t, want, *saved)
}

func TestUpdatePlugin_GivenAUIPlugin_ThenManagedFieldsCannotBeChanged(t *testing.T) {
	enabled, disabled := uiPluginPayload(), uiPluginPayload()
	disabled.Enabled = false
	noUI := enabled.Manifest
	noUI.UI = nil
	otherSource := enabled.Source
	otherSource.Commit = "def5678"
	for name, tc := range map[string]struct {
		stored syncwire.PluginPayload
		in     PluginUpdateInput
	}{
		"version":     {enabled, PluginUpdateInput{Version: new("0.9.0"), Enabled: new(false)}},
		"source":      {enabled, PluginUpdateInput{Source: &otherSource}},
		"drop the UI": {enabled, PluginUpdateInput{Manifest: &noUI}},
		"turn on":     {disabled, PluginUpdateInput{Enabled: new(true)}},
	} {
		t.Run(name, func(t *testing.T) {
			saved, err := updateStoredPlugin(t, tc.stored, nil, tc.in)
			wantInvalidParameter(t, err)
			assert.Nil(t, saved)
		})
	}
}

// 订阅、回调权限与解绑在带界面的插件上照旧可用；绑定名单仍取库里的。
func TestUpdatePlugin_GivenAUIPlugin_ThenLinkAndUnbindWorkAsForOthers(t *testing.T) {
	stored := uiPluginPayload()
	stored.Manifest.Events, stored.Manifest.Callbacks = []string{"turn.ended"}, []string{"create", "reply"}
	stored.Placement = syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "fp-1"}
	alice := syncwire.PluginBoundPerson{ExternalID: "u1", Name: "Alice", BoundAt: 1700000000123}
	bob := syncwire.PluginBoundPerson{ExternalID: "u2", Name: "Bob", BoundAt: 1700000000456}
	stored.Link = &syncwire.PluginLink{
		Events: map[string]bool{"turn.ended": true}, People: []syncwire.PluginBoundPerson{alice, bob},
	}

	link := syncwire.PluginLink{
		Events: map[string]bool{"turn.ended": false}, Can: syncwire.PluginLinkCapabilities{Create: true},
		CreateAgentSyncIDs: []string{"agent-1"}, DefaultAgentSyncID: "agent-1",
	}
	saved, err := updateStoredPlugin(t, stored, nil, PluginUpdateInput{Link: &link})
	require.NoError(t, err)
	want := link
	want.People = stored.Link.People
	assert.Equal(t, &want, saved.Link)

	saved, err = updateStoredPlugin(t, stored, nil, PluginUpdateInput{RemovePersonExternalID: new("u1")})
	require.NoError(t, err)
	assert.Equal(t, stored.Link.Events, saved.Link.Events)
	assert.Equal(t, []syncwire.PluginBoundPerson{bob}, saved.Link.People)

	// 开新会话仍然要有默认 agent。
	link.DefaultAgentSyncID = ""
	_, err = updateStoredPlugin(t, stored, nil, PluginUpdateInput{Link: &link})
	wantInvalidParameter(t, err)
}

func TestUpdatePlugin_GivenAPluginWithoutUI_ThenItCanBeTurnedOnButNotGainAUI(t *testing.T) {
	stored := validPluginPayload()
	stored.Enabled = false
	saved, err := updateStoredPlugin(t, stored, nil, PluginUpdateInput{Enabled: new(true), Version: new("2.0.0")})
	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.True(t, saved.Enabled)
	assert.Equal(t, "2.0.0", saved.Version)

	manifest := uiPluginPayload().Manifest
	saved, err = updateStoredPlugin(t, stored, nil, PluginUpdateInput{Manifest: &manifest})
	wantInvalidParameter(t, err)
	assert.Nil(t, saved)
}

// 只切换「新建的 agent 自动可用」时，现有成员的可用状态不变。
func TestUpdatePlugin_GivenOnlyTheAutoGrantSwitch_ThenExistingMembersKeepTheirAccess(t *testing.T) {
	agents := []*sync_entity.SyncObject{
		{SyncID: "agent-1", Kind: sync_entity.KindAgent}, {SyncID: "agent-2", Kind: sync_entity.KindAgent},
	}
	stored := validPluginPayload()
	stored.AgentSyncIDs = []string{"agent-1"}
	saved, err := updateStoredPlugin(t, stored, agents, PluginUpdateInput{AutoGrant: new(true)})
	require.NoError(t, err)
	assert.True(t, saved.AutoGrant)
	assert.Empty(t, saved.AgentSyncIDs)
	assert.Equal(t, []string{"agent-2"}, saved.ExcludedAgentSyncIDs)

	saved, err = updateStoredPlugin(t, *saved, agents, PluginUpdateInput{AutoGrant: new(false)})
	require.NoError(t, err)
	assert.False(t, saved.AutoGrant)
	assert.Equal(t, []string{"agent-1"}, saved.AgentSyncIDs)
	assert.Empty(t, saved.ExcludedAgentSyncIDs)
}

func TestStripAgentFromPluginPayload_RemovesItFromBothGrantLists(t *testing.T) {
	got, changed := stripAgentFromPluginPayload(
		`{"auto_grant":true,"claimed_at":1700000000123,"agent_sync_ids":["a","b"],"excluded_agent_sync_ids":["b","c"],"x":1}`, "b")
	assert.True(t, changed)
	assert.JSONEq(t, `{"auto_grant":true,"claimed_at":1700000000123,"agent_sync_ids":["a"],"excluded_agent_sync_ids":["c"],"x":1}`, got)
	_, changed = stripAgentFromPluginPayload(`{"excluded_agent_sync_ids":["c"]}`, "b")
	assert.False(t, changed)
}

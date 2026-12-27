package sync_svc

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
)

// 插件、市场来源与网页应用（含恰好 1 MiB 的 html 正文）与 Agent 都能被同步收下。
func TestPush_GivenPluginSourcePluginMaxWebAppAndAgent_ThenAllAccepted(t *testing.T) {
	ctx, m, svc := setupSyncTest(t)
	onlineDevice(m)
	expectTx(m)
	expectFindMany(m)
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(4)).Return(int64(4), nil)
	var saved []*sync_entity.SyncObject
	captureCreateBatch(m, &saved)

	sourcePayload, err := json.Marshal(syncwire.PluginSourcePayload{
		Name: "Team Market",
		URL:  "https://example.com/index.json",
	})
	require.NoError(t, err)

	pluginPayload, err := json.Marshal(syncwire.PluginPayload{
		Key:     "github",
		Name:    "GitHub",
		Version: "1.0.0",
		Enabled: true,
		Source:  syncwire.PluginSourceRef{Type: syncwire.PluginSourceRemote, URL: "https://mcp.example/github"},
		Manifest: syncwire.PluginManifest{
			Config: []syncwire.PluginConfigItem{
				{Key: "API_BASE", Secret: false},
				{Key: "TOKEN", Secret: true},
			},
		},
		Config:    map[string]string{"API_BASE": "https://api.github.com"},
		Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
	})
	require.NoError(t, err)

	webAppPayload, err := json.Marshal(syncwire.WebAppPayload{
		Name: "Big Calculator",
		HTML: strings.Repeat("a", syncwire.MaxWebAppHTMLBytes),

		Panel:     syncwire.DefaultAppPanel(),
		Shareable: true,
	})
	require.NoError(t, err)

	agentPayload := []byte(`{"name":"Eva","memory_enabled":true,"engine":{"exec_constraint":{"mode":"any"}}}`)

	out, err := svc.Push(ctx, PushInput{
		UserID: testUserID, DeviceID: testDeviceID,
		Items: []PushItem{
			{Kind: sync_entity.KindPluginSource, SyncID: "src-1", UpdatedAt: testNow, Payload: sourcePayload},
			{Kind: sync_entity.KindPlugin, SyncID: "plug-1", UpdatedAt: testNow, Payload: pluginPayload},
			{Kind: sync_entity.KindWebApp, SyncID: "app-1", UpdatedAt: testNow, Payload: webAppPayload},
			{Kind: sync_entity.KindAgent, SyncID: "ag-1", UpdatedAt: testNow, Payload: agentPayload},
		},
	})

	require.NoError(t, err)
	require.Len(t, out.Results, 4)
	for _, r := range out.Results {
		assert.Equal(t, PushStatusAccepted, r.Status, "kind=%s sync_id=%s", r.Kind, r.SyncID)
	}
	require.Len(t, saved, 4)
	assert.Equal(t, sync_entity.KindPluginSource, saved[0].Kind)
	assert.Equal(t, sync_entity.KindPlugin, saved[1].Kind)
	assert.Equal(t, sync_entity.KindWebApp, saved[2].Kind)
	assert.Equal(t, sync_entity.KindAgent, saved[3].Kind)
}

// 守卫违规只拒那一条：插件 config 夹带密钥键或未声明键、网页应用 html 超出 1 MiB 均单条拒绝，
// 同批里的合法条目不受影响。
func TestPush_GivenGuardedPluginOrOversizeWebApp_ThenRejectedPerItemWithoutBlockingValidRows(t *testing.T) {
	ctx, m, svc := setupSyncTest(t)
	onlineDevice(m)
	expectTx(m)
	expectFindMany(m)
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(10), nil)
	var saved []*sync_entity.SyncObject
	captureCreateBatch(m, &saved)

	secretPluginPayload, err := json.Marshal(syncwire.PluginPayload{
		Key:     "github",
		Name:    "GitHub",
		Enabled: true,
		Source:  syncwire.PluginSourceRef{Type: syncwire.PluginSourceRemote, URL: "https://mcp.example/github"},
		Manifest: syncwire.PluginManifest{
			Config: []syncwire.PluginConfigItem{{Key: "TOKEN", Secret: true}},
		},
		Config:    map[string]string{"TOKEN": "ghp_leaked"},
		Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
	})
	require.NoError(t, err)

	undeclaredPluginPayload, err := json.Marshal(syncwire.PluginPayload{
		Key:       "github-2",
		Name:      "GitHub 2",
		Enabled:   true,
		Source:    syncwire.PluginSourceRef{Type: syncwire.PluginSourceRemote, URL: "https://mcp.example/github"},
		Manifest:  syncwire.PluginManifest{},
		Config:    map[string]string{"EXTRA": "value"},
		Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
	})
	require.NoError(t, err)

	oversizeWebAppPayload, err := json.Marshal(syncwire.WebAppPayload{
		Name: "Too Big",
		HTML: strings.Repeat("x", syncwire.MaxWebAppHTMLBytes+1),
	})
	require.NoError(t, err)

	validSource, err := json.Marshal(syncwire.PluginSourcePayload{
		Name: "Valid Source",
		URL:  "https://example.com/market.json",
	})
	require.NoError(t, err)

	out, err := svc.Push(ctx, PushInput{
		UserID: testUserID, DeviceID: testDeviceID,
		Items: []PushItem{
			{Kind: sync_entity.KindPlugin, SyncID: "plug-secret", UpdatedAt: testNow, Payload: secretPluginPayload},
			{Kind: sync_entity.KindPlugin, SyncID: "plug-undeclared", UpdatedAt: testNow, Payload: undeclaredPluginPayload},
			{Kind: sync_entity.KindWebApp, SyncID: "app-big", UpdatedAt: testNow, Payload: oversizeWebAppPayload},
			{Kind: sync_entity.KindPluginSource, SyncID: "src-ok", UpdatedAt: testNow, Payload: validSource},
		},
	})

	require.NoError(t, err)
	require.Len(t, out.Results, 4)
	assert.Equal(t, PushStatusRejected, out.Results[0].Status)
	assert.Equal(t, PushRejectReasonPayload, out.Results[0].Reason)
	assert.Equal(t, PushStatusRejected, out.Results[1].Status)
	assert.Equal(t, PushRejectReasonPayload, out.Results[1].Reason)
	assert.Equal(t, PushStatusRejected, out.Results[2].Status)
	assert.Equal(t, PushRejectReasonPayload, out.Results[2].Reason)
	assert.Equal(t, PushStatusAccepted, out.Results[3].Status)
	require.Len(t, saved, 1)
	assert.Equal(t, "src-ok", saved[0].SyncID)
}

// 插件、市场来源与网页应用都是账号级对象，不属于单台设备；撤销设备时不应被落墓碑。
func TestDeviceScopedKinds_ExcludesPluginPluginSourceAndWebApp(t *testing.T) {
	assert.NotContains(t, deviceScopedKinds, sync_entity.KindPlugin)
	assert.NotContains(t, deviceScopedKinds, sync_entity.KindPluginSource)
	assert.NotContains(t, deviceScopedKinds, sync_entity.KindWebApp)
}

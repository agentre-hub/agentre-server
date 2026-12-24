package plugin_ui_svc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 安装与更新填的默认值与桌面端自己安装时相同（agentre 的 plugin_svc/install.go）。

var pinnedPlacement = syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "fp-1"}

func previewOf(manifest syncwire.PluginManifest) *syncwire.PluginPreview {
	return &syncwire.PluginPreview{
		Key: "demo-chart", Name: "Demo Chart", Version: "2.0.0", Manifest: manifest,
		Source: syncwire.PluginSourceRef{Type: syncwire.PluginSourceGit, URL: hubURL + "/demo.git", Commit: "c2"},
	}
}

func stdioServers() []syncwire.PluginManifestServer {
	return []syncwire.PluginManifestServer{{Name: "main", Type: "stdio", Command: "demo"}}
}

func TestNewPluginPayload_FillsTheSameDefaultsAsADesktopInstall(t *testing.T) {
	manifest := syncwire.PluginManifest{
		Servers: stdioServers(), Events: []string{"turn.ended", "turn.started"}, EventBody: true,
		Callbacks: []string{"approve", "create", "reply"},
		Config: []syncwire.PluginConfigItem{
			{Key: "theme", Default: "dark"}, {Key: "scale"}, {Key: "token", Secret: true, Default: "placeholder"},
		},
	}
	got, raw, err := buildNewPluginPayload(context.Background(), previewOf(manifest),
		syncwire.PluginInstallRequest{Placement: &pinnedPlacement}, 0, false)
	require.NoError(t, err)
	assert.Equal(t, &syncwire.PluginLink{
		Events: map[string]bool{"turn.ended": true, "turn.started": true}, IncludeBody: true,
		// 开新会话要先选 agent，默认关着。
		Can: syncwire.PluginLinkCapabilities{Reply: true, Approve: true},
	}, got.Link)
	assert.Equal(t, map[string]string{"theme": "dark"}, got.Config)
	assert.Empty(t, got.ToolModes)
	assert.Empty(t, got.AgentSyncIDs)
	assert.False(t, got.AutoGrant)
	assert.Empty(t, got.ExcludedAgentSyncIDs)

	var saved syncwire.PluginPayload
	require.NoError(t, json.Unmarshal(raw, &saved))
	assert.Equal(t, got.Link, saved.Link)
	assert.Equal(t, got.Config, saved.Config)

	manifest.EventBody, manifest.Callbacks = false, nil
	got, _, err = buildNewPluginPayload(context.Background(), previewOf(manifest), syncwire.PluginInstallRequest{Placement: &pinnedPlacement}, 0, false)
	require.NoError(t, err)
	assert.Equal(t, &syncwire.PluginLink{Events: map[string]bool{"turn.ended": true, "turn.started": true}}, got.Link)
}

func TestNewPluginPayload_WithoutEventsOrCallbacksHasNoLink(t *testing.T) {
	got, raw, err := buildNewPluginPayload(context.Background(), previewOf(syncwire.PluginManifest{}), syncwire.PluginInstallRequest{}, 0, false)
	require.NoError(t, err)
	assert.Nil(t, got.Link)
	assert.NotContains(t, string(raw), `"link"`)
}

func TestUpdatedPluginPayload_LinkFollowsTheDesktopUpdateRule(t *testing.T) {
	people := []syncwire.PluginBoundPerson{{ExternalID: "u1", Name: "Alice", BoundAt: 1700000000123}}
	oldManifest := syncwire.PluginManifest{Servers: stdioServers(), Events: []string{"turn.ended"}, Callbacks: []string{"reply"}}
	full := syncwire.PluginManifest{
		Servers: stdioServers(), Events: []string{"turn.ended", "turn.started"}, EventBody: true,
		Callbacks: []string{"approve", "create", "reply"},
	}
	for name, tc := range map[string]struct {
		stored *syncwire.PluginLink
		next   syncwire.PluginManifest
		want   *syncwire.PluginLink
	}{
		"only newly declared parts are turned on": {
			&syncwire.PluginLink{Events: map[string]bool{"turn.ended": false}, People: people}, full,
			&syncwire.PluginLink{
				Events: map[string]bool{"turn.ended": false, "turn.started": true},
				Can:    syncwire.PluginLinkCapabilities{Approve: true}, People: people,
			},
		},
		"no stored link gets the install defaults": {nil, full, &syncwire.PluginLink{
			Events: map[string]bool{"turn.ended": true, "turn.started": true}, IncludeBody: true,
			Can: syncwire.PluginLinkCapabilities{Reply: true, Approve: true},
		}},
		"a part no longer declared keeps the choice": {
			&syncwire.PluginLink{Events: map[string]bool{"turn.ended": true}, Can: syncwire.PluginLinkCapabilities{Reply: true}},
			syncwire.PluginManifest{Servers: stdioServers(), Events: []string{"turn.started"}},
			&syncwire.PluginLink{
				Events: map[string]bool{"turn.ended": true, "turn.started": true}, Can: syncwire.PluginLinkCapabilities{Reply: true},
			},
		},
		"nothing declared any more leaves the link alone": {
			&syncwire.PluginLink{Events: map[string]bool{"turn.ended": true}, People: people},
			syncwire.PluginManifest{Servers: stdioServers()},
			&syncwire.PluginLink{Events: map[string]bool{"turn.ended": true}, People: people},
		},
		"never declared": {nil, syncwire.PluginManifest{Servers: stdioServers()}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			cur, err := json.Marshal(syncwire.PluginPayload{
				Key: "demo-chart", Name: "Demo", Version: "1.0.0", Enabled: true, Manifest: oldManifest,
				Placement: pinnedPlacement, Link: tc.stored,
				Source: syncwire.PluginSourceRef{Type: syncwire.PluginSourceGit, URL: hubURL + "/demo.git"},
			})
			require.NoError(t, err)
			got, raw, err := buildUpdatedPluginPayload(context.Background(), string(cur), previewOf(tc.next), syncwire.PluginInstallRequest{})
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Link)
			var saved syncwire.PluginPayload
			require.NoError(t, json.Unmarshal([]byte(raw), &saved))
			assert.Equal(t, tc.want, saved.Link)
		})
	}
}

// 更新不替用户补新配置项的默认值；新版本没有工具服务时，工具设置一并清掉。
func TestUpdatedPluginPayload_ConfigAndToolModes(t *testing.T) {
	cur, err := json.Marshal(syncwire.PluginPayload{
		Key: "demo-chart", Name: "Demo", Version: "1.0.0", Enabled: true,
		Manifest: syncwire.PluginManifest{Servers: stdioServers(), Config: []syncwire.PluginConfigItem{{Key: "theme"}, {Key: "old"}}},
		Config:   map[string]string{"theme": "light", "old": "x"}, ToolModes: map[string]string{"render": "ask"},
		Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
		Source:    syncwire.PluginSourceRef{Type: syncwire.PluginSourceGit, URL: hubURL + "/demo.git"},
	})
	require.NoError(t, err)
	next := syncwire.PluginManifest{Config: []syncwire.PluginConfigItem{{Key: "theme", Default: "dark"}, {Key: "scale", Default: "2"}}}

	got, _, err := buildUpdatedPluginPayload(context.Background(), string(cur), previewOf(next), syncwire.PluginInstallRequest{})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"theme": "light"}, got.Config)
	assert.Empty(t, got.ToolModes)

	next.Servers = stdioServers()
	got, _, err = buildUpdatedPluginPayload(context.Background(), string(cur), previewOf(next), syncwire.PluginInstallRequest{})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"render": "ask"}, got.ToolModes)
}

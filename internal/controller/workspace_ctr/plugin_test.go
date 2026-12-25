package workspace_ctr_test

import (
	"net/http"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

func TestPluginsEndpoints_ListCreateUpdateDelete(t *testing.T) {
	stub := &stubWorkspaceSvc{
		plugins: []workspace_svc.PluginRowView{
			{
				SyncID:    "plug-1",
				Version:   12,
				UpdatedAt: 1700000000000,
				Payload: syncwire.PluginPayload{
					Key:     "github",
					Name:    "GitHub",
					Version: "1.0.0",
					Enabled: true,
					Source:  syncwire.PluginSourceRef{Type: syncwire.PluginSourceRemote, URL: "https://mcp.example/github"},
					Placement: syncwire.PluginPlacement{
						Mode: syncwire.PluginPlacementSession,
					},
				},
			},
		},
		pluginUIOwners: []workspace_svc.PluginUIOwnerView{{
			Claim: syncwire.PluginUIClaim{Placement: syncwire.PluginUIPlacementTag, Name: "quill"}, SyncID: "plug-1",
		}},
	}
	server := newWorkspaceTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	t.Run("GET /v1/workspace/plugins returns account plugins", func(t *testing.T) {
		resp := get(t, server.URL+"/v1/workspace/plugins", cookie.Value)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		var got struct {
			Plugins []struct {
				SyncID    string                 `json:"sync_id"`
				Version   int64                  `json:"version"`
				UpdatedAt int64                  `json:"updated_at"`
				Payload   syncwire.PluginPayload `json:"payload"`
			} `json:"plugins"`
			UIOwners []map[string]string `json:"ui_owners"`
		}
		testutils.DecodeEnvelope(t, resp, &got)
		require.Len(t, got.Plugins, 1)
		assert.Equal(t, "plug-1", got.Plugins[0].SyncID)
		assert.Equal(t, int64(12), got.Plugins[0].Version)
		assert.Equal(t, "github", got.Plugins[0].Payload.Key)
		assert.Equal(t, []map[string]string{{"placement": "tag", "name": "quill", "sync_id": "plug-1"}}, got.UIOwners)
	})

	t.Run("POST /v1/workspace/plugins forwards payload with session user id", func(t *testing.T) {
		resp := testutils.PostJSON(t, server.URL+"/v1/workspace/plugins", cookie.Value, csrf, `{
			"payload": {
				"key": "linear",
				"name": "Linear",
				"version": "1.0.0",
				"enabled": true,
				"source": {"type": "remote", "url": "https://mcp.linear.app"},
				"manifest": {},
				"placement": {"mode": "session"}
			}
		}`)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		var got struct {
			SyncID  string `json:"sync_id"`
			Version int64  `json:"version"`
		}
		testutils.DecodeEnvelope(t, resp, &got)
		assert.Equal(t, "plug-created", got.SyncID)
		require.Len(t, stub.pluginCreates, 1)
		assert.Equal(t, int64(7), stub.pluginCreates[0].UserID)
		assert.Equal(t, "linear", stub.pluginCreates[0].Payload.Key)
	})

	t.Run("POST /v1/workspace/plugins/update forwards partial patch and expected_version", func(t *testing.T) {
		resp := testutils.PostJSON(t, server.URL+"/v1/workspace/plugins/update", cookie.Value, csrf, `{
			"sync_id": "plug-1",
			"expected_version": 12,
			"enabled": false,
			"auto_grant": true,
			"excluded_agent_sync_ids": ["agent-1"]
		}`)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		require.Len(t, stub.pluginUpdates, 1)
		assert.Equal(t, int64(7), stub.pluginUpdates[0].UserID)
		assert.Equal(t, "plug-1", stub.pluginUpdates[0].SyncID)
		require.NotNil(t, stub.pluginUpdates[0].ExpectedVersion)
		assert.Equal(t, int64(12), *stub.pluginUpdates[0].ExpectedVersion)
		require.NotNil(t, stub.pluginUpdates[0].Enabled)
		assert.False(t, *stub.pluginUpdates[0].Enabled)
		require.NotNil(t, stub.pluginUpdates[0].AutoGrant)
		assert.True(t, *stub.pluginUpdates[0].AutoGrant)
		require.NotNil(t, stub.pluginUpdates[0].ExcludedAgentSyncIDs)
		assert.Equal(t, []string{"agent-1"}, *stub.pluginUpdates[0].ExcludedAgentSyncIDs)
	})

	t.Run("POST /v1/workspace/plugins/delete forwards sync_id", func(t *testing.T) {
		resp := testutils.PostJSON(t, server.URL+"/v1/workspace/plugins/delete", cookie.Value, csrf, `{"sync_id":"plug-1"}`)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, []string{"7:plug-1"}, stub.pluginDeletes)
	})
}

func TestPluginSourcesEndpoints_ListCreateDelete(t *testing.T) {
	stub := &stubWorkspaceSvc{
		pluginSources: []workspace_svc.PluginSourceRowView{
			{
				SyncID:    "src-1",
				Version:   8,
				UpdatedAt: 1700000000000,
				Payload:   syncwire.PluginSourcePayload{Name: "Team", URL: "https://example.com/index.json"},
			},
		},
	}
	server := newWorkspaceTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	resp := get(t, server.URL+"/v1/workspace/plugin-sources", cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	var got struct {
		Sources []struct {
			SyncID  string                       `json:"sync_id"`
			Version int64                        `json:"version"`
			Payload syncwire.PluginSourcePayload `json:"payload"`
		} `json:"sources"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	require.Len(t, got.Sources, 1)
	assert.Equal(t, "src-1", got.Sources[0].SyncID)
	assert.Equal(t, "Team", got.Sources[0].Payload.Name)

	resp = testutils.PostJSON(t, server.URL+"/v1/workspace/plugin-sources", cookie.Value, csrf, `{
		"name": "Acme",
		"url": "https://github.com/acme/extensions",
		"ref": "main"
	}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	require.Len(t, stub.pluginSourceCreates, 1)
	assert.Equal(t, int64(7), stub.pluginSourceCreates[0].UserID)
	assert.Equal(t, "Acme", stub.pluginSourceCreates[0].Name)

	resp = testutils.PostJSON(t, server.URL+"/v1/workspace/plugin-sources/delete", cookie.Value, csrf, `{"sync_id":"src-1"}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, []string{"7:src-1"}, stub.pluginSourceDeletes)
}

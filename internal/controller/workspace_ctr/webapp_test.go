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

func TestWebAppsEndpoints_ListAndDelete(t *testing.T) {
	stub := &stubWorkspaceSvc{
		webApps: []workspace_svc.WebAppRowView{
			{
				SyncID:    "web-1",
				Version:   9,
				UpdatedAt: 1700000000000,
				Payload: syncwire.WebAppPayload{
					Name:                 "Cost Calc",
					Icon:                 "calculator",
					HTML:                 "<h1>Cost</h1>",
					OriginConversationID: "conv-1",
				},
			},
		},
	}
	server := newWorkspaceTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	t.Run("GET /v1/workspace/web-apps returns synced web apps", func(t *testing.T) {
		resp := get(t, server.URL+"/v1/workspace/web-apps", cookie.Value)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		var got struct {
			WebApps []struct {
				SyncID    string                 `json:"sync_id"`
				Version   int64                  `json:"version"`
				UpdatedAt int64                  `json:"updated_at"`
				Payload   syncwire.WebAppPayload `json:"payload"`
			} `json:"web_apps"`
		}
		testutils.DecodeEnvelope(t, resp, &got)
		require.Len(t, got.WebApps, 1)
		assert.Equal(t, "web-1", got.WebApps[0].SyncID)
		assert.Equal(t, int64(9), got.WebApps[0].Version)
		assert.Equal(t, "Cost Calc", got.WebApps[0].Payload.Name)
		assert.Equal(t, "<h1>Cost</h1>", got.WebApps[0].Payload.HTML)
	})

	t.Run("POST /v1/workspace/web-apps/delete tombstones web app with CSRF", func(t *testing.T) {
		resp := testutils.PostJSON(t, server.URL+"/v1/workspace/web-apps/delete", cookie.Value, csrf, `{"sync_id":"web-1"}`)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		var got struct {
			SyncID  string `json:"sync_id"`
			Version int64  `json:"version"`
		}
		testutils.DecodeEnvelope(t, resp, &got)
		assert.Equal(t, "web-1", got.SyncID)
		assert.Equal(t, int64(21), got.Version)
		assert.Equal(t, []string{"web-1"}, stub.webAppDeletes)
	})
}

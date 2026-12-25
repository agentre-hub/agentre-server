package market_ctr_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/api"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/market_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

const testCookieName = "server_session"

type stubMarket struct {
	market_svc.MarketSvc
	snap       market_svc.Snapshot
	err        error
	sourceSnap market_svc.Snapshot
	sourceErr  error
	lastUserID int64
	lastSyncID string
	lastRefr   bool
}

func (s *stubMarket) OfficialCatalog(context.Context) (market_svc.Snapshot, error) {
	return s.snap, s.err
}

func (s *stubMarket) SourceCatalog(_ context.Context, userID int64, syncID string, refresh bool) (market_svc.Snapshot, error) {
	s.lastUserID = userID
	s.lastSyncID = syncID
	s.lastRefr = refresh
	return s.sourceSnap, s.sourceErr
}

func serve(t *testing.T, svc market_svc.MarketSvc) (*httptest.Server, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)

	market_svc.SetDefault(svc)
	t.Cleanup(func() { market_svc.SetDefault(nil) })
	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))

	tm := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{
		Cfg: &bootstrap.ServerConfig{},
	}).Router(context.Background(), tm.Router))
	server := httptest.NewServer(tm.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)

	sid, _, err := auth_svc.Default().StartSession(context.Background(), 7)
	require.NoError(t, err)
	return server, sid
}

func get(t *testing.T, url, sessionID string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	require.NoError(t, err)
	if sessionID != "" {
		req.AddCookie(&http.Cookie{Name: testCookieName, Value: sessionID})
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func readBody(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func TestOfficialCatalog_RequiresSessionAuth(t *testing.T) {
	server, _ := serve(t, &stubMarket{
		snap: market_svc.Snapshot{FetchedAt: 1700000000000},
	})

	resp := get(t, server.URL+"/v1/market/official", "")
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func TestOfficialCatalog_ReturnsCachedCatalogAndIgnoresUserURL(t *testing.T) {
	server, sid := serve(t, &stubMarket{
		snap: market_svc.Snapshot{
			Catalog: &market_svc.Catalog{
				FetchedAt: 1700000000000,
				Plugins: []market_svc.CatalogEntry{
					{ID: "github", Kind: "plugin", DisplayName: "GitHub", Path: "plugins/github"},
				},
			},
			FetchedAt: 1700000000000,
		},
	})

	resp := get(t, server.URL+"/v1/market/official?url=https://evil.example/index.json", sid)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	body := readBody(t, resp)
	data, ok := body["data"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, float64(1700000000000), data["fetchedAt"])
	_, hasError := data["error"]
	assert.False(t, hasError)
	cat, ok := data["catalog"].(map[string]any)
	require.True(t, ok)
	plugins, ok := cat["plugins"].([]any)
	require.True(t, ok)
	require.Len(t, plugins, 1)
}

func TestOfficialCatalog_NotConfiguredWhenUnwired(t *testing.T) {
	server, sid := serve(t, nil)

	resp := get(t, server.URL+"/v1/market/official", sid)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	body := readBody(t, resp)
	data, ok := body["data"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, market_svc.ErrorNotConfigured, data["error"])
	assert.Equal(t, float64(0), data["fetchedAt"])
}

func TestOfficialCatalog_InfraErrorFailsRequest(t *testing.T) {
	server, sid := serve(t, &stubMarket{err: errors.New("redis down")})

	resp := get(t, server.URL+"/v1/market/official", sid)
	assert.NotEqual(t, http.StatusOK, resp.StatusCode)
}

func TestSourceCatalog_RequiresSessionAuth(t *testing.T) {
	server, _ := serve(t, &stubMarket{})

	resp := get(t, server.URL+"/v1/market/sources/src-1", "")
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func TestSourceCatalog_ReturnsCatalogAndPassesRefreshAndIgnoresURL(t *testing.T) {
	stub := &stubMarket{
		sourceSnap: market_svc.Snapshot{
			Catalog: &market_svc.Catalog{
				Commit:    "abcdef1234567890abcdef1234567890abcdef12",
				FetchedAt: 1700000000000,
				Plugins: []market_svc.CatalogEntry{
					{ID: "acme", Kind: "plugin", DisplayName: "Acme", Path: "plugins/acme"},
				},
			},
			FetchedAt: 1700000000000,
		},
	}
	server, sid := serve(t, stub)

	resp := get(t, server.URL+"/v1/market/sources/src-1?refresh=1&url=https://evil.example/index.json", sid)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, int64(7), stub.lastUserID)
	assert.Equal(t, "src-1", stub.lastSyncID)
	assert.True(t, stub.lastRefr)

	body := readBody(t, resp)
	data, ok := body["data"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, float64(1700000000000), data["fetchedAt"])
	cat, ok := data["catalog"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "abcdef1234567890abcdef1234567890abcdef12", cat["commit"])
}

func TestSourceCatalog_NotFoundPropagates404(t *testing.T) {
	stub := &stubMarket{
		sourceErr: i18n.NewNotFoundError(context.Background(), code.OrgObjectNotFound),
	}
	server, sid := serve(t, stub)

	resp := get(t, server.URL+"/v1/market/sources/src-other", sid)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestSourceCatalog_ReturnsStableErrorCode(t *testing.T) {
	stub := &stubMarket{
		sourceSnap: market_svc.Snapshot{Error: market_svc.ErrorRefused},
	}
	server, sid := serve(t, stub)

	resp := get(t, server.URL+"/v1/market/sources/src-lan", sid)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body := readBody(t, resp)
	data, ok := body["data"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, market_svc.ErrorRefused, data["error"])
}

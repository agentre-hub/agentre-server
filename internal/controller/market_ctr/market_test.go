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
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/api"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/market_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

const testCookieName = "server_session"

type stubMarket struct {
	market_svc.MarketSvc
	snap market_svc.Snapshot
	err  error
}

func (s *stubMarket) OfficialCatalog(context.Context) (market_svc.Snapshot, error) {
	return s.snap, s.err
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

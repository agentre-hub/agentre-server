package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

type pluginUIStub struct {
	users []int64
	req   syncwire.PluginPreviewRequest
	err   error
}

func (s *pluginUIStub) Preview(_ context.Context, userID int64, req syncwire.PluginPreviewRequest) (*syncwire.PluginPreview, error) {
	s.users, s.req = append(s.users, userID), req
	if s.err != nil {
		return nil, s.err
	}
	return &syncwire.PluginPreview{Key: "demo", Name: "Demo", Version: "1.0.0"}, nil
}

const pluginPreviewBody = `{"sync_id":"p1","key":"demo","source":{"type":"git","url":"https://example.com/a.git"}}`

func newPluginUIRouter(t *testing.T, stub *pluginUIStub) *gin.Engine {
	t.Helper()
	testutils.Redis(t)
	prevAuth, prevPlugin := auth_svc.Default(), plugin_ui_svc.Default()
	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))
	plugin_ui_svc.SetDefault(stub)
	t.Cleanup(func() { auth_svc.SetDefault(prevAuth); plugin_ui_svc.SetDefault(prevPlugin) })
	return newScopeRouter(t)
}

// previewAsBrowser 以账号 8 的浏览器会话请求预览；withCSRF 为 false 时不带令牌。
func previewAsBrowser(t *testing.T, engine *gin.Engine, body string, withCSRF bool) *httptest.ResponseRecorder {
	t.Helper()
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), 8)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, syncwire.PathPluginPreview, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(&http.Cookie{Name: auth_svc.Default().CookieName(), Value: sid})
	if withCSRF {
		req.Header.Set("X-CSRF-Token", sess.CSRFToken)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

func TestRouter_PluginPreviewCallers(t *testing.T) {
	stub := &pluginUIStub{}
	engine := newPluginUIRouter(t, stub)
	device := func(kind string) string {
		return bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 4, Kind: kind})
	}
	version := versionStr(syncwire.ContractVersion)
	for name, tc := range map[string]struct {
		token   string
		version *string
		status  int
	}{
		"desktop":                     {device(device_entity.KindDesktop), version, http.StatusOK},
		"desktop without version":     {device(device_entity.KindDesktop), nil, http.StatusUpgradeRequired},
		"desktop of another version":  {device(device_entity.KindDesktop), versionStr(otherContractVersion), http.StatusUpgradeRequired},
		"agentred":                    {device(device_entity.KindAgentred), version, http.StatusForbidden},
		"cli":                         {device(device_entity.KindCLI), version, http.StatusForbidden},
		"personal token":              {patToken("read", "resources:write"), version, http.StatusUnauthorized},
		"no credential":               {"", version, http.StatusUnauthorized},
		"forbidden before versioning": {device(device_entity.KindAgentred), nil, http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			stub.users = nil
			w, body := serveVersion(engine, http.MethodPost, syncwire.PathPluginPreview, tc.token, pluginPreviewBody, tc.version)
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.status == http.StatusOK {
				assert.Equal(t, []int64{7}, stub.users)
				return
			}
			assert.Empty(t, stub.users)
			assert.Zero(t, body.reads, "被拒的请求不读正文")
		})
	}

	stub.users = nil
	w := previewAsBrowser(t, engine, pluginPreviewBody, true)
	require.Equal(t, http.StatusOK, w.Code, "浏览器会话不带同步版本："+w.Body.String())
	assert.Equal(t, []int64{8}, stub.users)
	assert.Equal(t, syncwire.PluginPreviewRequest{
		SyncID: "p1", Key: "demo", Source: syncwire.PluginSourceRef{Type: "git", URL: "https://example.com/a.git"},
	}, stub.req)
	assert.Equal(t, http.StatusForbidden, previewAsBrowser(t, engine, pluginPreviewBody, false).Code)
	assert.Len(t, stub.users, 1)
}

func TestRouter_PluginPreviewErrors(t *testing.T) {
	stub := &pluginUIStub{}
	engine := newPluginUIRouter(t, stub)
	envelope := func(w *httptest.ResponseRecorder) (out struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}) {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out), w.Body.String())
		return out
	}

	stub.err = &plugin_ui_svc.ManifestError{Problem: syncwire.PluginManifestProblem{Path: "plugin.json", Field: "name", Detail: "x"}}
	w := previewAsBrowser(t, engine, pluginPreviewBody, true)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	got := envelope(w)
	assert.Equal(t, code.PluginManifestInvalid, got.Code)
	assert.NotEmpty(t, got.Msg)
	assert.JSONEq(t, `{"path":"plugin.json","field":"name","detail":"x"}`, string(got.Data))

	stub.err = i18n.NewError(context.Background(), code.PluginSourceRefused)
	w = previewAsBrowser(t, engine, pluginPreviewBody, true)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, code.PluginSourceRefused, envelope(w).Code)
}

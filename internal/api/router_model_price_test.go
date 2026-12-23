package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cago-frame/cago/database/redis"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/model_price_svc"
)

// recordingPrices 只记下哪个方法被调到、以谁的账号。
type recordingPrices struct {
	model_price_svc.ModelPriceSvc
	calls []string
}

func (r *recordingPrices) List(_ context.Context, userID int64) ([]model_price_svc.PriceGroup, error) {
	r.calls = append(r.calls, "list")
	return nil, nil
}

func (r *recordingPrices) PreviewSeries(_ context.Context, in model_price_svc.PreviewInput) (*model_price_svc.SeriesPreview, error) {
	r.calls = append(r.calls, "preview "+in.ProviderKey+" "+in.Pattern+" "+in.Model)
	return &model_price_svc.SeriesPreview{}, nil
}

func (r *recordingPrices) Save(_ context.Context, in model_price_svc.SaveInput) error {
	r.calls = append(r.calls, "save "+in.Name)
	return nil
}

func (r *recordingPrices) Clear(_ context.Context, userID int64, providerKey, name string) error {
	r.calls = append(r.calls, "clear "+providerKey+" "+name)
	return nil
}

// 自定义单价的端点只给浏览器会话，写操作受 CSRF 校验：桌面端走同步，agentred、cli 设备与
// 个人令牌都进不来（规格 2026-12-22-token-usage「单价」「读取」）。
func TestRouter_ModelPricesAreForTheBrowserSessionOnly(t *testing.T) {
	h := newVersionHarness(t, 100)
	prices := &recordingPrices{}
	prev := model_price_svc.ModelPrice()
	model_price_svc.SetDefault(prices)
	t.Cleanup(func() { model_price_svc.SetDefault(prev) })
	prevAuth := auth_svc.Default()
	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))
	t.Cleanup(func() { auth_svc.SetDefault(prevAuth) })
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), 7)
	require.NoError(t, err)

	routes := []struct{ method, path, body, call string }{
		{http.MethodGet, "/v1/model-prices", "", "list"},
		{http.MethodGet, "/v1/model-prices/preview?provider_key=relay&pattern=gpt-*&model=gpt-6", "", "preview relay gpt-* gpt-6"},
		{http.MethodPut, "/v1/model-prices", `{"name":"gpt-6","input":1,"output":2}`, "save gpt-6"},
		{http.MethodDelete, "/v1/model-prices?provider_key=relay&name=gpt-%2A", "", "clear relay gpt-*"},
	}
	serve := func(method, path, body string, arrange func(*http.Request)) int {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(syncwire.HeaderContractVersion, syncwire.ContractVersion)
		arrange(req)
		w := httptest.NewRecorder()
		h.engine.ServeHTTP(w, req)
		return w.Code
	}
	browser := func(csrf bool) func(*http.Request) {
		return func(req *http.Request) {
			req.AddCookie(&http.Cookie{Name: session.CookieName, Value: sid})
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			if csrf {
				req.Header.Set("X-CSRF-Token", sess.CSRFToken)
			}
		}
	}
	bearer := func(token string) func(*http.Request) {
		return func(req *http.Request) { req.Header.Set("Authorization", "Bearer "+token) }
	}
	tokens := map[string]string{
		"desktop":        bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 4, Kind: device_entity.KindDesktop}),
		"agentred":       agentredToken(7, 9),
		"cli device":     bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 3, Kind: device_entity.KindCLI}),
		"personal token": patToken("read", "chat", "resources:write"),
	}
	for _, rt := range routes {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			prices.calls = nil
			for name, token := range tokens {
				assert.Equal(t, http.StatusUnauthorized, serve(rt.method, rt.path, rt.body, bearer(token)), name)
			}
			assert.Equal(t, http.StatusUnauthorized, serve(rt.method, rt.path, rt.body, func(*http.Request) {}))
			if rt.method != http.MethodGet {
				assert.Equal(t, http.StatusForbidden, serve(rt.method, rt.path, rt.body, browser(false)))
			}
			assert.Empty(t, prices.calls)
			assert.Equal(t, http.StatusOK, serve(rt.method, rt.path, rt.body, browser(true)))
			assert.Equal(t, []string{rt.call}, prices.calls)
		})
	}
}

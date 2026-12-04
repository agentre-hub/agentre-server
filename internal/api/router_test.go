package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// S6：凭据不再由签名密钥自证，公钥端点随之去除。
func TestRouter_PublicKeysEndpointIsGone(t *testing.T) {
	testMux := muxtest.NewTestMux()
	require.NoError(t, (&RouterDeps{Cfg: &bootstrap.ServerConfig{}}).Router(context.Background(), testMux.Router))
	recorder := httptest.NewRecorder()
	testMux.IRouter.(*gin.Engine).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/keys", nil))
	require.Equal(t, http.StatusNotFound, recorder.Code)
}

// S3：单模型写入端点必须绑进路由树才能被浏览器打到。未绑时 gin 对这三条路径一律
// 404（连鉴权中间件都不会跑）；绑了之后 SessionAuth 中间件会先接手，无会话 cookie
// 时应答 401，不再是「压根没有这条路由」的 404——这条区分正是这里要钉住的。
func TestRouter_ProviderModelEndpointsAreBound(t *testing.T) {
	testMux := muxtest.NewTestMux()
	require.NoError(t, (&RouterDeps{Cfg: &bootstrap.ServerConfig{}}).Router(context.Background(), testMux.Router))
	engine := testMux.IRouter.(*gin.Engine)

	cases := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/v1/engine/providers/anthropic-main/models"},
		{http.MethodPatch, "/v1/engine/providers/anthropic-main/models/sonnet"},
		{http.MethodDelete, "/v1/engine/providers/anthropic-main/models/sonnet"},
	}
	for _, c := range cases {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(c.method, c.path, nil))
		require.NotEqualf(t, http.StatusNotFound, recorder.Code, "%s %s must be bound in the route tree", c.method, c.path)
	}
}

// S3：控制台主机上没有 /fw/… 这条路由（转发在子域上，规格 2026-09-21-port-forward-subdomain
// 决策 13）。/fw/… 因此答一个普通 404——不落到 SPA 兜底的 200 + index.html（那样会是
// 一张 HTML 而状态码正常，决策 10 记过的同一类缺陷），也不先经过 SessionAuth（这条
// 地址不存在，不该先问「你是谁」）。
func TestRouter_PortForwardPathOnTheConsoleHostAnswersOrdinary404(t *testing.T) {
	testMux := muxtest.NewTestMux()
	require.NoError(t, (&RouterDeps{Cfg: &bootstrap.ServerConfig{}}).Router(context.Background(), testMux.Router))
	engine := testMux.IRouter.(*gin.Engine)
	// 正式启动时 web.MountSPA 把未命中的路径都交给网页。不装上它的话，没绑的路径本来就
	// 答 404，删掉 /fw 的路由这里也照样通过。
	engine.NoRoute(func(c *gin.Context) { c.String(http.StatusOK, "<!doctype html>") })

	for _, path := range []string{"/fw", "/fw/", "/fw/12/3000", "/fw/12/3000/assets/x.js"} {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equalf(t, http.StatusNotFound, recorder.Code, "GET %s must answer a plain 404", path)
	}
}

// 桌面代签 cli 子设备的路由必须绑进路由树，且挂在 bearer 鉴权之后：无凭据答 401，
// 而不是「压根没有这条路由」的 404。
func TestRouter_CLIChildDeviceEndpointIsBoundBehindBearerAuth(t *testing.T) {
	testMux := muxtest.NewTestMux()
	require.NoError(t, (&RouterDeps{Cfg: &bootstrap.ServerConfig{}}).Router(context.Background(), testMux.Router))
	recorder := httptest.NewRecorder()
	testMux.IRouter.(*gin.Engine).ServeHTTP(recorder,
		httptest.NewRequest(http.MethodPost, "/v1/devices/cli-children", nil))
	require.Equal(t, http.StatusUnauthorized, recorder.Code)
}

// 个人 token 自查端点必须绑进路由树，且挂在账号调用方鉴权之后：无凭据答 401，而不是 404。
func TestRouter_PersonalTokenSelfEndpointIsBoundBehindAccountAuth(t *testing.T) {
	testMux := muxtest.NewTestMux()
	require.NoError(t, (&RouterDeps{Cfg: &bootstrap.ServerConfig{}}).Router(context.Background(), testMux.Router))
	recorder := httptest.NewRecorder()
	testMux.IRouter.(*gin.Engine).ServeHTTP(recorder,
		httptest.NewRequest(http.MethodGet, "/v1/personal-tokens/self", nil))
	require.Equal(t, http.StatusUnauthorized, recorder.Code)
}

// 限流配额不是建路由时定死的：同一条 authorize 路由的配额来自运行设置，管理员在
// 后台改过之后，**同一条路由**的下一次请求就按新值算（规格 2026-12-03 决策 9）。
// 这里只建一次路由，中途只改运行设置。
func TestRouter_AuthorizePerIPQuotaFollowsRuntimeSettings(t *testing.T) {
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	prevSettings := runtimesettings.Current()
	t.Cleanup(func() { runtimesettings.Set(prevSettings) })
	// authorize 的处理链要服务端实现；配额内放行的请求走它，这里只关心限流放不放行。
	prevDevice := device_svc.Default()
	device_svc.SetDefault(authorizeStub{})
	t.Cleanup(func() { device_svc.SetDefault(prevDevice) })

	setQuota := func(n int64) {
		v := runtimesettings.Defaults()
		v.RateLimit.AuthorizePerIP = n
		runtimesettings.Set(v)
	}
	setQuota(2)

	testMux := muxtest.NewTestMux()
	require.NoError(t, (&RouterDeps{Cfg: &bootstrap.ServerConfig{}}).Router(context.Background(), testMux.Router))
	engine := testMux.IRouter.(*gin.Engine)
	authorize := func() int {
		req := httptest.NewRequest(http.MethodPost, "/v1/oauth/device/authorize",
			strings.NewReader(`{"device_kind":"desktop","fingerprint":"0123456789abcdef"}`))
		req.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, req)
		return recorder.Code
	}

	require.Equal(t, http.StatusOK, authorize())
	require.Equal(t, http.StatusOK, authorize())
	require.Equal(t, http.StatusTooManyRequests, authorize(), "配额 2，第三次必须被限流")

	setQuota(5)
	require.Equal(t, http.StatusOK, authorize(), "配额改成 5 之后立刻放行，路由没有重建")
}

// setRateLimits 把限流配额装进运行设置（路由每请求从这里读，规格 2026-12-03
// 决策 9），并把原值装回去——用例之间不互相污染。
func setRateLimits(t *testing.T, edit func(*runtimesettings.RateLimit)) {
	t.Helper()
	prev := runtimesettings.Current()
	t.Cleanup(func() { runtimesettings.Set(prev) })
	v := runtimesettings.Defaults()
	edit(&v.RateLimit)
	runtimesettings.Set(v)
}

// authorizeStub 只实现 authorize 那一个方法，其余交给嵌入的接口（不会被调到）。
type authorizeStub struct{ device_svc.DeviceSvc }

func (authorizeStub) Authorize(context.Context, device_svc.AuthorizeInput) (*device_svc.AuthorizeOutput, error) {
	return &device_svc.AuthorizeOutput{}, nil
}

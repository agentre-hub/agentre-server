package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/bootstrap"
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

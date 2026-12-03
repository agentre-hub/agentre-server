package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
)

// setTrustedProxies 装一份只有可信代理名单不同的运行设置，用完装回去。
//
// 名单是后台可改的运行设置（规格 2026-12-03「设置」·网络），不再是
// server.trusted_proxies 那份装配期配置。
func setTrustedProxies(t *testing.T, proxies []string) {
	t.Helper()
	prev := runtimesettings.Current()
	t.Cleanup(func() { runtimesettings.Set(prev) })
	v := runtimesettings.Defaults()
	v.TrustedProxies = proxies
	runtimesettings.Set(v)
}

// clientIPSeenBy 把「这次请求的来源 IP 是谁」这个判定摆到可观察的位置。
//
// 判定只有一处：ginctx.ClientIP。所有按 IP 归集的限流（middleware.byIP）、审计记录
// 与 /account 的会话清单都读它。探针路由由用例自己挂上去，被测的是**装配好的那台
// 引擎**，那正是生产上 cago 交给 Router 的那一台。
func clientIPSeenBy(t *testing.T, remoteAddr string, forwardedFor string) string {
	t.Helper()
	return probeClientIP(t, func(c *gin.Context) string { return ginctx.ClientIP(c) }, remoteAddr, forwardedFor)
}

// probeClientIP 挂一条回报 ipOf(c) 的探针路由，再从 remoteAddr 发一次请求。
func probeClientIP(t *testing.T, ipOf func(*gin.Context) string, remoteAddr string, forwardedFor string) string {
	t.Helper()
	testMux := muxtest.NewTestMux()
	require.NoError(t, (&RouterDeps{Cfg: &bootstrap.ServerConfig{}}).Router(context.Background(), testMux.Router))
	engine := testMux.IRouter.(*gin.Engine)
	engine.GET("/__client_ip", func(c *gin.Context) { c.String(http.StatusOK, ipOf(c)) })

	request := httptest.NewRequest(http.MethodGet, "/__client_ip", nil)
	request.RemoteAddr = remoteAddr
	if forwardedFor != "" {
		request.Header.Set("X-Forwarded-For", forwardedFor)
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusOK, recorder.Code)
	return recorder.Body.String()
}

// Given 没有声明可信代理（缺省）；When 一个请求自带 X-Forwarded-For；
// Then 来源 IP 仍然取实际连上来的那一端。
//
// 那个头是请求方自己填的：所有按 IP 的限流都按来源 IP 归集，采信它等于设备流
// authorize、GitHub OAuth、通行密钥登录的每分钟配额全部形同不存在——换一个 XFF
// 就是一个新的配额桶。
func TestRouter_NoTrustedProxyConfigured_ClientIPIgnoresForwardedFor(t *testing.T) {
	setTrustedProxies(t, nil)

	got := clientIPSeenBy(t, "198.51.100.7:41234", "1.2.3.4")

	assert.Equal(t, "198.51.100.7", got,
		"没有声明可信代理时，XFF 是请求方自己填的，不能拿它当来源 IP")
}

// Given 运行设置里声明了自己那一跳反代；When 请求确实来自那一跳、并带着它填的 XFF；
// Then 来源 IP 取 XFF —— 这条设置存在的理由：反代后面 RemoteAddr 恒为反代自己。
func TestRouter_TrustedProxyConfigured_ClientIPComesFromForwardedFor(t *testing.T) {
	setTrustedProxies(t, []string{"198.51.100.0/24"})

	got := clientIPSeenBy(t, "198.51.100.7:41234", "1.2.3.4")

	assert.Equal(t, "1.2.3.4", got, "来自可信代理的 XFF 就是来源 IP")
}

// Given 声明了一跳可信代理；When 请求绕过它直连；Then XFF 不算。
//
// 这一条与上一条成对：只有上一条时，一个「把所有代理都信了」的实现照样绿。
func TestRouter_TrustedProxyConfigured_DirectRequestStillIgnoresForwardedFor(t *testing.T) {
	setTrustedProxies(t, []string{"198.51.100.0/24"})

	got := clientIPSeenBy(t, "203.0.113.9:41234", "1.2.3.4")

	assert.Equal(t, "203.0.113.9", got, "没经过可信代理的请求，它的 XFF 不作数")
}

// Given 运行设置里声明了可信代理；When 改完名单的下一次请求就到了；
// Then 新的名单立即生效，不用重启也不用重建路由。
//
// 后台改设置要求「保存后 10 秒内所有副本生效」：装配时定死的名单做不到这一点。
func TestRouter_TrustedProxyListChanged_AppliesToTheNextRequest(t *testing.T) {
	setTrustedProxies(t, nil)

	assert.Equal(t, "198.51.100.7", clientIPSeenBy(t, "198.51.100.7:41234", "1.2.3.4"))

	setTrustedProxies(t, []string{"198.51.100.0/24"})

	assert.Equal(t, "1.2.3.4", clientIPSeenBy(t, "198.51.100.7:41234", "1.2.3.4"))
}

// Given 运行设置里声明了可信代理；When 有人去读 gin 自己的 c.ClientIP()；
// Then 它仍然只答对端地址 —— gin 那套装配期代理信任已经关掉，来源 IP 只有
// ginctx.ClientIP 一个判定。
//
// 少了这一条，gin 的全局设置与运行设置会各说各话：一处以为可信、另一处以为不可信，
// 而两边都没有编译错误。
func TestRouter_GinOwnClientIPNeverTrustsForwardedFor(t *testing.T) {
	setTrustedProxies(t, []string{"198.51.100.0/24"})

	got := probeClientIP(t, func(c *gin.Context) string { return c.ClientIP() },
		"198.51.100.7:41234", "1.2.3.4")

	assert.Equal(t, "198.51.100.7", got, "gin 自己不再采信任何 XFF")
}

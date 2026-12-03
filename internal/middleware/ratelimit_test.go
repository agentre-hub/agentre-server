package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// stubTaker 顶替限流器，让这一层的判定逻辑不需要任何 Redis 就能测。
// 被测的是「拿到某种结果之后放行还是拒绝」，不是 Redis 上怎么计数。
type stubTaker struct {
	err    error
	called int
}

func (s *stubTaker) Take(context.Context, string) (func() error, error) {
	s.called++
	return func() error { return nil }, s.err
}

// fixedTaker / fixedQuota 让那些只关心判定逻辑的用例不必在意配额从哪儿来。
func fixedTaker(taker periodTaker) func(int64) periodTaker {
	return func(int64) periodTaker { return taker }
}

func fixedQuota(n int64) func() int64 { return func() int64 { return n } }

func runLimited(t *testing.T, taker periodTaker) *httptest.ResponseRecorder {
	t.Helper()
	r := gin.New()
	r.GET("/x", perKeyLimitWith(fixedTaker(taker), fixedQuota(0), byIP),
		func(c *gin.Context) { c.String(http.StatusOK, "reached") })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
	return w
}

func TestPerKeyLimit_UnderQuotaReachesTheHandler(t *testing.T) {
	w := runLimited(t, &stubTaker{err: nil})

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "reached", w.Body.String())
}

func TestPerKeyLimit_OverQuotaRejectsWithRetryAfter(t *testing.T) {
	over := httputils.NewError(http.StatusTooManyRequests, -1, "60秒内产生了太多请求")

	w := runLimited(t, &stubTaker{err: over})

	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.Equal(t, "60", w.Header().Get("Retry-After"), "429 必须带 Retry-After，客户端要靠它退避")
	assert.NotContains(t, w.Body.String(), "reached")
}

// 这一条是这次换实现最容易翻掉的地方，也是原来完全没有测试守着的地方。
//
// 限流是防滥用不是鉴权：Redis 抖一下不该把正常用户挡在门外。cago 的 PeriodLimit
// 把「被限流」和「Redis 故障」都从 Take 的 error 返回，两者只差一个 *httputils.Error
// 的 Status——判错一次，Redis 一断线整条限流路径就从 fail-open 变成全站 429。
func TestPerKeyLimit_RedisFailureFailsOpen(t *testing.T) {
	w := runLimited(t, &stubTaker{err: errors.New("dial tcp 127.0.0.1:6379: connect: connection refused")})

	assert.Equal(t, http.StatusOK, w.Code, "Redis 故障必须放行")
	assert.Equal(t, "reached", w.Body.String())
	assert.Empty(t, w.Header().Get("Retry-After"))
}

// 非 429 的 *httputils.Error 同样属于「判不出来」，一并放行。
func TestPerKeyLimit_NonRateLimitHTTPErrorFailsOpen(t *testing.T) {
	w := runLimited(t, &stubTaker{err: httputils.NewError(http.StatusInternalServerError, -1, "boom")})

	assert.Equal(t, http.StatusOK, w.Code)
}

// 不受这道限流管辖的请求根本不该去问限流器——按账号那道在没登录时就是这种情况，
// 多问一次就是白白往 Redis 上写一条计数。
func TestPerKeyLimit_OutOfScopeRequestNeverConsultsTheLimiter(t *testing.T) {
	taker := &stubTaker{}
	r := gin.New()
	r.GET("/x", perKeyLimitWith(fixedTaker(taker), fixedQuota(0), func(*gin.Context) (string, bool) { return "", false }),
		func(c *gin.Context) { c.String(http.StatusOK, "reached") })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))

	require.Equal(t, http.StatusOK, w.Code)
	assert.Zero(t, taker.called, "不管辖就不该问限流器")
}

// 配额是**每请求**从运行设置读的，不是建中间件时定死的：一条已经挂到路由上的限流
// 中间件，在同一个计数窗口中途换了配额就按新值算，不需要重建路由（规格 2026-12-03
// 决策 9）。这条用例走的是生产那条链路——真的 cago PeriodLimit + 真的 Redis 计数。
func TestPerKeyLimit_QuotaFollowsRuntimeSettingsWithoutRebuilding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	prev := runtimesettings.Current()
	t.Cleanup(func() { runtimesettings.Set(prev) })

	setQuota := func(n int64) {
		v := runtimesettings.Defaults()
		v.RateLimit.AuthorizePerIP = n
		runtimesettings.Set(v)
	}
	setQuota(2)

	r := gin.New()
	r.GET("/x",
		AuthorizePerIPLimit(func() int64 { return runtimesettings.Current().RateLimit.AuthorizePerIP }),
		func(c *gin.Context) { c.String(http.StatusOK, "reached") })
	call := func() int {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
		return w.Code
	}

	require.Equal(t, http.StatusOK, call())
	require.Equal(t, http.StatusOK, call())
	require.Equal(t, http.StatusTooManyRequests, call(), "配额 2，同一窗口里的第三次必须被限流")

	// 窗口没换、中间件没重建，只改了配额。
	setQuota(5)
	for i := 0; i < 3; i++ {
		require.Equalf(t, http.StatusOK, call(), "配额改成 5 之后的第 %d 次仍应放行", i+1)
	}
	require.Equal(t, http.StatusTooManyRequests, call(), "改成 5 之后第六次仍要限流")
}

package portforward_ctr

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
)

// setPortForwardDomain 改一次运行设置里的转发域，用例结束时还原。
func setPortForwardDomain(t *testing.T, domain string) {
	t.Helper()
	prev := runtimesettings.Current()
	t.Cleanup(func() { runtimesettings.Set(prev) })
	v := prev
	v.PortForwardDomain = domain
	runtimesettings.Set(v)
}

// dispatchStatus 把请求交给 Host.Dispatch：被接走时 links/sessions 未装配，答 503；
// 放行时落到控制台兜底，答 204。
func dispatchStatus(t *testing.T, h *Host, host string) int {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(h.Dispatch)
	engine.NoRoute(func(c *gin.Context) { c.Status(http.StatusNoContent) })
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = host
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec.Code
}

func newDispatchHost() *Host {
	return NewHost(New(stubDevices{}, stubPresence{}, nil), nil, nil,
		HostConfig{PublicURL: "https://console.test"})
}

// 转发域改了以后，旧域名不再被接走，新域名从下一个请求开始生效。
func TestHostDispatch_GivenDomainChanges_ThenOldDomainIsNoLongerIntercepted(t *testing.T) {
	setPortForwardDomain(t, "fw.old.example")
	h := newDispatchHost()
	assert.Equal(t, http.StatusServiceUnavailable, dispatchStatus(t, h, "abcdefghijkl.fw.old.example"))

	setPortForwardDomain(t, "FW.New.Example.")
	assert.Equal(t, http.StatusNoContent, dispatchStatus(t, h, "abcdefghijkl.fw.old.example"))
	assert.Equal(t, http.StatusServiceUnavailable, dispatchStatus(t, h, "abcdefghijkl.fw.new.example"))
}

// 空串 = 这个部署不提供转发：任何 Host 都不拦，全部交给控制台。
func TestHostDispatch_GivenEmptyDomain_ThenNothingIsIntercepted(t *testing.T) {
	setPortForwardDomain(t, "")
	h := newDispatchHost()

	assert.Equal(t, http.StatusNoContent, dispatchStatus(t, h, "abcdefghijkl.fw.example"))
}

// 同段写法下网关把 *.<父域> 整个送进来：控制台照常放行，转发前缀接走，其余名字答 404，
// 不在一个没人用的名字上打开控制台。
func TestHostDispatch_GivenSameLabelPattern_ThenOnlyTheConsoleHostPasses(t *testing.T) {
	setPortForwardDomain(t, "*-fw.test")
	h := newDispatchHost()
	assert.Equal(t, http.StatusNoContent, dispatchStatus(t, h, "console.test"))
	assert.Equal(t, http.StatusServiceUnavailable, dispatchStatus(t, h, "abcdefghijkl-fw.test"))
	assert.Equal(t, http.StatusServiceUnavailable, dispatchStatus(t, h, "other.test"))
}

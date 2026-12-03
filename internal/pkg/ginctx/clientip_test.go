package ginctx

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
)

// newRequestCtx 造一次从 remoteAddr 连上来的请求；X-Forwarded-For 按行给，模拟反代
// 追加头而不是重写头时出现的多行。
func newRequestCtx(remoteAddr string, forwardedFor ...string) *gin.Context {
	gin.SetMode(gin.TestMode)
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.RemoteAddr = remoteAddr
	for _, line := range forwardedFor {
		request.Header.Add("X-Forwarded-For", line)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = request
	return c
}

// setTrustedProxies 装一份只有可信代理名单不同的运行设置，用完装回去。
func setTrustedProxies(t *testing.T, proxies []string) {
	t.Helper()
	prev := runtimesettings.Current()
	t.Cleanup(func() { runtimesettings.Set(prev) })
	v := runtimesettings.Defaults()
	v.TrustedProxies = proxies
	runtimesettings.Set(v)
}

// 来源 IP 是限流配额、审计记录与会话清单共用的一个事实，判定只能有这一处。
//
// 采信 X-Forwarded-For 的前提是它由我们信得过的那一跳写的：对端地址不在名单里时，
// 那个头完全是请求方自己填的，取它等于给每一道按 IP 的配额开一个换头就重开的桶。
// 在名单里时才从右往左走——最右边是最近一跳填的，左边那些它只是照抄请求方给的内容。
func TestClientIP(t *testing.T) {
	tests := []struct {
		name         string
		trusted      []string
		peer         string
		forwardedFor []string
		want         string
	}{
		{
			name:         "given no trusted proxy when the request carries xff then the peer wins",
			peer:         "198.51.100.7:41234",
			forwardedFor: []string{"1.2.3.4"},
			want:         "198.51.100.7",
		},
		{
			name:         "given a trusted proxy list not containing the peer when xff is spoofed then the peer wins",
			trusted:      []string{"10.42.0.0/16"},
			peer:         "198.51.100.7:41234",
			forwardedFor: []string{"1.2.3.4"},
			want:         "198.51.100.7",
		},
		{
			name:         "given a trusted peer when xff holds one untrusted hop then that hop wins",
			trusted:      []string{"198.51.100.1"},
			peer:         "198.51.100.1:41234",
			forwardedFor: []string{"1.2.3.4, 203.0.113.9"},
			want:         "203.0.113.9",
		},
		{
			name:         "given a chain of trusted proxies when xff is walked then they are skipped",
			trusted:      []string{"10.0.0.0/8"},
			peer:         "10.0.0.1:41234",
			forwardedFor: []string{"203.0.113.9, 10.0.0.2, 10.0.0.3"},
			want:         "203.0.113.9",
		},
		{
			name:         "given a trusted peer when every xff entry is trusted then the peer wins",
			trusted:      []string{"10.0.0.0/8"},
			peer:         "10.0.0.1:41234",
			forwardedFor: []string{"10.1.2.3, 10.0.0.2"},
			want:         "10.0.0.1",
		},
		{
			name:         "given a trusted peer when xff has an invalid entry then it is skipped",
			trusted:      []string{"198.51.100.1"},
			peer:         "198.51.100.1:41234",
			forwardedFor: []string{"203.0.113.9, not-an-ip"},
			want:         "203.0.113.9",
		},
		{
			name:    "given a trusted peer when xff is empty then the peer wins",
			trusted: []string{"198.51.100.1"},
			peer:    "198.51.100.1:41234",
			want:    "198.51.100.1",
		},
		{
			name:         "given a trusted peer when xff is entirely invalid then the peer wins",
			trusted:      []string{"198.51.100.1"},
			peer:         "198.51.100.1:41234",
			forwardedFor: []string{"not-an-ip, still-not-an-ip"},
			want:         "198.51.100.1",
		},
		{
			name:         "given xff spread over several header lines when walked then lines are read right to left",
			trusted:      []string{"198.51.100.1"},
			peer:         "198.51.100.1:41234",
			forwardedFor: []string{"1.2.3.4, 198.51.100.9", "203.0.113.9"},
			want:         "203.0.113.9",
		},
		{
			name:         "given an ipv6 trusted proxy when xff holds an untrusted ipv6 hop then that hop wins",
			trusted:      []string{"2001:db8::/32"},
			peer:         "[2001:db8::1]:41234",
			forwardedFor: []string{"2001:db8:ffff::7, 2606:4700::1"},
			want:         "2606:4700::1",
		},
		{
			name:         "given an ipv6 trusted proxy when xff is spoofed from an untrusted peer then the peer wins",
			trusted:      []string{"2001:db8::/32"},
			peer:         "[2001:db9::1]:41234",
			forwardedFor: []string{"2606:4700::1"},
			want:         "2001:db9::1",
		},
		{
			name:         "given an ipv4-mapped peer when the trusted list names it as ipv4 then it is trusted",
			trusted:      []string{"198.51.100.0/24"},
			peer:         "[::ffff:198.51.100.7]:41234",
			forwardedFor: []string{"1.2.3.4"},
			want:         "1.2.3.4",
		},
		{
			name:    "given no port in remote addr when there is no peer then the result is empty",
			trusted: []string{"198.51.100.0/24"},
			peer:    "",
			want:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setTrustedProxies(t, tt.trusted)

			got := ClientIP(newRequestCtx(tt.peer, tt.forwardedFor...))

			assert.Equal(t, tt.want, got)
		})
	}
}

// 名单是后台可改的运行设置（规格 2026-12-03「设置」），因此不能像 gin 的
// SetTrustedProxies 那样在装配时定死：改完的下一次请求就要按新名单判定。
func TestClientIP_GivenTheSettingsChanged_ThenTheNextCallUsesTheNewList(t *testing.T) {
	c := newRequestCtx("198.51.100.1:41234", "203.0.113.9")

	setTrustedProxies(t, nil)
	assert.Equal(t, "198.51.100.1", ClientIP(c), "还没声明可信代理时，XFF 不算")

	setTrustedProxies(t, []string{"198.51.100.1"})
	assert.Equal(t, "203.0.113.9", ClientIP(c), "声明之后，下一请求就采信这一跳转发的地址")
}

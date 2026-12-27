package ginctx

import (
	"net/netip"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
)

// RequestHost 取这次请求浏览器所用的访问主机（可能带端口）。
//
// 与 ClientIP 同一条可信代理判据：对端不在名单里时 X-Forwarded-Host 只是请求方自己填的一句
// 话，不采信；在名单里时取最右边那个值（最近一跳代理写下的），整条头不可用就退回请求自己的
// Host。
func RequestHost(c *gin.Context) string {
	peer, err := netip.ParseAddr(c.RemoteIP())
	if err != nil || !inPrefixes(trustedPrefixes(runtimesettings.Current().TrustedProxies), peer.Unmap()) {
		return c.Request.Host
	}
	lines := c.Request.Header.Values("X-Forwarded-Host")
	for i := len(lines) - 1; i >= 0; i-- {
		items := strings.Split(lines[i], ",")
		for j := len(items) - 1; j >= 0; j-- {
			if item := strings.TrimSpace(items[j]); item != "" {
				return item
			}
		}
	}
	return c.Request.Host
}

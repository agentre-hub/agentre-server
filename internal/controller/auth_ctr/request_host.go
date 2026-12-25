package auth_ctr

import (
	"net/netip"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
)

// requestHost 取这次请求浏览器所用的访问主机（可能带端口）。
//
// 与 ginctx.ClientIP 同一条可信代理判据：对端不在运行设置的可信代理名单里时，
// X-Forwarded-Host 只是请求方自己填的一句话，不采信；在名单里时取最右边那个值
// （最近一跳代理写下的），整条头不可用就退回请求自己的 Host。
func requestHost(c *gin.Context) string {
	host := c.Request.Host
	proxies := runtimesettings.Current().TrustedProxies
	if len(proxies) == 0 {
		return host
	}
	peer, err := netip.ParseAddr(c.RemoteIP())
	if err != nil || !peerTrusted(proxies, peer.Unmap()) {
		return host
	}
	if forwarded := rightmostHeaderValue(c.Request.Header.Values("X-Forwarded-Host")); forwarded != "" {
		return forwarded
	}
	return host
}

func peerTrusted(list []string, addr netip.Addr) bool {
	for _, item := range list {
		item = strings.TrimSpace(item)
		if prefix, err := netip.ParsePrefix(item); err == nil {
			if prefix.Masked().Contains(addr) {
				return true
			}
			continue
		}
		if a, err := netip.ParseAddr(item); err == nil && a.Unmap() == addr {
			return true
		}
	}
	return false
}

func rightmostHeaderValue(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		items := strings.Split(lines[i], ",")
		for j := len(items) - 1; j >= 0; j-- {
			if item := strings.TrimSpace(items[j]); item != "" {
				return item
			}
		}
	}
	return ""
}

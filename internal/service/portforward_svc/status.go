package portforward_svc

import (
	"net"
	"net/netip"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// Status 是控制台看到的端口转发状态：Enabled 表示这个部署设置了转发域；SameSite 表示
// 转发域与这次请求的访问主机属于同一个可注册域名（eTLD+1）。
type Status struct {
	Enabled  bool
	SameSite bool
}

// StatusForHost 按当前运行设置里的转发域与这次请求的访问主机算出控制台状态。
func StatusForHost(requestHost string) Status {
	domain := PortForwardDomain()
	if domain == "" {
		return Status{}
	}
	return Status{Enabled: true, SameSite: sameSite(domain, requestHost)}
}

func sameSite(domain, requestHost string) bool {
	a := normalizeHost(domain)
	b := normalizeHost(requestHost)
	if a == "" || b == "" {
		return false
	}
	if isIP(a) || isIP(b) {
		return false
	}
	// localhost 没有可注册域名，与 *.localhost 也不同站：浏览器不收内嵌页面写的 cookie。
	aSite, err := publicsuffix.EffectiveTLDPlusOne(a)
	if err != nil {
		return false
	}
	bSite, err := publicsuffix.EffectiveTLDPlusOne(b)
	if err != nil {
		return false
	}
	return aSite == bSite
}

func normalizeHost(hostport string) string {
	host := strings.TrimSpace(hostport)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(host)
	host = strings.TrimSuffix(host, ".")
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	return host
}

func isIP(host string) bool {
	_, err := netip.ParseAddr(host)
	return err == nil
}

package portforward_svc

import (
	"net"
	"strings"

	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
)

// 转发域有两种写法：
//
//   - "fw.example.com"：标签单独占一段，地址是 <标签>.fw.example.com，要一张
//     *.fw.example.com 的证书；
//   - "*-fw.example.com"：标签与后缀同在一段，地址是 <标签>-fw.example.com，一张
//     *.example.com 的证书就能覆盖。
//
// 标签是端口转发前缀或分享标签。拼地址（ForwardHostname）与认地址（ForwardLabel）只在
// 这里各写一次。

// PortForwardDomain 返回此刻生效的转发域：运行设置里的 network.port_forward_domain，
// 小写、去掉结尾的点。空串表示这个部署不提供端口转发。
func PortForwardDomain() string {
	return strings.TrimSuffix(strings.ToLower(runtimesettings.Current().PortForwardDomain), ".")
}

// ForwardHostname 拼出一个标签的主机名（不带端口）；没有设置转发域时是空串。
func ForwardHostname(label string) string {
	domain := PortForwardDomain()
	if domain == "" {
		return ""
	}
	if suffix, ok := strings.CutPrefix(domain, "*"); ok {
		return label + suffix
	}
	return label + "." + domain
}

// ForwardLabel 判一个 Host 是不是归转发域管，是的话交回它的标签。端口忽略、大小写不敏感。
//
// 归转发域管但不成标签的（转发域本身、多段标签）交回空标签，由调用方答 404——它们不该
// 掉回控制台。同段写法下网关把 *.<父域> 整个送进来，所以父域下除控制台自己
// （consoleHost）以外的名字也都归这里。
func ForwardLabel(hostport, consoleHost string) (string, bool) {
	domain := PortForwardDomain()
	if domain == "" {
		return "", false
	}
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")

	suffix, sameLabel := strings.CutPrefix(domain, "*")
	if !sameLabel {
		label, ok := strings.CutSuffix(host, "."+domain)
		if !ok {
			return "", host == domain
		}
		return label, true
	}
	_, parent, _ := strings.Cut(suffix, ".")
	if host == strings.ToLower(consoleHost) || !strings.HasSuffix(host, "."+parent) {
		return "", false
	}
	if label, ok := strings.CutSuffix(host, suffix); ok && !strings.Contains(label, ".") {
		return label, true
	}
	return "", true
}

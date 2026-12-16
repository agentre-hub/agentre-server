package git_repo_svc

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	upstreamAuthUsername = "x-access-token"
	maxSyncDetailBytes   = 512
)

var (
	// ErrInvalidUpstreamURL 表示上游地址格式不合法（非 HTTPS、含 userinfo 或控制字符等）。
	ErrInvalidUpstreamURL = errors.New("invalid upstream url")
	// ErrPrivateUpstreamBlocked 表示上游地址解析到了环回、私网、链路本地或元数据地址。
	ErrPrivateUpstreamBlocked = errors.New("private upstream address blocked")

	authHeaderPattern = regexp.MustCompile(`(?i)Authorization:\s*\S+(?:\s+\S+)?`)

	blockedUpstreamPrefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),   // RFC 6598 CGNAT
		netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
		netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
		netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
		netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
		netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
		netip.MustParsePrefix("240.0.0.0/4"),     // reserved / broadcast
		netip.MustParsePrefix("100::/64"),        // discard-only IPv6
		netip.MustParsePrefix("2001:db8::/32"),   // documentation IPv6
		netip.MustParsePrefix("64:ff9b::/96"),    // RFC 6052 well-known NAT64
		netip.MustParsePrefix("64:ff9b:1::/48"),  // RFC 8215 local-use NAT64
		netip.MustParsePrefix("2002::/16"),       // RFC 3056 6to4
		netip.MustParsePrefix("::/96"),           // RFC 4291 IPv4-compatible IPv6
	}
)

// LookupIPFunc 解析主机名到 IP 列表；默认使用 net.DefaultResolver.LookupIPAddr。
type LookupIPFunc func(ctx context.Context, host string) ([]net.IPAddr, error)

type pinnedUpstream struct {
	URL  string
	Host string
	Port string
	IPs  []netip.Addr
}

func (p pinnedUpstream) curloptResolve() string {
	parts := make([]string, 0, len(p.IPs))
	for _, ip := range p.IPs {
		ipStr := ip.String()
		if ip.Is6() {
			ipStr = "[" + ipStr + "]"
		}
		parts = append(parts, ipStr)
	}
	return fmt.Sprintf("%s:%s:%s", p.Host, p.Port, strings.Join(parts, ","))
}

type gitConfigPair struct {
	Key   string
	Value string
}

// gitEnv 生成用于访问该上游的隔离环境，通过 http.followRedirects=false 与
// http.curloptResolve 钉住本次 DNS 解析结果，避免重定向与 DNS 重绑定绕过私网校验。
func (p pinnedUpstream) gitEnv(extraConfigs []gitConfigPair) []string {
	configs := make([]gitConfigPair, 0, 2+len(extraConfigs))
	configs = append(configs,
		gitConfigPair{Key: "http.followRedirects", Value: "false"},
		gitConfigPair{Key: "http.curloptResolve", Value: p.curloptResolve()},
	)
	configs = append(configs, extraConfigs...)

	env := cleanGitEnv()
	env = append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(configs)))
	for i, kv := range configs {
		env = append(env,
			fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, kv.Key),
			fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, kv.Value),
		)
	}
	return env
}

// validateAndPinUpstreamURL 校验上游仓库地址：仅允许 HTTPS、禁止 userinfo 与控制字符、
// 允许自定义端口，并在 DNS 解析后拒绝环回、链路本地、私网与云元数据地址（除非配置放行）。
func validateAndPinUpstreamURL(
	ctx context.Context,
	rawURL string,
	allowPrivate bool,
	lookup LookupIPFunc,
) (pinnedUpstream, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" || strings.ContainsAny(rawURL, "\x00\r\n\t ") {
		return pinnedUpstream{}, ErrInvalidUpstreamURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return pinnedUpstream{}, ErrInvalidUpstreamURL
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return pinnedUpstream{}, ErrInvalidUpstreamURL
	}
	if u.User != nil {
		return pinnedUpstream{}, ErrInvalidUpstreamURL
	}
	if u.Fragment != "" {
		return pinnedUpstream{}, ErrInvalidUpstreamURL
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return pinnedUpstream{}, ErrInvalidUpstreamURL
	}
	port := u.Port()
	if port == "" {
		port = "443"
	} else {
		pNum, pErr := strconv.Atoi(port)
		if pErr != nil || pNum < 1 || pNum > 65535 {
			return pinnedUpstream{}, ErrInvalidUpstreamURL
		}
	}

	var addrs []netip.Addr
	if literal, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{literal.Unmap()}
	} else {
		if lookup == nil {
			lookup = net.DefaultResolver.LookupIPAddr
		}
		ips, err := lookup(ctx, host)
		if err != nil {
			return pinnedUpstream{}, fmt.Errorf("resolve upstream host: %w", err)
		}
		if len(ips) == 0 {
			return pinnedUpstream{}, errors.New("resolve upstream host: no addresses found")
		}
		addrs = make([]netip.Addr, 0, len(ips))
		for _, ipAddr := range ips {
			if addr, ok := netip.AddrFromSlice(ipAddr.IP); ok {
				addrs = append(addrs, addr.Unmap())
			}
		}
		if len(addrs) == 0 {
			return pinnedUpstream{}, ErrInvalidUpstreamURL
		}
	}

	if !allowPrivate {
		for _, addr := range addrs {
			if isBlockedUpstreamAddr(addr) {
				return pinnedUpstream{}, ErrPrivateUpstreamBlocked
			}
		}
	}

	return pinnedUpstream{
		URL:  u.String(),
		Host: host,
		Port: port,
		IPs:  addrs,
	}, nil
}

func isBlockedUpstreamAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() {
		return true
	}
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		addr.IsInterfaceLocalMulticast() {
		return true
	}
	for _, prefix := range blockedUpstreamPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// sameUpstreamHost 比较两个上游地址是否指向同一个 host:port（忽略大小写与默认 443 端口）。
func sameUpstreamHost(a, b string) bool {
	ha, pa, okA := normalizedHostPort(a)
	hb, pb, okB := normalizedHostPort(b)
	return okA && okB && ha == hb && pa == pb
}

func normalizedHostPort(raw string) (host, port string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return "", "", false
	}
	port = u.Port()
	if port == "" {
		port = "443"
	}
	return strings.ToLower(u.Hostname()), port, true
}

// scrubUpstreamDetail 清除可能残留的令牌明文、Base64 凭据与 Authorization 头，并限制长度。
func scrubUpstreamDetail(detail, token string) string {
	detail = strings.TrimSpace(detail)
	if detail == "" {
		return ""
	}
	if token != "" {
		detail = strings.ReplaceAll(detail, token, "[REDACTED]")
		b1 := base64.StdEncoding.EncodeToString([]byte(upstreamAuthUsername + ":" + token))
		detail = strings.ReplaceAll(detail, b1, "[REDACTED]")
		b2 := base64.StdEncoding.EncodeToString([]byte(":" + token))
		detail = strings.ReplaceAll(detail, b2, "[REDACTED]")
	}
	detail = authHeaderPattern.ReplaceAllString(detail, "Authorization: [REDACTED]")
	if len(detail) > maxSyncDetailBytes {
		// 按字符边界截断：落在多字节字符中间会产出非法 UTF-8，utf8mb4 列在严格模式下拒写整条状态。
		cut := maxSyncDetailBytes
		for cut > 0 && !utf8.RuneStart(detail[cut]) {
			cut--
		}
		detail = detail[:cut]
	}
	return detail
}

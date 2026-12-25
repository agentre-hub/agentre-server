// Package safefetch 让服务端访问用户给出的地址时碰不到自己的内网：地址只能是不含账号
// 信息的 HTTPS，解析出的每个 IP 都要是公网地址，并且只连接核对过的那个 IP。
package safefetch

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

var (
	// ErrInvalidURL 表示地址格式不被接受（非 HTTPS、含 userinfo 或控制字符等）。
	ErrInvalidURL = errors.New("invalid url")
	// ErrAddressBlocked 表示地址指向环回、私网、链路本地、元数据或其他特殊用途的网段。
	ErrAddressBlocked = errors.New("address blocked")

	blockedPrefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),    // RFC 6598 CGNAT
		netip.MustParsePrefix("168.63.129.16/32"), // Azure 平台服务，段位在公网地址里
		netip.MustParsePrefix("192.0.0.0/24"),     // IETF protocol assignments
		netip.MustParsePrefix("192.0.2.0/24"),     // TEST-NET-1
		netip.MustParsePrefix("192.88.99.0/24"),   // RFC 7526 6to4 relay anycast
		netip.MustParsePrefix("198.18.0.0/15"),    // benchmarking
		netip.MustParsePrefix("198.51.100.0/24"),  // TEST-NET-2
		netip.MustParsePrefix("203.0.113.0/24"),   // TEST-NET-3
		netip.MustParsePrefix("240.0.0.0/4"),      // reserved / broadcast
		netip.MustParsePrefix("100::/64"),         // discard-only IPv6
		netip.MustParsePrefix("2001::/32"),        // RFC 4380 Teredo
		netip.MustParsePrefix("2001:db8::/32"),    // documentation IPv6
		netip.MustParsePrefix("3fff::/20"),        // RFC 9637 documentation IPv6
		netip.MustParsePrefix("64:ff9b::/96"),     // RFC 6052 well-known NAT64
		netip.MustParsePrefix("64:ff9b:1::/48"),   // RFC 8215 local-use NAT64
		netip.MustParsePrefix("2002::/16"),        // RFC 3056 6to4
		netip.MustParsePrefix("::/96"),            // RFC 4291 IPv4-compatible IPv6
		netip.MustParsePrefix("::ffff:0:0:0/96"),  // RFC 2765 IPv4-translated IPv6
		netip.MustParsePrefix("fec0::/10"),        // RFC 3879 site-local
	}
)

// LookupIPFunc 解析主机名到 IP 列表；默认使用 net.DefaultResolver.LookupIPAddr。
type LookupIPFunc func(ctx context.Context, host string) ([]net.IPAddr, error)

// Target 是核对过的地址与它此刻解析到的全部 IP。
type Target struct {
	URL  string
	Host string
	Port string
	IPs  []netip.Addr
}

// CurloptResolve 给出 git 的 http.curloptResolve 取值，把这次解析结果钉给 curl。
func (t Target) CurloptResolve() string {
	parts := make([]string, 0, len(t.IPs))
	for _, ip := range t.IPs {
		ipStr := ip.String()
		if ip.Is6() {
			ipStr = "[" + ipStr + "]"
		}
		parts = append(parts, ipStr)
	}
	return fmt.Sprintf("%s:%s:%s", t.Host, t.Port, strings.Join(parts, ","))
}

// CheckURL 只核对地址的写法，不解析主机名。
func CheckURL(rawURL string) error {
	_, err := parseURL(rawURL)
	return err
}

// Resolve 核对地址写法并解析主机名；allowPrivate 为 false 时，解析结果里只要有一个
// 地址不是公网地址就拒绝。
func Resolve(ctx context.Context, rawURL string, allowPrivate bool, lookup LookupIPFunc) (Target, error) {
	u, err := parseURL(rawURL)
	if err != nil {
		return Target{}, err
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		port = "443"
	}
	ips, err := resolveHost(ctx, host, allowPrivate, lookup)
	if err != nil {
		return Target{}, err
	}
	return Target{URL: u.String(), Host: host, Port: port, IPs: ips}, nil
}

func parseURL(rawURL string) (*url.URL, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" || strings.ContainsAny(rawURL, "\x00\r\n\t ") {
		return nil, ErrInvalidURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, ErrInvalidURL
	}
	if err := checkParsedURL(u); err != nil {
		return nil, err
	}
	return u, nil
}

func checkParsedURL(u *url.URL) error {
	if !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Fragment != "" ||
		strings.TrimSpace(u.Hostname()) == "" {
		return ErrInvalidURL
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return ErrInvalidURL
		}
	}
	return nil
}

func resolveHost(ctx context.Context, host string, allowPrivate bool, lookup LookupIPFunc) ([]netip.Addr, error) {
	var addrs []netip.Addr
	if literal, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{literal.Unmap()}
	} else {
		if lookup == nil {
			lookup = net.DefaultResolver.LookupIPAddr
		}
		ips, err := lookup(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("resolve host: %w", err)
		}
		addrs = make([]netip.Addr, 0, len(ips))
		for _, ip := range ips {
			if addr, ok := netip.AddrFromSlice(ip.IP); ok {
				addrs = append(addrs, addr.Unmap())
			}
		}
		if len(addrs) == 0 {
			return nil, errors.New("resolve host: no addresses found")
		}
	}
	if !allowPrivate {
		for _, addr := range addrs {
			if isBlocked(addr) {
				return nil, ErrAddressBlocked
			}
		}
	}
	return addrs, nil
}

func isBlocked(addr netip.Addr) bool {
	// 带 zone 的地址不会命中任何 Prefix，先去掉。
	addr = addr.Unmap().WithZone("")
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
	for _, prefix := range blockedPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

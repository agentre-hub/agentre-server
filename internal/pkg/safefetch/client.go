package safefetch

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"time"
)

const (
	maxRedirects = 5
	dialTimeout  = 10 * time.Second
)

// ErrTooManyRedirects 表示跳转次数超过上限。
var ErrTooManyRedirects = errors.New("too many redirects")

// Dialer 建立连接前重新解析主机名并核对，只连接核对过的地址；零值可用。
type Dialer struct {
	// Lookup 与 Dial 供测试替换；Dial 收到的总是「IP:端口」。
	Lookup LookupIPFunc
	Dial   func(ctx context.Context, network, addr string) (net.Conn, error)
}

// DialContext 满足 http.Transport.DialContext。
func (d *Dialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, ErrInvalidURL
	}
	ips, err := resolveHost(ctx, host, false, d.Lookup)
	if err != nil {
		return nil, err
	}
	dial := d.Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	var lastErr error
	for _, ip := range ips {
		dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
		conn, err := dial(dialCtx, network, net.JoinHostPort(ip.String(), port))
		cancel()
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// Client 返回经这个 Dialer 连接的 HTTP 客户端：每次跳转同样要是 HTTPS、重新解析并核对，
// 跳转次数有上限。roots 为 nil 时用系统证书。
func (d *Dialer) Client(roots *x509.CertPool) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			// 不读环境里的代理：经代理连接时核对的就不再是目标地址。
			Proxy:                 nil,
			DialContext:           d.DialContext,
			TLSClientConfig:       &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:   dialTimeout,
			ResponseHeaderTimeout: 30 * time.Second,
			// 每次跳转都要重新解析，不复用上一跳的连接。
			DisableKeepAlives:  true,
			DisableCompression: true,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return ErrTooManyRedirects
			}
			return checkParsedURL(req.URL)
		},
	}
}

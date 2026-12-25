package safefetch

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// startProxy 起一个代理，并给出经它访问的客户端与失败原因所在的 ctx。
func startProxy(t *testing.T, d *Dialer, roots *x509.CertPool, maxBytes int64) (*http.Client, context.Context) {
	t.Helper()
	ctx, fail := context.WithCancelCause(context.Background())
	p, err := d.StartProxy(ctx, maxBytes, fail)
	require.NoError(t, err)
	t.Cleanup(p.Close)
	proxyURL, err := url.Parse(p.URL())
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1", proxyURL.Hostname(), "只在本机监听")
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		Proxy:             http.ProxyURL(proxyURL),
		TLSClientConfig:   &tls.Config{RootCAs: roots},
		DisableKeepAlives: true,
	}}, ctx
}

func TestProxy_TunnelsToTheCheckedAddress(t *testing.T) {
	addr, roots := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	fn := &fakeNet{backend: addr, resolve: func(string, int) string { return publicIP }}
	client, ctx := startProxy(t, fn.dialer(), roots, 1<<20)

	resp, err := get(t, client, "https://example.com/a")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, "ok", string(body))
	assert.Equal(t, []string{publicIP + ":443"}, fn.dialed)
	assert.NoError(t, context.Cause(ctx))
}

func TestProxy_ChecksEveryConnection(t *testing.T) {
	addr, roots := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	fn := &fakeNet{backend: addr, resolve: func(_ string, n int) string {
		if n == 0 {
			return publicIP
		}
		return "169.254.169.254"
	}}
	client, ctx := startProxy(t, fn.dialer(), roots, 1<<20)

	_, err := get(t, client, "https://example.com/a")
	require.NoError(t, err)
	_, err = get(t, client, "https://example.com/a")
	require.Error(t, err)
	assert.ErrorIs(t, context.Cause(ctx), ErrAddressBlocked)
	assert.Len(t, fn.dialed, 1)
}

func TestProxy_RefusesPlainHTTP(t *testing.T) {
	fn := &fakeNet{resolve: func(string, int) string { return publicIP }}
	client, ctx := startProxy(t, fn.dialer(), nil, 1<<20)

	resp, err := get(t, client, "http://example.com/a")
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	assert.ErrorIs(t, context.Cause(ctx), ErrInvalidURL)
	assert.Empty(t, fn.dialed)
}

func TestProxy_StopsAtTheDownloadLimitAcrossConnections(t *testing.T) {
	addr, roots := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", 40<<10))
	}))
	fn := &fakeNet{backend: addr, resolve: func(string, int) string { return publicIP }}
	client, ctx := startProxy(t, fn.dialer(), roots, 64<<10)

	resp, err := get(t, client, "https://example.com/a")
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, resp.Body)
	require.NoError(t, err)
	require.NoError(t, context.Cause(ctx))

	resp, err = get(t, client, "https://example.com/a")
	if err == nil {
		_, err = io.Copy(io.Discard, resp.Body)
	}
	require.Error(t, err, "超出后连接被切断")
	assert.ErrorIs(t, context.Cause(ctx), ErrTooLarge)
}

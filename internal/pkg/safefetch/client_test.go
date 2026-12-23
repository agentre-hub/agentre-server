package safefetch

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeNet 是测试里的「互联网」：域名解析到指定地址，连接公网地址时实际连到本机的测试服务。
type fakeNet struct {
	mu      sync.Mutex
	lookups map[string]int
	dialed  []string
	// resolve 按主机名与第几次解析（从 0 起）给出地址。
	resolve func(host string, n int) string
	backend string
}

func (f *fakeNet) dialer() *Dialer {
	return &Dialer{
		Lookup: func(_ context.Context, host string) ([]net.IPAddr, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.lookups == nil {
				f.lookups = map[string]int{}
			}
			ip := f.resolve(host, f.lookups[host])
			f.lookups[host]++
			return []net.IPAddr{{IP: net.ParseIP(ip)}}, nil
		},
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			f.mu.Lock()
			f.dialed = append(f.dialed, addr)
			f.mu.Unlock()
			return (&net.Dialer{}).DialContext(ctx, network, f.backend)
		},
	}
}

// testServer 起一台证书对 example.com 有效的 TLS 服务。
func testServer(t *testing.T, h http.Handler) (addr string, roots *x509.CertPool) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	roots = x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	return srv.Listener.Addr().String(), roots
}

func get(t *testing.T, client *http.Client, rawURL string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, rawURL, nil)
	require.NoError(t, err)
	resp, err := client.Do(req)
	if err == nil {
		t.Cleanup(func() { _ = resp.Body.Close() })
	}
	return resp, err
}

func TestClient_DialsOnlyTheCheckedAddress(t *testing.T) {
	addr, roots := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	fn := &fakeNet{backend: addr, resolve: func(string, int) string { return publicIP }}

	resp, err := get(t, fn.dialer().Client(roots), "https://example.com/a")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, "ok", string(body))
	assert.Equal(t, []string{publicIP + ":443"}, fn.dialed, "拨的是核对过的地址，不是主机名")
}

func TestClient_ReResolvesAndChecksEveryRedirect(t *testing.T) {
	addr, roots := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a" {
			http.Redirect(w, r, "https://example.com/b", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "ok")
	}))

	t.Run("allowed hop", func(t *testing.T) {
		fn := &fakeNet{backend: addr, resolve: func(string, int) string { return publicIP }}
		resp, err := get(t, fn.dialer().Client(roots), "https://example.com/a")
		require.NoError(t, err)
		assert.Equal(t, "/b", resp.Request.URL.Path)
		assert.Equal(t, 2, fn.lookups["example.com"], "跳转后重新解析")
	})
	t.Run("answer switches to a private address between hops", func(t *testing.T) {
		fn := &fakeNet{backend: addr, resolve: func(_ string, n int) string {
			if n == 0 {
				return publicIP
			}
			return "10.0.0.8"
		}}
		_, err := get(t, fn.dialer().Client(roots), "https://example.com/a")
		assert.ErrorIs(t, err, ErrAddressBlocked)
		assert.Equal(t, []string{publicIP + ":443"}, fn.dialed, "内网地址一次都没有拨")
	})
}

func TestClient_RefusesRedirectsToForbiddenTargets(t *testing.T) {
	cases := map[string]struct {
		target string
		want   error
	}{
		"plain http":    {"http://example.com/b", ErrInvalidURL},
		"userinfo":      {"https://u:p@example.com/b", ErrInvalidURL},
		"loopback":      {"https://127.0.0.1/b", ErrAddressBlocked},
		"metadata":      {"https://169.254.169.254/latest", ErrAddressBlocked},
		"internal name": {"https://intra.example.com/b", ErrAddressBlocked},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			addr, roots := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", tc.target)
				w.WriteHeader(http.StatusFound)
			}))
			fn := &fakeNet{backend: addr, resolve: func(host string, _ int) string {
				if host == "intra.example.com" {
					return "192.168.1.2"
				}
				return publicIP
			}}
			_, err := get(t, fn.dialer().Client(roots), "https://example.com/a")
			assert.ErrorIs(t, err, tc.want)
			assert.Len(t, fn.dialed, 1)
		})
	}
}

func TestClient_BoundsRedirects(t *testing.T) {
	var hits int
	addr, roots := testServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Redirect(w, r, "/"+strconv.Itoa(hits), http.StatusFound)
	}))
	fn := &fakeNet{backend: addr, resolve: func(string, int) string { return publicIP }}
	_, err := get(t, fn.dialer().Client(roots), "https://example.com/0")
	require.ErrorIs(t, err, ErrTooManyRedirects)
	assert.Equal(t, maxRedirects+1, hits)
}

func TestDialer_TriesTheNextCheckedAddressWhenOneIsDown(t *testing.T) {
	var dialed []string
	client, server := net.Pipe()
	defer func() { _ = client.Close(); _ = server.Close() }()
	d := &Dialer{
		Lookup: staticLookup("2001:4860:4860::8888", publicIP),
		Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			if len(dialed) == 1 {
				return nil, errors.New("no route")
			}
			return client, nil
		},
	}
	conn, err := d.DialContext(context.Background(), "tcp", "example.com:443")
	require.NoError(t, err)
	assert.Equal(t, client, conn)
	assert.Equal(t, []string{"[2001:4860:4860::8888]:443", publicIP + ":443"}, dialed)
}

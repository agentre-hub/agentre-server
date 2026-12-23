package plugin_ui_svc

import (
	"context"
	"crypto/x509"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/pkg/safefetch"
)

func newTestIndexFetcher(t *testing.T, h *hub) IndexFetcher {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(h.srv.Certificate())
	return newService(Config{
		DataDir:   t.TempDir(),
		LookupIP:  h.lookup,
		Dial:      h.dial,
		RootCAs:   roots,
		SSLCAInfo: h.caFile,
	})
}

func TestFetchMarketIndex_GitSourceReturnsIndexAndCommit(t *testing.T) {
	h := newHub(t)
	f := newTestIndexFetcher(t, h)
	r := h.repo("market")
	wantBody := `{"plugins":[{"id":"demo","path":"plugins/demo"}]}`
	commit := r.commit(map[string]string{
		"index.json": wantBody,
	})

	raw, gotCommit, err := f.FetchMarketIndex(context.Background(), r.url, "", 1<<20)
	require.NoError(t, err)
	assert.Equal(t, wantBody, string(raw))
	assert.Equal(t, commit, gotCommit)
	for _, addr := range h.dialed {
		assert.Equal(t, publicIP+":443", addr, "git 的连接也只拨核对过的地址")
	}
}

func TestFetchMarketIndex_JSONIndexSource(t *testing.T) {
	h := newHub(t)
	f := newTestIndexFetcher(t, h)
	wantBody := `{"plugins":[{"id":"demo","archive":"https://example.com/a.tar.gz","sha256":"` + strings.Repeat("a", 64) + `"}]}`
	indexURL, _ := h.serve("/catalog/index.json", []byte(wantBody))

	raw, commit, err := f.FetchMarketIndex(context.Background(), indexURL, "", 1<<20)
	require.NoError(t, err)
	assert.Equal(t, wantBody, string(raw))
	assert.Empty(t, commit)
}

func TestFetchMarketIndex_RefusesPrivateAndUnsafeAddresses(t *testing.T) {
	t.Run("private ip and credentials and http", func(t *testing.T) {
		h := newHub(t)
		f := newTestIndexFetcher(t, h)
		cases := []string{
			"http://example.com/index.json",
			"https://user:pass@example.com/index.json",
			"https://127.0.0.1/index.json",
			"https://169.254.169.254/latest/meta-data/index.json",
			"https://10.0.0.5/repo.git",
		}
		for _, u := range cases {
			_, _, err := f.FetchMarketIndex(context.Background(), u, "", 1<<20)
			require.Error(t, err, u)
			assert.True(t,
				err == safefetch.ErrInvalidURL || err == safefetch.ErrAddressBlocked,
				"url %s got %v", u, err,
			)
		}
	})

	t.Run("dns resolves to private ip", func(t *testing.T) {
		h := newHub(t)
		h.ip = func(int) string { return "192.168.1.10" }
		f := newTestIndexFetcher(t, h)
		indexURL, _ := h.serve("/index.json", []byte(`{"plugins":[]}`))

		_, _, err := f.FetchMarketIndex(context.Background(), indexURL, "", 1<<20)
		require.ErrorIs(t, err, safefetch.ErrAddressBlocked)
	})

	t.Run("redirect to private ip", func(t *testing.T) {
		h := newHub(t)
		h.redirect("/redir/index.json", "https://127.0.0.1/index.json")
		f := newTestIndexFetcher(t, h)

		_, _, err := f.FetchMarketIndex(context.Background(), hubURL+"/redir/index.json", "", 1<<20)
		require.ErrorIs(t, err, safefetch.ErrAddressBlocked)
	})
}

func TestFetchMarketIndex_UnreachableReturnsUnavailable(t *testing.T) {
	h := newHub(t)
	f := newTestIndexFetcher(t, h)

	_, _, err := f.FetchMarketIndex(context.Background(), hubURL+"/missing/index.json", "", 1<<20)
	require.ErrorIs(t, err, ErrIndexUnavailable)
}

func TestFetchMarketIndex_ReachableRepoWithoutIndexIsNotUnavailable(t *testing.T) {
	h := newHub(t)
	f := newTestIndexFetcher(t, h)
	r := h.repo("no-index")
	r.commit(map[string]string{"README.md": "hello"})

	_, _, err := f.FetchMarketIndex(context.Background(), r.url, "", 1<<20)
	require.ErrorIs(t, err, ErrIndexMissing)
	require.NotErrorIs(t, err, ErrIndexUnavailable)
}

func TestFetchMarketIndex_SilentSourceGivesUpAtItsOwnTimeLimit(t *testing.T) {
	h := newHub(t)
	f := newService(Config{
		DataDir:  t.TempDir(),
		LookupIP: h.lookup,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})
	f.limits.index = 100 * time.Millisecond

	for _, u := range []string{hubURL + "/index.json", hubURL + "/silent.git"} {
		start := time.Now()
		_, _, err := f.FetchMarketIndex(context.Background(), u, "", 1<<20)
		require.ErrorIs(t, err, ErrIndexUnavailable, u)
		assert.Less(t, time.Since(start), 5*time.Second, u)
	}
}

func TestFetchMarketIndex_OversizedIndexReturnsTooLarge(t *testing.T) {
	t.Run("json index", func(t *testing.T) {
		h := newHub(t)
		f := newTestIndexFetcher(t, h)
		big := strings.Repeat("x", 2048)
		indexURL, _ := h.serve("/big/index.json", []byte(big))

		_, _, err := f.FetchMarketIndex(context.Background(), indexURL, "", 1024)
		require.ErrorIs(t, err, safefetch.ErrTooLarge)
	})

	t.Run("git index.json", func(t *testing.T) {
		h := newHub(t)
		f := newTestIndexFetcher(t, h)
		r := h.repo("big-git")
		r.commit(map[string]string{
			"index.json": strings.Repeat("x", 2048),
		})

		_, _, err := f.FetchMarketIndex(context.Background(), r.url, "", 1024)
		require.ErrorIs(t, err, safefetch.ErrTooLarge)
	})
}

func TestFetchMarketIndex_TempDirRemovedAfterFailure(t *testing.T) {
	h := newHub(t)
	f := newTestIndexFetcher(t, h)
	r := h.repo("no-index")
	r.commit(map[string]string{
		"README.md": "hello",
	})

	tmpBase := t.TempDir()
	t.Setenv("TMPDIR", tmpBase)

	_, _, err := f.FetchMarketIndex(context.Background(), r.url, "nonexistent-ref", 1<<20)
	require.ErrorIs(t, err, ErrIndexUnavailable)

	entries, readErr := os.ReadDir(tmpBase)
	require.NoError(t, readErr)
	assert.Empty(t, entries, "失败后临时目录必须全部清理")
}

package market_svc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/testutils"
)

type fakeUpstream struct {
	mu    sync.Mutex
	calls atomic.Int32
	last  string
	body  []byte
	err   error
	hook  func(ctx context.Context)
}

func (f *fakeUpstream) Fetch(ctx context.Context, rawURL string) ([]byte, error) {
	f.calls.Add(1)
	f.mu.Lock()
	f.last = rawURL
	hook := f.hook
	body := f.body
	err := f.err
	f.mu.Unlock()
	if hook != nil {
		hook(ctx)
	}
	if err != nil {
		return nil, err
	}
	return body, nil
}

func validIndexJSON(t *testing.T) []byte {
	t.Helper()
	svgIcon := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))
	doc := map[string]any{
		"plugins": []map[string]any{
			{
				"id":           "github",
				"name":         "github",
				"display_name": "GitHub",
				"description":  "GitHub issues and PRs",
				"version":      "1.0.0",
				"publisher":    "Agentre",
				"homepage":     "https://github.com/agentre-hub/extensions",
				"categories":   []string{"dev"},
				"icon":         svgIcon,
				"path":         "plugins/github",
				"manifest": map[string]any{
					"display_name": "GitHub",
					"permissions":  []string{"network"},
				},
			},
			{
				"id":      "third-party",
				"name":    "third-party",
				"archive": "https://example.com/third-party.tar.gz",
				"sha256":  strings.Repeat("a", 64),
			},
		},
		"apps": []map[string]any{
			{
				"id":          "todo-app",
				"name":        "Todo",
				"description": "Local todo app",
				"version":     "0.1.0",
				"path":        "apps/todo",
				"app_kind":    "program",
				"run":         []string{"node", "server.mjs"},
				"entry":       "/",
				"autostart":   true,
			},
		},
	}
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	return raw
}

func TestValidateIndexURL(t *testing.T) {
	assert.NoError(t, ValidateIndexURL("https://raw.githubusercontent.com/agentre-hub/extensions/main/catalog.json"))
	assert.Error(t, ValidateIndexURL(""))
	assert.Error(t, ValidateIndexURL("http://example.com/catalog.json"), "只允许 https")
	assert.Error(t, ValidateIndexURL("file:///etc/passwd"))
	assert.Error(t, ValidateIndexURL("https:///no-host.json"))
	assert.Error(t, ValidateIndexURL(" https://example.com/catalog.json"))
	assert.Error(t, ValidateIndexURL("https://example.com/catalog.json\n"))
}

func TestParseAndValidateCatalog(t *testing.T) {
	t.Run("valid index with inline summaries passes through", func(t *testing.T) {
		cat, err := ParseAndValidateCatalog(validIndexJSON(t))
		require.NoError(t, err)
		require.Len(t, cat.Plugins, 2)
		require.Len(t, cat.Apps, 1)
		assert.Empty(t, cat.Errors)

		assert.Equal(t, "github", cat.Plugins[0].ID)
		assert.Equal(t, "plugin", cat.Plugins[0].Kind)
		assert.Equal(t, "GitHub", cat.Plugins[0].DisplayName)
		assert.Equal(t, "plugins/github", cat.Plugins[0].Path)
		assert.NotEmpty(t, cat.Plugins[0].Icon)
		require.NotNil(t, cat.Plugins[0].Manifest)
		assert.Equal(t, "GitHub", cat.Plugins[0].Manifest.DisplayName)

		assert.Equal(t, "third-party", cat.Plugins[1].ID)
		assert.Equal(t, "https://example.com/third-party.tar.gz", cat.Plugins[1].Archive)
		assert.Equal(t, strings.Repeat("a", 64), cat.Plugins[1].SHA256)

		assert.Equal(t, "todo-app", cat.Apps[0].ID)
		assert.Equal(t, "app", cat.Apps[0].Kind)
		assert.Equal(t, "program", cat.Apps[0].AppKind)
		assert.True(t, cat.Apps[0].Autostart)
	})

	t.Run("single corrupt entry does not block valid entries", func(t *testing.T) {
		raw := []byte(`{
			"plugins": [
				{"id": "BAD_KEY", "path": "plugins/bad"},
				{"id": "escape", "path": "../outside"},
				{"id": "both", "path": "plugins/a", "archive": "https://example.com/a.tar.gz", "sha256": "` + strings.Repeat("a", 64) + `"},
				{"id": "http-archive", "archive": "http://example.com/a.tar.gz", "sha256": "` + strings.Repeat("a", 64) + `"},
				{"id": "bad-sha", "archive": "https://example.com/a.tar.gz", "sha256": "not-hex"},
				{"id": "good-one", "path": "plugins/good", "icon": "https://evil.example/track.png", "homepage": "javascript:alert(1)"},
				{"id": "good-one", "path": "plugins/dup"}
			]
		}`)
		cat, err := ParseAndValidateCatalog(raw)
		require.NoError(t, err)
		require.Len(t, cat.Plugins, 1)
		assert.Equal(t, "good-one", cat.Plugins[0].ID)
		assert.Empty(t, cat.Plugins[0].Icon, "非法图标应被剔除")
		assert.Empty(t, cat.Plugins[0].Homepage, "非法主页协议应被剔除")
		assert.Len(t, cat.Errors, 6)
	})

	t.Run("rejects oversized or non-object payloads", func(t *testing.T) {
		oversized := bytes.Repeat([]byte(" "), MaxIndexBytes+1)
		_, err := ParseAndValidateCatalog(oversized)
		assert.Error(t, err)

		_, err = ParseAndValidateCatalog([]byte(`[]`))
		assert.Error(t, err)

		_, err = ParseAndValidateCatalog([]byte(`not json`))
		assert.Error(t, err)
	})
}

func TestHTTPUpstream_EnforcesHTTPSAndSizeCapAndTimeout(t *testing.T) {
	t.Run("rejects plain http url", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"plugins":[]}`))
		}))
		defer ts.Close()

		u := NewHTTPUpstream()
		_, err := u.Fetch(context.Background(), ts.URL+"/catalog.json")
		assert.Error(t, err)
	})

	t.Run("rejects redirect from https to http", func(t *testing.T) {
		httpTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"plugins":[]}`))
		}))
		defer httpTarget.Close()

		httpsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, httpTarget.URL+"/catalog.json", http.StatusFound)
		}))
		defer httpsServer.Close()

		u := newHTTPUpstreamWithClient(httpsServer.Client())
		_, err := u.Fetch(context.Background(), httpsServer.URL+"/catalog.json")
		assert.Error(t, err)
	})

	t.Run("enforces 5 MiB size cap", func(t *testing.T) {
		httpsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(bytes.Repeat([]byte("a"), MaxIndexBytes+10))
		}))
		defer httpsServer.Close()

		u := newHTTPUpstreamWithClient(httpsServer.Client())
		_, err := u.Fetch(context.Background(), httpsServer.URL+"/catalog.json")
		assert.Error(t, err)
	})

	t.Run("succeeds on valid https response", func(t *testing.T) {
		want := `{"plugins":[]}`
		httpsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(want))
		}))
		defer httpsServer.Close()

		u := newHTTPUpstreamWithClient(httpsServer.Client())
		got, err := u.Fetch(context.Background(), httpsServer.URL+"/catalog.json")
		require.NoError(t, err)
		assert.Equal(t, want, string(got))
	})

	t.Run("respects context timeout", func(t *testing.T) {
		httpsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}))
		defer httpsServer.Close()

		u := newHTTPUpstreamWithClient(httpsServer.Client())
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		_, err := u.Fetch(ctx, httpsServer.URL+"/catalog.json")
		assert.Error(t, err)
	})
}

func TestMarketSvc_DefaultOfficialIndexURL(t *testing.T) {
	mini := testutils.Redis(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	upstream := &fakeUpstream{body: validIndexJSON(t)}
	svc := New(Config{OfficialIndexURL: ""}, upstream, client)

	require.NoError(t, svc.Pull(context.Background()))
	assert.Equal(t, int32(1), upstream.calls.Load())
	assert.Equal(t, DefaultOfficialIndexURL, upstream.last)
	assert.Equal(t, "https://raw.githubusercontent.com/agentre-hub/extensions/main/catalog.json", DefaultOfficialIndexURL)

	snap, err := svc.OfficialCatalog(context.Background())
	require.NoError(t, err)
	require.NotNil(t, snap.Catalog)
	assert.Empty(t, snap.Error)
}

func TestMarketSvc_PullCachesWithoutTTLAndPreservesOldOnFailure(t *testing.T) {
	mini := testutils.Redis(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	const indexURL = "https://raw.githubusercontent.com/agentre-hub/extensions/main/catalog.json"
	upstream := &fakeUpstream{body: validIndexJSON(t)}
	svc := New(Config{OfficialIndexURL: indexURL}, upstream, client)

	require.NoError(t, svc.Pull(context.Background()))
	assert.Equal(t, int32(1), upstream.calls.Load())
	assert.Equal(t, indexURL, upstream.last)

	// Redis 缓存无 TTL（TTL == 0 在 miniredis 中表示永不过期）。
	assert.Equal(t, time.Duration(0), mini.TTL(cacheKey))

	snap, err := svc.OfficialCatalog(context.Background())
	require.NoError(t, err)
	require.NotNil(t, snap.Catalog)
	assert.Greater(t, snap.FetchedAt, int64(0))
	assert.Equal(t, snap.FetchedAt, snap.Catalog.FetchedAt)
	assert.Empty(t, snap.Error)
	require.Len(t, snap.Catalog.Plugins, 2)
	assert.Equal(t, int32(1), upstream.calls.Load(), "已有缓存时 OfficialCatalog 不得按需拉取")

	firstFetchedAt := snap.FetchedAt

	// 上游失败时保留旧目录并记录稳定错误码（不泄漏原始 Go 错误文本）。
	upstream.err = errors.New("upstream 503")
	err = svc.Pull(context.Background())
	require.Error(t, err)

	snapAfterFail, err := svc.OfficialCatalog(context.Background())
	require.NoError(t, err)
	require.NotNil(t, snapAfterFail.Catalog, "失败必须保留旧目录")
	assert.Equal(t, firstFetchedAt, snapAfterFail.FetchedAt)
	assert.Len(t, snapAfterFail.Catalog.Plugins, 2)
	assert.Equal(t, ErrorFetchFailed, snapAfterFail.Error)
	assert.Equal(t, int32(2), upstream.calls.Load(), "已有缓存时即使上次失败也不得按需拉取")

	// 上游恢复后清除错误并更新目录。
	upstream.err = nil
	require.NoError(t, svc.Pull(context.Background()))
	snapRecovered, err := svc.OfficialCatalog(context.Background())
	require.NoError(t, err)
	require.NotNil(t, snapRecovered.Catalog)
	assert.Empty(t, snapRecovered.Error)
	assert.GreaterOrEqual(t, snapRecovered.FetchedAt, firstFetchedAt)
}

func TestMarketSvc_InvalidJSONKeepsOldCatalog(t *testing.T) {
	mini := testutils.Redis(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	const indexURL = "https://raw.githubusercontent.com/agentre-hub/extensions/main/catalog.json"
	upstream := &fakeUpstream{body: validIndexJSON(t)}
	svc := New(Config{OfficialIndexURL: indexURL}, upstream, client)

	require.NoError(t, svc.Pull(context.Background()))
	before, err := svc.OfficialCatalog(context.Background())
	require.NoError(t, err)
	require.NotNil(t, before.Catalog)

	upstream.body = []byte(`not-valid-json`)
	require.Error(t, svc.Pull(context.Background()))

	after, err := svc.OfficialCatalog(context.Background())
	require.NoError(t, err)
	require.NotNil(t, after.Catalog)
	assert.Equal(t, before.FetchedAt, after.FetchedAt)
	assert.Equal(t, ErrorInvalidIndex, after.Error)
}

func TestMarketSvc_OnDemandPullWhenCacheEmpty(t *testing.T) {
	mini := testutils.Redis(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	upstream := &fakeUpstream{body: validIndexJSON(t)}
	svc := New(Config{}, upstream, client)

	// Redis 为空时首次查询触发按需拉取并返回目录。
	snap, err := svc.OfficialCatalog(context.Background())
	require.NoError(t, err)
	require.NotNil(t, snap.Catalog)
	assert.Empty(t, snap.Error)
	assert.Equal(t, int32(1), upstream.calls.Load())

	// 再次查询直接命中缓存，不再拉取。
	snap2, err := svc.OfficialCatalog(context.Background())
	require.NoError(t, err)
	require.NotNil(t, snap2.Catalog)
	assert.Equal(t, int32(1), upstream.calls.Load())
}

func TestMarketSvc_OnDemandPullConcurrentDedup(t *testing.T) {
	mini := testutils.Redis(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	entered := make(chan struct{})
	release := make(chan struct{})
	upstream := &fakeUpstream{
		body: validIndexJSON(t),
		hook: func(context.Context) {
			close(entered)
			<-release
		},
	}
	svc := New(Config{}, upstream, client)

	var wg sync.WaitGroup
	var snap1, snap2 Snapshot
	var err1, err2 error

	wg.Add(1)
	go func() {
		defer wg.Done()
		snap1, err1 = svc.OfficialCatalog(context.Background())
	}()

	<-entered

	// 第二个请求在第一个拉取进行中到来，应因 SetNX 锁未抢到而立即返回当前快照，不再触发上游。
	snap2, err2 = svc.OfficialCatalog(context.Background())
	require.NoError(t, err2)
	assert.Nil(t, snap2.Catalog)
	assert.Equal(t, int32(1), upstream.calls.Load())

	close(release)
	wg.Wait()

	require.NoError(t, err1)
	require.NotNil(t, snap1.Catalog)
	assert.Equal(t, int32(1), upstream.calls.Load())
}

func TestMarketSvc_OnDemandPullFailureBackoffWithinLockPeriod(t *testing.T) {
	mini := testutils.Redis(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	upstream := &fakeUpstream{
		body: validIndexJSON(t),
		err:  errors.New("dial tcp timeout"),
	}
	svc := New(Config{}, upstream, client)

	// 首次按需拉取失败，返回稳定错误码。
	snap1, err := svc.OfficialCatalog(context.Background())
	require.NoError(t, err)
	assert.Nil(t, snap1.Catalog)
	assert.Equal(t, ErrorFetchFailed, snap1.Error)
	assert.Equal(t, int32(1), upstream.calls.Load())

	// 锁有效期内再次查询不反复冲击上游，仍返回当前快照与错误码。
	snap2, err := svc.OfficialCatalog(context.Background())
	require.NoError(t, err)
	assert.Nil(t, snap2.Catalog)
	assert.Equal(t, ErrorFetchFailed, snap2.Error)
	assert.Equal(t, int32(1), upstream.calls.Load())

	// 锁过期后恢复可再次按需拉取。
	mini.FastForward(onDemandLockTTL + time.Second)
	upstream.mu.Lock()
	upstream.err = nil
	upstream.mu.Unlock()

	snap3, err := svc.OfficialCatalog(context.Background())
	require.NoError(t, err)
	require.NotNil(t, snap3.Catalog)
	assert.Empty(t, snap3.Error)
	assert.Equal(t, int32(2), upstream.calls.Load())
}

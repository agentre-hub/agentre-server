package plugin_ui_svc

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/pkg/code"
)

func archiveRequest(url, sha string) syncwire.PluginPreviewRequest {
	return syncwire.PluginPreviewRequest{Key: "demo-chart", Source: syncwire.PluginSourceRef{Type: "index", Archive: url, SHA256: sha}}
}

func TestDefaultLimits(t *testing.T) {
	assert.Equal(t, limits{
		compressed: 100 << 20, extracted: 500 << 20, entries: 20000,
		timeout: 2 * time.Minute, index: 30 * time.Second, concurrent: 4,
		bundledLockWait: 5 * time.Second,
	}, defaultLimits)
}

func TestPreview_RefusesSourcesThatAreNotPublicHTTPS(t *testing.T) {
	for _, raw := range []string{
		"http://example.com/a.git", "ssh://git@example.com/a.git", "git@example.com:a.git",
		"https://user:pw@example.com/a.git", "https://127.0.0.1/a.git", "https://169.254.169.254/a.git", "https://[::1]/a.git",
	} {
		t.Run(raw, func(t *testing.T) {
			h := newHub(t)
			f := newFixture(t, h)
			_, err := f.preview(syncwire.PluginPreviewRequest{Source: syncwire.PluginSourceRef{Type: "git", URL: raw}})
			assert.Equal(t, code.PluginSourceRefused, bizCode(err))
			_, err = f.preview(archiveRequest(raw, strings.Repeat("0", 64)))
			assert.Equal(t, code.PluginSourceRefused, bizCode(err))
			assert.Empty(t, h.dialed)
		})
	}
}

// 每一种取法都要在连接时重新核对：先答公网、随后换成内网的域名不能得逞。
func TestPreview_ChecksTheAddressOnEveryConnection(t *testing.T) {
	setup := func(t *testing.T) (*hub, *fixture, map[string]syncwire.PluginPreviewRequest) {
		h := newHub(t)
		f := newFixture(t, h)
		r := h.repo("demo")
		r.commit(pluginFiles("demo-chart", "1.0.0", nil))
		archive, sha := h.serve("/demo.tar.gz", archiveOf(t, pluginFiles("demo-chart", "1.0.0", nil)))
		index, _ := h.serve("/index.json", []byte(fmt.Sprintf(`{"plugins":[{"id":"demo-chart","archive":%q,"sha256":%q}]}`, archive, sha)))
		return h, f, map[string]syncwire.PluginPreviewRequest{
			"git":     {Source: gitSource(r)},
			"archive": archiveRequest(archive, sha),
			"index":   {Key: "demo-chart", Source: syncwire.PluginSourceRef{Type: "index", URL: index}},
		}
	}
	for _, kind := range []string{"git", "archive", "index"} {
		t.Run(kind+"/resolves to a private address", func(t *testing.T) {
			h, f, reqs := setup(t)
			h.ip = func(int) string { return "10.0.0.8" }
			_, err := f.preview(reqs[kind])
			assert.Equal(t, code.PluginSourceRefused, bizCode(err))
			assert.Empty(t, h.dialed)
		})
	}
	for _, kind := range []string{"git", "index"} {
		t.Run(kind+"/answer changes after the first connection", func(t *testing.T) {
			h, f, reqs := setup(t)
			h.ip = func(n int) string {
				if n == 0 {
					return publicIP
				}
				return "169.254.169.254"
			}
			_, err := f.preview(reqs[kind])
			assert.Equal(t, code.PluginSourceRefused, bizCode(err))
			assert.Equal(t, []string{publicIP + ":443"}, h.dialed)
		})
	}
}

func TestPreview_Redirects(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)
	r := h.repo("demo")
	commit := r.commit(pluginFiles("demo-chart", "1.0.0", nil))
	_, sha := h.serve("/demo.tar.gz", archiveOf(t, pluginFiles("demo-chart", "1.0.0", nil)))
	moved := func(target string) map[string]syncwire.PluginPreviewRequest {
		h.redirect("/moved.git/info/refs", target+"/demo.git/info/refs")
		h.redirect("/moved.tar.gz", target+"/demo.tar.gz")
		return map[string]syncwire.PluginPreviewRequest{
			"git":     {Source: syncwire.PluginSourceRef{Type: "git", URL: hubURL + "/moved.git"}},
			"archive": archiveRequest(hubURL+"/moved.tar.gz", sha),
		}
	}
	for kind, req := range moved(hubURL) {
		t.Run(kind+"/public target is followed", func(t *testing.T) {
			got, err := f.preview(req)
			require.NoError(t, err)
			assert.Equal(t, req.Source.URL, got.Source.URL, "来源仍记用户给的地址")
			if kind == "git" {
				assert.Equal(t, commit, got.Source.Commit)
			}
		})
	}
	for _, target := range []string{"https://127.0.0.1:8443", "https://169.254.169.254", "https://[::ffff:10.0.0.1]", "http://example.com"} {
		for kind, req := range moved(target) {
			t.Run(kind+"/"+target, func(t *testing.T) {
				h.dialed = nil
				_, err := f.preview(req)
				assert.Equal(t, code.PluginSourceRefused, bizCode(err))
				for _, addr := range h.dialed {
					assert.Equal(t, publicIP+":443", addr)
				}
			})
		}
	}
	t.Run("endless", func(t *testing.T) {
		h.redirect("/loop.tar.gz", hubURL+"/loop.tar.gz")
		_, err := f.preview(archiveRequest(hubURL+"/loop.tar.gz", sha))
		assert.Equal(t, code.PluginSourceUnavailable, bizCode(err))
	})
}

func TestPreview_UnavailableSources(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)
	r := h.repo("demo")
	r.commit(pluginFiles("demo-chart", "1.0.0", nil))
	for name, source := range map[string]syncwire.PluginSourceRef{
		"no repository": {Type: "git", URL: hubURL + "/nope.git"},
		"no ref":        {Type: "git", URL: r.url, Ref: "nope"},
		"no commit":     {Type: "git", URL: r.url, Commit: strings.Repeat("a", 40)},
		"no archive":    {Type: "index", Archive: hubURL + "/nope.tar.gz", SHA256: strings.Repeat("0", 64)},
		"no index":      {Type: "index", URL: hubURL + "/nope.json"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := f.preview(syncwire.PluginPreviewRequest{Key: "demo-chart", Source: source})
			assert.Equal(t, code.PluginSourceUnavailable, bizCode(err))
		})
	}
	t.Run("no such directory in the repository", func(t *testing.T) {
		source := gitSource(r)
		source.Path = "nope"
		_, err := f.preview(syncwire.PluginPreviewRequest{Source: source})
		assert.Equal(t, code.PluginManifestInvalid, bizCode(err))
	})
}

func TestPreview_EnforcesSizeLimitsWhileFetching(t *testing.T) {
	noise := func(n int) string {
		src := rand.NewChaCha8([32]byte{1})
		b := make([]byte, n)
		_, _ = src.Read(b)
		return string(b)
	}
	many := map[string]string{}
	for i := range 60 {
		many[fmt.Sprintf("d%d/f", i)] = "x"
	}
	deep := map[string]string{strings.Repeat("d/", 100) + "f": "x"}
	for name, tc := range map[string]struct {
		extra map[string]string
		lim   limits
	}{
		"small download, large content": {map[string]string{"zeros": strings.Repeat("\x00", 4<<20)}, limits{compressed: 1 << 20, extracted: 1 << 20, entries: 1000}},
		"large download":                {map[string]string{"noise": noise(2 << 20)}, limits{compressed: 256 << 10, extracted: 100 << 20, entries: 1000}},
		"too many files":                {many, limits{compressed: 1 << 20, extracted: 1 << 20, entries: 100}},
		"too many directories":          {deep, limits{compressed: 1 << 20, extracted: 1 << 20, entries: 100}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHub(t)
			f := newFixture(t, h)
			tc.lim.timeout, tc.lim.concurrent = time.Minute, 4
			f.svc.limits = tc.lim
			files := pluginFiles("demo-chart", "1.0.0", nil)
			for name, content := range tc.extra {
				files[name] = content
			}
			url, sha := h.serve("/demo.tar.gz", archiveOf(t, files))
			r := h.repo("demo")
			r.commit(files)

			_, err := f.preview(archiveRequest(url, sha))
			assert.Equal(t, code.PluginSourceTooLarge, bizCode(err), "archive")
			assert.Empty(t, f.leftovers())
			_, err = f.preview(syncwire.PluginPreviewRequest{Source: gitSource(r)})
			assert.Equal(t, code.PluginSourceTooLarge, bizCode(err), "git")
			assert.Empty(t, f.leftovers())
		})
	}
}

func TestPreview_GivesUpAtTheTimeLimitAndCleansUp(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)
	r := h.repo("demo")
	r.commit(pluginFiles("demo-chart", "1.0.0", nil))
	url, sha := h.serve("/demo.tar.gz", archiveOf(t, pluginFiles("demo-chart", "1.0.0", nil)))
	release := h.holdRequests()
	f.svc.limits.timeout = 500 * time.Millisecond

	for name, req := range map[string]syncwire.PluginPreviewRequest{"git": {Source: gitSource(r)}, "archive": archiveRequest(url, sha)} {
		started := time.Now()
		_, err := f.preview(req)
		assert.Equal(t, code.PluginSourceUnavailable, bizCode(err), name)
		assert.Less(t, time.Since(started), 5*time.Second, name)
		assert.Empty(t, f.leftovers(), name)
	}

	// 失败后锁与名额都已归还。
	release()
	f.svc.limits.timeout = time.Minute
	_, err := f.preview(archiveRequest(url, sha))
	require.NoError(t, err)
}

// waitFor 等到 hub 上恰好有 n 个请求停着，并确认过一会儿仍是这么多。
func waitFor(t *testing.T, h *hub, n int) {
	t.Helper()
	require.Eventually(t, func() bool { _, active, _ := h.stats(); return active == n }, 10*time.Second, 5*time.Millisecond)
	time.Sleep(300 * time.Millisecond)
	_, active, _ := h.stats()
	require.Equal(t, n, active)
}

func TestPreview_OneFetchPerAccountAcrossReplicas(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)
	replicas := []*pluginUISvc{f.svc, newReplica(h)}
	url, sha := h.serve("/demo.tar.gz", archiveOf(t, pluginFiles("demo-chart", "1.0.0", nil)))
	release := h.holdRequests()

	f.objects.EXPECT().ListByKinds(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	errs := make(chan error, 3)
	var wg sync.WaitGroup
	for _, call := range []struct {
		svc  *pluginUISvc
		user int64
	}{{replicas[0], 7}, {replicas[1], 7}, {replicas[1], 8}} {
		wg.Go(func() {
			_, err := call.svc.Preview(context.Background(), call.user, archiveRequest(url, sha))
			errs <- err
		})
	}
	waitFor(t, h, 2) // 账号 7 只有一个在取，账号 8 不受影响。
	release()
	wg.Wait()
	for range 3 {
		assert.NoError(t, <-errs, "排队的随后完成")
	}
}

func TestPreview_BoundsFetchesPerInstance(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)
	url, sha := h.serve("/demo.tar.gz", archiveOf(t, pluginFiles("demo-chart", "1.0.0", nil)))
	release := h.holdRequests()

	f.objects.EXPECT().ListByKinds(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	errs := make(chan error, 6)
	var wg sync.WaitGroup
	for user := range int64(6) {
		wg.Go(func() {
			_, err := f.svc.Preview(context.Background(), user+1, archiveRequest(url, sha))
			errs <- err
		})
	}
	waitFor(t, h, 4)
	release()
	wg.Wait()
	for range 6 {
		assert.NoError(t, <-errs)
	}
	_, _, maxActive := h.stats()
	assert.Equal(t, 4, maxActive)
}

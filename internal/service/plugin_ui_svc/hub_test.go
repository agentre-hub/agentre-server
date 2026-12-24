package plugin_ui_svc

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

const (
	testUserID = int64(7)
	publicIP   = "93.184.216.34"
	hubURL     = "https://example.com"
)

// hub 是测试里的插件来源站：一台证书对 example.com 有效的 TLS 服务，提供文件与真实的
// git smart HTTP。域名解析与连接都由测试接管，不碰外网。
type hub struct {
	t      *testing.T
	srv    *httptest.Server
	caFile string
	git    http.Handler
	repos  string

	mu        sync.Mutex
	files     map[string][]byte
	redirects map[string]string
	hold      chan struct{}
	active    int
	maxActive int
	requests  int
	dialed    []string
	// ip 按第几次解析（从 0 起）给出 example.com 的地址。
	ip func(n int) string
	n  int
}

func newHub(t *testing.T) *hub {
	t.Helper()
	execPath, err := exec.Command("git", "--exec-path").Output()
	require.NoError(t, err)
	h := &hub{
		t: t, repos: t.TempDir(), files: map[string][]byte{}, redirects: map[string]string{},
		ip: func(int) string { return publicIP },
	}
	h.git = &cgi.Handler{
		Path: filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend"),
		Env:  []string{"GIT_PROJECT_ROOT=" + h.repos, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "HOME=" + h.repos},
	}
	h.srv = httptest.NewTLSServer(h)
	t.Cleanup(h.srv.Close)
	h.caFile = filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(h.caFile, pem.EncodeToMemory(&pem.Block{
		Type: "CERTIFICATE", Bytes: h.srv.Certificate().Raw,
	}), 0o600))
	return h
}

func (h *hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	h.requests++
	h.active++
	h.maxActive = max(h.maxActive, h.active)
	hold, target, body := h.hold, h.redirects[r.URL.Path], h.files[r.URL.Path]
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.active--
		h.mu.Unlock()
	}()
	if hold != nil {
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
	}
	switch {
	case target != "":
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		w.Header().Set("Location", target)
		w.WriteHeader(http.StatusFound)
	case body != nil:
		_, _ = w.Write(body)
	case strings.Contains(r.URL.Path, ".git/"):
		h.git.ServeHTTP(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (h *hub) lookup(context.Context, string) ([]net.IPAddr, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ip := h.ip(h.n)
	h.n++
	return []net.IPAddr{{IP: net.ParseIP(ip)}}, nil
}

func (h *hub) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	h.mu.Lock()
	h.dialed = append(h.dialed, addr)
	h.mu.Unlock()
	return (&net.Dialer{}).DialContext(ctx, network, h.srv.Listener.Addr().String())
}

func (h *hub) stats() (requests, active, maxActive int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.requests, h.active, h.maxActive
}

// serve 在 path 上提供 body，返回它的地址与校验值。
func (h *hub) serve(path string, body []byte) (url, sha string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.files[path] = body
	sum := sha256.Sum256(body)
	return hubURL + path, hex.EncodeToString(sum[:])
}

func (h *hub) redirect(path, target string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.redirects[path] = target
}

// holdRequests 让之后的请求停住，直到调用返回的函数。
func (h *hub) holdRequests() (release func()) {
	ch := make(chan struct{})
	h.mu.Lock()
	h.hold = ch
	h.mu.Unlock()
	var once sync.Once
	release = func() {
		once.Do(func() {
			h.mu.Lock()
			h.hold = nil
			h.mu.Unlock()
			close(ch)
		})
	}
	h.t.Cleanup(release)
	return release
}

// repo 是 hub 上的一个 git 仓库与它的工作区。
type repo struct {
	t    *testing.T
	work string
	url  string
}

func (h *hub) repo(name string) *repo {
	h.t.Helper()
	bare := filepath.Join(h.repos, name+".git")
	r := &repo{t: h.t, work: h.t.TempDir(), url: hubURL + "/" + name + ".git"}
	r.git("init", "-q", "--bare", "--initial-branch=main", bare)
	r.git("--git-dir="+bare, "config", "uploadpack.allowAnySHA1InWant", "true")
	r.git("init", "-q", "--initial-branch=main", ".")
	r.git("remote", "add", "origin", bare)
	return r
}

func (r *repo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.work
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	require.NoError(r.t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

// commit 写入这些文件并推到 main，返回提交。
func (r *repo) commit(files map[string]string) string {
	r.t.Helper()
	writeFiles(r.t, r.work, files)
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "change")
	r.git("push", "-q", "origin", "HEAD:main")
	return r.git("rev-parse", "HEAD")
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		full := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}
}

func under(prefix string, files map[string]string) map[string]string {
	out := make(map[string]string, len(files))
	for name, content := range files {
		out[prefix+"/"+name] = content
	}
	return out
}

func tarGz(t *testing.T, headers []tar.Header, contents ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for i, hdr := range headers {
		var body string
		if i < len(contents) {
			body = contents[i]
		}
		hdr.Mode = 0o644
		hdr.Size = int64(len(body))
		require.NoError(t, tw.WriteHeader(&hdr))
		_, err := io.WriteString(tw, body)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return buf.Bytes()
}

func archiveOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var headers []tar.Header
	var contents []string
	for name, content := range files {
		headers = append(headers, tar.Header{Name: name, Typeflag: tar.TypeReg})
		contents = append(contents, content)
	}
	return tarGz(t, headers, contents...)
}

// fixture 是一份接在 hub 上的服务；数据库只有 repo mock，没有声明期望的调用当场失败。
type fixture struct {
	t       *testing.T
	svc     *pluginUISvc
	objects *mock_sync_repo.MockSyncObjectRepo
	tempDir string
}

func newFixture(t *testing.T, h *hub) *fixture {
	t.Helper()
	testutils.Redis(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(gomock.NewController(t))
	previous := sync_repo.SyncObject()
	sync_repo.RegisterSyncObject(objects)
	t.Cleanup(func() { sync_repo.RegisterSyncObject(previous) })
	f := &fixture{t: t, svc: newReplica(h), objects: objects, tempDir: t.TempDir()}
	t.Setenv("TMPDIR", f.tempDir)
	t.Cleanup(func() { assert.Empty(t, f.leftovers(), "临时文件都已清理") })
	return f
}

// newReplica 造一个副本；同一个测试里的几个副本共用同一台 Redis。
func newReplica(h *hub) *pluginUISvc {
	roots := x509.NewCertPool()
	roots.AddCert(h.srv.Certificate())
	return newService(Config{LookupIP: h.lookup, Dial: h.dial, RootCAs: roots, SSLCAInfo: h.caFile})
}

func (f *fixture) leftovers() []string {
	f.t.Helper()
	found, err := filepath.Glob(filepath.Join(f.tempDir, tempDirPrefix+"*"))
	require.NoError(f.t, err)
	return found
}

// noPlugins 让账号里没有别的插件，其余调用照旧交给 mock。
type noPlugins struct{ sync_repo.SyncObjectRepo }

func (noPlugins) ListByKinds(context.Context, int64, []string) ([]*sync_entity.SyncObject, error) {
	return nil, nil
}

// preview 在没有别的插件的账号里预览；关心别的插件的用例直接调 svc.Preview。
func (f *fixture) preview(req syncwire.PluginPreviewRequest) (*syncwire.PluginPreview, error) {
	sync_repo.RegisterSyncObject(noPlugins{f.objects})
	defer sync_repo.RegisterSyncObject(f.objects)
	return f.svc.Preview(context.Background(), testUserID, req)
}

// bizCode 取出业务码；清单问题单独成类，其余错误返回 0。
func bizCode(err error) int {
	var manifest *ManifestError
	if errors.As(err, &manifest) {
		return code.PluginManifestInvalid
	}
	var e *httputils.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return 0
}

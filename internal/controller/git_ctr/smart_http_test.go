package git_ctr

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/git_repo_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/personal_token_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/git_repo_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/git_repo_svc"
	"github.com/agentre-hub/agentre-server/internal/service/personal_token_svc"
)

// memGitRepoRepo 是专供真实 git 客户端集成测试用的内存仓储。
type memGitRepoRepo struct {
	mu     sync.Mutex
	nextID int64
	rows   map[int64]*git_repo_entity.GitRepo
}

func newMemGitRepoRepo() *memGitRepoRepo {
	return &memGitRepoRepo{nextID: 1, rows: map[int64]*git_repo_entity.GitRepo{}}
}

func (m *memGitRepoRepo) Find(_ context.Context, id int64) (*git_repo_entity.GitRepo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.rows[id]
	if r == nil {
		return nil, nil
	}
	cp := *r
	return &cp, nil
}

func (m *memGitRepoRepo) FindByProject(_ context.Context, userID int64, projectSyncID string) (*git_repo_entity.GitRepo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		if r.UserID == userID && r.ProjectSyncID == projectSyncID {
			cp := *r
			return &cp, nil
		}
	}
	return nil, nil
}

func (m *memGitRepoRepo) ListByUser(_ context.Context, userID int64) ([]*git_repo_entity.GitRepo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*git_repo_entity.GitRepo
	for _, r := range m.rows {
		if r.UserID == userID {
			cp := *r
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (m *memGitRepoRepo) Create(_ context.Context, row *git_repo_entity.GitRepo) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	row.ID = m.nextID
	m.nextID++
	cp := *row
	m.rows[row.ID] = &cp
	return nil
}

func (m *memGitRepoRepo) UpdateStatus(_ context.Context, id int64, status int8, nowMs int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.rows[id]; r != nil {
		r.Status = status
		r.Updatetime = nowMs
	}
	return nil
}

func (m *memGitRepoRepo) UpdateSizeAndBranch(_ context.Context, id int64, sizeBytes int64, defaultBranch string, nowMs int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.rows[id]; r != nil {
		r.SizeBytes = sizeBytes
		r.DefaultBranch = defaultBranch
		r.Updatetime = nowMs
	}
	return nil
}

func (m *memGitRepoRepo) UpdateUpstreamConfig(_ context.Context, id int64, upstreamURL, tokenEnc, upstreamState string, nowMs int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.rows[id]; r != nil {
		r.UpstreamURL = upstreamURL
		r.UpstreamTokenEnc = tokenEnc
		r.UpstreamState = upstreamState
		r.Updatetime = nowMs
	}
	return nil
}

func (m *memGitRepoRepo) UpdateSyncStatus(_ context.Context, id int64, syncAt int64, ok bool, errCode, errDetail, upstreamState, pendingPushBranch string, nowMs int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.rows[id]; r != nil {
		r.LastSyncAt = syncAt
		r.LastSyncOk = ok
		r.LastSyncErrorCode = errCode
		r.LastSyncErrorDetail = errDetail
		r.UpstreamState = upstreamState
		r.PendingPushBranch = pendingPushBranch
		r.Updatetime = nowMs
	}
	return nil
}

func (m *memGitRepoRepo) UpdateUpstreamToken(_ context.Context, id int64, tokenEnc string, nowMs int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.rows[id]; r != nil {
		r.UpstreamTokenEnc = tokenEnc
		r.Updatetime = nowMs
	}
	return nil
}

func (m *memGitRepoRepo) ListEnabledWithUpstream(_ context.Context, afterID int64, limit int) ([]*git_repo_entity.GitRepo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*git_repo_entity.GitRepo
	for _, r := range m.rows {
		if r.Status == git_repo_entity.StatusEnabled && r.UpstreamURL != "" && r.ID > afterID {
			cp := *r
			out = append(out, &cp)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (m *memGitRepoRepo) ListWithUpstreamToken(_ context.Context, afterID int64, limit int) ([]*git_repo_entity.GitRepo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*git_repo_entity.GitRepo
	for _, r := range m.rows {
		if r.UpstreamTokenEnc != "" && r.ID > afterID {
			cp := *r
			out = append(out, &cp)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (m *memGitRepoRepo) Delete(_ context.Context, id int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.rows[id]; !ok {
		return false, nil
	}
	delete(m.rows, id)
	return true, nil
}

func (m *memGitRepoRepo) SumSizeByUser(_ context.Context, userID int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var total int64
	for _, r := range m.rows {
		if r.UserID == userID {
			total += r.SizeBytes
		}
	}
	return total, nil
}

// simplePATResolver 按明文映射个人令牌，便于测试不同范围。
type simplePATResolver struct {
	mu     sync.Mutex
	tokens map[string]*device_svc.Principal
}

func (s *simplePATResolver) ResolveBearer(_ context.Context, token string) (*device_svc.Principal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.tokens[token]
	if !ok {
		return nil, device_svc.ErrBearerInvalid
	}
	cp := *p
	return &cp, nil
}

type allowAllGate struct{}

func (allowAllGate) Check(_ context.Context, _ int64) error { return nil }

type gitHarness struct {
	server  *httptest.Server
	svc     git_repo_svc.GitRepoSvc
	repoDB  *memGitRepoRepo
	devices *mock_device_repo.MockDeviceRepo
	syncObj *mock_sync_repo.MockSyncObjectRepo
	pats    *simplePATResolver
	dataDir string
}

func newGitHarness(t *testing.T, customLogger *zap.Logger) *gitHarness {
	t.Helper()
	return newGitHarnessWithLocker(t, customLogger, nil)
}

func newGitHarnessWithLocker(t *testing.T, customLogger *zap.Logger, locker git_repo_svc.PushLocker) *gitHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)

	ctrl := gomock.NewController(t)
	devices := mock_device_repo.NewMockDeviceRepo(ctrl)
	syncObj := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	repoDB := newMemGitRepoRepo()

	git_repo_repo.RegisterGitRepo(repoDB)
	device_repo.RegisterDevice(devices)
	sync_repo.RegisterSyncObject(syncObj)
	t.Cleanup(func() {
		git_repo_repo.RegisterGitRepo(nil)
		device_repo.RegisterDevice(nil)
		sync_repo.RegisterSyncObject(nil)
		runtimesettings.Set(runtimesettings.Defaults())
	})

	dataDir := t.TempDir()
	pats := &simplePATResolver{tokens: map[string]*device_svc.Principal{}}
	svc := git_repo_svc.New(git_repo_svc.Config{
		DataDir:   dataDir,
		CredStore: git_repo_svc.NewMemoryCredStore(),
		Gate:      allowAllGate{},
		PAT:       pats,
		Locker:    locker,
	})

	ctr := New(svc)
	engine := gin.New()
	if customLogger != nil {
		engine.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(logger.WithContextLogger(c.Request.Context(), customLogger))
			c.Next()
		})
	}
	engine.Any("/git/*rest", ctr.ServeSmartHTTP)

	srv := httptest.NewServer(engine)
	t.Cleanup(srv.Close)

	return &gitHarness{
		server:  srv,
		svc:     svc,
		repoDB:  repoDB,
		devices: devices,
		syncObj: syncObj,
		pats:    pats,
		dataDir: dataDir,
	}
}

func runGit(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Tester",
		"GIT_AUTHOR_EMAIL=tester@example.com",
		"GIT_COMMITTER_NAME=Tester",
		"GIT_COMMITTER_EMAIL=tester@example.com",
	)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func authURL(rawBase, project, password string) string {
	u, _ := url.Parse(rawBase)
	u.User = url.UserPassword("ignored-user", password)
	u.Path = "/git/" + project + ".git"
	return u.String()
}

func TestSmartHTTP_RealGit_PushCloneFetchShallowAndLargePush(t *testing.T) {
	h := newGitHarness(t, nil)
	ctx := context.Background()

	h.syncObj.EXPECT().Find(gomock.Any(), int64(7), "proj-1").Return(&sync_entity.SyncObject{
		UserID: 7, SyncID: "proj-1", Kind: syncwire.KindProject,
	}, nil)
	_, err := h.svc.Enable(ctx, 7, "proj-1", git_repo_svc.EnableInput{})
	require.NoError(t, err)

	cred, err := h.svc.IssueCredential(ctx, 7, 10, device_entity.KindDesktop)
	require.NoError(t, err)
	h.devices.EXPECT().Find(gomock.Any(), int64(10)).Return(&device_entity.Device{
		ID: 10, UserID: 7, Kind: device_entity.KindDesktop, Status: consts.ACTIVE,
	}, nil).AnyTimes()

	remote := authURL(h.server.URL, "proj-1", cred.Password)

	// 1. 初始化本地仓库、提交并推送（测试初始 push + default_branch + size_bytes）
	work := t.TempDir()
	out, err := runGit(t, work, "init", "-b", "main")
	require.NoError(t, err, out)
	require.NoError(t, os.WriteFile(filepath.Join(work, "hello.txt"), []byte("hello world\n"), 0o600))
	out, err = runGit(t, work, "add", "hello.txt")
	require.NoError(t, err, out)
	out, err = runGit(t, work, "commit", "-m", "initial")
	require.NoError(t, err, out)
	out, err = runGit(t, work, "remote", "add", "origin", remote)
	require.NoError(t, err, out)
	out, err = runGit(t, work, "push", "-u", "origin", "main")
	require.NoError(t, err, out)

	row, err := h.repoDB.FindByProject(ctx, 7, "proj-1")
	require.NoError(t, err)
	assert.Equal(t, "main", row.DefaultBranch)
	assert.Greater(t, row.SizeBytes, int64(0))

	// 2. Clone
	cloned := filepath.Join(t.TempDir(), "clone")
	out, err = runGit(t, t.TempDir(), "clone", remote, cloned)
	require.NoError(t, err, out)
	got, err := os.ReadFile(filepath.Join(cloned, "hello.txt"))
	require.NoError(t, err)
	assert.Equal(t, "hello world\n", string(got))

	// 3. 大一点的提交（512 KiB 随机不可压缩数据）+ fetch + shallow clone
	blob := make([]byte, 512*1024)
	_, err = rand.Read(blob)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(work, "blob.bin"), blob, 0o600))
	out, err = runGit(t, work, "add", "blob.bin")
	require.NoError(t, err, out)
	out, err = runGit(t, work, "commit", "-m", "add blob")
	require.NoError(t, err, out)
	out, err = runGit(t, work, "push", "origin", "main")
	require.NoError(t, err, out)

	out, err = runGit(t, cloned, "fetch", "origin")
	require.NoError(t, err, out)

	shallow := filepath.Join(t.TempDir(), "shallow")
	out, err = runGit(t, t.TempDir(), "clone", "--depth=1", remote, shallow)
	require.NoError(t, err, out)
	cnt, err := runGit(t, shallow, "rev-list", "--count", "HEAD")
	require.NoError(t, err, cnt)
	assert.Equal(t, "1\n", cnt)

	// 4. 从浅克隆推送：git 会在命令列表前先发 "shallow <oid>" 行，不能当成畸形请求。
	require.NoError(t, os.WriteFile(filepath.Join(shallow, "s.txt"), []byte("s\n"), 0o600))
	for _, args := range [][]string{
		{"checkout", "-b", "from-shallow"},
		{"add", "s.txt"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-m", "from shallow"},
		{"push", "origin", "from-shallow"},
	} {
		out, err = runGit(t, shallow, args...)
		require.NoError(t, err, out)
	}
}

func TestSmartHTTP_RealGit_QuotaRejectedWithSidebandReason(t *testing.T) {
	h := newGitHarness(t, nil)
	ctx := context.Background()

	h.syncObj.EXPECT().Find(gomock.Any(), int64(7), "proj-q").Return(&sync_entity.SyncObject{
		UserID: 7, SyncID: "proj-q", Kind: syncwire.KindProject,
	}, nil)
	_, err := h.svc.Enable(ctx, 7, "proj-q", git_repo_svc.EnableInput{})
	require.NoError(t, err)

	// 将配额压到 64 KiB
	vals := runtimesettings.Defaults()
	vals.GitQuotaBytes = 64 * 1024
	runtimesettings.Set(vals)

	cred, err := h.svc.IssueCredential(ctx, 7, 10, device_entity.KindDesktop)
	require.NoError(t, err)
	h.devices.EXPECT().Find(gomock.Any(), int64(10)).Return(&device_entity.Device{
		ID: 10, UserID: 7, Kind: device_entity.KindDesktop, Status: consts.ACTIVE,
	}, nil).AnyTimes()

	work := t.TempDir()
	out, err := runGit(t, work, "init", "-b", "main")
	require.NoError(t, err, out)
	big := make([]byte, 256*1024)
	_, err = rand.Read(big)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(work, "big.bin"), big, 0o600))
	out, err = runGit(t, work, "add", "big.bin")
	require.NoError(t, err, out)
	out, err = runGit(t, work, "commit", "-m", "too big")
	require.NoError(t, err, out)

	remote := authURL(h.server.URL, "proj-q", cred.Password)
	out, err = runGit(t, work, "push", remote, "main")
	require.Error(t, err, "over-quota push must fail")
	assert.NotContains(t, out, "The requested URL returned error: 500", "must not return bare 500: %s", out)
	assert.Contains(t, out, "maximum allowed size", "git client should receive sideband reason: %s", out)
}

func TestSmartHTTP_RealGit_ScopesForeignRepoRevokedDeviceAndDumbRefused(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	h := newGitHarness(t, zap.New(core))
	ctx := context.Background()

	// 账号 7 的仓库
	h.syncObj.EXPECT().Find(gomock.Any(), int64(7), "proj-7").Return(&sync_entity.SyncObject{
		UserID: 7, SyncID: "proj-7", Kind: syncwire.KindProject,
	}, nil)
	_, err := h.svc.Enable(ctx, 7, "proj-7", git_repo_svc.EnableInput{})
	require.NoError(t, err)

	patRead := personal_token_svc.TokenPrefix + "read-only-secret-xyz"
	patWrite := personal_token_svc.TokenPrefix + "write-secret-xyz"
	patOtherUser := personal_token_svc.TokenPrefix + "other-user-secret-xyz"
	patNoGit := personal_token_svc.TokenPrefix + "no-git-secret-xyz"
	h.pats.tokens[patRead] = &device_svc.Principal{AccountID: 7, Kind: device_svc.KindPersonalToken, Scopes: []string{personal_token_entity.ScopeGitRead}}
	h.pats.tokens[patWrite] = &device_svc.Principal{AccountID: 7, Kind: device_svc.KindPersonalToken, Scopes: []string{personal_token_entity.ScopeGitWrite}}
	h.pats.tokens[patOtherUser] = &device_svc.Principal{AccountID: 8, Kind: device_svc.KindPersonalToken, Scopes: []string{personal_token_entity.ScopeGitWrite}}
	h.pats.tokens[patNoGit] = &device_svc.Principal{AccountID: 7, Kind: device_svc.KindPersonalToken, Scopes: []string{personal_token_entity.ScopeRead}}

	// 无认证 → 401 + WWW-Authenticate
	resp, err := http.Get(h.server.URL + "/git/proj-7.git/info/refs?service=git-upload-pack")
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("WWW-Authenticate"), "Basic")

	// Dumb HTTP 拒绝 → 403
	req, _ := http.NewRequest(http.MethodGet, h.server.URL+"/git/proj-7.git/info/refs", nil)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("u:"+patRead)))
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	// 无 git 范围 → 403
	req, _ = http.NewRequest(http.MethodGet, h.server.URL+"/git/proj-7.git/info/refs?service=git-upload-pack", nil)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("u:"+patNoGit)))
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	// 只有 git:read → push 403，clone 允许
	req, _ = http.NewRequest(http.MethodGet, h.server.URL+"/git/proj-7.git/info/refs?service=git-receive-pack", nil)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("u:"+patRead)))
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	// 其它账号访问 → 404
	req, _ = http.NewRequest(http.MethodGet, h.server.URL+"/git/proj-7.git/info/refs?service=git-upload-pack", nil)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("u:"+patOtherUser)))
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)

	// 已撤销设备的短期凭据 → 401
	cred, err := h.svc.IssueCredential(ctx, 7, 20, device_entity.KindAgentred)
	require.NoError(t, err)
	h.devices.EXPECT().Find(gomock.Any(), int64(20)).Return(&device_entity.Device{
		ID: 20, UserID: 7, Kind: device_entity.KindAgentred, Status: consts.DELETE,
	}, nil)
	req, _ = http.NewRequest(http.MethodGet, h.server.URL+"/git/proj-7.git/info/refs?service=git-upload-pack", nil)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("u:"+cred.Password)))
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	// 断言任何日志行都不包含 Authorization 头、凭据或个人令牌明文
	secrets := []string{patRead, patWrite, patOtherUser, patNoGit, cred.Password, "Authorization"}
	for _, entry := range logs.All() {
		var buf bytes.Buffer
		buf.WriteString(entry.Message)
		for _, f := range entry.Context {
			buf.WriteString(" ")
			buf.WriteString(f.Key)
			buf.WriteString("=")
			buf.WriteString(f.String)
		}
		line := buf.String()
		for _, s := range secrets {
			assert.NotContains(t, line, s, "secret must never be logged")
		}
	}
	_ = time.Now()
}

type fakeFailLimiter struct {
	limit int
	count int
}

func (f *fakeFailLimiter) RecordFailure(_ context.Context, _ string) bool {
	f.count++
	return f.count > f.limit
}

func TestSmartHTTP_HiddenRefsZeroQuotaAndRateLimit(t *testing.T) {
	h := newGitHarness(t, nil)
	ctx := context.Background()

	h.syncObj.EXPECT().Find(gomock.Any(), int64(7), "proj-h").Return(&sync_entity.SyncObject{
		UserID: 7, SyncID: "proj-h", Kind: syncwire.KindProject,
	}, nil)
	_, err := h.svc.Enable(ctx, 7, "proj-h", git_repo_svc.EnableInput{})
	require.NoError(t, err)

	cred, err := h.svc.IssueCredential(ctx, 7, 10, device_entity.KindDesktop)
	require.NoError(t, err)
	h.devices.EXPECT().Find(gomock.Any(), int64(10)).Return(&device_entity.Device{
		ID: 10, UserID: 7, Kind: device_entity.KindDesktop, Status: consts.ACTIVE,
	}, nil).AnyTimes()

	// 先推一个正常提交，再直接在裸仓库里写一条 refs/agentre/internal 引用，确认对外不可见。
	work := t.TempDir()
	out, err := runGit(t, work, "init", "-b", "main")
	require.NoError(t, err, out)
	require.NoError(t, os.WriteFile(filepath.Join(work, "a.txt"), []byte("a\n"), 0o600))
	out, err = runGit(t, work, "add", "a.txt")
	require.NoError(t, err, out)
	out, err = runGit(t, work, "commit", "-m", "c1")
	require.NoError(t, err, out)
	remote := authURL(h.server.URL, "proj-h", cred.Password)
	out, err = runGit(t, work, "push", remote, "main")
	require.NoError(t, err, out)

	row, err := h.repoDB.FindByProject(ctx, 7, "proj-h")
	require.NoError(t, err)
	bareDir := h.svc.RepoDir(7, row.ID)
	sha, err := runGit(t, bareDir, "rev-parse", "refs/heads/main")
	require.NoError(t, err, sha)
	out, err = runGit(t, bareDir, "update-ref", "refs/agentre/secret", sha[:40])
	require.NoError(t, err, out)

	refsOut, err := runGit(t, work, "ls-remote", remote)
	require.NoError(t, err, refsOut)
	assert.Contains(t, refsOut, "refs/heads/main")
	assert.NotContains(t, refsOut, "refs/agentre/secret", "refs/agentre/* must be hidden")

	// 配额已耗尽（remaining == 0）：推送被拒并返回可读 sideband 错误，不返回裸 500。
	vals := runtimesettings.Defaults()
	vals.GitQuotaBytes = row.SizeBytes
	runtimesettings.Set(vals)
	require.NoError(t, os.WriteFile(filepath.Join(work, "b.txt"), []byte("b\n"), 0o600))
	out, err = runGit(t, work, "add", "b.txt")
	require.NoError(t, err, out)
	out, err = runGit(t, work, "commit", "-m", "c2")
	require.NoError(t, err, out)
	out, err = runGit(t, work, "push", remote, "main")
	require.Error(t, err)
	assert.NotContains(t, out, "The requested URL returned error: 500")
	assert.Contains(t, out, "storage quota exceeded", "got: %s", out)

	// 鉴权失败限流：超过阈值返回 429 + Retry-After。
	lim := &fakeFailLimiter{limit: 2}
	ctr := New(h.svc)
	ctr.limiter = lim
	engine := gin.New()
	engine.Any("/git/*rest", ctr.ServeSmartHTTP)
	srv := httptest.NewServer(engine)
	defer srv.Close()

	for i := 0; i < 3; i++ {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/git/proj-h.git/info/refs?service=git-upload-pack", nil)
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("u:wrong-secret")))
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		if i < 2 {
			assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
		} else {
			assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
			assert.Equal(t, "60", resp.Header.Get("Retry-After"))
		}
	}
}

func TestSmartHTTP_RealGit_ForcePushAndDeleteDefaultVsFeature(t *testing.T) {
	h := newGitHarness(t, nil)
	ctx := context.Background()

	h.syncObj.EXPECT().Find(gomock.Any(), int64(7), "proj-fp").Return(&sync_entity.SyncObject{
		UserID: 7, SyncID: "proj-fp", Kind: syncwire.KindProject,
	}, nil)
	_, err := h.svc.Enable(ctx, 7, "proj-fp", git_repo_svc.EnableInput{})
	require.NoError(t, err)

	cred, err := h.svc.IssueCredential(ctx, 7, 10, device_entity.KindDesktop)
	require.NoError(t, err)
	h.devices.EXPECT().Find(gomock.Any(), int64(10)).Return(&device_entity.Device{
		ID: 10, UserID: 7, Kind: device_entity.KindDesktop, Status: consts.ACTIVE,
	}, nil).AnyTimes()

	remote := authURL(h.server.URL, "proj-fp", cred.Password)
	work := t.TempDir()

	// 1. 默认分支尚未确定（空仓库）：首次推送 main 应成功并确定默认分支为 main。
	out, err := runGit(t, work, "init", "-b", "main")
	require.NoError(t, err, out)
	require.NoError(t, os.WriteFile(filepath.Join(work, "f.txt"), []byte("v1\n"), 0o600))
	out, err = runGit(t, work, "add", "f.txt")
	require.NoError(t, err, out)
	out, err = runGit(t, work, "commit", "-m", "c1")
	require.NoError(t, err, out)
	out, err = runGit(t, work, "remote", "add", "origin", remote)
	require.NoError(t, err, out)
	out, err = runGit(t, work, "push", "-u", "origin", "main")
	require.NoError(t, err, out)

	row, err := h.repoDB.FindByProject(ctx, 7, "proj-fp")
	require.NoError(t, err)
	require.Equal(t, "main", row.DefaultBranch)

	// 2. 创建 feature 分支并推送，随后 amend 强推 feature → 必须允许。
	out, err = runGit(t, work, "checkout", "-b", "feature")
	require.NoError(t, err, out)
	require.NoError(t, os.WriteFile(filepath.Join(work, "feat.txt"), []byte("feat1\n"), 0o600))
	out, err = runGit(t, work, "add", "feat.txt")
	require.NoError(t, err, out)
	out, err = runGit(t, work, "commit", "-m", "feat1")
	require.NoError(t, err, out)
	out, err = runGit(t, work, "push", "-u", "origin", "feature")
	require.NoError(t, err, out)

	require.NoError(t, os.WriteFile(filepath.Join(work, "feat.txt"), []byte("feat1-amended\n"), 0o600))
	out, err = runGit(t, work, "commit", "-a", "--amend", "-m", "feat1-amended")
	require.NoError(t, err, out)
	out, err = runGit(t, work, "push", "--force", "origin", "feature")
	require.NoError(t, err, "force push to feature branch must succeed: %s", out)

	// 3. 强推默认分支 main → 必须拒绝。
	out, err = runGit(t, work, "checkout", "main")
	require.NoError(t, err, out)
	require.NoError(t, os.WriteFile(filepath.Join(work, "f.txt"), []byte("v1-amended\n"), 0o600))
	out, err = runGit(t, work, "commit", "-a", "--amend", "-m", "c1-amended")
	require.NoError(t, err, out)
	out, err = runGit(t, work, "push", "--force", "origin", "main")
	require.Error(t, err, "force push to default branch must be refused: %s", out)

	// 4. 同一次推送同时包含默认分支与 feature 分支（强推）→ 必须拒绝。
	out, err = runGit(t, work, "checkout", "feature")
	require.NoError(t, err, out)
	require.NoError(t, os.WriteFile(filepath.Join(work, "feat.txt"), []byte("feat1-amended-2\n"), 0o600))
	out, err = runGit(t, work, "commit", "-a", "--amend", "-m", "feat1-amended-2")
	require.NoError(t, err, out)
	out, err = runGit(t, work, "push", "--force", "origin", "main", "feature")
	require.Error(t, err, "force push touching both default and feature must be refused: %s", out)

	// 5. 删除默认分支 main → 必须拒绝。
	out, err = runGit(t, work, "push", "origin", "--delete", "main")
	require.Error(t, err, "deleting default branch must be refused: %s", out)

	// 6. 删除 feature 分支 → 必须允许。
	out, err = runGit(t, work, "push", "origin", "--delete", "feature")
	require.NoError(t, err, "deleting feature branch must succeed: %s", out)

	// 7. 默认分支尚未记录（DefaultBranch == ""）时，强推已存在的分支不误拦。
	require.NoError(t, h.repoDB.UpdateSizeAndBranch(ctx, row.ID, row.SizeBytes, "", time.Now().UnixMilli()))
	out, err = runGit(t, work, "push", "--force", "origin", "main")
	require.NoError(t, err, "when default branch is not yet known, push should not be blocked: %s", out)

	// 8. 畸形 receive-pack 请求体 → 400 Bad Request。
	for _, body := range []string{
		"zzzz",                         // 非法 hex 长度
		"0002",                         // 长度 < 4（非 flush）
		"0020short",                    // 截断的 pkt-line
		"0010not-a-valid\n0000",        // 命令格式错误
		"0005a0000",                    // 非法命令
		strings.Repeat("00081234", 10), // 缺少 0000 结束且格式错误
	} {
		req, _ := http.NewRequest(http.MethodPost, h.server.URL+"/git/proj-fp.git/git-receive-pack", strings.NewReader(body))
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("u:"+cred.Password)))
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equalf(t, http.StatusBadRequest, resp.StatusCode, "malformed receive-pack body %q must return 400", body)
	}
}

// Given 一次少于 100 个对象的推送（git 默认 unpackLimit 会把它拆成松散对象，增量在磁盘上
// 被还原成完整对象，体积可远超推送的输入上限）；Then 托管仓库按原包保存，不拆成松散对象。
func TestSmartHTTP_RealGit_SmallPushKeptAsPack(t *testing.T) {
	h := newGitHarness(t, nil)
	ctx := context.Background()

	h.syncObj.EXPECT().Find(gomock.Any(), int64(7), "proj-pack").Return(&sync_entity.SyncObject{
		UserID: 7, SyncID: "proj-pack", Kind: syncwire.KindProject,
	}, nil)
	_, err := h.svc.Enable(ctx, 7, "proj-pack", git_repo_svc.EnableInput{})
	require.NoError(t, err)
	cred, err := h.svc.IssueCredential(ctx, 7, 10, device_entity.KindDesktop)
	require.NoError(t, err)
	h.devices.EXPECT().Find(gomock.Any(), int64(10)).Return(&device_entity.Device{
		ID: 10, UserID: 7, Kind: device_entity.KindDesktop, Status: consts.ACTIVE,
	}, nil).AnyTimes()

	work := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(work, "f.txt"), []byte("v1\n"), 0o600))
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"remote", "add", "origin", authURL(h.server.URL, "proj-pack", cred.Password)},
		{"add", "f.txt"},
		{"commit", "-m", "c1"},
		{"push", "-u", "origin", "main"},
	} {
		out, err := runGit(t, work, args...)
		require.NoError(t, err, out)
	}

	row, err := h.repoDB.FindByProject(ctx, 7, "proj-pack")
	require.NoError(t, err)
	objects := filepath.Join(h.svc.RepoDir(7, row.ID), "objects")
	entries, err := os.ReadDir(objects)
	require.NoError(t, err)
	for _, e := range entries {
		if e.IsDir() && len(e.Name()) == 2 {
			t.Fatalf("pushed objects were exploded into loose objects under %s", e.Name())
		}
	}
	packs, err := filepath.Glob(filepath.Join(objects, "pack", "*.pack"))
	require.NoError(t, err)
	require.NotEmpty(t, packs)
}

// hookPushLocker 在拿到推送锁的那一刻执行 onLock：模拟「排队等锁期间，前一次推送已落定默认分支」。
type hookPushLocker struct {
	mu     sync.Mutex
	onLock func()
}

func (l *hookPushLocker) Lock(_ context.Context, _ int64) (func(), error) {
	l.mu.Lock()
	fn := l.onLock
	l.onLock = nil
	l.mu.Unlock()
	if fn != nil {
		fn()
	}
	return func() {}, nil
}

// Given 推送进来时库里还没记默认分支，排队等锁期间前一次推送把它落定为 main；
// When 拿到锁后强推 main；Then 按拿锁后的默认分支保护，拒绝强推。
func TestSmartHTTP_RealGit_DefaultBranchReadAfterPushLock(t *testing.T) {
	locker := &hookPushLocker{}
	h := newGitHarnessWithLocker(t, nil, locker)
	ctx := context.Background()

	h.syncObj.EXPECT().Find(gomock.Any(), int64(7), "proj-lock").Return(&sync_entity.SyncObject{
		UserID: 7, SyncID: "proj-lock", Kind: syncwire.KindProject,
	}, nil)
	_, err := h.svc.Enable(ctx, 7, "proj-lock", git_repo_svc.EnableInput{})
	require.NoError(t, err)
	cred, err := h.svc.IssueCredential(ctx, 7, 10, device_entity.KindDesktop)
	require.NoError(t, err)
	h.devices.EXPECT().Find(gomock.Any(), int64(10)).Return(&device_entity.Device{
		ID: 10, UserID: 7, Kind: device_entity.KindDesktop, Status: consts.ACTIVE,
	}, nil).AnyTimes()

	work := t.TempDir()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"remote", "add", "origin", authURL(h.server.URL, "proj-lock", cred.Password)},
	} {
		out, err := runGit(t, work, args...)
		require.NoError(t, err, out)
	}
	require.NoError(t, os.WriteFile(filepath.Join(work, "f.txt"), []byte("v1\n"), 0o600))
	for _, args := range [][]string{{"add", "f.txt"}, {"commit", "-m", "c1"}, {"push", "-u", "origin", "main"}} {
		out, err := runGit(t, work, args...)
		require.NoError(t, err, out)
	}
	row, err := h.repoDB.FindByProject(ctx, 7, "proj-lock")
	require.NoError(t, err)
	require.Equal(t, "main", row.DefaultBranch)

	// 推送解析仓库时库里还是空默认分支；拿到锁的那一刻前一次推送已把它记成 main。
	require.NoError(t, h.repoDB.UpdateSizeAndBranch(ctx, row.ID, row.SizeBytes, "", time.Now().UnixMilli()))
	locker.mu.Lock()
	locker.onLock = func() {
		_ = h.repoDB.UpdateSizeAndBranch(ctx, row.ID, row.SizeBytes, "main", time.Now().UnixMilli())
	}
	locker.mu.Unlock()

	require.NoError(t, os.WriteFile(filepath.Join(work, "f.txt"), []byte("v1-amended\n"), 0o600))
	out, err := runGit(t, work, "commit", "-a", "--amend", "-m", "c1-amended")
	require.NoError(t, err, out)
	out, err = runGit(t, work, "push", "--force", "origin", "main")
	require.Error(t, err, "force push to the default branch settled while waiting for the lock must be refused: %s", out)
}

func TestReceivePackArgs_GCAutoDetachAndDefaultProtection(t *testing.T) {
	protected := receivePackArgs("/srv/git/1/2.git", 1024, true)
	assert.Contains(t, protected, "gc.autoDetach=false")
	assert.Contains(t, protected, "receive.denyNonFastForwards=true")
	assert.Contains(t, protected, "receive.denyDeletes=true")

	unprotected := receivePackArgs("/srv/git/1/2.git", 1024, false)
	assert.Contains(t, unprotected, "gc.autoDetach=false")
	assert.Contains(t, unprotected, "receive.denyNonFastForwards=false")
	assert.Contains(t, unprotected, "receive.denyDeletes=false")
}

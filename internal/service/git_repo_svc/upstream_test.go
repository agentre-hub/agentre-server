package git_repo_svc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/gitkit"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/database/redis"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/git_repo_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo/mock_attachment_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/git_repo_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/git_repo_repo/mock_git_repo_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

type fakeUpstreamGitServer struct {
	server        *httptest.Server
	caFile        string
	bareDir       string
	expectedToken string
	redirectTo    atomic.Value // string
	hold          atomic.Value // chan struct{}
	hits          atomic.Int32
}

// holdRequests 让之后的请求一直等到返回的函数被调用（或请求被取消）。用它证明「慢的那份
// 还没完，别的已经返回」，不必拿耗时去猜。
func (f *fakeUpstreamGitServer) holdRequests(t *testing.T) (release func()) {
	t.Helper()
	gate := make(chan struct{})
	release = sync.OnceFunc(func() { close(gate) })
	f.hold.Store(gate)
	t.Cleanup(release)
	return release
}

func (f *fakeUpstreamGitServer) setRedirectTo(target string) {
	f.redirectTo.Store(target)
}

// newFakeUpstreamGitServer 起一台真实 TLS 的 git smart HTTP 上游服务器，支持 Basic 令牌校验、
// 重定向与人为延迟，并返回可交给 http.sslCAInfo 的 CA 证书文件。
func newFakeUpstreamGitServer(t *testing.T, expectedToken string) *fakeUpstreamGitServer {
	t.Helper()
	bareDir := filepath.Join(t.TempDir(), "upstream.git")
	runGitCmd(t, filepath.Dir(bareDir), "init", "--bare", "--initial-branch=main", bareDir)

	// 写入初始提交到 main
	work := t.TempDir()
	runGitCmd(t, work, "init", "--initial-branch=main")
	require.NoError(t, os.WriteFile(filepath.Join(work, "a.txt"), []byte("v1\n"), 0o600))
	runGitCmd(t, work, "add", "a.txt")
	runGitCmd(t, work, "commit", "-m", "initial commit")
	runGitCmd(t, work, "remote", "add", "origin", bareDir)
	runGitCmd(t, work, "push", "origin", "main")
	runGitCmd(t, bareDir, "symbolic-ref", "HEAD", "refs/heads/main")

	fs := &fakeUpstreamGitServer{
		bareDir:       bareDir,
		expectedToken: expectedToken,
	}
	fs.server = httptest.NewTLSServer(http.HandlerFunc(fs.serveHTTP))
	t.Cleanup(fs.server.Close)

	caPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: fs.server.Certificate().Raw,
	})
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(caFile, caPEM, 0o600))
	fs.caFile = caFile
	return fs
}

func (f *fakeUpstreamGitServer) url() string {
	return f.server.URL + "/org/repo.git"
}

// commitOnMain 在上游仓库的 main 分支追加一个提交，返回新 SHA。
func (f *fakeUpstreamGitServer) commitOnMain(t *testing.T, filename, content, msg string) string {
	t.Helper()
	work := t.TempDir()
	runGitCmd(t, work, "clone", f.bareDir, ".")
	require.NoError(t, os.WriteFile(filepath.Join(work, filename), []byte(content), 0o600))
	runGitCmd(t, work, "add", filename)
	runGitCmd(t, work, "commit", "-m", msg)
	sha := runGitCmd(t, work, "rev-parse", "HEAD")
	runGitCmd(t, work, "push", "origin", "main")
	return sha
}

func (f *fakeUpstreamGitServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	f.hits.Add(1)
	if gate, ok := f.hold.Load().(chan struct{}); ok {
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
	}
	if target, _ := f.redirectTo.Load().(string); target != "" {
		http.Redirect(w, r, target, http.StatusFound)
		return
	}
	if f.expectedToken != "" {
		_, pass, ok := r.BasicAuth()
		if !ok || pass != f.expectedToken {
			w.Header().Set("WWW-Authenticate", `Basic realm="upstream"`)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("Authentication failed\n"))
			return
		}
	}

	switch {
	case strings.HasSuffix(r.URL.Path, "/info/refs"):
		svc := r.URL.Query().Get("service")
		if svc != "git-upload-pack" && svc != "git-receive-pack" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		cmd := exec.CommandContext(r.Context(), "git", strings.TrimPrefix(svc, "git-"), "--stateless-rpc", "--advertise-refs", f.bareDir)
		cmd.Env = cleanGitEnv()
		out, err := cmd.Output()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/x-"+svc+"-advertisement")
		header := fmt.Sprintf("# service=%s\n", svc)
		_, _ = fmt.Fprintf(w, "%04x%s0000", len(header)+4, header)
		_, _ = w.Write(out)

	case strings.HasSuffix(r.URL.Path, "/git-upload-pack"):
		f.runRPC(w, r, "upload-pack")
	case strings.HasSuffix(r.URL.Path, "/git-receive-pack"):
		f.runRPC(w, r, "receive-pack")
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeUpstreamGitServer) runRPC(w http.ResponseWriter, r *http.Request, subcmd string) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	cmd := exec.CommandContext(r.Context(), "git", subcmd, "--stateless-rpc", f.bareDir)
	cmd.Env = cleanGitEnv()
	cmd.Stdin = bytes.NewReader(body)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/x-git-"+subcmd+"-result")
	_, _ = w.Write(out.Bytes())
}

func testUpstreamCipher(t *testing.T, keyByte byte, oldKeyBytes ...byte) *providerkey.Cipher {
	t.Helper()
	mk := func(b byte) string {
		return base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string(rune(b)), 32)))
	}
	var olds []string
	for _, b := range oldKeyBytes {
		olds = append(olds, mk(b))
	}
	keys, err := providerkey.ParseKeys(mk(keyByte), olds...)
	require.NoError(t, err)
	return keys.Cipher(providerkey.PurposeGitUpstreamToken)
}

func TestUpstream_EnableCloneFetchMergePushAndErrors(t *testing.T) {
	upstream := newFakeUpstreamGitServer(t, "secret-tok-1")
	cipher := testUpstreamCipher(t, 'k')

	d := newTestSvc(t)
	d.svc.allowPrivateUpstream = true
	d.svc.cipher = cipher
	d.svc.sslCAInfo = upstream.caFile

	ctx := context.Background()
	tok := "secret-tok-1"

	// 1. Enable with upstream + token: answers immediately with cloning, background clone fetches main, token sealed & not returned.
	var storedMu sync.Mutex
	var storedRow *git_repo_entity.GitRepo
	d.syncObjs.EXPECT().Find(gomock.Any(), int64(7), "proj-up").Return(&sync_entity.SyncObject{
		UserID: 7, SyncID: "proj-up", Kind: syncwire.KindProject,
	}, nil)
	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-up").Return(nil, nil)
	d.gitRepos.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *git_repo_entity.GitRepo) error {
		row.ID = 21
		cp := *row
		storedMu.Lock()
		storedRow = &cp
		storedMu.Unlock()
		return nil
	})
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(21)).DoAndReturn(func(_ context.Context, _ int64) (*git_repo_entity.GitRepo, error) {
		storedMu.Lock()
		defer storedMu.Unlock()
		cp := *storedRow
		return &cp, nil
	})
	d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil).Times(2)
	d.gitRepos.EXPECT().UpdateSizeAndBranch(gomock.Any(), int64(21), gomock.Any(), "main", d.nowMs).Return(nil)
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(21), d.nowMs, true, "", "", git_repo_entity.UpstreamStateOK, "", d.nowMs).Return(nil)

	view, err := d.svc.Enable(ctx, 7, "proj-up", EnableInput{
		UpstreamURL:   upstream.url(),
		UpstreamToken: &tok,
	})
	require.NoError(t, err)
	assert.True(t, view.UpstreamTokenSet)
	assert.Equal(t, git_repo_entity.UpstreamStateCloning, view.UpstreamState)
	assert.True(t, view.Empty)
	require.NoError(t, d.svc.WaitBackground(ctx))
	require.NotNil(t, storedRow)
	assert.True(t, providerkey.IsSealed(storedRow.UpstreamTokenEnc))
	assert.NotContains(t, storedRow.UpstreamTokenEnc, tok)

	// 2. Upstream advances → SyncUpstream fast-forwards hosted main.
	newUpSHA := upstream.commitOnMain(t, "b.txt", "v2\n", "upstream advance")
	storedRow.DefaultBranch = "main"
	storedRow.UpstreamState = git_repo_entity.UpstreamStateOK
	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-up").Return(storedRow, nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(21)).Return(storedRow, nil)
	d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil).Times(2)
	d.gitRepos.EXPECT().UpdateSizeAndBranch(gomock.Any(), int64(21), gomock.Any(), "main", d.nowMs).Return(nil)
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(21), d.nowMs, true, "", "", git_repo_entity.UpstreamStateOK, "", d.nowMs).Return(nil)

	synced, err := d.svc.SyncUpstream(ctx, 7, "proj-up")
	require.NoError(t, err)
	assert.True(t, synced.LastSyncOk)
	bareDir := d.svc.RepoDir(7, 21)
	assert.Equal(t, newUpSHA, runGitCmd(t, bareDir, "rev-parse", "refs/heads/main"))

	// 3. Push a feature branch to hosted bare repo, then Merge → pushes main back to upstream.
	work := t.TempDir()
	runGitCmd(t, work, "clone", bareDir, ".")
	runGitCmd(t, work, "checkout", "-b", "feat-1")
	require.NoError(t, os.WriteFile(filepath.Join(work, "feat.txt"), []byte("hello\n"), 0o600))
	runGitCmd(t, work, "add", "feat.txt")
	runGitCmd(t, work, "commit", "-m", "feat commit")
	featSHA := runGitCmd(t, work, "rev-parse", "HEAD")
	runGitCmd(t, work, "push", "origin", "feat-1")

	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-up").Return(storedRow, nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(21)).Return(storedRow, nil)
	d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil).Times(2)
	d.gitRepos.EXPECT().UpdateSizeAndBranch(gomock.Any(), int64(21), gomock.Any(), "main", d.nowMs).Return(nil).Times(2)
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(21), d.nowMs, true, "", "", git_repo_entity.UpstreamStateOK, "", d.nowMs).Return(nil).Times(2)

	mergeRes, err := d.svc.Merge(ctx, 7, "proj-up", MergeInput{
		Base:           "main",
		Source:         "feat-1",
		ExpectedSource: featSHA,
		Method:         gitkit.MergeMethodSquash,
		Title:          "Merge feat-1",
	})
	require.NoError(t, err)
	assert.True(t, mergeRes.Pushed)
	assert.Equal(t, UpstreamResultOK, mergeRes.Upstream.State)
	assert.Equal(t, mergeRes.MergedSHA, runGitCmd(t, upstream.bareDir, "rev-parse", "refs/heads/main"))

	// 4. Bad token on merge → merge succeeds locally, upstream push fails with auth_failed and no token leak.
	badTok := "wrong-token-xyz"
	badEnc, err := cipher.Seal(providerkey.Ref{UserID: 7, SyncID: "proj-up"}, badTok)
	require.NoError(t, err)
	storedRow.UpstreamTokenEnc = badEnc

	runGitCmd(t, work, "checkout", "main")
	runGitCmd(t, work, "pull", "origin", "main")
	runGitCmd(t, work, "checkout", "-b", "feat-2")
	require.NoError(t, os.WriteFile(filepath.Join(work, "feat2.txt"), []byte("hello2\n"), 0o600))
	runGitCmd(t, work, "add", "feat2.txt")
	runGitCmd(t, work, "commit", "-m", "feat2")
	feat2SHA := runGitCmd(t, work, "rev-parse", "HEAD")
	runGitCmd(t, work, "push", "origin", "feat-2")

	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-up").Return(storedRow, nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(21)).Return(storedRow, nil)
	d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil)
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(21), d.nowMs, false, UpstreamErrAuthFailed, gomock.Any(), git_repo_entity.UpstreamStateFailed, "", d.nowMs).Return(nil)
	d.gitRepos.EXPECT().UpdateSizeAndBranch(gomock.Any(), int64(21), gomock.Any(), "main", d.nowMs).Return(nil)
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(21), d.nowMs, false, UpstreamErrAuthFailed, gomock.Any(), git_repo_entity.UpstreamStatePendingPush, "main", d.nowMs).Return(nil)

	mergeRes2, err := d.svc.Merge(ctx, 7, "proj-up", MergeInput{
		Base:           "main",
		Source:         "feat-2",
		ExpectedSource: feat2SHA,
		Method:         gitkit.MergeMethodSquash,
		Title:          "Merge feat-2",
	})
	require.NoError(t, err)
	assert.False(t, mergeRes2.Pushed)
	assert.Equal(t, UpstreamResultFailed, mergeRes2.Upstream.State)
	assert.Equal(t, UpstreamErrAuthFailed, mergeRes2.Upstream.Code)
	assert.NotContains(t, mergeRes2.Upstream.Detail, badTok)
	assert.NotContains(t, mergeRes2.Upstream.Detail, "Authorization:")

	// 5. While pending_push, SyncUpstream when hosted is ahead of upstream is NOT an error!
	goodEnc, err := cipher.Seal(providerkey.Ref{UserID: 7, SyncID: "proj-up"}, tok)
	require.NoError(t, err)
	storedRow.UpstreamTokenEnc = goodEnc
	storedRow.UpstreamState = git_repo_entity.UpstreamStatePendingPush
	storedRow.PendingPushBranch = "main"

	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-up").Return(storedRow, nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(21)).Return(storedRow, nil)
	d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil).Times(2)
	d.gitRepos.EXPECT().UpdateSizeAndBranch(gomock.Any(), int64(21), gomock.Any(), "main", d.nowMs).Return(nil)
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(21), d.nowMs, true, "", "", git_repo_entity.UpstreamStatePendingPush, "main", d.nowMs).Return(nil)

	pendingSync, err := d.svc.SyncUpstream(ctx, 7, "proj-up")
	require.NoError(t, err)
	assert.True(t, pendingSync.LastSyncOk)
	assert.Equal(t, git_repo_entity.UpstreamStatePendingPush, pendingSync.UpstreamState)

	// 6. PushUpstream retries push with fixed token → succeeds!
	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-up").Return(storedRow, nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(21)).Return(storedRow, nil)
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(21), d.nowMs, true, "", "", git_repo_entity.UpstreamStateOK, "", d.nowMs).Return(nil)

	retryRes, err := d.svc.PushUpstream(ctx, 7, "proj-up", "")
	require.NoError(t, err)
	assert.Equal(t, UpstreamResultOK, retryRes.State)
	assert.Equal(t, mergeRes2.MergedSHA, runGitCmd(t, upstream.bareDir, "rev-parse", "refs/heads/main"))

	// 7. Upstream moved while hosted has unpushed commit → PushUpstream classifies as diverged.
	upstream.commitOnMain(t, "conflict.txt", "upstream-side\n", "upstream moved")
	// Add a commit directly to hosted bare main without pushing
	runGitCmd(t, work, "checkout", "main")
	runGitCmd(t, work, "pull", "origin", "main")
	require.NoError(t, os.WriteFile(filepath.Join(work, "local.txt"), []byte("local-side\n"), 0o600))
	runGitCmd(t, work, "add", "local.txt")
	runGitCmd(t, work, "commit", "-m", "hosted ahead")
	runGitCmd(t, work, "push", "origin", "main")

	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-up").Return(storedRow, nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(21)).Return(storedRow, nil)
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(21), d.nowMs, false, UpstreamErrDiverged, gomock.Any(), git_repo_entity.UpstreamStatePendingPush, "main", d.nowMs).Return(nil)

	divRes, err := d.svc.PushUpstream(ctx, 7, "proj-up", "")
	require.NoError(t, err)
	assert.Equal(t, UpstreamResultFailed, divRes.State)
	assert.Equal(t, UpstreamErrDiverged, divRes.Code)
}

func TestUpstream_RedirectToPrivateBlocked(t *testing.T) {
	privateTarget := newFakeUpstreamGitServer(t, "")
	redirector := newFakeUpstreamGitServer(t, "")
	redirector.setRedirectTo(privateTarget.url())

	d := newTestSvc(t)
	d.svc.allowPrivateUpstream = true // 允许连到测试 redirector，验证 http.followRedirects=false 阻止跳去私网目标
	d.svc.sslCAInfo = redirector.caFile

	row := &git_repo_entity.GitRepo{
		ID:            31,
		UserID:        7,
		ProjectSyncID: "proj-redir",
		DefaultBranch: "main",
		UpstreamURL:   redirector.url(),
		Status:        git_repo_entity.StatusEnabled,
	}
	require.NoError(t, d.svc.ensureBareRepo(context.Background(), 7, 31))

	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-redir").Return(row, nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(31)).Return(row, nil)
	d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil)
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(31), d.nowMs, false, gomock.Any(), gomock.Any(), git_repo_entity.UpstreamStateFailed, "", d.nowMs).Return(nil)

	view, err := d.svc.SyncUpstream(context.Background(), 7, "proj-redir")
	require.NoError(t, err)
	assert.False(t, view.LastSyncOk)
	assert.Equal(t, int32(0), privateTarget.hits.Load(), "redirect target must never be contacted")
}

func TestUpstream_QuotaBlocksFetchFromUpstream(t *testing.T) {
	upstream := newFakeUpstreamGitServer(t, "")
	d := newTestSvc(t)
	d.svc.allowPrivateUpstream = true
	d.svc.sslCAInfo = upstream.caFile

	prev := runtimesettings.Current()
	next := prev
	next.GitQuotaBytes = 100 // 极小配额，必定超限
	runtimesettings.Set(next)
	t.Cleanup(func() { runtimesettings.Set(prev) })

	row := &git_repo_entity.GitRepo{
		ID:            32,
		UserID:        7,
		ProjectSyncID: "proj-quota",
		DefaultBranch: "main",
		UpstreamURL:   upstream.url(),
		Status:        git_repo_entity.StatusEnabled,
	}
	require.NoError(t, d.svc.ensureBareRepo(context.Background(), 7, 32))

	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-quota").Return(row, nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(32)).Return(row, nil)
	d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil).Times(2)
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(32), d.nowMs, false, UpstreamErrRejected, "git storage quota exceeded", git_repo_entity.UpstreamStateFailed, "", d.nowMs).Return(nil)

	view, err := d.svc.SyncUpstream(context.Background(), 7, "proj-quota")
	require.NoError(t, err)
	assert.False(t, view.LastSyncOk)
	assert.Equal(t, UpstreamErrRejected, view.LastSyncErrorCode)
}

// Given 附件已占去几乎全部配额（拉取前检查仍通过）；When 从上游拉下对象；Then 拉取后的复核
// 同样把附件算进去，整体超额就拒绝（不能只看托管仓库的体积）。
func TestUpstream_QuotaAfterFetchCountsAttachments(t *testing.T) {
	upstream := newFakeUpstreamGitServer(t, "")
	d := newTestSvc(t)
	d.svc.allowPrivateUpstream = true
	d.svc.sslCAInfo = upstream.caFile
	const quota = int64(10 << 20)
	useGitQuota(t, quota)

	ctrl := gomock.NewController(t)
	attRepo := mock_attachment_repo.NewMockAttachmentRepo(ctrl)
	prevAtt := attachment_repo.Attachment()
	attachment_repo.RegisterAttachment(attRepo)
	t.Cleanup(func() { attachment_repo.RegisterAttachment(prevAtt) })

	row := &git_repo_entity.GitRepo{
		ID:            33,
		UserID:        7,
		ProjectSyncID: "proj-quota-att",
		DefaultBranch: "main",
		UpstreamURL:   upstream.url(),
		Status:        git_repo_entity.StatusEnabled,
	}
	require.NoError(t, d.svc.ensureBareRepo(context.Background(), 7, 33))

	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-quota-att").Return(row, nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(33)).Return(row, nil)
	d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil).AnyTimes()
	attRepo.EXPECT().SumSizeByAccount(gomock.Any(), int64(7)).Return(quota-1, nil).AnyTimes()
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(33), d.nowMs, false, UpstreamErrRejected, "git storage quota exceeded", git_repo_entity.UpstreamStateFailed, "", d.nowMs).Return(nil)

	view, err := d.svc.SyncUpstream(context.Background(), 7, "proj-quota-att")
	require.NoError(t, err)
	assert.False(t, view.LastSyncOk)
	assert.Equal(t, UpstreamErrRejected, view.LastSyncErrorCode)
}

func TestUpstream_TokenUpdateRulesOnEnable(t *testing.T) {
	cipher := testUpstreamCipher(t, 'm')
	d := newTestSvc(t)
	d.svc.allowPrivateUpstream = true
	d.svc.cipher = cipher
	d.svc.lookupIP = staticLookup("93.184.216.34")

	enc, err := cipher.Seal(providerkey.Ref{UserID: 7, SyncID: "proj-t"}, "tok-orig")
	require.NoError(t, err)

	// 1. 同主机且省略 token → 保留原密文
	got, err := d.svc.resolveUpstreamTokenEnc(7, "proj-t", "https://github.com/a/old.git", enc, "https://github.com/a/new.git", nil)
	require.NoError(t, err)
	assert.Equal(t, enc, got)

	// 2. 换主机且省略 token → 丢弃原密文
	got, err = d.svc.resolveUpstreamTokenEnc(7, "proj-t", "https://github.com/a/old.git", enc, "https://gitea.example.com/a/new.git", nil)
	require.NoError(t, err)
	assert.Equal(t, "", got)

	// 3. 显式传空串 → 清除密文
	empty := ""
	got, err = d.svc.resolveUpstreamTokenEnc(7, "proj-t", "https://github.com/a/old.git", enc, "https://github.com/a/old.git", &empty)
	require.NoError(t, err)
	assert.Equal(t, "", got)

	// 4. 换主机并同时传新 token → 使用新密文
	fresh := "tok-fresh"
	got, err = d.svc.resolveUpstreamTokenEnc(7, "proj-t", "https://github.com/a/old.git", enc, "https://gitea.example.com/a/new.git", &fresh)
	require.NoError(t, err)
	plain, err := cipher.Open(providerkey.Ref{UserID: 7, SyncID: "proj-t"}, got)
	require.NoError(t, err)
	assert.Equal(t, "tok-fresh", plain)
}

func TestUpstream_SyncAllUpstreams_SlowRepoDoesNotBlockFastRepo(t *testing.T) {
	slowUp := newFakeUpstreamGitServer(t, "")
	slowUp.holdRequests(t)
	fastUp := newFakeUpstreamGitServer(t, "")

	// 合并两个测试服务器的 CA 到一个文件，供同一个 service 使用。
	ca1, err := os.ReadFile(slowUp.caFile)
	require.NoError(t, err)
	ca2, err := os.ReadFile(fastUp.caFile)
	require.NoError(t, err)
	combinedCA := filepath.Join(t.TempDir(), "combined-ca.pem")
	require.NoError(t, os.WriteFile(combinedCA, append(ca1, ca2...), 0o600))

	d := newTestSvc(t)
	d.svc.allowPrivateUpstream = true
	d.svc.sslCAInfo = combinedCA
	d.svc.syncTimeout = 800 * time.Millisecond
	d.svc.syncConcurrency = 2

	slowRow := &git_repo_entity.GitRepo{ID: 41, UserID: 7, ProjectSyncID: "slow", DefaultBranch: "main", UpstreamURL: slowUp.url(), Status: git_repo_entity.StatusEnabled}
	fastRow := &git_repo_entity.GitRepo{ID: 42, UserID: 7, ProjectSyncID: "fast", DefaultBranch: "main", UpstreamURL: fastUp.url(), Status: git_repo_entity.StatusEnabled}
	require.NoError(t, d.svc.ensureBareRepo(context.Background(), 7, 41))
	require.NoError(t, d.svc.ensureBareRepo(context.Background(), 7, 42))

	var fastOK, slowOK atomic.Bool
	d.gitRepos.EXPECT().ListEnabledWithUpstream(gomock.Any(), int64(0), upstreamScanBatch).Return([]*git_repo_entity.GitRepo{slowRow, fastRow}, nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(41)).Return(slowRow, nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(42)).Return(fastRow, nil)
	d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil).AnyTimes()
	d.gitRepos.EXPECT().UpdateSizeAndBranch(gomock.Any(), int64(42), gomock.Any(), "main", d.nowMs).Return(nil)
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(42), d.nowMs, true, "", "", git_repo_entity.UpstreamStateOK, "", d.nowMs).DoAndReturn(
		func(_ context.Context, _ int64, _ int64, ok bool, _, _, _, _ string, _ int64) error {
			fastOK.Store(ok)
			return nil
		},
	)
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(41), d.nowMs, false, gomock.Any(), gomock.Any(), git_repo_entity.UpstreamStateFailed, "", d.nowMs).DoAndReturn(
		func(_ context.Context, _ int64, _ int64, ok bool, _, _, _, _ string, _ int64) error {
			slowOK.Store(ok)
			return nil
		},
	)

	require.NoError(t, d.svc.SyncAllUpstreams(context.Background()))
	assert.True(t, fastOK.Load())
	assert.False(t, slowOK.Load())
}

func TestUpstream_EnsureUpstreamTokens_ResealAndMissingKey(t *testing.T) {
	oldCipher := testUpstreamCipher(t, 'a')
	rotCipher := testUpstreamCipher(t, 'b', 'a')
	newOnlyCipher := testUpstreamCipher(t, 'b')

	r := providerkey.Ref{UserID: 7, SyncID: "proj-rot"}
	sealedOld, err := oldCipher.Seal(r, "my-pat")
	require.NoError(t, err)

	// 1. 缺旧密钥时启动检查返回错误
	d1 := newTestSvc(t)
	d1.svc.cipher = newOnlyCipher
	d1.gitRepos.EXPECT().ListWithUpstreamToken(gomock.Any(), int64(0), upstreamScanBatch).Return([]*git_repo_entity.GitRepo{
		{ID: 51, UserID: 7, ProjectSyncID: "proj-rot", UpstreamTokenEnc: sealedOld},
	}, nil)
	err = d1.svc.EnsureUpstreamTokens(context.Background())
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "my-pat")

	// 2. 配了旧密钥时自动重加密为当前密钥
	d2 := newTestSvc(t)
	d2.svc.cipher = rotCipher
	var resealed string
	d2.gitRepos.EXPECT().ListWithUpstreamToken(gomock.Any(), int64(0), upstreamScanBatch).Return([]*git_repo_entity.GitRepo{
		{ID: 51, UserID: 7, ProjectSyncID: "proj-rot", UpstreamTokenEnc: sealedOld},
	}, nil).Times(2)
	d2.gitRepos.EXPECT().UpdateUpstreamToken(gomock.Any(), int64(51), gomock.Any(), d2.nowMs).DoAndReturn(
		func(_ context.Context, _ int64, enc string, _ int64) error {
			resealed = enc
			return nil
		},
	)
	d2.gitRepos.EXPECT().ListWithUpstreamToken(gomock.Any(), int64(0), upstreamScanBatch).DoAndReturn(
		func(_ context.Context, _ int64, _ int) ([]*git_repo_entity.GitRepo, error) {
			return []*git_repo_entity.GitRepo{{ID: 51, UserID: 7, ProjectSyncID: "proj-rot", UpstreamTokenEnc: resealed}}, nil
		},
	)

	require.NoError(t, d2.svc.EnsureUpstreamTokens(context.Background()))
	plain, err := newOnlyCipher.Open(r, resealed)
	require.NoError(t, err)
	assert.Equal(t, "my-pat", plain)
}

func TestTwoServicesOneDataDir_RedisLockSerializesConcurrentOperations(t *testing.T) {
	testutils.Redis(t)
	ctrl := gomock.NewController(t)
	gitRepos := mock_git_repo_repo.NewMockGitRepoRepo(ctrl)
	syncObjs := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	git_repo_repo.RegisterGitRepo(gitRepos)
	sync_repo.RegisterSyncObject(syncObjs)
	t.Cleanup(func() {
		git_repo_repo.RegisterGitRepo(nil)
		sync_repo.RegisterSyncObject(nil)
	})

	sharedDir := t.TempDir()
	svcA := newService(Config{DataDir: sharedDir, Redis: redis.Default()})
	svcB := newService(Config{DataDir: sharedDir, Redis: redis.Default()})

	bareDir := svcA.RepoDir(7, 61)
	_, _ = seedBareRepoWithBranches(t, bareDir)

	// 两个独立服务实例共享同一数据目录与 Redis 锁：验证并发 LockPush 严格互斥。
	var active atomic.Int32
	var maxActive atomic.Int32
	var wg sync.WaitGroup
	for _, svc := range []*gitRepoSvc{svcA, svcB} {
		wg.Add(1)
		go func(s *gitRepoSvc) {
			defer wg.Done()
			unlock, err := s.LockPush(context.Background(), 61)
			require.NoError(t, err)
			defer unlock()
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(120 * time.Millisecond)
			active.Add(-1)
		}(svc)
	}
	wg.Wait()
	assert.Equal(t, int32(1), maxActive.Load(), "two services sharing one data dir must serialize under the same repo lock")
}

func TestUpstream_UnreachableAndFailedCloneLeavesRepoUsableForRetry(t *testing.T) {
	// 1. 不可达上游：建一个临时 TLS 服务拿到端口后立即关闭，保证端口不可达。
	deadSrv := httptest.NewTLSServer(http.NotFoundHandler())
	deadURL := deadSrv.URL + "/org/dead.git"
	deadSrv.Close()

	cipher := testUpstreamCipher(t, 'u')
	d := newTestSvc(t)
	d.svc.allowPrivateUpstream = true
	d.svc.cipher = cipher

	tok := "tok-unreachable"
	var storedMu sync.Mutex
	var storedRow *git_repo_entity.GitRepo
	d.syncObjs.EXPECT().Find(gomock.Any(), int64(7), "proj-dead").Return(&sync_entity.SyncObject{
		UserID: 7, SyncID: "proj-dead", Kind: syncwire.KindProject,
	}, nil)
	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-dead").Return(nil, nil)
	d.gitRepos.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *git_repo_entity.GitRepo) error {
		row.ID = 71
		cp := *row
		storedMu.Lock()
		storedRow = &cp
		storedMu.Unlock()
		return nil
	})
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(71)).DoAndReturn(func(_ context.Context, _ int64) (*git_repo_entity.GitRepo, error) {
		storedMu.Lock()
		defer storedMu.Unlock()
		cp := *storedRow
		return &cp, nil
	})
	d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil)
	var recordedErrDetail string
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(71), d.nowMs, false, UpstreamErrNetwork, gomock.Any(), git_repo_entity.UpstreamStateFailed, "", d.nowMs).DoAndReturn(
		func(_ context.Context, _ int64, _ int64, _ bool, errCode, errDetail, state, pending string, _ int64) error {
			storedMu.Lock()
			storedRow.LastSyncOk = false
			storedRow.LastSyncErrorCode = errCode
			storedRow.LastSyncErrorDetail = errDetail
			storedRow.UpstreamState = state
			storedRow.PendingPushBranch = pending
			recordedErrDetail = errDetail
			storedMu.Unlock()
			return nil
		},
	)

	view, err := d.svc.Enable(context.Background(), 7, "proj-dead", EnableInput{
		UpstreamURL:   deadURL,
		UpstreamToken: &tok,
	})
	require.NoError(t, err)
	assert.True(t, view.Enabled, "failed clone must leave repo enabled for retry")
	assert.Equal(t, git_repo_entity.UpstreamStateCloning, view.UpstreamState)
	require.NoError(t, d.svc.WaitBackground(context.Background()))
	assert.NotContains(t, recordedErrDetail, tok)
	assert.Equal(t, git_repo_entity.UpstreamStateFailed, storedRow.UpstreamState)

	// 2. 上游恢复后（换到可用上游地址），重试 SyncUpstream 可在后台完成首次拉取。
	liveUp := newFakeUpstreamGitServer(t, tok)
	d.svc.sslCAInfo = liveUp.caFile
	storedRow.UpstreamURL = liveUp.url()
	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-dead").Return(storedRow, nil)
	d.gitRepos.EXPECT().UpdateUpstreamConfig(gomock.Any(), int64(71), liveUp.url(), storedRow.UpstreamTokenEnc, git_repo_entity.UpstreamStateCloning, d.nowMs).Return(nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(71)).DoAndReturn(func(_ context.Context, _ int64) (*git_repo_entity.GitRepo, error) {
		storedMu.Lock()
		defer storedMu.Unlock()
		cp := *storedRow
		return &cp, nil
	})
	d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil).Times(2)
	d.gitRepos.EXPECT().UpdateSizeAndBranch(gomock.Any(), int64(71), gomock.Any(), "main", d.nowMs).Return(nil)
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(71), d.nowMs, true, "", "", git_repo_entity.UpstreamStateOK, "", d.nowMs).Return(nil)

	retried, err := d.svc.SyncUpstream(context.Background(), 7, "proj-dead")
	require.NoError(t, err)
	assert.Equal(t, git_repo_entity.UpstreamStateCloning, retried.UpstreamState)
	require.NoError(t, d.svc.WaitBackground(context.Background()))
	assert.Equal(t, runGitCmd(t, liveUp.bareDir, "rev-parse", "refs/heads/main"),
		runGitCmd(t, d.svc.RepoDir(7, 71), "rev-parse", "refs/heads/main"))
}

func TestUpstream_ReloadsRowUnderLockAndStopsWhenChanged(t *testing.T) {
	upstream := newFakeUpstreamGitServer(t, "tok-reload")
	cipher := testUpstreamCipher(t, 'r')
	enc, err := cipher.Seal(providerkey.Ref{UserID: 7, SyncID: "proj-reload"}, "tok-reload")
	require.NoError(t, err)

	t.Run("scheduled sync reloads pending_push under lock and does not overwrite with diverged", func(t *testing.T) {
		d := newTestSvc(t)
		d.svc.allowPrivateUpstream = true
		d.svc.cipher = cipher
		d.svc.sslCAInfo = upstream.caFile

		// 准备托管裸仓库：从上游克隆后再本地领先一个提交。
		bareDir := d.svc.RepoDir(7, 81)
		require.NoError(t, d.svc.ensureBareRepo(context.Background(), 7, 81))
		work := t.TempDir()
		runGitCmd(t, work, "clone", upstream.bareDir, ".")
		require.NoError(t, os.WriteFile(filepath.Join(work, "ahead.txt"), []byte("ahead\n"), 0o600))
		runGitCmd(t, work, "add", "ahead.txt")
		runGitCmd(t, work, "commit", "-m", "local ahead")
		runGitCmd(t, work, "remote", "add", "hosted", bareDir)
		runGitCmd(t, work, "push", "hosted", "main")

		// ListEnabledWithUpstream 拿到的是旧状态（ok），但加锁后重新查询看到并发合并已置为 pending_push。
		staleRow := &git_repo_entity.GitRepo{
			ID: 81, UserID: 7, ProjectSyncID: "proj-reload",
			DefaultBranch: "main", UpstreamURL: upstream.url(), UpstreamTokenEnc: enc,
			UpstreamState: git_repo_entity.UpstreamStateOK, Status: git_repo_entity.StatusEnabled,
		}
		freshRow := *staleRow
		freshRow.UpstreamState = git_repo_entity.UpstreamStatePendingPush

		d.gitRepos.EXPECT().ListEnabledWithUpstream(gomock.Any(), int64(0), upstreamScanBatch).Return([]*git_repo_entity.GitRepo{staleRow}, nil)
		d.gitRepos.EXPECT().Find(gomock.Any(), int64(81)).Return(&freshRow, nil)
		d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil).Times(2)
		d.gitRepos.EXPECT().UpdateSizeAndBranch(gomock.Any(), int64(81), gomock.Any(), "main", d.nowMs).Return(nil)
		d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(81), d.nowMs, true, "", "", git_repo_entity.UpstreamStatePendingPush, "", d.nowMs).Return(nil)

		require.NoError(t, d.svc.SyncAllUpstreams(context.Background()))
	})

	t.Run("scheduled sync stops quietly when repo disabled or upstream removed under lock", func(t *testing.T) {
		d := newTestSvc(t)
		d.svc.allowPrivateUpstream = true
		d.svc.cipher = cipher
		d.svc.sslCAInfo = upstream.caFile

		beforeHits := upstream.hits.Load()
		staleDisabled := &git_repo_entity.GitRepo{
			ID: 82, UserID: 7, ProjectSyncID: "proj-dis",
			DefaultBranch: "main", UpstreamURL: upstream.url(), UpstreamTokenEnc: enc,
			UpstreamState: git_repo_entity.UpstreamStateOK, Status: git_repo_entity.StatusEnabled,
		}
		staleNoUp := &git_repo_entity.GitRepo{
			ID: 83, UserID: 7, ProjectSyncID: "proj-noup",
			DefaultBranch: "main", UpstreamURL: upstream.url(), UpstreamTokenEnc: enc,
			UpstreamState: git_repo_entity.UpstreamStateOK, Status: git_repo_entity.StatusEnabled,
		}
		staleDeleted := &git_repo_entity.GitRepo{
			ID: 84, UserID: 7, ProjectSyncID: "proj-del",
			DefaultBranch: "main", UpstreamURL: upstream.url(), UpstreamTokenEnc: enc,
			UpstreamState: git_repo_entity.UpstreamStateOK, Status: git_repo_entity.StatusEnabled,
		}

		d.gitRepos.EXPECT().ListEnabledWithUpstream(gomock.Any(), int64(0), upstreamScanBatch).Return(
			[]*git_repo_entity.GitRepo{staleDisabled, staleNoUp, staleDeleted}, nil,
		)
		d.gitRepos.EXPECT().Find(gomock.Any(), int64(82)).Return(&git_repo_entity.GitRepo{
			ID: 82, UserID: 7, ProjectSyncID: "proj-dis", Status: git_repo_entity.StatusDisabled, UpstreamURL: upstream.url(),
		}, nil)
		d.gitRepos.EXPECT().Find(gomock.Any(), int64(83)).Return(&git_repo_entity.GitRepo{
			ID: 83, UserID: 7, ProjectSyncID: "proj-noup", Status: git_repo_entity.StatusEnabled, UpstreamURL: "",
		}, nil)
		d.gitRepos.EXPECT().Find(gomock.Any(), int64(84)).Return(nil, nil)

		require.NoError(t, d.svc.SyncAllUpstreams(context.Background()))
		assert.Equal(t, beforeHits, upstream.hits.Load(), "deleted/disabled/upstream-removed repos must not hit upstream")
	})
}

func TestUpstream_StatusWritesAndPostMergePushSurviveCancelledCtx(t *testing.T) {
	cipher := testUpstreamCipher(t, 'd')

	t.Run("timeout failure writes status with non-cancelled ctx", func(t *testing.T) {
		slowUp := newFakeUpstreamGitServer(t, "tok-slow")
		slowUp.holdRequests(t)
		enc, err := cipher.Seal(providerkey.Ref{UserID: 7, SyncID: "proj-to"}, "tok-slow")
		require.NoError(t, err)

		d := newTestSvc(t)
		d.svc.allowPrivateUpstream = true
		d.svc.cipher = cipher
		d.svc.sslCAInfo = slowUp.caFile
		d.svc.syncTimeout = 80 * time.Millisecond
		require.NoError(t, d.svc.ensureBareRepo(context.Background(), 7, 91))

		row := &git_repo_entity.GitRepo{
			ID: 91, UserID: 7, ProjectSyncID: "proj-to",
			DefaultBranch: "main", UpstreamURL: slowUp.url(), UpstreamTokenEnc: enc,
			UpstreamState: git_repo_entity.UpstreamStateOK, Status: git_repo_entity.StatusEnabled,
		}
		d.gitRepos.EXPECT().ListEnabledWithUpstream(gomock.Any(), int64(0), upstreamScanBatch).Return([]*git_repo_entity.GitRepo{row}, nil)
		d.gitRepos.EXPECT().Find(gomock.Any(), int64(91)).Return(row, nil).AnyTimes()
		d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil)
		var statusWriteCtxErr error
		d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(91), d.nowMs, false, UpstreamErrNetwork, gomock.Any(), git_repo_entity.UpstreamStateFailed, "", d.nowMs).DoAndReturn(
			func(writeCtx context.Context, _ int64, _ int64, _ bool, _, _, _, _ string, _ int64) error {
				statusWriteCtxErr = writeCtx.Err()
				return nil
			},
		)

		require.NoError(t, d.svc.SyncAllUpstreams(context.Background()))
		assert.NoError(t, statusWriteCtxErr, "UpdateSyncStatus must run on a detached non-cancelled context")
	})

	t.Run("post-merge push survives cancelled request ctx", func(t *testing.T) {
		up := newFakeUpstreamGitServer(t, "tok-merge")
		enc, err := cipher.Seal(providerkey.Ref{UserID: 7, SyncID: "proj-cancel-merge"}, "tok-merge")
		require.NoError(t, err)

		d := newTestSvc(t)
		d.svc.allowPrivateUpstream = true
		d.svc.cipher = cipher
		d.svc.sslCAInfo = up.caFile
		bareDir := d.svc.RepoDir(7, 92)
		require.NoError(t, d.svc.ensureBareRepo(context.Background(), 7, 92))

		work := t.TempDir()
		runGitCmd(t, work, "clone", up.bareDir, ".")
		runGitCmd(t, work, "remote", "add", "hosted", bareDir)
		runGitCmd(t, work, "push", "hosted", "main")
		runGitCmd(t, work, "checkout", "-b", "feat-cancel")
		require.NoError(t, os.WriteFile(filepath.Join(work, "c.txt"), []byte("ok\n"), 0o600))
		runGitCmd(t, work, "add", "c.txt")
		runGitCmd(t, work, "commit", "-m", "feat cancel")
		featSHA := runGitCmd(t, work, "rev-parse", "HEAD")
		runGitCmd(t, work, "push", "hosted", "feat-cancel")

		row := &git_repo_entity.GitRepo{
			ID: 92, UserID: 7, ProjectSyncID: "proj-cancel-merge",
			DefaultBranch: "main", UpstreamURL: up.url(), UpstreamTokenEnc: enc,
			UpstreamState: git_repo_entity.UpstreamStateOK, Status: git_repo_entity.StatusEnabled,
		}
		reqCtx, cancelReq := context.WithCancel(context.Background())
		defer cancelReq()

		d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-cancel-merge").Return(row, nil)
		d.gitRepos.EXPECT().Find(gomock.Any(), int64(92)).Return(row, nil).AnyTimes()
		d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil).Times(2)
		// 第一次 UpdateSizeAndBranch 发生在 pre-merge sync，第二次发生在 MergeIntoRef 之后：
		// 在第二次里取消请求 ctx，模拟浏览器在合并落盘后断开。
		callCount := 0
		d.gitRepos.EXPECT().UpdateSizeAndBranch(gomock.Any(), int64(92), gomock.Any(), "main", d.nowMs).DoAndReturn(
			func(writeCtx context.Context, _ int64, _ int64, _ string, _ int64) error {
				callCount++
				if callCount == 2 {
					cancelReq()
				}
				assert.NoError(t, writeCtx.Err())
				return nil
			},
		).Times(2)
		d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(92), d.nowMs, true, "", "", git_repo_entity.UpstreamStateOK, "", d.nowMs).DoAndReturn(
			func(writeCtx context.Context, _ int64, _ int64, _ bool, _, _, _, _ string, _ int64) error {
				assert.NoError(t, writeCtx.Err(), "post-merge status write must use detached ctx")
				return nil
			},
		).Times(2)

		res, err := d.svc.Merge(reqCtx, 7, "proj-cancel-merge", MergeInput{
			Base:           "main",
			Source:         "feat-cancel",
			ExpectedSource: featSHA,
			Method:         gitkit.MergeMethodSquash,
			Title:          "Merge feat-cancel",
		})
		require.NoError(t, err)
		assert.True(t, res.Pushed, "push after MergeIntoRef must succeed even if request ctx was cancelled")
		assert.Equal(t, UpstreamResultOK, res.Upstream.State)
		assert.Equal(t, res.MergedSHA, runGitCmd(t, up.bareDir, "rev-parse", "refs/heads/main"))
	})
}

func TestUpstream_FirstCloneAsyncAndCronNonStarvation(t *testing.T) {
	cipher := testUpstreamCipher(t, 'c')

	t.Run("Enable answers immediately with cloning and dedups concurrent clone", func(t *testing.T) {
		slowUp := newFakeUpstreamGitServer(t, "tok-bg")
		release := slowUp.holdRequests(t)

		d := newTestSvc(t)
		d.svc.allowPrivateUpstream = true
		d.svc.cipher = cipher
		d.svc.sslCAInfo = slowUp.caFile
		assert.Equal(t, 15*time.Minute, d.svc.cloneTimeout)
		assert.Equal(t, 5*time.Minute, d.svc.syncTimeout)

		tok := "tok-bg"
		var mu sync.Mutex
		var storedRow *git_repo_entity.GitRepo
		d.syncObjs.EXPECT().Find(gomock.Any(), int64(7), "proj-bg").Return(&sync_entity.SyncObject{
			UserID: 7, SyncID: "proj-bg", Kind: syncwire.KindProject,
		}, nil)
		d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-bg").Return(nil, nil)
		d.gitRepos.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *git_repo_entity.GitRepo) error {
			row.ID = 95
			cp := *row
			mu.Lock()
			storedRow = &cp
			mu.Unlock()
			return nil
		})
		d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-bg").DoAndReturn(func(_ context.Context, _ int64, _ string) (*git_repo_entity.GitRepo, error) {
			mu.Lock()
			defer mu.Unlock()
			cp := *storedRow
			return &cp, nil
		})
		d.gitRepos.EXPECT().Find(gomock.Any(), int64(95)).DoAndReturn(func(_ context.Context, _ int64) (*git_repo_entity.GitRepo, error) {
			mu.Lock()
			defer mu.Unlock()
			cp := *storedRow
			return &cp, nil
		}).Times(1)
		d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil).Times(2)
		d.gitRepos.EXPECT().UpdateSizeAndBranch(gomock.Any(), int64(95), gomock.Any(), "main", d.nowMs).Return(nil)
		d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(95), d.nowMs, true, "", "", git_repo_entity.UpstreamStateOK, "", d.nowMs).Return(nil)

		reqCtx, cancelReq := context.WithCancel(context.Background())
		view, err := d.svc.Enable(reqCtx, 7, "proj-bg", EnableInput{
			UpstreamURL:   slowUp.url(),
			UpstreamToken: &tok,
		})
		cancelReq() // 请求立即断开，后台克隆仍应完成。
		require.NoError(t, err)
		assert.Equal(t, git_repo_entity.UpstreamStateCloning, view.UpstreamState)
		assert.True(t, view.Empty)

		// 克隆进行中再触发手动同步：应立即返回 cloning 且不启动第二个克隆协程（Find 仅被调用 1 次）。
		dupView, err := d.svc.SyncUpstream(context.Background(), 7, "proj-bg")
		require.NoError(t, err)
		assert.Equal(t, git_repo_entity.UpstreamStateCloning, dupView.UpstreamState)

		release()
		require.NoError(t, d.svc.WaitBackground(context.Background()))
		assert.Equal(t, runGitCmd(t, slowUp.bareDir, "rev-parse", "refs/heads/main"),
			runGitCmd(t, d.svc.RepoDir(7, 95), "rev-parse", "refs/heads/main"))
	})

	t.Run("slow first clone does not starve incremental repo in cron and Stop cancels it", func(t *testing.T) {
		slowUp := newFakeUpstreamGitServer(t, "tok-s1")
		slowUp.holdRequests(t)
		fastUp := newFakeUpstreamGitServer(t, "tok-f1")
		encSlow, err := cipher.Seal(providerkey.Ref{UserID: 7, SyncID: "proj-slow-clone"}, "tok-s1")
		require.NoError(t, err)
		encFast, err := cipher.Seal(providerkey.Ref{UserID: 7, SyncID: "proj-fast-inc"}, "tok-f1")
		require.NoError(t, err)

		d := newTestSvc(t)
		d.svc.allowPrivateUpstream = true
		d.svc.cipher = cipher
		d.svc.syncConcurrency = 1
		d.svc.sslCAInfo = fastUp.caFile
		require.NoError(t, d.svc.ensureBareRepo(context.Background(), 7, 96))
		require.NoError(t, d.svc.ensureBareRepo(context.Background(), 7, 97))

		slowRow := &git_repo_entity.GitRepo{
			ID: 96, UserID: 7, ProjectSyncID: "proj-slow-clone",
			DefaultBranch: "", UpstreamURL: slowUp.url(), UpstreamTokenEnc: encSlow,
			UpstreamState: git_repo_entity.UpstreamStateCloning, Status: git_repo_entity.StatusEnabled,
		}
		fastRow := &git_repo_entity.GitRepo{
			ID: 97, UserID: 7, ProjectSyncID: "proj-fast-inc",
			DefaultBranch: "main", UpstreamURL: fastUp.url(), UpstreamTokenEnc: encFast,
			UpstreamState: git_repo_entity.UpstreamStateOK, Status: git_repo_entity.StatusEnabled,
		}

		d.gitRepos.EXPECT().ListEnabledWithUpstream(gomock.Any(), int64(0), upstreamScanBatch).Return([]*git_repo_entity.GitRepo{slowRow, fastRow}, nil)
		d.gitRepos.EXPECT().Find(gomock.Any(), int64(96)).Return(slowRow, nil).AnyTimes()
		d.gitRepos.EXPECT().Find(gomock.Any(), int64(97)).Return(fastRow, nil).AnyTimes()
		d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil).AnyTimes()
		d.gitRepos.EXPECT().UpdateSizeAndBranch(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), d.nowMs).Return(nil).AnyTimes()
		d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

		// 第一份克隆一直被上游压着：能返回就说明它没有占住定时同步。
		require.NoError(t, d.svc.SyncAllUpstreams(context.Background()))
		assert.Positive(t, fastUp.hits.Load(), "the incremental repo must be synced while the first clone is stuck")

		// 上游仍然压着连接不放：取消后克隆也必须自己结束，不能等对端关连接。
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer stopCancel()
		d.svc.Stop(stopCtx)
		require.NoError(t, stopCtx.Err(), "a cancelled clone must not outlive Stop")
	})
}

// 上游默认分支名超过 255 字符：存不进 default_branch 列，写入失败会连同 size_bytes 一起丢，
// 配额从此按 0 计。首次同步应当直接以 rejected 失败，不拉取、不写体积与分支。
func TestUpstream_OverlongUpstreamDefaultBranchIsRejected(t *testing.T) {
	upstream := newFakeUpstreamGitServer(t, "")
	long := strings.Repeat("a", 200) + "/" + strings.Repeat("b", 100)
	runGitCmd(t, upstream.bareDir, "branch", "-m", "main", long)
	runGitCmd(t, upstream.bareDir, "symbolic-ref", "HEAD", "refs/heads/"+long)

	d := newTestSvc(t)
	d.svc.allowPrivateUpstream = true
	d.svc.sslCAInfo = upstream.caFile
	row := &git_repo_entity.GitRepo{
		ID: 33, UserID: 7, ProjectSyncID: "proj-long",
		UpstreamURL: upstream.url(), Status: git_repo_entity.StatusEnabled,
	}
	require.NoError(t, d.svc.ensureBareRepo(context.Background(), 7, 33))

	d.gitRepos.EXPECT().SumSizeByUser(gomock.Any(), int64(7)).Return(int64(0), nil).AnyTimes()
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(33), d.nowMs, false, UpstreamErrRejected,
		"upstream default branch name is too long", gomock.Any(), "", d.nowMs).Return(nil)

	// 首次克隆走的就是 syncLocked（默认分支未知，向上游探测）。
	require.Error(t, d.svc.syncLocked(context.Background(), row))
}

func TestPushUpstream_OptionalBaseAndPendingBranchIsolation(t *testing.T) {
	up := newFakeUpstreamGitServer(t, "tok-rel")
	cipher := testUpstreamCipher(t, 'p')
	goodEnc, err := cipher.Seal(providerkey.Ref{UserID: 7, SyncID: "proj-rel"}, "tok-rel")
	require.NoError(t, err)
	badEnc, err := cipher.Seal(providerkey.Ref{UserID: 7, SyncID: "proj-rel"}, "wrong-tok")
	require.NoError(t, err)

	d := newTestSvc(t)
	d.svc.allowPrivateUpstream = true
	d.svc.cipher = cipher
	d.svc.sslCAInfo = up.caFile
	bareDir := d.svc.RepoDir(7, 99)
	require.NoError(t, d.svc.ensureBareRepo(context.Background(), 7, 99))

	// 上游与托管仓库同时拥有 main 和 release 分支，并在托管仓库准备一个指向 release 的特性分支。
	work := t.TempDir()
	runGitCmd(t, work, "clone", up.bareDir, ".")
	runGitCmd(t, work, "remote", "add", "hosted", bareDir)
	runGitCmd(t, work, "checkout", "-b", "release")
	require.NoError(t, os.WriteFile(filepath.Join(work, "rel.txt"), []byte("r1\n"), 0o600))
	runGitCmd(t, work, "add", "rel.txt")
	runGitCmd(t, work, "commit", "-m", "release base")
	runGitCmd(t, work, "push", "origin", "release")
	runGitCmd(t, work, "push", "hosted", "main", "release")

	runGitCmd(t, work, "checkout", "-b", "feat-rel")
	require.NoError(t, os.WriteFile(filepath.Join(work, "fix.txt"), []byte("fix\n"), 0o600))
	runGitCmd(t, work, "add", "fix.txt")
	runGitCmd(t, work, "commit", "-m", "fix on release")
	featSHA := runGitCmd(t, work, "rev-parse", "HEAD")
	runGitCmd(t, work, "push", "hosted", "feat-rel")

	ctx := context.Background()
	row := &git_repo_entity.GitRepo{
		ID: 99, UserID: 7, ProjectSyncID: "proj-rel",
		DefaultBranch: "main", UpstreamURL: up.url(), UpstreamTokenEnc: badEnc,
		UpstreamState: git_repo_entity.UpstreamStateOK, Status: git_repo_entity.StatusEnabled,
	}

	// 1. 合并到非默认分支 release 时推回失败：记录 pending_push 且 pending_push_branch="release"。
	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-rel").Return(row, nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(99)).Return(row, nil)
	d.gitRepos.EXPECT().UpdateSizeAndBranch(gomock.Any(), int64(99), gomock.Any(), "main", d.nowMs).Return(nil)
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(99), d.nowMs, false, UpstreamErrAuthFailed, gomock.Any(), git_repo_entity.UpstreamStatePendingPush, "release", d.nowMs).Return(nil)

	mergeRes, err := d.svc.Merge(ctx, 7, "proj-rel", MergeInput{
		Base:           "release",
		Source:         "feat-rel",
		ExpectedSource: featSHA,
		Method:         gitkit.MergeMethodSquash,
		Title:          "Merge feat-rel into release",
	})
	require.NoError(t, err)
	assert.False(t, mergeRes.Pushed)
	assert.Equal(t, git_repo_entity.UpstreamStatePendingPush, row.UpstreamState)
	assert.Equal(t, "release", row.PendingPushBranch)

	// 2. 修好令牌后推送默认分支 main（省略 base）：main 推送成功，但不得清除 release 的 pending_push！
	row.UpstreamTokenEnc = goodEnc
	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-rel").Return(row, nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(99)).Return(row, nil)
	// 注意：此处不得调用 UpdateSyncStatus 把状态改成 ok！

	stMain, err := d.svc.PushUpstream(ctx, 7, "proj-rel", "")
	require.NoError(t, err)
	assert.Equal(t, UpstreamResultOK, stMain.State)
	assert.Equal(t, git_repo_entity.UpstreamStatePendingPush, row.UpstreamState)
	assert.Equal(t, "release", row.PendingPushBranch)

	// 3. 传入不存在或非法分支名 → 返回 ref_not_found。
	// release~1 / release^ 能被 rev-parse 求值成提交，但不是分支：不能当推送目标，更不能记成待推分支。
	for _, badBase := range []string{"does-not-exist", "-bad", "refs/heads/main", "release~1", "release^"} {
		d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-rel").Return(row, nil)
		d.gitRepos.EXPECT().Find(gomock.Any(), int64(99)).Return(row, nil)
		_, err := d.svc.PushUpstream(ctx, 7, "proj-rel", badBase)
		var ge *gitkit.Error
		require.ErrorAs(t, err, &ge, "base %q must return gitkit.Error", badBase)
		assert.Equal(t, gitkit.ErrCodeRefNotFound, ge.Code)
	}

	// 4. 指定 base="release" 重试推回：成功推到上游 release 并清除 pending_push。
	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-rel").Return(row, nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(99)).Return(row, nil)
	d.gitRepos.EXPECT().UpdateSyncStatus(gomock.Any(), int64(99), d.nowMs, true, "", "", git_repo_entity.UpstreamStateOK, "", d.nowMs).Return(nil)

	stRel, err := d.svc.PushUpstream(ctx, 7, "proj-rel", "release")
	require.NoError(t, err)
	assert.Equal(t, UpstreamResultOK, stRel.State)
	assert.Equal(t, mergeRes.MergedSHA, runGitCmd(t, up.bareDir, "rev-parse", "refs/heads/release"))
	assert.Equal(t, git_repo_entity.UpstreamStateOK, row.UpstreamState)
	assert.Equal(t, "", row.PendingPushBranch)
}

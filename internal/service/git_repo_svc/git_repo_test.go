package git_repo_svc

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/git_repo_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/personal_token_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/git_repo_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/git_repo_repo/mock_git_repo_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/personal_token_svc"
)

type fakeCredStore struct {
	records map[string]*credRecord
}

func newFakeCredStore() *fakeCredStore {
	return &fakeCredStore{records: map[string]*credRecord{}}
}

func (f *fakeCredStore) Save(_ context.Context, hash string, rec credRecord, _ time.Duration) error {
	cp := rec
	f.records[hash] = &cp
	return nil
}

func (f *fakeCredStore) Load(_ context.Context, hash string) (*credRecord, error) {
	rec, ok := f.records[hash]
	if !ok {
		return nil, ErrGitUnauthorized
	}
	cp := *rec
	return &cp, nil
}

type fakeGate struct {
	err error
}

func (f fakeGate) Check(_ context.Context, _ int64) error { return f.err }

type fakePATResolver struct {
	principal *device_svc.Principal
	err       error
}

func (f fakePATResolver) ResolveBearer(_ context.Context, _ string) (*device_svc.Principal, error) {
	return f.principal, f.err
}

type testDeps struct {
	svc       *gitRepoSvc
	gitRepos  *mock_git_repo_repo.MockGitRepoRepo
	syncObjs  *mock_sync_repo.MockSyncObjectRepo
	devices   *mock_device_repo.MockDeviceRepo
	credStore *fakeCredStore
	dataDir   string
	nowMs     int64
}

func newTestSvc(t *testing.T) *testDeps {
	t.Helper()
	ctrl := gomock.NewController(t)
	gitRepos := mock_git_repo_repo.NewMockGitRepoRepo(ctrl)
	syncObjs := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	devices := mock_device_repo.NewMockDeviceRepo(ctrl)

	git_repo_repo.RegisterGitRepo(gitRepos)
	sync_repo.RegisterSyncObject(syncObjs)
	device_repo.RegisterDevice(devices)
	t.Cleanup(func() {
		git_repo_repo.RegisterGitRepo(nil)
		sync_repo.RegisterSyncObject(nil)
		device_repo.RegisterDevice(nil)
	})

	dataDir := t.TempDir()
	creds := newFakeCredStore()
	nowMs := int64(1_700_000_000_000)

	svc := newService(Config{
		DataDir:   dataDir,
		PublicURL: "https://app.example.com",
		CredStore: creds,
		Gate:      fakeGate{},
		PAT:       fakePATResolver{err: device_svc.ErrBearerInvalid},
		Locker:    noopPushLocker{},
		Now:       func() int64 { return nowMs },
	})

	return &testDeps{
		svc:       svc,
		gitRepos:  gitRepos,
		syncObjs:  syncObjs,
		devices:   devices,
		credStore: creds,
		dataDir:   dataDir,
		nowMs:     nowMs,
	}
}

func TestEnable_CreatesBareRepoAndUsesIntegerOnlyPath(t *testing.T) {
	d := newTestSvc(t)
	ctx := context.Background()

	d.syncObjs.EXPECT().Find(ctx, int64(7), "proj-abc").Return(&sync_entity.SyncObject{
		UserID: 7, SyncID: "proj-abc", Kind: syncwire.KindProject, DeletedAt: 0,
	}, nil)
	d.gitRepos.EXPECT().FindByProject(ctx, int64(7), "proj-abc").Return(nil, nil)
	d.gitRepos.EXPECT().Create(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, row *git_repo_entity.GitRepo) error {
		row.ID = 99
		return nil
	})

	view, err := d.svc.Enable(ctx, 7, "proj-abc", EnableInput{})
	require.NoError(t, err)
	assert.Equal(t, "proj-abc", view.ProjectSyncID)
	assert.Equal(t, "https://app.example.com/git/proj-abc.git", view.URL)
	assert.True(t, view.Empty)
	assert.True(t, view.Enabled)
	assert.Equal(t, runtimesettings.Defaults().GitQuotaBytes, view.QuotaBytes)

	repoDir := filepath.Join(d.dataDir, "7", "99.git")
	_, err = os.Stat(filepath.Join(repoDir, "HEAD"))
	assert.NoError(t, err, "bare repo HEAD must exist at integer-only path")
}

func TestEnable_RejectsMissingOrDeletedProject(t *testing.T) {
	d := newTestSvc(t)
	ctx := context.Background()

	d.syncObjs.EXPECT().Find(ctx, int64(7), "missing").Return(nil, nil)
	_, err := d.svc.Enable(ctx, 7, "missing", EnableInput{})
	require.Error(t, err)

	d.syncObjs.EXPECT().Find(ctx, int64(7), "deleted").Return(&sync_entity.SyncObject{
		UserID: 7, SyncID: "deleted", Kind: syncwire.KindProject, DeletedAt: 123,
	}, nil)
	_, err = d.svc.Enable(ctx, 7, "deleted", EnableInput{})
	require.Error(t, err)

	d.syncObjs.EXPECT().Find(ctx, int64(7), "not-project").Return(&sync_entity.SyncObject{
		UserID: 7, SyncID: "not-project", Kind: syncwire.KindAgent, DeletedAt: 0,
	}, nil)
	_, err = d.svc.Enable(ctx, 7, "not-project", EnableInput{})
	require.Error(t, err)
}

func TestDisableKeepsFiles_DeleteRemovesFiles(t *testing.T) {
	d := newTestSvc(t)
	ctx := context.Background()

	repoDir := filepath.Join(d.dataDir, "7", "12.git")
	require.NoError(t, os.MkdirAll(repoDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600))

	row := &git_repo_entity.GitRepo{
		ID: 12, UserID: 7, ProjectSyncID: "proj-1", Status: git_repo_entity.StatusEnabled,
	}
	d.gitRepos.EXPECT().FindByProject(ctx, int64(7), "proj-1").Return(row, nil)
	d.gitRepos.EXPECT().UpdateStatus(ctx, int64(12), git_repo_entity.StatusDisabled, d.nowMs).Return(nil)

	require.NoError(t, d.svc.Disable(ctx, 7, "proj-1"))
	_, err := os.Stat(repoDir)
	assert.NoError(t, err, "disable must keep files on disk")

	d.gitRepos.EXPECT().FindByProject(ctx, int64(7), "proj-1").Return(row, nil)
	d.gitRepos.EXPECT().Delete(ctx, int64(12)).Return(true, nil)

	require.NoError(t, d.svc.Delete(ctx, 7, "proj-1"))
	_, err = os.Stat(repoDir)
	assert.True(t, os.IsNotExist(err), "delete must remove directory from disk")
}

func TestIssueCredential_OnlyDesktopAndAgentred(t *testing.T) {
	d := newTestSvc(t)
	ctx := context.Background()

	cred, err := d.svc.IssueCredential(ctx, 7, 10, device_entity.KindDesktop)
	require.NoError(t, err)
	assert.Equal(t, "agentre", cred.Username)
	assert.NotEmpty(t, cred.Password)
	assert.Equal(t, d.nowMs+int64(GitCredTTL/time.Millisecond), cred.ExpiresAt)

	_, err = d.svc.IssueCredential(ctx, 7, 11, device_entity.KindAgentred)
	require.NoError(t, err)

	_, err = d.svc.IssueCredential(ctx, 7, 12, device_entity.KindCLI)
	require.Error(t, err)

	_, err = d.svc.IssueCredential(ctx, 7, 0, device_svc.KindPersonalToken)
	require.Error(t, err)
}

func TestAuthenticateGit_CredentialAndRevokedDeviceAndBannedUser(t *testing.T) {
	d := newTestSvc(t)
	ctx := context.Background()

	cred, err := d.svc.IssueCredential(ctx, 7, 10, device_entity.KindDesktop)
	require.NoError(t, err)

	// 正常有效设备
	d.devices.EXPECT().Find(ctx, int64(10)).Return(&device_entity.Device{
		ID: 10, UserID: 7, Kind: device_entity.KindDesktop, Status: consts.ACTIVE,
	}, nil)
	auth, err := d.svc.AuthenticateGit(ctx, cred.Password, true)
	require.NoError(t, err)
	assert.Equal(t, int64(7), auth.AccountID)
	assert.True(t, auth.CanWrite)

	// 已撤销设备立即失效
	d.devices.EXPECT().Find(ctx, int64(10)).Return(&device_entity.Device{
		ID: 10, UserID: 7, Kind: device_entity.KindDesktop, Status: consts.DELETE,
	}, nil)
	_, err = d.svc.AuthenticateGit(ctx, cred.Password, false)
	assert.ErrorIs(t, err, ErrGitUnauthorized)

	// 已封禁用户立即失效
	d.svc.gate = fakeGate{err: assert.AnError}
	_, err = d.svc.AuthenticateGit(ctx, cred.Password, false)
	assert.ErrorIs(t, err, ErrGitUnauthorized)
}

func TestAuthenticateGit_PersonalTokenScopes(t *testing.T) {
	d := newTestSvc(t)
	ctx := context.Background()
	pat := personal_token_svc.TokenPrefix + "secret-value"

	// 只有 git:read：允许读，拒绝写（403）
	d.svc.pat = fakePATResolver{principal: &device_svc.Principal{
		AccountID: 7, Kind: device_svc.KindPersonalToken, Scopes: []string{personal_token_entity.ScopeGitRead},
	}}
	auth, err := d.svc.AuthenticateGit(ctx, pat, false)
	require.NoError(t, err)
	assert.Equal(t, int64(7), auth.AccountID)
	assert.False(t, auth.CanWrite)

	_, err = d.svc.AuthenticateGit(ctx, pat, true)
	assert.ErrorIs(t, err, ErrGitForbidden)

	// git:write 隐含 git:read
	d.svc.pat = fakePATResolver{principal: &device_svc.Principal{
		AccountID: 7, Kind: device_svc.KindPersonalToken, Scopes: []string{personal_token_entity.ScopeGitWrite},
	}}
	auth, err = d.svc.AuthenticateGit(ctx, pat, false)
	require.NoError(t, err)
	assert.True(t, auth.CanWrite)

	auth, err = d.svc.AuthenticateGit(ctx, pat, true)
	require.NoError(t, err)
	assert.True(t, auth.CanWrite)

	// 无 git:* 范围 → 403
	d.svc.pat = fakePATResolver{principal: &device_svc.Principal{
		AccountID: 7, Kind: device_svc.KindPersonalToken, Scopes: []string{personal_token_entity.ScopeRead},
	}}
	_, err = d.svc.AuthenticateGit(ctx, pat, false)
	assert.ErrorIs(t, err, ErrGitForbidden)
}

func TestResolveRepoForGit_EnabledOnly(t *testing.T) {
	d := newTestSvc(t)
	ctx := context.Background()

	d.gitRepos.EXPECT().FindByProject(ctx, int64(7), "proj-1").Return(&git_repo_entity.GitRepo{
		ID: 5, UserID: 7, ProjectSyncID: "proj-1", Status: git_repo_entity.StatusEnabled,
	}, nil)
	resolved, err := d.svc.ResolveRepoForGit(ctx, 7, "proj-1")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(d.dataDir, "7", "5.git"), resolved.Dir)

	d.gitRepos.EXPECT().FindByProject(ctx, int64(7), "proj-disabled").Return(&git_repo_entity.GitRepo{
		ID: 6, UserID: 7, ProjectSyncID: "proj-disabled", Status: git_repo_entity.StatusDisabled,
	}, nil)
	_, err = d.svc.ResolveRepoForGit(ctx, 7, "proj-disabled")
	assert.ErrorIs(t, err, ErrRepoNotFound)

	d.gitRepos.EXPECT().FindByProject(ctx, int64(7), "foreign").Return(nil, nil)
	_, err = d.svc.ResolveRepoForGit(ctx, 7, "foreign")
	assert.ErrorIs(t, err, ErrRepoNotFound)
}

func TestNewService_MakesDataDirAbsolute(t *testing.T) {
	svc := newService(Config{DataDir: "relative/git-data"})
	assert.True(t, filepath.IsAbs(svc.RepoDir(7, 1)), "RepoDir must be absolute for safe.directory: %s", svc.RepoDir(7, 1))

	svcDefault := newService(Config{})
	assert.True(t, filepath.IsAbs(svcDefault.RepoDir(7, 1)), "default RepoDir must be absolute: %s", svcDefault.RepoDir(7, 1))
}

func TestEnable_ConcurrentDuplicateKeyReturnsExistingRepo(t *testing.T) {
	d := newTestSvc(t)
	ctx := context.Background()

	d.syncObjs.EXPECT().Find(ctx, int64(7), "proj-race").Return(&sync_entity.SyncObject{
		UserID: 7, SyncID: "proj-race", Kind: syncwire.KindProject,
	}, nil)

	dupErr := &mysqldriver.MySQLError{
		Number:  1062,
		Message: "Duplicate entry '7-proj-race' for key 'git_repos.uk_git_repos_user_project'",
	}
	winner := &git_repo_entity.GitRepo{
		ID: 42, UserID: 7, ProjectSyncID: "proj-race", Status: git_repo_entity.StatusEnabled,
	}

	gomock.InOrder(
		d.gitRepos.EXPECT().FindByProject(ctx, int64(7), "proj-race").Return(nil, nil),
		d.gitRepos.EXPECT().Create(ctx, gomock.Any()).Return(dupErr),
		d.gitRepos.EXPECT().FindByProject(ctx, int64(7), "proj-race").Return(winner, nil),
	)

	view, err := d.svc.Enable(ctx, 7, "proj-race", EnableInput{})
	require.NoError(t, err)
	require.NotNil(t, view)
	assert.Equal(t, "proj-race", view.ProjectSyncID)
	assert.True(t, view.Enabled)
	_, statErr := os.Stat(filepath.Join(d.svc.RepoDir(7, 42), "HEAD"))
	assert.NoError(t, statErr, "loser must still ensure bare repo exists")
}

func TestDirSizeBytes_IgnoresVanishedFiles(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "keep.txt"), []byte("hello"), 0o600))

	// 并发创建并立刻删除临时文件，模拟 git gc / receive-pack 写临时对象时文件在遍历中途消失。
	tmpSub := filepath.Join(root, "objects")
	require.NoError(t, os.MkdirAll(tmpSub, 0o750))

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			p := filepath.Join(tmpSub, "tmp-"+string(rune('a'+(i%26))))
			_ = os.WriteFile(p, []byte("x"), 0o600)
			_ = os.Remove(p)
		}
	}()

	for i := 0; i < 200; i++ {
		sz, err := dirSizeBytes(root)
		require.NoError(t, err)
		assert.GreaterOrEqual(t, sz, int64(5))
	}
	close(stop)
	wg.Wait()

	// 根目录本身不存在时仍应返回 fs.ErrNotExist。
	_, err := dirSizeBytes(filepath.Join(root, "does-not-exist"))
	assert.ErrorIs(t, err, fs.ErrNotExist)
}

func TestEnable_RejectsOverlongUpstreamURLOrToken(t *testing.T) {
	d := newTestSvc(t)
	d.svc.lookupIP = staticLookup("93.184.216.34")
	ctx := context.Background()

	// 超过 1024 字节的上游 URL 必须在校验阶段返回 InvalidParameter，而不是落库报错。
	longURL := "https://github.com/org/" + strings.Repeat("a", 1025-len("https://github.com/org/"))
	_, err := d.svc.Enable(ctx, 7, "proj-long-url", EnableInput{UpstreamURL: longURL})
	var httpErr *httputils.Error
	require.True(t, errors.As(err, &httpErr), "expected httputils.Error, got %v", err)
	assert.Equal(t, code.InvalidParameter, httpErr.Code)

	// 超过 1000 字节的令牌同理。
	longTok := strings.Repeat("t", 1001)
	_, err = d.svc.Enable(ctx, 7, "proj-long-tok", EnableInput{
		UpstreamURL:   "https://github.com/org/repo.git",
		UpstreamToken: &longTok,
	})
	httpErr = nil
	require.True(t, errors.As(err, &httpErr), "expected httputils.Error, got %v", err)
	assert.Equal(t, code.InvalidParameter, httpErr.Code)
}

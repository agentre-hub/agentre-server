package git_repo_svc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/gitkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/git_repo_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
)

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(cleanGitEnv(),
		"GIT_AUTHOR_NAME=Tester",
		"GIT_AUTHOR_EMAIL=tester@example.com",
		"GIT_COMMITTER_NAME=Tester",
		"GIT_COMMITTER_EMAIL=tester@example.com",
	)
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git %v failed: %s", args, string(out))
	return strings.TrimSpace(string(out))
}

// seedBareRepoWithBranches 初始化一个包含 main 与 feat 分支的裸仓库，返回 mainSHA 与 featSHA。
func seedBareRepoWithBranches(t *testing.T, bareDir string) (mainSHA, featSHA string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(bareDir), 0o750))
	runGitCmd(t, filepath.Dir(bareDir), "init", "--bare", "--initial-branch=main", bareDir)

	work := t.TempDir()
	runGitCmd(t, work, "init", "--initial-branch=main")
	require.NoError(t, os.WriteFile(filepath.Join(work, "README.md"), []byte("hello\n"), 0o600))
	runGitCmd(t, work, "add", "README.md")
	runGitCmd(t, work, "commit", "-m", "init readme")
	mainSHA = runGitCmd(t, work, "rev-parse", "HEAD")

	runGitCmd(t, work, "checkout", "-b", "feat")
	require.NoError(t, os.WriteFile(filepath.Join(work, "feature.txt"), []byte("line1\nline2\n"), 0o600))
	runGitCmd(t, work, "add", "feature.txt")
	runGitCmd(t, work, "commit", "-m", "add feature")
	featSHA = runGitCmd(t, work, "rev-parse", "HEAD")

	runGitCmd(t, work, "remote", "add", "origin", bareDir)
	runGitCmd(t, work, "push", "origin", "main", "feat")
	runGitCmd(t, bareDir, "symbolic-ref", "HEAD", "refs/heads/main")
	return mainSHA, featSHA
}

func TestOps_HeadsRangeFileAt_AndAccountIsolation(t *testing.T) {
	d := newTestSvc(t)
	ctx := context.Background()

	row := &git_repo_entity.GitRepo{
		ID:            11,
		UserID:        7,
		ProjectSyncID: "proj-ops",
		DefaultBranch: "main",
		Status:        git_repo_entity.StatusEnabled,
	}
	bareDir := d.svc.RepoDir(7, 11)
	mainSHA, featSHA := seedBareRepoWithBranches(t, bareDir)

	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-ops").Return(row, nil).Times(4)
	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(99), "proj-ops").Return(nil, nil)

	// Heads
	heads, err := d.svc.Heads(ctx, 7, "proj-ops")
	require.NoError(t, err)
	assert.Equal(t, "main", heads.DefaultBase)
	assert.Len(t, heads.Heads, 2)

	// Range (MergeBase)
	rng, err := d.svc.Range(ctx, 7, "proj-ops", "main", "feat", false)
	require.NoError(t, err)
	assert.Equal(t, mainSHA, rng.MergeBase)
	assert.Equal(t, featSHA, rng.Head)
	assert.Equal(t, mainSHA, rng.BaseSHA)
	require.Len(t, rng.Files, 1)
	assert.Equal(t, "feature.txt", rng.Files[0].Path)
	assert.Equal(t, "A", rng.Files[0].Status)
	require.Len(t, rng.Commits, 1)
	assert.Equal(t, "add feature", rng.Commits[0].Subject)

	// FileAt
	fileRes, err := d.svc.FileAt(ctx, 7, "proj-ops", featSHA, "feature.txt")
	require.NoError(t, err)
	assert.True(t, fileRes.Exists)
	assert.False(t, fileRes.TooLarge)
	assert.Equal(t, "line1\nline2\n", string(fileRes.Content))

	// Invalid ref rejected by gitkit
	_, err = d.svc.FileAt(ctx, 7, "proj-ops", "--all", "feature.txt")
	assert.ErrorIs(t, err, gitkit.ErrRefNotFound)

	// Other account rejected
	_, err = d.svc.Heads(ctx, 99, "proj-ops")
	assert.Error(t, err)
}

func TestOps_MergeWithoutUpstream_SquashAndConflict(t *testing.T) {
	d := newTestSvc(t)
	ctx := context.Background()

	ctrl := gomock.NewController(t)
	users := mock_user_repo.NewMockUserRepo(ctrl)
	user_repo.RegisterUser(users)
	t.Cleanup(func() { user_repo.RegisterUser(nil) })

	row := &git_repo_entity.GitRepo{
		ID:            12,
		UserID:        7,
		ProjectSyncID: "proj-merge",
		DefaultBranch: "main",
		Status:        git_repo_entity.StatusEnabled,
	}
	bareDir := d.svc.RepoDir(7, 12)
	_, featSHA := seedBareRepoWithBranches(t, bareDir)

	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-merge").Return(row, nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(12)).Return(row, nil)
	users.EXPECT().Find(gomock.Any(), int64(7)).Return(&user_entity.User{ID: 7, DisplayName: "Alice"}, nil)
	d.gitRepos.EXPECT().UpdateSizeAndBranch(gomock.Any(), int64(12), gomock.Any(), "main", d.nowMs).Return(nil)

	res, err := d.svc.Merge(ctx, 7, "proj-merge", MergeInput{
		Base:           "main",
		Source:         "feat",
		ExpectedSource: featSHA,
		Method:         gitkit.MergeMethodSquash,
		Title:          "Squash feat",
		Body:           "body text",
	})
	require.NoError(t, err)
	assert.NotEmpty(t, res.MergedSHA)
	assert.False(t, res.Pushed)
	assert.Equal(t, UpstreamResultNone, res.Upstream.State)

	// 验证提交作者为账号显示名 + noreply 邮箱
	authorLine := runGitCmd(t, bareDir, "log", "-1", "--format=%an <%ae>", res.MergedSHA)
	assert.Equal(t, "Alice <7+agentre@users.noreply.agentre.local>", authorLine)

	// ExpectedSource 不匹配返回 ErrSourceMoved
	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-merge").Return(row, nil)
	d.gitRepos.EXPECT().Find(gomock.Any(), int64(12)).Return(row, nil)
	users.EXPECT().Find(gomock.Any(), int64(7)).Return(&user_entity.User{ID: 7, DisplayName: "Alice"}, nil)
	_, err = d.svc.Merge(ctx, 7, "proj-merge", MergeInput{
		Base:           "main",
		Source:         "feat",
		ExpectedSource: strings.Repeat("0", 40),
		Method:         gitkit.MergeMethodSquash,
		Title:          "stale",
	})
	assert.ErrorIs(t, err, gitkit.ErrSourceMoved)
}

// 规格「停用托管：只停止同步与新审阅使用托管，不删除仓库」「以后再启用托管：已存在的审阅留在原宿主」：
// 停用后已有审阅照常看 diff、照常合并，但不再与上游同步（不拉也不推）。
func TestOps_DisabledRepo_ExistingReviewsStillWork_NoUpstreamSync(t *testing.T) {
	d := newTestSvc(t)
	ctx := context.Background()

	ctrl := gomock.NewController(t)
	users := mock_user_repo.NewMockUserRepo(ctrl)
	user_repo.RegisterUser(users)
	t.Cleanup(func() { user_repo.RegisterUser(nil) })

	row := &git_repo_entity.GitRepo{
		ID:            13,
		UserID:        7,
		ProjectSyncID: "proj-off",
		DefaultBranch: "main",
		Status:        git_repo_entity.StatusDisabled,
		UpstreamURL:   "https://upstream.invalid/acme/repo.git",
		UpstreamState: git_repo_entity.UpstreamStateOK,
	}
	bareDir := d.svc.RepoDir(7, 13)
	mainSHA, featSHA := seedBareRepoWithBranches(t, bareDir)

	d.gitRepos.EXPECT().FindByProject(gomock.Any(), int64(7), "proj-off").Return(row, nil).Times(4)

	heads, err := d.svc.Heads(ctx, 7, "proj-off")
	require.NoError(t, err)
	assert.Len(t, heads.Heads, 2)

	rng, err := d.svc.Range(ctx, 7, "proj-off", "main", "feat", false)
	require.NoError(t, err)
	assert.Equal(t, mainSHA, rng.MergeBase)

	fileRes, err := d.svc.FileAt(ctx, 7, "proj-off", featSHA, "feature.txt")
	require.NoError(t, err)
	assert.True(t, fileRes.Exists)

	d.gitRepos.EXPECT().Find(gomock.Any(), int64(13)).Return(row, nil)
	users.EXPECT().Find(gomock.Any(), int64(7)).Return(&user_entity.User{ID: 7, DisplayName: "Alice"}, nil)
	d.gitRepos.EXPECT().UpdateSizeAndBranch(gomock.Any(), int64(13), gomock.Any(), "main", d.nowMs).Return(nil)

	res, err := d.svc.Merge(ctx, 7, "proj-off", MergeInput{
		Base:           "main",
		Source:         "feat",
		ExpectedSource: featSHA,
		Method:         gitkit.MergeMethodSquash,
		Title:          "Squash feat",
	})
	require.NoError(t, err)
	assert.NotEmpty(t, res.MergedSHA)
	assert.False(t, res.Pushed)
	assert.Equal(t, UpstreamResultNone, res.Upstream.State)
}

// 分支与同名标签并存时，默认分支要记成分支本名：for-each-ref 的 refname:short 会写成 heads/<name>，
// 之后的默认分支保护与上游同步都会按一个不存在的分支名去找。
func TestRefreshAfterPush_BranchSharingNameWithTagKeepsPlainName(t *testing.T) {
	d := newTestSvc(t)
	ctx := context.Background()

	bareDir := d.svc.RepoDir(7, 12)
	require.NoError(t, os.MkdirAll(filepath.Dir(bareDir), 0o750))
	runGitCmd(t, filepath.Dir(bareDir), "init", "--bare", "--initial-branch=release", bareDir)
	work := t.TempDir()
	runGitCmd(t, work, "init", "--initial-branch=release")
	require.NoError(t, os.WriteFile(filepath.Join(work, "README.md"), []byte("hello\n"), 0o600))
	runGitCmd(t, work, "add", "README.md")
	runGitCmd(t, work, "commit", "-m", "init")
	runGitCmd(t, work, "tag", "release")
	runGitCmd(t, work, "remote", "add", "origin", bareDir)
	runGitCmd(t, work, "push", "origin", "refs/heads/release:refs/heads/release", "refs/tags/release:refs/tags/release")

	d.gitRepos.EXPECT().UpdateSizeAndBranch(gomock.Any(), int64(12), gomock.Any(), "release", d.nowMs).Return(nil)
	require.NoError(t, d.svc.RefreshAfterPush(ctx, &ResolvedRepo{ID: 12, Dir: bareDir}))
}

// 首推只带一个超过 255 字符的分支：default_branch 是 varchar(255)，把它写进同一条 UPDATE 会让 MySQL
// 严格模式拒掉整条语句（size_bytes 一起丢），配额从此按 0 计。超长分支名不能当默认分支。
func TestRefreshAfterPush_OverlongOnlyBranchIsNotTakenAsDefault(t *testing.T) {
	d := newTestSvc(t)
	ctx := context.Background()

	long := strings.Repeat("a", 200) + "/" + strings.Repeat("b", 100)
	bareDir := d.svc.RepoDir(7, 14)
	require.NoError(t, os.MkdirAll(filepath.Dir(bareDir), 0o750))
	runGitCmd(t, filepath.Dir(bareDir), "init", "--bare", bareDir)
	work := t.TempDir()
	runGitCmd(t, work, "init", "--initial-branch=x")
	require.NoError(t, os.WriteFile(filepath.Join(work, "README.md"), []byte("hello\n"), 0o600))
	runGitCmd(t, work, "add", "README.md")
	runGitCmd(t, work, "commit", "-m", "init")
	runGitCmd(t, work, "remote", "add", "origin", bareDir)
	runGitCmd(t, work, "push", "origin", "refs/heads/x:refs/heads/"+long)

	d.gitRepos.EXPECT().UpdateSizeAndBranch(gomock.Any(), int64(14),
		gomock.Cond(func(x any) bool { return x.(int64) > 0 }), "", d.nowMs).Return(nil)
	require.NoError(t, d.svc.RefreshAfterPush(ctx, &ResolvedRepo{ID: 14, Dir: bareDir}))
}

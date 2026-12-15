package git_repo_svc

import (
	"context"
	"fmt"
	"strings"

	"github.com/agentre-hub/agentre/pkg/gitkit"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre-server/internal/model/entity/git_repo_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/git_repo_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
)

// HeadsResult 是托管裸仓库的分支头查询结果。
type HeadsResult struct {
	Heads       []gitkit.Head
	DefaultBase string
}

// RangeResult 是托管裸仓库的范围 diff 与提交列表结果。
type RangeResult struct {
	MergeBase string
	Head      string
	BaseSHA   string
	Files     []gitkit.FileChange
	Commits   []gitkit.Commit
	Truncated bool
}

// FileResult 是托管裸仓库指定提交下单个文件的读取结果。
type FileResult struct {
	Content  []byte
	Exists   bool
	TooLarge bool
}

// MergeInput 是托管裸仓库合并请求的输入。
type MergeInput struct {
	Review         string
	Base           string
	Source         string
	ExpectedSource string
	Method         string
	Title          string
	Body           string
}

// UpstreamPushStatus 描述合并后或重试推回上游的结果分类。
type UpstreamPushStatus struct {
	State  string // none | ok | failed
	Code   string // diverged | auth_failed | network | rejected
	Detail string
}

// MergeResult 是托管裸仓库合并与上游推回的组合结果。
type MergeResult struct {
	MergedSHA string
	Pushed    bool
	Upstream  UpstreamPushStatus
}

func (s *gitRepoSvc) requireEnabledRepo(ctx context.Context, userID int64, projectSyncID string) (*git_repo_entity.GitRepo, error) {
	projectSyncID = strings.TrimSpace(projectSyncID)
	if userID <= 0 || projectSyncID == "" {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	row, err := git_repo_repo.GitRepo().FindByProject(ctx, userID, projectSyncID)
	if err != nil {
		return nil, err
	}
	if row == nil || !row.IsEnabled() {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	return row, nil
}

// requireRepo 取本账号的托管仓库，不看是否停用：停用只停止同步与新审阅使用托管，
// 已在托管宿主上的审阅仍要能看 diff、能合并。
func (s *gitRepoSvc) requireRepo(ctx context.Context, userID int64, projectSyncID string) (*git_repo_entity.GitRepo, error) {
	projectSyncID = strings.TrimSpace(projectSyncID)
	if userID <= 0 || projectSyncID == "" {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	row, err := git_repo_repo.GitRepo().FindByProject(ctx, userID, projectSyncID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	return row, nil
}

func (s *gitRepoSvc) bareKitRepo(row *git_repo_entity.GitRepo, env []string) gitkit.Repo {
	if len(env) == 0 {
		env = cleanGitEnv()
	}
	return gitkit.Repo{
		Dir: s.RepoDir(row.UserID, row.ID),
		Env: env,
	}
}

func (s *gitRepoSvc) Heads(ctx context.Context, userID int64, projectSyncID string) (*HeadsResult, error) {
	row, err := s.requireRepo(ctx, userID, projectSyncID)
	if err != nil {
		return nil, err
	}
	heads, err := s.bareKitRepo(row, nil).Heads(ctx)
	if err != nil {
		return nil, err
	}
	return &HeadsResult{
		Heads:       heads,
		DefaultBase: row.DefaultBranch,
	}, nil
}

func (s *gitRepoSvc) Range(ctx context.Context, userID int64, projectSyncID, base, head string, direct bool) (*RangeResult, error) {
	row, err := s.requireRepo(ctx, userID, projectSyncID)
	if err != nil {
		return nil, err
	}
	kit := s.bareKitRepo(row, nil)
	baseSHA, err := kit.Resolve(ctx, base)
	if err != nil {
		return nil, err
	}
	mode := gitkit.RangeMergeBase
	if direct {
		mode = gitkit.RangeDirect
	}
	rng, err := kit.Changes(ctx, base, head, mode)
	if err != nil {
		return nil, err
	}
	commits, err := kit.Commits(ctx, rng.MergeBase, rng.Head)
	if err != nil {
		return nil, err
	}
	return &RangeResult{
		MergeBase: rng.MergeBase,
		Head:      rng.Head,
		BaseSHA:   baseSHA,
		Files:     rng.Files,
		Commits:   commits,
		Truncated: rng.Truncated,
	}, nil
}

func (s *gitRepoSvc) FileAt(ctx context.Context, userID int64, projectSyncID, commit, path string) (*FileResult, error) {
	row, err := s.requireRepo(ctx, userID, projectSyncID)
	if err != nil {
		return nil, err
	}
	content, exists, tooLarge, err := s.bareKitRepo(row, nil).FileAt(ctx, commit, path)
	if err != nil {
		return nil, err
	}
	return &FileResult{
		Content:  content,
		Exists:   exists,
		TooLarge: tooLarge,
	}, nil
}

func (s *gitRepoSvc) Merge(ctx context.Context, userID int64, projectSyncID string, in MergeInput) (*MergeResult, error) {
	row, err := s.requireRepo(ctx, userID, projectSyncID)
	if err != nil {
		return nil, err
	}
	method := strings.TrimSpace(in.Method)
	if method == "" {
		method = gitkit.MergeMethodSquash
	}
	if method != gitkit.MergeMethodSquash && method != gitkit.MergeMethodMerge {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	author := s.mergeAuthor(ctx, userID)

	unlock, err := s.LockPush(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	defer unlock()

	// 锁内重读；停用的仓库照常合并（已有审阅留在原宿主），只是不再与上游同步。
	reloaded, err := git_repo_repo.GitRepo().Find(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	if reloaded == nil {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	row = reloaded
	syncUpstream := row.IsEnabled() && row.UpstreamURL != ""

	// 合并前尽力从上游快进基线分支，减少推回时的非快进冲突；
	// 若当前基线已有待推合并或上游暂时不可达，不阻断托管仓库内的合并。
	pendingForBase := row.UpstreamState == git_repo_entity.UpstreamStatePendingPush &&
		(row.PendingPushBranch == "" || row.PendingPushBranch == in.Base)
	if syncUpstream && !pendingForBase &&
		(row.DefaultBranch == "" || in.Base == row.DefaultBranch) {
		_ = s.syncLocked(ctx, row)
	}

	kit := s.bareKitRepo(row, nil)
	res, err := kit.MergeIntoRef(ctx, gitkit.MergeSpec{
		Base:           in.Base,
		Source:         in.Source,
		ExpectedSource: in.ExpectedSource,
		Method:         method,
		Title:          in.Title,
		Body:           in.Body,
		Author:         author,
	})
	if err != nil {
		return nil, err
	}

	// MergeIntoRef 已落盘，后续元数据刷新、上游推回与状态落库必须脱离请求取消上下文，
	// 避免浏览器断开导致丢失推回或丢失 pending_push 状态。
	postCtx, postCancel := context.WithTimeout(context.WithoutCancel(ctx), s.syncTimeout)
	defer postCancel()

	s.refreshRepoMetaBestEffort(postCtx, row)

	if !syncUpstream {
		return &MergeResult{
			MergedSHA: res.SHA,
			Pushed:    false,
			Upstream:  UpstreamPushStatus{State: UpstreamResultNone},
		}, nil
	}

	upStatus := s.pushBaseLocked(postCtx, row, in.Base)
	return &MergeResult{
		MergedSHA: res.SHA,
		Pushed:    upStatus.State == UpstreamResultOK,
		Upstream:  upStatus,
	}, nil
}

func (s *gitRepoSvc) mergeAuthor(ctx context.Context, userID int64) gitkit.Ident {
	name := ""
	if ur := user_repo.User(); ur != nil {
		if u, err := ur.Find(ctx, userID); err == nil && u != nil {
			name = strings.TrimSpace(u.DisplayName)
		}
	}
	if name == "" {
		name = fmt.Sprintf("user-%d", userID)
	}
	return gitkit.Ident{
		Name:  name,
		Email: fmt.Sprintf("%d+agentre@users.noreply.agentre.local", userID),
	}
}

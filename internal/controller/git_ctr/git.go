// Package git_ctr 提供 git 托管管理端点、短期凭据签发以及 git smart HTTP 处理器。
package git_ctr

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/agentre-hub/agentre/pkg/gitkit"
	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/limit"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/git"
	"github.com/agentre-hub/agentre-server/internal/pkg/apierr"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/git_repo_svc"
)

const gitAuthFailPerIP = 30

// AuthFailLimiter 记录 git Basic 鉴权失败次数；达到限流时返回 true。
type AuthFailLimiter interface {
	RecordFailure(ctx context.Context, ip string) bool
}

type redisAuthFailLimiter struct{}

func (redisAuthFailLimiter) RecordFailure(ctx context.Context, ip string) bool {
	rc := redis.Default()
	if rc == nil || ip == "" {
		return false
	}
	_, err := limit.NewPeriodLimit(60, gitAuthFailPerIP, rc, "rl:git_auth_fail").Take(ctx, ip)
	if err == nil {
		return false
	}
	var httpErr *httputils.Error
	return errors.As(err, &httpErr) && httpErr.Status == http.StatusTooManyRequests
}

// Git 是 git 托管控制器。
type Git struct {
	svc     git_repo_svc.GitRepoSvc
	limiter AuthFailLimiter
}

// New 构造控制器；svc 为 nil 时在请求时回落到 git_repo_svc.Default()。
func New(svc git_repo_svc.GitRepoSvc) *Git {
	return &Git{
		svc:     svc,
		limiter: redisAuthFailLimiter{},
	}
}

func (g *Git) service() git_repo_svc.GitRepoSvc {
	if g.svc != nil {
		return g.svc
	}
	return git_repo_svc.Default()
}

func toRepoItem(v git_repo_svc.RepoView) api.RepoItem {
	return api.RepoItem{
		ProjectSyncID:     v.ProjectSyncID,
		URL:               v.URL,
		UpstreamURL:       v.UpstreamURL,
		UpstreamTokenSet:  v.UpstreamTokenSet,
		DefaultBranch:     v.DefaultBranch,
		SizeBytes:         v.SizeBytes,
		QuotaBytes:        v.QuotaBytes,
		LastSyncAt:        v.LastSyncAt,
		LastSyncOk:        v.LastSyncOk,
		LastSyncError:     v.LastSyncError,
		LastSyncErrorCode: v.LastSyncErrorCode,
		UpstreamState:     v.UpstreamState,
		Empty:             v.Empty,
		Enabled:           v.Enabled,
	}
}

// IssueCredential 签发 1 小时有效的短期 git 凭据（仅 desktop 与 agentred 设备）。
func (g *Git) IssueCredential(c *gin.Context, _ *api.IssueCredentialRequest) (*api.IssueCredentialResponse, error) {
	ctx := c.Request.Context()
	svc := g.service()
	if svc == nil {
		return nil, i18n.NewInternalError(ctx, code.ServerError)
	}
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	cred, err := svc.IssueCredential(ctx, userID, ginctx.DeviceID(c), ginctx.DeviceKind(c))
	if err != nil {
		return nil, err
	}
	return &api.IssueCredentialResponse{
		Username:  cred.Username,
		Password:  cred.Password,
		ExpiresAt: cred.ExpiresAt,
	}, nil
}

// ListRepos 返回当前账号下全部托管仓库。
func (g *Git) ListRepos(c *gin.Context, _ *api.ListReposRequest) (*api.ListReposResponse, error) {
	ctx := c.Request.Context()
	svc := g.service()
	if svc == nil {
		return nil, i18n.NewInternalError(ctx, code.ServerError)
	}
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	views, err := svc.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	items := make([]api.RepoItem, 0, len(views))
	for _, v := range views {
		items = append(items, toRepoItem(v))
	}
	return &api.ListReposResponse{Items: items}, nil
}

// EnableRepo 启用或重新启用某个项目的 git 托管（仅桌面端）。
func (g *Git) EnableRepo(c *gin.Context, req *api.EnableRepoRequest) (*api.EnableRepoResponse, error) {
	ctx := c.Request.Context()
	svc := g.service()
	if svc == nil {
		return nil, i18n.NewInternalError(ctx, code.ServerError)
	}
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	view, err := svc.Enable(ctx, userID, req.Project, git_repo_svc.EnableInput{
		UpstreamURL:   req.UpstreamURL,
		UpstreamToken: req.UpstreamToken,
	})
	if err != nil {
		return nil, err
	}
	return &api.EnableRepoResponse{RepoItem: toRepoItem(*view)}, nil
}

// SyncRepo 触发一次上游基线分支同步（会话或设备）。
func (g *Git) SyncRepo(c *gin.Context, req *api.SyncRepoRequest) (*api.SyncRepoResponse, error) {
	ctx := c.Request.Context()
	svc := g.service()
	if svc == nil {
		return nil, i18n.NewInternalError(ctx, code.ServerError)
	}
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	view, err := svc.SyncUpstream(ctx, userID, req.Project)
	if err != nil {
		return nil, err
	}
	return &api.SyncRepoResponse{RepoItem: toRepoItem(*view)}, nil
}

// Heads 返回托管仓库的全部分支头与默认基线。
func (g *Git) Heads(c *gin.Context) {
	ctx := c.Request.Context()
	svc := g.service()
	if svc == nil {
		_ = httputils.HandleError(c, i18n.NewInternalError(ctx, code.ServerError))
		return
	}
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		_ = httputils.HandleError(c, err)
		return
	}
	project := c.Param("project")
	if project == "" {
		_ = httputils.HandleError(c, i18n.NewError(ctx, code.InvalidParameter))
		return
	}
	res, err := svc.Heads(ctx, userID, project)
	if err != nil {
		writeGitOpError(c, err)
		return
	}
	heads := make([]api.HeadItem, 0, len(res.Heads))
	for _, h := range res.Heads {
		heads = append(heads, api.HeadItem{
			Name:    h.Name,
			SHA:     h.SHA,
			Current: h.Current,
		})
	}
	httputils.HandleResp(c, &api.HeadsResponse{
		Heads:       heads,
		DefaultBase: res.DefaultBase,
	})
}

// Range 返回两个引用之间的文件变更与提交列表。
func (g *Git) Range(c *gin.Context) {
	ctx := c.Request.Context()
	svc := g.service()
	if svc == nil {
		_ = httputils.HandleError(c, i18n.NewInternalError(ctx, code.ServerError))
		return
	}
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		_ = httputils.HandleError(c, err)
		return
	}
	project := c.Param("project")
	base := c.Query("base")
	head := c.Query("head")
	if project == "" || base == "" || head == "" {
		_ = httputils.HandleError(c, i18n.NewError(ctx, code.InvalidParameter))
		return
	}
	direct, _ := strconv.ParseBool(c.Query("direct"))
	res, err := svc.Range(ctx, userID, project, base, head, direct)
	if err != nil {
		writeGitOpError(c, err)
		return
	}
	files := make([]api.FileChangeItem, 0, len(res.Files))
	for _, f := range res.Files {
		files = append(files, api.FileChangeItem{
			Path:    f.Path,
			OldPath: f.OldPath,
			Status:  f.Status,
			Added:   f.Added,
			Deleted: f.Deleted,
			Binary:  f.Binary,
			OldSize: f.OldSize,
			NewSize: f.NewSize,
		})
	}
	commits := make([]api.CommitItem, 0, len(res.Commits))
	for _, cm := range res.Commits {
		commits = append(commits, api.CommitItem{
			SHA:     cm.SHA,
			Subject: cm.Subject,
			Author:  cm.Author,
			At:      cm.At,
		})
	}
	httputils.HandleResp(c, &api.RangeResponse{
		MergeBase: res.MergeBase,
		Head:      res.Head,
		BaseSHA:   res.BaseSHA,
		Files:     files,
		Commits:   commits,
		Truncated: res.Truncated,
	})
}

// File 读取托管仓库指定提交下的单个文件。
func (g *Git) File(c *gin.Context) {
	ctx := c.Request.Context()
	svc := g.service()
	if svc == nil {
		_ = httputils.HandleError(c, i18n.NewInternalError(ctx, code.ServerError))
		return
	}
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		_ = httputils.HandleError(c, err)
		return
	}
	project := c.Param("project")
	commit := c.Query("commit")
	path := c.Query("path")
	if project == "" || commit == "" || path == "" {
		_ = httputils.HandleError(c, i18n.NewError(ctx, code.InvalidParameter))
		return
	}
	res, err := svc.FileAt(ctx, userID, project, commit, path)
	if err != nil {
		writeGitOpError(c, err)
		return
	}
	httputils.HandleResp(c, &api.FileResponse{
		Content:  res.Content,
		Exists:   res.Exists,
		TooLarge: res.TooLarge,
	})
}

// Merge 在托管裸仓库上无工作区合并源分支到基线，并按配置推回上游。
func (g *Git) Merge(c *gin.Context) {
	ctx := c.Request.Context()
	svc := g.service()
	if svc == nil {
		_ = httputils.HandleError(c, i18n.NewInternalError(ctx, code.ServerError))
		return
	}
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		_ = httputils.HandleError(c, err)
		return
	}
	project := c.Param("project")
	var req api.MergeRequest
	if err := c.ShouldBindJSON(&req); err != nil || project == "" || req.Base == "" || req.Source == "" || req.ExpectedSource == "" || req.Title == "" {
		_ = httputils.HandleError(c, i18n.NewError(ctx, code.InvalidParameter))
		return
	}
	res, err := svc.Merge(ctx, userID, project, git_repo_svc.MergeInput{
		Review:         req.Review,
		Base:           req.Base,
		Source:         req.Source,
		ExpectedSource: req.ExpectedSource,
		Method:         req.Method,
		Title:          req.Title,
		Body:           req.Body,
	})
	if err != nil {
		writeGitOpError(c, err)
		return
	}
	httputils.HandleResp(c, &api.MergeResponse{
		MergedSHA: res.MergedSHA,
		Pushed:    res.Pushed,
		Upstream: api.UpstreamPushStatus{
			State:  res.Upstream.State,
			Code:   res.Upstream.Code,
			Detail: res.Upstream.Detail,
		},
	})
}

// PushUpstream 重试将托管分支推回上游；可选 JSON 体 {base} 指定目标分支，省略时使用默认分支。
func (g *Git) PushUpstream(c *gin.Context) {
	ctx := c.Request.Context()
	svc := g.service()
	if svc == nil {
		_ = httputils.HandleError(c, i18n.NewInternalError(ctx, code.ServerError))
		return
	}
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		_ = httputils.HandleError(c, err)
		return
	}
	project := c.Param("project")
	if project == "" {
		_ = httputils.HandleError(c, i18n.NewError(ctx, code.InvalidParameter))
		return
	}
	var req api.PushUpstreamRequest
	if c.Request.Body != nil && c.Request.ContentLength != 0 {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			_ = httputils.HandleError(c, i18n.NewError(ctx, code.InvalidParameter))
			return
		}
	}
	st, err := svc.PushUpstream(ctx, userID, project, req.Base)
	if err != nil {
		writeGitOpError(c, err)
		return
	}
	httputils.HandleResp(c, &api.PushUpstreamResponse{
		Upstream: api.UpstreamPushStatus{
			State:  st.State,
			Code:   st.Code,
			Detail: st.Detail,
		},
	})
}

// writeGitOpError 将 gitkit.Error 写成带 {code, detail, files} 的结构化错误信封（契约 C5）；
// 其余业务错误走标准 httputils.HandleError。
func writeGitOpError(c *gin.Context, err error) {
	var ge *gitkit.Error
	if !errors.As(err, &ge) {
		_ = httputils.HandleError(c, err)
		return
	}
	status := http.StatusConflict
	biz := code.OperationFailed
	switch ge.Code {
	case gitkit.ErrCodeRefNotFound, gitkit.ErrCodeNotARepo, gitkit.ErrCodeNoRemoteBase:
		status = http.StatusNotFound
		biz = code.NotFound
	case gitkit.ErrCodeAuthFailed, gitkit.ErrCodeNetwork:
		status = http.StatusBadGateway
		biz = code.OperationFailed
	case gitkit.ErrCodeGitMissing:
		status = http.StatusServiceUnavailable
		biz = code.ServerError
	}
	apierr.AbortWithData(c, status, biz, api.GitErrorData{
		Code:   ge.Code,
		Detail: ge.Detail,
		Files:  ge.Files,
	})
}

// DisableRepo 停用托管，保留磁盘仓库文件（仅桌面端）。
func (g *Git) DisableRepo(c *gin.Context, req *api.DisableRepoRequest) (*api.DisableRepoResponse, error) {
	ctx := c.Request.Context()
	svc := g.service()
	if svc == nil {
		return nil, i18n.NewInternalError(ctx, code.ServerError)
	}
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	if err := svc.Disable(ctx, userID, req.Project); err != nil {
		return nil, err
	}
	return &api.DisableRepoResponse{}, nil
}

// DeleteRepo 永久删除托管仓库与磁盘目录（仅桌面端）。
func (g *Git) DeleteRepo(c *gin.Context, req *api.DeleteRepoRequest) (*api.DeleteRepoResponse, error) {
	ctx := c.Request.Context()
	svc := g.service()
	if svc == nil {
		return nil, i18n.NewInternalError(ctx, code.ServerError)
	}
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	if err := svc.Delete(ctx, userID, req.Project); err != nil {
		return nil, err
	}
	return &api.DeleteRepoResponse{}, nil
}

// abortRateLimited 按全站统一窗口（60s）返回 429。
func abortRateLimited(c *gin.Context) {
	c.Header("Retry-After", strconv.Itoa(60))
	c.AbortWithStatus(http.StatusTooManyRequests)
}

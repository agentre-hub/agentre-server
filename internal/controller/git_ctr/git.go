// Package git_ctr 提供 git 托管管理端点、短期凭据签发以及 git smart HTTP 处理器。
package git_ctr

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/limit"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/git"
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
		ProjectSyncID:    v.ProjectSyncID,
		URL:              v.URL,
		UpstreamURL:      v.UpstreamURL,
		UpstreamTokenSet: v.UpstreamTokenSet,
		DefaultBranch:    v.DefaultBranch,
		SizeBytes:        v.SizeBytes,
		QuotaBytes:       v.QuotaBytes,
		LastSyncAt:       v.LastSyncAt,
		LastSyncOk:       v.LastSyncOk,
		LastSyncError:    v.LastSyncError,
		Empty:            v.Empty,
		Enabled:          v.Enabled,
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
	view, err := svc.Enable(ctx, userID, req.Project)
	if err != nil {
		return nil, err
	}
	return &api.EnableRepoResponse{RepoItem: toRepoItem(*view)}, nil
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

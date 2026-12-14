package crontab

import (
	"context"
	"time"

	"github.com/agentre-hub/agentre-server/internal/service/git_repo_svc"
)

// syncGitUpstreamsBudget 单轮定时同步的同步预算：严格短于 cron 锁 TTL（9 分钟），
// 确保本轮增量同步不会跑超锁租期；首次克隆由服务派发到独立后台协程（15 分钟超时）。
const syncGitUpstreamsBudget = 8 * time.Minute

// SyncGitUpstreams 每 10 分钟定时拉取所有已配置上游的托管仓库基线分支。
func SyncGitUpstreams(ctx context.Context) error {
	svc := git_repo_svc.Default()
	if svc == nil {
		return nil
	}
	runCtx, cancel := context.WithTimeout(ctx, syncGitUpstreamsBudget)
	defer cancel()
	return svc.SyncAllUpstreams(runCtx)
}

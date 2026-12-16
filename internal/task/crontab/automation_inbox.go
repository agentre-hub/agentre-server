package crontab

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
)

// ExpireAutomationInbox 周期性地清理过期的收件箱事件，并为仍然存活的自动化各写一条
// 「已过期」运行记录（规格 2026-12-10-automation「触发收件箱」）。
//
// 哪些事件算过期（待取的，以及租约已经结束的已租事件）、记录与删除怎么在同一个事务里落、
// 已删除的自动化怎么只删不写，都在 automation_svc 里；这里只负责按周期触发。
func ExpireAutomationInbox(ctx context.Context) error {
	result, err := automation_svc.Inbox().Expire(ctx)
	if err != nil {
		logger.Ctx(ctx).Error("expire automation inbox", zap.Error(err))
		return err
	}
	if result.Removed > 0 {
		logger.Ctx(ctx).Info("expired automation inbox events",
			zap.Int("removed", result.Removed), zap.Int("runs", result.Runs))
	}
	return nil
}

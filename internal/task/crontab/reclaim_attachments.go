package crontab

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/service/attachment_svc"
)

// ReclaimReviewAttachments 每日扫描存活的 review_activity / review_comment（含草稿）刷新附件
// 引用时间，并清理 30 天未被引用的附件元数据与文件卷上的对应文件。
func ReclaimReviewAttachments(ctx context.Context) error {
	svc := attachment_svc.Default()
	if svc == nil {
		return nil
	}
	if _, err := svc.ReclaimUnreferenced(ctx); err != nil {
		logger.Ctx(ctx).Error("reclaim review attachments", zap.Error(err))
		return err
	}
	return nil
}

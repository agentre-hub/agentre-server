package crontab

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/service/market_svc"
)

// PullOfficialMarketCatalog 周期性拉取官方市场目录并更新 Redis 缓存。
// 服务未装配时直接跳过；失败时记录日志并返回错误，由服务层保留旧目录。
func PullOfficialMarketCatalog(ctx context.Context) error {
	svc := market_svc.Default()
	if svc == nil {
		return nil
	}
	if err := svc.Pull(ctx); err != nil {
		logger.Ctx(ctx).Error("pull official market catalog", zap.Error(err))
		return err
	}
	return nil
}

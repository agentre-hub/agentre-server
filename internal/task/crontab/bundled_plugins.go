package crontab

import (
	"context"
	"fmt"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/repository/plugin_preinstall_repo"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
)

const bundledPreinstallBatchSize = 200

// PreinstallBundledPlugins 补齐所有启用中账号缺的附带插件预装：覆盖账号首次登录前
// 就存在的老账号、上次失败没写记录的账号，以及后来版本新增的附带插件。按账号主键
// 分批向后翻页直到没有缺失；单个账号失败只记下来，不挡住其余账号。
func PreinstallBundledPlugins(ctx context.Context) error {
	svc := plugin_ui_svc.Default()
	if svc == nil {
		return nil
	}
	keys := svc.BundledKeys()
	if len(keys) == 0 {
		return nil
	}
	repo := plugin_preinstall_repo.Preinstall()
	if repo == nil {
		return nil
	}

	var (
		afterID int64
		failed  int
	)
	for {
		ids, err := repo.ListActiveUserIDsMissing(ctx, keys, afterID, bundledPreinstallBatchSize)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			break
		}
		for _, userID := range ids {
			if err := svc.EnsureBundled(ctx, userID); err != nil {
				logger.Ctx(ctx).Warn("crontab: preinstall bundled plugins failed",
					zap.Int64("userId", userID), zap.Error(err))
				failed++
			}
		}
		afterID = ids[len(ids)-1]
	}
	if failed > 0 {
		return fmt.Errorf("preinstall bundled plugins: %d accounts failed", failed)
	}
	return nil
}

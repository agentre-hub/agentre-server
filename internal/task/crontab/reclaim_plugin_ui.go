package crontab

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
)

// ReclaimPluginUIFiles 每小时扫描已安装的插件定义刷新界面文件引用时间，并清理 24 小时
// 未被引用的界面文件元数据与磁盘文件。
func ReclaimPluginUIFiles(ctx context.Context) error {
	svc := plugin_ui_svc.Default()
	if svc == nil {
		return nil
	}
	if _, err := svc.ReclaimUnreferenced(ctx); err != nil {
		logger.Ctx(ctx).Error("reclaim plugin UI files", zap.Error(err))
		return err
	}
	return nil
}

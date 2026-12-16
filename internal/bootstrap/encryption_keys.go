package bootstrap

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"

	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
	"github.com/agentre-hub/agentre-server/internal/service/engine_svc"
)

// encryptionKeyTarget 是启动期需要接受主密钥检查与轮换的一类密文。
// 各业务域自己持有仓储与加解密规则，互不 import；组合根负责按两阶段统一调度并给出
// 唯一一份「旧密钥是否可以移除」的结论。
type encryptionKeyTarget struct {
	check  func(ctx context.Context) (usesOld bool, err error)
	reseal func(ctx context.Context) (usesOld bool, err error)
}

// EnsureEncryptionKeys 在迁移与主密钥安装之后、对外服务之前检查并轮换全部受主密钥
// 保护的密文（供应商 API key 与自动化 Webhook）：
//
//  1. 先对全部域做只读扫描，任何一处密文所用密钥未配置即启动失败、不写任何一行。
//  2. 配了旧密钥时，把仍使用旧密钥的域各自换到当前密钥并再次扫描确认。
//  3. 只有当供应商与自动化 Webhook 全部不再使用任何旧密钥时，才输出可以移除旧密钥的提示。
func EnsureEncryptionKeys(ctx context.Context) error {
	return ensureEncryptionKeys(ctx, providerkey.Default().HasOldKeys(),
		encryptionKeyTarget{
			check:  engine_svc.CheckProviderKeys,
			reseal: engine_svc.ResealProviderKeys,
		},
		encryptionKeyTarget{
			check:  automation_svc.CheckWebhookKeys,
			reseal: automation_svc.ResealWebhookKeys,
		},
	)
}

func ensureEncryptionKeys(ctx context.Context, hasOldKeys bool, targets ...encryptionKeyTarget) error {
	usesOld := make([]bool, len(targets))
	for i, target := range targets {
		used, err := target.check(ctx)
		if err != nil {
			return err
		}
		usesOld[i] = used
	}
	if !hasOldKeys {
		return nil
	}
	stillUsesOld := false
	for i, target := range targets {
		if !usesOld[i] {
			continue
		}
		used, err := target.reseal(ctx)
		if err != nil {
			return err
		}
		stillUsesOld = stillUsesOld || used
	}
	if !stillUsesOld {
		logger.Ctx(ctx).Info("bootstrap.EnsureEncryptionKeys: old encryption keys are no longer used and can be removed")
	}
	return nil
}

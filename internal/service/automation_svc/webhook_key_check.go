package automation_svc

import (
	"context"
	"fmt"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo"
)

// webhookKeyScanBatch 是启动期 Webhook 密文检查一页读多少行。
const webhookKeyScanBatch = 100

// CheckWebhookKeys 是启动期检查的第一阶段：跨账号按主键逐页扫描全部 automation_webhooks
// 行（包含已删除 / 孤立自动化的行），什么都不写。
//
//   - 任意一行 token_sealed 或 secret_sealed 所用的密钥没有配置（或完全没配密钥）：返回错误，
//     阻断启动；错误只带配置项名与密钥编号，不含任何明文、密文或摘要。
//   - 损坏的值（空 token_sealed、非密文、残缺信封、正文被篡改、跨行或跨用途密文）：原样保留，
//     只以 userId 与 automationSyncId 打一条警告，不挡启动。
//   - 交回是否至少有一行仍在使用旧密钥。
func CheckWebhookKeys(ctx context.Context) (usesOld bool, err error) {
	cipher := currentWebhookCipher()
	err = scanWebhookKeys(ctx, cipher, func(row *automation_entity.Webhook, found providerkey.Inspection) error {
		usesOld = usesOld || found.UsesOldKey
		if found.Damaged {
			logger.Ctx(ctx).Warn("automation_svc.CheckWebhookKeys: stored automation webhook is damaged, left unchanged",
				zap.Int64("userId", row.UserID), zap.String("automationSyncId", row.AutomationSyncID))
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return usesOld, nil
}

// ResealWebhookKeys 是启动期轮换的第二与第三阶段：把仍在使用旧密钥且可解开的
// token_sealed / secret_sealed 按原行 Ref/AAD 重封到当前密钥（各列独立 CAS，绝不覆盖
// 并发 Rotate / SetSecret 或别的副本刚写下的新值，也不动 token_digest 与 updatetime），
// 随后再全表确认一遍并交回是否还有行在使用旧密钥。
func ResealWebhookKeys(ctx context.Context) (usesOld bool, err error) {
	cipher := currentWebhookCipher()
	resealed := 0
	if err := scanWebhookKeys(ctx, cipher, func(row *automation_entity.Webhook, found providerkey.Inspection) error {
		if !found.UsesOldKey {
			return nil
		}
		changed, err := resealWebhookRow(ctx, cipher, row)
		if changed {
			resealed++
		}
		return err
	}); err != nil {
		return false, err
	}
	logger.Ctx(ctx).Info("automation_svc.ResealWebhookKeys: automation webhooks re-encrypted with the current key",
		zap.Int("webhooks", resealed))

	err = scanWebhookKeys(ctx, cipher, func(row *automation_entity.Webhook, found providerkey.Inspection) error {
		if found.UsesOldKey {
			usesOld = true
			logger.Ctx(ctx).Warn("automation_svc.ResealWebhookKeys: old encryption keys are still in use and must be kept",
				zap.Int64("userId", row.UserID), zap.String("automationSyncId", row.AutomationSyncID))
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return usesOld, nil
}

// resealWebhookRow 把一行里用旧密钥且打得开的 token / secret 各自用 CAS 换到当前密钥。
// token_digest 不变、空 secret 保持空、损坏或已是当前密钥的列原样不动。
func resealWebhookRow(ctx context.Context, cipher *providerkey.Cipher, row *automation_entity.Webhook) (bool, error) {
	ref := webhookRef(row.UserID, row.AutomationSyncID)
	newToken, tokenChanged, err := cipher.Reseal(ref, row.TokenSealed)
	if err != nil {
		return false, fmt.Errorf("automation_svc.ResealWebhookKeys: re-encrypt webhook token: %w", err)
	}
	newSecret, secretChanged, err := cipher.Reseal(ref, row.SecretSealed)
	if err != nil {
		return false, fmt.Errorf("automation_svc.ResealWebhookKeys: re-encrypt webhook secret: %w", err)
	}
	changed := false
	if tokenChanged {
		did, err := automation_repo.Webhook().ResealToken(ctx, row.ID, row.TokenSealed, newToken)
		if err != nil {
			return false, fmt.Errorf("automation_svc.ResealWebhookKeys: save re-encrypted webhook token: %w", err)
		}
		changed = changed || did
	}
	if secretChanged {
		did, err := automation_repo.Webhook().ResealSecret(ctx, row.ID, row.SecretSealed, newSecret)
		if err != nil {
			return false, fmt.Errorf("automation_svc.ResealWebhookKeys: save re-encrypted webhook secret: %w", err)
		}
		changed = changed || did
	}
	return changed, nil
}

// scanWebhookKeys 跨账号按主键逐页读完 automation_webhooks，逐行检查后交给 visit。
func scanWebhookKeys(
	ctx context.Context, cipher *providerkey.Cipher,
	visit func(row *automation_entity.Webhook, found providerkey.Inspection) error,
) error {
	var afterID int64
	for {
		rows, err := automation_repo.Webhook().ListAllAfter(ctx, afterID, webhookKeyScanBatch)
		if err != nil {
			return fmt.Errorf("automation_svc.CheckWebhookKeys: read stored automation webhooks: %w", err)
		}
		for _, row := range rows {
			found := inspectWebhookRow(cipher, row)
			if found.MissingKeyID != "" {
				return missingWebhookKeyError(cipher, found.MissingKeyID)
			}
			if err := visit(row, found); err != nil {
				return err
			}
			afterID = row.ID
		}
		if len(rows) < webhookKeyScanBatch {
			return nil
		}
	}
}

// inspectWebhookRow 合并一行上 token_sealed 与 secret_sealed 两列的检查结果：
// token_sealed 为空视为损坏（Webhook 行必有 token）；secret_sealed 为空表示未设签名，合法。
func inspectWebhookRow(cipher *providerkey.Cipher, row *automation_entity.Webhook) providerkey.Inspection {
	ref := webhookRef(row.UserID, row.AutomationSyncID)
	var tok providerkey.Inspection
	if row.TokenSealed == "" {
		tok.Damaged = true
	} else {
		tok = cipher.Inspect(ref, row.TokenSealed)
	}
	sec := cipher.Inspect(ref, row.SecretSealed)
	missing := tok.MissingKeyID
	if missing == "" {
		missing = sec.MissingKeyID
	}
	return providerkey.Inspection{
		MissingKeyID: missing,
		UsesOldKey:   tok.UsesOldKey || sec.UsesOldKey,
		Damaged:      tok.Damaged || sec.Damaged,
	}
}

func missingWebhookKeyError(cipher *providerkey.Cipher, keyID string) error {
	const hint = "automation webhook encryption is misconfigured " +
		"(server.encryption_key, server.encryption_old_keys)"
	if cipher == nil {
		return fmt.Errorf("%s: the database holds encrypted automation webhooks (key id %s): %w",
			hint, keyID, providerkey.ErrNotConfigured)
	}
	return fmt.Errorf("%s: the database holds automation webhooks encrypted with key id %s, which is not configured",
		hint, keyID)
}

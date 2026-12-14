package engine_svc

import (
	"context"
	"fmt"
	"strings"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/keycheck_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/dberr"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/repository/keycheck_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// providerKeyScanBatch 是启动检查一页读多少行。每行带着整份载荷，页不宜大。
const providerKeyScanBatch = 100

// InstallMasterKey 是迁移之后、任何会读写密文的组件之前的那一步（规格 2026-12-03
// 「加密密钥」）：按「配置 → data/secret.key → 都没有且库里没有校验值时生成」确定
// 主密钥，用库里的校验值确认它还是这套库当初用的那一把，然后才装上供应商 key 的
// Cipher。返回错误即启动失败：
//
//   - 校验值与当前密钥和任何旧密钥都不符：拒绝启动，一个字节都不改。
//   - 库里有校验值而配置和文件都找不到密钥：拒绝启动，绝不生成新密钥。
//
// 库里有校验值但属于某把旧密钥 = 正常轮换：把校验值换成当前密钥算出的值，其余不动。
// 两个副本同时首次启动时后写的那个撞唯一键，回读先写下的那一行再照上面比对。
// 错误与日志里都没有密钥或校验值本身。
func InstallMasterKey(ctx context.Context, configured, oldKeys, dataDir string) error {
	repo := keycheck_repo.KeyCheck()
	row, err := repo.Get(ctx, keycheck_entity.PurposeMaster)
	if err != nil {
		return fmt.Errorf("engine_svc.InstallMasterKey: read the encryption key check value: %w", err)
	}
	keys, source, err := providerkey.Resolve(configured, strings.Split(oldKeys, ","), dataDir, row != nil)
	if err != nil {
		return fmt.Errorf("engine_svc.InstallMasterKey: resolve the encryption key: %w", err)
	}
	if row == nil {
		err := repo.Insert(ctx, &keycheck_entity.KeyCheck{
			Purpose:    keycheck_entity.PurposeMaster,
			CheckValue: keys.CheckValue(),
		})
		switch {
		case err == nil:
		case dberr.IsDuplicateKey(err, keyCheckPurposeIndex):
			// 另一个副本同时首次启动、先写下了校验值：回读它，照已有校验值的路径比对。
			// 同一把密钥照常启动，不同的密钥照常拒绝。
			if row, err = repo.Get(ctx, keycheck_entity.PurposeMaster); err != nil {
				return fmt.Errorf("engine_svc.InstallMasterKey: read the encryption key check value: %w", err)
			}
			if row == nil {
				return fmt.Errorf("engine_svc.InstallMasterKey: the encryption key check value vanished after a concurrent insert")
			}
		default:
			return fmt.Errorf("engine_svc.InstallMasterKey: store the encryption key check value: %w", err)
		}
	}
	if row != nil {
		if err := verifyCheckValue(ctx, repo, keys, row); err != nil {
			return err
		}
	}
	providerkey.SetDefault(keys.Cipher(providerkey.PurposeProviderAPIKey))
	providerkey.SetDefaultKeys(keys)
	providerkey.SetDefaultGitUpstream(keys.Cipher(providerkey.PurposeGitUpstreamToken))
	providerkey.SetDefaultSource(source)
	return nil
}

// keyCheckPurposeIndex 是 server_key_checks 上「一个用途一行」的唯一键。
const keyCheckPurposeIndex = "uk_server_key_checks_purpose"

// verifyCheckValue 比对库里已有的校验值：属于当前密钥什么都不做；属于某把旧密钥是正常
// 轮换，换成当前密钥算出的值；都不符就拒绝启动、一个字节都不改。
func verifyCheckValue(
	ctx context.Context, repo keycheck_repo.KeyCheckRepo, keys *providerkey.Keys, row *keycheck_entity.KeyCheck,
) error {
	current, old := keys.MatchCheck(row.CheckValue)
	switch {
	case current:
		return nil
	case old:
		if err := repo.Update(ctx, row.ID, keys.CheckValue()); err != nil {
			return fmt.Errorf("engine_svc.InstallMasterKey: update the encryption key check value: %w", err)
		}
		logger.Ctx(ctx).Info("engine_svc.InstallMasterKey: encryption key rotated; the check value now matches the current key")
		return nil
	default:
		return fmt.Errorf("engine_svc.InstallMasterKey: %s", "the encryption key does not match the one this database was created with; "+
			"restore it or put the old one in server.encryption_old_keys")
	}
}

// EnsureProviderKeys 是启动时对供应商 key 密文的检查与重新加密（规格 2026-11-30
// 「加密密钥」）。它在迁移之后、对外服务之前跑一次，返回错误即启动失败：
//
//  1. 先把全部 llm_provider 行（墓碑也带着密文）查一遍，什么都不写。有一段密文的密钥
//     没有配置（包括根本没配密钥）就失败。
//  2. 有内容还在用旧密钥时，逐行换成当前密钥（resealProvider）。
//  3. 换完再查一遍：没有任何一行用着旧密钥，才提示可以移除；否则逐行指出来。
//
// 不是密文的值与打不开的密文是数据损坏，不挡启动：原样保留，日志只有账号与供应商标识。
//
// 每一步都可以重复：多个副本同时启动、或上一次停在半路，后来的这次看到已经换过的行就
// 什么都不做，只处理剩下的。
func EnsureProviderKeys(ctx context.Context) error {
	keys := providerkey.Default()
	usesOld := false
	if err := scanProviderKeys(ctx, keys, func(row *sync_entity.SyncObject, found providerkey.Inspection) error {
		usesOld = usesOld || found.UsesOldKey
		if found.Damaged {
			logger.Ctx(ctx).Warn("engine_svc.EnsureProviderKeys: stored provider api key is damaged, left unchanged",
				zap.Int64("userId", row.UserID), zap.String("syncId", row.SyncID))
		}
		return nil
	}); err != nil {
		return err
	}
	if !keys.HasOldKeys() {
		return nil
	}
	if usesOld {
		var err error
		if usesOld, err = resealProviderKeys(ctx, keys); err != nil {
			return err
		}
	}
	if !usesOld {
		logger.Ctx(ctx).Info("engine_svc.EnsureProviderKeys: old provider key encryption keys are no longer used and can be removed")
	}
	return nil
}

// resealProviderKeys 把用着旧密钥的内容换成当前密钥，再重新查一遍，交回还有没有内容用着
// 旧密钥。重新查而不是数换了多少行：打不开的旧密文换不了，处理期间别的写入也可能又留下
// 旧密钥的内容。
func resealProviderKeys(ctx context.Context, keys *providerkey.Cipher) (usesOld bool, err error) {
	resealed := 0
	if err := scanProviderKeys(ctx, keys, func(row *sync_entity.SyncObject, found providerkey.Inspection) error {
		if !found.UsesOldKey {
			return nil
		}
		changed, err := resealProvider(ctx, keys, row.UserID, row.SyncID)
		if changed {
			resealed++
		}
		return err
	}); err != nil {
		return false, err
	}
	logger.Ctx(ctx).Info("engine_svc.EnsureProviderKeys: provider api keys re-encrypted with the current key",
		zap.Int("providers", resealed))

	err = scanProviderKeys(ctx, keys, func(row *sync_entity.SyncObject, found providerkey.Inspection) error {
		if found.UsesOldKey {
			usesOld = true
			logger.Ctx(ctx).Warn("engine_svc.EnsureProviderKeys: old provider key encryption keys are still in use and must be kept",
				zap.Int64("userId", row.UserID), zap.String("syncId", row.SyncID))
		}
		return nil
	})
	return usesOld, err
}

// scanProviderKeys 按主键一页一页读完全部 llm_provider 行（墓碑也算），逐行交给 visit。
// 读到一段密文的密钥没有配置就停下报错：错误里有配置项与密钥编号，没有密钥或密文。
func scanProviderKeys(
	ctx context.Context, keys *providerkey.Cipher,
	visit func(row *sync_entity.SyncObject, found providerkey.Inspection) error,
) error {
	var afterID int64
	for {
		rows, err := sync_repo.SyncObject().ListAllByKindAfter(ctx, sync_entity.KindLLMProvider, afterID, providerKeyScanBatch)
		if err != nil {
			return fmt.Errorf("engine_svc.EnsureProviderKeys: read stored providers: %w", err)
		}
		for _, row := range rows {
			found := providerkey.InspectPayload(keys, providerRef(row.UserID, row.SyncID), row.Payload)
			if found.MissingKeyID != "" {
				return missingProviderKeyError(keys, found.MissingKeyID)
			}
			if err := visit(row, found); err != nil {
				return err
			}
			afterID = row.ID
		}
		if len(rows) < providerKeyScanBatch {
			return nil
		}
	}
}

func missingProviderKeyError(keys *providerkey.Cipher, keyID string) error {
	const hint = "provider key encryption is misconfigured " +
		"(server.encryption_key, server.encryption_old_keys)"
	if keys == nil {
		return fmt.Errorf("%s: the database holds encrypted provider api keys (key id %s): %w",
			hint, keyID, providerkey.ErrNotConfigured)
	}
	return fmt.Errorf("%s: the database holds provider api keys encrypted with key id %s, which is not configured",
		hint, keyID)
}

// resealProvider 把一行里用旧密钥加密的内容换成当前密钥，交回有没有换。
//
// 事务与加锁次序和别的服务端直写相同（先账号序列、后这一行，见
// orgwrite.WithTx），内容以锁住之后读到的为准：扫描之后被改过、删掉，或已被
// 别的副本换过的行，按它现在的样子处理，绝不拿扫描时的内容覆盖。只写 payload 一列——不取
// 版本号、不动更新时间、不广播，设备看不到任何变化。
func resealProvider(ctx context.Context, keys *providerkey.Cipher, userID int64, syncID string) (bool, error) {
	changed := false
	err := orgwrite.WithTx(ctx, userID, func(ctx context.Context) error {
		row, err := sync_repo.SyncObject().FindForUpdate(ctx, userID, syncID)
		if err != nil || row == nil || row.Kind != sync_entity.KindLLMProvider {
			return err
		}
		payload, resealed, err := providerkey.ResealPayload(keys, providerRef(userID, syncID), row.Payload)
		if err != nil || !resealed {
			return err
		}
		changed = true
		return sync_repo.SyncObject().ReplacePayload(ctx, row.ID, payload)
	})
	if err != nil {
		return false, fmt.Errorf("engine_svc.EnsureProviderKeys: re-encrypt stored provider: %w", err)
	}
	return changed, nil
}

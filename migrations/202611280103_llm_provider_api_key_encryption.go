package migrations

import (
	"errors"
	"fmt"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/go-gormigrate/gormigrate/v2"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
)

// migration202611280103 按规格 2026-11-25「组织成员与执行位置解耦」迁移规则 9 把 server 上
// 已有的明文供应商 key 原地加密：每一行 llm_provider（墓碑也算——server 侧落的墓碑留着
// 最后一版正文）载荷里还是明文的 api_key 换成 providerkey 的密文，已是密文的与没填 key 的
// 原样不动，于是重跑与跑一遍结果相同。
//
// 加密密钥来自 server 配置（server.provider_key_encryption_key），由 bootstrap.RegisterDefaults
// 装进 providerkey.Default()——cmd/server/main.go 里那个组件排在迁移组件之前。keys 在迁移
// 真正执行时才取，而不是在构造清单时。库里有明文 key 却没配密钥时迁移失败，启动随之失败：
// 不留着明文接着跑。
//
// 不取新版本号：每台设备看到的仍是同一份正文（桌面端拉到解开的明文，别的设备拉到去掉
// key 的载荷），换的只是落库形态，没有需要重新下发的东西。所有行在一个事务里改：中途失败
// 整体回滚。
func migration202611280103(keys func() *providerkey.Cipher) *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202611280103",
		Migrate: func(tx *gorm.DB) error {
			return tx.Transaction(func(tx *gorm.DB) error {
				return sealProviderAPIKeys(tx, keys())
			})
		},
	}
}

// sealRow 是加密要读的那几列。不依赖实体（实体会随后续任务变）。
type sealRow struct {
	ID      int64  `gorm:"column:id"`
	UserID  int64  `gorm:"column:user_id"`
	SyncID  string `gorm:"column:sync_id"`
	Payload string `gorm:"column:payload"`
}

func sealProviderAPIKeys(tx *gorm.DB, keys *providerkey.Cipher) error {
	var rows []sealRow
	if err := tx.Raw(`SELECT id, user_id, sync_id, payload FROM sync_objects WHERE kind = ? ORDER BY id`,
		syncwire.KindLLMProvider).Scan(&rows).Error; err != nil {
		return err
	}
	sealed := 0
	for _, row := range rows {
		out, changed, err := providerkey.SealPlaintextPayload(keys, providerkey.Ref{UserID: row.UserID, SyncID: row.SyncID}, row.Payload)
		if err != nil {
			if errors.Is(err, providerkey.ErrNotConfigured) {
				return fmt.Errorf("migrations: sync object %d holds a plaintext provider api key; "+
					"set server.provider_key_encryption_key (env AGENTRE_SERVER_PROVIDER_KEY_ENCRYPTION_KEY, "+
					"generate with `openssl rand -base64 32`): %w", row.ID, err)
			}
			return fmt.Errorf("migrations: seal provider api key of sync object %d: %w", row.ID, err)
		}
		if !changed {
			continue
		}
		if err := tx.Exec(`UPDATE sync_objects SET payload = ? WHERE id = ?`, out, row.ID).Error; err != nil {
			return err
		}
		sealed++
	}
	logger.Default().Info("migrations.sealProviderAPIKeys: provider api keys encrypted",
		zap.Int("providerCount", len(rows)), zap.Int("sealedCount", sealed))
	return nil
}

package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202611280101 把两种设备级 kind 加进 sync_objects 的存活自然键（规格
// 2026-11-25「组织成员与执行位置解耦」的同步契约）：
//
//   - device_pref：一台设备的标签与账号设备顺序位次，自然键是设备指纹
//     （agentred_fingerprint；scope_sync_id 恒空）；
//   - device_cli_path：某种运行时在某台设备上的 CLI 路径覆盖，自然键是
//     （运行时类型 = scope_sync_id, 设备指纹）。
//
// 名单之外的 kind 这两列恒为空串，所以名单必须保持最小（见初始迁移里 live_natural_key 的
// 注释）；它与 sync_svc.hasNaturalKey 逐字一致。改的只是 STORED 生成列的表达式，MySQL
// 8.4 / 9.x 都允许 MODIFY 一个 STORED 生成列（整表重建一次）。表里此刻还没有这两种 kind
// 的行（老版本 server 把它们按未知 kind 单条拒掉），重建不会撞唯一键。
//
// 单独成一条迁移、排在 202611280102 之前：那条转换要新建 device_cli_path 行，唯一键得先
// 认得它们。
func migration202611280101() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202611280101",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(deviceNaturalKeyDDL).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE sync_objects MODIFY COLUMN live_natural_key varchar(32) COLLATE utf8mb4_0900_bin
  GENERATED ALWAYS AS (IF(deleted_at = 0 AND
  kind IN ('project_location', 'agent_backend_cli'), kind, NULL)) STORED`).Error
		},
	}
}

const deviceNaturalKeyDDL = `ALTER TABLE sync_objects MODIFY COLUMN live_natural_key varchar(32) COLLATE utf8mb4_0900_bin
  GENERATED ALWAYS AS (IF(deleted_at = 0 AND
  kind IN ('project_location', 'agent_backend_cli', 'device_pref', 'device_cli_path'), kind, NULL)) STORED`

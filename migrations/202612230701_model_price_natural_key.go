package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612230701 让自定义单价（kind=model_price）进 sync_objects 的账号内自然键：
// 同一账号、同一（供应商, 模型名或系列）只留一行存活，键在 scope_sync_id
// （syncwire.ModelPriceKey），指纹恒空。
//
// 改生成列的表达式要重建表（ALGORITHM=COPY）；既有各 kind 的取值不变，唯一键
// uk_sync_objects_natural 原样保留。名单与 sync_svc.hasNaturalKey 完全相同，由 sync_svc 的
// natural_key_schema_test.go 核对。
func migration202612230701() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612230701",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`
		ALTER TABLE sync_objects
		  MODIFY COLUMN live_natural_key varchar(32) COLLATE utf8mb4_0900_bin
		    GENERATED ALWAYS AS (IF(deleted_at = 0 AND
		    kind IN ('project_location', 'device_pref', 'device_cli_path', 'model_price'), kind, NULL)) STORED`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`
		ALTER TABLE sync_objects
		  MODIFY COLUMN live_natural_key varchar(32) COLLATE utf8mb4_0900_bin
		    GENERATED ALWAYS AS (IF(deleted_at = 0 AND
		    kind IN ('project_location', 'device_pref', 'device_cli_path'), kind, NULL)) STORED`).Error
		},
	}
}

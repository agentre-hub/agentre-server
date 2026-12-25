package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612260101 让会话与任务的关联（kind=session_issue_link）进 sync_objects 的账号内
// 自然键：同一账号、同一（会话, 任务）只留一行存活，键在 scope_sync_id
// （syncwire.SessionIssueLinkKey），指纹恒空。
//
// 改 STORED 生成列的表达式只能重建表，期间可读不可写；既有各 kind 的取值不变，唯一键
// uk_sync_objects_natural 原样保留。名单与 sync_svc.hasNaturalKey 完全相同，由 sync_svc 的
// natural_key_schema_test.go 核对。
func migration202612260101() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612260101",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`
		ALTER TABLE sync_objects
		  MODIFY COLUMN live_natural_key varchar(32) COLLATE utf8mb4_0900_bin
		    GENERATED ALWAYS AS (IF(deleted_at = 0 AND
		    kind IN ('project_location', 'device_pref', 'device_cli_path', 'model_price', 'session_issue_link'), kind, NULL)) STORED,
		  ALGORITHM=COPY, LOCK=SHARED`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`
		ALTER TABLE sync_objects
		  MODIFY COLUMN live_natural_key varchar(32) COLLATE utf8mb4_0900_bin
		    GENERATED ALWAYS AS (IF(deleted_at = 0 AND
		    kind IN ('project_location', 'device_pref', 'device_cli_path', 'model_price'), kind, NULL)) STORED,
		  ALGORITHM=COPY, LOCK=SHARED`).Error
		},
	}
}

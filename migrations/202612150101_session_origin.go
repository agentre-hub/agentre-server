package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// sessionOriginMigration 为 agent_sessions 追加外部发起来源三列（种类、名称、人名）。
//
// DDL 须兼容 MySQL 8.4：三列均为末尾追加的非空默认值列，一条 ALTER TABLE 使用
// ALGORITHM=INSTANT 完成，避免表拷贝锁表；origin_kind 属于枚举标识，沿用
// utf8mb4_0900_bin 逐字节判等。
func sessionOriginMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612150101",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`
				ALTER TABLE agent_sessions
				  ADD COLUMN origin_kind varchar(16) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
				  ADD COLUMN origin_name varchar(255) NOT NULL DEFAULT '',
				  ADD COLUMN origin_person varchar(255) NOT NULL DEFAULT '',
				  ALGORITHM=INSTANT`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`
				ALTER TABLE agent_sessions
				  DROP COLUMN origin_person,
				  DROP COLUMN origin_name,
				  DROP COLUMN origin_kind,
				  ALGORITHM=INSTANT`).Error
		},
	}
}

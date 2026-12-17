package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// appSharesMigration 新建应用分享表与网页内容快照表。
//
// DDL 须兼容 MySQL 8.4：不用 9.x 专有语法，字符集与排序规则与四份基线一致；
// 所有不透明标识（kind / ref / device_fingerprint / prefix / status）统一用
// utf8mb4_0900_bin 逐字节判等，device_fingerprint 与 devices.fingerprint 保持同宽同序。
func appSharesMigration() *gormigrate.Migration {
	statements := []string{
		`
		CREATE TABLE app_shares (
		  id                 bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id            bigint NOT NULL,
		  kind               varchar(16) COLLATE utf8mb4_0900_bin NOT NULL,
		  ref                varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  device_fingerprint varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  mapping_id         bigint NOT NULL DEFAULT 0,
		  prefix             varchar(32) COLLATE utf8mb4_0900_bin NOT NULL,
		  status             varchar(16) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT 'on',
		  password_hash      varchar(255) NOT NULL DEFAULT '',
		  password_version   bigint NOT NULL DEFAULT 0,
		  expires_at         bigint NOT NULL DEFAULT 0,
		  open_count         bigint NOT NULL DEFAULT 0,
		  visitor_aware      tinyint(1) NOT NULL DEFAULT 0,
		  uses_agents        tinyint(1) NOT NULL DEFAULT 0,
		  agent_ack          tinyint(1) NOT NULL DEFAULT 0,
		  title              varchar(255) NOT NULL DEFAULT '',
		  content_sha256     varchar(64) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  createtime         bigint NOT NULL DEFAULT 0,
		  updatetime         bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_app_shares_prefix (prefix),
		  UNIQUE KEY uk_app_shares_target (user_id, kind, ref, device_fingerprint),
		  KEY idx_app_shares_user_device (user_id, device_fingerprint)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		`
		CREATE TABLE app_share_contents (
		  id         bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  share_id   bigint NOT NULL,
		  user_id    bigint NOT NULL,
		  html       mediumtext NOT NULL,
		  updatetime bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_app_share_contents_share (share_id),
		  KEY idx_app_share_contents_user (user_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
	}
	return &gormigrate.Migration{
		ID: "202612140101",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range statements {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			for _, table := range []string{"app_share_contents", "app_shares"} {
				if err := tx.Exec("DROP TABLE IF EXISTS " + table).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}

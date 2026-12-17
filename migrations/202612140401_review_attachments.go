package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612140401ReviewAttachments 新增 review_attachments 表，记录账号下按内容寻址的
// 审阅附件元数据（正文存在文件卷上，不进数据库）。
func migration202612140401ReviewAttachments() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612140401",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`
		CREATE TABLE review_attachments (
		  id                 bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  account_id         bigint NOT NULL,
		  sha256             varchar(64) COLLATE utf8mb4_0900_bin NOT NULL,
		  size               bigint NOT NULL DEFAULT 0,
		  last_referenced_at bigint NOT NULL DEFAULT 0,
		  createtime         bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_review_attachments_account_sha (account_id, sha256),
		  KEY idx_review_attachments_account (account_id),
		  KEY idx_review_attachments_ref (last_referenced_at, createtime)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec("DROP TABLE IF EXISTS review_attachments").Error
		},
	}
}

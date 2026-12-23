package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612230101PluginUIFiles 新增 plugin_ui_files 表，记录账号下按内容寻址的
// 插件界面文件元数据（正文存在共享文件卷上，不进数据库）。
func migration202612230101PluginUIFiles() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612230101",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`
		CREATE TABLE plugin_ui_files (
		  id                 bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id            bigint NOT NULL,
		  sha256             varchar(64) COLLATE utf8mb4_0900_bin NOT NULL,
		  size               bigint NOT NULL DEFAULT 0,
		  last_referenced_at bigint NOT NULL DEFAULT 0,
		  createtime         bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_plugin_ui_files_user_sha (user_id, sha256),
		  KEY idx_plugin_ui_files_user (user_id),
		  KEY idx_plugin_ui_files_ref (last_referenced_at, createtime)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec("DROP TABLE IF EXISTS plugin_ui_files").Error
		},
	}
}

package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612230102PluginPreinstalls 新增 plugin_preinstalls 表：每个账号每个附带
// 插件标识一条预装记录，有记录就不再创建；记录不随插件行或同步删除记录消失。
func migration202612230102PluginPreinstalls() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612230102",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`
		CREATE TABLE plugin_preinstalls (
		  id         bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id    bigint NOT NULL,
		  plugin_key varchar(64) COLLATE utf8mb4_0900_bin NOT NULL,
		  createtime bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_plugin_preinstalls_user_key (user_id, plugin_key)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec("DROP TABLE IF EXISTS plugin_preinstalls").Error
		},
	}
}

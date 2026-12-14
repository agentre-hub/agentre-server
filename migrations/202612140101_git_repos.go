package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612140101GitRepos 新增 git_repos 表，存放项目在 server 上的托管裸仓库元数据。
// project_sync_id 与 sync_objects.sync_id 共用 utf8mb4_0900_bin 逐字节排序规则。
func migration202612140101GitRepos() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612140101",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`
		CREATE TABLE git_repos (
		  id              bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id         bigint NOT NULL,
		  project_sync_id varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  default_branch  varchar(255) NOT NULL DEFAULT '',
		  size_bytes      bigint NOT NULL DEFAULT 0,
		  status          tinyint NOT NULL DEFAULT 1,
		  createtime      bigint NOT NULL DEFAULT 0,
		  updatetime      bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_git_repos_user_project (user_id, project_sync_id),
		  KEY idx_git_repos_user (user_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec("DROP TABLE IF EXISTS git_repos").Error
		},
	}
}

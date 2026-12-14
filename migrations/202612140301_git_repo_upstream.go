package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612140301GitRepoUpstream 为 git_repos 增加上游地址、加密令牌与同步状态列。
// 每列单独一条 ADD COLUMN 并显式声明 ALGORITHM=INSTANT, LOCK=NONE，兼容 MySQL 8.4/9.7
// 且避免表级锁拷贝。
func migration202612140301GitRepoUpstream() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612140301",
		Migrate: func(tx *gorm.DB) error {
			stmts := []string{
				"ALTER TABLE git_repos ADD COLUMN upstream_url varchar(1024) NOT NULL DEFAULT '' AFTER default_branch, ALGORITHM=INSTANT, LOCK=NONE",
				"ALTER TABLE git_repos ADD COLUMN upstream_token_enc varchar(2048) NOT NULL DEFAULT '' AFTER upstream_url, ALGORITHM=INSTANT, LOCK=NONE",
				"ALTER TABLE git_repos ADD COLUMN last_sync_at bigint NOT NULL DEFAULT 0 AFTER size_bytes, ALGORITHM=INSTANT, LOCK=NONE",
				"ALTER TABLE git_repos ADD COLUMN last_sync_ok tinyint(1) NOT NULL DEFAULT 0 AFTER last_sync_at, ALGORITHM=INSTANT, LOCK=NONE",
				"ALTER TABLE git_repos ADD COLUMN last_sync_error_code varchar(64) NOT NULL DEFAULT '' AFTER last_sync_ok, ALGORITHM=INSTANT, LOCK=NONE",
				"ALTER TABLE git_repos ADD COLUMN last_sync_error_detail varchar(1024) NOT NULL DEFAULT '' AFTER last_sync_error_code, ALGORITHM=INSTANT, LOCK=NONE",
				"ALTER TABLE git_repos ADD COLUMN upstream_state varchar(32) NOT NULL DEFAULT '' AFTER last_sync_error_detail, ALGORITHM=INSTANT, LOCK=NONE",
				"ALTER TABLE git_repos ADD COLUMN pending_push_branch varchar(255) NOT NULL DEFAULT '' AFTER upstream_state, ALGORITHM=INSTANT, LOCK=NONE",
			}
			for _, stmt := range stmts {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE git_repos
				DROP COLUMN pending_push_branch,
				DROP COLUMN upstream_state,
				DROP COLUMN last_sync_error_detail,
				DROP COLUMN last_sync_error_code,
				DROP COLUMN last_sync_ok,
				DROP COLUMN last_sync_at,
				DROP COLUMN upstream_token_enc,
				DROP COLUMN upstream_url`).Error
		},
	}
}

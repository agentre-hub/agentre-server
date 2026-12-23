package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// sessionBackgroundAgentsMigration 为 agent_sessions 追加 background_agents：主对话之外还在
// 干活的 AI 数。列表的「运行中」筛选与未读计数要在 SQL 里判它，所以得是一列。
//
// DDL 须兼容 MySQL 8.4：末尾追加的非空默认值列，ALGORITHM=INSTANT 不拷表。
func sessionBackgroundAgentsMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612230401",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`
				ALTER TABLE agent_sessions
				  ADD COLUMN background_agents int NOT NULL DEFAULT 0,
				  ALGORITHM=INSTANT`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`
				ALTER TABLE agent_sessions
				  DROP COLUMN background_agents,
				  ALGORITHM=INSTANT`).Error
		},
	}
}

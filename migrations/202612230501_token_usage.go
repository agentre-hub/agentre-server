package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612230501 新建 token 用量两张表。与 agent_activity_daily 同一条边界：只有
// 日期、维度与数字。通用约定见 202612010101_account_baseline.go。
//
// agent_token_daily 一行是「某账号、某天、某台机器、某个维度组合」的五格用量；会话数另
// 存一表，因为两者的「哪一天」不同。day 是 char(10) 的理由与 agent_activity_daily 相同；
// dims_hash 是 STORED 生成列（维度直接拼进唯一键超过 InnoDB 索引上限），subagent 也是
// 维度之一。
//
// agent_token_cursors 记每台机器取到了账本的哪一笔，连同取数时的下界与时区：后两者变了
// 游标就作废。
//
// IF NOT EXISTS：MySQL 的 DDL 不是事务性的，建完第一张表后中断，重启重跑时跳过它。
func migration202612230501() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612230501",
		Migrate: func(tx *gorm.DB) error {
			statements := []string{
				`
		CREATE TABLE IF NOT EXISTS agent_token_daily (
		  id                    bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id               bigint NOT NULL,
		  day                   char(10) COLLATE utf8mb4_0900_bin NOT NULL,
		  peer_fingerprint      varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  agent_sync_id         varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  backend_type          varchar(64) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  provider_key          varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  model_key             varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  project_sync_id       varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  subagent              tinyint(1) NOT NULL DEFAULT 0,
		  input_tokens          bigint NOT NULL DEFAULT 0,
		  output_tokens         bigint NOT NULL DEFAULT 0,
		  cache_read_tokens     bigint NOT NULL DEFAULT 0,
		  cache_write_5m_tokens bigint NOT NULL DEFAULT 0,
		  cache_write_1h_tokens bigint NOT NULL DEFAULT 0,
		  createtime            bigint NOT NULL DEFAULT 0,
		  updatetime            bigint NOT NULL DEFAULT 0,
		  dims_hash             binary(32) AS (UNHEX(SHA2(CONCAT_WS(0x1F,
		                          peer_fingerprint, agent_sync_id, backend_type,
		                          provider_key, model_key, project_sync_id, subagent), 256))) STORED NOT NULL,
		  UNIQUE KEY uk_agent_token_daily_identity (user_id, day, dims_hash),
		  KEY idx_agent_token_daily_machine (user_id, peer_fingerprint, day)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
				`
		CREATE TABLE IF NOT EXISTS agent_token_cursors (
		  id               bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id          bigint NOT NULL,
		  peer_fingerprint varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  record_cursor    bigint NOT NULL DEFAULT 0,
		  since_day        char(10) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  time_zone        varchar(64) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  createtime       bigint NOT NULL DEFAULT 0,
		  updatetime       bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_agent_token_cursors_identity (user_id, peer_fingerprint)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
			}
			for _, statement := range statements {
				if err := tx.Exec(statement).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			for _, table := range []string{"agent_token_cursors", "agent_token_daily"} {
				if err := tx.Exec("DROP TABLE IF EXISTS " + table).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}

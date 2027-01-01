package migrations

// usageBaseline 建用量与计价的表：token 用量日滚存、每台机器的取数游标、模型资料的调整。
// 用量两张表与 agent_activity_daily 同一条边界：只有日期、维度与数字。
var usageBaseline = baseline{
	id: "202612230501",
	tables: []string{
		"agent_token_daily",
		"agent_token_cursors",
		"model_catalog_adjustments",
	},
	sql: []string{
		// ── agent_token_daily（某账号、某天、某台机器、某个维度组合的五格用量）──
		//
		// 会话数另存 agent_activity_daily，因为两者的「哪一天」不同。day 与 dims_hash 的写法同
		// 那张表，subagent 也是维度之一。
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
		// ── agent_token_cursors（每台机器取到了账本的哪一笔）──
		//
		// 连同取数时的下界与时区一起记：后两者变了游标就作废。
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
		// ── model_catalog_adjustments（管理员对模型官方价与上下文长度的调整）──
		//
		// 一个完整模型名或一个系列一行。随程序自带的初始资料不落库，没调整过的一项跟随正在运行的
		// 版本；历史在 admin_audit_logs 的 detail 里。
		//
		// name 是整理后的写法（usagekit.Normalize 已处理大小写），用 bin 判等：再折叠一次重音会把
		// 两个模型当成同一个。它是唯一键，两位管理员同时第一次调整同一个模型时由它裁决。
		//
		// prices 与 context_length 各自可空，NULL = 没调整过、跟随内置。prices 存整张价格表的
		// JSON，一次保存整张换掉。version 是保存的条件。
		`
		CREATE TABLE IF NOT EXISTS model_catalog_adjustments (
		  id                 bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  name               varchar(128) COLLATE utf8mb4_0900_bin NOT NULL,
		  vendor             varchar(64) NOT NULL DEFAULT '',
		  prices             json NULL,
		  context_length     int NULL,
		  context_source_url varchar(2048) NOT NULL DEFAULT '',
		  context_checked_on varchar(10) NOT NULL DEFAULT '',
		  version            bigint NOT NULL DEFAULT 1,
		  updated_by         bigint NOT NULL DEFAULT 0,
		  createtime         bigint NOT NULL DEFAULT 0,
		  updatetime         bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_model_catalog_adjustments_name (name)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
	},
}

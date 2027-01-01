package migrations

// appShareBaseline 建应用分享与网页内容快照。
//
// 不透明标识（kind / ref / device_fingerprint / prefix / status）逐字节判等，device_fingerprint
// 与 devices.fingerprint 同宽同序。
var appShareBaseline = baseline{
	id: "202612140101",
	tables: []string{
		"app_shares",
		"app_share_contents",
	},
	sql: []string{
		`
		CREATE TABLE IF NOT EXISTS app_shares (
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
		CREATE TABLE IF NOT EXISTS app_share_contents (
		  id         bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  share_id   bigint NOT NULL,
		  user_id    bigint NOT NULL,
		  html       mediumtext NOT NULL,
		  updatetime bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_app_share_contents_share (share_id),
		  KEY idx_app_share_contents_user (user_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
	},
}

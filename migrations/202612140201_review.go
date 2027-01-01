package migrations

// reviewBaseline 建审阅用到的表：项目在 server 上的托管裸仓库，以及审阅附件。
var reviewBaseline = baseline{
	id: "202612140201",
	tables: []string{
		"git_repos",
		"review_attachments",
	},
	sql: []string{
		// ── git_repos（托管裸仓库的元数据、上游地址与最近一次同步）──
		//
		// project_sync_id 与 sync_objects.sync_id 同一档排序规则。upstream_token_enc 是加密后的令牌。
		`
		CREATE TABLE IF NOT EXISTS git_repos (
		  id                     bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id                bigint NOT NULL,
		  project_sync_id        varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  default_branch         varchar(255) NOT NULL DEFAULT '',
		  upstream_url           varchar(1024) NOT NULL DEFAULT '',
		  upstream_token_enc     varchar(2048) NOT NULL DEFAULT '',
		  size_bytes             bigint NOT NULL DEFAULT 0,
		  last_sync_at           bigint NOT NULL DEFAULT 0,
		  last_sync_ok           tinyint(1) NOT NULL DEFAULT 0,
		  last_sync_error_code   varchar(64) NOT NULL DEFAULT '',
		  last_sync_error_detail varchar(1024) NOT NULL DEFAULT '',
		  upstream_state         varchar(32) NOT NULL DEFAULT '',
		  pending_push_branch    varchar(255) NOT NULL DEFAULT '',
		  status                 tinyint NOT NULL DEFAULT 1,
		  createtime             bigint NOT NULL DEFAULT 0,
		  updatetime             bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_git_repos_user_project (user_id, project_sync_id),
		  KEY idx_git_repos_user (user_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── review_attachments（账号下按内容寻址的附件；正文在文件卷上，不进数据库）──
		`
		CREATE TABLE IF NOT EXISTS review_attachments (
		  id                 bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  account_id         bigint NOT NULL,
		  sha256             varchar(64) COLLATE utf8mb4_0900_bin NOT NULL,
		  size               bigint NOT NULL DEFAULT 0,
		  last_referenced_at bigint NOT NULL DEFAULT 0,
		  createtime         bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_review_attachments_account_sha (account_id, sha256),
		  KEY idx_review_attachments_account (account_id),
		  KEY idx_review_attachments_ref (last_referenced_at, createtime)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
	},
}

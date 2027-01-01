package migrations

// pluginBaseline 建插件的表：界面文件与预装记录。
var pluginBaseline = baseline{
	id: "202612240101",
	tables: []string{
		"plugin_ui_files",
		"plugin_preinstalls",
	},
	sql: []string{
		// ── plugin_ui_files（账号下按内容寻址的插件界面文件；正文在共享文件卷上，不进数据库）──
		`
		CREATE TABLE IF NOT EXISTS plugin_ui_files (
		  id                 bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id            bigint NOT NULL,
		  sha256             varchar(64) COLLATE utf8mb4_0900_bin NOT NULL,
		  size               bigint NOT NULL DEFAULT 0,
		  last_referenced_at bigint NOT NULL DEFAULT 0,
		  createtime         bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_plugin_ui_files_user_sha (user_id, sha256),
		  KEY idx_plugin_ui_files_ref (last_referenced_at, createtime)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── plugin_preinstalls（每个账号每个附带插件一条预装记录）──
		//
		// 有记录就不再创建；记录不随插件行或同步删除记录消失。
		`
		CREATE TABLE IF NOT EXISTS plugin_preinstalls (
		  id         bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id    bigint NOT NULL,
		  plugin_key varchar(64) COLLATE utf8mb4_0900_bin NOT NULL,
		  createtime bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_plugin_preinstalls_user_key (user_id, plugin_key)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
	},
}

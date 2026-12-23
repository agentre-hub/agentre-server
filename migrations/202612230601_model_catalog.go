package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612230601 新建 model_catalog_adjustments：管理员在后台对模型资料（官方价与
// 上下文长度）的调整，一个完整模型名或一个系列一行。随程序自带的初始资料不落库，没调整过
// 的一项跟随正在运行的版本；历史在 admin_audit_logs 的 detail 里。
//
// name 是整理后的写法，用 bin 判等：整理规则（usagekit.Normalize）已经处理过大小写，排序规则
// 再折叠一次重音会把两个模型当成同一个。它是唯一键，两位管理员同时第一次调整同一个内置
// 模型时由它裁决。
//
// prices 与 context_length 可空，NULL = 没调整过、跟随内置；两者各自判断。prices 存整张价格
// 表的 JSON，一次保存整张换掉，不必为「一条价格一行」再管一套并发。version 是保存的条件。
func migration202612230601() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612230601",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`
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
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec("DROP TABLE IF EXISTS model_catalog_adjustments").Error
		},
	}
}

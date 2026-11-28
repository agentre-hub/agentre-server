package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202611280104 建 device_facts：每台设备最后一份情况上报（规格 2026-11-25
// 「设备情况上报」）。设备情况是事实而不是意图，所以不进 sync_objects——没有版本号、
// 不参与冲突合并，一台设备一行，每次上报整行替换。
//
//   - device_id 是 devices 的全局自增主键，天然只属于一个账号，唯一键只挂它：上报按它
//     ON DUPLICATE KEY UPDATE，撤销设备时按它删。
//   - user_id 冗余记下所属账号，读「账号下全部设备」时走 idx_device_facts_user。
//   - report 用 json：与 sync_objects.payload 同一个类型，入库时 MySQL 校验它是合法 JSON；
//     上限由 device_facts_entity.MaxReportBytes 在写入前判，远低于 json 列与
//     max_allowed_packet 的上限。json 列不能带字面量默认值，写入方每次都给整份。
//   - reported_at 是 server 收到这份上报的时刻（Unix 毫秒），不是设备的探测时刻。
//
// DDL 在 MySQL 8.4 与 9.x 上同样成立。
func migration202611280104() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202611280104",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`
		CREATE TABLE device_facts (
		  id          bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id     bigint NOT NULL,
		  device_id   bigint NOT NULL,
		  report      json NOT NULL,
		  reported_at bigint NOT NULL DEFAULT 0,
		  createtime  bigint NOT NULL DEFAULT 0,
		  updatetime  bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_device_facts_device (device_id),
		  KEY idx_device_facts_user (user_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec("DROP TABLE IF EXISTS device_facts").Error
		},
	}
}

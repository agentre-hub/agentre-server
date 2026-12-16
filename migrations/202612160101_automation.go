package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612160101 新建自动化三张表：运行记录（automation_runs）、触发收件箱
// （automation_inbox_events）与 Webhook 地址（automation_webhooks）。通用约定见
// 202612010101_account_baseline.go。
//
// 四份首发基线刻意不带 IF NOT EXISTS，是为了让 pre-baseline 旧库在第一条建表语句就失败；
// 本迁移追加在基线之后，只在已跑过基线的库上运行。MySQL 的 DDL 不是事务性的，三张表逐条
// 建出，若在建完第一或第二张表后进程中断，gormigrate 尚未记录 202612160101，重启后会重跑
// 本迁移——加上 IF NOT EXISTS 让中断后的重跑安全跳过已建好的表、继续建完其余表。
func migration202612160101() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612160101",
		Migrate: func(tx *gorm.DB) error {
			statements := []string{
				// ── automation_runs（自动化的运行记录）──
				//
				// 自动化的定义住在 sync_objects（kind=automation，整行 last-write-wins），运行记录
				// 却是**追加型日志**：由执行设备产生并上报，只增不改、按 (user_id, run_uid) 幂等，
				// 因此另一张表而不是载荷里的一个数组——载荷整行覆盖，一次上报就会把别的设备写进去
				// 的记录抹掉。
				//
				// automation_sync_id 用 utf8mb4_0900_bin，与 sync_objects.sync_id 同一档：它是那一边
				// 的引用键，两边排序规则不一致会在按账号取「这条自动化的记录」时出现 illegal mix of
				// collations。device_fingerprint / session_device_fingerprint 与 devices.fingerprint
				// 同档，同理。会话标识是规范 uuid，char(36) 与 agent_session_saves 一致。
				//
				// run_status / trigger_source 是跨端词表里的枚举字面量，逐字节判等（不区分大小写
				// 会把两个词表外的值当成同一个）；列叫 trigger_source 而不是 trigger，因为 TRIGGER
				// 是 MySQL 的保留字。status 这个列名在本仓另有含义（软删标记），运行状态因此叫
				// run_status。
				//
				// prompt / reason 用 mediumtext：契约允许各自 256 KiB（syncwire.AutomationReportTextLimit），
				// 而 text 的上限是 65535 字节，用 text 会让一条长提示词直接写不进去（ER_DATA_TOO_LONG）。
				// session_title 与中之一的理由相同：标题由自动化名拼出来，名本身没有长度上限。
				//
				// 两个键各自服务一类读：uk_automation_runs_identity 让同一 run_uid 的重复上报收敛成
				// 一行（MySQL 只在表上只有一个唯一键时 ON DUPLICATE KEY 才仲裁得准，所以这张表刻意
				// 只有它一个）；idx_automation_runs_automation 服务「一条自动化的最近 N 条」
				// （ORDER BY fired_at DESC, id DESC LIMIT n）与「每条自动化最近一条」
				// （按 automation_sync_id 分区的窗口函数），同一个最左前缀。
				`
		CREATE TABLE IF NOT EXISTS automation_runs (
		  id                         bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id                    bigint NOT NULL,
		  run_uid                    varchar(64) COLLATE utf8mb4_0900_bin NOT NULL,
		  automation_sync_id         varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  device_fingerprint         varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  revision                   bigint NOT NULL DEFAULT 0,
		  run_status                 varchar(32) COLLATE utf8mb4_0900_bin NOT NULL,
		  trigger_source             varchar(32) COLLATE utf8mb4_0900_bin NOT NULL,
		  fired_at                   bigint NOT NULL DEFAULT 0,
		  started_at                 bigint NOT NULL DEFAULT 0,
		  finished_at                bigint NOT NULL DEFAULT 0,
		  duration_ms                bigint NOT NULL DEFAULT 0,
		  item_count                 int NOT NULL DEFAULT 0,
		  items                      json NOT NULL DEFAULT ('[]'),
		  prompt                     mediumtext NOT NULL,
		  reason                     mediumtext NOT NULL,
		  conversation_id            char(36) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  session_title              mediumtext NOT NULL,
		  session_device_fingerprint varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  session_device_name        varchar(255) NOT NULL DEFAULT '',
		  createtime                 bigint NOT NULL DEFAULT 0,
		  updatetime                 bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_automation_runs_identity (user_id, run_uid),
		  KEY idx_automation_runs_automation (user_id, automation_sync_id, fired_at, id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
				// ── automation_inbox_events（自动化的触发收件箱）──
				//
				// 远程立即运行与 Webhook 在 server 上写成一条事件，由该自动化的执行设备拉取。
				// 事件是**追加型队列**，不是同步对象：身份是服务端生成的 (user_id, event_id)，
				// 认领后拿到 10 分钟租约，确认即删除；没有版本号、没有墓碑，也不参与合并。
				//
				// automation_sync_id 与 sync_objects.sync_id / automation_runs 同档（
				// utf8mb4_0900_bin）：事件归哪台执行设备取，判据是那条自动化**当前**存活载荷里的
				// execution_device_fingerprint，改了执行设备之后未认领的事件自然转到新设备名下，
				// 因此这里刻意不存执行设备指纹（存了就会跟着旧值走）。
				//
				// claimed_by 是租到这条事件的设备指纹（取自凭据），claimed_until 是租约到期时刻；
				// 到期而未确认的事件重新可取——执行设备崩溃时不丢事件。state 只区分「待取」与
				// 「已租」，已确认的事件直接删行，于是没有第三种终态需要清理。
				//
				// headers / body 是裁剪后的请求头与请求体原样：body 合法 JSON 就保留结构，非 JSON
				// 存成 JSON 字符串，空正文存 null（契约 AutomationTriggerEvent.Body 的定义）。
				// server 从不解析它们，只在认领时原样交出。
				//
				// 两个索引各自服务一条群体扫描：
				//   - idx_automation_inbox_events_claim 服务「这个账号里属于这几条自动化、未过期、
				//     可取的最近 N 条」（user_id + automation_sync_id IN，按 expires_at 与
				//     received_at 收敛）；
				//   - idx_automation_inbox_events_expiry 服务过期清理（按 expires_at 扫全站）；
				//     state 紧随其后，让「已租但租约未到」的那部分不必逐行回表才判得出来。
				`
		CREATE TABLE IF NOT EXISTS automation_inbox_events (
		  id                 bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id            bigint NOT NULL,
		  event_id           varchar(64) COLLATE utf8mb4_0900_bin NOT NULL,
		  automation_sync_id varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  source             varchar(32) COLLATE utf8mb4_0900_bin NOT NULL,
		  headers            json NOT NULL DEFAULT ('{}'),
		  body               json NOT NULL,
		  received_at        bigint NOT NULL DEFAULT 0,
		  expires_at         bigint NOT NULL DEFAULT 0,
		  state              varchar(16) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT 'pending',
		  claimed_by         varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  claimed_until      bigint NOT NULL DEFAULT 0,
		  createtime         bigint NOT NULL DEFAULT 0,
		  updatetime         bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_automation_inbox_events_identity (user_id, event_id),
		  KEY idx_automation_inbox_events_claim
		    (user_id, automation_sync_id, expires_at, received_at, id),
		  KEY idx_automation_inbox_events_expiry (expires_at, state)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
				// ── automation_webhooks（自动化的 Webhook 地址）──
				//
				// 一条自动化一行：地址即凭证，token 是 32 个随机字节的 base64url。地址一直可见
				// （规格决策 9），所以表里存两样东西：token 的 SHA-256 摘要与它的密文。摘要服务
				// 「按地址找行」——入口手里只有 token，它同时是唯一键，账号不在请求里；密文服务
				// 「把地址一直显示出来」——重新拼地址要解密文，改密文或搬行都打不开。
				//
				// 签名密钥同样只存密文（可空串 = 没设签名）；管理界面只读得出「设了没设」这一位。
				//
				// automation_sync_id 与 sync_objects.sync_id / automation_runs 同档
				// （utf8mb4_0900_bin），两边比较不会出现 illegal mix of collations；token_digest
				// 也逐字节判等（十六进制小写，定长 64）。
				//
				// 两个唯一键：uk_automation_webhooks_identity 让「一条自动化一条地址」在并发首次
				// 开启时也只落一行；uk_automation_webhooks_digest 让入口按摘要直接定位一行。它们
				// 顶上没有 ON DUPLICATE KEY 的写法，所以多一个唯一键不会让仲裁含糊。
				`
		CREATE TABLE IF NOT EXISTS automation_webhooks (
		  id                 bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id            bigint NOT NULL,
		  automation_sync_id varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  token_digest       varchar(64) COLLATE utf8mb4_0900_bin NOT NULL,
		  token_sealed       varchar(512) COLLATE utf8mb4_0900_bin NOT NULL,
		  secret_sealed      varchar(1024) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  createtime         bigint NOT NULL DEFAULT 0,
		  updatetime         bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_automation_webhooks_identity (user_id, automation_sync_id),
		  UNIQUE KEY uk_automation_webhooks_digest (token_digest)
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
			for _, table := range []string{
				"automation_webhooks",
				"automation_inbox_events",
				"automation_runs",
			} {
				if err := tx.Exec("DROP TABLE IF EXISTS " + table).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}

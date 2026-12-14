package migrations

// syncBaseline 是首发基线之一：同步领域（同步组、账号版本序列、设备同步时间、头像）。
// 通用约定见 202612010101_account_baseline.go。

var syncBaseline = baseline{
	id: "202612010103",
	tables: []string{
		"sync_objects",
		"sync_account_seqs",
		"sync_device_states",
		"sync_avatars",
		"automation_runs",
		"automation_inbox_events",
		"automation_webhooks",
	},
	sql: []string{
		// ── sync_objects（工作区多端同步的同步组）──
		//
		// 同步组（sync_objects）与上报组（device_local_paths）语义不同，所以不是一张表：
		// 同步组双向同步、有版本号与墓碑；上报组按设备分命名空间、整份快照替换，没有删除
		// 时间也没有冲突元数据。
		//
		// sync_id / scope_sync_id / agentred_fingerprint / kind 都是客户端自带的不透明
		// 标识，一律 utf8mb4_0900_bin 逐字节判等，同步的一切都建立在这个标识精确可比上。
		// agentred_fingerprint 要能和 devices.fingerprint 比较，两列排序规则必须一致。
		//
		// uk_sync_objects_natural 是 agentred 路径的账号内自然键，只约束存活的行：墓碑不占
		// 自然键，否则删掉再建就建不回来。live_natural_key（存活且属于带自然键的那几种 kind
		// 时取 kind 本身、否则为 NULL）把墓碑摘出去，等价于 PG 那条带
		// `WHERE kind IN (…) AND deleted_at = 0` 的
		// (user_id, scope_sync_id, agentred_fingerprint, kind) 部分唯一索引。
		//
		// 末尾放的是 **kind 本身而不是常数 1**，这样一条键就够了：
		// ('project_location', scope, fp) 与 ('device_cli_path', scope, fp) 在键上是不同的
		// 两点，不必各占一根生成列 + 一条索引（那种写法每多一种带自然键的 kind 就多一列
		// 一键，而两条键的前三列完全相同）。
		//
		// **名单必须保持最小。** 只有三种 kind 的自然键列由写入侧强制非空：device_pref 要
		// agentred_fingerprint；project_location 与 device_cli_path 还要
		// scope_sync_id（sync_svc 的 rejectReason 与 hasNaturalKeyColumns、workspace_svc 的
		// checkLocationNaturalKey）。其余 kind 这两列恒为空串，放进名单会让该 kind 下所有
		// 存活行退化成同一个键 (user_id, ”, ”, kind) 而互相顶掉——用户建第二个 Agent 就撞
		// 唯一索引。名单与 sync_svc.hasNaturalKey 完全相同，由 sync_svc 的
		// natural_key_schema_test.go 核对。
		//
		// 键里放的是三个真列而不是把它们拼成一个字符串：拼接需要一个分隔符，而在
		// utf8mb4_0900_ai_ci 下 CHAR(0) 这类控制字符的排序权重为空、会被直接忽略，
		// ('proj','Xdev') 与 ('projX','dev') 会拼成同一个键、误判成重复。放真列既没有这个
		// 问题，又能让 objectRepo.FindLocationByNaturalKey 走
		// (user_id, scope_sync_id, agentred_fingerprint) 这个最左前缀。
		//
		// idx_sync_objects_fingerprint 让指纹能直接 join 到 devices.fingerprint：web 控制台
		// 不需要额外的映射表就能说出「这条配置属于哪台机器」。PG 那边它带一个「指纹非空」的
		// 条件，MySQL 这里收全部行——多收的是空指纹那一批，不值得为此再加一个生成列。
		//
		// avatar_hash 是 payload 里那个头像哈希的生成列。R16a 的回收语句要回答「还有谁引用
		// 着这份头像」，原本写成 JSON_UNQUOTE(JSON_EXTRACT(payload,'$.avatar_hash')) =
		// content_hash——函数谓词落不到任何索引上，于是每一个候选头像行都要把该账号的全部
		// sync_objects 读上来逐行解 JSON。提成列之后它才有地方落，idx_sync_objects_avatar
		// 的前三列 (user_id, kind, deleted_at) 顺带也服务 objectRepo.ListByKinds。
		`
		CREATE TABLE sync_objects (
		  id                   bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id              bigint NOT NULL,
		  kind                 varchar(32) COLLATE utf8mb4_0900_bin NOT NULL,
		  sync_id              varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  scope_sync_id        varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  agentred_fingerprint varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  payload              json NOT NULL DEFAULT ('{}'),
		  version              bigint NOT NULL,
		  -- 客户端提交的最后修改时间。这张表是同步元数据的专表，前缀冗余
		  -- （2026-08-27-schema-overhaul.md 决策 13）；实体那一侧的字段刻意不叫
		  -- UpdatedAt，见 sync_entity.SyncObject 上的注释。
		  updated_at           bigint NOT NULL DEFAULT 0,
		  -- 最后一次修改来自哪台机器。存**指纹**而不是 devices.id：数值是这个
		  -- server 的本地主键，桌面端离线创建的行没有它，而工作区里其余跨机引用
		  -- 一律用指纹（决策 14）。空串 = 服务端直写（决策 21）。
		  origin_fingerprint   varchar(128) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  deleted_at           bigint NOT NULL DEFAULT 0,
		  createtime           bigint NOT NULL DEFAULT 0,
		  updatetime           bigint NOT NULL DEFAULT 0,
		  -- 存活自然键，只用来把墓碑和「不带自然键的那些 kind」从下面那条唯一键里
		  -- 摘出去（见上面的注释）。放的是 kind 本身而不是常数 1，各 kind 因此
		  -- 在同一条键上互不相撞。
		  live_natural_key     varchar(32) COLLATE utf8mb4_0900_bin
		    GENERATED ALWAYS AS (IF(deleted_at = 0 AND
		    kind IN ('project_location', 'device_pref', 'device_cli_path'), kind, NULL)) STORED,
		  -- 头像哈希从 payload 里提出来单独成列，是为了让它有地方落索引：
		  -- 回收语句的引用检查原本写成 JSON_EXTRACT(...) = content_hash，
		  -- 那是个函数谓词，优化器定位不了任何索引（见上面的注释）。
		  -- 排序规则必须跟 sync_avatars.content_hash 一致，两列要直接比较；
		  -- 不显式写的话它会继承 JSON 那一族的默认排序规则，而那一档是
		  -- PAD SPACE，会忽略尾随空格。
		  avatar_hash          varchar(64) COLLATE utf8mb4_0900_bin
		    GENERATED ALWAYS AS
		    (JSON_UNQUOTE(JSON_EXTRACT(payload, '$.avatar_hash'))) STORED,
		  UNIQUE KEY uk_sync_objects_identity (user_id, sync_id),
		  UNIQUE KEY uk_sync_objects_natural
		    (user_id, scope_sync_id, agentred_fingerprint, live_natural_key),
		  KEY idx_sync_objects_cursor (user_id, version),
		  KEY idx_sync_objects_fingerprint (user_id, agentred_fingerprint),
		  KEY idx_sync_objects_tombstone (deleted_at),
		  -- 四列全是等值谓词，顺序对头像回收无所谓；把 deleted_at 放在
		  -- avatar_hash 前面是为了让前三列同时当 ListByKinds
		  -- （user_id + kind IN ? + deleted_at=0）的完整前缀用。
		  KEY idx_sync_objects_avatar (user_id, kind, deleted_at, avatar_hash)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── sync_account_seqs（账号级版本序列）──
		//
		// 一个账号一行，由建号在同一个事务里紧随 users 行预建（user_svc 的 EnsureSeq，
		// 决策 20）：缺行的两个新账号并发首次取号，会在 NextVersion 的回落分支上各持一把
		// 间隙锁、随后的 INSERT 互等而 ERROR 1213。这张表刻意没有实体，取号全部走原生 SQL
		// （见 sync_entity 的注释与 internal/model/entity/schema_test.go 的白名单）。
		`
		CREATE TABLE sync_account_seqs (
		  id          bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id     bigint NOT NULL,
		  version_seq bigint NOT NULL DEFAULT 0,
		  updatetime  bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_sync_account_seqs_identity (user_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── sync_device_states（每台设备最近一次成功同步的时间）──
		`
		CREATE TABLE sync_device_states (
		  id           bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id      bigint NOT NULL,
		  device_id    bigint NOT NULL,
		  last_sync_at bigint NOT NULL DEFAULT 0,
		  updatetime   bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_sync_device_states_identity (user_id, device_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── sync_avatars（按内容哈希存放的头像）──
		//
		// content 用 mediumtext 而不是 text：MySQL 的 text 上限是 65535 字节，而
		// sync_svc.MaxAvatarBytes 允许 4 MiB，用 text 会让超过 64 KB 的头像直接写不进去
		// （ER_DATA_TOO_LONG）。mediumtext 是 16 MiB，覆盖得住那个上限。
		//
		// **没有 byte_size 列**：配额校验在写入前对 in.Content 当场算
		// （sync_svc.MaxAvatarBytes），回收按引用计数走（idx_sync_objects_avatar），两条路
		// 都不看它；正文就在同一行上，长度随时算得出来。
		`
		CREATE TABLE sync_avatars (
		  id           bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id      bigint NOT NULL,
		  content_hash varchar(64) COLLATE utf8mb4_0900_bin NOT NULL,
		  content_type varchar(255) NOT NULL DEFAULT '',
		  content      mediumtext NOT NULL,
		  createtime   bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_sync_avatars_identity (user_id, content_hash),
		  KEY idx_sync_avatars_createtime (createtime)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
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
		CREATE TABLE automation_runs (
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
		CREATE TABLE automation_inbox_events (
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
		CREATE TABLE automation_webhooks (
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
	},
}

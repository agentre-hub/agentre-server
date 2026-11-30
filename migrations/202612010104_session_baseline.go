package migrations

// sessionBaseline 是首发基线之一：会话领域（保存的对话名单、会话摘要、持久帧、待重放的
// 删除）。通用约定见 202612010101_account_baseline.go。
//
// agent_sessions 的两列 CLI 模型选择与 agent_session_delete_todos 的三列身份键曾各由补丁
// 迁移加列、换键，这里直接写进建表语句。

var sessionBaseline = baseline{
	id: "202612010104",
	tables: []string{
		"agent_session_saves",
		"agent_sessions",
		"agent_session_durable_frames",
		"agent_session_delete_todos",
	},
	sql: []string{
		// ── agent_session_saves（账号级「保存的对话」名单，R12 后端 / R14）──
		//
		// 这是 agentre-server 唯一的会话相关新增名单表，也是硬不变量（server 不持有任何
		// 会话内容）的唯一例外，且它存的是「指向」——目标设备指纹 + 会话身份 + 关注时间，
		// 不含标题、消息或转录。表名与列名退出实现比喻，并到 agent_session_* 这个域上
		// （2026-08-27-schema-overhaul.md 决策 19/12）：「保存」是这份名单的动作，不是域名。
		//
		// 身份是 (user_id, conversation_id)
		// （2026-08-31-conversation-centric-addressing.md「会话身份」）：conversation_id 是
		// 一条对话在桌面端、agentred 与 server 三套库以及线格式上的**同一个**身份（决策 1），
		// 由发起端铸 UUIDv7。保存/删除因此幂等：重复保存命中唯一索引时那条 INSERT 什么都不改
		// （gorm 的 DoNothing 在 MySQL 下发出 ON DUPLICATE KEY UPDATE 的自赋值形式），
		// 不新增行、不重置首次保存时间；删除就是一条 DELETE，删不到也是成功。
		//
		// conversation_id 用 char(36) 而不是 varchar(36)：规范形式的 uuid 恒为 36 字符，
		// 定长省掉每行一个长度前缀。peer_fingerprint 留着，但已经**退出身份**，只是来源
		// 标注与授权用的普通列；device_fingerprint 是目标设备的不透明标识，要能和
		// devices.fingerprint 比较。
		`
		CREATE TABLE agent_session_saves (
		  id                 bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id            bigint NOT NULL,
		  conversation_id    char(36) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  device_fingerprint varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  peer_fingerprint   varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  followed_at        bigint NOT NULL DEFAULT 0,
		  createtime         bigint NOT NULL DEFAULT 0,
		  updatetime         bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_agent_session_saves_identity (user_id, conversation_id),
		  KEY idx_agent_session_saves_machine (user_id, device_fingerprint)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── agent_sessions / agent_session_durable_frames / agent_session_delete_todos ──
		//
		// 三张账号级的会话表（2026-08-18-server-session-mirror.md「存什么」/ 决策 17）：
		// 一条对话一行摘要、它的原始持久帧，以及待跨端重放的删除。表名取自行的内容而不是
		// 填充它们的机制（决策 19）：mirror / followed 是同一个域的两种实现比喻，
		// 「保存过」与「来自某个 peer」是一份名单和一列的属性，不是域名。镜像作为动词留在
		// mirror_svc 上。
		//
		// 身份一律 (user_id, conversation_id)，agent_session_durable_frames 再加 seq。
		// conversation_id 用 char(36)：规范 uuid 恒为 36 字符，定长省掉每行一个长度前缀——
		// 而 agent_session_durable_frames 是这里唯一一张无界增长的表（帧只在对话被删时才
		// 回收），这一列进了唯一键、会被复制进每一条二级索引。peer_fingerprint 要能和
		// devices.fingerprint 比较，取同样的 utf8mb4_0900_bin。
		//
		// agent_session_delete_todos 的机器列叫 **device_fingerprint** 而不是
		// peer_fingerprint：它存的是**承载**这条对话的机器（重放删除时要拨的那台），
		// 不是发起端。两者取值范围重叠——在本机开的对话上它们是同一个值——所以列名弄错
		// 不会在任何地方报错，只会把 todo 发给一台从没跑过这条对话的机器。另外四个别名
		// （agentred_ / daemon_ / machine_ / sync_origin_）的角色命名是对的，保留；
		// 见 agentre/docs/architecture.md「Device fingerprints」。
		//
		// agent_session_durable_frames 原本把身份键当**主键**、而不是另加一根自增列，
		// 理由是这个表是唯一一张无界增长的表，聚簇因此是存储决定而不是记账：一根自增 id
		// 会把一条对话的帧打散在整个聚簇索引上，而详情页读的是一条对话的**尾部**
		// （seq DESC LIMIT n，ListFramesBefore）。后来库级约定统一成「每一张表的行身份都是
		// 一个与业务取值无关的数字」（见 internal/model/entity 的
		// TestEveryEntityHasAutoIncrementIDPrimaryKey），这张表也带了 id 主键，那笔开销因此
		// 是真的付了：尾部读取现在是二级唯一索引扫一段、再逐行回表取 payload。记在这里，
		// 免得下次有人重新推导一遍这个代价。
		//
		// payload 是 json（早期是 longblob，存的是 protobuf 字节）：text 的 64KB 上限会把
		// 大帧截断（与 sync_objects.payload 同一个理由），而 json 没有 64KB 上限。
		//
		// title 是 text 而不是 varchar：它是 peer 报上来的任意展示串，两侧都没有长度约束
		// ——桌面端的重命名路径封到 200 runes，但导入会话的标题是它第一条消息的第一行。
		// varchar 的上限不会截断，而是让整条 upsert 以 ER_DATA_TOO_LONG 失败，于是那条对话
		// 根本不镜像，报错里既没有列名也没有标题。cwd 同理。
		//
		// idx_agent_session_delete_todos_machine 服务每 60 秒一轮的 ListPendingMachines：
		// 真库上按 device_fingerprint 分组要建临时表，有了 (user_id, device_fingerprint)
		// 是一次覆盖扫描（决策 12）。它刻意是**非唯一**的：AddDeleteTodo 的
		// ON DUPLICATE KEY UPDATE 语义依赖这张表只有一个唯一键，多一个唯一键会让「撞的是
		// 哪一行」变得含混。
		`
		CREATE TABLE agent_sessions (
		  id                   bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id              bigint NOT NULL,
		  conversation_id      char(36) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  peer_fingerprint     varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  title                text NOT NULL DEFAULT (''),
		  agent_sync_id        varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  provider_session_id  varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  cwd                  text NOT NULL DEFAULT (''),
		  backend_type         varchar(64) NOT NULL DEFAULT '',
		  lifecycle_state      varchar(32) NOT NULL DEFAULT '',
		  waiting_for_input    boolean NOT NULL DEFAULT false,
		  project_sync_id     varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  provider_key        varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  model_key           varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  cli_model_mode      varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  cli_model           varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  last_read_at        bigint NOT NULL DEFAULT 0,
		  latest_seq           bigint NOT NULL DEFAULT 0,
		  -- 发起端自己记的最后活动时刻。**不叫 updated_at**：那是行更新时刻的
		  -- 名字，GORM 会按它自动改写这一列，而这一列是排序键、分页游标的一半
		  -- 与「未读」判据的一边（2026-08-27-schema-overhaul.md 决策 10）。
		  last_message_at      bigint NOT NULL DEFAULT 0,
		  createtime           bigint NOT NULL DEFAULT 0,
		  updatetime           bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_agent_sessions_identity (user_id, conversation_id),
		  KEY idx_agent_sessions_recent (user_id, last_message_at, id),
		  KEY idx_agent_sessions_agent_recent
		    (user_id, agent_sync_id, last_message_at, id),
		  KEY idx_agent_sessions_project_recent
		    (user_id, project_sync_id, last_message_at, id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

		`
		CREATE TABLE agent_session_durable_frames (
		  id                   bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id              bigint NOT NULL,
		  conversation_id      char(36) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  peer_fingerprint     varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  seq                  bigint NOT NULL,
		  payload              json NOT NULL,
		  createtime           bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_agent_session_durable_frames_identity (user_id, conversation_id, seq)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

		`
		CREATE TABLE agent_session_delete_todos (
		  id                   bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id              bigint NOT NULL,
		  conversation_id      char(36) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  device_fingerprint   varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  createtime           bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_agent_session_delete_todos_identity (user_id, conversation_id, device_fingerprint),
		  KEY idx_agent_session_delete_todos_machine (user_id, device_fingerprint)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
	},
}

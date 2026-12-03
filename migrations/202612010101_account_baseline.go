package migrations

// accountBaseline 是首发基线之一：账号领域（users、身份、通行密钥、个人 token、设置、
// 活跃统计）。首发把按时间堆叠的迁移按领域合并成四份（账号、设备、同步、会话），建表语句
// 就是合并前那份完整迁移链在空库上得到的结果，只删掉了没有代码使用、仅服务旧数据的结构与
// 只做数据转换的迁移。合并是首发前的一次性例外：此后恢复「只追加、不改已有迁移」。
//
// 本文件在链首，不只是因为按领域排：整个迁移链的第一条语句建 users，而现存库里一定已经有
// 这张表，于是用旧库启动会在第一步失败，表、数据与迁移记录都不变。基线的建表语句一律不带
// IF NOT EXISTS——静默跳过会让旧库在更后面的语句上才失败，失败点与原因都对不上。代码不识别
// 旧库，也不提供转换、清空或重建。
//
// 各表的行身份、排序规则与生成列约定（四份基线通用）：
//
// 每张表的行身份都是一根与业务取值无关的自增 id（见 internal/model/entity 的
// TestEveryEntityHasAutoIncrementIDPrimaryKey），业务身份走唯一键。每张表只有一个
// 「身份」唯一键，这样 ON DUPLICATE KEY UPDATE 的重放对「撞的是哪一行」没有歧义
// （docs/architecture.md 的 one unique key 规则）。
//
// 表默认排序规则一律 utf8mb4_0900_ai_ci，只在**真正参与比较**的列上显式写排序规则，
// 读的人才知道哪些列的判等语义是被刻意选过的：不透明标识（指纹、sync_id、device_code、
// 哈希、UUID）用 utf8mb4_0900_bin 逐字节判等，人输入的邮箱与验证码用
// utf8mb4_0900_as_ci（折叠大小写、不折叠重音）。显式排序规则都取 _0900_ 那一族，
// 因为它们是 NO PAD——老的 utf8mb4_bin / utf8mb4_general_ci 是 PAD SPACE，会忽略尾随
// 空格（'x ' 等于 'x'），那和 PG 的 text 语义不一样。要互相比较的两列必须同排序规则，
// 否则 MySQL 直接判 illegal mix of collations。
//
// MySQL 没有部分唯一索引，用「条件成立时取值、否则取 NULL」的 STORED 生成列表达：
// 唯一键里出现 NULL 的行不参与约束。users.active_flag、device_flow_codes.pending_flag、
// sync_objects.live_natural_key 都是这个写法。

var accountBaseline = baseline{
	id: "202612010101",
	tables: []string{
		"users",
		"user_admins",
		"admin_bootstrap",
		"user_identities",
		"webauthn_credentials",
		"personal_tokens",
		"user_settings",
		"server_settings",
		"server_key_checks",
		"agent_activity_daily",
		"admin_audit_logs",
	},
	sql: []string{
		// ── users ──
		//
		// email 用 utf8mb4_0900_as_ci：**大小写不敏感、但不折叠重音**。
		//
		// 大小写不敏感是产品决定：同一个人用 "A@b.C" 和 "a@b.c" 注册必须落在同一个账号上，
		// 否则同一个邮箱能注册出两个账号。既然唯一键与 FindByEmail 都走这一列，把这件事交给
		// 排序规则比在每个写入方各自 lower() 一遍更可靠——少一处就漏一处。ai_ci 不行：
		// ai = accent-insensitive 连重音都折叠，会把 e@x.c 与 é@x.c 当成同一个邮箱，
		// 而那是两个不同的收件人。display_name / avatar_url 从不参与比较，留表默认即可。
		//
		// uk_users_email_active 等价于 PG 的
		// `CREATE UNIQUE INDEX ... ON users(email) WHERE status = 1`。键写成
		// (email, active_flag) 而不是 (active_flag, email)，是为了让同一个索引既做约束、
		// 又能被 user_repo.FindByEmail 的 `WHERE email=?` 当最左前缀用上——否则 email 上
		// 就一个索引都没有，登录路径每次都是全表扫。
		//
		// **没有 email_verified 列**：唯一的写入点会把它硬编码成 true（账号只能由 GitHub
		// OAuth 创建），没有任何一处读它，也不进任何 API 响应。一个不被读的 email_verified
		// 看上去像一道校验，实际上系统此刻就把所有邮箱一视同仁——它提供的是安全感而不是
		// 安全。接入第二种**不**保证邮箱已验证的身份来源时再加回来，届时它要连同真正的
		// 读取点（拒绝未验证邮箱的那条判断）一起落地，而不是先建一列空着。
		`
		CREATE TABLE users (
		  id              bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  email           varchar(320) COLLATE utf8mb4_0900_as_ci NOT NULL,
		  display_name    varchar(255) NOT NULL DEFAULT '',
		  avatar_url      varchar(2048) NOT NULL DEFAULT '',
		  webauthn_handle varbinary(64) NOT NULL DEFAULT '',
		  status          smallint NOT NULL DEFAULT 1,
		  createtime      bigint NOT NULL DEFAULT 0,
		  updatetime      bigint NOT NULL DEFAULT 0,
		  active_flag     tinyint GENERATED ALWAYS AS (IF(status = 1, 1, NULL)) STORED,
		  UNIQUE KEY uk_users_email_active (email, active_flag)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── user_admins（管理员）──
		//
		// user_id 是唯一自然键：一个账号至多一行管理员记录。行身份仍由自增 id 承担
		// （与 user_settings 同一条约定），授予 / 撤销就是插入 / 删除。
		`
		CREATE TABLE user_admins (
		  id         bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id    bigint NOT NULL,
		  createtime bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_user_admins_user (user_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── admin_bootstrap（首个账号的认领）──
		//
		// 只有一行：id 恒为 1，唯一一次 INSERT IGNORE 决定「第一个建成的账号」是谁。
		// 席位一旦落定就永远在，这个账号后来被撤销管理员也不会再让给下一个账号。
		`
		CREATE TABLE admin_bootstrap (
		  id         tinyint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id    bigint NOT NULL,
		  createtime bigint NOT NULL DEFAULT 0
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── user_identities ──
		//
		// provider / provider_uid 用 utf8mb4_0900_bin 逐字节判等：provider_uid 是 OAuth
		// 提供方给的不透明标识，大小写不敏感地判重会把两个不同的上游账号认成同一个。
		// email 跟 users.email 同一个排序规则，两列语义相同且会互相比较。
		// provider_login 是展示用的用户名，留表默认排序规则。
		//
		// raw_profile 带上 DEFAULT ('{}')（MySQL 8.0.13+ 的表达式默认值）：让「没有
		// profile」这件事由 schema 表达一次，而不是在每个写入方各自兜一遍。
		`
		CREATE TABLE user_identities (
		  id              bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id         bigint NOT NULL,
		  provider        varchar(32) COLLATE utf8mb4_0900_bin NOT NULL,
		  provider_uid    varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  provider_login  varchar(255) NOT NULL DEFAULT '',
		  email           varchar(320) COLLATE utf8mb4_0900_as_ci NOT NULL,
		  raw_profile     json NOT NULL DEFAULT ('{}'),
		  createtime      bigint NOT NULL DEFAULT 0,
		  updatetime      bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_user_identities_provider_uid (provider, provider_uid),
		  KEY idx_user_identities_user (user_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── webauthn_credentials（通行密钥）──
		//
		// credential_id / public_key / aaguid 用 **varbinary** 而不是 varchar：它们是认证器
		// 给出的原始字节，不是文本。存 base64 也能塞进 varchar，但那样每次读写都要多一层
		// 编解码，而且唯一索引会落在编码后的字符串上——同一把凭证换一种 base64 变体
		// （标准 / URL-safe、带不带 padding）就会被认成两把。
		//
		// credential_id 上是**全局**唯一键，不是 (user_id, credential_id)：登录时不要求任何
		// 标识，只能拿凭证 ID 反查账号，那条查询必须唯一命中一行。它同时也是「同一把认证器
		// 不许注册两次」的真正裁决处——选项里的 excludeCredentials 只是给浏览器的提示，
		// 浏览器完全可以不理会。
		//
		// 宽度 512 字节：规范允许凭证 ID 最长 1023 字节，但那超出 InnoDB 单列唯一索引在
		// 多字节字符集下的舒适区，而现实中的认证器（U2F 64 字节、平台认证器 16~64 字节）
		// 都远小于此。varbinary 每字节就是一字节，512 的索引键长在 3072 上限内。
		//
		// last_used_at 与 createtime 分开：清单要同时给出「什么时候加的」与「上次用是什么
		// 时候」，前者永不变、后者每次登录都写。从未用过是 0，不是 createtime——把两者混起来
		// 会让一把从没用过的密钥看上去刚刚用过。
		//
		// (user_id, id) 的联合索引而不是单列 user_id：清单按账号取、按 id 倒序排，联合索引
		// 让排序直接走索引，不必回表再排。
		`
		CREATE TABLE webauthn_credentials (
		  id               bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id          bigint NOT NULL,
		  credential_id    varbinary(512) NOT NULL,
		  public_key       varbinary(1024) NOT NULL,
		  aaguid           varbinary(16) NOT NULL DEFAULT '',
		  sign_count       int unsigned NOT NULL DEFAULT 0,
		  transports       varchar(128) NOT NULL DEFAULT '',
		  name             varchar(64) NOT NULL,
		  backup_eligible  boolean NOT NULL DEFAULT false,
		  backup_state     boolean NOT NULL DEFAULT false,
		  last_used_at     bigint NOT NULL DEFAULT 0,
		  createtime       bigint NOT NULL DEFAULT 0,
		  updatetime       bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_webauthn_credentials_credential_id (credential_id),
		  KEY idx_webauthn_credentials_user (user_id, id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── personal_tokens（账号下带范围、可轮换、可吊销的个人 token）──
		//
		// 排序规则：
		//   - token_hash 是密钥明文的 sha256 十六进制，与 device_tokens.access_token_hash 同理用
		//     utf8mb4_0900_bin 逐字节判等——它上面挂唯一键，大小写不敏感等于放宽一个 bearer
		//     凭据的匹配条件。
		//   - peer_fingerprint 会被 agentred 拿去与会话的发起方指纹比较，与 devices.fingerprint
		//     同一个 utf8mb4_0900_bin。
		//   - name 是人起的名字，账号内唯一且大小写不敏感（"Deploy" 与 "deploy" 是同一枚），
		//     用 utf8mb4_0900_as_ci——与 users.email 同一个理由，交给排序规则比在每个写入方各自
		//     lower() 一遍可靠；名字只收 ASCII（personal_token_entity.NormalizeName），重音折叠
		//     与否无关。
		//   - scopes 是固定字面量的逗号串，只读不比较，bin 即可。
		//
		// expires_at / lifetime_ms 为 0 表示永不过期。删除即吊销（硬删），名字随之可以复用。
		// 三个唯一键之外没有别的索引：解析按 token_hash、管理按 (user_id, name)、列表按 user_id
		// 走 uk_personal_tokens_user_name 的最左前缀。
		`
		CREATE TABLE personal_tokens (
		  id                    bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id               bigint NOT NULL,
		  name                  varchar(64) COLLATE utf8mb4_0900_as_ci NOT NULL,
		  token_hash            varchar(64) COLLATE utf8mb4_0900_bin NOT NULL,
		  scopes                varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  peer_fingerprint      varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  created_by_device_id  bigint NOT NULL DEFAULT 0,
		  lifetime_ms           bigint NOT NULL DEFAULT 0,
		  expires_at            bigint NOT NULL DEFAULT 0,
		  last_used_at          bigint NOT NULL DEFAULT 0,
		  rotated_at            bigint NOT NULL DEFAULT 0,
		  createtime            bigint NOT NULL DEFAULT 0,
		  updatetime            bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_personal_tokens_user_name (user_id, name),
		  UNIQUE KEY uk_personal_tokens_token_hash (token_hash),
		  UNIQUE KEY uk_personal_tokens_peer_fingerprint (peer_fingerprint)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── user_settings（账号级设置）──
		//
		// 眼下只有活跃上报这一个开关，但它不该塞进 users：那是身份表，隐私状态与登录凭据
		// 放在一起，每一次读账号都会顺带把它带出来。activity_stats_enabled 默认 0——默认开
		// 等于替用户做了决定，而这个开关的全部意义就是「用户显式同意之后才上报」。
		//
		// activity_last_pull_at 是最近一次**成功拉取**的时刻，由 Pull 每轮写下，不管那一轮
		// 有没有拉到桶。它回答的是「这条管子还通着吗」，所以既不能拿
		// activity_stats_enabled_at（最近一次开启）顶替，也不能拿 agent_activity_daily 的
		// MAX(updatetime) 顶替——后者在一台一周没干活的机器上会停在一周前，而它其实一直在
		// 正常上报空结果。
		//
		// activity_backfill_from 是拉取的**下界日**，在开启那一刻写死：勾了「一并回填历史」
		// 就写空串（没有下界），没勾就写当天。它必须落在库里而不是当场跑一次回填——
		// since_day 取自「这台机器已经收到的最后一天」，一台从没上报过的机器那个值是空串，
		// 而空串的意思正是「把你有的全给我」。少了这一列，取消回填与勾上回填跑出来的结果
		// 一模一样，用户的选择静默失效；而写在库里，一台当时离线的机器几个月后回来，那个
		// 下界依然在。
		//
		// idx_user_settings_activity_enabled 让 ListEnabledUserIDs 是一次覆盖索引查找：
		// 只有 uk_user_settings_identity(user_id) 的话，按 activity_stats_enabled 过滤要
		// 全表扫描（决策 12）。
		`
		CREATE TABLE user_settings (
		  id                        bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id                   bigint NOT NULL,
		  activity_stats_enabled    tinyint(1) NOT NULL DEFAULT 0,
		  activity_stats_enabled_at bigint NOT NULL DEFAULT 0,
		  activity_last_pull_at     bigint NOT NULL DEFAULT 0,
		  activity_backfill_from    char(10) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  createtime                bigint NOT NULL DEFAULT 0,
		  updatetime                bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_user_settings_identity (user_id),
		  KEY idx_user_settings_activity_enabled (activity_stats_enabled, user_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── server_settings（管理后台改的运行设置）──
		//
		// 一个分节一行，value 是该分节的 JSON 原文；没有行 = 该分节取代码缺省值
		// （runtimesettings.Defaults）。section 是固定的分节名，用 bin 判等，
		// 「Network」与「network」不能变成同一行。updated_by 是最近一次保存的管理员。
		//
		// 改动与审计记录写在同一个事务里（规格 2026-12-03 决策 17），所以这里只需要
		// 一行一节的唯一键，没有历史版本表：历史在 admin_audit_logs 的 detail 里。
		`
		CREATE TABLE server_settings (
		  id         bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  section    varchar(32) COLLATE utf8mb4_0900_bin NOT NULL,
		  value      json NOT NULL,
		  updated_by bigint NOT NULL DEFAULT 0,
		  updatetime bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_server_settings_section (section)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── server_key_checks（加密密钥的校验值）──
		//
		// 一个加密用途一行，首次使用时写入由主密钥单向算出的校验值（规格 2026-12-03
		// 「加密密钥」）。库里没有密钥本身，只有这个摘要：启动时拿当前密钥重新算一遍，
		// 对不上就拒绝启动，避免拿错密钥把已有密文永久锁死。
		//
		// purpose 是固定字面量（目前只有 master），用 bin 判等，「Master」不能变成另一行。
		// check_value 是 hex(HMAC-SHA256(子密钥, "agentre-server/key-check"))，64 个十六
		// 进制字符；它同样不参与比较以外的用途，bin 判等。
		`
		CREATE TABLE server_key_checks (
		  id          bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  purpose     varchar(32) COLLATE utf8mb4_0900_bin NOT NULL,
		  check_value varchar(64) COLLATE utf8mb4_0900_bin NOT NULL,
		  createtime  bigint NOT NULL DEFAULT 0,
		  updatetime  bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_server_key_checks_purpose (purpose)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── agent_activity_daily（活跃统计的日滚存）──
		//
		// 活跃统计的唯一数据源。它存的是**计数**，一行是「某账号、某天、某台机器、某个维度
		// 组合下有几条对话」——没有标题、没有路径、没有对话内容。这条边界就是那个开关向用户
		// 承诺的东西，落在 schema 上就是这张表里根本没有那些列。
		//
		// 一条对话只落进一个维度组合，所以按任意维度子集 SUM 都是对的：热力图只按 day 求和，
		// 三张分布卡各按自己那一维求和，同一张表两用。
		//
		// day 存的是 char(10) 而不是 date，这一条看着像退步，是刻意的：这个日界**已经在别处
		// 定过了**——发起端按服务端时区把它切成 "2006-01-02" 报上来，前端拿它当热力图格子的
		// 键，下一次增量拉取又把它原样当 since_day 送回去。它的一生都是这个字符串。
		// 存成 date 会在每一次读上多一次转换，而 DSN 带 parseTime=True，date 回来是
		// time.Time；一旦有人整行扫回实体，那个 string 字段拿到的是
		// "2026-08-28T00:00:00+08:00"，而它会被原样当成下一次的 since_day。char(10) 没有
		// 时区语义可供重新解释，逐字节的排序恰好就是日期序，范围查询照样吃索引。真要做日期
		// 运算时 STR_TO_DATE 一句话的事。
		//
		// dims_hash 是六个维度的 STORED 生成列，参与唯一键。这不是为了省空间，而是必须：
		// 六个 varchar(255) 直接拼进唯一键有 5000+ 字节，超过 InnoDB 3072 字节的索引上限，
		// 建表当场就失败。让数据库自己算这个摘要（而不是应用算了再写）去掉了一整类 bug
		// ——应用与数据库对「什么算同一行」产生分歧时，upsert 会静默地变成插入，计数从此翻倍。
		//
		// 维度列一律 utf8mb4_0900_bin：同步标识是不透明标识，大小写不敏感的比较会把两个不同
		// 的标识认成同一个，两个 Agent 的计数并进一个桶——而这是一张只读作统计的表，并错了
		// 没人会发现。
		`
		CREATE TABLE agent_activity_daily (
		  id               bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id          bigint NOT NULL,
		  day              char(10) COLLATE utf8mb4_0900_bin NOT NULL,
		  peer_fingerprint varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  agent_sync_id    varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  backend_type     varchar(64) NOT NULL DEFAULT '',
		  provider_key     varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  model_key        varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  project_sync_id  varchar(255) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  session_count    int NOT NULL DEFAULT 0,
		  createtime       bigint NOT NULL DEFAULT 0,
		  updatetime       bigint NOT NULL DEFAULT 0,
		  dims_hash        binary(32) AS (UNHEX(SHA2(CONCAT_WS(0x1F,
		                     peer_fingerprint, agent_sync_id, backend_type,
		                     provider_key, model_key, project_sync_id), 256))) STORED NOT NULL,
		  UNIQUE KEY uk_agent_activity_daily_identity (user_id, day, dims_hash),
		  KEY idx_agent_activity_daily_machine (user_id, peer_fingerprint, day)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── admin_audit_logs（管理操作审计）──
		//
		// 每一次管理员写操作一条，与被审计的改动同一个事务写入：写不进去整个操作失败
		// （规格 2026-12-03 决策 17）。
		//
		// 刻意没有外键：操作者与对象的**当时**名字、邮箱、名称都抄在这张表里，账号被删之后
		// 记录仍然读得懂；有外键的话删账号就会卡住，或者级联把审计删掉。
		//
		// detail 是 json 且可空：设置改动存该分节每项的改前/改后，封禁存原因，其它操作没有
		// 详情就是 NULL。
		//
		// 三个索引正好对应清单的三种走法：只按时间倒序翻页、按操作者筛选、按操作类型筛选；
		// 搜索对象名称/ID 是 LIKE，用不上索引，留在最后过滤。
		`
		CREATE TABLE admin_audit_logs (
		  id          bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  actor_id    bigint NOT NULL,
		  actor_name  varchar(255) NOT NULL DEFAULT '',
		  actor_email varchar(255) NOT NULL DEFAULT '',
		  ip          varchar(64) NOT NULL DEFAULT '',
		  action      varchar(32) NOT NULL,
		  object_type varchar(32) NOT NULL DEFAULT '',
		  object_id   varchar(64) NOT NULL DEFAULT '',
		  object_name varchar(255) NOT NULL DEFAULT '',
		  detail      json NULL,
		  createtime  bigint NOT NULL DEFAULT 0,
		  KEY idx_admin_audit_logs_createtime (createtime),
		  KEY idx_admin_audit_logs_actor (actor_id, createtime),
		  KEY idx_admin_audit_logs_action (action, createtime)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
	},
}

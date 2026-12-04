package migrations

// deviceBaseline 是首发基线之一：设备领域（设备、令牌、Device Flow 状态机、情况上报、
// 端口转发前缀、本机路径清单）。通用约定见 202612010101_account_baseline.go。
//
// devices.parent_device_id 与 idx_devices_parent 曾由补丁迁移加列加索引，这里直接写进
// 建表语句：0 表示没有上级（Device Flow 授权出来的设备与桌面代签的子设备之外都是 0）。

var deviceBaseline = baseline{
	id: "202612010102",
	tables: []string{
		"devices",
		"device_tokens",
		"device_flow_codes",
		"device_facts",
		"port_forward_links",
		"device_local_paths",
	},
	sql: []string{
		// ── devices ──
		//
		// fingerprint 是设备的自然键、由桌面端生成，kind 是枚举字面量，两者都用
		// utf8mb4_0900_bin：指纹大小写不敏感地判重会把两台不同的机器认成同一台，进而让
		// 第二台的注册撞上 uk_devices_user_fingerprint。name 是用户可改的展示名，留默认
		// 排序规则。fingerprint 会被 sync_objects.agentred_fingerprint 与
		// agent_session_saves.device_fingerprint 拿去比较，那几列必须用同一个排序规则。
		//
		// idx_devices_user_active 是普通复合索引而不是部分索引：PG 那边写的是
		// `WHERE status = 1`，MySQL 没有部分索引，但把 status 放进键里同样能服务
		// `WHERE user_id=? AND status=?`，只是索引会连非活跃行一起收——设备表很小，
		// 不值得为此再加一个生成列。
		// display_name 是用户自己给这台设备起的备注名，空串表示没设过、读取时回落到 name
		// （device_entity.EffectiveName）。不复用 name 的原因：那一列是设备 claim 时自报的
		// 主机名，device_repo.Upsert 的 ON DUPLICATE KEY UPDATE 赋值列里就有它，那台机器每次
		// 重新配对都会把用户改的名字原样覆盖回去——同一台电脑上的多个桌面端因此在账号里是
		// 一串一模一样的主机名，用户想撤销其中一台时分不清该点哪个。
		`
		CREATE TABLE devices (
		  id                bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id           bigint NOT NULL,
		  name              varchar(255) NOT NULL,
		  display_name      varchar(255) NOT NULL DEFAULT '',
		  kind              varchar(32) COLLATE utf8mb4_0900_bin NOT NULL,
		  platform          varchar(64) NOT NULL DEFAULT '',
		  version           varchar(64) NOT NULL DEFAULT '',
		  fingerprint       varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  parent_device_id  bigint NOT NULL DEFAULT 0,
		  last_seen_at      bigint NOT NULL DEFAULT 0,
		  status            smallint NOT NULL DEFAULT 1,
		  createtime        bigint NOT NULL DEFAULT 0,
		  updatetime        bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_devices_user_fingerprint (user_id, fingerprint),
		  KEY idx_devices_user_active (user_id, status),
		  KEY idx_devices_parent (parent_device_id, status)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── device_tokens ──
		//
		// access_token_hash 与 refresh_token_hash 都是明文凭据的 sha256 十六进制
		// （device_svc 里 hex.EncodeToString，恒为 64 位小写）：access token 不是 JWT，
		// 而是不透明随机串，server 只存它的摘要，Bearer 校验按摘要等值查找。两列都用
		// utf8mb4_0900_bin 逐字节判等——它们上面各挂一个唯一键，大小写不敏感会让两个不同
		// 的哈希互相顶掉，也等于放宽一个 bearer 凭据的匹配条件。
		//
		// ip 与 user_agent 只写不读（审计用，从不出现在任何 WHERE 里），显式排序规则对
		// 它们没有意义，留表默认即可。
		//
		// access_expires_at 是这一行签发的 access token 失效的时刻（unix 毫秒）。签发时
		// 按当时生效的访问令牌有效期算好写进来，判定只读它：之后把设置改大或改小，都只
		// 影响之后新签发的令牌（规格 2026-12-03「设置」）。
		//
		// idx_dtokens_device_active 把 revoked_at 放进键里代替 PG 的
		// `WHERE revoked_at = 0`，理由同 devices：一条复合索引就能服务查询，不必为此加
		// 生成列——RevokeChain 的 `device_id=? AND revoked_at=0` 正是它。
		// idx_dtokens_revoked 与 idx_dtokens_refresh_expiry 各服务 DeleteRevokedBefore
		// 拆开的那两条清理语句。
		//
		// **没有 rotated_from_id 列**：那一列记「这条 token 是轮换掉哪一条得来的」，而
		// 轮换链从来没有被消费——撤销按 device_id 整批走（RevokeByDevice），清理按时间窗
		// 走（CleanupDeviceTokens），没有任何一条路径顺着它往回走。真要做轮换链审计时，
		// 它要连同读取点一起加回来。
		`
		CREATE TABLE device_tokens (
		  id                  bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  device_id           bigint NOT NULL,
		  access_token_hash   varchar(64) COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
		  refresh_token_hash  varchar(64) COLLATE utf8mb4_0900_bin NOT NULL,
		  refresh_expires_at  bigint NOT NULL DEFAULT 0,
		  access_expires_at   bigint NOT NULL DEFAULT 0,
		  last_used_at        bigint NOT NULL DEFAULT 0,
		  revoked_at          bigint NOT NULL DEFAULT 0,
		  user_agent          varchar(512) NOT NULL DEFAULT '',
		  ip                  varchar(45),
		  createtime          bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_dtokens_refresh_hash (refresh_token_hash),
		  UNIQUE KEY uk_dtokens_access_hash (access_token_hash),
		  KEY idx_dtokens_device_active (device_id, revoked_at),
		  KEY idx_dtokens_revoked (revoked_at),
		  KEY idx_dtokens_refresh_expiry (refresh_expires_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── device_flow_codes（RFC 8628 的 device_code / user_code 状态机）──
		//
		// device_code 是机器之间传递的 bearer 凭据，用 utf8mb4_0900_bin 逐字节判等：
		// 大小写不敏感等于凭空放宽一个凭据的匹配条件。user_code 相反，它是印给人看、由人
		// 敲进浏览器的，所以用 utf8mb4_0900_as_ci 大小写不敏感——用户小写敲验证码必须也能
		// 对上。usercode.Normalize 已经会先转大写，排序规则是第二层保障：将来多一条忘了
		// Normalize 的查询路径时，症状是「查不到这个验证码」这种很难联想到大小写的报错。
		//
		// 两者的长度按生成器实际产出来定，不留无意义的余量——device_code 是
		// randomBase32(32)（32 字节 base32、无填充，恒为 52 位小写），user_code 是
		// usercode.Generate() 的 "XXX-XXX"（7 位大写）。device_code 既是这张表的唯一键，
		// 又被 InnoDB 塞进每一条二级索引（唯一键的列同样会被复制进去），所以它的宽度是
		// 真实成本，不能随手写 varchar(255)。
		//
		// uk_dfc_user_code_pending 等价于 PG 的
		// `... ON device_flow_codes(user_code) WHERE consumed_at = 0 AND denied_at = 0`：
		// 只有未结算的行会互相排斥。键写成 (user_code, pending_flag) 是为了让同一个索引
		// 也能被 `WHERE user_code=? AND consumed_at=0 AND denied_at=0` 当最左前缀用上——
		// 这条路径是设备每 5 秒一次的轮询和 approve/deny 两条 UPDATE，没有索引就是全表扫，
		// 而全表扫的 UPDATE 在 InnoDB 下还会把 next-key 锁铺满整张表。
		`
		CREATE TABLE device_flow_codes (
		  id                  bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  device_code         varchar(64) COLLATE utf8mb4_0900_bin NOT NULL,
		  user_code           varchar(16) COLLATE utf8mb4_0900_as_ci NOT NULL,
		  device_kind         varchar(32) COLLATE utf8mb4_0900_bin NOT NULL,
		  client_fingerprint  varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  platform            varchar(64) NOT NULL DEFAULT '',
		  version             varchar(64) NOT NULL DEFAULT '',
		  client_name         varchar(128) NOT NULL DEFAULT '',
		  authorized_user_id  bigint NOT NULL DEFAULT 0,
		  approved_at         bigint NOT NULL DEFAULT 0,
		  consumed_at         bigint NOT NULL DEFAULT 0,
		  denied_at           bigint NOT NULL DEFAULT 0,
		  interval_seconds    smallint NOT NULL DEFAULT 5,
		  last_polled_at      bigint NOT NULL DEFAULT 0,
		  expires_at          bigint NOT NULL DEFAULT 0,
		  createtime          bigint NOT NULL DEFAULT 0,
		  pending_flag        tinyint GENERATED ALWAYS AS
		    (IF(consumed_at = 0 AND denied_at = 0, 1, NULL)) STORED,
		  UNIQUE KEY uk_device_flow_codes_identity (device_code),
		  UNIQUE KEY uk_dfc_user_code_pending (user_code, pending_flag),
		  KEY idx_dfc_expires (expires_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── device_facts（每台设备最后一份情况上报）──
		//
		// 设备情况是事实而不是意图，所以不进 sync_objects——没有版本号、不参与冲突合并，
		// 一台设备一行，每次上报整行替换。
		//
		//   - device_id 是 devices 的全局自增主键，天然只属于一个账号，唯一键只挂它：上报按它
		//     ON DUPLICATE KEY UPDATE，撤销设备时按它删。
		//   - user_id 冗余记下所属账号，读「账号下全部设备」时走 idx_device_facts_user。
		//   - report 用 json：与 sync_objects.payload 同一个类型，入库时 MySQL 校验它是合法 JSON；
		//     上限由 device_facts_entity.MaxReportBytes 在写入前判，远低于 json 列与
		//     max_allowed_packet 的上限。json 列不能带字面量默认值，写入方每次都给整份。
		//   - reported_at 是 server 收到这份上报的时刻（Unix 毫秒），不是设备的探测时刻。
		`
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
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── port_forward_links（端口转发子域前缀）──
		//
		// 前缀不透明，服务端要能从 Host 反查设备，只能自己存一份 (前缀, 账号, 设备, 映射 id)。
		// 映射本体仍然只存在设备上，这张表不存目标。
		//
		// prefix 用 utf8mb4_0900_bin：它是不透明的随机标识（12 位小写 base32），逐字节判等，
		// 大小写不敏感只会放宽一个反查前缀该落到哪台设备上的匹配条件——与 devices.fingerprint
		// 同一条约定（见 202612010101_account_baseline.go 的「通用约定」）。
		//
		// 两个唯一键各自服务一条查询：
		//   - uk_pfl_prefix 服务 FindByPrefix——按前缀反查 (账号, 设备, 映射 id)，
		//     也是「前缀全局唯一」这条不变量本身。
		//   - uk_pfl_device_mapping 服务幂等分配——「每条映射一个固定前缀」靠它实现：
		//     第一次调用插入新行，之后的调用查到已有行直接复用，不会生成第二个前缀。
		`
		CREATE TABLE port_forward_links (
		  id          bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  prefix      varchar(12) COLLATE utf8mb4_0900_bin NOT NULL,
		  user_id     bigint NOT NULL,
		  device_id   bigint NOT NULL,
		  mapping_id  bigint NOT NULL,
		  createtime  bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_pfl_prefix (prefix),
		  UNIQUE KEY uk_pfl_device_mapping (device_id, mapping_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
		// ── device_local_paths（每台设备上报的本地路径清单）──
		`
		CREATE TABLE device_local_paths (
		  id              bigint NOT NULL AUTO_INCREMENT PRIMARY KEY,
		  user_id         bigint NOT NULL,
		  device_id       bigint NOT NULL,
		  project_sync_id varchar(255) COLLATE utf8mb4_0900_bin NOT NULL,
		  path            text NOT NULL,
		  updatetime      bigint NOT NULL DEFAULT 0,
		  UNIQUE KEY uk_device_local_paths_identity (user_id, device_id, project_sync_id),
		  -- 撤销设备时按 device_id 单列清这台机器的清单，而唯一键以 user_id 打头，
		  -- device_id 不是它的最左前缀（见 sync_repo 的 DeleteByDevice）。
		  KEY idx_dlp_device (device_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
	},
}

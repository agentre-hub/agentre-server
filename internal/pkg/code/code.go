// Package code 集中维护 Agentre Server 的业务错误码与 i18n 提示。
//
// 段位：30000+ 给 server（避开 agentre 桌面端 10000~20000 段）。
//
// 编号一律**显式写出**，不用 iota：这些数字会随响应发给客户端（客户端按数值映射到
// 自己的文案），而 iota 让「删掉一个没人用的码」变成一个会静默挪动后面所有码的操作
// —— 前端照样编译，只是从此把一种失败认成另一种。
package code

import "github.com/agentre-hub/agentre/pkg/syncwire"

// 通用 30000~30099
const (
	OperationFailed  = 30000
	InvalidParameter = 30001
	NotFound         = 30002
	ServerError      = 30003
	Unauthorized     = 30004
	Forbidden        = 30005
)

// 账号 / OAuth 30100~30199
const (
	UserNotFound        = 30100
	UserBanned          = 30101
	OAuthExchangeFailed = 30103
)

// Device Flow 30200~30299（与 RFC 8628 error 字段对齐）
const (
	DeviceFlowAuthorizationPending = 30200
	DeviceFlowSlowDown             = 30201
	DeviceFlowExpiredToken         = 30202
	DeviceFlowAccessDenied         = 30203
	DeviceFlowInvalidGrant         = 30204
	DeviceFlowUserCodeInvalid      = 30205
)

// Device / Token 30300~30399
const (
	DeviceNotFound      = 30300
	DeviceRevoked       = 30301
	RefreshTokenReplay  = 30302
	RefreshTokenExpired = 30303
	DeviceListFailed    = 30306
	// RefreshTokenInvalid：refresh_token 缺失、查不到，或已被并发的那一次轮换换掉。
	// 与 RefreshTokenReplay 的区别是这里没有证据表明凭据泄露，因此不撤整条链。
	RefreshTokenInvalid = 30308
	// DeviceIncompatibleRelease 那台 agentred 跑着协议版本不同的发行版，握手被它拒了。
	// 控制台/agrctl 从这里远程升不了它：要在那台机器上自己升（agentred update）。
	DeviceIncompatibleRelease = 30309
)

// Relay 30400~30499
const (
	RelayDaemonNotFound = 30400
	RelayDaemonOffline  = 30401
	RelayForwardFailed  = 30402
)

// 工作区多端同步 30500~30599
const (
	// SyncResyncRequired 设备距上次成功同步已超过墓碑保留窗口，上行一律被拒，
	// 必须先拉一份全量快照（R6a）。
	SyncResyncRequired = 30500
	// SyncAvatarHashMismatch 头像正文的哈希与声明的不符。
	SyncAvatarHashMismatch = 30503
	// SyncAvatarNotFound 账号下没有这个哈希的头像。
	SyncAvatarNotFound = 30504
	// SyncCursorUnknown 设备送来的下行游标超出了本账号版本序列的头：这段历史
	// server 不认识（库被重建，或用户换了一套自建服务端）。
	//
	// 与 SyncResyncRequired 分成两个码，是因为客户端的处置**相反**：那一条是
	// 「你离线太久，server 的历史是全的、你的不全」，客户端只能以快照为准，
	// 队列里基版本对不上的一律拦下（R6a，防止把已回收的删除推回来）；这一条是
	// 「server 的历史没了、你的才是全的」，客户端必须把 server 不认识的本地行
	// 重新上行，否则整个工作区静默留在本机、界面上还显示一切正常。
	SyncCursorUnknown = 30505
	// SyncVersionMismatch 请求头里的同步契约版本缺失或与 server 不同。两端必须使用同一
	// 版本，文案不判断哪一端更旧。编号归共享契约所有，不在本仓另写一个数。
	SyncVersionMismatch = syncwire.CodeVersionMismatch
)

// 通行密钥 30600~30699
const (
	// PasskeyLimitReached 该账号的通行密钥数量已达上限，不再接受新的注册。
	PasskeyLimitReached = 30600
	// PasskeyChallengeInvalid challenge 不存在、已过期、或不属于当前浏览器会话。
	// begin 与 finish 之间隔着用户在认证器上的操作，这是最常见的一种失败。
	PasskeyChallengeInvalid = 30601
	// PasskeyVerificationFailed 认证器的回应没通过校验：origin 不在允许列表、
	// challenge 对不上、attestation 不成立。
	PasskeyVerificationFailed = 30602
	// PasskeyAlreadyRegistered 这把认证器已经注册过。excludeCredentials 只是给浏览器
	// 的提示，真正的裁决在凭证 ID 的全局唯一索引上。
	PasskeyAlreadyRegistered = 30603
	// PasskeyNotFound 该账号名下没有这把通行密钥。
	PasskeyNotFound = 30604
	// PasskeyOriginNotAllowed 登录回应里的 origin 不在允许列表里。与
	// PasskeyVerificationFailed 分开，是因为它几乎总是部署配错（RP origin 没配上
	// 前端实际所在的那个端口），而不是用户做错了什么。
	PasskeyOriginNotAllowed = 30605
	// PasskeyCredentialUnknown 这把通行密钥不属于任何可用账号：库里认不出这个凭证
	// ID（密钥已被删、或者换了一套服务端）。
	PasskeyCredentialUnknown = 30606
	// PasskeyCounterRollback 签名计数器回退：库里存的与这次带上来的都非零，而这次
	// 没有前进——认证器可能被克隆了（决策 13）。
	PasskeyCounterRollback = 30607
)

// 账号级实时通道 30700~30799
const (
	// AccountChannelUnavailable 通道建不起来（订阅后端不可用）。客户端据此退回
	// 30 秒轮询即可：通道只送「该拉了」的信号，断着不丢数据，只是变慢。
	AccountChannelUnavailable = 30700
)

// 组织面写通道 30800~30899
//
// 浏览器直写 sync_objects 的那条路径（规格 2026-08-18「server 端的组织管理面」）。
const (
	// OrgKindNotWritable 这类对象不接受从 web 组织面建 / 改 / 删。这条通道只放
	// 部门、成员、项目与项目成员、项目路径（orgWritableKinds）；引擎配置与供应商
	// 各有自己的端点（/v1/engine/profiles、/v1/engine/providers）。
	OrgKindNotWritable = 30800
	// OrgObjectNotFound 这个同步标识在**当前账号**下不存在，或它的类型与端点不符。
	// 两种情况共用一个码：区分开就等于给出一个跨账号的存在性探测器。
	OrgObjectNotFound = 30801
	// OrgObjectDeleted 目标已是墓碑。删除不复活（R6），界面据此提供「按这份内容
	// 新建」而不是让用户反复重试。
	OrgObjectDeleted = 30802
	// OrgSystemAgentImmutable 系统 Agent（载荷里 system_badge 非空的那一个）不能删，
	// 也不能被写上归属。与桌面端 agent_svc 的 AgentSystemImmutable 是同一条判据：
	// 那边判在服务端，这边也必须判在服务端——禁用按钮拦不住直接打端点的请求，而
	// 落下去的墓碑会经下行游标到达每一台桌面端，在那里走的 adapter.remove 不过那道闸。
	OrgSystemAgentImmutable = 30804
	// OrgProjectParentCycle 父项目指向了这个项目自己或它的某个后代。同步下去会在
	// 每一端造出一个走不完的环：两端的项目树都按 parent 递归缩进，环意味着渲染
	// 永不终止。判在服务端而不是禁用下拉项——禁用拦不住直接打端点的请求。
	OrgProjectParentCycle = 30805
	// OrgProjectMemberExists 这个 Agent 已经是这个项目的成员了。再落一行成员关系
	// 会让成员清单里出现两个同一个人，删掉其中一个之后它还在——用户看到的是「删不掉」。
	OrgProjectMemberExists = 30806
	// OrgProjectPathDesktopReadOnly 桌面端的项目路径不走这条通道（规格 2026-08-21）。
	//
	// 它**不是**「web 配不了桌面端的路径」——那件事从 2026-08-21 起可以做，只是走
	// 中继：浏览器直接喊那台桌面端，由它自己写、自己重报。这条通道写的是账号级同步
	// 对象，而桌面端的本机路径只住在上报组、按上报设备分命名空间、整份快照替换，
	// 往那里写一行，下一次那台桌面端上报就把它冲掉了。判在服务端，因为禁用按钮拦不住
	// 直接打端点的请求。
	OrgProjectPathDesktopReadOnly = 30807
)

// 账号级引擎设置 30900~30999
const (
	// EngineProviderNotFound 当前账号下没有这个供应商（或它已删除）。
	EngineProviderNotFound = 30900
	// EngineBuiltinForbidden builtin 只有本机桌面端可创建，浏览器没有执行落点。
	EngineBuiltinForbidden = 30903
	// EngineProfileDeviceNotFound 写入的运行设备指纹在当前账号下不是一台活跃设备
	// ——查不到，或已撤销/未激活。与「没填设备」的 InvalidParameter 分开：编辑期间
	// 设备被撤销时，浏览器要能把它和「请选一台设备」区分开分别提示。
	EngineProfileDeviceNotFound = 30904
	// EngineOpenClawGatewayURL* 是 OpenClaw 引擎配置网关地址的各条拒绝原因，与桌面端
	// engine_profile_entity.NormalizeOpenClawGatewayURL 的哨兵错误一一对应：桌面端按
	// 同一规则收同步行，这里放过的地址在桌面端永远落不了地。分开编码，浏览器与 agrctl
	// 才说得清错在哪。
	EngineOpenClawGatewayURLRequired        = 30905
	EngineOpenClawGatewayURLInvalid         = 30906
	EngineOpenClawGatewayURLScheme          = 30907
	EngineOpenClawGatewayURLHost            = 30908
	EngineOpenClawGatewayURLCredentials     = 30909
	EngineOpenClawGatewayURLPlaintextRemote = 30910
	// EngineOpenClawSessionModeInvalid 会话模式只有 per-agentre-session 一种（空由服务端补上）。
	EngineOpenClawSessionModeInvalid = 30911
	// 以下是 OpenClaw 引擎配置带了别的运行时的字段（桌面端 openClawKind.ValidateExtra 与
	// EngineProfile.checkSettings 的 hasHermesConfig / hasACPConfig 拒收），按字段组分开编码。
	EngineOpenClawProviderModelNotAllowed   = 30912
	EngineOpenClawEnvNotAllowed             = 30913
	EngineOpenClawReasoningEffortNotAllowed = 30914
	EngineOpenClawCLISettingsNotAllowed     = 30915
	EngineOpenClawForeignConfigNotAllowed   = 30916
	// EngineProfileNotFound 当前账号下没有这份引擎配置（或它已删除）。
	EngineProfileNotFound = 30917
	// EngineProfileAccountDefaultUndeletable 账号默认那一份引擎配置不能删：账号默认永远
	// 有一份（与桌面端同一条规则），要先把别的配置设为默认。
	EngineProfileAccountDefaultUndeletable = 30918
	// EngineLease* 是供应商租约（POST /v1/engine/leases，规格 2026-11-25「凭据 › agentred：
	// 按需租用」）的拒绝原因。设备查不到 / 不归你 / 已移除沿用 DeviceNotFound，供应商不在
	// 沿用 EngineProviderNotFound；下面四条各自一个码，agentred 一律按「拿不到租约」处理，
	// 码只用于日志与排查。
	//
	// EngineLeaseDeviceNotAllowed 申请方不是 agentred：只有 agentred 按需租 key（桌面端经
	// 账号同步拿 key，web / cli 不跑会话）。
	EngineLeaseDeviceNotAllowed = 30919
	// EngineLeaseProviderUnreachable 这台设备不在这个供应商的「谁能连到」范围内。
	EngineLeaseProviderUnreachable = 30920
	// EngineLeaseNoCredential 这个供应商没有填 key，没有可发的凭据。
	EngineLeaseNoCredential = 30921
	// EngineLeaseProviderDisabled 这个供应商已停用，不能用来开一轮（测试连接与发现模型照常发）。
	EngineLeaseProviderDisabled = 30922
	// EngineProviderEnabledOnCreate 新建供应商时不能要求启用（enabled=true）：带了已启用的
	// 默认模型会自动启用，没带就先加模型再启用。
	EngineProviderEnabledOnCreate = 30923
)

// 导入本地会话 31000~31099
const (
	// SessionImportMachineOffline 握着那份转录的机器现在联系不上。它与下面那条
	// 必须分开：这一条只要把机器开起来，那一条要升级那台 agentred。
	SessionImportMachineOffline = 31000
	// SessionImportFailed 这一次没导成（转录打不开、号被占着、回放中途失败）。
	// 那台机器给的原因随日志留下，浏览器据此让用户重试或换一条。
	SessionImportFailed = 31001
)

// 凭据核验 31100~31199（规格 2026-09-11-opaque-credentials-auto-direct，S5）
const (
	// CredentialInvalid 待核验令牌未知、已过期、已撤销，或核验出的账号与调用方不同。
	// 四种情形刻意不区分：分开就等于告诉持有者这串东西曾经有效过，或告诉调用方它
	// 到底对应哪个账号。
	CredentialInvalid = 31100
)

// 端口转发子域链接 31200~31299（规格 2026-09-21-port-forward-subdomain
// 「地址与路由」）
const (
	// PortForwardLinksUnavailable 这个部署没有配置 port_forward.base_domain：
	// 没有转发域就无法分配前缀，与某一台设备或映射无关。
	PortForwardLinksUnavailable = 31200
)

// 派发 31300~31399（规格 2026-11-25「派发规则」）
const (
	// DispatchEngineProfileRequired 成员没有引用引擎配置、所在部门链上也没有成员默认引擎、
	// 账号也没有默认引擎配置：没有可跑的引擎，派发无从判定。
	DispatchEngineProfileRequired = 31300
)

// 管理后台 31400~31499（规格 2026-12-03「管理员与入口」「设置」）
const (
	// AdminSettingsInvalid 保存的运行设置没通过校验：哪些字段不合法、为什么，在响应的
	// data.errors 里逐条给出（一次保存只涉及一个分节）。
	AdminSettingsInvalid = 31400
	// RegistrationClosed 注册关掉时，本来要新建账号的登录被拒（规格「设置 · 注册规则只
	// 管新建账号」）。已有账号照常登录，所以它不是登录失败，只是这条新账号路不通。
	RegistrationClosed = 31401
	// EmailDomainNotAllowed 设了邮箱域名名单，新账号的邮箱域名不在名单里。
	EmailDomainNotAllowed = 31402
	// AdminSelf 管理员不能对自己执行封禁/解封这类会锁死自己的操作。
	AdminSelf = 31403
	// AdminTarget 不能直接封禁/解封另一个管理员：先取消他的管理员身份，避免误伤与
	// 管理员之间互相锁死（规格决策 5）。
	AdminTarget = 31404
	// AdminLastAdmin 要撤销的是最后一位管理员：至少保留一位，否则没人能再进后台
	// （规格决策 5）。拒绝时整笔事务回滚，管理员身份不变。
	AdminLastAdmin = 31405
	// AdminBannedTarget 已封禁的账号不能设为管理员：封禁与管理员身份互相矛盾，
	// 先解封再授予。
	AdminBannedTarget = 31406
	// AdminConfirmMismatch 删除账号时请求带的确认邮箱与该账号的邮箱不一致。删除不可
	// 撤销，所以要管理员亲手抄一遍被删账号的邮箱（规格 2026-12-03「账号」）。
	AdminConfirmMismatch = 31407
	// AdminCurrentSession 管理员不能结束自己正在用的那一条网页登录：那等于当场把
	// 自己登出后台，页面上也从不提供这一项。
	AdminCurrentSession = 31408
	// AdminDeviceFilterTooWide 设备清单带在线态筛选时命中的行数超过一次能读进内存的
	// 上限。在线态在 Redis 里、SQL 筛不了，只能请管理员先加上别的筛选条件。
	AdminDeviceFilterTooWide = 31409
	// AdminModelInvalid 模型资料的表单不合法，data.errors 逐字段给原因。
	AdminModelInvalid = 31410
	// AdminModelExists 要添加的模型或系列已经在表里，data.name 是已有的那一项。
	AdminModelExists = 31411
	// AdminModelPriceExists 同一项在同一天已有价格，应当更正它，data.effective_from 是那一天。
	AdminModelPriceExists = 31412
	// AdminModelConflict 这一项在打开表单之后被别人改过，请管理员刷新再改。
	AdminModelConflict = 31413
)

// 应用分享 31500~31599
const (
	// AppShareDomainNotConfigured 服务端未配置应用域名（port_forward_domain），无法开启或轮换分享。
	AppShareDomainNotConfigured = 31500
	// AppShareNotFound 分享不存在或不属于当前账号。
	AppShareNotFound = 31501
	// AppShareAgentAckRequired 未声明区分访客且可使用 agent 的程序应用，需显式确认后才能分享。
	AppShareAgentAckRequired = 31502
	// AppSharePasswordTooShort 分享密码不足 6 个字符。
	AppSharePasswordTooShort = 31503
	// AppShareContentTooLarge 网页应用分享内容超过 1 MiB 上限。
	AppShareContentTooLarge = 31504
	// AppShareContentRequired 开启网页应用分享时必须提供网页内容。
	AppShareContentRequired = 31505
	// AppShareInvalidExpiry 有效期取值不在允许的枚举范围（1d / 7d / 30d / forever）。
	AppShareInvalidExpiry = 31506
	// AppSharePasswordTooLong 分享密码超过 bcrypt 可完整处理的 72 字节上限。
	AppSharePasswordTooLong = 31507
	// AppShareNotAllowed 应用的 shareable 为 false，或在 server 上查不到它可以分享。
	AppShareNotAllowed = 31508
)

// 插件与市场来源工作区写通道 31600~31699
const (
	// PluginKeyExists 同账号下已存在相同标识（key）的存活插件。
	PluginKeyExists = 31600
	// PluginVersionConflict 插件在编辑期间已被其他端更新（expected_version 不匹配）。
	PluginVersionConflict = 31601
	// PluginSourceExists 同账号下已存在相同地址与分支的市场来源。
	PluginSourceExists = 31602

	// 31603~31609 是插件预览、安装与更新的失败原因，编号由 pkg/syncwire 定。

	// PluginSourceRefused 来源不是不含账号信息的 HTTPS，或指向本机、内网与云元数据。
	PluginSourceRefused = syncwire.CodePluginSourceRefused
	// PluginSourceUnavailable 取不到来源：连不上、超时、需要凭据或指定版本不存在。
	PluginSourceUnavailable = syncwire.CodePluginSourceUnavailable
	// PluginSourceTooLarge 下载或解压后超过上限。
	PluginSourceTooLarge = syncwire.CodePluginSourceTooLarge
	// PluginChecksumMismatch 压缩包与给出的校验值不符。
	PluginChecksumMismatch = syncwire.CodePluginChecksumMismatch
	// PluginManifestInvalid 清单不合法、文件缺失、路径越界或界面文件超限。
	PluginManifestInvalid = syncwire.CodePluginManifestInvalid
	// PluginPreviewStale 来源与预览时不同，需要重新预览。
	PluginPreviewStale = syncwire.CodePluginPreviewStale
	// PluginStorageFull 账号的界面文件合计超过上限。
	PluginStorageFull = syncwire.CodePluginStorageFull
)

// 自动化 31700~31799（规格 2026-12-10-automation「触发收件箱」「Webhook」）
const (
	// AutomationInboxFull 这条自动化的收件箱已经排满（执行设备长时间离线或取走得太慢），
	// 不再接受新事件。已排队的一条都不丢；界面据此提示稍后再试。
	AutomationInboxFull = 31700
	// AutomationWebhookUnavailable 这个部署此刻发不出 Webhook 地址：没配公网地址
	// （server.public_url），或没装加密密钥（地址要封存 token 才存得下）。两种原因
	// 对用户是同一件事——换个别的地方部署、或让管理员补配置。
	AutomationWebhookUnavailable = 31701
	// AutomationWebhookDisabled 这条自动化没开「Webhook」触发：地址只在它开着的时候
	// 存在，开之前不生成。
	AutomationWebhookDisabled = 31702
	// AutomationWebhookSecretTooLong 签名密钥超过 256 字节。就地拒绝而不是截断——截断
	// 过的密钥只会让每一个请求都对不上。
	AutomationWebhookSecretTooLong = 31703
	// 以下是一条自动化定义被拒的具体原因。web 控制台据此把错误落到对应字段；ctl 把
	// 同一句话按 agrctl 请求的语言印给用户。消息里从不出现同步标识或设备指纹。
	AutomationNameRequired = 31704
	// AutomationNameDuplicated 名称在账号内已被另一条自动化占用。
	AutomationNameDuplicated = 31705
	// AutomationAgentRequired 定义没有选择 Agent。
	AutomationAgentRequired = 31706
	// AutomationAgentNotFound 这次写入提到的 Agent 不在账号里或已删除。
	AutomationAgentNotFound = 31707
	// AutomationPromptRequired 定义没有提示词。
	AutomationPromptRequired = 31708
	// AutomationExecutionDeviceRequired 定义没有执行设备：账号里必须指名一台桌面端。
	AutomationExecutionDeviceRequired = 31709
	// AutomationExecutionDeviceInvalid 执行设备不是这个账号里在用的桌面端。
	AutomationExecutionDeviceInvalid = 31710
	// AutomationInvalidSchedule cron 不是 5 段表达式，或永远不会到点。
	AutomationInvalidSchedule = 31711
	// AutomationInvalidTimezone 定时时区无法加载。
	AutomationInvalidTimezone = 31712
	// AutomationInvalidInterpreter 数据源解释器不在共享 allowlist 里。
	AutomationInvalidInterpreter = 31713
	// AutomationScriptRequired 数据源开着但没有脚本。
	AutomationScriptRequired = 31714
	// AutomationInvalidEnv 环境变量缺键或形状不合法。
	AutomationInvalidEnv = 31715
	// AutomationSecretValueRefused 密钥环境变量带着值：值只能留在执行设备上。参数是键。
	AutomationSecretValueRefused = 31716
	// AutomationSessionDeviceInvalid 会话设备不是这个账号里能跑会话的设备。
	AutomationSessionDeviceInvalid = 31717
	// AutomationProjectNotFound 这次写入提到的项目不在账号里或已删除。
	AutomationProjectNotFound = 31718
	// AutomationEngineProfileNotFound 这次写入提到的引擎配置不在账号里或已删除。
	AutomationEngineProfileNotFound = 31719
	// AutomationProviderNotFound 这次写入提到的供应商不在账号里或已删除。
	AutomationProviderNotFound = 31720
	// AutomationModelNotFound 这次写入提到的模型不在供应商的模型列表里。
	AutomationModelNotFound = 31721
)

// 审阅 31800~31899（与 pkg/syncwire/review 的结构化错误码一一对应）。
//
// 31500 段位归应用分享：它随 #56 先合入 main、编号已经发出，桌面端 server_svc/appshare.go 也按
// 数值认它；审阅码此前没有任何客户端按数值分支，合并时由审阅让位、整体后移到空着的 31800 段。
const (
	// ReviewNothingToReview 没有可审阅的交付物，或源分支与基线分支之间没有新提交。
	ReviewNothingToReview = 31800
	// ReviewNothingNew 请求重审时既无新提交、也无交付物或说明变化。
	ReviewNothingNew = 31801
	// ReviewNeedsContent 提交「需修改」时既没有整体意见、附件，也没有评论或要改的清单项。
	ReviewNeedsContent = 31802
	// ReviewNeedsFixer 提交「需修改」但没有来源会话也没有指定修复 Agent。
	ReviewNeedsFixer = 31803
	// ReviewNotOpen 审阅已合并或已关闭，不再接受该操作。
	ReviewNotOpen = 31804
	// ReviewNotReviewer 操作者不是该审阅指定的审阅者。
	ReviewNotReviewer = 31805
	// ReviewNotApproved 审阅尚未通过，不能记录合并。
	ReviewNotApproved = 31806
	// ReviewSourceMoved 源分支头提交已变化，与通过时的提交不一致。
	ReviewSourceMoved = 31807
	// ReviewWrongStatus 当前审阅状态不允许执行该操作。
	ReviewWrongStatus = 31808
	// ReviewAmbiguousID 短标识命中了多条审阅。
	ReviewAmbiguousID = 31809
	// ReviewNotFound 审阅、对话串、评论或清单项不存在（或不属于当前账号）。
	ReviewNotFound = 31810
	// ReviewThreadNotDraft 仅草稿对话串支持编辑或删除。
	ReviewThreadNotDraft = 31811
	// ReviewThreadIsDraft 仅已发布的对话串支持标记已解决或重新打开。
	ReviewThreadIsDraft = 31812
	// ReviewNeedsReason 部分完成或未做的完成清单项缺少原因说明。
	ReviewNeedsReason = 31813
	// ReviewTooMany 附件或完成清单条目数量超过上限。
	ReviewTooMany = 31814
	// ReviewTooLarge 交付说明、评论正文或附件体积超过上限。
	ReviewTooLarge = 31815
	// ReviewMarksNotApproved 存在标为「要改」的完成清单项，不能通过审阅。
	ReviewMarksNotApproved = 31816
	// ReviewStaleRound 审阅已交付新一轮，不能对旧轮次点通过。
	ReviewStaleRound = 31817
	// ReviewHasVerdict 该审阅者已在本轮给出结论，不能移开。
	ReviewHasVerdict = 31818
	// ReviewLastReviewer 至少需要保留一位审阅者。
	ReviewLastReviewer = 31819
	// ReviewNoCode 无代码审阅不支持合并操作。
	ReviewNoCode = 31820
	// ReviewAttachmentMissing 引用的附件在本账号下尚未上传。
	ReviewAttachmentMissing = 31821
	// ReviewCommentCannotWithdraw 仅允许撤回本人发出、仍在排队且不是对话串首条的评论。
	ReviewCommentCannotWithdraw = 31822
)

// 自定义单价 31900~31999（规格 2026-12-22-token-usage「单价」）。
const (
	// ModelPriceInvalid 单价或系列写法不合法，data.errors 指出字段与原因。
	ModelPriceInvalid = 31900
)

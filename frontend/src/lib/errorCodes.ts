/**
 * 后端业务错误码里前端需要分支的那些。
 *
 * 键名刻意与 internal/pkg/code/code.go 的 Go 常量名逐字相同：
 * 守卫测试 src/__tests__/error-code-contract.test.ts 就是拿这些名字去 code.go 里取
 * 显式写出的编号比对的，改名即断链、测试即红。
 *
 * 不要就地裸写数字：编号在 code.go 里虽然是显式写出的，但改一个数字
 * 仍然不会让前端编译不过——它只会把某个失败认成另一个，而这条断言是唯一会红的地方。
 */
export const DEVICE_FLOW_CODES = {
  /** 授权请求已过期。落到 /device/expired（design decision 9）。 */
  DeviceFlowExpiredToken: 30202,
  /** user_code 不存在、拼错或已被消费。就地标红、不跳页（design decision 10）。 */
  DeviceFlowUserCodeInvalid: 30205,
} as const;

/**
 * 通行密钥段位（30600 起）里 `/account` 用得到的那几个：注册两步
 * （begin/finish）与删除会遇到的失败。只声明这几个——登录失败的码在同一段位的
 * 末尾、由下面的 PASSKEY_LOGIN_CODES 单独声明，账号页的注册/管理端点不会返回
 * 那些码；守卫测试只逐条比对本表声明的名字，段位整体变长不会牵连这里。
 */
export const PASSKEY_CODES = {
  /** 该账号的通行密钥数量已达上限（决策 9：超出时明确拒绝）。 */
  PasskeyLimitReached: 30600,
  /** challenge 不存在、已过期，或不属于当前浏览器会话。 */
  PasskeyChallengeInvalid: 30601,
  /** 认证器的回应没通过校验。 */
  PasskeyVerificationFailed: 30602,
  /** 这把认证器已经注册过。 */
  PasskeyAlreadyRegistered: 30603,
  /** 删除时该账号名下没有这把通行密钥。 */
  PasskeyNotFound: 30604,
} as const;

/**
 * 通行密钥段位里**登录**这条路上的失败码。登录页要按它们分支：规格「通行密钥 ·
 * 失败」写明「每一种给各自的错误码与文案，不压成一句「登录失败」」，而后端的
 * 裁决只以信封里那个数字业务码出现——不在这里把码抠出来，前端就只能把所有
 * 非取消的失败并成一条。
 *
 * 与 PASSKEY_CODES 分两张表，是因为两条路径回得出的码不一样：注册 / 管理那几个
 * 端点回不出 origin、凭证反查、计数器回退这三种。两张表都由
 * `__tests__/error-code-contract.test.ts` 逐条对回 code.go，谁都漂移不了。
 * PasskeyChallengeInvalid 在两张表里都有，因为注册与登录的 finish 都会遇到它。
 */
export const PASSKEY_LOGIN_CODES = {
  /** challenge 不存在、已过期，或压根不是本服务发出的。 */
  PasskeyChallengeInvalid: 30601,
  /** 回应里的 origin 不在允许列表里——几乎总是部署配错，不是用户做错了什么。 */
  PasskeyOriginNotAllowed: 30605,
  /** 这把通行密钥不属于任何可用账号（已被删、或者换了一套服务端）。 */
  PasskeyCredentialUnknown: 30606,
  /** 签名计数器回退：认证器可能被克隆了（决策 13）。 */
  PasskeyCounterRollback: 30607,
} as const;

/**
 * 账号段位（30100 起）里登录路径要分支的那个。
 *
 * 账号闸门排在通行密钥登录建立会话之前（规格「账号闸门 · 登录路径」），被封账号
 * 在那条路上拿到的就是 UserBanned；GitHub 那条路由后端重定向成
 * `/login?err=user_banned`，通行密钥这条路没有重定向，只能由前端按码翻。
 */
export const ACCOUNT_CODES = {
  /** 账号已被封禁。 */
  UserBanned: 30101,
} as const;

/**
 * 管理后台段位（31400 起）里账号动作与模型资料要分支的那几个。
 *
 * 账号动作的拒绝服务端只给业务码，界面上写的原因由前端按码翻：对自己 / 别的管理员 /
 * 最后一位管理员 / 已封禁的目标 / 确认邮箱不符。封禁、解封、设为与取消管理员、
 * 删除账号都会回它们（`internal/service/admin_svc`）。
 */
export const ADMIN_CODES = {
  /** 不能对自己执行会锁死自己的操作。 */
  AdminSelf: 31403,
  /** 不能直接动另一个管理员：先取消他的管理员身份。 */
  AdminTarget: 31404,
  /** 要撤销的是最后一位管理员：至少保留一位。 */
  AdminLastAdmin: 31405,
  /** 已封禁的账号不能设为管理员：先解封。 */
  AdminBannedTarget: 31406,
  /** 删除账号时带的确认邮箱与该账号的邮箱不一致。 */
  AdminConfirmMismatch: 31407,
  /** 模型资料的表单不合法，data.errors 逐字段给原因。 */
  AdminModelInvalid: 31410,
  /** 要添加的模型或系列已存在，data.name 是已有的那一项。 */
  AdminModelExists: 31411,
  /** 同一项同一天已有价格，改用「更正」。 */
  AdminModelPriceExists: 31412,
  /** 这一项刚被别人改过，刷新再改。 */
  AdminModelConflict: 31413,
} as const;

/**
 * 自动化段位（31700 起）里网页控制台要按码处置的那几个（规格 2026-12-10-automation）。
 *
 * 定义被拒的 31704–31721 每一条都落到编辑器的一个字段上（见 `lib/automations.ts`
 * 的 `FIELD_BY_ERROR_CODE`）；31700 与 31701 不是字段错误，它们是「这次触发没送出去」
 * 与「这个部署发不出地址」——页面级提示。名称与 code.go 的 Go 常量逐字相同，
 * `__tests__/error-code-contract.test.ts` 拿名字对回显式编号。
 */
export const AUTOMATION_CODES = {
  /** 这条自动化的收件箱排满了：执行设备太久没来取。 */
  AutomationInboxFull: 31700,
  /** 这个部署发不出 Webhook 地址（没配公网地址或没装加密密钥）。 */
  AutomationWebhookUnavailable: 31701,
  AutomationWebhookDisabled: 31702,
  AutomationWebhookSecretTooLong: 31703,
  AutomationNameRequired: 31704,
  AutomationNameDuplicated: 31705,
  AutomationAgentRequired: 31706,
  AutomationAgentNotFound: 31707,
  AutomationPromptRequired: 31708,
  AutomationExecutionDeviceRequired: 31709,
  AutomationExecutionDeviceInvalid: 31710,
  AutomationInvalidSchedule: 31711,
  AutomationInvalidTimezone: 31712,
  AutomationInvalidInterpreter: 31713,
  AutomationScriptRequired: 31714,
  AutomationInvalidEnv: 31715,
  AutomationSecretValueRefused: 31716,
  AutomationSessionDeviceInvalid: 31717,
  AutomationProjectNotFound: 31718,
  AutomationEngineProfileNotFound: 31719,
  AutomationProviderNotFound: 31720,
  AutomationModelNotFound: 31721,
} as const;

/**
 * `describeFailure` 按码分类的那几个（规格 2026-11-05-ux-polish W5）。
 *
 * 散在两个段位里：通用段位（30000 起）的未登录 / 无权限，中继段位（30400 起）的
 * 「那台设备不在线 / 不在册」。分类只认这几个数字，其余业务码一律归 unknown，由
 * 调用方的事实句兜住——不把服务端那句恒为中文的 msg 摆到界面上。
 */
export const FAILURE_CODES = {
  /** 会话缺失或已失效。 */
  Unauthorized: 30004,
  /** 已登录，但这件事不归这个账号做。 */
  Forbidden: 30005,
  /** 中继找不到那台设备（不在册）。 */
  RelayDaemonNotFound: 30400,
  /** 那台设备此刻不在线。 */
  RelayDaemonOffline: 30401,
} as const;

/**
 * 应用分享管理段位（31500 起）的业务码，供分享弹窗与端口适配层分支。
 */
export const APP_SHARE_CODES = {
  /** 服务端未配置应用域名（port_forward_domain）。 */
  AppShareDomainNotConfigured: 31500,
  /** 分享不存在或不属于当前账号。 */
  AppShareNotFound: 31501,
  /** 未声明区分访客且可使用 agent 的程序应用需先确认风险。 */
  AppShareAgentAckRequired: 31502,
  /** 分享密码不足 6 位。 */
  AppSharePasswordTooShort: 31503,
  /** 网页应用分享内容超过 1 MiB 上限。 */
  AppShareContentTooLarge: 31504,
  /** 开启网页应用分享时必须提供网页内容。 */
  AppShareContentRequired: 31505,
  /** 有效期取值非法。 */
  AppShareInvalidExpiry: 31506,
  /** 分享密码超过 72 字节上限。 */
  AppSharePasswordTooLong: 31507,
  /** 应用自己声明不允许分享。 */
  AppShareNotAllowed: 31508,
} as const;

/**
 * 插件与市场来源工作区写通道（31600 起）的冲突业务码。
 */
export const PLUGIN_CODES = {
  /** 同账号下已存在同标识（key）的存活插件。 */
  PluginKeyExists: 31600,
  /** 编辑期间已被其他端更新（修订版本冲突）。 */
  PluginVersionConflict: 31601,
  /** 同账号下已添加过相同的市场来源。 */
  PluginSourceExists: 31602,
} as const;

/**
 * 服务端插件预览、安装与更新端点（`/v1/plugins/*`）的业务失败码（31603–31609）。
 *
 * 权威编号定义在 `pkg/syncwire/plugin_ui.go`，`internal/pkg/code/code.go` 通过常量引用转发。
 * 界面按码展示本地化原因，绝不透出服务端原始 `msg`。
 */
export const PLUGIN_UI_CODES = {
  /** 来源地址不被接受：不是不含账号信息的 HTTPS，或指向本机、内网与云元数据。 */
  PluginSourceRefused: 31603,
  /** 服务端取不到来源：连不上、超时、需要凭据或指定版本不存在。 */
  PluginSourceUnavailable: 31604,
  /** 下载或解压后超过体积或文件数上限。 */
  PluginSourceTooLarge: 31605,
  /** 压缩包与市场给出的校验值不符。 */
  PluginChecksumMismatch: 31606,
  /** 清单不合法、文件缺失、路径越界或界面文件超限。 */
  PluginManifestInvalid: 31607,
  /** 来源在预览后已变化，本次未安装，需要重新预览。 */
  PluginPreviewStale: 31608,
  /** 账号的界面文件总大小已达上限。 */
  PluginStorageFull: 31609,
} as const;

export type PluginUICode =
  (typeof PLUGIN_UI_CODES)[keyof typeof PLUGIN_UI_CODES];

/**
 * 自定义单价段位（31900 起）。保存被拒时 data.errors 指出字段与原因（规格
 * 2026-12-22-token-usage「单价」）。
 */
export const MODEL_PRICE_CODES = {
  /** 单价或系列写法不合法。 */
  ModelPriceInvalid: 31900,
} as const;

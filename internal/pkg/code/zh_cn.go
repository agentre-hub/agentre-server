package code

import "github.com/cago-frame/cago/pkg/i18n"

// 中文包同时注册在 "zh-CN" 与 i18n.DefaultLang 两个标签下。
//
// 后者不是冗余：cago 的 i18n.T 在 ctx 没有语言时回落到 i18n.DefaultLang，而那个
// 常量是全小写的 "zh-cn"；只有请求的 Accept-Language 首选标签确切是某个语言包时
// middleware.Language 才放进语言，其余（没带头、浏览器的 en-US 等）错误构造都走
// 那条回落分支。只注册 "zh-CN" 时 langs["zh-cn"] 是 nil map，取回的是零值空串，
// 客户端拿到 {"code":…,"msg":""}——有码无文案。两个标签指向同一份 map，没有副本。
func init() {
	i18n.Register("zh-CN", zhCN)
	i18n.Register(i18n.DefaultLang, zhCN)
}

var zhCN = map[int]string{
	OperationFailed:  "操作失败",
	InvalidParameter: "参数错误",
	NotFound:         "资源不存在",
	ServerError:      "服务器内部错误",
	Unauthorized:     "未登录或会话已失效",
	Forbidden:        "无权访问",

	UserNotFound:        "用户不存在",
	UserBanned:          "用户已被封禁",
	OAuthExchangeFailed: "GitHub OAuth 兑换失败",

	DeviceFlowAuthorizationPending: "等待用户在浏览器中确认授权",
	DeviceFlowSlowDown:             "轮询过于频繁，请降低频率",
	DeviceFlowExpiredToken:         "设备授权已过期，请重新发起 login",
	DeviceFlowAccessDenied:         "用户拒绝授权",
	DeviceFlowInvalidGrant:         "device_code 无效",
	DeviceFlowUserCodeInvalid:      "user_code 格式不正确或不存在",

	DeviceNotFound:            "设备不存在",
	DeviceRevoked:             "设备授权已被撤销",
	RefreshTokenReplay:        "检测到 refresh token 重放，已撤销该设备所有凭证",
	RefreshTokenExpired:       "refresh token 已过期，请重新授权",
	RefreshTokenInvalid:       "refresh token 无效，请重新授权",
	DeviceListFailed:          "拉取设备列表失败",
	DeviceIncompatibleRelease: "该设备运行的发行版与服务器不兼容，无法远程升级；请在那台机器上自己执行 `agentred update`",

	RelayDaemonNotFound: "该账号未登记此 daemon",
	RelayDaemonOffline:  "daemon 当前离线",
	RelayForwardFailed:  "daemon 在线但中转转发失败",

	SyncResyncRequired:     "设备离线过久，请先拉取全量快照再同步",
	SyncAvatarHashMismatch: "头像内容与声明的哈希不符",
	SyncAvatarNotFound:     "头像不存在",
	SyncCursorUnknown:      "服务端不认识该同步游标，请先拉取全量快照",
	SyncVersionMismatch:    "同步版本不一致，两端需要使用同一版本",

	PasskeyLimitReached:       "通行密钥数量已达上限，请先删除一把再添加",
	PasskeyChallengeInvalid:   "本次通行密钥操作已过期，请重新开始",
	PasskeyVerificationFailed: "通行密钥校验未通过",
	PasskeyAlreadyRegistered:  "这把通行密钥已经注册过了",
	PasskeyNotFound:           "通行密钥不存在",
	PasskeyOriginNotAllowed:   "当前站点不在通行密钥登录的允许列表里",
	PasskeyCredentialUnknown:  "这把通行密钥不属于任何可用账号",
	PasskeyCounterRollback:    "通行密钥的签名计数器发生回退，已拒绝本次登录",

	AccountChannelUnavailable: "实时通道暂不可用，已退回定时同步",

	OrgKindNotWritable:            "该类型不支持在网页上创建或修改",
	OrgObjectNotFound:             "对象不存在",
	OrgObjectDeleted:              "该对象已被删除",
	OrgSystemAgentImmutable:       "内置 Agent 不能删除，也不能修改归属",
	OrgProjectParentCycle:         "父项目不能是这个项目自己或它的子项目",
	OrgProjectMemberExists:        "该 Agent 已经是这个项目的成员",
	OrgProjectPathDesktopReadOnly: "桌面端的项目路径不走这条通道",

	SessionImportMachineOffline: "这台机器当前不在线，无法读取它上面的本地会话",
	SessionImportFailed:         "导入本地会话失败",

	CredentialInvalid: "该令牌无效",

	PortForwardLinksUnavailable: "这个部署此刻提供不了端口转发",

	EngineProviderNotFound:      "供应商不存在",
	EngineBuiltinForbidden:      "浏览器不能创建内置引擎配置",
	EngineProfileDeviceNotFound: "所选设备已不在账号内",

	EngineOpenClawGatewayURLRequired:        "请填写 OpenClaw 网关地址",
	EngineOpenClawGatewayURLInvalid:         "OpenClaw 网关地址不是有效的 URL",
	EngineOpenClawGatewayURLScheme:          "OpenClaw 网关地址必须以 ws:// 或 wss:// 开头",
	EngineOpenClawGatewayURLHost:            "OpenClaw 网关地址缺少主机名",
	EngineOpenClawGatewayURLCredentials:     "OpenClaw 网关地址不能包含账号密码、查询参数或片段；令牌请单独设置",
	EngineOpenClawGatewayURLPlaintextRemote: "非本机的 OpenClaw 网关必须使用 wss://，ws:// 只允许本机回环地址",
	EngineOpenClawSessionModeInvalid:        "OpenClaw 会话模式只支持 per-agentre-session",
	EngineOpenClawProviderModelNotAllowed:   "OpenClaw 引擎配置不绑定供应商或模型，模型请在 OpenClaw 里配置",
	EngineOpenClawEnvNotAllowed:             "OpenClaw 引擎配置不支持自定义环境变量",
	EngineOpenClawReasoningEffortNotAllowed: "OpenClaw 引擎配置不支持设置推理强度",
	EngineOpenClawCLISettingsNotAllowed:     "OpenClaw 引擎配置不使用沙箱、审批、权限模式、默认模型或模型路由设置",
	EngineOpenClawForeignConfigNotAllowed:   "OpenClaw 引擎配置不能带 Hermes 或 ACP 的配置",

	EngineProfileNotFound:                  "引擎配置不存在",
	EngineProfileAccountDefaultUndeletable: "账号默认的引擎配置不能删除，请先把别的配置设为默认",

	EngineLeaseDeviceNotAllowed:    "只有 agentred 设备可以申请供应商租约",
	EngineLeaseProviderUnreachable: "这台设备不在该供应商的可连接范围内",
	EngineLeaseNoCredential:        "该供应商没有配置 API key",
	EngineLeaseProviderDisabled:    "该供应商已停用，不能用来开始对话",
	EngineProviderEnabledOnCreate:  "创建供应商时不能直接启用；请先创建供应商、添加模型，然后再启用",

	DispatchEngineProfileRequired: "这个成员没有可用的引擎配置：成员、所在部门与账号都没有设置引擎配置",

	AdminSettingsInvalid: "设置没有通过校验，请按提示逐项修改",

	RegistrationClosed:    "这个服务器暂不开放注册",
	EmailDomainNotAllowed: "这个邮箱不能在这个服务器注册",

	AdminSelf:   "不能对自己的账号执行这个操作",
	AdminTarget: "不能直接操作管理员账号，请先取消管理员",

	AdminLastAdmin:              "至少要保留一位管理员",
	AdminBannedTarget:           "已封禁的账号不能设为管理员",
	AdminConfirmMismatch:        "确认邮箱与这个账号的邮箱不一致",
	AdminCurrentSession:         "不能结束自己正在使用的这条登录",
	AdminDeviceFilterTooWide:    "符合条件的设备太多，请再加上设备类型或版本筛选",
	AdminModelInvalid:           "有些内容填得不对，请检查标出的地方",
	AdminModelExists:            "这个模型或系列已经在表里了",
	AdminModelPriceExists:       "这一天已经有价格了，请改用「更正」",
	AdminModelConflict:          "这一项刚被别人改过，请刷新后再改",
	AppShareDomainNotConfigured: "服务端未配置应用域名，暂时无法开启分享",
	AppShareNotFound:            "分享不存在",
	AppShareAgentAckRequired:    "请先确认访客的操作可能会调用 agent 后再开启分享",
	AppSharePasswordTooShort:    "分享密码至少需要 6 位",
	AppShareContentTooLarge:     "网页应用分享内容不能超过 1 MiB",
	AppShareContentRequired:     "开启网页应用分享时必须提供网页内容",
	AppShareInvalidExpiry:       "分享有效期不合法，请选择 1 天、7 天、30 天或一直有效",
	AppSharePasswordTooLong:     "分享密码不能超过 72 字节",
	AppShareNotAllowed:          "这个应用不允许分享",

	PluginKeyExists:       "已安装同标识的插件，请先卸载已有的那个",
	PluginVersionConflict: "插件配置已在其他设备更新，请刷新后重试",
	PluginSourceExists:    "已添加过相同的市场来源",

	PluginSourceRefused:     "来源必须是不含账号信息的公网 HTTPS 地址",
	PluginSourceUnavailable: "暂时取不到插件来源，请确认地址与版本后重试",
	PluginSourceTooLarge:    "插件超过大小或文件数上限",
	PluginChecksumMismatch:  "下载到的插件与校验值不符",
	PluginManifestInvalid:   "插件清单或文件不符合要求",
	PluginPreviewStale:      "插件来源在确认前已变化，请重新查看后再安装",
	PluginStorageFull:       "账号的插件界面文件已达到容量上限",

	AutomationInboxFull: "这条自动化排队中的触发太多，请稍后再试",

	AutomationWebhookUnavailable:   "这个部署此刻提供不了 Webhook 地址",
	AutomationWebhookDisabled:      "先打开「Webhook」触发，才会生成地址",
	AutomationWebhookSecretTooLong: "签名密钥最多 256 字节",

	AutomationNameRequired:            "自动化名称不能为空",
	AutomationNameDuplicated:          "自动化名称已被另一条自动化使用",
	AutomationAgentRequired:           "请选择自动化调用的 Agent",
	AutomationAgentNotFound:           "选择的 Agent 不在这个账号里",
	AutomationPromptRequired:          "提示词不能为空",
	AutomationExecutionDeviceRequired: "自动化需要一台执行设备：请指定这个账号里的一台桌面端",
	AutomationExecutionDeviceInvalid:  "执行设备必须是这个账号里正在使用的桌面端",
	AutomationInvalidSchedule:         "定时表达式无效，或永远不会到点",
	AutomationInvalidTimezone:         "时区无法识别",
	AutomationInvalidInterpreter:      "不支持这个数据源解释器",
	AutomationScriptRequired:          "开启数据源后必须填写脚本",
	AutomationInvalidEnv:              "环境变量必须是有键的列表",
	AutomationSecretValueRefused:      "密钥环境变量 %s 带了值；密钥值只能在这条自动化的执行设备（Agentre 桌面端）上设置，永远不会到达服务器",
	AutomationSessionDeviceInvalid:    "会话设备必须是这个账号里正在使用的桌面端或 agentred",
	AutomationProjectNotFound:         "选择的项目不在这个账号里",
	AutomationEngineProfileNotFound:   "选择的引擎配置不在这个账号里",
	AutomationProviderNotFound:        "选择的供应商不在这个账号里",
	AutomationModelNotFound:           "选择的模型不在这个供应商的模型列表里",

	ReviewNothingToReview:       "没有可审阅的交付物或新提交",
	ReviewNothingNew:            "自上一轮以来没有新的改动",
	ReviewNeedsContent:          "提交「需修改」需要填写整体意见、附件、评论或标为「要改」的清单项",
	ReviewNeedsFixer:            "该审阅没有来源会话，请先指定一个修复 Agent",
	ReviewNotOpen:               "该审阅已结束，不能再修改",
	ReviewNotReviewer:           "当前操作者不是该审阅指定的审阅者",
	ReviewNotApproved:           "审阅尚未通过，不能合并",
	ReviewSourceMoved:           "源分支已更新，与通过时的提交不一致",
	ReviewWrongStatus:           "当前审阅状态不允许此操作",
	ReviewAmbiguousID:           "该短标识匹配到多条审阅，请使用更长的标识",
	ReviewNotFound:              "审阅不存在",
	ReviewThreadNotDraft:        "只有未提交的草稿对话串可以编辑或删除",
	ReviewThreadIsDraft:         "草稿对话串在提交前不能标记已解决",
	ReviewNeedsReason:           "部分完成或未做的清单项必须填写原因",
	ReviewTooMany:               "附件或清单条目数量超过上限",
	ReviewTooLarge:              "内容或附件体积超过上限",
	ReviewMarksNotApproved:      "仍有标为「要改」的完成清单项，不能通过审阅",
	ReviewStaleRound:            "审阅已交付新一轮，请先查看最新改动再决定是否通过",
	ReviewHasVerdict:            "该审阅者已在本轮给出结论，不能移开",
	ReviewLastReviewer:          "至少需要保留一位审阅者",
	ReviewNoCode:                "无代码审阅没有可合并的分支",
	ReviewAttachmentMissing:     "附件「%s」尚未上传",
	ReviewCommentCannotWithdraw: "该评论不能撤回",

	ModelPriceInvalid: "这个单价不能保存，请检查标出的字段",
}

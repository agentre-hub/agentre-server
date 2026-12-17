// Package runtimesettings 定义管理后台可改的全部运行设置：每一项的缺省值、取值范围、
// 每个分节的 JSON 形状，以及一个进程内持有人（其它包每次使用时读它）。
//
// 这些值不再从配置文件读（规格 2026-12-03 决策 8）：数据库里没存过的项取 Defaults，
// 存过的由设置服务装进持有人，所有副本在 10 秒内看到同一份（决策 9）。
package runtimesettings

import "time"

// 分节名。它们是设置接口里的 section 取值，也是审计日志里的对象名。
const (
	SectionRegistration = "registration"
	SectionAuth         = "auth"
	SectionRateLimit    = "rate_limit"
	SectionNetwork      = "network"
	SectionRelease      = "release"
	SectionGit          = "git"
)

// RateLimit 是每项限流配额（每分钟）。
type RateLimit struct {
	AuthorizePerIP            int64
	GithubAuthorizePerIP      int64
	GithubCallbackPerIP       int64
	PasskeyRegisterPerIP      int64
	PasskeyRegisterPerAccount int64
	PasskeyLoginPerIP         int64
	IntrospectPerAccount      int64
	EngineLeasePerDevice      int64
	// AutomationHookPerIP / AutomationHookPerToken 是自动化 Webhook 公开入口的两道配额：
	// 按来源 IP（未知 token 只能靠它挡）与按 token 的摘要（一条地址被刷爆的判据）。
	AutomationHookPerIP    int64
	AutomationHookPerToken int64
}

// Values 是一整套运行设置。**其中的切片只读**：从 Current 取回后不要 append、不要改元素。
type Values struct {
	RegistrationOpen    bool
	AllowedEmailDomains []string
	SessionTTL          time.Duration
	AccessTTL           time.Duration
	RefreshTTL          time.Duration
	DeviceCodeTTL       time.Duration
	PollInterval        time.Duration
	PasskeyMax          int
	RateLimit           RateLimit
	TrustedProxies      []string
	PortForwardDomain   string
	ReleaseEnabled      bool
	ReleaseBaseURL      string
	ReleaseCacheTTL     time.Duration
	GitQuotaBytes       int64
}

// 缺省值。它们只在库里没存过这一项时生效：配置文件里没有对应的键（规格 2026-12-03
// 「配置文件」），部署者改了也不会有任何效果。
const (
	// 网页登录有效期：14 天。
	defaultSessionTTL = 14 * 24 * time.Hour
	// 设备访问令牌有效期：2 小时。
	defaultAccessTTL = 2 * time.Hour
	// 设备刷新令牌有效期：30 天。
	defaultRefreshTTL = 30 * 24 * time.Hour
	// 设备授权码（整条设备流）有效期：10 分钟。
	defaultDeviceCodeTTL = 10 * time.Minute
	// 设备流轮询间隔：5 秒。
	defaultPollInterval = 5 * time.Second
	// 每账号通行密钥上限：10。
	defaultPasskeyMax = 10
	// 版本检查的缓存时长：1 小时。
	defaultReleaseCacheTTL = time.Hour
	// 每账号 git 仓库存储配额：5 GiB。
	defaultGitQuotaBytes = int64(5 * 1024 * 1024 * 1024)
)

// 限流缺省值（每分钟）。
const (
	defaultAuthorizePerIP            = 3
	defaultGithubAuthorizePerIP      = 10
	defaultGithubCallbackPerIP       = 10
	defaultPasskeyRegisterPerIP      = 10
	defaultPasskeyRegisterPerAccount = 10
	defaultPasskeyLoginPerIP         = 10
	// 核验凭据按调用方账号限流：429 会被接收方判成「账号服务不可达」，配额太紧会让
	// 正常握手在高并发下把有效凭据误判成不可达。
	defaultIntrospectPerAccount = 300
	// 租约按已认证的设备限流：够一分钟内重租 60 个供应商，也把偷来的令牌压在平均
	// 每秒一次以内。
	defaultEngineLeasePerDevice = 60
	// Webhook 入口按 token 限流：规格给的缺省是一条地址每分钟 60 次（GitHub 的正常投递
	// 远达不到），超了答 429 让来源退避。
	defaultAutomationHookPerToken = 60
	// Webhook 入口按 IP 限流：同一个出口后面可能是一个组织的很多条地址，配额比按 token
	// 宽一档；它主要挡未知 token 的扫描。
	defaultAutomationHookPerIP = 600
)

// Defaults 是还没存过任何设置时的值：注册开着、名单为空、版本检查关、端口转发不提供。
func Defaults() Values {
	return Values{
		RegistrationOpen: true,
		SessionTTL:       defaultSessionTTL,
		AccessTTL:        defaultAccessTTL,
		RefreshTTL:       defaultRefreshTTL,
		DeviceCodeTTL:    defaultDeviceCodeTTL,
		PollInterval:     defaultPollInterval,
		PasskeyMax:       defaultPasskeyMax,
		RateLimit: RateLimit{
			AuthorizePerIP:            defaultAuthorizePerIP,
			GithubAuthorizePerIP:      defaultGithubAuthorizePerIP,
			GithubCallbackPerIP:       defaultGithubCallbackPerIP,
			PasskeyRegisterPerIP:      defaultPasskeyRegisterPerIP,
			PasskeyRegisterPerAccount: defaultPasskeyRegisterPerAccount,
			PasskeyLoginPerIP:         defaultPasskeyLoginPerIP,
			IntrospectPerAccount:      defaultIntrospectPerAccount,
			EngineLeasePerDevice:      defaultEngineLeasePerDevice,
			AutomationHookPerIP:       defaultAutomationHookPerIP,
			AutomationHookPerToken:    defaultAutomationHookPerToken,
		},
		ReleaseEnabled:  false,
		ReleaseCacheTTL: defaultReleaseCacheTTL,
		GitQuotaBytes:   defaultGitQuotaBytes,
	}
}

// Sections 是全部设置分节，顺序即后台页面上的顺序。
func Sections() []string {
	return []string{
		SectionRegistration,
		SectionAuth,
		SectionRateLimit,
		SectionNetwork,
		SectionRelease,
		SectionGit,
	}
}

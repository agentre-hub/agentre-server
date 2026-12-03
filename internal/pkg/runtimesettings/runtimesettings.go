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
}

// 缺省值。搬家之前它们写在 internal/bootstrap/cago.go 的 LoadServerConfig 里（本包建好之后
// 由设置服务接线，接线点在后面的任务）；下面的注释记的是每一项的原位置。
const (
	// 网页登录有效期（Session.TTL，14 天）。
	defaultSessionTTL = 14 * 24 * time.Hour
	// 设备访问令牌有效期（Token.AccessTTL，2 小时）。
	defaultAccessTTL = 2 * time.Hour
	// 设备刷新令牌有效期（Token.RefreshTTL，30 天）。
	defaultRefreshTTL = 30 * 24 * time.Hour
	// 设备授权码（整条设备流）有效期（DeviceFlow.FlowTTL，10 分钟）。
	defaultDeviceCodeTTL = 10 * time.Minute
	// 设备流轮询间隔（DeviceFlow.PollInterval，5 秒）。
	defaultPollInterval = 5 * time.Second
	// 每账号通行密钥上限（passkey_svc.DefaultMaxPerAccount，10）。
	defaultPasskeyMax = 10
	// 版本检查的缓存时长（release_svc.DefaultCacheTTL，1 小时）。
	defaultReleaseCacheTTL = time.Hour
)

// 限流缺省值（RLConfig 的 init 段）。
const (
	defaultAuthorizePerIP            = 3
	defaultGithubAuthorizePerIP      = 10
	defaultGithubCallbackPerIP       = 10
	defaultPasskeyRegisterPerIP      = 10
	defaultPasskeyRegisterPerAccount = 10
	defaultPasskeyLoginPerIP         = 10
	defaultIntrospectPerAccount      = 300
	defaultEngineLeasePerDevice      = 60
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
		},
		ReleaseEnabled:  false,
		ReleaseCacheTTL: defaultReleaseCacheTTL,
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
	}
}

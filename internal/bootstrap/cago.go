// Package bootstrap 集中处理 agentre-server 的启动期组装：
//   - 从 env 注入敏感字段（cago 配置源不支持 env override）
//   - 注册 GitHub OAuth client
//   - 初始化 auth_svc / device_svc 默认实例
package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"

	"github.com/cago-frame/cago/configs"
	"github.com/cago-frame/cago/database/redis"

	"github.com/agentre-hub/agentre-server/internal/api/auth"
	"github.com/agentre-hub/agentre-server/internal/controller/portforward_ctr"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/credstore"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/portforward_link_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/engine_svc"
	"github.com/agentre-hub/agentre-server/internal/service/mirror_svc"
	"github.com/agentre-hub/agentre-server/internal/service/oauth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/passkey_svc"
	"github.com/agentre-hub/agentre-server/internal/service/portforward_svc"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
	"github.com/agentre-hub/agentre-server/internal/service/release_svc"
	"github.com/agentre-hub/agentre-server/internal/service/saved_session_svc"
	"github.com/agentre-hub/agentre-server/internal/service/sessionimport_svc"
	"github.com/agentre-hub/agentre-server/internal/service/sync_svc"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
)

type ServerConfig struct {
	PublicURL string `yaml:"public_url"`
	// InsecureCookies 由 PublicURL 的 scheme 推出，不从配置读（没有 yaml tag）：
	// 「要不要给 cookie 带 Secure」和「浏览器用什么协议访问到我」是同一个事实。
	InsecureCookies bool
	Session         SessionConfig     `yaml:"session"`
	DeviceFlow      DFConfig          `yaml:"device_flow"`
	Token           TokenConfig       `yaml:"token"`
	OAuth           OAuthConfig       `yaml:"oauth"`
	RateLimit       RLConfig          `yaml:"rate_limit"`
	AccountGate     AccountGateConfig `yaml:"account_gate"`
	WebAuthn        WebAuthnConfig    `yaml:"webauthn"`
	Release         ReleaseConfig     `yaml:"release"`
	// PortForward 是端口转发子域链接的配置（spec 2026-09-21-port-forward-subdomain
	// 「地址与路由」）。
	PortForward PortForwardConfig `yaml:"port_forward"`
	// TrustedProxies 是「这些地址转发过来的 X-Forwarded-For 才算数」的名单，取 IP
	// 或 CIDR。**缺省空 = 谁都不信**，来源 IP 一律取实际连上来的那一端
	// （RemoteAddr）。
	//
	// 它没有一个放之四海的正确值，只有部署拓扑知道：直接对外（compose 把 8443 映到
	// 宿主）时空着才对；反代 / ingress 后面则必须填那一跳，否则所有按 IP 的限流会把
	// 整个世界归到反代那一个 IP 上。而 gin 的缺省正好是反面 —— 它信任全部代理，于是
	// 请求方自己填的 XFF 就成了来源 IP，按 IP 的配额换个头就能重开一桶
	// （internal/api/trustedproxy_test.go）。
	TrustedProxies []string `yaml:"trusted_proxies"`
	// ProviderKeyEncryptionKey 是供应商 API key 落库前的加密密钥（规格 2026-11-25
	// 「凭据 › server」）：标准 base64 编码的 32 字节（`openssl rand -base64 32`），
	// env 覆盖 AGENTRE_SERVER_PROVIDER_KEY_ENCRYPTION_KEY。它只在配置里，不进数据库。
	//
	// LoadServerConfig 把它与旧密钥解析进 ProviderKeys 之后清空原文，不让密钥原文跟着
	// 配置结构四处传。取值不成形（不是 base64、不是 32 字节），或只配了旧密钥时，启动
	// 即失败。
	//
	// **没配不阻止启动**：没有任何 key 要加解密的部署用不着它。但库里已有密文时，启动
	// 检查（engine_svc.EnsureProviderKeys）会让启动失败；写入一把非空 key 时那次请求报
	// providerkey.ErrNotConfigured，从不退回明文存储。**配上之后不能丢**，换密钥按
	// ProviderKeyEncryptionOldKeys 轮换。
	ProviderKeyEncryptionKey string `yaml:"provider_key_encryption_key"`
	// ProviderKeyEncryptionOldKeys 是换密钥时留下的旧密钥（规格 2026-11-30
	// 「加密密钥」）：一把或几把，逗号分隔，格式同上，env 覆盖
	// AGENTRE_SERVER_PROVIDER_KEY_ENCRYPTION_OLD_KEYS。只用来解密；启动时旧密钥加密的
	// 内容会换成当前密钥，日志提示可以移除之后才能从这里去掉。
	//
	// 是一个字符串而不是列表：把单个值写给列表字段时，yaml 的报错会带出它开头的几个
	// 字符，而那条报错会进启动失败的日志。
	ProviderKeyEncryptionOldKeys string `yaml:"provider_key_encryption_old_keys"`
	// ProviderKeys 由上面两项解析而来，不从配置读（没有 yaml tag）；没配密钥时为 nil。
	ProviderKeys *providerkey.Cipher
}

// ReleaseConfig 是控制台「最新发布是多少」这条链路的配置（规格
// 2026-09-03-client-upgrade-guidance 决策 12）：拉哪、多久缓存一次、要不要拉。
type ReleaseConfig struct {
	// Enabled 关闭时定时任务不发出任何上游请求，端点恒回「不知道」——内网部署的
	// 浏览器（这里其实是服务端自己）未必连得到默认的上游。
	Enabled bool `yaml:"enabled"`
	// BaseURL 是上游发布信息的地址，空则退回 release_svc.DefaultBaseURL（GitHub
	// releases/latest API）。内网部署把它指到自己的镜像，形状需与该 API 一致
	// （decision 12：「内网部署可以指向自己的镜像」）。
	BaseURL string `yaml:"base_url"`
	// CacheTTL 是缓存值在 Redis 里的存活时间。拉取持续失败时，过期让端点从「上一次
	// 的旧值」自然退回「不知道」。
	CacheTTL time.Duration `yaml:"cache_ttl"`
}

// PortForwardConfig 决定这个部署要不要提供端口转发子域（spec「地址与路由」的
// 「配置」一节）。
type PortForwardConfig struct {
	// BaseDomain 是转发域：生产是 fw.agentrehub.com，dev 是
	// fw.agentre.docker.local。**空串 = 这个部署不提供端口转发**——不是留空回落到
	// 某个缺省值，转发子域没有一个放之四海都对的默认值，只有部署拓扑知道。控制台
	// 打开映射时据此报「这个部署此刻提供不了端口转发」。
	BaseDomain string `yaml:"base_domain"`
}

// WebAuthnConfig 是通行密钥的 Relying Party 配置。
//
// RPID 与 Origins 缺省由 PublicURL 推导，但**必须能被配置覆盖**（决策 15）：开发态
// 前端在 5174、后端在 8443，浏览器给出的 origin 与 PublicURL 不是一个东西；e2e 又是
// 另一组端口。只按 PublicURL 推一个 origin，本地与 e2e 的 origin 校验必然过不去。
type WebAuthnConfig struct {
	// RPID 是 Relying Party ID，取有效域名（不带 scheme、不带端口）。
	RPID string `yaml:"rp_id"`
	// RPName 是认证器与密码管理器界面上显示的服务名。
	RPName string `yaml:"rp_name"`
	// Origins 是允许的完整 origin 列表（scheme://host[:port]）。
	Origins []string `yaml:"origins"`
	// MaxPerAccount 是每账号的通行密钥数量上限。
	MaxPerAccount int `yaml:"max_per_account"`
}

// AccountGateConfig 是账号闸门的配置。CacheTTL 就是「改库封禁后多久在所有入口失效」
// 的可观察上界：判定结论按它缓存在 Redis 里。
type AccountGateConfig struct {
	CacheTTL time.Duration `yaml:"cache_ttl"`
}

type SessionConfig struct {
	TTL time.Duration `yaml:"ttl"`
}

type DFConfig struct {
	// FlowTTL 是整条设备流记录的寿命：user_code 与 device_code 共用同一个
	// expires_at，它同时就是回给客户端的 RFC 8628 expires_in。
	FlowTTL      time.Duration `yaml:"device_flow_ttl"`
	PollInterval time.Duration `yaml:"poll_interval"`
}

// TokenConfig 是不透明设备令牌的有效期配置（server.token；不透明凭据不靠密钥验签，
// 见规格 2026-09-11-opaque-credentials-auto-direct）。键名之前是 server.jwt，随密钥
// 一并删除的那次改名（task 13）：残留的旧 server.jwt 段会被 mapstructure.Decode 当成
// 未知字段静默忽略，不会顶替这里的缺省值，也不会让启动失败。
type TokenConfig struct {
	AccessTTL  time.Duration `yaml:"access_ttl"`
	RefreshTTL time.Duration `yaml:"refresh_ttl"`
}

type OAuthConfig struct {
	Github GithubOAuthConfig `yaml:"github"`
}

type GithubOAuthConfig struct {
	ClientID     string `yaml:"client_id"`
	ClientSecret string `yaml:"client_secret"`
}

type RLConfig struct {
	AuthorizePerIPPerMin       int64 `yaml:"authorize_per_ip_per_min"`
	GithubAuthorizePerIPPerMin int64 `yaml:"github_authorize_per_ip_per_min"`
	GithubCallbackPerIPPerMin  int64 `yaml:"github_callback_per_ip_per_min"`
	// 通行密钥注册的 begin 端点：按 IP 与按账号各限一道。按 IP 挡匿名刷，按账号挡
	// 「同一个账号换出口接着刷」——注册要求已登录，光靠 IP 拦不住。
	PasskeyRegisterBeginPerIPPerMin      int64 `yaml:"passkey_register_begin_per_ip_per_min"`
	PasskeyRegisterBeginPerAccountPerMin int64 `yaml:"passkey_register_begin_per_account_per_min"`
	// 通行密钥登录的 begin 端点：只按 IP，因为此刻还没有账号可言（登录不要求任何
	// 标识）。计数前缀与注册那道分开——共用一个计数器的话，一次登录洪水会把注册
	// 一起锁死。
	PasskeyLoginBeginPerIPPerMin int64 `yaml:"passkey_login_begin_per_ip_per_min"`
	// CredentialsIntrospectPerAccountPerMin：/v1/credentials/introspect 按**调用方
	// 账号**限流（规格 2026-09-11，S5）。调用方已经出示了自己的设备 access token，
	// 按 IP 挡不住同账号从多个出口打；这道必须排在 DeviceJWT 之后，用的是它放进
	// 上下文的账号。
	CredentialsIntrospectPerAccountPerMin int64 `yaml:"credentials_introspect_per_account_per_min"`
	// EngineLeasePerDevicePerMin：/v1/engine/leases 按**已认证的设备**限流，换令牌不重置，
	// 同账号的几台设备各算各的。agentred 按供应商缓存租约，用同一供应商的会话共用一份，
	// 所以用量只跟供应商个数走：一份 30 分钟、剩三分之一才续；重连后全部丢掉、按需重租，
	// 60/分钟够一分钟内重租 60 个供应商，也把偷来的令牌压在平均每秒一次以内。
	EngineLeasePerDevicePerMin int64 `yaml:"engine_lease_per_device_per_min"`
}

// LoadServerConfig 从 cfg 取 server.* + env 覆盖，返回最终配置。
func LoadServerConfig(ctx context.Context, cfg *configs.Config) *ServerConfig {
	out := &ServerConfig{}
	if err := cfg.Scan(ctx, "server", out); err != nil {
		log.Fatalf("scan server config: %v", err)
	}
	setIfPresent("AGENTRE_SERVER_PUBLIC_URL", &out.PublicURL)
	setIfPresent("AGENTRE_SERVER_OAUTH_GITHUB_CLIENT_ID", &out.OAuth.Github.ClientID)
	setIfPresent("AGENTRE_SERVER_OAUTH_GITHUB_CLIENT_SECRET", &out.OAuth.Github.ClientSecret)
	setListIfPresent("AGENTRE_SERVER_TRUSTED_PROXIES", &out.TrustedProxies)
	setIfPresent("AGENTRE_SERVER_PROVIDER_KEY_ENCRYPTION_KEY", &out.ProviderKeyEncryptionKey)
	setIfPresent("AGENTRE_SERVER_PROVIDER_KEY_ENCRYPTION_OLD_KEYS", &out.ProviderKeyEncryptionOldKeys)
	keys, err := providerkey.ParseKey(out.ProviderKeyEncryptionKey, strings.Split(out.ProviderKeyEncryptionOldKeys, ",")...)
	if err != nil {
		// 错误里不带取值本身。
		log.Fatalf("server.provider_key_encryption_key, server.provider_key_encryption_old_keys: %v", err)
	}
	out.ProviderKeys, out.ProviderKeyEncryptionKey, out.ProviderKeyEncryptionOldKeys = keys, "", ""
	if out.Session.TTL == 0 {
		out.Session.TTL = 14 * 24 * time.Hour
	}
	if out.DeviceFlow.FlowTTL == 0 {
		out.DeviceFlow.FlowTTL = 10 * time.Minute
	}
	if out.DeviceFlow.PollInterval == 0 {
		out.DeviceFlow.PollInterval = 5 * time.Second
	}
	if out.Token.AccessTTL == 0 {
		// 这个值同时决定 refresh token 的**轮换频率**：客户端在过期前
		// defaultRefreshMargin 续期，而每次续期都轮换一次 refresh token。取 15m 时
		// 是每 13 分钟换一次身份，任何快照 / 还原 / 并发实例都会踩到「盘上那一份已
		// 经作废」；取 2h 后降到每 118 分钟一次。代价是被盗 access token 的存活窗口
		// 变长，由设备撤销即时生效兜底。
		out.Token.AccessTTL = 2 * time.Hour
	}
	if out.Token.RefreshTTL == 0 {
		out.Token.RefreshTTL = 30 * 24 * time.Hour
	}
	if out.RateLimit.AuthorizePerIPPerMin == 0 {
		out.RateLimit.AuthorizePerIPPerMin = 3
	}
	if out.RateLimit.GithubAuthorizePerIPPerMin == 0 {
		out.RateLimit.GithubAuthorizePerIPPerMin = 10
	}
	if out.RateLimit.GithubCallbackPerIPPerMin == 0 {
		out.RateLimit.GithubCallbackPerIPPerMin = 10
	}
	if out.RateLimit.PasskeyRegisterBeginPerIPPerMin == 0 {
		out.RateLimit.PasskeyRegisterBeginPerIPPerMin = 10
	}
	if out.RateLimit.PasskeyRegisterBeginPerAccountPerMin == 0 {
		out.RateLimit.PasskeyRegisterBeginPerAccountPerMin = 10
	}
	if out.RateLimit.PasskeyLoginBeginPerIPPerMin == 0 {
		out.RateLimit.PasskeyLoginBeginPerIPPerMin = 10
	}
	if out.RateLimit.CredentialsIntrospectPerAccountPerMin == 0 {
		out.RateLimit.CredentialsIntrospectPerAccountPerMin = 300
	}
	if out.RateLimit.EngineLeasePerDevicePerMin == 0 {
		out.RateLimit.EngineLeasePerDevicePerMin = 60
	}
	if out.AccountGate.CacheTTL <= 0 {
		out.AccountGate.CacheTTL = user_svc.DefaultGateCacheTTL
	}
	if out.Release.CacheTTL <= 0 {
		out.Release.CacheTTL = release_svc.DefaultCacheTTL
	}
	out.InsecureCookies = insecureCookies(out.PublicURL)
	applyWebAuthnDefaults(out)
	return out
}

// insecureCookies 判断会话 cookie 该不该去掉 Secure，判据只有一个：浏览器用什么协议
// 访问到这台服务，也就是 PublicURL 的 scheme。
//
// 只认显式的 http。PublicURL 空或不是个 http(s) 地址时按带 Secure 处理：那种部署已经
// 不知道自己是谁了，此时发出裸 cookie 是把一个配置错误升级成一次凭据泄露；带着
// Secure 则会当场表现为「登录不生效」，看得见、也改得动。
func insecureCookies(publicURL string) bool {
	parsed, err := url.Parse(publicURL)
	if err != nil {
		return false
	}
	return parsed.Scheme == "http"
}

// ConsoleOrigins 是写请求来源校验（middleware.CSRF 缺 Sec-Fetch-Site 时退回的 Origin
// 判据）认的那份名单：控制台自己的 origin（PublicURL 的 scheme://host）加上已配置的
// origins（webauthn.origins，开发态与 e2e 的前端端口），去重、自己的在前（规格
// 2026-09-21-port-forward-subdomain「控制台加固」）。是并集而不是二选一：配了
// origins 不能把控制台自己挤出名单。
func (c *ServerConfig) ConsoleOrigins() []string {
	var origins []string
	if public, err := url.Parse(c.PublicURL); err == nil && public.Scheme != "" && public.Host != "" {
		origins = append(origins, public.Scheme+"://"+public.Host)
	}
	for _, origin := range c.WebAuthn.Origins {
		if !slices.Contains(origins, origin) {
			origins = append(origins, origin)
		}
	}
	return origins
}

// applyWebAuthnDefaults 把没配的 WebAuthn 项按 PublicURL 补齐。
//
// 推导失败（PublicURL 空或不是个 URL）时留空：passkey_svc 会在构造时判出 RP 配置
// 不成立并让相关端点如实报错，而不是拿一个猜出来的 RP ID 去签发一批将来验不过的凭证。
func applyWebAuthnDefaults(out *ServerConfig) {
	public, err := url.Parse(out.PublicURL)
	if err != nil {
		public = &url.URL{}
	}
	if out.WebAuthn.RPID == "" {
		out.WebAuthn.RPID = public.Hostname()
	}
	if out.WebAuthn.RPName == "" {
		out.WebAuthn.RPName = "Agentre"
	}
	if len(out.WebAuthn.Origins) == 0 && public.Scheme != "" && public.Host != "" {
		out.WebAuthn.Origins = []string{public.Scheme + "://" + public.Host}
	}
	if out.WebAuthn.MaxPerAccount <= 0 {
		out.WebAuthn.MaxPerAccount = passkey_svc.DefaultMaxPerAccount
	}
}

func setIfPresent(env string, dst *string) {
	if v := os.Getenv(env); v != "" {
		*dst = v
	}
}

// setListIfPresent 是 setIfPresent 的名单版：逗号分隔，覆盖整份而不是追加。
//
// compose 那条部署路径上配置文件是仓库里挂进去的，能按部署改的只有 AGENTRE_SERVER_*
// 这一层，所以名单型的配置项也得有一格。空项丢掉：末尾一个逗号不该变成一个空字符串
// 条目，那会让 gin 的 SetTrustedProxies 报错、进而让启动失败。
func setListIfPresent(env string, dst *[]string) {
	v := os.Getenv(env)
	if v == "" {
		return
	}
	out := make([]string, 0, strings.Count(v, ",")+1)
	for _, item := range strings.Split(v, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	*dst = out
}

// RegisterDefaults 初始化 service 默认单例（OAuth、auth、device）。
func RegisterDefaults(cfg *ServerConfig) {
	oauth_svc.SetDefaultGithub(oauth_svc.NewGithub(oauth_svc.GithubConfig{
		ClientID: cfg.OAuth.Github.ClientID, ClientSecret: cfg.OAuth.Github.ClientSecret,
		CallbackPath: auth.GithubCallbackPath, PublicURL: cfg.PublicURL,
	}))

	// 供应商 key 的加解密（sync_svc 与 engine_svc）读的都是这一份；没配密钥时装 nil，
	// 用到的那一刻报 providerkey.ErrNotConfigured。必须装在启动检查
	// （engine_svc.EnsureProviderKeys）之前，次序由 cmd/server/startup_order_test.go 守着。
	providerkey.SetDefault(cfg.ProviderKeys)

	store := session.New(redis.Default(), int(cfg.Session.TTL/time.Second))
	authSvc := auth_svc.New(redis.Default(), store)
	// https 下会话 cookie 换成 __Host- 前缀（session.HostCookieName），是
	// InsecureCookies 的反面——同一个「浏览器用什么协议访问到我」的事实决定要不要
	// 带 Secure，也决定发哪个名字。
	authSvc.SetSecureCookies(!cfg.InsecureCookies)
	auth_svc.SetDefault(authSvc)

	// 账号闸门：session / device JWT / relay 三条鉴权路径与中继心跳共用的那一处判定。
	// 没有它，四条路径会退回「凭据有效就放行」，改库封禁只挡得住新的登录。
	user_svc.SetGate(user_svc.NewGate(redis.Default(), cfg.AccountGate.CacheTTL))

	// 通行密钥：challenge 存 Redis（决策 14），begin 与 finish 因此可以落在不同副本上。
	passkey_svc.SetDefault(passkey_svc.New(redis.Default(), passkey_svc.Config{
		RPID:          cfg.WebAuthn.RPID,
		RPDisplayName: cfg.WebAuthn.RPName,
		Origins:       cfg.WebAuthn.Origins,
		MaxPerAccount: cfg.WebAuthn.MaxPerAccount,
	}))

	device_svc.SetDefault(device_svc.New(device_svc.Config{
		FlowTTL:         cfg.DeviceFlow.FlowTTL,
		PollInterval:    cfg.DeviceFlow.PollInterval,
		AccessTTL:       cfg.Token.AccessTTL,
		RefreshTTL:      cfg.Token.RefreshTTL,
		VerificationURI: fmt.Sprintf("%s/device", strings.TrimRight(cfg.PublicURL, "/")),
	}))

	// 端口转发子域链接（spec 2026-09-21-port-forward-subdomain「地址与路由」）：
	// **总是**装配，即便 BaseDomain 是空串——没配的部署仍然需要这份实例存在，
	// 只是 Link 恒回「此刻提供不了端口转发」，这样 router.go 就不必再对它做一次
	// PortForward 那种「未装配即 nil」的额外判空。
	portforward_svc.SetDefaultLinks(portforward_svc.NewLinks(
		portforward_svc.LinkConfig{BaseDomain: cfg.PortForward.BaseDomain, PublicURL: cfg.PublicURL},
		portforward_link_repo.Link(),
	))
	// 转发登录（spec「转发登录」）：授权码与转发会话都在 Redis；转发会话依附控制台
	// 会话，存活判据就是上面那份会话存储。寿命上限取控制台会话的 TTL——每次使用都还要
	// 过「控制台会话还在」这一关，这个值只是兜底。
	portforward_svc.SetDefaultForwardAuth(portforward_svc.NewForwardAuth(redis.Default(), store, cfg.Session.TTL))

	// 控制台的 latest 来源（决策 12）：Enabled=false 时 Pull 与 Latest 都恒回
	// 「不关心/不知道」，装配与否不影响这一点——这里始终装配，只是配置决定它会不会
	// 真的发出请求。
	release_svc.SetDefault(release_svc.New(
		release_svc.Config{Enabled: cfg.Release.Enabled, CacheTTL: cfg.Release.CacheTTL},
		release_svc.NewGithubUpstream(cfg.Release.BaseURL),
		redis.Default(),
	))

	hostname, err := os.Hostname()
	if err != nil {
		hostname = "unknown-host"
	}
	relayConfig := relay_svc.Config{
		InstanceID: fmt.Sprintf("%s-%d-%d", hostname, os.Getpid(), time.Now().UnixNano()),
		OnlineTTL:  30 * time.Second,
	}
	relay_svc.SetDefault(relay_svc.New(
		relayConfig, device_repo.Device(), agent_session_repo.Save(), redis.Default(),
		relay_svc.NewRedisForwarder(relayConfig, redis.Default()),
	))
	// 总览页「当前生效」那一档要问 daemon 是否在线；workspace_svc 只依赖窄接口
	// DaemonOnlineChecker（ISP），relay_svc.Default() 结构性满足它。
	workspace_svc.SetOnlineChecker(relay_svc.Default())

	// 账号级实时通道：只需要 Redis。它不寻址到实例（广播是一对多的 Pub/Sub），
	// 因此不像中继那样要一个进程内唯一的 InstanceID。
	accountchan_svc.SetDefault(accountchan_svc.New(redis.Default()))

	// sync_objects 直写通道（orgwrite）提交之后的那一次广播接到账号通道上。orgwrite 是
	// 更底层的共用写入，不得 import service 包，出口因此由组合根装进来。
	orgwrite.SetBroadcaster(accountchan_svc.BroadcastBestEffort)

	// 上行这一侧要的两件别处的服务行为：接口在 sync_svc 里声明（消费侧），实现在各自的
	// 域里。漏接一个都不会静默：租约判定与清除项目默认设备在没有实现时当场 panic。
	sync_svc.SetLeaseRevoker(providerLeaseRevoker{})
	sync_svc.SetProjectDefaultDeviceClearer(projectDefaultClearer{})

	registerSessionMirror(relayConfig.InstanceID, cfg.PublicURL)
}

// registerSessionMirror 把账号会话镜像的三根线接上（规格
// 2026-08-18-server-session-mirror）：本进程那份常驻、保存 / 删除这一侧的两个消费侧
// 接口，以及撤销设备时的连带清理。
//
// 常驻的三个依赖都从这里注入（DIP）：中继取 relay_svc.Default()、凭据取短效凭据存储
// （与浏览器中继票据同一份，类型各自定死）、Redis 取 redis.Default()。InstanceID 与
// relay_svc 共用同一个「一进程一份」的值——它是租约里的持有者标识，两个副本共用一个
// 值会让彼此的续期都成功，同一台机器因此被跟两遍。
func registerSessionMirror(instanceID, publicURL string) {
	supervisor := mirror_svc.NewSupervisor(
		mirror_svc.Config{InstanceID: instanceID}, relay_svc.Default(), credstore.New(redis.Default()), redis.Default())
	mirror_svc.SetDefault(supervisor)
	sessions := mirror_svc.NewSessions(supervisor)
	saved_session_svc.SetSessionMirror(sessionMirror{sessions: sessions})
	saved_session_svc.SetMachineSessionDeleter(machineSessionDeleter{sessions: sessions})
	// 导入本地会话（规格 2026-08-26）：两根线同样接在这里。「够到那台机器」的实现
	// 在 mirror_svc（它才知道怎么拨中继），「把导出来的会话收进账号」的实现在
	// saved_session_svc（它才是保存名单的主人）；sessionimport_svc 两边都不 import。
	sessionimport_svc.SetDefault(sessionimport_svc.New(
		machineImports{imports: mirror_svc.NewImports(supervisor)},
		saved_session_svc.Default(),
	))
	// 工作区多端同步 R14 / R18 + 会话镜像决策 7：撤销一台设备时的三件连带清理分属
	// 两个域，device_svc 只认那个窄接口，由这里拼齐。
	device_svc.SetDeviceDataPurger(revokePurger{sync: sync_svc.Default(), mirror: sessions})
	// 控制台的端口转发（规格 2026-09-09-console-port-forward-host）：连接池自成一个
	// 域，只从这份常驻上借「拨一条专用连接」这一件事。它刻意不要 Redis 租约（决策 3），
	// 与上面那份常驻的排他性不变量正相反，所以不住在 mirror_svc 里。
	//
	// 结构上满足窄接口即可，两个 service 谁都不 import 谁；这里是唯一同时认识两边的
	// 地方，也就是组合根该干的活。
	//
	// 失败页的措辞由控制器交给池（规格 2026-09-09-console-forward-failure-pages
	// 决策 3）：共享代理判出「是哪一件事」，控制台用自己的话把它说出来。这里是唯一
	// 同时认识「池」与「控制台文案」的地方——池不得反向 import 控制器。
	portforward_svc.SetDefault(portforward_svc.New(portforward_svc.Config{
		RenderFailure: portforward_ctr.NewFailureRenderer(publicURL),
	}, supervisor))
}

// 端口转发的拨号面由那份常驻提供：签凭据、走中继、握手，它全都已经会了。**结构上**
// 满足，不靠任何一侧 import 另一侧——这条断言是它唯一的守卫。
var _ portforward_svc.MachineDialer = (*mirror_svc.Supervisor)(nil)

// sessionMirror / machineSessionDeleter 把 saved_session_svc 的保存 / 删除接到 mirror_svc 上。
// 接口在消费侧（saved_session_svc）声明、实现在 mirror_svc，两个 service 谁都不 import 谁；
// 这里是唯一同时认识两边的地方，也就是组合根该干的活。
type sessionMirror struct{ sessions *mirror_svc.Sessions }

func (m sessionMirror) Begin(ctx context.Context, ref saved_session_svc.SessionRef) error {
	// 开始镜像要连的是**承载它的机器**。
	return m.sessions.Begin(ctx, ref.UserID, ref.MachineFingerprint, ref.ConversationID)
}

func (m sessionMirror) Purge(ctx context.Context, ref saved_session_svc.SessionRef) error {
	// 摘连接要认得那台机器（承载它的那一台），清库按的是 conversation_id ——
	// 四张镜像表就是照它存的。
	return m.sessions.Purge(ctx, ref.UserID, ref.MachineFingerprint, ref.ConversationID)
}

type machineSessionDeleter struct{ sessions *mirror_svc.Sessions }

// DeleteOnMachine 把传输层失败翻译成 saved_session_svc 的业务判据。
func (d machineSessionDeleter) DeleteOnMachine(ctx context.Context, ref saved_session_svc.SessionRef) error {
	// 拨的是承载它的那台机器。
	err := d.sessions.DeleteOnMachine(ctx, ref.UserID, ref.MachineFingerprint, ref.ConversationID)
	switch {
	case errors.Is(err, mirror_svc.ErrMachineOffline):
		return saved_session_svc.ErrMachineOffline
	case isMethodNotFound(err):
		return fmt.Errorf("%w: %v", saved_session_svc.ErrMachineProtocolViolation, err)
	default:
		return err
	}
}

// machineImports 把 sessionimport_svc 的消费侧接口接到 mirror_svc 的实现上。
// 接口在消费侧声明、实现在自己的域里，这里是唯一同时认识两边的地方。
type machineImports struct{ imports *mirror_svc.Imports }

// WithPeer 只翻译机器离线；协议方法缺失作为普通协议错误原样上交。
func (m machineImports) WithPeer(
	ctx context.Context, userID int64, fingerprint string,
	fn func(context.Context, sessionimport_svc.TranscriptImportPeer) error,
) error {
	err := m.imports.WithPeer(ctx, userID, fingerprint,
		func(ctx context.Context, peer mirror_svc.TranscriptImportPeer) error {
			return fn(ctx, peer)
		})
	switch {
	case errors.Is(err, mirror_svc.ErrMachineOffline):
		return sessionimport_svc.ErrMachineOffline
	default:
		return err
	}
}

func isMethodNotFound(err error) bool {
	var wireErr *rpcerror.Error
	return errors.As(err, &wireErr) && wireErr.Code == rpcerror.CodeMethodNotFound
}

// providerLeaseRevoker 把 engine_svc.ProviderLeaseRevocation 接到 sync_svc 的窄接口上：
// 判据只有一份，控制台写路径与设备上行因此不可能各自判出不同的结论。
type providerLeaseRevoker struct{}

func (providerLeaseRevoker) ProviderLeaseRevocation(
	before, after *syncwire.LLMProviderPayload,
) ([]string, bool) {
	return engine_svc.ProviderLeaseRevocation(before, after)
}

// projectDefaultClearer 把 workspace_svc 的「清除项目默认设备」接到 sync_svc 的窄接口上：
// 上行把某个项目的路径删掉时，默认设备不能还是那台机器，这一步必须与那次写入同处一个事务。
type projectDefaultClearer struct{}

func (projectDefaultClearer) ClearProjectDefaultDevice(
	ctx context.Context, userID int64, fingerprint string, projects []*sync_entity.SyncObject,
) (int64, error) {
	return workspace_svc.ClearProjectDefaultDevice(ctx, userID, fingerprint, projects)
}

// revokePurger 是撤销一台设备时那几件连带清理的合体：本机路径清单与账号级同步对象
// 在 sync_svc，挂在这台机器上、此后永远执行不了的会话删除待办在 mirror_svc。
type revokePurger struct {
	sync   sync_svc.SyncSvc
	mirror *mirror_svc.Sessions
}

func (p revokePurger) PurgeDeviceLocalPaths(ctx context.Context, deviceID int64) error {
	return p.sync.PurgeDeviceLocalPaths(ctx, deviceID)
}

func (p revokePurger) PurgeDeviceSyncObjects(ctx context.Context, userID int64, fingerprint string) error {
	return p.sync.PurgeDeviceSyncObjects(ctx, userID, fingerprint)
}

func (p revokePurger) PurgeDeviceDeleteTodos(ctx context.Context, userID int64, fingerprint string) error {
	return p.mirror.PurgeMachineDeleteTodos(ctx, userID, fingerprint)
}

var (
	_ saved_session_svc.SessionMirror         = sessionMirror{}
	_ saved_session_svc.MachineSessionDeleter = machineSessionDeleter{}
	_ device_svc.DeviceDataPurger             = revokePurger{}
	_ sync_svc.LeaseRevoker                   = providerLeaseRevoker{}
	_ sync_svc.ProjectDefaultDeviceClearer    = projectDefaultClearer{}
)

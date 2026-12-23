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
	"strconv"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/cago-frame/cago/configs"
	"github.com/cago-frame/cago/database/redis"

	"github.com/agentre-hub/agentre-server/internal/api/auth"
	"github.com/agentre-hub/agentre-server/internal/controller/portforward_ctr"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/credstore"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/app_share_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/portforward_link_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	"github.com/agentre-hub/agentre-server/internal/service/app_share_svc"
	"github.com/agentre-hub/agentre-server/internal/service/attachment_svc"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/engine_svc"
	"github.com/agentre-hub/agentre-server/internal/service/git_repo_svc"
	"github.com/agentre-hub/agentre-server/internal/service/market_svc"
	"github.com/agentre-hub/agentre-server/internal/service/mirror_svc"
	"github.com/agentre-hub/agentre-server/internal/service/oauth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/passkey_svc"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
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
	// 配置文件里只剩部署前就要知道的几项（规格 2026-12-03「配置文件」）：公开地址、
	// GitHub OAuth、加密密钥，加上可选的通行密钥 RP 覆盖。限流、有效期、可信代理、
	// 端口转发域这些运行设置都在管理后台改，这里没有对应字段。
	PublicURL string `yaml:"public_url"`
	// InsecureCookies 由 PublicURL 的 scheme 推出，不从配置读（没有 yaml tag）：
	// 「要不要给 cookie 带 Secure」和「浏览器用什么协议访问到我」是同一个事实。
	InsecureCookies bool
	OAuth           OAuthConfig    `yaml:"oauth"`
	WebAuthn        WebAuthnConfig `yaml:"webauthn"`
	Market          MarketConfig   `yaml:"market"`
	// EncryptionKey 是 server 的主加密密钥（规格 2026-12-03「加密密钥」）：标准 base64
	// 编码的 32 字节（`openssl rand -base64 32`），env 覆盖
	// AGENTRE_SERVER_ENCRYPTION_KEY。
	//
	// 这里只留配置原文：解析、来源顺序（配置 → data/secret.key → 首次生成）与库里的
	// 校验值只有迁移之后才定得下来，交给 engine_svc.InstallMasterKey 在启动时完成。
	// 它只在配置里，不进数据库；**配上之后不能丢**，换密钥按 EncryptionOldKeys 轮换。
	EncryptionKey string `yaml:"encryption_key"`
	// EncryptionOldKeys 是换主密钥时留下的旧密钥（规格 2026-12-03「加密密钥」）：一把或
	// 几把，逗号分隔，格式同上，env 覆盖 AGENTRE_SERVER_ENCRYPTION_OLD_KEYS。只用来
	// 解密；启动时旧密钥加密的内容会换成当前密钥，日志提示可以移除之后才能从这里去掉。
	//
	// 是一个字符串而不是列表：把单个值写给列表字段时，yaml 的报错会带出它开头的几个
	// 字符，而那条报错会进启动失败的日志。
	EncryptionOldKeys string `yaml:"encryption_old_keys"`
	// Git 是托管裸仓库存储配置（data_dir 缺省 data/git）。
	Git GitConfig `yaml:"git"`
}

// GitConfig 保存 git 托管的静态目录与上游安全配置。
type GitConfig struct {
	DataDir              string `yaml:"data_dir"`
	AllowPrivateUpstream bool   `yaml:"allow_private_upstream"`
}

// MarketConfig 是官方插件市场目录的配置。
type MarketConfig struct {
	OfficialIndexURL string `yaml:"official_index_url"`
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
}

type OAuthConfig struct {
	Github GithubOAuthConfig `yaml:"github"`
}

type GithubOAuthConfig struct {
	ClientID     string `yaml:"client_id"`
	ClientSecret string `yaml:"client_secret"`
}

// movedServerKeys 是已经搬进管理后台的运行设置键（规格 2026-12-03「配置文件」）：
// 它们只看库里存着的设置，配置文件里的值已经没人读了。字段删掉之后 mapstructure
// 会静默忽略这些键，所以只能自己看原始配置才能告诉部署者它们没有生效。
var movedServerKeys = []string{
	"rate_limit",
	"session",
	"token",
	"device_flow",
	"webauthn.max_per_account",
	"release",
	"account_gate",
	"trusted_proxies",
	"port_forward",
}

// warnMovedServerKeys 打一条警告列出配置里仍写着的、已经搬进管理后台的键。
// 启动照常：它们只是没人读的死配置，不是错误。
func warnMovedServerKeys(ctx context.Context, cfg *configs.Config) {
	// 没有 server 段时不能 Scan：文件源会把缺的键连零值写回配置文件。
	ok, err := cfg.Has(ctx, "server")
	if err != nil || !ok {
		return
	}
	raw := map[string]any{}
	if err := cfg.Scan(ctx, "server", &raw); err != nil {
		return
	}
	var found []string
	for _, key := range movedServerKeys {
		name, field, nested := strings.Cut(key, ".")
		value, present := raw[name]
		if !present {
			continue
		}
		if nested {
			child, _ := value.(map[string]any)
			if _, present := child[field]; !present {
				continue
			}
		}
		found = append(found, key)
	}
	if len(found) == 0 {
		return
	}
	log.Printf("warn: server config keys moved to the admin console settings are ignored: %s",
		strings.Join(found, ", "))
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
	setIfPresent("AGENTRE_SERVER_ENCRYPTION_KEY", &out.EncryptionKey)
	setIfPresent("AGENTRE_SERVER_ENCRYPTION_OLD_KEYS", &out.EncryptionOldKeys)
	setIfPresent("AGENTRE_SERVER_GIT_DATA_DIR", &out.Git.DataDir)
	if v, ok := os.LookupEnv("AGENTRE_SERVER_GIT_ALLOW_PRIVATE_UPSTREAM"); ok {
		if parsed, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			out.Git.AllowPrivateUpstream = parsed
		}
	}
	if strings.TrimSpace(out.Git.DataDir) == "" {
		out.Git.DataDir = "data/git"
	}
	setIfPresent("AGENTRE_SERVER_MARKET_OFFICIAL_INDEX_URL", &out.Market.OfficialIndexURL)
	// 运行设置（限流、有效期、可信代理、端口转发域……）只看库里的值；配置里残留的
	// 旧键照常启动，但要告诉部署者它们没有生效。
	warnMovedServerKeys(ctx, cfg)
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
}

func setIfPresent(env string, dst *string) {
	if v := os.Getenv(env); v != "" {
		*dst = v
	}
}

// RegisterDefaults 初始化 service 默认单例（OAuth、auth、device）。
func RegisterDefaults(cfg *ServerConfig) {
	// 自动化运行记录的仓储。它没有启动期配置，装在这里与其余默认单例同批：服务层只经
	// automation_repo.Run() 取它，注册漏了就是一次 nil 解引用，宁可在这里装好。
	automation_repo.RegisterRun(automation_repo.NewRun())
	// 触发收件箱事件的仓储（规格 2026-12-10「触发收件箱」）：与运行记录同一个域、同一个
	// 安装点，服务层只经 automation_repo.Inbox() 取它。
	automation_repo.RegisterInbox(automation_repo.NewInbox())
	// Webhook 地址的仓储（规格 2026-12-10「Webhook」）：同域同安装点。
	automation_repo.RegisterWebhook(automation_repo.NewWebhook())

	oauth_svc.SetDefaultGithub(oauth_svc.NewGithub(oauth_svc.GithubConfig{
		ClientID: cfg.OAuth.Github.ClientID, ClientSecret: cfg.OAuth.Github.ClientSecret,
		CallbackPath: auth.GithubCallbackPath, PublicURL: cfg.PublicURL,
	}))

	store := session.New(redis.Default())
	authSvc := auth_svc.New(redis.Default(), store)
	// https 下会话 cookie 换成 __Host- 前缀（session.HostCookieName），是
	// InsecureCookies 的反面——同一个「浏览器用什么协议访问到我」的事实决定要不要
	// 带 Secure，也决定发哪个名字。
	authSvc.SetSecureCookies(!cfg.InsecureCookies)
	auth_svc.SetDefault(authSvc)

	// 账号闸门：session / device JWT / relay 三条鉴权路径与中继心跳共用的那一处判定。
	// 没有它，四条路径会退回「凭据有效就放行」，改库封禁只挡得住新的登录。缓存时长
	// 是固定常量；封禁/解封会主动清掉那一条结论，不再有 account_gate.cache_ttl 配置。
	user_svc.SetGate(user_svc.NewGate(redis.Default(), user_svc.DefaultGateCacheTTL))

	// 通行密钥：challenge 存 Redis（决策 14），begin 与 finish 因此可以落在不同副本上。
	passkey_svc.SetDefault(passkey_svc.New(redis.Default(), passkey_svc.Config{
		RPID:          cfg.WebAuthn.RPID,
		RPDisplayName: cfg.WebAuthn.RPName,
		Origins:       cfg.WebAuthn.Origins,
	}))

	device_svc.SetDefault(device_svc.New(device_svc.Config{
		VerificationURI: fmt.Sprintf("%s/device", strings.TrimRight(cfg.PublicURL, "/")),
	}))

	// 端口转发子域链接（spec 2026-09-21-port-forward-subdomain「地址与路由」）：
	// **总是**装配，转发域每次使用时从运行设置读——空串即「此刻提供不了端口转发」，
	// 后台改了不用重启。这样 router.go 就不必再对它做一次 PortForward 那种「未装配
	// 即 nil」的额外判空。
	portforward_svc.SetDefaultLinks(portforward_svc.NewLinks(
		portforward_svc.LinkConfig{PublicURL: cfg.PublicURL},
		portforward_link_repo.Link(),
	))
	// 转发登录（spec「转发登录」）：授权码与转发会话都在 Redis；转发会话依附控制台
	// 会话，存活判据就是上面那份会话存储。寿命上限取换出那一刻生效的网页登录有效期
	// ——每次使用都还要过「控制台会话还在」这一关，这个值只是兜底。
	portforward_svc.SetDefaultForwardAuth(portforward_svc.NewForwardAuth(redis.Default(), store))

	// 应用分享：管理与匿名访问（密码锁定、限流、访客令牌都在 Redis）。
	app_share_svc.SetDefault(app_share_svc.New(
		app_share_svc.Config{PublicURL: cfg.PublicURL},
		app_share_repo.Share(),
		redis.Default(),
	))

	// 控制台的 latest 来源（决策 12）：开关、来源地址、缓存时长都是运行设置（规格
	// 2026-12-03「设置」的版本检查三行），Pull 与 Latest 每次都现读，后台改完不用
	// 重启。这里只装配「共享缓存 + 默认上游」这两样不随设置变的东西。
	release_svc.SetDefault(release_svc.New(release_svc.NewGithubUpstream(), redis.Default()))
	git_repo_svc.SetDefault(git_repo_svc.New(git_repo_svc.Config{
		DataDir:              cfg.Git.DataDir,
		PublicURL:            cfg.PublicURL,
		AllowPrivateUpstream: cfg.Git.AllowPrivateUpstream,
		Redis:                redis.Default(),
	}))
	attachment_svc.SetDefault(attachment_svc.New(attachment_svc.Config{
		DataDir: attachment_svc.DataDirFromGitDir(cfg.Git.DataDir),
	}))
	plugin_ui_svc.SetDefault(plugin_ui_svc.New(plugin_ui_svc.Config{
		DataDir: plugin_ui_svc.DataDirFromGitDir(cfg.Git.DataDir),
	}))
	user_svc.SetBundledPluginEnsurer(plugin_ui_svc.Default())
	market_svc.SetDefault(market_svc.New(
		market_svc.Config{
			OfficialIndexURL: cfg.Market.OfficialIndexURL,
			SourceFetcher:    plugin_ui_svc.DefaultIndexFetcher(),
		},
		market_svc.NewHTTPUpstream(),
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
	// 远程运行的应答要报执行设备在不在线（规格 2026-12-10「触发收件箱」）：automation_svc
	// 只依赖窄接口 OnlineChecker，relay_svc 结构性满足它。
	automation_svc.SetOnlineChecker(relay_svc.Default())
	// Webhook 地址由公网地址拼出来（规格 2026-12-10「Webhook」）：地址前缀跟着
	// server.public_url 走，加密密钥每次使用时从已经校验过的那套主密钥上派生（装配这一
	// 步跑在 InstallMasterKey 之前，那时还没有密钥）。
	automation_svc.SetWebhookConfig(automation_svc.WebhookConfig{PublicURL: cfg.PublicURL})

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

// DeleteOnMachine 把「联系不上」翻译成 saved_session_svc 的业务判据；其余错误原样上交，
// 由调用方按普通失败留一条待办 —— 两端版本必须完全相同，对端回「方法不存在」不是旧版本，
// 而是这一次没删成。
func (d machineSessionDeleter) DeleteOnMachine(ctx context.Context, ref saved_session_svc.SessionRef) error {
	// 拨的是承载它的那台机器。
	err := d.sessions.DeleteOnMachine(ctx, ref.UserID, ref.MachineFingerprint, ref.ConversationID)
	if errors.Is(err, mirror_svc.ErrMachineOffline) {
		return saved_session_svc.ErrMachineOffline
	}
	return err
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

func (p revokePurger) PurgeDeviceAppShares(ctx context.Context, userID int64, fingerprint string) error {
	if s := app_share_svc.Default(); s != nil {
		return s.PurgeDeviceShares(ctx, userID, fingerprint)
	}
	return nil
}

var (
	_ saved_session_svc.SessionMirror         = sessionMirror{}
	_ saved_session_svc.MachineSessionDeleter = machineSessionDeleter{}
	_ device_svc.DeviceDataPurger             = revokePurger{}
	_ sync_svc.LeaseRevoker                   = providerLeaseRevoker{}
	_ sync_svc.ProjectDefaultDeviceClearer    = projectDefaultClearer{}
)

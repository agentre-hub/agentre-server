package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/server/mux"
	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"

	"github.com/agentre-hub/agentre-server/internal/api/modelprice"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/controller/accountchan_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/agent_session_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/appshare_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/attachment_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/auth_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/automation_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/credentials_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/ctl_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/device_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/engine_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/git_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/healthz_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/market_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/model_catalog_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/model_price_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/passkey_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/personal_token_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/plugin_ui_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/portforward_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/relay_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/relay_ctr/relayws"
	"github.com/agentre-hub/agentre-server/internal/controller/release_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/review_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/saved_session_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/sessionimport_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/stats_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/sync_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/usage_ctr"
	"github.com/agentre-hub/agentre-server/internal/controller/workspace_ctr"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/personal_token_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/credstore"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	"github.com/agentre-hub/agentre-server/internal/service/app_share_svc"
	"github.com/agentre-hub/agentre-server/internal/service/attachment_svc"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/ctl_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/git_repo_svc"
	"github.com/agentre-hub/agentre-server/internal/service/personal_token_svc"
	"github.com/agentre-hub/agentre-server/internal/service/portforward_svc"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
	"github.com/agentre-hub/agentre-server/internal/service/review_svc"
)

// RouterDeps 由 main.go 注入。
type RouterDeps struct {
	Cfg   *bootstrap.ServerConfig
	Relay relay_svc.RelaySvc
	// AccountChan 留给测试注入自己那份实时通道实现：两个副本要各带一份，
	// 而 accountchan_svc.Default() 一个进程只有一个。为空时取默认单例。
	// 它没有自己的端点，账号信号走中继客户端连接的保留通道（决策 13）。
	AccountChan accountchan_svc.AccountChanSvc
	// MachineUpgrader 是控制台一键升级够到那台机器的实现。留给测试注入自己那份；
	// 为空时控制器落到本进程那份常驻镜像（mirror_svc.Default()）。
	MachineUpgrader device_ctr.MachineUpgrader
	// PortForward 是这个副本手里那份端口转发连接池。留给测试注入自己那份；为空时
	// 取 portforward_svc.Default()——它未装配时是 nil，意思是「这个部署没有端口
	// 转发」，路由层据此答「此刻没有这条能力」，而不是去拨一个不存在的中继。
	PortForward portforward_ctr.Forwarder
	// PortForwardLinks 是端口转发子域前缀的分配器（spec「地址与路由」的「分配
	// 前缀」）。留给测试注入自己那份；为空时取 portforward_svc.DefaultLinks()——
	// 与 PortForward 上面那份约定同形，只是这一份不会是 nil（转发域为空的部署也
	// 部署仍然装配它，只是 Link 恒回「此刻提供不了端口转发」）。
	PortForwardLinks portforward_ctr.LinkAllocator
	// PortForwardPrefixes 按前缀反查链接、拼转发地址（转发子域的 Host 分发与
	// authorize 用）。留给测试注入；为空时取 portforward_svc.DefaultLinks()。
	PortForwardPrefixes portforward_ctr.PrefixResolver
	// PortForwardAuth 是转发登录（一次性授权码与转发会话，spec「转发登录」）。留给
	// 测试注入；为空时取 portforward_svc.DefaultForwardAuth()。
	PortForwardAuth portforward_ctr.ForwardSessions
	// AppShares / PublicShares 是应用分享的管理服务与匿名访问入口；为空时取 app_share_svc.Default()。
	AppShares    appshare_ctr.ShareService
	PublicShares portforward_ctr.ShareAccess
	// Redis 是鉴权中间件要用的那台：中继票据「只连一次」的认领记号从它派生。
	// 留给测试注入自己那台；为空时取全局默认单例（与上面两项同一约定）。
	Redis *goredis.Client
	// Bearer 是鉴权中间件解析设备 access token 的那一个解析方。留给测试注入自己那份；
	// 为空时取 device_svc.Default()（按摘要查 MySQL），与上面几项同一约定。
	Bearer middleware.BearerResolver
	// Ctl 是 agrctl 资源接口的执行者。留给测试注入；为空时每次请求取 ctl_svc.Default()。
	Ctl ctl_svc.CtlSvc
	// PersonalTokens 是个人 token 的管理与解析。留给测试注入；为空时取
	// personal_token_svc.Default()。
	PersonalTokens personal_token_svc.PersonalTokenSvc
	// Git 是托管 git 仓库服务。留给测试注入；为空时取 git_repo_svc.Default()。
	Git git_repo_svc.GitRepoSvc
	// Attachment 是审阅附件服务。留给测试注入；为空时取 attachment_svc.Default()。
	Attachment attachment_svc.AttachmentSvc
	// Review 是控制台审阅服务。留给测试注入；为空时取 review_svc.Default()。
	Review review_svc.ReviewSvc

	// drainer 由 Router 在装配时填上：进程收到停止信号时,用它把这个副本手里的
	// 长连接逐条礼貌关掉(见 DrainRelays)。
	//
	// 控制器是在 Router 里现造的,main 拿不到它们;而 RouterDeps 本来就是 main
	// 持有的那个指针,把把手挂回它身上比给 Router 加一个返回值省事,也不必让
	// main 去认识 relay_ctr。
	drainer relayws.Drainer
}

// DrainRelays 优雅下线:把这个副本手里的中继 websocket 逐条礼貌关掉
// (1001 Going Away),交回一共关了几条。
//
// 为什么必须有这一步。这些是长连接,读循环阻塞在 ReadMessage 上永远不返回,于是:
//   - 什么都不做直接退出 → 对端读到 1006,与网线被拔分不开,只能按网络抖动退避;
//     而这一次它本该立刻重连、并落到另一个还活着的副本上;
//   - mux 的 Shutdown 会等 handler 返回 → 没有这一步,进程会一直卡在停止那一步,
//     直到宽限期结束被 SIGKILL,连接照样是硬断的。
//
// 幂等:排空过的连接已经从登记表里摘掉,重复调用交回 0。
func (r *RouterDeps) DrainRelays() int {
	if r.drainer == nil {
		return 0
	}
	return r.drainer.Drain()
}

// Router 构造完整路由树。
func (r *RouterDeps) Router(ctx context.Context, root *mux.Router) error {
	// 转发子域的 Host 分发必须是整棵树上**第一个**装上的东西（spec「按 Host 分发」）：
	// gin 在注册路由时把当下的全局中间件拼进那条路由的处理链，Use 之后注册的每一条
	// 控制台路由、以及 SPA 兜底（NoRoute，Use 会重建它的处理链）都先经过它；转发
	// Host 上的请求在这里整条处理完并 Abort，轮不到 SessionAuth、CSRF 或 SPA。
	//
	// 结尾斜杠的 301 同理必须关掉：gin 在匹配路由时（早于任何中间件）就对「差一个结尾
	// 斜杠就能命中」的路径答 301，转发 Host 上应用自己的 /v1/auth/me/ 因此永远到不了
	// Host 分发，而 301 还会被浏览器永久缓存。控制台一侧没有依赖它的地方：未命中的
	// /v1/* 本来就答 404（internal/web），/fw 由下面显式的那条接住。
	//
	// cago 在回调之前注册的 /health 与 metric 组件的 /metrics 不在这条链上：那两条
	// 路由的处理链在本回调之前就定下了，转发 Host 上照样由它们作答（被转发应用自己的
	// 这两个路径因此到不了，与 /__agentre/ 同一类已知代价）。
	portForwardHost := r.portForwardHost()
	engine := root.IRouter.(*gin.Engine)
	// 来源 IP 只有 ginctx.ClientIP 一个判定，它每次请求按运行设置里的可信代理名单
	// 决定要不要采信 X-Forwarded-For。gin 自己那套装配期信任是反面缺省（信任全部
	// 代理，于是 XFF 说谁就是谁），这里显式关掉：留着它只会让两处各说各话。
	engine.ForwardedByClientIP = false
	if err := engine.SetTrustedProxies(nil); err != nil {
		return fmt.Errorf("configure engine: %w", err)
	}
	engine.RedirectTrailingSlash = false
	// 公开 Webhook 入口的路径里带着凭证 token，而 cago 的请求日志在本回调之前就装上了，
	// 进链的第一时间就把 URL.Path 记进 path 字段。所以这一段必须在它**之前**——普通
	// 的 Use 只会追加在它后面，日志里的 token 已经写下去了。
	middleware.InstallBeforeRequestLog(engine,
		middleware.RedactPathToken(automation_entity.WebhookPathPrefix))
	engine.Use(portForwardHost.Dispatch)
	// 错误消息的语言（agrctl 点名 en）：同样装在路由注册之前，每条路由的处理链都带上它。
	engine.Use(middleware.Language())

	g := root.Group("/")
	// 写请求来源校验的名单（spec 2026-09-21「控制台加固」）：控制台自己的 origin 加已
	// 配置的 origins，CSRF 与 SessionOrDeviceAuth 的 cookie 分支共用这一份。
	consoleOrigins := r.Cfg.ConsoleOrigins()

	healthzCtr := healthz_ctr.NewHealthz()
	authCtr := auth_ctr.NewAuth(r.Cfg.InsecureCookies)
	deviceCtr := device_ctr.NewDevice()
	if r.MachineUpgrader != nil {
		deviceCtr.SetMachineUpgrader(r.MachineUpgrader)
	}
	relaySvc := r.Relay
	if relaySvc == nil {
		relaySvc = relay_svc.Default()
	}
	accountChan := r.AccountChan
	if accountChan == nil {
		accountChan = accountchan_svc.Default()
	}
	// 设备 access token 的解析方只在这里取一次，交给下面三个接受 Bearer 的中间件。
	// device_svc 未装配时 Default() 是 nil 接口，转成 BearerResolver 仍是 nil，中间件
	// 据此一律 401。
	bearer := r.Bearer
	if bearer == nil {
		bearer = device_svc.Default()
	}
	// 中继客户端入口认两种凭据：设备 access token 仍交给上面那个解析方，浏览器票据由
	// auth_svc 从短效凭据存储解析。票据「只连一次」的认领记号在这里造一份——这是本层唯一
	// 认识「Redis 是哪一台」的地方，中间件自己只认拿到的对象。
	redisClient := r.Redis
	if redisClient == nil {
		redisClient = redis.Default()
	}
	// 个人 token 只进这个组合解析方（中继客户端入口与核验端点），不进上面那个设备解析方：
	// DeviceJWT 与 SessionOrDeviceAuth 因此照旧只认设备 access token。
	personalTokens := r.PersonalTokens
	if personalTokens == nil {
		personalTokens = personal_token_svc.Default()
	}
	// 账号调用方入口的解析方：设备 access token + 个人 token，不含中继票据与 server 自用凭据。
	accountBearer := auth_svc.NewCredentialResolver(bearer, nil).WithPersonalTokens(personalTokens)
	relayBearer := auth_svc.NewCredentialResolver(bearer, auth_svc.Default()).WithPersonalTokens(personalTokens)
	relayTickets := credstore.New(redisClient)
	// 核验端点认得 server 签发的全部 Bearer 凭据——待核验的那一枚可能是设备 access
	// token、个人 token、中继票据或 server 自用凭据，与 /v1/relay/client 用的是同一个解析方
	// （规格 2026-09-11-opaque-credentials-auto-direct，S5）。
	credentialsCtr := credentials_ctr.New(relayBearer)
	// 账号信号没有自己的端点了（决策 13）：它跑在中继客户端连接的保留通道上，
	// 因此在这里装配进 relay_ctr，而不是另挂一条路由。
	relayCtr := relay_ctr.New(relaySvc, accountchan_ctr.New(accountChan))
	r.drainer = relayCtr
	syncCtr := sync_ctr.New()
	workspaceCtr := workspace_ctr.New()
	engineCtr := engine_ctr.New()
	savedSessionCtr := saved_session_ctr.New()
	agentSessionCtr := agent_session_ctr.New()
	automationCtr := automation_ctr.New()
	passkeyCtr := passkey_ctr.New(r.Cfg.InsecureCookies)
	sessionImportCtr := sessionimport_ctr.New()
	statsCtr := stats_ctr.New()
	releaseCtr := release_ctr.New()
	marketCtr := market_ctr.New()
	pluginUICtr := plugin_ui_ctr.New()
	modelCatalogCtr := model_catalog_ctr.New()
	modelPriceCtr := model_price_ctr.New()
	usageCtr := usage_ctr.New()
	personalTokenCtr := personal_token_ctr.New(r.PersonalTokens)
	gitCtr := git_ctr.New(r.Git)
	attachmentCtr := attachment_ctr.New(r.Attachment)
	reviewCtr := review_ctr.New(r.Review)
	// 端口转发子域链接（spec 2026-09-21-port-forward-subdomain「地址与路由」）：
	// 归属判定复用 device_svc.Default()（与 portforward_ctr.New 那一份同一个
	// DeviceLookup 口径），分配器留给测试注入；为空时取本进程那份
	// （bootstrap.RegisterDefaults 总会装配它——转发域为空的部署也装配，只是
	// Link 恒回「此刻提供不了端口转发」，所以这里不需要 PortForward 那种「未装配即
	// nil」的额外判空）。
	portForwardLinks := r.PortForwardLinks
	if portForwardLinks == nil {
		portForwardLinks = portforward_svc.DefaultLinks()
	}
	portForwardLinksCtr := portforward_ctr.NewLinks(device_svc.Default(), portForwardLinks)
	var appShareSvc appshare_ctr.ShareService
	switch {
	case r.AppShares != nil:
		appShareSvc = r.AppShares
	case app_share_svc.Default() != nil:
		appShareSvc = app_share_svc.Default()
	}
	appShareCtr := appshare_ctr.New(appShareSvc)

	// 公开
	g.Group("/").Bind(
		healthzCtr.Healthz,
	)

	// GitHub OAuth 端点（各自按 IP 限流）。本文件的限流配额一律从运行设置每请求读
	// （规格 2026-12-03 决策 9）：后台改过之后，同一套路由的下一次请求就按新值算，
	// 不用重启也不用重建路由。计数前缀与窗口语义不变。
	g.Group("/",
		middleware.GithubAuthorizePerIPLimit(func() int64 { return runtimesettings.Current().RateLimit.GithubAuthorizePerIP }),
	).Bind(authCtr.GithubAuthorize)
	g.Group("/",
		middleware.GithubCallbackPerIPLimit(func() int64 { return runtimesettings.Current().RateLimit.GithubCallbackPerIP }),
	).Bind(authCtr.GithubCallback)

	// device flow 端点（带 RFC 8628 错误注入 + 速率限制）
	oauthEndpoints := g.Group("/", middleware.AttachOAuthErrorFields())
	oauthEndpoints.Group("/",
		middleware.AuthorizePerIPLimit(func() int64 { return runtimesettings.Current().RateLimit.AuthorizePerIP }),
	).Bind(deviceCtr.Authorize)
	oauthEndpoints.Group("/").Bind(
		deviceCtr.Token,
		deviceCtr.Refresh,
	)

	// 浏览器 session
	g.Group("/", middleware.SessionAuth(), middleware.CSRF(consoleOrigins)).Bind(
		authCtr.Logout,
		// 登录会话治理：只认浏览器会话——「哪一条是当前」这个判据来自 cookie，
		// 设备 JWT 那条路径上根本不存在。
		authCtr.ListSessions,
		authCtr.RevokeOtherSessions,
		deviceCtr.Pending,
		deviceCtr.Approve,
		deviceCtr.Deny,
		deviceCtr.RelayTicket,
		engineCtr.ListProviders,
		engineCtr.ContextWindows,
		engineCtr.CreateProvider,
		engineCtr.UpdateProvider,
		engineCtr.DeleteProvider,
		engineCtr.CreateProviderModel,
		engineCtr.UpdateProviderModel,
		engineCtr.DeleteProviderModel,
		// 引擎配置、每设备 CLI 路径与设备顺序 / 标签（规格 2026-11-25 决策 2、设置 › 设备）：控制台自己的读写，
		// 与供应商同组——浏览器会话 + CSRF。
		engineCtr.ListEngineProfiles,
		engineCtr.GetEngineProfile,
		engineCtr.CreateEngineProfile,
		engineCtr.UpdateEngineProfile,
		engineCtr.DeleteEngineProfile,
		engineCtr.EngineProfileReferences,
		engineCtr.SetAccountDefaultEngineProfile,
		engineCtr.ListDeviceCLIPaths,
		engineCtr.SetDeviceCLIPath,
		// 设备顺序与标签（设置 › 设备）：账号级 device_pref，与 CLI 路径同组。
		engineCtr.ListDevicePrefs,
		engineCtr.ReorderDevices,
		engineCtr.SetDeviceLabels,
		// 账号活跃统计：总览一条读、设置一读一写。三条都是 web 控制台自己的端点
		// ——桌面端不调它们（它那一侧是**上报**滚存，走的是设备 JWT 那条路），
		// 所以只认浏览器会话，不进 SessionOrDeviceAuth 那组。
		//
		// 读与写同挂一组没有问题：CSRF 中间件对 GET 直接放行（csrf.go 的 csrfOK），
		// 只有 PUT 那条要出示会话的 token——而它正是「凭 cookie 鉴权的写」。
		statsCtr.Overview,
		statsCtr.Settings,
		statsCtr.SaveSettings,
		// 控制台的 latest 来源（决策 12）：只读、账号无关的全局事实，但眼下只有
		// web 控制台会问它，与统计三条同组即可——不必新开一个鉴权面。
		releaseCtr.Latest,
		// 市场目录：官方目录缓存与账号自定义来源目录，只读，控制台经浏览器会话拉取。
		marketCtr.OfficialCatalog,
		marketCtr.SourceCatalog,
		// 端口转发子域链接：对自己名下一台设备的一条映射 id 分配（或复用）一个转发
		// 前缀（spec「分配前缀」）。写方法，本组已经强制 CSRF——与撤销设备、改名
		// 同一形状。
		portForwardLinksCtr.Create,
		// 账号自定义单价（规格 2026-12-22-token-usage「单价」）：控制台自己的读写。桌面端
		// 经账号同步读写同一份数据，不走这几条。
		modelPriceCtr.List,
		modelPriceCtr.Preview,
		modelPriceCtr.Clear,
	)
	// 保存单价走裸处理器：拒收时信封的 data 要点名字段。
	g.Group("/", middleware.SessionAuth(), middleware.CSRF(consoleOrigins)).PUT(modelprice.Path, modelPriceCtr.Save)

	// 管理后台（spec 2026-12-03「管理员与入口」）：浏览器会话 + CSRF + 管理员身份，
	// 单独一组，不接受设备令牌与个人令牌（决策 7）。
	r.bindAdmin(g, consoleOrigins)

	// 通行密钥：注册与管理一律要求浏览器会话 + CSRF。设备 JWT 那条路径上没有
	// 「当前是哪个浏览器」这个事实，而 challenge 正是按它归集的。
	passkeyGroup := g.Group("/", middleware.SessionAuth(), middleware.CSRF(consoleOrigins))
	// begin 单独再套两道限流：按 IP 挡匿名刷，按账号挡「换个出口接着刷」。
	// 两个中间件都排在 SessionAuth 之后——按账号那道要用它放进上下文的 user_id。
	passkeyGroup.Group("/",
		middleware.PasskeyRegisterBeginPerIPLimit(func() int64 { return runtimesettings.Current().RateLimit.PasskeyRegisterPerIP }),
		middleware.PasskeyRegisterBeginPerAccountLimit(func() int64 { return runtimesettings.Current().RateLimit.PasskeyRegisterPerAccount }),
	).Bind(passkeyCtr.BeginRegistration)
	passkeyGroup.Bind(
		passkeyCtr.FinishRegistration,
		passkeyCtr.List,
		passkeyCtr.Delete,
	)

	// 通行密钥登录：两个端点都公开——此刻还没有会话，请求里也没有任何标识
	// （决策 10）。begin 按 IP 限流，计数前缀与注册那道分开。
	g.Group("/",
		middleware.PasskeyLoginBeginPerIPLimit(func() int64 { return runtimesettings.Current().RateLimit.PasskeyLoginPerIP }),
	).Bind(passkeyCtr.BeginLogin)
	g.Group("/").Bind(passkeyCtr.FinishLogin)

	// session 或设备 access token 都可以
	g.Group("/", middleware.SessionOrDeviceAuth(bearer, consoleOrigins)).Bind(
		authCtr.Me,
		// web 控制台两屏的只读端点（决策 13）：账号级 Agent 清单、设备展开详情。
		workspaceCtr.ListAgents,
		workspaceCtr.DeviceDetail,
		// 引擎配置编辑框「各设备上」：共享派发函数逐台判这份配置（规格 2026-11-25「引擎配置」）。
		workspaceCtr.EngineProfileAvailability,
		// 设备情况（规格 2026-11-25「设备情况上报」）：账号下各设备最后一次上报。桌面端
		// 用设备 access token、控制台用浏览器会话读同一份；情况里有可执行文件与项目的本机
		// 路径，所以与项目落脚点同理不进个人 token 那一组。
		deviceCtr.ListFacts,
		deviceCtr.FactsOf,
		// 组织面的读通道：索引与详情的全部材料（部门含空部门与成员默认引擎、Agent 的
		// 完整组织字段与执行设置）。
		workspaceCtr.OrgChart,
		// 组织面的写通道：浏览器建 / 改 / 删部门与 Agent（含成员的执行设置），server 直写
		// sync_objects（规格 2026-08-18「server 端的组织管理面」）。与上面那条同理，
		// 账号只由本组的鉴权圈定，请求体里没有任何身份字段。引擎配置本身走
		// /v1/engine/profiles。
		workspaceCtr.CreateDepartment,
		workspaceCtr.UpdateDepartment,
		workspaceCtr.DeleteDepartment,
		workspaceCtr.CreateAgent,
		workspaceCtr.UpdateAgent,
		workspaceCtr.DeleteAgent,
		// 项目一族的写通道（规格 2026-08-20「项目在 web 上成为一件可管理的事」）：
		// 浏览器建 / 改 / 删项目与项目成员，走的是上面那条同一条通道——项目与成员关系
		// 的载荷全是「指向」，没有任何一件是机器上的东西。
		//
		// **路径不在这里**：项目在某台 agentred 上的绝对路径按「项目 × 指纹」逐条存在
		// project_location 上，另有自己的入口。
		workspaceCtr.CreateProject,
		workspaceCtr.UpdateProject,
		workspaceCtr.DeleteProject,
		workspaceCtr.CreateProjectMember,
		workspaceCtr.DeleteProjectMember,
		// 项目在各台机器上的落脚点：读一次给整节材料，写只认 agentred 的指纹
		// （桌面端的本机路径住在上报组，从 web 写不进去，决策 4）。读那一条是
		// R19 本轮唯一收窄的地方——只有它带得动路径，边界见 workspace 包守卫。
		workspaceCtr.ListProjectMachines,
		workspaceCtr.SetProjectLocation,
		workspaceCtr.DeleteProjectLocation,
		// web 统一会话索引的项目轴：账号的项目树。判定用的路径只在服务端参与比较，
		// 响应不带路径（R19，见 workspace 包守卫）。
		workspaceCtr.ListProjects,
		// 看板一族（规格 2026-08-27「看板：项目维度、筛选与呈现重构」）：读一条、
		// 写七条，走的是上面那条同一条通道。任务、标签与两者的关联**不新增任何表**，
		// 全部住在 sync_objects 里靠 kind 区分；六个筛选条件与项目子树计数在 Go 里算。
		// 加进来的理由与项目一族同一条：载荷全是「指向」——标题、描述、阶段、位置，
		// 以及项目 / Agent / 引擎配置的同步标识与设备指纹，没有任何一件是机器上的东西。
		workspaceCtr.Board,
		workspaceCtr.CreateIssue,
		workspaceCtr.UpdateIssue,
		workspaceCtr.MoveIssue,
		workspaceCtr.DeleteIssue,
		workspaceCtr.CreateIssueLabel,
		workspaceCtr.UpdateIssueLabel,
		workspaceCtr.DeleteIssueLabel,
		// 会话 ↔ 任务的关联（规格 2026-12-22-app-panels「关联」）：同一条通道，载荷只有会话与
		// 任务两个标识。
		workspaceCtr.SessionIssues,
		workspaceCtr.SessionIssueCandidates,
		workspaceCtr.LinkSessionIssue,
		workspaceCtr.CreateSessionIssue,
		workspaceCtr.UnlinkSessionIssue,
		// 会话之间的派发记录与同一份代码上在跑的会话：只读。
		workspaceCtr.SessionRelations,
		// 自动化的网页控制台（规格 2026-12-10「网页端差异」）：读两条、写五条，与上面
		// 同一条通道。Webhook 开关在这里可写；地址与签名密钥走 /v1/automations/webhook，
		// 密钥环境变量的值只存在执行设备上。
		workspaceCtr.ListAutomations,
		workspaceCtr.GetAutomation,
		workspaceCtr.CreateAutomation,
		workspaceCtr.UpdateAutomation,
		workspaceCtr.DeleteAutomation,
		workspaceCtr.ToggleAutomation,
		// 插件与自定义市场来源：与组织面、看板走同一条账号级 sync_objects 读写通道，
		// 密钥与本地目录来源被 syncwire.GuardPayload 与服务层校验拦在外面。
		workspaceCtr.ListPlugins,
		workspaceCtr.CreatePlugin,
		workspaceCtr.UpdatePlugin,
		workspaceCtr.DeletePlugin,
		workspaceCtr.ListPluginSources,
		workspaceCtr.CreatePluginSource,
		workspaceCtr.DeletePluginSource,
		// 已同步网页应用（kind=web_app）：与插件走同一条账号级 sync_objects 读写通道。
		workspaceCtr.ListWebApps,
		workspaceCtr.DeleteWebApp,

		// 账号里保存的对话的删除：清掉 server 那份，并让执行那条对话的机器也删掉它自己
		// 那一份。个人 token 不进这一条（保存那条在下面带范围的组里）。
		savedSessionCtr.Delete,
		savedSessionCtr.CleanupPreview,
		savedSessionCtr.Cleanup,
		// 记下「读到这条对话为止」，供索引的「未读」那一档判定。它是写方法，
		// 本组的 session 分支已经强制 CSRF（session_or_device_auth.go）。
		agentSessionCtr.MarkSessionRead,
		// 导入本地会话（规格 2026-08-26）：问一台机器它磁盘上有哪些旧 CLI 会话、
		// 预览其中一条、让**那台机器**把它导进来。
		//
		// 三个端点都只认账号（本组鉴权的就是它）+ 一个设备 id：读别人机器上的磁盘
		// 转录必须在服务端拦住，而 device_id 归不归这个账号由 service 判。
		//
		// run 是写方法，与上面那条同理：本组的 session 分支已经强制 CSRF。它写的
		// 不是 server 的库——server 从不拥有会话，写在那台机器上，回来经镜像流上来。
		sessionImportCtr.Candidates,
		sessionImportCtr.Preview,
		sessionImportCtr.Run,
		// 个人 token 管理（规格 2026-11-25「个人 token 与范围」）：只有人能管——浏览器会话
		// 或 cli 设备（agrctl 登录态）；桌面、agentred 与个人 token 自己由 personal_token_svc
		// 判 403。个人 token 本来也解析不进本组（bearer 只认设备 access token）。写方法的
		// 会话分支照常强制 CSRF。
		personalTokenCtr.Create,
		personalTokenCtr.List,
		personalTokenCtr.Rotate,
		personalTokenCtr.Delete,
		// 托管 git 仓库列表与上游同步（契约 C5）：会话或设备访问。
		gitCtr.ListRepos,
		gitCtr.SyncRepo,
		// 控制台审阅模块（契约 C5）：读写审阅同步对象，与看板同组（浏览器会话 + CSRF，
		// 或设备令牌；个人令牌不进入本组）。
		reviewCtr.List,
		reviewCtr.Get,
		reviewCtr.Create,
		reviewCtr.Patch,
		reviewCtr.Ready,
		reviewCtr.Submit,
		reviewCtr.Close,
		reviewCtr.Reopen,
		reviewCtr.Merged,
		reviewCtr.Upstream,
		reviewCtr.CreateThread,
		reviewCtr.UpdateThread,
		reviewCtr.DeleteThread,
		reviewCtr.CreateComment,
		reviewCtr.UpdateComment,
		reviewCtr.DeleteComment,
		reviewCtr.SetMark,
		reviewCtr.AddReviewer,
		reviewCtr.RemoveReviewer,
		reviewCtr.Arrange,
		reviewCtr.Resume,
		// 应用分享管理：浏览器控制台（Session + CSRF）与桌面端（设备 access token）共用同一组。
		appShareCtr.List,
		appShareCtr.GetByRef,
		appShareCtr.Open,
		appShareCtr.Update,
		appShareCtr.UpdateContent,
		appShareCtr.Delete,
	)
	// 带界面的插件（规格 2026-12-22-cards-as-plugin「server」）：控制台与桌面端共用。
	pluginUI := g.Group("/", middleware.SessionOrDeviceAuth(bearer, consoleOrigins),
		middleware.RequireDesktopOrSession(), deviceSyncVersion())
	pluginUI.Bind(
		pluginUICtr.Preview,
		pluginUICtr.Install,
		pluginUICtr.Enable,
		pluginUICtr.ListUI,
	)
	pluginUI.GET(syncwire.PathPluginFile, pluginUICtr.GetFile)
	// 托管 git 仓库读/合并/推回上游端点（契约 C5）：裸 gin 处理器以便将 gitkit.Error 写成
	// 带 {code, detail, files} 的结构化错误信封。
	gitOps := g.Group("/", middleware.SessionOrDeviceAuth(bearer, consoleOrigins))
	gitOps.GET("/v1/git/repos/:project/heads", gitCtr.Heads)
	gitOps.GET("/v1/git/repos/:project/range", gitCtr.Range)
	gitOps.GET("/v1/git/repos/:project/file", gitCtr.File)
	gitOps.POST("/v1/git/repos/:project/merge", gitCtr.Merge)
	gitOps.POST("/v1/git/repos/:project/push-upstream", gitCtr.PushUpstream)

	// 账号调用方：浏览器会话、设备 access token（含 agrctl 的 cli 设备）与个人 token
	// （规格 2026-11-25「个人 token 与范围」）。个人 token 只进这一组、且逐条带范围——这里
	// 不放 org 写、项目、看板等其余路由，它们仍在上面那组，个人 token 解析不到。
	// RequireScope 对会话与设备一律放行，只裁个人 token（决策 16）。
	accountCallers := g.Group("/", middleware.SessionOrAccountAuth(accountBearer, consoleOrigins))
	// 设备列表：agrctl 的账号 send 要借它挑执行设备，只带 chat 的 token 也得能读。
	accountCallers.Group("/", middleware.RequireScope(personal_token_entity.ScopeRead, personal_token_entity.ScopeChat)).Bind(
		deviceCtr.List,
	)
	// 个人 token 查自己（agrctl whoami）：不要求任何具体范围——每枚 token 都该能看见自己的
	// 名字、范围与到期；非个人 token 的调用方由 personal_token_svc.Self 判 403。
	accountCallers.Bind(personalTokenCtr.Self)
	accountCallers.Group("/", middleware.RequireScope(personal_token_entity.ScopeRead, personal_token_entity.ScopeChat)).Bind(
		// 派发计划：控制台与 agrctl 账号模式给「某成员 + 某项目」取派发计划（共享派发函数
		// 对每台设备的判定与选中的那台）。
		workspaceCtr.DispatchTarget,
		// 账号里 agent 会话的只读端点（/v1/agent-sessions*）：索引读会话摘要（项目归属
		// 就地判定，决策 12），详情页按游标翻转录；cwd 不出现在任一响应里（R19，见
		// workspace 包守卫）。
		agentSessionCtr.SavedSessions,
		agentSessionCtr.LookupSessions,
		agentSessionCtr.Transcript,
		// 侧栏「对话」那颗角标要的两个数字（等你处理 / 未读）。
		agentSessionCtr.AttentionCount,
		// 自动化的运行记录（规格 2026-12-10「运行记录查看」）：执行设备本机看本机记录，
		// 网页端与非执行设备从 server 读；agrctl 与网页端读同一份，因此与上面几条一样带
		// read / chat 范围、放进个人 token 够得着的那一组。内容只有条目标题、提示词与
		// 会话标识——都不是机器上的东西，也没有凭据。
		automationCtr.ListRuns,
		automationCtr.LastRuns,
	)
	// 保存一条对话 = 把它收进账号并开始镜像（决策 5）。
	accountCallers.Group("/", middleware.RequireScope(personal_token_entity.ScopeChat)).Bind(
		savedSessionCtr.Save,
	)
	// 远程立即运行（规格 2026-12-10「触发收件箱」）：网页端与不是执行设备的桌面端都走它，
	// server 只把一次 remote 事件写进收件箱并提醒执行设备——它不执行自动化。
	//
	// 只给浏览器会话与账号里的桌面端：cli 设备与个人 token 在组上就 403。它会**花钱**
	// （执行设备跑一轮、开一个会话），而 agrctl 的账号模式由 ctl 资源接口自己裁决
	// （resources:write），不该借这扇门。
	accountCallers.Group("/", middleware.RequireDesktopOrSession()).Bind(
		automationCtr.RequestRun,
	)
	// Webhook 管理（规格 2026-12-10「Webhook」）：查看 / 开启地址、重新生成地址、设置 / 清除
	// 签名密钥。地址即凭证，所以只给浏览器会话（带 CSRF）与桌面端，cli 设备与个人 token
	// 在组上就 403。整组带 Cache-Control: no-store（含 401/403）：地址与「设没设签名密钥」
	// 都不该被浏览器或中间代理缓存。
	g.Group("/",
		middleware.NoStore(),
		middleware.SessionOrAccountAuth(accountBearer, consoleOrigins),
		middleware.RequireDesktopOrSession(),
	).Bind(
		automationCtr.OpenWebhook,
		automationCtr.RotateWebhook,
		automationCtr.SetWebhookSecret,
	)
	// Webhook 公开入口（规格 2026-12-10「Webhook」）：POST /v1/automations/hook/<token>。
	//
	// 没有鉴权、没有 CSRF、没有 CORS——调用方是别人的服务器，地址里的 token 就是凭证。
	// 两道限流都在处理之前：先按来源 IP（未知 token 只能靠它挡），再按 token 的摘要（同一
	// 条地址被刷爆的判据）；配额都从运行设置每请求读一次，与其余限流同一套 Redis 计数与
	// fail-open 语义。`NoStore` 让中间的代理连入口的应答都不缓存。
	//
	// 非 POST 的同一个路径显式答 405：什么都不挂的话它会掉到 SPA 兜底（非 /v1/* 才兜底，
	// 这里本是 404）或别的 404 上，契约要的是 405。
	hookGroup := g.Group("/", middleware.NoStore(),
		middleware.AutomationHookPerIPLimit(func() int64 { return runtimesettings.Current().RateLimit.AutomationHookPerIP }),
		middleware.AutomationHookPerTokenLimit(func() int64 { return runtimesettings.Current().RateLimit.AutomationHookPerToken }),
	)
	hookGroup.POST(automation_ctr.HookPathPattern, automationCtr.Hook)
	hookGroup.Match([]string{
		http.MethodGet, http.MethodHead, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions,
	}, automation_ctr.HookPathPattern, automationCtr.HookMethodNotAllowed)
	accountCallers.Group("/", middleware.RequireScope(personal_token_entity.ScopeDevicesWrite)).Bind(
		deviceCtr.Revoke,
		// 账号级备注名：设备名是那台机器自报的主机名，同一台电脑上的几个 checkout 在账号里
		// 就是几行同名设备。
		deviceCtr.Rename,
		// 一键升级会重启用户的机器：浏览器会话、cli 设备或带 devices:write 的个人 token；
		// 其余设备（桌面、agentred）由控制器拒绝。桌面端有自己那条直连（remote_device_svc）。
		deviceCtr.Upgrade,
	)

	// 审阅附件上传与下载（契约 C5）：会话、设备或个人令牌；会话写入受同一 CSRF/Origin 校验。
	attachRead := accountCallers.Group("/", middleware.RequireScope(personal_token_entity.ScopeRead, personal_token_entity.ScopeResourcesWrite))
	attachRead.GET("/v1/attachments/:sha256", attachmentCtr.Download)
	attachRead.HEAD("/v1/attachments/:sha256", attachmentCtr.Download)
	attachWrite := accountCallers.Group("/", middleware.RequireScope(personal_token_entity.ScopeResourcesWrite))
	attachWrite.PUT("/v1/attachments/:sha256", attachmentCtr.Upload)

	// 设备 access token
	deviceJWT := g.Group("/", middleware.DeviceJWT(bearer))
	// 工作区多端同步：账号与设备一律取自令牌解析出的身份，不接受参数里的身份。
	//
	// cli 设备与个人 token 在路由组上就被拒（403，先于请求体绑定）：同步下行带提供方明文
	// API key（给桌面端），同步是执行机的事，agrctl 与外部程序都不在此列（规格决策 15）。
	// 引擎快照本身不含 key（规格 2026-11-25），但带 ACP 启动身份与本机路径，同样只给执行机。
	//
	// 受同步契约版本约束的端点一律是 鉴权 → cli/个人 token 规则 → 同步版本 → 绑定：
	// 版本缺失或不同答 426，既不读正文，也不碰任何账号数据。
	syncGroup := g.Group("/", middleware.AccountBearerAuth(accountBearer), middleware.DenyCLIAndTokens())
	syncGroup.Group("/", middleware.SyncVersion()).Bind(
		syncCtr.Pull,
		syncCtr.GetAvatar,
		engineCtr.Snapshot,
	)
	// 供应商租约（规格 2026-11-25「凭据 › agentred：按需租用」）：key 明文的出口，只给
	// agentred。cli 设备与个人 token 在这一组上 403，浏览器会话进不来（只认 Bearer）；
	// 桌面端与 web 设备由租约服务按库内设备类型拒。
	//
	// 这条端点单独一组，因为它的全部应答都必须带 Cache-Control: no-store，包括鉴权失败；
	// 同组的拉取、头像与快照不需要，不能把 no-store 装到整组上。顺序是 no-store → 鉴权 →
	// cli/个人 token 规则 → 同步版本 → 按设备限流 → 绑定与处理器：前一步拒绝的请求不会读
	// 正文，版本拒绝既不消耗这台设备的租约配额，也照样带着 no-store。
	g.Group("/",
		middleware.NoStore(),
		middleware.AccountBearerAuth(accountBearer),
		middleware.DenyCLIAndTokens(),
		middleware.SyncVersion(),
		middleware.EngineLeasePerDeviceLimit(func() int64 { return runtimesettings.Current().RateLimit.EngineLeasePerDevice }),
	).Bind(engineCtr.Lease)
	// 同步数据的写入（推送、本机路径上报、头像上传）只接受桌面端，其它设备 403；闸门在
	// 绑定层之前，被拒的请求不读请求体（规格 2026-11-30「权限」）。顺序是 鉴权 →
	// cli/个人 token 规则 → RequireDesktop → 同步版本 → 绑定。拉取与头像读取不变。
	syncGroup.Group("/", middleware.RequireDesktop(), middleware.SyncVersion()).Bind(
		syncCtr.Push,
		syncCtr.ReportLocalPaths,
		syncCtr.PutAvatar,
	)
	// 设备情况上报：设备用自己的 access token 报自己（哪台设备由凭据决定）。cli 设备与
	// 个人 token 在路由组上 403（先于请求体绑定）——它们不跑会话，没有「这台设备上的
	// 情况」；顺序是 鉴权 → cli/个人 token 规则 → 同步版本 → 请求体上限 → 绑定，超限答
	// 413，而版本不对时先答 426、正文一个字节都不读。
	g.Group("/", middleware.AccountBearerAuth(accountBearer), middleware.DenyCLIAndTokens(),
		middleware.SyncVersion(), device_ctr.FactsReportBodyLimit()).Bind(
		deviceCtr.ReportFacts,
	)
	// 自动化运行记录的上报（规格 2026-12-10-automation「运行记录上报」）：只有桌面端能做
	// 执行设备，cli 设备与个人 token 在路由组上 403（先于请求体绑定），其余形态由服务层按
	// 库内 kind 拒。顺序是 鉴权 → cli/个人 token 规则 → 只认桌面端 → 正文上限 → 绑定：正文
	// 超过契约的 2 MiB 答 413，被前面的闸门拒掉的请求一个字节都不读。
	//
	// 它**不带**同步契约版本：受版本约束的是 /v1/sync/* 那条上行通道（见 docs/architecture.md
	// 「Sync contract version」），运行记录这条端点与设备情况的读取一样不在那份名单里——
	// 桌面端的上报器本来也无从据此降级，它按 4xx 分流的是单条记录的问题。
	g.Group("/", middleware.AccountBearerAuth(accountBearer), middleware.DenyCLIAndTokens(),
		middleware.RequireDesktop(), automation_ctr.RunsReportBodyLimit()).Bind(
		automationCtr.ReportRuns,
	)
	// 触发收件箱的认领与确认（规格 2026-12-10「触发收件箱」）：同样只给桌面端——agentred
	// 不能做执行设备，cli 设备与个人 token 在路由组上 403。归属由服务层判：只交出调用设备是
	// 其执行设备的那些自动化的事件，而执行设备取自**当前**存活载荷。
	g.Group("/", middleware.AccountBearerAuth(accountBearer), middleware.DenyCLIAndTokens(),
		middleware.RequireDesktop()).Bind(
		automationCtr.ClaimInbox,
		automationCtr.AckInbox,
	)
	// 模型资料（规格 2026-12-22-token-usage「读取」）：不含账号数据，控制台会话与账号下的
	// 桌面端、agentred 可读；cli 设备与个人 token 在组上 403。设备照常核对同步契约版本。
	g.Group("/", middleware.SessionOrAccountAuth(accountBearer, consoleOrigins), middleware.DenyCLIAndTokens(),
		deviceSyncVersion()).Bind(
		modelCatalogCtr.Read,
	)
	// 账号用量与账单（同一规格「读取」）：控制台会话与账号下的桌面端；agentred、cli 设备与
	// 个人 token 在组上 403。桌面端照常核对同步契约版本。
	g.Group("/", middleware.SessionOrAccountAuth(accountBearer, consoleOrigins), middleware.RequireDesktopOrSession(),
		deviceSyncVersion()).Bind(
		usageCtr.Overview,
		usageCtr.Bill,
	)
	// 设备写回账号插件定义（工具「以后都允许」、绑定外部人员）：与设备情况上报同一组
	// 鉴权与同步版本检查；个人令牌与 cli 设备先于请求体绑定 403，版本不符 426。
	g.Group("/", middleware.AccountBearerAuth(accountBearer), middleware.DenyCLIAndTokens(),
		middleware.SyncVersion()).Bind(
		deviceCtr.AllowPluginTool,
		deviceCtr.BindPluginPerson,
	)
	// 桌面代签 agrctl 子设备：只认设备 access token，cli 设备与个人 token 在路由组上 403
	// （先于请求体绑定）；agentred 等其余设备由服务层按库内 kind 拒。
	g.Group("/", middleware.AccountBearerAuth(accountBearer), middleware.DenyCLIAndTokens()).Bind(
		deviceCtr.MintCLIChild,
		// 短期 git 凭据：仅 desktop / agentred 设备（cli 与个人令牌在中间件 403，其它类型由服务层拒）。
		gitCtr.IssueCredential,
	)
	// 托管 git 仓库写入（启用 / 停用 / 删除）：仅桌面端设备。
	g.Group("/", middleware.AccountBearerAuth(accountBearer), middleware.DenyCLIAndTokens(), middleware.RequireDesktop()).Bind(
		gitCtr.EnableRepo,
		gitCtr.DisableRepo,
		gitCtr.DeleteRepo,
	)
	// agrctl 资源管理（规格 2026-09-22 agrctl-resource-management「server 执行者」）：
	// 控制台派发到 agentred 的会话里，agent 调 agrctl，agentred 在会话里审批后转过来。
	// **只认设备 access token**——浏览器会话进不来，所以不需要 CSRF；提供方与引擎配置的写入
	// 因此能以设备身份执行，而浏览器那一组（SessionAuth + CSRF）原样不动。正文是
	// protojson、错误是 {"error": …}，与桌面端的 /ctl/v1/resources 同形，不走 mux 信封。
	ctlCtr := ctl_ctr.New(r.Ctl)
	// 资源接口另认个人 token：范围依请求是读还是写而定，由 ctl 执行者按调用方形态检查
	// （read / resources:write），agentred 转来的请求（设备身份）行为不变。
	g.Group("/", middleware.AccountBearerAuth(accountBearer)).POST(ctl_ctr.ResourcesPath, ctlCtr.Resources)
	// agrctl 账号模式的「立即运行」：只把一次 remote 触发写进收件箱，server 不执行自动化。
	// 与资源接口同一组鉴权；cli 设备与个人 token 都在这里通行，个人 token 要 resources:write
	// （由 ctl 执行者按调用方形态判）。
	g.Group("/", middleware.AccountBearerAuth(accountBearer)).POST(ctl_ctr.AutomationRunPath, ctlCtr.AutomationRun)
	// 没有 /v1/ctl/send：控制台会话里的 `agrctl send` 由会话所在的那台 agentred 执行
	// （规格 2026-11-25 决策 12），server 从不派发，这条路径因此压根不绑路由。
	// 核验一枚别人出示的凭据（S5）：调用方必须先出示自己的设备 access token
	// （DeviceJWT 那组已经做到），再按调用方账号限流——挂在 DeviceJWT 之后，
	// 这样限流键才能取到它放进上下文的账号。
	deviceJWT.Group("/",
		middleware.CredentialsIntrospectPerAccountLimit(func() int64 { return runtimesettings.Current().RateLimit.IntrospectPerAccount }),
	).Bind(credentialsCtr.Introspect)
	// websocket 不经过 mux 的 JSON 绑定，直接挂到 gin 路由。daemon 只接受设备
	// access token；client 接受原生端设备 access token、个人 token 与浏览器短效 relay ticket。
	// 浏览器原生 WebSocket 无法设头，ticket 经 relayTokenBridge 从子协议搬入头部。
	deviceJWT.GET("/v1/relay/daemon", relayCtr.Daemon)
	tokenBridged := g.Group("/", relayTokenBridge(), middleware.RelayClientJWT(relayBearer, relayTickets))
	// 这一条同时承载账号信号：普通通道跑 RPC，保留通道（relay_svc.SignalChannelID）
	// 推 sync_version / mirror_changed / device_presence。
	tokenBridged.GET("/v1/relay/client", relayCtr.Client)

	// 控制台主机上没有 /fw/… 这条路由（规格 2026-09-21-port-forward-subdomain 决策 13）：
	// 转发在 <前缀>.<转发域> 子域上，由本函数开头装上的 portForwardHost.Dispatch
	// 按 Host 整条接走。
	//
	// 这里仍然显式注册两条通配、直接答 404 的处理器，而不是干脆什么都不挂：什么都不挂
	// 的话 /fw/… 会落到 internal/web 的 SPA 兜底上，非 /v1/* 的未命中路径一律
	// 200 + index.html（决策 10 那条「白屏而状态码正常」的缺陷源头）。显式 404 让
	// 它和其余未绑定的后端路径同一种答法。
	//
	// /fw 与 /fw/*rest 两条都挂：gin 的路由树里 /fw/*rest 不收裸的 /fw，而结尾斜杠的
	// 301 已经关掉（Router 开头的 RedirectTrailingSlash = false）。
	noSuchPath := func(c *gin.Context) { c.AbortWithStatus(http.StatusNotFound) }
	g.Any("/fw", noSuchPath)
	g.Any("/fw/*rest", noSuchPath)
	// Git smart HTTP（契约 C5）：显式接管 /git 与 /git/*rest，绝不落进 SPA 兜底。
	g.Any("/git", noSuchPath)
	g.Any("/git/*rest", gitCtr.ServeSmartHTTP)

	// 转发登录第 2、3 步：控制台上签发一次性授权码。裸 gin 而不是 mux.Bind——它答的是
	// 浏览器顶层导航的 302，不是 JSON；没登录时要跳登录页而不是 401，所以鉴权在控制器
	// 里自己判（与 SessionAuth 同一套判据）。GET，不过 CSRF。
	g.GET(portforward_ctr.AuthorizePath, portForwardHost.Authorize)

	return nil
}

// deviceSyncVersion 对设备与 middleware.SyncVersion 相同，对浏览器会话放行：控制台与
// server 同一个版本发布，没有契约版本可报。必须挂在鉴权之后。
func deviceSyncVersion() gin.HandlerFunc {
	check := middleware.SyncVersion()
	return func(c *gin.Context) {
		if ginctx.DeviceKind(c) == "" {
			c.Next()
			return
		}
		check(c)
	}
}

// portForwardHost 装配转发子域的控制器：注入的优先，其余取本进程默认那份。
//
// 三处 Default() 在未装配时是 nil 指针，**不能**无条件赋给接口：那样得到的是一个
// 非 nil 的接口装着 nil 指针，控制器里「没装配」的判据就永远不成立了。
func (r *RouterDeps) portForwardHost() *portforward_ctr.Host {
	var forwarder portforward_ctr.Forwarder
	switch {
	case r.PortForward != nil:
		forwarder = r.PortForward
	case portforward_svc.Default() != nil:
		forwarder = portforward_svc.Default()
	}
	var prefixes portforward_ctr.PrefixResolver
	switch {
	case r.PortForwardPrefixes != nil:
		prefixes = r.PortForwardPrefixes
	case portforward_svc.DefaultLinks() != nil:
		prefixes = portforward_svc.DefaultLinks()
	}
	var sessions portforward_ctr.ForwardSessions
	switch {
	case r.PortForwardAuth != nil:
		sessions = r.PortForwardAuth
	case portforward_svc.DefaultForwardAuth() != nil:
		sessions = portforward_svc.DefaultForwardAuth()
	}
	relaySvc := r.Relay
	if relaySvc == nil {
		relaySvc = relay_svc.Default()
	}
	fwd := portforward_ctr.New(device_svc.Default(), relaySvc, forwarder)
	host := portforward_ctr.NewHost(
		fwd,
		prefixes, sessions,
		portforward_ctr.HostConfig{
			PublicURL:       r.Cfg.PublicURL,
			InsecureCookies: r.Cfg.InsecureCookies,
		},
	)
	var publicShares portforward_ctr.ShareAccess
	switch {
	case r.PublicShares != nil:
		publicShares = r.PublicShares
	case app_share_svc.Default() != nil:
		publicShares = app_share_svc.Default()
	}
	host.SetShares(portforward_ctr.NewShareHost(fwd, publicShares, r.Cfg.InsecureCookies))
	return host
}

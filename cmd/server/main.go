package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"

	"github.com/cago-frame/cago"
	"github.com/cago-frame/cago/configs"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/component"
	"github.com/cago-frame/cago/pkg/opentelemetry/metric"
	"github.com/cago-frame/cago/pkg/opentelemetry/trace"
	"github.com/cago-frame/cago/server/cron"
	"github.com/cago-frame/cago/server/mux"

	"github.com/agentre-hub/agentre-server/internal/api"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/buildinfo"
	"github.com/agentre-hub/agentre-server/internal/repository/activity_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/admin_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/app_share_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/audit_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_flow_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_token_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/git_repo_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/keycheck_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/model_catalog_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/personal_token_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_preinstall_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_ui_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/portforward_link_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/setting_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_identity_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/webauthn_credential_repo"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	"github.com/agentre-hub/agentre-server/internal/service/engine_svc"
	"github.com/agentre-hub/agentre-server/internal/service/git_repo_svc"
	"github.com/agentre-hub/agentre-server/internal/service/setting_svc"
	"github.com/agentre-hub/agentre-server/internal/task"
	"github.com/agentre-hub/agentre-server/internal/web"
	"github.com/agentre-hub/agentre-server/migrations"
)

// defaultConfigPath 与 cago 不传 WithConfigFile 时的缺省值一致。
const defaultConfigPath = "./configs/config.yaml"

func loadConfig(args []string) (*configs.Config, error) {
	flags := flag.NewFlagSet("agentre-server", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	configPath := flags.String("config", "", "configuration file path")
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	// 自己装配配置源，为的是套上 bootstrap 的环境变量覆盖层。
	path := *configPath
	if path == "" {
		path = defaultConfigPath
	}
	src, err := bootstrap.NewConfigSource(path)
	if err != nil {
		return nil, fmt.Errorf("load config %q: %w", path, err)
	}
	cfg, err := configs.NewConfig("agentre-server", configs.WithSource(src))
	if err != nil {
		return nil, fmt.Errorf("load config %q: %w", path, err)
	}
	return cfg, nil
}

func main() {
	log.Printf("agentre-server %s (%s) starting", buildinfo.Version, buildinfo.Commit)

	ctx := context.Background()
	cfg, err := loadConfig(os.Args[1:])
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	serverCfg := bootstrap.LoadServerConfig(ctx, cfg)

	user_repo.RegisterUser(user_repo.NewUser())
	user_repo.RegisterAdmin(user_repo.NewAdmin())
	user_identity_repo.RegisterUserIdentity(user_identity_repo.NewUserIdentity())
	device_repo.RegisterDevice(device_repo.NewDevice())
	device_facts_repo.RegisterDeviceFacts(device_facts_repo.NewDeviceFacts())
	device_token_repo.RegisterDeviceToken(device_token_repo.NewDeviceToken())
	git_repo_repo.RegisterGitRepo(git_repo_repo.NewGitRepo())
	attachment_repo.RegisterAttachment(attachment_repo.NewAttachment())
	plugin_ui_repo.RegisterFile(plugin_ui_repo.NewFile())
	plugin_preinstall_repo.RegisterPreinstall(plugin_preinstall_repo.NewPreinstall())
	keycheck_repo.RegisterKeyCheck(keycheck_repo.NewKeyCheck())
	personal_token_repo.RegisterPersonalToken(personal_token_repo.NewPersonalToken())
	device_flow_repo.RegisterDeviceFlow(device_flow_repo.NewDeviceFlow())
	portforward_link_repo.RegisterLink(portforward_link_repo.NewLink())
	app_share_repo.RegisterShare(app_share_repo.NewShare())
	sync_repo.RegisterSyncObject(sync_repo.NewSyncObject())
	sync_repo.RegisterSyncState(sync_repo.NewSyncState())
	sync_repo.RegisterSyncAvatar(sync_repo.NewSyncAvatar())
	sync_repo.RegisterSyncLocalPath(sync_repo.NewSyncLocalPath())
	agent_session_repo.RegisterSave(agent_session_repo.NewSave())
	agent_session_repo.RegisterSummary(agent_session_repo.NewSummary())
	agent_session_repo.RegisterCleanup(agent_session_repo.NewCleanup())
	agent_session_repo.RegisterDurableFrame(agent_session_repo.NewDurableFrame())
	agent_session_repo.RegisterDeleteTodo(agent_session_repo.NewDeleteTodo())
	webauthn_credential_repo.RegisterWebAuthnCredential(webauthn_credential_repo.NewWebAuthnCredential())
	activity_repo.RegisterDaily(activity_repo.NewDaily())
	activity_repo.RegisterTokenDaily(activity_repo.NewTokenDaily())
	user_repo.RegisterSettings(user_repo.NewSettings())
	audit_repo.RegisterAudit(audit_repo.NewAudit())
	setting_repo.RegisterSetting(setting_repo.NewSetting())
	model_catalog_repo.RegisterAdjustment(model_catalog_repo.NewAdjustment())
	admin_repo.RegisterAccount(admin_repo.NewAccount())
	engine_svc.SetDefault(engine_svc.New())
	setting_svc.SetDefault(setting_svc.New(serverCfg.PublicURL, audit_svc.Audit()))

	deps := &api.RouterDeps{Cfg: serverCfg}

	err = cago.New(ctx, cfg).
		Registry(component.Core()).
		// protorpc 的日志来源必须紧跟 Core 交出:Core 装好 cago logger,而之后的
		// 组件(RegisterDefaults 建的端口转发池与镜像连接)才会创建 protorpc 连接。
		Registry(cago.FuncComponent(func(_ context.Context, _ *configs.Config) error {
			bootstrap.InstallProtorpcLogger()
			return nil
		})).
		// trace 必须尽早注册：其余组件和 mux 中间件都会先判断 trace.Default()
		// 是否存在再决定要不要接链路。放在 Core 之后、业务组件之前。
		//
		// 只认「显式的合法取值」，其余一律不启用并打日志说明，原因有两个：
		//   1. 配置里没有 trace 段时，trace.Trace 内部的 cfg.Scan 会报
		//      key not found，直接注册会让服务启动即 panic；
		//   2. 更隐蔽的是，cago 在 Scan 失败后会把零值写回配置文件，于是
		//      type 变成 ""——而 trace 的 switch 里 "" 落到 default 分支，也就是
		//      OTLP/gRPC 导出到一个空 endpoint，静默地往虚空重试。
		// trace.Default() 为 nil 时 mux 中间件自己有 nil 判断，会安静跳过。
		Registry(cago.FuncComponent(func(ctx context.Context, c *configs.Config) error {
			var tcfg trace.Config
			if err := c.Scan(ctx, "trace", &tcfg); err != nil {
				log.Printf("tracing disabled: no %q section in config (%v); "+
					"see docs/observability.md#traces", "trace", err)
				return nil
			}
			switch tcfg.Type {
			case "grpc", "http", "empty", "noop":
				return trace.Trace(ctx, c)
			default:
				log.Printf("tracing disabled: trace.type=%q is not one of "+
					"grpc/http/empty/noop; see docs/observability.md#traces", tcfg.Type)
				return nil
			}
		})).
		// metric 会自行挂上 gin 中间件并暴露 GET /metrics（Prometheus 抓取端点）。
		Registry(cago.FuncComponent(metric.Metrics)).
		// 连接池由 cago 的 db 组件自己读 db.maxOpenConns 等四项并写进 database/sql。
		Registry(component.Database()).
		// SQL 保护必须紧跟数据库打开：迁移是第一条语句，晚一步就会先把带值的语句打出去。
		// 默认库与 dbs 里的每个库都装上，装不上就启动失败。
		Registry(cago.FuncComponent(bootstrap.InstallSQLLogging)).
		Registry(component.Redis()).
		Registry(cago.FuncComponent(func(_ context.Context, _ *configs.Config) error {
			bootstrap.RegisterDefaults(serverCfg)
			return nil
		})).
		Registry(cron.Cron()).
		Registry(cago.FuncComponent(func(ctx context.Context, _ *configs.Config) error {
			return migrations.RunMigrations(db.Default())
		})).
		// 主加密密钥：校验值表要先建好，而校验没过之前不能装 Cipher、也不能对外服务，
		// 所以紧跟在迁移之后。配错密钥或缺钥而库里有校验值时启动失败，次序由
		// startup_order_test.go 守着。data 目录相对工作目录，与 data/secret.key 同一处。
		Registry(cago.FuncComponent(func(ctx context.Context, _ *configs.Config) error {
			return engine_svc.InstallMasterKey(ctx, serverCfg.EncryptionKey, serverCfg.EncryptionOldKeys, "data")
		})).
		// 全部受主密钥保护的密文（供应商 API key 与自动化 Webhook）的检查与重新加密：
		// 必须看到已经校验过的主密钥集，检查没过之前不能对外服务。密钥配错时启动失败，
		// 次序由 startup_order_test.go 守着。
		Registry(cago.FuncComponent(func(ctx context.Context, _ *configs.Config) error {
			return bootstrap.EnsureEncryptionKeys(ctx)
		})).
		// 托管 git 上游令牌的加密密钥检查与旧密钥重加密：紧跟主密钥与供应商 key 检查之后。
		Registry(cago.FuncComponent(func(ctx context.Context, _ *configs.Config) error {
			return git_repo_svc.EnsureUpstreamTokens(ctx)
		})).
		// 运行设置存库，因此必须排在迁移之后；装进进程内持有人并起刷新循环，
		// 让所有副本在 10 秒内看到别处的保存（规格 2026-12-03 决策 9）。
		Registry(cago.FuncComponent(func(ctx context.Context, _ *configs.Config) error {
			if err := setting_svc.Setting().Load(ctx); err != nil {
				return err
			}
			go setting_svc.Setting().Refresh(ctx)
			return nil
		})).
		Registry(cago.FuncComponent(task.Task)).
		// 常驻镜像自己不在 Start 里做事（那份常驻在 bootstrap.RegisterDefaults 里
		// 就建好了），它在这里只为拿到 CloseHandle：进程退出时收工，手里每一份
		// 机器租约当场让出，接手的副本不必等一整个 TTL。注册在 mux 之前，于是
		// 关闭时排在它之后——先不再收请求，再停镜像。
		Registry(task.MirrorResident()).
		// 端口转发连接池同理：它也不在 Start 里建（那份池在 internal/bootstrap 里
		// 就建好了），这里只为拿到 CloseHandle。同样注册在 mux 之前，于是关闭时
		// 排在它之后——先不再收新的转发请求，再关掉池里每一条连接，中继上那些
		// 订阅当场摘掉，不必等进程被 SIGKILL。
		Registry(task.PortForwardResident()).
		Registry(task.GitRepoResident()).
		// 有人看用量时的后台拉取同理：先不再收读取请求，再取消正在拉的并等它们收尾。
		Registry(task.UsageRefreshResident()).
		Registry(cago.FuncComponent(web.MountSPA)).
		RegistryCancel(mux.HTTP(deps.Router)).
		// 中继排空**必须**注册在 mux 之后:cago 按注册逆序关组件,于是它排在 mux
		// 之前关。反过来的话,进程已经卡在 mux 的 Shutdown 里等中继的读循环返回,
		// 而那个循环阻塞在 ReadMessage 上永远不会自己返回 —— 这一步根本轮不到跑。
		// 详见 task.RelayDrain 的注释。
		Registry(task.RelayDrain(deps)).
		Start()
	if err != nil {
		log.Fatalf("server start: %v", err)
	}
}

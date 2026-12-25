package bootstrap

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/cago-frame/cago/configs"
	"github.com/cago-frame/cago/configs/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/testutils"

	"github.com/agentre-hub/agentre-server/internal/pkg/credstore"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/passkey_svc"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
	"github.com/agentre-hub/agentre-server/internal/service/portforward_svc"
	"github.com/agentre-hub/agentre-server/internal/service/release_svc"
	"github.com/agentre-hub/agentre-server/internal/service/sync_svc"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
)

// 规格 2026-12-03 决策 8：有效期与每账号上限只由运行设置（后台）决定，配置文件里不再
// 有这些键。字段留着就是一条「配了也不生效」的死路，这里按 yaml 键名钉死。
func TestServerConfig_HasNoCredentialTTLOrPasskeyCapKeys(t *testing.T) {
	yamlKeys := func(v any) []string {
		typ := reflect.TypeOf(v)
		keys := make([]string, 0, typ.NumField())
		for i := 0; i < typ.NumField(); i++ {
			if tag, ok := typ.Field(i).Tag.Lookup("yaml"); ok {
				keys = append(keys, strings.Split(tag, ",")[0])
			}
		}
		return keys
	}

	serverKeys := yamlKeys(ServerConfig{})
	assert.NotContains(t, serverKeys, "session", "网页登录有效期只在运行设置里")
	assert.NotContains(t, serverKeys, "device_flow", "设备授权码有效期与轮询间隔只在运行设置里")
	assert.NotContains(t, serverKeys, "token", "设备令牌有效期只在运行设置里")
	assert.NotContains(t, yamlKeys(WebAuthnConfig{}), "max_per_account", "每账号上限只在运行设置里")
	// 规格 2026-12-03「设置」的版本检查三行（开关、来源地址、缓存时长）：三项都只在
	// 后台改，配置文件里不该再有 release 这一节。
	assert.NotContains(t, serverKeys, "release", "版本检查三项只在运行设置里")
	assert.NotContains(t, serverKeys, "account_gate", "闸门缓存时长是固定常量，不再是配置")
	// 规格 2026-12-03「配置文件」：限流、可信代理、端口转发域都只在后台改，配置文件里
	// 不该再有这些节。留着字段就是一条「配了也不生效」的死路。
	assert.NotContains(t, serverKeys, "rate_limit", "八项限流只在运行设置里")
	assert.NotContains(t, serverKeys, "trusted_proxies", "可信代理只在运行设置里")
	assert.NotContains(t, serverKeys, "port_forward", "端口转发域名只在运行设置里")
}

// captureLog 把标准库日志收进缓冲区：LoadServerConfig 跑在 component.Core() 之前，
// 那时还没有 cago 的 logger，启动期只用得到 stdlib log。
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

// 规格 2026-12-03「配置文件」：配置里仍写着已搬进后台的旧键时，启动照常，但只打一条
// 警告，把这些键名一起列出来并说明它们改在管理后台设置——部署者才看得见自己填错了地方。
func TestLoadServerConfig_WarnsOnceAboutKeysMovedToTheAdminConsole(t *testing.T) {
	out := captureLog(t)

	got := loadServerYAML(t, `  public_url: "https://server.agentre.dev"
  session:
    ttl: 999h
  token:
    access_ttl: 999h
    refresh_ttl: 999h
  device_flow:
    device_flow_ttl: 999h
    poll_interval: 1s
  webauthn:
    max_per_account: 99
  rate_limit:
    authorize_per_ip_per_min: 9
  account_gate:
    cache_ttl: 60s
  trusted_proxies:
    - "10.0.0.1"
  release:
    enabled: true
    cache_ttl: 1h
  port_forward:
    base_domain: "fw.example.com"
`)

	// 启动照常：残留的键没有作用是件好事，不能因为旧配置就起不来。
	assert.Equal(t, "https://server.agentre.dev", got.PublicURL)

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, lines, 1, "一条警告列出全部搬走的键，不要每个键一条")
	for _, key := range []string{
		"rate_limit", "session", "token", "device_flow", "webauthn.max_per_account",
		"release", "account_gate", "trusted_proxies", "port_forward",
	} {
		assert.Contains(t, lines[0], key, "警告要列出这个键名")
	}
	assert.Contains(t, lines[0], "admin console", "要说明这些键已改在管理后台设置")
}

// 精简后的配置（只剩部署时必须填的几项）不该有任何警告：警告是给仍然留着旧键的人看的，
// 每次启动都响一声就等于没有警告。
func TestLoadServerConfig_DoesNotWarnForASlimConfig(t *testing.T) {
	out := captureLog(t)

	got := loadServerYAML(t, `  public_url: "https://server.agentre.dev"
  oauth:
    github:
      client_id: ""
      client_secret: ""
  webauthn:
    rp_id: "localhost"
    origins:
      - "http://localhost:5174"
`)

	assert.Equal(t, "https://server.agentre.dev", got.PublicURL)
	assert.Empty(t, out.String(), "只写部署期的键时不应有警告")
}

// 交给部署者的两份配置模板必须自己能起来：它们就是「配置文件只剩这些键」的样板，
// 多一个已搬进后台的键、少一个必填的键，都要在这里现形。
func TestSlimConfigFilesLoad(t *testing.T) {
	for _, path := range []string{
		"../../configs/config.example.yaml",
		"../../deploy/config.docker.yaml",
	} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			cfg, err := configs.NewConfig("agentre-server", configs.WithConfigFile(path))
			require.NoError(t, err)
			out := captureLog(t)

			got := LoadServerConfig(context.Background(), cfg)

			assert.NotEmpty(t, got.PublicURL, "示例文件要留一个能看懂的公开地址")
			assert.Empty(t, out.String(), "示例文件里不应再有搬进后台的键")
		})
	}
}

// 已经删掉的键照旧写在 yaml 里：不能让启动失败（mapstructure 忽略不认识的键），也不该
// 有任何作用——它们只由后台改，残留的取值只是没人读的死配置。
func TestLoadServerConfig_IgnoresRemovedCredentialTTLKeys(t *testing.T) {
	got := loadServerYAML(t, `  public_url: "https://server.agentre.dev"
  session:
    ttl: 999h
  device_flow:
    device_flow_ttl: 999h
    poll_interval: 999h
  token:
    access_ttl: 999h
    refresh_ttl: 999h
  webauthn:
    max_per_account: 99
`)

	assert.Equal(t, "https://server.agentre.dev", got.PublicURL)
	assert.Equal(t, "server.agentre.dev", got.WebAuthn.RPID)
}

// 令牌有效期读的是 server.token.{access_ttl,refresh_ttl}。配置中心由部署方维护，里面
// 出现本进程不认识的键是正常的（例如已经删除的 section）：mapstructure.Decode 对不
// 认识的键本就不报错，但这里钉住这一点——不认识的段不应让启动失败，也不应该悄悄顶替
// 新位置的缺省值。
func TestLoadServerConfig_UnknownSectionDoesNotBreakLoading(t *testing.T) {
	cfg, err := configs.NewConfig("agentre-server", configs.WithSource(memory.NewSource(map[string]interface{}{
		"server": map[string]interface{}{
			"jwt": map[string]interface{}{
				"active_kid": "2026-08-a",
				"keys": []interface{}{
					map[string]interface{}{
						"kid":                  "2026-08-a",
						"private_key_pem_path": "/etc/agentre-server/keys/2026-08-a.key",
						"public_key_pem_path":  "/etc/agentre-server/keys/2026-08-a.pub",
					},
				},
				"access_ttl":  "999999h",
				"refresh_ttl": "999999h",
			},
		},
	})))
	require.NoError(t, err)

	got := LoadServerConfig(context.Background(), cfg)

	assert.Empty(t, got.PublicURL, "不认识的段被忽略，其余缺省值照常补齐")
}

func TestLoadServerConfig_DoesNotReadRemovedHubRoot(t *testing.T) {
	cfg, err := configs.NewConfig("agentre-server", configs.WithSource(memory.NewSource(map[string]interface{}{
		"server": map[string]interface{}{},
		"hub":    map[string]interface{}{"public_url": "https://legacy.example"},
	})))
	assert.NoError(t, err)

	got := LoadServerConfig(context.Background(), cfg)

	assert.Empty(t, got.PublicURL)
}

// 中间件与中继心跳在闸门未装配时按「不判定」处理（判定无从做起），因此「生产上一定
// 装配」这件事必须由这里钉住：漏了它，四条鉴权路径会安静地退回封禁前的行为。
func TestRegisterDefaults_InstallsAccountGate(t *testing.T) {
	testutils.Redis(t)
	user_svc.SetGate(nil)
	t.Cleanup(func() { user_svc.SetGate(nil) })

	RegisterDefaults(&ServerConfig{})

	assert.NotNil(t, user_svc.Gate(), "RegisterDefaults 必须装配账号闸门")
}

// 组合根必须把三个 port 都接上：漏了广播出口，在线的每一端都退回 30 秒轮询；漏了租约
// 判定或「清除项目默认设备」，上行那两条路会在第一次用到时 panic。这里让漏接在装配期
// 就现形，而不是等到某一次推送。
func TestRegisterDefaults_InstallsOrgWritePorts(t *testing.T) {
	testutils.Redis(t)
	orgwrite.SetBroadcaster(nil)
	sync_svc.SetLeaseRevoker(nil)
	sync_svc.SetProjectDefaultDeviceClearer(nil)
	t.Cleanup(func() {
		orgwrite.SetBroadcaster(nil)
		sync_svc.SetLeaseRevoker(nil)
		sync_svc.SetProjectDefaultDeviceClearer(nil)
	})

	RegisterDefaults(&ServerConfig{})

	assert.True(t, orgwrite.BroadcasterInstalled(), "RegisterDefaults 必须装配 sync 版本信号的广播出口")
	assert.True(t, sync_svc.LeaseRevokerInstalled(), "RegisterDefaults 必须装配租约判定")
	assert.True(t, sync_svc.ProjectDefaultDeviceClearerInstalled(), "RegisterDefaults 必须装配清除项目默认设备")
}

// S6：服务启动不再需要任何密钥文件。配置里没有任何签名密钥，默认实例照常装配，
// 浏览器票据照常签发、照常由 server 的记录核验。
func TestRegisterDefaults_NeedsNoKeyMaterial(t *testing.T) {
	testutils.Redis(t)
	ctx := context.Background()
	cfg, err := configs.NewConfig("agentre-server", configs.WithSource(memory.NewSource(map[string]interface{}{
		"server": map[string]interface{}{},
	})))
	require.NoError(t, err)

	RegisterDefaults(LoadServerConfig(ctx, cfg))

	auth := auth_svc.Default()
	require.NotNil(t, auth)
	sid, _, err := auth.StartSession(ctx, 7)
	require.NoError(t, err)
	ticket, err := auth.IssueRelayTicket(ctx, sid, 7)
	require.NoError(t, err)
	p, err := auth.ResolveCredential(ctx, ticket.Token)
	require.NoError(t, err)
	assert.Equal(t, credstore.KindRelayClient, p.Kind)
}

// 与闸门同一个失败模式，只是这次是 service 单例：passkey_svc.Default() 在没人
// SetDefault 过时是一个 nil 接口，通行密钥的六个端点第一次被调用就空指针 panic
// ——而且只在生产上 panic，单测自己会 SetDefault(stub)，整套测试永远绿。
// repository 那一类已经由 cmd/server/repository_wiring_test.go 整类钉住，
// service 单例目前还是一条一条钉。
func TestRegisterDefaults_InstallsPasskeyService(t *testing.T) {
	testutils.Redis(t)
	passkey_svc.SetDefault(nil)
	t.Cleanup(func() { passkey_svc.SetDefault(nil) })

	RegisterDefaults(&ServerConfig{
		WebAuthn: WebAuthnConfig{RPID: "localhost", RPName: "Agentre", Origins: []string{"http://localhost"}},
	})

	assert.NotNil(t, passkey_svc.Default(), "RegisterDefaults 必须装配通行密钥服务")
}

// 端口转发的连接池与镜像那份常驻同一个失败模式：没人装配时 portforward_svc.Default()
// 是 nil，而 /fw/ 那条路由第一次被打开就空指针 panic——只在生产上 panic，单测自己
// 会 New 一个池，整套测试永远绿。
func TestRegisterDefaults_InstallsPortForwardPool(t *testing.T) {
	testutils.Redis(t)
	portforward_svc.SetDefault(nil)
	t.Cleanup(func() { portforward_svc.SetDefault(nil) })

	RegisterDefaults(&ServerConfig{})

	assert.NotNil(t, portforward_svc.Default(), "RegisterDefaults 必须装配端口转发连接池")
}

// 转发登录同一个失败模式：没人装配时 DefaultForwardAuth() 是 nil，路由层据此把
// 每一个转发请求都答成「此刻提供不了」——生产上转发域设了也用不了。
func TestRegisterDefaults_InstallsPortForwardAuth(t *testing.T) {
	testutils.Redis(t)
	portforward_svc.SetDefaultForwardAuth(nil)
	t.Cleanup(func() { portforward_svc.SetDefaultForwardAuth(nil) })

	RegisterDefaults(&ServerConfig{})

	assert.NotNil(t, portforward_svc.DefaultForwardAuth(), "RegisterDefaults 必须装配转发登录")
}

// RP ID 与允许的 origin 缺省由 public_url 推导：绝大多数部署前后端同域同端口，
// 让它们多写一遍纯属找错。
func TestLoadServerConfig_WebAuthnDefaultsDeriveFromPublicURL(t *testing.T) {
	// 走文件源而不是内存源：内存源是 JSON 编解码，表达不出 public_url 这个 yaml 键。
	path := filepath.Join(t.TempDir(), "config.yaml")
	assert.NoError(t, os.WriteFile(path, []byte(
		"env: dev\ndebug: true\nsource: file\nserver:\n  public_url: \"https://server.agentre.dev\"\n"), 0o600))
	cfg, err := configs.NewConfig("agentre-server", configs.WithConfigFile(path))
	assert.NoError(t, err)

	got := LoadServerConfig(context.Background(), cfg)

	assert.Equal(t, "server.agentre.dev", got.WebAuthn.RPID, "RP ID 是主机名，不带 scheme 和端口")
	assert.Equal(t, []string{"https://server.agentre.dev"}, got.WebAuthn.Origins)
	assert.Equal(t, "Agentre", got.WebAuthn.RPName, "没配 rp_name 时，通行密钥弹窗里显示的是产品名")
}

// 走真实 YAML 文件源，把键名钉住：开发态前端在 5174、后端在 8443，e2e 又是另一组
// 端口，只按 public_url 推一个 origin 会让本地与 e2e 全部验不过（决策 15）。运维
// 必须能把多个 origin 写进配置，键名对不上就等于这条路根本不存在。
func TestLoadServerConfig_WebAuthnIsConfigurable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	assert.NoError(t, os.WriteFile(path, []byte(
		"env: dev\ndebug: true\nsource: file\nserver:\n  public_url: \"https://server.agentre.dev\"\n"+
			"  webauthn:\n    rp_id: \"localhost\"\n    rp_name: \"Agentre Dev\"\n"+
			"    origins:\n      - \"http://localhost:5174\"\n      - \"http://localhost:8443\"\n"), 0o600))
	cfg, err := configs.NewConfig("agentre-server", configs.WithConfigFile(path))
	assert.NoError(t, err)

	got := LoadServerConfig(context.Background(), cfg)

	assert.Equal(t, "localhost", got.WebAuthn.RPID)
	assert.Equal(t, "Agentre Dev", got.WebAuthn.RPName)
	assert.Equal(t, []string{"http://localhost:5174", "http://localhost:8443"}, got.WebAuthn.Origins)
}

// 生产上一定装配:漏了它,/v1/release/latest 会在 release_svc.Release() 上拿到 nil,
// 控制器眼下会把它当「不知道」处理而不炸,但那样这条链路就从来没有真的跑起来过。
func TestRegisterDefaults_InstallsReleaseService(t *testing.T) {
	testutils.Redis(t)
	release_svc.SetDefault(nil)
	t.Cleanup(func() { release_svc.SetDefault(nil) })

	RegisterDefaults(&ServerConfig{})

	assert.NotNil(t, release_svc.Release(), "RegisterDefaults 必须装配 release 服务")
}

// Cookie 上的 Secure 由 public_url 的 scheme 决定，不是一个独立的开关。
//
// 两者对不上时没有任何一层会报错，症状还都不像配置问题：https 上关掉 Secure 是一次
// 静默降级；http 上开着 Secure 则是浏览器根本不回传 cookie，表现为「登录了但一直没
// 登上」。既然写错的两种方式都无声,就别留下写错的余地——与 webauthn 的 rp_id /
// origins 同一个处理。
func TestLoadServerConfig_InsecureCookiesFollowPublicURLScheme(t *testing.T) {
	load := func(t *testing.T, body string) *ServerConfig {
		t.Helper()
		path := filepath.Join(t.TempDir(), "config.yaml")
		assert.NoError(t, os.WriteFile(path,
			[]byte("env: dev\ndebug: true\nsource: file\nserver:\n"+body), 0o600))
		cfg, err := configs.NewConfig("agentre-server", configs.WithConfigFile(path))
		assert.NoError(t, err)
		return LoadServerConfig(context.Background(), cfg)
	}

	assert.True(t, load(t, "  public_url: \"http://localhost:8443\"\n").InsecureCookies,
		"http 上必须去掉 Secure，否则浏览器不回传 cookie，登录永远不生效")
	assert.False(t, load(t, "  public_url: \"https://server.agentre.dev\"\n").InsecureCookies,
		"https 上必须带 Secure")

	// 配置里写死的开关不再有话语权：留着它就等于留着「和 scheme 写反」这一种配错法。
	assert.False(t, load(t,
		"  public_url: \"https://server.agentre.dev\"\n  insecure_cookies: true\n").InsecureCookies,
		"insecure_cookies 已不是配置项，https 上写 true 也不该关掉 Secure")

	// public_url 缺失或不是个 http(s) 地址时按安全的一侧兜底：宁可 cookie 带 Secure
	// 让人当场看见登录不生效，也不要在一台不知道自己是谁的服务上悄悄发出裸 cookie。
	assert.False(t, load(t, "  public_url: \"\"\n").InsecureCookies)
}

// 写请求的来源校验（规格 2026-09-21-port-forward-subdomain「控制台加固」）缺
// Sec-Fetch-Site 时退回校验 Origin：「必须等于控制台自己的 origin 或已配置的
// origins」。两者是并集——配了 webauthn.origins（开发态的 5174、e2e 端口）不能把
// public_url 自己那个 origin 挤出去，否则控制台自己发的写请求在不带 Fetch Metadata
// 的浏览器上会被 403。
func TestServerConfig_ConsoleOriginsAreThePublicOriginPlusConfiguredOnes(t *testing.T) {
	cfg := &ServerConfig{
		PublicURL: "https://app.agentre.dev/",
		WebAuthn:  WebAuthnConfig{Origins: []string{"http://localhost:5174", "https://app.agentre.dev"}},
	}
	assert.Equal(t, []string{"https://app.agentre.dev", "http://localhost:5174"}, cfg.ConsoleOrigins())

	assert.Equal(t, []string{"http://localhost:5174"},
		(&ServerConfig{WebAuthn: WebAuthnConfig{Origins: []string{"http://localhost:5174"}}}).ConsoleOrigins(),
		"public_url 没配时只剩配置里那几条")
}

// 供应商 key 的加密密钥（规格 2026-11-25「凭据 › server」）：来自 server 配置、不进
// 数据库。走真实 YAML 文件源把键名钉住；env 覆盖给 compose / k8s secret 那条路。
const (
	testProviderKey      = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // base64("0123456789abcdef0123456789abcdef")
	testOldProviderKey   = "ZmVkY2JhOTg3NjU0MzIxMGZlZGNiYTk4NzY1NDMyMTA=" // base64("fedcba9876543210fedcba9876543210")
	testOlderProviderKey = "YWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWE=" // base64("a" * 32)
)

func loadServerYAML(t *testing.T, serverYAML string) *ServerConfig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("env: dev\ndebug: true\nsource: file\nserver:\n"+serverYAML), 0o600))
	cfg, err := configs.NewConfig("agentre-server", configs.WithConfigFile(path))
	require.NoError(t, err)
	return LoadServerConfig(context.Background(), cfg)
}

// 主密钥的解析与校验在迁移之后（engine_svc.InstallMasterKey），LoadServerConfig 只留
// 原文：把键名与 env 覆盖钉住，别再把密钥提前解析或清空。
func TestLoadServerConfig_KeepsEncryptionKeyRaw(t *testing.T) {
	got := loadServerYAML(t, "  encryption_key: \""+testProviderKey+"\"\n")

	assert.Equal(t, testProviderKey, got.EncryptionKey)
}

func TestLoadServerConfig_EncryptionKeyFromEnv(t *testing.T) {
	t.Setenv("AGENTRE_SERVER_ENCRYPTION_KEY", testProviderKey)

	got := loadServerYAML(t, "  public_url: \"http://localhost:8443\"\n")

	assert.Equal(t, testProviderKey, got.EncryptionKey)
}

// 轮换用的旧密钥：配置与 env 都是逗号分隔的一串，env 整份覆盖配置。原文原样留着，
// 由迁移之后的安装步骤解析，出错也只在那里发生。
func TestLoadServerConfig_KeepsEncryptionOldKeysRaw(t *testing.T) {
	current := "  encryption_key: \"" + testProviderKey + "\"\n"
	for name, tc := range map[string]struct {
		yaml, env, want string
	}{
		"one in yaml":       {current + "  encryption_old_keys: \"" + testOldProviderKey + "\"\n", "", testOldProviderKey},
		"several in yaml":   {current + "  encryption_old_keys: \"" + testOldProviderKey + ", " + testOlderProviderKey + ",\"\n", "", testOldProviderKey + ", " + testOlderProviderKey + ","},
		"several in env":    {current, testOldProviderKey + "," + testOlderProviderKey, testOldProviderKey + "," + testOlderProviderKey},
		"env replaces yaml": {current + "  encryption_old_keys: \"not-a-key\"\n", testOldProviderKey, testOldProviderKey},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AGENTRE_SERVER_ENCRYPTION_OLD_KEYS", tc.env)

			got := loadServerYAML(t, tc.yaml)

			assert.Equal(t, testProviderKey, got.EncryptionKey)
			assert.Equal(t, tc.want, got.EncryptionOldKeys)
			keys, err := providerkey.ParseKeys(got.EncryptionKey, strings.Split(got.EncryptionOldKeys, ",")...)
			require.NoError(t, err)
			assert.True(t, keys.HasOldKeys(), "原文交给安装步骤后仍然是一套能解开旧密文的密钥")
		})
	}
}

// 解析失败的原文会进启动失败的日志，yaml 的报错带着标量的开头几个字符。旧密钥因此是一个
// 字符串而不是列表：写成单个值就是合法配置，误写成列表时报错里也没有任何取值。
func TestServerConfig_GivenOldKeysWrittenAsAList_ThenTheErrorDoesNotEchoThem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("env: dev\ndebug: true\nsource: file\nserver:\n"+
		"  encryption_old_keys: [\""+testOldProviderKey+"\"]\n"), 0o600))
	cfg, err := configs.NewConfig("agentre-server", configs.WithConfigFile(path))
	require.NoError(t, err)

	err = cfg.Scan(context.Background(), "server", &ServerConfig{})

	require.Error(t, err)
	assert.NotContains(t, err.Error(), testOldProviderKey[:4])
}

// 改名后只认新名字：旧名字写进配置文件或 env 都不再被读取（也不报错）。旧名字写成分片
// 拼接，免得旧配置名重新出现在仓库里（验收用 grep 守着）。
func TestLoadServerConfig_GivenThePreviousEncryptionKeyNames_ThenTheyAreNotRead(t *testing.T) {
	oldYAML := "provider_key_" + "encryption_key"
	oldOldYAML := "provider_key_" + "encryption_old_keys"
	oldEnv := "AGENTRE_SERVER_" + "PROVIDER_KEY_" + "ENCRYPTION_KEY"
	oldOldEnv := "AGENTRE_SERVER_" + "PROVIDER_KEY_" + "ENCRYPTION_OLD_KEYS"
	t.Setenv(oldEnv, testProviderKey)
	t.Setenv(oldOldEnv, testOldProviderKey)

	got := loadServerYAML(t, "  "+oldYAML+": \""+testProviderKey+"\"\n"+
		"  "+oldOldYAML+": \""+testOldProviderKey+"\"\n")

	assert.Empty(t, got.EncryptionKey)
	assert.Empty(t, got.EncryptionOldKeys)
}

// 没配密钥照常加载：没有任何 key 要加解密的部署（全新库、e2e）用不着它。真需要它的
// 时候——启动检查看到库里有密文、要写入一把 key、要读出一段密文——在那一刻报
// providerkey.ErrNotConfigured，绝不退回明文存储。
func TestLoadServerConfig_GivenNoEncryptionKey_ThenLoadsWithoutKeys(t *testing.T) {
	got := loadServerYAML(t, "  public_url: \"http://localhost:8443\"\n")

	assert.Empty(t, got.EncryptionKey)
	assert.Empty(t, got.EncryptionOldKeys)
}

// Cipher 必须等迁移之后的 engine_svc.InstallMasterKey 用库里的校验值确认过密钥才装；
// 在 RegisterDefaults 里提前装，配错密钥的 server 会在启动检查之前就已经能加解密。
func TestRegisterDefaults_DoesNotInstallProviderKeyCipher(t *testing.T) {
	testutils.Redis(t)
	providerkey.SetDefault(nil)
	t.Cleanup(func() { providerkey.SetDefault(nil) })

	RegisterDefaults(&ServerConfig{})

	assert.Nil(t, providerkey.Default(),
		"RegisterDefaults 不再装供应商 key 的 Cipher，交给 InstallMasterKey")
	assert.Nil(t, providerkey.CipherFor(providerkey.PurposeAutomationWebhook),
		"RegisterDefaults 也不得装主密钥集")
}

func TestRegisterDefaults_InstallsPluginUIServiceOnSharedVolume(t *testing.T) {
	testutils.Redis(t)
	prev := plugin_ui_svc.Default()
	plugin_ui_svc.SetDefault(nil)
	t.Cleanup(func() { plugin_ui_svc.SetDefault(prev) })

	gitDir := filepath.Join(t.TempDir(), "git")
	RegisterDefaults(&ServerConfig{Git: GitConfig{DataDir: gitDir}})

	require.NotNil(t, plugin_ui_svc.Default(), "RegisterDefaults 必须装配插件界面服务")
}

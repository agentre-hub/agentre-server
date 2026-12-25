// Command webe2e creates and removes the minimum authentication fixture needed
// by the real-browser E2E track. Every row and Redis key is scoped to one run.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/database/redis"
	goredis "github.com/redis/go-redis/v9"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	serversession "github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_preinstall_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_ui_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/setting_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
	"github.com/agentre-hub/agentre-server/migrations"
)

func accountEmail(runID string) string { return "webe2e-" + runID + "@e2e.invalid" }
func sessionSID(runID string) string   { return "webe2e-" + runID }

func rateLimitClientIP(runID string) string {
	sum := sha256.Sum256([]byte(runID))
	return fmt.Sprintf("198.18.%d.%d", sum[0], sum[1])
}

func redisKeys(runID string) []string {
	return []string{"session:" + sessionSID(runID), "rl:authz:" + rateLimitClientIP(runID)}
}

func cleanupRedisKeys(runID string, userID int64, userFound bool) []string {
	keys := redisKeys(runID)
	if userFound {
		keys = append(keys, "user_sessions:"+strconv.FormatInt(userID, 10))
	}
	return keys
}

// flowFingerprint is the non-secret run handle that the browser must send to
// the device authorize endpoint. It lets cleanup find even an unapproved flow.
func flowFingerprint(runID string) string { return "webe2e-flow-" + runID }

type browserSession struct {
	SID       string `json:"sid"`
	CSRFToken string `json:"csrf_token"`
}

// fixtureTable 是清理与复点共用的一份表清单：同一张表的 DELETE 与
// SELECT count(*) 只差那一句动词，写两份平行清单就是两份会漂的机会（漏掉一张表
// = 残留清不掉，或者清了不复点）。device_tokens 与 device_flow_codes 的取行方式
// 各自特殊，在 runCleanup 里各自分支，这两张表的 del / cnt 因而留空。
type fixtureTable struct {
	name string
	del  string
	cnt  string
}

func fixtureTables() []fixtureTable {
	return []fixtureTable{
		{"device_tokens", `DELETE FROM device_tokens WHERE device_id IN (SELECT id FROM devices WHERE user_id = ?)`, `SELECT count(*) FROM device_tokens WHERE device_id IN (?)`},
		{"device_flow_codes", "", ""},
		{"device_local_paths", `DELETE FROM device_local_paths WHERE user_id = ?`, `SELECT count(*) FROM device_local_paths WHERE user_id = ?`},
		{"sync_device_states", `DELETE FROM sync_device_states WHERE user_id = ?`, `SELECT count(*) FROM sync_device_states WHERE user_id = ?`},
		{"sync_avatars", `DELETE FROM sync_avatars WHERE user_id = ?`, `SELECT count(*) FROM sync_avatars WHERE user_id = ?`},
		{"sync_objects", `DELETE FROM sync_objects WHERE user_id = ?`, `SELECT count(*) FROM sync_objects WHERE user_id = ?`},
		{"sync_account_seqs", `DELETE FROM sync_account_seqs WHERE user_id = ?`, `SELECT count(*) FROM sync_account_seqs WHERE user_id = ?`},
		{"agent_session_saves", `DELETE FROM agent_session_saves WHERE user_id = ?`, `SELECT count(*) FROM agent_session_saves WHERE user_id = ?`},
		{"agent_sessions", `DELETE FROM agent_sessions WHERE user_id = ?`, `SELECT count(*) FROM agent_sessions WHERE user_id = ?`},
		{"agent_session_durable_frames", `DELETE FROM agent_session_durable_frames WHERE user_id = ?`, `SELECT count(*) FROM agent_session_durable_frames WHERE user_id = ?`},
		{"agent_session_delete_todos", `DELETE FROM agent_session_delete_todos WHERE user_id = ?`, `SELECT count(*) FROM agent_session_delete_todos WHERE user_id = ?`},
		// 审阅附件（account_id）与 git 托管仓库（user_id）没有指向 users 的外键，必须按账号清掉。
		{"review_attachments", `DELETE FROM review_attachments WHERE account_id = ?`, `SELECT count(*) FROM review_attachments WHERE account_id = ?`},
		{"git_repos", `DELETE FROM git_repos WHERE user_id = ?`, `SELECT count(*) FROM git_repos WHERE user_id = ?`},
		{"personal_tokens", `DELETE FROM personal_tokens WHERE user_id = ?`, `SELECT count(*) FROM personal_tokens WHERE user_id = ?`},
		// 通行密钥：webauthn_credentials 没有指向 users 的外键（账号基线
		// 202612010101 刻意不建），删账号不会带走它。不在这里删一次，凭证行就永久
		// 留在专库里，账号却已经不存在了。
		{"webauthn_credentials", `DELETE FROM webauthn_credentials WHERE user_id = ?`, `SELECT count(*) FROM webauthn_credentials WHERE user_id = ?`},
		// port_forward_links（设备基线 202612010102）也没有指向 users 的外键，同一个理由：
		// 不在这里删一次，前缀行就永久留在专库里（本轮已实证一轮 run 留下 5 行残留）。
		{"port_forward_links", `DELETE FROM port_forward_links WHERE user_id = ?`, `SELECT count(*) FROM port_forward_links WHERE user_id = ?`},
		// 应用分享与网页内容同样没有指向 users 的外键，清理时需显式按 user_id 回收。
		{"app_share_contents", `DELETE FROM app_share_contents WHERE user_id = ?`, `SELECT count(*) FROM app_share_contents WHERE user_id = ?`},
		{"app_shares", `DELETE FROM app_shares WHERE user_id = ?`, `SELECT count(*) FROM app_shares WHERE user_id = ?`},
		// device_facts（设备基线 202612010102）同样没有外键：设备情况上报按 device_id 一台一行，
		// 不在这里删，测试账号的设备删掉之后它的最后一份上报就永久留在专库里。
		{"device_facts", `DELETE FROM device_facts WHERE user_id = ?`, `SELECT count(*) FROM device_facts WHERE user_id = ?`},
		// 自动化三张表（202612160101）也都没有指向 users 的外键：运行记录、收件箱事件
		// 与 Webhook 地址按 user_id 归属，账号删掉后仍会留在专库里，清理时必须先按轮次删掉。
		{"automation_runs", `DELETE FROM automation_runs WHERE user_id = ?`, `SELECT count(*) FROM automation_runs WHERE user_id = ?`},
		{"automation_inbox_events", `DELETE FROM automation_inbox_events WHERE user_id = ?`, `SELECT count(*) FROM automation_inbox_events WHERE user_id = ?`},
		{"automation_webhooks", `DELETE FROM automation_webhooks WHERE user_id = ?`, `SELECT count(*) FROM automation_webhooks WHERE user_id = ?`},
		// 预装记录与插件界面文件没有指向 users 的外键；文件正文在本轮目录里，随它一起丢弃。
		{"plugin_preinstalls", `DELETE FROM plugin_preinstalls WHERE user_id = ?`, `SELECT count(*) FROM plugin_preinstalls WHERE user_id = ?`},
		{"plugin_ui_files", `DELETE FROM plugin_ui_files WHERE user_id = ?`, `SELECT count(*) FROM plugin_ui_files WHERE user_id = ?`},
		{"devices", `DELETE FROM devices WHERE user_id = ?`, `SELECT count(*) FROM devices WHERE user_id = ?`},
		{"user_identities", `DELETE FROM user_identities WHERE user_id = ?`, `SELECT count(*) FROM user_identities WHERE user_id = ?`},
		{"users", `DELETE FROM users WHERE id = ?`, `SELECT count(*) FROM users WHERE id = ?`},
	}
}

// Oracle queries deliberately select state only. Bearer codes, token hashes,
// JTIs, cookies, and CSRF values cannot enter its JSON output.
const oracleIdentityQuery = `SELECT count(*) FROM users WHERE id = ? AND email = ?`

const (
	oracleFlowsQuery       = `SELECT device_kind, authorized_user_id, approved_at, consumed_at, denied_at, expires_at FROM device_flow_codes WHERE authorized_user_id = ? OR client_fingerprint = ?`
	oracleDevicesQuery     = `SELECT id, kind, status FROM devices WHERE user_id = ?`
	oracleTokensQuery      = `SELECT dt.device_id, dt.refresh_expires_at, dt.last_used_at, dt.revoked_at FROM device_tokens dt JOIN devices d ON d.id = dt.device_id WHERE d.user_id = ?`
	oracleSyncObjectsQuery = `SELECT sync_id, kind, version, deleted_at FROM sync_objects WHERE user_id = ? ORDER BY kind, sync_id`
)

type seedResult struct {
	RunID           string         `json:"run_id"`
	UserID          int64          `json:"user_id"`
	Email           string         `json:"email"`
	FlowFingerprint string         `json:"flow_fingerprint"`
	BrowserSession  browserSession `json:"session"`
}

type sqlStep struct {
	Name string
	SQL  string
}

// flowSelection 是 device_flow_codes 那一张表的「哪几行属于本轮 run」的片段：
// 账号找到了就按授权账号或指纹，否则只能按指纹（连 flow 都没批准过）。
func flowSelection(userFound bool) string {
	if !userFound {
		return `device_flow_codes WHERE client_fingerprint = ?`
	}
	return `device_flow_codes WHERE authorized_user_id = ? OR client_fingerprint = ?`
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "seed":
		err = runSeed(os.Args[2:])
	case "settings":
		err = runSettings(os.Args[2:])
	case "cleanup":
		err = runCleanup(os.Args[2:])
	case "oracle":
		err = runOracle(os.Args[2:])
	case "conversation":
		err = runConversation(os.Args[2:], os.Stdin)
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "webe2e %s: %v\n", os.Args[1], err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `webe2e — isolated real-storage E2E fixture

  webe2e settings --dsn DSN --redis-addr HOST:PORT --run-id ID
  webe2e seed    --dsn DSN --redis-addr HOST:PORT [--redis-password PW --redis-db N] --run-id ID
  webe2e cleanup --dsn DSN --redis-addr HOST:PORT [--redis-password PW --redis-db N] --run-id ID
  webe2e oracle  --dsn DSN --run-id ID --user-id ID
  webe2e conversation --dsn DSN --redis-addr HOST:PORT --run-id ID < conversation.json
`)
}

func openDB(dsn string) (*gorm.DB, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, fmt.Errorf("--dsn is required")
	}
	gdb, err := gorm.Open(mysql.Open(dsn), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		return nil, fmt.Errorf("connect mysql: %w", err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		return nil, err
	}
	if err := sqlDB.Ping(); err != nil {
		return nil, fmt.Errorf("ping mysql: %w", err)
	}
	return gdb, nil
}

// stores 是 seed / cleanup 共用的前奏产物：一条 MySQL 连接、一条 Redis 连接，与
// 本轮 run id。
type stores struct {
	gdb   *gorm.DB
	rc    *goredis.Client
	runID string
}

// openStores 解析 seed / cleanup 共用的三件套（--dsn / --run-id / redis），连上
// MySQL 与 Redis 并各 ping 一次。两处前奏此前逐字重复，漏掉一次 ping 的后果是
// 后面每个查询各报一次「连不上」。
func openStores(name, runIDUsage string, args []string) (*stores, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	dsn := fs.String("dsn", os.Getenv("WEBE2E_DSN"), "MySQL DSN")
	runID := fs.String("run-id", "", runIDUsage)
	redisAddr := fs.String("redis-addr", os.Getenv("WEBE2E_REDIS_ADDR"), "Redis host:port")
	redisPassword := fs.String("redis-password", os.Getenv("WEBE2E_REDIS_PASSWORD"), "Redis password")
	redisDB := fs.Int("redis-db", 0, "Redis db number")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(*runID) == "" {
		return nil, fmt.Errorf("--run-id is required")
	}
	gdb, err := openDB(*dsn)
	if err != nil {
		return nil, err
	}
	rc := goredis.NewClient(&goredis.Options{Addr: *redisAddr, Password: *redisPassword, DB: *redisDB})
	if err := rc.Ping(context.Background()).Err(); err != nil {
		_ = rc.Close()
		return nil, fmt.Errorf("ping redis: %w", err)
	}
	return &stores{gdb: gdb, rc: rc, runID: *runID}, nil
}

func runSeed(args []string) error {
	st, err := openStores("seed", "unique id for this run", args)
	if err != nil {
		return err
	}
	defer func() { _ = st.rc.Close() }()
	gdb, rc, runID := st.gdb, st.rc, st.runID

	now := time.Now().UnixMilli()
	out := &seedResult{RunID: runID, Email: accountEmail(runID), FlowFingerprint: flowFingerprint(runID)}
	userID, err := seedAccount(context.Background(), gdb, out.Email, "webe2e "+runID, now)
	if err != nil {
		return err
	}
	out.UserID = userID

	csrf, err := randomToken()
	if err != nil {
		return err
	}
	out.BrowserSession = browserSession{SID: sessionSID(runID), CSRFToken: csrf}
	body, err := json.Marshal(serversession.Session{UserID: out.UserID, CSRFToken: csrf, CreatedAt: now})
	if err != nil {
		return err
	}
	if err := preinstallBundled(context.Background(), gdb, rc, os.Getenv("WEBE2E_GIT_DATA_DIR"), out.UserID); err != nil {
		_ = unseedAccount(context.Background(), gdb, out.UserID)
		return err
	}
	const sessionTTL = 14 * 24 * time.Hour
	if err := rc.Set(context.Background(), redisKeys(runID)[0], body, sessionTTL).Err(); err != nil {
		_ = unseedAccount(context.Background(), gdb, out.UserID)
		return fmt.Errorf("seed browser session: %w", err)
	}
	return emit(out)
}

// seedAccount creates the run's account the way production account creation
// (user_svc) leaves it: the users row plus its sync_account_seqs row, in one
// transaction, through the same EnsureSeq. It returns the account id.
func seedAccount(ctx context.Context, gdb *gorm.DB, email, displayName string, now int64) (int64, error) {
	user := struct {
		ID          int64  `gorm:"column:id;primaryKey;autoIncrement"`
		Email       string `gorm:"column:email"`
		DisplayName string `gorm:"column:display_name"`
		AvatarURL   string `gorm:"column:avatar_url"`
		Status      int    `gorm:"column:status"`
		Createtime  int64  `gorm:"column:createtime"`
		Updatetime  int64  `gorm:"column:updatetime"`
	}{Email: email, DisplayName: displayName, Status: 1, Createtime: now, Updatetime: now}
	err := gdb.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Table("users").Create(&user).Error; err != nil {
			return fmt.Errorf("insert user: %w", err)
		}
		if err := sync_repo.NewSyncState().EnsureSeq(db.WithContextDB(ctx, tx), user.ID); err != nil {
			return fmt.Errorf("insert account version seq: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return user.ID, nil
}

// preinstallBundled 接着做生产建号之后的那一步（user_svc 经 BundledPluginEnsurer 调的同一个
// 方法）：预装随产品附带的插件，界面文件写进正式 server 用的那个目录。
func preinstallBundled(ctx context.Context, gdb *gorm.DB, rc *goredis.Client, gitDataDir string, userID int64) error {
	if gitDataDir == "" {
		return errors.New("WEBE2E_GIT_DATA_DIR is required to preinstall the bundled plugins")
	}
	redis.SetDefault(rc)
	sync_repo.RegisterSyncObject(sync_repo.NewSyncObject())
	sync_repo.RegisterSyncState(sync_repo.NewSyncState())
	plugin_ui_repo.RegisterFile(plugin_ui_repo.NewFile())
	plugin_preinstall_repo.RegisterPreinstall(plugin_preinstall_repo.NewPreinstall())
	svc := plugin_ui_svc.New(plugin_ui_svc.Config{DataDir: plugin_ui_svc.DataDirFromGitDir(gitDataDir)})
	if err := svc.EnsureBundled(db.WithContextDB(ctx, gdb), userID); err != nil {
		return fmt.Errorf("preinstall bundled plugins: %w", err)
	}
	return nil
}

// unseedAccount removes what the earlier seed steps created when a later one fails.
// The users row goes last: cleanup finds a run through it, so a row left behind
// here could never be reached again.
func unseedAccount(ctx context.Context, gdb *gorm.DB, userID int64) error {
	for _, table := range []string{"plugin_preinstalls", "plugin_ui_files", "sync_objects", "sync_account_seqs"} {
		if err := gdb.WithContext(ctx).Exec("DELETE FROM "+table+" WHERE user_id = ?", userID).Error; err != nil {
			return err
		}
	}
	return gdb.WithContext(ctx).Exec(`DELETE FROM users WHERE id = ?`, userID).Error
}

// settingsResult 是 settings 命令的 JSON 输出：写了哪个分节、写进去的原值。
type settingsResult struct {
	Section string          `json:"section"`
	Values  json.RawMessage `json:"values"`
	Network json.RawMessage `json:"network,omitempty"`
}

// e2ePortForwardDomain 是 E2E 专用的应用分享 / 端口转发基础域名：
// 符合两级 DNS 域名校验、不覆盖控制台回环主机（127.0.0.1 / localhost），且 Chromium 对 *.localhost 原生解析到 127.0.0.1。
const e2ePortForwardDomain = "fw.localhost"

// e2eRateLimit 是原 configs/config.e2e.example.yaml 里 server.rate_limit 的余量。一轮 e2e
// 从同一个回环地址连续做几次设备授权，生产缺省（3 次/分）会让它在几分钟内 429。
func e2eRateLimit() runtimesettings.RateLimit {
	return runtimesettings.RateLimit{
		AuthorizePerIP:            30,
		GithubAuthorizePerIP:      100,
		GithubCallbackPerIP:       100,
		PasskeyRegisterPerIP:      100,
		PasskeyRegisterPerAccount: 100,
		PasskeyLoginPerIP:         100,
		IntrospectPerAccount:      300,
		EngineLeasePerDevice:      300,
		AutomationHookPerIP:       300,
		AutomationHookPerToken:    300,
	}
}

// migrate 是 server 启动时跑的同一处迁移入口（cmd/server/main.go 的 RunMigrations），
// 做成变量是为了让单测能换掉它。
var migrate = migrations.RunMigrations

// runSettings 把 e2e 限流额度与转发域写进数据库。命令只用在专库上，且在正式 server 启动前
// 跑：设置由 server 启动时装载，写完只需一次。WEBE2E_PORT_FORWARD_DOMAIN 换一个转发域。
func runSettings(args []string) error {
	st, err := openStores("settings", "id of the run these settings are prepared for", args)
	if err != nil {
		return err
	}
	defer func() { _ = st.rc.Close() }()
	domain := os.Getenv("WEBE2E_PORT_FORWARD_DOMAIN")
	if domain == "" {
		domain = e2ePortForwardDomain
	}
	out, err := applyRuntimeSettings(context.Background(), st.gdb, domain)
	if err != nil {
		return err
	}
	return emit(out)
}

// applyRuntimeSettings 先跑一遍迁移再写 e2e 缺省的限流额度：全新的 e2e 专库（CI 里就是）
// 还没有 server_settings 表，而 settings 命令排在 server 启动之前、只能自己先把表建好。
// RunMigrations 走 gormigrate 的账本和 MySQL named lock，幂等、可并发，随后的 server
// 启动或另一轮并发 run 再跑一遍都是安全的。值与后台保存走同一套 ApplySection /
// Validate，写过的值再写一遍同样幂等。
func applyRuntimeSettings(ctx context.Context, gdb *gorm.DB, portForwardDomain string) (settingsResult, error) {
	if err := migrate(gdb); err != nil {
		return settingsResult{}, fmt.Errorf("migrate e2e database: %w", err)
	}
	res, err := writeRateLimit(ctx, gdb, e2eRateLimit())
	if err != nil {
		return settingsResult{}, err
	}
	networkRaw, err := writeNetwork(ctx, gdb, portForwardDomain)
	if err != nil {
		return settingsResult{}, err
	}
	res.Network = networkRaw
	return res, nil
}

func writeNetwork(ctx context.Context, gdb *gorm.DB, portForwardDomain string) (json.RawMessage, error) {
	seedValue := runtimesettings.Defaults()
	seedValue.PortForwardDomain = portForwardDomain
	raw, err := runtimesettings.SectionJSON(seedValue, runtimesettings.SectionNetwork)
	if err != nil {
		return nil, fmt.Errorf("encode e2e network settings: %w", err)
	}
	values, err := runtimesettings.ApplySection(runtimesettings.Defaults(), runtimesettings.SectionNetwork, raw)
	if err != nil {
		return nil, fmt.Errorf("apply e2e network settings: %w", err)
	}
	if errs := runtimesettings.Validate(runtimesettings.SectionNetwork, values, "127.0.0.1"); len(errs) > 0 {
		return nil, fmt.Errorf("e2e network settings are invalid: %+v", errs)
	}
	value, err := runtimesettings.SectionJSON(values, runtimesettings.SectionNetwork)
	if err != nil {
		return nil, fmt.Errorf("encode network section: %w", err)
	}
	if err := setting_repo.NewSetting().Upsert(
		db.WithContextDB(ctx, gdb), runtimesettings.SectionNetwork, value, 0,
	); err != nil {
		return nil, fmt.Errorf("upsert network setting: %w", err)
	}
	return value, nil
}

func writeRateLimit(ctx context.Context, gdb *gorm.DB, rl runtimesettings.RateLimit) (settingsResult, error) {
	// 先按规范的限流分节形状编码，再解回来：字段名由 runtimesettings 一处定，这里不抄第二遍。
	seedValue := runtimesettings.Defaults()
	seedValue.RateLimit = rl
	raw, err := runtimesettings.SectionJSON(seedValue, runtimesettings.SectionRateLimit)
	if err != nil {
		return settingsResult{}, fmt.Errorf("encode e2e rate limits: %w", err)
	}
	values, err := runtimesettings.ApplySection(runtimesettings.Defaults(), runtimesettings.SectionRateLimit, raw)
	if err != nil {
		return settingsResult{}, fmt.Errorf("apply e2e rate limits: %w", err)
	}
	if errs := runtimesettings.Validate(runtimesettings.SectionRateLimit, values, ""); len(errs) > 0 {
		return settingsResult{}, fmt.Errorf("e2e rate limits are out of range: %+v", errs)
	}
	value, err := runtimesettings.SectionJSON(values, runtimesettings.SectionRateLimit)
	if err != nil {
		return settingsResult{}, fmt.Errorf("encode rate_limit section: %w", err)
	}
	// updated_by 0：这是测试夹具的一次写入，后台审计里没有对应的管理员操作。
	if err := setting_repo.NewSetting().Upsert(
		db.WithContextDB(ctx, gdb), runtimesettings.SectionRateLimit, value, 0,
	); err != nil {
		return settingsResult{}, fmt.Errorf("upsert rate_limit setting: %w", err)
	}
	return settingsResult{Section: runtimesettings.SectionRateLimit, Values: value}, nil
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)), nil
}

type cleanupResult struct {
	RunID   string           `json:"run_id"`
	UserID  int64            `json:"user_id"`
	Found   bool             `json:"found"`
	Deleted map[string]int64 `json:"deleted"`
	Residue map[string]int64 `json:"residue"`
}

func runUserIDs(gdb *gorm.DB, runID string) ([]int64, error) {
	var ids []int64
	if err := gdb.Raw(`SELECT id FROM users WHERE email = ?`, accountEmail(runID)).Scan(&ids).Error; err != nil {
		return nil, fmt.Errorf("find run user: %w", err)
	}
	return ids, nil
}

func runCleanup(args []string) error {
	st, err := openStores("cleanup", "run id used at seed time", args)
	if err != nil {
		return err
	}
	defer func() { _ = st.rc.Close() }()
	gdb, rc, runID := st.gdb, st.rc, st.runID

	out := &cleanupResult{RunID: runID, Deleted: map[string]int64{}, Residue: map[string]int64{}}
	ids, err := runUserIDs(gdb, runID)
	if err != nil {
		return err
	}
	if len(ids) > 1 {
		return fmt.Errorf("run has %d users; refusing ambiguous cleanup", len(ids))
	}
	var deviceIDs []int64
	if len(ids) == 1 {
		out.Found, out.UserID = true, ids[0]
		if err := gdb.Raw(`SELECT id FROM devices WHERE user_id = ?`, out.UserID).Scan(&deviceIDs).Error; err != nil {
			return fmt.Errorf("find run devices: %w", err)
		}
	}

	for _, t := range fixtureTables() {
		var res *gorm.DB
		switch t.name {
		case "device_flow_codes":
			selection := flowSelection(out.Found)
			if out.Found {
				res = gdb.Exec("DELETE FROM "+selection, out.UserID, flowFingerprint(runID))
			} else {
				res = gdb.Exec("DELETE FROM "+selection, flowFingerprint(runID))
			}
		default:
			if !out.Found {
				continue
			}
			res = gdb.Exec(t.del, out.UserID)
		}
		if res.Error != nil {
			return fmt.Errorf("delete %s: %w", t.name, res.Error)
		}
		out.Deleted[t.name] = res.RowsAffected
	}
	keys := cleanupRedisKeys(runID, out.UserID, out.Found)
	if err := rc.Del(context.Background(), keys...).Err(); err != nil {
		return fmt.Errorf("delete run redis keys: %w", err)
	}

	for _, t := range fixtureTables() {
		var n int64
		var query *gorm.DB
		switch t.name {
		case "device_tokens":
			if len(deviceIDs) == 0 {
				out.Residue[t.name] = 0
				continue
			}
			query = gdb.Raw(t.cnt, deviceIDs)
		case "device_flow_codes":
			selection := flowSelection(out.Found)
			if out.Found {
				query = gdb.Raw("SELECT count(*) FROM "+selection, out.UserID, flowFingerprint(runID))
			} else {
				query = gdb.Raw("SELECT count(*) FROM "+selection, flowFingerprint(runID))
			}
		default:
			if !out.Found {
				out.Residue[t.name] = 0
				continue
			}
			query = gdb.Raw(t.cnt, out.UserID)
		}
		if err := query.Scan(&n).Error; err != nil {
			return fmt.Errorf("recount %s: %w", t.name, err)
		}
		out.Residue[t.name] = n
	}
	keyNames := []string{"session", "rate_limit"}
	if out.Found {
		keyNames = append(keyNames, "session_index")
	}
	for i, name := range keyNames {
		exists, err := rc.Exists(context.Background(), keys[i]).Result()
		if err != nil {
			return fmt.Errorf("recount %s: %w", name, err)
		}
		out.Residue[name] = exists
	}
	if err := emit(out); err != nil {
		return err
	}
	return validateNoResidue(out.Residue)
}

func validateNoResidue(residue map[string]int64) error {
	var names []string
	for name, count := range residue {
		if count > 0 {
			names = append(names, fmt.Sprintf("%s=%d", name, count))
		}
	}
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	return fmt.Errorf("run residue remains: %s", strings.Join(names, ", "))
}

type flowState struct {
	DeviceKind       string `json:"device_kind"`
	AuthorizedUserID int64  `json:"authorized_user_id"`
	ApprovedAt       int64  `json:"approved_at"`
	ConsumedAt       int64  `json:"consumed_at"`
	DeniedAt         int64  `json:"denied_at"`
	ExpiresAt        int64  `json:"expires_at"`
}

type deviceState struct {
	ID     int64  `json:"id"`
	Kind   string `json:"kind"`
	Status int    `json:"status"`
}

type tokenState struct {
	DeviceID         int64 `json:"device_id"`
	RefreshExpiresAt int64 `json:"refresh_expires_at"`
	LastUsedAt       int64 `json:"last_used_at"`
	RevokedAt        int64 `json:"revoked_at"`
}

type syncObjectState struct {
	SyncID    string `json:"sync_id"`
	Kind      string `json:"kind"`
	Version   int64  `json:"version"`
	DeletedAt int64  `json:"deleted_at"`
}

type oracleResult struct {
	RunID       string            `json:"run_id"`
	UserID      int64             `json:"user_id"`
	Flows       []flowState       `json:"flows"`
	Devices     []deviceState     `json:"devices"`
	Tokens      []tokenState      `json:"tokens"`
	SyncObjects []syncObjectState `json:"sync_objects"`
}

func runOracle(args []string) error {
	fs := flag.NewFlagSet("oracle", flag.ContinueOnError)
	dsn := fs.String("dsn", os.Getenv("WEBE2E_DSN"), "MySQL DSN")
	runID := fs.String("run-id", "", "run id used at seed time")
	userID := fs.Int64("user-id", 0, "isolated run user id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*runID) == "" || *userID <= 0 {
		return fmt.Errorf("--run-id and positive --user-id are required")
	}
	gdb, err := openDB(*dsn)
	if err != nil {
		return err
	}
	var users int64
	if err := gdb.Raw(oracleIdentityQuery, *userID, accountEmail(*runID)).Scan(&users).Error; err != nil {
		return fmt.Errorf("verify oracle run user: %w", err)
	}
	if users != 1 {
		return fmt.Errorf("run user not found")
	}
	out := oracleResult{RunID: *runID, UserID: *userID, Flows: []flowState{}, Devices: []deviceState{}, Tokens: []tokenState{}, SyncObjects: []syncObjectState{}}
	if err := gdb.Raw(oracleFlowsQuery, *userID, flowFingerprint(*runID)).Scan(&out.Flows).Error; err != nil {
		return fmt.Errorf("query device flow state: %w", err)
	}
	if err := gdb.Raw(oracleDevicesQuery, *userID).Scan(&out.Devices).Error; err != nil {
		return fmt.Errorf("query device state: %w", err)
	}
	if err := gdb.Raw(oracleTokensQuery, *userID).Scan(&out.Tokens).Error; err != nil {
		return fmt.Errorf("query token state: %w", err)
	}
	if err := gdb.Raw(oracleSyncObjectsQuery, *userID).Scan(&out.SyncObjects).Error; err != nil {
		return fmt.Errorf("query sync object state: %w", err)
	}
	return emit(out)
}

func emit(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

package main

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	serversession "github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// settingsInsertSQL 是 setting_repo 写入一个分节的那条语句：settings 命令走同一个仓储，
// 于是它不可能悄悄写进别的表或别的分节。
const settingsInsertSQL = "INSERT INTO `server_settings` (`section`,`value`,`updated_by`,`updatetime`) " +
	"VALUES (?,?,?,?) ON DUPLICATE KEY UPDATE `value`=VALUES(`value`)," +
	"`updated_by`=VALUES(`updated_by`),`updatetime`=VALUES(`updatetime`)"

// The seeded account must be in the state production account creation leaves it in
// (user_svc): the users row and its sync_account_seqs row, committed together. An
// account without that row takes NextVersion's fallback on its first allocation, and
// two concurrent runs' fresh accounts allocating in overlapping transactions can die
// with ERROR 1213 — a state production no longer produces.
func TestSeedAccountCreatesUserAndItsVersionSeqInOneTransaction(t *testing.T) {
	ctx, gdb, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `users`")).
		WillReturnResult(sqlmock.NewResult(42, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO sync_account_seqs")).
		WithArgs(int64(42), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	id, err := seedAccount(ctx, gdb, "webe2e-run@e2e.invalid", "webe2e run", 1234)
	if err != nil {
		t.Fatalf("seedAccount: %v", err)
	}
	if id != 42 {
		t.Fatalf("seedAccount id = %d, want 42", id)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// When the seq row cannot be written the account must not survive without it.
func TestSeedAccountRollsBackUserWhenVersionSeqFails(t *testing.T) {
	ctx, gdb, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `users`")).
		WillReturnResult(sqlmock.NewResult(42, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO sync_account_seqs")).
		WillReturnError(errSeedBoom)
	mock.ExpectRollback()

	if _, err := seedAccount(ctx, gdb, "webe2e-run@e2e.invalid", "webe2e run", 1234); err == nil {
		t.Fatal("seedAccount succeeded, want the seq insert error")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// A failed later seed step removes the account again; everything seeded with it goes
// first, otherwise cleanup (which finds the run by its user email) can never reach the
// orphans.
func TestUnseedAccountRemovesSeededRowsAndThenTheUser(t *testing.T) {
	ctx, gdb, mock := testutils.Database(t)
	for _, table := range []string{"plugin_preinstalls", "plugin_ui_files", "sync_objects", "sync_account_seqs"} {
		mock.ExpectExec(regexp.QuoteMeta("DELETE FROM " + table + " WHERE user_id = ?")).
			WithArgs(int64(42)).WillReturnResult(sqlmock.NewResult(0, 1))
	}
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM users WHERE id = ?")).
		WithArgs(int64(42)).WillReturnResult(sqlmock.NewResult(0, 1))

	if err := unseedAccount(ctx, gdb, 42); err != nil {
		t.Fatalf("unseedAccount: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSeedSessionUsesProductionSessionContract(t *testing.T) {
	payload := serversession.Session{UserID: 42, CSRFToken: "csrf", CreatedAt: 1234}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal session payload: %v", err)
	}
	var decoded serversession.Session
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("decode fixture with production session contract: %v", err)
	}
	if decoded.UserID != 42 || decoded.CSRFToken != "csrf" || decoded.CreatedAt != 1234 {
		t.Fatalf("production session decoded fixture as %#v, want user 42 with matching csrf and creation time", decoded)
	}
}

func TestCleanupPlanIsRunScopedAndHasNoDangerousOperations(t *testing.T) {
	steps := make([]sqlStep, 0, len(fixtureTables()))
	for _, table := range fixtureTables() {
		if table.del != "" {
			steps = append(steps, sqlStep{Name: table.name, SQL: table.del})
		}
	}
	if len(steps) == 0 {
		t.Fatal("cleanup plan is empty")
	}
	for _, step := range steps {
		upper := strings.ToUpper(step.SQL)
		for _, dangerous := range []string{"TRUNCATE", "DROP DATABASE", "FLUSHDB", "FLUSHALL"} {
			if strings.Contains(upper, dangerous) {
				t.Fatalf("cleanup %s contains dangerous operation %s", step.Name, dangerous)
			}
		}
		if !strings.Contains(step.SQL, "?") {
			t.Fatalf("cleanup %s is not scoped by a bound run/user value: %s", step.Name, step.SQL)
		}
	}

	// device_flow_codes 的删除在 runCleanup 里按「账号找没找到」现拼，不在这张表清单里。
	flow := flowSelection(true)
	if !strings.Contains(flow, "authorized_user_id = ?") || !strings.Contains(flow, "client_fingerprint = ?") {
		t.Fatalf("flow cleanup must cover approved and pending rows for this run: %s", flow)
	}
	missingUserFlow := flowSelection(false)
	if strings.Contains(missingUserFlow, "authorized_user_id") || !strings.Contains(missingUserFlow, "client_fingerprint = ?") {
		t.Fatalf("missing-user cleanup could select another run's pending flows: %s", missingUserFlow)
	}
}

// 自动化三张表没有指向 users 的外键：账号删掉之后运行记录、收件箱事件和 Webhook
// 地址都还留着。清理顺序必须排在删用户之前，且每条语句只按本轮 user_id 定位。
func TestCleanupCoversAutomationTablesBeforeTheUser(t *testing.T) {
	tables := fixtureTables()
	order := make(map[string]int, len(tables))
	for i, table := range tables {
		order[table.name] = i
	}
	userIndex, ok := order["users"]
	if !ok {
		t.Fatal("cleanup plan has no users step")
	}
	for _, name := range []string{"automation_runs", "automation_inbox_events", "automation_webhooks"} {
		idx, ok := order[name]
		if !ok {
			t.Fatalf("cleanup plan missing %s", name)
		}
		if idx >= userIndex {
			t.Fatalf("cleanup %s runs at %d, must precede users at %d", name, idx, userIndex)
		}
		table := tables[idx]
		if table.del != "DELETE FROM "+name+" WHERE user_id = ?" {
			t.Fatalf("cleanup %s delete is not scoped to the run user: %s", name, table.del)
		}
		if table.cnt != "SELECT count(*) FROM "+name+" WHERE user_id = ?" {
			t.Fatalf("residue %s count is not scoped to the run user: %s", name, table.cnt)
		}
	}
}

func TestResiduePlanCoversPersistedStateAndRunScopedRedisKeys(t *testing.T) {
	counts := make([]sqlStep, 0, len(fixtureTables())+1)
	for _, table := range fixtureTables() {
		if table.cnt != "" {
			counts = append(counts, sqlStep{Name: table.name, SQL: table.cnt})
		}
	}
	// device_flow_codes 的复点在 runCleanup 里按账号找没找到现拼，这里补上同一句。
	counts = append(counts, sqlStep{Name: "device_flow_codes", SQL: "SELECT count(*) FROM " + flowSelection(true)})
	for _, name := range []string{
		"users", "device_flow_codes", "devices", "device_tokens",
		"sync_objects", "sync_account_seqs", "sync_device_states", "sync_avatars", "device_local_paths",
		"automation_runs", "automation_inbox_events", "automation_webhooks",
		// 通行密钥的行没有指向 users 的外键：账号删掉它也留着，清理里不列一条就
		// 永久留在专库里（本轮已实证留下两行属于已删账号的凭证）。
		"webauthn_credentials",
		// port_forward_links 同样没有指向 users 的外键（设备基线 202612010102 只用裸
		// bigint），账号删掉它也留着——2026-09-22 已实证一轮 run 留下 5 行残留。
		"port_forward_links",
		// 审阅附件与 git 托管仓库表也没有指向 users 的外键，E2E 结束后必须按账号清理并复点。
		"git_repos",
		"review_attachments",
		"personal_tokens",
		"agent_sessions",
		"agent_session_durable_frames",
		"agent_session_delete_todos",
		"app_share_contents",
		"app_shares",
		// 预装记录与界面文件同样没有外键；预装随每个账号产生。
		"plugin_preinstalls",
		"plugin_ui_files",
	} {
		_ = findSQLStep(t, counts, name)
	}
	got := cleanupRedisKeys("run-7", 42, true)
	other := cleanupRedisKeys("run-8", 43, true)
	if len(got) != 3 || got[0] != "session:webe2e-run-7" || !strings.HasPrefix(got[1], "rl:authz:198.18.") || got[2] != "user_sessions:42" {
		t.Fatalf("redis keys = %q, want isolated session, reserved authorize limiter, and account session index keys", got)
	}
	if got[1] == other[1] {
		t.Fatalf("different runs share authorize limiter key %q", got[1])
	}
	withoutUser := cleanupRedisKeys("run-7", 0, false)
	if len(withoutUser) != 2 {
		t.Fatalf("missing-user redis keys = %q, want only keys derivable from the run id", withoutUser)
	}

	residue := map[string]int64{"users": 0, "device_flow_codes": 1, "session": 0, "rate_limit": 0}
	if err := validateNoResidue(residue); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("validateNoResidue error = %v, want count-only residue failure", err)
	}
}

func TestOracleReportsStateWithoutSecretColumns(t *testing.T) {
	if got := oracleIdentityQuery; !strings.Contains(got, "id = ?") || !strings.Contains(got, "email = ?") {
		t.Fatalf("oracle identity query is not scoped by run and user: %s", got)
	}

	steps := []sqlStep{
		{"device_flow_codes", oracleFlowsQuery},
		{"devices", oracleDevicesQuery},
		{"device_tokens", oracleTokensQuery},
		{"sync_objects", oracleSyncObjectsQuery},
	}
	for _, name := range []string{"device_flow_codes", "devices", "device_tokens", "sync_objects"} {
		step := findSQLStep(t, steps, name)
		lower := strings.ToLower(step.SQL)
		for _, secret := range []string{"device_code", "user_code", "access_token_hash", "refresh_token_hash"} {
			if strings.Contains(lower, secret) {
				t.Fatalf("oracle %s exposes secret column %s: %s", name, secret, step.SQL)
			}
		}
	}

	syncObjects := findSQLStep(t, steps, "sync_objects")
	for _, column := range []string{"sync_id", "kind", "version", "deleted_at"} {
		if !strings.Contains(strings.ToLower(syncObjects.SQL), column) {
			t.Fatalf("oracle sync_objects does not report %s: %s", column, syncObjects.SQL)
		}
	}
}

// settings 命令把旧 e2e 配置里的限流余量与转发域名分别写进 rate_limit、network 两个分节：
// 一轮 e2e 从同一个回环地址做几次设备授权，生产缺省（3 次/分）会让它几分钟内 429；
// 分享用例需要配置应用域名（fw.localhost，Chromium 对 *.localhost 原生解析到 127.0.0.1）。
func TestSettingsCommandUpsertsRateLimitAndNetworkSectionsWithE2EValues(t *testing.T) {
	ctx, gdb, mock := testutils.Database(t)
	stubMigrate(t, nil)
	const wantRate = `{"authorize_per_ip":30,"github_authorize_per_ip":100,"github_callback_per_ip":100,` +
		`"passkey_register_per_ip":100,"passkey_register_per_account":100,"passkey_login_per_ip":100,` +
		`"introspect_per_account":300,"engine_lease_per_device":300,` +
		`"automation_hook_per_ip":300,"automation_hook_per_token":300}`
	const wantNetwork = `{"trusted_proxies":[],"port_forward_domain":"fw.localhost"}`
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(settingsInsertSQL)).
		WithArgs("rate_limit", wantRate, int64(0), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(settingsInsertSQL)).
		WithArgs("network", wantNetwork, int64(0), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	out, err := applyRuntimeSettings(ctx, gdb, e2ePortForwardDomain)
	if err != nil {
		t.Fatalf("applyRuntimeSettings: %v", err)
	}
	if out.Section != "rate_limit" {
		t.Fatalf("settings section = %q, want rate_limit", out.Section)
	}
	if string(out.Values) != wantRate {
		t.Fatalf("settings values = %s, want %s", out.Values, wantRate)
	}
	if string(out.Network) != wantNetwork {
		t.Fatalf("settings network = %s, want %s", out.Network, wantNetwork)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// 超出范围的额度必须在写库前被拒绝：写进去的值是 server 每请求都在读的配额。
func TestSettingsCommandRefusesOutOfRangeRateLimit(t *testing.T) {
	ctx, gdb, mock := testutils.Database(t)
	_, err := writeRateLimit(ctx, gdb, runtimesettings.RateLimit{AuthorizePerIP: 0})
	if err == nil || !strings.Contains(err.Error(), "authorize_per_ip") {
		t.Fatalf("writeRateLimit error = %v, want the out-of-range field named", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// 写库失败要报出来：runner 据此在启动 server 前中止这一轮，而不是带着生产限流跑冒烟。
func TestSettingsCommandSurfacesUpsertFailure(t *testing.T) {
	ctx, gdb, mock := testutils.Database(t)
	stubMigrate(t, nil)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(settingsInsertSQL)).WillReturnError(errSeedBoom)
	mock.ExpectRollback()

	if _, err := applyRuntimeSettings(ctx, gdb, e2ePortForwardDomain); err == nil {
		t.Fatal("applyRuntimeSettings succeeded, want the upsert error")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// 新建的 e2e 专库（CI 里就是）还没有 server_settings 表：settings 命令必须先跑一遍
// server 启动时跑的同一处迁移，再写限流分节。这里用一条哨兵语句卡住顺序——sqlmock
// 的期望按序匹配，迁移要是排在写库之后，写库就会撞上这条哨兵。
func TestSettingsCommandMigratesBeforeWritingTheSetting(t *testing.T) {
	ctx, gdb, mock := testutils.Database(t)
	var calls []string
	stubMigrate(t, func(db *gorm.DB) error {
		calls = append(calls, "migrate")
		return db.Exec("SELECT 1").Error
	})
	mock.ExpectExec("SELECT 1").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(settingsInsertSQL)).
		WithArgs("rate_limit", sqlmock.AnyArg(), int64(0), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(settingsInsertSQL)).
		WithArgs("network", sqlmock.AnyArg(), int64(0), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	if _, err := applyRuntimeSettings(ctx, gdb, e2ePortForwardDomain); err != nil {
		t.Fatalf("applyRuntimeSettings: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("migrations ran %d times, want exactly once before the upsert", len(calls))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// 迁移失败就什么也不写：表结构没建好时写进去的限流值不会被读到，这一轮必须在启动
// server 前中止。
func TestSettingsCommandReturnsMigrateErrorWithoutUpserting(t *testing.T) {
	ctx, gdb, mock := testutils.Database(t)
	stubMigrate(t, func(*gorm.DB) error { return errSeedBoom })

	if _, err := applyRuntimeSettings(ctx, gdb, e2ePortForwardDomain); err == nil || !strings.Contains(err.Error(), "migrate") {
		t.Fatalf("applyRuntimeSettings error = %v, want the migrate error", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// stubMigrate 换掉迁移入口：单测在 sqlmock 上跑不了真迁移，也不该跑。fn 为 nil 表示
// 迁移成功且什么也不做。
func stubMigrate(t *testing.T, fn func(*gorm.DB) error) {
	t.Helper()
	if fn == nil {
		fn = func(*gorm.DB) error { return nil }
	}
	original := migrate
	migrate = fn
	t.Cleanup(func() { migrate = original })
}

var errSeedBoom = sqlmock.ErrCancelled

func findSQLStep(t *testing.T, steps []sqlStep, name string) sqlStep {
	t.Helper()
	for _, step := range steps {
		if step.Name == name {
			return step
		}
	}
	t.Fatalf("missing SQL step %q in %#v", name, steps)
	return sqlStep{}
}

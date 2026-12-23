package migrations

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// withPatchedLockTiming 把轮询间隔和等待预算换成测试专用的小值，跑完自动还原，
// 避免真跑迁移锁默认的 120s 预算拖慢测试。
func withPatchedLockTiming(t *testing.T, interval, budget time.Duration) {
	t.Helper()
	origInterval, origBudget := migrationLockPollInterval, migrationLockWaitBudget
	migrationLockPollInterval, migrationLockWaitBudget = interval, budget
	t.Cleanup(func() {
		migrationLockPollInterval, migrationLockWaitBudget = origInterval, origBudget
	})
}

// TestWithMigrationLock_RetriesUntilAcquired 断言：拿不到锁时会重试（GET_LOCK 的零
// 超时形式返回 0），拿到锁（返回 1）后才跑传入的迁移函数，结束后 RELEASE_LOCK。
func TestWithMigrationLock_RetriesUntilAcquired(t *testing.T) {
	withPatchedLockTiming(t, time.Millisecond, 120*time.Second)
	_, gormDB, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta("GET_LOCK")).
		WillReturnRows(sqlmock.NewRows([]string{"GET_LOCK(?, 0)"}).AddRow(0))
	mock.ExpectQuery(regexp.QuoteMeta("GET_LOCK")).
		WillReturnRows(sqlmock.NewRows([]string{"GET_LOCK(?, 0)"}).AddRow(1))
	mock.ExpectQuery(regexp.QuoteMeta("RELEASE_LOCK")).
		WillReturnRows(sqlmock.NewRows([]string{"RELEASE_LOCK(?)"}).AddRow(1))

	ran := false
	err := withMigrationLock(gormDB, func() error {
		ran = true
		return nil
	})

	assert.NoError(t, err)
	assert.True(t, ran, "migration func should run once the lock is acquired")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestWithMigrationLock_PropagatesMigrateError 断言：迁移函数本身的失败会被如实返回，
// 但锁依然会在结束时释放（不会把连接晾在持锁状态）。
func TestWithMigrationLock_PropagatesMigrateError(t *testing.T) {
	withPatchedLockTiming(t, time.Millisecond, 120*time.Second)
	_, gormDB, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta("GET_LOCK")).
		WillReturnRows(sqlmock.NewRows([]string{"GET_LOCK(?, 0)"}).AddRow(1))
	mock.ExpectQuery(regexp.QuoteMeta("RELEASE_LOCK")).
		WillReturnRows(sqlmock.NewRows([]string{"RELEASE_LOCK(?)"}).AddRow(1))

	wantErr := assert.AnError
	err := withMigrationLock(gormDB, func() error {
		return wantErr
	})

	assert.ErrorIs(t, err, wantErr)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestWithMigrationLock_TimesOut 断言：轮询超过等待预算后返回一个说明「等迁移锁超时」的
// 错误，且从未拿到锁，因此从不会调用传入的迁移函数，也不会尝试解锁。
func TestWithMigrationLock_TimesOut(t *testing.T) {
	const (
		interval = 5 * time.Millisecond
		budget   = 20 * time.Millisecond
	)
	withPatchedLockTiming(t, interval, budget)
	_, gormDB, mock := hubtest.Database(t)

	// 预算/间隔比很小，实际重试次数以真实时钟为准，注册一批足够多的「未拿到锁」响应。
	for i := 0; i < 50; i++ {
		mock.ExpectQuery(regexp.QuoteMeta("GET_LOCK")).
			WillReturnRows(sqlmock.NewRows([]string{"GET_LOCK(?, 0)"}).AddRow(0))
	}

	start := time.Now()
	ran := false
	err := withMigrationLock(gormDB, func() error {
		ran = true
		return nil
	})
	elapsed := time.Since(start)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "timed out")
	assert.Contains(t, err.Error(), "migration lock")
	assert.False(t, ran, "migration func must not run without the lock")
	assert.GreaterOrEqual(t, elapsed, budget, "must have actually waited out the budget via retries")
}

// TestWithMigrationLock_TreatsNullAsNotAcquired 断言：GET_LOCK 返回 NULL 时按「没拿到
// 锁」处理——继续轮询，最终以那条「等迁移锁超时」的错误收场。
//
// 这是 pg_try_advisory_lock 没有的形态：它只返回 true/false，而 GET_LOCK 在发生错误时
// （连接被杀、锁名超长）返回 NULL。把 NULL 直接扫进 int 会得到一个
// 「converting NULL to int is unsupported」的驱动错误——那条消息既不说明是等锁失败，
// 也让运维顺着「扫描类型」这个完全无关的方向去查。
func TestWithMigrationLock_TreatsNullAsNotAcquired(t *testing.T) {
	withPatchedLockTiming(t, time.Millisecond, 10*time.Millisecond)
	_, gormDB, mock := hubtest.Database(t)

	for i := 0; i < 50; i++ {
		mock.ExpectQuery(regexp.QuoteMeta("GET_LOCK")).
			WillReturnRows(sqlmock.NewRows([]string{"GET_LOCK(?, 0)"}).AddRow(nil))
	}

	ran := false
	err := withMigrationLock(gormDB, func() error {
		ran = true
		return nil
	})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "timed out", "NULL 要走等锁超时那条路，而不是驱动的扫描错误")
	assert.Contains(t, err.Error(), "migration lock")
	assert.False(t, ran, "NULL 不是「拿到锁」，迁移绝不能在这种情况下开跑")
}

// 迁移清单只许**追加**：已经跑过的迁移改一个字，线上那套库就再也不会重跑它，两边的
// DDL 从此分叉且没有任何东西会报错。这条守卫盯住清单本身的形状——编号唯一、严格
// 递增，于是「往中间插一条」和「改一条已有的编号」都会在这里变红。
func TestMigrationList_IDsAreUniqueAndStrictlyAscending(t *testing.T) {
	list := migrationList()
	seen := make(map[string]bool, len(list))
	prev := ""
	for _, m := range list {
		assert.False(t, seen[m.ID], "迁移编号重复: %s", m.ID)
		seen[m.ID] = true
		assert.Greater(t, m.ID, prev, "迁移必须按编号升序追加在末尾，%s 排在 %s 后面", m.ID, prev)
		prev = m.ID
	}
}

// 首发基线把 12 份迁移按领域合并成 4 份：账号、设备、同步、会话。编号必须全部是全新的
// ——gormigrate 只跳过迁移记录里已有的 ID，沿用旧编号会让旧库「跳过」基线、然后在下一张
// 表或下一条语句上失败得不明不白；新编号则让旧库在第一条 CREATE TABLE 上就失败。
func TestMigrationList_IsTheFirstReleaseBaseline(t *testing.T) {
	want := []string{"202612010101", "202612010102", "202612010103", "202612010104"}
	var got []string
	for _, m := range migrationList() {
		got = append(got, m.ID)
	}
	require.GreaterOrEqual(t, len(got), len(want))
	// 只固定开头四份：基线之后照常在末尾追加迁移。
	assert.Equal(t, want, got[:len(want)], "清单必须以账号、设备、同步、会话四份基线开头")
}

// createTableUsers 匹配整个迁移链的第一条语句：建 users。
var createTableUsers = regexp.MustCompile(`(?s)^\s*CREATE TABLE users \(`)

// 基线只用 CREATE TABLE、不带 IF NOT EXISTS：表已存在时第一条语句就报错，迁移整体失败，
// 旧库的表、数据和迁移记录都不变。带上 IF NOT EXISTS 会让旧库静默跳过这张表、在更后面的
// 语句上才失败，失败点与原因都对不上。
func TestBaselines_CreateTablesWithoutIfNotExists(t *testing.T) {
	require.NotEmpty(t, baselines)
	for _, b := range baselines {
		require.NotEmptyf(t, b.sql, "%s 一条建表语句都没有", b.id)
		for _, statement := range b.sql {
			assert.NotContainsf(t, strings.ToUpper(statement), "IF NOT EXISTS",
				"%s 的建表语句不能带 IF NOT EXISTS", b.id)
		}
	}
}

// 第一条语句建 users：现存库里一定已经有这张表，于是用旧库启动时会停在第一步，
// 什么也不改（迁移既不识别也不转换旧库）。
func TestBaselines_FirstStatementCreatesUsers(t *testing.T) {
	require.NotEmpty(t, baselines)
	first := baselines[0]
	require.NotEmptyf(t, first.sql, "%s 一条建表语句都没有", first.id)
	assert.Regexp(t, createTableUsers, first.sql[0], "整个链的第一条语句必须建 users")
}

// TestSessionOriginMigration_MigrateAndRollback 断言会话来源迁移可正常执行与回滚，
// 且已经追加进 migrationList()。
func TestSessionOriginMigration_MigrateAndRollback(t *testing.T) {
	m := sessionOriginMigration()
	assert.Equal(t, "202612150101", m.ID)

	list := migrationList()
	require.NotEmpty(t, list)
	ids := make([]string, 0, len(list))
	for _, item := range list {
		ids = append(ids, item.ID)
	}
	assert.Contains(t, ids, m.ID)

	_, gormDB, mock := hubtest.Database(t)
	mock.ExpectExec("ALTER TABLE agent_sessions").WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, m.Migrate(gormDB))

	mock.ExpectExec("ALTER TABLE agent_sessions").WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, m.Rollback(gormDB))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestModelPriceNaturalKeyMigration_MigrateAndRollback 断言自定义单价进自然键的迁移可执行、
// 可回滚，且已经追加进 migrationList()。
func TestModelPriceNaturalKeyMigration_MigrateAndRollback(t *testing.T) {
	m := migration202612230701()
	list := migrationList()
	ids := make([]string, 0, len(list))
	for _, item := range list {
		ids = append(ids, item.ID)
	}
	assert.Contains(t, ids, m.ID)

	_, gormDB, mock := hubtest.Database(t)
	mock.ExpectExec(`ALTER TABLE sync_objects[\s\S]*'model_price'`).WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, m.Migrate(gormDB))

	mock.ExpectExec(`ALTER TABLE sync_objects[\s\S]*'device_cli_path'\)`).WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, m.Rollback(gormDB))
	assert.NoError(t, mock.ExpectationsWereMet())
}

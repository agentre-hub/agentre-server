package migrations

import (
	"regexp"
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

// 清单的尾部依次是：agent_sessions 的 CLI 模型选择两列（每列一条 ALTER，schema 守卫才
// 逐列看得见）、删除待办身份键换成 (user_id, conversation_id, device_fingerprint) 的
// 补丁迁移、个人 token 表、devices.parent_device_id、设备级 kind 进存活自然键、把
// 后端 / 执行目标转成引擎配置的 sync_objects 原地转换（后者的 device_cli_path 新行要靠
// 前者的唯一键去重）、把供应商的明文 key 原地加密、设备情况表，以及协议切换后的旧模型收尾
// （任务载荷的引用键改名、退役 kind 的残行清掉）。它们必须按这个顺序排在清单**最后**。
func TestMigrationList_EndsWithRetiringTheOldExecutionModel(t *testing.T) {
	list := migrationList()
	require.NotEmpty(t, list)
	require.GreaterOrEqual(t, len(list), 10)
	assert.Equal(t, "202610270101", list[len(list)-10].ID)
	assert.Equal(t, "202610270102", list[len(list)-9].ID)
	assert.Equal(t, "202611130101", list[len(list)-8].ID)
	assert.Equal(t, "202611250101", list[len(list)-7].ID)
	assert.Equal(t, "202611250102", list[len(list)-6].ID)
	assert.Equal(t, "202611280101", list[len(list)-5].ID)
	assert.Equal(t, "202611280102", list[len(list)-4].ID)
	assert.Equal(t, "202611280103", list[len(list)-3].ID)
	assert.Equal(t, "202611280104", list[len(list)-2].ID)
	assert.Equal(t, "202611290101", list[len(list)-1].ID)
}

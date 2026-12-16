package automation_repo

import (
	"database/sql"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

const testNow = int64(1700000009000)

// report 造一份契约完整的上报；用例只在它上面做减法。
func report() syncwire.AutomationRunReport {
	return syncwire.AutomationRunReport{
		RunUID:           "01JRUN0000000000000000001",
		Revision:         2,
		AutomationSyncID: "01JAUTOMATION000000000001",
		Status:           automation_entity.RunStatusCompleted,
		Trigger:          automation_entity.TriggerSchedule,
		FiredAt:          1700000000000,
		StartedAt:        1700000001000,
		FinishedAt:       1700000008000,
		DurationMs:       7000,
		ItemCount:        1,
		Items:            []syncwire.AutomationRunReportItem{{Title: "PR #1", DedupeKey: "gh-1"}},
		Prompt:           "review",
		ConversationID:   "0f0a8d9c-1111-4c2b-9a3f-4b7f1f2c3d4e",
		SessionTitle:     "review · 12-10",
	}
}

func row(t *testing.T, mutate func(*syncwire.AutomationRunReport)) *automation_entity.Run {
	t.Helper()
	rep := report()
	if mutate != nil {
		mutate(&rep)
	}
	out, err := automation_entity.NewRun(7, "fp-exec", rep, testNow)
	require.NoError(t, err)
	return out
}

// expectUpdate 布置「版本守卫的 UPDATE 命中 n 行」。gorm 的写语句各自带一个事务，所以
// 两侧的 Begin/Commit 也要备着。
func expectUpdate(mock sqlmock.Sqlmock, n int64) {
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `automation_runs` SET")).
		WillReturnResult(sqlmock.NewResult(0, n))
	mock.ExpectCommit()
}

// expectInsert 布置普通 INSERT。
func expectInsert(mock sqlmock.Sqlmock, err error) {
	mock.ExpectBegin()
	insert := mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `automation_runs`"))
	if err != nil {
		insert.WillReturnError(err)
		mock.ExpectRollback()
		return
	}
	insert.WillReturnResult(sqlmock.NewResult(11, 1))
	mock.ExpectCommit()
}

// saveNew 布置「库里还没有这一条」的三步：版本守卫的 UPDATE 命中 0 行、查上报者没有行、
// 普通 INSERT 落下。
func saveNew(mock sqlmock.Sqlmock) {
	expectUpdate(mock, 0)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT device_fingerprint FROM `automation_runs` WHERE user_id=? AND run_uid=?")).
		WithArgs(int64(7), "01JRUN0000000000000000001").
		WillReturnError(sql.ErrNoRows)
	expectInsert(mock, nil)
}

// Given 库里还没有这条 run_uid When Save Then 走「版本守卫的 UPDATE → 查修订号 → INSERT」，
// 落下的行带上上报设备与 server 自己的收到时刻。
func TestSave_GivenANewRun_ThenInserted(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	saveNew(mock)

	r := row(t, nil)
	err := NewRun().Save(ctx, r)
	require.NoError(t, err)
	assert.Equal(t, "fp-exec", r.DeviceFingerprint)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 库里那一版的修订号更大 When Save Then 一个字节都不写：较旧的一版永远不覆盖较新的。
func TestSave_GivenAnOlderRevision_ThenLeavesTheNewerRowAlone(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	expectUpdate(mock, 0)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT device_fingerprint FROM `automation_runs` WHERE user_id=? AND run_uid=?")).
		WithArgs(int64(7), "01JRUN0000000000000000001").
		WillReturnRows(sqlmock.NewRows([]string{"device_fingerprint"}).AddRow("fp-exec"))

	err := NewRun().Save(ctx, row(t, nil))
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet(), "没有 INSERT")
}

// Given 同一版的重复上报（幂等重发） When Save Then 同样不写：条件在 SQL 里，不是先读后判。
func TestSave_GivenTheSameRevision_ThenIdempotent(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	expectUpdate(mock, 0)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT device_fingerprint FROM `automation_runs` WHERE user_id=? AND run_uid=?")).
		WillReturnRows(sqlmock.NewRows([]string{"device_fingerprint"}).AddRow("fp-exec"))

	require.NoError(t, NewRun().Save(ctx, row(t, nil)))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 修订号更大 When Save Then 版本守卫的 UPDATE 命中一行就结束，不查也不插。
func TestSave_GivenANewerRevision_ThenUpdatedInPlace(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	expectUpdate(mock, 1)

	require.NoError(t, NewRun().Save(ctx, row(t, func(r *syncwire.AutomationRunReport) { r.Revision = 3 })))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 两个副本同时首次上报同一条记录 When 这一份的 INSERT 撞上唯一键 Then 回去用版本守卫
// 再判一次（而不是把并发当失败报出去）。
func TestSave_GivenAConcurrentInsertWonTheRace_ThenReChecksTheRevision(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	expectUpdate(mock, 0)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT device_fingerprint FROM `automation_runs` WHERE user_id=? AND run_uid=?")).
		WillReturnError(sql.ErrNoRows)
	expectInsert(mock, &mysql.MySQLError{Number: 1062,
		Message: "Duplicate entry '7-01JRUN0000000000000000001' for key 'automation_runs.uk_automation_runs_identity'"})
	expectUpdate(mock, 1)

	require.NoError(t, NewRun().Save(ctx, row(t, nil)))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 两个不同设备并发首次上报同一条 run_uid When 另一台设备先插进去 Then 本设备的 UPDATE
// 必须带 device_fingerprint=? 守卫（不能抢占或覆盖别人的行），并交回 ErrRunOwnedByOther。
func TestSave_GivenAnotherDeviceWonTheConcurrentInsert_ThenDoesNotOverwriteAndReturnsOwnedByOther(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	// 第一轮：尚无此行，尝试 INSERT 撞上另一台设备刚刚插进去的唯一键。
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `automation_runs` SET") + `.*WHERE user_id=\? AND run_uid=\? AND device_fingerprint=\? AND revision<\?`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT device_fingerprint FROM `automation_runs` WHERE user_id=? AND run_uid=?")).
		WithArgs(int64(7), "01JRUN0000000000000000001").
		WillReturnError(sql.ErrNoRows)
	expectInsert(mock, &mysql.MySQLError{Number: 1062,
		Message: "Duplicate entry '7-01JRUN0000000000000000001' for key 'automation_runs.uk_automation_runs_identity'"})
	// 第二轮：带 device_fingerprint=? 的 UPDATE 命中 0 行，读回上报者发现属于另一台设备。
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `automation_runs` SET") + `.*WHERE user_id=\? AND run_uid=\? AND device_fingerprint=\? AND revision<\?`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT device_fingerprint FROM `automation_runs` WHERE user_id=? AND run_uid=?")).
		WithArgs(int64(7), "01JRUN0000000000000000001").
		WillReturnRows(sqlmock.NewRows([]string{"device_fingerprint"}).AddRow("fp-other-desktop"))

	err := NewRun().Save(ctx, row(t, nil))
	require.ErrorIs(t, err, ErrRunOwnedByOther)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given INSERT 撞的是别的唯一键 When Save Then 原样上抛：那张错不是「并发落同一行」。
func TestSave_GivenAnUnexpectedDuplicateKey_ThenPropagated(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	expectUpdate(mock, 0)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT device_fingerprint FROM `automation_runs` WHERE user_id=? AND run_uid=?")).
		WillReturnError(sql.ErrNoRows)
	dup := &mysql.MySQLError{Number: 1062, Message: "Duplicate entry 'x' for key 'automation_runs.uk_something_else'"}
	expectInsert(mock, dup)

	err := NewRun().Save(ctx, row(t, nil))
	require.Error(t, err)
	assert.True(t, errors.Is(err, dup))
}

// Given 这条 run_uid 已经有主 When Reporter Then 交回当初上报它的那台设备。
func TestReporter_GivenAStoredRun_ThenItsReportingDevice(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT device_fingerprint FROM `automation_runs` WHERE user_id=? AND run_uid=?")).
		WithArgs(int64(7), "01JRUN0000000000000000001").
		WillReturnRows(sqlmock.NewRows([]string{"device_fingerprint"}).AddRow("fp-exec"))

	fingerprint, found, err := NewRun().Reporter(ctx, 7, "01JRUN0000000000000000001")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, "fp-exec", fingerprint)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 没有这条记录 When Reporter Then found=false，不是错误。
func TestReporter_GivenNoRun_ThenNotFound(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT device_fingerprint FROM `automation_runs` WHERE user_id=? AND run_uid=?")).
		WillReturnRows(sqlmock.NewRows([]string{"device_fingerprint"}))

	_, found, err := NewRun().Reporter(ctx, 7, "nope")
	require.NoError(t, err)
	assert.False(t, found)
}

// Given 一条自动化的记录 When List Then 按 (fired_at, id) 倒序取 limit 条，账号与自动化都写进
// WHERE——跨账号的那一行不该出现在这里。
func TestList_GivenAnAutomation_ThenNewestFirstWithLimit(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta(
		"FROM `automation_runs` WHERE user_id=? AND automation_sync_id=? ORDER BY fired_at DESC, id DESC LIMIT ?",
	)).WithArgs(int64(7), "01JAUTOMATION000000000001", 50).
		WillReturnRows(sqlmock.NewRows([]string{"id", "run_uid", "run_status", "fired_at"}).
			AddRow(int64(2), "01J2", "completed", int64(1700000002000)).
			AddRow(int64(1), "01J1", "skipped", int64(1700000001000)))

	runs, err := NewRun().List(ctx, 7, "01JAUTOMATION000000000001", 50)
	require.NoError(t, err)
	require.Len(t, runs, 2)
	assert.Equal(t, "01J2", runs[0].RunUID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 账号下的若干自动化 When LastPerAutomation Then 一条语句按自动化分区取每组最新一条。
func TestLastPerAutomation_GivenSeveralAutomations_ThenOneQuery(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta("ROW_NUMBER() OVER (PARTITION BY automation_sync_id")).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"automation_sync_id", "run_status", "fired_at"}).
			AddRow("01JAUTO1", "running", int64(1700000002000)).
			AddRow("01JAUTO2", "failed", int64(1700000001000)))

	runs, err := NewRun().LastPerAutomation(ctx, 7)
	require.NoError(t, err)
	require.Len(t, runs, 2)
	assert.Equal(t, "01JAUTO1", runs[0].AutomationSyncID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 一次写入 When Trim Then 交给数据库一条 DELETE：只保留最新的 keep 条，未收尾的记录
// 排在保留序的最前面（最晚被删）。
func TestTrim_GivenAnAutomation_ThenKeepsTheNewestAndUnfinishedFirst(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `automation_runs` WHERE user_id=? AND automation_sync_id=?")).
		WithArgs(
			int64(7), "01JAUTOMATION000000000001",
			automation_entity.RunStatusQueued, automation_entity.RunStatusRunning, automation_entity.RunStatusWaiting,
			int64(7), "01JAUTOMATION000000000001",
			200,
		).
		WillReturnResult(sqlmock.NewResult(0, 3))

	require.NoError(t, NewRun().Trim(ctx, 7, "01JAUTOMATION000000000001", 200))
	assert.NoError(t, mock.ExpectationsWereMet())
}

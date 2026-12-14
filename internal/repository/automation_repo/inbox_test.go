package automation_repo

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

const (
	inboxUserID     = int64(7)
	inboxSyncID     = "01JAUTOMATION000000000001"
	inboxDevice     = "fp-exec"
	inboxNowMs      = int64(1700000009000)
	inboxClaimLease = inboxNowMs + syncwire.AutomationClaimLeaseMs
)

func inboxEvent(t *testing.T, eventID string) *automation_entity.InboxEvent {
	t.Helper()
	row, err := automation_entity.NewInboxEvent(inboxUserID, eventID, inboxSyncID,
		syncwire.AutomationEventSourceRemote, nil, nil, inboxNowMs)
	require.NoError(t, err)
	return row
}

// Given 一条事件 When Enqueue Then 普通 INSERT 一行，正文与请求头原样落库。
func TestInboxEnqueue_GivenAnEvent_ThenInserted(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	event := inboxEvent(t, "01JEVENT1")
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `automation_inbox_events`")).
		WillReturnResult(sqlmock.NewResult(11, 1))
	mock.ExpectCommit()

	require.NoError(t, NewInbox().Enqueue(ctx, event))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 一条自动化 When CountPending Then 按 (账号, 自动化) 数行：已租未确认的也占额度。
func TestInboxCountPending_GivenAnAutomation_ThenCountsItsRows(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT count(*) FROM `automation_inbox_events` WHERE user_id=? AND automation_sync_id=?")).
		WithArgs(inboxUserID, inboxSyncID).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(12)))

	n, err := NewInbox().CountPending(ctx, inboxUserID, inboxSyncID)
	require.NoError(t, err)
	assert.Equal(t, 12, n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 这台设备是这些自动化的执行设备 When Claim Then 一条事务里「锁定读可取的最老事件 →
// 标记成这台设备租到」：FOR UPDATE 是「两个副本不会交出同一批事件」的落点。
func TestInboxClaim_GivenClaimableEvents_ThenLockedLeasedAndCommitted(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("FROM `automation_inbox_events`")+`.*FOR UPDATE`).
		WithArgs(inboxUserID, inboxSyncID, inboxNowMs,
			automation_entity.InboxEventStatePending, inboxNowMs, 3).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "event_id", "automation_sync_id", "source", "headers", "body",
			"received_at", "expires_at", "state", "claimed_by", "claimed_until", "createtime", "updatetime",
		}).
			AddRow(1, inboxUserID, "01JEVENT1", inboxSyncID, syncwire.AutomationEventSourceRemote,
				"{}", "null", 1700000000000, 1700000000000+syncwire.AutomationEventRetentionMs,
				automation_entity.InboxEventStatePending, "", 0, 1700000000000, 1700000000000).
			AddRow(2, inboxUserID, "01JEVENT2", inboxSyncID, syncwire.AutomationEventSourceWebhook,
				"{}", "null", 1700000001000, 1700000001000+syncwire.AutomationEventRetentionMs,
				automation_entity.InboxEventStatePending, "", 0, 1700000001000, 1700000001000))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `automation_inbox_events` SET")).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	events, more, err := NewInbox().Claim(ctx, inboxUserID, []string{inboxSyncID},
		inboxDevice, inboxNowMs, 2)
	require.NoError(t, err)
	require.Len(t, events, 2)
	assert.False(t, more)
	assert.Equal(t, "01JEVENT1", events[0].EventID, "按 received_at 最老的在前")
	assert.Equal(t, automation_entity.InboxEventStateClaimed, events[0].State)
	assert.Equal(t, inboxDevice, events[0].ClaimedBy)
	assert.Equal(t, inboxClaimLease, events[0].ClaimedUntil)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 可取的比这次上限多 When Claim Then 只交出前 limit 条，More 为真 —— 下一次认领接着取。
func TestInboxClaim_GivenMoreThanTheLimit_ThenMarksMore(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("FROM `automation_inbox_events`") + `.*FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "event_id", "automation_sync_id", "state"}).
			AddRow(1, "01JEVENT1", inboxSyncID, automation_entity.InboxEventStatePending).
			AddRow(2, "01JEVENT2", inboxSyncID, automation_entity.InboxEventStatePending))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `automation_inbox_events` SET")).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	events, more, err := NewInbox().Claim(ctx, inboxUserID, []string{inboxSyncID},
		inboxDevice, inboxNowMs, 1)
	require.NoError(t, err)
	assert.Len(t, events, 1)
	assert.True(t, more)
}

// Given 这台设备没有可取的自动化 When Claim Then 什么都不查：空集合上的 IN 会把整张表扫一遍。
func TestInboxClaim_GivenNoAutomations_ThenNoQuery(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	events, more, err := NewInbox().Claim(ctx, inboxUserID, nil, inboxDevice, inboxNowMs, 50)
	require.NoError(t, err)
	assert.Empty(t, events)
	assert.False(t, more)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 一批确认 When Ack Then 只删这台设备租到的那些：别人的、未知的 id 都无害。
func TestInboxAck_GivenEventIDs_ThenDeletesTheDeviceLeasesOnly(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"DELETE FROM `automation_inbox_events` WHERE user_id=? AND claimed_by=? AND event_id IN (?,?)")).
		WithArgs(inboxUserID, inboxDevice, "01JEVENT1", "01JEVENT2").
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	require.NoError(t, NewInbox().Ack(ctx, inboxUserID, inboxDevice, []string{"01JEVENT1", "01JEVENT2"}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 一个空清单 When Ack Then 一个语句都不发。
func TestInboxAck_GivenNoIDs_ThenNoQuery(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	require.NoError(t, NewInbox().Ack(ctx, inboxUserID, inboxDevice, nil))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 超过一批上限的 id When Ack Then 分块删，不把一条几万参数的 SQL 发给 MySQL。
func TestInboxAck_GivenManyIDs_ThenChunked(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	ids := make([]string, inboxDeleteChunkSize+1)
	for i := range ids {
		ids[i] = "01JEVENT" + string(rune('A'+i%26))
	}
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `automation_inbox_events`")).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `automation_inbox_events`")).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, NewInbox().Ack(ctx, inboxUserID, inboxDevice, ids))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 过期的事件 When LockExpired Then 一条锁定读按 expires_at 扫全站：待取的与租约已经
// 到期的都算，还在租约里的不算。
func TestInboxLockExpired_GivenExpiredEvents_ThenLockedOldestFirst(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta("FROM `automation_inbox_events`")+`.*FOR UPDATE`).
		WithArgs(inboxNowMs, automation_entity.InboxEventStatePending, inboxNowMs, 500).
		WillReturnRows(sqlmock.NewRows([]string{"id", "event_id", "automation_sync_id", "source", "state"}).
			AddRow(1, "01JEVENT1", inboxSyncID, syncwire.AutomationEventSourceRemote,
				automation_entity.InboxEventStatePending))

	events, err := NewInbox().LockExpired(ctx, inboxNowMs, 500)
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, "01JEVENT1", events[0].EventID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 过期事件归属几条自动化 When Delete Then 按账号与事件标识删掉这次处理过的那些。
func TestInboxDelete_GivenEventIDs_ThenDeletesThoseRows(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"DELETE FROM `automation_inbox_events` WHERE user_id=? AND event_id IN (?,?)")).
		WithArgs(inboxUserID, "01JEVENT1", "01JEVENT2").
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	require.NoError(t, NewInbox().Delete(ctx, inboxUserID, []string{"01JEVENT1", "01JEVENT2"}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 收件箱里还有事件 When Automations Then 一条去重查询交出 (账号, 自动化)，按账号与同步
// 标识排好序并支持游标翻页：过期任务据此找出已删除自动化的遗留事件。
func TestInboxAutomations_GivenQueuedEvents_ThenDistinctOwners(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT DISTINCT `user_id`,`automation_sync_id` FROM `automation_inbox_events` ORDER BY user_id, automation_sync_id LIMIT ?")).
		WithArgs(500).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "automation_sync_id"}).
			AddRow(inboxUserID, inboxSyncID))

	refs, err := NewInbox().Automations(ctx, 0, "", 500)
	require.NoError(t, err)
	require.Len(t, refs, 1)
	assert.Equal(t, inboxUserID, refs[0].UserID)
	assert.Equal(t, inboxSyncID, refs[0].AutomationSyncID)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT DISTINCT `user_id`,`automation_sync_id` FROM `automation_inbox_events` WHERE (user_id>? OR (user_id=? AND automation_sync_id>?)) ORDER BY user_id, automation_sync_id LIMIT ?")).
		WithArgs(inboxUserID, inboxUserID, inboxSyncID, 500).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "automation_sync_id"}).
			AddRow(inboxUserID, "01JAUTOMATION000000000002"))

	next, err := NewInbox().Automations(ctx, inboxUserID, inboxSyncID, 500)
	require.NoError(t, err)
	require.Len(t, next, 1)
	assert.Equal(t, "01JAUTOMATION000000000002", next[0].AutomationSyncID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 过期清理要求删掉一条已删除自动化的全部事件 When DeleteByAutomation Then 一条 DELETE
// 按 (账号, 自动化) 删完，交回行数。
func TestInboxDeleteByAutomation_GivenAnAutomation_ThenDeletesAllItsEvents(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"DELETE FROM `automation_inbox_events` WHERE user_id=? AND automation_sync_id=?")).
		WithArgs(inboxUserID, inboxSyncID).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()

	deleted, err := NewInbox().DeleteByAutomation(ctx, inboxUserID, inboxSyncID)
	require.NoError(t, err)
	assert.Equal(t, int64(3), deleted)
	assert.NoError(t, mock.ExpectationsWereMet())
}

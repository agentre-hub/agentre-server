package orgwrite

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// WithBatch：批里的几次完整写入并进一个事务，提交之后只广播一次、带最高版本。

// broadcastCall 是一条发出去的同步版本信号。
type broadcastCall struct {
	userID  int64
	version int64
}

// stubBroadcaster 记下每一次广播。
type stubBroadcaster struct {
	mu    sync.Mutex
	calls []broadcastCall
}

func (b *stubBroadcaster) record(_ context.Context, userID, version int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, broadcastCall{userID: userID, version: version})
}

func (b *stubBroadcaster) recorded() []broadcastCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]broadcastCall(nil), b.calls...)
}

func setupBatchTest(t *testing.T) (context.Context, *hubtest.TxLog, *stubBroadcaster) {
	t.Helper()
	ctx, txLog := hubtest.TxDatabase(t)
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	mObj := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	mState := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(mObj)
	sync_repo.RegisterSyncState(mState)
	t.Cleanup(func() {
		sync_repo.RegisterSyncObject(nil)
		sync_repo.RegisterSyncState(nil)
	})
	mState.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil).AnyTimes()
	var version int64 = 40
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).DoAndReturn(
		func(context.Context, int64, int64) (int64, error) { version++; return version, nil }).AnyTimes()
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	rec := &stubBroadcaster{}
	SetBroadcaster(rec.record)
	t.Cleanup(func() { SetBroadcaster(nil) })
	return ctx, txLog, rec
}

// writeDept 落一行组织对象并广播，模拟一次「完整写入」（写入路径都是这个形状）。
func writeDept(ctx context.Context, userID int64) error {
	row := &sync_entity.SyncObject{
		UserID: userID, Kind: sync_entity.KindDepartment, SyncID: NewSyncID(1_700_000_000_000),
		Payload: `{"name":"QA"}`,
	}
	if err := WriteRow(ctx, userID, row); err != nil {
		return err
	}
	Broadcast(ctx, userID, row.Version)
	return nil
}

func TestWithBatch_GivenTwoWritesAndANestedBatch_ThenOneCommitAndOneSignalWithTheHighestVersion(t *testing.T) {
	ctx, txLog, chans := setupBatchTest(t)

	err := WithBatch(ctx, 7, func(ctx context.Context) error {
		if err := writeDept(ctx, 7); err != nil {
			return err
		}
		if err := writeDept(ctx, 7); err != nil {
			return err
		}
		return WithBatch(ctx, 7, func(ctx context.Context) error { return writeDept(ctx, 7) })
	})

	require.NoError(t, err)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txLog.Events())
	assert.Equal(t, []broadcastCall{{userID: 7, version: 43}}, chans.recorded())
}

func TestWithBatch_GivenAWriteForAnotherAccount_ThenRollsBackAndSignalsNothing(t *testing.T) {
	ctx, txLog, chans := setupBatchTest(t)

	err := WithBatch(ctx, 7, func(ctx context.Context) error {
		if err := writeDept(ctx, 7); err != nil {
			return err
		}
		return WithTx(ctx, 8, func(context.Context) error { return nil })
	})

	require.Error(t, err)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txLog.Events())
	assert.Empty(t, chans.recorded())
}

func TestWithBatch_GivenNothingWritten_ThenNoSignal(t *testing.T) {
	ctx, txLog, chans := setupBatchTest(t)

	require.NoError(t, WithBatch(ctx, 7, func(context.Context) error { return nil }))
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txLog.Events())
	assert.Empty(t, chans.recorded())
}

// AfterCommit：提交之后才该发生的副作用（例如吊销 agentred 缓存的租约）。批外
// 当场执行；批内留到外面那一批提交之后，回滚就一次都不执行——提交前就发出去的话，收到
// 信号立刻重新申请的一方读到的还是旧值。
func TestAfterCommit_GivenNoBatch_ThenRunsRightAway(t *testing.T) {
	ctx, txLog, _ := setupBatchTest(t)
	var ran []string

	AfterCommit(ctx, func(ctx context.Context) { ran = append(ran, "after "+eventsOf(txLog)) })

	assert.Equal(t, []string{"after []"}, ran)
}

func TestAfterCommit_GivenABatch_ThenRunsOnlyAfterTheBatchCommitsInOrder(t *testing.T) {
	ctx, txLog, _ := setupBatchTest(t)
	var ran []string

	err := WithBatch(ctx, 7, func(ctx context.Context) error {
		if err := writeDept(ctx, 7); err != nil {
			return err
		}
		AfterCommit(ctx, func(context.Context) { ran = append(ran, "first "+eventsOf(txLog)) })
		return WithBatch(ctx, 7, func(ctx context.Context) error {
			AfterCommit(ctx, func(context.Context) { ran = append(ran, "nested "+eventsOf(txLog)) })
			return nil
		})
	})

	require.NoError(t, err)
	assert.Equal(t, []string{"first [BEGIN COMMIT]", "nested [BEGIN COMMIT]"}, ran)
}

func TestAfterCommit_GivenTheBatchRollsBack_ThenNeverRuns(t *testing.T) {
	ctx, txLog, _ := setupBatchTest(t)
	ran := false

	err := WithBatch(ctx, 7, func(ctx context.Context) error {
		AfterCommit(ctx, func(context.Context) { ran = true })
		return WithTx(ctx, 8, func(context.Context) error { return nil })
	})

	require.Error(t, err)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txLog.Events())
	assert.False(t, ran)
}

// SaveRow 自带一个事务，提交之后广播一次——批外走的就是这一条。
func TestSaveRow_GivenNoBatch_ThenOneCommitAndOneSignal(t *testing.T) {
	ctx, txLog, chans := setupBatchTest(t)
	row := &sync_entity.SyncObject{UserID: 7, Kind: sync_entity.KindDepartment, SyncID: NewSyncID(1)}

	require.NoError(t, SaveRow(ctx, 7, row))

	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txLog.Events())
	assert.Equal(t, []broadcastCall{{userID: 7, version: 41}}, chans.recorded())
	assert.Equal(t, int64(41), row.Version)
	assert.Equal(t, ServerOriginFingerprint, row.OriginFingerprint)
}

func eventsOf(txLog *hubtest.TxLog) string { return fmt.Sprint(txLog.Events()) }

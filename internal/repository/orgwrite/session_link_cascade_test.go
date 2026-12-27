package orgwrite

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
)

func TestTombstoneSessionLinks_OnlyTheMatchingLinksAndReportsTheHighestVersion(t *testing.T) {
	mObj, mState := registerLinkMocks(t)
	const uid int64 = 9
	rows := []*sync_entity.SyncObject{
		{ID: 1, Kind: syncwire.KindSessionIssueLink, Payload: `{"conversation_id":"c1","issue_sync_id":"i1"}`},
		{ID: 2, Kind: syncwire.KindSessionIssueLink, Payload: `{"conversation_id":"c1","issue_sync_id":"i2"}`},
		{ID: 3, Kind: syncwire.KindSessionIssueLink, Payload: `{"conversation_id":"c2","issue_sync_id":"i1"}`},
		{ID: 4, Kind: syncwire.KindSessionIssueLink, Payload: `broken`},
	}
	for name, tc := range map[string]struct {
		run  func(context.Context) (int64, error)
		want []int64
	}{
		"session": {func(ctx context.Context) (int64, error) { return TombstoneLinksOfSession(ctx, uid, "c1") }, []int64{1, 2}},
		"issues": {func(ctx context.Context) (int64, error) {
			return TombstoneLinksOfIssues(ctx, uid, map[string]bool{"i1": true})
		}, []int64{1, 3}},
	} {
		t.Run(name, func(t *testing.T) {
			mObj.EXPECT().ListByKinds(gomock.Any(), uid, []string{syncwire.KindSessionIssueLink}).Return(rows, nil)
			var version int64 = 100
			mState.EXPECT().NextVersion(gomock.Any(), uid, int64(1)).DoAndReturn(
				func(context.Context, int64, int64) (int64, error) { version++; return version, nil }).Times(2)
			var ids []int64
			mObj.EXPECT().Tombstone(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, id, _, _ int64) (int64, error) { ids = append(ids, id); return 1, nil }).Times(2)

			last, err := tc.run(context.Background())
			require.NoError(t, err)
			assert.Equal(t, tc.want, ids)
			assert.EqualValues(t, 102, last)
		})
	}
}

// 没有要删的对象时不读库；出错时原样上抛，外层事务据此回滚。
func TestTombstoneSessionLinks_GivenNothingToMatch_ThenNoQueryAndErrorsPropagate(t *testing.T) {
	mObj, mState := registerLinkMocks(t)
	for _, run := range []func() (int64, error){
		func() (int64, error) { return TombstoneLinksOfSession(context.Background(), 9, "") },
		func() (int64, error) { return TombstoneLinksOfIssues(context.Background(), 9, nil) },
	} {
		last, err := run()
		require.NoError(t, err)
		assert.Zero(t, last)
	}

	boom := errors.New("boom")
	mObj.EXPECT().ListByKinds(gomock.Any(), gomock.Any(), gomock.Any()).Return([]*sync_entity.SyncObject{
		{ID: 1, Kind: syncwire.KindSessionIssueLink, Payload: `{"conversation_id":"c1","issue_sync_id":"i1"}`},
	}, nil)
	mState.EXPECT().NextVersion(gomock.Any(), gomock.Any(), gomock.Any()).Return(int64(1), nil)
	mObj.EXPECT().Tombstone(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(int64(0), boom)
	_, err := TombstoneLinksOfSession(context.Background(), 9, "c1")
	require.ErrorIs(t, err, boom)
}

// 派发记录在任一端的会话移出账号时整条删掉：挑哪几条由仓储的查询定，这里全部落墓碑。
func TestTombstoneDispatchesOfSession_TombstonesEveryRecordNamingIt(t *testing.T) {
	mObj, mState := registerLinkMocks(t)
	mObj.EXPECT().ListSessionDispatches(gomock.Any(), int64(9), "c1").Return([]*sync_entity.SyncObject{{ID: 1}, {ID: 2}}, nil)
	var version int64 = 100
	mState.EXPECT().NextVersion(gomock.Any(), int64(9), int64(1)).DoAndReturn(
		func(context.Context, int64, int64) (int64, error) { version++; return version, nil }).Times(2)
	mObj.EXPECT().Tombstone(gomock.Any(), int64(1), int64(101), gomock.Any()).Return(int64(1), nil)
	mObj.EXPECT().Tombstone(gomock.Any(), int64(2), int64(102), gomock.Any()).Return(int64(1), nil)

	last, err := TombstoneDispatchesOfSession(context.Background(), 9, "c1")
	require.NoError(t, err)
	assert.EqualValues(t, 102, last)

	last, err = TombstoneDispatchesOfSession(context.Background(), 9, "")
	require.NoError(t, err)
	assert.Zero(t, last)
}

func registerLinkMocks(t *testing.T) (*mock_sync_repo.MockSyncObjectRepo, *mock_sync_repo.MockSyncStateRepo) {
	t.Helper()
	ctrl := gomock.NewController(t)
	mObj, mState := mock_sync_repo.NewMockSyncObjectRepo(ctrl), mock_sync_repo.NewMockSyncStateRepo(ctrl)
	prevObj, prevState := sync_repo.SyncObject(), sync_repo.SyncState()
	sync_repo.RegisterSyncObject(mObj)
	sync_repo.RegisterSyncState(mState)
	t.Cleanup(func() {
		sync_repo.RegisterSyncObject(prevObj)
		sync_repo.RegisterSyncState(prevState)
	})
	return mObj, mState
}

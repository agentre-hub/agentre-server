package orgwrite

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
)

func TestTombstoneProjectReviews_OnlyHitsSubtreeAndChildrenInOneRead(t *testing.T) {
	ctrl := gomock.NewController(t)
	mObj := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	mState := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	prevObj, prevState := sync_repo.SyncObject(), sync_repo.SyncState()
	sync_repo.RegisterSyncObject(mObj)
	sync_repo.RegisterSyncState(mState)
	t.Cleanup(func() {
		sync_repo.RegisterSyncObject(prevObj)
		sync_repo.RegisterSyncState(prevState)
	})

	const uid int64 = 9
	mObj.EXPECT().ListByKinds(gomock.Any(), uid, reviewCascadeKinds).Return([]*sync_entity.SyncObject{
		{ID: 1, Kind: sync_entity.KindReview, SyncID: "r1", Payload: `{"project_sync_id":"p1"}`},
		{ID: 2, Kind: sync_entity.KindReview, SyncID: "r2", Payload: `{"project_sync_id":"p2"}`},
		{ID: 3, Kind: sync_entity.KindReview, SyncID: "r-other", Payload: `{"project_sync_id":"p9"}`},
		{ID: 4, Kind: sync_entity.KindReviewActivity, SyncID: "a1", Payload: `{"review_sync_id":"r1"}`},
		{ID: 5, Kind: sync_entity.KindReviewThread, SyncID: "t2", Payload: `{"review_sync_id":"r2"}`},
		{ID: 6, Kind: sync_entity.KindReviewComment, SyncID: "c2", Payload: `{"review_sync_id":"r2"}`},
		{ID: 7, Kind: sync_entity.KindReviewComment, SyncID: "c-other", Payload: `{"review_sync_id":"r-other"}`},
		{ID: 8, Kind: sync_entity.KindReviewMark, SyncID: "m1", Payload: `{"review_sync_id":"r1","round":1,"item_id":"1-1","mark":"approved"}`},
		{ID: 9, Kind: sync_entity.KindReviewMark, SyncID: "m-other", Payload: `{"review_sync_id":"r-other","round":1,"item_id":"1-1","mark":"approved"}`},
	}, nil)

	var ver int64 = 100
	mState.EXPECT().NextVersion(gomock.Any(), uid, int64(1)).DoAndReturn(
		func(context.Context, int64, int64) (int64, error) { ver++; return ver, nil }).Times(6)

	var ids []int64
	mObj.EXPECT().Tombstone(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id, _, _ int64) (int64, error) {
			ids = append(ids, id)
			return 1, nil
		}).Times(6)

	n, err := TombstoneProjectReviews(context.Background(), uid, map[string]bool{"p1": true, "p2": true})
	require.NoError(t, err)
	assert.Equal(t, 6, n)
	assert.Equal(t, []int64{4, 5, 6, 8, 1, 2}, ids, "先落子行墓碑（含 mark），再落审阅主行墓碑")
}

func TestClearIssueFromReviews_PreservesUnknownFieldsAndSkipsUnrelated(t *testing.T) {
	ctrl := gomock.NewController(t)
	mObj := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	mState := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	prevObj, prevState := sync_repo.SyncObject(), sync_repo.SyncState()
	sync_repo.RegisterSyncObject(mObj)
	sync_repo.RegisterSyncState(mState)
	t.Cleanup(func() {
		sync_repo.RegisterSyncObject(prevObj)
		sync_repo.RegisterSyncState(prevState)
	})

	const uid int64 = 9
	mObj.EXPECT().ListByKinds(gomock.Any(), uid, []string{sync_entity.KindReview}).Return([]*sync_entity.SyncObject{
		{ID: 1, UserID: uid, Kind: sync_entity.KindReview, SyncID: "r1", Payload: `{"project_sync_id":"p1","issue_sync_id":"i1","keep_me":true}`},
		{ID: 2, UserID: uid, Kind: sync_entity.KindReview, SyncID: "r2", Payload: `{"project_sync_id":"p1","issue_sync_id":"i2"}`},
	}, nil)
	mState.EXPECT().NextVersion(gomock.Any(), uid, int64(1)).Return(int64(201), nil)

	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	n, err := ClearIssueFromReviews(context.Background(), uid, "i1")
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	require.NotNil(t, saved)
	assert.Equal(t, "r1", saved.SyncID)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(saved.Payload), &m))
	assert.Equal(t, "", m["issue_sync_id"])
	assert.Equal(t, true, m["keep_me"])
}

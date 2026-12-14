package review_ctr

import (
	"context"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	api "github.com/agentre-hub/agentre-server/internal/api/review"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/review_svc"
	"github.com/agentre-hub/agentre-server/internal/service/review_svc/mock_review_svc"
)

func setupReviewMux(t *testing.T, userID int64) (*muxtest.TestMux, *mock_review_svc.MockReviewSvc) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctrl := gomock.NewController(t)
	mockSvc := mock_review_svc.NewMockReviewSvc(ctrl)
	ctr := New(mockSvc)

	testMux := muxtest.NewTestMux()
	g := testMux.Group("/api/v1", func(c *gin.Context) {
		ginctx.SetUserID(c, userID)
		c.Next()
	})
	g.Bind(
		ctr.List,
		ctr.Get,
		ctr.Create,
		ctr.Patch,
		ctr.Ready,
		ctr.Submit,
		ctr.Close,
		ctr.Reopen,
		ctr.Merged,
		ctr.Upstream,
		ctr.CreateThread,
		ctr.UpdateThread,
		ctr.DeleteThread,
		ctr.CreateComment,
	)
	return testMux, mockSvc
}

func TestReviewCtr_ListAndGet(t *testing.T) {
	tm, mockSvc := setupReviewMux(t, 7)

	mockSvc.EXPECT().List(gomock.Any(), review_svc.ListQuery{
		UserID: 7, Status: review.StatusPending, Keyword: "auth",
	}).Return(&review_svc.ListResult{
		Items: []review_svc.ReviewView{{
			SyncID: "01JREVW000000000000000ABCD", ShortID: "0000ABCD",
			ProjectSyncID: "proj-1", Title: "Fix auth", Status: review.StatusPending,
			NeedsMe: true, UnresolvedCount: 2, DraftCount: 1,
		}},
		StatusCounts: map[string]int64{review.StatusPending: 1},
		NeedsMeCount: 1,
		OpenCount:    1,
	}, nil)

	var listResp api.ListResponse
	err := tm.Do(context.Background(), &api.ListRequest{Status: review.StatusPending, Keyword: "auth"}, &listResp)
	require.NoError(t, err)
	require.Len(t, listResp.Items, 1)
	assert.Equal(t, "0000ABCD", listResp.Items[0].ShortID)
	assert.Equal(t, int64(1), listResp.NeedsMeCount)

	mockSvc.EXPECT().Get(gomock.Any(), int64(7), "01JREVW000000000000000ABCD").Return(&review_svc.DetailResult{
		Review:     review_svc.ReviewView{SyncID: "01JREVW000000000000000ABCD", ShortID: "0000ABCD"},
		Activities: []review_svc.ActivityView{{SyncID: "act-1", Kind: review.ActivityCreated}},
		Threads:    []review_svc.ThreadView{{SyncID: "th-1", Path: "a.go", Side: review.SideSource}},
		Comments:   []review_svc.CommentView{{SyncID: "cm-1", ThreadSyncID: "th-1", Body: "hi"}},
	}, nil)

	var getResp api.GetResponse
	err = tm.Do(context.Background(), &api.GetRequest{ID: "01JREVW000000000000000ABCD"}, &getResp)
	require.NoError(t, err)
	assert.Equal(t, "01JREVW000000000000000ABCD", getResp.Review.SyncID)
	require.Len(t, getResp.Activities, 1)
	require.Len(t, getResp.Threads, 1)
	require.Len(t, getResp.Comments, 1)
}

func TestReviewCtr_SubmitReturnsDelivery(t *testing.T) {
	tm, mockSvc := setupReviewMux(t, 7)

	mockSvc.EXPECT().Submit(gomock.Any(), review_svc.SubmitInput{
		UserID: 7, ReviewRef: "rev-1", Verdict: review.VerdictChanges, Summary: "please fix",
	}).Return(&review_svc.MutationResult{
		SyncID:  "rev-1",
		Version: 42,
		Delivery: &review_svc.Delivery{
			Conversation:      "conv-1",
			DeviceFingerprint: "fp-1",
			ProjectSyncID:     "proj-1",
			Text:              "审阅 rev-1 需要修改",
		},
	}, nil)

	var resp api.MutationResponse
	err := tm.Do(context.Background(), &api.SubmitRequest{
		ID: "rev-1", Verdict: review.VerdictChanges, Summary: "please fix",
	}, &resp)
	require.NoError(t, err)
	assert.Equal(t, int64(42), resp.Version)
	require.NotNil(t, resp.Delivery)
	assert.Equal(t, "conv-1", resp.Delivery.Conversation)
	assert.Equal(t, "审阅 rev-1 需要修改", resp.Delivery.Text)
}

func TestReviewController_PatchForwardsOriginAgentAndTitle(t *testing.T) {
	tm, svc := setupReviewMux(t, 42)
	conv, fp, agentID, title := "conv-fix-1", "fp-fix", "ag-fix-1", "Fixer session"
	svc.EXPECT().Patch(gomock.Any(), review_svc.PatchInput{
		UserID:             42,
		ReviewRef:          "rev-1",
		OriginConversation: &conv,
		DeviceFingerprint:  &fp,
		OriginAgentSyncID:  &agentID,
		OriginTitle:        &title,
	}).Return(&review_svc.MutationResult{SyncID: "rev-1", Version: 55}, nil)

	var resp api.MutationResponse
	err := tm.Do(context.Background(), &api.PatchRequest{
		ID:                 "rev-1",
		OriginConversation: &conv,
		DeviceFingerprint:  &fp,
		OriginAgentSyncID:  &agentID,
		OriginTitle:        &title,
	}, &resp)
	require.NoError(t, err)
	assert.Equal(t, int64(55), resp.Version)
}

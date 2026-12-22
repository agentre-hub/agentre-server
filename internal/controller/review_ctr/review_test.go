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
		ctr.UpdateComment,
		ctr.DeleteComment,
		ctr.SetMark,
		ctr.AddReviewer,
		ctr.RemoveReviewer,
		ctr.Arrange,
		ctr.Resume,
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
			HasCode: true, NeedsMe: true, UnresolvedCount: 2, DraftCount: 1, UnseenCount: 3,
			AttachmentCount: 4, ChecklistCount: 5,
			Reviewers: []review.Reviewer{{Kind: review.ActorUser}},
		}},
		StatusCounts: map[string]int64{review.StatusPending: 1},
		NeedsMeCount: 1,
		Revision:     "15.3",
		OpenCount:    1,
	}, nil)

	var listResp api.ListResponse
	err := tm.Do(context.Background(), &api.ListRequest{Status: review.StatusPending, Keyword: "auth"}, &listResp)
	require.NoError(t, err)
	require.Len(t, listResp.Items, 1)
	assert.Equal(t, "0000ABCD", listResp.Items[0].ShortID)
	assert.Equal(t, 3, listResp.Items[0].UnseenCount)
	assert.Equal(t, 4, listResp.Items[0].AttachmentCount)
	assert.Equal(t, 5, listResp.Items[0].ChecklistCount)
	assert.Equal(t, int64(1), listResp.NeedsMeCount)
	assert.Equal(t, "15.3", listResp.Revision)

	draftMark := review.MarkApproved
	mockSvc.EXPECT().Get(gomock.Any(), int64(7), "01JREVW000000000000000ABCD").Return(&review_svc.DetailResult{
		Review: review_svc.ReviewView{
			SyncID: "01JREVW000000000000000ABCD", ShortID: "0000ABCD",
			Reviewers: []review.Reviewer{{Kind: review.ActorUser}},
		},
		Rounds: []review_svc.RoundView{{Round: 1, Note: "first round"}},
		Checklist: []review.ChecklistItemView{{
			Item: review.ChecklistItem{ID: "1-1", Title: "Tests", State: review.ItemDone}, DraftMark: &draftMark, EffectiveMark: review.MarkApproved,
		}},
		Activities:    []review_svc.ActivityView{{SyncID: "act-1", Kind: review.ActivitySubmitted, ThreadSyncIDs: []string{"th-1"}}},
		PlainComments: []review_svc.CommentView{{SyncID: "cm-p", Body: "overview note"}},
		Threads: []review_svc.ThreadView{{
			SyncID: "th-1", Anchor: review.AnchorCode, Path: "a.go", Side: review.SideSource,
			Comments: []review_svc.CommentView{{SyncID: "cm-1", ThreadSyncID: "th-1", Body: "hi"}},
		}},
	}, nil)

	var getResp api.GetResponse
	err = tm.Do(context.Background(), &api.GetRequest{ID: "01JREVW000000000000000ABCD"}, &getResp)
	require.NoError(t, err)
	assert.Equal(t, "01JREVW000000000000000ABCD", getResp.Review.SyncID)
	require.Len(t, getResp.Rounds, 1)
	require.Len(t, getResp.Checklist, 1)
	require.Len(t, getResp.Activities, 1)
	assert.Equal(t, []string{"th-1"}, getResp.Activities[0].ThreadSyncIDs)
	require.Len(t, getResp.PlainComments, 1)
	require.Len(t, getResp.Threads, 1)
	require.Len(t, getResp.Threads[0].Comments, 1)
}

func TestReviewCtr_SubmitReturnsDeliveries(t *testing.T) {
	tm, mockSvc := setupReviewMux(t, 7)

	mockSvc.EXPECT().Submit(gomock.Any(), review_svc.SubmitInput{
		UserID: 7, ReviewRef: "rev-1", Verdict: review.VerdictChanges, Summary: "please fix",
		ViewedRound: 1, ToAgents: []string{"ag-2"},
	}).Return(&review_svc.MutationResult{
		SyncID:  "rev-1",
		Version: 42,
		Deliveries: []review_svc.Delivery{
			{
				Role:              review_svc.DeliveryRoleOrigin,
				Conversation:      "conv-1",
				DeviceFingerprint: "fp-1",
				ProjectSyncID:     "proj-1",
				Text:              "审阅 rev-1 需要修改",
			},
			{
				Role:          review_svc.DeliveryRoleReviewer,
				AgentSyncID:   "ag-2",
				ProjectSyncID: "proj-1",
				Text:          "提到了你",
			},
		},
	}, nil)

	var resp api.MutationResponse
	err := tm.Do(context.Background(), &api.SubmitRequest{
		ID: "rev-1", Verdict: review.VerdictChanges, Summary: "please fix",
		ViewedRound: 1, ToAgents: []string{"ag-2"},
	}, &resp)
	require.NoError(t, err)
	assert.Equal(t, int64(42), resp.Version)
	require.Len(t, resp.Deliveries, 2)
	assert.Equal(t, "conv-1", resp.Deliveries[0].Conversation)
	assert.Equal(t, "ag-2", resp.Deliveries[1].AgentSyncID)
}

func TestReviewCtr_CreateCommentPublishesDrafts(t *testing.T) {
	tm, mockSvc := setupReviewMux(t, 7)
	mockSvc.EXPECT().CreateComment(gomock.Any(), review_svc.CreateCommentInput{
		UserID: 7, ReviewRef: "rev-1", PublishDrafts: true,
	}).Return(&review_svc.CommentMutationResult{
		Version:    12,
		Deliveries: []review_svc.Delivery{{Role: review_svc.DeliveryRoleOrigin, Conversation: "conv-1", Text: "草稿"}},
	}, nil)

	var resp api.CommentMutationResponse
	require.NoError(t, tm.Do(context.Background(), &api.CreateCommentRequest{ID: "rev-1", PublishDrafts: true}, &resp))
	assert.Empty(t, resp.SyncID)
	assert.Equal(t, int64(12), resp.Version)
	require.Len(t, resp.Deliveries, 1)
	assert.Empty(t, resp.Deliveries[0].CommentID)
}

func TestReviewCtr_V2Endpoints(t *testing.T) {
	tm, svc := setupReviewMux(t, 42)
	title := "Fixer session"
	svc.EXPECT().Patch(gomock.Any(), review_svc.PatchInput{
		UserID:            42,
		ReviewRef:         "rev-1",
		Role:              "origin",
		AgentSyncID:       "ag-fix-1",
		Conversation:      "conv-fix-1",
		DeviceFingerprint: "fp-fix",
		OriginTitle:       &title,
	}).Return(&review_svc.MutationResult{SyncID: "rev-1", Version: 55}, nil)

	var patchResp api.MutationResponse
	require.NoError(t, tm.Do(context.Background(), &api.PatchRequest{
		ID: "rev-1", Role: "origin", AgentSyncID: "ag-fix-1",
		Conversation: "conv-fix-1", DeviceFingerprint: "fp-fix", OriginTitle: &title,
	}, &patchResp))
	assert.Equal(t, int64(55), patchResp.Version)

	svc.EXPECT().SetMark(gomock.Any(), review_svc.SetMarkInput{
		UserID: 42, ReviewRef: "rev-1", ItemID: "1-1", Mark: review.MarkApproved,
	}).Return(&review_svc.MutationResult{SyncID: "mk-1", Version: 56}, nil)
	var markResp api.MutationResponse
	require.NoError(t, tm.Do(context.Background(), &api.SetMarkRequest{
		ID: "rev-1", Item: "1-1", Mark: review.MarkApproved,
	}, &markResp))
	assert.Equal(t, int64(56), markResp.Version)

	svc.EXPECT().AddReviewer(gomock.Any(), review_svc.ReviewerActionInput{
		UserID: 42, ReviewRef: "rev-1", AgentSyncID: "ag-2",
	}).Return(&review_svc.MutationResult{SyncID: "rev-1", Version: 57}, nil)
	var addRevResp api.MutationResponse
	require.NoError(t, tm.Do(context.Background(), &api.AddReviewerRequest{ID: "rev-1", Agent: "ag-2"}, &addRevResp))

	svc.EXPECT().RemoveReviewer(gomock.Any(), review_svc.ReviewerActionInput{
		UserID: 42, ReviewRef: "rev-1", AgentSyncID: "ag-2",
	}).Return(&review_svc.MutationResult{SyncID: "rev-1", Version: 58}, nil)
	var rmRevResp api.MutationResponse
	require.NoError(t, tm.Do(context.Background(), &api.RemoveReviewerRequest{ID: "rev-1", Agent: "ag-2"}, &rmRevResp))

	svc.EXPECT().UpdateComment(gomock.Any(), review_svc.UpdateCommentInput{
		UserID: 42, ReviewRef: "rev-1", CommentSyncID: "cm-1",
		DeliveredConversation: "conv-1", DeliveredQueueID: "q-1",
	}).Return(&review_svc.CommentMutationResult{SyncID: "cm-1", Version: 59}, nil)
	var updCmResp api.CommentMutationResponse
	require.NoError(t, tm.Do(context.Background(), &api.UpdateCommentRequest{
		ID: "rev-1", CID: "cm-1", DeliveredConversation: "conv-1", DeliveredQueueID: "q-1",
	}, &updCmResp))

	svc.EXPECT().DeleteComment(gomock.Any(), review_svc.DeleteCommentInput{
		UserID: 42, ReviewRef: "rev-1", CommentSyncID: "cm-1",
	}).Return(&review_svc.CommentMutationResult{SyncID: "cm-1", Version: 60}, nil)
	var delCmResp api.CommentMutationResponse
	require.NoError(t, tm.Do(context.Background(), &api.DeleteCommentRequest{ID: "rev-1", CID: "cm-1"}, &delCmResp))

	svc.EXPECT().Arrange(gomock.Any(), review_svc.ArrangeInput{
		UserID: 42, Conversation: "conv-1", HasCode: true,
	}).Return("arrange prompt", nil)
	var arrResp api.ArrangeResponse
	require.NoError(t, tm.Do(context.Background(), &api.ArrangeRequest{Conversation: "conv-1", HasCode: true}, &arrResp))
	assert.Equal(t, "arrange prompt", arrResp.Text)

	svc.EXPECT().Resume(gomock.Any(), review_svc.ResumeInput{
		UserID: 42, ReviewRef: "rev-1", AgentSyncID: "ag-1",
	}).Return(&review_svc.MutationResult{
		SyncID: "rev-1", Version: 61,
		Deliveries: []review_svc.Delivery{{Role: "origin", AgentSyncID: "ag-1", Text: "resume"}},
	}, nil)
	var resResp api.MutationResponse
	require.NoError(t, tm.Do(context.Background(), &api.ResumeRequest{ID: "rev-1", AgentSyncID: "ag-1"}, &resResp))
	require.Len(t, resResp.Deliveries, 1)
}

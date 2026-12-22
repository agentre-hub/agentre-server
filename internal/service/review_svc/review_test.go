package review_svc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/agent_session_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/attachment_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo/mock_agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo/mock_attachment_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/issue_svc"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

const (
	testUID      int64 = 7
	testProjID         = "01JPROJ0000000000000000001"
	testRevID          = "01JREVW000000000000000ABCD"
	testRevShort       = "0000ABCD"
	testAgent1         = "01JAGNT0000000000000000001"
	testAgent2         = "01JAGNT0000000000000000002"
	testIssueID        = "01JISSU0000000000000000001"
	testSHA1           = "1111111111111111111111111111111111111111"
	testSHA2           = "2222222222222222222222222222222222222222"
	testBaseSHA        = "0000000000000000000000000000000000000000"
	testMergeSHA       = "3333333333333333333333333333333333333333"
)

var (
	testAttHash1 = strings.Repeat("a", 64)
	testAttHash2 = strings.Repeat("b", 64)
	testAttHash3 = strings.Repeat("c", 64)
)

type stubIssueBoard struct {
	issue_svc.IssueBoardSvc
	calls []issue_svc.IssueWriteInput
	ver   int64
}

func (s *stubIssueBoard) UpdateIssue(_ context.Context, in issue_svc.IssueWriteInput) (*workspace_svc.OrgWriteResult, error) {
	s.calls = append(s.calls, in)
	return &workspace_svc.OrgWriteResult{SyncID: in.SyncID, Version: s.ver}, nil
}

type testEnv struct {
	ctx       context.Context
	obj       *mock_sync_repo.MockSyncObjectRepo
	state     *mock_sync_repo.MockSyncStateRepo
	attach    *mock_attachment_repo.MockAttachmentRepo
	dev       *mock_device_repo.MockDeviceRepo
	savedSess *mock_agent_session_repo.MockSaveRepo
	issue     *stubIssueBoard
	broadcast []int64
}

func newTestEnv(t *testing.T, withTx bool) *testEnv {
	t.Helper()
	ctrl := gomock.NewController(t)
	env := &testEnv{
		ctx:       context.Background(),
		obj:       mock_sync_repo.NewMockSyncObjectRepo(ctrl),
		state:     mock_sync_repo.NewMockSyncStateRepo(ctrl),
		attach:    mock_attachment_repo.NewMockAttachmentRepo(ctrl),
		dev:       mock_device_repo.NewMockDeviceRepo(ctrl),
		savedSess: mock_agent_session_repo.NewMockSaveRepo(ctrl),
		issue:     &stubIssueBoard{ver: 99},
	}
	if withTx {
		ctx, _, sqlMock := hubtest.Database(t)
		sqlMock.ExpectBegin()
		sqlMock.ExpectCommit()
		env.ctx = ctx
	}

	prevObj, prevState := sync_repo.SyncObject(), sync_repo.SyncState()
	prevAttach := attachment_repo.Attachment()
	prevDev := device_repo.Device()
	prevSess := agent_session_repo.Save()
	prevIssue := issue_svc.IssueBoard()
	prevNow := reviewNow

	sync_repo.RegisterSyncObject(env.obj)
	sync_repo.RegisterSyncState(env.state)
	attachment_repo.RegisterAttachment(env.attach)
	device_repo.RegisterDevice(env.dev)
	agent_session_repo.RegisterSave(env.savedSess)
	issue_svc.SetIssueBoard(env.issue)
	reviewNow = func() int64 { return 1_700_000_000_000 }
	orgwrite.SetBroadcaster(func(_ context.Context, _ int64, ver int64) {
		env.broadcast = append(env.broadcast, ver)
	})

	t.Cleanup(func() {
		sync_repo.RegisterSyncObject(prevObj)
		sync_repo.RegisterSyncState(prevState)
		attachment_repo.RegisterAttachment(prevAttach)
		device_repo.RegisterDevice(prevDev)
		agent_session_repo.RegisterSave(prevSess)
		issue_svc.SetIssueBoard(prevIssue)
		reviewNow = prevNow
		orgwrite.SetBroadcaster(nil)
	})
	return env
}

func assertBizCode(t *testing.T, err error, want int) {
	t.Helper()
	require.Error(t, err)
	var he *httputils.Error
	require.ErrorAs(t, err, &he, "unexpected error type: %v", err)
	assert.Equal(t, want, he.Code)
}

func assertHTTPStatus(t *testing.T, err error, wantStatus, wantCode int) {
	t.Helper()
	require.Error(t, err)
	var he *httputils.Error
	require.ErrorAs(t, err, &he, "unexpected error type: %v", err)
	assert.Equal(t, wantStatus, he.Status)
	assert.Equal(t, wantCode, he.Code)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

func makeReviewRow(t *testing.T, p syncwire.ReviewPayload) *sync_entity.SyncObject {
	t.Helper()
	if p.ProjectSyncID == "" {
		p.ProjectSyncID = testProjID
	}
	if p.Title == "" {
		p.Title = "Fix login"
	}
	if p.OriginKind == "" {
		p.OriginKind = review.OriginSession
	}
	if p.Status == "" {
		p.Status = review.StatusPending
	}
	if p.Round == 0 {
		p.Round = 1
	}
	if len(p.Reviewers) == 0 {
		p.Reviewers = []syncwire.ReviewReviewerPayload{{Kind: review.ActorUser}}
	}
	return &sync_entity.SyncObject{
		ID: 1, UserID: testUID, Kind: sync_entity.KindReview,
		SyncID: testRevID, Version: 10, Payload: mustJSON(t, p),
	}
}

// ── 读路径：List（单次查询计算 needs_me / unresolved / unseen）与 Get ─────────

func TestList_OnePassCountsAndFilters(t *testing.T) {
	env := newTestEnv(t, false)

	r1 := syncwire.ReviewPayload{
		ProjectSyncID: testProjID, Title: "Code review",
		SourceBranch: "feat/a", BaseBranch: "main", HostKind: review.HostServer,
		OriginKind: review.OriginSession, OriginConversation: "conv-1",
		Reviewers: []syncwire.ReviewReviewerPayload{{Kind: review.ActorUser}},
		Status:    review.StatusPending, Round: 1, HeadSHA: testSHA1, Updatetime: 200,
	}
	r2 := syncwire.ReviewPayload{
		ProjectSyncID: "proj-2", Title: "Doc review",
		OriginKind: review.OriginUser,
		Reviewers:  []syncwire.ReviewReviewerPayload{{Kind: review.ActorAgent, AgentSyncID: testAgent1, Verdict: review.VerdictApprove, VerdictRound: 1}},
		Status:     review.StatusApproved, Round: 1, Updatetime: 300,
	}
	act1 := syncwire.ReviewActivityPayload{
		ReviewSyncID: testRevID, Kind: review.ActivityCreated, ActorKind: review.ActorUser, At: 100, Round: 1,
		Attachments: []syncwire.ReviewAttachmentPayload{
			{SHA256: testAttHash1, Name: "spec.md", MIME: "text/markdown", Size: 100},
		},
		Checklist: []syncwire.ReviewChecklistItemPayload{
			{ID: "1-1", Title: "Tests", State: review.ItemDone},
			{ID: "1-2", Title: "Docs", State: review.ItemDone},
		},
	}
	mark1 := syncwire.ReviewMarkPayload{
		ReviewSyncID: testRevID, Round: 1, ItemID: "1-1", ActorKind: review.ActorUser,
		Mark: review.MarkApproved, Draft: true,
	}
	thOpen := syncwire.ReviewThreadPayload{
		ReviewSyncID: testRevID, Round: 1, Anchor: review.AnchorCode, Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 1,
	}
	thDraft := syncwire.ReviewThreadPayload{
		ReviewSyncID: testRevID, Round: 1, Anchor: review.AnchorCode, Path: "b.go", Side: review.SideSource, StartLine: 2, EndLine: 2, Draft: true,
	}

	env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, reviewReadKinds).Return([]*sync_entity.SyncObject{
		{ID: 1, UserID: testUID, Kind: sync_entity.KindReview, SyncID: testRevID, Payload: mustJSON(t, r1)},
		{ID: 2, UserID: testUID, Kind: sync_entity.KindReview, SyncID: "01JREVW0000000000000000002", Payload: mustJSON(t, r2)},
		{ID: 3, UserID: testUID, Kind: sync_entity.KindReviewActivity, SyncID: "act-1", Payload: mustJSON(t, act1)},
		{ID: 4, UserID: testUID, Kind: sync_entity.KindReviewMark, SyncID: "mk-1", Payload: mustJSON(t, mark1)},
		{ID: 5, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-1", Payload: mustJSON(t, thOpen)},
		{ID: 6, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-2", Payload: mustJSON(t, thDraft)},
	}, nil)

	res, err := New().List(env.ctx, ListQuery{UserID: testUID, ProjectSyncID: testProjID})
	require.NoError(t, err)
	require.Len(t, res.Items, 1)
	assert.Equal(t, int64(1), res.NeedsMeCount)
	assert.Equal(t, int64(1), res.OpenCount)
	assert.Equal(t, int64(1), res.StatusCounts[review.StatusPending])

	it := res.Items[0]
	assert.True(t, it.NeedsMe)
	assert.True(t, it.HasCode)
	assert.Equal(t, 1, it.UnresolvedCount)
	assert.Equal(t, 1, it.DraftCount)
	assert.Equal(t, 1, it.UnseenCount, "1-1 有草稿认可，剩 1-2 未看")
	assert.Equal(t, 1, it.AttachmentCount)
	assert.Equal(t, 2, it.ChecklistCount)
}

// 规格「「待我处理」：…或者我发起 / 审阅过、状态为已通过但未合并」：我在会话里手动发起、只指派了 agent
// 审阅者并由它通过的带代码审阅，网页端与桌面端一样算进待我处理（桌面端按我的任何活动、评论与清单标记计）。
func TestList_NeedsMe_ApprovedReviewIStartedOrMarked(t *testing.T) {
	approved := func(syncID string) syncwire.ReviewPayload {
		return syncwire.ReviewPayload{
			ProjectSyncID: testProjID, Title: "Code " + syncID,
			SourceBranch: "feat/a", BaseBranch: "main", HostKind: review.HostServer,
			OriginKind: review.OriginSession, OriginConversation: "conv-" + syncID,
			Reviewers: []syncwire.ReviewReviewerPayload{{Kind: review.ActorAgent, AgentSyncID: testAgent1, Verdict: review.VerdictApprove, VerdictRound: 1}},
			Status:    review.StatusApproved, Round: 1, HeadSHA: testSHA1, ApprovedHead: testSHA1,
		}
	}
	const revStarted, revMarked, revAgent = "01JREVW00000000000000000S1", "01JREVW00000000000000000M1", "01JREVW00000000000000000A1"
	created := syncwire.ReviewActivityPayload{ReviewSyncID: revStarted, Kind: review.ActivityCreated, ActorKind: review.ActorUser, At: 100, Round: 1}
	agentCreated := syncwire.ReviewActivityPayload{ReviewSyncID: revMarked, Kind: review.ActivityCreated, ActorKind: review.ActorAgent, ActorAgentSyncID: testAgent1, At: 100, Round: 1}
	mark := syncwire.ReviewMarkPayload{ReviewSyncID: revMarked, Round: 1, ItemID: "1-1", ActorKind: review.ActorUser, Mark: review.MarkApproved}
	agentOnly := syncwire.ReviewActivityPayload{ReviewSyncID: revAgent, Kind: review.ActivityCreated, ActorKind: review.ActorAgent, ActorAgentSyncID: testAgent1, At: 100, Round: 1}

	env := newTestEnv(t, false)
	env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, reviewReadKinds).Return([]*sync_entity.SyncObject{
		{ID: 1, UserID: testUID, Kind: sync_entity.KindReview, SyncID: revStarted, Payload: mustJSON(t, approved(revStarted))},
		{ID: 2, UserID: testUID, Kind: sync_entity.KindReview, SyncID: revMarked, Payload: mustJSON(t, approved(revMarked))},
		{ID: 3, UserID: testUID, Kind: sync_entity.KindReview, SyncID: revAgent, Payload: mustJSON(t, approved(revAgent))},
		{ID: 4, UserID: testUID, Kind: sync_entity.KindReviewActivity, SyncID: "act-s", Payload: mustJSON(t, created)},
		{ID: 5, UserID: testUID, Kind: sync_entity.KindReviewActivity, SyncID: "act-m", Payload: mustJSON(t, agentCreated)},
		{ID: 6, UserID: testUID, Kind: sync_entity.KindReviewMark, SyncID: "mk-m", Payload: mustJSON(t, mark)},
		{ID: 7, UserID: testUID, Kind: sync_entity.KindReviewActivity, SyncID: "act-a", Payload: mustJSON(t, agentOnly)},
	}, nil)

	res, err := New().List(env.ctx, ListQuery{UserID: testUID})
	require.NoError(t, err)
	needs := map[string]bool{}
	for _, it := range res.Items {
		needs[it.SyncID] = it.NeedsMe
	}
	assert.True(t, needs[revStarted], "我发起的已通过审阅算待我处理")
	assert.True(t, needs[revMarked], "我标过清单的已通过审阅算待我处理")
	assert.False(t, needs[revAgent], "我从未参与的不算")
	assert.Equal(t, int64(2), res.NeedsMeCount)
}

// Given agent 回复了一条评论或撤回了一条评论（审阅行本身没有变化），
// When 再次读取列表，Then revision 变化，控制台据此刷新；没有变化时保持不变。
func TestList_RevisionFollowsEveryReviewRow(t *testing.T) {
	env := newTestEnv(t, false)
	rev := syncwire.ReviewPayload{
		ProjectSyncID: testProjID, Title: "Doc review", OriginKind: review.OriginUser,
		Reviewers: []syncwire.ReviewReviewerPayload{{Kind: review.ActorUser}},
		Status:    review.StatusPending, Round: 1, Updatetime: 200,
	}
	row := func(id, version int64, kind, syncID string, payload any) *sync_entity.SyncObject {
		return &sync_entity.SyncObject{
			ID: id, UserID: testUID, Kind: kind, SyncID: syncID, Version: version, Payload: mustJSON(t, payload),
		}
	}
	comment := syncwire.ReviewCommentPayload{ReviewSyncID: testRevID, ActorKind: review.ActorAgent, Body: "done"}
	reviewRow := row(1, 10, sync_entity.KindReview, testRevID, rev)
	first := row(2, 11, sync_entity.KindReviewComment, "cm-1", comment)
	second := row(3, 15, sync_entity.KindReviewComment, "cm-2", comment)

	revisionOf := func(rows ...*sync_entity.SyncObject) string {
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, reviewReadKinds).Return(rows, nil)
		res, err := New().List(env.ctx, ListQuery{UserID: testUID, Status: review.StatusMerged})
		require.NoError(t, err)
		return res.Revision
	}
	before := revisionOf(reviewRow, first)
	assert.NotEmpty(t, before)
	assert.Equal(t, before, revisionOf(first, reviewRow), "只是行序不同")
	assert.NotEqual(t, before, revisionOf(reviewRow, first, second), "新回复")
	assert.NotEqual(t, before, revisionOf(reviewRow), "撤回")
}

func TestGet_RoundsManifestDiffChecklistAndUnuploadedAttachment(t *testing.T) {
	env := newTestEnv(t, false)

	rev := syncwire.ReviewPayload{
		ProjectSyncID: testProjID, Title: "Design spec",
		OriginKind: review.OriginSession, OriginConversation: "conv-1",
		Reviewers: []syncwire.ReviewReviewerPayload{
			{Kind: review.ActorUser},
			{Kind: review.ActorAgent, AgentSyncID: testAgent1, Verdict: review.VerdictApprove, VerdictRound: 2},
		},
		Status: review.StatusPending, Round: 2, Updatetime: 200,
	}
	act1 := syncwire.ReviewActivityPayload{
		ReviewSyncID: testRevID, Kind: review.ActivityCreated, ActorKind: review.ActorUser, At: 100, Round: 1,
		Note: "round 1",
		Attachments: []syncwire.ReviewAttachmentPayload{
			{SHA256: testAttHash1, Name: "spec.md", MIME: "text/markdown", Size: 100},
			{SHA256: testAttHash2, Name: "old.png", MIME: "image/png", Size: 200},
		},
		Checklist: []syncwire.ReviewChecklistItemPayload{
			{ID: "1-1", Title: "API", State: review.ItemDone},
		},
	}
	act2 := syncwire.ReviewActivityPayload{
		ReviewSyncID: testRevID, Kind: review.ActivityPushed, ActorKind: review.ActorAgent, ActorAgentSyncID: testAgent1, At: 200, Round: 2,
		Note: "round 2",
		Attachments: []syncwire.ReviewAttachmentPayload{
			{SHA256: testAttHash3, Name: "spec.md", MIME: "text/markdown", Size: 150},
		},
		Checklist: []syncwire.ReviewChecklistItemPayload{
			{ID: "1-1", Title: "API", State: review.ItemDone},
			{ID: "2-1", Title: "Tests", State: review.ItemDone},
		},
	}
	mkR1 := syncwire.ReviewMarkPayload{
		ReviewSyncID: testRevID, Round: 1, ItemID: "1-1", ActorKind: review.ActorUser, Mark: review.MarkApproved, Draft: false,
	}
	mkR2Draft := syncwire.ReviewMarkPayload{
		ReviewSyncID: testRevID, Round: 2, ItemID: "2-1", ActorKind: review.ActorUser, Mark: review.MarkChanges, Draft: true,
	}
	plainCm := syncwire.ReviewCommentPayload{
		ReviewSyncID: testRevID, ActorKind: review.ActorUser, Body: "looks good overall", Createtime: 210,
	}
	th := syncwire.ReviewThreadPayload{
		ReviewSyncID: testRevID, Round: 2, Anchor: review.AnchorImage, Path: "spec.md", X: 25, Y: 50, Createtime: 220, Updatetime: 220,
	}
	thCm := syncwire.ReviewCommentPayload{
		ReviewSyncID: testRevID, ThreadSyncID: "th-1", ActorKind: review.ActorUser, Body: "pin comment", Createtime: 220,
	}

	actSub := syncwire.ReviewActivityPayload{
		ReviewSyncID: testRevID, Kind: review.ActivitySubmitted, ActorKind: review.ActorUser, At: 230, Round: 2,
		Verdict: review.VerdictChanges, Summary: "needs tweak", CommentCount: 1, ThreadSyncIDs: []string{"th-1"},
	}
	env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, reviewReadKinds).Return([]*sync_entity.SyncObject{
		{ID: 1, UserID: testUID, Kind: sync_entity.KindReview, SyncID: testRevID, Payload: mustJSON(t, rev)},
		{ID: 2, UserID: testUID, Kind: sync_entity.KindReviewActivity, SyncID: "act-1", Payload: mustJSON(t, act1)},
		{ID: 3, UserID: testUID, Kind: sync_entity.KindReviewActivity, SyncID: "act-2", Payload: mustJSON(t, act2)},
		{ID: 4, UserID: testUID, Kind: sync_entity.KindReviewMark, SyncID: "mk-1", Payload: mustJSON(t, mkR1)},
		{ID: 5, UserID: testUID, Kind: sync_entity.KindReviewMark, SyncID: "mk-2", Payload: mustJSON(t, mkR2Draft)},
		{ID: 6, UserID: testUID, Kind: sync_entity.KindReviewComment, SyncID: "cm-plain", Payload: mustJSON(t, plainCm)},
		{ID: 7, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-1", Payload: mustJSON(t, th)},
		{ID: 8, UserID: testUID, Kind: sync_entity.KindReviewComment, SyncID: "cm-th", Payload: mustJSON(t, thCm)},
		{ID: 9, UserID: testUID, Kind: sync_entity.KindReviewActivity, SyncID: "act-3", Payload: mustJSON(t, actSub)},
	}, nil)

	// testAttHash1 已上传，testAttHash2 与 testAttHash3 尚未上传（桌面先同步元数据）
	env.attach.EXPECT().FindBatch(gomock.Any(), testUID, gomock.Any()).Return(map[string]*attachment_entity.ReviewAttachment{
		testAttHash1: {AccountID: testUID, SHA256: testAttHash1, Size: 100},
	}, nil)

	res, err := New().Get(env.ctx, testUID, testRevShort)
	require.NoError(t, err)
	assert.False(t, res.Review.HasCode)
	assert.Len(t, res.Review.Reviewers, 2)
	assert.Equal(t, 0, res.Review.UnseenCount, "1-1 沿用认可，2-1 有草稿标记")
	assert.Equal(t, 1, res.Review.AttachmentCount, "当前第 2 轮附件数应为 1")
	assert.Equal(t, 2, res.Review.ChecklistCount, "当前第 2 轮清单条数应为 2")
	require.Len(t, res.Activities, 3)
	assert.Equal(t, []string{"th-1"}, res.Activities[2].ThreadSyncIDs)
	require.Len(t, res.Rounds, 2)
	assert.True(t, res.Rounds[0].Attachments[0].Uploaded)
	assert.False(t, res.Rounds[0].Attachments[1].Uploaded, "桌面未上传字节时照常返回并标记 uploaded:false")
	// Round 2 manifest diff: spec.md modified, old.png removed
	require.Len(t, res.Rounds[1].ManifestDiff, 2)
	assert.Equal(t, review.ChangeModified, res.Rounds[1].ManifestDiff[0].Change)
	assert.False(t, res.Rounds[1].ManifestDiff[0].Attachment.Uploaded)
	assert.Equal(t, review.ChangeRemoved, res.Rounds[1].ManifestDiff[1].Change)
	// Checklist view: 1-1 kept_approved, 2-1 draft=changes
	require.Len(t, res.Checklist, 2)
	assert.True(t, res.Checklist[0].KeptApproved)
	assert.Equal(t, review.MarkApproved, res.Checklist[0].EffectiveMark)
	require.NotNil(t, res.Checklist[1].DraftMark)
	assert.Equal(t, review.MarkChanges, *res.Checklist[1].DraftMark)
	// Plain comments vs threads
	require.Len(t, res.PlainComments, 1)
	assert.Equal(t, "cm-plain", res.PlainComments[0].SyncID)
	require.Len(t, res.Threads, 1)
	require.Len(t, res.Threads[0].Comments, 1)
	assert.Equal(t, "cm-th", res.Threads[0].Comments[0].SyncID)
}

func TestCrossAccount_NotFound404(t *testing.T) {
	t.Run("Get other account review returns 404", func(t *testing.T) {
		env := newTestEnv(t, false)
		env.obj.EXPECT().ListByKinds(gomock.Any(), int64(99), reviewReadKinds).Return(nil, nil)
		_, err := New().Get(env.ctx, 99, testRevID)
		assertHTTPStatus(t, err, http.StatusNotFound, code.ReviewNotFound)
	})

	t.Run("Arrange other account conversation returns 404", func(t *testing.T) {
		env := newTestEnv(t, false)
		env.savedSess.EXPECT().FindByIdentity(gomock.Any(), int64(99), "conv-1").Return(nil, nil)
		_, err := New().Arrange(env.ctx, ArrangeInput{UserID: 99, Conversation: "conv-1"})
		assertHTTPStatus(t, err, http.StatusNotFound, code.ReviewNotFound)
	})
}

// ── Create：无代码交付物、附件 422 校验、服务端覆盖 size、TouchReferencedBatch ──

func TestCreate_NoCodeWithAttachmentsAndAgentReviewer(t *testing.T) {
	env := newTestEnv(t, true)
	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
	env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, []string{
		sync_entity.KindProject, sync_entity.KindAgent, sync_entity.KindIssue,
	}).Return([]*sync_entity.SyncObject{
		{Kind: sync_entity.KindProject, SyncID: testProjID},
		{Kind: sync_entity.KindAgent, SyncID: testAgent1},
		{Kind: sync_entity.KindIssue, SyncID: testIssueID},
	}, nil)
	env.attach.EXPECT().FindBatch(gomock.Any(), testUID, []string{testAttHash1}).Return(map[string]*attachment_entity.ReviewAttachment{
		testAttHash1: {AccountID: testUID, SHA256: testAttHash1, Size: 4096},
	}, nil)
	env.attach.EXPECT().TouchReferencedBatch(gomock.Any(), testUID, []string{testAttHash1}, int64(1_700_000_000_000)).Return(nil)

	var ver int64 = 10
	env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).DoAndReturn(
		func(context.Context, int64, int64) (int64, error) { ver++; return ver, nil }).Times(2)
	var savedActivity syncwire.ReviewActivityPayload
	env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		if row.Kind == sync_entity.KindReviewActivity {
			require.NoError(t, json.Unmarshal([]byte(row.Payload), &savedActivity))
		}
		return nil
	}).Times(2)
	env.issue.ver = 15

	res, err := New().Create(env.ctx, CreateInput{
		UserID:        testUID,
		ProjectSyncID: testProjID,
		Title:         "Q4 report",
		Note:          "please review",
		Attachments: []AttachmentRefInput{
			{SHA256: testAttHash1, Name: "report.pdf", MIME: "application/pdf"},
		},
		Checklist: []review.ChecklistItem{
			{Title: "Numbers verified", State: review.ItemDone},
		},
		Reviewers: []review.Reviewer{
			{Kind: review.ActorUser},
			{Kind: review.ActorAgent, AgentSyncID: testAgent1},
		},
		IssueSyncID: testIssueID,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(15), res.Version)
	require.Len(t, env.issue.calls, 1)
	assert.Equal(t, review.StageReview, env.issue.calls[0].Fields["stage"])
	require.Len(t, savedActivity.Attachments, 1)
	assert.Equal(t, int64(4096), savedActivity.Attachments[0].Size, "size 取自服务端表")
	require.Len(t, res.Deliveries, 1)
	assert.Equal(t, DeliveryRoleReviewer, res.Deliveries[0].Role)
	assert.Equal(t, testAgent1, res.Deliveries[0].AgentSyncID)
	assert.Contains(t, res.Deliveries[0].Text, "Q4 report")
}

func TestCreate_MissingAttachmentReturns422WithName(t *testing.T) {
	env := newTestEnv(t, false)
	ctx, _, sqlMock := hubtest.Database(t)
	sqlMock.ExpectBegin()
	sqlMock.ExpectRollback()
	env.ctx = ctx

	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
	env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, gomock.Any()).Return([]*sync_entity.SyncObject{
		{Kind: sync_entity.KindProject, SyncID: testProjID},
	}, nil)
	env.attach.EXPECT().FindBatch(gomock.Any(), testUID, []string{testAttHash1}).Return(map[string]*attachment_entity.ReviewAttachment{}, nil)

	_, err := New().Create(env.ctx, CreateInput{
		UserID:        testUID,
		ProjectSyncID: testProjID,
		Title:         "Report",
		Attachments:   []AttachmentRefInput{{SHA256: testAttHash1, Name: "missing.png"}},
	})
	assertHTTPStatus(t, err, http.StatusUnprocessableEntity, code.ReviewAttachmentMissing)
	assert.Contains(t, err.Error(), "missing.png")
}

// ── Ready：NextRoundPrompt（已有会话）vs ReviewerPrompt（新会话） ──────────────

func TestReady_DeliveriesPerReviewerSessionState(t *testing.T) {
	env := newTestEnv(t, true)
	row := makeReviewRow(t, syncwire.ReviewPayload{
		Status: review.StatusChanges, Round: 1,
		Reviewers: []syncwire.ReviewReviewerPayload{
			{Kind: review.ActorAgent, AgentSyncID: testAgent1, Conversation: "conv-rev-1", DeviceFingerprint: "fp-1"},
			{Kind: review.ActorAgent, AgentSyncID: testAgent2},
		},
	})
	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
	env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(row, nil)
	env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, []string{sync_entity.KindReviewActivity}).Return([]*sync_entity.SyncObject{
		{Kind: sync_entity.KindReviewActivity, SyncID: "act-1", Payload: mustJSON(t, syncwire.ReviewActivityPayload{
			ReviewSyncID: testRevID, Kind: review.ActivityCreated, Round: 1, Note: "v1",
		})},
	}, nil)
	var ver int64 = 20
	env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).DoAndReturn(
		func(context.Context, int64, int64) (int64, error) { ver++; return ver, nil }).Times(2)
	env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(2)

	res, err := New().Ready(env.ctx, ReadyInput{
		UserID: testUID, ReviewRef: testRevID, Note: "addressed comments",
	})
	require.NoError(t, err)
	require.Len(t, res.Deliveries, 2)
	assert.Equal(t, "conv-rev-1", res.Deliveries[0].Conversation)
	assert.Contains(t, res.Deliveries[0].Text, "已交付第 2 轮")
	assert.Empty(t, res.Deliveries[1].Conversation)
	assert.Contains(t, res.Deliveries[1].Text, "请审阅")
}

// ── Submit：viewed_round、草稿对话串与草稿标记同事务发布、@agent、无代码通过 ────

func TestSubmit_TableOverCodeNoCodeStaleRoundAndMentions(t *testing.T) {
	t.Run("stale round refuses approve", func(t *testing.T) {
		env := newTestEnv(t, false)
		ctx, _, sqlMock := hubtest.Database(t)
		sqlMock.ExpectBegin()
		sqlMock.ExpectRollback()
		env.ctx = ctx

		row := makeReviewRow(t, syncwire.ReviewPayload{Status: review.StatusPending, Round: 2})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(row, nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, gomock.Any()).Return(nil, nil)

		_, err := New().Submit(env.ctx, SubmitInput{
			UserID: testUID, ReviewRef: testRevID, Verdict: review.VerdictApprove, ViewedRound: 1,
		})
		assertBizCode(t, err, code.ReviewStaleRound)
	})

	t.Run("no-code approve moves issue to done and delivers ApprovedMessage", func(t *testing.T) {
		env := newTestEnv(t, true)
		row := makeReviewRow(t, syncwire.ReviewPayload{
			Status: review.StatusPending, Round: 1, IssueSyncID: testIssueID,
			OriginKind: review.OriginSession, OriginConversation: "conv-orig", OriginAgentSyncID: testAgent1,
		})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(row, nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, gomock.Any()).Return(nil, nil)
		var ver int64 = 30
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).DoAndReturn(
			func(context.Context, int64, int64) (int64, error) { ver++; return ver, nil }).Times(2)
		env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(2)
		env.issue.ver = 35

		res, err := New().Submit(env.ctx, SubmitInput{
			UserID: testUID, ReviewRef: testRevID, Verdict: review.VerdictApprove, Summary: "LGTM", ViewedRound: 1,
		})
		require.NoError(t, err)
		require.Len(t, env.issue.calls, 1)
		assert.Equal(t, review.StageDone, env.issue.calls[0].Fields["stage"])
		require.Len(t, res.Deliveries, 1)
		assert.Equal(t, DeliveryRoleOrigin, res.Deliveries[0].Role)
		assert.Equal(t, "conv-orig", res.Deliveries[0].Conversation)
		assert.Contains(t, res.Deliveries[0].Text, "已通过")
	})

	t.Run("changes after no-code approve moves issue back to doing and publishes draft marks + mentions", func(t *testing.T) {
		env := newTestEnv(t, true)
		row := makeReviewRow(t, syncwire.ReviewPayload{
			Status: review.StatusApproved, Round: 1, IssueSyncID: testIssueID,
			OriginKind: review.OriginSession, OriginConversation: "conv-orig", OriginAgentSyncID: testAgent1,
		})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(row, nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, gomock.Any()).Return([]*sync_entity.SyncObject{
			{Kind: sync_entity.KindAgent, SyncID: testAgent1, Payload: `{"name":"Coder"}`},
			{Kind: sync_entity.KindAgent, SyncID: testAgent2, Payload: `{"name":"Reviewer"}`},
			{Kind: sync_entity.KindReviewActivity, SyncID: "act-1", Payload: mustJSON(t, syncwire.ReviewActivityPayload{
				ReviewSyncID: testRevID, Kind: review.ActivityCreated, Round: 1,
				Checklist: []syncwire.ReviewChecklistItemPayload{{ID: "1-1", Title: "Check A", State: review.ItemDone}},
			})},
			{ID: 50, UserID: testUID, Kind: sync_entity.KindReviewMark, SyncID: "mk-draft", Payload: mustJSON(t, syncwire.ReviewMarkPayload{
				ReviewSyncID: testRevID, Round: 1, ItemID: "1-1", ActorKind: review.ActorUser, Mark: review.MarkChanges, Draft: true,
			})},
		}, nil)

		// 1 draft mark published + 1 review updated + 1 submitted activity + 1 requested activity = 4 writes
		var ver int64 = 40
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).DoAndReturn(
			func(context.Context, int64, int64) (int64, error) { ver++; return ver, nil }).Times(4)
		var publishedMark syncwire.ReviewMarkPayload
		env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r *sync_entity.SyncObject) error {
			if r.Kind == sync_entity.KindReviewMark {
				require.NoError(t, json.Unmarshal([]byte(r.Payload), &publishedMark))
			}
			return nil
		}).Times(4)
		env.issue.ver = 45

		res, err := New().Submit(env.ctx, SubmitInput{
			UserID: testUID, ReviewRef: testRevID, Verdict: review.VerdictChanges,
			Summary: "needs fix", ToAgents: []string{testAgent1, testAgent2},
		})
		require.NoError(t, err)
		require.Len(t, env.issue.calls, 1)
		assert.Equal(t, review.StageDoing, env.issue.calls[0].Fields["stage"])
		assert.False(t, publishedMark.Draft, "草稿标记应在同一事务发布")
		require.Len(t, res.Deliveries, 2, "修改人收 ChangesMessage + 非修改人 @agent2 收 MentionPrompt")
		assert.Equal(t, DeliveryRoleOrigin, res.Deliveries[0].Role)
		assert.Contains(t, res.Deliveries[0].Text, "Check A：要改")
		assert.Equal(t, DeliveryRoleReviewer, res.Deliveries[1].Role)
		assert.Equal(t, testAgent2, res.Deliveries[1].AgentSyncID)
		assert.Contains(t, res.Deliveries[1].Text, "提到了你")
	})
}

// ── RemoveReviewer：pending → approved 触发无代码通过后续动作 ─────────────────

func TestRemoveReviewer_PendingToApprovedTriggersNoCodeFollowUps(t *testing.T) {
	env := newTestEnv(t, true)
	row := makeReviewRow(t, syncwire.ReviewPayload{
		Status: review.StatusPending, Round: 1, IssueSyncID: testIssueID,
		OriginKind: review.OriginSession, OriginConversation: "conv-orig", OriginAgentSyncID: testAgent1,
		Reviewers: []syncwire.ReviewReviewerPayload{
			{Kind: review.ActorAgent, AgentSyncID: testAgent1, Verdict: review.VerdictApprove, VerdictRound: 1},
			{Kind: review.ActorAgent, AgentSyncID: testAgent2},
		},
	})
	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
	env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(row, nil)
	env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(51), nil)
	env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)
	env.issue.ver = 52

	res, err := New().RemoveReviewer(env.ctx, ReviewerActionInput{
		UserID: testUID, ReviewRef: testRevID, AgentSyncID: testAgent2,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(52), res.Version)
	require.Len(t, env.issue.calls, 1)
	assert.Equal(t, review.StageDone, env.issue.calls[0].Fields["stage"])
	require.Len(t, res.Deliveries, 1)
	assert.Equal(t, DeliveryRoleOrigin, res.Deliveries[0].Role)
	assert.Equal(t, "conv-orig", res.Deliveries[0].Conversation)
	assert.Contains(t, res.Deliveries[0].Text, "已通过")
}

// ── CreateComment：普通评论、@ 只发给被 @ 的 agent、设置 delivery.comment_id ──

func TestCreateComment_PlainAndMentionsAndCommentID(t *testing.T) {
	t.Run("plain comment without @ goes to origin with comment_id", func(t *testing.T) {
		env := newTestEnv(t, true)
		row := makeReviewRow(t, syncwire.ReviewPayload{
			OriginKind: review.OriginSession, OriginConversation: "conv-orig", OriginAgentSyncID: testAgent1,
		})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(row, nil)
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(61), nil)
		env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

		res, err := New().CreateComment(env.ctx, CreateCommentInput{
			UserID: testUID, ReviewRef: testRevID, Body: "ping",
		})
		require.NoError(t, err)
		require.Len(t, res.Deliveries, 1)
		assert.Equal(t, DeliveryRoleOrigin, res.Deliveries[0].Role)
		assert.Equal(t, "conv-orig", res.Deliveries[0].Conversation)
		assert.Equal(t, res.SyncID, res.Deliveries[0].CommentID)
		assert.Contains(t, res.Deliveries[0].Text, "有新评论")
	})

	t.Run("comment with @ sends ONLY to mentioned agent and adds as reviewer", func(t *testing.T) {
		env := newTestEnv(t, true)
		row := makeReviewRow(t, syncwire.ReviewPayload{
			OriginKind: review.OriginSession, OriginConversation: "conv-orig", OriginAgentSyncID: testAgent1,
		})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(row, nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, []string{sync_entity.KindAgent}).Return([]*sync_entity.SyncObject{
			{Kind: sync_entity.KindAgent, SyncID: testAgent2},
		}, nil)
		var ver int64 = 60
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).DoAndReturn(
			func(context.Context, int64, int64) (int64, error) { ver++; return ver, nil }).Times(3)
		env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(3)

		res, err := New().CreateComment(env.ctx, CreateCommentInput{
			UserID: testUID, ReviewRef: testRevID, Body: "please check security", ToAgents: []string{testAgent2},
		})
		require.NoError(t, err)
		require.Len(t, res.Deliveries, 1, "有 @ 时不发给来源会话，只发给被 @ 的 agent")
		assert.Equal(t, DeliveryRoleReviewer, res.Deliveries[0].Role)
		assert.Equal(t, testAgent2, res.Deliveries[0].AgentSyncID)
		assert.Equal(t, res.SyncID, res.Deliveries[0].CommentID)
		assert.Contains(t, res.Deliveries[0].Text, "提到了你")
	})
}

// ── DeleteComment：撤回规则 ──────────────────────────────────────────────────

func TestDeleteComment_WithdrawRules(t *testing.T) {
	t.Run("allows withdrawing user's own plain comment", func(t *testing.T) {
		env := newTestEnv(t, true)
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(makeReviewRow(t, syncwire.ReviewPayload{}), nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, "cm-1").Return(&sync_entity.SyncObject{
			ID: 10, UserID: testUID, Kind: sync_entity.KindReviewComment, SyncID: "cm-1",
			Payload: mustJSON(t, syncwire.ReviewCommentPayload{
				ReviewSyncID: testRevID, ActorKind: review.ActorUser, Body: "oops",
				DeliveredConversation: "conv-1", DeliveredQueueID: "q-1",
			}),
		}, nil)
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(71), nil)
		env.obj.EXPECT().Tombstone(gomock.Any(), int64(10), int64(71), int64(1_700_000_000_000)).Return(int64(1), nil)

		res, err := New().DeleteComment(env.ctx, DeleteCommentInput{UserID: testUID, ReviewRef: testRevID, CommentSyncID: "cm-1"})
		require.NoError(t, err)
		assert.Equal(t, int64(71), res.Version)
	})

	// 与桌面端同一规则：只有仍在排队（记着投递会话与排队号）的评论才能撤回；
	// 直接送达、投递失败或已被取走的评论，agent 可能已经按它在做了。
	t.Run("refuses withdrawing a comment that was never queued", func(t *testing.T) {
		env := newTestEnv(t, false)
		ctx, _, sqlMock := hubtest.Database(t)
		sqlMock.ExpectBegin()
		sqlMock.ExpectRollback()
		env.ctx = ctx

		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(makeReviewRow(t, syncwire.ReviewPayload{}), nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, "cm-sent").Return(&sync_entity.SyncObject{
			ID: 15, UserID: testUID, Kind: sync_entity.KindReviewComment, SyncID: "cm-sent",
			Payload: mustJSON(t, syncwire.ReviewCommentPayload{ReviewSyncID: testRevID, ActorKind: review.ActorUser, Body: "delivered directly", DeliveredConversation: "conv-1"}),
		}, nil)

		_, err := New().DeleteComment(env.ctx, DeleteCommentInput{UserID: testUID, ReviewRef: testRevID, CommentSyncID: "cm-sent"})
		assertBizCode(t, err, code.ReviewCommentCannotWithdraw)
	})

	t.Run("refuses withdrawing agent comment", func(t *testing.T) {
		env := newTestEnv(t, false)
		ctx, _, sqlMock := hubtest.Database(t)
		sqlMock.ExpectBegin()
		sqlMock.ExpectRollback()
		env.ctx = ctx

		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(makeReviewRow(t, syncwire.ReviewPayload{}), nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, "cm-ag").Return(&sync_entity.SyncObject{
			ID: 11, UserID: testUID, Kind: sync_entity.KindReviewComment, SyncID: "cm-ag",
			Payload: mustJSON(t, syncwire.ReviewCommentPayload{ReviewSyncID: testRevID, ActorKind: review.ActorAgent, ActorAgentSyncID: testAgent1, Body: "done"}),
		}, nil)

		_, err := New().DeleteComment(env.ctx, DeleteCommentInput{UserID: testUID, ReviewRef: testRevID, CommentSyncID: "cm-ag"})
		assertBizCode(t, err, code.ReviewCommentCannotWithdraw)
	})

	t.Run("refuses withdrawing opening comment of published thread", func(t *testing.T) {
		env := newTestEnv(t, false)
		ctx, _, sqlMock := hubtest.Database(t)
		sqlMock.ExpectBegin()
		sqlMock.ExpectRollback()
		env.ctx = ctx

		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(makeReviewRow(t, syncwire.ReviewPayload{}), nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, "cm-open").Return(&sync_entity.SyncObject{
			ID: 12, UserID: testUID, Kind: sync_entity.KindReviewComment, SyncID: "cm-open",
			Payload: mustJSON(t, syncwire.ReviewCommentPayload{ReviewSyncID: testRevID, ThreadSyncID: "th-1", ActorKind: review.ActorUser, Body: "fix", Createtime: 100, DeliveredConversation: "conv-1", DeliveredQueueID: "q-1"}),
		}, nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, []string{sync_entity.KindReviewComment}).Return([]*sync_entity.SyncObject{
			{ID: 12, Kind: sync_entity.KindReviewComment, SyncID: "cm-open", Payload: mustJSON(t, syncwire.ReviewCommentPayload{ReviewSyncID: testRevID, ThreadSyncID: "th-1", Createtime: 100})},
		}, nil)

		_, err := New().DeleteComment(env.ctx, DeleteCommentInput{UserID: testUID, ReviewRef: testRevID, CommentSyncID: "cm-open"})
		assertBizCode(t, err, code.ReviewCommentCannotWithdraw)
	})

	// 共享界面在每条排队中的消息上都给撤回；网页端先取消排队再删评论。连发两条回复后撤回前一条，
	// 若这里因「后面还有回复」拒绝，排队已经取消、评论却留着——agent 永远收不到它。与桌面端同一规则。
	t.Run("allows withdrawing a queued reply when later replies exist", func(t *testing.T) {
		env := newTestEnv(t, true)
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(makeReviewRow(t, syncwire.ReviewPayload{}), nil)
		cm2 := &sync_entity.SyncObject{
			ID: 13, UserID: testUID, Kind: sync_entity.KindReviewComment, SyncID: "cm-2",
			Payload: mustJSON(t, syncwire.ReviewCommentPayload{ReviewSyncID: testRevID, ThreadSyncID: "th-1", ActorKind: review.ActorUser, Body: "reply", Createtime: 200, DeliveredConversation: "conv-1", DeliveredQueueID: "q-2"}),
		}
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, "cm-2").Return(cm2, nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, []string{sync_entity.KindReviewComment}).Return([]*sync_entity.SyncObject{
			{ID: 12, Kind: sync_entity.KindReviewComment, SyncID: "cm-1", Payload: mustJSON(t, syncwire.ReviewCommentPayload{ReviewSyncID: testRevID, ThreadSyncID: "th-1", Createtime: 100})},
			cm2,
			{ID: 14, Kind: sync_entity.KindReviewComment, SyncID: "cm-3", Payload: mustJSON(t, syncwire.ReviewCommentPayload{ReviewSyncID: testRevID, ThreadSyncID: "th-1", Createtime: 300})},
		}, nil).AnyTimes()
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(72), nil)
		env.obj.EXPECT().Tombstone(gomock.Any(), int64(13), int64(72), int64(1_700_000_000_000)).Return(int64(1), nil)

		res, err := New().DeleteComment(env.ctx, DeleteCommentInput{UserID: testUID, ReviewRef: testRevID, CommentSyncID: "cm-2"})
		require.NoError(t, err)
		assert.Equal(t, int64(72), res.Version)
	})
}

// ── 并发冲突重试：不丢失并发写入的审阅者结论 ──────────────────────────────────

func TestConflictRetry_PreservesConcurrentAgentVerdict(t *testing.T) {
	env := newTestEnv(t, false)
	ctx, _, sqlMock := hubtest.Database(t)
	// Attempt 1 rolls back on ErrVersionConflict; attempt 2 commits.
	sqlMock.ExpectBegin()
	sqlMock.ExpectRollback()
	sqlMock.ExpectBegin()
	sqlMock.ExpectCommit()
	env.ctx = ctx

	rowBefore := makeReviewRow(t, syncwire.ReviewPayload{
		Status: review.StatusPending, Round: 1,
		Reviewers: []syncwire.ReviewReviewerPayload{
			{Kind: review.ActorUser},
			{Kind: review.ActorAgent, AgentSyncID: testAgent1},
		},
	})
	rowWithAgentVerdict := makeReviewRow(t, syncwire.ReviewPayload{
		Status: review.StatusPending, Round: 1,
		Reviewers: []syncwire.ReviewReviewerPayload{
			{Kind: review.ActorUser},
			{Kind: review.ActorAgent, AgentSyncID: testAgent1, Verdict: review.VerdictApprove, VerdictRound: 1},
		},
	})
	rowWithAgentVerdict.Version = 15

	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil).Times(2)
	gomock.InOrder(
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(rowBefore, nil),
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(rowWithAgentVerdict, nil),
	)
	env.obj.EXPECT().Find(gomock.Any(), testUID, testAgent2).Return(&sync_entity.SyncObject{Kind: sync_entity.KindAgent, SyncID: testAgent2}, nil).Times(2)
	env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, []string{sync_entity.KindReviewActivity}).Return(nil, nil).Times(2)

	// Attempt 1: Save returns ErrVersionConflict
	env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(11), nil)
	env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(ErrVersionConflict)

	// Attempt 2: succeeds and preserves agent1's VerdictApprove while adding agent2
	var finalReview syncwire.ReviewPayload
	env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(16), nil)
	env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(17), nil)
	env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r *sync_entity.SyncObject) error {
		if r.Kind == sync_entity.KindReview {
			require.NoError(t, json.Unmarshal([]byte(r.Payload), &finalReview))
		}
		return nil
	}).Times(2)

	res, err := New().AddReviewer(env.ctx, ReviewerActionInput{
		UserID: testUID, ReviewRef: testRevID, AgentSyncID: testAgent2,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(17), res.Version)
	require.Len(t, finalReview.Reviewers, 3)
	assert.Equal(t, review.VerdictApprove, finalReview.Reviewers[1].Verdict, "重试重读后不能丢失并发写入的 agent1 结论")
	assert.Equal(t, testAgent2, finalReview.Reviewers[2].AgentSyncID)
}

// ── Arrange & Resume & Patch ────────────────────────────────────────────────

func TestArrangeAndResumeAndPatch(t *testing.T) {
	t.Run("Arrange returns ArrangePrompt for account conversation", func(t *testing.T) {
		env := newTestEnv(t, false)
		env.savedSess.EXPECT().FindByIdentity(gomock.Any(), testUID, "conv-1").Return(&agent_session_entity.SessionSave{
			UserID: testUID, ConversationID: "conv-1",
		}, nil)
		text, err := New().Arrange(env.ctx, ArrangeInput{UserID: testUID, Conversation: "conv-1", HasCode: true})
		require.NoError(t, err)
		assert.Contains(t, text, "agrctl create review")
	})

	t.Run("Resume returns fix prompt for fixer in changes and review prompt for pending reviewer", func(t *testing.T) {
		env := newTestEnv(t, false)
		row := makeReviewRow(t, syncwire.ReviewPayload{
			Status: review.StatusChanges, Round: 1,
			OriginKind: review.OriginSession, OriginAgentSyncID: testAgent1, OriginConversation: "conv-fix",
			Reviewers: []syncwire.ReviewReviewerPayload{
				{Kind: review.ActorAgent, AgentSyncID: testAgent2, Conversation: "conv-rev"},
			},
		})
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, []string{sync_entity.KindReview}).Return([]*sync_entity.SyncObject{row}, nil).Times(2)

		fixRes, err := New().Resume(env.ctx, ResumeInput{UserID: testUID, ReviewRef: testRevShort, AgentSyncID: testAgent1})
		require.NoError(t, err)
		require.Len(t, fixRes.Deliveries, 1)
		assert.Equal(t, DeliveryRoleOrigin, fixRes.Deliveries[0].Role)
		assert.Contains(t, fixRes.Deliveries[0].Text, "--ready")

		revRes, err := New().Resume(env.ctx, ResumeInput{UserID: testUID, ReviewRef: testRevShort, AgentSyncID: testAgent2})
		require.NoError(t, err)
		require.Len(t, revRes.Deliveries, 1)
		assert.Equal(t, DeliveryRoleReviewer, revRes.Deliveries[0].Role)
		assert.Contains(t, revRes.Deliveries[0].Text, "--submit")
	})

	t.Run("Patch links reviewer conversation", func(t *testing.T) {
		env := newTestEnv(t, true)
		row := makeReviewRow(t, syncwire.ReviewPayload{
			Reviewers: []syncwire.ReviewReviewerPayload{
				{Kind: review.ActorAgent, AgentSyncID: testAgent1},
			},
		})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(row, nil)
		env.savedSess.EXPECT().FindByIdentity(gomock.Any(), testUID, "conv-rev-new").Return(&agent_session_entity.SessionSave{
			UserID: testUID, ConversationID: "conv-rev-new", DeviceFingerprint: "fp-1",
		}, nil)
		env.dev.EXPECT().FindByFingerprint(gomock.Any(), testUID, "fp-1").Return(&device_entity.Device{
			Fingerprint: "fp-1", Kind: device_entity.KindDesktop, Status: consts.ACTIVE,
		}, nil)
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(81), nil)
		var saved syncwire.ReviewPayload
		env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r *sync_entity.SyncObject) error {
			return json.Unmarshal([]byte(r.Payload), &saved)
		})

		res, err := New().Patch(env.ctx, PatchInput{
			UserID: testUID, ReviewRef: testRevID, Role: DeliveryRoleReviewer,
			AgentSyncID: testAgent1, Conversation: "conv-rev-new",
		})
		require.NoError(t, err)
		assert.Equal(t, int64(81), res.Version)
		assert.Equal(t, "conv-rev-new", saved.Reviewers[0].Conversation)
		assert.Equal(t, "fp-1", saved.Reviewers[0].DeviceFingerprint)
	})
}

func TestMapReviewError_AllCodes(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		in   error
		want int
	}{
		{review.ErrNothingToReview, code.ReviewNothingToReview},
		{review.ErrNothingNew, code.ReviewNothingNew},
		{review.ErrNeedsReason, code.ReviewNeedsReason},
		{review.ErrTooMany, code.ReviewTooMany},
		{review.ErrTooLarge, code.ReviewTooLarge},
		{review.ErrNeedsContent, code.ReviewNeedsContent},
		{review.ErrNeedsFixer, code.ReviewNeedsFixer},
		{review.ErrMarksNotApproved, code.ReviewMarksNotApproved},
		{review.ErrStaleRound, code.ReviewStaleRound},
		{review.ErrNotOpen, code.ReviewNotOpen},
		{review.ErrNotReviewer, code.ReviewNotReviewer},
		{review.ErrHasVerdict, code.ReviewHasVerdict},
		{review.ErrLastReviewer, code.ReviewLastReviewer},
		{review.ErrNoCode, code.ReviewNoCode},
		{review.ErrNotApproved, code.ReviewNotApproved},
		{review.ErrSourceMoved, code.ReviewSourceMoved},
		{review.ErrWrongStatus, code.ReviewWrongStatus},
		{review.ErrAmbiguousID, code.ReviewAmbiguousID},
		{review.ErrNotFound, code.ReviewNotFound},
		{review.ErrInvalidInput, code.InvalidParameter},
	}
	for _, tc := range cases {
		assertBizCode(t, mapReviewError(ctx, tc.in), tc.want)
	}
}

// ── 回归与补齐测试（TDD Red → Green） ────────────────────────────────────────

func TestSubmit_ChangesWithFixAgentStartsNewSessionEvenWithOriginConversation(t *testing.T) {
	env := newTestEnv(t, true)
	fixerID := testAgent2
	revRow := makeReviewRow(t, syncwire.ReviewPayload{
		SourceBranch: "feat/a", BaseBranch: "main", HostKind: review.HostServer,
		HeadSHA:                 testSHA1,
		OriginKind:              review.OriginSession,
		OriginConversation:      "conv-gone-1",
		OriginDeviceFingerprint: "fp-old",
		OriginAgentSyncID:       testAgent1,
		IssueSyncID:             "",
	})
	originAgentRow := &sync_entity.SyncObject{Kind: sync_entity.KindAgent, SyncID: testAgent1, Payload: `{"name":"OriginAgent"}`}
	fixerRow := &sync_entity.SyncObject{Kind: sync_entity.KindAgent, SyncID: fixerID, Payload: `{"name":"Fixer"}`}

	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
	env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
	env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, gomock.Any()).Return([]*sync_entity.SyncObject{originAgentRow, fixerRow}, nil)
	env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(61), nil).Times(3) // review + submitAct + requestAct(originAgent)
	env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(3)

	// 同时 @ fixerID 与 originAgent：fixerID 是本次修复人不应再被加为审阅者；originAgent 非修复人应被加为审阅者。
	res, err := New().Submit(env.ctx, SubmitInput{
		UserID: testUID, ReviewRef: testRevID, Verdict: review.VerdictChanges,
		Summary: "please fix", FixAgentSyncID: fixerID,
		ToAgents: []string{fixerID, testAgent1},
	})
	require.NoError(t, err)
	require.Len(t, res.Deliveries, 2)
	assert.Equal(t, DeliveryRoleOrigin, res.Deliveries[0].Role)
	assert.Equal(t, fixerID, res.Deliveries[0].AgentSyncID)
	assert.Empty(t, res.Deliveries[0].Conversation, "指定修复 agent 时必须新开会话，不复用失效的 origin_conversation")
	assert.Empty(t, res.Deliveries[0].DeviceFingerprint)
	assert.Equal(t, testProjID, res.Deliveries[0].ProjectSyncID)
	assert.Equal(t, DeliveryRoleReviewer, res.Deliveries[1].Role)
	assert.Equal(t, testAgent1, res.Deliveries[1].AgentSyncID)
}

func TestSubmit_RecordsThreadSyncIDsInActivity(t *testing.T) {
	env := newTestEnv(t, true)
	revRow := makeReviewRow(t, syncwire.ReviewPayload{
		SourceBranch: "feat/a", BaseBranch: "main", HostKind: review.HostServer,
		HeadSHA: testSHA1, OriginConversation: "conv-1",
	})
	thRow := &sync_entity.SyncObject{
		ID: 2, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-draft-1",
		Payload: mustJSON(t, syncwire.ReviewThreadPayload{
			ReviewSyncID: testRevID, Round: 1, Anchor: review.AnchorCode,
			Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 2, Draft: true, Createtime: 100,
		}),
	}
	cmRow := &sync_entity.SyncObject{
		ID: 3, UserID: testUID, Kind: sync_entity.KindReviewComment, SyncID: "cm-draft-1",
		Payload: mustJSON(t, syncwire.ReviewCommentPayload{
			ReviewSyncID: testRevID, ThreadSyncID: "th-draft-1", ActorKind: review.ActorUser, Body: "fix this", Createtime: 100,
		}),
	}

	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
	env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
	env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, gomock.Any()).Return([]*sync_entity.SyncObject{thRow, cmRow}, nil)
	env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(70), nil).Times(3)
	var savedAct syncwire.ReviewActivityPayload
	env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r *sync_entity.SyncObject) error {
		if r.Kind == sync_entity.KindReviewActivity {
			require.NoError(t, json.Unmarshal([]byte(r.Payload), &savedAct))
		}
		return nil
	}).Times(3)

	_, err := New().Submit(env.ctx, SubmitInput{
		UserID: testUID, ReviewRef: testRevID, Verdict: review.VerdictChanges,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"th-draft-1"}, savedAct.ThreadSyncIDs)
}

func TestDeleteComment_RefusesOpeningCommentOfDraftThread(t *testing.T) {
	env := newTestEnv(t, false)
	ctx, _, sqlMock := hubtest.Database(t)
	sqlMock.ExpectBegin()
	sqlMock.ExpectRollback()
	env.ctx = ctx

	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
	env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(makeReviewRow(t, syncwire.ReviewPayload{}), nil)
	env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, "cm-draft-open").Return(&sync_entity.SyncObject{
		ID: 12, UserID: testUID, Kind: sync_entity.KindReviewComment, SyncID: "cm-draft-open",
		Payload: mustJSON(t, syncwire.ReviewCommentPayload{ReviewSyncID: testRevID, ThreadSyncID: "th-draft", ActorKind: review.ActorUser, Body: "draft first", Createtime: 100, DeliveredConversation: "conv-1", DeliveredQueueID: "q-3"}),
	}, nil)
	env.obj.EXPECT().Find(gomock.Any(), testUID, "th-draft").Return(&sync_entity.SyncObject{
		ID: 2, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-draft",
		Payload: mustJSON(t, syncwire.ReviewThreadPayload{ReviewSyncID: testRevID, Draft: true}),
	}, nil).AnyTimes()
	env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, []string{sync_entity.KindReviewComment}).Return([]*sync_entity.SyncObject{
		{ID: 12, Kind: sync_entity.KindReviewComment, SyncID: "cm-draft-open", Payload: mustJSON(t, syncwire.ReviewCommentPayload{ReviewSyncID: testRevID, ThreadSyncID: "th-draft", Createtime: 100})},
	}, nil)

	_, err := New().DeleteComment(env.ctx, DeleteCommentInput{UserID: testUID, ReviewRef: testRevID, CommentSyncID: "cm-draft-open"})
	assertBizCode(t, err, code.ReviewCommentCannotWithdraw)
}

func TestThreads_ResolveAndReopenAllowedOnMergedOrClosedReview(t *testing.T) {
	for _, st := range []string{review.StatusMerged, review.StatusClosed} {
		t.Run("resolve_allowed_on_"+st, func(t *testing.T) {
			env := newTestEnv(t, true)
			revRow := makeReviewRow(t, syncwire.ReviewPayload{Status: st})
			thRow := &sync_entity.SyncObject{
				ID: 2, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-pub",
				Payload: mustJSON(t, syncwire.ReviewThreadPayload{
					ReviewSyncID: testRevID, Round: 1, Anchor: review.AnchorCode,
					Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 1, Draft: false, Resolved: false,
				}),
			}
			env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
			env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
			env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, "th-pub").Return(thRow, nil)
			env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(91), nil)
			var saved syncwire.ReviewThreadPayload
			env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r *sync_entity.SyncObject) error {
				return json.Unmarshal([]byte(r.Payload), &saved)
			})

			resolved := true
			res, err := New().UpdateThread(env.ctx, UpdateThreadInput{
				UserID: testUID, ReviewRef: testRevID, ThreadSyncID: "th-pub", Resolved: &resolved,
			})
			require.NoError(t, err)
			assert.Equal(t, int64(91), res.Version)
			assert.True(t, saved.Resolved)
		})
	}
}

func TestCreateComment_ChecklistAnchorIncludesItemTitle(t *testing.T) {
	t.Run("comment_message_to_origin_carries_item_title", func(t *testing.T) {
		env := newTestEnv(t, true)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{OriginConversation: "conv-1", OriginAgentSyncID: testAgent1})
		thRow := &sync_entity.SyncObject{
			ID: 2, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-cl",
			Payload: mustJSON(t, syncwire.ReviewThreadPayload{
				ReviewSyncID: testRevID, Round: 1, Anchor: review.AnchorChecklist, ItemID: "1-1", Draft: false,
			}),
		}
		actRow := &sync_entity.SyncObject{
			ID: 3, UserID: testUID, Kind: sync_entity.KindReviewActivity, SyncID: "act-1",
			Payload: mustJSON(t, syncwire.ReviewActivityPayload{
				ReviewSyncID: testRevID, Kind: review.ActivityCreated, Round: 1,
				Checklist: []syncwire.ReviewChecklistItemPayload{{ID: "1-1", Title: "Unit tests pass", State: review.ItemDone}},
			}),
		}
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
		env.obj.EXPECT().Find(gomock.Any(), testUID, "th-cl").Return(thRow, nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, []string{sync_entity.KindReviewActivity}).Return([]*sync_entity.SyncObject{actRow}, nil).AnyTimes()
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(92), nil)
		env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

		res, err := New().CreateComment(env.ctx, CreateCommentInput{
			UserID: testUID, ReviewRef: testRevID, ThreadSyncID: "th-cl", Body: "need coverage",
		})
		require.NoError(t, err)
		require.Len(t, res.Deliveries, 1)
		assert.Contains(t, res.Deliveries[0].Text, "Unit tests pass")
	})

	t.Run("mention_prompt_carries_item_title", func(t *testing.T) {
		env := newTestEnv(t, true)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{OriginConversation: "conv-1", OriginAgentSyncID: testAgent1})
		thRow := &sync_entity.SyncObject{
			ID: 2, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-cl",
			Payload: mustJSON(t, syncwire.ReviewThreadPayload{
				ReviewSyncID: testRevID, Round: 1, Anchor: review.AnchorChecklist, ItemID: "1-1", Draft: false,
			}),
		}
		actRow := &sync_entity.SyncObject{
			ID: 3, UserID: testUID, Kind: sync_entity.KindReviewActivity, SyncID: "act-1",
			Payload: mustJSON(t, syncwire.ReviewActivityPayload{
				ReviewSyncID: testRevID, Kind: review.ActivityCreated, Round: 1,
				Checklist: []syncwire.ReviewChecklistItemPayload{{ID: "1-1", Title: "Unit tests pass", State: review.ItemDone}},
			}),
		}
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
		env.obj.EXPECT().Find(gomock.Any(), testUID, "th-cl").Return(thRow, nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, []string{sync_entity.KindAgent}).Return([]*sync_entity.SyncObject{
			{Kind: sync_entity.KindAgent, SyncID: testAgent2, Payload: `{"name":"Rev"}`},
		}, nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, []string{sync_entity.KindReviewActivity}).Return([]*sync_entity.SyncObject{actRow}, nil).AnyTimes()
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(93), nil).Times(3)
		env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(3)

		res, err := New().CreateComment(env.ctx, CreateCommentInput{
			UserID: testUID, ReviewRef: testRevID, ThreadSyncID: "th-cl", Body: "please check", ToAgents: []string{testAgent2},
		})
		require.NoError(t, err)
		require.Len(t, res.Deliveries, 1)
		assert.Contains(t, res.Deliveries[0].Text, "Unit tests pass")
	})
}

func TestSubmit_CarriesOlderRoundDraftMarksAndTombstonesStale(t *testing.T) {
	env := newTestEnv(t, true)
	revRow := makeReviewRow(t, syncwire.ReviewPayload{
		Round: 2, Status: review.StatusPending, OriginConversation: "conv-1",
	})
	act1 := &sync_entity.SyncObject{
		ID: 2, Kind: sync_entity.KindReviewActivity, SyncID: "act-1",
		Payload: mustJSON(t, syncwire.ReviewActivityPayload{
			ReviewSyncID: testRevID, Kind: review.ActivityCreated, Round: 1,
			Checklist: []syncwire.ReviewChecklistItemPayload{
				{ID: "1-1", Title: "Same", State: review.ItemDone},
				{ID: "1-2", Title: "Changed", Note: "v1", State: review.ItemDone},
				{ID: "1-3", Title: "Removed", State: review.ItemDone},
			},
		}),
	}
	act2 := &sync_entity.SyncObject{
		ID: 3, Kind: sync_entity.KindReviewActivity, SyncID: "act-2",
		Payload: mustJSON(t, syncwire.ReviewActivityPayload{
			ReviewSyncID: testRevID, Kind: review.ActivityPushed, Round: 2,
			Checklist: []syncwire.ReviewChecklistItemPayload{
				{ID: "1-1", Title: "Same", State: review.ItemDone},
				{ID: "1-2", Title: "Changed", Note: "v2", State: review.ItemDone},
			},
		}),
	}
	mkSame := &sync_entity.SyncObject{
		ID: 11, Kind: sync_entity.KindReviewMark, SyncID: "mk-1-1",
		Payload: mustJSON(t, syncwire.ReviewMarkPayload{
			ReviewSyncID: testRevID, Round: 1, ItemID: "1-1", ActorKind: review.ActorUser, Mark: review.MarkApproved, Draft: true,
		}),
	}
	mkChanged := &sync_entity.SyncObject{
		ID: 12, Kind: sync_entity.KindReviewMark, SyncID: "mk-1-2",
		Payload: mustJSON(t, syncwire.ReviewMarkPayload{
			ReviewSyncID: testRevID, Round: 1, ItemID: "1-2", ActorKind: review.ActorUser, Mark: review.MarkChanges, Draft: true,
		}),
	}
	mkRemoved := &sync_entity.SyncObject{
		ID: 13, Kind: sync_entity.KindReviewMark, SyncID: "mk-1-3",
		Payload: mustJSON(t, syncwire.ReviewMarkPayload{
			ReviewSyncID: testRevID, Round: 1, ItemID: "1-3", ActorKind: review.ActorUser, Mark: review.MarkApproved, Draft: true,
		}),
	}

	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
	env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
	env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, gomock.Any()).Return([]*sync_entity.SyncObject{
		act1, act2, mkSame, mkChanged, mkRemoved,
	}, nil)

	var nextVer int64 = 100
	env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).DoAndReturn(func(context.Context, int64, int64) (int64, error) {
		nextVer++
		return nextVer, nil
	}).AnyTimes()

	var carried syncwire.ReviewMarkPayload
	var tombstoned []int64
	env.obj.EXPECT().Tombstone(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id, _ int64, _ int64) (bool, error) {
		tombstoned = append(tombstoned, id)
		return true, nil
	}).AnyTimes()
	env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r *sync_entity.SyncObject) error {
		if r.Kind == sync_entity.KindReviewMark && r.SyncID == "mk-1-1" {
			require.NoError(t, json.Unmarshal([]byte(r.Payload), &carried))
		}
		return nil
	}).AnyTimes()

	// 第 1 轮未变条目上的「认可」草稿随本次提交带到当前轮（规格「认可过的条目在下一轮内容没变时保持认可」）。
	res, err := New().Submit(env.ctx, SubmitInput{
		UserID: testUID, ReviewRef: testRevID, Verdict: review.VerdictChanges, Summary: "请再改一下",
	})
	require.NoError(t, err)
	assert.Equal(t, 2, carried.Round, "未变条目的旧轮草稿标记应带到当前轮")
	assert.False(t, carried.Draft)
	assert.Equal(t, review.MarkApproved, carried.Mark)
	assert.ElementsMatch(t, []int64{12, 13}, tombstoned, "内容已变与已删除条目的旧轮草稿标记应墓碑清理")
	require.Len(t, res.Deliveries, 1)
	assert.Contains(t, res.Deliveries[0].Text, "Same")
}

// ── 从 v1 移植的必保回归用例 ────────────────────────────────────────────────

func newRollbackEnv(t *testing.T) *testEnv {
	t.Helper()
	env := newTestEnv(t, false)
	ctx, _, sqlMock := hubtest.Database(t)
	sqlMock.ExpectBegin()
	sqlMock.ExpectRollback()
	env.ctx = ctx
	return env
}

func TestCreate_RefusesNothingToReview(t *testing.T) {
	t.Run("code_without_commits", func(t *testing.T) {
		env := newRollbackEnv(t)
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, gomock.Any()).Return([]*sync_entity.SyncObject{
			{Kind: sync_entity.KindProject, SyncID: testProjID},
		}, nil)

		_, err := New().Create(env.ctx, CreateInput{
			UserID:        testUID,
			ProjectSyncID: testProjID,
			Title:         "No commits",
			SourceBranch:  "feat/empty",
			BaseBranch:    "main",
			HostKind:      review.HostServer,
			HeadSHA:       testSHA1,
			BaseSHA:       testBaseSHA,
			Reviewers:     []review.Reviewer{{Kind: review.ActorUser}},
		})
		assertBizCode(t, err, code.ReviewNothingToReview)
	})

	t.Run("no_code_and_no_deliverables", func(t *testing.T) {
		env := newRollbackEnv(t)
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, gomock.Any()).Return([]*sync_entity.SyncObject{
			{Kind: sync_entity.KindProject, SyncID: testProjID},
		}, nil)

		_, err := New().Create(env.ctx, CreateInput{
			UserID:        testUID,
			ProjectSyncID: testProjID,
			Title:         "Empty no-code",
			Reviewers:     []review.Reviewer{{Kind: review.ActorUser}},
		})
		assertBizCode(t, err, code.ReviewNothingToReview)
	})
}

func TestPatch_VerifiesAccountConversationAndPreservesUnknownFields(t *testing.T) {
	env := newTestEnv(t, true)
	rawPayload := `{"project_sync_id":"` + testProjID + `","title":"T","source_branch":"feat","base_branch":"main","origin_kind":"agent","reviewers":[{"kind":"agent","agent_sync_id":"` + testAgent1 + `"}],"host_kind":"server","status":"pending","round":1,"head_sha":"` + testSHA1 + `","future_desktop_field":"keep_me"}`
	row := &sync_entity.SyncObject{ID: 1, UserID: testUID, Kind: sync_entity.KindReview, SyncID: testRevID, Payload: rawPayload}

	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
	env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(row, nil)
	env.savedSess.EXPECT().FindByIdentity(gomock.Any(), testUID, "conv-new-1").Return(&agent_session_entity.SessionSave{
		UserID: testUID, ConversationID: "conv-new-1", DeviceFingerprint: "fp-dev-1",
	}, nil)
	env.dev.EXPECT().FindByFingerprint(gomock.Any(), testUID, "fp-dev-1").Return(&device_entity.Device{
		ID: 1, UserID: testUID, Kind: device_entity.KindDesktop, Fingerprint: "fp-dev-1", Status: consts.ACTIVE,
	}, nil)
	env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(20), nil)

	var savedPayload string
	env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
		savedPayload = obj.Payload
		return nil
	})

	res, err := New().Patch(env.ctx, PatchInput{
		UserID:            testUID,
		ReviewRef:         testRevID,
		Role:              DeliveryRoleReviewer,
		AgentSyncID:       testAgent1,
		Conversation:      "conv-new-1",
		DeviceFingerprint: "fp-dev-1",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(20), res.Version)

	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(savedPayload), &m))
	assert.Equal(t, "keep_me", m["future_desktop_field"])
	var p syncwire.ReviewPayload
	require.NoError(t, json.Unmarshal([]byte(savedPayload), &p))
	require.Len(t, p.Reviewers, 1)
	assert.Equal(t, "conv-new-1", p.Reviewers[0].Conversation)
	assert.Equal(t, "fp-dev-1", p.Reviewers[0].DeviceFingerprint)
}

func TestPatch_RefusesConversationNotBelongingToAccount(t *testing.T) {
	env := newRollbackEnv(t)
	row := makeReviewRow(t, syncwire.ReviewPayload{})
	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
	env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(row, nil)
	env.savedSess.EXPECT().FindByIdentity(gomock.Any(), testUID, "conv-other-user").Return(nil, nil)

	_, err := New().Patch(env.ctx, PatchInput{
		UserID:       testUID,
		ReviewRef:    testRevID,
		Role:         DeliveryRoleOrigin,
		Conversation: "conv-other-user",
	})
	assertBizCode(t, err, code.ReviewNotFound)
}

func TestPatch_OriginConversationRecordsAgentAndTitle(t *testing.T) {
	t.Run("records_live_agent_and_title", func(t *testing.T) {
		env := newTestEnv(t, true)
		row := makeReviewRow(t, syncwire.ReviewPayload{})
		agentRow := &sync_entity.SyncObject{Kind: sync_entity.KindAgent, SyncID: testAgent2, Payload: `{"name":"Fixer"}`}

		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(row, nil)
		env.savedSess.EXPECT().FindByIdentity(gomock.Any(), testUID, "conv-fix-1").Return(&agent_session_entity.SessionSave{
			UserID: testUID, ConversationID: "conv-fix-1", DeviceFingerprint: "fp-fix",
		}, nil)
		env.dev.EXPECT().FindByFingerprint(gomock.Any(), testUID, "fp-fix").Return(&device_entity.Device{
			UserID: testUID, Fingerprint: "fp-fix", Kind: device_entity.KindDesktop, Status: consts.ACTIVE,
		}, nil)
		env.obj.EXPECT().Find(gomock.Any(), testUID, testAgent2).Return(agentRow, nil)
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(75), nil)

		var savedPayload string
		env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
			savedPayload = obj.Payload
			return nil
		})

		title := "Fixer session"
		res, err := New().Patch(env.ctx, PatchInput{
			UserID:            testUID,
			ReviewRef:         testRevID,
			Role:              DeliveryRoleOrigin,
			AgentSyncID:       testAgent2,
			Conversation:      "conv-fix-1",
			DeviceFingerprint: "fp-fix",
			OriginTitle:       &title,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(75), res.Version)

		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(savedPayload), &m))
		assert.Equal(t, "conv-fix-1", m["origin_conversation"])
		assert.Equal(t, "fp-fix", m["origin_device_fingerprint"])
		assert.Equal(t, testAgent2, m["origin_agent_sync_id"])
		assert.Equal(t, "Fixer session", m["origin_title"])
	})

	t.Run("refuses_missing_or_deleted_agent", func(t *testing.T) {
		for name, row := range map[string]*sync_entity.SyncObject{
			"missing": nil,
			"deleted": {Kind: sync_entity.KindAgent, SyncID: "ag-del", DeletedAt: 1000},
			"wrong":   {Kind: sync_entity.KindProject, SyncID: "proj-1"},
		} {
			t.Run(name, func(t *testing.T) {
				env := newRollbackEnv(t)
				revRow := makeReviewRow(t, syncwire.ReviewPayload{})
				env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
				env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
				env.savedSess.EXPECT().FindByIdentity(gomock.Any(), testUID, "conv-fix-1").Return(&agent_session_entity.SessionSave{
					UserID: testUID, ConversationID: "conv-fix-1", DeviceFingerprint: "fp-fix",
				}, nil)
				env.dev.EXPECT().FindByFingerprint(gomock.Any(), testUID, "fp-fix").Return(&device_entity.Device{
					UserID: testUID, Fingerprint: "fp-fix", Kind: device_entity.KindDesktop, Status: consts.ACTIVE,
				}, nil)
				env.obj.EXPECT().Find(gomock.Any(), testUID, "bad-agent").Return(row, nil)

				_, err := New().Patch(env.ctx, PatchInput{
					UserID:            testUID,
					ReviewRef:         testRevID,
					Role:              DeliveryRoleOrigin,
					AgentSyncID:       "bad-agent",
					Conversation:      "conv-fix-1",
					DeviceFingerprint: "fp-fix",
				})
				assertBizCode(t, err, code.OrgObjectNotFound)
			})
		}
	})
}

func TestSubmit_ChangesPublishesDraftsMovesIssueAndReturnsDelivery(t *testing.T) {
	env := newTestEnv(t, true)
	revRow := makeReviewRow(t, syncwire.ReviewPayload{
		SourceBranch: "feat/a", BaseBranch: "main", HostKind: review.HostServer,
		HeadSHA: testSHA1, OriginConversation: "conv-origin-1", IssueSyncID: testIssueID,
	})
	draftThread := &sync_entity.SyncObject{
		ID: 2, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-draft-1",
		Payload: `{"review_sync_id":"` + testRevID + `","round":1,"anchor":"code","path":"a.go","side":"source","start_line":10,"end_line":12,"snippet":"x := 1","resolved":false,"draft":true,"unknown_th":"stay"}`,
	}
	draftComment := &sync_entity.SyncObject{
		ID: 3, UserID: testUID, Kind: sync_entity.KindReviewComment, SyncID: "cm-draft-1",
		Payload: mustJSON(t, syncwire.ReviewCommentPayload{
			ReviewSyncID: testRevID, ThreadSyncID: "th-draft-1", ActorKind: review.ActorUser, Body: "please rename", Createtime: 100,
		}),
	}

	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
	env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
	env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, gomock.Any()).Return([]*sync_entity.SyncObject{draftThread, draftComment}, nil)

	var nextVer int64 = 50
	env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).DoAndReturn(func(context.Context, int64, int64) (int64, error) {
		nextVer++
		return nextVer, nil
	}).Times(3) // draft thread + review + activity

	var publishedThreadPayload string
	env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
		if obj.Kind == sync_entity.KindReviewThread {
			publishedThreadPayload = obj.Payload
		}
		return nil
	}).Times(3)

	res, err := New().Submit(env.ctx, SubmitInput{
		UserID: testUID, ReviewRef: testRevID, Verdict: review.VerdictChanges, Summary: "fix naming",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(99), res.Version) // issue board stub returns 99
	require.Len(t, env.issue.calls, 1)
	assert.Equal(t, review.StageDoing, env.issue.calls[0].Fields["stage"])

	var tm map[string]any
	require.NoError(t, json.Unmarshal([]byte(publishedThreadPayload), &tm))
	assert.Equal(t, false, tm["draft"])
	assert.Equal(t, "stay", tm["unknown_th"])

	require.Len(t, res.Deliveries, 1)
	assert.Equal(t, "conv-origin-1", res.Deliveries[0].Conversation)
	assert.Contains(t, res.Deliveries[0].Text, review.ShortID(testRevID))
	assert.Contains(t, res.Deliveries[0].Text, "please rename")
}

func TestSubmit_Refusals(t *testing.T) {
	t.Run("needs_content", func(t *testing.T) {
		env := newRollbackEnv(t)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{OriginConversation: "conv-1"})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, gomock.Any()).Return(nil, nil)

		_, err := New().Submit(env.ctx, SubmitInput{
			UserID: testUID, ReviewRef: testRevID, Verdict: review.VerdictChanges,
		})
		assertBizCode(t, err, code.ReviewNeedsContent)
	})

	t.Run("needs_fixer", func(t *testing.T) {
		env := newRollbackEnv(t)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{
			OriginKind: review.OriginUser, OriginConversation: "", OriginAgentSyncID: "",
		})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, gomock.Any()).Return(nil, nil)

		_, err := New().Submit(env.ctx, SubmitInput{
			UserID: testUID, ReviewRef: testRevID, Verdict: review.VerdictChanges, Summary: "fix it",
		})
		assertBizCode(t, err, code.ReviewNeedsFixer)
	})
}

func TestSubmit_TwoInARowActOnCommittedState(t *testing.T) {
	env := newTestEnv(t, false)
	ctx, _, sqlMock := hubtest.Database(t)
	sqlMock.ExpectBegin()
	sqlMock.ExpectCommit()
	sqlMock.ExpectBegin()
	sqlMock.ExpectRollback()
	env.ctx = ctx

	revRow := makeReviewRow(t, syncwire.ReviewPayload{
		SourceBranch: "feat/a", BaseBranch: "main", HostKind: review.HostServer, HeadSHA: testSHA1,
	})

	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil).Times(2)
	env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil).Times(2)
	env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, gomock.Any()).Return(nil, nil).Times(2)
	env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(40), nil).Times(2)
	env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(2)

	_, err := New().Submit(env.ctx, SubmitInput{
		UserID: testUID, ReviewRef: testRevID, Verdict: review.VerdictApprove,
	})
	require.NoError(t, err)

	_, err = New().Submit(env.ctx, SubmitInput{
		UserID: testUID, ReviewRef: testRevID, Verdict: review.VerdictApprove,
	})
	assertBizCode(t, err, code.ReviewWrongStatus)
}

func TestSubmit_ChangesSelectsCrossRoundDraftAndSkipsAlreadySentInSameRound(t *testing.T) {
	env := newTestEnv(t, true)
	revRow := makeReviewRow(t, syncwire.ReviewPayload{
		Round: 2, Status: review.StatusChanges, OriginConversation: "conv-1",
	})
	prevSubmit := &sync_entity.SyncObject{
		ID: 10, Kind: sync_entity.KindReviewActivity, SyncID: "act-prev",
		Payload: mustJSON(t, syncwire.ReviewActivityPayload{
			ReviewSyncID: testRevID, Kind: review.ActivitySubmitted, ActorKind: review.ActorUser,
			At: 2000, Round: 2, Verdict: review.VerdictChanges, Summary: "first changes",
		}),
	}
	oldDraft := &sync_entity.SyncObject{
		ID: 11, Kind: sync_entity.KindReviewThread, SyncID: "th-old-draft",
		Payload: mustJSON(t, syncwire.ReviewThreadPayload{
			ReviewSyncID: testRevID, Round: 1, Anchor: review.AnchorCode, Path: "old.go", Side: review.SideSource,
			StartLine: 1, EndLine: 1, Draft: true, Createtime: 500, Updatetime: 500,
		}),
	}
	oldDraftComm := &sync_entity.SyncObject{
		ID: 12, Kind: sync_entity.KindReviewComment, SyncID: "cm-old-draft",
		Payload: mustJSON(t, syncwire.ReviewCommentPayload{
			ReviewSyncID: testRevID, ThreadSyncID: "th-old-draft", ActorKind: review.ActorUser, Body: "leftover draft", Createtime: 500,
		}),
	}
	alreadySent := &sync_entity.SyncObject{
		ID: 13, Kind: sync_entity.KindReviewThread, SyncID: "th-sent",
		Payload: mustJSON(t, syncwire.ReviewThreadPayload{
			ReviewSyncID: testRevID, Round: 2, Anchor: review.AnchorCode, Path: "sent.go", Side: review.SideSource,
			StartLine: 2, EndLine: 2, Draft: false, Resolved: false, Createtime: 1500, Updatetime: 1500,
		}),
	}
	alreadySentComm := &sync_entity.SyncObject{
		ID: 14, Kind: sync_entity.KindReviewComment, SyncID: "cm-sent",
		Payload: mustJSON(t, syncwire.ReviewCommentPayload{
			ReviewSyncID: testRevID, ThreadSyncID: "th-sent", ActorKind: review.ActorUser, Body: "already sent body", Createtime: 1500,
		}),
	}
	newPub := &sync_entity.SyncObject{
		ID: 15, Kind: sync_entity.KindReviewThread, SyncID: "th-new-pub",
		Payload: mustJSON(t, syncwire.ReviewThreadPayload{
			ReviewSyncID: testRevID, Round: 2, Anchor: review.AnchorCode, Path: "new.go", Side: review.SideSource,
			StartLine: 3, EndLine: 3, Draft: false, Resolved: false, Createtime: 2500, Updatetime: 2500,
		}),
	}
	newPubComm := &sync_entity.SyncObject{
		ID: 16, Kind: sync_entity.KindReviewComment, SyncID: "cm-new-pub",
		Payload: mustJSON(t, syncwire.ReviewCommentPayload{
			ReviewSyncID: testRevID, ThreadSyncID: "th-new-pub", ActorKind: review.ActorAgent, ActorAgentSyncID: testAgent1, Body: "fresh reviewer note", Createtime: 2500,
		}),
	}

	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
	env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
	env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, gomock.Any()).Return([]*sync_entity.SyncObject{
		prevSubmit, oldDraft, oldDraftComm, alreadySent, alreadySentComm, newPub, newPubComm,
	}, nil)
	env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(60), nil).Times(3)
	env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(3)

	res, err := New().Submit(env.ctx, SubmitInput{
		UserID: testUID, ReviewRef: testRevID, Verdict: review.VerdictChanges, Summary: "second changes",
	})
	require.NoError(t, err)
	require.Len(t, res.Deliveries, 1)
	assert.Contains(t, res.Deliveries[0].Text, "leftover draft", "跨轮草稿应随本次提交一起发出")
	assert.Contains(t, res.Deliveries[0].Text, "fresh reviewer note", "上次发送之后的新对话串应包含在消息中")
	assert.NotContains(t, res.Deliveries[0].Text, "already sent body", "本轮已发过的对话串不应重复发送")
}

// 第二位 agent 的「需修改」只记录、不发消息；它开的对话串要随用户之后的「需修改」第一次发出去。
func TestSubmit_ChangesIncludesThreadsOfAVerdictThatWasOnlyRecorded(t *testing.T) {
	env := newTestEnv(t, true)
	revRow := makeReviewRow(t, syncwire.ReviewPayload{
		Round: 1, Status: review.StatusChanges, OriginConversation: "conv-1",
	})
	submitted := func(id int64, sync, agent string, at int64) *sync_entity.SyncObject {
		return &sync_entity.SyncObject{
			ID: id, Kind: sync_entity.KindReviewActivity, SyncID: sync,
			Payload: mustJSON(t, syncwire.ReviewActivityPayload{
				ReviewSyncID: testRevID, Kind: review.ActivitySubmitted, ActorKind: review.ActorAgent, ActorAgentSyncID: agent,
				At: at, Round: 1, Verdict: review.VerdictChanges,
			}),
		}
	}
	thread := &sync_entity.SyncObject{
		ID: 12, Kind: sync_entity.KindReviewThread, SyncID: "th-second",
		Payload: mustJSON(t, syncwire.ReviewThreadPayload{
			ReviewSyncID: testRevID, Round: 1, Anchor: review.AnchorCode, Path: "a.go", Side: review.SideSource,
			StartLine: 1, EndLine: 1, Createtime: 1500, Updatetime: 1500,
		}),
	}
	comment := &sync_entity.SyncObject{
		ID: 13, Kind: sync_entity.KindReviewComment, SyncID: "cm-second",
		Payload: mustJSON(t, syncwire.ReviewCommentPayload{
			ReviewSyncID: testRevID, ThreadSyncID: "th-second", ActorKind: review.ActorAgent, ActorAgentSyncID: testAgent1,
			Body: "second reviewer note", Createtime: 1500,
		}),
	}
	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
	env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
	env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, gomock.Any()).Return([]*sync_entity.SyncObject{
		submitted(10, "act-first", "agent-first", 1000), submitted(11, "act-second", testAgent1, 2000), thread, comment,
	}, nil)
	env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(60), nil).AnyTimes()
	env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	res, err := New().Submit(env.ctx, SubmitInput{
		UserID: testUID, ReviewRef: testRevID, Verdict: review.VerdictChanges, Summary: "都改一下",
	})
	require.NoError(t, err)
	require.Len(t, res.Deliveries, 1)
	assert.Contains(t, res.Deliveries[0].Text, "second reviewer note")
}

func TestMerged_ChecksApprovedAndHeadMatchAndReturnsDelivery(t *testing.T) {
	t.Run("happy_path", func(t *testing.T) {
		env := newTestEnv(t, true)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{
			SourceBranch: "feat/a", BaseBranch: "main", HostKind: review.HostServer,
			Status: review.StatusApproved, HeadSHA: testSHA1, ApprovedHead: testSHA1,
			OriginConversation: "conv-origin-1", IssueSyncID: testIssueID,
		})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(71), nil).Times(2)
		env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(2)

		res, err := New().Merged(env.ctx, MergedInput{
			UserID: testUID, ReviewRef: testRevID, HeadSHA: testSHA1,
			Method: review.MergeSquash, MergedSHA: testMergeSHA,
		})
		require.NoError(t, err)
		require.Len(t, env.issue.calls, 1)
		assert.Equal(t, review.StageDone, env.issue.calls[0].Fields["stage"])
		require.Len(t, res.Deliveries, 1)
		assert.Equal(t, "conv-origin-1", res.Deliveries[0].Conversation)
		assert.Contains(t, res.Deliveries[0].Text, review.ShortID(testRevID))
	})

	t.Run("not_approved", func(t *testing.T) {
		env := newRollbackEnv(t)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{
			SourceBranch: "feat/a", BaseBranch: "main", HostKind: review.HostServer,
			Status: review.StatusPending, HeadSHA: testSHA1,
		})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)

		_, err := New().Merged(env.ctx, MergedInput{
			UserID: testUID, ReviewRef: testRevID, HeadSHA: testSHA1,
			Method: review.MergeSquash, MergedSHA: testMergeSHA,
		})
		assertBizCode(t, err, code.ReviewNotApproved)
	})

	t.Run("source_moved", func(t *testing.T) {
		env := newRollbackEnv(t)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{
			SourceBranch: "feat/a", BaseBranch: "main", HostKind: review.HostServer,
			Status: review.StatusApproved, HeadSHA: testSHA1, ApprovedHead: testSHA1,
		})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)

		_, err := New().Merged(env.ctx, MergedInput{
			UserID: testUID, ReviewRef: testRevID, HeadSHA: testSHA2,
			Method: review.MergeSquash, MergedSHA: testMergeSHA,
		})
		assertBizCode(t, err, code.ReviewSourceMoved)
	})
}

func TestMerged_IdempotentOnSameSHAAndRefusesDifferentSHA(t *testing.T) {
	t.Run("same_sha_is_idempotent", func(t *testing.T) {
		env := newTestEnv(t, true)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{
			SourceBranch: "feat/a", BaseBranch: "main", HostKind: review.HostServer,
			Status: review.StatusMerged, MergedSHA: testMergeSHA, MergeMethod: review.MergeSquash,
		})
		revRow.Version = 77
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)

		res, err := New().Merged(env.ctx, MergedInput{
			UserID: testUID, ReviewRef: testRevID, HeadSHA: testSHA1,
			Method: review.MergeSquash, MergedSHA: testMergeSHA,
		})
		require.NoError(t, err)
		assert.Equal(t, testRevID, res.SyncID)
		assert.Equal(t, int64(77), res.Version)
		assert.Empty(t, res.Deliveries)
		assert.Empty(t, env.broadcast, "幂等重放不应广播")
	})

	t.Run("different_sha_refused", func(t *testing.T) {
		env := newRollbackEnv(t)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{
			SourceBranch: "feat/a", BaseBranch: "main", HostKind: review.HostServer,
			Status: review.StatusMerged, MergedSHA: testMergeSHA,
		})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)

		_, err := New().Merged(env.ctx, MergedInput{
			UserID: testUID, ReviewRef: testRevID, HeadSHA: testSHA1,
			Method: review.MergeSquash, MergedSHA: "999999999999",
		})
		assertBizCode(t, err, code.ReviewNotApproved)
	})
}

func TestUpstream_IdempotentOnIdenticalState(t *testing.T) {
	t.Run("same_ok_state_no_write", func(t *testing.T) {
		env := newTestEnv(t, true)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{
			Status: review.StatusMerged, UpstreamState: review.UpstreamOK,
		})
		revRow.Version = 88
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)

		res, err := New().Upstream(env.ctx, UpstreamInput{UserID: testUID, ReviewRef: testRevID, OK: true})
		require.NoError(t, err)
		assert.Equal(t, int64(88), res.Version)
		assert.Empty(t, env.broadcast)
	})

	t.Run("same_failed_state_no_write", func(t *testing.T) {
		env := newTestEnv(t, true)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{
			Status: review.StatusMerged, UpstreamState: review.UpstreamFailed, UpstreamError: "push rejected",
		})
		revRow.Version = 89
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)

		res, err := New().Upstream(env.ctx, UpstreamInput{UserID: testUID, ReviewRef: testRevID, OK: false, Reason: "push rejected"})
		require.NoError(t, err)
		assert.Equal(t, int64(89), res.Version)
		assert.Empty(t, env.broadcast)
	})

	t.Run("changed_state_writes_activity", func(t *testing.T) {
		env := newTestEnv(t, true)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{
			Status: review.StatusMerged, UpstreamState: review.UpstreamFailed, UpstreamError: "push rejected",
		})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(90), nil).Times(2)
		env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(2)

		res, err := New().Upstream(env.ctx, UpstreamInput{UserID: testUID, ReviewRef: testRevID, OK: true})
		require.NoError(t, err)
		assert.Equal(t, int64(90), res.Version)
		assert.Equal(t, []int64{90}, env.broadcast)
	})
}

func TestCloseReopenUpstream_AndRefusals(t *testing.T) {
	t.Run("close_and_reopen", func(t *testing.T) {
		env := newTestEnv(t, false)
		ctx, _, sqlMock := hubtest.Database(t)
		sqlMock.ExpectBegin()
		sqlMock.ExpectCommit()
		sqlMock.ExpectBegin()
		sqlMock.ExpectCommit()
		env.ctx = ctx

		revRow := makeReviewRow(t, syncwire.ReviewPayload{Status: review.StatusPending})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil).Times(2)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil).Times(2)
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(11), nil).Times(4)
		env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(4)

		res, err := New().Close(env.ctx, testUID, testRevID)
		require.NoError(t, err)
		assert.Equal(t, testRevID, res.SyncID)

		res, err = New().Reopen(env.ctx, testUID, testRevID)
		require.NoError(t, err)
		assert.Equal(t, testRevID, res.SyncID)
	})

	t.Run("reopen_wrong_status", func(t *testing.T) {
		env := newRollbackEnv(t)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{Status: review.StatusPending})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)

		_, err := New().Reopen(env.ctx, testUID, testRevID)
		assertBizCode(t, err, code.ReviewWrongStatus)
	})

	t.Run("upstream_refused_when_not_merged", func(t *testing.T) {
		env := newRollbackEnv(t)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{Status: review.StatusPending})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)

		_, err := New().Upstream(env.ctx, UpstreamInput{UserID: testUID, ReviewRef: testRevID, OK: true})
		assertBizCode(t, err, code.ReviewWrongStatus)
	})

	t.Run("upstream_ok_on_merged", func(t *testing.T) {
		env := newTestEnv(t, true)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{Status: review.StatusMerged, MergedSHA: testMergeSHA})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(15), nil).Times(2)
		env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(2)

		res, err := New().Upstream(env.ctx, UpstreamInput{UserID: testUID, ReviewRef: testRevID, OK: false, Reason: "rejected"})
		require.NoError(t, err)
		assert.Equal(t, testRevID, res.SyncID)
	})
}

func TestThreads_DraftVsPublishedRules(t *testing.T) {
	t.Run("patch_body_on_published_refused", func(t *testing.T) {
		env := newRollbackEnv(t)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{})
		thRow := &sync_entity.SyncObject{
			ID: 2, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-1",
			Payload: mustJSON(t, syncwire.ReviewThreadPayload{
				ReviewSyncID: testRevID, Round: 1, Anchor: review.AnchorCode, Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 1, Draft: false,
			}),
		}
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, "th-1").Return(thRow, nil)

		body := "edited"
		_, err := New().UpdateThread(env.ctx, UpdateThreadInput{
			UserID: testUID, ReviewRef: testRevID, ThreadSyncID: "th-1", Body: &body,
		})
		assertBizCode(t, err, code.ReviewThreadNotDraft)
	})

	t.Run("resolve_on_draft_refused", func(t *testing.T) {
		env := newRollbackEnv(t)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{})
		thRow := &sync_entity.SyncObject{
			ID: 2, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-1",
			Payload: mustJSON(t, syncwire.ReviewThreadPayload{
				ReviewSyncID: testRevID, Round: 1, Anchor: review.AnchorCode, Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 1, Draft: true,
			}),
		}
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, "th-1").Return(thRow, nil)

		resolved := true
		_, err := New().UpdateThread(env.ctx, UpdateThreadInput{
			UserID: testUID, ReviewRef: testRevID, ThreadSyncID: "th-1", Resolved: &resolved,
		})
		assertBizCode(t, err, code.ReviewThreadIsDraft)
	})

	t.Run("delete_published_refused", func(t *testing.T) {
		env := newRollbackEnv(t)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{})
		thRow := &sync_entity.SyncObject{
			ID: 2, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-1",
			Payload: mustJSON(t, syncwire.ReviewThreadPayload{
				ReviewSyncID: testRevID, Round: 1, Anchor: review.AnchorCode, Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 1, Draft: false,
			}),
		}
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, "th-1").Return(thRow, nil)

		_, err := New().DeleteThread(env.ctx, DeleteThreadInput{
			UserID: testUID, ReviewRef: testRevID, ThreadSyncID: "th-1",
		})
		assertBizCode(t, err, code.ReviewThreadNotDraft)
	})
}

func TestThreads_CreateEditResolveAndDeleteDraft(t *testing.T) {
	t.Run("create_draft_thread", func(t *testing.T) {
		env := newTestEnv(t, true)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(30), nil).Times(2)
		env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(2)

		res, err := New().CreateThread(env.ctx, CreateThreadInput{
			UserID: testUID, ReviewRef: testRevID, Anchor: review.AnchorCode,
			Path: "main.go", Side: review.SideSource, StartLine: 1, EndLine: 2, Snippet: "a", Body: "check",
		})
		require.NoError(t, err)
		assert.NotEmpty(t, res.SyncID)
		assert.NotEmpty(t, res.CommentSyncID)
	})

	t.Run("edit_draft_thread", func(t *testing.T) {
		env := newTestEnv(t, true)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{})
		thRow := &sync_entity.SyncObject{
			ID: 2, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-1",
			Payload: mustJSON(t, syncwire.ReviewThreadPayload{
				ReviewSyncID: testRevID, Round: 1, Anchor: review.AnchorCode, Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 1, Draft: true,
			}),
		}
		cmRow := &sync_entity.SyncObject{
			ID: 3, UserID: testUID, Kind: sync_entity.KindReviewComment, SyncID: "cm-1",
			Payload: mustJSON(t, syncwire.ReviewCommentPayload{
				ReviewSyncID: testRevID, ThreadSyncID: "th-1", ActorKind: review.ActorUser, Body: "before", Createtime: 100,
			}),
		}
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, "th-1").Return(thRow, nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, []string{sync_entity.KindReviewComment}).Return([]*sync_entity.SyncObject{cmRow}, nil)
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(32), nil).Times(2)
		var savedBody string
		env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
			if obj.Kind == sync_entity.KindReviewComment {
				var cp syncwire.ReviewCommentPayload
				require.NoError(t, json.Unmarshal([]byte(obj.Payload), &cp))
				savedBody = cp.Body
			}
			return nil
		}).Times(2)

		after := "after"
		_, err := New().UpdateThread(env.ctx, UpdateThreadInput{
			UserID: testUID, ReviewRef: testRevID, ThreadSyncID: "th-1", Body: &after,
		})
		require.NoError(t, err)
		assert.Equal(t, "after", savedBody)
	})

	t.Run("edit_draft_refused_when_closed", func(t *testing.T) {
		env := newRollbackEnv(t)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{Status: review.StatusClosed})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)

		body := "edited"
		_, err := New().UpdateThread(env.ctx, UpdateThreadInput{
			UserID: testUID, ReviewRef: testRevID, ThreadSyncID: "th-1", Body: &body,
		})
		assertBizCode(t, err, code.ReviewNotOpen)
	})

	t.Run("delete_draft_tombstones_comment_and_thread", func(t *testing.T) {
		env := newTestEnv(t, true)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{})
		thRow := &sync_entity.SyncObject{
			ID: 2, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-1",
			Payload: mustJSON(t, syncwire.ReviewThreadPayload{
				ReviewSyncID: testRevID, Round: 1, Anchor: review.AnchorCode, Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 1, Draft: true,
			}),
		}
		cmRow := &sync_entity.SyncObject{
			ID: 3, UserID: testUID, Kind: sync_entity.KindReviewComment, SyncID: "cm-1",
			Payload: mustJSON(t, syncwire.ReviewCommentPayload{
				ReviewSyncID: testRevID, ThreadSyncID: "th-1", ActorKind: review.ActorUser, Body: "draft",
			}),
		}
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, "th-1").Return(thRow, nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, []string{sync_entity.KindReviewComment}).Return([]*sync_entity.SyncObject{cmRow}, nil)
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(31), nil).Times(2)

		var tombstoned []int64
		env.obj.EXPECT().Tombstone(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id, _, _ int64) (bool, error) {
			tombstoned = append(tombstoned, id)
			return true, nil
		}).Times(2)

		_, err := New().DeleteThread(env.ctx, DeleteThreadInput{
			UserID: testUID, ReviewRef: testRevID, ThreadSyncID: "th-1",
		})
		require.NoError(t, err)
		assert.Equal(t, []int64{3, 2}, tombstoned)
	})
}

func TestCreateThread_RefusesRoundOutOfRange(t *testing.T) {
	for _, badRound := range []int{-1, 3} {
		t.Run("round_out_of_range", func(t *testing.T) {
			env := newRollbackEnv(t)
			revRow := makeReviewRow(t, syncwire.ReviewPayload{Round: 2})
			env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
			env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)

			_, err := New().CreateThread(env.ctx, CreateThreadInput{
				UserID: testUID, ReviewRef: testRevID, Round: badRound, Anchor: review.AnchorCode,
				Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 1, Body: "note",
			})
			assertBizCode(t, err, code.InvalidParameter)
		})
	}
}

// 与桌面端同一规则：已合并 / 已关闭的审阅不再接受概览普通评论（不再投递给来源会话）；
// 对话串回复仍可 @ agent，只投递提醒、不把它加成审阅者（AddReviewer 在关闭的审阅上会拒绝整条回复）。
func TestCreateComment_ClosedReviewRules(t *testing.T) {
	t.Run("refuses a plain comment on a merged review", func(t *testing.T) {
		env := newRollbackEnv(t)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{
			Status: review.StatusMerged, OriginKind: review.OriginSession, OriginConversation: "conv-orig", OriginAgentSyncID: testAgent1,
		})
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)

		_, err := New().CreateComment(env.ctx, CreateCommentInput{UserID: testUID, ReviewRef: testRevID, Body: "late"})
		assertBizCode(t, err, code.ReviewNotOpen)
	})

	t.Run("a thread reply mentioning a non-origin agent on a merged review is delivered without adding a reviewer", func(t *testing.T) {
		env := newTestEnv(t, true)
		revRow := makeReviewRow(t, syncwire.ReviewPayload{
			Status: review.StatusMerged, OriginKind: review.OriginSession, OriginConversation: "conv-orig", OriginAgentSyncID: testAgent1,
		})
		thRow := &sync_entity.SyncObject{
			ID: 2, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-1",
			Payload: mustJSON(t, syncwire.ReviewThreadPayload{
				ReviewSyncID: testRevID, Round: 1, Anchor: review.AnchorCode, Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 1,
			}),
		}
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
		env.obj.EXPECT().Find(gomock.Any(), testUID, "th-1").Return(thRow, nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, []string{sync_entity.KindAgent}).Return([]*sync_entity.SyncObject{
			{Kind: sync_entity.KindAgent, SyncID: testAgent2},
		}, nil)
		env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).Return(int64(81), nil)
		env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil) // 只有评论本身，没有审阅行与 request 活动

		res, err := New().CreateComment(env.ctx, CreateCommentInput{
			UserID: testUID, ReviewRef: testRevID, ThreadSyncID: "th-1", Body: "look", ToAgents: []string{testAgent2},
		})
		require.NoError(t, err)
		require.Len(t, res.Deliveries, 1)
		assert.Equal(t, testAgent2, res.Deliveries[0].AgentSyncID)
		assert.Contains(t, res.Deliveries[0].Text, "提到了你")
	})
}

func TestCreateComment_RefusesReplyToDraftThread(t *testing.T) {
	env := newRollbackEnv(t)
	revRow := makeReviewRow(t, syncwire.ReviewPayload{})
	thRow := &sync_entity.SyncObject{
		ID: 2, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-1",
		Payload: mustJSON(t, syncwire.ReviewThreadPayload{
			ReviewSyncID: testRevID, Round: 1, Anchor: review.AnchorCode, Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 1, Draft: true,
		}),
	}
	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
	env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
	env.obj.EXPECT().Find(gomock.Any(), testUID, "th-1").Return(thRow, nil)

	_, err := New().CreateComment(env.ctx, CreateCommentInput{
		UserID: testUID, ReviewRef: testRevID, ThreadSyncID: "th-1", Body: "reply to draft",
	})
	assertBizCode(t, err, code.ReviewThreadIsDraft)
}

// draftRows 是一份审阅上的草稿来源：一条代码行草稿、一条清单「要改」草稿，外加都不该被带出的
// 旁人已发布的对话串、agent 的标记与别的审阅上的草稿。
func draftRows(t *testing.T) []*sync_entity.SyncObject {
	t.Helper()
	const otherReview = "01JREVW000000000000000WXYZ"
	return []*sync_entity.SyncObject{
		{ID: 2, UserID: testUID, Kind: sync_entity.KindReviewActivity, SyncID: "act-1", Payload: mustJSON(t, syncwire.ReviewActivityPayload{
			ReviewSyncID: testRevID, Kind: review.ActivityCreated, Round: 1,
			Checklist: []syncwire.ReviewChecklistItemPayload{{ID: "1-1", Title: "补测试", State: review.ItemDone}},
		})},
		{ID: 20, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-draft-20",
			Payload: `{"review_sync_id":"` + testRevID + `","round":1,"anchor":"code","path":"a.go","side":"source","start_line":3,"end_line":5,"draft":true,"createtime":20,"unknown_th":"stay"}`},
		{ID: 21, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-public-21", Payload: mustJSON(t, syncwire.ReviewThreadPayload{
			ReviewSyncID: testRevID, Round: 1, Anchor: review.AnchorCode, Path: "b.go", Side: review.SideSource, StartLine: 1, EndLine: 1,
		})},
		{ID: 22, UserID: testUID, Kind: sync_entity.KindReviewThread, SyncID: "th-other-22", Payload: mustJSON(t, syncwire.ReviewThreadPayload{
			ReviewSyncID: otherReview, Round: 1, Anchor: review.AnchorCode, Path: "c.go", Side: review.SideSource, StartLine: 1, EndLine: 1, Draft: true,
		})},
		{ID: 30, UserID: testUID, Kind: sync_entity.KindReviewComment, SyncID: "cm-30", Payload: mustJSON(t, syncwire.ReviewCommentPayload{
			ReviewSyncID: testRevID, ThreadSyncID: "th-draft-20", ActorKind: review.ActorUser, Body: "这里没处理空值",
		})},
		{ID: 31, UserID: testUID, Kind: sync_entity.KindReviewComment, SyncID: "cm-31", Payload: mustJSON(t, syncwire.ReviewCommentPayload{
			ReviewSyncID: testRevID, ThreadSyncID: "th-public-21", ActorKind: review.ActorAgent, Body: "早就发过的",
		})},
		{ID: 40, UserID: testUID, Kind: sync_entity.KindReviewMark, SyncID: "mk-40", Payload: mustJSON(t, syncwire.ReviewMarkPayload{
			ReviewSyncID: testRevID, Round: 1, ItemID: "1-1", ActorKind: review.ActorUser, Mark: review.MarkChanges, Draft: true,
		})},
		{ID: 41, UserID: testUID, Kind: sync_entity.KindReviewMark, SyncID: "mk-41", Payload: mustJSON(t, syncwire.ReviewMarkPayload{
			ReviewSyncID: testRevID, Round: 1, ItemID: "1-1", ActorKind: review.ActorAgent, ActorAgentSyncID: testAgent2, Mark: review.MarkApproved, Draft: true,
		})},
	}
}

var draftKinds = []string{
	sync_entity.KindReviewActivity, sync_entity.KindReviewThread,
	sync_entity.KindReviewComment, sync_entity.KindReviewMark,
}

// expectWrites 记下事务里写入的每一行，版本号从 101 起递增。
func expectWrites(env *testEnv) *[]*sync_entity.SyncObject {
	var saved []*sync_entity.SyncObject
	var ver int64 = 100
	env.state.EXPECT().NextVersion(gomock.Any(), testUID, int64(1)).DoAndReturn(
		func(context.Context, int64, int64) (int64, error) { ver++; return ver, nil }).AnyTimes()
	env.obj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r *sync_entity.SyncObject) error {
		saved = append(saved, r)
		return nil
	}).AnyTimes()
	return &saved
}

func savedKinds(rows []*sync_entity.SyncObject) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Kind)
	}
	return out
}

func TestCreateComment_PublishDrafts(t *testing.T) {
	origin := syncwire.ReviewPayload{
		OriginKind: review.OriginSession, OriginConversation: "conv-orig", OriginAgentSyncID: testAgent1,
	}

	t.Run("empty body publishes my drafts as one message without a comment or a status change", func(t *testing.T) {
		env := newTestEnv(t, true)
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(makeReviewRow(t, origin), nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, draftKinds).Return(draftRows(t), nil)
		saved := expectWrites(env)

		res, err := New().CreateComment(env.ctx, CreateCommentInput{
			UserID: testUID, ReviewRef: testRevID, PublishDrafts: true,
		})
		require.NoError(t, err)

		// 只写了我的对话串与标记：没有审阅行、动态，也没有空评论。
		require.Len(t, *saved, 2)
		assert.Equal(t, "th-draft-20", (*saved)[0].SyncID)
		assert.Equal(t, "mk-40", (*saved)[1].SyncID)
		var th map[string]any
		require.NoError(t, json.Unmarshal([]byte((*saved)[0].Payload), &th))
		assert.Equal(t, false, th["draft"])
		assert.Equal(t, "stay", th["unknown_th"])
		var mk syncwire.ReviewMarkPayload
		require.NoError(t, json.Unmarshal([]byte((*saved)[1].Payload), &mk))
		assert.False(t, mk.Draft)
		assert.Equal(t, review.MarkChanges, mk.Mark)

		assert.Empty(t, res.SyncID)
		assert.Equal(t, int64(102), res.Version)
		assert.Equal(t, []int64{102}, env.broadcast)
		require.Len(t, res.Deliveries, 1)
		d := res.Deliveries[0]
		assert.Equal(t, "conv-orig", d.Conversation)
		assert.Empty(t, d.CommentID)
		assert.Contains(t, d.Text, "a.go:3-5")
		assert.Contains(t, d.Text, "这里没处理空值")
		assert.Contains(t, d.Text, "补测试：要改")
		assert.NotContains(t, d.Text, "早就发过的")
	})

	t.Run("only a line draft: the message starts with that line, no empty comment in front", func(t *testing.T) {
		env := newTestEnv(t, true)
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(makeReviewRow(t, origin), nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, draftKinds).Return(draftRows(t)[:6], nil)
		expectWrites(env)

		res, err := New().CreateComment(env.ctx, CreateCommentInput{
			UserID: testUID, ReviewRef: testRevID, PublishDrafts: true,
		})
		require.NoError(t, err)
		require.Len(t, res.Deliveries, 1)
		assert.Contains(t, res.Deliveries[0].Text, "这里没处理空值")
		assert.NotContains(t, res.Deliveries[0].Text, "有新评论")
	})

	t.Run("a line draft whose comment has not synced yet still tells the session where it is", func(t *testing.T) {
		env := newTestEnv(t, true)
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(makeReviewRow(t, origin), nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, draftKinds).Return(draftRows(t)[1:2], nil)
		expectWrites(env)

		res, err := New().CreateComment(env.ctx, CreateCommentInput{UserID: testUID, ReviewRef: testRevID, PublishDrafts: true})
		require.NoError(t, err)
		require.Len(t, res.Deliveries, 1)
		assert.Contains(t, res.Deliveries[0].Text, "a.go:3-5")
	})

	t.Run("a draft mark replaces the published one of the same item, a cleared one removes it", func(t *testing.T) {
		env := newTestEnv(t, true)
		mark := func(id int64, item, value string, draft bool) *sync_entity.SyncObject {
			return &sync_entity.SyncObject{ID: id, UserID: testUID, Kind: sync_entity.KindReviewMark, SyncID: fmt.Sprintf("mk-%d", id),
				Payload: mustJSON(t, syncwire.ReviewMarkPayload{
					ReviewSyncID: testRevID, Round: 1, ItemID: item, ActorKind: review.ActorUser, Mark: value, Draft: draft,
				})}
		}
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(makeReviewRow(t, origin), nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, draftKinds).Return([]*sync_entity.SyncObject{
			{ID: 2, UserID: testUID, Kind: sync_entity.KindReviewActivity, SyncID: "act-1", Payload: mustJSON(t, syncwire.ReviewActivityPayload{
				ReviewSyncID: testRevID, Kind: review.ActivityCreated, Round: 1,
				Checklist: []syncwire.ReviewChecklistItemPayload{
					{ID: "1-1", Title: "补测试", State: review.ItemDone}, {ID: "1-2", Title: "写文档", State: review.ItemDone},
				},
			})},
			mark(50, "1-1", review.MarkApproved, false), mark(51, "1-1", review.MarkChanges, true),
			mark(52, "1-2", review.MarkApproved, false), mark(53, "1-2", review.MarkNone, true),
		}, nil)
		saved := expectWrites(env)
		var removed []int64
		env.obj.EXPECT().Tombstone(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, id, _, _ int64) (bool, error) { removed = append(removed, id); return true, nil }).Times(3)

		res, err := New().CreateComment(env.ctx, CreateCommentInput{UserID: testUID, ReviewRef: testRevID, PublishDrafts: true})
		require.NoError(t, err)
		require.Len(t, *saved, 1)
		assert.Equal(t, "mk-50", (*saved)[0].SyncID)
		assert.Contains(t, (*saved)[0].Payload, `"mark":"changes"`)
		assert.Equal(t, []int64{51, 53, 52}, removed)
		require.Len(t, res.Deliveries, 1)
		assert.Contains(t, res.Deliveries[0].Text, "补测试：要改")
		assert.NotContains(t, res.Deliveries[0].Text, "写文档")
	})

	t.Run("body and drafts reach each mentioned agent once and cannot be withdrawn", func(t *testing.T) {
		env := newTestEnv(t, true)
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(makeReviewRow(t, origin), nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, draftKinds).Return(draftRows(t), nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, []string{sync_entity.KindAgent}).Return([]*sync_entity.SyncObject{
			{Kind: sync_entity.KindAgent, SyncID: testAgent1}, {Kind: sync_entity.KindAgent, SyncID: testAgent2},
		}, nil)
		saved := expectWrites(env)

		res, err := New().CreateComment(env.ctx, CreateCommentInput{
			UserID: testUID, ReviewRef: testRevID, Body: "整体还行", PublishDrafts: true,
			ToAgents: []string{testAgent1, testAgent2},
		})
		require.NoError(t, err)
		assert.Equal(t, []string{
			sync_entity.KindReviewThread, sync_entity.KindReviewMark, sync_entity.KindReviewComment,
			sync_entity.KindReview, sync_entity.KindReviewActivity, // 把 testAgent2 加为审阅者
		}, savedKinds(*saved))
		comment := (*saved)[2]
		assert.Equal(t, comment.SyncID, res.SyncID)
		var cp syncwire.ReviewCommentPayload
		require.NoError(t, json.Unmarshal([]byte(comment.Payload), &cp))
		assert.Equal(t, "整体还行", cp.Body, "清单结论只进消息，不改写用户写的评论")
		var rp syncwire.ReviewPayload
		require.NoError(t, json.Unmarshal([]byte((*saved)[3].Payload), &rp))
		assert.Equal(t, review.StatusPending, rp.Status)

		require.Len(t, res.Deliveries, 2)
		assert.Equal(t, testAgent1, res.Deliveries[0].AgentSyncID)
		assert.Equal(t, testAgent2, res.Deliveries[1].AgentSyncID)
		for _, d := range res.Deliveries {
			assert.Empty(t, d.CommentID)
			assert.Contains(t, d.Text, "整体还行")
			assert.Contains(t, d.Text, "补测试：要改")
			assert.Contains(t, d.Text, "这里没处理空值")
		}
	})

	t.Run("body without any draft stays an ordinary withdrawable comment", func(t *testing.T) {
		env := newTestEnv(t, true)
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(makeReviewRow(t, origin), nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, draftKinds).Return(nil, nil)
		expectWrites(env)

		res, err := New().CreateComment(env.ctx, CreateCommentInput{
			UserID: testUID, ReviewRef: testRevID, Body: "ping", PublishDrafts: true,
		})
		require.NoError(t, err)
		require.Len(t, res.Deliveries, 1)
		assert.NotEmpty(t, res.SyncID)
		assert.Equal(t, res.SyncID, res.Deliveries[0].CommentID)
	})

	t.Run("empty body without anything to publish is refused", func(t *testing.T) {
		env := newRollbackEnv(t)
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(makeReviewRow(t, origin), nil)
		env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, draftKinds).Return(draftRows(t)[2:4], nil)

		_, err := New().CreateComment(env.ctx, CreateCommentInput{UserID: testUID, ReviewRef: testRevID, PublishDrafts: true})
		assertBizCode(t, err, code.ReviewNeedsContent)
	})

	t.Run("empty body is still refused when drafts are not requested", func(t *testing.T) {
		env := newRollbackEnv(t)
		env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
		env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(makeReviewRow(t, origin), nil)

		_, err := New().CreateComment(env.ctx, CreateCommentInput{UserID: testUID, ReviewRef: testRevID})
		assertBizCode(t, err, code.ReviewNeedsContent)
	})

	t.Run("a thread reply cannot carry drafts", func(t *testing.T) {
		env := newTestEnv(t, false)
		_, err := New().CreateComment(env.ctx, CreateCommentInput{
			UserID: testUID, ReviewRef: testRevID, ThreadSyncID: "th-public-21", Body: "ok", PublishDrafts: true,
		})
		assertBizCode(t, err, code.InvalidParameter)
	})
}

func TestReady_RefusesNothingNew(t *testing.T) {
	env := newRollbackEnv(t)
	revRow := makeReviewRow(t, syncwire.ReviewPayload{
		SourceBranch: "feat/a", BaseBranch: "main", HostKind: review.HostServer,
		Status: review.StatusChanges, HeadSHA: testSHA1,
	})
	env.state.EXPECT().LockAccountSeq(gomock.Any(), testUID).Return(nil)
	env.obj.EXPECT().FindForUpdate(gomock.Any(), testUID, testRevID).Return(revRow, nil)
	env.obj.EXPECT().ListByKinds(gomock.Any(), testUID, []string{sync_entity.KindReviewActivity}).Return(nil, nil)

	_, err := New().Ready(env.ctx, ReadyInput{
		UserID: testUID, ReviewRef: testRevID,
		HeadSHA: testSHA1, BaseSHA: testBaseSHA,
		Commits: []review.CommitInfo{{SHA: testSHA1, Subject: "same"}},
	})
	assertBizCode(t, err, code.ReviewNothingNew)
}

// 标题与提交说明的 500 上限按字符计（与共享规则 review.MaxTitleRunes、接口绑定 max=500 同一口径）：
// 200 个汉字是 600 字节，按字节数会被服务端单独拒掉。
func TestValidate_TitleAndCommitSubjectCountCharacters(t *testing.T) {
	ctx := context.Background()
	cjk := strings.Repeat("审", 200)
	require.NoError(t, validateCreateInput(ctx, CreateInput{ProjectSyncID: "proj-1", Title: cjk}))
	require.NoError(t, validateCommits(ctx, []review.CommitInfo{{SHA: testSHA1, Subject: cjk}}))
	assert.Error(t, validateCreateInput(ctx, CreateInput{ProjectSyncID: "proj-1", Title: strings.Repeat("a", 501)}))
	assert.Error(t, validateCommits(ctx, []review.CommitInfo{{SHA: testSHA1, Subject: strings.Repeat("审", 501)}}))
}

package ctl_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/agentre-hub/agentre/pkg/gitkit"
	"github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/service/ctl_svc/mock_ctl_svc"
	"github.com/agentre-hub/agentre-server/internal/service/git_repo_svc"
	"github.com/agentre-hub/agentre-server/internal/service/review_svc"
)

// 审阅是 ctl 的一类资源与一组动作（契约 C4）：执行者只做传输与映射，状态机、拒绝条件
// 全部由 review_svc / pkg/syncwire/review 决定。

// reviewAction 包一个审阅动作请求（ref 在动作里）。
func reviewAction(a *agentrewire.CtlReviewAction) *agentrewire.CtlRequest {
	return &agentrewire.CtlRequest{Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: a}}
}

type reviewHarness struct {
	*harness
	reviews *mock_ctl_svc.MockReviewWriter
	hosts   *mock_ctl_svc.MockGitHost
	attach  *mock_ctl_svc.MockAttachmentStore
}

// setupReviews 在组织面 harness 上注入审阅、宿主与附件的替身，并给名字索引一份固定的
// 关联行（项目 / Agent / 任务）。
func setupReviews(t *testing.T) *reviewHarness {
	t.Helper()
	h := setup(t)
	ctrl := gomock.NewController(t)
	rh := &reviewHarness{
		harness: h,
		reviews: mock_ctl_svc.NewMockReviewWriter(ctrl),
		hosts:   mock_ctl_svc.NewMockGitHost(ctrl),
		attach:  mock_ctl_svc.NewMockAttachmentStore(ctrl),
	}
	h.svc.reviews = rh.reviews
	h.svc.hosts = rh.hosts
	h.svc.attach = rh.attach
	h.objects.EXPECT().ListByKinds(gomock.Any(), userID, reviewNameKinds).Return(reviewNameRows(), nil).AnyTimes()
	return rh
}

func reviewNameRows() []*sync_entity.SyncObject {
	return []*sync_entity.SyncObject{
		{ID: 70, Kind: sync_entity.KindProject, SyncID: "proj-1", Payload: `{"name":"agentre"}`},
		{ID: 71, Kind: sync_entity.KindAgent, SyncID: "agent-1", Payload: `{"name":"Eva"}`},
		{ID: 72, Kind: sync_entity.KindIssue, SyncID: "issue-1", Payload: `{"title":"审阅模块","stage":"review"}`},
	}
}

const reviewSyncID = "1700000000000001"

// bizError 造出 review_svc 会返回的那种业务错误：i18n 数值码 + 本地化文案。
func bizError(bizCode int) error {
	return i18n.NewError(context.Background(), bizCode)
}

func sampleReviewView() review_svc.ReviewView {
	return review_svc.ReviewView{
		SyncID: reviewSyncID, ShortID: "00000001", ProjectSyncID: "proj-1",
		Title: "审阅模块", SourceBranch: "feat/review", BaseBranch: "main", HasCode: true,
		OriginKind: review.OriginAgent, OriginAgentSyncID: "agent-1",
		OriginConversation: "conv-origin", OriginTitle: "交付会话", OriginDeviceFingerprint: "fp-mac",
		Reviewers: []review.Reviewer{{
			Kind: review.ActorAgent, AgentSyncID: "agent-1", Conversation: "conv-reviewer",
			Verdict: review.VerdictApprove, VerdictRound: 2,
		}},
		HostKind: review.HostServer, Status: review.StatusApproved, Round: 2,
		HeadSHA: "head-sha", ApprovedHead: "head-sha", IssueSyncID: "issue-1",
		Createtime: 100, Updatetime: 200,
	}
}

func sampleDetail() *review_svc.DetailResult {
	v := sampleReviewView()
	return &review_svc.DetailResult{
		Review: v,
		Rounds: []review_svc.RoundView{{
			Round: 2, At: 150, HeadSHA: "head-sha", BaseSHA: "base-sha",
			Commits: []review.CommitInfo{{SHA: "c1", Subject: "把审阅做出来"}},
			Note:    "这一轮的说明",
			Attachments: []review_svc.AttachmentView{{
				ID: "0123456789ab", SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				Name: "截图.png", MIME: "image/png", Size: 2048, Width: 1280, Height: 720, Uploaded: true,
			}},
			Checklist: []review.ChecklistItem{{ID: "item-1", Title: "渲染 diff", State: "done"}},
		}},
		Checklist: []review.ChecklistItemView{{
			Item:   review.ChecklistItem{ID: "item-1", Title: "渲染 diff", State: "done"},
			Change: "added", EffectiveMark: "approved", KeptApproved: true,
		}},
		Activities: []review_svc.ActivityView{{
			SyncID: "act-1", ReviewSyncID: reviewSyncID, Kind: review.ActivitySubmitted,
			ActorKind: review.ActorAgent, ActorAgentSyncID: "agent-1", At: 160, Round: 2,
			Verdict: review.VerdictChanges, CommentCount: 1, ToAgentSyncID: "agent-1",
		}},
		PlainComments: []review_svc.CommentView{{
			SyncID: "comment-plain", ReviewSyncID: reviewSyncID, ActorKind: review.ActorUser,
			Body: "整体没问题", Createtime: 170,
		}},
		Threads: []review_svc.ThreadView{{
			SyncID: "thread-1", ReviewSyncID: reviewSyncID, Round: 2, Anchor: review.AnchorFileLine,
			Path: "a.go", Side: review.SideSource, StartLine: 3, EndLine: 4, Snippet: "old code",
			Createtime: 180, Updatetime: 190,
			Comments: []review_svc.CommentView{{
				SyncID: "comment-1", ReviewSyncID: reviewSyncID, ThreadSyncID: "thread-1",
				ActorKind: review.ActorAgent, ActorAgentSyncID: "agent-1", Body: "这里要改", Createtime: 185,
			}},
		}},
	}
}

// expectResultGet 给动作结束后的详情读取（以及动作前的预读）准备返回。
func expectResultGet(rh *reviewHarness, times int) {
	rh.reviews.EXPECT().Get(gomock.Any(), userID, gomock.Any()).Return(sampleDetail(), nil).Times(times)
}

// expectHostedRound 准备托管仓库的分支头与提交列表。
func expectHostedRound(rh *reviewHarness, source, base, head, baseSHA string, commits []gitkit.Commit) {
	rh.hosts.EXPECT().Heads(gomock.Any(), userID, "proj-1").Return(&git_repo_svc.HeadsResult{
		Heads:       []gitkit.Head{{Name: base, SHA: baseSHA}, {Name: source, SHA: head}},
		DefaultBase: base,
	}, nil)
	rh.hosts.EXPECT().Range(gomock.Any(), userID, "proj-1", base, head, false).Return(&git_repo_svc.RangeResult{
		Head: head, BaseSHA: baseSHA, Commits: commits,
	}, nil)
}

// ── list / get ──────────────────────────────────────────────────────────────

func TestListReviews_GivenReviewKind_ThenServedAsCtlResources(t *testing.T) {
	rh := setupReviews(t)
	rh.reviews.EXPECT().List(gomock.Any(), gomock.Any()).Return(&review_svc.ListResult{}, nil)
	resp, err := rh.do(t, fromAgentred, list(agentrewire.CtlKind_CTL_KIND_REVIEW), false)
	require.NoError(t, err)
	assert.Empty(t, resp.GetList().GetItems())
}

func TestReviewAction_GivenClose_ThenDispatchedInsteadOfRejected(t *testing.T) {
	rh := setupReviews(t)
	rh.reviews.EXPECT().Close(gomock.Any(), userID, "review-1").Return(&review_svc.MutationResult{SyncID: reviewSyncID}, nil)
	expectResultGet(rh, 1)
	_, err := rh.do(t, fromAgentred, reviewAction(&agentrewire.CtlReviewAction{
		Ref:    "review-1",
		Action: &agentrewire.CtlReviewAction_Close{Close: &agentrewire.CtlReviewCloseAction{}},
	}), false)
	require.NoError(t, err)
}

func TestListReviews_GivenProjectAndStatus_ThenFiltersGoToTheServiceAndNamesAreFilled(t *testing.T) {
	rh := setupReviews(t)
	rh.reviews.EXPECT().List(gomock.Any(), review_svc.ListQuery{
		UserID: userID, Status: "pending", ProjectSyncID: "proj-1",
	}).Return(&review_svc.ListResult{Items: []review_svc.ReviewView{sampleReviewView()}}, nil)

	resp, err := rh.do(t, fromAgentred, &agentrewire.CtlRequest{Op: &agentrewire.CtlRequest_List{
		List: &agentrewire.CtlListRequest{
			Kind: agentrewire.CtlKind_CTL_KIND_REVIEW, Project: "proj-1", Status: "pending",
		},
	}}, false)
	require.NoError(t, err)
	items := resp.GetList().GetItems()
	require.Len(t, items, 1)
	rv := items[0].GetReview()
	require.NotNil(t, rv)
	assert.Equal(t, reviewSyncID, rv.GetId())
	assert.Equal(t, "00000001", rv.GetShortId())
	assert.Equal(t, "审阅模块", rv.GetTitle())
	assert.Equal(t, "agentre", rv.GetProject().GetName())
	assert.Equal(t, "approved", rv.GetStatus())
	assert.Equal(t, int32(2), rv.GetRound())
	assert.Equal(t, review.HostServer, rv.GetHost().GetKind())
	// 有来源会话就显示为 session（契约 C5 的 UI 规则）。
	assert.Equal(t, review.OriginSession, rv.GetOrigin().GetKind())
	assert.Equal(t, "Eva", rv.GetOrigin().GetAgentName())
	require.Len(t, rv.GetReviewers(), 1)
	assert.Equal(t, "Eva", rv.GetReviewers()[0].GetAgentName())
	assert.Equal(t, review.VerdictApprove, rv.GetReviewers()[0].GetVerdict())
	// 列表视图不带轮次与对话串。
	assert.Empty(t, rv.GetRounds())
	assert.Empty(t, rv.GetThreads())
}

func TestGetReview_GivenRef_ThenFullViewIsMapped(t *testing.T) {
	rh := setupReviews(t)
	rh.reviews.EXPECT().Get(gomock.Any(), userID, "00000001").Return(sampleDetail(), nil)

	resp, err := rh.do(t, fromAgentred, &agentrewire.CtlRequest{Op: &agentrewire.CtlRequest_Get{
		Get: &agentrewire.CtlGetRequest{Kind: agentrewire.CtlKind_CTL_KIND_REVIEW, Ref: "00000001"},
	}}, false)
	require.NoError(t, err)
	rv := resp.GetGet().GetResource().GetReview()
	require.NotNil(t, rv)

	require.Len(t, rv.GetRounds(), 1)
	rd := rv.GetRounds()[0]
	assert.Equal(t, int32(2), rd.GetRound())
	assert.Equal(t, "head-sha", rd.GetHeadSha())
	assert.Equal(t, "base-sha", rd.GetBaseSha())
	require.Len(t, rd.GetCommits(), 1)
	assert.Equal(t, "把审阅做出来", rd.GetCommits()[0].GetSubject())
	assert.Equal(t, "这一轮的说明", rd.GetNote())
	require.Len(t, rd.GetAttachments(), 1)
	assert.Equal(t, "截图.png", rd.GetAttachments()[0].GetName())
	assert.Equal(t, int32(1280), rd.GetAttachments()[0].GetWidth())
	// 当前轮的完成清单带本轮变化与生效标记。
	require.Len(t, rd.GetChecklist(), 1)
	assert.Equal(t, "added", rd.GetChecklist()[0].GetChange())
	assert.Equal(t, "approved", rd.GetChecklist()[0].GetMark())
	assert.True(t, rd.GetChecklist()[0].GetKeptApproved())

	require.Len(t, rv.GetActivities(), 1)
	assert.Equal(t, review.VerdictChanges, rv.GetActivities()[0].GetVerdict())
	assert.Equal(t, "Eva", rv.GetActivities()[0].GetToAgentName())

	require.Len(t, rv.GetThreads(), 1)
	th := rv.GetThreads()[0]
	assert.Equal(t, "a.go", th.GetPath())
	assert.Equal(t, review.SideSource, th.GetSide())
	assert.Equal(t, int32(3), th.GetStartLine())
	assert.Equal(t, "old code", th.GetSnippet())
	require.Len(t, th.GetComments(), 1)
	assert.Equal(t, "这里要改", th.GetComments()[0].GetBody())
	assert.Equal(t, "Eva", th.GetComments()[0].GetActorName())

	require.Len(t, rv.GetComments(), 1)
	assert.Equal(t, "整体没问题", rv.GetComments()[0].GetBody())

	require.NotNil(t, rv.GetIssue())
	assert.Equal(t, "审阅模块", rv.GetIssue().GetTitle())
	assert.Equal(t, review.StageReview, rv.GetIssue().GetStage())
}

func TestListReviews_GivenChatOnlyPAT_ThenForbidden(t *testing.T) {
	rh := setupReviews(t)
	getOne := &agentrewire.CtlRequest{Op: &agentrewire.CtlRequest_Get{
		Get: &agentrewire.CtlGetRequest{Kind: agentrewire.CtlKind_CTL_KIND_REVIEW, Ref: "00000001"},
	}}
	for _, req := range []*agentrewire.CtlRequest{list(agentrewire.CtlKind_CTL_KIND_REVIEW), getOne} {
		_, err := rh.do(t, patCaller("chat"), req, false)
		require.Error(t, err)
		assert.Equal(t, 403, statusOf(t, err))
		assert.Equal(t, "token lacks scope read", err.Error())
	}
}

func TestCreateReview_GivenUnexpectedStorageError_ThenItIsNotDressedUpAsARefusal(t *testing.T) {
	rh := setupReviews(t)
	rh.hosts.EXPECT().List(gomock.Any(), userID).Return(nil, nil)
	rh.reviews.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil, errors.New("db is down"))

	_, err := rh.do(t, fromAgentred, createReviewRequest(&agentrewire.CtlReview{
		Project: &agentrewire.CtlReviewProject{Id: "proj-1"},
		Title:   "审阅模块",
	}), false)
	require.Error(t, err)
	var ce *Error
	assert.False(t, errors.As(err, &ce), "内部故障不能变成一次业务拒绝")
}

func TestGetReview_GivenNoRef_ThenBadRequest(t *testing.T) {
	rh := setupReviews(t)
	_, err := rh.do(t, fromAgentred, &agentrewire.CtlRequest{Op: &agentrewire.CtlRequest_Get{
		Get: &agentrewire.CtlGetRequest{Kind: agentrewire.CtlKind_CTL_KIND_REVIEW},
	}}, false)
	require.Error(t, err)
	assert.Equal(t, 400, statusOf(t, err))
}

// ── create ──────────────────────────────────────────────────────────────────

func createReviewRequest(rv *agentrewire.CtlReview) *agentrewire.CtlRequest {
	return reviewAction(&agentrewire.CtlReviewAction{
		Action: &agentrewire.CtlReviewAction_Create{Create: &agentrewire.CtlReviewCreateAction{Review: rv}},
	})
}

func TestCreateReview_GivenHostedProject_ThenHostDataComesFromTheHostedRepo(t *testing.T) {
	rh := setupReviews(t)
	rh.hosts.EXPECT().List(gomock.Any(), userID).Return([]git_repo_svc.RepoView{
		{ProjectSyncID: "proj-1", Enabled: true},
	}, nil)
	expectHostedRound(rh, "feat/review", "main", "head-sha", "base-sha",
		[]gitkit.Commit{{SHA: "c1", Subject: "把审阅做出来"}})
	rh.reviews.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ any, in review_svc.CreateInput) (*review_svc.MutationResult, error) {
			assert.Equal(t, review.HostServer, in.HostKind)
			assert.Equal(t, "head-sha", in.HeadSHA)
			assert.Equal(t, "base-sha", in.BaseSHA)
			assert.Equal(t, "main", in.BaseBranch)
			require.Len(t, in.Commits, 1)
			assert.Equal(t, "c1", in.Commits[0].SHA)
			assert.Equal(t, "这一轮的说明", in.Note)
			assert.Equal(t, review.ActorAgent, in.OriginKind)
			require.Len(t, in.Reviewers, 1)
			assert.Equal(t, "agent-1", in.Reviewers[0].AgentSyncID)
			assert.Equal(t, "issue-1", in.IssueSyncID)
			require.Len(t, in.Attachments, 1)
			assert.Equal(t, "截图.png", in.Attachments[0].Name)
			return &review_svc.MutationResult{
				SyncID: reviewSyncID,
				Deliveries: []review_svc.Delivery{{
					Role: review_svc.DeliveryRoleReviewer, Conversation: "conv-reviewer",
					DeviceFingerprint: "fp-mac", AgentSyncID: "agent-1",
					ProjectSyncID: "proj-1", Text: "请审阅", CommentID: "comment-1",
				}},
			}, nil
		})
	expectResultGet(rh, 1)

	resp, err := rh.do(t, fromAgentred, createReviewRequest(&agentrewire.CtlReview{
		Project:      &agentrewire.CtlReviewProject{Id: "proj-1"},
		Title:        "审阅模块",
		SourceBranch: "feat/review",
		BaseBranch:   "",
		Origin: &agentrewire.CtlReviewOrigin{
			Kind: review.OriginAgent, AgentSyncId: "agent-1", Conversation: "conv-origin",
		},
		Reviewers: []*agentrewire.CtlReviewReviewer{{Kind: review.ActorAgent, AgentSyncId: "agent-1"}},
		Issue:     &agentrewire.CtlReviewIssue{Id: "issue-1"},
		Rounds: []*agentrewire.CtlReviewRound{{
			Note:        "这一轮的说明",
			Attachments: []*agentrewire.CtlAttachment{{Sha256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", Name: "截图.png"}},
		}},
	}), false)
	require.NoError(t, err)
	res := resp.GetReviewAction()
	require.Nil(t, res.GetRefusal())
	assert.Equal(t, reviewSyncID, res.GetReview().GetId())
	require.Len(t, res.GetDeliveries(), 1)
	assert.Equal(t, "请审阅", res.GetDeliveries()[0].GetText())
	assert.Equal(t, "agent-1", res.GetDeliveries()[0].GetAgentSyncId())
}

func TestCreateReview_GivenHostedProjectAndUnknownSourceBranch_ThenRefusedWithGitCode(t *testing.T) {
	rh := setupReviews(t)
	rh.hosts.EXPECT().List(gomock.Any(), userID).Return([]git_repo_svc.RepoView{
		{ProjectSyncID: "proj-1", Enabled: true},
	}, nil)
	rh.hosts.EXPECT().Heads(gomock.Any(), userID, "proj-1").Return(&git_repo_svc.HeadsResult{
		Heads: []gitkit.Head{{Name: "main", SHA: "base-sha"}}, DefaultBase: "main",
	}, nil)

	resp, err := rh.do(t, fromAgentred, createReviewRequest(&agentrewire.CtlReview{
		Project:      &agentrewire.CtlReviewProject{Id: "proj-1"},
		Title:        "审阅模块",
		SourceBranch: "feat/review",
		BaseBranch:   "main",
	}), false)
	require.NoError(t, err)
	refusal := resp.GetReviewAction().GetRefusal()
	require.NotNil(t, refusal)
	assert.Equal(t, gitkit.ErrCodeRefNotFound, refusal.GetCode())
	assert.Contains(t, refusal.GetDetail(), "feat/review")
}

func TestCreateReview_GivenMachineHost_ThenCarriedHostDataIsUsed(t *testing.T) {
	rh := setupReviews(t)
	rh.hosts.EXPECT().List(gomock.Any(), userID).Return(nil, nil)
	rh.reviews.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ any, in review_svc.CreateInput) (*review_svc.MutationResult, error) {
			assert.Equal(t, review.HostMachine, in.HostKind)
			assert.Equal(t, "fp-mac", in.HostDeviceFingerprint)
			assert.Equal(t, "/srv/agentre", in.HostPath)
			assert.Equal(t, "head-sha", in.HeadSHA)
			assert.Equal(t, "base-sha", in.BaseSHA)
			require.Len(t, in.Commits, 1)
			return &review_svc.MutationResult{SyncID: reviewSyncID}, nil
		})
	expectResultGet(rh, 1)

	resp, err := rh.do(t, fromAgentred, createReviewRequest(&agentrewire.CtlReview{
		Project:      &agentrewire.CtlReviewProject{Id: "proj-1"},
		Title:        "审阅模块",
		SourceBranch: "feat/review",
		BaseBranch:   "main",
		HeadSha:      "head-sha",
		Host:         &agentrewire.CtlReviewHost{Kind: review.HostMachine, DeviceFingerprint: "fp-mac", Path: "/srv/agentre"},
		Rounds: []*agentrewire.CtlReviewRound{{
			BaseSha: "base-sha",
			Commits: []*agentrewire.CtlReviewCommit{{Sha: "c1", Subject: "把审阅做出来"}},
		}},
	}), false)
	require.NoError(t, err)
	assert.Nil(t, resp.GetReviewAction().GetRefusal())
}

func TestCreateReview_GivenMachineHostWithoutHostData_ThenNeedsHostNamingTheMissingFields(t *testing.T) {
	rh := setupReviews(t)
	rh.hosts.EXPECT().List(gomock.Any(), userID).Return(nil, nil)

	resp, err := rh.do(t, fromAgentred, createReviewRequest(&agentrewire.CtlReview{
		Project:      &agentrewire.CtlReviewProject{Id: "proj-1"},
		Title:        "审阅模块",
		SourceBranch: "feat/review",
		BaseBranch:   "main",
		Host:         &agentrewire.CtlReviewHost{Kind: review.HostMachine, DeviceFingerprint: "fp-mac", Path: "/srv/agentre"},
	}), false)
	require.NoError(t, err)
	refusal := resp.GetReviewAction().GetRefusal()
	require.NotNil(t, refusal)
	assert.Equal(t, refusalNeedsHost, refusal.GetCode())
	assert.Contains(t, refusal.GetDetail(), "head_sha")
	assert.Contains(t, refusal.GetDetail(), "commits")
	assert.Equal(t, "fp-mac", refusal.GetHostFingerprint())
	assert.Equal(t, "/srv/agentre", refusal.GetHostPath())
}

func TestCreateReview_GivenHostedProjectWithoutCode_ThenNoHostIsRecorded(t *testing.T) {
	rh := setupReviews(t)
	rh.hosts.EXPECT().List(gomock.Any(), userID).Return([]git_repo_svc.RepoView{
		{ProjectSyncID: "proj-1", Enabled: true},
	}, nil)
	rh.reviews.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ any, in review_svc.CreateInput) (*review_svc.MutationResult, error) {
			// 没有代码的审阅没有宿主：托管项目也一样，否则 review_svc 会按「无代码却有宿主」拒绝。
			assert.Equal(t, review.HostNone, in.HostKind)
			assert.Empty(t, in.HeadSHA)
			assert.Equal(t, "一份文档交付", in.Note)
			return &review_svc.MutationResult{SyncID: reviewSyncID}, nil
		})
	expectResultGet(rh, 1)

	resp, err := rh.do(t, fromAgentred, createReviewRequest(&agentrewire.CtlReview{
		Project: &agentrewire.CtlReviewProject{Id: "proj-1"},
		Title:   "审阅模块",
		Rounds:  []*agentrewire.CtlReviewRound{{Note: "一份文档交付"}},
	}), false)
	require.NoError(t, err)
	assert.Nil(t, resp.GetReviewAction().GetRefusal())
}

func TestCreateReview_GivenRuleRefusal_ThenStableReviewCode(t *testing.T) {
	rh := setupReviews(t)
	rh.hosts.EXPECT().List(gomock.Any(), userID).Return(nil, nil)
	rh.reviews.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil, bizError(code.ReviewNothingToReview))

	resp, err := rh.do(t, fromAgentred, createReviewRequest(&agentrewire.CtlReview{
		Project: &agentrewire.CtlReviewProject{Id: "proj-1"},
		Title:   "审阅模块",
	}), false)
	require.NoError(t, err)
	refusal := resp.GetReviewAction().GetRefusal()
	require.NotNil(t, refusal)
	assert.Equal(t, review.ErrNothingToReview.Code, refusal.GetCode())
	assert.NotEmpty(t, refusal.GetDetail())
}

// ── ready ───────────────────────────────────────────────────────────────────

func readyReviewRequest(ref string, act *agentrewire.CtlReviewReadyAction) *agentrewire.CtlRequest {
	return reviewAction(&agentrewire.CtlReviewAction{
		Ref: ref, Action: &agentrewire.CtlReviewAction_Ready{Ready: act},
	})
}

func TestReadyReview_GivenHostedReview_ThenNewHeadComesFromTheHostedRepo(t *testing.T) {
	rh := setupReviews(t)
	expectResultGet(rh, 2)
	expectHostedRound(rh, "feat/review", "main", "head-2", "base-sha",
		[]gitkit.Commit{{SHA: "c2", Subject: "改完"}})
	rh.reviews.EXPECT().Ready(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ any, in review_svc.ReadyInput) (*review_svc.MutationResult, error) {
			assert.Equal(t, reviewSyncID, in.ReviewRef)
			assert.Equal(t, "head-2", in.HeadSHA)
			assert.Equal(t, "base-sha", in.BaseSHA)
			require.Len(t, in.Commits, 1)
			assert.Equal(t, "又改了一版", in.Note)
			assert.True(t, in.ChecklistSet)
			return &review_svc.MutationResult{SyncID: reviewSyncID}, nil
		})

	resp, err := rh.do(t, fromAgentred, readyReviewRequest("00000001", &agentrewire.CtlReviewReadyAction{
		Note:         "又改了一版",
		Checklist:    []*agentrewire.CtlReviewChecklistItem{{Id: "item-1", Title: "渲染 diff", State: "done"}},
		ChecklistSet: true,
	}), false)
	require.NoError(t, err)
	assert.Nil(t, resp.GetReviewAction().GetRefusal())
}

func TestReadyReview_GivenMachineHostWithNewHeadButNoCommits_ThenNeedsHost(t *testing.T) {
	rh := setupReviews(t)
	detail := sampleDetail()
	detail.Review.HostKind = review.HostMachine
	detail.Review.HostDeviceFingerprint = "fp-mac"
	detail.Review.HostPath = "/srv/agentre"
	rh.reviews.EXPECT().Get(gomock.Any(), userID, "00000001").Return(detail, nil)
	// 拒绝时带上当前视图（按解析后的同步标识再读一次）。
	rh.reviews.EXPECT().Get(gomock.Any(), userID, reviewSyncID).Return(detail, nil).AnyTimes()

	resp, err := rh.do(t, fromAgentred, readyReviewRequest("00000001", &agentrewire.CtlReviewReadyAction{
		HeadSha: "head-2",
	}), false)
	require.NoError(t, err)
	refusal := resp.GetReviewAction().GetRefusal()
	require.NotNil(t, refusal)
	assert.Equal(t, refusalNeedsHost, refusal.GetCode())
	assert.Equal(t, "fp-mac", refusal.GetHostFingerprint())
	assert.Equal(t, "/srv/agentre", refusal.GetHostPath())
	assert.Contains(t, refusal.GetDetail(), "base_sha")
}

// 没带 head 时 server 分不清「只改了交付物」和「源分支有新提交没带上」：一律让调用方去读宿主，
// 否则新提交会悄悄漏在这一轮之外。
func TestReadyReview_GivenMachineHostWithoutHead_ThenNeedsHostInsteadOfARoundWithoutTheNewCode(t *testing.T) {
	rh := setupReviews(t)
	detail := sampleDetail()
	detail.Review.HostKind = review.HostMachine
	detail.Review.HostDeviceFingerprint = "fp-mac"
	detail.Review.HostPath = "/srv/agentre"
	rh.reviews.EXPECT().Get(gomock.Any(), userID, gomock.Any()).Return(detail, nil).AnyTimes()
	// Ready 没有期望：不能先把这一轮记下来。

	resp, err := rh.do(t, fromAgentred, readyReviewRequest("00000001", &agentrewire.CtlReviewReadyAction{
		Note: "改完了",
	}), false)
	require.NoError(t, err)
	refusal := resp.GetReviewAction().GetRefusal()
	require.NotNil(t, refusal)
	assert.Equal(t, refusalNeedsHost, refusal.GetCode())
	assert.Equal(t, "fp-mac", refusal.GetHostFingerprint())
	assert.Equal(t, "/srv/agentre", refusal.GetHostPath())
	assert.Contains(t, refusal.GetDetail(), "head_sha")
}

// ── submit / close / reopen / 评论 / 标记 / 绑定会话 ──────────────────────────

func TestSubmitReview_ThenVerdictViewedRoundAndDeliveriesArePassedThrough(t *testing.T) {
	rh := setupReviews(t)
	rh.reviews.EXPECT().Submit(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ any, in review_svc.SubmitInput) (*review_svc.MutationResult, error) {
			assert.Equal(t, "00000001", in.ReviewRef)
			assert.Equal(t, review.VerdictChanges, in.Verdict)
			assert.Equal(t, "整体要改", in.Summary)
			assert.Equal(t, 2, in.ViewedRound)
			assert.Equal(t, "agent-1", in.FixAgentSyncID)
			return &review_svc.MutationResult{
				SyncID: reviewSyncID,
				Deliveries: []review_svc.Delivery{{
					Role: review_svc.DeliveryRoleOrigin, Conversation: "conv-origin",
					DeviceFingerprint: "fp-mac", ProjectSyncID: "proj-1", Text: "请修改",
				}},
			}, nil
		})
	expectResultGet(rh, 1)

	resp, err := rh.do(t, fromAgentred, reviewAction(&agentrewire.CtlReviewAction{
		Ref: "00000001",
		Action: &agentrewire.CtlReviewAction_Submit{Submit: &agentrewire.CtlReviewSubmitAction{
			Verdict: review.VerdictChanges, Summary: "整体要改", FixAgent: "agent-1", ViewedRound: 2,
		}},
	}), false)
	require.NoError(t, err)
	res := resp.GetReviewAction()
	assert.Nil(t, res.GetRefusal())
	require.Len(t, res.GetDeliveries(), 1)
	assert.Equal(t, "请修改", res.GetDeliveries()[0].GetText())
}

func TestSubmitReview_GivenMarksBlockApproval_ThenStableRefusalCode(t *testing.T) {
	rh := setupReviews(t)
	rh.reviews.EXPECT().Submit(gomock.Any(), gomock.Any()).Return(nil, bizError(code.ReviewMarksNotApproved))
	rh.reviews.EXPECT().Get(gomock.Any(), userID, gomock.Any()).Return(sampleDetail(), nil).AnyTimes()

	resp, err := rh.do(t, fromAgentred, reviewAction(&agentrewire.CtlReviewAction{
		Ref: "00000001",
		Action: &agentrewire.CtlReviewAction_Submit{Submit: &agentrewire.CtlReviewSubmitAction{
			Verdict: review.VerdictApprove,
		}},
	}), false)
	require.NoError(t, err)
	refusal := resp.GetReviewAction().GetRefusal()
	require.NotNil(t, refusal)
	assert.Equal(t, review.ErrMarksNotApproved.Code, refusal.GetCode())
	// 拒绝时也带上当前视图，agrctl 能同时打印原因与状态。
	assert.NotNil(t, resp.GetReviewAction().GetReview())
}

func TestReviewActions_GivenSimpleTransitions_ThenMappedToTheService(t *testing.T) {
	cases := []struct {
		name   string
		action *agentrewire.CtlReviewAction
		expect func(rh *reviewHarness)
		gets   int // 动作前解析 + 动作后取结果共读几次详情（0 = 1）
	}{
		{
			name: "close",
			action: &agentrewire.CtlReviewAction{Ref: "00000001",
				Action: &agentrewire.CtlReviewAction_Close{Close: &agentrewire.CtlReviewCloseAction{}}},
			expect: func(rh *reviewHarness) {
				rh.reviews.EXPECT().Close(gomock.Any(), userID, "00000001").
					Return(&review_svc.MutationResult{SyncID: reviewSyncID}, nil)
			},
		},
		{
			name: "reopen",
			action: &agentrewire.CtlReviewAction{Ref: "00000001",
				Action: &agentrewire.CtlReviewAction_Reopen{Reopen: &agentrewire.CtlReviewReopenAction{}}},
			expect: func(rh *reviewHarness) {
				rh.reviews.EXPECT().Reopen(gomock.Any(), userID, "00000001").
					Return(&review_svc.MutationResult{SyncID: reviewSyncID}, nil)
			},
		},
		{
			name: "open_thread",
			action: &agentrewire.CtlReviewAction{Ref: "00000001",
				Action: &agentrewire.CtlReviewAction_OpenThread{OpenThread: &agentrewire.CtlReviewOpenThreadAction{
					Anchor: review.AnchorCode, Path: "a.go", Side: review.SideSource,
					StartLine: 3, EndLine: 4, Body: "这里要改", Snippet: "old code",
					Attachments: []*agentrewire.CtlAttachment{{Sha256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", Name: "a.png"}},
				}}},
			expect: func(rh *reviewHarness) {
				rh.reviews.EXPECT().CreateThread(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ any, in review_svc.CreateThreadInput) (*review_svc.ThreadMutationResult, error) {
						assert.Equal(t, "00000001", in.ReviewRef)
						assert.Equal(t, review.AnchorCode, in.Anchor)
						assert.Equal(t, "a.go", in.Path)
						assert.Equal(t, 3, in.StartLine)
						assert.Equal(t, "old code", in.Snippet)
						assert.Equal(t, 0, in.Round) // 0 = 当前轮
						require.Len(t, in.Attachments, 1)
						return &review_svc.ThreadMutationResult{SyncID: "thread-1", CommentSyncID: "comment-1"}, nil
					})
			},
		},
		{
			name: "reply",
			action: &agentrewire.CtlReviewAction{Ref: "00000001",
				Action: &agentrewire.CtlReviewAction_Reply{Reply: &agentrewire.CtlReviewReplyAction{
					Thread: "thread-1", Body: "已经改了",
				}}},
			expect: func(rh *reviewHarness) {
				rh.reviews.EXPECT().CreateComment(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ any, in review_svc.CreateCommentInput) (*review_svc.CommentMutationResult, error) {
						assert.Equal(t, "thread-1", in.ThreadSyncID)
						assert.Equal(t, "已经改了", in.Body)
						return &review_svc.CommentMutationResult{SyncID: "comment-2"}, nil
					})
			},
			gets: 2,
		},
		{
			name: "comment",
			action: &agentrewire.CtlReviewAction{Ref: "00000001",
				Action: &agentrewire.CtlReviewAction_Comment{Comment: &agentrewire.CtlReviewCommentAction{
					Body: "整体没问题",
				}}},
			expect: func(rh *reviewHarness) {
				rh.reviews.EXPECT().CreateComment(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ any, in review_svc.CreateCommentInput) (*review_svc.CommentMutationResult, error) {
						assert.Empty(t, in.ThreadSyncID)
						assert.Equal(t, "整体没问题", in.Body)
						return &review_svc.CommentMutationResult{SyncID: "comment-3"}, nil
					})
			},
		},
		{
			name: "resolve",
			action: &agentrewire.CtlReviewAction{Ref: "00000001",
				Action: &agentrewire.CtlReviewAction_Resolve{Resolve: &agentrewire.CtlReviewResolveAction{
					Thread: "thread-1", Resolved: true,
				}}},
			expect: func(rh *reviewHarness) {
				rh.reviews.EXPECT().UpdateThread(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ any, in review_svc.UpdateThreadInput) (*review_svc.ThreadMutationResult, error) {
						assert.Equal(t, "thread-1", in.ThreadSyncID)
						require.NotNil(t, in.Resolved)
						assert.True(t, *in.Resolved)
						assert.Nil(t, in.Body)
						return &review_svc.ThreadMutationResult{SyncID: "thread-1"}, nil
					})
			},
			gets: 2,
		},
		{
			name: "mark",
			action: &agentrewire.CtlReviewAction{Ref: "00000001",
				Action: &agentrewire.CtlReviewAction_Mark{Mark: &agentrewire.CtlReviewMarkAction{
					Item: "item-1", Mark: "changes",
				}}},
			expect: func(rh *reviewHarness) {
				rh.reviews.EXPECT().SetMark(gomock.Any(), review_svc.SetMarkInput{
					UserID: userID, ReviewRef: "00000001", ItemID: "item-1", Mark: "changes",
				}).Return(&review_svc.MutationResult{SyncID: reviewSyncID}, nil)
			},
		},
		{
			name: "link_conversation",
			action: &agentrewire.CtlReviewAction{Ref: "00000001",
				Action: &agentrewire.CtlReviewAction_LinkConversation{LinkConversation: &agentrewire.CtlReviewLinkConversationAction{
					Role: review_svc.DeliveryRoleReviewer, AgentSyncId: "agent-1",
					Conversation: "conv-new", DeviceFingerprint: "fp-mac",
				}}},
			expect: func(rh *reviewHarness) {
				rh.reviews.EXPECT().Patch(gomock.Any(), review_svc.PatchInput{
					UserID: userID, ReviewRef: "00000001", Role: review_svc.DeliveryRoleReviewer,
					AgentSyncID: "agent-1", Conversation: "conv-new", DeviceFingerprint: "fp-mac",
				}).Return(&review_svc.MutationResult{SyncID: reviewSyncID}, nil)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rh := setupReviews(t)
			tc.expect(rh)
			gets := tc.gets
			if gets == 0 {
				gets = 1
			}
			expectResultGet(rh, gets)

			resp, err := rh.do(t, fromAgentred, reviewAction(tc.action), false)
			require.NoError(t, err)
			res := resp.GetReviewAction()
			assert.Nil(t, res.GetRefusal())
			assert.Equal(t, reviewSyncID, res.GetReview().GetId())
		})
	}
}

func TestReviewActions_GivenShortThreadID_ThenResolvedWithinThisReview(t *testing.T) {
	const (
		fullID    = "01M9WB7Z9T8HR55CJVF3F3AH3S"
		otherFull = "01M9WB7Z9T8HR55CJVF3F3ZZZZ"
		shortID   = "F3F3AH3S"
	)
	threadDetail := func(ids ...string) *review_svc.DetailResult {
		d := sampleDetail()
		d.Threads = make([]review_svc.ThreadView, 0, len(ids))
		for _, id := range ids {
			d.Threads = append(d.Threads, review_svc.ThreadView{SyncID: id, ReviewSyncID: reviewSyncID, Round: 2, Anchor: review.AnchorFileLine, Path: "a.go"})
		}
		return d
	}

	t.Run("reply and resolve resolve a unique 8-character suffix to the full thread id", func(t *testing.T) {
		rh := setupReviews(t)
		rh.reviews.EXPECT().Get(gomock.Any(), userID, "00000001").Return(threadDetail(fullID, otherFull), nil).Times(2)
		rh.reviews.EXPECT().CreateComment(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ any, in review_svc.CreateCommentInput) (*review_svc.CommentMutationResult, error) {
				assert.Equal(t, fullID, in.ThreadSyncID)
				assert.Equal(t, "已修改", in.Body)
				return &review_svc.CommentMutationResult{SyncID: "comment-2"}, nil
			})
		resp, err := rh.do(t, fromAgentred, reviewAction(&agentrewire.CtlReviewAction{
			Ref: "00000001",
			Action: &agentrewire.CtlReviewAction_Reply{Reply: &agentrewire.CtlReviewReplyAction{
				Thread: shortID, Body: "已修改",
			}},
		}), false)
		require.NoError(t, err)
		assert.Nil(t, resp.GetReviewAction().GetRefusal())
	})

	t.Run("resolve resolves a unique suffix", func(t *testing.T) {
		rh := setupReviews(t)
		rh.reviews.EXPECT().Get(gomock.Any(), userID, "00000001").Return(threadDetail(fullID, otherFull), nil).Times(2)
		rh.reviews.EXPECT().UpdateThread(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ any, in review_svc.UpdateThreadInput) (*review_svc.ThreadMutationResult, error) {
				assert.Equal(t, fullID, in.ThreadSyncID)
				require.NotNil(t, in.Resolved)
				assert.True(t, *in.Resolved)
				return &review_svc.ThreadMutationResult{SyncID: fullID}, nil
			})
		resp, err := rh.do(t, fromAgentred, reviewAction(&agentrewire.CtlReviewAction{
			Ref: "00000001",
			Action: &agentrewire.CtlReviewAction_Resolve{Resolve: &agentrewire.CtlReviewResolveAction{
				Thread: shortID, Resolved: true,
			}},
		}), false)
		require.NoError(t, err)
		assert.Nil(t, resp.GetReviewAction().GetRefusal())
	})

	t.Run("ambiguous suffix is refused with a clear thread reason and no write", func(t *testing.T) {
		amb := "02M9WB7Z9T8HR55CJVF3F3AH3S"
		for _, act := range []*agentrewire.CtlReviewAction{
			{Ref: "00000001", Action: &agentrewire.CtlReviewAction_Reply{Reply: &agentrewire.CtlReviewReplyAction{Thread: shortID, Body: "hi"}}},
			{Ref: "00000001", Action: &agentrewire.CtlReviewAction_Resolve{Resolve: &agentrewire.CtlReviewResolveAction{Thread: shortID, Resolved: true}}},
		} {
			rh := setupReviews(t)
			rh.reviews.EXPECT().Get(gomock.Any(), userID, "00000001").Return(threadDetail(fullID, amb), nil).AnyTimes()
			resp, err := rh.do(t, fromAgentred, reviewAction(act), false)
			require.NoError(t, err)
			refusal := resp.GetReviewAction().GetRefusal()
			require.NotNil(t, refusal)
			assert.Equal(t, review.ErrAmbiguousID.Code, refusal.GetCode())
			assert.Contains(t, refusal.GetDetail(), "thread")
			assert.Contains(t, refusal.GetDetail(), "multiple")
			assert.NotNil(t, resp.GetReviewAction().GetReview(), "refusal still carries the current view")
		}
	})

	t.Run("unknown thread keeps the service not-found refusal", func(t *testing.T) {
		rh := setupReviews(t)
		rh.reviews.EXPECT().Get(gomock.Any(), userID, "00000001").Return(threadDetail(fullID), nil).AnyTimes()
		rh.reviews.EXPECT().CreateComment(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ any, in review_svc.CreateCommentInput) (*review_svc.CommentMutationResult, error) {
				assert.Equal(t, "ZZZZZZZZ", in.ThreadSyncID)
				return nil, bizError(code.ReviewNotFound)
			})
		resp, err := rh.do(t, fromAgentred, reviewAction(&agentrewire.CtlReviewAction{
			Ref: "00000001",
			Action: &agentrewire.CtlReviewAction_Reply{Reply: &agentrewire.CtlReviewReplyAction{
				Thread: "ZZZZZZZZ", Body: "hi",
			}},
		}), false)
		require.NoError(t, err)
		refusal := resp.GetReviewAction().GetRefusal()
		require.NotNil(t, refusal)
		assert.Equal(t, review.ErrNotFound.Code, refusal.GetCode())
	})
}

// ── merge ───────────────────────────────────────────────────────────────────

func mergeReviewRequest(ref string, act *agentrewire.CtlReviewMergeAction) *agentrewire.CtlRequest {
	return reviewAction(&agentrewire.CtlReviewAction{
		Ref: ref, Action: &agentrewire.CtlReviewAction_Merge{Merge: act},
	})
}

func TestMergeReview_GivenHostedAndApproved_ThenMergeThenRecordAndPushUpstream(t *testing.T) {
	rh := setupReviews(t)
	expectResultGet(rh, 2)
	expectHostedRound(rh, "feat/review", "main", "head-sha", "base-sha",
		[]gitkit.Commit{{SHA: "c1", Subject: "把审阅做出来"}, {SHA: "c2", Subject: "改完"}})
	rh.hosts.EXPECT().Merge(gomock.Any(), userID, "proj-1", git_repo_svc.MergeInput{
		Review:         reviewSyncID,
		Base:           "main",
		Source:         "feat/review",
		ExpectedSource: "head-sha",
		Method:         review.MergeSquash,
		Title:          "审阅模块",
		Body:           "把审阅做出来\n改完",
	}).Return(&git_repo_svc.MergeResult{
		MergedSHA: "merged-sha",
		Pushed:    true,
		Upstream:  git_repo_svc.UpstreamPushStatus{State: git_repo_svc.UpstreamResultOK},
	}, nil)
	rh.reviews.EXPECT().Merged(gomock.Any(), review_svc.MergedInput{
		UserID: userID, ReviewRef: reviewSyncID, HeadSHA: "head-sha",
		Method: review.MergeSquash, MergedSHA: "merged-sha",
	}).Return(&review_svc.MutationResult{
		SyncID: reviewSyncID,
		Deliveries: []review_svc.Delivery{{
			Role: review_svc.DeliveryRoleOrigin, Conversation: "conv-origin",
			DeviceFingerprint: "fp-mac", ProjectSyncID: "proj-1", Text: "审阅已合并",
		}},
	}, nil)
	rh.reviews.EXPECT().Upstream(gomock.Any(), review_svc.UpstreamInput{
		UserID: userID, ReviewRef: reviewSyncID, OK: true,
	}).Return(&review_svc.MutationResult{SyncID: reviewSyncID}, nil)

	resp, err := rh.do(t, fromAgentred, mergeReviewRequest("00000001", &agentrewire.CtlReviewMergeAction{}), false)
	require.NoError(t, err)
	res := resp.GetReviewAction()
	assert.Nil(t, res.GetRefusal())
	require.Len(t, res.GetDeliveries(), 1)
	assert.Equal(t, "审阅已合并", res.GetDeliveries()[0].GetText())
}

// 分支已经合并了，调用方这时断开也要把结果记下来，否则审阅停在「已通过」。
func TestMergeReview_GivenCallerGoneAfterTheMerge_ThenTheResultIsStillRecorded(t *testing.T) {
	rh := setupReviews(t)
	expectResultGet(rh, 2)
	expectHostedRound(rh, "feat/review", "main", "head-sha", "base-sha", []gitkit.Commit{{SHA: "c1", Subject: "s"}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rh.hosts.EXPECT().Merge(gomock.Any(), userID, "proj-1", gomock.Any()).DoAndReturn(
		func(context.Context, int64, string, git_repo_svc.MergeInput) (*git_repo_svc.MergeResult, error) {
			cancel()
			return &git_repo_svc.MergeResult{MergedSHA: "merged-sha"}, nil
		})
	rh.reviews.EXPECT().Merged(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ review_svc.MergedInput) (*review_svc.MutationResult, error) {
			require.NoError(t, ctx.Err())
			return &review_svc.MutationResult{SyncID: reviewSyncID}, nil
		})

	_, err := rh.svc.Handle(ctx, fromAgentred, mergeReviewRequest("00000001", &agentrewire.CtlReviewMergeAction{}), false)
	require.NoError(t, err)
}

func TestMergeReview_GivenHostedAndUpstreamFailed_ThenMergedStaysAndFailureIsRecorded(t *testing.T) {
	rh := setupReviews(t)
	expectResultGet(rh, 2)
	expectHostedRound(rh, "feat/review", "main", "head-sha", "base-sha",
		[]gitkit.Commit{{SHA: "c1", Subject: "把审阅做出来"}})
	rh.hosts.EXPECT().Merge(gomock.Any(), userID, "proj-1", gomock.Any()).Return(&git_repo_svc.MergeResult{
		MergedSHA: "merged-sha",
		Upstream:  git_repo_svc.UpstreamPushStatus{State: git_repo_svc.UpstreamResultFailed, Code: "diverged", Detail: "上游已前进"},
	}, nil)
	rh.reviews.EXPECT().Merged(gomock.Any(), gomock.Any()).Return(&review_svc.MutationResult{SyncID: reviewSyncID}, nil)
	rh.reviews.EXPECT().Upstream(gomock.Any(), review_svc.UpstreamInput{
		UserID: userID, ReviewRef: reviewSyncID, OK: false, Reason: "diverged: 上游已前进",
	}).Return(&review_svc.MutationResult{SyncID: reviewSyncID}, nil)

	resp, err := rh.do(t, fromAgentred, mergeReviewRequest("00000001", &agentrewire.CtlReviewMergeAction{
		Method: review.MergeCommit,
	}), false)
	require.NoError(t, err)
	assert.Nil(t, resp.GetReviewAction().GetRefusal())
}

func TestMergeReview_GivenNotApproved_ThenRefusedBeforeTouchingTheHostedRepo(t *testing.T) {
	rh := setupReviews(t)
	detail := sampleDetail()
	detail.Review.Status = review.StatusPending
	rh.reviews.EXPECT().Get(gomock.Any(), userID, gomock.Any()).Return(detail, nil).AnyTimes()
	rh.hosts.EXPECT().Heads(gomock.Any(), userID, "proj-1").Return(&git_repo_svc.HeadsResult{
		Heads:       []gitkit.Head{{Name: "main", SHA: "base-sha"}, {Name: "feat/review", SHA: "head-sha"}},
		DefaultBase: "main",
	}, nil)
	// Range / Merge / Merged 都没有期望：不通过时绝不能碰合并。

	resp, err := rh.do(t, fromAgentred, mergeReviewRequest("00000001", &agentrewire.CtlReviewMergeAction{}), false)
	require.NoError(t, err)
	refusal := resp.GetReviewAction().GetRefusal()
	require.NotNil(t, refusal)
	assert.Equal(t, review.ErrNotApproved.Code, refusal.GetCode())
}

func TestMergeReview_GivenSourceMovedAfterApproval_ThenRefused(t *testing.T) {
	rh := setupReviews(t)
	expectResultGet(rh, 2)
	rh.hosts.EXPECT().Heads(gomock.Any(), userID, "proj-1").Return(&git_repo_svc.HeadsResult{
		Heads:       []gitkit.Head{{Name: "main", SHA: "base-sha"}, {Name: "feat/review", SHA: "head-2"}},
		DefaultBase: "main",
	}, nil)

	resp, err := rh.do(t, fromAgentred, mergeReviewRequest("00000001", &agentrewire.CtlReviewMergeAction{}), false)
	require.NoError(t, err)
	refusal := resp.GetReviewAction().GetRefusal()
	require.NotNil(t, refusal)
	assert.Equal(t, review.ErrSourceMoved.Code, refusal.GetCode())
}

func TestMergeReview_GivenGitConflict_ThenRefusedWithFiles(t *testing.T) {
	rh := setupReviews(t)
	expectResultGet(rh, 2)
	expectHostedRound(rh, "feat/review", "main", "head-sha", "base-sha",
		[]gitkit.Commit{{SHA: "c1", Subject: "把审阅做出来"}})
	rh.hosts.EXPECT().Merge(gomock.Any(), userID, "proj-1", gomock.Any()).Return(nil,
		&gitkit.Error{Code: gitkit.ErrCodeConflict, Detail: "merge conflict", Files: []string{"a.go"}})

	resp, err := rh.do(t, fromAgentred, mergeReviewRequest("00000001", &agentrewire.CtlReviewMergeAction{}), false)
	require.NoError(t, err)
	refusal := resp.GetReviewAction().GetRefusal()
	require.NotNil(t, refusal)
	assert.Equal(t, gitkit.ErrCodeConflict, refusal.GetCode())
	assert.Equal(t, []string{"a.go"}, refusal.GetFiles())
}

func TestMergeReview_GivenReviewWithoutCode_ThenNoCodeRefusal(t *testing.T) {
	rh := setupReviews(t)
	detail := sampleDetail()
	detail.Review.SourceBranch = ""
	detail.Review.BaseBranch = ""
	detail.Review.HasCode = false
	detail.Review.HostKind = ""
	rh.reviews.EXPECT().Get(gomock.Any(), userID, gomock.Any()).Return(detail, nil).AnyTimes()

	resp, err := rh.do(t, fromAgentred, mergeReviewRequest("00000001", &agentrewire.CtlReviewMergeAction{}), false)
	require.NoError(t, err)
	refusal := resp.GetReviewAction().GetRefusal()
	require.NotNil(t, refusal)
	assert.Equal(t, review.ErrNoCode.Code, refusal.GetCode())
}

func TestMergeReview_GivenMachineHost_ThenNeedsHostWithFingerprintAndPath(t *testing.T) {
	rh := setupReviews(t)
	detail := sampleDetail()
	detail.Review.HostKind = review.HostMachine
	detail.Review.HostDeviceFingerprint = "fp-mac"
	detail.Review.HostPath = "/srv/agentre"
	rh.reviews.EXPECT().Get(gomock.Any(), userID, gomock.Any()).Return(detail, nil).AnyTimes()

	resp, err := rh.do(t, fromAgentred, mergeReviewRequest("00000001", &agentrewire.CtlReviewMergeAction{}), false)
	require.NoError(t, err)
	refusal := resp.GetReviewAction().GetRefusal()
	require.NotNil(t, refusal)
	assert.Equal(t, refusalNeedsHost, refusal.GetCode())
	assert.Equal(t, "fp-mac", refusal.GetHostFingerprint())
	assert.Equal(t, "/srv/agentre", refusal.GetHostPath())
}

// 让调用方去机器上合并之前先判规则：否则没通过的审阅会先在机器上合并完，再被 server 拒绝记录。
func TestMergeReview_GivenMachineHostAndNotApproved_ThenRefusedWithoutSendingTheCallerToTheMachine(t *testing.T) {
	rh := setupReviews(t)
	detail := sampleDetail()
	detail.Review.HostKind = review.HostMachine
	detail.Review.HostDeviceFingerprint = "fp-mac"
	detail.Review.HostPath = "/srv/agentre"
	detail.Review.Status = review.StatusPending
	rh.reviews.EXPECT().Get(gomock.Any(), userID, gomock.Any()).Return(detail, nil).AnyTimes()

	resp, err := rh.do(t, fromAgentred, mergeReviewRequest("00000001", &agentrewire.CtlReviewMergeAction{}), false)
	require.NoError(t, err)
	refusal := resp.GetReviewAction().GetRefusal()
	require.NotNil(t, refusal)
	assert.Equal(t, review.ErrNotApproved.Code, refusal.GetCode())
}

func TestMergeReview_GivenMachineHostAndMergedSha_ThenResultIsRecorded(t *testing.T) {
	rh := setupReviews(t)
	detail := sampleDetail()
	detail.Review.HostKind = review.HostMachine
	rh.reviews.EXPECT().Get(gomock.Any(), userID, gomock.Any()).Return(detail, nil).Times(2)
	rh.reviews.EXPECT().Merged(gomock.Any(), review_svc.MergedInput{
		UserID: userID, ReviewRef: reviewSyncID, HeadSHA: "head-sha",
		Method: review.MergeSquash, MergedSHA: "merged-sha",
	}).Return(&review_svc.MutationResult{SyncID: reviewSyncID}, nil)

	resp, err := rh.do(t, fromAgentred, mergeReviewRequest("00000001", &agentrewire.CtlReviewMergeAction{
		MergedSha: "merged-sha",
	}), false)
	require.NoError(t, err)
	assert.Nil(t, resp.GetReviewAction().GetRefusal())
}

// ── 范围与预览 ───────────────────────────────────────────────────────────────

func TestReviewAction_GivenPATWithoutResourcesWrite_ThenForbidden(t *testing.T) {
	rh := setupReviews(t)
	_, err := rh.do(t, patCaller("read"), mergeReviewRequest("00000001", &agentrewire.CtlReviewMergeAction{}), false)
	require.Error(t, err)
	assert.Equal(t, 403, statusOf(t, err))
	assert.Equal(t, "token lacks scope resources:write", err.Error())
}

func TestReviewAction_GivenHostedMergeAndPATWithoutGitWrite_ThenForbidden(t *testing.T) {
	rh := setupReviews(t)
	rh.reviews.EXPECT().Get(gomock.Any(), userID, gomock.Any()).Return(sampleDetail(), nil).AnyTimes()

	_, err := rh.do(t, patCaller("read", "resources:write"), mergeReviewRequest("00000001", &agentrewire.CtlReviewMergeAction{}), false)
	require.Error(t, err)
	assert.Equal(t, 403, statusOf(t, err))
	assert.Equal(t, "token lacks scope git:write", err.Error())
}

func TestReviewAction_GivenMachineHostMergeAndPATWithoutGitWrite_ThenServed(t *testing.T) {
	rh := setupReviews(t)
	detail := sampleDetail()
	detail.Review.HostKind = review.HostMachine
	rh.reviews.EXPECT().Get(gomock.Any(), userID, gomock.Any()).Return(detail, nil).AnyTimes()

	// 机器宿主的合并由 agrctl 在那台机器上做，不需要托管仓库的 git:write。
	resp, err := rh.do(t, patCaller("read", "resources:write"),
		mergeReviewRequest("00000001", &agentrewire.CtlReviewMergeAction{}), false)
	require.NoError(t, err)
	assert.Equal(t, refusalNeedsHost, resp.GetReviewAction().GetRefusal().GetCode())
}

func TestReviewAction_GivenPreview_ThenRefusedWithoutWriting(t *testing.T) {
	rh := setupReviews(t)
	_, err := rh.do(t, fromAgentred, mergeReviewRequest("00000001", &agentrewire.CtlReviewMergeAction{}), true)
	require.Error(t, err)
	assert.Equal(t, 400, statusOf(t, err))
}

func TestReviewAction_GivenNoAction_ThenBadRequest(t *testing.T) {
	rh := setupReviews(t)
	_, err := rh.do(t, fromAgentred, reviewAction(&agentrewire.CtlReviewAction{Ref: "00000001"}), false)
	require.Error(t, err)
	assert.Equal(t, 400, statusOf(t, err))
}

func TestOpenThread_GivenAttachmentAnchors_ThenResolvesSHAAndRefusesMissingOrNonImage(t *testing.T) {
	const (
		r1NoteSHA = "1111111111111111111111111111111111111111111111111111111111111111"
		r2NoteSHA = "2222222222222222222222222222222222222222222222222222222222222222"
		r2ImgSHA  = "3333333333333333333333333333333333333333333333333333333333333333"
	)
	detailWithAttachments := func() *review_svc.DetailResult {
		d := sampleDetail()
		d.Review.Round = 2
		d.Rounds = []review_svc.RoundView{
			{
				Round: 1,
				Attachments: []review_svc.AttachmentView{
					{ID: r1NoteSHA[:12], SHA256: r1NoteSHA, Name: "notes.md", MIME: "text/markdown"},
				},
			},
			{
				Round: 2,
				Attachments: []review_svc.AttachmentView{
					{ID: r2NoteSHA[:12], SHA256: r2NoteSHA, Name: "notes.md", MIME: "text/markdown"},
					{ID: r2ImgSHA[:12], SHA256: r2ImgSHA, Name: "shot.png", MIME: "image/png", Width: 800, Height: 600},
				},
			},
		}
		return d
	}

	t.Run("whole-file attachment resolves current round sha256", func(t *testing.T) {
		rh := setupReviews(t)
		rh.reviews.EXPECT().Get(gomock.Any(), userID, gomock.Any()).Return(detailWithAttachments(), nil).Times(2)
		rh.reviews.EXPECT().CreateThread(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ any, in review_svc.CreateThreadInput) (*review_svc.ThreadMutationResult, error) {
				assert.Equal(t, review.AnchorFile, in.Anchor)
				assert.Equal(t, "notes.md", in.Path)
				assert.Equal(t, r2NoteSHA, in.AttachmentSHA256)
				return &review_svc.ThreadMutationResult{SyncID: "th-1", CommentSyncID: "cm-1"}, nil
			})

		resp, err := rh.do(t, fromAgentred, reviewAction(&agentrewire.CtlReviewAction{
			Ref: "00000001",
			Action: &agentrewire.CtlReviewAction_OpenThread{OpenThread: &agentrewire.CtlReviewOpenThreadAction{
				Anchor: review.AnchorFile, Path: "notes.md", Body: "整份说明需要补充",
			}},
		}), false)
		require.NoError(t, err)
		assert.Nil(t, resp.GetReviewAction().GetRefusal())
	})

	t.Run("missing whole-file attachment refused as not_found without CreateThread", func(t *testing.T) {
		rh := setupReviews(t)
		rh.reviews.EXPECT().Get(gomock.Any(), userID, gomock.Any()).Return(detailWithAttachments(), nil).AnyTimes()

		resp, err := rh.do(t, fromAgentred, reviewAction(&agentrewire.CtlReviewAction{
			Ref: "00000001",
			Action: &agentrewire.CtlReviewAction_OpenThread{OpenThread: &agentrewire.CtlReviewOpenThreadAction{
				Anchor: review.AnchorFile, Path: "ghost.md", Body: "不存在",
			}},
		}), false)
		require.NoError(t, err)
		require.NotNil(t, resp.GetReviewAction().GetRefusal())
		assert.Equal(t, review.ErrNotFound.Code, resp.GetReviewAction().GetRefusal().GetCode())
	})

	t.Run("image pin resolves image sha256 and refuses non-image attachment", func(t *testing.T) {
		rh := setupReviews(t)
		rh.reviews.EXPECT().Get(gomock.Any(), userID, gomock.Any()).Return(detailWithAttachments(), nil).Times(2)
		rh.reviews.EXPECT().CreateThread(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ any, in review_svc.CreateThreadInput) (*review_svc.ThreadMutationResult, error) {
				assert.Equal(t, review.AnchorImage, in.Anchor)
				assert.Equal(t, "shot.png", in.Path)
				assert.Equal(t, r2ImgSHA, in.AttachmentSHA256)
				return &review_svc.ThreadMutationResult{SyncID: "th-img", CommentSyncID: "cm-img"}, nil
			})

		resp, err := rh.do(t, fromAgentred, reviewAction(&agentrewire.CtlReviewAction{
			Ref: "00000001",
			Action: &agentrewire.CtlReviewAction_OpenThread{OpenThread: &agentrewire.CtlReviewOpenThreadAction{
				Anchor: review.AnchorImage, Path: "shot.png", X: 25, Y: 50, Body: "按钮偏左",
			}},
		}), false)
		require.NoError(t, err)
		assert.Nil(t, resp.GetReviewAction().GetRefusal())

		rh2 := setupReviews(t)
		rh2.reviews.EXPECT().Get(gomock.Any(), userID, gomock.Any()).Return(detailWithAttachments(), nil).AnyTimes()
		resp2, err := rh2.do(t, fromAgentred, reviewAction(&agentrewire.CtlReviewAction{
			Ref: "00000001",
			Action: &agentrewire.CtlReviewAction_OpenThread{OpenThread: &agentrewire.CtlReviewOpenThreadAction{
				Anchor: review.AnchorImage, Path: "notes.md", X: 25, Y: 50, Body: "非图片",
			}},
		}), false)
		require.NoError(t, err)
		require.NotNil(t, resp2.GetReviewAction().GetRefusal())
		assert.Equal(t, review.ErrInvalidInput.Code, resp2.GetReviewAction().GetRefusal().GetCode())
	})

	t.Run("file_line on base side resolves previous round sha256", func(t *testing.T) {
		rh := setupReviews(t)
		rh.reviews.EXPECT().Get(gomock.Any(), userID, gomock.Any()).Return(detailWithAttachments(), nil).Times(2)
		rh.reviews.EXPECT().CreateThread(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ any, in review_svc.CreateThreadInput) (*review_svc.ThreadMutationResult, error) {
				assert.Equal(t, review.AnchorFileLine, in.Anchor)
				assert.Equal(t, "notes.md", in.Path)
				assert.Equal(t, r1NoteSHA, in.AttachmentSHA256)
				return &review_svc.ThreadMutationResult{SyncID: "th-fl", CommentSyncID: "cm-fl"}, nil
			})

		resp, err := rh.do(t, fromAgentred, reviewAction(&agentrewire.CtlReviewAction{
			Ref: "00000001",
			Action: &agentrewire.CtlReviewAction_OpenThread{OpenThread: &agentrewire.CtlReviewOpenThreadAction{
				Anchor: review.AnchorFileLine, Path: "notes.md", Side: review.SideBase,
				StartLine: 1, EndLine: 2, Snippet: "old", Body: "旧版这里有误",
			}},
		}), false)
		require.NoError(t, err)
		assert.Nil(t, resp.GetReviewAction().GetRefusal())
	})
}

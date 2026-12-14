package review_svc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/agent_session_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo/mock_agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

const (
	testUserID   = int64(42)
	testProjID   = "01JPROJ0000000000000000001"
	testAgentID  = "01JAGNT0000000000000000001"
	testFixerID  = "01JFIXR0000000000000000001"
	testIssueID  = "01JISSU0000000000000000001"
	testReviewID = "01JREVW000000000000000ABCD"
	testThreadID = "01JTHRD0000000000000000001"
	testActID    = "01JACTV0000000000000000001"
	testCommID   = "01JCOMM0000000000000000001"
	testHeadSHA  = "1111111111111111111111111111111111111111"
	testHeadSHA2 = "2222222222222222222222222222222222222222"
	testBaseSHA  = "0000000000000000000000000000000000000000"
	testMergedSH = "3333333333333333333333333333333333333333"
)

type testEnv struct {
	ctx       context.Context
	sqlMock   sqlmock.Sqlmock
	syncObj   *mock_sync_repo.MockSyncObjectRepo
	syncState *mock_sync_repo.MockSyncStateRepo
	devices   *mock_device_repo.MockDeviceRepo
	saves     *mock_agent_session_repo.MockSaveRepo
	broadcast []int64
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctrl := gomock.NewController(t)
	ctx, _, sm := hubtest.Database(t)

	so := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	ss := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	dr := mock_device_repo.NewMockDeviceRepo(ctrl)
	sr := mock_agent_session_repo.NewMockSaveRepo(ctrl)

	prevObj := sync_repo.SyncObject()
	prevState := sync_repo.SyncState()
	prevDev := device_repo.Device()
	prevSave := agent_session_repo.Save()

	sync_repo.RegisterSyncObject(so)
	sync_repo.RegisterSyncState(ss)
	device_repo.RegisterDevice(dr)
	agent_session_repo.RegisterSave(sr)

	env := &testEnv{
		ctx:       ctx,
		sqlMock:   sm,
		syncObj:   so,
		syncState: ss,
		devices:   dr,
		saves:     sr,
	}
	orgwrite.SetBroadcaster(func(_ context.Context, _ int64, ver int64) {
		env.broadcast = append(env.broadcast, ver)
	})
	t.Cleanup(func() {
		sync_repo.RegisterSyncObject(prevObj)
		sync_repo.RegisterSyncState(prevState)
		device_repo.RegisterDevice(prevDev)
		agent_session_repo.RegisterSave(prevSave)
		orgwrite.SetBroadcaster(nil)
	})
	return env
}

func (e *testEnv) expectTx(commit bool) {
	e.sqlMock.ExpectBegin()
	e.syncState.EXPECT().LockAccountSeq(gomock.Any(), testUserID).Return(nil)
	if commit {
		e.sqlMock.ExpectCommit()
	} else {
		e.sqlMock.ExpectRollback()
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

func assertBizCode(t *testing.T, err error, want int) {
	t.Helper()
	require.Error(t, err)
	var he *httputils.Error
	require.True(t, errors.As(err, &he), "expected *httputils.Error, got %T: %v", err, err)
	assert.Equal(t, want, he.Code)
}

func syncRow(kind, id string, payload string) *sync_entity.SyncObject {
	return &sync_entity.SyncObject{
		ID:      1,
		UserID:  testUserID,
		Kind:    kind,
		SyncID:  id,
		Payload: payload,
		Version: 10,
	}
}

func baseReviewPayload(t *testing.T, mutate func(*syncwire.ReviewPayload)) string {
	t.Helper()
	p := syncwire.ReviewPayload{
		ProjectSyncID:           testProjID,
		Title:                   "Fix auth flow",
		Description:             "details",
		SourceBranch:            "feat/auth",
		BaseBranch:              "main",
		OriginKind:              review.OriginSession,
		OriginAgentSyncID:       testAgentID,
		OriginConversation:      "conv-origin-1",
		OriginDeviceFingerprint: "fp-origin",
		ReviewerKind:            review.ActorUser,
		HostKind:                review.HostServer,
		IssueSyncID:             testIssueID,
		Status:                  review.StatusPending,
		Round:                   1,
		HeadSHA:                 testHeadSHA,
		Createtime:              1000,
		Updatetime:              1000,
	}
	if mutate != nil {
		mutate(&p)
	}
	return mustJSON(t, p)
}

func TestList_FiltersAndCounts(t *testing.T) {
	env := newTestEnv(t)
	r1 := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
	r2 := syncRow(sync_entity.KindReview, "01JREVW000000000000000EFGH", baseReviewPayload(t, func(p *syncwire.ReviewPayload) {
		p.Title = "Refactor cache"
		p.Status = review.StatusApproved
		p.ApprovedHead = testHeadSHA
		p.OriginKind = review.OriginUser
		p.OriginConversation = ""
		p.Updatetime = 2000
	}))
	th1 := syncRow(sync_entity.KindReviewThread, testThreadID, mustJSON(t, syncwire.ReviewThreadPayload{
		ReviewSyncID: testReviewID, Round: 1, Path: "a.go", Side: review.SideSource,
		StartLine: 1, EndLine: 2, Resolved: false, Draft: false,
	}))
	thDraft := syncRow(sync_entity.KindReviewThread, "01JTHRD0000000000000000002", mustJSON(t, syncwire.ReviewThreadPayload{
		ReviewSyncID: testReviewID, Round: 1, Path: "b.go", Side: review.SideSource,
		StartLine: 3, EndLine: 3, Resolved: false, Draft: true,
	}))

	env.syncObj.EXPECT().ListByKinds(gomock.Any(), testUserID, gomock.Any()).Return([]*sync_entity.SyncObject{
		r1, r2, th1, thDraft,
	}, nil)

	res, err := New().List(env.ctx, ListQuery{UserID: testUserID, Status: review.StatusPending})
	require.NoError(t, err)
	require.Len(t, res.Items, 1)
	assert.Equal(t, testReviewID, res.Items[0].SyncID)
	assert.Equal(t, review.ShortID(testReviewID), res.Items[0].ShortID)
	assert.True(t, res.Items[0].NeedsMe)
	assert.Equal(t, 1, res.Items[0].UnresolvedCount)
	assert.Equal(t, 1, res.Items[0].DraftCount)
	assert.Equal(t, int64(1), res.StatusCounts[review.StatusPending])
	assert.Equal(t, int64(1), res.StatusCounts[review.StatusApproved])
	assert.Equal(t, int64(0), res.StatusCounts[review.StatusMerged])
	assert.Equal(t, int64(2), res.NeedsMeCount)
	assert.Equal(t, int64(2), res.OpenCount)
}

func TestGet_ResolvesShortIDAndReturnsChildren(t *testing.T) {
	env := newTestEnv(t)
	r1 := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
	act1 := syncRow(sync_entity.KindReviewActivity, testActID, mustJSON(t, syncwire.ReviewActivityPayload{
		ReviewSyncID: testReviewID, Kind: review.ActivityCreated, ActorKind: review.ActorUser, At: 1000, Round: 1, HeadSHA: testHeadSHA,
	}))
	th1 := syncRow(sync_entity.KindReviewThread, testThreadID, mustJSON(t, syncwire.ReviewThreadPayload{
		ReviewSyncID: testReviewID, Round: 1, Path: "a.go", Side: review.SideSource, StartLine: 5, EndLine: 6,
	}))
	cm1 := syncRow(sync_entity.KindReviewComment, testCommID, mustJSON(t, syncwire.ReviewCommentPayload{
		ReviewSyncID: testReviewID, ThreadSyncID: testThreadID, ActorKind: review.ActorUser, Body: "nit", Createtime: 1005,
	}))

	env.syncObj.EXPECT().ListByKinds(gomock.Any(), testUserID, gomock.Any()).Return([]*sync_entity.SyncObject{
		r1, act1, th1, cm1,
	}, nil)

	res, err := New().Get(env.ctx, testUserID, review.ShortID(testReviewID))
	require.NoError(t, err)
	assert.Equal(t, testReviewID, res.Review.SyncID)
	require.Len(t, res.Activities, 1)
	require.Len(t, res.Threads, 1)
	require.Len(t, res.Comments, 1)
}

func TestCreate_WritesReviewActivityMovesIssueAndReturnsReviewerDelivery(t *testing.T) {
	env := newTestEnv(t)
	env.expectTx(true)

	projRow := syncRow(sync_entity.KindProject, testProjID, `{"name":"P","default_device_fingerprint":""}`)
	agentRow := syncRow(sync_entity.KindAgent, testAgentID, `{"name":"Reviewer","memory_enabled":true,"engine":{"exec_constraint":{"mode":"any"}}}`)
	issueRow := syncRow(sync_entity.KindIssue, testIssueID, `{"title":"T","stage":"doing","device_fingerprint":""}`)

	// 校验引用 + 看板移动各读一次 ListByKinds
	env.syncObj.EXPECT().ListByKinds(gomock.Any(), testUserID, gomock.Any()).Return([]*sync_entity.SyncObject{
		projRow, agentRow, issueRow,
	}, nil).AnyTimes()
	env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testIssueID).Return(issueRow, nil)

	var nextVer int64 = 100
	env.syncState.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).DoAndReturn(
		func(context.Context, int64, int64) (int64, error) {
			nextVer++
			return nextVer, nil
		}).Times(3) // review + activity + issue stage move

	var savedKinds []string
	var savedIssueStage string
	env.syncObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
		savedKinds = append(savedKinds, obj.Kind)
		if obj.Kind == sync_entity.KindIssue {
			var m map[string]any
			require.NoError(t, json.Unmarshal([]byte(obj.Payload), &m))
			savedIssueStage, _ = m["stage"].(string)
		}
		return nil
	}).Times(3)

	res, err := New().Create(env.ctx, CreateInput{
		UserID:              testUserID,
		ProjectSyncID:       testProjID,
		Title:               "Add review API",
		SourceBranch:        "feat/review",
		BaseBranch:          "main",
		ReviewerKind:        review.ActorAgent,
		ReviewerAgentSyncID: testAgentID,
		HostKind:            review.HostServer,
		IssueSyncID:         testIssueID,
		HeadSHA:             testHeadSHA,
		BaseSHA:             testBaseSHA,
		Commits:             []review.CommitInfo{{SHA: testHeadSHA, Subject: "init"}},
	})
	require.NoError(t, err)
	assert.NotEmpty(t, res.SyncID)
	assert.Equal(t, int64(103), res.Version)
	assert.Equal(t, []string{sync_entity.KindReview, sync_entity.KindReviewActivity, sync_entity.KindIssue}, savedKinds)
	assert.Equal(t, review.StageReview, savedIssueStage)
	require.NotNil(t, res.Delivery)
	assert.Equal(t, testAgentID, res.Delivery.AgentSyncID)
	assert.Equal(t, testProjID, res.Delivery.ProjectSyncID)
	assert.Contains(t, res.Delivery.Text, review.ShortID(res.SyncID))
	assert.Equal(t, []int64{103}, env.broadcast)
}

func TestCreate_RefusesNothingToReview(t *testing.T) {
	env := newTestEnv(t)
	_, err := New().Create(env.ctx, CreateInput{
		UserID:        testUserID,
		ProjectSyncID: testProjID,
		Title:         "Same branch",
		SourceBranch:  "main",
		BaseBranch:    "main",
		HostKind:      review.HostServer,
		HeadSHA:       testHeadSHA,
		BaseSHA:       testBaseSHA,
		Commits:       []review.CommitInfo{{SHA: testHeadSHA, Subject: "c"}},
	})
	assertBizCode(t, err, code.ReviewNothingToReview)
}

func TestPatch_VerifiesAccountConversationAndPreservesUnknownFields(t *testing.T) {
	env := newTestEnv(t)
	env.expectTx(true)

	rawPayload := `{"project_sync_id":"` + testProjID + `","title":"T","source_branch":"feat","base_branch":"main","origin_kind":"agent","reviewer_kind":"agent","reviewer_agent_sync_id":"` + testAgentID + `","host_kind":"server","status":"pending","round":1,"head_sha":"` + testHeadSHA + `","future_desktop_field":"keep_me"}`
	row := syncRow(sync_entity.KindReview, testReviewID, rawPayload)

	env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(row, nil)
	env.saves.EXPECT().FindByIdentity(gomock.Any(), testUserID, "conv-new-1").Return(&agent_session_entity.SessionSave{
		UserID: testUserID, ConversationID: "conv-new-1", DeviceFingerprint: "fp-dev-1",
	}, nil)
	env.devices.EXPECT().FindByFingerprint(gomock.Any(), testUserID, "fp-dev-1").Return(&device_entity.Device{
		ID: 1, UserID: testUserID, Kind: device_entity.KindDesktop, Fingerprint: "fp-dev-1", Status: 1,
	}, nil)
	env.syncState.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(20), nil)

	var savedPayload string
	env.syncObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
		savedPayload = obj.Payload
		return nil
	})

	conv := "conv-new-1"
	fp := "fp-dev-1"
	res, err := New().Patch(env.ctx, PatchInput{
		UserID:               testUserID,
		ReviewRef:            testReviewID,
		ReviewerConversation: &conv,
		DeviceFingerprint:    &fp,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(20), res.Version)

	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(savedPayload), &m))
	assert.Equal(t, "conv-new-1", m["reviewer_conversation"])
	assert.Equal(t, "fp-dev-1", m["reviewer_device_fingerprint"])
	assert.Equal(t, "keep_me", m["future_desktop_field"])
}

func TestPatch_RefusesConversationNotBelongingToAccount(t *testing.T) {
	env := newTestEnv(t)
	env.expectTx(false)

	row := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
	env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(row, nil)
	env.saves.EXPECT().FindByIdentity(gomock.Any(), testUserID, "conv-other-user").Return(nil, nil)

	conv := "conv-other-user"
	_, err := New().Patch(env.ctx, PatchInput{
		UserID:             testUserID,
		ReviewRef:          testReviewID,
		OriginConversation: &conv,
	})
	assertBizCode(t, err, code.ReviewNotFound)
}

func TestSubmit_ChangesPublishesDraftsMovesIssueAndReturnsDelivery(t *testing.T) {
	env := newTestEnv(t)
	env.expectTx(true)

	revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, func(p *syncwire.ReviewPayload) {
		p.OriginConversation = "conv-origin-1"
	}))
	draftThread := syncRow(sync_entity.KindReviewThread, testThreadID, `{"review_sync_id":"`+testReviewID+`","round":1,"path":"a.go","side":"source","start_line":10,"end_line":12,"snippet":"x := 1","resolved":false,"draft":true,"unknown_th":"stay"}`)
	draftComment := syncRow(sync_entity.KindReviewComment, testCommID, mustJSON(t, syncwire.ReviewCommentPayload{
		ReviewSyncID: testReviewID, ThreadSyncID: testThreadID, ActorKind: review.ActorUser, Body: "please rename", Createtime: 1010,
	}))
	issueRow := syncRow(sync_entity.KindIssue, testIssueID, `{"title":"T","stage":"review","device_fingerprint":""}`)

	env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
	env.syncObj.EXPECT().ListByKinds(gomock.Any(), testUserID, gomock.Any()).Return([]*sync_entity.SyncObject{
		draftThread, draftComment, issueRow,
	}, nil).AnyTimes()
	env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testIssueID).Return(issueRow, nil)

	var nextVer int64 = 50
	env.syncState.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).DoAndReturn(
		func(context.Context, int64, int64) (int64, error) {
			nextVer++
			return nextVer, nil
		}).Times(4) // publish draft thread + review + activity + issue stage move

	var publishedThreadPayload string
	var movedStage string
	env.syncObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
		switch obj.Kind {
		case sync_entity.KindReviewThread:
			publishedThreadPayload = obj.Payload
		case sync_entity.KindIssue:
			var m map[string]any
			require.NoError(t, json.Unmarshal([]byte(obj.Payload), &m))
			movedStage, _ = m["stage"].(string)
		}
		return nil
	}).Times(4)

	res, err := New().Submit(env.ctx, SubmitInput{
		UserID:    testUserID,
		ReviewRef: testReviewID,
		Verdict:   review.VerdictChanges,
		Summary:   "fix naming",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(54), res.Version)
	assert.Equal(t, review.StageDoing, movedStage)

	var tm map[string]any
	require.NoError(t, json.Unmarshal([]byte(publishedThreadPayload), &tm))
	assert.Equal(t, false, tm["draft"])
	assert.Equal(t, "stay", tm["unknown_th"])

	require.NotNil(t, res.Delivery)
	assert.Equal(t, "conv-origin-1", res.Delivery.Conversation)
	assert.Contains(t, res.Delivery.Text, review.ShortID(testReviewID))
	assert.Contains(t, res.Delivery.Text, "please rename")
}

func TestSubmit_Refusals(t *testing.T) {
	t.Run("needs_content", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(false)
		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
		env.syncObj.EXPECT().ListByKinds(gomock.Any(), testUserID, gomock.Any()).Return(nil, nil)

		_, err := New().Submit(env.ctx, SubmitInput{
			UserID: testUserID, ReviewRef: testReviewID, Verdict: review.VerdictChanges,
		})
		assertBizCode(t, err, code.ReviewNeedsContent)
	})

	t.Run("needs_fixer", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(false)
		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, func(p *syncwire.ReviewPayload) {
			p.OriginKind = review.OriginUser
			p.OriginConversation = ""
			p.OriginAgentSyncID = ""
		}))
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
		env.syncObj.EXPECT().ListByKinds(gomock.Any(), testUserID, gomock.Any()).Return(nil, nil)

		_, err := New().Submit(env.ctx, SubmitInput{
			UserID: testUserID, ReviewRef: testReviewID, Verdict: review.VerdictChanges, Summary: "fix it",
		})
		assertBizCode(t, err, code.ReviewNeedsFixer)
	})
}

func TestMerged_ChecksApprovedAndHeadMatchAndReturnsDelivery(t *testing.T) {
	t.Run("happy_path", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(true)
		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, func(p *syncwire.ReviewPayload) {
			p.Status = review.StatusApproved
			p.ApprovedHead = testHeadSHA
		}))
		issueRow := syncRow(sync_entity.KindIssue, testIssueID, `{"title":"T","stage":"review","device_fingerprint":""}`)

		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testIssueID).Return(issueRow, nil)
		env.syncObj.EXPECT().ListByKinds(gomock.Any(), testUserID, gomock.Any()).Return([]*sync_entity.SyncObject{issueRow}, nil)

		var nextVer int64 = 70
		env.syncState.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).DoAndReturn(
			func(context.Context, int64, int64) (int64, error) {
				nextVer++
				return nextVer, nil
			}).Times(3)
		env.syncObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(3)

		res, err := New().Merged(env.ctx, MergedInput{
			UserID: testUserID, ReviewRef: testReviewID, HeadSHA: testHeadSHA,
			Method: review.MergeSquash, MergedSHA: testMergedSH,
		})
		require.NoError(t, err)
		require.NotNil(t, res.Delivery)
		assert.Equal(t, "conv-origin-1", res.Delivery.Conversation)
		assert.Contains(t, res.Delivery.Text, review.ShortID(testReviewID))
	})

	t.Run("not_approved", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(false)
		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)

		_, err := New().Merged(env.ctx, MergedInput{
			UserID: testUserID, ReviewRef: testReviewID, HeadSHA: testHeadSHA,
			Method: review.MergeSquash, MergedSHA: testMergedSH,
		})
		assertBizCode(t, err, code.ReviewNotApproved)
	})

	t.Run("source_moved", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(false)
		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, func(p *syncwire.ReviewPayload) {
			p.Status = review.StatusApproved
			p.ApprovedHead = testHeadSHA
		}))
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)

		_, err := New().Merged(env.ctx, MergedInput{
			UserID: testUserID, ReviewRef: testReviewID, HeadSHA: testHeadSHA2,
			Method: review.MergeSquash, MergedSHA: testMergedSH,
		})
		assertBizCode(t, err, code.ReviewSourceMoved)
	})
}

func TestThreads_DraftVsPublishedRules(t *testing.T) {
	t.Run("patch_body_on_published_refused", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(false)
		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
		thRow := syncRow(sync_entity.KindReviewThread, testThreadID, mustJSON(t, syncwire.ReviewThreadPayload{
			ReviewSyncID: testReviewID, Round: 1, Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 1, Draft: false,
		}))
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testThreadID).Return(thRow, nil)

		body := "edited"
		_, err := New().UpdateThread(env.ctx, UpdateThreadInput{
			UserID: testUserID, ReviewRef: testReviewID, ThreadSyncID: testThreadID, Body: &body,
		})
		assertBizCode(t, err, code.ReviewThreadNotDraft)
	})

	t.Run("resolve_on_draft_refused", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(false)
		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
		thRow := syncRow(sync_entity.KindReviewThread, testThreadID, mustJSON(t, syncwire.ReviewThreadPayload{
			ReviewSyncID: testReviewID, Round: 1, Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 1, Draft: true,
		}))
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testThreadID).Return(thRow, nil)

		resolved := true
		_, err := New().UpdateThread(env.ctx, UpdateThreadInput{
			UserID: testUserID, ReviewRef: testReviewID, ThreadSyncID: testThreadID, Resolved: &resolved,
		})
		assertBizCode(t, err, code.ReviewThreadIsDraft)
	})

	t.Run("delete_published_refused", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(false)
		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
		thRow := syncRow(sync_entity.KindReviewThread, testThreadID, mustJSON(t, syncwire.ReviewThreadPayload{
			ReviewSyncID: testReviewID, Round: 1, Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 1, Draft: false,
		}))
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testThreadID).Return(thRow, nil)

		_, err := New().DeleteThread(env.ctx, DeleteThreadInput{
			UserID: testUserID, ReviewRef: testReviewID, ThreadSyncID: testThreadID,
		})
		assertBizCode(t, err, code.ReviewThreadNotDraft)
	})
}

func TestCreateComment_DeliversReplyToOriginSession(t *testing.T) {
	env := newTestEnv(t)
	env.expectTx(true)

	revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
	thRow := syncRow(sync_entity.KindReviewThread, testThreadID, mustJSON(t, syncwire.ReviewThreadPayload{
		ReviewSyncID: testReviewID, Round: 1, Path: "a.go", Side: review.SideSource, StartLine: 4, EndLine: 5, Draft: false,
	}))
	env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
	env.syncObj.EXPECT().Find(gomock.Any(), testUserID, testThreadID).Return(thRow, nil)
	env.syncState.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(80), nil)
	env.syncObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

	res, err := New().CreateComment(env.ctx, CreateCommentInput{
		UserID: testUserID, ReviewRef: testReviewID, ThreadSyncID: testThreadID, Body: "looks good now",
	})
	require.NoError(t, err)
	assert.NotEmpty(t, res.SyncID)
	require.NotNil(t, res.Delivery)
	assert.Equal(t, "conv-origin-1", res.Delivery.Conversation)
	assert.Contains(t, res.Delivery.Text, "looks good now")
}

func TestReady_AdvancesRoundMovesIssueAndRefusesNoNewCommits(t *testing.T) {
	t.Run("happy_path_with_agent_reviewer", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(true)

		raw := `{"project_sync_id":"` + testProjID + `","title":"T","source_branch":"feat","base_branch":"main","origin_kind":"session","reviewer_kind":"agent","reviewer_agent_sync_id":"` + testAgentID + `","reviewer_conversation":"conv-rev-1","reviewer_device_fingerprint":"fp-rev","host_kind":"server","issue_sync_id":"` + testIssueID + `","status":"changes","round":1,"head_sha":"` + testHeadSHA + `","extra_keep":"yes"}`
		revRow := syncRow(sync_entity.KindReview, testReviewID, raw)
		issueRow := syncRow(sync_entity.KindIssue, testIssueID, `{"title":"T","stage":"doing","device_fingerprint":""}`)

		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testIssueID).Return(issueRow, nil)
		env.syncObj.EXPECT().ListByKinds(gomock.Any(), testUserID, gomock.Any()).Return([]*sync_entity.SyncObject{issueRow}, nil)

		var nextVer int64 = 90
		env.syncState.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).DoAndReturn(
			func(context.Context, int64, int64) (int64, error) {
				nextVer++
				return nextVer, nil
			}).Times(3)

		var savedReview string
		env.syncObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
			if obj.Kind == sync_entity.KindReview {
				savedReview = obj.Payload
			}
			return nil
		}).Times(3)

		res, err := New().Ready(env.ctx, ReadyInput{
			UserID: testUserID, ReviewRef: testReviewID,
			HeadSHA: testHeadSHA2, BaseSHA: testBaseSHA,
			Commits: []review.CommitInfo{{SHA: testHeadSHA2, Subject: "fix"}},
		})
		require.NoError(t, err)
		require.NotNil(t, res.Delivery)
		assert.Equal(t, "conv-rev-1", res.Delivery.Conversation)
		assert.Equal(t, testAgentID, res.Delivery.AgentSyncID)
		assert.Contains(t, res.Delivery.Text, review.ShortID(testReviewID))

		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(savedReview), &m))
		assert.Equal(t, "pending", m["status"])
		assert.Equal(t, float64(2), m["round"])
		assert.Equal(t, "yes", m["extra_keep"])
	})

	t.Run("no_new_commits", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(false)
		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, func(p *syncwire.ReviewPayload) {
			p.Status = review.StatusChanges
		}))
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)

		_, err := New().Ready(env.ctx, ReadyInput{
			UserID: testUserID, ReviewRef: testReviewID,
			HeadSHA: testHeadSHA, BaseSHA: testBaseSHA,
			Commits: []review.CommitInfo{{SHA: testHeadSHA, Subject: "same"}},
		})
		assertBizCode(t, err, code.ReviewNoNewCommits)
	})
}

func TestCloseReopenUpstream_AndRefusals(t *testing.T) {
	t.Run("close_and_reopen", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(true)
		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
		env.syncState.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(11), nil).Times(2)
		env.syncObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(2)

		res, err := New().Close(env.ctx, testUserID, testReviewID)
		require.NoError(t, err)
		assert.Equal(t, testReviewID, res.SyncID)

		env.expectTx(true)
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
		env.syncState.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(12), nil).Times(2)
		env.syncObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(2)

		res, err = New().Reopen(env.ctx, testUserID, testReviewID)
		require.NoError(t, err)
		assert.Equal(t, testReviewID, res.SyncID)
	})

	t.Run("reopen_wrong_status", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(false)
		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)

		_, err := New().Reopen(env.ctx, testUserID, testReviewID)
		assertBizCode(t, err, code.ReviewWrongStatus)
	})

	t.Run("upstream_refused_when_not_merged", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(false)
		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)

		_, err := New().Upstream(env.ctx, UpstreamInput{UserID: testUserID, ReviewRef: testReviewID, OK: true})
		assertBizCode(t, err, code.ReviewWrongStatus)
	})

	t.Run("upstream_ok_on_merged", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(true)
		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, func(p *syncwire.ReviewPayload) {
			p.Status = review.StatusMerged
			p.MergedSHA = testMergedSH
		}))
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
		env.syncState.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(15), nil).Times(2)
		env.syncObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(2)

		res, err := New().Upstream(env.ctx, UpstreamInput{UserID: testUserID, ReviewRef: testReviewID, OK: false, Reason: "rejected"})
		require.NoError(t, err)
		assert.Equal(t, testReviewID, res.SyncID)
	})
}

func TestThreads_CreateEditResolveAndDeleteDraft(t *testing.T) {
	t.Run("create_draft_thread", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(true)
		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
		env.syncState.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(30), nil).Times(2)
		env.syncObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(2)

		res, err := New().CreateThread(env.ctx, CreateThreadInput{
			UserID: testUserID, ReviewRef: testReviewID,
			Path: "main.go", Side: review.SideSource, StartLine: 1, EndLine: 2, Snippet: "a", Body: "check",
		})
		require.NoError(t, err)
		assert.NotEmpty(t, res.SyncID)
		assert.NotEmpty(t, res.CommentSyncID)
	})

	t.Run("delete_draft_tombstones_comment_and_thread", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(true)
		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
		thRow := syncRow(sync_entity.KindReviewThread, testThreadID, mustJSON(t, syncwire.ReviewThreadPayload{
			ReviewSyncID: testReviewID, Round: 1, Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 1, Draft: true,
		}))
		cmRow := syncRow(sync_entity.KindReviewComment, testCommID, mustJSON(t, syncwire.ReviewCommentPayload{
			ReviewSyncID: testReviewID, ThreadSyncID: testThreadID, ActorKind: review.ActorUser, Body: "draft",
		}))
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testThreadID).Return(thRow, nil)
		env.syncObj.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindReviewComment}).Return([]*sync_entity.SyncObject{cmRow}, nil)
		env.syncState.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(31), nil).Times(2)

		var tombstoned []string
		env.syncObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
			assert.Greater(t, obj.DeletedAt, int64(0))
			tombstoned = append(tombstoned, obj.Kind)
			return nil
		}).Times(2)

		_, err := New().DeleteThread(env.ctx, DeleteThreadInput{
			UserID: testUserID, ReviewRef: testReviewID, ThreadSyncID: testThreadID,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{sync_entity.KindReviewComment, sync_entity.KindReviewThread}, tombstoned)
	})
}

func TestMapReviewError_EveryRuleCode(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		err  *review.Error
		want int
	}{
		{review.ErrNothingToReview, code.ReviewNothingToReview},
		{review.ErrNoNewCommits, code.ReviewNoNewCommits},
		{review.ErrNeedsContent, code.ReviewNeedsContent},
		{review.ErrNeedsFixer, code.ReviewNeedsFixer},
		{review.ErrNotOpen, code.ReviewNotOpen},
		{review.ErrNotReviewer, code.ReviewNotReviewer},
		{review.ErrNotApproved, code.ReviewNotApproved},
		{review.ErrSourceMoved, code.ReviewSourceMoved},
		{review.ErrWrongStatus, code.ReviewWrongStatus},
		{review.ErrAmbiguousID, code.ReviewAmbiguousID},
		{review.ErrNotFound, code.ReviewNotFound},
		{review.ErrInvalidInput, code.InvalidParameter},
	}
	for _, tc := range cases {
		assertBizCode(t, mapReviewError(ctx, tc.err), tc.want)
	}
}

func TestSubmit_TwoInARowActOnCommittedState(t *testing.T) {
	env := newTestEnv(t)
	revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, func(p *syncwire.ReviewPayload) {
		p.IssueSyncID = ""
	}))

	// 第一次提交：通过
	env.expectTx(true)
	env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
	env.syncObj.EXPECT().ListByKinds(gomock.Any(), testUserID, gomock.Any()).Return(nil, nil)
	env.syncState.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(40), nil).Times(2)
	env.syncObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(2)

	_, err := New().Submit(env.ctx, SubmitInput{
		UserID: testUserID, ReviewRef: testReviewID, Verdict: review.VerdictApprove,
	})
	require.NoError(t, err)

	// 第二次提交：在已提交的 approved 状态上再次通过应被拒绝（ReviewWrongStatus）
	env.expectTx(false)
	env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
	env.syncObj.EXPECT().ListByKinds(gomock.Any(), testUserID, gomock.Any()).Return(nil, nil)

	_, err = New().Submit(env.ctx, SubmitInput{
		UserID: testUserID, ReviewRef: testReviewID, Verdict: review.VerdictApprove,
	})
	assertBizCode(t, err, code.ReviewWrongStatus)
}

func TestSubmit_ChangesSelectsCrossRoundDraftAndSkipsAlreadySentInSameRound(t *testing.T) {
	env := newTestEnv(t)
	env.expectTx(true)

	revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, func(p *syncwire.ReviewPayload) {
		p.Round = 2
		p.Status = review.StatusChanges
		p.IssueSyncID = ""
	}))
	prevSubmit := syncRow(sync_entity.KindReviewActivity, "01ARZ3NDEKTSV4RRFFQ69G5A01", mustJSON(t, syncwire.ReviewActivityPayload{
		ReviewSyncID: testReviewID, Kind: review.ActivitySubmitted, ActorKind: review.ActorUser,
		At: 2000, Round: 2, Verdict: review.VerdictChanges, Summary: "first changes",
	}))
	oldDraft := syncRow(sync_entity.KindReviewThread, "01ARZ3NDEKTSV4RRFFQ69G5T01", mustJSON(t, syncwire.ReviewThreadPayload{
		ReviewSyncID: testReviewID, Round: 1, Path: "old.go", Side: review.SideSource, StartLine: 1, EndLine: 1,
		Draft: true, Createtime: 500, Updatetime: 500,
	}))
	oldDraftComm := syncRow(sync_entity.KindReviewComment, "01ARZ3NDEKTSV4RRFFQ69G5C01", mustJSON(t, syncwire.ReviewCommentPayload{
		ReviewSyncID: testReviewID, ThreadSyncID: oldDraft.SyncID, ActorKind: review.ActorUser, Body: "leftover draft", Createtime: 500,
	}))
	alreadySent := syncRow(sync_entity.KindReviewThread, "01ARZ3NDEKTSV4RRFFQ69G5T02", mustJSON(t, syncwire.ReviewThreadPayload{
		ReviewSyncID: testReviewID, Round: 2, Path: "sent.go", Side: review.SideSource, StartLine: 2, EndLine: 2,
		Draft: false, Resolved: false, Createtime: 1500, Updatetime: 1500,
	}))
	alreadySentComm := syncRow(sync_entity.KindReviewComment, "01ARZ3NDEKTSV4RRFFQ69G5C02", mustJSON(t, syncwire.ReviewCommentPayload{
		ReviewSyncID: testReviewID, ThreadSyncID: alreadySent.SyncID, ActorKind: review.ActorUser, Body: "already sent body", Createtime: 1500,
	}))
	newPub := syncRow(sync_entity.KindReviewThread, "01ARZ3NDEKTSV4RRFFQ69G5T03", mustJSON(t, syncwire.ReviewThreadPayload{
		ReviewSyncID: testReviewID, Round: 2, Path: "new.go", Side: review.SideSource, StartLine: 3, EndLine: 3,
		Draft: false, Resolved: false, Createtime: 2500, Updatetime: 2500,
	}))
	newPubComm := syncRow(sync_entity.KindReviewComment, "01ARZ3NDEKTSV4RRFFQ69G5C03", mustJSON(t, syncwire.ReviewCommentPayload{
		ReviewSyncID: testReviewID, ThreadSyncID: newPub.SyncID, ActorKind: review.ActorAgent, ActorAgentSyncID: testAgentID, Body: "fresh reviewer note", Createtime: 2500,
	}))

	env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
	env.syncObj.EXPECT().ListByKinds(gomock.Any(), testUserID, gomock.Any()).Return([]*sync_entity.SyncObject{
		prevSubmit, oldDraft, oldDraftComm, alreadySent, alreadySentComm, newPub, newPubComm,
	}, nil)
	env.syncState.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(60), nil).Times(3)
	env.syncObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(3)

	res, err := New().Submit(env.ctx, SubmitInput{
		UserID: testUserID, ReviewRef: testReviewID, Verdict: review.VerdictChanges, Summary: "second changes",
	})
	require.NoError(t, err)
	require.NotNil(t, res.Delivery)
	assert.Contains(t, res.Delivery.Text, "leftover draft", "跨轮草稿应随本次提交一起发出")
	assert.Contains(t, res.Delivery.Text, "fresh reviewer note", "上次发送之后的新对话串应包含在消息中")
	assert.NotContains(t, res.Delivery.Text, "already sent body", "本轮已发过的对话串不应重复发送")
}

func TestSubmit_ChangesWithFixAgentStartsNewSessionEvenWithOriginConversation(t *testing.T) {
	env := newTestEnv(t)
	env.expectTx(true)

	fixerID := "01ARZ3NDEKTSV4RRFFQ69G5FX1"
	revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, func(p *syncwire.ReviewPayload) {
		p.OriginConversation = "conv-gone-1"
		p.OriginDeviceFingerprint = "fp-old"
		p.OriginAgentSyncID = testAgentID
		p.IssueSyncID = ""
	}))
	fixerRow := syncRow(sync_entity.KindAgent, fixerID, `{"name":"Fixer"}`)

	env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
	env.syncObj.EXPECT().ListByKinds(gomock.Any(), testUserID, gomock.Any()).Return([]*sync_entity.SyncObject{fixerRow}, nil)
	env.syncState.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(61), nil).Times(2)
	env.syncObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(2)

	res, err := New().Submit(env.ctx, SubmitInput{
		UserID: testUserID, ReviewRef: testReviewID, Verdict: review.VerdictChanges,
		Summary: "please fix", FixAgentSyncID: fixerID,
	})
	require.NoError(t, err)
	require.NotNil(t, res.Delivery)
	assert.Equal(t, fixerID, res.Delivery.AgentSyncID)
	assert.Empty(t, res.Delivery.Conversation, "指定修复 agent 时必须新开会话，不复用失效的 origin_conversation")
	assert.Empty(t, res.Delivery.DeviceFingerprint)
	assert.Equal(t, testProjID, res.Delivery.ProjectSyncID)
}

func TestMerged_IdempotentOnSameSHAAndRefusesDifferentSHA(t *testing.T) {
	t.Run("same_sha_is_idempotent", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(true)

		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, func(p *syncwire.ReviewPayload) {
			p.Status = review.StatusMerged
			p.MergedSHA = testMergedSH
			p.MergeMethod = review.MergeSquash
		}))
		revRow.Version = 77
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)

		res, err := New().Merged(env.ctx, MergedInput{
			UserID: testUserID, ReviewRef: testReviewID, HeadSHA: testHeadSHA,
			Method: review.MergeSquash, MergedSHA: testMergedSH,
		})
		require.NoError(t, err)
		assert.Equal(t, testReviewID, res.SyncID)
		assert.Equal(t, int64(77), res.Version)
		assert.Nil(t, res.Delivery)
		assert.Empty(t, env.broadcast, "幂等重放不应广播")
	})

	t.Run("different_sha_refused", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(false)

		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, func(p *syncwire.ReviewPayload) {
			p.Status = review.StatusMerged
			p.MergedSHA = testMergedSH
		}))
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)

		_, err := New().Merged(env.ctx, MergedInput{
			UserID: testUserID, ReviewRef: testReviewID, HeadSHA: testHeadSHA,
			Method: review.MergeSquash, MergedSHA: "999999999999",
		})
		assertBizCode(t, err, code.ReviewNotApproved)
	})
}

func TestUpstream_IdempotentOnIdenticalState(t *testing.T) {
	t.Run("same_ok_state_no_write", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(true)

		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, func(p *syncwire.ReviewPayload) {
			p.Status = review.StatusMerged
			p.UpstreamState = review.UpstreamOK
		}))
		revRow.Version = 88
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)

		res, err := New().Upstream(env.ctx, UpstreamInput{
			UserID: testUserID, ReviewRef: testReviewID, OK: true,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(88), res.Version)
		assert.Empty(t, env.broadcast)
	})

	t.Run("same_failed_state_no_write", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(true)

		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, func(p *syncwire.ReviewPayload) {
			p.Status = review.StatusMerged
			p.UpstreamState = review.UpstreamFailed
			p.UpstreamError = "push rejected"
		}))
		revRow.Version = 89
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)

		res, err := New().Upstream(env.ctx, UpstreamInput{
			UserID: testUserID, ReviewRef: testReviewID, OK: false, Reason: "push rejected",
		})
		require.NoError(t, err)
		assert.Equal(t, int64(89), res.Version)
		assert.Empty(t, env.broadcast)
	})

	t.Run("changed_state_writes_activity", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(true)

		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, func(p *syncwire.ReviewPayload) {
			p.Status = review.StatusMerged
			p.UpstreamState = review.UpstreamFailed
			p.UpstreamError = "push rejected"
		}))
		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
		env.syncState.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(90), nil).Times(2)
		env.syncObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(2)

		res, err := New().Upstream(env.ctx, UpstreamInput{
			UserID: testUserID, ReviewRef: testReviewID, OK: true,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(90), res.Version)
	})
}

func TestCreateThread_RefusesRoundOutOfRange(t *testing.T) {
	for _, badRound := range []int{-1, 3} {
		t.Run("round_out_of_range", func(t *testing.T) {
			env := newTestEnv(t)
			env.expectTx(false)

			revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, func(p *syncwire.ReviewPayload) {
				p.Round = 2
			}))
			env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)

			_, err := New().CreateThread(env.ctx, CreateThreadInput{
				UserID: testUserID, ReviewRef: testReviewID, Round: badRound,
				Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 1, Body: "note",
			})
			assertBizCode(t, err, code.InvalidParameter)
		})
	}
}

func TestCreateComment_RefusesReplyToDraftThread(t *testing.T) {
	env := newTestEnv(t)
	env.expectTx(false)

	revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
	thRow := syncRow(sync_entity.KindReviewThread, testThreadID, mustJSON(t, syncwire.ReviewThreadPayload{
		ReviewSyncID: testReviewID, Round: 1, Path: "a.go", Side: review.SideSource, StartLine: 1, EndLine: 1, Draft: true,
	}))
	env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
	env.syncObj.EXPECT().Find(gomock.Any(), testUserID, testThreadID).Return(thRow, nil)

	_, err := New().CreateComment(env.ctx, CreateCommentInput{
		UserID: testUserID, ReviewRef: testReviewID, ThreadSyncID: testThreadID, Body: "reply to draft",
	})
	assertBizCode(t, err, code.ReviewThreadIsDraft)
}

func TestPatch_OriginConversationRecordsAgentAndTitle(t *testing.T) {
	t.Run("records_live_agent_and_title", func(t *testing.T) {
		env := newTestEnv(t)
		env.expectTx(true)

		fixerID := "01ARZ3NDEKTSV4RRFFQ69G5FX2"
		revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
		agentRow := syncRow(sync_entity.KindAgent, fixerID, `{"name":"Fixer"}`)

		env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
		env.saves.EXPECT().FindByIdentity(gomock.Any(), testUserID, "conv-fix-1").Return(&agent_session_entity.SessionSave{
			UserID: testUserID, ConversationID: "conv-fix-1", DeviceFingerprint: "fp-fix",
		}, nil)
		env.devices.EXPECT().FindByFingerprint(gomock.Any(), testUserID, "fp-fix").Return(&device_entity.Device{
			UserID: testUserID, Fingerprint: "fp-fix", Kind: device_entity.KindDesktop, Status: 1,
		}, nil)
		env.syncObj.EXPECT().Find(gomock.Any(), testUserID, fixerID).Return(agentRow, nil)
		env.syncState.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(75), nil)

		var savedPayload string
		env.syncObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
			savedPayload = obj.Payload
			return nil
		})

		conv, fp, title := "conv-fix-1", "fp-fix", "Fixer session"
		res, err := New().Patch(env.ctx, PatchInput{
			UserID:             testUserID,
			ReviewRef:          testReviewID,
			OriginConversation: &conv,
			DeviceFingerprint:  &fp,
			OriginAgentSyncID:  &fixerID,
			OriginTitle:        &title,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(75), res.Version)

		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(savedPayload), &m))
		assert.Equal(t, "conv-fix-1", m["origin_conversation"])
		assert.Equal(t, "fp-fix", m["origin_device_fingerprint"])
		assert.Equal(t, fixerID, m["origin_agent_sync_id"])
		assert.Equal(t, "Fixer session", m["origin_title"])
	})

	t.Run("refuses_missing_or_deleted_agent", func(t *testing.T) {
		for name, row := range map[string]*sync_entity.SyncObject{
			"missing": nil,
			"deleted": {Kind: sync_entity.KindAgent, SyncID: "ag-del", DeletedAt: 1000},
			"wrong":   {Kind: sync_entity.KindProject, SyncID: "proj-1"},
		} {
			t.Run(name, func(t *testing.T) {
				env := newTestEnv(t)
				env.expectTx(false)

				revRow := syncRow(sync_entity.KindReview, testReviewID, baseReviewPayload(t, nil))
				env.syncObj.EXPECT().FindForUpdate(gomock.Any(), testUserID, testReviewID).Return(revRow, nil)
				env.saves.EXPECT().FindByIdentity(gomock.Any(), testUserID, "conv-fix-1").Return(&agent_session_entity.SessionSave{
					UserID: testUserID, ConversationID: "conv-fix-1", DeviceFingerprint: "fp-fix",
				}, nil)
				env.devices.EXPECT().FindByFingerprint(gomock.Any(), testUserID, "fp-fix").Return(&device_entity.Device{
					UserID: testUserID, Fingerprint: "fp-fix", Kind: device_entity.KindDesktop, Status: 1,
				}, nil)
				env.syncObj.EXPECT().Find(gomock.Any(), testUserID, "bad-agent").Return(row, nil)

				conv, fp, bad := "conv-fix-1", "fp-fix", "bad-agent"
				_, err := New().Patch(env.ctx, PatchInput{
					UserID:             testUserID,
					ReviewRef:          testReviewID,
					OriginConversation: &conv,
					DeviceFingerprint:  &fp,
					OriginAgentSyncID:  &bad,
				})
				assertBizCode(t, err, code.OrgObjectNotFound)
			})
		}
	})
}

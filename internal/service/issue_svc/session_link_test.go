package issue_svc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/agent_session_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo/mock_agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/agent_session_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 控制台的会话 ↔ 任务关联（规格 2026-12-22-app-panels「关联」）：列出、关联已有任务、新建并
// 关联、取消。只有保存在当前账号里的会话能关联。

func sessionLinkRow(syncID, conversationID, issueSyncID string) *sync_entity.SyncObject {
	return &sync_entity.SyncObject{
		Kind: syncwire.KindSessionIssueLink, SyncID: syncID,
		ScopeSyncID: syncwire.SessionIssueLinkKey(conversationID, issueSyncID),
		Payload:     `{"conversation_id":"` + conversationID + `","issue_sync_id":"` + issueSyncID + `"}`,
	}
}

type stubSessionRead struct {
	agent_session_svc.SessionReadSvc
	saved map[string]agent_session_svc.SavedSessionSummaryView
}

func (s *stubSessionRead) LookupSaved(
	_ context.Context, userID int64, ids []string,
) ([]agent_session_svc.SavedSessionSummaryView, error) {
	var out []agent_session_svc.SavedSessionSummaryView
	for _, id := range ids {
		if v, ok := s.saved[id]; ok && userID == boardUser {
			out = append(out, v)
		}
	}
	return out, nil
}

type sessionLinkRig struct {
	ctx        context.Context
	tx         *hubtest.TxLog
	object     *mock_sync_repo.MockSyncObjectRepo
	saved      []*sync_entity.SyncObject
	broadcasts []int64
}

// newSessionLinkRig 装一个账号：conv-1（项目 p-a，标题「修网关」）与 conv-2 保存着，conv-x 没有。
func newSessionLinkRig(t *testing.T) *sessionLinkRig {
	t.Helper()
	ctx, txLog, mObj := setupBoardTxTest(t)
	rig := &sessionLinkRig{ctx: ctx, tx: txLog, object: mObj}
	savedRows(mObj, &rig.saved)

	ctrl := gomock.NewController(t)
	saves := mock_agent_session_repo.NewMockSaveRepo(ctrl)
	saves.EXPECT().FindByIdentity(gomock.Any(), boardUser, gomock.Any()).AnyTimes().DoAndReturn(
		func(_ context.Context, _ int64, id string) (*agent_session_entity.SessionSave, error) {
			if id == "conv-x" {
				return nil, nil
			}
			return &agent_session_entity.SessionSave{UserID: boardUser, ConversationID: id}, nil
		})
	summaries := mock_agent_session_repo.NewMockCleanupRepo(ctrl)
	summaries.EXPECT().ListSavedByConversationIDs(gomock.Any(), boardUser, gomock.Any()).AnyTimes().DoAndReturn(
		func(_ context.Context, _ int64, ids []string) ([]*agent_session_entity.SessionSummary, error) {
			var out []*agent_session_entity.SessionSummary
			for _, id := range ids {
				if id != "conv-x" {
					out = append(out, &agent_session_entity.SessionSummary{ConversationID: id})
				}
			}
			return out, nil
		})
	prevSave, prevRead, prevCleanup := agent_session_repo.Save(), agent_session_svc.SessionRead(), agent_session_repo.Cleanup()
	agent_session_repo.RegisterSave(saves)
	agent_session_repo.RegisterCleanup(summaries)
	agent_session_svc.SetSessionRead(&stubSessionRead{saved: map[string]agent_session_svc.SavedSessionSummaryView{
		"conv-1": {ConversationID: "conv-1", Title: "修网关", ProjectSyncID: "p-a"},
		"conv-2": {ConversationID: "conv-2"},
	}})
	orgwrite.SetBroadcaster(func(_ context.Context, _, version int64) { rig.broadcasts = append(rig.broadcasts, version) })
	t.Cleanup(func() {
		agent_session_repo.RegisterSave(prevSave)
		agent_session_repo.RegisterCleanup(prevCleanup)
		agent_session_svc.SetSessionRead(prevRead)
		orgwrite.SetBroadcaster(nil)
	})
	return rig
}

// versions 让账号序列从 first 起每次取一个号。
func (r *sessionLinkRig) versions(t *testing.T, first int64) {
	t.Helper()
	next := first
	registerSyncStateMock(t).EXPECT().NextVersion(gomock.Any(), boardUser, int64(1)).AnyTimes().DoAndReturn(
		func(ctx context.Context, _, _ int64) (int64, error) {
			assert.True(t, hubtest.InTransaction(ctx), "取号在写入事务里")
			next++
			return next - 1, nil
		})
}

func (r *sessionLinkRig) liveLink(conversationID, issueSyncID string, row *sync_entity.SyncObject) {
	key := sync_repo.NaturalKey{
		Kind: syncwire.KindSessionIssueLink, ScopeSyncID: syncwire.SessionIssueLinkKey(conversationID, issueSyncID),
	}
	live := map[sync_repo.NaturalKey]*sync_entity.SyncObject{}
	if row != nil {
		live[key] = row
	}
	r.object.EXPECT().FindLiveByNaturalKeys(gomock.Any(), boardUser, []sync_repo.NaturalKey{key}).Return(live, nil)
}

// 关联已有任务：新的一行带自己算出的自然键、来源是服务端，提交后广播它的版本，桌面据此来拉。
func TestLinkSessionIssue_WritesOneSyncObjectAndBroadcasts(t *testing.T) {
	rig := newSessionLinkRig(t)
	rig.versions(t, 50)
	rig.object.EXPECT().FindForUpdate(gomock.Any(), boardUser, "i-1").Return(issueRow(t, "i-1", "卡", "todo", ""), nil)
	rig.liveLink("conv-1", "i-1", nil)

	got, err := SessionLinks().LinkSessionIssue(rig.ctx, boardUser, "conv-1", "i-1")

	require.NoError(t, err)
	require.Len(t, rig.saved, 1)
	row := rig.saved[0]
	assert.Equal(t, syncwire.KindSessionIssueLink, row.Kind)
	assert.Equal(t, boardUser, row.UserID)
	assert.Equal(t, syncwire.SessionIssueLinkKey("conv-1", "i-1"), row.ScopeSyncID)
	assert.JSONEq(t, `{"conversation_id":"conv-1","issue_sync_id":"i-1"}`, row.Payload)
	require.NoError(t, syncwire.GuardPayload(row.Kind, []byte(row.Payload)))
	assert.Empty(t, row.OriginFingerprint)
	assert.NotZero(t, row.Createtime)
	assert.Equal(t, row.SyncID, got.SyncID)
	assert.Equal(t, []int64{50}, rig.broadcasts)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, rig.tx.Events())
}

// 已经关联着：什么都不写，交回现有那条。
func TestLinkSessionIssue_GivenItIsAlreadyLinked_ThenNothingIsWritten(t *testing.T) {
	rig := newSessionLinkRig(t)
	rig.object.EXPECT().FindForUpdate(gomock.Any(), boardUser, "i-1").Return(issueRow(t, "i-1", "卡", "todo", ""), nil)
	existing := sessionLinkRow("sl-1", "conv-1", "i-1")
	existing.Version = 8
	rig.liveLink("conv-1", "i-1", existing)

	got, err := SessionLinks().LinkSessionIssue(rig.ctx, boardUser, "conv-1", "i-1")

	require.NoError(t, err)
	assert.Equal(t, "sl-1", got.SyncID)
	assert.Empty(t, rig.saved)
	assert.Empty(t, rig.broadcasts)
}

// 会话没有保存在这个账号里（含别的账号的），或任务不存在：不写。
func TestSessionLinkWrites_GivenAForeignSessionOrIssue_ThenRefused(t *testing.T) {
	rig := newSessionLinkRig(t)
	_, err := SessionLinks().LinkSessionIssue(rig.ctx, boardUser, "conv-x", "i-1")
	assertWriteCode(t, err, code.OrgObjectNotFound)
	_, err = SessionLinks().CreateSessionIssue(rig.ctx, boardUser, "conv-x", "新任务")
	assertWriteCode(t, err, code.OrgObjectNotFound)

	rig.object.EXPECT().FindForUpdate(gomock.Any(), boardUser, "i-x").Return(nil, nil)
	_, err = SessionLinks().LinkSessionIssue(rig.ctx, boardUser, "conv-1", "i-x")
	assertWriteCode(t, err, code.OrgObjectNotFound)
	assert.Empty(t, rig.saved)
	assert.Empty(t, rig.broadcasts)
}

// 新建并关联是一个事务、一次广播：任务落在「待办」、归会话的项目，没给标题时用会话的标题。
func TestCreateSessionIssue_CreatesAndLinksInOneTransaction(t *testing.T) {
	for given, want := range map[string]string{"": "修网关", "  补测试 ": "补测试"} {
		rig := newSessionLinkRig(t)
		rig.versions(t, 60)
		rig.object.EXPECT().ListByKinds(gomock.Any(), boardUser, boardWriteKinds).
			Return([]*sync_entity.SyncObject{projectRow(t, "p-a", "甲", "")}, nil)
		rig.object.EXPECT().FindForUpdate(gomock.Any(), boardUser, gomock.Any()).DoAndReturn(
			func(_ context.Context, _ int64, syncID string) (*sync_entity.SyncObject, error) {
				require.Len(t, rig.saved, 1)
				require.Equal(t, rig.saved[0].SyncID, syncID)
				return rig.saved[0], nil
			})
		rig.object.EXPECT().FindLiveByNaturalKeys(gomock.Any(), boardUser, gomock.Any()).Return(nil, nil)

		got, err := SessionLinks().CreateSessionIssue(rig.ctx, boardUser, "conv-1", given)

		require.NoError(t, err)
		issue, link := rowOfKind(rig.saved, sync_entity.KindIssue), rowOfKind(rig.saved, syncwire.KindSessionIssueLink)
		require.NotNil(t, issue)
		require.NotNil(t, link)
		assert.Equal(t, issue.SyncID, got.SyncID)
		assert.Equal(t, want, payloadKey(t, issue.Payload, "title"))
		assert.Equal(t, "todo", payloadKey(t, issue.Payload, "stage"))
		assert.Equal(t, "p-a", payloadKey(t, issue.Payload, "project_sync_id"))
		assert.Equal(t, syncwire.SessionIssueLinkKey("conv-1", issue.SyncID), link.ScopeSyncID)
		assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, rig.tx.Events())
		assert.Equal(t, []int64{61}, rig.broadcasts)
	}
}

// 会话不属于任何项目：任务也不归任何项目。
func TestCreateSessionIssue_GivenASessionWithoutAProject_ThenTheIssueHasNone(t *testing.T) {
	rig := newSessionLinkRig(t)
	rig.versions(t, 60)
	rig.object.EXPECT().ListByKinds(gomock.Any(), boardUser, boardWriteKinds).Return(nil, nil)
	rig.object.EXPECT().FindForUpdate(gomock.Any(), boardUser, gomock.Any()).DoAndReturn(
		func(context.Context, int64, string) (*sync_entity.SyncObject, error) { return rig.saved[0], nil })
	rig.object.EXPECT().FindLiveByNaturalKeys(gomock.Any(), boardUser, gomock.Any()).Return(nil, nil)

	_, err := SessionLinks().CreateSessionIssue(rig.ctx, boardUser, "conv-2", "没有项目的会话")
	require.NoError(t, err)
	assert.Equal(t, "", payloadKey(t, rowOfKind(rig.saved, sync_entity.KindIssue).Payload, "project_sync_id"))
}

// 取消关联落墓碑；本来就没有时不是错误，也不广播。
func TestUnlinkSessionIssue_TombstonesTheLink(t *testing.T) {
	rig := newSessionLinkRig(t)
	rig.versions(t, 70)
	link := sessionLinkRow("sl-1", "conv-1", "i-1")
	link.ID = 21
	rig.liveLink("conv-1", "i-1", link)
	rig.object.EXPECT().Tombstone(gomock.Any(), int64(21), int64(70), gomock.Any()).Return(int64(1), nil)

	require.NoError(t, SessionLinks().UnlinkSessionIssue(rig.ctx, boardUser, "conv-1", "i-1"))
	assert.Equal(t, []int64{70}, rig.broadcasts)

	rig.liveLink("conv-1", "i-2", nil)
	require.NoError(t, SessionLinks().UnlinkSessionIssue(rig.ctx, boardUser, "conv-1", "i-2"))
	assert.Len(t, rig.broadcasts, 1)
}

// 列出本会话关联的任务：先关联的在前；任务已经不在的不列；「另有 N 个会话」只数还保存着的。
func TestListSessionIssues_OnlyLiveIssuesAndCountsOtherSavedSessions(t *testing.T) {
	rig := newSessionLinkRig(t)
	first, second := sessionLinkRow("sl-2", "conv-1", "i-2"), sessionLinkRow("sl-1", "conv-1", "i-1")
	first.Createtime, second.Createtime = 100, 200
	rig.object.EXPECT().ListByKinds(gomock.Any(), boardUser, sessionLinkKinds).Return([]*sync_entity.SyncObject{
		issueRow(t, "i-1", "卡一", "doing", ""), issueRow(t, "i-2", "卡二", "done", ""),
		second, first,
		sessionLinkRow("sl-3", "conv-1", "i-gone"),
		sessionLinkRow("sl-4", "conv-2", "i-1"), sessionLinkRow("sl-5", "conv-x", "i-1"),
		sessionLinkRow("sl-6", "conv-2", "i-other"),
	}, nil)

	got, err := SessionLinks().ListSessionIssues(rig.ctx, boardUser, "conv-1")

	require.NoError(t, err)
	assert.Equal(t, []SessionIssueView{
		{SyncID: "i-2", Title: "卡二", Stage: "done"},
		{SyncID: "i-1", Title: "卡一", Stage: "doing", OtherSessionCount: 1},
	}, got)
}

// 会话没有保存：什么都不列，也不去读看板。
func TestListSessionIssues_GivenAnUnsavedSession_ThenEmpty(t *testing.T) {
	rig := newSessionLinkRig(t)
	got, err := SessionLinks().ListSessionIssues(rig.ctx, boardUser, "conv-x")
	require.NoError(t, err)
	assert.Equal(t, []SessionIssueView{}, got)
}

// 搜索可关联的任务：范围是会话的项目及其子项目，会话没有项目时是全部；已关联的打勾。
func TestSearchSessionIssues_ScopesToTheSessionsProjectAndMarksLinkedOnes(t *testing.T) {
	rows := []*sync_entity.SyncObject{
		projectRow(t, "p-a", "甲", ""), projectRow(t, "p-a1", "甲一", "p-a"), projectRow(t, "p-b", "乙", ""),
		withPayload(t, issueRow(t, "i-1", "修网关超时", "todo", "p-a"), map[string]any{"position": 1}),
		withPayload(t, issueRow(t, "i-2", "网关文档", "todo", "p-a1"), map[string]any{"position": 2}),
		withPayload(t, issueRow(t, "i-3", "网关限流", "todo", "p-b"), map[string]any{"position": 3}),
		withPayload(t, issueRow(t, "i-4", "别的", "todo", "p-a"), map[string]any{"position": 4}),
	}
	rig := newSessionLinkRig(t)
	rig.object.EXPECT().ListByKinds(gomock.Any(), boardUser, boardReadKinds).Return(rows, nil).Times(2)
	rig.object.EXPECT().ListByKinds(gomock.Any(), boardUser, []string{syncwire.KindSessionIssueLink}).
		Return([]*sync_entity.SyncObject{sessionLinkRow("sl-1", "conv-1", "i-2")}, nil).Times(2)

	got, err := SessionLinks().SearchSessionIssues(rig.ctx, boardUser, "conv-1", " 网关 ")
	require.NoError(t, err)
	assert.Equal(t, []SessionIssueCandidate{
		{SyncID: "i-1", Title: "修网关超时", Stage: "todo"},
		{SyncID: "i-2", Title: "网关文档", Stage: "todo", Linked: true},
	}, got)

	got, err = SessionLinks().SearchSessionIssues(rig.ctx, boardUser, "conv-2", "网关")
	require.NoError(t, err)
	assert.Len(t, got, 3)

	got, err = SessionLinks().SearchSessionIssues(rig.ctx, boardUser, "conv-x", "网关")
	require.NoError(t, err)
	assert.Equal(t, []SessionIssueCandidate{}, got)
}

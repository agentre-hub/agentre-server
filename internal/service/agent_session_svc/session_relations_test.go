package agent_session_svc

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/agent_session_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo/mock_agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
)

const relUser int64 = 7

type relationsFixture struct {
	summaries *mock_agent_session_repo.MockSummaryRepo
	saved     *mock_agent_session_repo.MockCleanupRepo
	objects   *mock_sync_repo.MockSyncObjectRepo
}

func setupRelations(t *testing.T) relationsFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := relationsFixture{
		summaries: mock_agent_session_repo.NewMockSummaryRepo(ctrl),
		saved:     mock_agent_session_repo.NewMockCleanupRepo(ctrl),
		objects:   mock_sync_repo.NewMockSyncObjectRepo(ctrl),
	}
	prevSummary, prevSaved, prevObjects := agent_session_repo.Summary(), agent_session_repo.Cleanup(), sync_repo.SyncObject()
	agent_session_repo.RegisterSummary(f.summaries)
	agent_session_repo.RegisterCleanup(f.saved)
	sync_repo.RegisterSyncObject(f.objects)
	t.Cleanup(func() {
		agent_session_repo.RegisterSummary(prevSummary)
		agent_session_repo.RegisterCleanup(prevSaved)
		sync_repo.RegisterSyncObject(prevObjects)
	})
	return f
}

func dispatchRow(t *testing.T, syncID string, p syncwire.SessionDispatchPayload) *sync_entity.SyncObject {
	return &sync_entity.SyncObject{UserID: relUser, Kind: syncwire.KindSessionDispatch, SyncID: syncID, Payload: mustJSON(t, p)}
}

func (f relationsFixture) givenSaved(rows ...*agent_session_entity.SessionSummary) {
	f.saved.EXPECT().ListSavedByConversationIDs(gomock.Any(), relUser, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, ids []string) ([]*agent_session_entity.SessionSummary, error) {
			var out []*agent_session_entity.SessionSummary
			for _, row := range rows {
				for _, id := range ids {
					if row.ConversationID == id {
						out = append(out, row)
						break
					}
				}
			}
			return out, nil
		})
}

func (f relationsFixture) givenAgents(names map[string]string) {
	f.objects.EXPECT().FindMany(gomock.Any(), relUser, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, ids []string) (map[string]*sync_entity.SyncObject, error) {
			out := map[string]*sync_entity.SyncObject{}
			for _, id := range ids {
				if name, ok := names[id]; ok {
					out[id] = &sync_entity.SyncObject{Kind: syncwire.KindAgent, SyncID: id, Payload: `{"name":"` + name + `"}`}
				}
			}
			return out, nil
		})
}

// 标题是对方会话自己的标题；对方没保存在账号里（那一端留空，或标识在账号里找不到）时如实标出，
// 不交出标识，也不编标题。
func TestSessionRelations_DispatchesShowTheOtherSessionOrSayItIsNotSaved(t *testing.T) {
	f := setupRelations(t)
	now := time.Now().UnixMilli()
	f.objects.EXPECT().ListSessionDispatches(gomock.Any(), relUser, "self").Return([]*sync_entity.SyncObject{
		dispatchRow(t, "d-1", syncwire.SessionDispatchPayload{DispatcherConversationID: "boss", DispatchedConversationID: "self",
			Method: syncwire.DispatchMethodAgentCall, Status: syncwire.DispatchStatusRunning, StartedAt: 1000}),
		dispatchRow(t, "d-2", syncwire.SessionDispatchPayload{DispatchedConversationID: "self",
			Method: syncwire.DispatchMethodAgrctlSend, Status: syncwire.DispatchStatusCompleted, StartedAt: 2000, FinishedAt: 5000}),
		dispatchRow(t, "d-3", syncwire.SessionDispatchPayload{DispatcherConversationID: "self", DispatchedConversationID: "child",
			Method: syncwire.DispatchMethodAgrctlSend, Status: syncwire.DispatchStatusCompleted, StartedAt: 2000, FinishedAt: 5000}),
		dispatchRow(t, "d-4", syncwire.SessionDispatchPayload{DispatcherConversationID: "self", DispatchedConversationID: "unknown",
			Method: syncwire.DispatchMethodAgrctlSend, Status: syncwire.DispatchStatusRunning, StartedAt: now - 60_000}),
		{Kind: syncwire.KindSessionDispatch, SyncID: "broken", Payload: `broken`},
	}, nil)
	f.givenSaved(
		&agent_session_entity.SessionSummary{ConversationID: "self"},
		&agent_session_entity.SessionSummary{ConversationID: "boss", Title: "排期", AgentSyncID: "a-1"},
		&agent_session_entity.SessionSummary{ConversationID: "child", Title: "修导出"},
	)
	f.givenAgents(map[string]string{"a-1": "Eva"})

	got, err := Relations().SessionRelations(context.Background(), relUser, "self")

	require.NoError(t, err)
	assert.Equal(t, []DispatchView{
		{SyncID: "d-1", Peer: RelatedSession{ConversationID: "boss", Title: "排期", AgentName: "Eva"},
			Method: "agent_call", Status: "running", StartedAt: 1000, DurationMs: got.DispatchedBy[0].DurationMs},
		{SyncID: "d-2", Method: "agrctl_send", Status: "completed", StartedAt: 2000, DurationMs: 3000},
	}, got.DispatchedBy)
	require.Len(t, got.Dispatched, 2)
	assert.Equal(t, DispatchView{SyncID: "d-3", Peer: RelatedSession{ConversationID: "child", Title: "修导出"},
		Method: "agrctl_send", Status: "completed", StartedAt: 2000, DurationMs: 3000}, got.Dispatched[0])
	assert.Equal(t, RelatedSession{}, got.Dispatched[1].Peer, "账号里找不到的标识不交出去")
	assert.GreaterOrEqual(t, got.Dispatched[1].DurationMs, int64(60_000), "还没结束的算到现在")
	assert.Empty(t, got.Sharing, "自己没有目录可比")
}

// 同一台机器、同一个目录、正在跑的其他会话。范围在查询里就限定到本账号与这台机器。
func TestSessionRelations_SharingIsTheRunningSessionsInTheSameDirectoryOfTheSameMachine(t *testing.T) {
	f := setupRelations(t)
	f.objects.EXPECT().ListSessionDispatches(gomock.Any(), relUser, "self").Return(nil, nil)
	f.givenSaved(&agent_session_entity.SessionSummary{ConversationID: "self", MachineFingerprint: "fp-1", Cwd: "/srv/work"})
	f.summaries.EXPECT().ListSummariesPage(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, q agent_session_repo.SummaryPageQuery) ([]*agent_session_entity.SessionSummary, error) {
			assert.Equal(t, relUser, q.UserID)
			assert.Equal(t, agent_session_repo.AttentionRunning, q.Attention)
			assert.Equal(t, "fp-1", *q.MachineFingerprint)
			return []*agent_session_entity.SessionSummary{
				{ConversationID: "self", Cwd: "/srv/work"},
				{ConversationID: "same", Title: "同目录", AgentSyncID: "a-1", Cwd: "/srv/work", LifecycleState: "running"},
				{ConversationID: "asks", Title: "等着", Cwd: "/srv/work", LifecycleState: "running", WaitingForInput: true},
				{ConversationID: "other", Title: "别的目录", Cwd: "/srv/work2"},
				{ConversationID: "none", Title: "没报目录"},
			}, nil
		})
	f.givenAgents(map[string]string{"a-1": "Eva"})

	got, err := Relations().SessionRelations(context.Background(), relUser, "self")

	require.NoError(t, err)
	assert.Equal(t, []SharingView{
		{RelatedSession: RelatedSession{ConversationID: "same", Title: "同目录", AgentName: "Eva"}, Status: "running"},
		{RelatedSession: RelatedSession{ConversationID: "asks", Title: "等着"}, Status: "waiting"},
	}, got.Sharing)
	assert.Empty(t, got.DispatchedBy)
	assert.Empty(t, got.Dispatched)
}

// 没有目录可比（没报目录、不知道在哪台机器）与没有别的会话在跑，答案一样是空：不报错、不查机器，
// 看不出是哪一种。没保存在当前账号里的会话同样是空，派发记录也不交出。
func TestSessionRelations_GivenNothingToCompare_ThenEmptyAndIndistinguishable(t *testing.T) {
	for name, self := range map[string]*agent_session_entity.SessionSummary{
		"no directory": {ConversationID: "self", MachineFingerprint: "fp-1"},
		"no machine":   {ConversationID: "self", Cwd: "/srv/work"},
		"not saved":    {ConversationID: "someone-else"},
	} {
		t.Run(name, func(t *testing.T) {
			f := setupRelations(t)
			var rows []*sync_entity.SyncObject
			if name == "not saved" {
				rows = []*sync_entity.SyncObject{dispatchRow(t, "d-1", syncwire.SessionDispatchPayload{
					DispatcherConversationID: "self", Method: "agent_call", Status: "running", StartedAt: 1})}
			}
			f.objects.EXPECT().ListSessionDispatches(gomock.Any(), relUser, "self").Return(rows, nil)
			f.givenSaved(self)

			got, err := Relations().SessionRelations(context.Background(), relUser, "self")

			require.NoError(t, err)
			assert.Equal(t, SessionRelationsView{DispatchedBy: []DispatchView{}, Dispatched: []DispatchView{}, Sharing: []SharingView{}}, got)
		})
	}
}

// 目录随会话摘要到达：先没有、后来补上，每次都按库里当下的值算。
func TestSessionRelations_GivenTheDirectoryArrivesLater_ThenTheGroupAppears(t *testing.T) {
	f := setupRelations(t)
	f.objects.EXPECT().ListSessionDispatches(gomock.Any(), relUser, "self").Return(nil, nil).Times(2)
	self := &agent_session_entity.SessionSummary{ConversationID: "self", MachineFingerprint: "fp-desktop"}
	f.givenSaved(self)
	got, err := Relations().SessionRelations(context.Background(), relUser, "self")
	require.NoError(t, err)
	assert.Empty(t, got.Sharing)

	self.Cwd = "/Users/me/work"
	f.givenSaved(self)
	f.summaries.EXPECT().ListSummariesPage(gomock.Any(), gomock.Any()).Return([]*agent_session_entity.SessionSummary{
		{ConversationID: "same", Title: "同目录", Cwd: "/Users/me/work", LifecycleState: "running"},
	}, nil)
	got, err = Relations().SessionRelations(context.Background(), relUser, "self")
	require.NoError(t, err)
	assert.Equal(t, []SharingView{
		{RelatedSession: RelatedSession{ConversationID: "same", Title: "同目录"}, Status: "running"},
	}, got.Sharing)
}

func TestSessionRelations_GivenAReadFails_ThenItIsReported(t *testing.T) {
	f := setupRelations(t)
	boom := errors.New("db down")
	f.objects.EXPECT().ListSessionDispatches(gomock.Any(), relUser, "self").Return(nil, boom)
	_, err := Relations().SessionRelations(context.Background(), relUser, "self")
	require.ErrorIs(t, err, boom)
}

package agent_session_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/agent_session_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo/mock_agent_session_repo"
)

func TestLookupSaved_DedupesMapsAndOmitsUnknown(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockCleanup := mock_agent_session_repo.NewMockCleanupRepo(ctrl)
	agent_session_repo.RegisterCleanup(mockCleanup)
	t.Cleanup(func() { agent_session_repo.RegisterCleanup(agent_session_repo.NewCleanup()) })

	id1 := "00000000-0000-4000-8000-000000000001"
	id2 := "00000000-0000-4000-8000-000000000002"
	mockCleanup.EXPECT().
		ListSavedByConversationIDs(gomock.Any(), int64(7), []string{id1, id2}).
		Return([]*agent_session_entity.SessionSummary{
			{
				ConversationID:     id1,
				PeerFingerprint:    "fp-peer",
				MachineFingerprint: "fp-mac",
				Title:              "写审阅",
				AgentSyncID:        "agent-1",
				LifecycleState:     "running",
				WaitingForInput:    true,
				LastMessageAt:      1700000001000,
			},
		}, nil)

	views, err := New().LookupSaved(context.Background(), 7, []string{id1, id1, "", id2})
	require.NoError(t, err)
	require.Len(t, views, 1)
	assert.Equal(t, id1, views[0].ConversationID)
	assert.Equal(t, "fp-mac", views[0].MachineFingerprint)
	assert.Equal(t, "running", views[0].LifecycleState)
	assert.True(t, views[0].WaitingForInput)
	assert.Equal(t, int64(1700000001000), views[0].LastMessageAt)
}

func TestLookupSaved_EmptySkipsRepo(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockCleanup := mock_agent_session_repo.NewMockCleanupRepo(ctrl)
	agent_session_repo.RegisterCleanup(mockCleanup)
	t.Cleanup(func() { agent_session_repo.RegisterCleanup(agent_session_repo.NewCleanup()) })

	views, err := New().LookupSaved(context.Background(), 7, []string{"", "  "})
	require.NoError(t, err)
	assert.Empty(t, views)
}

func TestLookupSaved_RepoErrorPropagates(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockCleanup := mock_agent_session_repo.NewMockCleanupRepo(ctrl)
	agent_session_repo.RegisterCleanup(mockCleanup)
	t.Cleanup(func() { agent_session_repo.RegisterCleanup(agent_session_repo.NewCleanup()) })

	id1 := "00000000-0000-4000-8000-000000000001"
	mockCleanup.EXPECT().
		ListSavedByConversationIDs(gomock.Any(), int64(7), []string{id1}).
		Return(nil, errors.New("db down"))

	_, err := New().LookupSaved(context.Background(), 7, []string{id1})
	require.ErrorContains(t, err, "db down")
}

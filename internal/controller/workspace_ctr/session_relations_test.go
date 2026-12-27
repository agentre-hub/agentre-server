package workspace_ctr_test

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/service/agent_session_svc"
)

type stubRelationsSvc struct {
	userID       int64
	conversation string
	view         agent_session_svc.SessionRelationsView
}

func (s *stubRelationsSvc) SessionRelations(
	_ context.Context, userID int64, conversationID string,
) (agent_session_svc.SessionRelationsView, error) {
	s.userID, s.conversation = userID, conversationID
	return s.view, nil
}

// 账号取自会话；没保存的一端不带标识与标题；三组为空时是空数组。
func TestSessionRelations_TakesTheAccountFromTheSessionAndSaysWhoIsNotSaved(t *testing.T) {
	stub := &stubRelationsSvc{view: agent_session_svc.SessionRelationsView{
		Dispatched: []agent_session_svc.DispatchView{
			{SyncID: "d-1", Peer: agent_session_svc.RelatedSession{ConversationID: "c-2", Title: "修导出", AgentName: "Eva"},
				Method: "agent_call", Status: "completed", StartedAt: 1000, DurationMs: 3000},
			{SyncID: "d-2", Method: "agrctl_send", Status: "running", StartedAt: 1000, DurationMs: 9},
		},
		Sharing: []agent_session_svc.SharingView{
			{RelatedSession: agent_session_svc.RelatedSession{ConversationID: "c-3", Title: "同目录"}, Status: "waiting"},
		},
	}}
	server := newWorkspaceTestServer(t, &stubWorkspaceSvc{})
	agent_session_svc.SetRelations(stub)
	t.Cleanup(func() { agent_session_svc.SetRelations(agent_session_svc.New()) })
	cookie, _ := newSessionCookieWithCSRF(t, 7)

	resp := get(t, server.URL+"/v1/workspace/session-relations?user_id=9&conversation_id="+linkConversation, cookie.Value)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.JSONEq(t, `{"code":0,"msg":"success","data":{
		"dispatched_by":[],
		"dispatched":[
			{"sync_id":"d-1","conversation_id":"c-2","title":"修导出","agent_name":"Eva","method":"agent_call","status":"completed","started_at":1000,"duration_ms":3000},
			{"sync_id":"d-2","method":"agrctl_send","status":"running","started_at":1000,"duration_ms":9}],
		"sharing":[{"conversation_id":"c-3","title":"同目录","status":"waiting"}]}}`, string(body))
	assert.EqualValues(t, 7, stub.userID)
	assert.Equal(t, linkConversation, stub.conversation)

	assert.NotEqual(t, http.StatusOK, get(t, server.URL+"/v1/workspace/session-relations?conversation_id=x", cookie.Value).StatusCode)
}

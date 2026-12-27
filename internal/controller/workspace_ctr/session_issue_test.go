package workspace_ctr_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/service/issue_svc"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

const linkConversation = "3f2d1b7a-5c44-7a10-9e3b-6a1f0c2d4e88"

type sessionLinkCall struct {
	Op, Conversation, Arg string
	UserID                int64
}

// stubSessionLinkSvc 记下实际收到的入参，实现 issue_svc.SessionLinkSvc。
type stubSessionLinkSvc struct{ calls []sessionLinkCall }

func (s *stubSessionLinkSvc) record(op string, userID int64, conversationID, arg string) {
	s.calls = append(s.calls, sessionLinkCall{Op: op, UserID: userID, Conversation: conversationID, Arg: arg})
}

func (s *stubSessionLinkSvc) ListSessionIssues(_ context.Context, userID int64, conversationID string) ([]issue_svc.SessionIssueView, error) {
	s.record("list", userID, conversationID, "")
	return []issue_svc.SessionIssueView{{SyncID: "i-1", Title: "修网关", Stage: "doing", OtherSessionCount: 2}}, nil
}

func (s *stubSessionLinkSvc) SearchSessionIssues(_ context.Context, userID int64, conversationID, keyword string) ([]issue_svc.SessionIssueCandidate, error) {
	s.record("search", userID, conversationID, keyword)
	return []issue_svc.SessionIssueCandidate{{SyncID: "i-1", Title: "修网关", Stage: "doing", Linked: true}}, nil
}

func (s *stubSessionLinkSvc) LinkSessionIssue(_ context.Context, userID int64, conversationID, issueSyncID string) (*workspace_svc.OrgWriteResult, error) {
	s.record("link", userID, conversationID, issueSyncID)
	return &workspace_svc.OrgWriteResult{SyncID: "sl-1", Version: 42}, nil
}

func (s *stubSessionLinkSvc) CreateSessionIssue(_ context.Context, userID int64, conversationID, title string) (*workspace_svc.OrgWriteResult, error) {
	s.record("create", userID, conversationID, title)
	return &workspace_svc.OrgWriteResult{SyncID: "i-new", Version: 43}, nil
}

func (s *stubSessionLinkSvc) UnlinkSessionIssue(_ context.Context, userID int64, conversationID, issueSyncID string) error {
	s.record("unlink", userID, conversationID, issueSyncID)
	return nil
}

func newSessionLinkServer(t *testing.T) (string, *stubSessionLinkSvc, *http.Cookie, string) {
	t.Helper()
	stub := &stubSessionLinkSvc{}
	server := newWorkspaceTestServer(t, &stubWorkspaceSvc{})
	issue_svc.SetSessionLinks(stub)
	t.Cleanup(func() { issue_svc.SetSessionLinks(issue_svc.New()) })
	cookie, csrf := newSessionCookieWithCSRF(t, 7)
	return server.URL, stub, cookie, csrf
}

// 账号一律取自会话：请求体里伪造的身份字段不认。
func TestSessionIssueWrites_TakeTheAccountFromTheSession(t *testing.T) {
	base, stub, cookie, csrf := newSessionLinkServer(t)
	post := func(path, body string) string {
		resp := testutils.PostJSON(t, base+path, cookie.Value, csrf, body)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var got struct {
			SyncID string `json:"sync_id"`
		}
		testutils.DecodeEnvelope(t, resp, &got)
		return got.SyncID
	}
	assert.Equal(t, "sl-1", post("/v1/workspace/session-issues",
		`{"conversation_id":"`+linkConversation+`","issue_sync_id":"i-1","user_id":9}`))
	assert.Equal(t, "i-new", post("/v1/workspace/session-issues/create",
		`{"conversation_id":"`+linkConversation+`","title":"新任务"}`))
	post("/v1/workspace/session-issues/delete", `{"conversation_id":"`+linkConversation+`","issue_sync_id":"i-1"}`)

	assert.Equal(t, []sessionLinkCall{
		{Op: "link", UserID: 7, Conversation: linkConversation, Arg: "i-1"},
		{Op: "create", UserID: 7, Conversation: linkConversation, Arg: "新任务"},
		{Op: "unlink", UserID: 7, Conversation: linkConversation, Arg: "i-1"},
	}, stub.calls)
}

func TestSessionIssueReads_ReturnTheIssuesOfTheSession(t *testing.T) {
	base, stub, cookie, _ := newSessionLinkServer(t)

	var listed struct {
		Issues []map[string]any `json:"issues"`
	}
	testutils.DecodeEnvelope(t, get(t, base+"/v1/workspace/session-issues?conversation_id="+linkConversation, cookie.Value), &listed)
	assert.Equal(t, []map[string]any{
		{"sync_id": "i-1", "title": "修网关", "stage": "doing", "other_session_count": float64(2)},
	}, listed.Issues)

	var found struct {
		Issues []map[string]any `json:"issues"`
	}
	testutils.DecodeEnvelope(t, get(t, base+"/v1/workspace/session-issues/candidates?keyword=gate&conversation_id="+linkConversation, cookie.Value), &found)
	assert.Equal(t, []map[string]any{
		{"sync_id": "i-1", "title": "修网关", "stage": "doing", "linked": true},
	}, found.Issues)
	assert.Equal(t, []sessionLinkCall{
		{Op: "list", UserID: 7, Conversation: linkConversation},
		{Op: "search", UserID: 7, Conversation: linkConversation, Arg: "gate"},
	}, stub.calls)
}

// 会话标识不是 UUID 时在契约上就挡住。
func TestSessionIssues_GivenAMalformedConversation_ThenRefusedAtTheContract(t *testing.T) {
	base, stub, cookie, csrf := newSessionLinkServer(t)
	resp := testutils.PostJSON(t, base+"/v1/workspace/session-issues", cookie.Value, csrf,
		`{"conversation_id":"x","issue_sync_id":"i-1"}`)
	assert.NotEqual(t, http.StatusOK, resp.StatusCode)
	assert.NotEqual(t, http.StatusOK, get(t, base+"/v1/workspace/session-issues?conversation_id=x", cookie.Value).StatusCode)
	assert.Empty(t, stub.calls)
}

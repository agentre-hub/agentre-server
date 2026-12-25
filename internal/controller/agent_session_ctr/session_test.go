package agent_session_ctr_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/testutils"

	"github.com/agentre-hub/agentre-server/internal/api"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/service/agent_session_svc"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
)

const testCookieName = "server_session"

// testConversationID 是一条对话的全局标识（UUIDv7 的规范形式）。
const testConversationID = "3f2d1b7a-5c44-7a10-9e3b-6a1f0c2d4e88"

// stubWorkspaceSvc 只实现 agent_session_svc.SessionReadSvc——agent_session_ctr 用到的就是这
// 三个方法。router.go 把 agent_session_ctr 与 workspace_ctr 绑在同一棵路由树上，但两者
// 各取各的那一片：组织面那 12 个方法仍走 agent_session_svc.Default() 的真实实现，
// 本包的测试不碰那些路由，因此不需要替身。
type stubWorkspaceSvc struct {
	index      agent_session_svc.SessionIndexPage
	indexErr   error
	indexInput agent_session_svc.SessionIndexQuery
	// markReadInput 记 (账号, conversation_id)：控制器只负责把它们原样转下去。
	markReadInput [2]string
	markReadAt    int64
	markReadErr   error

	page       agent_session_svc.TranscriptPage
	transcript agent_session_svc.TranscriptQuery

	attentionCounts      agent_session_repo.AttentionCounts
	attentionCountUserID int64
	attentionCountErr    error

	lookupUserID int64
	lookupIDs    []string
	lookupItems  []agent_session_svc.SavedSessionSummaryView
	lookupErr    error
}

func (s *stubWorkspaceSvc) SessionIndex(
	_ context.Context, in agent_session_svc.SessionIndexQuery,
) (agent_session_svc.SessionIndexPage, error) {
	s.indexInput = in
	if s.indexErr != nil {
		return agent_session_svc.SessionIndexPage{}, s.indexErr
	}
	return s.index, nil
}

func (s *stubWorkspaceSvc) MarkSessionRead(
	_ context.Context, userID int64, conversationID string,
) (int64, error) {
	s.markReadInput = [2]string{strconv.FormatInt(userID, 10), conversationID}
	if s.markReadErr != nil {
		return 0, s.markReadErr
	}
	return s.markReadAt, nil
}

func (s *stubWorkspaceSvc) Transcript(
	_ context.Context, in agent_session_svc.TranscriptQuery,
) (agent_session_svc.TranscriptPage, error) {
	s.transcript = in
	return s.page, nil
}

func (s *stubWorkspaceSvc) AttentionCounts(
	_ context.Context, userID int64,
) (agent_session_repo.AttentionCounts, error) {
	s.attentionCountUserID = userID
	if s.attentionCountErr != nil {
		return agent_session_repo.AttentionCounts{}, s.attentionCountErr
	}
	return s.attentionCounts, nil
}

func (s *stubWorkspaceSvc) LookupSaved(
	_ context.Context, userID int64, ids []string,
) ([]agent_session_svc.SavedSessionSummaryView, error) {
	s.lookupUserID = userID
	s.lookupIDs = append([]string(nil), ids...)
	if s.lookupErr != nil {
		return nil, s.lookupErr
	}
	return s.lookupItems, nil
}

var _ agent_session_svc.SessionReadSvc = (*stubWorkspaceSvc)(nil)

func newMirrorTestServer(t *testing.T, stub *stubWorkspaceSvc) *httptest.Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	agent_session_svc.SetSessionRead(stub)
	t.Cleanup(func() { agent_session_svc.SetSessionRead(agent_session_svc.New()) })
	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))

	testMux := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{
		Cfg: &bootstrap.ServerConfig{},
	}).Router(context.Background(), testMux.Router))
	server := httptest.NewServer(testMux.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)
	return server
}

func newSessionCookie(t *testing.T, userID int64) *http.Cookie {
	t.Helper()
	cookie, _ := newSessionCookieWithCSRF(t, userID)
	return cookie
}

// 写方法要带 CSRF 头：本组的 session 分支与 SessionAuth()+CSRF() 走同一条判据
// （session_or_device_auth.go）。
func newSessionCookieWithCSRF(t *testing.T, userID int64) (*http.Cookie, string) {
	t.Helper()
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), userID)
	require.NoError(t, err)
	return &http.Cookie{Name: testCookieName, Value: sid}, sess.CSRFToken
}

func get(t *testing.T, url, cookie string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	require.NoError(t, err)
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: testCookieName, Value: cookie})
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// 摘要必须带 conversation_id（身份）与两个指纹（来源 / 承载机器），少了它详情页
// 既定位不到这条对话，也发不出消息。
// 不带 scope 时给的是组骨架：每组带自己的真数，顶栏那个数是账号级的（决策 10）。
func TestSavedSessions_GroupSkeletonCarriesTotalsAndIdentity(t *testing.T) {
	stub := &stubWorkspaceSvc{index: agent_session_svc.SessionIndexPage{
		Total: 137,
		Groups: []agent_session_svc.SessionIndexGroup{{
			Scope: "agent:agent-1", Total: 9, HasMore: true, Cursor: "1700.42",
			Items: []agent_session_svc.SavedSessionSummaryView{{
				ConversationID:  testConversationID,
				PeerFingerprint: "fp-browser-1", MachineFingerprint: "fp-daemon-1",
				Title:       "调试登录页",
				AgentSyncID: "agent-1", ProjectSyncID: "proj-1", BackendType: "claude_code",
				LifecycleState: "waiting_for_input", WaitingForInput: true, LastMessageAt: 12345,
				CLIModelMode: "fixed", CLIModel: "claude-opus-4-7",
			}},
		}},
	}}
	server := newMirrorTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/agent-sessions?axis=agent", cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var got struct {
		Total  int64 `json:"total"`
		Groups []struct {
			Scope   string `json:"scope"`
			Total   int64  `json:"total"`
			Cursor  string `json:"cursor"`
			HasMore bool   `json:"has_more"`
			Items   []struct {
				ConversationID    string `json:"conversation_id"`
				PeerFingerprint   string `json:"peer_fingerprint"`
				DeviceFingerprint string `json:"device_fingerprint"`
				Title             string `json:"title"`
				AgentSyncID       string `json:"agent_sync_id"`
				ProjectSyncID     string `json:"project_sync_id"`
				BackendType       string `json:"backend_type"`
				LifecycleState    string `json:"lifecycle_state"`
				WaitingForInput   bool   `json:"waiting_for_input"`
				LastMessageAt     int64  `json:"last_message_at"`
				CLIModelMode      string `json:"cli_model_mode"`
				CLIModel          string `json:"cli_model"`
			} `json:"items"`
		} `json:"groups"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	assert.EqualValues(t, 137, got.Total)
	require.Len(t, got.Groups, 1)
	group := got.Groups[0]
	assert.Equal(t, "agent:agent-1", group.Scope)
	assert.EqualValues(t, 9, group.Total)
	assert.Equal(t, "1700.42", group.Cursor)
	assert.True(t, group.HasMore)
	require.Len(t, group.Items, 1)
	item := group.Items[0]
	assert.Equal(t, "fp-browser-1", item.PeerFingerprint)
	assert.Equal(t, "fp-daemon-1", item.DeviceFingerprint)
	assert.Equal(t, testConversationID, item.ConversationID)
	assert.Equal(t, "调试登录页", item.Title)
	assert.Equal(t, "agent-1", item.AgentSyncID)
	assert.Equal(t, "proj-1", item.ProjectSyncID)
	assert.Equal(t, "claude_code", item.BackendType)
	assert.Equal(t, "waiting_for_input", item.LifecycleState)
	assert.True(t, item.WaitingForInput)
	assert.EqualValues(t, 12345, item.LastMessageAt)
	// 网页详情页落库的 CLI 自带模型选择只从这一行读得到（键名是前后端契约）。
	assert.Equal(t, "fixed", item.CLIModelMode)
	assert.Equal(t, "claude-opus-4-7", item.CLIModel)
	assert.EqualValues(t, 7, stub.indexInput.UserID)
	assert.Equal(t, agent_session_svc.AxisAgent, stub.indexInput.Axis)
}

// 四组入参原样到达 service：轴、组、游标、两个大小、搜索词与筛选。控制器不判定
// 任何一样（夹取与合法性都在 service），因此这里盯的就是「一个都不能丢」。
func TestSavedSessions_PassesEveryQueryParamThrough(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newMirrorTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+
		"/v1/agent-sessions?axis=project&scope=project%3Aproj-1&cursor=1700.42"+
		"&limit=20&per_group=3&q=%E7%99%BB%E5%BD%95&filter=running", cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	assert.Equal(t, agent_session_svc.AxisProject, stub.indexInput.Axis)
	assert.Equal(t, "project:proj-1", stub.indexInput.Scope)
	assert.Equal(t, "1700.42", stub.indexInput.Cursor)
	assert.Equal(t, 20, stub.indexInput.Limit)
	assert.Equal(t, 3, stub.indexInput.PerGroup)
	assert.Equal(t, "登录", stub.indexInput.Search)
	assert.Equal(t, agent_session_svc.SessionFilterRunning, stub.indexInput.Filter)
}

// 带 scope 时给的是这一组的行（不是组骨架），游标与 has_more 在顶层。
func TestSavedSessions_ScopedReadReturnsRowsAtTopLevel(t *testing.T) {
	stub := &stubWorkspaceSvc{index: agent_session_svc.SessionIndexPage{
		Total: 9, Cursor: "1600.41", HasMore: true,
		Items: []agent_session_svc.SavedSessionSummaryView{
			{PeerFingerprint: "fp-a", ConversationID: testConversationID},
		},
	}}
	server := newMirrorTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/agent-sessions?axis=machine&scope=machine%3Afp-a", cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var got struct {
		Total   int64 `json:"total"`
		Cursor  string
		HasMore bool       `json:"has_more"`
		Groups  []struct{} `json:"groups"`
		Items   []struct {
			PeerFingerprint string `json:"peer_fingerprint"`
		} `json:"items"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	assert.Empty(t, got.Groups)
	require.Len(t, got.Items, 1)
	assert.Equal(t, "fp-a", got.Items[0].PeerFingerprint)
	assert.True(t, got.HasMore)
	assert.EqualValues(t, 9, got.Total)
}

// 认不出来的轴 / 筛选值在绑定这一层就被拒，不会带着一个空轴走到 service。
func TestSavedSessions_RejectsUnknownAxisAndFilter(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newMirrorTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	for _, query := range []string{"?axis=banana", "?filter=banana", "?filter=waiting"} {
		resp := get(t, server.URL+"/v1/agent-sessions"+query, cookie.Value)
		assert.NotEqual(t, http.StatusOK, resp.StatusCode, "query %s 该被拒", query)
	}
}

// 未登录请求（无 cookie、无 Bearer）被 SessionOrDeviceAuth 拒绝。
func TestSavedSessions_UnauthenticatedRejected(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newMirrorTestServer(t, stub)

	resp := get(t, server.URL+"/v1/agent-sessions", "")
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

// 转录按游标翻页：请求里的 peer_fingerprint / session_id / cursor / limit 原样
// 到达 service，应答带回一页帧与新游标。
func TestTranscript_PagesByCursor(t *testing.T) {
	stub := &stubWorkspaceSvc{page: agent_session_svc.TranscriptPage{
		Frames: []agent_session_svc.TranscriptFrameView{
			{Seq: 6, Method: "session.notify", Params: json.RawMessage(`{"text":"hi"}`)},
		},
		Cursor: 6, HasMore: true,
	}}
	server := newMirrorTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/agent-sessions/transcript?conversation_id="+testConversationID+"&cursor=5&limit=1",
		cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var got struct {
		Frames []struct {
			Seq    int64           `json:"seq"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		} `json:"frames"`
		Cursor  int64 `json:"cursor"`
		HasMore bool  `json:"has_more"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	require.Len(t, got.Frames, 1)
	assert.EqualValues(t, 6, got.Frames[0].Seq)
	assert.Equal(t, "session.notify", got.Frames[0].Method)
	assert.JSONEq(t, `{"text":"hi"}`, string(got.Frames[0].Params))
	assert.EqualValues(t, 6, got.Cursor)
	assert.True(t, got.HasMore)

	assert.Equal(t, testConversationID, stub.transcript.ConversationID)
	assert.EqualValues(t, 5, stub.transcript.AfterSeq)
	assert.Equal(t, 1, stub.transcript.Limit)
	assert.EqualValues(t, 7, stub.transcript.UserID)
}

// direction=backward 走反向读：cursor 改作**排他上界**送进 BeforeSeq，而不是
// AfterSeq —— 送错那一个，服务端会从这条对话的开头往后翻，正好相反。
// 应答上多出 oldest_seq / has_before 两列供往上翻。
func TestTranscript_BackwardReadsTheTail(t *testing.T) {
	stub := &stubWorkspaceSvc{page: agent_session_svc.TranscriptPage{
		Frames: []agent_session_svc.TranscriptFrameView{
			{Seq: 10, Method: "runtime.event", Params: json.RawMessage(`{"a":1}`)},
			{Seq: 12, Method: "runtime.event", Params: json.RawMessage(`{"a":2}`)},
		},
		Cursor: 12, OldestSeq: 10, HasBefore: true,
	}}
	server := newMirrorTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/agent-sessions/transcript?conversation_id="+testConversationID+
		"&cursor=20&direction=backward", cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var got struct {
		Cursor    int64 `json:"cursor"`
		OldestSeq int64 `json:"oldest_seq"`
		HasBefore bool  `json:"has_before"`
		HasMore   bool  `json:"has_more"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	assert.EqualValues(t, 12, got.Cursor, "cursor 在两个方向上同义：这一页最新那条")
	assert.EqualValues(t, 10, got.OldestSeq)
	assert.True(t, got.HasBefore)
	assert.False(t, got.HasMore, "has_more 只对正向有意义")

	assert.True(t, stub.transcript.Backward)
	assert.EqualValues(t, 20, stub.transcript.BeforeSeq)
	assert.Zero(t, stub.transcript.AfterSeq, "反向时 AfterSeq 不能被顺手填上")
}

// direction 缺省 = 正向，与今天逐字一致（这一条与既有 TestTranscript_PagesByCursor
// 一起把「没传 direction 的老调用方行为不变」钉住）。
func TestTranscript_DefaultDirectionStaysForward(t *testing.T) {
	stub := &stubWorkspaceSvc{page: agent_session_svc.TranscriptPage{Cursor: 5}}
	server := newMirrorTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/agent-sessions/transcript?conversation_id="+testConversationID+"&cursor=5",
		cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.False(t, stub.transcript.Backward)
	assert.EqualValues(t, 5, stub.transcript.AfterSeq)
	assert.Zero(t, stub.transcript.BeforeSeq)
}

// 认不出的 direction 是错，不是「当成正向」：悄悄退回默认会让调用方以为自己拿到的
// 是尾巴，其实拿的是开头。
func TestTranscript_RejectsUnknownDirection(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newMirrorTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/agent-sessions/transcript?conversation_id="+testConversationID+
		"&direction=sideways", cookie.Value)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Zero(t, stub.transcript.UserID, "校验没过就不该走到 service")
}

// conversation_id 缺失、或拿旧的整数会话号来寻址时，请求校验直接拒绝，走不到
// service —— 换判据必须真的换掉：旧值在这里认不出任何一条对话，静默地读回空转录
// 比一个 400 难查得多。
func TestTranscript_RequiresACanonicalConversationID(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newMirrorTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	for _, query := range []string{"", "?conversation_id=42", "?conversation_id=sess-9"} {
		resp := get(t, server.URL+"/v1/agent-sessions/transcript"+query, cookie.Value)
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "query: %q", query)
	}
	assert.Zero(t, stub.transcript.UserID, "校验没过就不该走到 service")
}

// ── 标记已读（2026-08-20 对话页 UI/UX 改版）─────────────────────────────────

// 身份键原样转给 service，账号取自会话而不是请求体；响应回落定的那个时刻，
// 供客户端就地覆盖那一行（刚打开的那条当场就该不再是未读）。
func TestMarkSessionRead_PassesIdentityThroughAndReturnsTheStampedTime(t *testing.T) {
	stub := &stubWorkspaceSvc{markReadAt: 1_700_000_000_123}
	server := newMirrorTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	resp := postJSON(t, server.URL+"/v1/agent-sessions/read", cookie.Value, csrf,
		`{"conversation_id":"`+testConversationID+`"}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var got struct {
		LastReadAt int64 `json:"last_read_at"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	assert.EqualValues(t, 1_700_000_000_123, got.LastReadAt)
	assert.Equal(t, [2]string{"7", testConversationID}, stub.markReadInput)
}

// 请求体里**没有**时刻这个字段：客户端的钟不可信，而这个时刻要跟服务端自己记的
// updated_at 相比。多传一个 last_read_at 也不会被采信。
func TestMarkSessionRead_IgnoresAnyClientSuppliedTime(t *testing.T) {
	stub := &stubWorkspaceSvc{markReadAt: 42}
	server := newMirrorTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	resp := postJSON(t, server.URL+"/v1/agent-sessions/read", cookie.Value, csrf,
		`{"conversation_id":"`+testConversationID+`","last_read_at":999999}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var got struct {
		LastReadAt int64 `json:"last_read_at"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	assert.EqualValues(t, 42, got.LastReadAt)
}

// 身份缺失、或给的是旧的整数会话号，都在绑定这一层就被拒：一条标不到任何行的
// 「已读」不该静默成功。
func TestMarkSessionRead_RejectsAnythingThatIsNotAConversationID(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newMirrorTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	for _, body := range []string{
		`{}`,
		`{"conversation_id":""}`,
		`{"conversation_id":"42"}`,
		`{"peer_fingerprint":"fp-daemon-1","session_id":"sess-9"}`,
	} {
		resp := postJSON(t, server.URL+"/v1/agent-sessions/read", cookie.Value, csrf, body)
		assert.NotEqual(t, http.StatusOK, resp.StatusCode, "body: %s", body)
	}
	assert.Equal(t, [2]string{}, stub.markReadInput)
}

func postJSON(t *testing.T, url, cookie, csrf, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	// 真实浏览器给同源请求带这个头，加固层（middleware.originOK）据此放行。
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(&http.Cookie{Name: testCookieName, Value: cookie})
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// TestAttentionCount_CountsForTheAuthenticatedAccountOnly 守这条端点的账号作用域。
//
// 账号只由本组的鉴权圈定，请求里没有、也不该有任何身份参数：收一个 user_id 参数就是
// 把「数谁的对话」交给了调用方，而这条端点每次进任何页面都会被调到。
func TestAttentionCount_CountsForTheAuthenticatedAccountOnly(t *testing.T) {
	stub := &stubWorkspaceSvc{
		attentionCounts: agent_session_repo.AttentionCounts{
			NeedsAttention: 3, NeedsAttentionOnline: 2, Unread: 5,
		},
	}
	server := newMirrorTestServer(t, stub)

	req, err := http.NewRequest(http.MethodGet, server.URL+"/v1/agent-sessions/attention-count", nil)
	require.NoError(t, err)
	req.AddCookie(newSessionCookie(t, 7))
	resp, err := server.Client().Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.Equal(t, int64(7), stub.attentionCountUserID)
	assert.Contains(t, string(body), `"needs_attention":3`)
	assert.Contains(t, string(body), `"needs_attention_online":2`)
	assert.Contains(t, string(body), `"unread":5`)
}

// TestAttentionCount_ZeroIsAnAnswerNotAnOmission 守 0 说得出来。
//
// 侧栏那颗角标只在 > 0 时才画，所以 0 让它整个不出现 —— 那是对的。但字段必须**在**：
// 带 omitempty 的话，「没人等你」与「这次没问出来」在线上长得一模一样，而前端对这两种
// 情形该做的事不同。
func TestAttentionCount_ZeroIsAnAnswerNotAnOmission(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newMirrorTestServer(t, stub)

	req, err := http.NewRequest(http.MethodGet, server.URL+"/v1/agent-sessions/attention-count", nil)
	require.NoError(t, err)
	req.AddCookie(newSessionCookie(t, 7))
	resp, err := server.Client().Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Contains(t, string(body), `"needs_attention":0`)
	assert.Contains(t, string(body), `"needs_attention_online":0`)
	assert.Contains(t, string(body), `"unread":0`)
}

// 每一帧的发生时刻要出现在 HTTP 应答上。浏览器的转录是从帧现折的,除了这一列它没有
// 别的时刻可读 —— 少了它,控制台上每条消息都不显示时间,而同一条对话在桌面端有。
//
// **没有 omitempty**:0 与「字段不存在」在线上必须分得开,前者读作「对端没报过」而
// 如实不显示,后者是契约少了一格。
func TestTranscript_CarriesEachFramesCreatetime(t *testing.T) {
	stub := &stubWorkspaceSvc{page: agent_session_svc.TranscriptPage{
		Frames: []agent_session_svc.TranscriptFrameView{
			{Seq: 6, Method: "runtime.event", Params: json.RawMessage(`{"a":1}`), Createtime: 1_700_000_000_111},
			{Seq: 7, Method: "runtime.event", Params: json.RawMessage(`{"a":2}`)},
		},
		Cursor: 7,
	}}
	server := newMirrorTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/agent-sessions/transcript?conversation_id="+testConversationID,
		cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var got struct {
		Frames []struct {
			Seq        int64 `json:"seq"`
			Createtime int64 `json:"createtime"`
		} `json:"frames"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	require.Len(t, got.Frames, 2)
	assert.EqualValues(t, 1_700_000_000_111, got.Frames[0].Createtime)
	assert.Zero(t, got.Frames[1].Createtime, "对端没报过就是 0,不补一个当下")
}

// 单条对话精确认领是唯一会带 removed_device 的读：列表、组骨架和别的端点都没有这一格。
// 它在线上必须**缺席**而不是 null/空对象——前端按「有没有这一格」判断已移除。
func TestSavedSessions_ConversationLookupCarriesRemovedDeviceOnlyWhenRemoved(t *testing.T) {
	t.Run("已移除时带最后的名称", func(t *testing.T) {
		stub := &stubWorkspaceSvc{index: agent_session_svc.SessionIndexPage{
			Total: 1,
			Items: []agent_session_svc.SavedSessionSummaryView{{
				ConversationID:     testConversationID,
				PeerFingerprint:    "fp-browser",
				MachineFingerprint: "fp-removed",
				RemovedDevice:      &agent_session_svc.SavedSessionRemovedDeviceView{Name: "build-box"},
			}},
		}}
		server := newMirrorTestServer(t, stub)
		cookie := newSessionCookie(t, 7)

		resp := get(t, server.URL+"/v1/agent-sessions?conversation_id="+testConversationID, cookie.Value)
		assert.Equal(t, http.StatusOK, resp.StatusCode)

		var got struct {
			Items []struct {
				ConversationID string `json:"conversation_id"`
				RemovedDevice  *struct {
					Name string `json:"name"`
				} `json:"removed_device"`
			} `json:"items"`
		}
		testutils.DecodeEnvelope(t, resp, &got)
		require.Len(t, got.Items, 1)
		require.NotNil(t, got.Items[0].RemovedDevice)
		assert.Equal(t, "build-box", got.Items[0].RemovedDevice.Name)
	})

	t.Run("没移除时这一格整个不出现", func(t *testing.T) {
		stub := &stubWorkspaceSvc{index: agent_session_svc.SessionIndexPage{
			Total: 1,
			Items: []agent_session_svc.SavedSessionSummaryView{{
				ConversationID: testConversationID,
			}},
		}}
		server := newMirrorTestServer(t, stub)
		cookie := newSessionCookie(t, 7)

		resp := get(t, server.URL+"/v1/agent-sessions?conversation_id="+testConversationID, cookie.Value)
		assert.Equal(t, http.StatusOK, resp.StatusCode)

		var got struct {
			Items []map[string]json.RawMessage `json:"items"`
		}
		testutils.DecodeEnvelope(t, resp, &got)
		require.Len(t, got.Items, 1)
		assert.NotContains(t, got.Items[0], "removed_device")
	})
}

func TestLookupSessions_ValidationAndForwarding(t *testing.T) {
	stub := &stubWorkspaceSvc{
		lookupItems: []agent_session_svc.SavedSessionSummaryView{{
			ConversationID:     testConversationID,
			MachineFingerprint: "fp-mac",
			LifecycleState:     "running",
			WaitingForInput:    true,
			LastMessageAt:      1700000001000,
		}},
	}
	server := newMirrorTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	doPost := func(body string) *http.Response {
		req, err := http.NewRequest(http.MethodPost, server.URL+"/v1/agent-sessions/lookup", strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.AddCookie(cookie)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}

	// 空列表被校验拒绝
	assert.Equal(t, http.StatusBadRequest, doPost(`{"conversation_ids":[]}`).StatusCode)
	// 非 UUID 被校验拒绝
	assert.Equal(t, http.StatusBadRequest, doPost(`{"conversation_ids":["not-a-uuid"]}`).StatusCode)

	// 合法 UUID 正常转发并返回 SavedSessionItem
	resp := doPost(`{"conversation_ids":["` + testConversationID + `"]}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, int64(7), stub.lookupUserID)
	assert.Equal(t, []string{testConversationID}, stub.lookupIDs)

	var got struct {
		Items []struct {
			ConversationID    string `json:"conversation_id"`
			DeviceFingerprint string `json:"device_fingerprint"`
			LifecycleState    string `json:"lifecycle_state"`
			WaitingForInput   bool   `json:"waiting_for_input"`
		} `json:"items"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	require.Len(t, got.Items, 1)
	assert.Equal(t, testConversationID, got.Items[0].ConversationID)
	assert.Equal(t, "fp-mac", got.Items[0].DeviceFingerprint)
	assert.Equal(t, "running", got.Items[0].LifecycleState)
	assert.True(t, got.Items[0].WaitingForInput)
}

func TestSavedSessions_EmitsOriginOnlyWhenPresent(t *testing.T) {
	stub := &stubWorkspaceSvc{index: agent_session_svc.SessionIndexPage{
		Total: 3,
		Items: []agent_session_svc.SavedSessionSummaryView{
			{
				ConversationID: "01950000-0000-7000-8000-000000000001",
				Origin:         &agent_session_svc.SavedSessionOriginView{Kind: "app", Name: "状态面板"},
			},
			{
				ConversationID: "01950000-0000-7000-8000-000000000002",
				Origin:         &agent_session_svc.SavedSessionOriginView{Kind: "plugin", Name: "Telegram", Person: "小明"},
			},
			{
				ConversationID: "01950000-0000-7000-8000-000000000003",
			},
		},
	}}
	server := newMirrorTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/agent-sessions?axis=time&scope=time", cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var got struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	require.Len(t, got.Items, 3)

	assert.JSONEq(t, `{"kind":"app","name":"状态面板"}`, string(got.Items[0]["origin"]))
	assert.JSONEq(t, `{"kind":"plugin","name":"Telegram","person":"小明"}`, string(got.Items[1]["origin"]))
	assert.NotContains(t, got.Items[2], "origin")
}

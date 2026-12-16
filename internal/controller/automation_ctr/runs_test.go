package automation_ctr_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/api"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/personal_token_svc"
)

// noPersonalTokens 让个人 token 一律解析不出来：这组端点里不该有它们。
type noPersonalTokens struct {
	personal_token_svc.PersonalTokenSvc
}

func (noPersonalTokens) ResolveBearer(context.Context, string) (*device_svc.Principal, error) {
	return nil, device_svc.ErrBearerInvalid
}

// stubRunSvc 记下每一次调用，并按 field 返回预置的结果或错误。
type stubRunSvc struct {
	reports   []automation_svc.ReportRunsInput
	lists     []automation_svc.ListRunsInput
	lastRuns  []int64
	result    *syncwire.AutomationRunsResult
	list      *syncwire.AutomationRunsList
	last      *syncwire.AutomationLastRunsList
	reportErr error
	listErr   error
}

func (s *stubRunSvc) Report(_ context.Context, in automation_svc.ReportRunsInput) (*syncwire.AutomationRunsResult, error) {
	s.reports = append(s.reports, in)
	if s.reportErr != nil {
		return nil, s.reportErr
	}
	return s.result, nil
}

func (s *stubRunSvc) List(_ context.Context, in automation_svc.ListRunsInput) (*syncwire.AutomationRunsList, error) {
	s.lists = append(s.lists, in)
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.list, nil
}

func (s *stubRunSvc) LastRuns(_ context.Context, userID int64) (*syncwire.AutomationLastRunsList, error) {
	s.lastRuns = append(s.lastRuns, userID)
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.last, nil
}

// newRunRouter 装一棵真路由树：鉴权、只认桌面端、正文上限与绑定都是真的，只有服务层是替身。
func newRunRouter(t *testing.T, stub *stubRunSvc) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	automation_svc.SetRuns(stub)
	t.Cleanup(func() { automation_svc.SetRuns(nil) })
	testMux := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{
		Cfg:            &bootstrap.ServerConfig{},
		Bearer:         bearertest.Resolver{},
		PersonalTokens: noPersonalTokens{},
	}).Router(context.Background(), testMux.Router))
	return testMux.IRouter.(*gin.Engine)
}

func bearer(kind string) string {
	return bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 42, Kind: kind})
}

func serve(t *testing.T, engine *gin.Engine, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func envelope(t *testing.T, rec *httptest.ResponseRecorder) struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
} {
	t.Helper()
	var env struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env), rec.Body.String())
	return env
}

const runsBody = `{"runs":[{"run_uid":"01JRUN1","revision":2,"automation_sync_id":"01JAUTO1","status":"completed","trigger":"schedule","fired_at":1700000000000,"started_at":1700000001000,"finished_at":1700000008000,"duration_ms":7000,"item_count":1,"items":[{"title":"PR #1"}],"prompt":"review"}]}`

// Given 一台桌面端用自己的 access token 上报 When 收下 Then 服务层拿到的账号、设备与形态
// 全部来自凭据，请求体里夹带的身份字段不起作用。
func TestReportRuns_GivenADesktopBearer_ThenForwardedUnderTheCredentialsIdentity(t *testing.T) {
	stub := &stubRunSvc{result: &syncwire.AutomationRunsResult{Accepted: []string{"01JRUN1"}, Gone: []string{}}}
	engine := newRunRouter(t, stub)
	body := strings.Replace(runsBody, `{"runs"`, `{"user_id":99,"device_id":7,"runs"`, 1)

	rec := serve(t, engine, http.MethodPost, syncwire.PathAutomationRuns, bearer(device_entity.KindDesktop), body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, stub.reports, 1)
	assert.Equal(t, int64(7), stub.reports[0].UserID)
	assert.Equal(t, int64(42), stub.reports[0].DeviceID)
	assert.Equal(t, device_entity.KindDesktop, stub.reports[0].Kind)
	require.Len(t, stub.reports[0].Runs, 1)
	assert.Equal(t, "01JRUN1", stub.reports[0].Runs[0].RunUID)

	env := envelope(t, rec)
	assert.Equal(t, 0, env.Code)
	assert.JSONEq(t, `{"accepted":["01JRUN1"],"gone":[]}`, string(env.Data))
}

// Given cli 设备或个人 token When 上报 Then 403，且正文一个字节都不读：闸门在绑定之前。
func TestReportRuns_GivenACallerThatIsNotADesktop_ThenForbiddenBeforeBinding(t *testing.T) {
	stub := &stubRunSvc{}
	engine := newRunRouter(t, stub)

	rec := serve(t, engine, http.MethodPost, syncwire.PathAutomationRuns, bearer(device_entity.KindCLI), "{bad")
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Empty(t, stub.reports)

	rec = serve(t, engine, http.MethodPost, syncwire.PathAutomationRuns, "agr_pat_read", runsBody)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String(), "个人 token 进不了这一组")
	assert.Empty(t, stub.reports)
}

// Given 正文超过契约的 2 MiB When 上报 Then 413，服务层一次都没被调用。
func TestReportRuns_GivenAnOversizedBody_Then413(t *testing.T) {
	stub := &stubRunSvc{}
	engine := newRunRouter(t, stub)
	oversized := `{"runs":[{"run_uid":"` + strings.Repeat("a", syncwire.AutomationReportRequestLimit) + `"}]}`

	rec := serve(t, engine, http.MethodPost, syncwire.PathAutomationRuns, bearer(device_entity.KindDesktop), oversized)
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
	assert.Empty(t, stub.reports)
}

// Given 服务层拒了其中一条记录 When 上报 Then 状态码与那句「只点名 run_uid」的文案原样出去。
func TestReportRuns_GivenARejectedRun_ThenItsStatusAndMessage(t *testing.T) {
	stub := &stubRunSvc{reportErr: &automation_svc.RejectedError{
		Status: http.StatusBadRequest, Msg: "run 01JBAD: status is invalid",
	}}
	engine := newRunRouter(t, stub)

	rec := serve(t, engine, http.MethodPost, syncwire.PathAutomationRuns, bearer(device_entity.KindDesktop), runsBody)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	env := envelope(t, rec)
	assert.Equal(t, code.InvalidParameter, env.Code)
	assert.Equal(t, "run 01JBAD: status is invalid", env.Msg)

	// 「不是执行设备」是权限问题，业务码跟着状态走。
	stub.reportErr = &automation_svc.RejectedError{Status: http.StatusForbidden, Msg: "run 01JRUN1: nope"}
	rec = serve(t, engine, http.MethodPost, syncwire.PathAutomationRuns, bearer(device_entity.KindDesktop), runsBody)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Equal(t, code.Forbidden, envelope(t, rec).Code)
}

// Given 浏览器会话或设备 When 读一条自动化的记录 Then automation_sync_id 与 limit 原样转给
// 服务层，应答就是契约结构。
func TestListRuns_GivenAQuery_ThenForwarded(t *testing.T) {
	stub := &stubRunSvc{list: &syncwire.AutomationRunsList{Runs: []syncwire.AutomationRunReport{
		{RunUID: "01JRUN1", AutomationSyncID: "01JAUTO1", Status: "completed", Trigger: "schedule", Items: []syncwire.AutomationRunReportItem{}},
	}}}
	engine := newRunRouter(t, stub)

	rec := serve(t, engine, http.MethodGet,
		syncwire.PathAutomationRuns+"?automation_sync_id=01JAUTO1&limit=20",
		bearer(device_entity.KindAgentred), "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, stub.lists, 1)
	assert.Equal(t, int64(7), stub.lists[0].UserID)
	assert.Equal(t, "01JAUTO1", stub.lists[0].AutomationSyncID)
	assert.Equal(t, 20, stub.lists[0].Limit)
	assert.JSONEq(t, `{"runs":[{"run_uid":"01JRUN1","revision":0,"automation_sync_id":"01JAUTO1",`+
		`"status":"completed","trigger":"schedule","fired_at":0,"started_at":0,"finished_at":0,`+
		`"duration_ms":0,"item_count":0,"items":[],"prompt":"","reason":"","conversation_id":"",`+
		`"session_title":"","session_device_fingerprint":"","session_device_name":""}]}`,
		string(envelope(t, rec).Data))
}

// Given 没带 automation_sync_id When 读记录 Then 400：绑定层就挡住，服务层不会被调用。
func TestListRuns_GivenNoAutomationSyncID_Then400(t *testing.T) {
	stub := &stubRunSvc{}
	engine := newRunRouter(t, stub)

	rec := serve(t, engine, http.MethodGet, syncwire.PathAutomationRuns, bearer(device_entity.KindDesktop), "")
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Empty(t, stub.lists)
}

// Given 自动化已删除 When 读记录 Then 404 原样出去（服务层判的「不可见」）。
func TestListRuns_GivenADeletedAutomation_Then404(t *testing.T) {
	stub := &stubRunSvc{listErr: i18n.NewNotFoundError(context.Background(), code.NotFound)}
	engine := newRunRouter(t, stub)

	rec := serve(t, engine, http.MethodGet,
		syncwire.PathAutomationRuns+"?automation_sync_id=01JAUTO1", bearer(device_entity.KindDesktop), "")
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
}

// Given 浏览器会话 When 读每条自动化最近一次运行 Then 账号取自凭据。
func TestLastRuns_GivenACaller_ThenReadsThatAccount(t *testing.T) {
	stub := &stubRunSvc{last: &syncwire.AutomationLastRunsList{Runs: []syncwire.AutomationLastRun{
		{AutomationSyncID: "01JAUTO1", Status: "running", FiredAt: 1700000000000},
	}}}
	engine := newRunRouter(t, stub)

	rec := serve(t, engine, http.MethodGet, syncwire.PathAutomationLastRuns, bearer(device_entity.KindDesktop), "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []int64{7}, stub.lastRuns)
	assert.JSONEq(t, `{"runs":[{"automation_sync_id":"01JAUTO1","status":"running","fired_at":1700000000000}]}`,
		string(envelope(t, rec).Data))
}

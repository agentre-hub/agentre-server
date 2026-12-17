package automation_ctr_test

import (
	"context"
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
	"github.com/agentre-hub/agentre-server/internal/controller/automation_ctr"
	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// stubWebhookSvc 记下每一次调用，并按需返回预置的结果或错误。
type stubWebhookSvc struct {
	opens   []automation_svc.OpenWebhookInput
	rotates []automation_svc.OpenWebhookInput
	secrets []automation_svc.SetWebhookSecretInput
	ingests []automation_svc.IngestHookInput
	bodies  []string
	hook    *syncwire.AutomationWebhook
	eventID string
	err     error
}

func (s *stubWebhookSvc) Open(_ context.Context, in automation_svc.OpenWebhookInput) (*syncwire.AutomationWebhook, error) {
	s.opens = append(s.opens, in)
	if s.err != nil {
		return nil, s.err
	}
	return s.hook, nil
}

func (s *stubWebhookSvc) Rotate(_ context.Context, in automation_svc.OpenWebhookInput) (*syncwire.AutomationWebhook, error) {
	s.rotates = append(s.rotates, in)
	if s.err != nil {
		return nil, s.err
	}
	return s.hook, nil
}

func (s *stubWebhookSvc) SetSecret(_ context.Context, in automation_svc.SetWebhookSecretInput) (*syncwire.AutomationWebhook, error) {
	s.secrets = append(s.secrets, in)
	if s.err != nil {
		return nil, s.err
	}
	return s.hook, nil
}

func (s *stubWebhookSvc) Ingest(_ context.Context, in automation_svc.IngestHookInput) (string, error) {
	if in.Body != nil {
		body, err := io.ReadAll(in.Body)
		if err != nil {
			return "", err
		}
		s.bodies = append(s.bodies, string(body))
	}
	s.ingests = append(s.ingests, in)
	if s.err != nil {
		return "", s.err
	}
	return s.eventID, nil
}

// newWebhookRouter 装一棵真路由树：鉴权、限流、请求体上限与绑定都是真的，只有服务层是替身。
func newWebhookRouter(t *testing.T, stub *stubWebhookSvc) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	automation_svc.SetWebhooks(stub)
	t.Cleanup(func() { automation_svc.SetWebhooks(nil) })
	testMux := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{
		Cfg:            &bootstrap.ServerConfig{},
		Bearer:         bearertest.Resolver{},
		PersonalTokens: noPersonalTokens{},
	}).Router(context.Background(), testMux.Router))
	return testMux.IRouter.(*gin.Engine)
}

// Given 一台桌面端 When 查看地址 Then 服务层拿到凭据里的账号与请求体里的自动化，应答是
// 信封里的那一份数据，并且带 Cache-Control: no-store（地址与「设没设签名密钥」都不许缓存）。
func TestWebhookOpen_GivenADesktop_ThenAnsweredAndNotCached(t *testing.T) {
	stub := &stubWebhookSvc{hook: &syncwire.AutomationWebhook{
		URL: "https://app.example.com/v1/automations/hook/tok", HasSecret: true,
	}}
	engine := newWebhookRouter(t, stub)

	rec := serve(t, engine, http.MethodPost, syncwire.PathAutomationWebhook,
		bearer(device_entity.KindDesktop), `{"automation_sync_id":"01JAUTO1"}`)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	require.Len(t, stub.opens, 1)
	assert.Equal(t, automation_svc.OpenWebhookInput{UserID: 7, AutomationSyncID: "01JAUTO1"}, stub.opens[0])
	assert.Contains(t, string(envelope(t, rec).Data), `"has_secret":true`)

	rotated := serve(t, engine, http.MethodPost, syncwire.PathAutomationWebhookRotate,
		bearer(device_entity.KindDesktop), `{"automation_sync_id":"01JAUTO1"}`)
	require.Equal(t, http.StatusOK, rotated.Code, rotated.Body.String())
	require.Len(t, stub.rotates, 1)
	assert.Equal(t, "no-store", rotated.Header().Get("Cache-Control"))

	secret := serve(t, engine, http.MethodPost, syncwire.PathAutomationWebhookSecret,
		bearer(device_entity.KindDesktop), `{"automation_sync_id":"01JAUTO1","secret":"s3cr3t"}`)
	require.Equal(t, http.StatusOK, secret.Code, secret.Body.String())
	require.Len(t, stub.secrets, 1)
	assert.Equal(t, "s3cr3t", stub.secrets[0].Secret)
	assert.Equal(t, "no-store", secret.Header().Get("Cache-Control"))
}

// Given 服务层判定正文超限 When 打到入口 Then 413：正文大小的判定排在「这条地址收不收」
// 之后，所以它由服务层给出结论，控制器只把 ErrHookTooLarge 译成状态码。
func TestWebhookIngest_GivenAnOversizedBody_ThenTooLarge(t *testing.T) {
	stub := &stubWebhookSvc{err: automation_svc.ErrHookTooLarge}
	engine := newWebhookRouter(t, stub)

	req := httptest.NewRequest(http.MethodPost, automation_entity.WebhookPathPrefix+"tok", strings.NewReader("{}"))
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	assert.NotContains(t, rec.Body.String(), "token")
}

// Given 不认识的 token When 打到入口 Then 404，正文与「自动化停用 / 关掉 Webhook」逐字节
// 相同：试地址的人分辨不出这个 token 是否曾经存在。
func TestWebhookIngest_GivenAnyRejectedAddress_ThenTheSameNotFoundBody(t *testing.T) {
	stub := &stubWebhookSvc{err: automation_svc.ErrHookNotFound}
	engine := newWebhookRouter(t, stub)
	path := automation_entity.WebhookPathPrefix + "tok"

	first := httptest.NewRecorder()
	engine.ServeHTTP(first, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`)))
	second := httptest.NewRecorder()
	engine.ServeHTTP(second, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"different":true}`)))

	require.Equal(t, http.StatusNotFound, first.Code)
	assert.Equal(t, first.Body.String(), second.Body.String(), "同一个 404，正文必须逐字节相同")
	assert.NotContains(t, first.Body.String(), "tok", "响应里不回显地址")
}

// Given 设了签名密钥而签名不对 When 打到入口 Then 401；服务层一次 Enqueue 都不做。
func TestWebhookIngest_GivenABadSignature_ThenUnauthorized(t *testing.T) {
	stub := &stubWebhookSvc{err: automation_svc.ErrHookUnauthorized}
	engine := newWebhookRouter(t, stub)

	req := httptest.NewRequest(http.MethodPost, automation_entity.WebhookPathPrefix+"tok",
		strings.NewReader(`{"action":"opened"}`))
	req.Header.Set("X-Hub-Signature-256", "sha256=deadbeef")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Len(t, stub.ingests, 1)
	assert.Equal(t, "sha256=deadbeef", stub.ingests[0].Signature)
}

// Given 一次合法的投递 When 打到入口 Then 202 与契约里那一份裸 JSON（不是信封），并且
// 请求头只留下能说明事件的几个：签名、Cookie、Authorization 一律不进事件。
func TestWebhookIngest_GivenADelivery_ThenAcceptedWithTrimmedHeaders(t *testing.T) {
	stub := &stubWebhookSvc{eventID: "01JEVENT1"}
	engine := newWebhookRouter(t, stub)

	req := httptest.NewRequest(http.MethodPost, automation_entity.WebhookPathPrefix+"tok",
		strings.NewReader(`{"action":"opened"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "GitHub-Hookshot/abc")
	req.Header.Set("X-GitHub-Event", "pull_request")
	req.Header.Set("X-GitHub-Delivery", "d1")
	req.Header.Set("X-GitLab-Event", "Merge Request Hook")
	req.Header.Set("X-Hub-Signature-256", "sha256=deadbeef")
	req.Header.Set("Cookie", "session=secret")
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("X-Custom-Delivery", "should-be-kept")
	req.Header.Set("X-Other", "dropped")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"eventId":"01JEVENT1"}`, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "code", "这是契约里的裸 JSON，不是本仓的 code/msg/data 信封")
	require.Len(t, stub.ingests, 1)
	kept := stub.ingests[0].Headers
	assert.Equal(t, "application/json", kept["Content-Type"])
	assert.Equal(t, "GitHub-Hookshot/abc", kept["User-Agent"])
	// net/http 把头名规范化成 MIME 形式（GitHub → Github），下游按大小写不敏感取值。
	assert.Equal(t, "pull_request", kept["X-Github-Event"])
	assert.Equal(t, "d1", kept["X-Github-Delivery"])
	assert.Equal(t, "Merge Request Hook", kept["X-Gitlab-Event"])
	assert.Equal(t, "should-be-kept", kept["X-Custom-Delivery"])
	assert.NotContains(t, kept, "X-Hub-Signature-256")
	assert.NotContains(t, kept, "Cookie")
	assert.NotContains(t, kept, "Authorization")
	assert.NotContains(t, kept, "X-Other")
	assert.Equal(t, `{"action":"opened"}`, stub.bodies[0])
}

// Given 一堆请求头 When 进入口 Then 取值截到 1 KiB、最多留 20 个。
func TestWebhookIngest_ThenHeaderValuesAndCountAreCapped(t *testing.T) {
	stub := &stubWebhookSvc{eventID: "01JEVENT1"}
	engine := newWebhookRouter(t, stub)

	req := httptest.NewRequest(http.MethodPost, automation_entity.WebhookPathPrefix+"tok",
		strings.NewReader(`{}`))
	req.Header.Set("X-Long-Event", strings.Repeat("a", 4096))
	for _, name := range []string{
		"X-A-Event", "X-B-Event", "X-C-Event", "X-D-Event", "X-E-Event", "X-F-Event",
		"X-G-Event", "X-H-Event", "X-I-Event", "X-J-Event", "X-K-Event", "X-L-Event",
		"X-M-Event", "X-N-Event", "X-O-Event", "X-P-Event", "X-Q-Event", "X-R-Event",
		"X-S-Event", "X-T-Event",
	} {
		req.Header.Set(name, "v")
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	kept := stub.ingests[0].Headers
	assert.LessOrEqual(t, len(kept), automation_entity.MaxWebhookHeaders)
	assert.Len(t, kept["X-Long-Event"], automation_entity.MaxWebhookHeaderValueBytes)
	assert.NotContains(t, rec.Body.String(), strings.Repeat("a", 64), "请求头不进响应")
}

// Given 公开入口 When 用别的 HTTP 方法打 Then 405，不要求任何凭据，也不做 CORS 预检。
func TestWebhookIngest_GivenAnotherMethod_ThenMethodNotAllowed(t *testing.T) {
	stub := &stubWebhookSvc{}
	engine := newWebhookRouter(t, stub)

	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodOptions, http.MethodDelete} {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(method, automation_entity.WebhookPathPrefix+"tok", nil))
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, method)
		assert.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"), "公开入口不做 CORS")
	}
	assert.Empty(t, stub.ingests)
}

// Given 收件箱排满（服务层答 429） When 打到入口 Then 429 带 Retry-After：来源据此退避，
// 而不是立刻重投把队列压得更满。
func TestWebhookIngest_GivenAFullInbox_ThenTooManyRequestsWithRetryAfter(t *testing.T) {
	stub := &stubWebhookSvc{err: i18n.NewErrorWithStatus(context.Background(),
		http.StatusTooManyRequests, code.AutomationInboxFull)}
	engine := newWebhookRouter(t, stub)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		automation_entity.WebhookPathPrefix+"tok", strings.NewReader(`{}`)))

	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Equal(t, "60", rec.Header().Get("Retry-After"))
}

// Given 超过 256 字节的签名密钥 When 打到管理端点 Then 服务层的拒绝原样透出（带状态码与业务码）。
func TestWebhookSecret_GivenARejectedSecret_ThenServiceErrorIsMapped(t *testing.T) {
	stub := &stubWebhookSvc{err: i18n.NewError(context.Background(), code.AutomationWebhookSecretTooLong)}
	engine := newWebhookRouter(t, stub)

	rec := serve(t, engine, http.MethodPost, syncwire.PathAutomationWebhookSecret,
		bearer(device_entity.KindDesktop), `{"automation_sync_id":"01JAUTO1","secret":"`+
			strings.Repeat("a", automation_entity.MaxWebhookSecretBytes+1)+`"}`)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, code.AutomationWebhookSecretTooLong, envelope(t, rec).Code)
}

// Given 超过上限的请求头前段含非法字节 When 截断 Then 只按上限处的 rune 边界收尾，不把整条值抹空；
// 合法多字节字符落在边界上时也不会切坏 UTF-8。
func TestKeptWebhookHeaders_GivenInvalidLeadingByteAndMultibyteBoundary(t *testing.T) {
	invalidPrefix := "\xff" + strings.Repeat("a", automation_entity.MaxWebhookHeaderValueBytes+10)
	// 1022 个 ASCII + 1 个 3 字节汉字（总 1025 字节）：切在 1024 会劈开汉字，应退到 1022。
	multibyte := strings.Repeat("a", automation_entity.MaxWebhookHeaderValueBytes-2) + "中"
	kept := automation_ctr.KeptWebhookHeaders(http.Header{
		"X-Invalid-Event":   {invalidPrefix},
		"X-Multibyte-Event": {multibyte},
	})
	assert.Equal(t, "\xff"+strings.Repeat("a", automation_entity.MaxWebhookHeaderValueBytes-1), kept["X-Invalid-Event"])
	assert.Equal(t, strings.Repeat("a", automation_entity.MaxWebhookHeaderValueBytes-2), kept["X-Multibyte-Event"])
}

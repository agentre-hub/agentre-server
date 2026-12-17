package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/controller/automation_ctr"
	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// apiInboxStub 让「立即运行」能走到服务层而不去碰真正的仓储：这组用例判的是闸门。
type apiInboxStub struct{}

func (apiInboxStub) Enqueue(context.Context, automation_svc.EnqueueInboxInput) (*syncwire.AutomationRunResult, error) {
	return &syncwire.AutomationRunResult{EventID: "01JEVENT1"}, nil
}

func (apiInboxStub) Claim(context.Context, automation_svc.ClaimInboxInput) (*syncwire.AutomationInboxClaim, error) {
	return &syncwire.AutomationInboxClaim{}, nil
}

func (apiInboxStub) Ack(context.Context, automation_svc.AckInboxInput) error { return nil }

func (apiInboxStub) Expire(context.Context) (automation_svc.InboxExpiryResult, error) {
	return automation_svc.InboxExpiryResult{}, nil
}

// apiWebhookStub 顶替 Webhook 服务：管理端答一份固定地址，入口答一个固定事件标识。
type apiWebhookStub struct {
	ingests []automation_svc.IngestHookInput
	err     error
}

func (s *apiWebhookStub) Open(context.Context, automation_svc.OpenWebhookInput) (*syncwire.AutomationWebhook, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &syncwire.AutomationWebhook{URL: "https://app.example.com/v1/automations/hook/tok"}, nil
}

func (s *apiWebhookStub) Rotate(ctx context.Context, in automation_svc.OpenWebhookInput) (*syncwire.AutomationWebhook, error) {
	return s.Open(ctx, in)
}

func (s *apiWebhookStub) SetSecret(ctx context.Context, in automation_svc.SetWebhookSecretInput) (*syncwire.AutomationWebhook, error) {
	return s.Open(ctx, automation_svc.OpenWebhookInput{UserID: in.UserID, AutomationSyncID: in.AutomationSyncID})
}

func (s *apiWebhookStub) Ingest(_ context.Context, in automation_svc.IngestHookInput) (string, error) {
	s.ingests = append(s.ingests, in)
	if s.err != nil {
		return "", s.err
	}
	return "01JEVENT1", nil
}

// newAutomationEntryRouter 装一棵真路由树，并模拟 cago 的请求日志：日志中间件在进入
// 处理链时读一次 URL.Path，脱敏必须发生在它之前。
func newAutomationEntryRouter(
	t *testing.T, hooks automation_svc.WebhookSvc, loggedPath *string, quota *runtimesettings.RateLimit,
) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	prevHooks := automation_svc.Webhooks()
	automation_svc.SetWebhooks(hooks)
	t.Cleanup(func() { automation_svc.SetWebhooks(prevHooks) })
	prevInbox := automation_svc.Inbox()
	automation_svc.SetInbox(apiInboxStub{})
	t.Cleanup(func() { automation_svc.SetInbox(prevInbox) })
	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))
	if quota != nil {
		setRateLimits(t, func(rl *runtimesettings.RateLimit) {
			rl.AutomationHookPerIP = quota.AutomationHookPerIP
			rl.AutomationHookPerToken = quota.AutomationHookPerToken
		})
	}

	testMux := muxtest.NewTestMux()
	engine := testMux.IRouter.(*gin.Engine)
	if loggedPath != nil {
		// cago 的请求日志在这一步就装好了；Router 的回调在它之后。
		engine.Use(func(c *gin.Context) {
			*loggedPath = c.Request.URL.Path
			c.Next()
		})
	}
	require.NoError(t, (&RouterDeps{
		Cfg:            &bootstrap.ServerConfig{},
		Bearer:         bearertest.Resolver{},
		PersonalTokens: &scopedPATs{},
	}).Router(context.Background(), testMux.Router))
	return engine
}

// 「立即运行」与 Webhook 管理只给浏览器会话与账号里的桌面端：cli 设备与个人 token 一律
// 403，先于请求体绑定——它们不跑会话，其中「立即运行」还会花用户的钱，agrctl 走自己那条
// ctl 资源接口（带 resources:write 范围）。
func TestAutomationEntryRefusesCLIDevicesAndPersonalTokens(t *testing.T) {
	hooks := &apiWebhookStub{}
	engine := newAutomationEntryRouter(t, hooks, nil, nil)
	routes := []struct{ name, method, path, body string }{
		{"run now", http.MethodPost, syncwire.PathAutomationRun, `{"automation_sync_id":"01JAUTO1"}`},
		{"webhook open", http.MethodPost, syncwire.PathAutomationWebhook, `{"automation_sync_id":"01JAUTO1"}`},
		{"webhook rotate", http.MethodPost, syncwire.PathAutomationWebhookRotate, `{"automation_sync_id":"01JAUTO1"}`},
		{"webhook secret", http.MethodPost, syncwire.PathAutomationWebhookSecret,
			`{"automation_sync_id":"01JAUTO1","secret":"s3cr3t"}`},
	}
	all := patToken("read", "chat", "approve", "resources:write", "devices:write")
	for _, rt := range routes {
		t.Run(rt.name+"/personal token is refused", func(t *testing.T) {
			w := serveWithBearer(engine, rt.method, rt.path, all, rt.body)
			assert.Equal(t, http.StatusForbidden, w.Code)
			assert.NotContains(t, w.Body.String(), "url")
		})
		t.Run(rt.name+"/cli device is refused", func(t *testing.T) {
			cli := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 3, Kind: device_entity.KindCLI})
			w := serveWithBearer(engine, rt.method, rt.path, cli, rt.body)
			assert.Equal(t, http.StatusForbidden, w.Code)
		})
		t.Run(rt.name+"/desktop is admitted", func(t *testing.T) {
			desktop := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 4, Kind: device_entity.KindDesktop})
			w := serveWithBearer(engine, rt.method, rt.path, desktop, rt.body)
			assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
		})
	}
}

// 浏览器会话照常能用，但写操作要出示 CSRF（那是 SessionOrAccountAuth 的会话分支，与其余
// 控制台写路由同一条判据）。
func TestAutomationEntryAdmitsAndHardensTheBrowserSession(t *testing.T) {
	engine := newAutomationEntryRouter(t, &apiWebhookStub{}, nil, nil)
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), 7)
	require.NoError(t, err)

	withCSRF := httptest.NewRequest(http.MethodPost, syncwire.PathAutomationWebhook,
		strings.NewReader(`{"automation_sync_id":"01JAUTO1"}`))
	withCSRF.Header.Set("Content-Type", "application/json")
	withCSRF.AddCookie(&http.Cookie{Name: "server_session", Value: sid})
	withCSRF.Header.Set("X-CSRF-Token", sess.CSRFToken)
	withCSRF.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, withCSRF)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))

	withoutCSRF := httptest.NewRequest(http.MethodPost, syncwire.PathAutomationWebhook,
		strings.NewReader(`{"automation_sync_id":"01JAUTO1"}`))
	withoutCSRF.Header.Set("Content-Type", "application/json")
	withoutCSRF.AddCookie(&http.Cookie{Name: "server_session", Value: sid})
	withoutCSRF.Header.Set("Sec-Fetch-Site", "same-origin")
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, withoutCSRF)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// 公开入口不要求任何凭据，进来的 token 只出现在路由参数里；日志里看到的是脱敏后的路径。
func TestAutomationHookIngress_ThenPublicAndRedactedInTheLog(t *testing.T) {
	logged := ""
	hooks := &apiWebhookStub{}
	engine := newAutomationEntryRouter(t, hooks, &logged, nil)
	const token = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodPost,
		automation_entity.WebhookPathPrefix+token, strings.NewReader(`{"action":"opened"}`)))

	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	assert.JSONEq(t, `{"eventId":"01JEVENT1"}`, w.Body.String())
	require.Len(t, hooks.ingests, 1)
	assert.Equal(t, token, hooks.ingests[0].Token, "处理器拿到的是真 token（脱敏只改日志看到的那份路径）")
	assert.Equal(t, automation_entity.WebhookPathPrefix+"<redacted>", logged, "请求日志里不能出现地址里的凭证")
	assert.NotContains(t, logged, token)
}

// 入口对一切「这条地址不该收」的请求答同一个 404：正文逐字节相同，不透露原因。
func TestAutomationHookIngress_GivenAnUnknownAddress_ThenTheSameNotFoundBody(t *testing.T) {
	hooks := &apiWebhookStub{err: automation_svc.ErrHookNotFound}
	engine := newAutomationEntryRouter(t, hooks, nil, nil)

	bodies := make([]string, 0, 2)
	for _, token := range []string{
		"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBA",
	} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodPost,
			automation_entity.WebhookPathPrefix+token, strings.NewReader(`{}`)))
		require.Equal(t, http.StatusNotFound, w.Code)
		bodies = append(bodies, w.Body.String())
	}
	assert.Equal(t, bodies[0], bodies[1])
	assert.Equal(t, automation_ctr.HookNotFoundBody, bodies[0])
}

// 非 POST 的同一个路径答 405（不是 404、也不是 SPA 的 index.html），响应照样带 no-store。
func TestAutomationHookIngress_GivenAnotherMethod_ThenMethodNotAllowed(t *testing.T) {
	engine := newAutomationEntryRouter(t, &apiWebhookStub{}, nil, nil)
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodOptions} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(method,
			automation_entity.WebhookPathPrefix+"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", nil))
		assert.Equal(t, http.StatusMethodNotAllowed, w.Code, method)
		assert.Equal(t, "POST", w.Header().Get("Allow"))
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	}
}

// 按 token 的配额用尽时答 429 并带 Retry-After：来源据此退避，而不是把一条被刷爆的地址
// 当成服务器故障。配额走运行设置，改了下一次请求就按新值算。
func TestAutomationHookIngress_GivenTheQuotaIsUsedUp_ThenTooManyRequests(t *testing.T) {
	hooks := &apiWebhookStub{}
	engine := newAutomationEntryRouter(t, hooks, nil, &runtimesettings.RateLimit{
		AutomationHookPerIP: 100, AutomationHookPerToken: 1,
	})
	const token = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

	first := httptest.NewRecorder()
	engine.ServeHTTP(first, httptest.NewRequest(http.MethodPost,
		automation_entity.WebhookPathPrefix+token, strings.NewReader(`{}`)))
	require.Equal(t, http.StatusAccepted, first.Code, first.Body.String())

	second := httptest.NewRecorder()
	engine.ServeHTTP(second, httptest.NewRequest(http.MethodPost,
		automation_entity.WebhookPathPrefix+token, strings.NewReader(`{}`)))

	assert.Equal(t, http.StatusTooManyRequests, second.Code)
	assert.Equal(t, "60", second.Header().Get("Retry-After"))
	assert.Len(t, hooks.ingests, 1, "被限流的那一次不读正文、也不进服务层")

	// 换一枚 token 走另一个桶：按 token 的配额不共享，但它自己的第二次请求同样受限。
	const otherToken = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBA"
	other := httptest.NewRecorder()
	engine.ServeHTTP(other, httptest.NewRequest(http.MethodPost,
		automation_entity.WebhookPathPrefix+otherToken, strings.NewReader(`{}`)))
	assert.Equal(t, http.StatusAccepted, other.Code)

	otherSecond := httptest.NewRecorder()
	engine.ServeHTTP(otherSecond, httptest.NewRequest(http.MethodPost,
		automation_entity.WebhookPathPrefix+otherToken, strings.NewReader(`{}`)))
	assert.Equal(t, http.StatusTooManyRequests, otherSecond.Code)
}

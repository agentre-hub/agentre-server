package automation_ctr_test

import (
	"context"
	"net/http"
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
)

// stubInboxSvc 记下每一次调用，并按需返回预置的结果或错误。
type stubInboxSvc struct {
	enqueues []automation_svc.EnqueueInboxInput
	claims   []automation_svc.ClaimInboxInput
	acks     []automation_svc.AckInboxInput
	result   *syncwire.AutomationRunResult
	claim    *syncwire.AutomationInboxClaim
	err      error
	ackErr   error
}

func (s *stubInboxSvc) Enqueue(_ context.Context, in automation_svc.EnqueueInboxInput) (*syncwire.AutomationRunResult, error) {
	s.enqueues = append(s.enqueues, in)
	if s.err != nil {
		return nil, s.err
	}
	return s.result, nil
}

func (s *stubInboxSvc) Claim(_ context.Context, in automation_svc.ClaimInboxInput) (*syncwire.AutomationInboxClaim, error) {
	s.claims = append(s.claims, in)
	if s.err != nil {
		return nil, s.err
	}
	return s.claim, nil
}

func (s *stubInboxSvc) Ack(_ context.Context, in automation_svc.AckInboxInput) error {
	s.acks = append(s.acks, in)
	return s.ackErr
}

func (s *stubInboxSvc) Expire(context.Context) (automation_svc.InboxExpiryResult, error) {
	return automation_svc.InboxExpiryResult{}, s.err
}

// newInboxRouter 装一棵真路由树：鉴权、只认桌面端与绑定都是真的，只有服务层是替身。
func newInboxRouter(t *testing.T, stub *stubInboxSvc) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	automation_svc.SetInbox(stub)
	t.Cleanup(func() { automation_svc.SetInbox(nil) })
	testMux := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{
		Cfg:            &bootstrap.ServerConfig{},
		Bearer:         bearertest.Resolver{},
		PersonalTokens: noPersonalTokens{},
	}).Router(context.Background(), testMux.Router))
	return testMux.IRouter.(*gin.Engine)
}

// Given 一台桌面端请求立即运行 When 调用 Then 写成 remote 事件，应答带上执行设备的名字与
// 在线态；账号取自凭据，不来自请求体。
func TestRequestRun_GivenADesktop_ThenEnqueuedAsRemote(t *testing.T) {
	stub := &stubInboxSvc{result: &syncwire.AutomationRunResult{
		EventID: "01JEVENT1",
		Device: syncwire.AutomationRunDevice{
			Fingerprint: "fp-exec", Name: "mac", Online: true,
		},
	}}
	engine := newInboxRouter(t, stub)

	rec := serve(t, engine, http.MethodPost, syncwire.PathAutomationRun,
		bearer(device_entity.KindDesktop), `{"automation_sync_id":"01JAUTO1"}`)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, stub.enqueues, 1)
	assert.Equal(t, int64(7), stub.enqueues[0].UserID)
	assert.Equal(t, "01JAUTO1", stub.enqueues[0].AutomationSyncID)
	assert.Equal(t, syncwire.AutomationEventSourceRemote, stub.enqueues[0].Source)
	env := envelope(t, rec)
	assert.Contains(t, string(env.Data), `"event_id":"01JEVENT1"`)
	assert.Contains(t, string(env.Data), `"name":"mac"`)
}

// Given 收件箱已经排满（服务层答 429 + 专用业务码） When 请求立即运行 Then 原样答 429，
// 界面据此提示稍后再试，而不是把一次自动化的失败说成服务器故障。
func TestRequestRun_GivenAFullInbox_ThenTooManyRequests(t *testing.T) {
	stub := &stubInboxSvc{err: i18n.NewErrorWithStatus(context.Background(),
		http.StatusTooManyRequests, code.AutomationInboxFull)}
	engine := newInboxRouter(t, stub)

	rec := serve(t, engine, http.MethodPost, syncwire.PathAutomationRun,
		bearer(device_entity.KindDesktop), `{"automation_sync_id":"01JAUTO1"}`)

	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Equal(t, code.AutomationInboxFull, envelope(t, rec).Code)
}

// Given cli 设备或 agentred When 认领 / 确认 Then 路由层就 403，服务层一次都不被调用：
// agentred 不能做执行设备。
func TestInboxClaimAndAck_GivenANonDesktopDevice_ThenForbidden(t *testing.T) {
	for _, kind := range []string{device_entity.KindCLI, device_entity.KindAgentred} {
		t.Run(kind, func(t *testing.T) {
			stub := &stubInboxSvc{}
			engine := newInboxRouter(t, stub)

			claim := serve(t, engine, http.MethodPost, syncwire.PathAutomationInboxClaim,
				bearer(kind), `{"limit":10}`)
			ack := serve(t, engine, http.MethodPost, syncwire.PathAutomationInboxAck,
				bearer(kind), `{"event_ids":["01JEVENT1"]}`)

			assert.Equal(t, http.StatusForbidden, claim.Code)
			assert.Equal(t, http.StatusForbidden, ack.Code)
			assert.Empty(t, stub.claims)
			assert.Empty(t, stub.acks)
		})
	}
}

// Given 一台桌面端 When 认领 Then 设备与形态取自凭据；确认同样如此，请求体里只有事件 id。
func TestInboxClaimAndAck_GivenADesktop_ThenCredentialIdentityIsUsed(t *testing.T) {
	stub := &stubInboxSvc{claim: &syncwire.AutomationInboxClaim{
		Events: []syncwire.AutomationTriggerEvent{},
	}}
	engine := newInboxRouter(t, stub)
	token := bearer(device_entity.KindDesktop)

	claim := serve(t, engine, http.MethodPost, syncwire.PathAutomationInboxClaim, token, `{"limit":10}`)
	ack := serve(t, engine, http.MethodPost, syncwire.PathAutomationInboxAck, token,
		`{"event_ids":["01JEVENT1","01JEVENT2"]}`)

	require.Equal(t, http.StatusOK, claim.Code)
	require.Equal(t, http.StatusOK, ack.Code)
	require.Len(t, stub.claims, 1)
	assert.Equal(t, automation_svc.ClaimInboxInput{
		UserID: 7, DeviceID: 42, Kind: device_entity.KindDesktop, Limit: 10,
	}, stub.claims[0])
	require.Len(t, stub.acks, 1)
	assert.Equal(t, automation_svc.AckInboxInput{
		UserID: 7, DeviceID: 42, Kind: device_entity.KindDesktop,
		EventIDs: []string{"01JEVENT1", "01JEVENT2"},
	}, stub.acks[0])
	env := envelope(t, claim)
	assert.Contains(t, string(env.Data), `"events":[]`, "空清单是 []，不是 null")
}

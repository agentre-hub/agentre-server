package engine_ctr_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/testutils"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"

	"github.com/agentre-hub/agentre-server/internal/api"
	apiengine "github.com/agentre-hub/agentre-server/internal/api/engine"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/controller/engine_ctr"
	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/engine_svc"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc/mock_model_catalog_svc"
)

type stubEngineSvc struct {
	providerIn engine_svc.ProviderWriteInput
	modelIn    engine_svc.ModelWriteInput
}

func (s *stubEngineSvc) ListProviders(context.Context, int64) ([]engine_svc.ProviderView, error) {
	return []engine_svc.ProviderView{}, nil
}
func (s *stubEngineSvc) CreateProvider(_ context.Context, in engine_svc.ProviderWriteInput) (*engine_svc.ProviderView, error) {
	s.providerIn = in
	view := &engine_svc.ProviderView{ProviderKey: "anthropic-main", Name: "Anthropic", MaskedTail: "cret", Models: []engine_svc.Model{}}
	if in.Reach != nil {
		view.Reach = *in.Reach
	}
	return view, nil
}
func (s *stubEngineSvc) UpdateProvider(context.Context, engine_svc.ProviderWriteInput) (*engine_svc.ProviderView, error) {
	return nil, nil
}
func (s *stubEngineSvc) DeleteProvider(context.Context, int64, string) error { return nil }
func (s *stubEngineSvc) CreateProviderModel(_ context.Context, in engine_svc.ModelWriteInput) (*engine_svc.ProviderView, error) {
	s.modelIn = in
	textOnly := in.TextOnly != nil && *in.TextOnly
	return &engine_svc.ProviderView{Models: []engine_svc.Model{{ModelKey: in.ModelKey, TextOnly: textOnly}}}, nil
}
func (s *stubEngineSvc) UpdateProviderModel(_ context.Context, in engine_svc.ModelWriteInput) (*engine_svc.ProviderView, error) {
	s.modelIn = in
	textOnly := in.TextOnly != nil && *in.TextOnly
	return &engine_svc.ProviderView{Models: []engine_svc.Model{{ModelKey: in.ModelKey, TextOnly: textOnly}}}, nil
}
func (s *stubEngineSvc) DeleteProviderModel(context.Context, int64, string, string) (*engine_svc.ProviderView, error) {
	return &engine_svc.ProviderView{Models: []engine_svc.Model{}}, nil
}
func (s *stubEngineSvc) Snapshot(_ context.Context, _ int64, fingerprint string) (*syncwire.EngineSnapshot, error) {
	if fingerprint != "fp-1" {
		return nil, assert.AnError
	}
	return &syncwire.EngineSnapshot{
		Providers: []syncwire.SnapshotProvider{{ProviderKey: "anthropic-main", Name: "Anthropic", Models: []syncwire.LLMProviderModel{},
			Reach: syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"fp-1"}}}},
		EngineProfiles: []syncwire.SnapshotEngineProfile{{SyncID: "ep-acp", EngineProfilePayload: syncwire.EngineProfilePayload{
			Type: "acp", Name: "ACP", ProviderKey: "anthropic-main", ModelKey: "m-sonnet", ReasoningEffort: "low", EnvJSON: `{"FOO":"bar"}`,
			Config: syncwire.EngineProfileConfig{ACPCommand: "/opt/acp/agent", ACPArgs: []string{"serve", "--stdio"}}, AccountDefault: true,
		}}},
		CLIPaths: []syncwire.SnapshotCLIPath{{Runtime: "claudecode", CLIPath: "/usr/local/bin/claude"}},
	}, nil
}

var _ engine_svc.EngineSvc = (*stubEngineSvc)(nil)

func newEngineServer(t *testing.T, svc engine_svc.EngineSvc) *httptest.Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	engine_svc.SetDefault(svc)
	t.Cleanup(func() { engine_svc.SetDefault(engine_svc.New()) })
	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))
	// 快照端点要先确认「这台设备归调用方且还能用」，判定归 device_svc.OwnedDevice；
	// 它只走 device_repo（下面用 mock 装配），配置与签名器都用不上。
	device_svc.SetDefault(device_svc.New(device_svc.Config{}))
	t.Cleanup(func() { device_svc.SetDefault(nil) })
	tm := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{
		Bearer: bearertest.Resolver{}, Cfg: &bootstrap.ServerConfig{}}).Router(context.Background(), tm.Router))
	server := httptest.NewServer(tm.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)
	return server
}
func postEngine(t *testing.T, url, sessionID, csrf, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	require.NoError(t, err)
	req.AddCookie(&http.Cookie{Name: "server_session", Value: sessionID})
	req.Header.Set("X-CSRF-Token", csrf)
	// 真实浏览器给同源请求带这个头，加固层（middleware.originOK）据此放行。
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Content-Type", "application/json")
	testutils.SetSyncVersion(req)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func TestBrowserProviderCreate_DoesNotReturnAPIKey(t *testing.T) {
	stub := &stubEngineSvc{}
	server := newEngineServer(t, stub)
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), 7)
	require.NoError(t, err)
	resp := postEngine(t, server.URL+"/v1/engine/providers", sid, sess.CSRFToken, `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-secret"}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	assert.NotContains(t, string(envelope.Data), "api_key")
	assert.Equal(t, int64(7), stub.providerIn.UserID)
}

// 「谁能连到」原样进服务层、原样回给浏览器（缺席 = 不改，见 engine_svc.ProviderWriteInput）。
func TestBrowserProviderCreate_PassesReachThroughBothWays(t *testing.T) {
	stub := &stubEngineSvc{}
	server := newEngineServer(t, stub)
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), 7)
	require.NoError(t, err)
	resp := postEngine(t, server.URL+"/v1/engine/providers", sid, sess.CSRFToken,
		`{"name":"Anthropic","type":"anthropic","api_key":"sk-secret","reach":{"mode":"devices","devices":["fp-1"]}}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var envelope struct {
		Data apiengine.Provider `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	want := &syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"fp-1"}}
	assert.Equal(t, want, stub.providerIn.Reach)
	assert.Equal(t, *want, envelope.Data.Reach)
}

// 创建时要求启用：HTTP 端点原样把它拒成 400 + 专属业务码与说明，一行都不写。
func TestBrowserProviderCreate_GivenEnabledTrue_ThenRefusedAndNothingWritten(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states) // 没有任何仓储期望：拒绝发生在事务、取号与加密之前

	server := newEngineServer(t, engine_svc.New())
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), 7)
	require.NoError(t, err)
	resp := postEngine(t, server.URL+"/v1/engine/providers", sid, sess.CSRFToken,
		`{"name":"Anthropic","type":"anthropic","api_key":"sk-secret","enabled":true}`)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	var envelope struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	assert.Equal(t, code.EngineProviderEnabledOnCreate, envelope.Code)
	assert.Contains(t, envelope.Msg, "添加模型")
}

// 引擎快照的响应体就是共享契约 syncwire.EngineSnapshot（经 cago 信封）：agentred 与桌面端
// 都按这个类型解。供应商只有元数据与「谁能连到」，引擎配置整份带 config（含 ACP 启动身份），
// CLI 路径按运行时——不论哪种设备来拉，都没有 api_key 这个键。
func TestDeviceSnapshot_IsTheSharedContractWithoutAnyKeyForEveryDeviceKind(t *testing.T) {
	for _, kind := range []string{device_entity.KindAgentred, device_entity.KindDesktop} {
		t.Run(kind, func(t *testing.T) {
			stub := &stubEngineSvc{}
			server := newEngineServer(t, stub)
			ctrl := gomock.NewController(t)
			devices := mock_device_repo.NewMockDeviceRepo(ctrl)
			device_repo.RegisterDevice(devices)
			devices.EXPECT().Find(gomock.Any(), int64(2)).Return(&device_entity.Device{ID: 2, UserID: 7, Fingerprint: "fp-1", Kind: kind, Status: consts.ACTIVE}, nil)
			token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 2, Kind: kind})
			req, err := http.NewRequest(http.MethodGet, server.URL+syncwire.PathEngineSnapshot, nil)
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer "+token)
			testutils.SetSyncVersion(req)
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			t.Cleanup(func() { _ = resp.Body.Close() })
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			var envelope struct {
				Data json.RawMessage `json:"data"`
			}
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
			assert.NotContains(t, string(envelope.Data), "api_key")

			var snap syncwire.EngineSnapshot
			require.NoError(t, json.Unmarshal(envelope.Data, &snap))
			require.Len(t, snap.Providers, 1)
			assert.Equal(t, syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"fp-1"}}, snap.Providers[0].Reach)
			require.Len(t, snap.EngineProfiles, 1)
			assert.Equal(t, "ep-acp", snap.EngineProfiles[0].SyncID)
			assert.Equal(t, "/opt/acp/agent", snap.EngineProfiles[0].Config.ACPCommand)
			assert.Equal(t, "m-sonnet", snap.EngineProfiles[0].ModelKey)
			assert.True(t, snap.EngineProfiles[0].AccountDefault)
			assert.Equal(t, []syncwire.SnapshotCLIPath{{Runtime: "claudecode", CLIPath: "/usr/local/bin/claude"}}, snap.CLIPaths)
		})
	}
}

// 已撤销的设备不该再拉得到引擎快照——快照里带着 ACP 启动身份与本机路径。这条判定曾在
// engine_ctr 漏掉：它只判「设备归不归你」，不判「设备还能不能用」，而
// relay_svc 与 workspace_svc 的同一条判定都判了（device_entity.UsableBy）。
func TestDeviceSnapshot_RevokedDeviceIsRejected(t *testing.T) {
	stub := &stubEngineSvc{}
	server := newEngineServer(t, stub)
	ctrl := gomock.NewController(t)
	devices := mock_device_repo.NewMockDeviceRepo(ctrl)
	device_repo.RegisterDevice(devices)
	devices.EXPECT().Find(gomock.Any(), int64(2)).
		Return(&device_entity.Device{ID: 2, UserID: 7, Fingerprint: "fp-1", Status: consts.DELETE}, nil)

	token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 2, Kind: device_entity.KindAgentred})
	req, err := http.NewRequest(http.MethodGet, server.URL+"/v1/engine/snapshot", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	testutils.SetSyncVersion(req)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })

	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "ep-acp", "撤销的设备拿不到引擎配置")
}

func TestBrowserModelEndpoints_ForwardAndReturnTextOnly(t *testing.T) {
	stub := &stubEngineSvc{}
	server := newEngineServer(t, stub)
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), 7)
	require.NoError(t, err)
	csrf := sess.CSRFToken

	send := func(method, path, body string) apiengine.Provider {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		req.AddCookie(&http.Cookie{Name: "server_session", Value: sid})
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Content-Type", "application/json")
		testutils.SetSyncVersion(req)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		t.Cleanup(func() { _ = resp.Body.Close() })
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var env struct {
			Data apiengine.Provider `json:"data"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&env))
		return env.Data
	}

	created := send(http.MethodPost, "/v1/engine/providers/anthropic-main/models",
		`{"model_key":"m1","model_id":"deepseek-r1","name":"R1","text_only":true}`)
	require.NotNil(t, stub.modelIn.TextOnly)
	assert.True(t, *stub.modelIn.TextOnly)
	require.Len(t, created.Models, 1)
	assert.True(t, created.Models[0].TextOnly)

	// 部分更新不带 text_only 时，服务层收到 nil（保留原值）。
	_ = send(http.MethodPatch, "/v1/engine/providers/anthropic-main/models/m1", `{"name":"R1 v2"}`)
	assert.Nil(t, stub.modelIn.TextOnly)

	// 显式传 false 时，服务层收到 &false。
	cleared := send(http.MethodPatch, "/v1/engine/providers/anthropic-main/models/m1", `{"text_only":false}`)
	require.NotNil(t, stub.modelIn.TextOnly)
	assert.False(t, *stub.modelIn.TextOnly)
	require.Len(t, cleared.Models, 1)
	assert.False(t, cleared.Models[0].TextOnly)
}

// 会话用量条最后一级问的是这里：重复的 model 参数逐个查模型资料，只答认得的名字。
func TestContextWindows_AnswersByModelName(t *testing.T) {
	gin.SetMode(gin.TestMode)
	catalog := mock_model_catalog_svc.NewMockModelCatalogSvc(gomock.NewController(t))
	catalog.EXPECT().Current(gomock.Any()).Return(usagekit.Catalog{Models: []usagekit.ModelEntry{
		{Name: "glm-5.4", ContextLength: 600000},
	}}, nil)
	previous := model_catalog_svc.ModelCatalog()
	model_catalog_svc.SetDefault(catalog)
	t.Cleanup(func() { model_catalog_svc.SetDefault(previous) })
	tm := muxtest.NewTestMux()
	tm.Group("/").Bind(engine_ctr.New().ContextWindows)
	server := httptest.NewServer(tm.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)

	resp, err := http.Get(server.URL + "/v1/engine/context-windows?model=glm-5.4&model=mystery")
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })

	require.Equal(t, http.StatusOK, resp.StatusCode)
	var envelope struct {
		Data apiengine.ContextWindowsResponse `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	assert.Equal(t, map[string]int{"glm-5.4": 600000}, envelope.Data.ContextWindows)
}

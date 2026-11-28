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

	"github.com/agentre-hub/agentre-server/internal/api"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/engine_svc"
)

type stubEngineSvc struct {
	providerIn engine_svc.ProviderWriteInput
	backendIn  engine_svc.BackendWriteInput
}

func (s *stubEngineSvc) ListProviders(context.Context, int64) ([]engine_svc.ProviderView, error) {
	return []engine_svc.ProviderView{}, nil
}
func (s *stubEngineSvc) CreateProvider(_ context.Context, in engine_svc.ProviderWriteInput) (*engine_svc.ProviderView, error) {
	s.providerIn = in
	return &engine_svc.ProviderView{ProviderKey: "anthropic-main", Name: "Anthropic", MaskedTail: "cret", Models: []engine_svc.Model{}}, nil
}
func (s *stubEngineSvc) UpdateProvider(context.Context, engine_svc.ProviderWriteInput) (*engine_svc.ProviderView, error) {
	return nil, nil
}
func (s *stubEngineSvc) DeleteProvider(context.Context, int64, string) error { return nil }
func (s *stubEngineSvc) CreateProviderModel(context.Context, engine_svc.ModelWriteInput) (*engine_svc.ProviderView, error) {
	return &engine_svc.ProviderView{Models: []engine_svc.Model{}}, nil
}
func (s *stubEngineSvc) UpdateProviderModel(context.Context, engine_svc.ModelWriteInput) (*engine_svc.ProviderView, error) {
	return &engine_svc.ProviderView{Models: []engine_svc.Model{}}, nil
}
func (s *stubEngineSvc) DeleteProviderModel(context.Context, int64, string, string) (*engine_svc.ProviderView, error) {
	return &engine_svc.ProviderView{Models: []engine_svc.Model{}}, nil
}
func (s *stubEngineSvc) ListBackends(context.Context, int64) ([]engine_svc.BackendView, error) {
	return []engine_svc.BackendView{}, nil
}
func (s *stubEngineSvc) CreateBackend(_ context.Context, in engine_svc.BackendWriteInput) (*engine_svc.BackendView, error) {
	s.backendIn = in
	view := engine_svc.BackendView{SyncID: "backend-1"}
	if in.DeviceFingerprint != nil {
		view.DeviceFingerprint = *in.DeviceFingerprint
	}
	if in.EnvJSON != nil {
		view.EnvJSON = *in.EnvJSON
	}
	view.Config = in.Config
	return &view, nil
}
func (s *stubEngineSvc) UpdateBackend(context.Context, engine_svc.BackendWriteInput) (*engine_svc.BackendView, error) {
	return nil, nil
}
func (s *stubEngineSvc) DeleteBackend(context.Context, int64, string) error { return nil }
func (s *stubEngineSvc) ListCLIOverlays(context.Context, int64) ([]engine_svc.CLIOverlayView, error) {
	return []engine_svc.CLIOverlayView{}, nil
}
func (s *stubEngineSvc) Snapshot(_ context.Context, _ int64, fingerprint string) (*syncwire.EngineSnapshot, error) {
	if fingerprint != "fp-1" {
		return nil, assert.AnError
	}
	return &syncwire.EngineSnapshot{
		Providers: []syncwire.SnapshotProvider{{ProviderKey: "anthropic-main", Name: "Anthropic", Models: []syncwire.LLMProviderModel{},
			Reach: &syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"fp-1"}}}},
		EngineProfiles: []syncwire.SnapshotEngineProfile{{SyncID: "ep-acp", EngineProfilePayload: syncwire.EngineProfilePayload{
			Type: "acp", Name: "ACP", ProviderKey: "anthropic-main", ModelKey: "m-sonnet", ReasoningEffort: "low", EnvJSON: `{"FOO":"bar"}`,
			Config: syncwire.AgentBackendConfig{ACPCommand: "/opt/acp/agent", ACPArgs: []string{"serve", "--stdio"}}, AccountDefault: true,
		}}},
		CLIPaths: []syncwire.SnapshotCLIPath{{Runtime: "claudecode", CLIPath: "/usr/local/bin/claude"}},
	}, nil
}

var _ engine_svc.EngineSvc = (*stubEngineSvc)(nil)

func newEngineServer(t *testing.T, stub *stubEngineSvc) *httptest.Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	engine_svc.SetDefault(stub)
	t.Cleanup(func() { engine_svc.SetDefault(engine_svc.New()) })
	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default(), 86400)))
	// 快照端点要先确认「这台设备归调用方且还能用」，判定归 device_svc.OwnedDevice；
	// 它只走 device_repo（下面用 mock 装配），配置与签名器都用不上。
	device_svc.SetDefault(device_svc.New(device_svc.Config{}))
	t.Cleanup(func() { device_svc.SetDefault(nil) })
	tm := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{
		Bearer: bearertest.Resolver{}, Cfg: &bootstrap.ServerConfig{RateLimit: bootstrap.RLConfig{AuthorizePerIPPerMin: 100}}}).Router(context.Background(), tm.Router))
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

// device_fingerprint 是新契约字段：请求体里的它必须原样落进
// engine_svc.BackendWriteInput.DeviceFingerprint，
// 且响应体把服务层回填的运行设备如实带回浏览器。
func TestBrowserBackendCreate_CarriesDeviceFingerprintThroughToServiceAndResponse(t *testing.T) {
	stub := &stubEngineSvc{}
	server := newEngineServer(t, stub)
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), 7)
	require.NoError(t, err)
	resp := postEngine(t, server.URL+"/v1/engine/backends", sid, sess.CSRFToken, `{"name":"Claude Code","type":"claude","device_fingerprint":"sha256:aaaa"}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	require.NotNil(t, stub.backendIn.DeviceFingerprint)
	assert.Equal(t, "sha256:aaaa", *stub.backendIn.DeviceFingerprint)
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	assert.Contains(t, string(envelope.Data), `"device_fingerprint":"sha256:aaaa"`)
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
			assert.Equal(t, &syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"fp-1"}}, snap.Providers[0].Reach)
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
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })

	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "ep-acp", "撤销的设备拿不到引擎配置")
}

// env 表整表往返：请求体里的 env_json 原样落进 BackendWriteInput.EnvJSON，
// 服务层回的那张表也如实带回浏览器——控制台的编辑器全靠这一条往返才编辑得动。
func TestBrowserBackendCreate_CarriesTheEnvTableBothWays(t *testing.T) {
	stub := &stubEngineSvc{}
	server := newEngineServer(t, stub)
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), 7)
	require.NoError(t, err)

	resp := postEngine(t, server.URL+"/v1/engine/backends", sid, sess.CSRFToken,
		`{"name":"CC","type":"claudecode","device_fingerprint":"sha256:aaaa","env_json":"{\"HTTPS_PROXY\":\"http://127.0.0.1:7890\"}"}`)

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	require.NotNil(t, stub.backendIn.EnvJSON)
	assert.JSONEq(t, `{"HTTPS_PROXY":"http://127.0.0.1:7890"}`, *stub.backendIn.EnvJSON)
	var envelope struct {
		Data struct {
			EnvJSON string `json:"env_json"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	assert.JSONEq(t, `{"HTTPS_PROXY":"http://127.0.0.1:7890"}`, envelope.Data.EnvJSON)
}

// config 对象往返：请求体里的 config 原文落进 BackendWriteInput.Config，响应以对象给出；
// 九个平铺字段不再出现在浏览器视图里。
func TestBrowserBackendCreate_CarriesTheConfigObjectBothWays(t *testing.T) {
	stub := &stubEngineSvc{}
	server := newEngineServer(t, stub)
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), 7)
	require.NoError(t, err)

	resp := postEngine(t, server.URL+"/v1/engine/backends", sid, sess.CSRFToken,
		`{"name":"CC","type":"claudecode","device_fingerprint":"sha256:aaaa","config":{"defaultPermissionMode":"acceptEdits","futureKey":1}}`)

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.JSONEq(t, `{"defaultPermissionMode":"acceptEdits","futureKey":1}`, string(stub.backendIn.Config))
	var envelope struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	assert.JSONEq(t, `{"defaultPermissionMode":"acceptEdits","futureKey":1}`, string(envelope.Data["config"]))
	for _, flat := range []string{"model_routes", "sandbox", "approval", "default_permission_mode", "default_model",
		"openclaw_gateway_url", "openclaw_agent_id", "openclaw_default_model", "openclaw_session_mode"} {
		assert.NotContains(t, envelope.Data, flat)
	}
}

// 缺省 config 到服务层是空（不改）；显式 null 与非对象则原样交给服务层判拒，
// 不在绑定时被悄悄当成「缺省」。
func TestBrowserBackendCreate_DistinguishesAbsentConfigFromNull(t *testing.T) {
	stub := &stubEngineSvc{}
	server := newEngineServer(t, stub)
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), 7)
	require.NoError(t, err)

	postEngine(t, server.URL+"/v1/engine/backends", sid, sess.CSRFToken, `{"name":"CC","type":"claudecode","device_fingerprint":"sha256:aaaa"}`)
	assert.Empty(t, stub.backendIn.Config)

	postEngine(t, server.URL+"/v1/engine/backends", sid, sess.CSRFToken, `{"name":"CC","type":"claudecode","device_fingerprint":"sha256:aaaa","config":null}`)
	assert.Equal(t, "null", string(stub.backendIn.Config))

	postEngine(t, server.URL+"/v1/engine/backends", sid, sess.CSRFToken, `{"name":"CC","type":"claudecode","device_fingerprint":"sha256:aaaa","config":"x"}`)
	assert.Equal(t, `"x"`, string(stub.backendIn.Config))
}

package engine_ctr_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/engine_svc"
)

// stubProfileSvc 记下控制器交给服务层的入参，并回固定的视图。
type stubProfileSvc struct {
	in        engine_svc.EngineProfileWriteInput
	userID    int64
	syncID    string
	cliPathIn engine_svc.DeviceCLIPathWriteInput
	order     []string
	labelsFP  string
	labels    []string
	err       error
}

func (s *stubProfileSvc) view(syncID string) *engine_svc.EngineProfileView {
	return &engine_svc.EngineProfileView{SyncID: syncID, Name: "CC", Type: "claudecode", ReasoningEffort: "high",
		Config: json.RawMessage(`{"sandbox":"workspace-write"}`), AccountDefault: true, AgentCount: 2}
}
func (s *stubProfileSvc) ListEngineProfiles(_ context.Context, userID int64) ([]engine_svc.EngineProfileView, error) {
	s.userID = userID
	return []engine_svc.EngineProfileView{*s.view("ep-cc")}, nil
}
func (s *stubProfileSvc) GetEngineProfile(_ context.Context, userID int64, syncID string) (*engine_svc.EngineProfileView, error) {
	s.userID, s.syncID = userID, syncID
	if s.err != nil {
		return nil, s.err
	}
	return s.view(syncID), nil
}
func (s *stubProfileSvc) CreateEngineProfile(_ context.Context, in engine_svc.EngineProfileWriteInput) (*engine_svc.EngineProfileView, error) {
	s.in = in
	return s.view("ep-new"), nil
}
func (s *stubProfileSvc) UpdateEngineProfile(_ context.Context, in engine_svc.EngineProfileWriteInput) (*engine_svc.EngineProfileView, error) {
	s.in = in
	return s.view(in.SyncID), nil
}
func (s *stubProfileSvc) DeleteEngineProfile(_ context.Context, userID int64, syncID string) (*engine_svc.EngineProfileReferences, error) {
	s.userID, s.syncID = userID, syncID
	if s.err != nil {
		return nil, s.err
	}
	return &engine_svc.EngineProfileReferences{
		Agents:      []engine_svc.EngineProfileRef{{SyncID: "a1", Name: "Alice"}},
		Departments: []engine_svc.EngineProfileRef{},
	}, nil
}
func (s *stubProfileSvc) EngineProfileReferences(_ context.Context, userID int64, syncID string) (*engine_svc.EngineProfileReferences, error) {
	s.userID, s.syncID = userID, syncID
	return &engine_svc.EngineProfileReferences{
		Agents:      []engine_svc.EngineProfileRef{},
		Departments: []engine_svc.EngineProfileRef{{SyncID: "d1", Name: "R&D"}},
	}, nil
}
func (s *stubProfileSvc) SetAccountDefaultEngineProfile(_ context.Context, userID int64, syncID string) (*engine_svc.EngineProfileView, error) {
	s.userID, s.syncID = userID, syncID
	return s.view(syncID), nil
}
func (s *stubProfileSvc) ListDeviceCLIPaths(_ context.Context, userID int64) ([]engine_svc.DeviceCLIPathView, error) {
	s.userID = userID
	return []engine_svc.DeviceCLIPathView{{Runtime: "claudecode", Fingerprint: "sha256:aaaa", CLIPath: "/usr/local/bin/claude"}}, nil
}
func (s *stubProfileSvc) SetDeviceCLIPath(_ context.Context, in engine_svc.DeviceCLIPathWriteInput) (*engine_svc.DeviceCLIPathView, error) {
	s.cliPathIn = in
	return &engine_svc.DeviceCLIPathView{Runtime: in.Runtime, Fingerprint: in.Fingerprint, CLIPath: in.CLIPath}, nil
}

func (s *stubProfileSvc) prefs() []engine_svc.DevicePrefView {
	return []engine_svc.DevicePrefView{
		{DeviceID: 2, Fingerprint: "sha256:bbbb", Name: "box", Kind: "agentred", Labels: []string{"gpu"}},
		{DeviceID: 1, Fingerprint: "sha256:aaaa", Name: "mac", Kind: "desktop", Labels: []string{}},
	}
}
func (s *stubProfileSvc) ListDevicePrefs(_ context.Context, userID int64) ([]engine_svc.DevicePrefView, error) {
	s.userID = userID
	return s.prefs(), nil
}
func (s *stubProfileSvc) ReorderDevices(_ context.Context, userID int64, fingerprints []string) ([]engine_svc.DevicePrefView, error) {
	s.userID, s.order = userID, fingerprints
	return s.prefs(), s.err
}
func (s *stubProfileSvc) SetDeviceLabels(_ context.Context, userID int64, fingerprint string, labels []string) ([]engine_svc.DevicePrefView, error) {
	s.userID, s.labelsFP, s.labels = userID, fingerprint, labels
	return s.prefs(), s.err
}

var _ engine_svc.ProfileSvc = (*stubProfileSvc)(nil)

// profileServer 起真实路由树，引擎配置服务换成 stub，返回带浏览器会话的请求函数。
func profileServer(t *testing.T, stub *stubProfileSvc) func(method, path, body string) (*http.Response, json.RawMessage) {
	t.Helper()
	server := newEngineServer(t, &stubEngineSvc{})
	engine_svc.SetProfiles(stub)
	t.Cleanup(func() { engine_svc.SetProfiles(engine_svc.NewProfiles()) })
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), 7)
	require.NoError(t, err)
	return func(method, path, body string) (*http.Response, json.RawMessage) {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		req.AddCookie(&http.Cookie{Name: "server_session", Value: sid})
		req.Header.Set("X-CSRF-Token", sess.CSRFToken)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		t.Cleanup(func() { _ = resp.Body.Close() })
		var envelope struct {
			Code int             `json:"code"`
			Data json.RawMessage `json:"data"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
		return resp, envelope.Data
	}
}

const wantProfileJSON = `{"sync_id":"%s","name":"CC","type":"claudecode","provider_key":"","model_key":"","env_json":"",` +
	`"reasoning_effort":"high","config":{"sandbox":"workspace-write"},"account_default":true,"agent_count":2}`

func profileJSON(syncID string) string { return strings.Replace(wantProfileJSON, "%s", syncID, 1) }

func TestListEngineProfiles_ThenReturnsTheProfilesOfTheSessionAccount(t *testing.T) {
	stub := &stubProfileSvc{}
	do := profileServer(t, stub)

	resp, data := do(http.MethodGet, "/v1/engine/profiles", "")

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, int64(7), stub.userID)
	assert.JSONEq(t, `{"profiles":[`+profileJSON("ep-cc")+`]}`, string(data))
}

func TestGetEngineProfile_ThenAddressesItBySyncID(t *testing.T) {
	stub := &stubProfileSvc{}
	do := profileServer(t, stub)

	resp, data := do(http.MethodGet, "/v1/engine/profiles/ep-cc", "")

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "ep-cc", stub.syncID)
	assert.JSONEq(t, profileJSON("ep-cc"), string(data))
}

// 服务层的业务码原样到浏览器：查不到是 404 + 30917。
func TestGetEngineProfile_GivenNotFound_ThenReturnsTheDedicatedCode(t *testing.T) {
	stub := &stubProfileSvc{err: i18n.NewNotFoundError(context.Background(), code.EngineProfileNotFound)}
	do := profileServer(t, stub)

	resp, _ := do(http.MethodGet, "/v1/engine/profiles/missing", "")

	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

// 新建：类型、名称与 config 原样落进服务层入参（config 是对象原文）；账号来自会话。
func TestCreateEngineProfile_ThenCarriesTheFieldsThroughToTheService(t *testing.T) {
	stub := &stubProfileSvc{}
	do := profileServer(t, stub)

	resp, data := do(http.MethodPost, "/v1/engine/profiles",
		`{"type":"claudecode","name":"CC","provider_key":"anthropic-main","model_key":"m1","reasoning_effort":"high","env_json":"{}","config":{"sandbox":"workspace-write","futureKey":1}}`)

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, int64(7), stub.in.UserID)
	require.NotNil(t, stub.in.Type)
	assert.Equal(t, "claudecode", *stub.in.Type)
	require.NotNil(t, stub.in.Name)
	assert.Equal(t, "CC", *stub.in.Name)
	assert.Equal(t, "anthropic-main", *stub.in.ProviderKey)
	assert.Equal(t, "m1", *stub.in.ModelKey)
	assert.Equal(t, "{}", *stub.in.EnvJSON)
	assert.JSONEq(t, `{"sandbox":"workspace-write","futureKey":1}`, string(stub.in.Config))
	assert.JSONEq(t, profileJSON("ep-new"), string(data))
}

// 修改：sync_id 取自路径；请求体里的 type 不被接受（类型不可改），没带的字段到服务层是 nil（不改）。
func TestUpdateEngineProfile_GivenATypeInTheBody_ThenItNeverReachesTheService(t *testing.T) {
	stub := &stubProfileSvc{}
	do := profileServer(t, stub)

	resp, _ := do(http.MethodPatch, "/v1/engine/profiles/ep-cc", `{"type":"codex","name":"Renamed"}`)

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "ep-cc", stub.in.SyncID)
	assert.Nil(t, stub.in.Type, "类型不可改")
	require.NotNil(t, stub.in.Name)
	assert.Equal(t, "Renamed", *stub.in.Name)
	assert.Nil(t, stub.in.ProviderKey)
	assert.Empty(t, stub.in.Config)
}

// 删除：响应列出改为跟随上一级的成员与部门（空也是 []）。
func TestDeleteEngineProfile_ThenReturnsTheAffectedReferences(t *testing.T) {
	stub := &stubProfileSvc{}
	do := profileServer(t, stub)

	resp, data := do(http.MethodDelete, "/v1/engine/profiles/ep-codex", "")

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "ep-codex", stub.syncID)
	assert.JSONEq(t, `{"references":{"agents":[{"sync_id":"a1","name":"Alice"}],"departments":[]}}`, string(data))
}

// 账号默认那一份删不掉：业务码 30918 到浏览器，控制台据此提示先改设默认。
func TestDeleteEngineProfile_GivenTheAccountDefault_ThenReturnsTheDedicatedCode(t *testing.T) {
	stub := &stubProfileSvc{err: i18n.NewError(context.Background(), code.EngineProfileAccountDefaultUndeletable)}
	server := profileServer(t, stub)

	resp, _ := server(http.MethodDelete, "/v1/engine/profiles/ep-cc", "")

	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
}

func TestEngineProfileReferences_ThenListsMembersAndDepartments(t *testing.T) {
	stub := &stubProfileSvc{}
	do := profileServer(t, stub)

	resp, data := do(http.MethodGet, "/v1/engine/profiles/ep-codex/references", "")

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "ep-codex", stub.syncID)
	assert.JSONEq(t, `{"agents":[],"departments":[{"sync_id":"d1","name":"R&D"}]}`, string(data))
}

func TestSetAccountDefaultEngineProfile_ThenAddressesItBySyncID(t *testing.T) {
	stub := &stubProfileSvc{}
	do := profileServer(t, stub)

	resp, data := do(http.MethodPut, "/v1/engine/profiles/ep-codex/account-default", "")

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "ep-codex", stub.syncID)
	assert.JSONEq(t, profileJSON("ep-codex"), string(data))
}

// 每设备 CLI 路径：列表带路径正文（控制台读得回才编辑得动），设置按（运行时, 设备）寻址，
// 空路径原样交给服务层（= 回到自动探测）。
func TestDeviceCLIPaths_ThenListAndSetByRuntimeAndDevice(t *testing.T) {
	stub := &stubProfileSvc{}
	do := profileServer(t, stub)

	resp, data := do(http.MethodGet, "/v1/engine/device-cli-paths", "")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.JSONEq(t, `{"cli_paths":[{"runtime":"claudecode","fingerprint":"sha256:aaaa","cli_path":"/usr/local/bin/claude"}]}`, string(data))

	resp, data = do(http.MethodPut, "/v1/engine/device-cli-paths", `{"runtime":"codex","fingerprint":"sha256:aaaa","cli_path":""}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, engine_svc.DeviceCLIPathWriteInput{UserID: 7, Runtime: "codex", Fingerprint: "sha256:aaaa", CLIPath: ""}, stub.cliPathIn)
	assert.JSONEq(t, `{"runtime":"codex","fingerprint":"sha256:aaaa","cli_path":""}`, string(data))
}

// 设置 › 设备：设备顺序即账号顺序（控制台没有本机优先开关），标签整组替换；两条写都交回新的
// 设备顺序，界面不必再读一次。
func TestDevicePrefs_ThenListReorderAndSetLabels(t *testing.T) {
	stub := &stubProfileSvc{}
	do := profileServer(t, stub)
	const want = `{"devices":[{"device_id":2,"fingerprint":"sha256:bbbb","name":"box","kind":"agentred","labels":["gpu"]},` +
		`{"device_id":1,"fingerprint":"sha256:aaaa","name":"mac","kind":"desktop","labels":[]}]}`

	resp, data := do(http.MethodGet, "/v1/engine/device-prefs", "")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, int64(7), stub.userID)
	assert.JSONEq(t, want, string(data))

	resp, data = do(http.MethodPut, "/v1/engine/device-prefs/order", `{"fingerprints":["sha256:bbbb","sha256:aaaa"]}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, []string{"sha256:bbbb", "sha256:aaaa"}, stub.order)
	assert.JSONEq(t, want, string(data))

	resp, data = do(http.MethodPut, "/v1/engine/device-prefs/labels", `{"fingerprint":"sha256:bbbb","labels":["gpu"]}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "sha256:bbbb", stub.labelsFP)
	assert.Equal(t, []string{"gpu"}, stub.labels)
	assert.JSONEq(t, want, string(data))

	// 清空标签是一个合法写入：labels 给空数组。
	resp, _ = do(http.MethodPut, "/v1/engine/device-prefs/labels", `{"fingerprint":"sha256:bbbb","labels":[]}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Empty(t, stub.labels)
}

// 引擎配置的读写只认浏览器会话：没有会话的请求进不来。
func TestEngineProfiles_GivenNoBrowserSession_ThenUnauthorized(t *testing.T) {
	server := newEngineServer(t, &stubEngineSvc{})
	stub := &stubProfileSvc{}
	engine_svc.SetProfiles(stub)
	t.Cleanup(func() { engine_svc.SetProfiles(engine_svc.NewProfiles()) })

	resp, err := http.Get(server.URL + "/v1/engine/profiles")
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })

	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Zero(t, stub.userID)
}

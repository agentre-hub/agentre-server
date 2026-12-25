package workspace_ctr_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/testutils"

	"github.com/agentre-hub/agentre-server/internal/api"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
)

const testCookieName = "server_session"

// stubWorkspaceSvc 记下实际收到的入参，实现 workspace_svc.WorkspaceSvc。
type stubWorkspaceSvc struct {
	agents              []workspace_svc.AgentView
	detail              *workspace_svc.DeviceDetailView
	detailInputs        []int64
	detailErr           error
	listCalled          bool
	dispatchPlan        *workspace_svc.WebDispatchPlan
	dispatchIn          []workspace_svc.WebDispatchPlanInput
	dispatchInputs      []string
	projects            []workspace_svc.ProjectNodeView
	machines            []workspace_svc.ProjectMachineView
	machineInputs       []string
	machineErr          error
	locationInputs      []workspace_svc.SetProjectLocationInput
	locationErr         error
	orgOps              []string
	orgInputs           []workspace_svc.OrgWriteInput
	orgErr              error
	orgChart            *workspace_svc.OrgChartView
	orgChartInputs      []int64
	availability        []workspace_svc.EngineProfileDeviceView
	availabilityIn      []string
	plugins             []workspace_svc.PluginRowView
	pluginUIOwners      []workspace_svc.PluginUIOwnerView
	pluginCreates       []workspace_svc.PluginCreateInput
	pluginUpdates       []workspace_svc.PluginUpdateInput
	pluginDeletes       []string
	pluginSources       []workspace_svc.PluginSourceRowView
	pluginSourceCreates []workspace_svc.PluginSourceCreateInput
	pluginSourceDeletes []string
	webApps             []workspace_svc.WebAppRowView
	webAppDeletes       []string
}

func (s *stubWorkspaceSvc) EngineProfileAvailability(
	_ context.Context, userID int64, engineSyncID string,
) ([]workspace_svc.EngineProfileDeviceView, error) {
	s.availabilityIn = append(s.availabilityIn, fmt.Sprintf("%d:%s", userID, engineSyncID))
	return s.availability, nil
}

func (s *stubWorkspaceSvc) OrgChart(_ context.Context, userID int64) (*workspace_svc.OrgChartView, error) {
	s.orgChartInputs = append(s.orgChartInputs, userID)
	if s.orgChart == nil {
		return &workspace_svc.OrgChartView{}, nil
	}
	return s.orgChart, nil
}

func (s *stubWorkspaceSvc) ListAccountAgents(_ context.Context, _ int64) ([]workspace_svc.AgentView, error) {
	s.listCalled = true
	return s.agents, nil
}

func (s *stubWorkspaceSvc) WebDispatchPlan(_ context.Context, in workspace_svc.WebDispatchPlanInput) (*workspace_svc.WebDispatchPlan, error) {
	s.dispatchInputs = append(s.dispatchInputs, in.AgentSyncID, in.ProjectSyncID)
	s.dispatchIn = append(s.dispatchIn, in)
	return s.dispatchPlan, nil
}

func (s *stubWorkspaceSvc) DeviceDetail(_ context.Context, _ int64, deviceID int64) (*workspace_svc.DeviceDetailView, error) {
	s.detailInputs = append(s.detailInputs, deviceID)
	if s.detailErr != nil {
		return nil, s.detailErr
	}
	return s.detail, nil
}

func (s *stubWorkspaceSvc) AccountProjects(_ context.Context, _ int64) ([]workspace_svc.ProjectNodeView, error) {
	return s.projects, nil
}

func (s *stubWorkspaceSvc) ProjectMachines(
	_ context.Context, userID int64, projectSyncID string,
) ([]workspace_svc.ProjectMachineView, error) {
	s.machineInputs = append(s.machineInputs,
		fmt.Sprintf("%d:%s", userID, projectSyncID))
	if s.machineErr != nil {
		return nil, s.machineErr
	}
	return s.machines, nil
}

func (s *stubWorkspaceSvc) SetProjectLocation(
	_ context.Context, in workspace_svc.SetProjectLocationInput,
) (*workspace_svc.OrgWriteResult, error) {
	s.locationInputs = append(s.locationInputs, in)
	if s.locationErr != nil {
		return nil, s.locationErr
	}
	return &workspace_svc.OrgWriteResult{SyncID: "pl-written", Version: 43}, nil
}

// 组织面写通道：记下每一次调用是哪个动作、带着什么入参，controller 测试据此断言
// 账号来自鉴权上下文、只有请求真的提到的键被送下去。
func (s *stubWorkspaceSvc) CreateOrgObject(
	_ context.Context, in workspace_svc.OrgWriteInput,
) (*workspace_svc.OrgWriteResult, error) {
	return s.recordOrgWrite("create", in)
}

func (s *stubWorkspaceSvc) UpdateOrgObject(
	_ context.Context, in workspace_svc.OrgWriteInput,
) (*workspace_svc.OrgWriteResult, error) {
	return s.recordOrgWrite("update", in)
}

func (s *stubWorkspaceSvc) DeleteOrgObject(
	_ context.Context, in workspace_svc.OrgWriteInput,
) (*workspace_svc.OrgWriteResult, error) {
	return s.recordOrgWrite("delete", in)
}

func (s *stubWorkspaceSvc) recordOrgWrite(
	op string, in workspace_svc.OrgWriteInput,
) (*workspace_svc.OrgWriteResult, error) {
	s.orgOps = append(s.orgOps, op)
	s.orgInputs = append(s.orgInputs, in)
	if s.orgErr != nil {
		return nil, s.orgErr
	}
	return &workspace_svc.OrgWriteResult{SyncID: "written-1", Version: 42}, nil
}

func (s *stubWorkspaceSvc) ListPlugins(_ context.Context, _ int64) (*workspace_svc.PluginListView, error) {
	return &workspace_svc.PluginListView{Plugins: s.plugins, UIOwners: s.pluginUIOwners}, nil
}

func (s *stubWorkspaceSvc) CreatePlugin(_ context.Context, in workspace_svc.PluginCreateInput) (*workspace_svc.OrgWriteResult, error) {
	s.pluginCreates = append(s.pluginCreates, in)
	return &workspace_svc.OrgWriteResult{SyncID: "plug-created", Version: 51}, nil
}

func (s *stubWorkspaceSvc) UpdatePlugin(_ context.Context, in workspace_svc.PluginUpdateInput) (*workspace_svc.OrgWriteResult, error) {
	s.pluginUpdates = append(s.pluginUpdates, in)
	return &workspace_svc.OrgWriteResult{SyncID: in.SyncID, Version: 52}, nil
}

func (s *stubWorkspaceSvc) DeletePlugin(_ context.Context, userID int64, syncID string) (*workspace_svc.OrgWriteResult, error) {
	s.pluginDeletes = append(s.pluginDeletes, fmt.Sprintf("%d:%s", userID, syncID))
	return &workspace_svc.OrgWriteResult{SyncID: syncID, Version: 53}, nil
}

func (s *stubWorkspaceSvc) ListPluginSources(_ context.Context, _ int64) ([]workspace_svc.PluginSourceRowView, error) {
	return s.pluginSources, nil
}

func (s *stubWorkspaceSvc) CreatePluginSource(_ context.Context, in workspace_svc.PluginSourceCreateInput) (*workspace_svc.OrgWriteResult, error) {
	s.pluginSourceCreates = append(s.pluginSourceCreates, in)
	return &workspace_svc.OrgWriteResult{SyncID: "src-created", Version: 61}, nil
}

func (s *stubWorkspaceSvc) DeletePluginSource(_ context.Context, userID int64, syncID string) (*workspace_svc.OrgWriteResult, error) {
	s.pluginSourceDeletes = append(s.pluginSourceDeletes, fmt.Sprintf("%d:%s", userID, syncID))
	return &workspace_svc.OrgWriteResult{SyncID: syncID, Version: 62}, nil
}

func (s *stubWorkspaceSvc) ListWebApps(_ context.Context, _ int64) ([]workspace_svc.WebAppRowView, error) {
	return s.webApps, nil
}

func (s *stubWorkspaceSvc) DeleteWebApp(_ context.Context, _ int64, syncID string) (*workspace_svc.OrgWriteResult, error) {
	s.webAppDeletes = append(s.webAppDeletes, syncID)
	return &workspace_svc.OrgWriteResult{SyncID: syncID, Version: 21}, nil
}

var _ workspace_svc.WorkspaceSvc = (*stubWorkspaceSvc)(nil)

func newWorkspaceTestServer(t *testing.T, stub *stubWorkspaceSvc) *httptest.Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	workspace_svc.SetDefault(stub)
	t.Cleanup(func() { workspace_svc.SetDefault(workspace_svc.New()) })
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

// newSessionCookieWithCSRF 另外交出这次会话的 CSRF 令牌：凭 cookie 鉴权的写操作
// 必须出示它（见 middleware.SessionOrDeviceAuth）。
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

// 浏览器 session 登录的 web 端要能拿到总览页的账号级 Agent 清单，逐档带可用性
// 与「当前生效」标记。
func TestListAgents_WorksForBrowserSession(t *testing.T) {
	stub := &stubWorkspaceSvc{agents: []workspace_svc.AgentView{
		{
			SyncID: "agent-1", Name: "前端 Agent", DepartmentName: "工程",
			Engine:        workspace_svc.DispatchEngineView{SyncID: "ep-1", Name: "Claude", Runtime: "claude_code"},
			EngineFollows: true, Runnable: true,
		},
	}}
	server := newWorkspaceTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/workspace/agents", cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.True(t, stub.listCalled)

	var got struct {
		Agents []struct {
			SyncID         string `json:"sync_id"`
			Name           string `json:"name"`
			DepartmentName string `json:"department_name"`
			Engine         struct {
				SyncID  string `json:"sync_id"`
				Name    string `json:"name"`
				Runtime string `json:"runtime"`
			} `json:"engine"`
			EngineFollows bool `json:"engine_follows"`
			Runnable      bool `json:"runnable"`
		} `json:"agents"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	require.Len(t, got.Agents, 1)
	assert.Equal(t, "前端 Agent", got.Agents[0].Name)
	assert.Equal(t, "ep-1", got.Agents[0].Engine.SyncID)
	assert.Equal(t, "Claude", got.Agents[0].Engine.Name)
	assert.Equal(t, "claude_code", got.Agents[0].Engine.Runtime)
	assert.True(t, got.Agents[0].EngineFollows)
	assert.True(t, got.Agents[0].Runnable)
}

// 控制台已有会话的「跟随」值：成员这一层之后实际跑的模型与力度原样透传，没有的键缺席。
func TestListAgents_CarriesEffectiveModelAndEffort(t *testing.T) {
	stub := &stubWorkspaceSvc{agents: []workspace_svc.AgentView{
		{SyncID: "agent-1", Name: "A",
			EffectiveModel:           workspace_svc.EffectiveModelView{ProviderKey: "prov-1", ModelKey: "mk-2"},
			EffectiveReasoningEffort: "low"},
		{SyncID: "agent-2", Name: "B", EffectiveModel: workspace_svc.EffectiveModelView{CLIModel: "opus"}},
	}}
	server := newWorkspaceTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/workspace/agents", cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var got struct {
		Agents []struct {
			EffectiveModel struct {
				ProviderKey string `json:"provider_key"`
				ModelKey    string `json:"model_key"`
				CLIModel    string `json:"cli_model"`
			} `json:"effective_model"`
			EffectiveReasoningEffort string `json:"effective_reasoning_effort"`
		} `json:"agents"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	require.Len(t, got.Agents, 2)
	assert.Equal(t, "prov-1", got.Agents[0].EffectiveModel.ProviderKey)
	assert.Equal(t, "mk-2", got.Agents[0].EffectiveModel.ModelKey)
	assert.Equal(t, "low", got.Agents[0].EffectiveReasoningEffort)
	assert.Equal(t, "opus", got.Agents[1].EffectiveModel.CLIModel)
	assert.Empty(t, got.Agents[1].EffectiveReasoningEffort)
}

// 「从项目里挑一个 Agent」要的两样透传出去：Agent 图标与它直接加入的项目。
// 一个 Agent 没加入任何项目时 project_sync_ids 必须**缺席**（omitempty），不发
// 一个空数组——浏览器那侧「没有成员关系」与「后端还没实现这一档」得分得开。
func TestListAgents_CarriesAvatarIconAndDirectProjects(t *testing.T) {
	stub := &stubWorkspaceSvc{agents: []workspace_svc.AgentView{
		{SyncID: "agent-1", Name: "后端 Agent", AvatarColor: "agent-1", AvatarIcon: "server-cog",
			ProjectSyncIDs: []string{"proj-a", "proj-b"}, Runnable: true},
		{SyncID: "agent-2", Name: "文档 Agent", AvatarColor: "agent-11"},
	}}
	server := newWorkspaceTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/workspace/agents", cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var got struct {
		Agents []struct {
			SyncID         string   `json:"sync_id"`
			AvatarIcon     string   `json:"avatar_icon"`
			ProjectSyncIDs []string `json:"project_sync_ids"`
		} `json:"agents"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	require.Len(t, got.Agents, 2)
	assert.Equal(t, "server-cog", got.Agents[0].AvatarIcon)
	assert.Equal(t, []string{"proj-a", "proj-b"}, got.Agents[0].ProjectSyncIDs)
	assert.Empty(t, got.Agents[1].AvatarIcon)
	assert.Empty(t, got.Agents[1].ProjectSyncIDs)
}

// 未登录（无 cookie、无 device JWT）必须被拒绝——这条端点不是公开的。
func TestListAgents_RejectsUnauthenticated(t *testing.T) {
	server := newWorkspaceTestServer(t, &stubWorkspaceSvc{})
	resp := get(t, server.URL+"/v1/workspace/agents", "")
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

// 设备详情端点把 query 里的 device_id 原样转给 service，并把 agentred 的
// 「能跑的 Agent」与「项目」透传回去。
func TestDeviceDetail_WorksForBrowserSession_WithDeviceIDQuery(t *testing.T) {
	stub := &stubWorkspaceSvc{detail: &workspace_svc.DeviceDetailView{
		DeviceID: 20, Kind: "agentred",
		RunnableAgents: []workspace_svc.RunnableAgentView{{SyncID: "agent-1", Name: "前端 Agent", Rank: 2}},
		Projects:       []workspace_svc.ProjectView{{SyncID: "proj-1", Name: "agentre-server", Configured: true}},
	}}
	server := newWorkspaceTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/workspace/device-detail?device_id=20", cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, []int64{20}, stub.detailInputs)

	var got struct {
		Kind           string `json:"kind"`
		RunnableAgents []struct {
			Name string `json:"name"`
			Rank int    `json:"rank"`
		} `json:"runnable_agents"`
		Projects []struct {
			Name       string `json:"name"`
			Configured bool   `json:"configured"`
		} `json:"projects"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	assert.Equal(t, "agentred", got.Kind)
	require.Len(t, got.RunnableAgents, 1)
	assert.Equal(t, 2, got.RunnableAgents[0].Rank)
	require.Len(t, got.Projects, 1)
	assert.True(t, got.Projects[0].Configured)
}

// 派发计划端点：query 里的成员、项目、手动指定设备与换用的引擎配置原样转给 service，
// 账号取自鉴权上下文。转丢了不会报错，只会静默回落——用户挑了 B 机，活派到了 A 机上。
func TestDispatchTarget_ForwardsAgentProjectDeviceAndEngine(t *testing.T) {
	stub := &stubWorkspaceSvc{dispatchPlan: &workspace_svc.WebDispatchPlan{AgentSyncID: "agent-1"}}
	server := newWorkspaceTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/workspace/dispatch-target?agent_sync_id=agent-1&project_sync_id=proj-1"+
		"&device=fp-b&engine_sync_id=eng-2", cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	require.Len(t, stub.dispatchIn, 1)
	assert.Equal(t, workspace_svc.WebDispatchPlanInput{
		UserID: 7, AgentSyncID: "agent-1", ProjectSyncID: "proj-1", Device: "fp-b", EngineSyncID: "eng-2",
	}, stub.dispatchIn[0])
}

// 应答就是 agrctl 账号模式（agentre internal/pkg/ctlaccount 的 dispatchPlan）读的形状：
// found、engine、按派发顺序的 devices（每台带 reason，通过时码为空）与 chosen（含 cwd、
// 引擎配置同步标识与运行时）；选中设备上已配置的项目一并带出。
func TestDispatchTarget_RespondsWithEngineDevicesAndChosen(t *testing.T) {
	stub := &stubWorkspaceSvc{dispatchPlan: &workspace_svc.WebDispatchPlan{
		AgentSyncID: "agent-1", Found: true, ChosenBy: "account_order",
		Engine: workspace_svc.DispatchEngineView{SyncID: "eng-1", Name: "Claude", Runtime: "claudecode"},
		Devices: []workspace_svc.DispatchDeviceView{
			{DeviceID: 21, Fingerprint: "fp-a", Name: "公司 Mac mini", Kind: "agentred", Eligible: true, Chosen: true},
			{DeviceID: 22, Fingerprint: "fp-b", Name: "家里", Kind: "desktop",
				Reason: workspace_svc.DispatchReasonView{Code: "label_missing", Labels: []string{"gpu"}, LastSeen: 1700}},
		},
		Chosen: &workspace_svc.WebDispatchChoice{
			DeviceFingerprint: "fp-a", DeviceID: 21, DeviceName: "公司 Mac mini", Kind: "agentred",
			Cwd: "/srv/agentre-server", EngineSyncID: "eng-1", Runtime: "claudecode",
		},
		Projects:                 []workspace_svc.ProjectView{{SyncID: "proj-1", Name: "agentre-server", Configured: true}},
		EffectiveModel:           workspace_svc.EffectiveModelView{ProviderKey: "prov-1", ModelKey: "mk-2"},
		EffectiveReasoningEffort: "high",
	}}
	server := newWorkspaceTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/workspace/dispatch-target?agent_sync_id=agent-1&project_sync_id=proj-1", cookie.Value)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var got map[string]any
	testutils.DecodeEnvelope(t, resp, &got)
	assert.Equal(t, map[string]any{
		"agent_sync_id": "agent-1", "found": true, "chosen_by": "account_order",
		"engine": map[string]any{"sync_id": "eng-1", "name": "Claude", "runtime": "claudecode"},
		"devices": []any{
			map[string]any{"device_id": float64(21), "device_fingerprint": "fp-a", "device_name": "公司 Mac mini",
				"kind": "agentred", "eligible": true, "chosen": true,
				"reason": map[string]any{"code": "", "last_seen": float64(0), "runtime": "", "labels": []any{},
					"project": "", "provider": "", "engine": ""}},
			map[string]any{"device_id": float64(22), "device_fingerprint": "fp-b", "device_name": "家里",
				"kind": "desktop", "eligible": false, "chosen": false,
				"reason": map[string]any{"code": "label_missing", "last_seen": float64(1700), "runtime": "",
					"labels": []any{"gpu"}, "project": "", "provider": "", "engine": ""}},
		},
		"chosen": map[string]any{"device_fingerprint": "fp-a", "device_id": float64(21),
			"device_name": "公司 Mac mini", "kind": "agentred", "cwd": "/srv/agentre-server",
			"engine_sync_id": "eng-1", "runtime": "claudecode"},
		"projects":                   []any{map[string]any{"sync_id": "proj-1", "name": "agentre-server", "configured": true}},
		"effective_model":            map[string]any{"provider_key": "prov-1", "model_key": "mk-2"},
		"effective_reasoning_effort": "high",
	}, got)
}

// 全部设备都不通过：chosen 是 null（不是缺席），devices 照常逐台给原因。
func TestDispatchTarget_GivenNotFound_ThenChosenIsNull(t *testing.T) {
	stub := &stubWorkspaceSvc{dispatchPlan: &workspace_svc.WebDispatchPlan{AgentSyncID: "agent-1"}}
	server := newWorkspaceTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/workspace/dispatch-target?agent_sync_id=agent-1", cookie.Value)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var got map[string]any
	testutils.DecodeEnvelope(t, resp, &got)
	assert.Contains(t, got, "chosen")
	assert.Nil(t, got["chosen"])
	assert.Equal(t, false, got["found"])
	assert.Equal(t, []any{}, got["devices"])
}

// 未登录（无 cookie、无 device JWT）必须被拒绝——派发计划不是公开端点。
func TestDispatchTarget_RejectsUnauthenticated(t *testing.T) {
	server := newWorkspaceTestServer(t, &stubWorkspaceSvc{})
	resp := get(t, server.URL+"/v1/workspace/dispatch-target?agent_sync_id=agent-1", "")
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

// 不属于自己账号 / 不存在的设备：service 报 NotFound，controller 原样透传，
// 不吞成 500、也不悄悄返回空详情。
//
// 断言必须落到**业务码**上。只断言「状态码不是 200」时，controller 把 NotFound
// 吞成 500 一样能过——那正是这段注释禁止的那一种。
func TestDeviceDetail_PropagatesNotFoundFromService(t *testing.T) {
	stub := &stubWorkspaceSvc{
		detailErr: i18n.NewNotFoundError(context.Background(), code.DeviceNotFound),
	}
	server := newWorkspaceTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/workspace/device-detail?device_id=99", cookie.Value)

	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var envelope struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(body, &envelope))
	assert.Equal(t, code.DeviceNotFound, envelope.Code)
	assert.Empty(t, envelope.Data)
}

// 会话索引的项目轴：项目树带父标识与颜色，浏览器据此把项目递归成组头。
func TestListProjects_CarriesTreeShapeWithoutPaths(t *testing.T) {
	stub := &stubWorkspaceSvc{projects: []workspace_svc.ProjectNodeView{
		{SyncID: "proj-parent", Name: "后端", Color: "#3B82F6"},
		{SyncID: "proj-child", Name: "agentre-server", Color: "#10B981",
			ParentSyncID: "proj-parent", SortOrder: 2},
	}}
	server := newWorkspaceTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/workspace/projects", cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var got struct {
		Projects []struct {
			SyncID       string `json:"sync_id"`
			Name         string `json:"name"`
			Color        string `json:"color"`
			ParentSyncID string `json:"parent_sync_id"`
			SortOrder    int    `json:"sort_order"`
		} `json:"projects"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	require.Len(t, got.Projects, 2)
	assert.Equal(t, "proj-parent", got.Projects[1].ParentSyncID)
	assert.Equal(t, 2, got.Projects[1].SortOrder)
	assert.Equal(t, "#10B981", got.Projects[1].Color)
}

// 项目图标要过线到浏览器，才能画「项目色底 + 项目自己的图标」而不是通用文件夹；
// 从没选过图标的项目其响应里干脆不带这个键（omitempty），不是服务端替它补一个。
func TestListProjects_CarriesIconAndOmitsItWhenAbsent(t *testing.T) {
	stub := &stubWorkspaceSvc{projects: []workspace_svc.ProjectNodeView{
		{SyncID: "proj-with-icon", Name: "后端", Icon: "🚀", Color: "#3B82F6"},
		{SyncID: "proj-no-icon", Name: "前端", Color: "#10B981"},
	}}
	server := newWorkspaceTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/workspace/projects", cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	var envelope struct {
		Code int `json:"code"`
		Data struct {
			Projects []struct {
				SyncID string `json:"sync_id"`
				Icon   string `json:"icon"`
			} `json:"projects"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(body, &envelope), "response body: %s", body)
	require.Equal(t, 0, envelope.Code)
	require.Len(t, envelope.Data.Projects, 2)

	byID := map[string]string{}
	for _, p := range envelope.Data.Projects {
		byID[p.SyncID] = p.Icon
	}
	assert.Equal(t, "🚀", byID["proj-with-icon"])
	assert.Empty(t, byID["proj-no-icon"])
	assert.NotContains(t, string(body), `"icon":""`, "空图标不该伪造成一个空字符串键，omitempty 该把键整个省掉")
}

// 引擎配置编辑框「各设备上」：按账号设备顺序逐台给判定、原因与该运行时版本。
func TestEngineProfileAvailability_RespondsWithDevicesInOrder(t *testing.T) {
	stub := &stubWorkspaceSvc{availability: []workspace_svc.EngineProfileDeviceView{
		{DispatchDeviceView: workspace_svc.DispatchDeviceView{
			DeviceID: 21, Fingerprint: "fp-a", Name: "公司 Mac mini", Kind: "agentred", Eligible: true,
		}, Version: "2.1.0"},
		{DispatchDeviceView: workspace_svc.DispatchDeviceView{
			DeviceID: 22, Fingerprint: "fp-b", Name: "家里", Kind: "desktop",
			Reason: workspace_svc.DispatchReasonView{Code: "offline", LastSeen: 1700},
		}},
	}}
	server := newWorkspaceTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/workspace/engine-profile-availability?engine_sync_id=eng-1", cookie.Value)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, []string{"7:eng-1"}, stub.availabilityIn)

	var got struct {
		Devices []struct {
			DeviceFingerprint string `json:"device_fingerprint"`
			DeviceName        string `json:"device_name"`
			Kind              string `json:"kind"`
			Eligible          bool   `json:"eligible"`
			Version           string `json:"version"`
			Reason            struct {
				Code     string `json:"code"`
				LastSeen int64  `json:"last_seen"`
			} `json:"reason"`
		} `json:"devices"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	require.Len(t, got.Devices, 2)
	assert.Equal(t, "fp-a", got.Devices[0].DeviceFingerprint)
	assert.True(t, got.Devices[0].Eligible)
	assert.Equal(t, "2.1.0", got.Devices[0].Version)
	assert.Equal(t, "家里", got.Devices[1].DeviceName)
	assert.Equal(t, "offline", got.Devices[1].Reason.Code)
	assert.Equal(t, int64(1700), got.Devices[1].Reason.LastSeen)
}

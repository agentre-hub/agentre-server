package workspace_ctr_test

import (
	"net/http"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// 组织面读端点的 controller 层（规格 2026-08-18「server 端的组织管理面」）：
// 浏览器仅凭会话就要读到索引与详情的全部材料。

// 索引与详情一次取回：空部门照常在场、父子关系读得到、Agent 带着详情要编辑的
// 那一份完整字段。
func TestOrgChart_ServesDepartmentsAndAgentsForBrowserSession(t *testing.T) {
	stub := &stubWorkspaceSvc{orgChart: &workspace_svc.OrgChartView{
		Departments: []workspace_svc.OrgDepartmentView{
			{SyncID: "dept-empty", Name: "还没人的部门", SortOrder: 0},
			{SyncID: "dept-eng", Name: "工程", AccentColor: "#3B6896",
				LeadAgentSyncID: "agent-1", SortOrder: 1},
			{SyncID: "dept-fe", Name: "前端", ParentSyncID: "dept-eng", SortOrder: 2,
				DefaultEngineProfileSyncID: "ep-2",
				InheritedEngine:            workspace_svc.DispatchEngineView{SyncID: "ep-3", Name: "上级的 Codex", Runtime: "codex"}},
		},
		Agents: []workspace_svc.OrgAgentView{{
			SyncID: "agent-1", Name: "前端 Agent", Description: "管样式的",
			AvatarColor: "#3B6896", AvatarIcon: "sparkles", SystemBadge: "default",
			DepartmentSyncID: "dept-eng", SortOrder: 3,
			PromptJSON: `{"text":"你是一个前端"}`, ToolsJSON: `{"granted":["org"]}`,
			UIEnabled: true,
			Engine: syncwire.AgentEnginePayload{
				EngineProfileSyncID: "ep-1",
				ExecConstraint:      syncwire.ExecConstraintPayload{Mode: "devices", Devices: []string{"fp-online"}},
				SkillGrantsRuntime:  "codex", SkillGrantsJSON: `{"granted":["web-search"]}`,
				// 存着的模型 / 力度覆盖（规格 2026-12-10）。
				MemberOverride: syncwire.MemberOverride{
					Model:           &syncwire.ModelOverride{Source: "provider", ProviderKey: "prov-1", ModelKey: "mk-2"},
					ReasoningEffort: "high",
				},
			},
			EffectiveEngine: workspace_svc.DispatchEngineView{SyncID: "ep-1", Name: "公司的 Codex", Runtime: "codex"},
			EngineSource:    "member",
			InheritedEngine: workspace_svc.DispatchEngineView{SyncID: "ep-2", Name: "部门的 Codex", Runtime: "codex"},
			// 两项都适用，生效值是覆盖的值。
			ModelOverrideApplicable:           true,
			ReasoningEffortOverrideApplicable: true,
			EffectiveModel:                    workspace_svc.EffectiveModelView{ProviderKey: "prov-1", ModelKey: "mk-2"},
			EffectiveReasoningEffort:          "high",
		}},
	}}
	server := newWorkspaceTestServer(t, stub)
	cookie := newSessionCookie(t, 7)

	resp := get(t, server.URL+"/v1/workspace/org", cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, []int64{7}, stub.orgChartInputs, "账号来自会话")

	var got struct {
		Departments []struct {
			SyncID          string `json:"sync_id"`
			Name            string `json:"name"`
			ParentSyncID    string `json:"parent_sync_id"`
			LeadAgentSyncID string `json:"lead_agent_sync_id"`
			AccentColor     string `json:"accent_color"`
			SortOrder       int    `json:"sort_order"`
			DefaultEngine   string `json:"default_engine_profile_sync_id"`
			InheritedEngine struct {
				SyncID  string `json:"sync_id"`
				Name    string `json:"name"`
				Runtime string `json:"runtime"`
			} `json:"inherited_engine"`
		} `json:"departments"`
		Agents []struct {
			SyncID            string `json:"sync_id"`
			Name              string `json:"name"`
			Description       string `json:"description"`
			AvatarColor       string `json:"avatar_color"`
			AvatarIcon        string `json:"avatar_icon"`
			SystemBadge       string `json:"system_badge"`
			DepartmentSyncID  string `json:"department_sync_id"`
			ParentAgentSyncID string `json:"parent_agent_sync_id"`
			SortOrder         int    `json:"sort_order"`
			PromptJSON        string `json:"prompt_json"`
			ToolsJSON         string `json:"tools_json"`
			UIEnabled         bool   `json:"ui_enabled"`
			Engine            *struct {
				EngineProfileSyncID string `json:"engine_profile_sync_id"`
				ExecConstraint      struct {
					Mode    string   `json:"mode"`
					Devices []string `json:"devices"`
				} `json:"exec_constraint"`
				SkillGrantsRuntime string `json:"skill_grants_runtime"`
				SkillGrantsJSON    string `json:"skill_grants_json"`
				// 存着的模型 / 力度覆盖（规格 2026-12-10）：引用全是字符串，不是数字 id。
				ModelOverride *struct {
					Source      string `json:"source"`
					ProviderKey string `json:"provider_key"`
					ModelKey    string `json:"model_key"`
					Runtime     string `json:"runtime"`
					CLIModel    string `json:"cli_model"`
				} `json:"model_override"`
				ReasoningEffortOverride string `json:"reasoning_effort_override"`
			} `json:"engine"`
			EffectiveEngine struct {
				SyncID  string `json:"sync_id"`
				Name    string `json:"name"`
				Runtime string `json:"runtime"`
			} `json:"effective_engine"`
			EngineSource    string `json:"engine_source"`
			InheritedEngine struct {
				SyncID  string `json:"sync_id"`
				Name    string `json:"name"`
				Runtime string `json:"runtime"`
			} `json:"inherited_engine"`
			EngineFollows bool `json:"engine_follows"`
			// 覆盖适不适用于生效的引擎配置，以及成员这一层之后实际跑的值。
			ModelOverrideApplicable           bool `json:"model_override_applicable"`
			ReasoningEffortOverrideApplicable bool `json:"reasoning_effort_override_applicable"`
			EffectiveModel                    struct {
				ProviderKey string `json:"provider_key"`
				ModelKey    string `json:"model_key"`
				CLIModel    string `json:"cli_model"`
			} `json:"effective_model"`
			EffectiveReasoningEffort string `json:"effective_reasoning_effort"`
		} `json:"agents"`
	}
	testutils.DecodeEnvelope(t, resp, &got)

	require.Len(t, got.Departments, 3, "空部门照常摆组头")
	assert.Equal(t, "还没人的部门", got.Departments[0].Name)
	assert.Equal(t, "agent-1", got.Departments[1].LeadAgentSyncID)
	assert.Equal(t, "#3B6896", got.Departments[1].AccentColor)
	assert.Equal(t, "dept-eng", got.Departments[2].ParentSyncID)
	assert.Equal(t, "ep-2", got.Departments[2].DefaultEngine)
	assert.Empty(t, got.Departments[0].DefaultEngine)
	assert.Equal(t, "ep-3", got.Departments[2].InheritedEngine.SyncID)
	assert.Equal(t, "上级的 Codex", got.Departments[2].InheritedEngine.Name)
	assert.Empty(t, got.Departments[0].InheritedEngine.SyncID)

	require.Len(t, got.Agents, 1)
	agent := got.Agents[0]
	assert.Equal(t, "前端 Agent", agent.Name)
	assert.Equal(t, "管样式的", agent.Description)
	assert.Equal(t, "#3B6896", agent.AvatarColor)
	assert.Equal(t, "sparkles", agent.AvatarIcon)
	assert.Equal(t, "default", agent.SystemBadge)
	assert.Equal(t, "dept-eng", agent.DepartmentSyncID)
	assert.Equal(t, 3, agent.SortOrder)
	assert.Equal(t, `{"text":"你是一个前端"}`, agent.PromptJSON)
	assert.Equal(t, `{"granted":["org"]}`, agent.ToolsJSON)
	assert.True(t, agent.UIEnabled)

	require.NotNil(t, agent.Engine)
	assert.Equal(t, "ep-1", agent.Engine.EngineProfileSyncID)
	assert.Equal(t, "devices", agent.Engine.ExecConstraint.Mode)
	assert.Equal(t, []string{"fp-online"}, agent.Engine.ExecConstraint.Devices)
	assert.Equal(t, "codex", agent.Engine.SkillGrantsRuntime)
	assert.Equal(t, `{"granted":["web-search"]}`, agent.Engine.SkillGrantsJSON)
	assert.Equal(t, "公司的 Codex", agent.EffectiveEngine.Name)
	assert.Equal(t, "codex", agent.EffectiveEngine.Runtime)
	assert.Equal(t, "member", agent.EngineSource)
	require.NotNil(t, agent.Engine.ModelOverride, "存着的模型覆盖原样带出")
	assert.Equal(t, "provider", agent.Engine.ModelOverride.Source)
	assert.Equal(t, "prov-1", agent.Engine.ModelOverride.ProviderKey)
	assert.Equal(t, "mk-2", agent.Engine.ModelOverride.ModelKey)
	assert.Equal(t, "high", agent.Engine.ReasoningEffortOverride)
	assert.True(t, agent.ModelOverrideApplicable)
	assert.True(t, agent.ReasoningEffortOverrideApplicable)
	assert.Equal(t, "prov-1", agent.EffectiveModel.ProviderKey)
	assert.Equal(t, "mk-2", agent.EffectiveModel.ModelKey)
	assert.Empty(t, agent.EffectiveModel.CLIModel, "绑供应商时不写 CLI 模型")
	assert.Equal(t, "high", agent.EffectiveReasoningEffort)
	assert.Equal(t, "ep-2", agent.InheritedEngine.SyncID)
	assert.Equal(t, "部门的 Codex", agent.InheritedEngine.Name)
	assert.Equal(t, "codex", agent.InheritedEngine.Runtime)
	assert.False(t, agent.EngineFollows)
}

// 未登录读不到任何人的组织架构：读的范围与写的一样，只由鉴权上下文里的账号圈定。
func TestOrgReads_RejectUnauthenticated(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newWorkspaceTestServer(t, stub)

	for _, path := range []string{"/v1/workspace/org"} {
		t.Run(path, func(t *testing.T) {
			resp := get(t, server.URL+path, "")
			assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
		})
	}
	assert.Empty(t, stub.orgChartInputs)
}

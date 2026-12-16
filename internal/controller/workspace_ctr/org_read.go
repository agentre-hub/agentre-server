package workspace_ctr

import (
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/workspace"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
)

// 组织面的读端点（规格 2026-08-18「server 端的组织管理面」）。与写通道同理：
// 账号取自鉴权上下文，请求里没有身份字段；判定一概在 workspace_svc。

// OrgChart 回索引与详情的全部材料：部门（含空部门与父子关系）与 Agent（含完整
// 组织字段、执行设置与生效的引擎配置）。
func (w *Workspace) OrgChart(c *gin.Context, req *api.OrgChartRequest) (*api.OrgChartResponse, error) {
	chart, err := workspace_svc.Default().OrgChart(c.Request.Context(), ginctx.UserID(c))
	if err != nil {
		return nil, err
	}
	resp := &api.OrgChartResponse{
		Departments: make([]api.OrgDepartmentItem, 0, len(chart.Departments)),
		Agents:      make([]api.OrgAgentItem, 0, len(chart.Agents)),
	}
	for _, d := range chart.Departments {
		resp.Departments = append(resp.Departments, api.OrgDepartmentItem{
			SyncID: d.SyncID, Name: d.Name, Description: d.Description,
			Icon: d.Icon, AccentColor: d.AccentColor, ParentSyncID: d.ParentSyncID,
			LeadAgentSyncID: d.LeadAgentSyncID, SortOrder: d.SortOrder,
			DefaultEngineProfileSyncID: d.DefaultEngineProfileSyncID,
			InheritedEngine:            engineItem(d.InheritedEngine),
		})
	}
	for _, a := range chart.Agents {
		resp.Agents = append(resp.Agents, api.OrgAgentItem{
			SyncID: a.SyncID, Name: a.Name, Description: a.Description,
			AvatarColor: a.AvatarColor, AvatarIcon: a.AvatarIcon, SystemBadge: a.SystemBadge,
			DepartmentSyncID: a.DepartmentSyncID, ParentAgentSyncID: a.ParentAgentSyncID,
			SortOrder: a.SortOrder, PromptJSON: a.PromptJSON, ToolsJSON: a.ToolsJSON,
			UIEnabled: a.UIEnabled,
			Engine:    orgEngineItem(a.Engine), EffectiveEngine: engineItem(a.EffectiveEngine),
			EngineSource: a.EngineSource, InheritedEngine: engineItem(a.InheritedEngine),
			EngineFollows:                     a.EngineFollows,
			ModelOverrideApplicable:           a.ModelOverrideApplicable,
			ReasoningEffortOverrideApplicable: a.ReasoningEffortOverrideApplicable,
			ModelOverrideUnavailable:          a.ModelOverrideUnavailable,
			ModelOverrideSupported:            a.ModelOverrideSupported,
			ReasoningEffortOverrideSupported:  a.ReasoningEffortOverrideSupported,
			EffectiveModel: api.OrgAgentEffectiveModelItem{
				ProviderKey: a.EffectiveModel.ProviderKey, ModelKey: a.EffectiveModel.ModelKey,
				ModelName: a.EffectiveModel.ModelName, CLIModel: a.EffectiveModel.CLIModel,
			},
			EffectiveReasoningEffort: a.EffectiveReasoningEffort,
		})
	}
	return resp, nil
}

func orgEngineItem(e syncwire.AgentEnginePayload) api.OrgAgentEngineItem {
	item := api.OrgAgentEngineItem{
		EngineProfileSyncID: e.EngineProfileSyncID,
		ExecConstraint: api.ExecConstraintItem{
			Mode: e.ExecConstraint.Mode, Labels: e.ExecConstraint.Labels, Devices: e.ExecConstraint.Devices,
		},
		SkillGrantsRuntime: e.SkillGrantsRuntime, SkillGrantsJSON: e.SkillGrantsJSON,
		ReasoningEffortOverride: e.ReasoningEffort,
	}
	// 存着的模型覆盖原样带出（不适用的也带）：界面按适用与不适用两种样子画它。
	if m := e.Model; m != nil {
		item.ModelOverride = &api.OrgAgentModelOverrideItem{
			Source: m.Source, ProviderKey: m.ProviderKey, ModelKey: m.ModelKey,
			Runtime: m.Runtime, CLIModel: m.CLIModel,
		}
	}
	return item
}

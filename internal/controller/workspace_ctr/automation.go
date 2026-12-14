package workspace_ctr

import (
	"strings"

	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/workspace"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
)

// 自动化的网页控制台端点：账号取自鉴权上下文，判定与落库全在 automation_svc。请求体里
// 没有身份字段；跨账号因此读不到也写不进去。

func automationItem(item *automation_svc.AutomationDefinition) api.AutomationItem {
	out := api.AutomationItem{
		SyncID: item.SyncID, Name: item.Name, Enabled: item.Enabled,
		ExecutionDeviceFingerprint: item.ExecutionDeviceFingerprint,
		ScheduleEnabled:            item.ScheduleEnabled, ScheduleCron: item.ScheduleCron,
		ScheduleTimezone: item.ScheduleTimezone, WebhookEnabled: item.WebhookEnabled,
		SourceEnabled: item.SourceEnabled, SourceInterpreter: item.SourceInterpreter,
		SourceInterpreterPath: item.SourceInterpreterPath, SourceScript: item.SourceScript,
		ProjectSyncID: item.ProjectSyncID, AgentSyncID: item.AgentSyncID,
		EngineProfileSyncID: item.EngineProfileSyncID, SessionDeviceFingerprint: item.SessionDeviceFingerprint,
		LLMProviderKey: item.LLMProviderKey, LLMModelKey: item.LLMModelKey,
		PermissionMode: item.PermissionMode, Prompt: item.Prompt,
	}
	for _, env := range item.SourceEnv {
		out.SourceEnv = append(out.SourceEnv, api.AutomationEnvItem{
			Key: env.Key, Value: env.Value, Secret: env.Secret,
		})
	}
	return out
}

func automationFields(f api.AutomationFields) map[string]any {
	m := make(map[string]any, 19)
	putString(m, "name", f.Name)
	putBool(m, "enabled", f.Enabled)
	putString(m, "execution_device_fingerprint", f.ExecutionDeviceFingerprint)
	putBool(m, "schedule_enabled", f.ScheduleEnabled)
	putString(m, "schedule_cron", f.ScheduleCron)
	putString(m, "schedule_timezone", f.ScheduleTimezone)
	putBool(m, "webhook_enabled", f.WebhookEnabled)
	putBool(m, "source_enabled", f.SourceEnabled)
	putString(m, "source_interpreter", f.SourceInterpreter)
	putString(m, "source_interpreter_path", f.SourceInterpreterPath)
	putString(m, "source_script", f.SourceScript)
	if f.SourceEnv != nil {
		env := make([]any, 0, len(*f.SourceEnv))
		for _, e := range *f.SourceEnv {
			env = append(env, map[string]any{
				"key": strings.TrimSpace(e.Key), "value": e.Value, "secret": e.Secret,
			})
		}
		m["source_env"] = env
	}
	putString(m, "project_sync_id", f.ProjectSyncID)
	putString(m, "agent_sync_id", f.AgentSyncID)
	putString(m, "engine_profile_sync_id", f.EngineProfileSyncID)
	putString(m, "session_device_fingerprint", f.SessionDeviceFingerprint)
	putString(m, "llm_provider_key", f.LLMProviderKey)
	putString(m, "llm_model_key", f.LLMModelKey)
	putString(m, "permission_mode", f.PermissionMode)
	putString(m, "prompt", f.Prompt)
	return m
}

func putBool(m map[string]any, key string, v *bool) {
	if v != nil {
		m[key] = *v
	}
}

func automationWriteResponse(res *automation_svc.AutomationWriteResult, err error) (*api.OrgWriteResponse, error) {
	if err != nil {
		return nil, err
	}
	return &api.OrgWriteResponse{SyncID: res.SyncID, Version: res.Version}, nil
}

func (w *Workspace) ListAutomations(
	c *gin.Context, _ *api.ListAutomationsRequest,
) (*api.ListAutomationsResponse, error) {
	items, err := automation_svc.Definitions().List(c.Request.Context(), ginctx.UserID(c))
	if err != nil {
		return nil, err
	}
	resp := &api.ListAutomationsResponse{Automations: make([]api.AutomationItem, 0, len(items))}
	for _, item := range items {
		resp.Automations = append(resp.Automations, automationItem(item))
	}
	return resp, nil
}

func (w *Workspace) GetAutomation(
	c *gin.Context, req *api.GetAutomationRequest,
) (*api.GetAutomationResponse, error) {
	item, err := automation_svc.Definitions().Get(c.Request.Context(), ginctx.UserID(c), req.SyncID)
	if err != nil {
		return nil, err
	}
	return &api.GetAutomationResponse{Automation: automationItem(item)}, nil
}

func (w *Workspace) CreateAutomation(
	c *gin.Context, req *api.CreateAutomationRequest,
) (*api.OrgWriteResponse, error) {
	return automationWriteResponse(automation_svc.Definitions().Create(
		c.Request.Context(), ginctx.UserID(c), automationFields(req.AutomationFields)))
}

func (w *Workspace) UpdateAutomation(
	c *gin.Context, req *api.UpdateAutomationRequest,
) (*api.OrgWriteResponse, error) {
	return automationWriteResponse(automation_svc.Definitions().Update(
		c.Request.Context(), ginctx.UserID(c), req.SyncID, automationFields(req.AutomationFields)))
}

func (w *Workspace) DeleteAutomation(
	c *gin.Context, req *api.DeleteAutomationRequest,
) (*api.OrgWriteResponse, error) {
	return automationWriteResponse(automation_svc.Definitions().Delete(
		c.Request.Context(), ginctx.UserID(c), req.SyncID))
}

func (w *Workspace) ToggleAutomation(
	c *gin.Context, req *api.ToggleAutomationRequest,
) (*api.OrgWriteResponse, error) {
	return automationWriteResponse(automation_svc.Definitions().SetEnabled(
		c.Request.Context(), ginctx.UserID(c), req.SyncID, req.Enabled))
}

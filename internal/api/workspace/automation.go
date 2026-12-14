package workspace

import "github.com/cago-frame/cago/server/mux"

// ---------- 自动化（规格 2026-12-10-automation「网页端差异」）----------
//
// 定义住在 sync_objects 里，与组织面 / 看板同一条写通道。这里只留 HTTP 信封：
// 密钥环境变量在 server 上只有键与「是否密钥」，值永远不写、也不回显；Webhook 的开关
// 在这里可写，地址与签名密钥仍走 /v1/automations/webhook 那三条。

type AutomationEnvItem struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Secret bool   `json:"secret"`
}

type AutomationItem struct {
	SyncID  string `json:"sync_id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`

	ExecutionDeviceFingerprint string `json:"execution_device_fingerprint"`

	ScheduleEnabled  bool   `json:"schedule_enabled"`
	ScheduleCron     string `json:"schedule_cron"`
	ScheduleTimezone string `json:"schedule_timezone"`

	WebhookEnabled bool `json:"webhook_enabled"`

	SourceEnabled         bool                `json:"source_enabled"`
	SourceInterpreter     string              `json:"source_interpreter"`
	SourceInterpreterPath string              `json:"source_interpreter_path"`
	SourceScript          string              `json:"source_script"`
	SourceEnv             []AutomationEnvItem `json:"source_env"`

	ProjectSyncID            string `json:"project_sync_id,omitempty"`
	AgentSyncID              string `json:"agent_sync_id,omitempty"`
	EngineProfileSyncID      string `json:"engine_profile_sync_id,omitempty"`
	SessionDeviceFingerprint string `json:"session_device_fingerprint"`
	LLMProviderKey           string `json:"llm_provider_key,omitempty"`
	LLMModelKey              string `json:"llm_model_key,omitempty"`
	PermissionMode           string `json:"permission_mode,omitempty"`
	Prompt                   string `json:"prompt"`
}

type ListAutomationsRequest struct {
	mux.Meta `path:"/v1/workspace/automations" method:"GET"`
}

type ListAutomationsResponse struct {
	Automations []AutomationItem `json:"automations"`
}

type GetAutomationRequest struct {
	mux.Meta `path:"/v1/workspace/automations/detail" method:"GET"`
	SyncID   string `form:"sync_id" binding:"required,max=255"`
}

type GetAutomationResponse struct {
	Automation AutomationItem `json:"automation"`
}

// AutomationEnvFields 是一行环境变量。密钥行的 Value 只允许缺席 / 空串；带值会被服务层
// 拒绝（值只能留在执行设备上）。
type AutomationEnvFields struct {
	Key    string `json:"key" binding:"required,max=255"`
	Value  string `json:"value"`
	Secret bool   `json:"secret"`
}

// AutomationFields 是浏览器能写的键。指针 = 「这次请求提到了这个键」：省略与清空是两件
// 不同的事（与组织面 / 看板同一口径）。webhook_enabled 也在这里：控制台要能打开 Webhook
// 开关，地址与签名密钥才由 Webhook 管理端点接手。
type AutomationFields struct {
	Name    *string `json:"name" binding:"omitempty,max=255"`
	Enabled *bool   `json:"enabled"`
	// ExecutionDeviceFingerprint 必须是账号里的一台桌面端。
	ExecutionDeviceFingerprint *string `json:"execution_device_fingerprint" binding:"omitempty,max=255"`

	ScheduleEnabled  *bool   `json:"schedule_enabled"`
	ScheduleCron     *string `json:"schedule_cron" binding:"omitempty,max=255"`
	ScheduleTimezone *string `json:"schedule_timezone" binding:"omitempty,max=64"`

	WebhookEnabled *bool `json:"webhook_enabled"`

	SourceEnabled         *bool                  `json:"source_enabled"`
	SourceInterpreter     *string                `json:"source_interpreter" binding:"omitempty,max=32"`
	SourceInterpreterPath *string                `json:"source_interpreter_path" binding:"omitempty,max=1024"`
	SourceScript          *string                `json:"source_script" binding:"omitempty,max=262144"`
	SourceEnv             *[]AutomationEnvFields `json:"source_env" binding:"omitempty,max=200"`

	ProjectSyncID            *string `json:"project_sync_id" binding:"omitempty,max=255"`
	AgentSyncID              *string `json:"agent_sync_id" binding:"omitempty,max=255"`
	EngineProfileSyncID      *string `json:"engine_profile_sync_id" binding:"omitempty,max=255"`
	SessionDeviceFingerprint *string `json:"session_device_fingerprint" binding:"omitempty,max=255"`
	LLMProviderKey           *string `json:"llm_provider_key" binding:"omitempty,max=255"`
	LLMModelKey              *string `json:"llm_model_key" binding:"omitempty,max=255"`
	PermissionMode           *string `json:"permission_mode" binding:"omitempty,max=64"`
	Prompt                   *string `json:"prompt" binding:"omitempty,max=262144"`
}

type CreateAutomationRequest struct {
	mux.Meta `path:"/v1/workspace/automations" method:"POST"`
	AutomationFields
}

type UpdateAutomationRequest struct {
	mux.Meta `path:"/v1/workspace/automations/update" method:"POST"`
	SyncID   string `json:"sync_id" binding:"required,max=255"`
	AutomationFields
}

type DeleteAutomationRequest struct {
	mux.Meta `path:"/v1/workspace/automations/delete" method:"POST"`
	SyncID   string `json:"sync_id" binding:"required,max=255"`
}

type ToggleAutomationRequest struct {
	mux.Meta `path:"/v1/workspace/automations/toggle" method:"POST"`
	SyncID   string `json:"sync_id" binding:"required,max=255"`
	Enabled  bool   `json:"enabled"`
}

package workspace

import "github.com/cago-frame/cago/server/mux"

// ---------- 组织面的读通道（规格 2026-08-18「server 端的组织管理面」）----------
//
// 浏览器仅凭会话就要读到索引与详情要画的全部材料：部门（含空部门与父子关系、成员默认
// 引擎）与 Agent 的完整组织字段（含执行设置与生效的引擎配置）。
// 账号一律取自鉴权上下文，请求里没有任何身份字段——跨账号因此读不到。
//
// **这里的每一个结构体都没有能装下 cli_path / env_json 的字段。** 守法与写方向
// 同源、与 AgentView 同源：不是序列化时过滤，而是类型上就没有那个字段。
// 守卫见 guard_test.go。

// OrgChartRequest 一次取回组织面的全部材料。索引与详情画的是同一份数据，选中哪一行
// 不需要再问一次；账号级实时通道推来版本推进时，重取的也是这一份。
type OrgChartRequest struct {
	mux.Meta `path:"/v1/workspace/org" method:"GET"`
}

// OrgDepartmentItem 是索引上的一个组头。**一个 Agent 都没有的部门照常在场**：
// 按「有 Agent 的部门」反推组头会让空部门从界面上整个消失，用户也就再拖不进去东西。
type OrgDepartmentItem struct {
	SyncID      string `json:"sync_id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
	AccentColor string `json:"accent_color,omitempty"`
	// ParentSyncID 为空即根部门；组头按它递归缩进。
	ParentSyncID string `json:"parent_sync_id,omitempty"`
	// LeadAgentSyncID 是组头上标的负责人。
	LeadAgentSyncID string `json:"lead_agent_sync_id,omitempty"`
	SortOrder       int    `json:"sort_order"`
	// DefaultEngineProfileSyncID 是部门的成员默认引擎；缺席 = 跟随上级（顶层跟随账号默认）。
	DefaultEngineProfileSyncID string `json:"default_engine_profile_sync_id,omitempty"`
	// InheritedEngine 是「跟随上级」会落到的那份配置（跳过它自己）；没有时字段都是空串。
	InheritedEngine DispatchEngineItem `json:"inherited_engine"`
}

// ExecConstraintItem 是成员「在哪跑」的约束：mode 取 any / labels / devices；labels 只在 labels
// 模式有值，devices（设备指纹）只在 devices 模式有值。
type ExecConstraintItem struct {
	Mode    string   `json:"mode"`
	Labels  []string `json:"labels,omitempty"`
	Devices []string `json:"devices,omitempty"`
}

// OrgAgentEngineItem 是成员自己的执行设置（Agent 同步载荷的 engine 对象原样搬运）。
// engine_profile_sync_id 缺席 = 跟随部门；技能授权的正文形状归桌面端所有，这一侧只搬运。
type OrgAgentEngineItem struct {
	EngineProfileSyncID string             `json:"engine_profile_sync_id,omitempty"`
	ExecConstraint      ExecConstraintItem `json:"exec_constraint"`
	SkillGrantsRuntime  string             `json:"skill_grants_runtime,omitempty"`
	SkillGrantsJSON     string             `json:"skill_grants_json,omitempty"`
	// ModelOverride 是存着的模型覆盖（规格 2026-12-10）；缺席 = 跟随引擎配置。
	ModelOverride *OrgAgentModelOverrideItem `json:"model_override,omitempty"`
	// ReasoningEffortOverride 是存着的力度覆盖；缺席 = 跟随引擎配置。
	ReasoningEffortOverride string `json:"reasoning_effort_override,omitempty"`
}

// OrgAgentModelOverrideItem 是存着的模型覆盖：它是在哪个模型来源上选的。引用全是字符串
// （供应商 / 模型 key、运行时类型、CLI 的模型值）——与同步载荷里的键一一对应。
type OrgAgentModelOverrideItem struct {
	Source      string `json:"source"`
	ProviderKey string `json:"provider_key,omitempty"`
	ModelKey    string `json:"model_key,omitempty"`
	Runtime     string `json:"runtime,omitempty"`
	CLIModel    string `json:"cli_model,omitempty"`
}

// OrgAgentEffectiveModelItem 是成员这一层之后实际跑的模型：绑供应商时看 provider_key +
// model_key（model_key 空 = 供应商的默认模型，model_name 是解析好的人读名），走 CLI 自身登录
// 时看 cli_model（空 = CLI 默认）。
type OrgAgentEffectiveModelItem struct {
	ProviderKey string `json:"provider_key,omitempty"`
	ModelKey    string `json:"model_key,omitempty"`
	ModelName   string `json:"model_name,omitempty"`
	CLIModel    string `json:"cli_model,omitempty"`
}

// OrgAgentItem 是索引的一行，同时是详情要编辑的那一份字段集合（规格「详情」：
// 与桌面端一致，没有新增也没有删除）。字段与写方向的 AgentFields 一一对应，
// 多出的两个只读键是 SyncID 与 SystemBadge。
type OrgAgentItem struct {
	SyncID      string `json:"sync_id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	AvatarColor string `json:"avatar_color,omitempty"`
	AvatarIcon  string `json:"avatar_icon,omitempty"`
	// SystemBadge 非空即系统 Agent（唯一合法的「既不属于部门也没有上级」），索引把
	// 它单独置顶一行。web 上只读：写通道里没有这个键。
	SystemBadge string `json:"system_badge,omitempty"`
	// DepartmentSyncID 与 ParentAgentSyncID 是归属的二选一，两个都如实带出：详情的
	// 归属下拉靠它们决定自己停在哪一组上。
	DepartmentSyncID  string `json:"department_sync_id,omitempty"`
	ParentAgentSyncID string `json:"parent_agent_sync_id,omitempty"`
	SortOrder         int    `json:"sort_order"`
	// PromptJSON / ToolsJSON 是详情「行为」栏的两份 JSON 字符串（系统提示词与工具
	// 授权），桌面端定义、这一侧只搬运不解析。它们是 web 组织面本来就管的字段——
	// 写方向同样收得下（见 org.go 的 AgentFields）。
	PromptJSON string `json:"prompt_json,omitempty"`
	ToolsJSON  string `json:"tools_json,omitempty"`
	// UIEnabled 是成员的「画界面」开关；同步载荷缺失时按开（true）返回。
	UIEnabled bool `json:"ui_enabled"`
	// Engine 是成员自己的执行设置。
	Engine OrgAgentEngineItem `json:"engine"`
	// EffectiveEngine 是生效的引擎配置（成员 › 部门链 › 账号默认），EngineFollows 为真 =
	// 跟随上一级。账号里一份配置都没有时 effective_engine 的字段都是空串。
	EffectiveEngine DispatchEngineItem `json:"effective_engine"`
	// EngineSource 是生效配置的来源：member / department / account_default，没有时为空串。
	EngineSource string `json:"engine_source"`
	// InheritedEngine 是「跟随」会落到的那份配置（不看成员自己的引用）；没有时字段都是空串。
	InheritedEngine DispatchEngineItem `json:"inherited_engine"`
	EngineFollows   bool               `json:"engine_follows"`
	// ModelOverrideApplicable / ReasoningEffortOverrideApplicable 报告存着的覆盖对**生效**的
	// 引擎配置适不适用（共享规则 dispatch.ApplyMemberOverride 的回答）：不适用的覆盖保留在
	// 成员上，运行时按引擎配置跑。没有覆盖时两者都是 false。
	ModelOverrideApplicable           bool `json:"model_override_applicable"`
	ReasoningEffortOverrideApplicable bool `json:"reasoning_effort_override_applicable"`
	// ModelOverrideUnavailable 为真 = 覆盖指向的固定模型已停用 / 删除（失效目标）：这一轮按
	// 引擎配置的模型跑，model_override_applicable 此时为 false。
	ModelOverrideUnavailable bool `json:"model_override_unavailable"`
	// ModelOverrideSupported / ReasoningEffortOverrideSupported 报告生效配置的运行时支不支持
	// 这两项覆盖（共享规则）；antigravity 支持模型覆盖、不下发思考力度。
	ModelOverrideSupported           bool `json:"model_override_supported"`
	ReasoningEffortOverrideSupported bool `json:"reasoning_effort_override_supported"`
	// EffectiveModel / EffectiveReasoningEffort 是成员这一层之后实际跑的值；没有生效的引擎
	// 配置时模型三项都是空串。
	EffectiveModel           OrgAgentEffectiveModelItem `json:"effective_model"`
	EffectiveReasoningEffort string                     `json:"effective_reasoning_effort,omitempty"`
}

type OrgChartResponse struct {
	Departments []OrgDepartmentItem `json:"departments"`
	Agents      []OrgAgentItem      `json:"agents"`
}

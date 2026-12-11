// Package workspace 定义 web 控制台两屏（总览页、设备展开）用到的只读端点。
//
// R19：这里的每一个响应结构体都不带项目路径、CLIPath 或 EnvJSON 字段——不是靠
// 调用方注意不填，而是这些字段在 workspace_svc 的视图对象里根本不存在。
package workspace

import "github.com/cago-frame/cago/server/mux"

// ---------- 总览页：账号级 Agent 清单 ----------

// ListAgentsRequest 取总览页的账号级 Agent 清单：每名成员带生效的引擎配置与派发规则（不带
// 项目）判下来能不能跑。请求里没有任何调用方标识，账号取自鉴权上下文。
type ListAgentsRequest struct {
	mux.Meta `path:"/v1/workspace/agents" method:"GET"`
}

type AgentItem struct {
	SyncID      string `json:"sync_id"`
	Name        string `json:"name"`
	AvatarColor string `json:"avatar_color,omitempty"`
	AvatarIcon  string `json:"avatar_icon,omitempty"`
	// ProjectSyncIDs 是这个 Agent 直接加入的项目。omitempty 是有意的：没加入任何
	// 项目时这个键**缺席**，不发一个空数组——浏览器那侧要分得开「它不属于任何项目」
	// 与「这一档还没实现」。继承由浏览器按项目树自己算（树在 /v1/workspace/projects）。
	ProjectSyncIDs []string `json:"project_sync_ids,omitempty"`
	DepartmentName string   `json:"department_name,omitempty"`
	// Engine 是成员生效的引擎配置（成员 › 部门链 › 账号默认）；一份都没有时三个字段都是空串。
	Engine DispatchEngineItem `json:"engine"`
	// EngineFollows 为真 = 成员自己没引用引擎配置，跟随部门链或账号默认。
	EngineFollows bool `json:"engine_follows"`
	// Runnable 是派发规则（不带项目）判下来此刻有没有一台设备能跑它。
	Runnable bool `json:"runnable"`
	// EffectiveModel / EffectiveReasoningEffort 是成员这一层之后实际跑的值（覆盖的固定模型失效时
	// 回落到引擎配置）：已有会话的「跟随」在会话用的就是成员生效的那份配置时显示它。
	EffectiveModel           OrgAgentEffectiveModelItem `json:"effective_model"`
	EffectiveReasoningEffort string                     `json:"effective_reasoning_effort,omitempty"`
}

type ListAgentsResponse struct {
	Agents []AgentItem `json:"agents"`
}

// ---------- 派发计划：控制台与 agrctl 账号模式给「某成员 + 某项目」派活 ----------

// DispatchTargetRequest 取派发计划（规格 2026-11-25「派发规则」）。判定是共享派发函数
// （agentre pkg/syncwire/dispatch）对每台设备的结果；agrctl 的账号模式（agentre
// internal/pkg/ctlaccount）与控制台读的是同一个应答。
//
// project_sync_id 可空：不传项目即不做项目路径判定，也不带 cwd。
type DispatchTargetRequest struct {
	mux.Meta      `path:"/v1/workspace/dispatch-target" method:"GET"`
	AgentSyncID   string `form:"agent_sync_id" binding:"required,max=255"`
	ProjectSyncID string `form:"project_sync_id" binding:"max=255"`
	// Device 是手动指定的设备指纹：它排在最前，跑不了时按共享派发函数的规则退回下一级
	// （chosen_by 如实说明落到了哪一级）。
	Device string `form:"device" binding:"max=255"`
	// EngineSyncID 是本会话换用的引擎配置；空 = 成员生效的那份（成员 › 部门链 › 账号默认）。
	EngineSyncID string `form:"engine_sync_id" binding:"max=255"`
}

// DispatchEngineItem 是这次派发用的引擎配置。
type DispatchEngineItem struct {
	SyncID  string `json:"sync_id"`
	Name    string `json:"name"`
	Runtime string `json:"runtime"`
}

// DispatchReasonItem 是一台设备没通过的原因：稳定的原因码（与 dispatch.ReasonCode 逐字
// 相同，通过时为空串）加与该码相关的参数，文案由各宿主自己写。last_seen 是 Unix 毫秒。
type DispatchReasonItem struct {
	Code     string   `json:"code"`
	LastSeen int64    `json:"last_seen"`
	Runtime  string   `json:"runtime"`
	Labels   []string `json:"labels"`
	Project  string   `json:"project"`
	Provider string   `json:"provider"`
	Engine   string   `json:"engine"`
}

// DispatchDeviceItem 是参与派发的一台设备（桌面端或 agentred；cli 永不出现），按派发顺序。
type DispatchDeviceItem struct {
	DeviceID          int64              `json:"device_id"`
	DeviceFingerprint string             `json:"device_fingerprint"`
	DeviceName        string             `json:"device_name"`
	Kind              string             `json:"kind"`
	Eligible          bool               `json:"eligible"`
	Chosen            bool               `json:"chosen"`
	Reason            DispatchReasonItem `json:"reason"`
}

// DispatchChoiceItem 是派发最终落到的那台设备。Cwd 只在 project_sync_id 非空（确认派发
// 阶段）时带出，供屏幕 25 呈现与派发 runtime.run；这是 R19 红线在主动派活场景下的唯一
// 例外（见 workspace_svc.WebDispatchChoice 注释）。
//
// EngineSyncID 是这一轮跑的引擎配置的**非敏感身份**：执行端按它从账号引擎快照补全整份
// 配置。ACP 启动身份（acpCommand / acpArgs）是一段任意 argv，可能夹带凭据，这里的类型
// 上没有装得下它的字段（guard_test.go 钉着）。
type DispatchChoiceItem struct {
	DeviceFingerprint string `json:"device_fingerprint"`
	DeviceID          int64  `json:"device_id"`
	DeviceName        string `json:"device_name"`
	// Kind 是选中设备种类（desktop / agentred），R17 发起前据此说明工具可用性。
	Kind         string `json:"kind"`
	Cwd          string `json:"cwd,omitempty"`
	EngineSyncID string `json:"engine_sync_id"`
	Runtime      string `json:"runtime"`
}

type DispatchTargetResponse struct {
	AgentSyncID string `json:"agent_sync_id"`
	Found       bool   `json:"found"`
	// ChosenBy 是选中设备因何排在前面：manual / project_default / account_order；
	// found 为假时缺席。
	ChosenBy string               `json:"chosen_by,omitempty"`
	Engine   DispatchEngineItem   `json:"engine"`
	Devices  []DispatchDeviceItem `json:"devices"`
	// Chosen 为 null = 没有设备通过（逐台原因在 devices 里，不静默失败）。
	Chosen *DispatchChoiceItem `json:"chosen"`
	// Projects 是选中设备上已配置路径的项目（picker 阶段挑项目用）。
	Projects []ProjectItem `json:"projects"`
	// EffectiveModel / EffectiveReasoningEffort 是新会话「跟随 Agent」实际跑的值
	// （规格 2026-12-10）：用成员生效配置时叠上适用的成员覆盖，换用别的配置时是那份配置本身的值。
	EffectiveModel           OrgAgentEffectiveModelItem `json:"effective_model"`
	EffectiveReasoningEffort string                     `json:"effective_reasoning_effort,omitempty"`
}

// EngineProfileAvailabilityRequest 是引擎配置编辑框「各设备上」：这份配置在每台参与派发的设备上
// 能不能跑（不带成员约束与项目，规格 2026-11-25「引擎配置」）。
type EngineProfileAvailabilityRequest struct {
	mux.Meta     `path:"/v1/workspace/engine-profile-availability" method:"GET"`
	EngineSyncID string `form:"engine_sync_id" binding:"required,max=255"`
}

// EngineProfileDeviceItem 是一台设备的判定加上那台设备上报的该运行时版本（没上报为空）。
type EngineProfileDeviceItem struct {
	DispatchDeviceItem
	Version string `json:"version"`
}

// EngineProfileAvailabilityResponse 按账号设备顺序列出每台设备。
type EngineProfileAvailabilityResponse struct {
	Devices []EngineProfileDeviceItem `json:"devices"`
}

// ---------- 设备展开 ----------

type DeviceDetailRequest struct {
	mux.Meta `path:"/v1/workspace/device-detail" method:"GET"`
	DeviceID int64 `form:"device_id" binding:"required"`
}

// RunnableAgentItem 是派发规则（不带项目）判这台 agentred 能跑的成员；rank 是这台机器在该成员
// 能跑的设备里的位次（1 = 不指定设备时默认落到它）。
type RunnableAgentItem struct {
	SyncID string `json:"sync_id"`
	Name   string `json:"name"`
	Rank   int    `json:"rank"`
}

type ProjectItem struct {
	SyncID     string `json:"sync_id"`
	Name       string `json:"name"`
	Configured bool   `json:"configured"`
}

type DeviceDetailResponse struct {
	DeviceID int64  `json:"device_id"`
	Kind     string `json:"kind"`
	// RunnableAgents 只在 Kind=="agentred" 时非空——Agent 不按桌面端归属。
	RunnableAgents []RunnableAgentItem `json:"runnable_agents,omitempty"`
	Projects       []ProjectItem       `json:"projects"`
}

// ---------- web 统一会话索引：项目轴的两块材料 ----------

// AccountProjectsRequest 取账号的项目树。与会话无关，因此取一次就能用很久；
// 会话摘要与它们的项目归属从镜像来（见 internal/api/agentsession），归属判定整个
// 在服务端就地完成，浏览器不上送 (机器指纹, cwd) 探针（决策 12）。
type AccountProjectsRequest struct {
	mux.Meta `path:"/v1/workspace/projects" method:"GET"`
}

// ProjectNodeItem 是项目树上的一个节点。没有路径，也没有「这台机器配没配」——
// 后者是设备展开的问题（见 ProjectItem），这里只回项目本身。
type ProjectNodeItem struct {
	SyncID string `json:"sync_id"`
	Name   string `json:"name"`
	// Icon 是项目自己选的图标，原样照抄同步载荷的 icon 键；项目从没选过时省略
	// （前端落到名字首字母那条兜底，不是服务端补一个假默认值）。
	Icon  string `json:"icon,omitempty"`
	Color string `json:"color,omitempty"`
	// Description 是项目简介，项目设置里可改。
	Description string `json:"description,omitempty"`
	// ParentSyncID 为空即根项目；索引靠它把项目递归成树。
	ParentSyncID string `json:"parent_sync_id,omitempty"`
	SortOrder    int    `json:"sort_order"`
	// Configured 为假即「一台 agentred 都没配这个项目的路径」，组头据此挂那枚可点的
	// 「未配置」角标（决策 9）。**它只是一个布尔**——路径正文在别的端点、别的地方。
	Configured bool `json:"configured"`
	// Members 是这个项目的直接成员。组头的 ＋ 只列这一份（规格 2026-08-20 决策 10）：
	// 它问的是「在这个项目里开对话」，不是「挑一个 Agent」。继承来的成员不在其中
	// ——那一档在桌面端就是只读的，删不掉的东西不该长成能删的样子。
	Members []ProjectMemberItem `json:"members,omitempty"`
	// DefaultDeviceFingerprint 是项目的默认设备指纹（规格 2026-11-25「项目」），没设时省略。
	// 指纹与 GET /v1/devices、派发计划下行的是同一个值，不是新开的口子。
	DefaultDeviceFingerprint string `json:"default_device_fingerprint,omitempty"`
}

// ProjectMemberItem 是项目的一个直接成员。SyncID 是**这条成员关系自己的**同步标识：
// 删一个成员删的是这条关系那一行，浏览器没有它就定位不到要删哪一行。
type ProjectMemberItem struct {
	SyncID      string `json:"sync_id"`
	AgentSyncID string `json:"agent_sync_id"`
}

type AccountProjectsResponse struct {
	Projects []ProjectNodeItem `json:"projects"`
}

// ---------- 项目设置：机器与路径（规格 2026-08-20「路径与 R19」）----------

// ProjectMachinesRequest 取「这个项目在每台机器上落在哪」。
type ProjectMachinesRequest struct {
	mux.Meta      `path:"/v1/workspace/projects/machines" method:"GET"`
	ProjectSyncID string `form:"project_sync_id" binding:"required,max=255"`
}

// ProjectMachineItem 是「机器与路径」那一节的一行。
//
// **这是 R19 唯一收窄的一处。** 它按对象收窄而不是按字段名：镜像会话的 cwd 与
// 引擎配置的 env_json 仍然不在这一屏下发（引擎设置另有 /v1/engine 下的端点），
// 只有这里的 Path 例外，理由只有一条——用户要改的就是它，而**改不了一个看不见的
// 值**。设备展开那一屏问的是「这台机器准备好了吗」，一个布尔就够，因此 ProjectItem
// 至今没有这个字段。
type ProjectMachineItem struct {
	DeviceID   int64  `json:"device_id"`
	DeviceName string `json:"device_name"`
	// Kind 是 desktop / agentred。两者在这一屏上的口径完全不同，见下面各字段。
	Kind string `json:"kind"`
	// Fingerprint 是机器的身份，不是「机器上的东西」：目录选择器靠它拨中继
	// （`/v1/relay/client?daemon_fingerprint=…` 认的就是它）。同一个值已经随
	// GET /v1/devices 与派发计划下行给同一个浏览器会话，不是新开的口子。
	Fingerprint string `json:"fingerprint"`
	// Online 为假的机器**留在列表里并禁用**：隐藏会让人以为那台机器没配对。
	Online     bool `json:"online"`
	Configured bool `json:"configured"`
	// Path 是这个项目在这台机器上的路径正文，两类机器都有（规格 2026-08-21 决策 5），
	// 只是来源不同：agentred 取自同步组 project_location，桌面端取自上报组
	// device_local_paths。
	Path string `json:"path,omitempty"`
	// LocationSyncID 是这一行路径记录自己的同步标识，移除一条 agentred 路径按它定位。
	// **桌面端恒为空**：它在同步组里没有这样一行，移除得经中继喊那台机器自己去做
	// （决策 6）——服务端删不掉的东西不该长成能在这里删的样子。
	LocationSyncID string `json:"location_sync_id,omitempty"`
	// IsDefault 为真即这台是项目默认设备（规格 2026-11-25「项目」）。
	IsDefault bool `json:"is_default"`
}

type ProjectMachinesResponse struct {
	Machines []ProjectMachineItem `json:"machines"`
}

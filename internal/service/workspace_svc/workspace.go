// Package workspace_svc 编排 web 控制台两屏（总览页的账号级 Agent 清单、设备页
// 展开）需要的只读视图。
//
// R19 是这里唯一的红线：项目在各设备上的绝对路径、镜像会话的 cwd、引擎配置的
// env_json 与（运行时, 设备）上的 cli_path 不出现在这一屏的任何响应里（唯一的例外是
// 派发选中那台机器上的 cwd）。落实方式不是「渲染时挑着不显示」，而是响应结构体本来就
// 没有能装下它们的字段，由 internal/api/workspace 的字段白名单守卫钉住。载荷按 syncwire
// 的契约类型解，引擎配置也是（派发判定要读供应商与 config）；解出来的 env_json 只停在
// 这个包里，交给视图的只有同步标识、名字与运行时类型（engineView）。
//
// **agentPayload 是本包自己的**：它是 web 端要展示的那几个键，见它自己的注释。
package workspace_svc

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// AgentView 是总览页「Agent」卡片的一行。
type AgentView struct {
	SyncID         string
	Name           string
	AvatarColor    string
	AvatarIcon     string
	DepartmentName string
	// ProjectSyncIDs 是这个 Agent **直接加入**的项目（同步组 kind=project_agent），
	// 按 sync_id 稳定排序。继承（子项目看得见父项目的成员）不在这一层算：项目树
	// 整份都发给浏览器了（ProjectNodeView 带 ParentSyncID），在服务端再算一遍等于
	// 把同一条规则实现两次，两处一旦分叉就没人说得清哪个对。
	ProjectSyncIDs []string
	// Engine 是成员生效的引擎配置（成员 › 部门链 › 账号默认）；账号里一份都没有时为零值。
	Engine DispatchEngineView
	// EngineFollows 为真 = 成员自己没引用（或引用的配置已删），跟随上一级。
	EngineFollows bool
	// Runnable 是派发规则（不带项目）判下来有没有一台设备能跑它。
	Runnable bool
	// EffectiveModel / EffectiveReasoningEffort 是成员这一层之后实际跑的值（覆盖的固定模型失效时
	// 回落到引擎配置）：控制台已有会话的「跟随」只在会话用的就是成员生效的那份引擎配置时取它。
	EffectiveModel           EffectiveModelView
	EffectiveReasoningEffort string
}

// RunnableAgentView 是 agentred 展开的「能跑的 Agent」一项：派发规则（不带项目）判这台机器
// 能跑它；Rank 是这台机器在该成员能跑的设备里的位次（1 = 默认会落到它）。
type RunnableAgentView struct {
	SyncID string
	Name   string
	Rank   int
}

// ProjectView 是设备展开的「项目」一项：只回答「已配置」这个事实，不带路径。
type ProjectView struct {
	SyncID     string
	Name       string
	Configured bool
}

// ProjectNodeView 是账号项目树上的一个节点，供 web 会话索引的项目轴建组头。
// 只回「指向」：同步标识、名字、图标、颜色、父标识与排序，路径一概不带（R19）。
type ProjectNodeView struct {
	SyncID string
	Name   string
	// Icon 是项目自己选的图标，与同步载荷里的 icon 键一一对应；项目从没选过时
	// 如实留空，不补一个默认图标——前端落到名字首字母那条兜底。
	Icon  string
	Color string
	// Description 是项目简介，项目设置里可改。
	Description string
	// ParentSyncID 为空即根项目。
	ParentSyncID string
	SortOrder    int
	// Members 是这个项目的**直接成员**，各自带着自己那条成员关系的同步标识（删成员
	// 按它定位）。组头的 ＋ 只列这一份（决策 10）；父项目的成员在桌面端是只读继承，
	// 这一侧同样不把继承来的成员混进来——删不掉的东西不该长成能删的样子。
	Members []ProjectMemberView
	// Configured 为假即「账号里一台机器都没配这个项目的路径」，索引组头据此挂那枚
	// 可点的「未配置」角标（决策 9）。**判据必须在服务端**：浏览器手里只有项目树，
	// 它答不出「哪台机器上有这个项目的路径」。判据本体见 projectsWithARunnablePath
	// （agentred 看同步组 project_location，桌面端看上报组 device_local_paths，
	// 两类设备都算数）。
	// **路径正文一步都不往外带**：这里回的只是一个布尔。
	Configured bool
	// DefaultDeviceFingerprint 是项目的默认设备（规格 2026-11-25「项目」）；空 = 没设。
	DefaultDeviceFingerprint string
}

// ---------- 组织面的读侧（规格 2026-08-18「server 端的组织管理面」）----------
//
// 这四个视图是浏览器画组织索引与详情的全部材料。**它们一个都没有能装下 cli_path
// 或 env_json 的字段**——沿用 AgentView 那种结构性守法（规格：不是在序列化时过滤，
// 而是类型上就没有那个字段），守卫见 workspace_test.go 的
// TestOrgViews_HaveNoFieldThatCouldHoldAMachineLocalSecret。

// OrgDepartmentView 是组织索引上的一个组头。**空部门照常在场**：一个部门有没有
// Agent 与它在不在索引里无关，按「有 Agent 的部门」反推组头会让空部门整个消失。
type OrgDepartmentView struct {
	SyncID      string
	Name        string
	Description string
	Icon        string
	AccentColor string
	// ParentSyncID 为空即根部门；组头按它递归缩进。
	ParentSyncID string
	// LeadAgentSyncID 是组头上标的负责人，为空即这个部门还没有负责人。
	LeadAgentSyncID string
	SortOrder       int
	// DefaultEngineProfileSyncID 是部门的成员默认引擎，空串 = 跟随上级（顶层跟随账号默认）。
	DefaultEngineProfileSyncID string
	// InheritedEngine 是「跟随上级」会落到的那份配置，不看它自己的设置。
	InheritedEngine DispatchEngineView
}

// OrgAgentView 是索引的一行，同时是详情要编辑的那一份字段集合（规格「详情」：
// 与桌面端一致，没有新增也没有删除）。
type OrgAgentView struct {
	SyncID      string
	Name        string
	Description string
	AvatarColor string
	AvatarIcon  string
	// SystemBadge 非空即系统 Agent（唯一合法的「既不属于部门也没有上级」），
	// 索引把它单独置顶一行。web 上只读——写通道里没有这个键。
	SystemBadge string
	// DepartmentSyncID 与 ParentAgentSyncID 是归属的二选一，两个都如实带出：
	// 详情的归属下拉靠它们决定自己停在哪一组上。
	DepartmentSyncID  string
	ParentAgentSyncID string
	SortOrder         int
	// PromptJSON / ToolsJSON 是详情「行为」栏的两份 JSON 字符串，原样搬运。
	PromptJSON string
	ToolsJSON  string
	// UIEnabled 是成员的「画界面」开关；同步载荷缺失时按开（true）处理。
	UIEnabled bool
	// Engine 是成员自己的执行设置（引擎配置引用、「在哪跑」约束、技能授权），原样搬运。
	Engine syncwire.AgentEnginePayload
	// EffectiveEngine 是生效的引擎配置（成员 › 部门链 › 账号默认），EngineFollows 为真 =
	// 跟随上一级。
	EffectiveEngine DispatchEngineView
	// EngineSource 是生效配置的来源（dispatch.EngineSource 的字符串值）；没有时为空串。
	EngineSource string
	// InheritedEngine 是「跟随」会落到的那份配置：从所在部门开始解析，不看成员自己的引用。
	InheritedEngine DispatchEngineView
	EngineFollows   bool
	// ModelOverrideApplicable / ReasoningEffortOverrideApplicable 报告存着的覆盖对生效的
	// 引擎配置适不适用（共享规则 dispatch.ApplyMemberOverride 的回答）。不适用的覆盖保留
	// 在成员上、运行时按引擎配置跑；没有覆盖时两者都是 false。
	ModelOverrideApplicable           bool
	ReasoningEffortOverrideApplicable bool
	// ModelOverrideUnavailable 报告覆盖来源对得上、但它指向的固定模型已停用 / 删除（失效目标）：
	// 这一轮回落到引擎配置的模型，此时 ModelOverrideApplicable 为 false。
	ModelOverrideUnavailable bool
	// ModelOverrideSupported / ReasoningEffortOverrideSupported 报告生效配置的运行时支不支持
	// 这两项覆盖（共享规则 dispatch.MemberOverrideSupported / ReasoningEffortSupported）；
	// 没有生效配置时都是 false。
	ModelOverrideSupported           bool
	ReasoningEffortOverrideSupported bool
	// EffectiveModel / EffectiveReasoningEffort 是成员这一层之后实际跑的值；没有生效的引擎
	// 配置时是零值。
	EffectiveModel           EffectiveModelView
	EffectiveReasoningEffort string
}

// OrgChartView 是组织面一次读到的全部材料：部门（含空部门）与 Agent（含执行设置）。索引与详情画的是同一份数据，因此一次取回，不必为选中哪一行再问一次。
type OrgChartView struct {
	Departments []OrgDepartmentView
	Agents      []OrgAgentView
}

// DeviceDetailView 是设备页展开一行时取到的详情。RunnableAgents 只在
// Kind==agentred 时有值——Agent 不按桌面端归属（决策 13）。
type DeviceDetailView struct {
	DeviceID       int64
	Kind           string
	RunnableAgents []RunnableAgentView
	Projects       []ProjectView
}

// DispatchEngineView 是派发计划用的引擎配置：同步标识、名字与运行时类型。
type DispatchEngineView struct {
	SyncID  string
	Name    string
	Runtime string
}

// EffectiveModelView 是成员这一层之后实际跑的模型（规格 2026-12-10）：绑定供应商时看
// ProviderKey + ModelKey（ModelKey 空 = 该供应商的默认模型），走 CLI 自身登录时看 CLIModel
// （空 = CLI 默认）。ModelName 是供应商模型的人读名（供组织索引行尾直接显示）；走 CLI 登录
// 或目录里查不到时为空。
type EffectiveModelView struct {
	ProviderKey string
	ModelKey    string
	ModelName   string
	CLIModel    string
}

// DispatchReasonView 是共享派发函数对一台设备「为什么不能跑」的回答：稳定的原因码
// （dispatch.ReasonCode）加与该码相关的参数，文案由各宿主自己写。LastSeen 是 Unix 毫秒。
// 就是共享的 dispatch.ReasonView；HTTP 形状由控制器逐字段映射，不随它的 JSON 标签走。
type DispatchReasonView = dispatch.ReasonView

// DispatchDeviceView 是参与派发的一台设备（只有桌面端与 agentred）的判定结果。
type DispatchDeviceView struct {
	DeviceID    int64
	Fingerprint string
	Name        string
	// Kind 是 device_entity.KindDesktop / KindAgentred。
	Kind     string
	Eligible bool
	Chosen   bool
	// Reason 在 Eligible 时为零值。
	Reason DispatchReasonView
}

// WebDispatchChoice 是派发最终落到的那台设备。Cwd 是所选项目在那台设备上的绝对路径：
// 屏幕 25 要呈现「将运行在 <机器> · <路径>」，派发 runtime.run 也要拿它当 cwd。
//
// R19（块 1 红线）说路径不出现在发往浏览器的任何响应里，那是针对总览 / 设备两屏
// 的**被动读视图**；这里是一次**用户主动发起的派活**，路径是该动作本身的执行参数，
// 没有它浏览器无法在远端把这条项目会话跑起来——按设计稿屏 25 的呈现，这条是 R19
// 的唯一例外，且只在 project_sync_id 非空（确认派发阶段）时才带出。
type WebDispatchChoice struct {
	DeviceFingerprint string
	DeviceID          int64
	DeviceName        string
	// Kind 是选中设备种类（device_entity.KindDesktop / KindAgentred），R17 发起前据此
	// 说明三个内置工具是否可用。
	Kind string
	Cwd  string
	// EngineSyncID 是这一轮跑的引擎配置的同步标识：执行端按它从账号引擎快照补全整份配置
	// （ACP 启动身份是一段任意 argv，可能夹带凭据，绝不经过浏览器）。
	EngineSyncID string
	// Runtime 是那份配置的运行时类型。
	Runtime string
}

// WebDispatchPlan 是「从控制台或 agrctl 账号模式给某成员（+ 某项目）派活」的完整计划：
// 生效的引擎配置、每台参与设备的判定（按派发顺序）与选中的那台。Found 为假时 Chosen 为
// nil——调用方据此逐台渲染原因，不静默失败。
type WebDispatchPlan struct {
	AgentSyncID string
	Found       bool
	// ChosenBy 是选中设备因何排在前面（dispatch.Basis：manual / project_default /
	// account_order）；Found 为假时为空。
	ChosenBy string
	Engine   DispatchEngineView
	Devices  []DispatchDeviceView
	Chosen   *WebDispatchChoice
	// Projects 是选中设备上已配置路径的项目（picker 阶段挑项目用）。
	Projects []ProjectView
	// EffectiveModel / EffectiveReasoningEffort 是新会话「跟随 Agent」实际跑的值
	// （规格 2026-12-10）：用成员生效配置时叠上适用的成员覆盖，换用别的配置时是那份配置本身的值。
	EffectiveModel           EffectiveModelView
	EffectiveReasoningEffort string
}

// WebDispatchPlanInput 是「取派发计划」的入参。写成结构体而不是并排几个 string：
// 几个同步标识挨在一起，位置传参一旦写颠倒，编译器一句话都不会说，跑起来却会派到
// 另一台机器上。
type WebDispatchPlanInput struct {
	UserID      int64
	AgentSyncID string
	// ProjectSyncID 可空：不挑项目就是一条不钉项目的自由会话，此时不做项目路径判定。
	ProjectSyncID string
	// Device 是手动指定的设备指纹（排在最前；它跑不了时按共享派发函数的规则退回下一级）。
	Device string
	// EngineSyncID 是本会话换用的引擎配置；空 = 成员生效的那份。
	EngineSyncID string
}

type WorkspaceSvc interface {
	// ListAccountAgents 是总览页「我有哪些 Agent」的唯一数据源：账号下每个 Agent
	// 一行，带生效的引擎配置与派发规则（不带项目）判下来能不能跑。
	ListAccountAgents(ctx context.Context, userID int64) ([]AgentView, error)
	// WebDispatchPlan 是派发计划：给定成员与项目（可空），用共享派发函数（dispatch.Evaluate）
	// 按成员生效的引擎配置、「在哪跑」约束、账号设备顺序与标签、设备情况与在线态判每台
	// 设备，返回逐台原因与选中的那台。全部不通过时 Chosen 为空，逐台原因由调用方渲染。
	WebDispatchPlan(ctx context.Context, in WebDispatchPlanInput) (*WebDispatchPlan, error)
	// EngineProfileAvailability 是引擎配置编辑框「各设备上」：这份配置在每台参与派发的设备上
	// 能不能跑（不带成员约束与项目），按账号设备顺序，带该运行时在那台设备上的版本。
	EngineProfileAvailability(ctx context.Context, userID int64, engineSyncID string) ([]EngineProfileDeviceView, error)
	// DeviceDetail 是设备行展开时取的详情，deviceID 必须属于 userID 且未被撤销，
	// 否则返回 NotFound——不区分「不存在」与「不属于你」，避免枚举探测。
	DeviceDetail(ctx context.Context, userID, deviceID int64) (*DeviceDetailView, error)
	// AccountProjects 是 web 会话索引项目轴的组头材料：账号下每个存活项目一个节点，
	// 按 sort_order 排好。它与会话无关，因此可以取一次用很久。
	AccountProjects(ctx context.Context, userID int64) ([]ProjectNodeView, error)
	// OrgChart 是组织面索引与详情的唯一数据源：账号下的部门（**含一个 Agent 都
	// 没有的空部门**）与 Agent（含完整组织字段与执行设置）。范围只由 userID
	// 圈定，它取自鉴权上下文——别的账号的组织架构在这里一行都读不到。
	OrgChart(ctx context.Context, userID int64) (*OrgChartView, error)

	// CreateOrgObject / UpdateOrgObject / DeleteOrgObject 是浏览器发起的组织面
	// 写入（规格 2026-08-18「server 端的组织管理面」）：server 直写 sync_objects，
	// 沿用与设备上行完全一样的账号级语义，不需要桌面端在线。三者的写入范围都只由
	// in.UserID 圈定，它取自鉴权上下文而不是请求体。
	CreateOrgObject(ctx context.Context, in OrgWriteInput) (*OrgWriteResult, error)
	// UpdateOrgObject 只覆盖 in.Fields 里明确涉及的键，载荷里其余的原值保留。
	UpdateOrgObject(ctx context.Context, in OrgWriteInput) (*OrgWriteResult, error)
	// DeleteOrgObject 落墓碑而不是物理删除。
	DeleteOrgObject(ctx context.Context, in OrgWriteInput) (*OrgWriteResult, error)
	// ProjectMachines 是项目设置「机器与路径」那一节的全部材料（规格 2026-08-20）：
	// 账号里每台机器一行。**agentred 逐条带出路径正文**——这是 R19 本轮唯一收窄的
	// 一处，理由是用户要改的就是它，而改不了一个看不见的值；**桌面端只回「已配置」
	// 这个布尔**，它的本机路径住在上报组，从 web 写不进去（决策 4）。
	ProjectMachines(ctx context.Context, userID int64, projectSyncID string) ([]ProjectMachineView, error)
	// SetProjectLocation 给某台 agentred 上的某个项目配路径：按账号内自然键
	// （项目同步标识, 指纹）先找存活的那一行，有就改、没有就建，因此同一台机器上
	// 同一个项目永远只有一行。桌面端的指纹一律拒（决策 4）。
	SetProjectLocation(ctx context.Context, in SetProjectLocationInput) (*OrgWriteResult, error)

	// 插件与自定义市场来源（kind=plugin / plugin_source）的账号级读写。
	ListPlugins(ctx context.Context, userID int64) ([]PluginRowView, error)
	CreatePlugin(ctx context.Context, in PluginCreateInput) (*OrgWriteResult, error)
	UpdatePlugin(ctx context.Context, in PluginUpdateInput) (*OrgWriteResult, error)
	DeletePlugin(ctx context.Context, userID int64, syncID string) (*OrgWriteResult, error)
	ListPluginSources(ctx context.Context, userID int64) ([]PluginSourceRowView, error)
	CreatePluginSource(ctx context.Context, in PluginSourceCreateInput) (*OrgWriteResult, error)
	DeletePluginSource(ctx context.Context, userID int64, syncID string) (*OrgWriteResult, error)

	// 已同步网页应用（kind=web_app）的账号级读与删除。
	ListWebApps(ctx context.Context, userID int64) ([]WebAppRowView, error)
	DeleteWebApp(ctx context.Context, userID int64, syncID string) (*OrgWriteResult, error)
}

// DaemonOnlineChecker 是这个包需要的窄接口（ISP）：只问「这个指纹的 daemon 现在
// 在线吗」，不需要 relay_svc.RelaySvc 那一整套连接/转发方法。bootstrap 用
// relay_svc.Default() 结构性满足它。
type DaemonOnlineChecker interface {
	IsDaemonOnline(ctx context.Context, accountID int64, fingerprint string) (bool, error)
}

// noopOnlineChecker 是 SetOnlineChecker 之前的安全占位：未装配时（例如未跑完整
// bootstrap 的调用方）一律按离线处理，而不是对 nil 接口 panic——与
// device_svc.noopLocalPathPurger 同一模式。
type noopOnlineChecker struct{}

func (noopOnlineChecker) IsDaemonOnline(context.Context, int64, string) (bool, error) {
	return false, nil
}

var onlineChecker DaemonOnlineChecker = noopOnlineChecker{}

// SetOnlineChecker 由 bootstrap 注入真实的 relay_svc；传 nil 时恢复成安全占位。
func SetOnlineChecker(c DaemonOnlineChecker) {
	if c == nil {
		onlineChecker = noopOnlineChecker{}
		return
	}
	onlineChecker = c
}

type workspaceSvc struct{}

// New 构造一个无状态的 WorkspaceSvc；每次调用都直接读 sync_repo / device_repo
// 的当前状态，不持有任何缓存。
func New() *workspaceSvc { return &workspaceSvc{} }

var defaultSvc WorkspaceSvc = New()

func Default() WorkspaceSvc     { return defaultSvc }
func SetDefault(s WorkspaceSvc) { defaultSvc = s }

// ---------- 载荷解析：只列 web 端要展示的安全字段 ----------

// agentPayload 是 Agent 载荷里 web 端要展示的键：组织面详情编辑的那一份字段集合
// （规格「详情」：与桌面端一致，没有新增也没有删除）。同步载荷里另有两个键刻意不在
// 其中：avatar_hash（头像正文只有设备 JWT 那条路径取得到，解出一个浏览器无从兑现的
// 哈希没有意义）与 pinned（写通道里也没有这个键，web 组织面不管它）。
type agentPayload struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	AvatarColor string `json:"avatar_color"`
	AvatarIcon  string `json:"avatar_icon"`
	// SystemBadge 标出系统 Agent（唯一合法的「既不属于部门也没有上级」），索引据此
	// 把它单独置顶一行。它由桌面端定义，web 上只读。
	SystemBadge string `json:"system_badge"`
	// DepartmentSyncID 与 ParentAgentSyncID 是归属的二选一：详情的归属下拉靠这两个
	// 键决定自己停在哪一组上，因此两个都要如实带出，不能只带推导后的结果。
	DepartmentSyncID  string `json:"department_sync_id"`
	ParentAgentSyncID string `json:"parent_agent_sync_id"`
	SortOrder         int    `json:"sort_order"`
	// PromptJSON / ToolsJSON 是桌面端定义的两份 JSON 字符串（详情的「行为」栏），
	// 这一侧只搬运不解析——解析它就等于在两个仓库里各维护一份同一个结构。
	PromptJSON string `json:"prompt_json"`
	ToolsJSON  string `json:"tools_json"`
}

type agentChain struct {
	SyncID            string
	Name              string
	Description       string
	AvatarColor       string
	AvatarIcon        string
	SystemBadge       string
	DepartmentSyncID  string
	ParentAgentSyncID string
	SortOrder         int
	PromptJSON        string
	ToolsJSON         string
	// Payload 是整份契约载荷，取执行设置与跟随链用。
	Payload syncwire.AgentPayload
}

// buildAgentChains 从一批 sync_objects 行里挑出存活的 kind=agent 行解析成 Web 视图要的
// 字段，按名字排序。执行设置整份放在 Payload 里，生效配置由调用方按账号数据再算。
func buildAgentChains(rows []*sync_entity.SyncObject) []agentChain {
	out := []agentChain{}
	for _, a := range rows {
		if a.Kind != sync_entity.KindAgent || a.IsDeleted() {
			continue
		}
		var ap agentPayload
		if err := json.Unmarshal([]byte(a.Payload), &ap); err != nil {
			continue
		}
		var full syncwire.AgentPayload
		// 执行设置的形状不对时如实当作没有，不连累成员本身（同 agentPayload 的收窄）。
		_ = json.Unmarshal([]byte(a.Payload), &full)
		out = append(out, agentChain{
			SyncID: a.SyncID, Name: ap.Name, Description: ap.Description,
			AvatarColor: ap.AvatarColor, AvatarIcon: ap.AvatarIcon, SystemBadge: ap.SystemBadge,
			DepartmentSyncID: ap.DepartmentSyncID, ParentAgentSyncID: ap.ParentAgentSyncID,
			SortOrder: ap.SortOrder, PromptJSON: ap.PromptJSON, ToolsJSON: ap.ToolsJSON,
			Payload: full,
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// engineOf 是成员生效的引擎配置视图、它的来源与是否跟随上一级。
func (a *dispatchAccount) engineOf(agent syncwire.AgentPayload) (DispatchEngineView, string, bool) {
	eff := a.memberEngine(agent)
	return engineView(eff.Profile), string(eff.Source), eff.Source != dispatch.EngineSourceMember
}

// engineView 把一行引擎配置换成视图；没有时是零值（三个字段都是空串）。
func engineView(row *sync_entity.SyncObject) DispatchEngineView {
	if row == nil {
		return DispatchEngineView{}
	}
	var pp syncwire.EngineProfilePayload
	_ = json.Unmarshal([]byte(row.Payload), &pp)
	return DispatchEngineView{SyncID: row.SyncID, Name: pp.Name, Runtime: pp.Type}
}

// eligibleDevices 是派发规则（不带项目）判这名成员能跑的设备指纹，按派发顺序；没有生效的
// 引擎配置时为空。
func (dc *dispatchContext) eligibleDevices(agent syncwire.AgentPayload) ([]string, error) {
	row := dc.account.memberEngine(agent).Profile
	if row == nil {
		return nil, nil
	}
	_, res, err := dc.evaluate(agent, row, "", "")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range res.Devices {
		if d.Eligible {
			out = append(out, d.Fingerprint)
		}
	}
	return out, nil
}

func deviceFingerprintMap(devices []*device_entity.Device) map[string]*device_entity.Device {
	out := make(map[string]*device_entity.Device, len(devices))
	for _, d := range devices {
		out[d.Fingerprint] = d
	}
	return out
}

// targetPlacer 按指纹认设备，并把在线查询缓存起来（派发计划逐台判定时会重复问到）。
type targetPlacer struct {
	ctx        context.Context
	userID     int64
	deviceByFP map[string]*device_entity.Device
	online     map[string]bool
}

func newTargetPlacer(ctx context.Context, userID int64, devices []*device_entity.Device) *targetPlacer {
	return &targetPlacer{
		ctx: ctx, userID: userID,
		deviceByFP: deviceFingerprintMap(devices), online: map[string]bool{},
	}
}

func (p *targetPlacer) isOnline(fingerprint string) bool {
	if v, ok := p.online[fingerprint]; ok {
		return v
	}
	v, err := onlineChecker.IsDaemonOnline(p.ctx, p.userID, fingerprint)
	if err != nil {
		v = false
	}
	p.online[fingerprint] = v
	return v
}

func (s *workspaceSvc) ListAccountAgents(ctx context.Context, userID int64) ([]AgentView, error) {
	dc, err := loadDispatchContext(ctx, userID, []string{sync_entity.KindProjectAgent})
	if err != nil {
		return nil, err
	}
	deptName := map[string]string{}
	// 「Agent → 它直接加入的项目」。已删除的成员关系不算数：退出项目之后它不该
	// 还留在清单里。
	projectsByAgent := map[string][]string{}
	for _, row := range dc.rows {
		switch row.Kind {
		case sync_entity.KindDepartment:
			var dp syncwire.DepartmentPayload
			if err := json.Unmarshal([]byte(row.Payload), &dp); err == nil {
				deptName[row.SyncID] = dp.Name
			}
		case sync_entity.KindProjectAgent:
			if row.IsDeleted() {
				continue
			}
			var pa syncwire.ProjectAgentPayload
			if err := json.Unmarshal([]byte(row.Payload), &pa); err != nil {
				continue
			}
			if pa.AgentSyncID == "" || pa.ProjectSyncID == "" {
				continue
			}
			projectsByAgent[pa.AgentSyncID] = append(projectsByAgent[pa.AgentSyncID], pa.ProjectSyncID)
		}
	}
	// 排序在这里做一次，出参因此与同步组的返回顺序无关（那个顺序没有承诺）。
	for id := range projectsByAgent {
		sort.Strings(projectsByAgent[id])
	}

	chains := buildAgentChains(dc.rows)
	out := make([]AgentView, 0, len(chains))
	for _, chain := range chains {
		engine, _, follows := dc.account.engineOf(chain.Payload)
		eligible, err := dc.eligibleDevices(chain.Payload)
		if err != nil {
			return nil, err
		}
		member, _ := dc.account.memberModel(chain.Payload)
		out = append(out, AgentView{
			SyncID: chain.SyncID, Name: chain.Name,
			AvatarColor: chain.AvatarColor, AvatarIcon: chain.AvatarIcon,
			DepartmentName: deptName[chain.DepartmentSyncID],
			ProjectSyncIDs: projectsByAgent[chain.SyncID],
			Engine:         engine, EngineFollows: follows, Runnable: len(eligible) > 0,
			EffectiveModel: EffectiveModelView{
				ProviderKey: member.ProviderKey, ModelKey: member.ModelKey, CLIModel: member.CLIModel,
			},
			EffectiveReasoningEffort: member.ReasoningEffort,
		})
	}
	return out, nil
}

// deviceProjectPaths 回答「这台机器上哪些项目配了路径」（项目同步标识 → 路径），是设备展开、
// 项目默认设备校验与派发计划共用的唯一一份判据。两类设备的路径存在不同的地方，因为它们的
// 流动性不同：
//
//   - agentred 的路径在**同步组**里（决策 7：它跟着账号在桌面端之间流动），是
//     kind=project_location、agentred_fingerprint 等于这台机器指纹的那些行。
//   - 桌面端的本机路径**不流动**（决策 6），只存在于上报组 device_local_paths，
//     按上报设备分命名空间。
//
// 两者不能混用：上报组只有桌面端会写（sync_svc.ReportLocalPaths 以上报设备为键），
// agentred 从不上报，照它取到的清单不是「少几行」而是恒为空——决策 13 要求的
// agentred 展开会永远空着。路径为空的行不算配了路径（与 projectsWithARunnablePath 同一口径）。
//
// 路径正文只给派发计划算 cwd；对外的视图只带「配过路径」这个布尔（R19）。
func deviceProjectPaths(
	ctx context.Context, userID int64, dev *device_entity.Device, rows []*sync_entity.SyncObject,
) (map[string]string, error) {
	paths := map[string]string{}
	if dev.Kind == device_entity.KindAgentred {
		for _, row := range rows {
			if row.Kind != sync_entity.KindProjectLocation || row.IsDeleted() ||
				row.AgentredFingerprint != dev.Fingerprint || row.ScopeSyncID == "" {
				continue
			}
			var lp syncwire.ProjectLocationPayload
			if json.Unmarshal([]byte(row.Payload), &lp) == nil && lp.Path != "" {
				paths[row.ScopeSyncID] = lp.Path
			}
		}
		return paths, nil
	}
	localPaths, err := sync_repo.SyncLocalPath().ListByDevice(ctx, userID, dev.ID)
	if err != nil {
		return nil, err
	}
	for _, lp := range localPaths {
		if lp.ProjectSyncID != "" && lp.Path != "" {
			paths[lp.ProjectSyncID] = lp.Path
		}
	}
	return paths, nil
}

func (s *workspaceSvc) DeviceDetail(ctx context.Context, userID, deviceID int64) (*DeviceDetailView, error) {
	dev, err := device_repo.Device().Find(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if !dev.UsableBy(userID) {
		return nil, i18n.NewNotFoundError(ctx, code.DeviceNotFound)
	}

	isAgentred := dev.Kind == device_entity.KindAgentred
	var (
		rows []*sync_entity.SyncObject
		dc   *dispatchContext
	)
	if isAgentred {
		// agentred 展开要判每名成员能不能在这台上跑：读整份派发材料（含项目与路径记录）。
		if dc, err = loadDispatchContext(ctx, userID, nil); err != nil {
			return nil, err
		}
		rows = dc.rows
	} else if rows, err = sync_repo.SyncObject().ListByKinds(ctx, userID, []string{sync_entity.KindProject}); err != nil {
		return nil, err
	}

	configured, err := deviceProjectPaths(ctx, userID, dev, rows)
	if err != nil {
		return nil, err
	}

	view := &DeviceDetailView{DeviceID: dev.ID, Kind: dev.Kind}
	for _, row := range rows {
		if row.Kind != sync_entity.KindProject || row.IsDeleted() {
			continue
		}
		var pp syncwire.ProjectPayload
		if err := json.Unmarshal([]byte(row.Payload), &pp); err != nil {
			continue
		}
		_, isConfigured := configured[row.SyncID]
		// agentred 展开只列「配了路径的项目」（决策 13 的呈现约定）；桌面端展开
		// 两种状态都要出现，用户才看得出「未配置」是一个需要处理的显式状态（R10）。
		if isAgentred && !isConfigured {
			continue
		}
		view.Projects = append(view.Projects, ProjectView{SyncID: row.SyncID, Name: pp.Name, Configured: isConfigured})
	}

	if isAgentred {
		for _, chain := range buildAgentChains(rows) {
			eligible, err := dc.eligibleDevices(chain.Payload)
			if err != nil {
				return nil, err
			}
			if rank := slices.Index(eligible, dev.Fingerprint); rank >= 0 {
				view.RunnableAgents = append(view.RunnableAgents,
					RunnableAgentView{SyncID: chain.SyncID, Name: chain.Name, Rank: rank + 1})
			}
		}
	}
	return view, nil
}

func (s *workspaceSvc) AccountProjects(ctx context.Context, userID int64) ([]ProjectNodeView, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{
		sync_entity.KindProject, sync_entity.KindProjectAgent, sync_entity.KindProjectLocation})
	if err != nil {
		return nil, err
	}
	devices, err := device_repo.Device().ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	members := projectMembersBySyncID(rows)
	configured, err := projectsWithARunnablePath(ctx, userID, rows, devices)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectNodeView, 0, len(rows))
	for _, row := range rows {
		if row.Kind != sync_entity.KindProject {
			continue
		}
		var pp syncwire.ProjectPayload
		if json.Unmarshal([]byte(row.Payload), &pp) != nil {
			// 载荷解不开的行如实跳过：宁可少一个组头，也不摆一个没名字的项目。
			continue
		}
		out = append(out, ProjectNodeView{
			SyncID: row.SyncID, Name: pp.Name, Icon: pp.Icon, Color: pp.Color,
			Description: pp.Description, ParentSyncID: pp.ParentSyncID, SortOrder: pp.SortOrder,
			Members: members[row.SyncID], Configured: configured[row.SyncID],
			DefaultDeviceFingerprint: pp.DefaultDeviceFingerprint,
		})
	}
	// 组头顺序要稳定：先 sort_order，再名字，最后同步标识兜底——否则同一批数据
	// 两次请求可能排出两个样子（ListByKinds 没有 ORDER BY）。
	sort.Slice(out, func(i, j int) bool {
		if out[i].SortOrder != out[j].SortOrder {
			return out[i].SortOrder < out[j].SortOrder
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].SyncID < out[j].SyncID
	})
	return out, nil
}

// ProjectSyncIDByLocation 把 KindProjectLocation 那批行整理成
// (指纹, 路径) → 项目同步标识 的索引，供 SavedSessionSummaries 就地判定项目归属
// （决策 12）。（指纹, 路径）→ 项目同步标识：同一台机器上两个项目配同一条路径属于
// 上游的配置错误（自然键是「项目同步标识 + 指纹」，挡不住这种撞车）：撞车时取
// 字典序最小的那个标识。判据只看数据本身，不看行序——ListByKinds 没有
// ORDER BY，「以先到的一行为准」等于把答案交给这一次的返回顺序，同一批数据能判出
// 两个项目，那条会话就在两个项目组之间来回跳。指不出项目的行（半写入，
// project_sync_id 为空）直接跳过：它占住这条路径只会把真正指得出项目的那一行
// 挡掉，让会话平白掉进「未归项目」。
func ProjectSyncIDByLocation(rows []*sync_entity.SyncObject) map[string]string {
	byLocation := make(map[string]string, len(rows))
	for _, row := range rows {
		var lp syncwire.ProjectLocationPayload
		if json.Unmarshal([]byte(row.Payload), &lp) != nil || lp.Path == "" ||
			row.ScopeSyncID == "" {
			continue
		}
		key := row.AgentredFingerprint + "\x00" + lp.Path
		if taken, ok := byLocation[key]; !ok || row.ScopeSyncID < taken {
			byLocation[key] = row.ScopeSyncID
		}
	}
	return byLocation
}

// orgReadKinds 是画一次组织面要读的对象：部门、Agent、算生效引擎配置要的引擎配置，以及
// 把供应商模型 key 翻成人读型号名要的供应商清单。
// department 单独取而不是从 Agent 反推：空部门也要摆组头。
var orgReadKinds = []string{
	sync_entity.KindDepartment, sync_entity.KindAgent, syncwire.KindEngineProfile, sync_entity.KindLLMProvider,
}

// OrgChart 见接口注释。
func (s *workspaceSvc) OrgChart(ctx context.Context, userID int64) (*OrgChartView, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, orgReadKinds)
	if err != nil {
		return nil, err
	}
	account := indexDispatchRows(rows)

	out := &OrgChartView{
		Departments: make([]OrgDepartmentView, 0, len(rows)),
		Agents:      make([]OrgAgentView, 0, len(rows)),
	}
	for _, row := range rows {
		if row.Kind != sync_entity.KindDepartment || row.IsDeleted() {
			continue
		}
		var dp syncwire.DepartmentPayload
		if err := json.Unmarshal([]byte(row.Payload), &dp); err != nil {
			continue
		}
		out.Departments = append(out.Departments, OrgDepartmentView{
			SyncID: row.SyncID, Name: dp.Name, Description: dp.Description,
			Icon: dp.Icon, AccentColor: dp.AccentColor, ParentSyncID: dp.ParentSyncID,
			LeadAgentSyncID: dp.LeadAgentSyncID, SortOrder: dp.SortOrder,
			DefaultEngineProfileSyncID: dp.DefaultEngineProfileSyncID,
			InheritedEngine:            engineView(account.departmentInherited(row.SyncID)),
		})
	}
	sortByOrderThenName(out.Departments,
		func(d OrgDepartmentView) (int, string) { return d.SortOrder, d.Name })

	for _, chain := range buildAgentChains(rows) {
		engine, source, follows := account.engineOf(chain.Payload)
		inherited := account.engines.Resolve(dispatch.MemberRefs[string]{Department: chain.DepartmentSyncID})
		// 存着的覆盖、它对**生效**引擎配置适不适用，以及成员这一层之后实际跑的值：判定只有
		// 共享的 dispatch.ApplyMemberOverride 一份（与桌面端、agentred 同一份）。
		member, runtime := account.memberModel(chain.Payload)
		out.Agents = append(out.Agents, OrgAgentView{
			SyncID: chain.SyncID, Name: chain.Name, Description: chain.Description,
			AvatarColor: chain.AvatarColor, AvatarIcon: chain.AvatarIcon,
			SystemBadge: chain.SystemBadge, DepartmentSyncID: chain.DepartmentSyncID,
			ParentAgentSyncID: chain.ParentAgentSyncID, SortOrder: chain.SortOrder,
			PromptJSON: chain.PromptJSON, ToolsJSON: chain.ToolsJSON,
			UIEnabled: chain.Payload.UIEnabledOrDefault(),
			Engine:    chain.Payload.Engine, EffectiveEngine: engine, EngineSource: source,
			InheritedEngine: engineView(inherited.Profile), EngineFollows: follows,
			ModelOverrideApplicable:           member.ModelOverridden,
			ModelOverrideUnavailable:          member.ModelTargetUnavailable,
			ModelOverrideSupported:            dispatch.MemberOverrideSupported(runtime),
			ReasoningEffortOverrideSupported:  dispatch.ReasoningEffortSupported(runtime),
			ReasoningEffortOverrideApplicable: member.EffortOverridden,
			EffectiveModel: EffectiveModelView{
				ProviderKey: member.ProviderKey, ModelKey: member.ModelKey,
				ModelName: account.providerModelName(member.ProviderKey, member.ModelKey),
				CLIModel:  member.CLIModel,
			},
			EffectiveReasoningEffort: member.ReasoningEffort,
		})
	}
	// sort_order 是**桶内**的次序（同部门 / 同上级），这里排的是整份清单：全序排完
	// 再按部门分组，桶内的相对次序原样保留，而浏览器不必自己再排一次。
	sortByOrderThenName(out.Agents, func(a OrgAgentView) (int, string) { return a.SortOrder, a.Name })
	return out, nil
}

// sortByOrderThenName 按 sort_order 排，同序时按名字定序——组织面的次序由拖拽写进
// sort_order（决策 14 同源），而同序的两行不定序就会在每次读取里换位置。
func sortByOrderThenName[T any](items []T, key func(T) (int, string)) {
	sort.SliceStable(items, func(i, j int) bool {
		orderI, nameI := key(items[i])
		orderJ, nameJ := key(items[j])
		if orderI != orderJ {
			return orderI < orderJ
		}
		return nameI < nameJ
	})
}

// ── 浏览器直写组织面（规格 2026-08-18「server 端的组织管理面」）─────────────────
//
// 这是 sync_objects 上的第四条写路径，也是第一条**不由设备推上来**的：浏览器 →
// REST 端点 → server 直写。语义与设备上行完全一样（账号级单调序列分配版本号、
// 删除落墓碑、下行游标照常把它带给每一台机器），只有来源不同，因此不需要桌面端在线。
// 事务、取号与提交后广播那几格住在更底层的 orgwrite（引擎配置、看板、agrctl 用的是同一份），
// 这里只写组织面自己的判据。

// orgWritableKinds 是 web 组织面能建 / 改 / 删的对象。成员的执行设置（引擎配置引用、「在哪
// 跑」约束、技能授权）是 Agent 载荷里的 engine 对象，随 Agent 一起写；引擎配置本身走
// /v1/engine/profiles（engine_svc），不在这条通道里。
//
// **project 与 project_agent 在这条通道里**（规格 2026-08-20 决策 2）：它们的载荷
// 全是「指向」——名字、图标、颜色、简介、父项目、两端的同步标识，没有任何一件是
// 机器上的东西。把「载荷里带本机路径」这条理由套到它们身上只对 project_location
// 成立，那一类另有自己的入口（见 project.go）。项目自己的那几条判据在
// checkProjectWrite。
var orgWritableKinds = map[string]bool{
	sync_entity.KindDepartment:   true,
	sync_entity.KindAgent:        true,
	sync_entity.KindProject:      true,
	sync_entity.KindProjectAgent: true,
	// project_location 也在这条通道里，但**只从 SetProjectLocation 那个入口进来**
	// （它要先解自然键、先挡住桌面端）。放行的是删除与那个入口内部的建 / 改；
	// 建路上那两个自然键列缺一个就当场拒（见 CreateOrgObject）。
	sync_entity.KindProjectLocation: true,
}

// orgCreateRequired 是新建时必须给出且非空的键。缺了它们的行在桌面端落不了地
// （实体自己的 Check 拦下），落成一行同步对象只会让它在每一端都卡着。
var orgCreateRequired = map[string][]string{
	sync_entity.KindDepartment:      {"name"},
	sync_entity.KindAgent:           {"name"},
	sync_entity.KindProject:         {"name"},
	sync_entity.KindProjectAgent:    {"project_sync_id", "agent_sync_id"},
	sync_entity.KindProjectLocation: {"path"},
}

// OrgWriteInput 是一次浏览器发起的组织面写入。
//
// UserID 来自鉴权上下文而不是请求体（请求体里没有任何身份字段），写入范围因此只由
// 它圈定，跨账号写不进去。Fields 只包含**这次请求明确涉及的键**：没提到的键不出现
// 在这个 map 里，也就不会覆盖载荷里的原值。
type OrgWriteInput struct {
	UserID int64
	Kind   string
	// SyncID 建时为空（由 server 分配），改与删时是要写的那一行。
	SyncID string
	Fields map[string]any
	// ProjectSyncID 与 AgentredFingerprint 是路径记录的账号内自然键，**在列上而不是
	// 载荷里**：R4b 的合并与那个部分唯一索引认的都是列。只有 kind=project_location
	// 用得上它们，别的类型留空（桌面端推上来的成员关系同样不占这两列）。
	ProjectSyncID       string
	AgentredFingerprint string
}

// OrgWriteResult 回给浏览器的写入回执：新行的同步标识，以及这次写入吃掉的版本号。
type OrgWriteResult struct {
	SyncID  string
	Version int64
}

// CreateOrgObject 新建一行：server 分配同步标识与版本号，来源指纹记空串。
func (s *workspaceSvc) CreateOrgObject(ctx context.Context, in OrgWriteInput) (*OrgWriteResult, error) {
	if err := checkOrgWritableKind(ctx, in.Kind); err != nil {
		return nil, err
	}
	for _, key := range orgCreateRequired[in.Kind] {
		if str, _ := in.Fields[key].(string); strings.TrimSpace(str) == "" {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
	}
	// 新建时还没有自己的同步标识，因此不可能指向自己——环只可能出现在改父项目那一侧。
	if err := checkProjectWrite(ctx, in, ""); err != nil {
		return nil, err
	}
	if err := checkExecutionReferences(ctx, in, ""); err != nil {
		return nil, err
	}
	if err := checkLocationNaturalKey(ctx, in); err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	fields := withProjectMemberJoinedAt(in.Kind, in.Fields, now)

	payload, err := orgwrite.NewPayload(in.Kind, fields)
	if err != nil {
		return nil, err
	}
	if err := checkMemberOverride(ctx, in, payload); err != nil {
		return nil, err
	}
	obj := &sync_entity.SyncObject{
		UserID: in.UserID, Kind: in.Kind, SyncID: orgwrite.NewSyncID(now),
		ScopeSyncID: in.ProjectSyncID, AgentredFingerprint: in.AgentredFingerprint,
		Payload: payload, SyncUpdatedAt: now,
		OriginFingerprint: orgwrite.ServerOriginFingerprint, Createtime: now, Updatetime: now,
	}
	// 取号与落库同在一个事务里，否则版本号顺序不再是提交顺序（见 orgwrite.WithTx）。
	if err := orgwrite.WithTx(ctx, in.UserID, func(ctx context.Context) error {
		version, err := sync_repo.SyncState().NextVersion(ctx, in.UserID, 1)
		if err != nil {
			return err
		}
		obj.Version = version
		return sync_repo.SyncObject().Save(ctx, obj)
	}); err != nil {
		return nil, err
	}
	logger.Ctx(ctx).Info("workspace_svc.CreateOrgObject: org object created from web",
		zap.Int64("userId", in.UserID), zap.String("kind", in.Kind),
		zap.String("syncId", obj.SyncID), zap.Int64("version", obj.Version))
	orgwrite.Broadcast(ctx, in.UserID, obj.Version)
	return &OrgWriteResult{SyncID: obj.SyncID, Version: obj.Version}, nil
}

// UpdateOrgObject 改一行：**只覆盖请求明确涉及的键**，载荷里其余的原值保留。
func (s *workspaceSvc) UpdateOrgObject(ctx context.Context, in OrgWriteInput) (*OrgWriteResult, error) {
	row, err := writeLockedOrgRow(ctx, in, func(ctx context.Context, row *sync_entity.SyncObject) error {
		if err := checkSystemAgentPlacement(ctx, row, in); err != nil {
			return err
		}
		if err := checkProjectWrite(ctx, in, row.SyncID); err != nil {
			return err
		}
		if err := checkExecutionReferences(ctx, in, row.SyncID); err != nil {
			return err
		}
		payload, err := orgwrite.MergeFields(row.Payload, in.Fields)
		if err != nil {
			return err
		}
		// 覆盖适不适用判的是**写完之后**的载荷：同一次请求里换了引擎，用户预期的是
		// 「在这份上设」（见 checkMemberOverride）。
		if err := checkMemberOverride(ctx, in, payload); err != nil {
			return err
		}
		if payload, err = dropInapplicableModelOverride(ctx, in, payload); err != nil {
			return err
		}
		row.Payload = payload
		return nil
	})
	if err != nil {
		return nil, err
	}
	logger.Ctx(ctx).Info("workspace_svc.UpdateOrgObject: org object updated from web",
		zap.Int64("userId", in.UserID), zap.String("kind", in.Kind),
		zap.String("syncId", row.SyncID), zap.Int64("version", row.Version),
		zap.Strings("fields", orgwrite.KeysOf(in.Fields)))
	return &OrgWriteResult{SyncID: row.SyncID, Version: row.Version}, nil
}

// DeleteOrgObject 删一行：落墓碑而不是物理删除——删除本身要能被下行游标带到每一台
// 机器上，物理删除只会让还没拉取的设备把它当成「从未存在」而重新推上来（R6）。
// 正文原样留着（加锁读到的最新正文），与设备离开账号那条路径（sync_repo.Tombstone）一致。
func (s *workspaceSvc) DeleteOrgObject(ctx context.Context, in OrgWriteInput) (*OrgWriteResult, error) {
	// 子树与主行同在一个事务里：逐行各自提交时，中途失败会留下一棵删了一半的树
	// （主行还活着而部分子项目已消失，或反过来子项目成了指向不存在父项目的孤儿行），
	// 而那个中间态会照常同步到每一台机器上。
	//
	// 顺序仍是子树先落、主行最后落：主行因此拿到这次操作推进到的最高版本，提交之后
	// 那一次广播就把整批改动的信号一起带出去了。
	row, err := writeLockedOrgRow(ctx, in, func(ctx context.Context, row *sync_entity.SyncObject) error {
		if isSystemAgentRow(row) {
			return i18n.NewError(ctx, code.OrgSystemAgentImmutable)
		}
		if err := cascadeProjectDelete(ctx, in, row); err != nil {
			return err
		}
		if err := cascadeAgentDelete(ctx, in, row); err != nil {
			return err
		}
		if err := cascadeDepartmentDelete(ctx, in, row); err != nil {
			return err
		}
		if err := clearDefaultWithLocation(ctx, in, row); err != nil {
			return err
		}
		row.DeletedAt = time.Now().UnixMilli()
		return nil
	})
	if err != nil {
		return nil, err
	}
	logger.Ctx(ctx).Info("workspace_svc.DeleteOrgObject: org object tombstoned from web",
		zap.Int64("userId", in.UserID), zap.String("kind", in.Kind),
		zap.String("syncId", row.SyncID), zap.Int64("version", row.Version))
	return &OrgWriteResult{SyncID: row.SyncID, Version: row.Version}, nil
}

// clearDefaultWithLocation 删一条 agentred 路径时，项目的默认设备若正是这台机器就一并清掉
// （与桌面端 project_location_svc.RemoveByProjectAndDevice 同一条）：默认设备必须在项目上有
// 路径，checkProjectDefaultDevice 拒绝写出的状态删除时同样不能留下。项目行与墓碑同一个
// 事务、排在墓碑之前取号。
func clearDefaultWithLocation(ctx context.Context, in OrgWriteInput, row *sync_entity.SyncObject) error {
	if in.Kind != sync_entity.KindProjectLocation || row.ScopeSyncID == "" || row.AgentredFingerprint == "" {
		return nil
	}
	project, err := sync_repo.SyncObject().FindForUpdate(ctx, in.UserID, row.ScopeSyncID)
	if err != nil {
		return err
	}
	if project == nil || project.IsDeleted() || project.Kind != sync_entity.KindProject {
		return nil
	}
	_, err = ClearProjectDefaultDevice(ctx, in.UserID, row.AgentredFingerprint, []*sync_entity.SyncObject{project})
	return err
}

// ClearProjectDefaultDevice 把 projects 里默认设备是 fingerprint 的那些项目的默认设备清成空串
// （只改这一个键，载荷里别的键原样留下），各取一个版本号。调用方已在组织写事务里；回这次
// 推进到的最高版本，没有要改的项目时为 0。
func ClearProjectDefaultDevice(
	ctx context.Context, userID int64, fingerprint string, projects []*sync_entity.SyncObject,
) (int64, error) {
	var last int64
	if fingerprint == "" {
		return 0, nil
	}
	for _, project := range projects {
		if project.IsDeleted() || project.Kind != sync_entity.KindProject ||
			projectDefaultDevice([]*sync_entity.SyncObject{project}, project.SyncID) != fingerprint {
			continue
		}
		payload, err := orgwrite.MergeFields(project.Payload, map[string]any{"default_device_fingerprint": ""})
		if err != nil {
			return 0, err
		}
		project.Payload = payload
		if err := orgwrite.WriteRow(ctx, userID, project); err != nil {
			return 0, err
		}
		last = project.Version
		logger.Ctx(ctx).Info("workspace_svc.ClearProjectDefaultDevice: default device lost its path",
			zap.Int64("userId", userID), zap.String("projectSyncId", project.SyncID),
			zap.String("fingerprint", fingerprint), zap.Int64("version", project.Version))
	}
	return last, nil
}

// cascadeAgentDelete 删 Agent 时把它的项目成员关系与记忆一并落墓碑，并从同步插件的
// 授权与回调列表里摘除该 Agent，与主行同在一个事务里、排在主行之前（版本号的讲究见
// tombstoneCascade）。
//
// 与桌面端删 Agent 时的级联是同一份清单；浏览器与 agrctl 的删除都走这里，
// 走不到那条路径。少了它，每一台机器上都会留下指向已删 Agent 的成员关系或插件授权。
// 载荷读不懂的行一律不动：宁可漏删一条，不能多删一条。
func cascadeAgentDelete(ctx context.Context, in OrgWriteInput, root *sync_entity.SyncObject) error {
	if in.Kind != sync_entity.KindAgent {
		return nil
	}
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, in.UserID, []string{
		sync_entity.KindProjectAgent, sync_entity.KindMemory, sync_entity.KindPlugin})
	if err != nil {
		return err
	}
	cascaded, err := tombstoneCascade(ctx, in.UserID, rows, func(row *sync_entity.SyncObject) bool {
		if row.Kind == sync_entity.KindMemory {
			return memoryOwnedBy(row, memoryOwnerAgent, root.SyncID)
		}
		if row.Kind == sync_entity.KindProjectAgent {
			return referencedAgentSyncID(row) == root.SyncID
		}
		return false
	})
	if err != nil {
		return err
	}
	pluginsUpdated := 0
	for _, row := range rows {
		if row.IsDeleted() || row.Kind != sync_entity.KindPlugin {
			continue
		}
		nextPayload, changed := stripAgentFromPluginPayload(row.Payload, root.SyncID)
		if !changed {
			continue
		}
		row.Payload = nextPayload
		if err := orgwrite.WriteRow(ctx, in.UserID, row); err != nil {
			return err
		}
		pluginsUpdated++
	}
	if cascaded > 0 || pluginsUpdated > 0 {
		logger.Ctx(ctx).Info("workspace_svc.cascadeAgentDelete: memberships, memories and plugins cascaded",
			zap.Int64("userId", in.UserID), zap.String("syncId", root.SyncID),
			zap.Int("cascadedCount", cascaded), zap.Int("pluginsUpdated", pluginsUpdated))
	}
	return nil
}

// stripAgentFromPluginPayload 从插件载荷的 agent_sync_ids、excluded_agent_sync_ids、
// link.create_agent_sync_ids 及 link.default_agent_sync_id 中摘除指定 Agent，载荷里其余键原样保留。载荷读不懂时返回 false。
func stripAgentFromPluginPayload(payload, agentSyncID string) (string, bool) {
	if agentSyncID == "" || strings.TrimSpace(payload) == "" {
		return payload, false
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(payload), &doc); err != nil {
		return payload, false
	}
	changed := false
	for _, key := range []string{"agent_sync_ids", "excluded_agent_sync_ids"} {
		if filtered, removed := filterAnyStringSlice(doc[key], agentSyncID); removed {
			doc[key] = filtered
			changed = true
		}
	}
	if link, ok := doc["link"].(map[string]any); ok {
		if filtered, removed := filterAnyStringSlice(link["create_agent_sync_ids"], agentSyncID); removed {
			link["create_agent_sync_ids"] = filtered
			changed = true
		}
		if def, ok := link["default_agent_sync_id"].(string); ok && def == agentSyncID {
			link["default_agent_sync_id"] = ""
			// 「开新会话」必须有默认 Agent；默认的那个没了就关掉，等用户重选
			if can, ok := link["can"].(map[string]any); ok {
				can["create"] = false
			}
			changed = true
		}
	}
	if !changed {
		return payload, false
	}
	next, err := json.Marshal(doc)
	if err != nil {
		return payload, false
	}
	return string(next), true
}

func filterAnyStringSlice(raw any, target string) ([]any, bool) {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return nil, false
	}
	out := make([]any, 0, len(items))
	removed := false
	for _, item := range items {
		if s, ok := item.(string); ok && s == target {
			removed = true
			continue
		}
		out = append(out, item)
	}
	if !removed {
		return nil, false
	}
	return out, true
}

// 记忆归属种类，与桌面端 memory_entity 写进载荷 owner_kind 的取值一致。
const (
	memoryOwnerAgent      = "agent"
	memoryOwnerDepartment = "department"
	memoryOwnerProject    = "project"
)

// memoryOwner 取记忆载荷里的归属种类与同步标识，读不懂时两者都是空串。
func memoryOwner(row *sync_entity.SyncObject) (kind, syncID string) {
	var p syncwire.MemoryPayload
	if json.Unmarshal([]byte(row.Payload), &p) != nil {
		return "", ""
	}
	return p.OwnerKind, p.OwnerSyncID
}

// memoryOwnedBy 判断这行是不是 kind/syncID 名下的记忆。读不懂的载荷、全局层（没有
// 归属同步标识）都不算——宁可漏删，不多删（同 referencedAgentSyncID）。
func memoryOwnedBy(row *sync_entity.SyncObject, ownerKind, ownerSyncID string) bool {
	if row.Kind != sync_entity.KindMemory || ownerSyncID == "" {
		return false
	}
	kind, syncID := memoryOwner(row)
	return kind == ownerKind && syncID == ownerSyncID
}

// cascadeDepartmentDelete 删部门时把部门层的记忆落墓碑，与主行同在一个事务里、排在
// 主行之前。记忆留着，别的设备就会拉到归属已不存在的记忆。
func cascadeDepartmentDelete(ctx context.Context, in OrgWriteInput, root *sync_entity.SyncObject) error {
	if in.Kind != sync_entity.KindDepartment {
		return nil
	}
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, in.UserID, []string{sync_entity.KindMemory})
	if err != nil {
		return err
	}
	cascaded, err := tombstoneCascade(ctx, in.UserID, rows, func(row *sync_entity.SyncObject) bool {
		return memoryOwnedBy(row, memoryOwnerDepartment, root.SyncID)
	})
	if err != nil {
		return err
	}
	if cascaded > 0 {
		logger.Ctx(ctx).Info("workspace_svc.cascadeDepartmentDelete: memories tombstoned",
			zap.Int64("userId", in.UserID), zap.String("syncId", root.SyncID),
			zap.Int("cascadedCount", cascaded))
	}
	return nil
}

// referencedAgentSyncID 取项目成员关系载荷里引用的 Agent 同步标识，读不懂
// 时返回空串（空串不会等于任何一个 Agent 的同步标识）。
func referencedAgentSyncID(row *sync_entity.SyncObject) string {
	var p struct {
		AgentSyncID string `json:"agent_sync_id"`
	}
	if json.Unmarshal([]byte(row.Payload), &p) != nil {
		return ""
	}
	return p.AgentSyncID
}

// writeLockedOrgRow 是改与删共用的那一段：读、改、写同在一个事务里，读带行锁
// （lockOrgRowForWrite），提交之后广播。
//
// 设备上行与这次写入因此串行，mutate 拿到的是库里此刻的最新行。读在事务外时，设备在
// 读与写之间推上来的那一版会被旧副本整行覆盖——orgwrite.WriteRow 取到的版本号更大，Save 的
// 版本条件照样成立（规格 backend-config-sync 问题 7）。mutate 返回错误即整体回滚、
// 不烧版本号、不广播。
func writeLockedOrgRow(
	ctx context.Context, in OrgWriteInput,
	mutate func(ctx context.Context, row *sync_entity.SyncObject) error,
) (*sync_entity.SyncObject, error) {
	if err := checkOrgWriteTarget(ctx, in); err != nil {
		return nil, err
	}
	var row *sync_entity.SyncObject
	if err := orgwrite.WithTx(ctx, in.UserID, func(ctx context.Context) error {
		locked, err := lockOrgRowForWrite(ctx, in)
		if err != nil {
			return err
		}
		if err := mutate(ctx, locked); err != nil {
			return err
		}
		row = locked
		return orgwrite.WriteRow(ctx, in.UserID, locked)
	}); err != nil {
		return nil, err
	}
	orgwrite.Broadcast(ctx, in.UserID, row.Version)
	return row, nil
}

// checkOrgWriteTarget 把不必开事务就能判的两条拒绝放在事务之前：类型不在写通道里
// （引擎配置走自己的端点）、请求没有指明要写哪一行。
func checkOrgWriteTarget(ctx context.Context, in OrgWriteInput) error {
	if err := checkOrgWritableKind(ctx, in.Kind); err != nil {
		return err
	}
	if in.SyncID == "" {
		return i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	return nil
}

// lockOrgRowForWrite 在写入事务里**带行锁**取出要写的那一行，并判两条拒绝：
//
//   - 行在**当前账号**下不存在，或类型与端点不符——跨账号的那一行正落在这里，
//     按（账号, 同步标识）取，别的账号的行根本取不到，因此不需要额外的归属校验；
//   - 行已是墓碑：删除不复活（R6），界面据此提供「按这份内容新建」。
//
// **只能在 orgwrite.WithTx 里调用**：锁持到提交，这次写入与设备上行才串行。
func lockOrgRowForWrite(
	ctx context.Context, in OrgWriteInput,
) (*sync_entity.SyncObject, error) {
	row, err := sync_repo.SyncObject().FindForUpdate(ctx, in.UserID, in.SyncID)
	if err != nil {
		return nil, err
	}
	// 类型不符与「不存在」共用一个码：分开就等于给出一个跨账号的存在性探测器。
	if row == nil || row.Kind != in.Kind {
		return nil, i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	if row.IsDeleted() {
		return nil, i18n.NewError(ctx, code.OrgObjectDeleted)
	}
	return row, nil
}

// checkExecutionReferences 落实执行设置里那几个引用都指到账号里存活的对象（规格 2026-11-25
// 「成员与部门」「项目」）：成员的引擎配置、部门的成员默认引擎必须是存活的引擎配置；项目的
// 默认设备必须是在这个项目上有路径的桌面端或 agentred（新建的项目还没有路径，只能不设）。
// 空串是「跟随上一级 / 取消默认」，不核对；请求没提到的键同样不核对。
func checkExecutionReferences(ctx context.Context, in OrgWriteInput, selfSyncID string) error {
	var profileRef string
	switch in.Kind {
	case sync_entity.KindAgent:
		if engine, ok := in.Fields[orgwrite.NestedEngineKey].(map[string]any); ok {
			profileRef, _ = engine["engine_profile_sync_id"].(string)
			if err := normalizeConstraintField(ctx, engine); err != nil {
				return err
			}
		}
	case sync_entity.KindDepartment:
		profileRef, _ = in.Fields["default_engine_profile_sync_id"].(string)
	case sync_entity.KindProject:
		fp, _ := in.Fields["default_device_fingerprint"].(string)
		return checkProjectDefaultDevice(ctx, in.UserID, selfSyncID, fp)
	}
	if profileRef == "" {
		return nil
	}
	row, err := sync_repo.SyncObject().Find(ctx, in.UserID, profileRef)
	if err != nil {
		return err
	}
	if row == nil || row.IsDeleted() || row.Kind != syncwire.KindEngineProfile {
		return i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	return nil
}

// ── 成员的模型 / 力度覆盖（规格 2026-12-10）────────────────────────────────
//
// 覆盖只能在生效引擎配置的**同一个模型来源**里选（绑供应商的就选那家供应商的模型，走
// CLI 自身登录的就选那个 CLI 的模型）。判定一律走共享的 dispatch.ApplyMemberOverride：
// 来源对不对得上、运行时支不支持覆盖只有那一份规则（桌面端、agentred、agrctl 同一份），
// 这一侧只把它的拒绝翻成这条通道的错误码。

const (
	memberModelOverrideKey  = "model_override"
	memberEffortOverrideKey = "reasoning_effort_override"
)

// memberOverrideKinds 是判覆盖适不适用要读的对象：算成员生效配置要引擎配置与部门行。
var memberOverrideKinds = []string{syncwire.KindEngineProfile, sync_entity.KindDepartment}

// checkMemberOverride 校验这次请求里的成员覆盖；payload 是**写完之后**的整份载荷。
//
// 为什么判写完后的：换引擎配置与设覆盖可以出现在同一次请求里（用户在表单上一起改），
// 拿旧的那份判会把他刚选的组合拒掉。清除（显式 null / 空串）不判任何条件——清除不改
// 数据来源。
func checkMemberOverride(ctx context.Context, in OrgWriteInput, payload string) error {
	if in.Kind != sync_entity.KindAgent {
		return nil
	}
	engine, ok := in.Fields[orgwrite.NestedEngineKey].(map[string]any)
	if !ok {
		return nil
	}
	rawModel, modelSent := engine[memberModelOverrideKey]
	rawEffort, effortSent := engine[memberEffortOverrideKey]
	effort, _ := rawEffort.(string)
	effort = strings.TrimSpace(effort)
	// 只有真的落了值才需要判：清除（显式 null / 空串）不改数据来源，也没有可判的东西。
	checkModel := modelSent && rawModel != nil
	checkEffort := effortSent && effort != ""
	// 档位词表只有 syncwire 一份：不认识的档位会被同步到桌面、原样当 --effort 交给 CLI，所以先拒。
	if checkEffort && !syncwire.ValidReasoningEffort(effort) {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if !checkModel && !checkEffort {
		return nil
	}
	var agent syncwire.AgentPayload
	if err := json.Unmarshal([]byte(payload), &agent); err != nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	profile, err := memberOverrideProfile(ctx, in.UserID, agent)
	if err != nil {
		return err
	}
	// 没有生效的引擎配置时为零值：两项覆盖都落不下去，共享规则会拒（运行时不认识）。
	var p dispatch.OverrideProfile
	if profile != nil {
		p = *profile
	}
	if checkModel {
		m, err := decodeModelOverrideField(rawModel)
		if err != nil {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		if !dispatch.ApplyMemberOverride(syncwire.MemberOverride{Model: &m}, p).ModelOverridden {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		if err := checkOverrideModelInProvider(ctx, in.UserID, m); err != nil {
			return err
		}
	}
	if checkEffort && !dispatch.ReasoningEffortSupported(p.Runtime) {
		// 运行时不下发力度的（openclaw / hermes / acp）存了也永远不会生效，直接拒绝。
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	return nil
}

// dropInapplicableModelOverride 在这次请求换了成员的引擎配置、又没一起写模型覆盖时，清掉来源
// 已对不上新生效配置的模型覆盖（与桌面端 agent_svc.SetMemberEngine 同一条，规格决策 7）：对得上
// 就留下；力度覆盖与来源无关，一律留下。适不适用只问共享的 dispatch.ApplyMemberOverride；没有
// 生效配置时无从比较，不在这里静默删数据。payload 是写完之后的整份载荷。
func dropInapplicableModelOverride(ctx context.Context, in OrgWriteInput, payload string) (string, error) {
	if in.Kind != sync_entity.KindAgent {
		return payload, nil
	}
	engine, ok := in.Fields[orgwrite.NestedEngineKey].(map[string]any)
	if !ok {
		return payload, nil
	}
	if _, changed := engine["engine_profile_sync_id"]; !changed {
		return payload, nil
	}
	if _, sent := engine[memberModelOverrideKey]; sent {
		return payload, nil
	}
	var agent syncwire.AgentPayload
	if json.Unmarshal([]byte(payload), &agent) != nil || agent.Engine.Model == nil {
		return payload, nil
	}
	profile, err := memberOverrideProfile(ctx, in.UserID, agent)
	if err != nil {
		return "", err
	}
	if profile == nil || dispatch.ApplyMemberOverride(syncwire.MemberOverride{Model: agent.Engine.Model}, *profile).ModelOverridden {
		return payload, nil
	}
	return orgwrite.MergeFields(payload, map[string]any{
		orgwrite.NestedEngineKey: map[string]any{memberModelOverrideKey: nil},
	})
}

// memberOverrideProfile 是成员**生效**的引擎配置在覆盖判定里的那几项（成员 › 部门链 ›
// 账号默认，与派发、组织面读侧同一份共享解析）；一级都没有或载荷解不开时 nil。
func memberOverrideProfile(
	ctx context.Context, userID int64, agent syncwire.AgentPayload,
) (*dispatch.OverrideProfile, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, memberOverrideKinds)
	if err != nil {
		return nil, err
	}
	profile := indexDispatchRows(rows).memberEngine(agent).Profile
	if profile == nil {
		return nil, nil
	}
	var pp syncwire.EngineProfilePayload
	if json.Unmarshal([]byte(profile.Payload), &pp) != nil {
		return nil, nil
	}
	out := dispatch.OverrideProfileFrom(pp)
	return &out, nil
}

// decodeModelOverrideField 把请求里的覆盖解成契约类型（顺带去掉两端空白：覆盖会在两台
// 机器上逐字比对来源，" prov-1" 与 "prov-1" 算不同供应商）。
func decodeModelOverrideField(raw any) (syncwire.ModelOverride, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return syncwire.ModelOverride{}, err
	}
	var m syncwire.ModelOverride
	if err := json.Unmarshal(b, &m); err != nil {
		return syncwire.ModelOverride{}, err
	}
	m.Source = strings.TrimSpace(m.Source)
	m.ProviderKey = strings.TrimSpace(m.ProviderKey)
	m.ModelKey = strings.TrimSpace(m.ModelKey)
	m.Runtime = strings.TrimSpace(m.Runtime)
	m.CLIModel = strings.TrimSpace(m.CLIModel)
	return m, nil
}

// checkOverrideModelInProvider 判固定的模型在该供应商下存在、并且是启用的（与桌面端的
// 成员服务、会话模型选择对失效目标的处理同一条）。供应商的「默认模型」（ModelKey 空）每轮
// 按供应商当前默认解析，CLI 来源的模型是自由文本，两者都不在这里查。
func checkOverrideModelInProvider(ctx context.Context, userID int64, m syncwire.ModelOverride) error {
	if m.Source != syncwire.ModelOverrideSourceProvider || m.ModelKey == "" {
		return nil
	}
	row, err := sync_repo.SyncObject().Find(ctx, userID, m.ProviderKey)
	if err != nil {
		return err
	}
	var p syncwire.LLMProviderPayload
	if row == nil || row.IsDeleted() || row.Kind != sync_entity.KindLLMProvider ||
		json.Unmarshal([]byte(row.Payload), &p) != nil || !providerHasEnabledModel(p, m.ModelKey) {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	return nil
}

// providerHasEnabledModel 报告供应商目录里有这个模型并且是启用的：成员覆盖的固定模型写入时
// 据此拒绝，读侧据此判它是否已失效（失效时这一轮回落到跟随）。
func providerHasEnabledModel(p syncwire.LLMProviderPayload, modelKey string) bool {
	for _, model := range p.Models {
		if model.ModelKey == modelKey {
			return model.Enabled
		}
	}
	return false
}

// normalizeConstraintField 把写入的「在哪跑」约束换成规范化后的那一份（与桌面端
// SetExecConstraint 同一条）；规范化后不合法时整次写入不动。请求没提到约束时不碰。
func normalizeConstraintField(ctx context.Context, engine map[string]any) error {
	raw, ok := engine["exec_constraint"]
	if !ok {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	var c syncwire.ExecConstraintPayload
	if json.Unmarshal(b, &c) != nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	normalized, ok := c.Normalize()
	if !ok {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	out := map[string]any{"mode": normalized.Mode}
	if len(normalized.Labels) > 0 {
		out["labels"] = normalized.Labels
	}
	if len(normalized.Devices) > 0 {
		out["devices"] = normalized.Devices
	}
	engine["exec_constraint"] = out
	return nil
}

func checkProjectDefaultDevice(ctx context.Context, userID int64, projectSyncID, fp string) error {
	if fp == "" {
		return nil
	}
	if projectSyncID == "" {
		return i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	dev, err := device_repo.Device().FindByFingerprint(ctx, userID, fp)
	if err != nil {
		return err
	}
	if !dev.IsActive() || (dev.Kind != device_entity.KindDesktop && dev.Kind != device_entity.KindAgentred) {
		return i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	var rows []*sync_entity.SyncObject
	if dev.Kind == device_entity.KindAgentred {
		if rows, err = sync_repo.SyncObject().ListByKinds(ctx, userID, []string{sync_entity.KindProjectLocation}); err != nil {
			return err
		}
	}
	configured, err := deviceProjectPaths(ctx, userID, dev, rows)
	if err != nil {
		return err
	}
	if _, ok := configured[projectSyncID]; !ok {
		return i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	return nil
}

// isSystemAgentRow 认出账号里那一个系统 Agent：载荷里 system_badge 非空
// （桌面端 agent_entity.Agent.IsSystem 的同一条判据，只是这一侧读的是同步载荷）。
// 载荷解不动时按「不是」处理：这道闸拦的是一次明确的破坏动作，解析失败不该顺带
// 把普通 Agent 的删除也一起挡住。
func isSystemAgentRow(row *sync_entity.SyncObject) bool {
	if row == nil || row.Kind != sync_entity.KindAgent {
		return false
	}
	var ap agentPayload
	if err := json.Unmarshal([]byte(row.Payload), &ap); err != nil {
		return false
	}
	return strings.TrimSpace(ap.SystemBadge) != ""
}

// checkSystemAgentPlacement 落实「系统 Agent 挪不动」这一半（删不掉那一半在
// DeleteOrgObject）。判的是**写进去的值**而不是键在不在：显式清空归属
// （两个键都传空串）恰恰是它唯一合法的形状，拦下来反而让浏览器修不好一行脏数据。
// 改名 / 改简介 / 改提示词照常放行——桌面端也只拦删与挪（agent_svc.Delete / Move）。
func checkSystemAgentPlacement(
	ctx context.Context, row *sync_entity.SyncObject, in OrgWriteInput,
) error {
	if !isSystemAgentRow(row) {
		return nil
	}
	for _, key := range []string{"department_sync_id", "parent_agent_sync_id"} {
		if v, _ := in.Fields[key].(string); strings.TrimSpace(v) != "" {
			return i18n.NewError(ctx, code.OrgSystemAgentImmutable)
		}
	}
	return nil
}

func checkOrgWritableKind(ctx context.Context, kind string) error {
	if !orgWritableKinds[kind] {
		return i18n.NewError(ctx, code.OrgKindNotWritable)
	}
	return nil
}

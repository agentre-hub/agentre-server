/**
 * server 组织面的 REST 契约（浏览器这一侧的镜像）。
 *
 * 与 `internal/api/workspace/org.go` / `org_read.go` 逐字段对应 —— 那两个文件才是
 * 单一事实源，这里只是给前端一份类型。**任何一个类型都不带 cli_path / env_json**：
 * 这是服务端的结构性红线（R19），这一侧只是如实照抄字段集合，不是另开一道守法。
 */

// ---------- 读：GET /v1/workspace/org ----------

export interface OrgDepartmentItem {
  sync_id: string;
  name: string;
  description?: string;
  icon?: string;
  accent_color?: string;
  parent_sync_id?: string;
  lead_agent_sync_id?: string;
  sort_order: number;
  /** 部门的成员默认引擎；缺席 = 跟随上级（顶层跟随账号默认）。 */
  default_engine_profile_sync_id?: string;
  /** 「跟随上级」会落到的那份配置（跳过它自己）；没有时字段都是空串。 */
  inherited_engine: OrgEffectiveEngine;
}

/** 成员「在哪跑」约束（Go 侧 ExecConstraintItem）：mode 取 any / labels / devices。 */
export interface OrgExecConstraintItem {
  mode: string;
  labels?: string[];
  /** 设备指纹。 */
  devices?: string[];
}

/** 存着的成员模型覆盖（规格 2026-12-10）：在哪个模型来源上选的。 */
export interface OrgAgentModelOverrideItem {
  source: string;
  provider_key?: string;
  model_key?: string;
  runtime?: string;
  cli_model?: string;
}

/** 成员这一层之后实际跑的模型：绑供应商看 provider_key + model_key（含人读 model_name），走 CLI 看 cli_model。 */
export interface OrgAgentEffectiveModelItem {
  provider_key?: string;
  model_key?: string;
  model_name?: string;
  cli_model?: string;
}

/**
 * 成员自己的执行设置（Agent 同步载荷的 engine 对象）。engine_profile_sync_id 缺席 = 跟随
 * 部门；技能授权的正文形状归桌面端所有，这一侧只搬运。
 */
export interface OrgAgentEngineItem {
  engine_profile_sync_id?: string;
  exec_constraint: OrgExecConstraintItem;
  skill_grants_runtime?: string;
  skill_grants_json?: string;
  model_override?: OrgAgentModelOverrideItem | null;
  reasoning_effort_override?: string;
}

/** 生效的引擎配置（成员 › 部门链 › 账号默认）；一份都没有时三个字段都是空串。 */
export interface OrgEffectiveEngine {
  sync_id: string;
  name: string;
  runtime: string;
}

/** 生效配置来自哪一级；没有时为空串。与 dispatch.EngineSource 的取值一致。 */
export type OrgEngineSource = "" | "member" | "department" | "account_default";

export interface OrgAgentItem {
  sync_id: string;
  name: string;
  description?: string;
  avatar_color?: string;
  avatar_icon?: string;
  system_badge?: string;
  department_sync_id?: string;
  parent_agent_sync_id?: string;
  sort_order: number;
  prompt_json?: string;
  tools_json?: string;
  /** 成员的「画卡片」开关；存量载荷缺失时按开（true）处理。 */
  ui_enabled?: boolean;
  engine: OrgAgentEngineItem;
  effective_engine: OrgEffectiveEngine;
  /** 生效配置的来源：member / department / account_default，没有时为空串。 */
  engine_source: OrgEngineSource;
  /** 「跟随」会落到的那份配置（不看成员自己的引用）；没有时字段都是空串。 */
  inherited_engine: OrgEffectiveEngine;
  /** 为真 = 成员自己没引用引擎配置，跟随部门链或账号默认。 */
  engine_follows: boolean;
  /** 存着的覆盖对生效的引擎配置适不适用（不适用 = 警告态，运行时按引擎配置跑）。 */
  model_override_applicable?: boolean;
  reasoning_effort_override_applicable?: boolean;
  /** 覆盖的固定模型已停用 / 删除（失效目标）：这一轮按引擎配置的模型跑，此时 model_override_applicable 为 false。 */
  model_override_unavailable?: boolean;
  /** 生效配置的运行时支不支持两项覆盖（共享派发规则）；antigravity 支持模型覆盖、不下发力度。 */
  model_override_supported?: boolean;
  reasoning_effort_override_supported?: boolean;
  /** 成员这一层之后实际跑的模型与力度。 */
  effective_model?: OrgAgentEffectiveModelItem;
  effective_reasoning_effort?: string;
}

export interface OrgChartResponse {
  departments: OrgDepartmentItem[];
  agents: OrgAgentItem[];
}

// ---------- 写：六个 POST 共用的回执 ----------

export interface OrgWriteResponse {
  sync_id: string;
  version: number;
}

// ---------- 写：字段集合（与 DepartmentFields / AgentFields 对应）----------
//
// 每个键都可选：不传 = 「这次请求没提到这个键」，服务端只覆盖明确涉及的键。
// 空串是一个显式的值（例如 parent_sync_id: "" = 挂到根上），与「不传」不同。

export interface DepartmentFields {
  name?: string;
  description?: string;
  icon?: string;
  accent_color?: string;
  parent_sync_id?: string;
  lead_agent_sync_id?: string;
  /** 成员默认引擎（引用存活的引擎配置）；空串 = 跟随上级。 */
  default_engine_profile_sync_id?: string;
  // 排序不在其中：部门与 Agent 的次序这一轮浏览器
  // 不动，服务端的 DepartmentFields / AgentFields 也没有这个键——镜像里留着它就是
  // 在宣称一个写不进去的能力。
}

export interface AgentFields {
  name?: string;
  description?: string;
  avatar_color?: string;
  avatar_icon?: string;
  department_sync_id?: string;
  parent_agent_sync_id?: string;
  prompt_json?: string;
  tools_json?: string;
  ui_enabled?: boolean;
  engine?: AgentEngineFields;
}

/** 执行设置的子键（指针语义：不传 = 这次没提到，服务端只覆盖提到的子键）。 */
export interface AgentEngineFields {
  /** 空串 = 跟随部门。 */
  engine_profile_sync_id?: string;
  /** 给了就整体替换。 */
  exec_constraint?: { mode: string; labels?: string[]; devices?: string[] };
  skill_grants_runtime?: string;
  skill_grants_json?: string;
  /** 显式 null = 清除模型覆盖（回到跟随引擎配置）。 */
  model_override?: OrgAgentModelOverrideItem | null;
  /** 空串 = 清除力度覆盖（回到跟随引擎配置）。 */
  reasoning_effort_override?: string;
}

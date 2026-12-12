/**
 * sync_id（字符串） ↔ 共享包要的数字 id 的桥。
 *
 * `@agentre-hub/agentre-ui` 的组织呈现件（`buildOrgIndex` / `OrgAgentRow` /
 * `OrgPlacementField` 等）全部按数字 `id` 设计——那是桌面端 Wails 行的真实数据库
 * 自增 id，`0` 表示「无」。server 这一侧的组织行只有账号级同步标识
 * `sync_id: string`，两者结构上不兼容。
 *
 * 桥的做法：**每一次响应快照各自分配一套连续正整数**（按数组下标 + 1），只在这一份
 * 快照的生命周期内有效——选中态因此不按数字 id 持有（刷新后同一行的数字 id 可能
 * 变化），而是按 sync_id 持有，展示前才经 `agentSyncOf`/`agentIdOf` 转换一次。
 */
import {
  type OrgAgentModel,
  type OrgDepartmentModel,
  type OrgIndexRow,
} from "@agentre-hub/agentre-ui";

import type {
  OrgAgentItem,
  OrgChartResponse,
  OrgDepartmentItem,
} from "./types";

export interface OrgIdMaps {
  agentIdOf(syncId: string | undefined): number;
  deptIdOf(syncId: string | undefined): number;
  agentSyncOf(id: number): string;
  deptSyncOf(id: number): string;
}

function buildBijection(syncIds: string[]): {
  idOf: (syncId: string | undefined) => number;
  syncOf: (id: number) => string;
} {
  const toId = new Map<string, number>();
  const toSync = new Map<number, string>();
  syncIds.forEach((syncId, index) => {
    const id = index + 1;
    toId.set(syncId, id);
    toSync.set(id, syncId);
  });
  return {
    idOf: (syncId) => (syncId ? (toId.get(syncId) ?? 0) : 0),
    syncOf: (id) => (id > 0 ? (toSync.get(id) ?? "") : ""),
  };
}

export function buildOrgIdMaps(
  departments: OrgDepartmentItem[],
  agents: OrgAgentItem[],
): OrgIdMaps {
  const dept = buildBijection(departments.map((d) => d.sync_id));
  const agent = buildBijection(agents.map((a) => a.sync_id));
  return {
    agentIdOf: agent.idOf,
    deptIdOf: dept.idOf,
    agentSyncOf: agent.syncOf,
    deptSyncOf: dept.syncOf,
  };
}

export interface OrgModels {
  maps: OrgIdMaps;
  departments: OrgDepartmentModel[];
  agents: OrgAgentModel[];
  /** sync_id → 原始行：拿去建表单初值、恢复选中、拼写请求体，都从这里取。 */
  agentBySync: Map<string, OrgAgentItem>;
  departmentBySync: Map<string, OrgDepartmentItem>;
}

/**
 * 行尾写成员**生效**的引擎配置名（规格 2026-11-25「组织索引」：跟随部门 / 账号默认时同样
 * 写名字）。生效结果由服务端按成员 › 部门链 › 账号默认算好；一份都解析不到就不喂——包里
 * 「宿主没喂」即不写。有适用的模型覆盖时（规格 2026-12-10）后接型号；CLI 默认（cli_model 为空）
 * 的文案由共享行按 modelSource 自己补。
 */
function effectiveEngineOf(a: OrgAgentItem): {
  name: string;
  model?: string;
  modelSource?: "provider" | "cli";
} | null {
  const name = a.effective_engine.sync_id ? a.effective_engine.name : "";
  if (!name) return null;
  const override = a.model_override_applicable ? a.engine.model_override : null;
  if (!override) return { name };
  if (override.source === "cli") {
    // 空串 = CLI 默认，「CLI 默认」文案由共享行按 modelSource 自己补。
    return {
      name,
      model: a.effective_model?.cli_model ?? "",
      modelSource: "cli",
    };
  }
  const model =
    a.effective_model?.model_name ||
    a.effective_model?.model_key ||
    override.model_key ||
    undefined;
  return model ? { name, model, modelSource: "provider" } : { name };
}

/** 把一份 GET /v1/workspace/org 响应拍成共享包认得的模型（数字 id）+ 一份原始行索引。 */
export function buildOrgModels(chart: OrgChartResponse): OrgModels {
  const maps = buildOrgIdMaps(chart.departments, chart.agents);
  const agentBySync = new Map(chart.agents.map((a) => [a.sync_id, a]));
  const departmentBySync = new Map(
    chart.departments.map((d) => [d.sync_id, d]),
  );

  const memberCountOf = new Map<string, number>();
  for (const a of chart.agents) {
    if (!a.department_sync_id) continue;
    memberCountOf.set(
      a.department_sync_id,
      (memberCountOf.get(a.department_sync_id) ?? 0) + 1,
    );
  }

  const departments: OrgDepartmentModel[] = chart.departments.map((d) => ({
    id: maps.deptIdOf(d.sync_id),
    name: d.name,
    description: d.description,
    icon: d.icon,
    accentColor: d.accent_color,
    parentId: maps.deptIdOf(d.parent_sync_id),
    leadAgentId: maps.agentIdOf(d.lead_agent_sync_id),
    leadAgentName: d.lead_agent_sync_id
      ? agentBySync.get(d.lead_agent_sync_id)?.name
      : undefined,
    sortOrder: d.sort_order,
    memberCount: memberCountOf.get(d.sync_id) ?? 0,
  }));

  const agents: OrgAgentModel[] = chart.agents.map((a) => ({
    id: maps.agentIdOf(a.sync_id),
    name: a.name,
    description: a.description,
    avatarColor: a.avatar_color,
    avatarIcon: a.avatar_icon,
    systemBadge: a.system_badge,
    departmentId: maps.deptIdOf(a.department_sync_id),
    parentAgentId: maps.agentIdOf(a.parent_agent_sync_id),
    parentAgentName: a.parent_agent_sync_id
      ? agentBySync.get(a.parent_agent_sync_id)?.name
      : undefined,
    sortOrder: a.sort_order,
    engine: effectiveEngineOf(a),
  }));

  return { maps, departments, agents, agentBySync, departmentBySync };
}

/**
 * 索引工具条的「按引擎配置」筛选：按成员**生效**的那份配置筛（跟随的也算），与行尾写的
 * 名字同一口径。只砍 rows 的可见性，不碰 buildOrgIndex 已经算好的桶/树结构。
 */
export function filterRowsByEngine(
  rows: OrgIndexRow[],
  engineSyncId: string,
  agentBySync: Map<string, OrgAgentItem>,
  maps: OrgIdMaps,
): OrgIndexRow[] {
  if (!engineSyncId) return rows;
  return rows.filter(
    (row) =>
      agentBySync.get(maps.agentSyncOf(row.agent.id))?.effective_engine
        ?.sync_id === engineSyncId,
  );
}

// ---------- prompt_json：桌面端的 string[]（按行拆分），这一侧只搬运/编辑，不建模型 ----------

/** 解不出来（空 / 非法 JSON / 不是字符串数组）时给空文本，不抛错——编辑器要能照常打开。 */
export function parsePromptJSON(json: string | undefined): string {
  if (!json) return "";
  try {
    const parsed: unknown = JSON.parse(json);
    if (!Array.isArray(parsed)) return "";
    return parsed
      .filter((line): line is string => typeof line === "string")
      .join("\n");
  } catch {
    return "";
  }
}

/** 空行过滤与桌面端 `prompt.split("\n").filter(...)` 同规则,两端存出来的形状一致。 */
export function stringifyPromptJSON(text: string): string {
  const lines = text.split("\n").filter((line) => line.trim() !== "");
  return JSON.stringify(lines);
}

// ---------- tools_json：{key,enabled}[]，与共享包 OrgAgentTool 同形 ----------

export interface OrgAgentToolLike {
  key: string;
  enabled: boolean;
}

export function parseToolsJSON(json: string | undefined): OrgAgentToolLike[] {
  if (!json) return [];
  try {
    const parsed: unknown = JSON.parse(json);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(
      (item): item is OrgAgentToolLike =>
        typeof item === "object" &&
        item !== null &&
        typeof (item as { key?: unknown }).key === "string" &&
        typeof (item as { enabled?: unknown }).enabled === "boolean",
    );
  } catch {
    return [];
  }
}

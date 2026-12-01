/**
 * 组织页「执行」栏与部门「成员默认引擎」在控制台这一侧的纯映射（规格 2026-11-25「成员与
 * 部门」）：呈现件在共享包（OrgEngineField / OrgExecConstraintField / OrgSkillGrants /
 * OrgMemberAvailability），这里只把 REST 载荷翻成它们要的视图。
 *
 * 继承链（成员 › 部门链 › 账号默认）的**生效结果**由服务端算好随组织读下行
 * （effective_engine）；这里另算的只有「跟随」那一项会落到哪份——成员自己引用了配置时，
 * 卡上要同时说清「若改为跟随，会是哪份」，服务端没有这个值。规则与服务端一致：失效的
 * 引用（配置已删）视为没设。
 */
import type {
  EngineDeviceStatusView,
  OrgEngineFollow,
  OrgEngineProfileOption,
  OrgExecConstraint,
} from "@agentre-hub/agentre-ui";

import type { DeviceFactsItem } from "@/lib/devicePrefs";
import type { DispatchDevice } from "@/lib/dispatch";
import type { EngineProvider } from "@/lib/engineCatalog";
import { deviceStatusView } from "@/lib/enginePorts";
import {
  parseSkillAuthorizations,
  type SkillAuthorization,
} from "@/lib/skillCatalog";

import type { OrgAgentItem, OrgDepartmentItem } from "./types";

/** GET /v1/engine/profiles 的一行里组织页读到的那几列。 */
export interface OrgEngineProfileItem {
  sync_id: string;
  name: string;
  /** 运行时类型（claudecode / codex / …）。 */
  type: string;
  provider_key: string;
  model_key: string;
  reasoning_effort: string;
  account_default: boolean;
  /** 直接引用它的成员数。 */
  agent_count: number;
}

export interface EngineOptions {
  options: OrgEngineProfileOption[];
  /** 引擎配置 sync_id → 共享件的数字 id（0 = 没有 / 已不在）。 */
  idOf: (syncId: string | undefined) => number;
  syncOf: (id: number) => string;
}

/**
 * 共享引擎卡按数字 id 认配置（桌面端是数据库自增 id）；这里与组织行同一种桥：每份清单
 * 各自按下标 + 1 编号，只在这一份清单里有效。
 */
export function buildEngineOptions(
  profiles: readonly OrgEngineProfileItem[],
  providers: readonly EngineProvider[],
): EngineOptions {
  const toId = new Map<string, number>();
  const toSync = new Map<number, string>();
  const options = profiles.map((p, index) => {
    const id = index + 1;
    toId.set(p.sync_id, id);
    toSync.set(id, p.sync_id);
    const provider = p.provider_key
      ? providers.find((x) => x.provider_key === p.provider_key)
      : undefined;
    const model = p.model_key
      ? provider?.models.find((m) => m.model_key === p.model_key)
      : undefined;
    return {
      id,
      name: p.name,
      runtime: p.type,
      providerName: provider?.name || undefined,
      modelName: model?.name || undefined,
      reasoningEffort: p.reasoning_effort || undefined,
      agentCount: p.agent_count,
    };
  });
  return {
    options,
    idOf: (syncId) => (syncId ? (toId.get(syncId) ?? 0) : 0),
    syncOf: (id) => (id > 0 ? (toSync.get(id) ?? "") : ""),
  };
}

function accountDefaultSyncId(
  profiles: readonly OrgEngineProfileItem[],
): string {
  return profiles.find((p) => p.account_default)?.sync_id ?? "";
}

/** 从这个部门往上走，第一个引用了存活配置的部门默认；走完（或撞上环）回落账号默认。 */
function chainFrom(
  departmentSyncId: string | undefined,
  departments: ReadonlyMap<string, OrgDepartmentItem>,
  profiles: readonly OrgEngineProfileItem[],
): string {
  const live = new Set(profiles.map((p) => p.sync_id));
  const seen = new Set<string>();
  let cursor = departmentSyncId;
  while (cursor && !seen.has(cursor)) {
    seen.add(cursor);
    const dept = departments.get(cursor);
    if (!dept) break;
    const own = dept.default_engine_profile_sync_id;
    if (own && live.has(own)) return own;
    cursor = dept.parent_sync_id;
  }
  return accountDefaultSyncId(profiles);
}

/** 成员「跟随」会落到的配置：有部门走部门链，没有部门（CEO、挂在上级成员下）走账号默认。 */
export function memberInheritedSyncId(
  agent: OrgAgentItem,
  departments: ReadonlyMap<string, OrgDepartmentItem>,
  profiles: readonly OrgEngineProfileItem[],
): string {
  return chainFrom(agent.department_sync_id, departments, profiles);
}

/** 部门「跟随」会落到的配置：跳过它自己，从上级部门开始；顶层部门走账号默认。 */
export function departmentInheritedSyncId(
  department: OrgDepartmentItem,
  departments: ReadonlyMap<string, OrgDepartmentItem>,
  profiles: readonly OrgEngineProfileItem[],
): string {
  return chainFrom(department.parent_sync_id, departments, profiles);
}

export function memberFollow(
  agent: OrgAgentItem,
  departments: ReadonlyMap<string, OrgDepartmentItem>,
): OrgEngineFollow {
  const dept = agent.department_sync_id
    ? departments.get(agent.department_sync_id)
    : undefined;
  return dept
    ? { kind: "department", name: dept.name }
    : { kind: "accountDefault" };
}

export function departmentFollow(
  department: OrgDepartmentItem,
): OrgEngineFollow {
  return department.parent_sync_id
    ? { kind: "parentDepartment" }
    : { kind: "accountDefault" };
}

const CONSTRAINT_MODES = new Set(["any", "labels", "devices"]);

/** 成员「在哪跑」：读不懂的 mode 按「任意设备」（与 dispatch.ConstraintFrom 同一口径）。 */
export function memberConstraintOf(agent: OrgAgentItem): OrgExecConstraint {
  const raw = agent.engine.exec_constraint;
  const mode = CONSTRAINT_MODES.has(raw.mode) ? raw.mode : "any";
  return {
    mode: mode as OrgExecConstraint["mode"],
    labels: mode === "labels" ? (raw.labels ?? []) : [],
    devices: mode === "devices" ? (raw.devices ?? []) : [],
  };
}

/**
 * 技能授权按「授权时的运行时」认：与生效运行时不同的那批整体失效（可一键移除），不当作
 * 新运行时上的授权——同一个包名在另一种 CLI 上不是同一件东西。没记运行时的旧授权按当前
 * 运行时算。
 */
export function memberSkillGrantsOf(
  agent: OrgAgentItem,
  runtime: string,
): { grants: SkillAuthorization[]; invalid: SkillAuthorization[] } {
  const all = parseSkillAuthorizations(agent.engine.skill_grants_json);
  const grantedFor = agent.engine.skill_grants_runtime ?? "";
  if (grantedFor && runtime && grantedFor !== runtime) {
    return { grants: [], invalid: all };
  }
  return { grants: all, invalid: [] };
}

/**
 * 强制开的授权包在哪些「能跑这名成员、且上报过技能包」的设备上没装（规格「执行」栏 2：
 * 「<设备名> 未装」）。设备装了什么取 server 持久化的最后一份上报；没上报过的设备不下结论，
 * 跑不了的设备不派过去、也不提示——与桌面端 skill_svc.missingPacks 同一判据。
 */
export function memberMissingSkillPacks({
  grants,
  runtime,
  devices,
  facts,
}: {
  grants: readonly SkillAuthorization[];
  runtime: string;
  devices: readonly DispatchDevice[];
  facts: readonly DeviceFactsItem[];
}): { packId: string; deviceNames: string[] }[] {
  const installed = new Map<string, readonly string[]>();
  for (const f of facts) {
    if (!f.reported || !f.report) continue;
    const packs = (f.report.skill_packs ?? []).find(
      (sp) => sp.runtime === runtime,
    );
    installed.set(f.fingerprint, packs?.pack_ids ?? []);
  }
  const out: { packId: string; deviceNames: string[] }[] = [];
  for (const g of grants) {
    if (!g.enabled) continue;
    const deviceNames = devices
      .filter((d) => {
        if (!d.eligible) return false;
        const packs = installed.get(d.device_fingerprint);
        return packs !== undefined && !packs.includes(g.id);
      })
      .map((d) => d.device_name);
    if (deviceNames.length > 0) out.push({ packId: g.id, deviceNames });
  }
  return out;
}

/** 派发计划（不带项目）的逐台判定 → 共享「现在能跑在」的设备视图，按派发顺序。 */
export function memberAvailabilityView(
  devices: readonly DispatchDevice[],
): EngineDeviceStatusView[] {
  return devices.map((d) => deviceStatusView(d));
}

/**
 * 组织页「执行」栏与部门「成员默认引擎」在控制台这一侧的纯映射（规格 2026-11-25「成员与
 * 部门」）：呈现件在共享包（OrgEngineField / OrgExecConstraintField / OrgSkillGrants /
 * OrgMemberAvailability），这里只把 REST 载荷翻成它们要的视图。
 *
 * 继承链（成员 › 部门链 › 账号默认）的生效结果与「跟随」会落到哪份都由服务端算好随组织读
 * 下行（effective_engine / inherited_engine）；这里只把 REST 载荷翻成呈现件要的视图。
 */
import type {
  EngineDeviceStatusView,
  OrgEngineFollow,
  OrgEngineProfileOption,
  OrgExecConstraint,
  OrgMemberModelOverride,
  OrgMemberModelProfile,
} from "@agentre-hub/agentre-ui";

import type { DeviceFactsItem } from "@/lib/devicePrefs";
import type { DispatchDevice } from "@/lib/dispatch";
import type { EngineProvider } from "@/lib/engineCatalog";
import { deviceStatusView } from "@/lib/enginePorts";
import {
  parseSkillAuthorizations,
  type SkillAuthorization,
} from "@/lib/skillCatalog";

import type {
  OrgAgentItem,
  OrgDepartmentItem,
  OrgEffectiveEngine,
} from "./types";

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
  /** 透传环境变量与单类型设置：CLI 登录来源查询 CLI 模型目录与显示配置默认模型用。 */
  env_json?: string;
  config?: { defaultPermissionMode?: string; defaultModel?: string } | null;
}

/** 生效引擎配置 → 卡下沿「模型」「力度」两行要的那几项。 */
export function memberModelProfile(
  p: OrgEngineProfileItem,
): OrgMemberModelProfile {
  return {
    name: p.name,
    runtime: p.type,
    providerKey: p.provider_key,
    modelKey: p.model_key,
    cliModel: p.config?.defaultModel ?? "",
    reasoningEffort: p.reasoning_effort,
  };
}

/** 成员存着的模型覆盖（REST 下划线字段）→ 共享件认得的形状；未设时返回 null。 */
export function memberModelOverrideOf(
  agent: OrgAgentItem,
): OrgMemberModelOverride | null {
  const m = agent.engine.model_override;
  if (!m) return null;
  return {
    source: m.source,
    providerKey: m.provider_key ?? "",
    modelKey: m.model_key ?? "",
    runtime: m.runtime ?? "",
    cliModel: m.cli_model ?? "",
  };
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

/**
 * 服务端算好的「跟随」落点 → 卡上画的那份，没有时为 null。清单里有它就带上模型与推理档；
 * 清单没读到、或还没有它时，按响应画名字与运行时。
 */
export function inheritedOption(
  engine: EngineOptions,
  inherited: OrgEffectiveEngine,
): OrgEngineProfileOption | null {
  if (!inherited.sync_id) return null;
  const listed = engine.idOf(inherited.sync_id);
  return (
    engine.options.find((o) => o.id === listed) ?? {
      id: 0,
      name: inherited.name,
      runtime: inherited.runtime,
    }
  );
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
 * 技能授权按「授权时的运行时」认：与生效运行时不一致的那批整体失效（可一键移除），不当作
 * 新运行时上的授权——同一个包名在另一种 CLI 上不是同一件东西。没记运行时的授权同样失效，
 * 不按当前运行时猜。没有生效的配置（runtime 为空）时无从比较，授权原样保留——否则界面会
 * 让人一键清掉还用得上的授权。两条都与桌面端一致。
 */
export function memberSkillGrantsOf(
  agent: OrgAgentItem,
  runtime: string,
): { grants: SkillAuthorization[]; invalid: SkillAuthorization[] } {
  const all = parseSkillAuthorizations(agent.engine.skill_grants_json);
  if (!runtime || agent.engine.skill_grants_runtime === runtime) {
    return { grants: all, invalid: [] };
  }
  return { grants: [], invalid: all };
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

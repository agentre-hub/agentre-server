/**
 * 「新对话」这一族组件共用的数据形状。
 *
 * 这些结构是 `/v1/workspace/agents` 与 `/v1/workspace/projects` 的响应形状，
 * 不是界面自己的模型——刻意保持与线上载荷同名同形，省掉一层只会漂开的映射。
 */

import type { ProjectNode } from "@/lib/projects";

/** `/v1/workspace/agents` 的一项。 */
export interface NewConvAgent {
  sync_id: string;
  name: string;
  avatar_color?: string;
  /** Agent 自己选的图标名。本站没有图标集，留着是为了别让后端字段悄悄消失。 */
  avatar_icon?: string;
  /** 直接加入的项目。缺席 = 它不属于任何项目（不是「后端没实现」，见后端注释）。 */
  project_sync_ids?: string[];
  department_name?: string;
  /**
   * 成员生效的引擎配置（成员 › 部门链 › 账号默认）；一份都没有时三个字段都是空串。
   * 在哪台设备上跑不在名单里——那是派发计划（/v1/workspace/dispatch-target）的事。
   */
  engine: { sync_id: string; name: string; runtime: string };
  /** 为真 = 成员自己没引用引擎配置，跟随部门链或账号默认。 */
  engine_follows: boolean;
  /** 成员这一层之后实际跑的模型（成员覆盖 > 引擎配置，规格 2026-12-10）；老服务端缺席。 */
  effective_model?: { provider_key?: string; model_key?: string };
  /** 派发规则（不带项目）判下来此刻有没有一台设备能跑它。 */
  runnable: boolean;
}

/** `/v1/workspace/projects` 的一项：账号项目树的一个节点。 */
export interface NewConvProject {
  sync_id: string;
  name: string;
  color?: string;
  icon?: string;
  parent_sync_id?: string;
  sort_order?: number;
  /** 项目默认设备的指纹（规格 2026-11-25「项目」）；空 / 缺席 = 没设。 */
  default_device_fingerprint?: string;
}

/** 项目面的领域模型（驼峰键）→ 上面那种线上载荷的形状：同一份树不为此再取一次。 */
export function toNewConvProjects(
  projects: readonly ProjectNode[],
): NewConvProject[] {
  return projects.map((p) => ({
    sync_id: p.syncId,
    name: p.name,
    color: p.color,
    icon: p.icon,
    parent_sync_id: p.parentSyncId,
    sort_order: p.sortOrder,
    default_device_fingerprint: p.defaultDeviceFingerprint,
  }));
}

/**
 * 能不能挑这名成员开新对话：只看有没有生效的引擎配置（规格 2026-11-25「派发 › 能否对话」）。
 * 此刻有没有设备能跑由派发结果决定，不在这里挡住挑选。
 */
export function canPickAgent(agent: NewConvAgent): boolean {
  return agent.engine.sync_id !== "";
}

/**
 * 行尾那句：能跑时写它用哪份引擎配置；跑不了时说缺的是哪一环——一份引擎配置都解析
 * 不到，还是有配置但此刻没有设备能跑（逐台原因在派发计划里）。
 */
export function targetSummary(
  agent: NewConvAgent,
  t: (key: string, opts?: Record<string, unknown>) => string,
): string {
  if (!agent.engine?.sync_id) return t("overview.noEngine");
  if (agent.runnable) {
    return t("overview.runsWithEngine", { engine: agent.engine.name });
  }
  return t("overview.noRunnableDevice");
}

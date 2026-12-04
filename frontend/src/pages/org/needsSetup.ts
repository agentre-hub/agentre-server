/**
 * 组织索引的「待配置」判据：一份生效的引擎配置都没有的成员（与桌面端同一条）。
 *
 * 有配置但此刻没有设备能跑的成员不算待配置——能不能跑只由派发决定，原因在派发计划里逐台
 * 显示。数据与「新对话」选择器同源（`/v1/workspace/agents`），原因文案复用 `targetSummary`。
 * 名单里有、组织面里没有的成员（刚删）不进表。
 */
import type { OrgIdMaps } from "./adapter";
import {
  canPickAgent,
  targetSummary,
  type NewConvAgent,
} from "@/components/session/newconv/types";

/** agentId（数字，与共享包模型同一套）→ 简短原因；有生效配置的成员不在表里。 */
export function orgNeedsSetupReasons(
  roster: readonly NewConvAgent[],
  maps: OrgIdMaps,
  t: (key: string, opts?: Record<string, unknown>) => string,
): Map<number, string> {
  const reasons = new Map<number, string>();
  for (const agent of roster) {
    if (canPickAgent(agent)) continue;
    const id = maps.agentIdOf(agent.sync_id);
    if (id <= 0) continue;
    reasons.set(id, targetSummary(agent, t));
  }
  return reasons;
}

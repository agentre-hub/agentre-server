/**
 * 组织索引的「待配置」判据：派发规则（不带项目）判下来此刻没有一台设备能跑它的成员。
 *
 * 数据与「新对话」选择器同源——都是 `/v1/workspace/agents` 的 `runnable`（服务端对每名
 * 成员跑同一个共享派发函数）；原因文案也直接复用 `targetSummary`，不另造一套。名单里有、
 * 组织面里没有的成员（刚删）不进表。
 */
import type { OrgIdMaps } from "./adapter";
import {
  targetSummary,
  type NewConvAgent,
} from "@/components/session/newconv/types";

/** agentId（数字，与共享包模型同一套）→ 简短原因；能跑的成员不在表里。 */
export function orgNeedsSetupReasons(
  roster: readonly NewConvAgent[],
  maps: OrgIdMaps,
  t: (key: string, opts?: Record<string, unknown>) => string,
): Map<number, string> {
  const reasons = new Map<number, string>();
  for (const agent of roster) {
    if (agent.runnable) continue;
    const id = maps.agentIdOf(agent.sync_id);
    if (id <= 0) continue;
    reasons.set(id, targetSummary(agent, t));
  }
  return reasons;
}

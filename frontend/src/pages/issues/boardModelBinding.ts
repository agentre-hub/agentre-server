import type { EngineProfile } from "@/lib/engineCatalog";

/** `/v1/workspace/agents` 一项里看板模型胶囊要用的那几格。 */
export interface BoardFollowAgent {
  sync_id: string;
  /** 成员生效的引擎配置；一份都没有时 sync_id 为空串。 */
  engine?: { sync_id: string };
  /** 成员这一层之后实际跑的模型（成员覆盖 > 引擎配置）；老服务端缺席。 */
  effective_model?: { provider_key?: string; model_key?: string };
}

/**
 * 看板任务表单模型胶囊「跟随 Agent」解析到的供应商 / 模型（规格 2026-12-10「看板任务」）。
 * 任务没选引擎配置、或选的正是成员生效的那份时，是成员覆盖后的模型（服务端已按共享规则叠好，
 * 覆盖的固定模型失效时已回落）；任务改用另一份引擎配置时是那份配置自己的模型（决策 4）。
 * 与桌面端看板同一口径。`undefined` = 还不知道，不能当成「没绑」。
 */
export function boardModelBinding(
  selectedProfile: EngineProfile | undefined,
  engineProfileSyncId: string,
  agent: BoardFollowAgent | undefined,
): { boundProviderKey?: string; boundModelKey?: string } {
  const memberEngine = agent?.engine?.sync_id ?? "";
  const usesMemberEngine =
    memberEngine !== "" &&
    (engineProfileSyncId === "" || engineProfileSyncId === memberEngine);
  if (usesMemberEngine && agent?.effective_model) {
    return {
      boundProviderKey: agent.effective_model.provider_key ?? "",
      boundModelKey: agent.effective_model.model_key ?? "",
    };
  }
  return {
    boundProviderKey: selectedProfile?.provider_key,
    boundModelKey: selectedProfile?.model_key,
  };
}

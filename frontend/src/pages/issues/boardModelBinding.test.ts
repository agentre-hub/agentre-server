import { describe, expect, it } from "vitest";

import type { EngineProfile } from "@/lib/engineCatalog";

import { boardModelBinding, type BoardFollowAgent } from "./boardModelBinding";

const profile = (sync_id: string, provider_key: string, model_key: string) =>
  ({ sync_id, provider_key, model_key, reasoning_effort: "" }) as EngineProfile;

const STANDARD = profile("ep-std", "p1", "m-opus");
const OTHER = profile("ep-other", "p2", "m-haiku");
const LEAD: BoardFollowAgent = {
  sync_id: "agent-1",
  engine: { sync_id: "ep-std" },
  effective_model: { provider_key: "p1", model_key: "m-sonnet" },
};

/**
 * 规格 2026-12-10「看板任务」：模型胶囊「跟随 Agent 绑定」解析到成员覆盖后的模型；决策 4：
 * 任务改用另一份引擎配置时完全按那份配置。与桌面端看板同一口径。
 */
describe("看板模型胶囊的跟随值", () => {
  it("Given 任务没选引擎配置 When 成员有覆盖 Then 写成员生效的模型", () => {
    expect(boardModelBinding(undefined, "", LEAD)).toEqual({
      boundProviderKey: "p1",
      boundModelKey: "m-sonnet",
    });
  });

  it("Given 任务选的正是成员生效的那份 Then 仍写成员覆盖后的模型", () => {
    expect(boardModelBinding(STANDARD, "ep-std", LEAD)).toEqual({
      boundProviderKey: "p1",
      boundModelKey: "m-sonnet",
    });
  });

  it("Given 任务改用另一份引擎配置 Then 写那份配置自己的模型", () => {
    expect(boardModelBinding(OTHER, "ep-other", LEAD)).toEqual({
      boundProviderKey: "p2",
      boundModelKey: "m-haiku",
    });
  });

  it("Given CLI 登录来源的成员（生效值没有供应商） Then 供应商写空串（确知没绑），不是「还不知道」", () => {
    const cli: BoardFollowAgent = {
      sync_id: "agent-2",
      engine: { sync_id: "ep-cli" },
      effective_model: {},
    };
    expect(boardModelBinding(undefined, "", cli)).toEqual({
      boundProviderKey: "",
      boundModelKey: "",
    });
  });

  it("Given 成员没有生效的引擎配置、或服务端没带生效值 Then 还不知道", () => {
    expect(
      boardModelBinding(undefined, "", {
        sync_id: "a",
        engine: { sync_id: "" },
        effective_model: {},
      }),
    ).toEqual({ boundProviderKey: undefined, boundModelKey: undefined });
    expect(
      boardModelBinding(undefined, "", {
        sync_id: "a",
        engine: { sync_id: "ep-std" },
      }),
    ).toEqual({ boundProviderKey: undefined, boundModelKey: undefined });
    expect(boardModelBinding(STANDARD, "ep-std", undefined)).toEqual({
      boundProviderKey: "p1",
      boundModelKey: "m-opus",
    });
  });
});

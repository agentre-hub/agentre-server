import { describe, expect, it } from "vitest";

import {
  buildEngineOptions,
  departmentFollow,
  departmentInheritedSyncId,
  memberAvailabilityView,
  memberConstraintOf,
  memberFollow,
  memberInheritedSyncId,
  memberMissingSkillPacks,
  memberSkillGrantsOf,
  type OrgEngineProfileItem,
} from "@/pages/org/engine";
import type { OrgAgentItem, OrgDepartmentItem } from "@/pages/org/types";
import type { DispatchDevice } from "@/lib/dispatch";
import type { EngineProvider } from "@/lib/engineCatalog";

/**
 * 组织页「执行」栏在控制台这一侧的纯映射：引擎配置清单 → 共享引擎卡的选项（数字 id 与
 * sync_id 互为映射）、「跟随」会落到哪份（部门链 › 账号默认）、在哪跑约束与技能授权从
 * Agent 的 engine 对象读出、派发判定 → 共享「现在能跑在」的设备视图。
 */

function profile(over: Partial<OrgEngineProfileItem>): OrgEngineProfileItem {
  return {
    sync_id: "p-1",
    name: "Claude",
    type: "claudecode",
    provider_key: "",
    model_key: "",
    reasoning_effort: "",
    account_default: false,
    agent_count: 0,
    ...over,
  };
}

function dept(over: Partial<OrgDepartmentItem>): OrgDepartmentItem {
  return { sync_id: "d-1", name: "Dept", sort_order: 0, ...over };
}

function agent(over: Partial<OrgAgentItem>): OrgAgentItem {
  return {
    sync_id: "a-1",
    name: "Alice",
    sort_order: 0,
    engine: { exec_constraint: { mode: "any" } },
    effective_engine: { sync_id: "", name: "", runtime: "" },
    engine_follows: true,
    ...over,
  };
}

const providers: EngineProvider[] = [
  {
    provider_key: "prov-1",
    name: "Anthropic",
    type: "anthropic",
    default_model_key: "m-1",
    enabled: true,
    models: [{ model_key: "m-1", name: "Sonnet", enabled: true }],
  },
];

describe("buildEngineOptions", () => {
  it("Given profiles and providers, When built, Then each profile becomes a numbered option carrying runtime, provider, model, effort and member count, and ids map back to sync ids", () => {
    const built = buildEngineOptions(
      [
        profile({ sync_id: "p-a", name: "Native" }),
        profile({
          sync_id: "p-b",
          name: "Via API",
          provider_key: "prov-1",
          model_key: "m-1",
          reasoning_effort: "high",
          agent_count: 3,
        }),
      ],
      providers,
    );
    expect(built.options).toEqual([
      {
        id: 1,
        name: "Native",
        runtime: "claudecode",
        providerName: undefined,
        modelName: undefined,
        reasoningEffort: undefined,
        agentCount: 0,
      },
      {
        id: 2,
        name: "Via API",
        runtime: "claudecode",
        providerName: "Anthropic",
        modelName: "Sonnet",
        reasoningEffort: "high",
        agentCount: 3,
      },
    ]);
    expect(built.idOf("p-b")).toBe(2);
    expect(built.syncOf(1)).toBe("p-a");
    expect(built.idOf("gone")).toBe(0);
    expect(built.idOf(undefined)).toBe(0);
    expect(built.syncOf(0)).toBe("");
  });
});

describe("inheritance chain", () => {
  const profiles = [
    profile({ sync_id: "p-default", account_default: true }),
    profile({ sync_id: "p-eng" }),
  ];
  const departments = new Map(
    [
      dept({ sync_id: "d-root", default_engine_profile_sync_id: "p-eng" }),
      dept({ sync_id: "d-child", parent_sync_id: "d-root" }),
      dept({
        sync_id: "d-stale",
        default_engine_profile_sync_id: "p-deleted",
      }),
    ].map((d) => [d.sync_id, d]),
  );

  it("Given a member in a child department, When resolving what following lands on, Then it walks up to the first department with a default", () => {
    expect(
      memberInheritedSyncId(
        agent({ department_sync_id: "d-child" }),
        departments,
        profiles,
      ),
    ).toBe("p-eng");
  });

  it("Given a department default that points at a deleted profile, When resolving, Then the dead reference counts as unset and the account default wins", () => {
    expect(
      memberInheritedSyncId(
        agent({ department_sync_id: "d-stale" }),
        departments,
        profiles,
      ),
    ).toBe("p-default");
  });

  it("Given a member without a department (reports to another member), When resolving, Then it follows the account default", () => {
    expect(
      memberInheritedSyncId(
        agent({ parent_agent_sync_id: "a-boss" }),
        departments,
        profiles,
      ),
    ).toBe("p-default");
    expect(memberFollow(agent({}), departments)).toEqual({
      kind: "accountDefault",
    });
  });

  it("Given a department, When resolving its inherited default, Then its own default is skipped and the parent chain decides", () => {
    expect(
      departmentInheritedSyncId(
        dept({
          sync_id: "d-child",
          parent_sync_id: "d-root",
          default_engine_profile_sync_id: "p-default",
        }),
        departments,
        profiles,
      ),
    ).toBe("p-eng");
    expect(
      departmentInheritedSyncId(
        dept({ sync_id: "d-root", default_engine_profile_sync_id: "p-eng" }),
        departments,
        profiles,
      ),
    ).toBe("p-default");
    expect(departmentFollow(dept({ parent_sync_id: "d-root" }))).toEqual({
      kind: "parentDepartment",
    });
    expect(departmentFollow(dept({}))).toEqual({ kind: "accountDefault" });
  });

  it("Given a department parent cycle, When resolving, Then it stops instead of looping and falls back to the account default", () => {
    const cyclic = new Map(
      [
        dept({ sync_id: "x", parent_sync_id: "y" }),
        dept({ sync_id: "y", parent_sync_id: "x" }),
      ].map((d) => [d.sync_id, d]),
    );
    expect(
      memberInheritedSyncId(
        agent({ department_sync_id: "x" }),
        cyclic,
        profiles,
      ),
    ).toBe("p-default");
  });

  it("Given a member in a department, When building its follow label, Then it names the department", () => {
    expect(
      memberFollow(agent({ department_sync_id: "d-child" }), departments),
    ).toEqual({ kind: "department", name: "Dept" });
  });
});

describe("memberConstraintOf", () => {
  it("Given no engine object, When read, Then the constraint is any device", () => {
    expect(memberConstraintOf(agent({}))).toEqual({
      mode: "any",
      labels: [],
      devices: [],
    });
  });

  it("Given a labels constraint, When read, Then mode and labels come through and devices stay empty", () => {
    expect(
      memberConstraintOf(
        agent({
          engine: { exec_constraint: { mode: "labels", labels: ["gpu"] } },
        }),
      ),
    ).toEqual({ mode: "labels", labels: ["gpu"], devices: [] });
  });

  it("Given an unknown mode from a newer writer, When read, Then it degrades to any rather than inventing a mode", () => {
    expect(
      memberConstraintOf(
        agent({ engine: { exec_constraint: { mode: "weird" } } }),
      ).mode,
    ).toBe("any");
  });
});

describe("memberSkillGrantsOf", () => {
  it("Given grants made for the current runtime, When read, Then they are live grants and nothing is invalid", () => {
    expect(
      memberSkillGrantsOf(
        agent({
          engine: {
            exec_constraint: { mode: "any" },
            skill_grants_runtime: "claudecode",
            skill_grants_json: '[{"id":"pk@1","enabled":true}]',
          },
        }),
        "claudecode",
      ),
    ).toEqual({ grants: [{ id: "pk@1", enabled: true }], invalid: [] });
  });

  it("Given grants made for another runtime, When read for the new runtime, Then they are all invalid and none are live", () => {
    expect(
      memberSkillGrantsOf(
        agent({
          engine: {
            exec_constraint: { mode: "any" },
            skill_grants_runtime: "codex",
            skill_grants_json: '[{"id":"pk@1","enabled":false}]',
          },
        }),
        "claudecode",
      ),
    ).toEqual({ grants: [], invalid: [{ id: "pk@1", enabled: false }] });
  });

  it("Given malformed grant JSON, When read, Then it is treated as no grants", () => {
    expect(
      memberSkillGrantsOf(
        agent({
          engine: {
            exec_constraint: { mode: "any" },
            skill_grants_json: "not json",
          },
        }),
        "claudecode",
      ),
    ).toEqual({ grants: [], invalid: [] });
  });
});

describe("memberAvailabilityView", () => {
  it("Given dispatch devices, When mapped, Then eligible rows carry no reason and blocked rows carry the reason fields", () => {
    expect(
      memberAvailabilityView([
        {
          device_id: 1,
          device_fingerprint: "fp-a",
          device_name: "box",
          kind: "agentred",
          eligible: true,
          chosen: true,
          reason: {
            code: "",
            last_seen: 0,
            runtime: "",
            labels: [],
            project: "",
            provider: "",
            engine: "",
          },
        },
        {
          device_id: 2,
          device_fingerprint: "fp-b",
          device_name: "mac",
          kind: "desktop",
          eligible: false,
          chosen: false,
          reason: {
            code: "missing_labels",
            last_seen: 5,
            runtime: "",
            labels: ["gpu"],
            project: "",
            provider: "",
            engine: "",
          },
        },
      ]),
    ).toEqual([
      {
        fingerprint: "fp-a",
        name: "box",
        kind: "agentred",
        version: undefined,
        eligible: true,
        reason: undefined,
      },
      {
        fingerprint: "fp-b",
        name: "mac",
        kind: "desktop",
        version: undefined,
        eligible: false,
        reason: {
          code: "missing_labels",
          lastSeen: 5,
          runtime: "",
          labels: ["gpu"],
          project: "",
          provider: "",
          engine: "",
        },
      },
    ]);
  });
});

describe("memberMissingSkillPacks", () => {
  const dev = (
    fp: string,
    name: string,
    eligible: boolean,
  ): DispatchDevice => ({
    device_id: 0,
    device_fingerprint: fp,
    device_name: name,
    kind: "agentred",
    eligible,
    chosen: false,
    reason: {
      code: "",
      last_seen: 0,
      runtime: "",
      labels: [],
      project: "",
      provider: "",
      engine: "",
    },
  });
  const facts = (
    fp: string,
    packs: { runtime: string; pack_ids: string[] }[] | null,
  ) => ({
    device_id: 0,
    fingerprint: fp,
    name: fp,
    kind: "agentred",
    reported: packs !== null,
    reported_at: packs === null ? 0 : 1,
    report:
      packs === null
        ? null
        : ({ skill_packs: packs } as unknown as NonNullable<
            Parameters<
              typeof memberMissingSkillPacks
            >[0]["facts"][number]["report"]
          >),
  });

  it("Given a forced-on pack that one runnable device reports without it, When computed, Then that device is named for the pack", () => {
    expect(
      memberMissingSkillPacks({
        grants: [
          { id: "superpowers", enabled: true },
          { id: "docs", enabled: false },
        ],
        runtime: "claudecode",
        devices: [dev("fp-a", "build-a", true), dev("fp-b", "build-b", true)],
        facts: [
          facts("fp-a", [{ runtime: "claudecode", pack_ids: ["superpowers"] }]),
          facts("fp-b", [{ runtime: "codex", pack_ids: ["superpowers"] }]),
        ],
      }),
    ).toEqual([{ packId: "superpowers", deviceNames: ["build-b"] }]);
  });

  it("Given devices that cannot run the member or never reported, When computed, Then no conclusion is drawn about them", () => {
    expect(
      memberMissingSkillPacks({
        grants: [{ id: "superpowers", enabled: true }],
        runtime: "claudecode",
        devices: [
          dev("fp-a", "offline-box", false),
          dev("fp-b", "fresh", true),
        ],
        facts: [facts("fp-a", []), facts("fp-b", null)],
      }),
    ).toEqual([]);
  });
});

import { describe, expect, it } from "vitest";

import {
  buildOrgModels,
  filterRowsByEngine,
  parsePromptJSON,
  parseToolsJSON,
  stringifyPromptJSON,
} from "@/pages/org/adapter";
import type {
  OrgAgentItem,
  OrgChartResponse,
  OrgDepartmentItem,
} from "@/pages/org/types";

/**
 * 共享包 `buildOrgIndex` / `OrgAgentRow` / `OrgPlacementField` 等呈现件全部按
 * **数字 id**（0 = 无）设计（`agentre-ui/src/org/types.ts`）：那是桌面端 Wails 行的
 * 真实数据库自增 id。server 这一侧的组织行只有账号级同步标识 `sync_id`（字符串）——
 * 两者从结构上就不兼容,这里是唯一的桥。
 *
 * 桥必须满足：同一份响应快照里，id 与 sync_id 互为唯一映射；`""` 与 `0` 同义
 * （对应「不属于任何部门 / 没有上级」）；两份不同的响应各自映射，互不污染。
 */
function dept(partial: Partial<OrgDepartmentItem>): OrgDepartmentItem {
  return {
    sync_id: "dept-1",
    name: "Dept",
    sort_order: 0,
    ...partial,
  };
}

function agent(partial: Partial<OrgAgentItem>): OrgAgentItem {
  return {
    sync_id: "agent-1",
    name: "Agent",
    sort_order: 0,
    engine: null,
    effective_engine: { sync_id: "", name: "", runtime: "" },
    engine_follows: true,
    ...partial,
  };
}

describe("buildOrgModels", () => {
  it("Given a chart response, When built, Then every agent/department gets a stable positive numeric id and the reverse map recovers the original sync_id", () => {
    const chart: OrgChartResponse = {
      departments: [dept({ sync_id: "dept-a", name: "A" })],
      agents: [
        agent({
          sync_id: "agent-a",
          name: "Alice",
          department_sync_id: "dept-a",
        }),
      ],
    };
    const built = buildOrgModels(chart);

    const deptModel = built.departments[0];
    const agentModel = built.agents[0];
    expect(deptModel.id).toBeGreaterThan(0);
    expect(agentModel.id).toBeGreaterThan(0);
    expect(agentModel.departmentId).toBe(deptModel.id);
    expect(built.maps.deptSyncOf(deptModel.id)).toBe("dept-a");
    expect(built.maps.agentSyncOf(agentModel.id)).toBe("agent-a");
  });

  it("Given an empty department_sync_id / parent_agent_sync_id, When built, Then it maps to 0 (root / no manager) not a real id", () => {
    const chart: OrgChartResponse = {
      departments: [],
      agents: [
        agent({
          sync_id: "agent-a",
          department_sync_id: "",
          parent_agent_sync_id: "",
        }),
      ],
    };
    const built = buildOrgModels(chart);
    expect(built.agents[0].departmentId).toBe(0);
    expect(built.agents[0].parentAgentId).toBe(0);
    expect(built.maps.deptSyncOf(0)).toBe("");
    expect(built.maps.agentSyncOf(0)).toBe("");
  });

  it("Given a department with no agents, When built, Then it still appears in the model (empty departments are never dropped by the adapter)", () => {
    const chart: OrgChartResponse = {
      departments: [dept({ sync_id: "dept-empty", name: "Empty" })],
      agents: [],
    };
    const built = buildOrgModels(chart);
    expect(built.departments).toHaveLength(1);
    expect(built.departments[0].memberCount).toBe(0);
  });

  it("Given two agents in the same department, When built, Then the department's memberCount reflects both", () => {
    const chart: OrgChartResponse = {
      departments: [dept({ sync_id: "dept-a" })],
      agents: [
        agent({ sync_id: "agent-a", department_sync_id: "dept-a" }),
        agent({ sync_id: "agent-b", department_sync_id: "dept-a" }),
      ],
    };
    const built = buildOrgModels(chart);
    expect(built.departments[0].memberCount).toBe(2);
  });

  it("Given two independently built snapshots, When the same sync_id appears in both, Then their numeric ids need not match (each snapshot owns its own mapping)", () => {
    const chartA: OrgChartResponse = {
      departments: [],
      agents: [agent({ sync_id: "x" }), agent({ sync_id: "agent-a" })],
    };
    const chartB: OrgChartResponse = {
      departments: [],
      agents: [agent({ sync_id: "agent-a" })],
    };
    const builtA = buildOrgModels(chartA);
    const builtB = buildOrgModels(chartB);
    // 两份快照各自独立：不要求跨快照 id 稳定，只要求快照内部自洽（上面几条已覆盖）。
    expect(builtA.maps.agentSyncOf(builtA.agents[1].id)).toBe("agent-a");
    expect(builtB.maps.agentSyncOf(builtB.agents[0].id)).toBe("agent-a");
  });

  it("Given raw items, When looked up by sync_id, Then the raw OrgAgentItem/OrgDepartmentItem (with the engine object) is recoverable for form submission", () => {
    const chart: OrgChartResponse = {
      departments: [dept({ sync_id: "dept-a" })],
      agents: [
        agent({
          sync_id: "agent-a",
          engine: {
            engine_profile_sync_id: "p-1",
            exec_constraint: { mode: "any" },
          },
        }),
      ],
    };
    const built = buildOrgModels(chart);
    expect(
      built.agentBySync.get("agent-a")?.engine?.engine_profile_sync_id,
    ).toBe("p-1");
    expect(built.departmentBySync.get("dept-a")?.sync_id).toBe("dept-a");
  });
});

/**
 * 索引行尾写成员**生效**的引擎配置名（规格 2026-11-25「组织索引」：跟随时同样显示名字）。
 * 包只画 `OrgAgentModel.engine`，不判定；解析不到任何一份时不喂，行尾不写。
 */
describe("buildOrgModels：行尾写生效的引擎配置名", () => {
  it("Given a member following its department, When built, Then the tail still names the effective profile", () => {
    const built = buildOrgModels({
      departments: [],
      agents: [
        agent({
          engine_follows: true,
          effective_engine: {
            sync_id: "p-1",
            name: "Claude work",
            runtime: "claudecode",
          },
        }),
      ],
    });
    expect(built.agents[0].engine).toEqual({ name: "Claude work" });
  });

  it("Given no profile resolves at all, When built, Then no tail is fed", () => {
    const built = buildOrgModels({ departments: [], agents: [agent({})] });
    expect(built.agents[0].engine).toBeNull();
  });

  it("Given a payload without effective_engine (older server), When built, Then no tail is fed instead of throwing", () => {
    const withoutKey = { sync_id: "agent-1", name: "Agent", sort_order: 0 };
    const built = buildOrgModels({
      departments: [],
      agents: [withoutKey as unknown as OrgAgentItem],
    });
    expect(built.agents[0].engine).toBeNull();
  });
});

describe("filterRowsByEngine", () => {
  const chart: OrgChartResponse = {
    departments: [],
    agents: [
      agent({
        sync_id: "agent-a",
        effective_engine: { sync_id: "p-1", name: "A", runtime: "codex" },
      }),
      agent({ sync_id: "agent-b" }),
    ],
  };
  const built = buildOrgModels(chart);
  const rows = built.agents.map((a) => ({ agent: a })) as never;

  it("Given no engine filter, When filtering, Then every row passes through unchanged", () => {
    expect(
      filterRowsByEngine(rows, "", built.agentBySync, built.maps),
    ).toHaveLength(2);
  });

  it("Given an engine profile sync id, When filtering, Then only members whose effective profile is it pass", () => {
    const kept = filterRowsByEngine(
      rows,
      "p-1",
      built.agentBySync,
      built.maps,
    ) as unknown as { agent: { name: string } }[];
    expect(kept.map((r) => r.agent.name)).toEqual(["Agent"]);
    expect(kept).toHaveLength(1);
    expect(
      filterRowsByEngine(rows, "p-2", built.agentBySync, built.maps),
    ).toHaveLength(0);
  });
});

describe("prompt JSON round-trip", () => {
  it("Given the desktop's string[] prompt_json shape, When parsed, Then it joins into editable multi-line text, and stringifying it back reproduces an equivalent array", () => {
    const json = JSON.stringify(["line one", "line two"]);
    expect(parsePromptJSON(json)).toBe("line one\nline two");
    expect(JSON.parse(stringifyPromptJSON("line one\nline two"))).toEqual([
      "line one",
      "line two",
    ]);
  });

  it("Given an empty/undefined prompt_json, When parsed, Then it yields empty text without throwing", () => {
    expect(parsePromptJSON(undefined)).toBe("");
    expect(parsePromptJSON("")).toBe("");
    expect(parsePromptJSON("not json")).toBe("");
  });

  it("Given blank lines in the edited text, When stringified, Then blank lines are dropped (matching desktop's own filter)", () => {
    expect(JSON.parse(stringifyPromptJSON("a\n\nb\n"))).toEqual(["a", "b"]);
  });
});

describe("tools JSON round-trip", () => {
  it("Given the desktop's {key,enabled}[] tools_json shape, When parsed, Then it yields an OrgAgentTool[] usable by the shared OrgToolList", () => {
    const json = JSON.stringify([{ key: "org", enabled: true }]);
    expect(parseToolsJSON(json)).toEqual([{ key: "org", enabled: true }]);
  });

  it("Given empty/malformed tools_json, When parsed, Then it yields an empty list rather than throwing", () => {
    expect(parseToolsJSON(undefined)).toEqual([]);
    expect(parseToolsJSON("{not json")).toEqual([]);
  });
});

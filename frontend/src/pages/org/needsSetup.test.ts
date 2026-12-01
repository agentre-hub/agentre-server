import { describe, expect, it } from "vitest";

import {
  targetSummary,
  type NewConvAgent,
} from "@/components/session/newconv/types";

import { buildOrgIdMaps } from "./adapter";
import { orgNeedsSetupReasons } from "./needsSetup";

const t = (key: string, opts?: Record<string, unknown>) =>
  opts ? `t:${key}:${JSON.stringify(opts)}` : `t:${key}`;

function rosterAgent(
  sync_id: string,
  runnable: boolean,
  engineName = "",
): NewConvAgent {
  return {
    sync_id,
    name: sync_id,
    engine: {
      sync_id: engineName ? `p-${engineName}` : "",
      name: engineName,
      runtime: engineName ? "claudecode" : "",
    },
    engine_follows: true,
    runnable,
  };
}

function orgRow(sync_id: string) {
  return {
    sync_id,
    name: sync_id,
    sort_order: 0,
    engine: { exec_constraint: { mode: "any" } },
    effective_engine: { sync_id: "", name: "", runtime: "" },
    engine_follows: true,
  };
}

describe("targetSummary", () => {
  it("Given a runnable agent, When summarised, Then it names the effective engine profile", () => {
    expect(targetSummary(rosterAgent("a", true, "Claude"), t)).toBe(
      't:overview.runsWithEngine:{"engine":"Claude"}',
    );
  });

  it("Given an agent with no engine profile at all, When summarised, Then it says so", () => {
    expect(targetSummary(rosterAgent("a", false), t)).toBe(
      "t:overview.noEngine",
    );
  });

  it("Given an agent with a profile but no device that can run it, When summarised, Then it says there is no runnable device", () => {
    expect(targetSummary(rosterAgent("a", false, "Claude"), t)).toBe(
      "t:overview.noRunnableDevice",
    );
  });
});

describe("orgNeedsSetupReasons", () => {
  const roster = [
    rosterAgent("ok", true, "Claude"),
    rosterAgent("stuck", false, "Claude"),
    rosterAgent("bare", false),
    // 名单里有、组织面里没有（刚删）：不进表，组织索引上没有它的行。
    rosterAgent("gone", false),
  ];
  const maps = buildOrgIdMaps(
    [],
    [orgRow("ok"), orgRow("stuck"), orgRow("bare")],
  );

  it("Given the roster, When building reasons, Then only members that cannot run right now are listed, keyed by the org numeric id", () => {
    const reasons = orgNeedsSetupReasons(roster, maps, t);
    expect([...reasons.keys()].sort()).toEqual(
      [maps.agentIdOf("stuck"), maps.agentIdOf("bare")].sort(),
    );
    expect(reasons.get(maps.agentIdOf("stuck"))).toBe(
      "t:overview.noRunnableDevice",
    );
    expect(reasons.get(maps.agentIdOf("bare"))).toBe("t:overview.noEngine");
  });

  it("Given everyone can run, When building reasons, Then the map is empty", () => {
    expect(orgNeedsSetupReasons([roster[0]], maps, t).size).toBe(0);
  });
});

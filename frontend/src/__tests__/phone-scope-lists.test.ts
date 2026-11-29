import { describe, expect, it } from "vitest";

import {
  buildScopeAgentGroups,
  phoneScopeOf,
} from "@/pages/chat/phoneScopeLists";

describe("phoneScopeOf", () => {
  // 手机范围弹层项目档末尾摆「随手对话」（2026-11-19），选中即换到这一档，
  // 不再落回「全部」（那是清单还没摆这一行时的兜底）。
  it("共享包的「随手对话」选中值换到随手对话这一档", () => {
    expect(phoneScopeOf({ kind: "unassignedProject" })).toEqual({
      kind: "unassigned",
    });
  });
});

describe("buildScopeAgentGroups", () => {
  // 在线点 = 派发规则（不带项目）此刻有没有设备能跑它（名单端点的 runnable）。名单里已经
  // 没有「落在哪台机器」这一维——那是派发计划的事，所以不写机器名。
  it("在线点取 runnable，不再写机器名", () => {
    const groups = buildScopeAgentGroups(
      [
        {
          sync_id: "a",
          name: "A",
          department_name: "研发",
          runnable: true,
        },
        { sync_id: "b", name: "B", department_name: "研发", runnable: false },
      ],
      null,
      "无部门",
    );
    expect(groups).toHaveLength(1);
    expect(
      groups[0].agents.map((a) => [a.id, a.online, a.machineName]),
    ).toEqual([
      ["a", true, undefined],
      ["b", false, undefined],
    ]);
  });
});

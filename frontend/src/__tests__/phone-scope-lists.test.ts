import { describe, expect, it } from "vitest";

import i18n from "@/i18n";
import type { DeviceItem } from "@/lib/devices";
import {
  buildScopeAgentGroups,
  buildScopeMachines,
  machineScopeLabel,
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

/**
 * 同名设备（规格 2026-11-30）：手机范围弹层的机器行程与页头标题用同一句话 ——
 * 名字是账号名，后缀来自整份设备名单。
 */
function scopedDevice(over: Partial<DeviceItem> = {}): DeviceItem {
  return {
    id: 1,
    name: "build-box",
    display_name: "",
    kind: "agentred",
    platform: "linux",
    version: "1.0.0",
    fingerprint: "sha256:aaaaaa1111",
    last_seen_at: 1,
    status: 1,
    online: true,
    is_this_device: false,
    protocol_mismatch: false,
    daemon_commit: "",
    daemon_build_known: false,
    ...over,
  };
}

const uiT = i18n.getFixedT("en", "agentreUi");

describe("buildScopeMachines 的同名设备", () => {
  it("Given two same-name agentreds, When the scope list is built, Then each name carries the kind and fingerprint", () => {
    const devices = [
      scopedDevice({ id: 1, fingerprint: "sha256:aaaaaa1111" }),
      scopedDevice({ id: 2, fingerprint: "sha256:bbbbbb2222" }),
    ];
    expect(buildScopeMachines(devices, null, uiT).map((m) => m.name)).toEqual([
      "build-box (agentred · aaaaaa)",
      "build-box (agentred · bbbbbb)",
    ]);
    expect(machineScopeLabel(devices, 2, uiT)).toBe(
      "build-box (agentred · bbbbbb)",
    );
  });

  it("Given one machine with a unique name, When the scope list is built, Then the name has no suffix", () => {
    const devices = [scopedDevice({ display_name: "办公室的 Mac" })];
    expect(buildScopeMachines(devices, null, uiT)[0].name).toBe("办公室的 Mac");
    expect(machineScopeLabel(devices, 1, uiT)).toBe("办公室的 Mac");
  });
});

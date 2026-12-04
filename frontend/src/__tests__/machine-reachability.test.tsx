import { renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import type { DeviceItem } from "@/lib/devices";
import { useMachineReachability } from "@/pages/chat/useMachineReachability";

/**
 * 同名设备（规格 2026-11-30）：机器轴的组头与导入用的机器清单都取这一份。
 * 标签按**整份**能跑会话的设备算，所以收了范围（machineScope）之后名字不会变。
 */

function device(over: Partial<DeviceItem> = {}): DeviceItem {
  return {
    id: 1,
    name: "build-box",
    display_name: "",
    kind: "desktop",
    platform: "darwin",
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

function reach(devices: DeviceItem[], machineScope: number | null = null) {
  return renderHook(() =>
    useMachineReachability({
      devices,
      axis: "project",
      machineScope,
      keyword: "",
      filter: "all",
    }),
  ).result.current;
}

describe("useMachineReachability 的机器标签", () => {
  it("Given two same-name machines of different kinds, When the machine list is built, Then each carries the account name, kind, fingerprint and label", () => {
    const machines = reach([
      device({ id: 1, kind: "desktop", display_name: "办公室" }),
      device({
        id: 2,
        kind: "agentred",
        display_name: "办公室",
        fingerprint: "sha256:bbbbbb2222",
      }),
    ]).machines;
    // 标签里那几格怎么算归共享包，这里只确认机器行带出了身份与标签。
    expect(machines).toMatchObject([
      {
        deviceId: 1,
        name: "办公室",
        online: true,
        kind: "desktop",
        fingerprint: "sha256:aaaaaa1111",
      },
      {
        deviceId: 2,
        name: "办公室",
        online: true,
        kind: "agentred",
        fingerprint: "sha256:bbbbbb2222",
      },
    ]);
    for (const machine of machines) {
      expect(machine.label?.name).toBeTruthy();
    }
  });

  it("Given the scope is narrowed to one machine, When the label is looked up by device, Then it keeps the suffix from the whole list", () => {
    const all = [
      device({ id: 1, kind: "agentred", fingerprint: "sha256:aaaaaa1111" }),
      device({ id: 2, kind: "agentred", fingerprint: "sha256:bbbbbb2222" }),
    ];
    const machines = reach(all, 2).machines;
    expect(machines).toHaveLength(1);
    expect(machines[0].label).toEqual({
      name: "build-box",
      kind: "agentred",
      fingerprint: "bbbbbb",
    });
  });
});

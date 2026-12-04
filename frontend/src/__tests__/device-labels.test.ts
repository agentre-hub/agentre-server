import { describe, expect, it } from "vitest";

import { deviceLabelLookup } from "@/lib/devices";
import type { DeviceItem } from "@/lib/devices";

/**
 * 控制台自己算标签时只走这一个入口（规格 2026-11-30「同名设备」）：
 * 名称是账号名（备注名优先），后缀来自**整份**名单 —— 收窄名单不改变名字。
 *
 * 同名分组、加哪种后缀这套算法归共享包（packages/agentre-ui/src/device/device-label），
 * 这里只守宿主这一层包装自己的规则：备注名优先、按 id / 指纹查得到。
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

describe("deviceLabelLookup", () => {
  it("Given one desktop, When labelled, Then the name has no suffix", () => {
    const labels = deviceLabelLookup([device()]);
    expect(labels.byId(1)).toEqual({
      name: "build-box",
      kind: "",
      fingerprint: "",
    });
  });

  it("Given a device the user renamed, When labelled, Then the account name is used", () => {
    const labels = deviceLabelLookup([
      device({ display_name: " 办公室的 Mac " }),
      device({
        id: 2,
        kind: "agentred",
        display_name: "办公室的 Mac",
        fingerprint: "sha256:bbbbbb2222",
      }),
    ]);
    expect(labels.byId(1)).toEqual({
      name: "办公室的 Mac",
      kind: "desktop",
      fingerprint: "",
    });
  });

  it("Given two same-name cli sign-ins, When labelled, Then they only get the fingerprint part", () => {
    const labels = deviceLabelLookup([
      device({ id: 1, kind: "cli", fingerprint: "sha256:cccccc3333" }),
      device({ id: 2, kind: "cli", fingerprint: "sha256:dddddd4444" }),
    ]);
    expect(labels.byId(1)).toEqual({
      name: "build-box",
      kind: "",
      fingerprint: "cccccc",
    });
    expect(labels.byId(2)).toEqual({
      name: "build-box",
      kind: "",
      fingerprint: "dddddd",
    });
  });

  it("Given a device id that is not in the list, When looked up, Then there is no label", () => {
    const labels = deviceLabelLookup([device()]);
    expect(labels.byId(99)).toBeUndefined();
    expect(labels.byFingerprint("sha256:unknown")).toBeUndefined();
  });
});

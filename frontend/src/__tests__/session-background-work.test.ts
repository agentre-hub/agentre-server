import { describe, expect, it } from "vitest";

import { mirrorRowToSummary } from "@/components/session/sessionMirror";
import type { DeviceItem } from "@/lib/devices";
import { toMachineRow, toMirrorRow } from "@/pages/chat/chatRows";

// 「AI 还在后台干活」从两条来路进到列表行与详情头部：账号里的镜像、机器自己报的清单。
// 只剩后台命令时不算。
describe("后台工作进到行与摘要", () => {
  const t = (key: string) => key;
  const mirrored = {
    conversation_id: "42",
    peer_fingerprint: "fp",
    device_fingerprint: "fp",
  };

  it("镜像行", () => {
    expect(
      toMirrorRow({ ...mirrored, bg_running: true }, new Map(), t).bgRunning,
    ).toBe(true);
    expect(toMirrorRow(mirrored, new Map(), t).bgRunning).toBeFalsy();
    expect(
      mirrorRowToSummary({ ...mirrored, bg_running: true }).backgroundWork
        ?.agents,
    ).toBe(1);
    expect(mirrorRowToSummary(mirrored).backgroundWork).toBeUndefined();
  });

  it.each([
    [{ agents: 1, commands: 0 }, true],
    [{ agents: 0, commands: 1 }, false],
    [undefined, false],
  ])("机器清单里的 %o → %s", (backgroundWork, want) => {
    const row = toMachineRow(
      { id: 1, fingerprint: "fp" } as DeviceItem,
      {
        conversationId: "42",
        lifecycleState: "idle",
        latestSeq: 1,
        backgroundWork,
      },
      t,
    );
    expect(row.bgRunning).toBe(want);
  });
});

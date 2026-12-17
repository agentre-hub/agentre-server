/**
 * 审阅排队监听的中继寻址：有 deviceFingerprint 时走 machineTarget，缺失时回落 conversationTarget。
 */
import { beforeEach, describe, expect, it, vi } from "vitest";

import { conversationTarget, machineTarget } from "@/lib/relayTarget";
import {
  getTrackedQueuedIds,
  resetTrackedQueuedSteers,
  trackQueuedSteer,
} from "@/lib/reviewQueued";

const acquiredTargets: string[] = [];
vi.mock("@/lib/relayClientPool", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/relayClientPool")>();
  return {
    ...actual,
    acquireRelayClient: async (target: string) => {
      acquiredTargets.push(target);
      return {
        client: {},
        ticket: {},
        release: () => {},
      };
    },
  };
});

describe("reviewQueued 中继目标寻址", () => {
  beforeEach(() => {
    sessionStorage.clear();
    resetTrackedQueuedSteers();
    acquiredTargets.length = 0;
  });

  it("传入 deviceFingerprint 时经 machineTarget 挂监听，缺失时回落 conversationTarget", () => {
    trackQueuedSteer("conv-unsaved-5", "q-1", "fp-desktop-1");
    trackQueuedSteer("conv-saved-9", "q-2");

    expect(acquiredTargets).toEqual([
      machineTarget("fp-desktop-1"),
      conversationTarget("conv-saved-9"),
    ]);
  });

  it("经 sessionStorage 恢复后仍按原 deviceFingerprint 挂 machineTarget", () => {
    trackQueuedSteer("conv-unsaved-5", "q-1", "fp-desktop-1");
    const savedEntries: [string, string][] = [];
    for (let i = 0; i < sessionStorage.length; i++) {
      const k = sessionStorage.key(i);
      if (k) savedEntries.push([k, sessionStorage.getItem(k) ?? ""]);
    }

    resetTrackedQueuedSteers();
    for (const [k, v] of savedEntries) sessionStorage.setItem(k, v);
    acquiredTargets.length = 0;

    expect(getTrackedQueuedIds("conv-unsaved-5")).toEqual(["q-1"]);
    expect(acquiredTargets).toEqual([machineTarget("fp-desktop-1")]);
  });
});

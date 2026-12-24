/**
 * 「整理中」的记账：一条消息从按下到处理它的那一轮结束。帧的先后照 agentred 真实的
 * 发送次序（handlers/runtime.go 的 fanout：轮末先发「取走了」，再发前一轮的终态）。
 */
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { RelayListener } from "@/lib/relayClientPool";
import {
  arrangeSent,
  beginArrange,
  endArrange,
  isArranging,
  noteArrangeLookup,
  resetArranging,
  subscribeArranging,
} from "@/lib/reviewArrange";
import {
  peekTrackedQueuedIds,
  resetTrackedQueuedSteers,
  settleQueuedOnIdle,
  untrackQueuedSteer,
} from "@/lib/reviewQueued";
import {
  steerConsumedFrame,
  textFrame,
  turnDoneFrame,
} from "./review-fixtures";

const listeners = new Set<RelayListener>();
vi.mock("@/lib/relayClientPool", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/relayClientPool")>();
  return {
    ...actual,
    acquireRelayClient: async (_target: string, listener: RelayListener) => {
      listeners.add(listener);
      return {
        client: {},
        ticket: {},
        release: () => void listeners.delete(listener),
      };
    },
  };
});

const CONV = "conv-arrange-1";

const consumed = (...ids: string[]) => {
  for (const l of [...listeners])
    l.onPreviewEvent?.(steerConsumedFrame(CONV, ids));
};
const output = () => {
  for (const l of [...listeners]) l.onPreviewEvent?.(textFrame(CONV, "…"));
};
const turnEnded = (stopErrMsg = "") => {
  for (const l of [...listeners])
    l.onRunResultDone?.(turnDoneFrame(CONV, { stopErrMsg }));
};
const leases = () => new Promise((r) => setTimeout(r, 0));

beforeEach(() => {
  vi.useRealTimers();
  sessionStorage.clear();
  resetArranging();
  resetTrackedQueuedSteers();
  listeners.clear();
});

describe("「整理中」", () => {
  it("自己开了一轮：那一轮结束即止；按下期间前一轮的终态不算", async () => {
    expect(beginArrange(CONV)).toBe(true);
    expect(beginArrange(CONV)).toBe(false);
    await leases();
    turnEnded();
    expect(isArranging(CONV)).toBe(true);
    arrangeSent(CONV);
    output();
    expect(isArranging(CONV)).toBe(true);
    turnEnded();
    expect(isArranging(CONV)).toBe(false);
    expect(listeners.size).toBe(0);
  });

  it("排着时：不管前面结束几轮、出没出错，都还在整理中", async () => {
    beginArrange(CONV);
    arrangeSent(CONV, "q-1");
    await leases();
    output();
    turnEnded();
    turnEnded("boom");
    expect(isArranging(CONV)).toBe(true);
    expect(peekTrackedQueuedIds(CONV)).toEqual(["q-1"]);
  });

  it("轮末取走：紧跟着的终态是前一轮的，下一轮结束才止", async () => {
    beginArrange(CONV);
    arrangeSent(CONV, "q-1");
    await leases();
    output();
    consumed("q-0", "q-1");
    turnEnded();
    expect(isArranging(CONV)).toBe(true);
    output();
    turnEnded();
    expect(isArranging(CONV)).toBe(false);
  });

  it("引擎为它自开一轮：没有单独的「取走了」，凭开轮帧认出，那一轮结束即止", async () => {
    beginArrange(CONV);
    arrangeSent(CONV, "q-1");
    await leases();
    turnEnded();
    for (const l of [...listeners])
      l.onAutonomousTurnStarted?.({
        conversationId: CONV,
        trigger: "queued_message",
        queued: [{ queuedId: "q-1", text: "整理成审阅" }],
      });
    expect(peekTrackedQueuedIds(CONV)).toEqual([]);
    expect(isArranging(CONV)).toBe(true);
    turnEnded();
    expect(isArranging(CONV)).toBe(false);
  });

  it("刚取走那一轮就被停掉：没有下一轮了，止", async () => {
    beginArrange(CONV);
    arrangeSent(CONV, "q-1");
    await leases();
    consumed("q-1");
    turnEnded("aborted");
    expect(isArranging(CONV)).toBe(false);
  });

  it("取走那一帧比 steer 的应答先到", async () => {
    beginArrange(CONV);
    await leases();
    consumed("q-1");
    output();
    arrangeSent(CONV, "q-1");
    expect(peekTrackedQueuedIds(CONV)).toEqual([]);
    expect(isArranging(CONV)).toBe(true);
    turnEnded();
    expect(isArranging(CONV)).toBe(false);
  });

  it("被撤回、或查到会话空闲：止；别的消息被撤回不算", () => {
    beginArrange(CONV);
    arrangeSent(CONV, "q-1");
    untrackQueuedSteer(CONV, "q-other");
    expect(isArranging(CONV)).toBe(true);
    untrackQueuedSteer(CONV, "q-1");
    expect(isArranging(CONV)).toBe(false);

    beginArrange(CONV);
    arrangeSent(CONV, "q-2");
    settleQueuedOnIdle(CONV, ["q-2"]);
    expect(isArranging(CONV)).toBe(false);
  });

  it("终态漏看时查到空闲就止；但刚发出去那几秒镜像还没跟上，不算数", () => {
    beginArrange(CONV);
    arrangeSent(CONV);
    noteArrangeLookup(CONV, "idle", Date.now());
    expect(isArranging(CONV)).toBe(true);
    noteArrangeLookup(CONV, "running", Date.now());
    noteArrangeLookup(CONV, "idle", Date.now());
    expect(isArranging(CONV)).toBe(false);

    // 从没见它说过「在跑」：等过镜像的滞后再信。
    beginArrange(CONV);
    arrangeSent(CONV);
    noteArrangeLookup(CONV, "idle", Date.now() + 60_000);
    expect(isArranging(CONV)).toBe(false);
  });

  it("刷新页面之后还在，并接着看它的帧；没发出去的那条不留", async () => {
    vi.useRealTimers();
    beginArrange(CONV);
    arrangeSent(CONV, "q-1");
    beginArrange("conv-sending");
    resetArranging();
    listeners.clear();

    const off = subscribeArranging(() => {});
    expect(isArranging(CONV)).toBe(true);
    expect(isArranging("conv-sending")).toBe(false);
    await leases();
    consumed("q-1");
    output();
    turnEnded();
    expect(isArranging(CONV)).toBe(false);
    off();
  });

  it("变了就通知；重复结束不出声", () => {
    const cb = vi.fn();
    const off = subscribeArranging(cb);
    beginArrange(CONV);
    expect(cb).toHaveBeenCalledTimes(1);
    arrangeSent(CONV, "q-1");
    expect(cb).toHaveBeenCalledTimes(1);
    endArrange(CONV);
    endArrange(CONV);
    expect(cb).toHaveBeenCalledTimes(2);
    off();
  });
});

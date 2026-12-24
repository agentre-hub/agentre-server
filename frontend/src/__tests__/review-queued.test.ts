/**
 * 本浏览器排进会话的那几条消息的记账：哪几条还排着。
 */
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { RelayListener } from "@/lib/relayClientPool";
import {
  getTrackedQueuedIds,
  resetTrackedQueuedSteers,
  trackQueuedSteer,
} from "@/lib/reviewQueued";
import { fetchLiveSessionsMap, resetLiveSessionsCache } from "@/lib/reviews";
import {
  makeDevice,
  makeMirrorRow,
  steerConsumedFrame,
  turnDoneFrame,
} from "./review-fixtures";

const apiMock = vi.fn();
vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: (...args: unknown[]) => apiMock(...args) };
});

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

const CONV = "conv-queued-1";

function installLookup(
  row: Parameters<typeof makeMirrorRow>[0],
  gate?: Promise<void>,
) {
  apiMock.mockImplementation(async (path: string) => {
    if (path === "/v1/devices") return { devices: [makeDevice()] };
    if (path === "/v1/agent-sessions/lookup") {
      await gate;
      return { items: [makeMirrorRow(row)] };
    }
    throw new Error(`unexpected api: ${path}`);
  });
}

describe("排队消息的记账", () => {
  beforeEach(() => {
    sessionStorage.clear();
    resetTrackedQueuedSteers();
    resetLiveSessionsCache();
    listeners.clear();
    apiMock.mockReset();
  });

  it("取走与轮末都发生在监听挂上之前：查到会话空闲就清掉，刷新页面也不再冒出来", async () => {
    trackQueuedSteer(CONV, "q-stuck");
    installLookup({ conversation_id: CONV, lifecycle_state: "idle" });

    const live = await fetchLiveSessionsMap([CONV]);
    expect(live[CONV].queuedIds).toEqual([]);
    expect(getTrackedQueuedIds(CONV)).toEqual([]);
    expect(sessionStorage.length).toBe(0);
  });

  it.each([
    ["在跑", { lifecycle_state: "running" }],
    ["在等回答", { lifecycle_state: "idle", waiting_for_input: true }],
  ])("会话%s时留着", async (_name, row) => {
    trackQueuedSteer(CONV, "q-1");
    installLookup({ conversation_id: CONV, ...row });
    const live = await fetchLiveSessionsMap([CONV]);
    expect(live[CONV].queuedIds).toEqual(["q-1"]);
  });

  it("机器离线（状态未知）时不清：那不是「空闲」", async () => {
    trackQueuedSteer(CONV, "q-1");
    apiMock.mockImplementation(async (path: string) =>
      path === "/v1/devices"
        ? { devices: [makeDevice({ online: false })] }
        : { items: [makeMirrorRow({ conversation_id: CONV })] },
    );
    await fetchLiveSessionsMap([CONV]);
    expect(getTrackedQueuedIds(CONV)).toEqual(["q-1"]);
  });

  it("查询发出之后才排进去的那条不受这次应答影响", async () => {
    trackQueuedSteer(CONV, "q-old");
    let release = () => {};
    installLookup(
      { conversation_id: CONV, lifecycle_state: "idle" },
      new Promise((r) => (release = r)),
    );
    const pending = fetchLiveSessionsMap([CONV]);
    trackQueuedSteer(CONV, "q-new");
    release();
    expect((await pending)[CONV].queuedIds).toEqual(["q-new"]);
  });

  it("前一轮结束而这条还排着：留着，被取走才摘", async () => {
    trackQueuedSteer(CONV, "q-1");
    await Promise.resolve();
    const [listener] = listeners;
    listener.onRunResultDone?.(turnDoneFrame(CONV));
    expect(getTrackedQueuedIds(CONV)).toEqual(["q-1"]);
    listener.onPreviewEvent?.(steerConsumedFrame(CONV, ["q-1"]));
    expect(getTrackedQueuedIds(CONV)).toEqual([]);
    expect(listeners.size).toBe(0);
  });

  it("引擎为它自开一轮：开轮帧里带着它，跟着摘掉", async () => {
    trackQueuedSteer(CONV, "q-1");
    trackQueuedSteer(CONV, "q-2");
    await Promise.resolve();
    const [listener] = listeners;
    listener.onAutonomousTurnStarted?.({
      conversationId: CONV,
      trigger: "queued_message",
      queued: [{ queuedId: "q-1", text: "" }],
    });
    expect(getTrackedQueuedIds(CONV)).toEqual(["q-2"]);
  });
});

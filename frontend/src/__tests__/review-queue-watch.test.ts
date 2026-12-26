/**
 * 审阅投递里排着的那几条：状态跟着执行端推来的队列走，只为有它的对话借租约。
 */
import {
  applyQueueSnapshot,
  type MessageQueueEntry,
  type MessageQueueSnapshot,
} from "@agentre-hub/agentre-ui";
import {
  ErrCodeNoActiveTurn,
  ErrCodeSessionNotFound,
  rpcMethods,
} from "@agentre-hub/agentre-wire";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  leaveMessageQueue,
  messageQueueStore,
  resetMessageQueues,
} from "@/lib/messageQueueStore";
import { RelayError } from "@/lib/relayClient";
import type { RelayListener } from "@/lib/relayClientPool";
import {
  expectReviewDelivery,
  getReviewQueuedIds,
  resetReviewQueueWatch,
  subscribeReviewQueue,
  trackReviewDelivery,
  withdrawReviewDelivery,
} from "@/lib/reviewQueueWatch";
import { conversationTarget, machineTarget } from "@/lib/relayTarget";
import { retainSessionViewCursor } from "@/lib/sessionViewCursor";
import { pbCancelSteer, pbSessionList } from "./review-fixtures";

const CONV = "conv-queued-1";

const listeners = new Set<RelayListener>();
const targets: string[] = [];
/** 执行端此刻的队列：接上时发来一份。 */
let hostQueue: MessageQueueSnapshot | undefined;
const client = {
  state: "connected",
  cursor: 0,
  request: vi.fn(),
  attach: vi.fn(),
  messageQueue: () => hostQueue,
  isCatchingUp: () => false,
  getCursor: () => client.cursor,
  setCursor: vi.fn(),
};
vi.mock("@/lib/relayClientPool", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/relayClientPool")>();
  return {
    ...actual,
    acquireRelayClient: async (target: string, listener: RelayListener) => {
      targets.push(target);
      listeners.add(listener);
      return {
        client,
        ticket: {},
        release: () => void listeners.delete(listener),
      };
    },
  };
});

const entry = (id: string): MessageQueueEntry => ({
  id,
  text: id,
  imageCount: 0,
  source: {},
  mode: "insert",
  state: "waiting_step",
  cancellable: true,
  canSendNow: true,
  canSwitchMode: true,
  nowKeepsCommands: true,
  imagesBlockInsert: false,
});

const snapshot = (
  revision: number,
  queued: string[],
  undelivered: string[] = [],
  hostRunId = "run-1",
): MessageQueueSnapshot => ({
  hostRunId,
  revision,
  queued: queued.map(entry),
  undelivered: undelivered.map(entry),
});

/** 执行端推来一份队列。 */
const push = (next: MessageQueueSnapshot) => {
  for (const l of [...listeners])
    l.onMessageQueue?.({ conversationId: CONV, snapshot: next });
};
const settled = () => new Promise((r) => setTimeout(r, 0));

beforeEach(() => {
  sessionStorage.clear();
  resetReviewQueueWatch();
  resetMessageQueues();
  listeners.clear();
  targets.length = 0;
  hostQueue = undefined;
  client.cursor = 0;
  client.setCursor.mockReset();
  client.request.mockReset().mockImplementation(async (method: unknown) => {
    if (method === rpcMethods.sessionList) {
      return pbSessionList({
        sessions: [{ conversationId: CONV, peerFingerprint: "fp-origin" }],
      });
    }
    return {};
  });
  client.attach.mockReset().mockResolvedValue({ latestSeq: 40 });
});

describe("审阅投递的队列", () => {
  it("接上对话（带发起端、不补历史）；别处撤回或送达后摘掉并释放租约", async () => {
    trackReviewDelivery(CONV, "q-1", { queueRevision: 2 });
    await settled();
    expect(client.attach).toHaveBeenCalledWith(CONV, "fp-origin");
    expect(client.setCursor).toHaveBeenCalledWith(CONV, 40, "fp-origin");

    push(snapshot(2, ["q-1"]));
    expect(getReviewQueuedIds(CONV)).toEqual(["q-1"]);
    push(snapshot(3, []));
    expect(getReviewQueuedIds(CONV)).toEqual([]);
    expect(listeners.size).toBe(0);
    expect(sessionStorage.length).toBe(0);
  });

  it("会话页开着时不动它的游标", async () => {
    const releaseView = retainSessionViewCursor(CONV);
    trackReviewDelivery(CONV, "q-1", { queueRevision: 2 });
    await settled();
    expect(client.attach).toHaveBeenCalled();
    expect(client.setCursor).not.toHaveBeenCalled();
    releaseView();
  });

  it("比排队应答还旧的队列说明不了去向；到了那一版没有列出就是已经不在", () => {
    messageQueueStore(CONV).update((s) =>
      applyQueueSnapshot(s, snapshot(4, [])),
    );
    trackReviewDelivery(CONV, "q-1", { queueRevision: 5 });
    expect(getReviewQueuedIds(CONV)).toEqual(["q-1"]);
    messageQueueStore(CONV).update((s) =>
      applyQueueSnapshot(s, snapshot(5, [])),
    );
    expect(getReviewQueuedIds(CONV)).toEqual([]);
  });

  it("没送到、转为未发送的不再算排队中", () => {
    trackReviewDelivery(CONV, "q-1", { queueRevision: 2 });
    push(snapshot(2, ["q-1"]));
    push(snapshot(3, [], ["q-1"]));
    expect(getReviewQueuedIds(CONV)).toEqual([]);
  });

  it("同一对话两条投递只借一份租约，最后一条走了才释放", async () => {
    trackReviewDelivery(CONV, "q-1", { queueRevision: 2 });
    trackReviewDelivery(CONV, "q-2", { queueRevision: 3 });
    await settled();
    expect(targets).toEqual([conversationTarget(CONV)]);
    push(snapshot(3, ["q-2"]));
    expect(getReviewQueuedIds(CONV)).toEqual(["q-2"]);
    expect(listeners.size).toBe(1);
    push(snapshot(4, []));
    expect(listeners.size).toBe(0);
  });

  it("执行端重启后交来空队列：不会一直排着", () => {
    trackReviewDelivery(CONV, "q-1", { queueRevision: 7 });
    push(snapshot(7, ["q-1"]));
    push(snapshot(0, [], [], "run-2"));
    expect(getReviewQueuedIds(CONV)).toEqual([]);
  });

  it.each([
    ["被重启打断", ErrCodeNoActiveTurn],
    ["已经删掉", ErrCodeSessionNotFound],
  ])("会话%s、接不回来：队列没了", async (_name, code) => {
    client.attach.mockRejectedValue(new RelayError(code, "no", null));
    trackReviewDelivery(CONV, "q-1", { queueRevision: 2 });
    await settled();
    expect(getReviewQueuedIds(CONV)).toEqual([]);
    expect(listeners.size).toBe(0);
  });

  it("接不上只是暂时的：留着，重连后再接", async () => {
    client.attach.mockRejectedValueOnce(new RelayError(-1, "offline", null));
    trackReviewDelivery(CONV, "q-1", { queueRevision: 2 });
    await settled();
    expect(getReviewQueuedIds(CONV)).toEqual(["q-1"]);
    for (const l of [...listeners]) l.onStateChange?.("connected");
    await settled();
    expect(client.attach).toHaveBeenCalledTimes(2);
  });

  it("刷新后按原承载机器接上，凭第一份队列清掉已经不在的", async () => {
    trackReviewDelivery(CONV, "q-1", {
      deviceFingerprint: "fp-desktop-1",
      queueRevision: 9,
    });
    const stored = Object.entries({ ...sessionStorage });
    resetReviewQueueWatch();
    resetMessageQueues();
    for (const [k, v] of stored) sessionStorage.setItem(k, v as string);
    targets.length = 0;

    expect(getReviewQueuedIds(CONV)).toEqual(["q-1"]);
    expect(targets).toEqual([machineTarget("fp-desktop-1")]);
    await settled();
    push(snapshot(1, []));
    expect(getReviewQueuedIds(CONV)).toEqual([]);
  });

  it("会话页离开这条对话时，还在看的队列不丢", () => {
    trackReviewDelivery(CONV, "q-1", { queueRevision: 2 });
    push(snapshot(2, ["q-1"]));
    leaveMessageQueue(CONV);
    expect(messageQueueStore(CONV).get().snapshot?.revision).toBe(2);
  });

  describe("别的浏览器或桌面端排进去的（评论上写着编号）", () => {
    const changes: string[] = [];
    let unsubscribe = () => {};
    beforeEach(() => {
      changes.length = 0;
      unsubscribe = subscribeReviewQueue((_conversation, { kind, ids }) =>
        changes.push(`${kind}:${ids.join()}`),
      );
    });
    afterEach(() => unsubscribe());

    it("对话在跑时才去看；队列列出它才算排队中，送达后摘掉", async () => {
      expectReviewDelivery(CONV, "q-9", "fp-desktop-1");
      expect(getReviewQueuedIds(CONV)).toEqual([]);
      expect(targets).toEqual([]);

      expect(getReviewQueuedIds(CONV, true)).toEqual([]);
      expect(targets).toEqual([machineTarget("fp-desktop-1")]);
      await settled();
      expect(client.attach).toHaveBeenCalledWith(CONV, "fp-origin");
      expect(sessionStorage.length).toBe(0);

      push(snapshot(4, ["q-9"]));
      expect(getReviewQueuedIds(CONV)).toEqual(["q-9"]);
      push(snapshot(5, []));
      expect(getReviewQueuedIds(CONV)).toEqual([]);
      expect(changes).toEqual(["added:q-9", "gone:q-9"]);
      expect(listeners.size).toBe(0);
    });

    it("早已送达的：第一份队列没有它就释放租约，再读到同一条评论也不再去看", async () => {
      expectReviewDelivery(CONV, "q-9");
      getReviewQueuedIds(CONV, true);
      await settled();
      push(snapshot(0, []));
      expect(listeners.size).toBe(0);
      expect(changes).toEqual([]);

      expectReviewDelivery(CONV, "q-9");
      getReviewQueuedIds(CONV, true);
      expect(targets).toHaveLength(1);
    });

    it("会话页已经收着这条对话的队列时，当场就认得", () => {
      messageQueueStore(CONV).update((s) =>
        applyQueueSnapshot(s, snapshot(4, ["q-9"])),
      );
      expectReviewDelivery(CONV, "q-9");
      expect(getReviewQueuedIds(CONV)).toEqual(["q-9"]);
    });

    it("本页自己排的不受影响", () => {
      trackReviewDelivery(CONV, "q-1", { queueRevision: 2 });
      expectReviewDelivery(CONV, "q-1");
      expect(getReviewQueuedIds(CONV)).toEqual(["q-1"]);
    });
  });

  it("撤回走排队条的删除动作；撤到了交回 true", async () => {
    hostQueue = snapshot(2, ["q-1"]);
    client.request.mockImplementation(async (method: unknown) =>
      method === rpcMethods.runtimeCancelSteer
        ? pbCancelSteer({ removed: ["q-1"] })
        : pbSessionList({}),
    );
    await expect(
      withdrawReviewDelivery(client as never, CONV, "q-1"),
    ).resolves.toBe(true);
    expect(client.request).toHaveBeenCalledWith(
      rpcMethods.runtimeCancelSteer,
      expect.objectContaining({
        conversationId: CONV,
        scope: "queued",
        queuedIds: ["q-1"],
        discard: true,
        claimId: expect.any(String),
      }),
    );
  });

  it("队列里已经没有它：不发撤回，交回 false", async () => {
    hostQueue = snapshot(3, []);
    await expect(
      withdrawReviewDelivery(client as never, CONV, "q-1"),
    ).resolves.toBe(false);
    expect(client.request).not.toHaveBeenCalledWith(
      rpcMethods.runtimeCancelSteer,
      expect.anything(),
    );
  });
});

/**
 * 这个页面发出过哪几条，刷新之后仍要认得（规格 agentre 2026-12-24-shared-message-queue
 * 「未发送」）。
 */
import * as ui from "@agentre-hub/agentre-ui";
import {
  addSending,
  applyQueueSnapshot,
  noteDelivered,
  queueView,
  type MessageQueueEntry,
} from "@agentre-hub/agentre-ui";
import { beforeEach, describe, expect, it, vi } from "vitest";

type StoreModule = typeof import("@/lib/messageQueueStore");

let stores: StoreModule;

/** 刷新页面：模块重来，sessionStorage 还在。 */
async function reload() {
  vi.resetModules();
  // 共享包没有状态，不必跟着整包重新装载。
  vi.doMock("@agentre-hub/agentre-ui", () => ui);
  stores = await import("@/lib/messageQueueStore");
}

beforeEach(async () => {
  sessionStorage.clear();
  await reload();
});

const entry = (id: string): MessageQueueEntry => ({
  id,
  text: id,
  imageCount: 0,
  source: { device: "fp-web" },
  mode: "insert",
  state: "waiting_step",
  cancellable: true,
  canSendNow: true,
  canSwitchMode: true,
  nowKeepsCommands: true,
  imagesBlockInsert: false,
});

const send = (conversation: string, id: string) =>
  stores
    .messageQueueStore(conversation)
    .update((s) => addSending(s, { id, text: id, images: [], afterSeq: 0 }));

const list = (
  conversation: string,
  revision: number,
  queued: string[],
  undelivered: string[] = [],
) =>
  stores.messageQueueStore(conversation).update((s) =>
    applyQueueSnapshot(s, {
      hostRunId: "run-1",
      revision,
      queued: queued.map(entry),
      undelivered: undelivered.map(entry),
    }),
  );

const own = (conversation: string) => {
  const { queued, undelivered } = queueView(
    stores.messageQueueStore(conversation).get(),
  );
  return [...queued, ...undelivered].filter((q) => q.own).map((q) => q.id);
};

describe("自己发出的编号", () => {
  it("刷新后仍认得，按对话分开；别处发来的不算", async () => {
    send("A", "a1");
    send("B", "b1");
    await reload();
    list("A", 1, ["a1", "b1"], ["other"]);
    expect(own("A")).toEqual(["a1"]);
  });

  it("排着、后来没送到的一直记着，直到处理完才清掉", async () => {
    send("A", "a1");
    list("A", 1, ["a1"]);
    list("A", 2, [], ["a1"]);
    await reload();
    list("A", 2, [], ["a1"]);
    expect(own("A")).toEqual(["a1"]);

    list("A", 3, []);
    expect(sessionStorage.length).toBe(0);
  });

  it("送达了就不再占着存储", () => {
    send("A", "a1");
    list("A", 1, ["a1"]);
    stores.messageQueueStore("A").update((s) => noteDelivered(s, ["a1"]));
    list("A", 2, []);
    expect(sessionStorage.length).toBe(0);
  });

  it("刷新之后离开对话再回来，同样认得", async () => {
    send("A", "a1");
    await reload();
    list("A", 1, ["a1"]);
    stores.leaveMessageQueue("A");
    list("A", 1, ["a1"]);
    expect(own("A")).toEqual(["a1"]);
  });

  it("存储读不出来时当作没有", async () => {
    send("A", "a1");
    sessionStorage.setItem(sessionStorage.key(0)!, "{");
    await reload();
    list("A", 1, ["a1"]);
    expect(own("A")).toEqual([]);
  });
});

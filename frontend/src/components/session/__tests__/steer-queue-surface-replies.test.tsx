import {
  applyQueueSnapshot,
  noteDelivered,
  noteTurnEnded,
  type MessageQueueEntry,
} from "@agentre-hub/agentre-ui";
import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  messageQueueStore,
  queuedSurfaceReplies,
} from "@/lib/messageQueueStore";

const reply = {
  message: 0,
  surface: "tag:quiz",
  index: 0,
  digest: "dig",
  values: { tb: 8 },
  text: "8 TB",
};

const entry: MessageQueueEntry = {
  id: "q-1",
  text: "8 TB",
  imageCount: 0,
  source: { device: "fp-phone" },
  mode: "insert",
  state: "waiting_step",
  cancellable: true,
  canSendNow: true,
  canSwitchMode: true,
  nowKeepsCommands: true,
  imagesBlockInsert: false,
  surfaceReplies: [reply],
};

let conversation = 0;
let sid = "";
beforeEach(() => {
  sid = `c-${++conversation}`;
});

const replies = () => queuedSurfaceReplies(sid).getSnapshot(1);
const list = (
  revision: number,
  part: { queued?: MessageQueueEntry[]; undelivered?: MessageQueueEntry[] },
) =>
  messageQueueStore(sid).update((s) =>
    applyQueueSnapshot(s, {
      hostRunId: "run-1",
      revision,
      queued: [],
      undelivered: [],
      ...part,
    }),
  );

describe("排着队的界面插件回话", () => {
  it("别的界面排进去的也算已回答，订阅者当场知道；别的对话不算", () => {
    const heard = vi.fn();
    const stop = queuedSurfaceReplies(sid).subscribe(heard);
    list(1, { queued: [entry] });
    stop();

    expect(heard).toHaveBeenCalled();
    expect(replies()).toEqual([reply]);
    expect(queuedSurfaceReplies("other").getSnapshot(1)).toEqual([]);
  });

  it("没送到的仍算；被取走之后到执行端不再列出为止都算", () => {
    list(1, { undelivered: [entry] });
    expect(replies()).toEqual([reply]);

    messageQueueStore(sid).update((s) => noteDelivered(s, ["q-1"]));
    messageQueueStore(sid).update(noteTurnEnded);
    expect(replies()).toEqual([reply]);
    list(2, {});
    expect(replies()).toEqual([]);
  });

  it("撤回之后立刻可以重新回答", () => {
    list(1, { queued: [entry] });
    list(2, {});
    expect(replies()).toEqual([]);
  });
});

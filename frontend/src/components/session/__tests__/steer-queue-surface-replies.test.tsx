import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { useSteerQueue } from "@/components/session/useSteerQueue";

const reply = {
  message: 0,
  surface: "tag:quiz",
  index: 0,
  digest: "dig",
  values: { tb: 8 },
  text: "8 TB",
};

function queued() {
  const { result } = renderHook(() => useSteerQueue());
  const replies = () => result.current.queuedSurfaceReplies.getSnapshot(1);
  act(() => {
    result.current.enqueue({ id: "local", text: "8 TB", surfaceReply: reply });
    result.current.adopt("local", { queuedId: "q-1", cancellable: true });
  });
  expect(replies()).toEqual([reply]);
  return { queue: result, replies };
}

describe("排着队的界面插件回话", () => {
  it("被取走之后到这一轮结束仍算已答复：开轮帧先到，用户消息隔着执行端写库才到", () => {
    const { queue, replies } = queued();
    act(() => queue.current.consume([{ queuedId: "q-1", text: "8 TB" }]));
    expect(queue.current.items).toEqual([]);
    expect(replies()).toEqual([reply]);

    act(() => queue.current.endTurn(true));
    expect(replies()).toEqual([]);
  });

  it("已经列为没送达的又被取走，同样留到那一轮结束", () => {
    const { queue, replies } = queued();
    act(() => queue.current.endTurn(false));
    expect(queue.current.dropped).toHaveLength(1);

    act(() => queue.current.consume([{ queuedId: "q-1", text: "8 TB" }]));
    expect(queue.current.dropped).toEqual([]);
    expect(replies()).toEqual([reply]);

    act(() => queue.current.endTurn(true));
    expect(replies()).toEqual([]);
  });

  it("撤回之后立刻可以重新回答", () => {
    const { queue, replies } = queued();
    act(() => queue.current.drop(["q-1"]));
    expect(replies()).toEqual([]);
  });
});

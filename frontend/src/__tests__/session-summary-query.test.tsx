/** 重问会话摘要：几处一起问只发一次，旧答复盖不掉新目录。 */
import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useSummaryQuery } from "@/components/session/toolwindows/summary-query";
import type { RelayClient } from "@/lib/relayClient";
import { pbSessionList } from "./review-fixtures";

type Props = Parameters<typeof useSummaryQuery>[0];

/** 由用例决定每一次答复何时、答什么的设备。 */
function machine() {
  const asked: {
    answer: (cwd: string, sid?: string, peerFingerprint?: string) => void;
    fail: () => void;
  }[] = [];
  const request = vi.fn(
    () =>
      new Promise((resolve, reject) => {
        asked.push({
          answer: (cwd, sid = "a", peerFingerprint = "") =>
            resolve(
              pbSessionList({
                sessions: [{ conversationId: sid, cwd, peerFingerprint }],
              }),
            ),
          fail: () => reject(new Error("timeout")),
        });
      }),
  );
  return { client: { request } as unknown as RelayClient, request, asked };
}

function setup(over: Partial<Props> = {}) {
  const m = machine();
  const onCwd = vi.fn();
  const initialProps: Props = {
    sid: "a",
    client: m.client,
    epoch: 0,
    turnsStartedRef: { current: 0 },
    cwd: "/old",
    onCwd,
    ...over,
  };
  const hook = renderHook((p: Props) => useSummaryQuery(p), { initialProps });
  return {
    ...m,
    ...hook,
    onCwd,
    set: (p: Partial<Props>) => hook.rerender({ ...initialProps, ...p }),
  };
}

beforeEach(() => void vi.useFakeTimers());
afterEach(() => void vi.useRealTimers());

describe("重问会话摘要", () => {
  it("并发只问一次；刚问过的直接用，过一会儿再问", async () => {
    const h = setup();
    const both = Promise.all([
      h.result.current.refreshCwd(),
      h.result.current.refreshCwd(),
      h.result.current.askSummary(),
    ]);
    h.asked[0].answer("/new");
    const [one, two, summary] = await both;
    expect([one, two, summary?.cwd]).toEqual(["/new", "/new", "/new"]);
    expect(h.onCwd).toHaveBeenCalledWith("/new");

    expect(await h.result.current.refreshCwd()).toBe("/new");
    expect(h.request).toHaveBeenCalledTimes(1);

    vi.advanceTimersByTime(2_000);
    void h.result.current.refreshCwd();
    expect(h.request).toHaveBeenCalledTimes(2);
  });

  it("又跑完一轮、断线重连：上一次的答复不算刚问过", async () => {
    const h = setup();
    void h.result.current.refreshCwd();
    await act(async () => h.asked[0].answer("/old"));

    h.set({ epoch: 1 });
    void h.result.current.refreshCwd();
    expect(h.request).toHaveBeenCalledTimes(2);
    await act(async () => h.asked[1].answer("/old"));

    h.set({ epoch: 1, client: null });
    h.set({ epoch: 1 });
    void h.result.current.refreshCwd();
    expect(h.request).toHaveBeenCalledTimes(3);
  });

  it("问过之后又开了一轮：还没答的、刚答的都说不出它在不在跑，重新问", async () => {
    const turnsStartedRef = { current: 0 };
    const h = setup({ turnsStartedRef });
    void h.result.current.askSummary();
    turnsStartedRef.current = 1;
    void h.result.current.askSummary();
    expect(h.request).toHaveBeenCalledTimes(2);
    await act(async () => h.asked[1].answer("/old"));

    void h.result.current.askSummary();
    expect(h.request).toHaveBeenCalledTimes(2);
    turnsStartedRef.current = 2;
    void h.result.current.askSummary();
    expect(h.request).toHaveBeenCalledTimes(3);
  });

  it("先问的后答：摘要照用，目录仍是后问到的那个", async () => {
    const h = setup();
    const early = h.result.current.askSummary();
    h.set({ epoch: 1 });
    const late = h.result.current.refreshCwd();
    h.asked[1].answer("/new");
    expect(await late).toBe("/new");
    h.asked[0].answer("/old");
    expect((await early)?.cwd).toBe("/new");
  });

  it("目录没了：交回空的，不沿用旧目录", async () => {
    const h = setup();
    const fresh = h.result.current.refreshCwd();
    h.asked[0].answer("");
    expect(await fresh).toBe("");
    expect(h.onCwd).toHaveBeenCalledWith("");
  });

  it("换了会话：上一条的答复不改这一条的目录", async () => {
    const h = setup();
    const old = h.result.current.refreshCwd();
    h.set({ sid: "b", cwd: "/b" });
    h.asked[0].answer("/new");
    expect(await old).toBe("/new");
    expect(h.onCwd).not.toHaveBeenCalled();
  });

  it("发起端：跟着正在问的那一次等，问到过就不再问；换了会话是另一个", async () => {
    const h = setup();
    const page = h.result.current.askSummary();
    const origin = h.result.current.askOrigin();
    h.asked[0].answer("/old", "a", "fp-desktop");
    await page;
    expect(await origin).toBe("fp-desktop");
    vi.advanceTimersByTime(60_000);
    expect(await h.result.current.askOrigin()).toBe("fp-desktop");
    expect(h.request).toHaveBeenCalledTimes(1);

    h.set({ sid: "b" });
    const other = h.result.current.askOrigin();
    h.asked[1].answer("/b", "b");
    expect(await other).toBe("");
  });

  it("没连上时不问；问不到时沿用手上的目录，下一次照常再问", async () => {
    const h = setup();
    h.set({ client: null });
    expect(await h.result.current.refreshCwd()).toBe("/old");
    expect(h.request).not.toHaveBeenCalled();

    h.set({});
    const failed = h.result.current.refreshCwd();
    h.asked[0].fail();
    expect(await failed).toBe("/old");
    expect(h.onCwd).not.toHaveBeenCalled();
    void h.result.current.refreshCwd();
    expect(h.request).toHaveBeenCalledTimes(2);
  });
});

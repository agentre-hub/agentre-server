/**
 * `useRelayChannel` 对外报的连接状态（`relayState`）。
 *
 * 这个 hook 做的**不止**是转发 `RelayClient.onStateChange`：连接是两步的 ——
 * 先向 `/v1/relay/ticket` 换一张短效票，拿到票才建得出 client。第一步期间还没有
 * client，因此 `relayState` 停在初值 "disconnected"。
 *
 * 而 "disconnected" 在 `deriveSessionViewStatus` 里读作「连过又放弃了」= "lost"，
 * 横幅说的是「连接断了，已经不再自动重试」。于是刷新页面后第一次打开对话，
 * 整个取票往返都在红色终态横幅底下走：那一档说的是「不会再有进展了」，可它
 * 正是最有进展的时候。
 *
 * 取票是连接的一部分，那这段时间对外就得说「连接中」。
 */
import { act, render, renderHook, waitFor } from "@testing-library/react";
import { useEffect } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useRelayChannel } from "@/hooks/use-relay";
import { ApiError } from "@/lib/api";
import type { RelayState } from "@/lib/relayClient";
import { relayClientPool } from "@/lib/relayClientPool";
import { ensureRelayTicket } from "@/lib/relayTicket";

vi.mock("@/lib/relayTicket", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/relayTicket")>();
  return { ...actual, ensureRelayTicket: vi.fn() };
});

/** 假 client：只把 onStateChange 的把手交出来，连接由用例自己驱动。 */
const fake = vi.hoisted(() => {
  const instances: {
    connect: () => Promise<void>;
    close: () => void;
    state: string;
    emit: (s: string) => void;
    /** 演一次「对端按协议版本拒了这次握手」。 */
    rejectHandshake: (detail: string) => void;
    /** 演一次「下一次自动重试排在这个时刻」。 */
    emitRetryAt: (at: number | null) => void;
    /** 演一次「执行端推来一份队列」。 */
    emitQueue: (frame: unknown) => void;
  }[] = [];
  class FakeRelayClient {
    private readonly onStateChange: (s: string) => void;
    private readonly onHandshakeRejected?: (detail: string) => void;
    /** 真 client 有的那个只读状态：池子给后来者补状态时读的就是它。 */
    state = "disconnected";
    connect = vi.fn(async () => {
      this.emit("connecting");
    });
    close = vi.fn(() => {
      this.emit("disconnected");
    });
    /** 由用例驱动一次状态变化，模拟握手完成 / 断线。 */
    emit = (s: string) => {
      this.state = s;
      this.onStateChange(s);
    };
    /** 被拒之后真 client 不再重试，落在 disconnected（见 relayClient.handshake）。 */
    rejectHandshake = (detail: string) => {
      this.emit("disconnected");
      this.onHandshakeRejected?.(detail);
    };
    private readonly onNextRetryAt?: (at: number | null) => void;
    nextRetryAt: number | null = null;
    emitRetryAt = (at: number | null) => {
      this.nextRetryAt = at;
      this.onNextRetryAt?.(at);
    };
    private readonly onMessageQueue?: (frame: unknown) => void;
    emitQueue = (frame: unknown) => {
      this.onMessageQueue?.(frame);
    };
    constructor(opts: {
      onMessageQueue?: (frame: unknown) => void;
      onStateChange: (s: string) => void;
      onHandshakeRejected?: (detail: string) => void;
      onNextRetryAt?: (at: number | null) => void;
    }) {
      this.onMessageQueue = opts.onMessageQueue;
      this.onStateChange = opts.onStateChange;
      this.onHandshakeRejected = opts.onHandshakeRejected;
      this.onNextRetryAt = opts.onNextRetryAt;
      instances.push(this);
    }
  }
  return { instances, FakeRelayClient };
});

vi.mock("@/lib/relayClient", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/relayClient")>();
  return { ...actual, RelayClient: fake.FakeRelayClient };
});

const mockedEnsureRelayTicket = vi.mocked(ensureRelayTicket);

const TICKET = {
  accessToken: "tok",
  expiresAt: Date.now() + 120_000,
  peerFingerprint: "browser-1",
  clientName: "Chrome · macOS",
};

/** 挂起不 resolve 的取票：用来停在「票还没回来」那一帧上。 */
function pending<T>(): {
  promise: Promise<T>;
  resolve: (v: T) => void;
  reject: (e: unknown) => void;
} {
  let resolve!: (v: T) => void;
  let reject!: (e: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

beforeEach(() => {
  // 连接现在归 relayClientPool，而池子是模块单例、活得比一条用例久：不收掉的话，
  // 上一条用例给 "fp-1" 建的那条会被下一条直接借走 —— 取票压根不会再发生，
  // 于是「取票失败」这一档根本走不到。
  relayClientPool.closeAll();
  fake.instances.length = 0;
  mockedEnsureRelayTicket.mockReset();
});

describe("useRelayChannel 的连接状态", () => {
  it("还没有目标机器时不谎称在连", () => {
    const { result } = renderHook(() => useRelayChannel(null));
    expect(result.current.relayState).toBe("disconnected");
    expect(mockedEnsureRelayTicket).not.toHaveBeenCalled();
  });

  it("取票还没回来时报「连接中」,不是「已断开」", async () => {
    const gate = pending<typeof TICKET>();
    mockedEnsureRelayTicket.mockReturnValue(gate.promise);

    const { result } = renderHook(() => useRelayChannel("fp-1"));

    // 这一帧就是刷新后第一次打开对话看到的那一帧：票在路上，client 还不存在。
    expect(result.current.relayState).toBe("connecting");

    gate.resolve(TICKET);
    await waitFor(() => expect(fake.instances).toHaveLength(1));
    await waitFor(() => expect(result.current.relayState).toBe("connecting"));
  });

  /**
   * 对端按协议版本拒了握手（daemon 的 -32006）。
   *
   * 这条原因必须一路交到页面：`relayState` 那一格说不出它 —— 落在 disconnected 上
   * 与「票没换到」长得一模一样，而两者要说的话、要给的出口完全不同。换目标时得跟着
   * 清掉：上一台机器版本对不上，不代表下一台也对不上。
   */
  it("对端按协议版本拒了握手时把原话交出来,换目标时清掉", async () => {
    const detail =
      'peer speaks wire protocol version "0.3.0", this build speaks "0.1.0"; both sides must use the same version';
    mockedEnsureRelayTicket.mockResolvedValue(TICKET);
    const { result, rerender } = renderHook(
      ({ target }: { target: string }) => useRelayChannel(target),
      { initialProps: { target: "fp-1" } },
    );
    await waitFor(() => expect(fake.instances).toHaveLength(1));
    expect(result.current.handshakeRejection).toBeNull();

    act(() => fake.instances[0].rejectHandshake(detail));
    await waitFor(() => expect(result.current.handshakeRejection).toBe(detail));

    rerender({ target: "fp-2" });
    expect(result.current.handshakeRejection).toBeNull();
  });

  /*
    E1：超时、断开、5xx 等网络错误永不进终态。取票失败从前落在 "disconnected"
    （「已经不再自动重试」），而那只是一次网络抖动——页面停在那里直到用户自己点。
    终态只留给 401（登出）与协议版本不符。
  */
  describe("取票失败", () => {
    beforeEach(() => {
      vi.useFakeTimers();
    });
    afterEach(() => {
      vi.useRealTimers();
    });
    const flush = () =>
      act(async () => {
        await vi.advanceTimersByTimeAsync(0);
      });

    it.each([
      ["网络错误", () => new TypeError("Failed to fetch")],
      ["502", () => new ApiError(-1, "bad gateway", 502)],
    ])(
      "%s：不进终态，报重连中与下一次时刻，到点自己再取",
      async (_n, error) => {
        mockedEnsureRelayTicket
          .mockRejectedValueOnce(error())
          .mockReturnValue(pending<typeof TICKET>().promise);

        const { result } = renderHook(() => useRelayChannel("fp-1"));
        await flush();

        expect(result.current.relayState).toBe("reconnecting");
        expect(result.current.relayTicketError).toBeTruthy();
        const at = result.current.nextRetryAt;
        expect(at).not.toBeNull();
        expect(at!).toBeGreaterThan(Date.now());
        expect(mockedEnsureRelayTicket).toHaveBeenCalledTimes(1);

        await act(async () => {
          await vi.advanceTimersByTimeAsync(at! - Date.now());
        });
        expect(mockedEnsureRelayTicket).toHaveBeenCalledTimes(2);
        expect(result.current.relayState).toBe("connecting");
      },
    );

    it("401：转登出态，不再重试", async () => {
      mockedEnsureRelayTicket.mockRejectedValue(
        new ApiError(401, "unauthorized", 401),
      );

      const { result } = renderHook(() => useRelayChannel("fp-1"));
      await flush();

      expect(result.current.relayState).toBe("signedOut");
      expect(result.current.nextRetryAt).toBeNull();
      await act(async () => {
        await vi.advanceTimersByTimeAsync(10 * 60_000);
      });
      expect(mockedEnsureRelayTicket).toHaveBeenCalledTimes(1);
    });

    it("退避中按立即重试：马上再取一次票，倒计时清空", async () => {
      mockedEnsureRelayTicket
        .mockRejectedValueOnce(new TypeError("Failed to fetch"))
        .mockReturnValue(pending<typeof TICKET>().promise);
      const { result } = renderHook(() => useRelayChannel("fp-1"));
      await flush();
      expect(result.current.nextRetryAt).not.toBeNull();

      act(() => result.current.reconnect());
      await flush();

      expect(mockedEnsureRelayTicket).toHaveBeenCalledTimes(2);
      expect(result.current.nextRetryAt).toBeNull();
      expect(result.current.relayState).toBe("connecting");
    });

    // 规格 E「网络恢复（online）、回到前台时立即重试」：连接还没建出来（票没换到）时
    // 池子的前台监听还没装上，得由这里自己听。
    it.each([
      ["联网", () => window.dispatchEvent(new Event("online"))],
      ["回到前台", () => document.dispatchEvent(new Event("visibilitychange"))],
      ["bfcache 返回", () => window.dispatchEvent(new Event("pageshow"))],
    ])("退避中%s：马上再取一次票，不等倒计时", async (_n, fire) => {
      mockedEnsureRelayTicket
        .mockRejectedValueOnce(new TypeError("Failed to fetch"))
        .mockReturnValue(pending<typeof TICKET>().promise);
      const { result } = renderHook(() => useRelayChannel("fp-1"));
      await flush();
      expect(result.current.nextRetryAt).not.toBeNull();
      expect(mockedEnsureRelayTicket).toHaveBeenCalledTimes(1);

      act(() => fire());
      await flush();

      expect(mockedEnsureRelayTicket).toHaveBeenCalledTimes(2);
      expect(result.current.nextRetryAt).toBeNull();
      expect(result.current.relayState).toBe("connecting");
      // 原来那次排期已撤：到点不会再多取一次。
      await act(async () => {
        await vi.advanceTimersByTimeAsync(60_000);
      });
      expect(mockedEnsureRelayTicket).toHaveBeenCalledTimes(2);
    });

    it("没在退避（取票途中）时联网不多取一次", async () => {
      mockedEnsureRelayTicket.mockReturnValue(pending<typeof TICKET>().promise);
      renderHook(() => useRelayChannel("fp-1"));
      await flush();
      act(() => window.dispatchEvent(new Event("online")));
      await flush();
      expect(mockedEnsureRelayTicket).toHaveBeenCalledTimes(1);
    });
  });

  it("通道送来的队列快照原样交给页面", async () => {
    mockedEnsureRelayTicket.mockResolvedValue(TICKET);
    const onMessageQueue = vi.fn();
    renderHook(() => useRelayChannel("machine:fp-queue", { onMessageQueue }));
    await waitFor(() => expect(fake.instances.length).toBeGreaterThan(0));
    const frame = { conversationId: "c-1", snapshot: {} };

    act(() => fake.instances.at(-1)!.emitQueue(frame));

    expect(onMessageQueue).toHaveBeenCalledWith(frame);
  });

  it("通道交出的下一次自动重试时刻原样交给页面", async () => {
    mockedEnsureRelayTicket.mockResolvedValue(TICKET);
    const { result } = renderHook(() => useRelayChannel("fp-1"));
    await waitFor(() => expect(fake.instances).toHaveLength(1));
    expect(result.current.nextRetryAt).toBeNull();

    act(() => fake.instances[0].emitRetryAt(1_700_000_001_000));
    expect(result.current.nextRetryAt).toBe(1_700_000_001_000);

    act(() => fake.instances[0].emitRetryAt(null));
    expect(result.current.nextRetryAt).toBeNull();
  });

  it("按下重新连接时立刻回到「连接中」,而不是先退回红色终态", async () => {
    mockedEnsureRelayTicket.mockResolvedValue(TICKET);
    const { result } = renderHook(() => useRelayChannel("fp-1"));
    await waitFor(() => expect(fake.instances).toHaveLength(1));

    // 重连是「让池子把这台机器那条连接原地换掉」：旧 client 先被 close 掉、重新
    // 取票、再建一条，于是这里同样有一段没有连接的时间。按下按钮后立刻退回
    // 「已经不再自动重试」,说的正好和按钮做的事相反。
    const gate = pending<typeof TICKET>();
    mockedEnsureRelayTicket.mockReturnValue(gate.promise);
    act(() => result.current.reconnect());

    expect(result.current.relayState).toBe("connecting");
  });

  /**
   * 目标机器**刚定下来**的那一帧。
   *
   * 详情页传进来的是 `device?.online ? device.fingerprint : null`：`/v1/devices`
   * 回来之前是 null（effect 直接早退，state 停在初值 "disconnected"），回来那一
   * 拍指纹和 `machineOnline: true` 同时落地。而 effect 排在渲染**之后** —— 于是
   * 中间夹着一整帧 `{ relayState: "disconnected", machineOnline: true }`，
   * `deriveSessionViewStatus` 把它判成 "lost"，屏幕上闪一条红色的「连接已断开，
   * 已经不再自动重试」。
   *
   * `machineOnline === null` 那道守卫（session-status 那侧）挡不住这一帧：它挡的
   * 是设备清单**还没回来**的那一段，而这一帧恰恰是它刚回来。所以话要在同一帧里
   * 就说对，不能等 effect。
   *
   * 断言收的是**每一次提交**交出的值，不是 `result.current`：`renderHook` 会在
   * act 里把 effect 一并刷掉，只读末值的话这一帧根本观察不到。收在无依赖的
   * `useEffect` 里 —— 它每次提交后跑一遍，而只有提交过的那些渲染才上得了屏
   * （渲染期调整 state 会让 React 丢掉当前这一趟重来，那一趟不算数）。
   */
  it("目标机器刚定下来的那一帧就说「连接中」,不闪一下「已断开」", () => {
    mockedEnsureRelayTicket.mockReturnValue(pending<typeof TICKET>().promise);
    const committed: RelayState[] = [];
    function Probe({ fp }: { fp: string | null }) {
      const { relayState } = useRelayChannel(fp);
      useEffect(() => {
        committed.push(relayState);
      });
      return null;
    }

    const { rerender } = render(<Probe fp={null} />);
    committed.length = 0;
    rerender(<Probe fp="fp-1" />);

    expect(committed).not.toContain("disconnected");
  });

  /**
   * 切走再切回来。
   *
   * 通道归池子管，最后一个使用方走掉之后还有 30 秒空闲宽限——所以切回来时借到的
   * 是**同一条已经连上的**通道，`RelayClient` 不会再动一次状态（`setState` 相同
   * 值直接早退）。而 hook 的初值是 "connecting"：没人推它离开，屏幕上那条
   * 「连接中…」就永远转下去。状态变化是事件，后来的订阅者等不到它，池子必须在
   * 交出租约时把当下的状态补给新监听者。
   */
  it("切走再切回来:借到池子里那条已连上的通道时不会卡在「连接中」", async () => {
    mockedEnsureRelayTicket.mockResolvedValue(TICKET);
    const first = renderHook(() => useRelayChannel("fp-1"));
    await waitFor(() => expect(fake.instances).toHaveLength(1));
    act(() => fake.instances[0].emit("connected"));
    await waitFor(() =>
      expect(first.result.current.relayState).toBe("connected"),
    );

    first.unmount();
    const second = renderHook(() => useRelayChannel("fp-1"));

    await waitFor(() =>
      expect(second.result.current.relayState).toBe("connected"),
    );
    // 借的就是原来那条：这一条是前提，不是附带收获。
    expect(fake.instances).toHaveLength(1);
  });

  /** 第一帧就已经有目标机器（右栏换会话、路由直接进详情）时同样不许闪。 */
  it("首帧就带着目标机器时也不闪「已断开」", () => {
    mockedEnsureRelayTicket.mockReturnValue(pending<typeof TICKET>().promise);
    const committed: RelayState[] = [];
    function Probe() {
      const { relayState } = useRelayChannel("fp-1");
      useEffect(() => {
        committed.push(relayState);
      });
      return null;
    }

    render(<Probe />);

    expect(committed).not.toContain("disconnected");
  });
});

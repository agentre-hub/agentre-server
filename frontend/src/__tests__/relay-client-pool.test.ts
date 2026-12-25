import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type {
  MessageQueueFrame,
  RelayClient,
  RelayClientOptions,
} from "@/lib/relayClient";
import { RelayClientPool } from "@/lib/relayClientPool";
import type { RelayConnection } from "@/lib/relayConnection";
import { machineTarget } from "@/lib/relayTarget";
import type { RelayTicket } from "@/lib/relayTicket";

/**
 * 池子的行为规格。这里**不**碰真的 WebSocket：池子的职责是「一个账号一条连接、
 * 一个目标一条通道、谁都不许替别人关掉它」，与帧怎么编解码无关（那是
 * relay-client-protobuf 那一份用例的事）。所以连接与客户端整个被替成能数出
 * 「建了几条、关了几条」的替身。
 *
 * socket 总数那一条单独住在 relay-socket-count 里——它是本轮的目标数字。
 */
class FakeConnection {
  closed = 0;
  connects = 0;
  reconnects = 0;
  state = "connecting";
  constructor(readonly opts: unknown) {}
  connect(): Promise<void> {
    this.connects++;
    return Promise.resolve();
  }
  /** 置 true 时 reconnect 挂起，由 settleReconnect 落定：用来看「换连接在途」那一段。 */
  holdReconnect = false;
  private settle: ((err?: Error) => void) | null = null;
  async reconnect(): Promise<void> {
    this.reconnects++;
    if (!this.holdReconnect) return;
    await new Promise<void>((resolve, reject) => {
      this.settle = (err) => (err ? reject(err) : resolve());
    });
  }
  settleReconnect(err?: Error): void {
    this.settle?.(err);
    this.settle = null;
  }
  close(): void {
    this.closed++;
  }
  subscribeSignals(): () => void {
    return () => {};
  }
}

class FakeClient {
  closed = 0;
  connects = 0;
  reopens = 0;
  connectResult: Promise<void> = Promise.resolve();
  constructor(readonly opts: RelayClientOptions) {}
  connect(): Promise<void> {
    this.connects++;
    return this.connectResult;
  }
  reopen(): Promise<void> {
    this.reopens++;
    return Promise.resolve();
  }
  close(): void {
    this.closed++;
  }
  state = "connecting";
  nextRetryAt: number | null = null;
  queues: MessageQueueFrame[] = [];
  messageQueues(): MessageQueueFrame[] {
    return this.queues;
  }
}

const ticket: RelayTicket = {
  accessToken: "tok",
  expiresAt: Date.now() + 120_000,
  peerFingerprint: "browser-1",
  clientName: "Chrome · macOS",
};

function setup(
  overrides: {
    idleGraceMs?: number;
    failNextConnect?: boolean;
    hangConnect?: boolean;
    /** 每次换票都发一张带号的新票，寿命与线上一致（两分钟）。 */
    agingTickets?: boolean;
  } = {},
) {
  const built: FakeClient[] = [];
  const sockets: FakeConnection[] = [];
  let fail = overrides.failNextConnect ?? false;
  let minted = 0;
  const tickets = vi.fn(() =>
    Promise.resolve(
      overrides.agingTickets
        ? {
            ...ticket,
            accessToken: `tok-${++minted}`,
            expiresAt: Date.now() + 120_000,
          }
        : ticket,
    ),
  );
  const pool = new RelayClientPool({
    idleGraceMs: overrides.idleGraceMs ?? 30_000,
    ensureTicket: tickets,
    connectionUrl: () => "ws://relay.test/v1/relay/client",
    createConnection: (opts) => {
      const connection = new FakeConnection(opts);
      sockets.push(connection);
      return connection as unknown as RelayConnection;
    },
    createClient: (opts) => {
      const client = new FakeClient(opts);
      if (fail) {
        fail = false;
        client.connectResult = Promise.reject(new Error("boom"));
      }
      if (overrides.hangConnect)
        client.connectResult = new Promise<void>(() => {});
      built.push(client);
      return client as unknown as RelayClient;
    },
  });
  return { pool, built, sockets, tickets };
}

const FP1 = machineTarget("fp-1");
const FP2 = machineTarget("fp-2");

describe("RelayClientPool", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  it("同一个目标的多个使用方共用一条通道", async () => {
    const { pool, built, tickets } = setup();
    const a = await pool.acquire(FP1);
    const b = await pool.acquire(FP1);
    expect(built).toHaveLength(1);
    expect(a.client).toBe(b.client);
    // 票只换一次：连接是账号级的，通道再多也只有一条 socket。
    expect(tickets).toHaveBeenCalledTimes(1);
  });

  it("并发 acquire 不会抢建出两条通道", async () => {
    const { pool, built } = setup();
    const [a, b] = await Promise.all([pool.acquire(FP1), pool.acquire(FP1)]);
    expect(built).toHaveLength(1);
    expect(a.client).toBe(b.client);
  });

  it("不同目标各自一条通道，但共用那一条 socket", async () => {
    const { pool, built, sockets } = setup();
    await pool.acquire(FP1);
    await pool.acquire(FP2);
    expect(built).toHaveLength(2);
    expect(sockets).toHaveLength(1);
  });

  it("通知扇出给此刻在场的每个监听者", async () => {
    const { pool, built } = setup();
    const first = vi.fn();
    const second = vi.fn();
    await pool.acquire(FP1, { onEvent: first });
    await pool.acquire(FP1, { onEvent: second });

    const frame = { conversationId: "c-1", seq: 1, event: {} } as never;
    // 第二个实参是这一帧发生的时刻：扇出原样转出去，不在这一层改写。
    built[0].opts.onEvent?.(frame, 1700000000111);
    expect(first).toHaveBeenCalledWith(frame, 1700000000111);
    expect(second).toHaveBeenCalledWith(frame, 1700000000111);
  });

  // attach 按客户端缓存，第二个视图收不到执行端的补发：借到通道时把最后一份补给它。
  it("后来的监听者当场拿到每条对话最后一份队列，此后与先来的一起收", async () => {
    const { pool, built } = setup();
    const first = vi.fn();
    await pool.acquire(FP1, { onMessageQueue: first });
    const frame: MessageQueueFrame = {
      conversationId: "c-1",
      snapshot: {
        hostRunId: "run-1",
        revision: 3,
        queued: [],
        undelivered: [],
      },
    };
    built[0].queues = [frame];

    const second = vi.fn();
    await pool.acquire(FP1, { onMessageQueue: second });
    expect(second.mock.calls).toEqual([[frame]]);
    expect(first).not.toHaveBeenCalled();

    built[0].opts.onMessageQueue?.(frame);
    expect(first).toHaveBeenCalledWith(frame);
    expect(second).toHaveBeenCalledTimes(2);
  });

  it("release 之后这个监听者不再收到通知，别人照收", async () => {
    const { pool, built } = setup();
    const leaving = vi.fn();
    const staying = vi.fn();
    const lease = await pool.acquire(FP1, { onEvent: leaving });
    await pool.acquire(FP1, { onEvent: staying });

    lease.release();
    built[0].opts.onEvent?.(
      {
        conversationId: "c-1",
        seq: 1,
        event: {},
      } as never,
      1700000000111,
    );
    expect(leaving).not.toHaveBeenCalled();
    expect(staying).toHaveBeenCalledTimes(1);
  });

  it("连接状态扇出给每个监听者", async () => {
    const { pool, built } = setup();
    const first = vi.fn();
    const second = vi.fn();
    await pool.acquire(FP1, { onStateChange: first });
    await pool.acquire(FP1, { onStateChange: second });

    built[0].opts.onStateChange?.("reconnecting");
    expect(first).toHaveBeenCalledWith("reconnecting");
    expect(second).toHaveBeenCalledWith("reconnecting");
  });

  /**
   * 状态变化是**事件**：`RelayClient.setState` 遇到相同值直接早退，所以一条早就
   * 连上的通道此后再也不会说话。后来的使用方（切走再切回来的详情页）因此永远等
   * 不到那一句，屏幕上停在自己的初值「连接中…」。
   *
   * 交出租约时把当下的状态补给新监听者，这条路才闭合——`subscribeSignals` 那侧
   * 早就这么做了，普通通道漏了。
   */
  it("借到一条早就连上的通道时，当场把状态补给新监听者", async () => {
    const { pool, built } = setup();
    const first = await pool.acquire(FP1);
    built[0].state = "connected";
    built[0].opts.onStateChange?.("connected");

    const late = vi.fn();
    await pool.acquire(FP1, { onStateChange: late });

    expect(late).toHaveBeenCalledWith("connected");
    expect(first.client).toBe(built[0] as unknown as RelayClient);
  });

  it("最后一个使用方走后进入空闲宽限，宽限内再来的人复用同一条", async () => {
    const { pool, built } = setup({ idleGraceMs: 30_000 });
    const lease = await pool.acquire(FP1);
    lease.release();

    vi.advanceTimersByTime(29_000);
    const again = await pool.acquire(FP1);
    expect(built).toHaveLength(1);
    expect(again.client).toBe(lease.client);
    expect(built[0].closed).toBe(0);
  });

  it("空闲宽限走完才真正关掉那一条通道", async () => {
    const { pool, built, sockets } = setup({ idleGraceMs: 30_000 });
    const lease = await pool.acquire(FP1);
    lease.release();
    expect(built[0].closed).toBe(0);

    vi.advanceTimersByTime(30_000);
    expect(built[0].closed).toBe(1);
    // 关的是通道不是 socket：宽限只管普通通道的关闭时机（决策 13）。
    expect(sockets[0].closed).toBe(0);

    // 关掉之后再来的人拿到的是新的一条。
    await pool.acquire(FP1);
    expect(built).toHaveLength(2);
  });

  it("还有人在用时，某一个使用方 release 不会关掉通道", async () => {
    const { pool, built } = setup({ idleGraceMs: 1_000 });
    const lease = await pool.acquire(FP1);
    await pool.acquire(FP1);

    lease.release();
    vi.advanceTimersByTime(10_000);
    expect(built[0].closed).toBe(0);
  });

  it("release 是幂等的：同一份租约调两次不会扣掉别人的引用", async () => {
    const { pool, built } = setup({ idleGraceMs: 1_000 });
    const lease = await pool.acquire(FP1);
    await pool.acquire(FP1);

    lease.release();
    lease.release();
    vi.advanceTimersByTime(10_000);
    expect(built[0].closed).toBe(0);
  });

  it("连不上时把条目摘掉，下一次 acquire 真的重开而不是复读同一个失败", async () => {
    const { pool, built } = setup({ failNextConnect: true });
    await expect(pool.acquire(FP1)).rejects.toThrow("boom");
    // 失败那条不能留在池子里：留着的话这台机器在这一屏里永远打不开。
    await pool.acquire(FP1);
    expect(built).toHaveLength(2);
  });

  /*
    长连接的使用方(详情页)要的是**另一档**语义:它不等连上,拿到 client 就挂上去,
    首次连不上交给连接自己退避重连,页面从 onStateChange 读 "reconnecting"。
    等连上再交付会把这条路堵死 —— 首次失败当场变成 "disconnected"(「已经不再自动
    重试」),而实际上它正在重试。
  */
  it("waitForConnect:false 不等连上就交出租约", async () => {
    const { pool, built } = setup({ hangConnect: true });
    const lease = await pool.acquire(FP1, {}, { waitForConnect: false });
    expect(lease.client).toBe(built[0] as unknown as RelayClient);
    expect(built[0].connects).toBe(1);
  });

  it("waitForConnect:false 时首次连不上不摘条目：交给连接自己重连", async () => {
    const { pool, built } = setup({ failNextConnect: true });
    const lease = await pool.acquire(FP1, {}, { waitForConnect: false });
    expect(built).toHaveLength(1);
    expect(built[0].closed).toBe(0);
    // 条目还在：后来的人搭的是同一条，而不是又开一条。
    await pool.acquire(FP1, {}, { waitForConnect: false });
    expect(built).toHaveLength(1);
    lease.release();
  });

  /*
    重连换的是**那一条 socket**，不是每个目标各自重来：这个账号只有一条连接，
    通道与引用计数原样留着，手里的 RelayClient 也不换人——每条通道在新 socket 上
    重新声明目标、重做自己的握手（RelayConnection.reconnect）。
  */
  it("reconnect 换掉底下那条 socket，通道与租约原样留着", async () => {
    const { pool, built, sockets } = setup();
    const lease = await pool.acquire(FP1);
    await pool.acquire(FP2);

    await expect(pool.reconnect(FP1)).resolves.toBe(true);
    expect(sockets).toHaveLength(1);
    expect(sockets[0].reconnects).toBe(1);
    expect(built).toHaveLength(2);
    expect(lease.client).toBe(built[0] as unknown as RelayClient);
    expect(built[0].closed).toBe(0);
  });

  /*
    池子里没有这条通道（票根本没换到、连接压根没建出来）时 reconnect 交回 false：
    use-relay 据此退回「整只 effect 从取票重跑」那条兜底路。分不出这一档的话，
    「重新连接」按钮在取票失败之后会变成一颗按了什么都不发生的按钮。
  */
  it("池子里没有这条通道时 reconnect 交回 false", async () => {
    const { pool, built } = setup();
    await expect(pool.reconnect(machineTarget("fp-nobody"))).resolves.toBe(
      false,
    );
    expect(built).toHaveLength(0);
  });

  /*
    换连接的那张票由连接自己的 refreshCredentials 去取（它取票期间说「连接中」、
    401 时转登出态）。池子在它之前另取一张，401 就落在了连接看不见的地方。
  */
  it("reconnect 不在连接之外另取一张票", async () => {
    const { pool, tickets } = setup();
    await pool.acquire(FP1);
    expect(tickets).toHaveBeenCalledTimes(1);

    await pool.reconnect(FP1);

    expect(tickets).toHaveBeenCalledTimes(1);
  });

  it("下一次自动重试的时刻扇出给每个监听者，后来的人借到时当场补一遍", async () => {
    const { pool, built } = setup();
    const first = vi.fn();
    await pool.acquire(FP1, { onNextRetryAt: first });
    built[0].nextRetryAt = 1_700_000_001_000;
    built[0].opts.onNextRetryAt?.(1_700_000_001_000);
    expect(first).toHaveBeenLastCalledWith(1_700_000_001_000);

    const late = vi.fn();
    await pool.acquire(FP1, { onNextRetryAt: late });
    expect(late).toHaveBeenLastCalledWith(1_700_000_001_000);
  });

  it("closeAll 收掉全部通道与那条连接（登出）", async () => {
    const { pool, built, sockets } = setup();
    await pool.acquire(FP1);
    await pool.acquire(FP2);
    pool.closeAll();
    expect(built[0].closed).toBe(1);
    expect(built[1].closed).toBe(1);
    expect(sockets[0].closed).toBe(1);
  });

  /*
    规格「按对话寻址 · 失败按通道隔离」：通道级失败（目标不存在 / 离线 / 转发失败）
    只判死那一条通道，「客户端据此只把那一条通道标为不可达」。

    被判死之后它必须还能被重新开出来——用户按「重新连接」走的正是 pool.reconnect。
    换 socket 只会把连接**通道表里还在**的那些重新声明一遍，被服务端关掉的这一条
    已经不在表里了，所以池子得显式让它重开。

    RED 之前：reconnect 只换 socket 就返回 true，use-relay 据此不再退回「整只
    effect 重跑」那条兜底路，于是那条对话在这个标签页里永久死亡。
  */
  /*
    握手的凭据由池子现给，不是建通道那一刻记下来的那张。

    中继票只活两分钟（server 的 relayTicketTTL），而这条 socket 在登录期间常驻：
    页面开着不动几分钟，再点开一条此前没开过的对话，那条通道的 auth.account 用的
    要是建它那一刻手上这张，agentred 回的就是 `account credential expired`——真机
    上复现出来正是「重连中…」永远转下去。

    RED 之前：`build` 把 `ticket.accessToken` 记进客户端，池子这边换多少次票都与
    它无关。
  */
  it("通道握手现取凭据：手上那张过期了就换一张", async () => {
    const { pool, built, tickets } = setup({ agingTickets: true });
    await pool.acquire(FP1);
    await expect(built[0].opts.credential()).resolves.toBe("tok-1");
    expect(tickets).toHaveBeenCalledTimes(1);

    // socket 一直连着（没有重拨，也就没有换票的时机），票却已经老了。
    await vi.advanceTimersByTimeAsync(100_000);

    await expect(built[0].opts.credential()).resolves.toBe("tok-2");
    expect(tickets).toHaveBeenCalledTimes(2);
  });

  it("票还够用就不重复换：一次重拨后 N 条通道共用刚换的那一张", async () => {
    const { pool, built, tickets } = setup({ agingTickets: true });
    await pool.acquire(FP1);
    await pool.acquire(FP2);
    expect(tickets).toHaveBeenCalledTimes(1);

    await Promise.all([built[0].opts.credential(), built[1].opts.credential()]);

    expect(tickets).toHaveBeenCalledTimes(1);
  });

  it("重连把被服务端关掉的通道重新开出来", async () => {
    const { pool, built, sockets } = setup();
    await pool.acquire(FP1);
    await pool.acquire(FP2);
    expect(sockets).toHaveLength(1);

    expect(await pool.reconnect(FP1)).toBe(true);

    // 换的是那条共享 socket，不是某一条通道。
    expect(sockets[0].reconnects).toBe(1);
    // 而这条通道自己要被重开：reopen 对「通道还在」是空操作，所以调它是安全的，
    // 不调则被关掉的那一条再也回不来。
    expect(built[0].reopens).toBe(1);
    // 别人的通道不受牵连：换 socket 之后它们由连接自己重新声明。
    expect(built[1].reopens).toBe(0);
    expect(built[1].closed).toBe(0);
  });

  /*
    前台恢复：手机把页面切到后台后 socket 多半已死、退避计时器也被节流。回到前台
    （visibilitychange 可见 / pageshow，含 bfcache 恢复 / online）时，不是 open 的连接
    立即重连，各通道在新 socket 上走原有的补齐路径；没进过后台（或不足 5 秒）时 open
    的不动；两个事件同到只重连一次。
  */
  describe("前台恢复", () => {
    const setVisibility = (state: "visible" | "hidden") =>
      Object.defineProperty(document, "visibilityState", {
        configurable: true,
        get: () => state,
      });
    const becomeVisible = () => {
      setVisibility("visible");
      document.dispatchEvent(new Event("visibilitychange"));
    };

    afterEach(() => setVisibility("visible"));

    it("切回可见时，没连着的连接立即重连", async () => {
      const { pool, sockets } = setup();
      await pool.acquire(FP1);
      sockets[0].state = "reconnecting";

      becomeVisible();
      await vi.advanceTimersByTimeAsync(0);

      expect(sockets[0].reconnects).toBe(1);
      pool.closeAll();
    });

    it("pageshow（bfcache 恢复）同样触发重连", async () => {
      const { pool, sockets } = setup();
      await pool.acquire(FP1);
      sockets[0].state = "reconnecting";

      window.dispatchEvent(new Event("pageshow"));
      await vi.advanceTimersByTimeAsync(0);

      expect(sockets[0].reconnects).toBe(1);
      pool.closeAll();
    });

    // 断网后恢复（地铁、换 Wi-Fi）：此前只认 visibilitychange / pageshow，页面一直在
    // 前台时重连要等退避攒到的 15–30 秒，页头早已撤掉「没有网络」，转录却还停着。
    it("网络恢复（online）同样立即重连", async () => {
      const { pool, sockets } = setup();
      await pool.acquire(FP1);
      sockets[0].state = "reconnecting";

      window.dispatchEvent(new Event("online"));
      await vi.advanceTimersByTimeAsync(0);

      expect(sockets[0].reconnects).toBe(1);
      pool.closeAll();
    });

    it("连着的连接不动", async () => {
      const { pool, sockets } = setup();
      await pool.acquire(FP1);
      sockets[0].state = "connected";

      becomeVisible();
      window.dispatchEvent(new Event("pageshow"));
      await vi.advanceTimersByTimeAsync(0);

      expect(sockets[0].reconnects).toBe(0);
      pool.closeAll();
    });

    it("隐藏时不重连", async () => {
      const { pool, sockets } = setup();
      await pool.acquire(FP1);
      sockets[0].state = "reconnecting";

      setVisibility("hidden");
      document.dispatchEvent(new Event("visibilitychange"));
      await vi.advanceTimersByTimeAsync(0);

      expect(sockets[0].reconnects).toBe(0);
      pool.closeAll();
    });

    it("两个事件接连到达只重连一次", async () => {
      const { pool, sockets } = setup();
      await pool.acquire(FP1);
      sockets[0].state = "reconnecting";

      becomeVisible();
      window.dispatchEvent(new Event("pageshow"));
      await vi.advanceTimersByTimeAsync(0);

      expect(sockets[0].reconnects).toBe(1);
      pool.closeAll();
    });

    /*
      决策 1：回到前台按「在后台待了多久」判连接死活。iOS 后台断连是常态，而浏览器发
      不了 WebSocket ping——一条自称 connected 的 socket 可能早已死掉，等它自己报关闭
      最多要 45 秒。所以隐藏满 5 秒回来一律换新连接，不足 5 秒才信它。
    */
    const hideFor = async (ms: number) => {
      setVisibility("hidden");
      document.dispatchEvent(new Event("visibilitychange"));
      await vi.advanceTimersByTimeAsync(ms);
    };

    it.each([
      ["visibilitychange", () => becomeVisible()],
      [
        "pageshow",
        () => {
          setVisibility("visible");
          window.dispatchEvent(new Event("pageshow"));
        },
      ],
      [
        "online",
        () => {
          setVisibility("visible");
          window.dispatchEvent(new Event("online"));
        },
      ],
    ])(
      "隐藏满 5 秒后经 %s 回来：自称连着的连接也换新",
      async (_name, comeBack) => {
        const { pool, sockets } = setup();
        await pool.acquire(FP1);
        sockets[0].state = "connected";

        await hideFor(5_000);
        comeBack();
        await vi.advanceTimersByTimeAsync(0);

        expect(sockets[0].reconnects).toBe(1);
        pool.closeAll();
      },
    );

    it("隐藏不足 5 秒回来：连着的连接不动", async () => {
      const { pool, sockets } = setup();
      await pool.acquire(FP1);
      sockets[0].state = "connected";

      await hideFor(4_999);
      becomeVisible();
      await vi.advanceTimersByTimeAsync(0);

      expect(sockets[0].reconnects).toBe(0);
      pool.closeAll();
    });

    it("隐藏满 5 秒回来时 visibilitychange 与 pageshow 接连到达只换一次", async () => {
      const { pool, sockets } = setup();
      await pool.acquire(FP1);
      sockets[0].state = "connected";

      await hideFor(6_000);
      becomeVisible();
      window.dispatchEvent(new Event("pageshow"));
      await vi.advanceTimersByTimeAsync(0);

      expect(sockets[0].reconnects).toBe(1);
      pool.closeAll();
    });

    it("连接建起来时页面就在后台：那段时长同样算数", async () => {
      setVisibility("hidden");
      const { pool, sockets } = setup();
      await pool.acquire(FP1);
      sockets[0].state = "connected";

      await vi.advanceTimersByTimeAsync(5_000);
      becomeVisible();
      await vi.advanceTimersByTimeAsync(0);

      expect(sockets[0].reconnects).toBe(1);
      pool.closeAll();
    });

    /*
      isResuming 给账号通道用（决策 4）：有换连接在途时，它那次「切回可见」的全页
      刷新让给「重连成功」那次。账号通道的 visibilitychange 监听装得比池子早，会先
      跑——所以页面一变可见、池子还没处理那个事件时，它就得答 true。
    */
    it("isResuming：从判定要换连接起为真，直到新连接连上", async () => {
      const { pool, sockets } = setup();
      await pool.acquire(FP1);
      sockets[0].state = "connected";
      sockets[0].holdReconnect = true;
      expect(pool.isResuming()).toBe(false);

      await hideFor(5_000);
      expect(pool.isResuming()).toBe(false);
      // 页面已可见、池子的监听者还没跑：此刻问也要答 true。
      setVisibility("visible");
      expect(pool.isResuming()).toBe(true);

      document.dispatchEvent(new Event("visibilitychange"));
      await vi.advanceTimersByTimeAsync(0);
      expect(sockets[0].reconnects).toBe(1);
      expect(pool.isResuming()).toBe(true);

      sockets[0].settleReconnect();
      await vi.advanceTimersByTimeAsync(0);
      expect(pool.isResuming()).toBe(false);
      pool.closeAll();
    });

    it("isResuming：新连接建不起来同样落回 false", async () => {
      const { pool, sockets } = setup();
      await pool.acquire(FP1);
      sockets[0].state = "connected";
      sockets[0].holdReconnect = true;

      await hideFor(5_000);
      becomeVisible();
      await vi.advanceTimersByTimeAsync(0);
      expect(pool.isResuming()).toBe(true);

      sockets[0].settleReconnect(new Error("ticket"));
      await vi.advanceTimersByTimeAsync(0);
      expect(pool.isResuming()).toBe(false);
      pool.closeAll();
    });

    it("isResuming：隐藏不足 5 秒、连接连着时为 false", async () => {
      const { pool, sockets } = setup();
      await pool.acquire(FP1);
      sockets[0].state = "connected";

      await hideFor(1_000);
      setVisibility("visible");
      expect(pool.isResuming()).toBe(false);
      document.dispatchEvent(new Event("visibilitychange"));
      expect(pool.isResuming()).toBe(false);
      pool.closeAll();
    });

    // 页面一直可见、连接只是在照常退避重连：那不是一次「回到前台」，不能借它答 true。
    it("isResuming：一直可见时普通的退避重连不算", async () => {
      const { pool, sockets } = setup();
      await pool.acquire(FP1);
      sockets[0].state = "reconnecting";

      expect(pool.isResuming()).toBe(false);
      pool.closeAll();
    });

    // 登出是终态：回到前台 / 网络恢复都不该再去取票，那只会再拿一次 401。
    it("连接已登出时回到前台不重连", async () => {
      const { pool, sockets } = setup();
      await pool.acquire(FP1);
      sockets[0].state = "signedOut";

      becomeVisible();
      window.dispatchEvent(new Event("online"));
      await vi.advanceTimersByTimeAsync(0);

      expect(sockets[0].reconnects).toBe(0);
      expect(pool.isResuming()).toBe(false);
      pool.closeAll();
    });

    it("closeAll 之后不再响应", async () => {
      const { pool, sockets } = setup();
      await pool.acquire(FP1);
      sockets[0].state = "reconnecting";
      pool.closeAll();

      becomeVisible();
      await vi.advanceTimersByTimeAsync(0);

      expect(sockets[0].reconnects).toBe(0);
    });
  });
});

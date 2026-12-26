/**
 * 一个账号一条中继 WebSocket，一个目标一条虚拟通道。
 *
 * 为什么需要它:`RelayClient` 自己在一条通道上按 request id 多路复用，可那是
 * **一条通道之内**的复用；跨功能没有任何东西在管。此前详情页、目录选择器、技能面板、
 * 引擎设置、派发各自 `new RelayClient`，于是同一台 agentred 在同一个页面上会有好几条
 * 物理连接，每条都要重取一次票、重升级一次 WS、再重握一次 `auth.account`。
 *
 * 本轮把这件事推到底（决策 10 + 13）：目标从连接级降到通道级之后，连接本身不再有
 * 目标，于是**同时观察 N 台机器上的对话也只有一条 socket**，账号信号那条从前独立的
 * 连接也并进来（保留通道）。池子因此按**账号**索引连接、按**目标**索引通道。
 *
 * 空闲宽限只管普通通道：最后一个使用方走了之后那条**通道**留一段宽限再关，一次性
 * 调用（点开一次技能面板）因此不会在通道刚开好就把它关掉。**连接不受宽限管**——
 * 信号通道是一个永不释放的使用方，所以「零台机器在线时 socket 数仍是 1」，只有登出
 * （closeAll）才收掉它。
 *
 * 关的权力只在池子手里。使用方拿到的是一份租约，`release()` 说的是「我不用了」，
 * 不是「关掉它」——旧代码里那些 `finally { client.close() }` 一旦共享就会把别人正在
 * 收事件的通道关掉。
 */
import type {
  AutonomousTurnStartedFrame,
  TurnStartedFrame,
  BackgroundWorkFrame,
  EventFrame,
  RunResultDoneFrame,
} from "@agentre-hub/agentre-wire";

import {
  RelayClient,
  type MessageQueueFrame,
  type RelayClientOptions,
  type RelayState,
} from "@/lib/relayClient";
import {
  RelayConnection,
  type RelayConnectionOptions,
} from "@/lib/relayConnection";
import { ensureRelayTicket, type RelayTicket } from "@/lib/relayTicket";
import { relayClientUrl } from "@/lib/relayUrl";

/** 空闲宽限：与 Go 侧 ConnPool 的 idleTimeout 同值。 */
const DEFAULT_IDLE_GRACE_MS = 30_000;

/**
 * 票剩这么多寿命之内就当它不能用了，重换一张。
 *
 * 留这一段余量是因为票是**发出去之前**取的：握手要走一个往返才到 agentred，而它按
 * 自己的钟判过期。贴着到期线用一张票，等于把这次握手押在两台机器的时钟差上。
 */
const TICKET_RENEW_MARGIN_MS = 30_000;

/**
 * 在后台待满这么久回来，就不信那条连接还活着了（决策 1）。
 *
 * 中继协议里没有服务端自己应答的消息，浏览器也发不了 WebSocket ping，判不了一条
 * 自称 connected 的 socket 是不是早已死掉；而 iOS 把页面放进后台时断连是常态，死连接
 * 要等最多 45 秒才自己报关闭。猜错的代价是一次多余的重连（约 1 秒、界面不清空）。
 */
const FOREGROUND_REPLACE_AFTER_MS = 5_000;

/**
 * 一个使用方的收件口。全是可选的：一次性调用只是想借条通道发个请求，什么都不听。
 */
export interface RelayListener {
  /** 第二个参数是这一帧发生的时刻，见 `NotificationHandlers.onEvent`。 */
  onEvent?: (frame: EventFrame, createtime?: number) => void;
  /** 预览帧那一路（逐 token 呈现），见 `NotificationHandlers.onPreviewEvent`。 */
  onPreviewEvent?: (frame: EventFrame, createtime?: number) => void;
  onRunResultDone?: (frame: RunResultDoneFrame, createtime?: number) => void;
  onAutonomousTurnStarted?: (
    frame: AutonomousTurnStartedFrame,
    createtime?: number,
  ) => void;
  /** 客户端要的那一轮开始了，见 `NotificationHandlers.onTurnStarted`。 */
  onTurnStarted?: (frame: TurnStartedFrame, createtime?: number) => void;
  /** 见 `NotificationHandlers.onBackgroundWork`。 */
  onBackgroundWork?: (frame: BackgroundWorkFrame) => void;
  /** 见 `NotificationHandlers.onMessageQueue`；借到通道时手里的几份当场补一遍。 */
  onMessageQueue?: (frame: MessageQueueFrame) => void;
  onStateChange?: (state: RelayState) => void;
  /** 对端按协议版本拒了这条通道的握手，见 `RelayClientOptions.onHandshakeRejected`。 */
  onHandshakeRejected?: (detail: string) => void;
  /** 下一次自动重试排在哪个时刻，见 `RelayClientOptions.onNextRetryAt`。 */
  onNextRetryAt?: (at: number | null) => void;
}

/** 一份租约。 */
export interface RelayLease {
  readonly client: RelayClient;
  readonly ticket: RelayTicket;
  release(): void;
}

export interface RelayClientPoolDeps {
  idleGraceMs?: number;
  ensureTicket?: () => Promise<RelayTicket>;
  /** 账号级连接的 URL。上面没有目标（决策 10）。 */
  connectionUrl?: () => string;
  createConnection?: (opts: RelayConnectionOptions) => RelayConnection;
  createClient?: (opts: RelayClientOptions) => RelayClient;
}

export interface AcquireOptions {
  /**
   * 等这条通道**握完手**再交出租约，默认 true。
   *
   * 一次性调用要 true：拿到就发请求，没连上等于白发。长连接的使用方（详情页）要
   * false —— 它不等，拿到 client 就挂上去，首次连不上交给连接自己退避重连、页面从
   * `onStateChange` 读到 "reconnecting"。等连上再交付会把这条路堵死：首次失败当场
   * 被说成 "disconnected"（横幅写「已经不再自动重试」），而它明明正在重试。
   */
  waitForConnect?: boolean;
}

/** 一条虚拟通道上的租户。 */
interface Entry {
  target: string;
  client: RelayClient;
  listeners: Set<RelayListener>;
  refs: number;
  idle: ReturnType<typeof setTimeout> | null;
  /** 这条通道的首次握手。`waitForConnect` 那一档等的就是它。 */
  ready: Promise<void>;
}

/** 账号信号那一路的订阅者。 */
export interface RelaySignalSubscriber {
  onSignal?: (payload: Uint8Array) => void;
  onSignalClosed?: () => void;
  onStateChange?: (state: RelayState) => void;
}

export class RelayClientPool {
  private readonly idleGraceMs: number;
  private readonly ensureTicket: () => Promise<RelayTicket>;
  private readonly connectionUrl: () => string;
  private readonly createConnection: (
    opts: RelayConnectionOptions,
  ) => RelayConnection;
  private readonly createClient: (opts: RelayClientOptions) => RelayClient;

  /** 这个账号此刻那条连接。至多一条。 */
  private connection: RelayConnection | null = null;
  private connectionTicket: RelayTicket | null = null;
  private connecting: Promise<{
    connection: RelayConnection;
    ticket: RelayTicket;
  }> | null = null;

  private readonly entries = new Map<string, Entry>();
  /** 正在建的那一条通道。并发 acquire 共用它，不抢建第二条。 */
  private readonly pending = new Map<string, Promise<Entry>>();
  private readonly signalSubscribers = new Set<RelaySignalSubscriber>();
  /** 前台恢复那一次重连正在途中：两个事件接连到达不重复重连。 */
  private resuming = false;
  /** 页面这一次是什么时候转到后台的；可见时为 null。回到前台时据它判连接死活。 */
  private hiddenAt: number | null = null;
  private stopForegroundWatch: (() => void) | null = null;

  constructor(deps: RelayClientPoolDeps = {}) {
    this.idleGraceMs = deps.idleGraceMs ?? DEFAULT_IDLE_GRACE_MS;
    this.ensureTicket = deps.ensureTicket ?? ensureRelayTicket;
    this.connectionUrl = deps.connectionUrl ?? relayClientUrl;
    this.createConnection =
      deps.createConnection ?? ((opts) => new RelayConnection(opts));
    this.createClient = deps.createClient ?? ((opts) => new RelayClient(opts));
  }

  /**
   * 借一条到某个目标的通道。`target` 是 `conversation:<uuid>` 或
   * `machine:<fingerprint>`（见 relayTarget 的入口分流）。
   */
  async acquire(
    target: string,
    listener: RelayListener = {},
    options: AcquireOptions = {},
  ): Promise<RelayLease> {
    const entry = await this.entryFor(target);
    entry.listeners.add(listener);
    entry.refs++;
    this.cancelIdle(entry);

    let released = false;
    const scheduleIdle = () => this.scheduleIdle(entry);
    const ticket = this.connectionTicket;
    const lease: RelayLease = {
      get client() {
        return entry.client;
      },
      get ticket() {
        return ticket as RelayTicket;
      },
      release() {
        // 幂等：重复 release 不能把别人的引用一起扣掉。React 的 cleanup 在
        // StrictMode 下会跑两遍，这不是理论情况。
        if (released) return;
        released = true;
        entry.listeners.delete(listener);
        entry.refs--;
        if (entry.refs <= 0) scheduleIdle();
      },
    };

    // 状态变化是**事件**，而这条通道可能早就连上了（切走再切回来时借到的正是它）：
    // `RelayClient.setState` 相同值直接早退，此后再也不会说话，于是新监听者永远停在
    // 自己的初值「连接中」。所以交出租约时把当下的状态当场补一遍——信号那一路
    // （subscribeSignals）早就这么做了，普通通道漏了这一下。
    listener.onStateChange?.(entry.client.state);
    // 倒计时同理：排着的那次重试早就报过了，新监听者等不到它。
    listener.onNextRetryAt?.(entry.client.nextRetryAt ?? null);
    // 队列也是：执行端只在变化与接上时发，而接上每个客户端只做一次。
    for (const frame of entry.client.messageQueues?.() ?? []) {
      listener.onMessageQueue?.(frame);
    }

    if (options.waitForConnect === false) return lease;
    // 已经连着就不必等那个早已落定的首次握手：它可能是一次**失败**的首次握手，
    // 而客户端此后自己重连上了 —— 拿它判断会把一条好通道说成连不上。
    if (entry.client.state === "connected") return lease;
    try {
      await entry.ready;
    } catch (err) {
      lease.release();
      // 没人再用的失败条目当场摘掉，别让它在空闲宽限里继续被下一个人捡到。
      if (entry.refs <= 0) this.evict(entry);
      throw err;
    }
    return lease;
  }

  /**
   * 从头再连一次：换掉底下那条 socket。
   *
   * 换的是**连接**而不是某一条通道：这个账号只有一条 socket，一台机器连不上多半是
   * 它出了问题。通道与引用计数原样留着——每条通道在新 socket 上重新声明目标、重做
   * 自己的握手。
   *
   * 池子里压根没有这条通道（票根本没换到、连接没建出来）时交回 false，调用方据此
   * 退回「整只 effect 从取票重跑」那条兜底路。
   */
  async reconnect(target: string): Promise<boolean> {
    const entry = this.entries.get(target);
    if (!entry || !this.connection) return false;
    // 票由连接自己的 refreshCredentials 去换：它换票期间说「连接中」、401 时转登出态。
    // 在这里另换一张，那次的 401 就落在了连接看不见的地方。
    await this.connection.reconnect();
    // 通道级失败（目标不存在 / 离线 / 转发失败）只关掉这一条通道，它随即从连接的
    // 通道表里消失——换 socket 只重新声明表里还在的那些，带不回它。所以这里显式
    // 让它重开；通道还在时 reopen 是空操作（那一路的握手由通道的 onOpen 负责）。
    entry.ready = entry.client.reopen();
    entry.ready.catch(() => {});
    return true;
  }

  /**
   * 收掉这条连接与它上面的全部通道。
   *
   * 生产里登出走的是整页跳转（UserMenu 的 `window.location.assign("/login")`），
   * 页面连同这条 socket 一起没了；这里是**显式**的那条拆卸路径，用例据它复位。
   */
  closeAll(): void {
    for (const entry of [...this.entries.values()]) {
      this.cancelIdle(entry);
      entry.client.close();
    }
    this.entries.clear();
    this.pending.clear();
    this.connection?.close();
    this.connection = null;
    this.connectionTicket = null;
    this.connecting = null;
    this.stopForegroundWatch?.();
    this.stopForegroundWatch = null;
  }

  /**
   * 订阅账号信号那条保留通道（决策 13）。
   *
   * 它是这条连接的**永不释放的使用方**：订阅会把连接建起来，退订**不**关掉它。
   * 「零台机器在线时 socket 总数仍是 1」就是这么来的——空闲宽限只管普通通道。
   */
  subscribeSignals(
    onSignal: (payload: Uint8Array) => void,
    subscriber: Omit<RelaySignalSubscriber, "onSignal"> = {},
  ): () => void {
    const entry: RelaySignalSubscriber = { onSignal, ...subscriber };
    this.signalSubscribers.add(entry);
    void this.ensureConnection()
      .then(({ connection }) => {
        // 连接可能早就连上了（这条 socket 是账号级共用的）：状态变化是**事件**，
        // 后来的订阅者等不到它。不补这一下，它会一直以为信号那一路不在，于是
        // 永远跑兜底轮询——功能仍然正确，只是每 30 秒白拉一遍。
        if (connection.state === "connected")
          entry.onStateChange?.("connected");
      })
      .catch(() => {
        // 票取不到 / 连不上：信号那一路本来就允许不在，调用方退回 30 秒轮询。
        entry.onSignalClosed?.();
      });
    return () => {
      this.signalSubscribers.delete(entry);
    };
  }

  /**
   * 回到前台的那次换连接是否已判定或正在途中：从判定那一刻起，到新连接连上或建
   * 不起来为止（决策 4 的依据）。
   *
   * 「已判定」包括池子还没来得及处理的那一下：页面刚从后台转为可见、可见性事件还
   * 排在别的监听者后面时，这里按池子即将做出的判断作答——账号通道的
   * visibilitychange 监听装得比池子早，会先跑。一直可见时照常的退避重连不算。
   */
  isResuming(): boolean {
    if (this.resuming) return true;
    return this.hiddenAt !== null && this.foregroundWillReconnect();
  }

  // ── 内部 ──────────────────────────────────────────────────────────────

  private ensureConnection(): Promise<{
    connection: RelayConnection;
    ticket: RelayTicket;
  }> {
    if (this.connection && this.connectionTicket) {
      return Promise.resolve({
        connection: this.connection,
        ticket: this.connectionTicket,
      });
    }
    if (this.connecting) return this.connecting;
    const building = (async () => {
      const ticket = await this.mintTicket();
      const connection = this.createConnection({
        url: this.connectionUrl(),
        jwt: ticket.accessToken,
        // 重拨之前一定换新的：走到这里说明上一张要么连不上、要么被服务端拒了，
        // 而它此刻可能还没到期——`freshTicket` 会把它当成还能用。
        refreshCredentials: async () => {
          const fresh = await this.mintTicket();
          return { url: this.connectionUrl(), jwt: fresh.accessToken };
        },
        onStateChange: (state) => this.fanOutSignalState(state),
      });
      this.connection = connection;
      this.watchForeground();
      connection.subscribeSignals({
        onSignal: (payload) => {
          for (const s of [...this.signalSubscribers]) s.onSignal?.(payload);
        },
        onSignalClosed: () => {
          for (const s of [...this.signalSubscribers]) s.onSignalClosed?.();
        },
      });
      // 握手在这里**发起**但不在这里等：等不等由每个使用方自己说。
      const ready = connection.connect();
      ready.catch(() => {});
      return { connection, ticket };
    })().finally(() => {
      this.connecting = null;
    });
    // 连不上就不留在池子里：留着的话这一屏里永远打不开，而用户手里的「重试」
    // 会变成一颗每次都复读同一句失败的按钮。
    building.catch(() => {
      this.connection = null;
      this.connectionTicket = null;
    });
    this.connecting = building;
    return building;
  }

  /**
   * 前台恢复：页面切回可见（`visibilitychange` 变可见）、`pageshow`（含 bfcache 恢复）
   * 或网络恢复（`online`）时立即重连，不等退避——后台里 socket 多半已死、定时器也被
   * 节流；断网期间攒下的退避则能长到 15–30 秒。
   *
   * 在后台待满 FOREGROUND_REPLACE_AFTER_MS 回来的，连着的也换（决策 1）；不足的信它，
   * 只重连不是 open 的那条——之后它若断开，页面可见，连接自己立即重拨（决策 2）。
   * 每次重连都在 refreshCredentials 里现换一张票：一张票只换一条连接。
   * 各通道在新 socket 上走原有的 onOpen 补齐路径。
   * 只在连接建出来时装一次，`closeAll` 时拆掉。
   */
  private watchForeground(): void {
    if (this.stopForegroundWatch || typeof document === "undefined") return;
    // 连接是在后台建起来的：那段时长从这里算起。登出（closeAll）前留下的那一次不作数。
    this.hiddenAt = document.visibilityState === "hidden" ? Date.now() : null;
    const onForeground = () => {
      if (document.visibilityState === "hidden") {
        this.hiddenAt ??= Date.now();
        return;
      }
      const connection = this.connection;
      const decided = this.foregroundWillReconnect();
      this.hiddenAt = null;
      if (!connection || !decided) return;
      this.resuming = true;
      connection
        .reconnect()
        .catch(() => {
          // 取票失败 / 新连接拨不通：连接自己照现有的退避接着重试。
        })
        .finally(() => {
          this.resuming = false;
        });
    };
    document.addEventListener("visibilitychange", onForeground);
    window.addEventListener("pageshow", onForeground);
    window.addEventListener("online", onForeground);
    this.stopForegroundWatch = () => {
      document.removeEventListener("visibilitychange", onForeground);
      window.removeEventListener("pageshow", onForeground);
      window.removeEventListener("online", onForeground);
    };
  }

  /**
   * 页面此刻可见的话，前台恢复会不会换连接。纯判断，不动任何状态：前台事件与
   * isResuming 共用它，两边因此不会各说各话。
   */
  private foregroundWillReconnect(): boolean {
    const connection = this.connection;
    if (!connection || this.resuming) return false;
    if (typeof document === "undefined") return false;
    if (document.visibilityState === "hidden") return false;
    const longAway =
      this.hiddenAt !== null &&
      Date.now() - this.hiddenAt >= FOREGROUND_REPLACE_AFTER_MS;
    // 登出是终态：回到前台再去换票只会再拿一次 401。
    if (connection.state === "signedOut") return false;
    if (longAway) return true;
    // connecting：首次握手 / 一次重连已在途中。
    return (
      connection.state !== "connected" && connection.state !== "connecting"
    );
  }

  /**
   * 一张**此刻还能用**的票。还够用就是手上这张，不够了就现换一张。
   *
   * 这是通道握手的凭据来源。握手不是只做一次（换 socket 重做、通道重开重做、后开的
   * 每条通道各做一次），而票只活两分钟；把建通道那一刻那张一直用下去，几分钟之后
   * 每次握手都会被 agentred 判成 `account credential expired`，那条通道从此停在
   * 「重连中…」不动。
   *
   * 换回来的这张同时归连接用（`connectionTicket`）：一次换 socket 后 N 条通道各自
   * 重做握手，它们共用刚换的这一张，而不是各发一次 POST。
   */
  private freshTicket(): Promise<RelayTicket> {
    const current = this.connectionTicket;
    if (current && current.expiresAt - Date.now() > TICKET_RENEW_MARGIN_MS) {
      return Promise.resolve(current);
    }
    return this.mintTicket();
  }

  /**
   * 换一张新票，并把它记成这条连接手上那张。
   *
   * 这里**不**做在途去重。同时换两张票的代价只是多一次 POST；而记住「正在换的那
   * 一张」的代价是：那一次要是永远不回（取票的请求挂住），此后每一次握手都在等
   * 一个不会落定的东西，整条线从此停摆——比多发一次请求贵得多。
   */
  private mintTicket(): Promise<RelayTicket> {
    return this.ensureTicket().then((ticket) => {
      this.connectionTicket = ticket;
      return ticket;
    });
  }

  private fanOutSignalState(state: RelayState): void {
    for (const subscriber of [...this.signalSubscribers]) {
      subscriber.onStateChange?.(state);
    }
  }

  private entryFor(target: string): Promise<Entry> {
    const live = this.entries.get(target);
    if (live) return Promise.resolve(live);
    const inFlight = this.pending.get(target);
    if (inFlight) return inFlight;

    const building = this.open(target).finally(() => {
      this.pending.delete(target);
    });
    building.catch(() => this.entries.delete(target));
    this.pending.set(target, building);
    return building;
  }

  private async open(target: string): Promise<Entry> {
    const { connection } = await this.ensureConnection();
    const entry: Entry = {
      target,
      listeners: new Set(),
      refs: 0,
      idle: null,
      // build 要读 entry 才能扇出，所以先占位、建好再填。
      client: null as unknown as RelayClient,
      ready: Promise.resolve(),
    };
    entry.client = this.build(entry, connection);
    this.entries.set(target, entry);
    entry.ready = entry.client.connect();
    entry.ready.catch(() => {});
    return entry;
  }

  private evict(entry: Entry): void {
    this.cancelIdle(entry);
    if (this.entries.get(entry.target) !== entry) return;
    this.entries.delete(entry.target);
    entry.client.close();
  }

  /**
   * 建一条通道，并把它的四个回调接到 entry 的监听者集合上。
   *
   * 扇出读的是 `entry.listeners` 而不是构造那一刻的快照：`RelayClientOptions` 的回调
   * 是构造期单值，共享之后必须变成一个集合，否则后来的使用方要么收不到、要么把前一个
   * 覆盖掉。
   */
  private build(entry: Entry, connection: RelayConnection): RelayClient {
    // 变参而不是单参：事件那三口现在还带一个「这一帧什么时候发生的」，而
    // onStateChange 仍是单参 —— 转发原样把收到的实参转出去，不逐个数。
    const fanout =
      <A extends unknown[]>(
        pick: (l: RelayListener) => ((...args: A) => void) | undefined,
      ) =>
      (...args: A) => {
        for (const listener of [...entry.listeners]) pick(listener)?.(...args);
      };
    return this.createClient({
      connection,
      target: entry.target,
      // 现取而不是把手上这张记下来：这条通道的握手会一次次重做，而票只活两分钟。
      credential: () => this.freshTicket().then((t) => t.accessToken),
      onEvent: fanout<[EventFrame, number?]>((l) => l.onEvent),
      onPreviewEvent: fanout<[EventFrame, number?]>((l) => l.onPreviewEvent),
      onRunResultDone: fanout<[RunResultDoneFrame, number?]>(
        (l) => l.onRunResultDone,
      ),
      onAutonomousTurnStarted: fanout<[AutonomousTurnStartedFrame, number?]>(
        (l) => l.onAutonomousTurnStarted,
      ),
      onTurnStarted: fanout<[TurnStartedFrame, number?]>(
        (l) => l.onTurnStarted,
      ),
      onBackgroundWork: fanout<[BackgroundWorkFrame]>(
        (l) => l.onBackgroundWork,
      ),
      onMessageQueue: fanout<[MessageQueueFrame]>((l) => l.onMessageQueue),
      onStateChange: fanout<[RelayState]>((l) => l.onStateChange),
      onHandshakeRejected: fanout<[string]>((l) => l.onHandshakeRejected),
      onNextRetryAt: fanout<[number | null]>((l) => l.onNextRetryAt),
    });
  }

  private scheduleIdle(entry: Entry): void {
    this.cancelIdle(entry);
    entry.idle = setTimeout(() => {
      entry.idle = null;
      // 宽限期间又有人来过就不关了：refs 是当下的真相，定时器只是个提醒。
      if (entry.refs > 0) return;
      if (this.entries.get(entry.target) !== entry) return;
      this.entries.delete(entry.target);
      entry.client.close();
    }, this.idleGraceMs);
  }

  private cancelIdle(entry: Entry): void {
    if (entry.idle === null) return;
    clearTimeout(entry.idle);
    entry.idle = null;
  }
}

/** 全应用共用的那一个池子。 */
export const relayClientPool = new RelayClientPool();

/** 借一条到某个目标的通道。用完 `release()`。 */
export function acquireRelayClient(
  target: string,
  listener?: RelayListener,
  options?: AcquireOptions,
): Promise<RelayLease> {
  return relayClientPool.acquire(target, listener, options);
}

/**
 * 借一条通道跑一次请求，跑完还回去。
 *
 * 一次性调用的那几处（技能面板 / 引擎设置 / 本地路径 / 写模型目标）用它：与此前
 * `new RelayClient(...) → connect → request → close` 的差别只有一个——它不关通道，
 * 所以详情页开着的时候这些调用直接搭现成的那条。
 */
export async function withRelayClient<T>(
  target: string,
  fn: (client: RelayClient) => Promise<T>,
): Promise<T> {
  const lease = await acquireRelayClient(target);
  try {
    return await fn(lease.client);
  } finally {
    lease.release();
  }
}

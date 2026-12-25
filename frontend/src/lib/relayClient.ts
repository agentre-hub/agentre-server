/**
 * 一条**虚拟通道**上的中继客户端:对通道那一头的那台机器说 wire 协议。
 *
 * socket 不归它:账号级连接由 RelayConnection 持有,一个账号一条(决策 10 + 13),
 * 这里只借它开一条通道并声明目标(`conversation:<uuid>` 或 `machine:<fingerprint>`)。
 * 从前这里自己拨 socket,于是同时看三台机器就是三条物理连接。
 *
 * 职责(测试接缝 2,Go 侧对照 internal/daemon/client/client_test.go):
 *  1. 多路复用:一条通道上并发多个 typed Protobuf RPC 请求,按 id 路由响应,不串道。
 *  2. 断线补齐:连接重连后,对关注的对话 attach(显式接管)→ 按 seq 游标 pull,
 *     补齐的通知与实时通知走**同一套去重**(seq ≤ 游标即重复,只应用一次)。
 *  3. attach 幂等:同一对话重复 attach 不重复发请求,成功后走缓存。
 *
 * 鉴权:握手是**逐通道**的(auth.account)——一条连接上的两条通道接的是两台不同的
 * 机器,各自要向自己那台出示凭据。
 */
import {
  DefaultSessionPullLimit,
  ErrCodeProtocolVersion,
  PROTOCOL_VERSION,
  type AnyRpcMethod,
  type EventFrame,
  type DurableNotification,
  type RunResultDoneFrame,
  type SessionAttachResult,
  type AutonomousTurnStartedFrame,
  type TurnStartedFrame,
  type BackgroundWorkFrame,
  type MessageQueueNotificationFrame,
  type QueuedMessageValue,
  type ProtobufRpcFrame,
  type PluginCallConnection,
  type PluginCallNotification,
  type RpcNotificationBody,
  eventCaseOfKind,
  eventKindOfCase,
  NotifyAutonomousTurnDone,
  NotifyAutonomousTurnEvent,
  NotifyAutonomousTurnStarted,
  NotifyTurnStarted,
  NotifyEvent,
  NotifyRunResultDone,
  ProtobufRpcCodec,
  encodeRpcCancel,
  encodeRpcMethodRequest,
  rpcMethods,
} from "@agentre-hub/agentre-wire";
import type {
  MessageQueueEntry,
  MessageQueueSnapshot,
} from "@agentre-hub/agentre-ui";
import type { MessageInitShape, MessageShape } from "@bufbuild/protobuf";
import { base64Encode } from "@bufbuild/protobuf/wire";

import { RedialTimer } from "@/lib/redialTimer";
import { backoffDelay } from "@/lib/relayBackoff";
import {
  isSignedOutError,
  type RelayChannelHandle,
  type RelayConnection,
  type RelayState,
} from "@/lib/relayConnection";

export type { RelayState } from "@/lib/relayConnection";

export class RelayError extends Error {
  constructor(
    public code: number,
    message: string,
    public raw?: unknown,
  ) {
    super(message);
    this.name = "RelayError";
  }

  /**
   * 这条请求一个字节都没离开本机（没有通道、或 send 同步抛出）。码 -1 还被超时 /
   * 断开 / 关闭共用，那几种**可能已送达**；只有带这个记号的才能对用户说「重发是干净的」。
   */
  notSent = false;

  /**
   * 等应答超时：帧已经交出去、一直没等到回执（可能已送达）。认它靠这个记号，不靠消息
   * 文字——那句是给诊断看的，改一个字就会让各处的超时判定悄悄失效。
   */
  timedOut = false;
}

/** 造一个「等应答超时」的 RelayError，记号与码在一处定下。 */
export function relayRequestTimeoutError(): RelayError {
  const err = new RelayError(-1, "relay: 请求超时", null);
  err.timedOut = true;
  return err;
}

/** 造一个「没发出去」的 RelayError，记号与码在一处定下。 */
function notSentError(raw: unknown): RelayError {
  const err = new RelayError(-1, "relay: 连接未就绪", raw);
  err.notSent = true;
  return err;
}

/**
 * 只用到「发一次请求」这一步的宿主端口。远端目录浏览、文件预览、桌面端本机路径
 * 三个 adapter 的入参都是这个形状——一份声明，三处复用。
 */
export type RelayCaller = { request: RelayClient["request"] };

/** 没有 client 时如实给「连接未就绪」的一档，不抛一个说不清的 TypeError。 */
export function disconnected(): RelayError {
  return notSentError(null);
}

/** 一条对话此刻排队中与未发送的消息，总是完整的一份。 */
export interface MessageQueueFrame {
  conversationId: string;
  snapshot: MessageQueueSnapshot;
}

/**
 * 通知的三个投递口。RelayClientOptions 自己就是它的一个实现 —— 因此 server 镜像交出
 * 的历史帧走的是**与实时同一条**解帧与投递路径(applyDurableFrames),而不是另写一份。
 */
export interface NotificationHandlers {
  /**
   * 实时与补齐的事件帧,去重后投递。
   *
   * 第二个参数是这一帧**发生**的时刻(Unix 毫秒),不是收到它的时刻 —— 两者只在实时
   * 那条路上相等。补齐带的是原点报的时刻(server 镜像的一页 / 客户端自己回机器补的
   * 那一页都带),实时帧没有可带的,就是此刻。三条路只有这一层同时认得,所以分流在
   * 这里做,不让每个宿主各判一次。
   *
   * 0 = 那一端没有报时刻。0 一路读作「不知道」,渲染成不显示时间;补一个当下
   * 会给一条两天前的对话盖上今天的时间。
   *
   * 参数**可选**:说不上时刻的调用方(测试替身、别的合成路径)就是不传,由读者当 0
   * 处理 —— 强制它们编一个数出来,编出来的只会是假的。
   */
  onEvent?: (frame: EventFrame, createtime?: number) => void;
  /**
   * **预览帧**里那条事件：逐 token 增量与过场状态，即时呈现用。
   *
   * 与 `onEvent` 分开一口，是因为两者说的不是同一件事，而消费方分得出来才不会把同一
   * 段话渲染两遍：预览帧不带 seq、不入转录、丢失即丢失，只用于呈现；转录与游标的唯一
   * 来源是持久帧（`onEvent`）。协议 0.2.0 的分工，与 Go 侧 remote.PreviewSink 同源。
   *
   * 不接这一口就等于丢弃预览帧 —— 那时转录仍然对，只是按**块**刷新而不是逐 token。
   */
  onPreviewEvent?: (frame: EventFrame, createtime?: number) => void;
  onRunResultDone?: (frame: RunResultDoneFrame, createtime?: number) => void;
  onAutonomousTurnStarted?: (
    frame: AutonomousTurnStartedFrame,
    createtime?: number,
  ) => void;
  /**
   * 客户端要的那一轮开始了（wire 2026-09-02 新增）。
   *
   * 与 `onAutonomousTurnStarted` 分开一口，因为两者说的不是同一件事：那一条是后台
   * 任务替用户开的一轮，这一条可能就是**本浏览器**刚发的那条消息（daemon 扇给这条
   * 会话的全部订阅者，发起方自己也在里面）。读者据此自己判要不要动。
   */
  onTurnStarted?: (frame: TurnStartedFrame, createtime?: number) => void;
  /** 主对话之外还在跑的工作变了，总是完整的当前值；没有号，接上时必来一次。 */
  onBackgroundWork?: (frame: BackgroundWorkFrame) => void;
  /**
   * 排队消息变了；没有号，接上时必来一次。只走实时这一路，比手里那份旧的已经丢掉。
   * 后来才挂上的读者读 `RelayClient.messageQueue`。
   */
  onMessageQueue?: (frame: MessageQueueFrame) => void;
}
export interface RelayClientOptions extends NotificationHandlers {
  /**
   * 共用的那条账号级连接。这个客户端跑在它的**一条虚拟通道**上（决策 10）：
   * 从前每个客户端自己开一条 socket，于是同时看三台机器就是三条。
   */
  connection: RelayConnectionLike;
  /**
   * 这条通道的目标：`conversation:<uuid>` 或 `machine:<fingerprint>`
   * （见 relayTarget 的入口分流）。服务端据此把这条通道接到承载它的机器上。
   */
  target: string;
  /**
   * 出示给 daemon 的账号凭据（auth.account）的**来源**。握手是**逐通道**的：一条
   * 连接上的两条通道接的是两台不同的机器，各自要向自己那台出示凭据。
   *
   * 是个来源而不是一个值：中继票只活两分钟（server 的 relayTicketTTL），而握手
   * 会一次次重做——换 socket 之后重做、通道被单独关掉后重开时重做、同一条连接上
   * 后开的每条通道各做一次。记住建通道那一刻那张票、以后每次都出示它，几分钟后
   * 就是 `account credential expired`，而那条通道从此停在「重连中…」再也不动。
   */
  credential: () => string | Promise<string>;
  onStateChange?: (state: RelayState) => void;
  /**
   * 对端按**协议版本**拒绝了这条通道的握手，参数是它自己那句说明。
   *
   * 与 `onStateChange` 分开，因为它说的不是「连上没有」而是「为什么永远连不上」：
   * 这一档不会自愈（对端拿 wire 的 `ErrCodeProtocolVersion` 拒的），页面据此换一套说法与出路，
   * 而不是继续画那个承诺「会自己回来」的转圈。
   */
  onHandshakeRejected?: (detail: string) => void;
  /**
   * 下一次自动重试（重拨连接 / 重做握手 / 重开通道）排在哪个时刻（Unix 毫秒）；
   * 没排着时是 null。只在变了的时候调用。界面据此画「下次自动重试 N 秒后」。
   */
  onNextRetryAt?: (at: number | null) => void;
}

/** 单次请求的选项。 */
export interface RelayRequestOptions {
  signal?: AbortSignal;
  /**
   * 这一条等应答的上限，默认 RequestTimeoutMs。一帧要传很久的请求（大图上传）用它
   * 放宽，免得一次正在进行的上传被判成超时；传 `null` 表示不设执行超时（例如
   * `pluginCallOpen`：工具可能等待人工审批，断线另由传输层收口）。
   */
  timeoutMs?: number | null;
  /**
   * 这一帧往外传的进度（规格 2026-11-25 决策 C4）。写出那一刻报一次，此后随 socket
   * 缓冲排空推进，`sent === total` 那一次是最后一次。连接报不出缓冲时写出即报满。
   *
   * 传了它，这条请求还多一层判据：帧还没发完时 socket 自己断了，对端不可能收到整帧，
   * 落定成「还没发出去」（`notSent`），而不是「可能已送达」。
   */
  onUpload?: (progress: UploadProgress) => void;
}

/** 一帧已经交给网络的字节与它的总字节（含信封）。 */
export interface UploadProgress {
  sent: number;
  total: number;
}

/** 上传进度多久看一次缓冲。 */
const UploadPollMs = 100;

/**
 * 服务端判死一条虚拟通道时给的码里，**下一秒就可能不成立**的那两个（
 * `relay_svc/target.go` 的 `ChannelCodeTargetOffline` / `ChannelCodeForwardFailed`）。
 *
 * 它们与「目标不存在 / 不成形 / 不许寻址」分开，是因为那三个说的是这条通道**永远**
 * 开不起来，而这两个说的只是「此刻这条通道投不出去」：机器还在册、账号也没变，缺的
 * 只是一条新通道。agentred 重启就走这一路 —— 通道的鉴权状态活在它那条 websocket 上，
 * 换一条之后旧通道在它那侧根本不存在（帧总线按 ConnID 判死，见 relay_svc 的
 * `streamKey`），而机器本身几秒后就回来了。
 *
 * 数值与服务端逐字对齐由 `relay-channel-contract.test.ts` 守着：这一份是复述，改了
 * 那边这里不会自己变红。
 */
export const TransientChannelCodes = new Set([-32011, -32012]);

/**
 * 一次中继 RPC 等应答的上限。
 *
 * 有这个数是因为**没有它的时候请求永不落定**：帧总线在拥塞时会把一条通道排着的帧
 * 整个丢掉（`relay_svc/fanout.go` 的 enqueue），它给自己的交代是「在飞的 RPC 会
 * 超时，调用方重试」——而这一侧此前压根没有超时，那句交代对浏览器不成立。丢掉的若
 * 是装载那一遍的 `session.list`，这一屏的 `summary` 就永远停在 null，而输入框照常
 * 可用：发出去的每一条都落进「还没发出去」，页面上没有任何东西在动。
 *
 * 30s 是「慢」与「没了」的分界，不是性能预算：这条链路上的 RPC 全是控制面的一问一
 * 答（开一轮、要一页历史、列一条会话），真正长跑的东西走通知，不占应答。取得宽是
 * 为了不把一次慢往返误判成掉线——误判的代价是气泡说「可能已经送达」，比永远挂着好，
 * 但也不是免费的。
 */
export const RequestTimeoutMs = 30_000;

/**
 * RelayClient 用得到的那一小块连接能力（ISP）。后两项可选：不提供的替身按「没有
 * 排着的重拨、不判死连接」处理。
 */
export type RelayConnectionLike = Pick<
  RelayConnection,
  "state" | "connect" | "openChannel"
> &
  Partial<
    Pick<
      RelayConnection,
      "nextRetryAt" | "noteRequestTimeout" | "bufferedAmount" | "bytesWritten"
    >
  >;

interface PendingRequest {
  method: AnyRpcMethod;
  resolve: (value: unknown) => void;
  reject: (err: unknown) => void;
  cleanup?: () => void;
  /** 这一帧还有多少字节没交给网络（只有带 onUpload 的请求有）。 */
  unsent?: () => number;
}

/**
 * 一条对话在本客户端这边的全部状态。
 *
 * 身份就是 `conversationId` 一个值（决策 1）：它全局唯一，所以「同一条连接上换看
 * 同号的另一条对话」那类并轨**由构造消失**——从前的键是 (origin, sessionId) 一对，
 * 因为会话号是各端本地自增的。origin 留下来只作**请求参数**（wire 的
 * ResolveSessionPeer：省略 = 调用方自己的对端），不再是身份的一半。
 */
interface SessionState {
  readonly conversationId: string;
  /**
   * 发起端指纹。空串 = 「调用方自己的对端」—— 那是 wire 上**省略 origin** 的含义
   * (ResolveSessionPeer),是一个确定的身份,不是「任意」或「还不知道」。
   */
  origin: string;
  /** 已收到的最后 seq(独占游标,首次 0)。 */
  cursor: number;
  /** 本次连接已成功 attach 的结果(断线清空,重连重发)。 */
  attached: SessionAttachResult | null;
  /** 正在飞的 attach 请求(in-flight 幂等)。 */
  attaching: Promise<SessionAttachResult> | null;
  /**
   * 正在进行的补齐。页面发起的补齐与跳号触发的补洞共用同一条队列:同一条会话任一
   * 时刻至多一串 pull 在飞,不让两串翻页互相踩游标。
   */
  catchingUp: Promise<void> | null;
  /** 补齐进行中又收到跳号帧:这一串补完之后再补一轮,而不是并发发第二串。 */
  refill: boolean;
  /** 在关注名单上:断线重连后自动补齐。 */
  watched: boolean;
}

export class RelayClient {
  private readonly opts: RelayClientOptions;
  private readonly connection: RelayConnectionLike;
  private channel: RelayChannelHandle | null = null;
  private nextId = 1n;
  private pending = new Map<string, PendingRequest>();
  /**
   * 每条对话在本客户端这边的全部状态，按 `conversation_id` 索引。
   *
   * 一个值就够了：`conversation_id` 全局唯一（决策 1），所以「同一条连接上换看同号
   * 的另一条对话会读到上一条的游标与 attach 结果」那条路径由构造消失，不是防得更
   * 好了，是没有了。实时通知也因此认得出自己属于哪一条，不再需要「最后一次 attach
   * 的那条赢」这种取舍。
   */
  private sessions = new Map<string, SessionState>();
  /**
   * 每条对话最后一份队列。attach 按客户端缓存，执行端不会为后来的读者补发，
   * 所以由这里留着。
   */
  private queues = new Map<string, MessageQueueSnapshot>();
  /** 上一次握手时对端的进程号；空串 = 还不知道。 */
  private peerRunId = "";
  private closedByUser = false;
  private authenticating: Promise<void> | null = null;
  /** 正在飞的那一次握手，见 handshake。 */
  private handshaking: Promise<void> | null = null;
  private currentState: RelayState = "disconnected";
  /** 握手连着失败了几次。重试按它指数退让。 */
  private handshakeFailures = 0;
  /** 排着的那一次重做握手，见 scheduleHandshakeRetry。 */
  private readonly handshakeRetry = new RedialTimer();
  /**
   * 服务端判死这条通道时说的那个码。
   *
   * 通道级失败是**两帧**：先一帧不带 id 的 error 说为什么，再一帧空载荷说没了
   * （服务端 relay_ctr 的 `fail`）。第二帧自己不带理由，所以第一帧要留到那时候。
   */
  private lastChannelErrorCode: number | null = null;
  /** 通道被判死后连着重开失败了几次。重开按它指数退让。 */
  private channelFailures = 0;
  /** 排着的那一次重开通道，见 scheduleChannelReopen。 */
  private readonly channelRetry = new RedialTimer();
  /** 这条通道自己排着的那次重试（握手 / 重开）在哪个时刻。 */
  private ownRetryAt: number | null = null;
  /** 连接那一层排着的重拨在哪个时刻，由通道的 onNextRetryAt 交上来。 */
  private connectionRetryAt: number | null = null;
  /** 对外报过的那个值，见 nextRetryAt。 */
  private publishedRetryAt: number | null = null;
  private notificationListeners = new Set<
    (notification: RpcNotificationBody) => void
  >();
  private disconnectListeners = new Set<() => void>();

  constructor(opts: RelayClientOptions) {
    this.opts = opts;
    this.connection = opts.connection;
  }

  /**
   * 向 daemon 出示账号凭据,把它认成本浏览器的对端(auth.account,与 Go 侧
   * daemon/client 的中继路径同一握手)。必须在任何 runtime.* 与 session.* 之前完成 ——
   * daemon 对非 auth.* 方法一律 requireAuth。
   *
   * 请求体里**不再给对端身份**（决策 8：`AuthAccountRequest.device_fingerprint`
   * 已删）——身份必须来自被验证的凭据，而不是请求体里的一句自报。
   *
   * protocolVersion 是握手的一部分而不是可选装饰:对端要求两端版本
   * 逐字相等,空版本同样被拒。
   * 版本取自 wire 包导出的常量,与本次编译进来的 schema 同源。
   */
  private async authenticate(): Promise<
    MessageShape<(typeof rpcMethods.authAccount)["response"]>
  > {
    return this.request(rpcMethods.authAccount, {
      credential: await this.opts.credential(),
      protocolVersion: PROTOCOL_VERSION,
    });
  }

  /**
   * 对端正在跑的那个进程的号（握手应答带回，对端重启就换新）；握手前或对端没报时是
   * 空串。
   */
  get hostRunId(): string {
    return this.peerRunId;
  }

  /** 一条对话最后一份队列；没收到过是 undefined。 */
  messageQueue(conversationId: string): MessageQueueSnapshot | undefined {
    return this.queues.get(conversationId);
  }

  /** 手里全部对话的队列，给后来的读者补发。 */
  messageQueues(): MessageQueueFrame[] {
    return [...this.queues].map(([conversationId, snapshot]) => ({
      conversationId,
      snapshot,
    }));
  }

  private keepMessageQueue(frame: MessageQueueFrame): void {
    const { conversationId, snapshot } = frame;
    const last = this.queues.get(conversationId);
    // 同版本照交：重连后的补发可能和手里这份同版本，页面正等着它。
    if (
      last?.hostRunId === snapshot.hostRunId &&
      snapshot.revision < last.revision
    ) {
      return;
    }
    this.queues.set(conversationId, snapshot);
    this.opts.onMessageQueue?.(frame);
  }

  /**
   * 对端换了进程：旧进程里的队列没了。不等接管 —— 被重启打断的会话拒绝接管，
   * 不会再补发。别的进程的队列（桌面端转发 agentred 的那份）不动。
   */
  private noteHostRun(run: string): void {
    const previous = this.peerRunId;
    if (!run) return;
    this.peerRunId = run;
    if (!previous || previous === run) return;
    for (const [conversationId, snapshot] of this.queues) {
      if (snapshot.hostRunId !== previous) continue;
      this.keepMessageQueue({
        conversationId,
        snapshot: {
          hostRunId: run,
          revision: 0,
          queued: [],
          undelivered: [],
        },
      });
    }
  }

  get state(): RelayState {
    return this.currentState;
  }

  /**
   * 下一次自动重试排在哪个时刻（Unix 毫秒）；没排着时是 null。
   *
   * 连接在重拨时报连接那一次（它没连上，通道自己的重试无从谈起）；连接连着时报
   * 这条通道自己排着的握手重试 / 重开。
   */
  get nextRetryAt(): number | null {
    return this.publishedRetryAt;
  }

  private setOwnRetryAt(at: number | null): void {
    this.ownRetryAt = at;
    this.publishRetryAt();
  }

  private publishRetryAt(): void {
    const at = this.connectionRetryAt ?? this.ownRetryAt;
    if (at === this.publishedRetryAt) return;
    this.publishedRetryAt = at;
    this.opts.onNextRetryAt?.(at);
  }

  private setState(state: RelayState): void {
    if (state === this.currentState) return;
    this.currentState = state;
    this.opts.onStateChange?.(state);
  }

  /**
   * 接上这条通道：连接就绪 → 开通道并声明目标 → auth.account。
   *
   * 「connected」只在握手成功后才对外暴露,connect() 也只在此时 resolve;消费者的
   * session.* 请求因此必然晚于握手完成,不会抢在 auth.account 之前到达 daemon 被
   * Unauthorized 拒掉(实测竞态)。
   *
   * 通道**先于**等连接开出来（W2）：首拨失败时 `connection.connect()` 抛出，而连接随后
   * 自己退避重连上时只重新声明通道表里的那些。先等再开的话这一条从没进过表，页面停在
   * 「连接中」直到刷新。先开了，它就随连接的每一次 onOpen 声明目标、重做握手。
   */
  connect(): Promise<void> {
    if (this.authenticating) return this.authenticating;
    this.closedByUser = false;
    this.setState("connecting");
    this.openChannel();
    const run = (async () => {
      try {
        await this.connection.connect();
      } catch (err) {
        // 连接已登出时不会再来 onConnectionState：它的状态早就停在那里了。
        if (!this.closedByUser && this.connection.state === "signedOut") {
          this.setState("signedOut");
        }
        throw err;
      }
      if (this.closedByUser) return;
      await this.handshake();
    })();
    this.authenticating = run;
    void run.then(
      () => {
        if (this.authenticating === run) this.authenticating = null;
      },
      () => {
        if (this.authenticating === run) this.authenticating = null;
      },
    );
    return run;
  }

  /**
   * 重开被服务端单独关掉的那条通道。
   *
   * 通道级失败（目标不存在 / 离线 / 转发失败）只关掉这一条通道，它随即从连接的
   * 通道表里消失——换一条 socket 也带不回它（`RelayConnection.connect` 只重新声明
   * 表里还在的那些）。因此「重新连接」这条路必须自己把它开回来。
   *
   * 通道还在时是空操作：那是「换 socket」那一路，重做握手由通道的 onOpen 负责，
   * 这里再来一次就是多一次 auth.account。
   */
  reopen(): Promise<void> {
    if (this.channel) return Promise.resolve();
    return this.connect();
  }

  /** 主动关掉这条通道。连接本身留着——它是账号级的，别人还在用。 */
  close(): void {
    this.closedByUser = true;
    this.handshakeRetry.cancel();
    this.channelRetry.cancel();
    this.setOwnRetryAt(null);
    this.channel?.close();
    this.channel = null;
    this.authenticating = null;
    this.handshaking = null;
    this.queues.clear();
    this.failPending(new RelayError(-1, "relay: 客户端已关闭", null));
    this.notifyDisconnect();
    this.setState("disconnected");
  }

  /** 向通道对端发一帧单向通知（例如插件调用的消息、确认或结束帧）。 */
  notify(notification: PluginCallNotification): void {
    this.sendBytes(ProtobufRpcCodec.encode({ id: 0n, body: notification }));
  }

  /** 订阅通道收到的原始通知帧；返回注销函数。 */
  onNotification(
    listener: (notification: RpcNotificationBody) => void,
  ): () => void {
    this.notificationListeners.add(listener);
    return () => {
      this.notificationListeners.delete(listener);
    };
  }

  /** 订阅通道或底层连接断开事件；返回注销函数。 */
  onDisconnect(listener: () => void): () => void {
    this.disconnectListeners.add(listener);
    return () => {
      this.disconnectListeners.delete(listener);
    };
  }

  private notifyDisconnect(): void {
    if (this.disconnectListeners.size === 0) return;
    for (const listener of [...this.disconnectListeners]) {
      listener();
    }
  }

  request<M extends AnyRpcMethod>(
    method: M,
    params: MessageInitShape<M["request"]>,
    options: RelayRequestOptions = {},
  ): Promise<MessageShape<M["response"]>> {
    const id = this.nextId++;
    return new Promise<MessageShape<M["response"]>>((resolve, reject) => {
      const abort = () => {
        const entry = this.pending.get(String(id));
        if (!entry) return;
        this.pending.delete(String(id));
        // 这一条已经落定了，那只等应答的表也就没有意义了（见 RequestTimeoutMs）。
        entry.cleanup?.();
        this.sendBytes(encodeRpcCancel(this.nextId++, id));
        reject(new DOMException("relay request aborted", "AbortError"));
      };
      if (options.signal?.aborted) {
        reject(new DOMException("relay request aborted", "AbortError"));
        return;
      }
      options.signal?.addEventListener("abort", abort, { once: true });
      // 等应答的上限，见 RequestTimeoutMs。传 null 表示不设执行超时（如 pluginCallOpen）。
      // 落定成 transport（码 -1）而不是一个「对端拒绝了」：这条请求可能已经送达，
      // 重发确实可能变成两条。
      const expire =
        options.timeoutMs === null
          ? undefined
          : setTimeout(() => {
              const entry = this.pending.get(String(id));
              if (!entry) return;
              this.pending.delete(String(id));
              entry.cleanup?.();
              try {
                this.sendBytes(encodeRpcCancel(this.nextId++, id));
              } catch {
                // 通道此刻就没了：取消无处可发，而这条请求照样要落定。
              }
              reject(relayRequestTimeoutError());
              // 连着两次等不到应答，连接据此判这条 socket 已死、换一条（E3）。
              this.connection.noteRequestTimeout?.();
            }, options.timeoutMs ?? RequestTimeoutMs);
      let poll: ReturnType<typeof setInterval> | undefined;
      const entry: PendingRequest = {
        method,
        resolve: resolve as (value: unknown) => void,
        reject,
        cleanup: () => {
          if (expire !== undefined) clearTimeout(expire);
          clearInterval(poll);
          options.signal?.removeEventListener("abort", abort);
        },
      };
      this.pending.set(String(id), entry);
      const startedAt = this.connection.bytesWritten ?? 0;
      let frame: Uint8Array;
      try {
        frame = encodeRpcMethodRequest(id, method, params);
        this.sendBytes(frame);
      } catch (err) {
        this.pending.delete(String(id));
        if (expire !== undefined) clearTimeout(expire);
        options.signal?.removeEventListener("abort", abort);
        reject(err);
        return;
      }
      if (options.onUpload) {
        poll = this.trackUpload(
          entry,
          startedAt,
          frame.byteLength,
          options.onUpload,
        );
      }
    });
  }

  /**
   * 跟着 socket 缓冲看这一帧出门了多少。缓冲先进先出：这一帧之后写进去的字节排在它
   * 后面，所以「它还剩多少」= 缓冲里扣掉后来那些，再夹在 [0, 总数] 之间。
   *
   * 返回轮询的句柄（报满或请求落定时停）。
   */
  private trackUpload(
    entry: PendingRequest,
    startedAt: number,
    frameBytes: number,
    onUpload: (progress: UploadProgress) => void,
  ): ReturnType<typeof setInterval> | undefined {
    const conn = this.connection;
    const endedAt = conn.bytesWritten;
    if (endedAt === undefined || conn.bufferedAmount === undefined) {
      // 报不出缓冲：写出即报满，也就说不出「没发完」。
      onUpload({ sent: frameBytes, total: frameBytes });
      return undefined;
    }
    const total = endedAt - startedAt;
    const unsent = () => {
      const after = (conn.bytesWritten ?? endedAt) - endedAt;
      return Math.min(total, Math.max(0, (conn.bufferedAmount ?? 0) - after));
    };
    entry.unsent = unsent;
    let last = -1;
    const report = (): boolean => {
      const sent = total - unsent();
      if (sent !== last) {
        last = sent;
        onUpload({ sent, total });
      }
      return sent >= total;
    };
    if (report()) return undefined;
    const poll = setInterval(() => {
      if (report()) clearInterval(poll);
    }, UploadPollMs);
    return poll;
  }

  /**
   * 显式接管一条对话(幂等):成功后该对话进入关注名单,断线重连自动补齐。
   * 重复调用(含并发)不重复发请求。
   */
  attach(
    conversationId: string,
    peerFingerprint?: string,
  ): Promise<SessionAttachResult> {
    const st = this.stateOf(conversationId, peerFingerprint);
    if (st.attached) return Promise.resolve(st.attached);
    if (st.attaching) return st.attaching;
    const p = (async (): Promise<SessionAttachResult> => {
      const result = await this.request(rpcMethods.sessionAttach, {
        conversationId,
        peerFingerprint: st.origin,
      });
      const decoded: SessionAttachResult = {
        conversationId: result.conversationId,
        backendType: result.backendType,
        lifecycleState: result.lifecycleState,
        latestSeq: Number(result.latestSeq),
      };
      st.attached = decoded;
      st.watched = true;
      return decoded;
    })();
    st.attaching = p;
    void p.then(
      () => {
        if (st.attaching === p) st.attaching = null;
      },
      () => {
        if (st.attaching === p) st.attaching = null;
      },
    );
    return p;
  }

  /**
   * 按 seq 游标补齐一条对话:attach → pull 翻页直到 HasMore=false。
   * 补齐的通知与实时同一套去重(seq ≤ 游标即丢弃、seq > 游标+1 即跳号)。
   *
   * 同一对话的补齐串行:已有一串在飞时复用它,并记下「补完再补一轮」——
   * 跳号触发的补洞与页面发起的补齐因此不会并发翻页、互相踩游标。
   */
  catchUp(conversationId: string, peerFingerprint?: string): Promise<void> {
    const st = this.stateOf(conversationId, peerFingerprint);
    const running = st.catchingUp;
    if (running) {
      st.refill = true;
      return running;
    }
    const before = st.cursor;
    const p = this.pullUntilCaughtUp(st).finally(() => {
      st.catchingUp = null;
      const queued = st.refill;
      st.refill = false;
      // 这一串期间又出现过跳号:那一段还没补上,再补一轮。
      //
      // 但只在这一串**真的推动了游标**时才补:一条也没消费掉(daemon 读不出留存下界
      // → OldestSeq 报 0,而转录老前缀已被回收,拉回来的这一页第一条就比 游标+1 大)
      // 时,下一轮拉回来的还是同一页、还是一条也消费不掉 —— 不看进展就会一轮接一轮
      // 重发同一条 pull,补齐原地打转、把 daemon 与中继一起打满。补不动就停在这里,
      // 等下一条实时帧 / 下次重连再试(Go 侧 scheduleGapFill 的 filling 闸门同一纪律)。
      if (queued && st.cursor > before) {
        void this.catchUp(st.conversationId, st.origin).catch(() => {
          // 补洞失败保持关注,下一条实时帧 / 下次重连再试。
        });
      }
    });
    st.catchingUp = p;
    return p;
  }

  /**
   * 往回取一段:交回 seq **严格小于** beforeSeq 的那些帧(升序),以及还有没有更早的。
   *
   * 与 catchUp 是两件事,因此这里**不动游标、不投递、不补洞**:
   *   - 动游标 = 宣称这一段之后的都读过了,此后每条实时帧都被判成重复丢光;
   *   - 走投递 = 那套 seq 闸门会把整段判成跳号,反手从游标往后再拉一遍整段转录,
   *     正好是「只拉尾巴」要避免的事。
   * 帧原样交回,由调用方自己前插(详情页往上滚续读)。
   *
   * 对端的 pull 只能从一个游标**往后**翻,所以「往回取 limit 条」= 从
   * beforeSeq-1-limit 起翻一页,再把越过上界的那些切掉。越界那条不切的话,调用方
   * 会把它前插到手上那一段的前面,转录就乱序了。
   */
  async pullBefore(
    conversationId: string,
    beforeSeq: number,
    limit: number,
    peerFingerprint?: string,
  ): Promise<{ frames: DurableNotification[]; hasBefore: boolean }> {
    const origin = peerFingerprint?.trim() ?? "";
    const res = await this.request(rpcMethods.sessionPull, {
      conversationId,
      peerFingerprint: origin,
      cursor: BigInt(Math.max(0, beforeSeq - 1 - limit)),
      limit,
    });
    const frames = res.notifications
      .map(durableFromProtobuf)
      .filter((n) => n.seq < beforeSeq);
    if (frames.length === 0) return { frames, hasBefore: false };
    // 对端报的留存下界(报不出时按 1 算):最老那条就是它了,说明再往前真的没有了。
    const oldestSeq = Number(res.oldestSeq);
    const floor = oldestSeq > 0 ? oldestSeq : 1;
    return { frames, hasBefore: frames[0].seq > floor };
  }

  private async pullUntilCaughtUp(st: SessionState): Promise<void> {
    // 接回实时流与读历史是两件事,**接不回不等于读不到**。
    //
    // agentred 每次重启都把非终态会话标成 interrupted,而 daemon 的 Attach 对
    // interrupted 一律回 ErrNoActiveTurn ——「那一轮的子进程随上一个 daemon 进程消亡
    // 了」——它同一处也写明:历史仍可 Pull。这里抛出去,下面一条 pull 都发不出,详情页
    // 停在「没能从这台机器读到这条对话的内容」,而机器在线、历史也确实在那里;存量一旦
    // 全沉淀成 interrupted(开发机重启若干次之后就是),每一条对话都打不开。
    //
    // 详情页那一层已按同一条纪律防过一次(interrupted 不问 attach、问了失败也只吞掉),
    // 但那挡不住这里:跳过 attach 意味着 st.attached 始终为空,补齐进来照样问一遍。
    // 形状与同仓库的 mirror_svc.catchUp 一致:少一次实时接管而已,补齐照走。
    try {
      await this.attach(st.conversationId, st.origin);
    } catch {
      // 真正断掉的连接会让紧接着的 pull 一并失败,那时才是「读不到」。
    }
    for (;;) {
      const sentCursor = st.cursor;
      const response = await this.request(rpcMethods.sessionPull, {
        conversationId: st.conversationId,
        peerFingerprint: st.origin,
        cursor: BigInt(sentCursor),
        limit: DefaultSessionPullLimit,
      });
      const res = {
        notifications: response.notifications.map(durableFromProtobuf),
        cursor: Number(response.cursor),
        hasMore: response.hasMore,
        oldestSeq: Number(response.oldestSeq),
      };
      // OldestSeq 复位:本次拉取用的游标落后于留存窗口(老前缀已被回收)时,把游标
      // 推到现存最老那一行的前一位(那截尾巴是真的没有了)。复位必须在应用这一页
      // **之前** —— 否则这一页的第一条当场被判成跳号丢掉,一条也交付不出去。
      if (res.oldestSeq > 0 && sentCursor < res.oldestSeq - 1) {
        st.cursor = res.oldestSeq - 1;
      }
      for (const n of res.notifications) {
        this.applyDurableNotification(st, n);
      }
      // 游标只由「应用了哪些行」推进(复位除外):照 res.cursor 盖上去会把这一页里
      // 交付不出去的行也算成已消费。
      const applied = st.cursor;
      // 防自旋:没有更多页,或游标没有推进(空页且未复位),不能无限重拉同一页。
      if (!res.hasMore || applied <= sentCursor) break;
    }
  }

  /**
   * 取(必要时新建)一条对话的状态。身份是 `conversation_id` 一个值；点名的发起端
   * 只是请求参数，点名一次就记住（省略 origin 的含义是「调用方自己的对端」，那是
   * 一个确定身份，不能拿它去覆盖已经知道的发起端）。
   */
  private stateOf(
    conversationId: string,
    peerFingerprint?: string,
  ): SessionState {
    const origin = peerFingerprint?.trim() ?? "";
    const existing = this.sessions.get(conversationId);
    if (existing) {
      if (origin !== "" && existing.origin === "") existing.origin = origin;
      return existing;
    }
    const created: SessionState = {
      conversationId,
      origin,
      cursor: 0,
      attached: null,
      attaching: null,
      catchingUp: null,
      refill: false,
      watched: false,
    };
    this.sessions.set(conversationId, created);
    return created;
  }

  /** 一条对话此刻的游标。 */
  getCursor(conversationId: string, peerFingerprint?: string): number {
    return this.stateOf(conversationId, peerFingerprint).cursor;
  }

  /** 一条对话此刻是否正由 catchUp 翻页补齐（避免旁路读游标打断正在进行的补齐）。 */
  isCatchingUp(conversationId: string): boolean {
    return this.sessions.get(conversationId)?.catchingUp != null;
  }

  /** 由外部(如从 server 镜像预置)设置对话游标。 */
  setCursor(
    conversationId: string,
    seq: number,
    peerFingerprint?: string,
  ): void {
    this.stateOf(conversationId, peerFingerprint).cursor = seq;
  }

  // ── 内部:通道 / 发送 / 接收 ──────────────────────────────────────────

  /** 开这条客户端自己那条通道，并把目标声明出去。 */
  private openChannel(): void {
    if (this.channel) return;
    // 通道开出来之前连接就可能已经排着重拨了：那一下的事件这条通道没听见。
    this.connectionRetryAt = this.connection.nextRetryAt ?? null;
    this.publishRetryAt();
    this.channel = this.connection.openChannel(this.opts.target, {
      // 每一次（重）连：新 socket 上服务端认不得旧通道，握手要重做，关注的对话
      // 要按游标补齐。
      onOpen: () => void this.handshake().catch(() => {}),
      onFrame: (payload) => this.handleMessage(payload),
      onClose: () => this.handleChannelClosed(),
      onConnectionState: (state) => this.handleConnectionState(state),
      onNextRetryAt: (at) => {
        this.connectionRetryAt = at;
        this.publishRetryAt();
      },
    });
  }

  /**
   * 握手 + 重连后的补齐。
   *
   * 失败时**自己排下一次**：连接那一层不会替这条通道重试——socket 好得很，它既不
   * 会断也不会再来一次 onOpen，于是这条通道从此一动不动。而 `reconnecting` 在这个
   * 宿主里的意思是「有人正在重试」（见 use-relay.ts），没有那个人的话它就是一句
   * 空话：页面永远转着圈，连「重新连接」那颗按钮都不给（那是 lost 那一档的）。
   *
   * 重试**会**换到一张新票（凭据是现取的），所以最常见的那种失败——票在这条 socket
   * 活着的这段时间里过期了——下一次就好了。
   *
   * **例外是协议版本被拒**：同一个 agentred 二进制不会自己变新，重拨一万次拿回来的
   * 还是同一句话。那一档不排重试，也不置 `reconnecting`——那个状态对页面的承诺正是
   * 「有人正在重试」。落到 `disconnected`（「连过又放弃了」），并把对端那句说明单独
   * 交出去：它写着两边各自的版本窗口，是这一屏唯一说得出「该去更新哪一头」的东西。
   *
   * 单飞：通道先于连接开出来之后，socket 一 open，通道的 onOpen 与 `connect()` 等到的
   * 那一下会同时要求握手——各握一次就是两次 auth.account。
   */
  private handshake(): Promise<void> {
    if (this.handshaking) return this.handshaking;
    const run = this.handshakeOnce();
    this.handshaking = run;
    const settle = () => {
      if (this.handshaking === run) this.handshaking = null;
    };
    run.then(settle, settle);
    return run;
  }

  private async handshakeOnce(): Promise<void> {
    try {
      this.noteHostRun((await this.authenticate()).hostRunId);
    } catch (err) {
      if (err instanceof RelayError && err.code === ErrCodeProtocolVersion) {
        this.setState("disconnected");
        this.opts.onHandshakeRejected?.(err.message);
        throw err;
      }
      // 现取凭据时 401：会话已登出，重试只会再拿一次 401。
      if (isSignedOutError(err)) {
        this.handshakeRetry.cancel();
        this.setOwnRetryAt(null);
        this.setState("signedOut");
        throw err;
      }
      this.setState("reconnecting");
      this.scheduleHandshakeRetry();
      throw err instanceof RelayError
        ? err
        : new RelayError(-1, "relay: auth.account 失败", err);
    }
    this.handshakeFailures = 0;
    // 通道开回来了：下一次判死重新从最短的那一档退让起。
    this.channelFailures = 0;
    this.setOwnRetryAt(null);
    this.setState("connected");
    for (const st of [...this.sessions.values()].filter((s) => s.watched)) {
      try {
        await this.catchUp(st.conversationId, st.origin);
      } catch {
        // 该对话补齐失败,保持关注,下一条 / 下次重连再试。
      }
    }
  }

  /**
   * 排下一次握手。已经排着就什么都不做（RedialTimer 单飞）——一次失败的握手同时被
   * `connect()` 的调用方和通道的 onOpen 看见是常态，各排一次就是两串重试。
   */
  private scheduleHandshakeRetry(): void {
    if (this.closedByUser || !this.channel || this.handshakeRetry.pending) {
      return;
    }
    const delay = backoffDelay(this.handshakeFailures, {
      baseMs: 1000,
      capMs: 30_000,
    });
    this.handshakeFailures += 1;
    this.handshakeRetry.schedule(delay, () => {
      this.setOwnRetryAt(null);
      if (this.closedByUser || !this.channel) return;
      void this.handshake().catch(() => {});
    });
    this.setOwnRetryAt(Date.now() + delay);
  }

  private handleConnectionState(state: RelayState): void {
    if (this.closedByUser) return;
    // "connected" 由握手那一步自己说：连接建立 ≠ 这条通道可用。
    if (state === "connected") return;
    // 断掉的 socket 上那次握手作废：新 socket 的 onOpen 要的是一次新的。
    this.handshaking = null;
    if (state === "signedOut") {
      // 终态：通道自己排着的重试同样作废。
      this.handshakeRetry.cancel();
      this.channelRetry.cancel();
      this.setOwnRetryAt(null);
    }
    for (const st of this.sessions.values()) {
      st.attached = null;
      st.attaching = null;
    }
    this.failPending(new RelayError(-1, "relay: 连接已断开", null), true);
    this.notifyDisconnect();
    this.setState(state);
  }

  /**
   * 服务端关掉了这条通道：目标不存在 / 离线 / 转发失败 / 不许寻址。这是**通道级**
   * 的失败，同一条连接上别人的通道照常收发，所以这里既不重连也不动连接。
   *
   * 分两档，判据是服务端刚说的那个码（`lastChannelErrorCode`）：
   *
   *  - **下一秒可能就好了**（离线 / 转发失败，见 TransientChannelCodes）：自己排一次
   *    重开并置 `reconnecting` —— 那个状态在这个宿主里的意思正是「有人正在重试」
   *    （use-relay.ts），排上了它才是真话。agentred 重启走的就是这一档：机器几秒后
   *    就回来，缺的只是一条新通道。此前这一档也落 disconnected，于是控制台停在
   *    「连接断了，已经不再自动重试」，唯一的出路是刷新整页（联调机 2026-09-08 实测）。
   *  - **其余**（目标不存在 / 不成形 / 不许寻址，以及没带码的那种关闭）：仍旧
   *    `disconnected`。重开一万次也换不来别的答案，而没带码时谁也说不出还值不值得
   *    再试——那一格正是这个宿主里「连过又放弃了」，页面据它给出「重新连接」的入口。
   */
  private handleChannelClosed(): void {
    // 通道没了，重做握手无处可发：这一路的出路是 reopen（把通道开回来），不是重试。
    this.handshakeRetry.cancel();
    this.setOwnRetryAt(null);
    this.channel = null;
    this.handshaking = null;
    for (const st of this.sessions.values()) {
      st.attached = null;
      st.attaching = null;
    }
    this.failPending(new RelayError(-1, "relay: 通道已被服务端关闭", null));
    this.notifyDisconnect();
    if (this.closedByUser) return;
    const code = this.lastChannelErrorCode;
    this.lastChannelErrorCode = null;
    if (code !== null && TransientChannelCodes.has(code)) {
      this.setState("reconnecting");
      this.scheduleChannelReopen();
      return;
    }
    this.setState("disconnected");
  }

  /**
   * 排下一次重开。与 scheduleHandshakeRetry 同一副退让，理由也同一条：这条通道
   * 是这一屏唯一的实时来路，而对端回来的时刻没人预告得了。
   *
   * 封顶 30s 而不是一直翻倍：机器离线也走这一档，它可能整夜不回来，而回来的那一刻
   * 用户就在屏幕前。
   */
  private scheduleChannelReopen(): void {
    if (this.closedByUser || this.channelRetry.pending) return;
    const delay = backoffDelay(this.channelFailures, {
      baseMs: 1000,
      capMs: 30_000,
    });
    this.channelFailures += 1;
    this.channelRetry.schedule(delay, () => {
      this.setOwnRetryAt(null);
      // 这段时间里用户自己点过「重新连接」、或整只客户端被收掉了：别再开一条。
      if (this.closedByUser || this.channel) return;
      void this.reopen().catch(() => {});
    });
    this.setOwnRetryAt(Date.now() + delay);
  }

  private sendBytes(bytes: Uint8Array): void {
    if (!this.channel) throw notSentError(null);
    try {
      this.channel.send(bytes);
    } catch (err) {
      throw notSentError(err);
    }
  }

  private handleMessage(payload: Uint8Array): void {
    let frame: ProtobufRpcFrame;
    try {
      frame = ProtobufRpcCodec.decode(payload);
    } catch {
      // 单帧坏掉不影响连接:丢掉继续等下一帧。
      return;
    }
    if (isNotification(frame)) {
      this.dispatchNotification(frame);
      if (this.notificationListeners.size > 0) {
        const body = frame.body as RpcNotificationBody;
        for (const listener of [...this.notificationListeners]) {
          listener(body);
        }
      }
      return;
    }
    const id = String(frame.id);
    const entry = this.pending.get(id);
    if (!entry) {
      // 通道级失败没有 id(服务端 relay_ctr 的 writeChannelError 编的就是这一种):
      // 它说的是**这条通道**为什么死,而紧跟着的那帧空载荷才是死讯、自己不带理由。
      // 收下它,handleChannelClosed 据此判这一档值不值得自己重开。
      if (frame.body.case === "error" && Number(frame.id) === 0) {
        this.lastChannelErrorCode = frame.body.code;
      }
      // 迟到 / 未知 id 的响应(已被 close 拒绝):丢弃。
      return;
    }
    this.pending.delete(id);
    entry.cleanup?.();
    if (frame.body.case === "error") {
      entry.reject(
        new RelayError(frame.body.code, frame.body.message, frame.body.details),
      );
      return;
    }
    if (
      frame.body.case !== "typedMethodResponse" ||
      frame.body.methodId !== entry.method.id
    ) {
      entry.reject(new RelayError(-1, "relay: 响应方法不匹配", frame));
      return;
    }
    entry.resolve(frame.body.value);
  }

  /**
   * 投递一帧通知。`target` 是补齐路径交来的那条对话 —— 它自己知道自己是谁,不必
   * 也**不能**去猜。实时帧带的 `conversation_id` 全局唯一,认得出自己属于哪一条。
   */
  private dispatchNotification(
    frame: ProtobufRpcFrame,
    target?: SessionState,
    createtime?: number,
    pulled = false,
  ): void {
    if (frame.body.case === "messageQueueNotification") {
      this.keepMessageQueue(messageQueueFrameOf(frame.body));
      return;
    }
    const decoded = decodeNotification(frame);
    if (!decoded) {
      return;
    }
    const st = target ?? this.stateOf(decoded.conversationId);
    // 实时帧没有可带的时刻:它刚从中继上过来,唯一的误差是一跳网络,所以此刻就是它
    // 的时刻。补齐那一路由调用方把原点报的值传进来(见 applyDurableNotification)。
    const at = createtime ?? Date.now();
    this.applyDedup(
      st,
      decoded.seq,
      () => decoded.deliver(this.opts, at),
      pulled,
    );
  }

  /**
   * 一条交付不出去的通知(本客户端不认识的 method / 载荷解不动)照样占掉它那一格
   * 游标。不占的话,它后面的每一条已知通知都会被判成跳号 → 触发补洞 → 拉回同一页 →
   * 又卡在这一条上,补齐原地打转、后面的转录永远交付不出去(与 Go 侧
   * remote/reconnect.go 的 skipSeq 同一条纪律)。
   */
  /**
   * seq 闸门(与 Go 侧 remote/reconnect.go 的 dispatchNotification 同一套规则):
   *   - seq == 游标 + 1 → 消费并推进游标;
   *   - seq >  游标 + 1 → **跳号**:不消费,改从游标发起一次补齐,补平后再顺序交付。
   *     直接推进游标会把中间那一段判成「重复」永久丢掉 —— 打开一条正在跑的会话时,
   *     attach 之后的第一条实时帧 seq 远高于本地游标(浏览器刚打开,游标是 0),
   *     用户看到的转录会从半截开始;
   *   - seq <= 游标      → 重复投递,丢弃。
   * 拉取页(`pulled`)例外:页里本就可以有空洞 —— 帧账本给原地改写过的位置取新的末尾号,
   * 被取代的旧号不再出现(agentre transcript_repo.NumberFrames)。拉取页里 seq > 游标
   * 即消费;按实时闸门处理的话,空洞之后的每一条都被判成跳号、补洞又原样拉回同一页,
   * 转录永远停在空洞前(Go 侧 remote/reconnect.go 的 dispatchPulled 同一条规则)。
   * 单条实时帧证明不了「缺的号已不存在」—— 缺的可能正是还在路上的帧 —— 所以实时帧
   * 仍守连续闸。
   * 不带号的帧无游标可言,一律投递 —— 与 Go 侧 `head.Seq == 0` 那条同一个理由:
   * 闸门只对编了号的帧成立,拿 0 去比游标会把它当成重复静默丢掉。
   */
  private applyDedup(
    st: SessionState,
    seq: number | undefined,
    deliver: () => void,
    pulled = false,
  ): void {
    if (seq === undefined || seq === 0) {
      deliver();
      return;
    }
    if (seq <= st.cursor) return;
    if (!pulled && seq > st.cursor + 1) {
      void this.catchUp(st.conversationId, st.origin).catch(() => {
        // 补洞失败保持关注,下一条实时帧 / 下次重连再试。
      });
      return;
    }
    st.cursor = seq;
    deliver();
  }

  /** 补齐页里的一条通知:按 method 解成帧、把那一条上的 seq 盖上去,再走同一套去重投递。 */
  private applyDurableNotification(
    st: SessionState,
    n: DurableNotification,
  ): void {
    const frame = durableToFrame(n);
    // 时刻取那一条报的那个,**不**退回当下:这一页可能是一段离线期间的成批补齐,
    // 拿此刻去盖会让整段转录显示成同一分钟。报不出来时是 0,读作「不知道」。
    if (frame) this.dispatchNotification(frame, st, n.createtime ?? 0, true);
  }

  /**
   * 让所有在飞的请求落定。`socketLost` = 连接断了：那时还有字节没交给网络的那一帧，
   * 对端不可能收到整帧，确定「还没发出去」（规格 2026-11-25 决策 C4）。
   */
  private failPending(err: RelayError, socketLost = false): void {
    for (const [, entry] of this.pending) {
      // 先判再收尾：收尾会停掉那只轮询，判据本身不受影响，但顺序与语义一致。
      const neverLeft = socketLost && (entry.unsent?.() ?? 0) > 0;
      entry.cleanup?.();
      entry.reject(neverLeft ? notSentError(err) : err);
    }
    this.pending.clear();
  }
}

interface DecodedNotification {
  conversationId: string;
  seq: number | undefined;
  deliver: (handlers: NotificationHandlers, createtime: number) => void;
}

/**
 * 按 method 把一帧通知解成「投给谁」的一次投递动作。不认识的 method / 载荷解不动时
 * 返回 null —— 那一帧交付不出去,但它那一格 seq 照样是用掉的(见 skipSeq)。
 */
function decodeNotification(
  frame: ProtobufRpcFrame,
): DecodedNotification | null {
  const body = frame.body;
  if (
    body.case === "runtimeEventNotification" ||
    body.case === "autonomousTurnEventNotification"
  ) {
    const value: EventFrame = {
      conversationId: body.conversationId,
      seq: body.seq,
      event: runtimeEventToViewEvent(body.event),
    };
    // 预览帧走自己那一口。它**不带 seq**，因此也不该进 seq 闸门：闸门只对编了号的帧
    // 成立，而这一路本来就不参与去重与游标推进（协议 0.2.0）。消费方拿它逐 token 呈现，
    // 转录仍然只认持久帧。
    if (body.preview) {
      // seq 一并抹成 undefined，而不是把 proto3 的零值 0 透出去：预览帧**没有号**，
      // 交给消费方一个 0 就是让它误以为这是「第 0 帧」。
      const preview: EventFrame = { ...value, seq: undefined };
      return {
        conversationId: preview.conversationId,
        seq: undefined,
        deliver: (h, at) => h.onPreviewEvent?.(preview, at),
      };
    }
    return {
      conversationId: value.conversationId,
      seq: value.seq,
      deliver: (h, at) => h.onEvent?.(value, at),
    };
  }
  if (
    body.case === "runResultDoneNotification" ||
    body.case === "autonomousTurnDoneNotification"
  ) {
    const value: RunResultDoneFrame = {
      conversationId: body.conversationId,
      providerSessionId: body.providerSessionId,
      usage: body.usage === undefined ? undefined : { ...body.usage },
      userAnchor: body.userAnchor,
      model: body.model,
      contextWindow: body.contextWindow,
      durationMs: body.durationMs,
      firstTokenMs: body.firstTokenMs,
      tokensPerSec: body.tokensPerSec,
      turnToken: Number(body.turnToken),
      stopErrMsg: body.stopErrorMessage,
      stopErrCode: body.stopErrorCode,
      ...(body.preempted ? { preempted: true } : {}),
      seq: body.seq,
    };
    return {
      conversationId: value.conversationId,
      seq: value.seq,
      deliver: (h, at) => h.onRunResultDone?.(value, at),
    };
  }
  if (body.case === "autonomousTurnStartedNotification") {
    const value: AutonomousTurnStartedFrame = {
      conversationId: body.conversationId,
      trigger: body.trigger,
      turnToken: Number(body.turnToken),
      ...(body.queued ? { queued: body.queued } : {}),
      seq: body.seq,
    };
    return {
      conversationId: value.conversationId,
      seq: value.seq,
      deliver: (h, at) => h.onAutonomousTurnStarted?.(value, at),
    };
  }
  if (body.case === "turnStartedNotification") {
    const value: TurnStartedFrame = {
      conversationId: body.conversationId,
      seq: body.seq,
    };
    return {
      conversationId: value.conversationId,
      seq: value.seq,
      deliver: (h, at) => h.onTurnStarted?.(value, at),
    };
  }
  if (body.case === "backgroundWorkNotification") {
    const { conversationId, agents, commands } = body;
    return {
      conversationId,
      seq: undefined,
      deliver: (h) =>
        h.onBackgroundWork?.({ conversationId, work: { agents, commands } }),
    };
  }
  return null;
}

/** wire 的队列帧换成共享包的快照；本站只在这里换。 */
function messageQueueFrameOf(
  body: MessageQueueNotificationFrame,
): MessageQueueFrame {
  return {
    conversationId: body.conversationId,
    snapshot: {
      hostRunId: body.hostRunId,
      revision: body.revision,
      queued: body.queued.map(messageQueueEntryOf),
      undelivered: body.undelivered.map(messageQueueEntryOf),
    },
  };
}

/** proto3 的零值（空串、空清单）在快照里是「没有这一格」。 */
function messageQueueEntryOf(m: QueuedMessageValue): MessageQueueEntry {
  return {
    id: m.queuedId,
    text: m.text,
    imageCount: m.imageCount,
    source: {
      ...(m.sourceDevice ? { device: m.sourceDevice } : {}),
      ...(m.sourceDeviceName ? { name: m.sourceDeviceName } : {}),
      ...(m.origin
        ? {
            origin: {
              kind: m.origin.kind,
              name: m.origin.name,
              ...(m.origin.person ? { person: m.origin.person } : {}),
            },
          }
        : {}),
    },
    mode: m.mode,
    state: m.state,
    cancellable: m.cancellable,
    canSendNow: m.canSendNow,
    canSwitchMode: m.canSwitchMode,
    nowKeepsCommands: m.nowKeepsCommands,
    imagesBlockInsert: m.imagesBlockInsert,
    ...(m.surfaceReplies.length > 0
      ? {
          surfaceReplies: m.surfaceReplies.map((reply) => ({
            message: reply.message,
            surface: reply.surface,
            index: reply.index,
            digest: reply.digest,
            values: decodeRawJSON(reply.values),
            text: reply.text,
          })),
        }
      : {}),
  };
}

/**
 * wire 上的 `bytes` 字段还原成载荷本身。
 *
 * 事件里每一个 `bytes` 都是 Go 侧的 `json.RawMessage`（工具入参、canonical、
 * 工具结果 meta），wire 包刻意让它们原样是 `Uint8Array` —— 那一层的契约是
 * 「wire 字节就是字节」，怎么读是宿主的事。本站读法只有这一种，所以在这里
 * 一次性还原：漏了这一步，工具卡的入参会变成一个按字节下标编号的对象。
 *
 * 空字节等于「没这个字段」（proto3 零值），坏字节按缺失处理 —— 一条读不出的
 * 入参不该把整段转录带崩。
 */
function decodeRawJSON(value: Uint8Array): unknown {
  if (value.length === 0) return undefined;
  try {
    return JSON.parse(new TextDecoder().decode(value));
  } catch {
    return undefined;
  }
}

/**
 * 图片附件的字节还原成 base64。
 *
 * `decodeRawJSON` 那条路的前提是「事件里每一个 bytes 都是 json.RawMessage」——
 * `ImageBlock.source.inline` 上线之后这句话不再成立:它是**真二进制**,不是 JSON。
 * 拿 JSON 那把尺子量它,`JSON.parse` 抛出后按缺失处理,图就此凭空消失;而它嵌在
 * `source` 里,上面那个只走顶层字段的循环根本够不着 —— 于是它原样是 Uint8Array,
 * `JSON.stringify` 把它铺成 `{"0":137,"1":80,…}` 这种按字节下标编号的对象。
 *
 * 这正是 Go 侧 wireview 里两张表的分野:`rawJSONByteFields` 说「这不是二进制,是
 * JSON」,`acceptedBinaryFields` 说「这确实是二进制」。本站此前只有前一半。
 *
 * 归约器要的是 `data:<mediaType>;base64,<inline>` 里那一段,所以这里交出 base64
 * 字符串。用 wire 运行时的 `base64Encode` 而不是 `btoa(String.fromCharCode(...))`:
 * 后者对一张几 MB 的图会把参数铺成几百万个实参,直接爆栈。
 */
function decodeImageSource(value: unknown): unknown {
  if (typeof value !== "object" || value === null) return value;
  const source = value as { inline?: unknown; url?: unknown };
  if (!(source.inline instanceof Uint8Array)) return value;
  return {
    ...source,
    // 空字节等于「没这个字段」(proto3 零值),别造一个空的 data: URL 出来。
    inline: source.inline.length === 0 ? "" : base64Encode(source.inline),
  };
}

function runtimeEventToViewEvent(
  event: { case: string } & Record<string, unknown>,
): Record<string, unknown> {
  const { case: eventCase, ...fields } = event;
  if (eventCase === "image" && "source" in fields) {
    fields.source = decodeImageSource(fields.source);
  }
  if (eventCase === "steerConsumed" && Array.isArray(fields.steers)) {
    fields.steers = fields.steers.map((steer: { images?: unknown }) =>
      Array.isArray(steer.images)
        ? {
            ...steer,
            images: steer.images.map((image: { source?: unknown }) => ({
              ...image,
              source: decodeImageSource(image.source),
            })),
          }
        : steer,
    );
  }
  for (const [key, value] of Object.entries(fields)) {
    if (value instanceof Uint8Array) fields[key] = decodeRawJSON(value);
  }
  // eventKindOfCase 认不出时兜底成 case 名本身：运行期照样可能来一个比本仓新的
  // daemon，那时如实透出一个词表外的判别值，比谎报成某个已知 kind 好 —— 消费方的
  // default 分支会把它原样呈现。
  return { kind: eventKindOfCase(eventCase), ...fields };
}

/**
 * 持久帧的 RpcNotification oneof ↔ 中间形状的方法名。
 *
 * 持久帧**不只有** runtime.event:每跑完一轮就落一条轮次结束帧,自主续轮另有起止两条。
 * 两条补齐路径最终汇到同一个 (method, params) 中间形状 —— server 镜像那条由 Go 侧
 * internal/pkg/wireview 投影,中继这条由这里投影 —— 所以两边必须是同一张表。
 */
const DURABLE_METHODS: Record<string, string> = {
  runtimeEvent: NotifyEvent,
  autonomousTurnEvent: NotifyAutonomousTurnEvent,
  runResultDone: NotifyRunResultDone,
  autonomousTurnDone: NotifyAutonomousTurnDone,
  autonomousTurnStarted: NotifyAutonomousTurnStarted,
  turnStarted: NotifyTurnStarted,
};

/**
 * 一行 wire.DurableNotification(typed Protobuf)→ 与 server 镜像同形的中间帧。
 *
 * 认不出的通知形态交回一条**空 params 的行**而不是抛:这一页是 `map` 一次性投影的,
 * 其中一行抛出会让整页连同 catchUp() 一起被拒 —— 详情页于是停在「没能从这台机器读到
 * 这条对话的内容」,而机器在线、内容也确实在那里。空 params 那行交付不出去,但它照样
 * 占掉自己那一格游标(见 applyDedup 的注释),后面的帧不会被判成跳号。
 */
function durableFromProtobuf(input: unknown): DurableNotification {
  const entry = input as {
    seq: bigint;
    createtime?: bigint | number;
    payload?: { payload?: { case?: string; value?: Record<string, unknown> } };
  };
  const seq = Number(entry.seq);
  // 这一帧在**原点**发生的时刻。这条路是客户端自己回那台机器补的一页,行上这一格
  // 正是 agentred 转录行的 createtime —— 转录里那个 HH:mm 的
  // 来源。报不出来的对端交出 0,读作「不知道」。
  const createtime = Number(entry.createtime ?? 0);
  const payload = entry.payload?.payload;
  const method =
    payload?.case === undefined ? "" : (DURABLE_METHODS[payload.case] ?? "");
  const value = payload?.value;
  if (method === "" || value === undefined) {
    return { seq, method, createtime, params: {} };
  }
  if (method === NotifyEvent || method === NotifyAutonomousTurnEvent) {
    const event = value.event as { case: string; value?: object } | undefined;
    if (event === undefined) return { seq, method, createtime, params: {} };
    return {
      seq,
      method,
      createtime,
      params: {
        conversationId: String(value.conversationId ?? ""),
        seq,
        event: runtimeEventToViewEvent({
          case: event.case,
          ...(event.value ?? {}),
        }),
      },
    };
  }
  if (method === NotifyAutonomousTurnStarted) {
    return {
      seq,
      method,
      createtime,
      params: {
        conversationId: String(value.conversationId ?? ""),
        seq,
        trigger: value.trigger,
        turnToken: Number(value.turnToken ?? 0),
        ...(Array.isArray(value.queued) && value.queued.length > 0
          ? { queued: value.queued }
          : {}),
      },
    };
  }
  if (method === NotifyTurnStarted) {
    // 「开始了」本身就是全部内容:这一轮的模型 / 用量 / 计时都要到终态帧才知道,
    // 用户那句话紧接着作为本轮第一条事件到达。
    return {
      seq,
      method,
      createtime,
      params: { conversationId: String(value.conversationId ?? ""), seq },
    };
  }
  const usage = value.usage as Record<string, number> | undefined;
  return {
    seq,
    method,
    createtime,
    params: {
      conversationId: String(value.conversationId ?? ""),
      seq,
      providerSessionId: value.providerSessionId,
      ...(usage === undefined ? {} : { usage: { ...usage } }),
      userAnchor: value.userAnchor,
      model: value.model,
      contextWindow: value.contextWindow,
      turnToken: Number(value.turnToken ?? 0),
      // 与 Go 侧 wireview.doneView 同名:中间形状是两条路径的会合点,少一个别名就是
      // 镜像那条路上的停止原因读不出来。
      stopErrMsg: value.stopErrorMessage,
      stopErrCode: value.stopErrorCode,
      ...(value.preempted ? { preempted: true } : {}),
      // 本轮统计。漏掉这三格只在**刷新之后**看得见:实时那一轮 meta 是全的,页面一刷、
      // 同一条消息从这条补齐路径重建出来,耗时就掉回 0.0s、首字与速率整行消失。
      durationMs: value.durationMs,
      firstTokenMs: value.firstTokenMs,
      tokensPerSec: value.tokensPerSec,
    },
  };
}

/**
 * 中间形状的一行 → 与实时流同一套解帧/投递路径认得的帧。那一条上的 seq 盖在帧上
 * (params 里那份是投影时补的,不是权威)。
 *
 * 认不出的 method / 解不动的载荷交回 null:调用方按「交付不出去也占掉这一格游标」
 * 处理(applyDurableNotification / applyDurableFrames),不报错、不跳号。
 */
function durableToFrame(n: DurableNotification): ProtobufRpcFrame | null {
  if (!n.params || typeof n.params !== "object") return null;
  const value = n.params as Record<string, unknown>;
  if (typeof value.conversationId !== "string" || value.conversationId === "")
    return null;
  const conversationId = value.conversationId;
  if (n.method === NotifyEvent || n.method === NotifyAutonomousTurnEvent) {
    if (!value.event || typeof value.event !== "object") return null;
    return {
      id: 0n,
      body: {
        case:
          n.method === NotifyEvent
            ? "runtimeEventNotification"
            : "autonomousTurnEventNotification",
        conversationId,
        seq: n.seq,
        // 补齐页里的每一条按定义都是持久帧:预览帧不带 seq、也从不入转录。
        preview: false,
        event: viewEventToRuntimeEvent(
          value.event as Record<string, unknown>,
        ) as never,
      },
    } as ProtobufRpcFrame;
  }
  if (n.method === NotifyAutonomousTurnStarted) {
    return {
      id: 0n,
      body: {
        case: "autonomousTurnStartedNotification",
        conversationId,
        seq: n.seq,
        trigger: str(value.trigger),
        turnToken: BigInt(num(value.turnToken)),
        ...(Array.isArray(value.queued) ? { queued: value.queued } : {}),
      },
    } as ProtobufRpcFrame;
  }
  if (n.method === NotifyTurnStarted) {
    return {
      id: 0n,
      body: { case: "turnStartedNotification", conversationId, seq: n.seq },
    } as ProtobufRpcFrame;
  }
  if (n.method !== NotifyRunResultDone && n.method !== NotifyAutonomousTurnDone)
    return null;
  const usage = value.usage as Record<string, number> | undefined;
  return {
    id: 0n,
    body: {
      case:
        n.method === NotifyRunResultDone
          ? "runResultDoneNotification"
          : "autonomousTurnDoneNotification",
      conversationId,
      seq: n.seq,
      providerSessionId: str(value.providerSessionId),
      ...(usage === undefined ? {} : { usage: { ...usage } }),
      userAnchor: str(value.userAnchor),
      model: str(value.model),
      contextWindow: num(value.contextWindow),
      turnToken: BigInt(num(value.turnToken)),
      stopErrorMessage: str(value.stopErrMsg),
      stopErrorCode: num(value.stopErrCode),
      ...(value.preempted ? { preempted: true } : {}),
      durationMs: num(value.durationMs),
      firstTokenMs: num(value.firstTokenMs),
      tokensPerSec: num(value.tokensPerSec),
    },
  } as ProtobufRpcFrame;
}

/** 投影按「零值省略」写(wireview.putNonempty/putNonzero),读回时补回零值。 */
function str(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function num(value: unknown): number {
  return typeof value === "number" ? value : 0;
}

function viewEventToRuntimeEvent(
  event: Record<string, unknown>,
): { case: string } & Record<string, unknown> {
  const { kind, ...fields } = event;
  // 词表外的判别值原样当 case 名交出去：运行期照样可能来一个比本仓新的 daemon，
  // 而 runtimeEventToViewEvent 的兜底也是原样透出 —— 两头都不改写，回放才是恒等的。
  const eventCase = typeof kind === "string" ? eventCaseOfKind(kind) : "";
  return { case: eventCase, ...fields };
}

function isNotification(frame: ProtobufRpcFrame): boolean {
  return frame.body.case.endsWith("Notification");
}

const pluginCallConnections = new WeakMap<RelayClient, PluginCallConnection>();

/**
 * 为一条 `RelayClient` 返回稳定的 `PluginCallConnection` 适配器：
 * 同一条连接上的全部插件调用共用同一个适配器对象，以共享 `agentre-wire` 的
 * 连接级流控预算与并发上限；`request` 显式关闭执行超时（`timeoutMs: null`）。
 */
export function getPluginCallConnection(
  client: RelayClient,
): PluginCallConnection {
  let conn = pluginCallConnections.get(client);
  if (!conn) {
    conn = {
      request: (method, params, options) =>
        client.request(method, params, { ...options, timeoutMs: null }),
      notify: (notification) => client.notify(notification),
      onNotification: (listener) => client.onNotification(listener),
      onDisconnect: (listener) => client.onDisconnect(listener),
    };
    pluginCallConnections.set(client, conn);
  }
  return conn;
}

/**
 * 应用 server 镜像交出的一页历史帧(wire.DurableNotification 原样),投给与实时流
 * 同一批 handler;返回这一页里最大的 seq。
 *
 * 调用方拿这个 seq 预置中继客户端的游标(setCursor),实时流便从它之后接上 —— server
 * 手里已经有的那一段不会再从执行端拉一遍,而真跳了号的那一段仍由客户端回执行端补洞。
 *
 * 与客户端内部补齐的唯一不同是这里**不做游标去重**:这一页来自 server,与本客户端的
 * 游标不是同一条线,去重只会把整段历史当成重复丢光。交付不出去的帧(不认识的 method /
 * 载荷解不动)照样计入返回值 —— 它那一格是真用掉了,漏算的话预置的游标停在它前面,
 * 随后每一条实时帧都被判成跳号。
 */
export function applyDurableFrames(
  frames: readonly DurableNotification[],
  handlers: NotificationHandlers,
): number {
  let last = 0;
  for (const n of frames) {
    if (typeof n.seq === "number" && n.seq > last) last = n.seq;
    const frame = durableToFrame(n);
    if (frame) decodeNotification(frame)?.deliver(handlers, n.createtime ?? 0);
  }
  return last;
}

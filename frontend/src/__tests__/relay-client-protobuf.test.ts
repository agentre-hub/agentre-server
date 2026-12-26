import {
  ErrCodeNoActiveTurn,
  PROTOCOL_VERSION,
  ProtobufRpcCodec,
  encodeRpcCancel,
  rpcMethods,
  type DurableNotification,
} from "@agentre-hub/agentre-wire";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  applyDurableFrames,
  RelayClient,
  RelayError,
  RequestTimeoutMs,
  type RelayClientOptions,
} from "@/lib/relayClient";
import { isRelayRequestTimeout } from "@/lib/dispatch";
import { RelayConnection } from "@/lib/relayConnection";
import { unwrapEnvelope, wrapEnvelope } from "@agentre-hub/agentre-wire";
import { machineTarget } from "@/lib/relayTarget";

/** 这一族用例里那条对话的身份。 */
const CID = "11111111-1111-7111-8111-111111111111";

/**
 * 一条假 socket。
 *
 * 它现在收发的是**信封**（决策 10：一条连接多条通道），而这一族用例问的是通道
 * 里面那一层 RPC，所以信封在这里拆开：`sent` 只收载荷，通道开通那一帧（目标声明）
 * 不计——它是连接那一层的事，`relay-socket-count` 与服务端的通道用例各自守着它。
 */
class BinarySocket {
  readyState = 0;
  binaryType = "blob";
  sent: Uint8Array[] = [];
  /** 客户端给这条通道自选的号；回程按它套信封。 */
  channelId = "";
  /** 通道开通时声明的目标。 */
  target = "";
  onopen: (() => void) | null = null;
  onmessage: ((event: { data: unknown }) => void) | null = null;
  onclose: (() => void) | null = null;
  onerror: (() => void) | null = null;

  send(data: unknown): void {
    const { channelId, frame } = unwrapEnvelope(data as Uint8Array);
    if (this.channelId === "") {
      this.channelId = channelId;
      this.target = new TextDecoder().decode(frame);
      return;
    }
    this.sent.push(frame);
  }
  close(): void {
    this.readyState = 3;
    this.onclose?.();
  }
  open(): void {
    this.readyState = 1;
    this.onopen?.();
  }
  receive(data: Uint8Array): void {
    this.onmessage?.({ data: wrapEnvelope(this.channelId, data) });
  }
}

function setup(overrides: Partial<RelayClientOptions> = {}): {
  client: RelayClient;
  socket: BinarySocket;
  protocols: string[];
} {
  const socket = new BinarySocket();
  const protocols: string[] = [];
  const connection = new RelayConnection({
    url: "ws://relay.test/v1/relay/client",
    jwt: "jwt",
    reconnect: false,
    createWebSocket: (_url, _headers, offered) => {
      protocols.push(...offered);
      return socket as unknown as WebSocket;
    },
  });
  const options: RelayClientOptions = {
    connection,
    target: machineTarget("fp-daemon"),
    credential: () => "jwt",
    ...overrides,
  };
  return { client: new RelayClient(options), socket, protocols };
}

async function authenticate(
  client: RelayClient,
  socket: BinarySocket,
  hostRunId = "",
): Promise<void> {
  const connected = client.connect();
  socket.open();
  await answerAuth(socket, hostRunId);
  await connected;
}

/** 等 auth.account 发出去,答成成功,并清掉已发的帧。 */
async function answerAuth(
  socket: BinarySocket,
  hostRunId: string,
): Promise<void> {
  await vi.waitFor(() => expect(socket.sent).toHaveLength(1));
  const request = ProtobufRpcCodec.decode(socket.sent[0]);
  expect(request.body.case).toBe("typedMethodRequest");
  socket.sent = [];
  socket.receive(
    ProtobufRpcCodec.encodeTypedMethodResponse(
      request.id,
      rpcMethods.authAccount,
      { ok: true, hostRunId },
    ),
  );
}

/** 一帧队列通知:一条排队消息。 */
function queueFrame(
  hostRunId: string,
  revision: number,
  queuedId: string,
  conversationId = CID,
): Uint8Array {
  return ProtobufRpcCodec.encode({
    id: 0n,
    body: {
      case: "messageQueueNotification",
      conversationId,
      hostRunId,
      revision,
      queued: [
        {
          queuedId,
          text: "第一句",
          textTruncated: false,
          imageCount: 2,
          sourceDevice: "fp-9",
          sourceDeviceName: "手机",
          origin: { kind: "app", name: "agrctl", person: "" },
          mode: "insert",
          state: "queued",
          cancellable: true,
          canSendNow: true,
          canSwitchMode: false,
          nowKeepsCommands: true,
          imagesBlockInsert: false,
          surfaceReplies: [
            {
              message: 1,
              surface: "form",
              index: 0,
              digest: "d",
              values: new TextEncoder().encode('{"a":1}'),
              text: "ok",
            },
          ],
        },
      ],
      undelivered: [],
    },
  });
}

/**
 * RpcFrame{id, error:{code, message}} 的 canonical Protobuf bytes。
 *
 * wire 包只让**应答端**编错误帧(ProtobufRpcCodec.encode 撞上 error 直接抛),而这条
 * 假 socket 演的正是应答端,所以这里按线格式手写:RpcFrame.id = 1(varint)、
 * RpcFrame.error = 5、RpcError.code = 1(int32 varint)、RpcError.message = 2(string)。
 * code 是 int32,负值按 64 位补码编成 varint —— daemon 的错误码全是负数。
 */
function encodeRpcErrorFrame(
  id: bigint,
  code: number,
  message: string,
): Uint8Array {
  const varint = (value: bigint): number[] => {
    const out: number[] = [];
    let rest = value;
    do {
      let byte = Number(rest & 0x7fn);
      rest >>= 7n;
      if (rest > 0n) byte |= 0x80;
      out.push(byte);
    } while (rest > 0n);
    return out;
  };
  const text = new TextEncoder().encode(message);
  const error = [
    0x08,
    ...varint(BigInt.asUintN(64, BigInt(code))),
    0x12,
    ...varint(BigInt(text.length)),
    ...text,
  ];
  return new Uint8Array([
    0x08,
    ...varint(id),
    0x2a,
    ...varint(BigInt(error.length)),
    ...error,
  ]);
}

describe("RelayClient Protobuf RPC boundary", () => {
  // Given 对端（agentred / 桌面端）在 auth.account 上要求两端协议版本逐字相等，空版本
  // 同样被拒——proto3 里缺字段与显式空串同为零值；When 浏览器建连；Then 握手必须自报本次编译进来的 wire 包版本。
  //
  // 这一条单独守：漏掉它，浏览器端整个连不上（auth.account 成功才置 connected），
  // 而其余用例都用假 socket 回一个 {ok:true}，永远发现不了握手里少了个字段。
  it("advertises the wire package's protocol version in the auth.account handshake", async () => {
    const { client, socket } = setup();
    void client.connect();
    socket.open();
    await vi.waitFor(() => expect(socket.sent).toHaveLength(1));

    const frame = ProtobufRpcCodec.decode(socket.sent[0]);
    expect(frame.body.case).toBe("typedMethodRequest");
    const body = frame.body as {
      case: "typedMethodRequest";
      method: string;
      value: { protocolVersion?: string };
    };
    expect(body.method).toBe(rpcMethods.authAccount.name);
    // 与常量比而不是与 "0.1.0" 比：版本的主人是 wire 包的 package.json，字面量会
    // 在下一次协议升级时把这条测试变成一个必须手改的复制品。
    expect(body.value.protocolVersion).toBe(PROTOCOL_VERSION);
    expect(PROTOCOL_VERSION).not.toBe("");
  });

  it("negotiates the binary subprotocol and multiplexes typed descriptors", async () => {
    const { client, socket, protocols } = setup();
    await authenticate(client, socket);
    // 第二个是携票的伪子协议：浏览器设不了 Authorization 头，而票走 URL 会落进
    // access log / history / Referer（见 relayUrl.ts）。
    expect(protocols).toEqual(["agentre-protobuf", "agentre.bearer.jwt"]);

    // 通道开通那一帧声明的就是这台机器（决策 10/11）。
    expect(socket.target).toBe("machine:fp-daemon");

    const list = client.request(rpcMethods.sessionList, {});
    const pull = client.request(rpcMethods.sessionPull, {
      conversationId: CID,
      cursor: 0n,
      limit: 200,
    });
    await vi.waitFor(() => expect(socket.sent).toHaveLength(2));
    const first = ProtobufRpcCodec.decode(socket.sent[0]);
    const second = ProtobufRpcCodec.decode(socket.sent[1]);
    expect(first.id).not.toBe(second.id);
    expect(first.body.case).toBe("typedMethodRequest");
    expect(second.body.case).toBe("typedMethodRequest");

    socket.receive(
      ProtobufRpcCodec.encodeTypedMethodResponse(
        second.id,
        rpcMethods.sessionPull,
        { cursor: 0n },
      ),
    );
    await expect(pull).resolves.toMatchObject({ cursor: 0n });
    socket.receive(
      ProtobufRpcCodec.encodeTypedMethodResponse(
        first.id,
        rpcMethods.sessionList,
        {
          sessions: [],
        },
      ),
    );
    await expect(list).resolves.toMatchObject({ sessions: [] });
  });

  it("AbortSignal rejects locally and emits a typed cancel frame", async () => {
    const { client, socket } = setup();
    await authenticate(client, socket);
    const controller = new AbortController();
    const pending = client.request(
      rpcMethods.sessionList,
      {},
      {
        signal: controller.signal,
      },
    );
    await vi.waitFor(() => expect(socket.sent).toHaveLength(1));
    const request = ProtobufRpcCodec.decode(socket.sent[0]);
    controller.abort();
    await expect(pending).rejects.toMatchObject({ name: "AbortError" });
    expect(socket.sent[1]).toEqual(
      encodeRpcCancel(request.id + 1n, request.id),
    );
  });

  it("routes typed errors by request ID without disturbing another request", async () => {
    const { client, socket } = setup();
    await authenticate(client, socket);
    const failed = client.request(rpcMethods.sessionAttach, {
      conversationId: CID,
    });
    const healthy = client.request(rpcMethods.sessionList, {});
    await vi.waitFor(() => expect(socket.sent).toHaveLength(2));
    const failedFrame = ProtobufRpcCodec.decode(socket.sent[0]);
    const healthyFrame = ProtobufRpcCodec.decode(socket.sent[1]);
    expect(failedFrame.id).toBe(2n);
    // RpcFrame{id:2,error:{code:123,message:"boom"}} 的 canonical Protobuf bytes。
    socket.receive(
      new Uint8Array([
        0x08, 0x02, 0x2a, 0x08, 0x08, 0x7b, 0x12, 0x04, 0x62, 0x6f, 0x6f, 0x6d,
      ]),
    );
    await expect(failed).rejects.toMatchObject({
      code: 123,
      message: "boom",
    });
    socket.receive(
      ProtobufRpcCodec.encodeTypedMethodResponse(
        healthyFrame.id,
        rpcMethods.sessionList,
        { sessions: [] },
      ),
    );
    await expect(healthy).resolves.toMatchObject({ sessions: [] });
  });

  it("rejects all pending requests on disconnect", async () => {
    const { client, socket } = setup();
    await authenticate(client, socket);
    const first = client.request(rpcMethods.sessionList, {});
    const second = client.request(rpcMethods.healthPing, {});
    socket.close();
    await expect(first).rejects.toThrow("连接已断开");
    await expect(second).rejects.toThrow("连接已断开");
  });

  it("drops a malformed binary frame and accepts the following valid response", async () => {
    const { client, socket } = setup();
    await authenticate(client, socket);
    const pending = client.request(rpcMethods.sessionList, {});
    await vi.waitFor(() => expect(socket.sent).toHaveLength(1));
    const request = ProtobufRpcCodec.decode(socket.sent[0]);
    socket.receive(new Uint8Array([0xff, 0xff, 0xff]));
    socket.receive(
      ProtobufRpcCodec.encodeTypedMethodResponse(
        request.id,
        rpcMethods.sessionList,
        { sessions: [] },
      ),
    );
    await expect(pending).resolves.toMatchObject({ sessions: [] });
  });

  // Given 0.2.0 把帧分成两级：预览帧（逐 token 增量，不带 seq、不入转录）与持久帧
  // （块级，带 seq）。持久文本块投影出来的还是 text_delta，载荷是**整段**文本，而
  // 本站的归约器对 text_delta 一律追加。
  // When 一条预览帧到达；
  // Then 它不能进转录 —— 否则同一段话被追加两次（桌面端实测过的
  // "onetwoonetwothreefourfive"）。本站暂时整条丢掉预览帧：正文因此按块刷新而不是
  // 逐 token，但它是对的；逐 token 呈现要单开一条预览通道，那是另一轮。
  it("routes preview frames to their own port so the transcript is not appended twice", async () => {
    const events: unknown[] = [];
    const previews: unknown[] = [];
    const { client, socket } = setup({
      onEvent: (event) => events.push(event),
      onPreviewEvent: (event) => previews.push(event),
    });
    await authenticate(client, socket);
    socket.receive(
      ProtobufRpcCodec.encode({
        id: 0n,
        body: {
          case: "runtimeEventNotification",
          conversationId: CID,
          seq: 0,
          preview: true,
          event: { case: "textDelta", text: "one" },
        },
      }),
    );
    socket.receive(
      ProtobufRpcCodec.encode({
        id: 0n,
        body: {
          case: "runtimeEventNotification",
          conversationId: CID,
          seq: 1,
          preview: false,
          event: { case: "textDelta", text: "one" },
        },
      }),
    );

    // 转录那一口只收到持久帧那一条 —— 两条都收就是同一段话渲染两遍。
    await vi.waitFor(() =>
      expect(events).toEqual([
        {
          conversationId: CID,
          seq: 1,
          event: { kind: "text_delta", text: "one" },
        },
      ]),
    );
    // 预览帧不是被丢掉，而是走了自己那一口：逐 token 呈现靠它。seq 留空 —— 它本来
    // 就不带号，也不参与游标推进。
    expect(previews).toEqual([
      {
        conversationId: CID,
        seq: undefined,
        event: { kind: "text_delta", text: "one" },
      },
    ]);
  });

  it("delivers typed Protobuf notifications without exposing wire bytes", async () => {
    const events: unknown[] = [];
    const { client, socket } = setup({
      onEvent: (event) => events.push(event),
    });
    await authenticate(client, socket);
    socket.receive(
      ProtobufRpcCodec.encode({
        id: 0n,
        body: {
          case: "runtimeEventNotification",
          conversationId: CID,
          seq: 1,
          preview: false,
          event: { case: "textDelta", text: "hello" },
        },
      }),
    );
    await vi.waitFor(() =>
      expect(events).toEqual([
        {
          conversationId: CID,
          seq: 1,
          event: { kind: "text_delta", text: "hello" },
        },
      ]),
    );
  });
  // Given daemon 现在会在客户端要的一轮开始时先发一条 turnStarted（seq 1）；
  // When 本轮第一条事件跟在它后面（seq 2）到达；
  // Then 开始帧投给 onTurnStarted，事件照常交付 —— 序号闸门必须把开始帧也算进游标。
  //
  // 不认它就是每一轮都跳一号：`decodeNotification` 返回 null 的那条路**在 applyDedup
  // 之前就 return 了**，那一格游标没人占，于是下一条实时帧被判成漏帧、起一次补齐
  // 拉取。轮轮如此，每一轮的第一个 token 都要多等一个往返。
  it("delivers a turn-started notification and lets it consume its seq", async () => {
    const events: unknown[] = [];
    const starts: unknown[] = [];
    const { client, socket } = setup({
      onEvent: (event) => events.push(event),
      onTurnStarted: (frame) => starts.push(frame),
    });
    await authenticate(client, socket);
    socket.receive(
      ProtobufRpcCodec.encode({
        id: 0n,
        body: { case: "turnStartedNotification", conversationId: CID, seq: 1 },
      }),
    );
    socket.receive(
      ProtobufRpcCodec.encode({
        id: 0n,
        body: {
          case: "runtimeEventNotification",
          conversationId: CID,
          seq: 2,
          preview: false,
          event: { case: "textDelta", text: "第一句" },
        },
      }),
    );

    await vi.waitFor(() => expect(events).toHaveLength(1));
    expect(starts).toEqual([{ conversationId: CID, seq: 1 }]);
    expect(events).toEqual([
      {
        conversationId: CID,
        seq: 2,
        event: { kind: "text_delta", text: "第一句" },
      },
    ]);
    // 补洞会往线上发一次 attach + pull；开始帧占掉了 seq 1，一帧都不该发。
    expect(socket.sent).toHaveLength(0);
  });

  // Given 对端报来后台工作的当前值（它没有 seq）；Then 立即投递，不碰游标、不起补齐。
  it("delivers background work, which carries no seq", async () => {
    const work: unknown[] = [];
    const { client, socket } = setup({
      onBackgroundWork: (frame) => work.push(frame),
    });
    await authenticate(client, socket);
    socket.receive(
      ProtobufRpcCodec.encode({
        id: 0n,
        body: {
          case: "backgroundWorkNotification",
          conversationId: CID,
          agents: 1,
          commands: 2,
        },
      }),
    );

    await vi.waitFor(() => expect(work).toHaveLength(1));
    expect(work).toEqual([
      { conversationId: CID, work: { agents: 1, commands: 2 } },
    ]);
    expect(client.getCursor(CID)).toBe(0);
    expect(socket.sent).toHaveLength(0);
  });

  // Given 执行端整份推来排队与未发送的消息;Then 按共享包的快照形状交付(来源、回话值解开),
  // 没有 seq 所以不碰游标;迟到的旧版本丢掉,换了执行端进程的照收;关掉客户端就忘掉。
  it("delivers the message queue snapshot and keeps only the newest", async () => {
    const frames: unknown[] = [];
    const { client, socket } = setup({
      onMessageQueue: (frame) => frames.push(frame),
    });
    await authenticate(client, socket);

    socket.receive(queueFrame("run-1", 5, "q5"));
    await vi.waitFor(() => expect(frames).toHaveLength(1));
    expect(frames[0]).toEqual({
      conversationId: CID,
      snapshot: {
        hostRunId: "run-1",
        revision: 5,
        queued: [
          {
            id: "q5",
            text: "第一句",
            imageCount: 2,
            source: {
              device: "fp-9",
              name: "手机",
              origin: { kind: "app", name: "agrctl" },
            },
            mode: "insert",
            state: "queued",
            cancellable: true,
            canSendNow: true,
            canSwitchMode: false,
            nowKeepsCommands: true,
            imagesBlockInsert: false,
            surfaceReplies: [
              {
                message: 1,
                surface: "form",
                index: 0,
                digest: "d",
                values: { a: 1 },
                text: "ok",
              },
            ],
          },
        ],
        undelivered: [],
      },
    });
    expect(client.getCursor(CID)).toBe(0);

    socket.receive(queueFrame("run-1", 4, "old"));
    socket.receive(queueFrame("run-1", 5, "again"));
    await vi.waitFor(() => expect(frames).toHaveLength(2));
    expect(client.messageQueue(CID)?.queued[0]?.id).toBe("again");

    socket.receive(queueFrame("run-2", 1, "next"));
    await vi.waitFor(() => expect(frames).toHaveLength(3));
    expect(client.messageQueue(CID)).toMatchObject({
      hostRunId: "run-2",
      revision: 1,
    });

    client.close();
    expect(client.messageQueue(CID)).toBeUndefined();
  });

  // Given 执行端重启过(重新握手报来新的进程号),而接管可能被拒、不会补发队列;Then 旧进程的
  // 队列换成带新进程号的空快照;别的进程的队列(桌面端转发 agentred 的那份)原样留着。
  it("empties the queues of a restarted host after the next handshake", async () => {
    const forwardedCid = "22222222-2222-7222-8222-222222222222";
    const frames: unknown[] = [];
    const { client, socket } = setup({
      onMessageQueue: (frame) => frames.push(frame),
    });
    await authenticate(client, socket, "run-1");
    expect(client.hostRunId).toBe("run-1");
    socket.receive(queueFrame("run-1", 5, "q"));
    socket.receive(queueFrame("agentred-run", 2, "f", forwardedCid));
    await vi.waitFor(() => expect(frames).toHaveLength(2));

    socket.receive(new Uint8Array());
    socket.channelId = "";
    const reopened = client.reopen();
    await answerAuth(socket, "run-2");
    await reopened;

    expect(client.hostRunId).toBe("run-2");
    expect(frames.slice(2)).toEqual([
      {
        conversationId: CID,
        snapshot: {
          hostRunId: "run-2",
          revision: 0,
          queued: [],
          undelivered: [],
        },
      },
    ]);
    expect(client.messageQueue(forwardedCid)?.hostRunId).toBe("agentred-run");
    client.close();
  });

  // Given 补齐页里除了 runtime.event 还有轮次结束帧（`RpcNotification.run_result_done`，
  // 每跑完一轮就落一条）；When 打开一条已经跑完的对话、按游标补齐这一页；Then 整页
  // 必须照常交付 —— 事件进转录、结束帧进 onRunResultDone。
  //
  // 这一条守的是「补齐不因一种通知形态而整页失败」：补齐是 `notifications.map(...)`
  // 一次性投影的，任何一行抛出都会让整页连同 `catchUp()` 一起拒绝，详情页于是停在
  // 「没能从这台机器读到这条对话的内容」——而机器在线、内容也确实在那里。
  it("catches up a page that carries a run-result-done frame", async () => {
    const events: unknown[] = [];
    const done: unknown[] = [];
    const { client, socket } = setup({
      onEvent: (event) => events.push(event),
      onRunResultDone: (frame) => done.push(frame),
    });
    await authenticate(client, socket);

    const caughtUp = client.catchUp(CID, "fp-origin");
    await vi.waitFor(() => expect(socket.sent).toHaveLength(1));
    const attach = ProtobufRpcCodec.decode(socket.sent[0]);
    socket.receive(
      ProtobufRpcCodec.encodeTypedMethodResponse(
        attach.id,
        rpcMethods.sessionAttach,
        {
          conversationId: CID,
          backendType: "codex",
          lifecycleState: "idle",
          latestSeq: 2n,
        },
      ),
    );
    await vi.waitFor(() => expect(socket.sent).toHaveLength(2));
    const pull = ProtobufRpcCodec.decode(socket.sent[1]);
    socket.receive(
      ProtobufRpcCodec.encodeTypedMethodResponse(
        pull.id,
        rpcMethods.sessionPull,
        {
          notifications: [
            {
              seq: 1n,
              payload: {
                payload: {
                  case: "runtimeEvent",
                  value: {
                    conversationId: CID,
                    event: { case: "textDelta", value: { text: "hi" } },
                  },
                },
              },
            },
            {
              seq: 2n,
              payload: {
                payload: {
                  case: "runResultDone",
                  value: {
                    conversationId: CID,
                    providerSessionId: "p-1",
                    turnToken: 1n,
                  },
                },
              },
            },
          ],
          cursor: 2n,
          hasMore: false,
          oldestSeq: 1n,
        },
      ),
    );

    await expect(caughtUp).resolves.toBeUndefined();
    // toMatchObject 而不是 toEqual：protobuf-es 解出来的事件带一个 $typeName
    // 运行时标记，它不是投影的一部分，断言它等于把 wire 运行时的实现细节钉进本仓。
    expect(events).toMatchObject([
      {
        conversationId: CID,
        seq: 1,
        event: { kind: "text_delta", text: "hi" },
      },
    ]);
    expect(done).toMatchObject([
      { conversationId: CID, seq: 2, providerSessionId: "p-1", turnToken: 1 },
    ]);
  });

  // Given 补齐页里有空洞:帧账本给原地改写过的位置(如 agrctl 子代理卡每次更新)取新的
  // 末尾号,被取代的旧号不再出现在拉取页里(agentre transcript_repo.NumberFrames);
  // When 页面补齐;Then 空洞之后的帧照样交付。按实时闸门处理拉取页,空洞之后的每一条
  // 都被判成跳号、补洞又原样拉回同一页,转录永远停在空洞前(与 Go 侧
  // remote/reconnect.go 的 dispatchPulled 同一条规则)。
  it("补齐页里有被取代的号留下的空洞:空洞之后的帧照样交付", async () => {
    const events: unknown[] = [];
    const { client, socket } = setup({
      onEvent: (event) => events.push(event),
    });
    await authenticate(client, socket);

    const caughtUp = client.catchUp(CID, "fp-origin");
    await vi.waitFor(() => expect(socket.sent).toHaveLength(1));
    const attach = ProtobufRpcCodec.decode(socket.sent[0]);
    socket.receive(
      ProtobufRpcCodec.encodeTypedMethodResponse(
        attach.id,
        rpcMethods.sessionAttach,
        {
          conversationId: CID,
          backendType: "claudecode",
          lifecycleState: "idle",
          latestSeq: 4n,
        },
      ),
    );
    await vi.waitFor(() => expect(socket.sent).toHaveLength(2));
    const pull = ProtobufRpcCodec.decode(socket.sent[1]);
    const textAt = (seq: bigint, text: string) => ({
      seq,
      payload: {
        payload: {
          case: "runtimeEvent" as const,
          value: {
            conversationId: CID,
            event: { case: "textDelta" as const, value: { text } },
          },
        },
      },
    });
    socket.receive(
      ProtobufRpcCodec.encodeTypedMethodResponse(
        pull.id,
        rpcMethods.sessionPull,
        {
          notifications: [textAt(1n, "a"), textAt(2n, "b"), textAt(4n, "d")],
          cursor: 4n,
          hasMore: false,
          oldestSeq: 1n,
        },
      ),
    );

    await expect(caughtUp).resolves.toBeUndefined();
    expect(events).toMatchObject([
      { seq: 1, event: { text: "a" } },
      { seq: 2, event: { text: "b" } },
      { seq: 4, event: { text: "d" } },
    ]);
    expect(client.getCursor(CID, "fp-origin")).toBe(4);
  });

  // Given agentred 每次重启都把非终态会话标成 interrupted(daemon.New 的「marked N
  // non-terminal sessions interrupted after restart」),而 daemon 的 Attach 对
  // interrupted 一律回 ErrNoActiveTurn —— 它同一处注释也写明:**历史仍可 Pull**;
  // When 页面补齐这条对话;Then 这一串必须接着发 session.pull,把历史交出来。
  //
  // 详情页那一层的防护挡不住这里:它认出 interrupted 就跳过 attach,st.attached 因此
  // 始终为空,补齐进来又问了一次 —— 这一次抛出去就是一条 pull 都没发出去,页面停在
  // 「没能从这台机器读到这条对话的内容」,而机器在线、历史也确实在那里。存量一旦全
  // 沉淀成 interrupted(开发机重启若干次之后就是),每一条对话都打不开。
  it("补齐里那次 attach 被拒:历史照样 pull 回来", async () => {
    const events: unknown[] = [];
    const { client, socket } = setup({
      onEvent: (event) => events.push(event),
    });
    await authenticate(client, socket);

    const caughtUp = client.catchUp(CID, "fp-origin");
    await vi.waitFor(() => expect(socket.sent).toHaveLength(1));
    const attach = ProtobufRpcCodec.decode(socket.sent[0]);
    socket.receive(
      encodeRpcErrorFrame(attach.id, ErrCodeNoActiveTurn, "no active turn"),
    );

    await vi.waitFor(() => expect(socket.sent).toHaveLength(2));
    const pull = ProtobufRpcCodec.decode(socket.sent[1]);
    expect(pull.body.case).toBe("typedMethodRequest");
    expect((pull.body as { method: string }).method).toBe(
      rpcMethods.sessionPull.name,
    );
    socket.receive(
      ProtobufRpcCodec.encodeTypedMethodResponse(
        pull.id,
        rpcMethods.sessionPull,
        {
          notifications: [
            {
              seq: 1n,
              payload: {
                payload: {
                  case: "runtimeEvent",
                  value: {
                    conversationId: CID,
                    event: { case: "textDelta", value: { text: "hi" } },
                  },
                },
              },
            },
          ],
          cursor: 1n,
          hasMore: false,
          oldestSeq: 1n,
        },
      ),
    );

    await expect(caughtUp).resolves.toBeUndefined();
    expect(events).toMatchObject([
      {
        conversationId: CID,
        seq: 1,
        event: { kind: "text_delta", text: "hi" },
      },
    ]);
  });

  // Given server 镜像交出的一页历史里同样有轮次结束帧(GET /v1/agent-sessions/transcript
  // 的 `runtime.runResultDone`,由 Go 侧 internal/pkg/wireview 投影);When 详情页回放
  // 这一页;Then 它要投到 onRunResultDone —— loadMirrorTail 正是靠这一口在转录里补一条
  // 轮次结束的标记,解不出来就等于历史里每一轮都没有结束过。
  it("replays a mirror page whose frames include a run-result-done marker", () => {
    const events: unknown[] = [];
    const done: unknown[] = [];
    const last = applyDurableFrames(
      [
        {
          seq: 12,
          method: "runtime.event",
          params: {
            conversationId: CID,
            seq: 12,
            event: { kind: "text_delta", text: "hi" },
          },
        },
        {
          seq: 13,
          method: "runtime.runResultDone",
          params: {
            conversationId: CID,
            seq: 13,
            providerSessionId: "01a05211",
            model: "gpt-5.6-sol",
            contextWindow: 258400,
            turnToken: 1,
            usage: { promptTokens: 13694, completionTokens: 41 },
          },
        },
      ] as unknown as DurableNotification[],
      {
        onEvent: (frame) => events.push(frame),
        onRunResultDone: (frame) => done.push(frame),
      },
    );

    expect(last).toBe(13);
    expect(events).toMatchObject([
      { conversationId: CID, event: { kind: "text_delta", text: "hi" } },
    ]);
    expect(done).toMatchObject([
      {
        conversationId: CID,
        seq: 13,
        providerSessionId: "01a05211",
        model: "gpt-5.6-sol",
        contextWindow: 258400,
        turnToken: 1,
        usage: { promptTokens: 13694, completionTokens: 41 },
      },
    ]);
  });
  // Given 补齐页里可以出现 RpcNotification 的**任意**一种形态（普通轮次的起/事件/
  // 结束、自主续轮的起/事件/止）；When 补齐把这一页翻成中间形状再投递；Then 六种
  // 都要落到各自那一口。
  //
  // 这一条是「按形态穷举」的守卫，不是又一条用例：上面那条 run-result-done 的红
  // 之所以能长期存在，正是因为补齐路径此前只被 textDelta 一种形态测过。少了这条，
  // 另外三种自主续轮的形态仍然是同一个坑，只是还没有人踩到。
  it("catches up every RpcNotification shape a durable frame can hold", async () => {
    const events: unknown[] = [];
    const done: unknown[] = [];
    const started: unknown[] = [];
    const turnStarts: unknown[] = [];
    const { client, socket } = setup({
      onEvent: (frame) => events.push(frame),
      onRunResultDone: (frame) => done.push(frame),
      onAutonomousTurnStarted: (frame) => started.push(frame),
      onTurnStarted: (frame) => turnStarts.push(frame),
    });
    await authenticate(client, socket);

    const runtimeEvent = {
      conversationId: CID,
      event: { case: "textDelta" as const, value: { text: "hi" } },
    };
    const doneValue = {
      conversationId: CID,
      providerSessionId: "p-1",
      turnToken: 1n,
    };
    const shapes = [
      { case: "runtimeEvent", value: runtimeEvent },
      { case: "runResultDone", value: doneValue },
      {
        case: "autonomousTurnStarted",
        value: { conversationId: CID, trigger: "idle", turnToken: 2n },
      },
      { case: "autonomousTurnEvent", value: runtimeEvent },
      { case: "autonomousTurnDone", value: doneValue },
      { case: "turnStarted", value: { conversationId: CID } },
    ] as const;

    const caughtUp = client.catchUp(CID, "fp-origin");
    await vi.waitFor(() => expect(socket.sent).toHaveLength(1));
    const attach = ProtobufRpcCodec.decode(socket.sent[0]);
    socket.receive(
      ProtobufRpcCodec.encodeTypedMethodResponse(
        attach.id,
        rpcMethods.sessionAttach,
        {
          conversationId: CID,
          backendType: "codex",
          lifecycleState: "idle",
          latestSeq: BigInt(shapes.length),
        },
      ),
    );
    await vi.waitFor(() => expect(socket.sent).toHaveLength(2));
    const pull = ProtobufRpcCodec.decode(socket.sent[1]);
    socket.receive(
      ProtobufRpcCodec.encodeTypedMethodResponse(
        pull.id,
        rpcMethods.sessionPull,
        {
          notifications: shapes.map((payload, i) => ({
            seq: BigInt(i + 1),
            payload: { payload },
          })),
          cursor: BigInt(shapes.length),
          hasMore: false,
          oldestSeq: 1n,
        },
      ),
    );

    await expect(caughtUp).resolves.toBeUndefined();
    // 自主续轮的事件与结束共用普通那两口（见 decodeNotification），所以是 2 / 2 / 1 / 1。
    expect(events.map((f) => (f as { seq: number }).seq)).toEqual([1, 4]);
    expect(done.map((f) => (f as { seq: number }).seq)).toEqual([2, 5]);
    expect(started.map((f) => (f as { seq: number }).seq)).toEqual([3]);
    expect(turnStarts.map((f) => (f as { seq: number }).seq)).toEqual([6]);
  });
});

describe("运行中发的消息经中继回来的那几帧", () => {
  const queued = [
    { queuedId: "q-1", text: "先别动数据库", note: "unconfirmed" },
    { queuedId: "q-2", images: [{ mediaType: "image/png" }] },
  ];

  it("实时：开轮帧带上它回答的那几条，终态帧标出为「立即」让路", async () => {
    const started: unknown[] = [];
    const done: unknown[] = [];
    const { client, socket } = setup({
      onAutonomousTurnStarted: (frame) => started.push(frame),
      onRunResultDone: (frame) => done.push(frame),
    });
    await authenticate(client, socket);
    socket.receive(
      ProtobufRpcCodec.encode({
        id: 0n,
        body: {
          case: "autonomousTurnStartedNotification",
          conversationId: CID,
          seq: 0,
          trigger: "queued_message",
          turnToken: 0n,
          queued,
        },
      } as never),
    );
    socket.receive(
      ProtobufRpcCodec.encode({
        id: 0n,
        body: {
          case: "runResultDoneNotification",
          conversationId: CID,
          seq: 0,
          turnToken: 0n,
          preempted: true,
        },
      } as never),
    );

    expect(started).toMatchObject([{ trigger: "queued_message", queued }]);
    expect(done).toMatchObject([{ preempted: true }]);
  });

  it("补齐与账号镜像：同样带上", async () => {
    const started: unknown[] = [];
    const done: unknown[] = [];
    applyDurableFrames(
      [
        {
          seq: 1,
          method: "runtime.autonomousTurn.started",
          params: { conversationId: CID, trigger: "steer", queued },
        },
        {
          seq: 2,
          method: "runtime.autonomousTurn.done",
          params: { conversationId: CID, preempted: true },
        },
      ] as unknown as DurableNotification[],
      {
        onAutonomousTurnStarted: (frame) => started.push(frame),
        onRunResultDone: (frame) => done.push(frame),
      },
    );
    expect(started).toMatchObject([{ trigger: "steer", queued }]);
    expect(done).toMatchObject([{ preempted: true }]);
  });

  it("实时：收尾时写进对话的那条带上注记", async () => {
    const events: unknown[] = [];
    const { client, socket } = setup({
      onEvent: (frame) => events.push(frame.event),
    });
    await authenticate(client, socket);
    socket.receive(
      ProtobufRpcCodec.encode({
        id: 0n,
        body: {
          case: "runtimeEventNotification",
          conversationId: CID,
          seq: 0,
          event: {
            case: "userMessage",
            text: "停之前发的",
            sourceDevice: "",
            sourceDeviceName: "",
            note: "sent_before_stop",
          },
        },
      } as never),
    );

    expect(events).toMatchObject([
      { kind: "user_message", text: "停之前发的", note: "sent_before_stop" },
    ]);
  });

  it("「已取走」里的图片还原成画得出来的 base64", async () => {
    const previews: unknown[] = [];
    const { client, socket } = setup({
      onPreviewEvent: (frame) => previews.push(frame.event),
    });
    await authenticate(client, socket);
    socket.receive(
      ProtobufRpcCodec.encode({
        id: 0n,
        body: {
          case: "runtimeEventNotification",
          conversationId: CID,
          seq: 0,
          preview: true,
          event: {
            case: "steerConsumed",
            steers: [
              {
                queuedId: "q-1",
                images: [
                  {
                    mediaType: "image/png",
                    source: { inline: new Uint8Array([1, 2, 3]) },
                  },
                ],
              },
            ],
          },
        },
      } as never),
    );
    expect(previews).toMatchObject([
      {
        kind: "steer_consumed",
        steers: [
          {
            queuedId: "q-1",
            images: [{ mediaType: "image/png", source: { inline: "AQID" } }],
          },
        ],
      },
    ]);
  });
});

/**
 * 补齐这条路上的终态帧要把本轮统计带全。
 *
 * `durableFromProtobuf` 是这三份终态帧投影里的第三份（另两份是实时的
 * `decodeNotification` 与 server 镜像的 `wireview.doneView`），一样是逐字段手写的。
 * 漏一格的表现只在**刷新之后**看得见：实时那一轮 meta 是全的，页面一刷、同一条
 * 消息从补齐路径重建出来，耗时就掉回 0.0s、首字与速率整行消失。2026-08-31 在一台
 * 内网 http 部署上就是这么撞出来的。
 */
describe("catch-up 的终态帧", () => {
  it("给定补齐页里的终态帧带本轮统计，当补齐，则一格都不丢", async () => {
    const done: unknown[] = [];
    const { client, socket } = setup({
      onRunResultDone: (frame) => done.push(frame),
    });
    await authenticate(client, socket);

    const caughtUp = client.catchUp(CID, "fp-origin");
    await vi.waitFor(() => expect(socket.sent).toHaveLength(1));
    const attach = ProtobufRpcCodec.decode(socket.sent[0]);
    socket.receive(
      ProtobufRpcCodec.encodeTypedMethodResponse(
        attach.id,
        rpcMethods.sessionAttach,
        {
          conversationId: CID,
          backendType: "codex",
          lifecycleState: "idle",
          latestSeq: 1n,
        },
      ),
    );
    await vi.waitFor(() => expect(socket.sent).toHaveLength(2));
    const pull = ProtobufRpcCodec.decode(socket.sent[1]);
    socket.receive(
      ProtobufRpcCodec.encodeTypedMethodResponse(
        pull.id,
        rpcMethods.sessionPull,
        {
          notifications: [
            {
              seq: 1n,
              payload: {
                payload: {
                  case: "runResultDone" as const,
                  value: {
                    conversationId: CID,
                    model: "gpt-5.6-sol",
                    turnToken: 1n,
                    durationMs: 7400,
                    firstTokenMs: 7200,
                    tokensPerSec: 0.7,
                  },
                },
              },
            },
          ],
          cursor: 1n,
          hasMore: false,
          oldestSeq: 1n,
        },
      ),
    );

    await expect(caughtUp).resolves.toBeUndefined();
    expect(done).toHaveLength(1);
    expect(done[0]).toMatchObject({
      model: "gpt-5.6-sol",
      durationMs: 7400,
      firstTokenMs: 7200,
      tokensPerSec: 0.7,
    });
  });
});

describe("RelayClient 通道级失败", () => {
  /*
    规格「按对话寻址 · 失败按通道隔离」：单条通道的目标不存在 / 离线 / 转发失败
    改由通道开通应答里的可区分错误码作答，「客户端据此只把那一条通道标为不可达」。

    「标为不可达」有两层，缺一不可：
      1. 状态要说实话。`reconnecting` 在这个宿主里的意思是「有人正在重试」
         （use-relay.ts 的状态注释），而通道级失败之后没有任何人在重试——连接本身
         好得很，服务端只是关掉了这一条。说成 reconnecting 会让页面一直停在
         「正在重连」上，而那条对话其实已经死了。
      2. 它必须重开得起来。用户按「重新连接」走的是 pool.reconnect → 换 socket，
         而被关掉的这条通道已经不在连接的通道表里了，换 socket 带不回它。

    RED 之前：handleChannelClosed 置 reconnecting 且没有任何重开路径，于是这条对话
    在这个标签页里永久死亡，而横幅还在说它在重试。
  */
  it("把被服务端关掉的通道标为不可达，而不是谎称还在重连", async () => {
    const { client, socket } = setup();
    await authenticate(client, socket);
    expect(client.state).toBe("connected");

    // 空载荷 = 服务端关掉了这一条通道（通道级失败的收尾）。
    socket.receive(new Uint8Array(0));

    expect(client.state).toBe("disconnected");
  });

  it("重开被服务端关掉的通道：目标声明重新发出去", async () => {
    const { client, socket } = setup();
    await authenticate(client, socket);
    socket.receive(new Uint8Array(0));

    socket.sent = [];
    void client.reopen();
    await vi.waitFor(() =>
      expect(socket.sent.length).toBeGreaterThanOrEqual(1),
    );
    // 目标声明永远是一条通道的第一帧（决策 10）。
    expect(new TextDecoder().decode(socket.sent[0])).toBe(
      machineTarget("fp-daemon"),
    );
  });

  /*
    对端**换过链路**（agentred 重启 / 中继重连）。

    通道的鉴权状态活在 daemon 那条 websocket 上，换一条之后旧通道在它那侧根本不
    存在；服务端因此判死这条通道：一帧 -32012（转发失败）+ 一帧空载荷。

    这一档与「目标不存在 / 不许寻址」不是同一件事，所以不能共用「不再重试」那条
    结论：机器还在、账号也没变，缺的只是一条新通道，而它下一秒就开得起来。此前
    这里一律落到 disconnected，于是用户看到的是「连接断了，已经不再自动重试」——
    而唯一能走的路是刷新整页（联调机 2026-09-08 实测）。

    重试排上了，`reconnecting` 这句话才是真的（use-relay.ts 的状态注释：它的意思
    是「有人正在重试」）。**没带码的那种关闭仍旧落 disconnected** —— 那时谁也说不
    出还值不值得再试，见上一条用例。
  */
  it("对端换过链路时自己把通道重开，而不是把用户扔给刷新键", async () => {
    const timers: Array<() => void> = [];
    vi.spyOn(globalThis, "setTimeout").mockImplementation(((fn: () => void) => {
      timers.push(fn);
      return 0 as unknown as ReturnType<typeof setTimeout>;
    }) as typeof setTimeout);
    const { client, socket } = setup();
    await authenticate(client, socket);

    // 服务端判死这条通道：先说为什么（通道级错误没有 id），再关掉它。
    socket.receive(encodeRpcErrorFrame(0n, -32012, "relay forward failed"));
    socket.receive(new Uint8Array(0));

    expect(client.state).toBe("reconnecting");
    socket.sent = [];
    // 排在最后的那只表就是这次重开（前面几只是在飞请求各自的超时表）。
    timers.pop()?.();
    await vi.waitFor(() =>
      expect(socket.sent.length).toBeGreaterThanOrEqual(1),
    );
    expect(new TextDecoder().decode(socket.sent[0])).toBe(
      machineTarget("fp-daemon"),
    );
  });

  it("目标不存在时不排重试：重开一万次也换不来别的答案", async () => {
    const { client, socket } = setup();
    await authenticate(client, socket);

    socket.receive(encodeRpcErrorFrame(0n, -32010, "relay target not found"));
    socket.receive(new Uint8Array(0));

    expect(client.state).toBe("disconnected");
  });
});

describe("RelayClient 同步发不出去：打上「没发出去」的记号", () => {
  // 没有通道时 request 同步失败，一个字节都没离开：必须与超时 / 断开（可能已送达）
  // 区分开，发送失败气泡才能说「重发是干净的」。
  it("通道已关闭时 request 以 notSent 拒绝", async () => {
    const { client, socket } = setup();
    await authenticate(client, socket);
    client.close();
    const err = await client
      .request(rpcMethods.sessionList, {})
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(RelayError);
    expect((err as RelayError).code).toBe(-1);
    expect((err as RelayError).notSent).toBe(true);
  });

  it("通道 send 同步抛出（字节没出去）同样是 notSent", async () => {
    const { client, socket } = setup();
    await authenticate(client, socket);
    socket.send = () => {
      throw new Error("InvalidStateError");
    };
    const err = await client
      .request(rpcMethods.sessionList, {})
      .catch((e: unknown) => e);
    expect((err as RelayError).notSent).toBe(true);
  });

  it("发出之后连接断开不带记号：它可能已送达", async () => {
    const { client, socket } = setup();
    await authenticate(client, socket);
    const inflight = client.request(rpcMethods.sessionList, {});
    socket.close();
    const err = await inflight.catch((e: unknown) => e);
    expect((err as RelayError).code).toBe(-1);
    expect((err as RelayError).notSent).toBeFalsy();
  });
});

describe("RelayClient 请求超时", () => {
  /*
    一次投不出去的请求**永不落定**。

    帧总线在拥塞时会把一条通道排着的帧整个丢掉（`relay_svc/fanout.go` 的 enqueue），
    它给自己的交代是「在飞的 RPC 会超时，调用方重试」——而这一侧压根没有超时，那句
    交代对浏览器不成立。丢掉的若是装载那一遍的 `session.list`，这一屏的 `summary`
    就永远停在 null：转录空着、输入框却照常可用，发出去的每一条都落进「还没发出去」
    那颗气泡，而页面从头到尾没有任何东西在动——只有刷新整页才好。

    超时归 transport（RelayError(-1)）而不是 rejected：这条请求**可能已经送达**，
    气泡据此说的是「再发一次可能变成两条」，那是实话。
  */
  it("请求超时后落定，而不是永远挂着", async () => {
    const timers: Array<{ fn: () => void; ms: number }> = [];
    vi.spyOn(globalThis, "setTimeout").mockImplementation(((
      fn: () => void,
      ms?: number,
    ) => {
      timers.push({ fn, ms: ms ?? 0 });
      return 0 as unknown as ReturnType<typeof setTimeout>;
    }) as typeof setTimeout);
    const { client, socket } = setup();
    await authenticate(client, socket);

    const inflight = client.request(rpcMethods.sessionList, {
      conversationIds: ["conv-1"],
    });
    const timeout = timers.pop();
    expect(timeout?.ms).toBe(RequestTimeoutMs);
    timeout!.fn();

    await expect(inflight).rejects.toMatchObject({ code: -1 });
    // 各处（审批 / 派发）认「可能已送达的超时」认的是这个判据，不是消息文字。
    expect(isRelayRequestTimeout(await inflight.catch((e: unknown) => e))).toBe(
      true,
    );
  });
});

/**
 * 连接层的重连纪律（不是通道层的）。
 *
 * 这条常驻连接在登录期间永不释放，所以「连不上」时它会一直重拨下去；退让因此是它
 * 唯一的自我约束。两件事各自会把这个约束抵消掉：
 *
 *  1. 一 `onopen` 就把失败计数归零。服务端接受 upgrade 之后随即断开是一条真实路径
 *     （连接守卫每次心跳复查账号闸门，闸门判不出来时 fail-closed），那时每条连接都在
 *     「连上 → 立刻断 → 等一个 base」上打转，等于对着一个已经不健康的依赖每秒一次，
 *     而且每一轮还各换一张票。
 *  2. 没有抖动。所有标签页看到的是同一次故障，会整整齐齐地同时回来。
 */
describe("RelayConnection 的重连退让", () => {
  const setVisibility = (state: "visible" | "hidden") =>
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      get: () => state,
    });

  afterEach(() => {
    setVisibility("visible");
    vi.restoreAllMocks();
  });

  function connectionWithSockets(): {
    sockets: BinarySocket[];
    delays: number[];
    fire: () => void;
    connection: RelayConnection;
  } {
    const sockets: BinarySocket[] = [];
    const delays: number[] = [];
    const timers: Array<() => void> = [];
    // 拨号超时（E3：不开不关的拨号也要落回退避）是另一只表，这组只量退让的节奏。
    const DIAL_TIMEOUT = 987_654;
    vi.spyOn(globalThis, "setTimeout").mockImplementation(((
      fn: () => void,
      ms?: number,
    ) => {
      if (ms === DIAL_TIMEOUT)
        return 0 as unknown as ReturnType<typeof setTimeout>;
      delays.push(ms ?? 0);
      timers.push(fn);
      return 0 as unknown as ReturnType<typeof setTimeout>;
    }) as typeof setTimeout);
    const connection = new RelayConnection({
      url: "ws://relay.test/v1/relay/client",
      jwt: "jwt",
      dialTimeoutMs: DIAL_TIMEOUT,
      reconnectDelayMs: 1000,
      stableConnectionMs: 10_000,
      random: () => 1,
      createWebSocket: () => {
        const socket = new BinarySocket();
        sockets.push(socket);
        return socket as unknown as WebSocket;
      },
    });
    return {
      sockets,
      delays,
      fire: () => timers.shift()?.(),
      connection,
    };
  }

  // 退让本身的纪律在后台时看得最清楚：可见时的第一次重拨不等退避（决策 2），见下面那几条。
  it("连上之后立刻被断开不算一次成功，退让继续增长", async () => {
    setVisibility("hidden");
    const { sockets, delays, fire, connection } = connectionWithSockets();
    const connecting = connection.connect();
    sockets[0].open();
    await connecting;
    // 连上就断（服务端接受 upgrade 之后随即关闭）。
    sockets[0].close();
    expect(delays).toEqual([1000]);

    // 重拨，再来一次同样的「连上就断」。
    fire();
    await Promise.resolve();
    await Promise.resolve();
    sockets[1].open();
    await Promise.resolve();
    sockets[1].close();
    // 计数没有被那次 onopen 抹掉，等待翻倍。
    expect(delays).toEqual([1000, 2000]);
    connection.close();
  });

  it("退让带抖动，不是一个所有标签页共用的定值", async () => {
    setVisibility("hidden");
    const { sockets, delays, connection } = connectionWithSockets();
    const connecting = connection.connect();
    sockets[0].open();
    await connecting;
    connection["opts"].random = () => 0;
    sockets[0].close();
    // 半幅抖动：random=0 取下界。定值实现在这里会给出 1000。
    expect(delays).toEqual([500]);
    connection.close();
  });

  /*
    决策 2：页面可见时意外断线，第一次重拨不等退避；之后失败照旧退避。退避是为了
    不在服务端出问题时猛拨，可见时那一次立即重试不改变这个性质——但只能是「一次」：
    连上就断的循环里每次都立即重拨，就成了每秒猛拨。
  */
  const settle = async () => {
    await Promise.resolve();
    await Promise.resolve();
  };

  it("可见时意外断线：第一次重拨不等退避，之后拨不通照旧退避", async () => {
    const { sockets, delays, fire, connection } = connectionWithSockets();
    const connecting = connection.connect();
    sockets[0].open();
    await connecting;

    sockets[0].close();
    expect(delays).toEqual([0]);

    // 重拨出去没连上（还没 open 就关了）：从这里起与今天的退避同一条阶梯。
    fire();
    await settle();
    sockets[1].close();
    expect(delays).toEqual([0, 1000]);

    fire();
    await settle();
    sockets[2].close();
    expect(delays).toEqual([0, 1000, 2000]);
    connection.close();
  });

  it("可见时连上就断的循环：只有第一次立即重拨", async () => {
    const { sockets, delays, fire, connection } = connectionWithSockets();
    const connecting = connection.connect();
    sockets[0].open();
    await connecting;
    sockets[0].close();

    fire();
    await settle();
    sockets[1].open();
    await settle();
    sockets[1].close();

    fire();
    await settle();
    sockets[2].open();
    await settle();
    sockets[2].close();

    expect(delays).toEqual([0, 1000, 2000]);
    connection.close();
  });

  it("稳定过的连接再断：又能立即重拨一次", async () => {
    const { sockets, delays, fire, connection } = connectionWithSockets();
    const connecting = connection.connect();
    sockets[0].open();
    await connecting;
    sockets[0].close();

    fire();
    await settle();
    sockets[1].open();
    await settle();
    sockets[1].close();
    expect(delays).toEqual([0, 1000]);

    // 这一条活满了「稳定」的门槛才断。
    connection["opts"].stableConnectionMs = 0;
    fire();
    await settle();
    sockets[2].open();
    await settle();
    sockets[2].close();
    expect(delays).toEqual([0, 1000, 0]);
    connection.close();
  });

  it("隐藏时断线照旧退避：回到前台由池子换连接", async () => {
    setVisibility("hidden");
    const { sockets, delays, connection } = connectionWithSockets();
    const connecting = connection.connect();
    sockets[0].open();
    await connecting;

    sockets[0].close();
    expect(delays).toEqual([1000]);
    connection.close();
  });

  // 换连接（前台恢复 / 人点「重新连接」）本身就是那一次不等的拨号：新连接建不起来
  // 按现有退避重试，而不是再立即补拨一次。
  it("reconnect 换出去的新连接拨不通：照旧退避", async () => {
    const { sockets, delays, connection } = connectionWithSockets();
    const connecting = connection.connect();
    sockets[0].open();
    await connecting;

    void connection.reconnect();
    await settle();
    sockets[1].close();
    expect(delays).toEqual([1000]);
    connection.close();
  });
});

/**
 * 主动关闭（登出 / 池子 closeAll）要打断一次还在换票的重连：票回来之后再拨号，就是
 * 一条池子已经不认的连接在后台自己连上、断了又一直退让重拨下去。前台恢复那一下
 * （切回页面立即重连）让「关闭时恰好有一次重连在途」不再罕见。
 */
describe("RelayConnection：关闭打断在途的重连", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  function connectionWithPendingTicket() {
    const sockets: BinarySocket[] = [];
    const releases: Array<() => void> = [];
    const connection = new RelayConnection({
      url: "ws://relay.test/v1/relay/client",
      jwt: "jwt",
      refreshCredentials: () =>
        new Promise((resolve) => {
          releases.push(() =>
            resolve({ url: "ws://relay.test/v1/relay/client", jwt: "jwt-2" }),
          );
        }),
      createWebSocket: () => {
        const socket = new BinarySocket();
        sockets.push(socket);
        return socket as unknown as WebSocket;
      },
    });
    return { sockets, releases, connection };
  }

  it("手动重连换票途中被关闭：票回来之后不再拨号，停在 disconnected", async () => {
    const { sockets, releases, connection } = connectionWithPendingTicket();
    const connecting = connection.connect();
    sockets[0].open();
    await connecting;

    const reconnecting = connection.reconnect();
    connection.close();
    releases.shift()?.();
    await reconnecting;

    expect(sockets).toHaveLength(1);
    expect(connection.state).toBe("disconnected");
  });

  it("断线退让后的重拨换票途中被关闭：同样不再拨号", async () => {
    const timers: Array<() => void> = [];
    vi.spyOn(globalThis, "setTimeout").mockImplementation(((fn: () => void) => {
      timers.push(fn);
      return 0 as unknown as ReturnType<typeof setTimeout>;
    }) as typeof setTimeout);
    const { sockets, releases, connection } = connectionWithPendingTicket();
    const connecting = connection.connect();
    sockets[0].open();
    await connecting;
    sockets[0].close();
    timers.shift()?.();

    connection.close();
    releases.shift()?.();
    await Promise.resolve();
    await Promise.resolve();
    await Promise.resolve();

    expect(sockets).toHaveLength(1);
    expect(connection.state).toBe("disconnected");
  });
});

/**
 * 帧上的**发生时刻**要一路交到 handler 手里。
 *
 * 浏览器的转录是从帧现折的,除了这一格没有别的时刻可读(桌面端读的是自己库里的
 * chat_messages.createtime)。少了它,控制台上每条消息都不显示时间。
 *
 * 三条投递路径的时刻各有来路,而只有这一层同时认得三条:补齐(server 镜像的一页 /
 * 客户端自己回机器补的一页)带着原点报的时刻,实时帧没有 —— 它刚刚才到,此刻就是它
 * 的时刻。所以在这里分流,而不是让每个宿主各判一次。
 */
describe("帧的发生时刻", () => {
  it("补齐的一页把每一帧报的 createtime 交给 handler", () => {
    const seen: Array<[string, number]> = [];
    applyDurableFrames(
      [
        {
          seq: 12,
          createtime: 1700000000111,
          method: "runtime.event",
          params: {
            conversationId: CID,
            seq: 12,
            event: { kind: "text_delta", text: "hi" },
          },
        },
        {
          seq: 13,
          method: "runtime.event",
          params: {
            conversationId: CID,
            seq: 13,
            event: { kind: "text_delta", text: "there" },
          },
        },
      ] as unknown as DurableNotification[],
      {
        onEvent: (frame, createtime) => {
          seen.push([
            (frame.event as { text?: string }).text ?? "",
            createtime ?? -1,
          ]);
        },
      },
    );

    // 没报过的那一条留 0:「不知道」不能在这一层被补成当下,补齐是成批到达的。
    expect(seen).toEqual([
      ["hi", 1700000000111],
      ["there", 0],
    ]);
  });
});

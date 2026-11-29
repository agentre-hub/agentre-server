import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { rpcMethods } from "@agentre-hub/agentre-wire";
/**
 * R15 / R16 的派发逻辑单测（测试接缝 8 的 web 侧）：
 *   - R15d 守卫：从 web 派发时跳过 device_id 为空的「本机」档，只在 agentred 里按
 *     顺序取第一档可用的；全部不可用时返回 null（前端逐档渲染原因，不静默失败）。
 *   - R16：runtime.run 成功后立刻把这条对话保存进账号（POST /v1/saved-sessions），
 *     于是新对话不经手动保存就出现在「对话」页——发起即保存（2026-08-18-server-
 *     session-mirror 决策 2），镜像随即对它开始。
 *   - R17：派发的 RunParams 不注入 mcpServers —— org / subagent / hook 用不了这件事
 *     在发起前由界面说明，逻辑层不注入这三个内置工具。
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "@/lib/api";
import { relayClientPool } from "@/lib/relayClientPool";
import { ensureRelayTicket } from "@/lib/relayTicket";
import { RelayClient, RelayError } from "@/lib/relayClient";
import {
  DispatchConnectionError,
  DispatchRunError,
  deriveTitle,
  dispatchNewConversation,
  fetchDispatchPlan,
  toNewSessionPlanView,
  type DispatchDevice,
  type DispatchPlan,
} from "@/lib/dispatch";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("@/lib/relayClient", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/relayClient")>();
  return { ...actual, RelayClient: vi.fn() };
});
vi.mock("@/lib/relayTicket", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/relayTicket")>();
  return {
    ...actual,
    browserDisplayName: () => "Chrome · macOS",
    // 自建连接那一路现在向 relayClientPool 借，票由池子取（此前是直接用调用方
    // sourceClient 手里那张）。两者是同一张票：peerFingerprint 都来自 localStorage。
    ensureRelayTicket: vi.fn(),
  };
});

const mockedApi = vi.mocked(api);
const MockRelayClient = vi.mocked(RelayClient);
const mockedTicket = vi.mocked(ensureRelayTicket);

/**
 * 一份选中某台设备的派发计划（GET /v1/workspace/dispatch-target 的应答形状）。
 * 选中的那台排在最前；`others` 是没通过的那些，各带原因码。
 */
function chosenPlan(input: {
  fingerprint: string;
  deviceId: number;
  name: string;
  kind: "agentred" | "desktop";
  runtime: string;
  cwd: string;
  engineSyncId?: string;
  others?: DispatchDevice[];
}): DispatchPlan {
  const engineSyncId = input.engineSyncId ?? "eng-1";
  return {
    agent_sync_id: "agent-1",
    found: true,
    chosen_by: "account_order",
    engine: { sync_id: engineSyncId, name: "引擎", runtime: input.runtime },
    devices: [
      {
        device_id: input.deviceId,
        device_fingerprint: input.fingerprint,
        device_name: input.name,
        kind: input.kind,
        eligible: true,
        chosen: true,
        reason: reason(""),
      },
      ...(input.others ?? []),
    ],
    chosen: {
      device_fingerprint: input.fingerprint,
      device_id: input.deviceId,
      device_name: input.name,
      kind: input.kind,
      cwd: input.cwd,
      engine_sync_id: engineSyncId,
      runtime: input.runtime,
    },
    projects: [],
  };
}

function reason(code: string) {
  return {
    code,
    last_seen: 0,
    runtime: "",
    labels: [],
    project: "",
    provider: "",
    engine: "",
  };
}

const availablePlan = chosenPlan({
  fingerprint: "fp-online",
  deviceId: 21,
  name: "公司 Mac mini",
  kind: "agentred",
  runtime: "codex",
  cwd: "/srv/agentre-server",
  others: [
    {
      device_id: 20,
      device_fingerprint: "fp-offline",
      device_name: "书房小主机",
      kind: "agentred",
      eligible: false,
      chosen: false,
      reason: reason("offline"),
    },
  ],
});

// R17：选中的是桌面端时（kind=desktop），发起前界面据此说明 org/subagent/hook 可用
// （见 newconv/DraftSession）。逻辑层照常用 runtime.run 把对话建到那台桌面端上，不注入
// mcpServers。
const desktopPlan = chosenPlan({
  fingerprint: "fp-desk",
  deviceId: 30,
  name: "家里 Mac mini",
  kind: "desktop",
  runtime: "claudecode",
  cwd: "/Users/wyz/agentre-server",
  engineSyncId: "eng-desk",
});

const agentredPiPlan = chosenPlan({
  fingerprint: "fp-pi",
  deviceId: 40,
  name: "Pi 主机",
  kind: "agentred",
  runtime: "piagent",
  cwd: "/srv/pi-project",
});

// 云端（agentred）派发只带引擎配置的**非敏感身份**：type 与 sync_id。
//
// ACP 启动身份（acpCommand / acpArgs）是引擎配置 config 里的一段任意 argv，可能夹带
// 凭据，因此**绝不**下发浏览器：浏览器只把 sync_id 带在 runtime.run 的 engine_profile
// 与 engine_profile_sync_id 上，由 daemon 从账号引擎快照按它取整份配置。
const agentredSyncPlan = chosenPlan({
  fingerprint: "fp-acp",
  deviceId: 41,
  name: "ACP 主机",
  kind: "agentred",
  runtime: "acp",
  cwd: "/srv/acp-project",
  engineSyncId: "eng-acp",
});

const allUnavailablePlan: DispatchPlan = {
  agent_sync_id: "agent-1",
  found: false,
  engine: { sync_id: "eng-1", name: "引擎", runtime: "claudecode" },
  devices: [
    {
      device_id: 20,
      device_fingerprint: "fp-offline",
      device_name: "书房小主机",
      kind: "agentred",
      eligible: false,
      chosen: false,
      reason: reason("offline"),
    },
  ],
  chosen: null,
  projects: [],
};

function fakeClient() {
  return {
    connect: vi.fn(async () => {}),
    request: vi.fn(
      async (_method: unknown, params?: unknown): Promise<unknown> => ({
        // daemon 是回声的（handlers/runtime.go 的 wire.RunAck{ConversationID:
        // p.ConversationID}），假的照它来。
        conversationId:
          (params as { conversationId?: string })?.conversationId ?? "",
      }),
    ),
    close: vi.fn(),
  };
}

const sourceClient = {
  peerFingerprint: "fp-web",
  clientName: "Chrome · macOS",
  accessToken: "web-jwt",
  expiresAt: Date.now() + 120_000,
};

// RelayClient 是被 `new` 出来的。vitest 4 起，mock 收到构造调用会直接
// `Reflect.construct(impl)`，箭头函数不可构造（TypeError: ... is not a constructor），
// 所以假实现必须写成普通函数——构造调用返回对象即覆盖 this，拿到的还是这个假 client。
beforeEach(() => {
  // 中继连接是池化的：不收掉的话，上一条用例建的那条会被下一条借走。
  relayClientPool.closeAll();
  vi.clearAllMocks();
  mockedTicket.mockResolvedValue({
    accessToken: "relay-token",
    expiresAt: Date.now() + 120_000,
    peerFingerprint: "browser-1",
    clientName: "Chrome · macOS",
  });
  MockRelayClient.mockImplementation(function () {
    return fakeClient();
  } as never);
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("标题", () => {
  it("从首条消息派生标题（首行 + 截断）", () => {
    expect(deriveTitle("  讲讲这个项目  \n第二行")).toBe("讲讲这个项目");
    expect(deriveTitle("x".repeat(80)).length).toBeLessThanOrEqual(61);
  });
});

/**
 * Pi 那三步的假执行端：把调用方报的会话号**原样回声**回去。
 *
 * 此前这几条用例靠 `vi.spyOn(Math, "random")` 把号摆到 7001/7002/7003 —— 那等于在
 * 测试里复刻取号函数的内部算法，取号方式一换（随机 → 雪花）就全红，而它们真正
 * 断言的是「三步用的是同一代身份」，跟号是几无关。daemon 本来就是回声的
 * （`handlers/runtime.go` 的 `wire.RunAck{SessionID: p.SessionID}`），假的照它来，
 * 顺带比钉常量更像真的。
 */
function echoedConversationId(params: unknown): string {
  return (params as { conversationId: string }).conversationId;
}

/** 三次 runtime.run 报的对话身份。 */
function runConversationIds(client: ReturnType<typeof fakeClient>): unknown[] {
  return client.request.mock.calls
    .filter(([method]) => method === rpcMethods.runtimeRun)
    .map(([, value]) => (value as Record<string, unknown>).conversationId);
}

/** 浏览器铸的 UUIDv7（决策 1）的规范形式。 */
const CONVERSATION_ID =
  /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

describe("dispatchNewConversation（R15 派发 + R16 发起即保存）", () => {
  it("交回执行端 ack 里那个对话身份，并按它保存进账号", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    const out = await dispatchNewConversation({
      plan: availablePlan,
      message: "真实协议 ACK",
      sourceClient,
    });

    expect(out.conversationId).toMatch(CONVERSATION_ID);
    expect(mockedApi).toHaveBeenCalledWith("/v1/saved-sessions", {
      method: "POST",
      body: expect.stringContaining(
        `"conversation_id":"${out.conversationId}"`,
      ),
    });
  });

  it("向选中的 agentred 发 runtime.run，随后立刻把这条对话保存进账号（R16）", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    const out = await dispatchNewConversation({
      plan: availablePlan,
      message: "讲讲这个项目",
      sourceClient,
    });

    // 通道声明的目标是选中那一档（决策 11：新建对话按机器寻址——对话还不存在，
    // 服务端解析不出承载它的机器）。
    //
    // 票来自 relayClientPool 而不是调用方手里那张：连接是**账号级共享**的，谁的
    // 票说了算不能由借用方决定。
    const constructorOpts = MockRelayClient.mock.calls[0][0];
    expect(constructorOpts.target).toBe("machine:fp-online");
    await expect(constructorOpts.credential()).resolves.toBe("relay-token");

    const [method, params] = client.request.mock.calls[0];
    const p = params as Record<string, unknown>;
    expect(method).toBe(rpcMethods.runtimeRun);
    // 号由发起端（这个浏览器）铸：UUIDv7 的规范形式。
    expect(p.conversationId).toMatch(CONVERSATION_ID);
    expect(p.agentSyncId).toBe("agent-1");
    expect(p.cwd).toBe("/srv/agentre-server");
    expect(p.userText).toBe("讲讲这个项目");
    expect(p.title).toBe("讲讲这个项目");
    expect(p.backend).toBeUndefined();
    expect(p.engineProfile).toEqual({ type: "codex", syncId: "eng-1" });
    expect(p.engineProfileSyncId).toBe("eng-1");
    expect(p.sourceDevice).toBe("fp-web");
    expect(p.sourceDeviceName).toBe("Chrome · macOS");
    // R17：不注入 mcpServers —— org / subagent / hook 用不了。
    expect(p.mcpServers).toBeUndefined();

    // R16：run 成功后立刻 POST /v1/saved-sessions，让这条对话保存进账号（发起即保存）。
    //
    // 身份的两半分开报：承载它的是那台 agentred，发起它的是这个浏览器。合成一个
    // 值的话这条对话在镜像里永远匹配不上 —— 账号里保存了，左栏却一行都没有。
    expect(mockedApi).toHaveBeenCalledWith("/v1/saved-sessions", {
      method: "POST",
      body: JSON.stringify({
        device_fingerprint: "fp-online",
        peer_fingerprint: "fp-web",
        conversation_id: out.conversationId,
      }),
    });

    expect(out).toEqual({
      conversationId: out.conversationId,
      deviceId: 21,
      deviceFingerprint: "fp-online",
      // 交出去的必须是这条对话的**发起端**——就是这个浏览器。落地那一屏拿它去问
      // 镜像的历史与「已读」；给成机器指纹的话两处都在问一个账号里不存在的身份。
      peerFingerprint: "fp-web",
      // 与送给 daemon 的那一份是同一个 deriveTitle 结果：落地那一屏拿它填掉摘要
      // 还没回来那一段，用户不必先看一串会话号。
      title: "讲讲这个项目",
      // 送过线的那一句原样交回：落地那一屏拿它接上草稿页画的那条气泡，转录的两条
      // 真来路（镜像 / 中继）都还在往返时那一带才不是一片骨架。
      userText: "讲讲这个项目",
      // 跟随 Agent 绑定：没什么可钉，恒为真。力度同理（没选就没什么可钉）。
      modelPinned: true,
      reasoningEffortPinned: true,
      // 存进账号了：左栏这一轮取数就列得出它。
      savedToAccount: true,
    });
    // 不关：连接归池子，派发只是把租约还回去。
    expect(client.close).not.toHaveBeenCalled();
  });

  it("云端派发只把引擎配置的 type 与 syncId 编进 runtime.run，浏览器数据里没有 ACP 启动身份", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    await dispatchNewConversation({
      plan: agentredSyncPlan,
      message: "用 ACP 跑一轮",
      sourceClient,
    });

    const [method, params] = client.request.mock.calls[0];
    expect(method).toBe(rpcMethods.runtimeRun);
    const p = params as Record<string, unknown>;
    // 服务端派发计划里只有 sync_id，浏览器自己拼不出任何启动命令。
    expect(p.engineProfile).toEqual({ type: "acp", syncId: "eng-acp" });
    expect(p.engineProfileSyncId).toBe("eng-acp");
    const choice = agentredSyncPlan.chosen!;
    expect(choice).not.toHaveProperty("acp_command");
    expect(choice).not.toHaveProperty("acp_args");

    // 真正过线的是这份 JS 对象编出来的 protobuf。确认 sync_id 确实落在 EngineProfile
    // 的 sync_id 与 engine_profile_sync_id 上，而不是在编码那一跳被静默丢掉——那会把
    // 这条用例变成只测了一个没人看的对象。ACP 启动身份必须一个字都没有。
    const encoded = toBinary(
      rpcMethods.runtimeRun.request,
      create(rpcMethods.runtimeRun.request, p as never),
    );
    const decoded = fromBinary(rpcMethods.runtimeRun.request, encoded);
    expect(decoded.engineProfile?.syncId).toBe("eng-acp");
    expect(decoded.engineProfile?.type).toBe("acp");
    expect(decoded.engineProfileSyncId).toBe("eng-acp");
    // 过线的引擎配置只有身份：type + syncId。整份 config 正文一个键都没有过线，
    // 包括 ACP 启动身份本身。
    expect(decoded.engineProfile?.name).toBe("");
    expect(decoded.engineProfile?.modelRoutes).toBe("");
    expect(decoded.engineProfile?.sandbox).toBe("");
    expect(decoded.engineProfile?.envJson).toBe("");
    expect(decoded.engineProfile?.acpCommand).toBe("");
    expect(decoded.engineProfile?.acpArgs).toEqual([]);
    expect(decoded.cliPath).toBe("");
  });

  it("没有设备通过时直接抛错，不发任何中继帧", async () => {
    await expect(
      dispatchNewConversation({
        plan: allUnavailablePlan,
        message: "hi",
        sourceClient,
      }),
    ).rejects.toThrow("no available device");
    expect(MockRelayClient).not.toHaveBeenCalled();
    expect(mockedApi).not.toHaveBeenCalled();
  });

  // R17：目标是桌面端时，同一套 runtime.run 把对话建到那台桌面端上——带着第一句、
  // 发起方身份与那台机器上的项目路径；不注入 mcpServers（org/subagent/hook 是桌面端
  // 本机内置工具，可用性由发起前的界面按 kind=desktop 如实说明，不由浏览器注入）。
  it("目标是桌面端时向桌面端发 runtime.run 建会话（不注入 mcpServers）", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    const out = await dispatchNewConversation({
      plan: desktopPlan,
      message: "帮我看看这个项目",
      sourceClient,
    });

    const constructorOpts = MockRelayClient.mock.calls[0][0];
    expect(constructorOpts.target).toBe("machine:fp-desk");
    await expect(constructorOpts.credential()).resolves.toBe("relay-token");

    const [method, params] = client.request.mock.calls[0];
    const p = params as Record<string, unknown>;
    expect(method).toBe(rpcMethods.runtimeRun);
    expect(p.conversationId).toMatch(CONVERSATION_ID);
    expect(p.agentSyncId).toBe("agent-1");
    expect(p.cwd).toBe("/Users/wyz/agentre-server");
    expect(p.userText).toBe("帮我看看这个项目");
    expect(p.title).toBe("帮我看看这个项目");
    expect(p.backend).toBeUndefined();
    expect(p.engineProfile).toEqual({ type: "claudecode", syncId: "eng-desk" });
    expect(p.engineProfileSyncId).toBe("eng-desk");
    expect(p.sourceDevice).toBe("fp-web");
    expect(p.sourceDeviceName).toBe("Chrome · macOS");
    expect(p.mcpServers).toBeUndefined();

    // R16：桌面端建会话成功后同样立刻把这条保存进账号。目标换成桌面端不改变这件事：
    // 发起端仍是这个浏览器，承载它的是那台桌面机。
    expect(mockedApi).toHaveBeenCalledWith("/v1/saved-sessions", {
      method: "POST",
      body: JSON.stringify({
        device_fingerprint: "fp-desk",
        peer_fingerprint: "fp-web",
        conversation_id: out.conversationId,
      }),
    });

    expect(out).toEqual({
      conversationId: out.conversationId,
      deviceId: 30,
      deviceFingerprint: "fp-desk",
      peerFingerprint: "fp-web",
      title: "帮我看看这个项目",
      userText: "帮我看看这个项目",
      // 跟随 Agent 绑定：没什么可钉，恒为真。力度同理（没选就没什么可钉）。
      modelPinned: true,
      reasoningEffortPinned: true,
      savedToAccount: true,
    });
    // 不关：连接归池子，派发只是把租约还回去。
    expect(client.close).not.toHaveBeenCalled();
  });

  // R16 的发起即保存是**派发成功之后**的收尾动作:runtime.run 一旦返回 ack,那台机器上
  // 就已经真真切切多了一条会话。此时把保存写失败(网络抖动 / server 500)报成派发
  // 失败,界面会说「联系不上这台机器,请重试」——用户一重试就凭空又开一条真会话,
  // 而第一条还留在机器上跑。保存写不进去只是这条不会自动出现在「对话」页,不该
  // 把已经成功的派发说成失败。
  //
  // 但「不算失败」不等于「不必说」：这一格与隔壁 modelPinned / reasoningEffortPinned
  // 同一条规矩——钉不住不算派发失败,**但要如实回报**。此前这里是个空 catch,于是
  // 用户看到的是右栏开着这条对话、左栏一行都没有,而界面一声不吭(2026-09-05 dev 库
  // 漂移那次,server 连着三次 500,控制台完全无感)。
  it("保存写失败不把已经成功的派发报成失败(否则重试会开出第二条真会话),但如实报回 savedToAccount:false", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);
    mockedApi.mockRejectedValue(new Error("saved-sessions unavailable"));

    const out = await dispatchNewConversation({
      plan: availablePlan,
      message: "讲讲这个项目",
      sourceClient,
    });

    expect(client.request).toHaveBeenCalled();
    expect(out).toEqual({
      conversationId: out.conversationId,
      deviceId: 21,
      deviceFingerprint: "fp-online",
      peerFingerprint: "fp-web",
      title: "讲讲这个项目",
      // 送过线的那一句原样交回：落地那一屏拿它接上草稿页画的那条气泡，转录的两条
      // 真来路（镜像 / 中继）都还在往返时那一带才不是一片骨架。
      userText: "讲讲这个项目",
      // 跟随 Agent 绑定：没什么可钉，恒为真。力度同理（没选就没什么可钉）。
      modelPinned: true,
      reasoningEffortPinned: true,
      // 这一格就是那句「如实回报」：会话真开起来了，但账号里没有它。
      savedToAccount: false,
    });
    // 不关：连接归池子，派发只是把租约还回去。
    expect(client.close).not.toHaveBeenCalled();
  });

  it("连接失败时抛错并释放连接，不静默", async () => {
    const client = fakeClient();
    client.connect.mockRejectedValue(new Error("connect refused"));
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    await expect(
      dispatchNewConversation({
        plan: availablePlan,
        message: "hi",
        sourceClient,
      }),
    ).rejects.toEqual(expect.any(DispatchConnectionError));
    expect(client.request).not.toHaveBeenCalled();
    // 连不上那一条**要**关掉：池子当场把这个失败条目摘掉，不留给下一个人捡到
    // 一条注定发不出请求的连接。
    expect(client.close).toHaveBeenCalled();
  });

  it("连接成功后 runtime.run 失败时保留远端错误并标记为运行失败", async () => {
    const client = fakeClient();
    client.request.mockRejectedValue(
      new Error('exec: "claude": executable file not found in $PATH'),
    );
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    await expect(
      dispatchNewConversation({
        plan: availablePlan,
        message: "hi",
        sourceClient,
      }),
    ).rejects.toMatchObject({
      name: "DispatchRunError",
      message: 'exec: "claude": executable file not found in $PATH',
    } satisfies Partial<DispatchRunError>);
    expect(client.connect).toHaveBeenCalled();
    // 派发失败也不关这条连接：它可能正被详情页用着。
    expect(client.close).not.toHaveBeenCalled();
  });

  it("连接复用期间 socket 未就绪时标记为连接失败，不谎称 Agent 启动失败", async () => {
    const client = fakeClient();
    client.request.mockRejectedValue(
      new RelayError(-1, "relay: 连接未就绪", null),
    );

    await expect(
      dispatchNewConversation({
        plan: availablePlan,
        message: "hi",
        sourceClient,
        client: client as never,
      }),
    ).rejects.toEqual(expect.any(DispatchConnectionError));
    expect(client.close).not.toHaveBeenCalled();
  });

  it("agentred 上的 Pi 用同一代身份完成注册、准备、启动后才算派发成功", async () => {
    const client = fakeClient();
    let step = 0;
    client.request.mockImplementation(
      async (method: unknown, params?: unknown) => {
        if (method !== rpcMethods.runtimeRun) return {};
        step += 1;
        const conversationId = echoedConversationId(params);
        // 第一步是注册，它还没有 provider 会话；后两步才带回来。
        return step === 1
          ? { conversationId }
          : { conversationId, providerSessionId: "pi-provider-1" };
      },
    );
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    const out = await dispatchNewConversation({
      plan: agentredPiPlan,
      message: "用 Pi 看看",
      sourceClient,
    });

    const runs = client.request.mock.calls.filter(
      ([method]) => method === rpcMethods.runtimeRun,
    );
    expect(runs).toHaveLength(3);
    const params = runs.map(([, value]) => value as Record<string, unknown>);
    // 三步同一个号，且就是最终交出去的那一个 —— 这才是「同一代身份」的意思。
    expect(new Set(runConversationIds(client)).size).toBe(1);
    expect(params[0].conversationId).toBe(out.conversationId);
    expect(params[0].permissionMode).toEqual(expect.any(String));
    expect(params[0].permissionMode).not.toBe("");
    expect(params[1].permissionMode).toBe(params[0].permissionMode);
    expect(params[2].permissionMode).toBe(params[0].permissionMode);
    expect(params[0].providerSessionId).toBeUndefined();
    expect(params[1].providerSessionId).toBeUndefined();
    expect(params[2].providerSessionId).toBe("pi-provider-1");
    expect(mockedApi).toHaveBeenCalledTimes(1);
  });

  // Given 本站用 http 部署（`http://<内网主机>:8443` = 非安全上下文，那里
  // `crypto.randomUUID` 带 [SecureContext] 门槛、根本不存在）/ When 往 agentred 上的
  // Pi 派发 / Then 三步照常走完。
  //
  // 回归：这一代身份此前直接调 `crypto.randomUUID()`，在 http 部署上抛 TypeError。
  // 它既不是 DispatchRunError 也不是 DispatchConnectionError，草稿页于是落到兜底那
  // 一支，对着一台连得上的机器说「连不上 coding，请重试」——而一帧中继都没发出去。
  it("非安全上下文里（http 部署，没有 crypto.randomUUID）Pi 派发照常完成", async () => {
    const realCrypto = globalThis.crypto;
    vi.stubGlobal("crypto", {
      getRandomValues: (buffer: Uint8Array) =>
        realCrypto.getRandomValues(buffer),
    });
    expect(typeof crypto.randomUUID).toBe("undefined");

    const client = fakeClient();
    let step = 0;
    client.request.mockImplementation(
      async (method: unknown, params?: unknown) => {
        if (method !== rpcMethods.runtimeRun) return {};
        step += 1;
        const conversationId = echoedConversationId(params);
        return step === 1
          ? { conversationId }
          : { conversationId, providerSessionId: "pi-provider-2" };
      },
    );
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    const out = await dispatchNewConversation({
      plan: agentredPiPlan,
      message: "用 Pi 看看",
      sourceClient,
    });

    const runs = client.request.mock.calls.filter(
      ([method]) => method === rpcMethods.runtimeRun,
    );
    expect(runs).toHaveLength(3);
    const owners = runs.map(
      ([, value]) => (value as Record<string, unknown>).permissionMode,
    );
    expect(owners[0]).toEqual(expect.any(String));
    expect(owners[0]).not.toBe("");
    expect(new Set(owners).size).toBe(1);
    expect(runConversationIds(client)[0]).toBe(out.conversationId);
  });

  it("Pi 注册后准备失败会清理这一代，且不保存未启动的会话", async () => {
    const client = fakeClient();
    client.request.mockImplementation(
      async (method: unknown, params?: unknown) => {
        if (method === rpcMethods.runtimeAbort) return {};
        const runCount = client.request.mock.calls.filter(
          ([called]) => called === rpcMethods.runtimeRun,
        ).length;
        if (runCount === 1)
          return { conversationId: echoedConversationId(params) };
        throw new Error("Pi prepare failed");
      },
    );
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    await expect(
      dispatchNewConversation({
        plan: agentredPiPlan,
        message: "用 Pi 看看",
        sourceClient,
        client: client as never,
      }),
    ).rejects.toMatchObject({
      name: "DispatchRunError",
      message: "Pi prepare failed",
    });
    // 清理的必须是**刚注册的那一条**，不是随手一个号。
    expect(client.request).toHaveBeenCalledWith(rpcMethods.runtimeAbort, {
      conversationId: runConversationIds(client)[0],
    });
    expect(mockedApi).not.toHaveBeenCalled();
    expect(client.close).not.toHaveBeenCalled();
  });

  /**
   * 第一句话里贴的图必须跟着这一次派发过线。
   *
   * 此前 `DispatchInput` 上根本没有这一维：草稿页的输入框把图片按钮摆着、缩略图
   * 也贴上了,按下发送时 `ChatComposer` 把 `images` 交了出来 —— 而这里只接得住
   * `message`。于是第一句话是纯文本发出去的,屏幕上不报一个字,用户拿不到任何
   * 「图没送到」的迹象。编码与会话详情那条路共用 `encodeUserBlocks`:同一个
   * `runtime.run` 字段不该有两种拼法。
   */
  it("第一句话里贴的图随这一次派发过线（userBlocks）", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    await dispatchNewConversation({
      plan: availablePlan,
      message: "这张图哪里不对",
      sourceClient,
      images: [
        {
          dataUrl: "data:image/png;base64,AQID",
          mediaType: "image/png",
          name: "shot.png",
        },
      ],
    });

    const [method, params] = client.request.mock.calls[0];
    expect(method).toBe(rpcMethods.runtimeRun);
    expect(params).toMatchObject({
      userText: "这张图哪里不对",
      userBlocks: [
        {
          type: "image",
          data: new TextEncoder().encode(
            JSON.stringify({
              media_type: "image/png",
              source: { inline: "AQID" },
            }),
          ),
        },
      ],
    });
  });

  it("没贴图时不带 userBlocks 过线——空清单等于在主张「这一轮有附件」", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    await dispatchNewConversation({
      plan: availablePlan,
      message: "只有文字",
      sourceClient,
      images: [],
    });

    const p = client.request.mock.calls[0][1] as Record<string, unknown>;
    expect(p.userBlocks).toBeUndefined();
  });
});

// 派发计划（GET /v1/workspace/dispatch-target）是按设备的判定；fetchDispatchPlan 的临时
// 适配层把它映射回草稿页芯片还在用的执行目标档形状（任务 24 换成共享包的设备芯片）。
describe("fetchDispatchPlan", () => {
  const reason = (code: string) => ({
    code,
    last_seen: 0,
    runtime: "",
    labels: [],
    project: "",
    provider: "",
    engine: "",
  });
  const response = {
    agent_sync_id: "agent-1",
    found: true,
    chosen_by: "account_order",
    engine: { sync_id: "eng-1", name: "Claude Code", runtime: "claudecode" },
    devices: [
      {
        device_id: 21,
        device_fingerprint: "fp-a",
        device_name: "公司 Mac mini",
        kind: "agentred",
        eligible: true,
        chosen: true,
        reason: reason(""),
      },
      {
        device_id: 22,
        device_fingerprint: "fp-b",
        device_name: "家里",
        kind: "desktop",
        eligible: false,
        chosen: false,
        reason: reason("app_not_running"),
      },
      {
        device_id: 23,
        device_fingerprint: "fp-c",
        device_name: "书房",
        kind: "agentred",
        eligible: false,
        chosen: false,
        reason: reason("no_project_path"),
      },
      {
        device_id: 24,
        device_fingerprint: "fp-d",
        device_name: "实验室",
        kind: "agentred",
        eligible: false,
        chosen: false,
        reason: reason("label_missing"),
      },
    ],
    chosen: {
      device_fingerprint: "fp-a",
      device_id: 21,
      device_name: "公司 Mac mini",
      kind: "agentred",
      cwd: "/srv/agentre-server",
      engine_sync_id: "eng-1",
      runtime: "claudecode",
    },
    projects: [{ sync_id: "proj-1", name: "agentre", configured: true }],
  };

  it("查询串带上成员与项目", async () => {
    mockedApi.mockResolvedValue(response);

    await fetchDispatchPlan({
      agentSyncId: "agent-1",
      projectSyncId: "proj-1",
    });

    expect(mockedApi).toHaveBeenCalledWith(
      "/v1/workspace/dispatch-target?agent_sync_id=agent-1&project_sync_id=proj-1",
    );
  });

  it("不带项目时只有成员 —— 不挑项目是一条自由会话，不是缺参数", async () => {
    mockedApi.mockResolvedValue(response);

    await fetchDispatchPlan({ agentSyncId: "agent-1" });

    expect(mockedApi).toHaveBeenCalledWith(
      "/v1/workspace/dispatch-target?agent_sync_id=agent-1",
    );
  });

  // 「在哪台设备上跑」手动挑了一台、模型胶囊为这次换了一份引擎配置：两者都作为查询参数
  // 送回去，由服务端的共享派发函数重算（cwd 只在选中的那台上）。
  it("手动设备与换用的引擎配置带进查询串", async () => {
    mockedApi.mockResolvedValue(response);

    await fetchDispatchPlan({
      agentSyncId: "agent-1",
      projectSyncId: "proj-1",
      device: "fp-b",
      engineSyncId: "eng-2",
    });

    expect(mockedApi).toHaveBeenCalledWith(
      "/v1/workspace/dispatch-target?agent_sync_id=agent-1&project_sync_id=proj-1&device=fp-b&engine_sync_id=eng-2",
    );
  });

  it("应答原样交回，不再映射成执行目标档", async () => {
    mockedApi.mockResolvedValue(response);

    const plan = await fetchDispatchPlan({ agentSyncId: "agent-1" });

    expect(plan).toEqual(response);
  });

  // 发给执行端的是引擎配置的身份：agentred 的引擎快照里只有引擎配置，桌面端按
  // engine_profile_sync_id 复核这份配置。
  it("派发把选中那份引擎配置的 sync_id 送给执行端", async () => {
    mockedApi.mockResolvedValue(response);
    const plan = await fetchDispatchPlan({ agentSyncId: "agent-1" });

    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);
    await dispatchNewConversation({ plan, message: "hi", sourceClient });
    const p = client.request.mock.calls[0][1] as Record<string, unknown>;
    expect(p.engineProfile).toEqual({ type: "claudecode", syncId: "eng-1" });
    expect(p.engineProfileSyncId).toBe("eng-1");
  });
});

/**
 * 共享包「将在 [设备] 上运行」那一行的视图（NewSessionPlanView）：直接由派发计划翻过去，
 * 设备顺序、原因码与参数一个不丢，路径只有选中的那台有（R19 的例外只开给它）。
 */
describe("toNewSessionPlanView", () => {
  const plan: DispatchPlan = {
    agent_sync_id: "agent-1",
    found: true,
    chosen_by: "project_default",
    engine: { sync_id: "eng-1", name: "Claude Code", runtime: "claudecode" },
    devices: [
      {
        device_id: 21,
        device_fingerprint: "fp-a",
        device_name: "公司 Mac mini",
        kind: "agentred",
        eligible: true,
        chosen: true,
        reason: reason(""),
      },
      {
        device_id: 22,
        device_fingerprint: "fp-b",
        device_name: "家里",
        kind: "desktop",
        eligible: false,
        chosen: false,
        reason: { ...reason("offline"), last_seen: 1700000000000 },
      },
      {
        device_id: 23,
        device_fingerprint: "fp-c",
        device_name: "实验室",
        kind: "agentred",
        eligible: false,
        chosen: false,
        reason: { ...reason("label_missing"), labels: ["gpu"] },
      },
    ],
    chosen: {
      device_fingerprint: "fp-a",
      device_id: 21,
      device_name: "公司 Mac mini",
      kind: "agentred",
      cwd: "/srv/agentre",
      engine_sync_id: "eng-1",
      runtime: "claudecode",
    },
    projects: [],
  };

  it("按派发顺序逐台给出判定，选中那台带项目路径", () => {
    const view = toNewSessionPlanView(plan, { providerName: "Anthropic" });

    expect(view).toEqual({
      found: true,
      chosen: "fp-a",
      chosenBy: "project_default",
      engine: { name: "Claude Code", providerName: "Anthropic" },
      devices: [
        {
          fingerprint: "fp-a",
          name: "公司 Mac mini",
          kind: "agentred",
          eligible: true,
          chosen: true,
          projectPath: "/srv/agentre",
        },
        {
          fingerprint: "fp-b",
          name: "家里",
          kind: "desktop",
          eligible: false,
          chosen: false,
          reason: {
            code: "offline",
            lastSeen: 1700000000000,
            runtime: "",
            labels: [],
            project: "",
            provider: "",
            engine: "",
          },
        },
        {
          fingerprint: "fp-c",
          name: "实验室",
          kind: "agentred",
          eligible: false,
          chosen: false,
          reason: {
            code: "label_missing",
            lastSeen: 0,
            runtime: "",
            labels: ["gpu"],
            project: "",
            provider: "",
            engine: "",
          },
        },
      ],
    });
  });

  it("没有设备通过：found 为假，chosen 为空串，原因逐台留着", () => {
    const view = toNewSessionPlanView({ ...plan, found: false, chosen: null });

    expect(view.found).toBe(false);
    expect(view.chosen).toBe("");
    expect(view.chosenBy).toBe("");
    expect(view.engine.providerName).toBeUndefined();
    expect(view.devices.map((d) => d.projectPath)).toEqual([
      undefined,
      undefined,
      undefined,
    ]);
    expect(view.devices).toHaveLength(3);
  });
});

/**
 * 草稿页上定下的档位与模型（规格 2026-08-24「草稿页的两颗控件」）。
 *
 * 两件事在协议上是分开的：档位随 `runtime.run` 过线就地生效，而模型目标过线只
 * 管当轮 —— daemon 的 run 按轮 resolveTarget，不写 `daemon_sessions` 的那两列。
 * 所以钉住要在 ack 之后补一次 `runtime.setModelTarget`，否则用户选的模型第一轮
 * 生效、详情页却读回空 = 「跟随 Agent 绑定」。
 */
describe("dispatchNewConversation：草稿页定下的档位与模型", () => {
  it("档位与模型目标随第一句过线", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    await dispatchNewConversation({
      plan: availablePlan,
      message: "hi",
      sourceClient,
      permissionMode: "acceptEdits",
      modelTarget: { providerKey: "pk-1", modelKey: "mk-1" },
    });

    const p = client.request.mock.calls[0][1] as Record<string, unknown>;
    expect(p.permissionMode).toBe("acceptEdits");
    expect(p.llmProviderKey).toBe("pk-1");
    expect(p.llmModelKey).toBe("mk-1");
  });

  it("跟随 Agent 绑定（两格皆空）时不带模型键过线，也不去钉", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    const out = await dispatchNewConversation({
      plan: availablePlan,
      message: "hi",
      sourceClient,
      modelTarget: { providerKey: "", modelKey: "" },
    });

    const p = client.request.mock.calls[0][1] as Record<string, unknown>;
    // 空串与「不带」在 daemon 上解出的值相同，但带一个空 provider 会让人以为
    // 浏览器在主张什么；跟随绑定就是不主张。
    expect(p.llmProviderKey).toBeUndefined();
    expect(p.llmModelKey).toBeUndefined();
    expect(
      client.request.mock.calls.some(([m]) => m === rpcMethods.setModelTarget),
    ).toBe(false);
    expect(out.modelPinned).toBe(true);
  });

  it("没给档位时不带 permissionMode 过线", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    await dispatchNewConversation({
      plan: availablePlan,
      message: "hi",
      sourceClient,
    });

    const p = client.request.mock.calls[0][1] as Record<string, unknown>;
    expect(p.permissionMode).toBeUndefined();
  });

  it("ack 之后把模型目标钉在那条会话上（否则详情页读回空 = 跟随绑定）", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    const out = await dispatchNewConversation({
      plan: availablePlan,
      message: "hi",
      sourceClient,
      modelTarget: { providerKey: "pk-1", modelKey: "" },
    });

    const pin = client.request.mock.calls.find(
      ([m]) => m === rpcMethods.setModelTarget,
    );
    expect(pin).toBeTruthy();
    expect(pin?.[1]).toEqual({
      conversationId: out.conversationId,
      providerKey: "pk-1",
      modelKey: "",
    });
    expect(out.modelPinned).toBe(true);
  });

  /**
   * 思考力度与模型目标同形（规格 2026-09-01「agentre-server 宿主」）：随第一句
   * 过线让这一轮就按它跑，ack 之后再补钉一次 —— 只过线不钉住的话，用户选的档位
   * 第一轮生效、随后打开详情页却读回「跟随后端配置」。
   */
  it("选了思考力度：随第一句过线，ack 之后补钉一次", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    const out = await dispatchNewConversation({
      plan: availablePlan,
      message: "hi",
      sourceClient,
      reasoningEffort: "high",
    });

    const p = client.request.mock.calls[0][1] as Record<string, unknown>;
    expect(p.reasoningEffort).toBe("high");
    const pins = client.request.mock.calls.filter(
      ([m]) => m === rpcMethods.setSessionReasoningEffort,
    );
    expect(pins).toHaveLength(1);
    expect(pins[0][1]).toEqual({
      conversationId: out.conversationId,
      reasoningEffort: "high",
    });
    expect(out.reasoningEffortPinned).toBe(true);
  });

  // 空 = 跟随后端配置，而「跟随」本来就是不主张：带一个空值过线会被执行端当成
  // 「这条会话显式选了默认档」，把后端配置整个丢掉（硬不变量 6）。
  it("没选思考力度时不带它过线，也不去钉", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    await dispatchNewConversation({
      plan: availablePlan,
      message: "hi",
      sourceClient,
    });

    const p = client.request.mock.calls[0][1] as Record<string, unknown>;
    expect(p.reasoningEffort).toBeUndefined();
    expect(
      client.request.mock.calls.some(
        ([m]) => m === rpcMethods.setSessionReasoningEffort,
      ),
    ).toBe(false);
  });

  // 与钉模型同一条规矩：派发已经成功，钉不住不能把它报成失败。
  it("力度钉不住不算派发失败", async () => {
    const client = fakeClient();
    client.request.mockImplementation(
      async (method: unknown, params?: unknown) => {
        if (method === rpcMethods.setSessionReasoningEffort)
          throw new Error("unknown method");
        return {
          conversationId:
            (params as { conversationId?: string })?.conversationId ?? "",
        };
      },
    );
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    const out = await dispatchNewConversation({
      plan: availablePlan,
      message: "hi",
      sourceClient,
      reasoningEffort: "max",
    });

    // 派发成功照旧（这条对话真的开起来了），但**如实回报**没钉住：详情页据此
    // 说明「第一轮按它跑了，后续轮次回到跟随后端配置」。
    expect(out.conversationId).toMatch(CONVERSATION_ID);
    expect(out.reasoningEffortPinned).toBe(false);
  });

  /**
   * 草稿页的 CLI 自带模型（规格 2026-10-26）：与供应商目标同形 —— 随第一句过线让首轮
   * 就按它启动 CLI，ack 之后再用 setSessionCLIModel 补钉；空 = 跟随 Agent 绑定，什么都不带。
   */
  it("选了 CLI 自带模型：随第一句过线，ack 之后补钉一次", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    const out = await dispatchNewConversation({
      plan: availablePlan,
      message: "hi",
      sourceClient,
      cliModel: { mode: "fixed", value: "opus" },
    });

    const p = client.request.mock.calls[0][1] as Record<string, unknown>;
    expect(p.cliModelMode).toBe("fixed");
    expect(p.cliModel).toBe("opus");
    const pins = client.request.mock.calls.filter(
      ([m]) => m === rpcMethods.setSessionCLIModel,
    );
    expect(pins).toHaveLength(1);
    expect(pins[0][1]).toEqual({
      conversationId: out.conversationId,
      mode: "fixed",
      value: "opus",
    });
    expect(out.modelPinned).toBe(true);
  });

  it("跟随 CLI 默认：mode 过线、值为空，同样补钉", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    await dispatchNewConversation({
      plan: availablePlan,
      message: "hi",
      sourceClient,
      cliModel: { mode: "cli-default", value: "" },
    });

    const p = client.request.mock.calls[0][1] as Record<string, unknown>;
    expect(p.cliModelMode).toBe("cli-default");
    expect(p.cliModel).toBe("");
    expect(
      client.request.mock.calls.filter(
        ([m]) => m === rpcMethods.setSessionCLIModel,
      ),
    ).toHaveLength(1);
  });

  it("Pi 的三次 runtime.run 都带着 CLI 选择", async () => {
    const client = fakeClient();
    client.request.mockImplementation(
      async (method: unknown, params?: unknown) => {
        const p = params as {
          conversationId: string;
          providerSessionId?: string;
        };
        return method === rpcMethods.runtimeRun
          ? { conversationId: p.conversationId, providerSessionId: "pi-1" }
          : { conversationId: p.conversationId };
      },
    );
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    await dispatchNewConversation({
      plan: agentredPiPlan,
      message: "hi",
      sourceClient,
      cliModel: { mode: "fixed", value: "pi-model" },
    });

    const runs = client.request.mock.calls.filter(
      ([m]) => m === rpcMethods.runtimeRun,
    );
    expect(runs).toHaveLength(3);
    for (const [, params] of runs) {
      const r = params as Record<string, unknown>;
      expect(r.cliModelMode).toBe("fixed");
      expect(r.cliModel).toBe("pi-model");
    }
  });

  it("没选（mode 为空）时不带 CLI 字段过线，也不去钉", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    const out = await dispatchNewConversation({
      plan: availablePlan,
      message: "hi",
      sourceClient,
      cliModel: { mode: "", value: "" },
    });

    const p = client.request.mock.calls[0][1] as Record<string, unknown>;
    expect("cliModelMode" in p).toBe(false);
    expect("cliModel" in p).toBe(false);
    expect(
      client.request.mock.calls.some(
        ([m]) => m === rpcMethods.setSessionCLIModel,
      ),
    ).toBe(false);
    expect(out.modelPinned).toBe(true);
  });

  it("同时给了供应商目标：只带供应商目标，CLI 选择不过线也不钉", async () => {
    const client = fakeClient();
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    await dispatchNewConversation({
      plan: availablePlan,
      message: "hi",
      sourceClient,
      modelTarget: { providerKey: "pk-1", modelKey: "mk-1" },
      cliModel: { mode: "fixed", value: "opus" },
    });

    const p = client.request.mock.calls[0][1] as Record<string, unknown>;
    expect(p.llmProviderKey).toBe("pk-1");
    expect("cliModelMode" in p).toBe(false);
    expect("cliModel" in p).toBe(false);
    expect(
      client.request.mock.calls.some(
        ([m]) => m === rpcMethods.setSessionCLIModel,
      ),
    ).toBe(false);
  });

  it("CLI 选择钉不住不算派发失败，如实回报没钉住", async () => {
    const client = fakeClient();
    client.request.mockImplementation(
      async (method: unknown, params?: unknown) => {
        if (method === rpcMethods.setSessionCLIModel)
          throw new Error("unknown method");
        return {
          conversationId:
            (params as { conversationId?: string })?.conversationId ?? "",
        };
      },
    );
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    const out = await dispatchNewConversation({
      plan: availablePlan,
      message: "hi",
      sourceClient,
      cliModel: { mode: "fixed", value: "opus" },
    });

    expect(out.conversationId).toMatch(CONVERSATION_ID);
    expect(out.modelPinned).toBe(false);
  });

  // 派发已经成功，那台机器上真真切切多了一条按所选模型跑起来的会话。把钉不住
  // 报成派发失败，用户一重试就凭空再开一条 —— 与 R16 保存失败同一条规矩。
  it("钉不住不算派发失败，如实回报没钉住", async () => {
    const client = fakeClient();
    client.request.mockImplementation(
      async (method: unknown, params?: unknown) => {
        if (method === rpcMethods.setModelTarget)
          throw new Error("unknown method");
        return {
          conversationId:
            (params as { conversationId?: string })?.conversationId ?? "",
        };
      },
    );
    MockRelayClient.mockImplementation(function () {
      return client;
    } as never);

    const out = await dispatchNewConversation({
      plan: availablePlan,
      message: "hi",
      sourceClient,
      modelTarget: { providerKey: "pk-1", modelKey: "mk-1" },
    });

    expect(out.conversationId).toMatch(CONVERSATION_ID);
    expect(out.modelPinned).toBe(false);
  });

  // 草稿页开局就连上了那台机器（问档位用的正是它）。再开一条等于同一台机器上
  // 两条会话连接，而第一条的失败信息会被第二条覆盖。
  it("给了现成连接就复用它，不再另开一条", async () => {
    const client = fakeClient();

    const out = await dispatchNewConversation({
      plan: availablePlan,
      message: "hi",
      sourceClient,
      client: client as never,
    });

    expect(MockRelayClient).not.toHaveBeenCalled();
    expect(client.connect).not.toHaveBeenCalled();
    // 连接不是这次派发建的，就不该由这次派发关掉：草稿页还要用它。
    expect(client.close).not.toHaveBeenCalled();
    expect(out.conversationId).toMatch(CONVERSATION_ID);
  });
});

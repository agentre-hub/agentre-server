import {
  ErrCodeTerminalNotAllowed,
  rpcMethods,
  type RpcNotificationBody,
} from "@agentre-hub/agentre-wire";
import { BinaryWriter, WireType } from "@bufbuild/protobuf/wire";
import { describe, expect, it, vi } from "vitest";

import {
  RelayClient,
  RelayError,
  type RelayConnectionLike,
} from "@/lib/relayClient";
import {
  createConsoleSessionTerminals,
  type TerminalRelayClient,
} from "@/lib/terminalTransport";

/** 用真实的 protobuf 线格式编码 RpcFrame.notification.{terminal_data,terminal_exit}。 */
function encodeTerminalDataFrame(
  terminalId: string,
  data: Uint8Array,
): Uint8Array {
  const inner = new BinaryWriter();
  inner.tag(1, WireType.LengthDelimited).string(terminalId);
  inner.tag(2, WireType.LengthDelimited).bytes(data);

  const notif = new BinaryWriter();
  notif.tag(6, WireType.LengthDelimited).bytes(inner.finish());

  const frame = new BinaryWriter();
  frame.tag(1, WireType.Varint).uint64(0n);
  frame.tag(4, WireType.LengthDelimited).bytes(notif.finish());
  return frame.finish();
}

function encodeTerminalExitFrame(
  terminalId: string,
  code: number,
  reason: string,
  message: string,
): Uint8Array {
  const inner = new BinaryWriter();
  inner.tag(1, WireType.LengthDelimited).string(terminalId);
  inner.tag(2, WireType.Varint).int32(code);
  inner.tag(3, WireType.LengthDelimited).string(reason);
  inner.tag(4, WireType.LengthDelimited).string(message);

  const notif = new BinaryWriter();
  notif.tag(7, WireType.LengthDelimited).bytes(inner.finish());

  const frame = new BinaryWriter();
  frame.tag(1, WireType.Varint).uint64(0n);
  frame.tag(4, WireType.LengthDelimited).bytes(notif.finish());
  return frame.finish();
}

function createFakeTerminalRelayClient() {
  const requests: { method: string; params: unknown }[] = [];
  const notifListeners = new Set<(n: RpcNotificationBody) => void>();
  const disconnectListeners = new Set<() => void>();

  let requestImpl: (
    method: string,
    params: unknown,
  ) => Promise<unknown> = async (method, params) => {
    if (method === "terminalOpen") {
      return {
        terminalId: (params as { terminalId: string }).terminalId,
      };
    }
    return {};
  };

  const client: TerminalRelayClient = {
    request: vi.fn((method, params) => {
      requests.push({ method: method.name, params });
      return requestImpl(method.name, params) as never;
    }),
    onNotification: vi.fn((listener) => {
      notifListeners.add(listener);
      return () => {
        notifListeners.delete(listener);
      };
    }),
    onDisconnect: vi.fn((listener) => {
      disconnectListeners.add(listener);
      return () => {
        disconnectListeners.delete(listener);
      };
    }),
  };

  return {
    client,
    requests,
    setRequestImpl(fn: (method: string, params: unknown) => Promise<unknown>) {
      requestImpl = fn;
    },
    emitTerminal(n: RpcNotificationBody) {
      for (const l of [...notifListeners]) l(n);
    },
    emitDisconnect() {
      for (const l of [...disconnectListeners]) l();
    },
    notifListenerCount: () => notifListeners.size,
    disconnectListenerCount: () => disconnectListeners.size,
  };
}

describe("RelayClient 二进制终端通知解码", () => {
  it("原样投递 terminalData 原始字节（不转文本）与 terminalExit 通知", () => {
    type ChannelCallbacks = Parameters<RelayConnectionLike["openChannel"]>[1];
    let channelCallbacks: ChannelCallbacks | null = null;
    const conn: RelayConnectionLike = {
      state: "connected",
      connect: vi.fn().mockResolvedValue(undefined),
      openChannel: vi.fn((_target, callbacks) => {
        channelCallbacks = callbacks;
        return {
          send: vi.fn(),
          close: vi.fn(),
        };
      }),
    };

    const client = new RelayClient({
      connection: conn,
      target: "conversation:conv-1",
      credential: () => "ticket-1",
    });
    void client.connect().catch(() => {});

    const received: RpcNotificationBody[] = [];
    const unsub = client.onNotification((n) => received.push(n));

    // 刻意使用不完整的 UTF-8 多字节序列，确保不会被解成 U+FFFD。
    const rawBytes = new Uint8Array([0xe4, 0xb8, 0x00, 0xff]);
    channelCallbacks!.onFrame!(encodeTerminalDataFrame("term-1", rawBytes));
    channelCallbacks!.onFrame!(
      encodeTerminalExitFrame("term-1", 0, "natural", ""),
    );

    expect(received).toHaveLength(2);
    expect(received[0]).toEqual({
      case: "terminalDataNotification",
      terminalId: "term-1",
      data: rawBytes,
    });
    expect(
      received[0].case === "terminalDataNotification" && received[0].data,
    ).toBeInstanceOf(Uint8Array);
    expect(received[1]).toEqual({
      case: "terminalExitNotification",
      terminalId: "term-1",
      code: 0,
      reason: "natural",
      message: "",
    });

    unsub();
    client.close();
  });

  it("没登记的通知（端口转发那几支）丢掉，后面的终端输出照常送到", () => {
    type ChannelCallbacks = Parameters<RelayConnectionLike["openChannel"]>[1];
    let callbacks: ChannelCallbacks | null = null;
    const client = new RelayClient({
      connection: {
        state: "connected",
        connect: vi.fn().mockResolvedValue(undefined),
        openChannel: vi.fn((_target, cb) => {
          callbacks = cb;
          return { send: vi.fn(), close: vi.fn() };
        }),
      },
      target: "conversation:conv-1",
      credential: () => "ticket-1",
    });
    void client.connect().catch(() => {});
    const received: RpcNotificationBody[] = [];
    client.onNotification((n) => received.push(n));

    for (const field of [9, 10, 11, 12, 18, 19]) {
      const notif = new BinaryWriter();
      notif.tag(field, WireType.LengthDelimited).bytes(new Uint8Array());
      const frame = new BinaryWriter();
      frame.tag(4, WireType.LengthDelimited).bytes(notif.finish());
      expect(() => callbacks!.onFrame!(frame.finish())).not.toThrow();
    }
    expect(received).toEqual([]);

    callbacks!.onFrame!(encodeTerminalDataFrame("t", new Uint8Array([1])));
    expect(received).toHaveLength(1);
    client.close();
  });
});

describe("createConsoleSessionTerminals", () => {
  it("在 session.cwd 打开终端、支持多标签、二进制输出与输入/resize 正常透传", async () => {
    const fake = createFakeTerminalRelayClient();
    const ctrl = createConsoleSessionTerminals({
      conversationId: "conv-1",
      refreshCwd: async () => "/repo/work",
      deviceName: "dev-box",
      deviceOnline: true,
      client: fake.client,
    });

    await ctrl.create();
    await ctrl.create();
    const snap = ctrl.getSnapshot();
    expect(snap.unavailable).toBeNull();
    expect(snap.tabs).toHaveLength(2);
    expect(snap.tabs[0].seq).toBe(1);
    expect(snap.tabs[1].seq).toBe(2);
    expect(snap.activeId).toBe(snap.tabs[1].id);

    const id1 = snap.tabs[0].id;
    ctrl.activate(id1);
    expect(ctrl.getSnapshot().activeId).toBe(id1);

    const transport = ctrl.getTransport(id1);
    expect(transport).not.toBeNull();

    const chunks: Uint8Array[] = [];
    const exits: unknown[] = [];
    const unsub = transport!.subscribe(id1, {
      onData: (bytes) => chunks.push(bytes),
      onExit: (exit) => exits.push(exit),
    });

    await transport!.open({
      terminalId: id1,
      projectId: 0,
      deviceId: "",
      cols: 100,
      rows: 30,
    });

    expect(fake.requests[0]).toEqual({
      method: rpcMethods.terminalOpen.name,
      params: {
        terminalId: id1,
        conversationId: "conv-1",
        cwd: "/repo/work",
        shell: "",
        command: "",
        env: [],
        cols: 100,
        rows: 30,
      },
    });

    // 二进制输出原样透传（含半个 UTF-8 字符）
    const halfUtf8 = new Uint8Array([0xe4, 0xb8]);
    fake.emitTerminal({
      case: "terminalDataNotification",
      terminalId: id1,
      data: halfUtf8,
    });
    expect(chunks).toHaveLength(1);
    expect(Array.from(chunks[0])).toEqual([0xe4, 0xb8]);

    // 输入与 resize
    await transport!.write(id1, "ls\r");
    expect(fake.requests[1]).toEqual({
      method: rpcMethods.terminalWrite.name,
      params: {
        terminalId: id1,
        data: new TextEncoder().encode("ls\r"),
      },
    });

    await transport!.resize(id1, 120, 40);
    expect(fake.requests[2]).toEqual({
      method: rpcMethods.terminalResize.name,
      params: {
        terminalId: id1,
        cols: 120,
        rows: 40,
      },
    });

    // 退出通知更新 exited 状态
    fake.emitTerminal({
      case: "terminalExitNotification",
      terminalId: id1,
      code: 0,
      reason: "natural",
      message: "",
    });
    expect(exits).toEqual([{ code: 0, reason: "natural", msg: undefined }]);
    expect(ctrl.getSnapshot().tabs.find((t) => t.id === id1)?.exited).toBe(
      true,
    );

    unsub();
    ctrl.dispose();
  });

  it("桌面端未打开终端开关返回 -32090 时进入 terminal_disabled，不抛错", async () => {
    const fake = createFakeTerminalRelayClient();
    fake.setRequestImpl(async (method) => {
      if (method === "terminalOpen") {
        throw new RelayError(
          ErrCodeTerminalNotAllowed,
          "this desktop does not allow the console to use its terminal",
        );
      }
      return {};
    });

    const ctrl = createConsoleSessionTerminals({
      conversationId: "conv-1",
      refreshCwd: async () => "/repo/work",
      deviceName: "My MacBook",
      deviceOnline: true,
      client: fake.client,
    });

    await ctrl.create();
    const id = ctrl.getSnapshot().tabs[0].id;
    const transport = ctrl.getTransport(id)!;

    // 不 reject，避免 TerminalPanel 弹出机器错误 toast
    await expect(
      transport.open({
        terminalId: id,
        projectId: 0,
        deviceId: "",
        cols: 80,
        rows: 24,
      }),
    ).resolves.toBeUndefined();

    expect(ctrl.getSnapshot()).toEqual({
      tabs: [],
      activeId: null,
      unavailable: {
        reason: "terminal_disabled",
        deviceName: "My MacBook",
      },
    });

    ctrl.dispose();
  });

  it("设备离线与断线后显示 offline，重连后不假装旧终端还在", async () => {
    const fake = createFakeTerminalRelayClient();
    const ctrl = createConsoleSessionTerminals({
      conversationId: "conv-1",
      refreshCwd: async () => "/repo/work",
      deviceName: "dev-box",
      deviceOnline: true,
      client: fake.client,
    });

    await ctrl.create();
    const id = ctrl.getSnapshot().tabs[0].id;
    const transport = ctrl.getTransport(id)!;
    const exits: unknown[] = [];
    transport.subscribe(id, { onData: () => {}, onExit: (e) => exits.push(e) });
    await transport.open({
      terminalId: id,
      projectId: 0,
      deviceId: "",
      cols: 80,
      rows: 24,
    });

    // 中继断线
    fake.emitDisconnect();
    expect(exits).toEqual([{ code: -1, reason: "connection_lost" }]);
    expect(ctrl.getSnapshot().unavailable).toEqual({ reason: "offline" });
    expect(ctrl.getSnapshot().tabs).toEqual([]);

    // 重连回来（新 client 在线）：清除 offline，不假装旧终端还在
    const fake2 = createFakeTerminalRelayClient();
    ctrl.update({
      conversationId: "conv-1",
      refreshCwd: async () => "/repo/work",
      deviceName: "dev-box",
      deviceOnline: true,
      client: fake2.client,
    });
    expect(ctrl.getSnapshot().unavailable).toBeNull();
    expect(ctrl.getSnapshot().tabs).toEqual([]);

    ctrl.dispose();
  });

  it("关闭标签或 dispose（关页/卸载）时确实发送 terminalClose 并摘掉通道监听", async () => {
    const fake = createFakeTerminalRelayClient();
    const ctrl = createConsoleSessionTerminals({
      conversationId: "conv-1",
      refreshCwd: async () => "/repo/work",
      deviceName: "dev-box",
      deviceOnline: true,
      client: fake.client,
    });

    await ctrl.create();
    await ctrl.create();
    const [tab1, tab2] = ctrl.getSnapshot().tabs;
    const t1 = ctrl.getTransport(tab1.id)!;
    const t2 = ctrl.getTransport(tab2.id)!;
    await t1.open({
      terminalId: tab1.id,
      projectId: 0,
      deviceId: "",
      cols: 80,
      rows: 24,
    });
    await t2.open({
      terminalId: tab2.id,
      projectId: 0,
      deviceId: "",
      cols: 80,
      rows: 24,
    });

    // 关闭第一个标签
    await ctrl.close(tab1.id);
    expect(
      fake.requests.some(
        (r) =>
          r.method === rpcMethods.terminalClose.name &&
          (r.params as { terminalId: string }).terminalId === tab1.id,
      ),
    ).toBe(true);

    // 卸载/关页：自动关掉剩余存活终端并摘掉监听
    ctrl.dispose();
    expect(
      fake.requests.some(
        (r) =>
          r.method === rpcMethods.terminalClose.name &&
          (r.params as { terminalId: string }).terminalId === tab2.id,
      ),
    ).toBe(true);
    expect(fake.notifListenerCount()).toBe(0);
    expect(fake.disconnectListenerCount()).toBe(0);
  });

  /** 会话目录由用例改；开一个标签并让面板去设备上打开它。 */
  function terminals(initialCwd: string) {
    const fake = createFakeTerminalRelayClient();
    const session = { cwd: initialCwd };
    const refreshCwd = vi.fn(async () => session.cwd);
    const onMissingCwd = vi.fn();
    const deps = {
      conversationId: "conv-1",
      refreshCwd,
      onMissingCwd,
      deviceOnline: true,
      client: fake.client as TerminalRelayClient | null,
    };
    const ctrl = createConsoleSessionTerminals(deps);
    const open = (id: string) =>
      ctrl.getTransport(id)!.open({
        terminalId: id,
        projectId: 0,
        deviceId: "",
        cols: 80,
        rows: 24,
      });
    const openedIn = () =>
      fake.requests
        .filter((r) => r.method === rpcMethods.terminalOpen.name)
        .map((r) => (r.params as { cwd: string }).cwd);
    return {
      fake,
      session,
      refreshCwd,
      onMissingCwd,
      deps,
      ctrl,
      open,
      openedIn,
    };
  }

  it("新开的标签先问最新目录；已开的仍在原来的目录", async () => {
    const h = terminals("/repo/old");
    await h.ctrl.create();
    const first = h.ctrl.getSnapshot().activeId!;
    h.session.cwd = "/repo/new";
    await h.ctrl.create();
    const second = h.ctrl.getSnapshot().activeId!;
    await h.open(first);
    await h.open(second);
    expect(h.openedIn()).toEqual(["/repo/old", "/repo/new"]);
    expect(h.refreshCwd).toHaveBeenCalledTimes(2);
  });

  it("目录空了：不开新的并说明，已开的留着；有了目录又能开", async () => {
    const h = terminals("/repo/work");
    await h.ctrl.create();
    const before = h.ctrl.getSnapshot();
    h.session.cwd = "";
    await h.ctrl.create();
    expect(h.onMissingCwd).toHaveBeenCalledTimes(1);
    expect(h.ctrl.getSnapshot()).toEqual(before);

    h.session.cwd = "/repo/work";
    await h.ctrl.create();
    expect(h.ctrl.getSnapshot().tabs).toHaveLength(2);
    expect(h.onMissingCwd).toHaveBeenCalledTimes(1);
  });

  it("还在问目录时连点只开一个；问的途中断线或离开就不开", async () => {
    const h = terminals("/repo/work");
    await Promise.all([h.ctrl.create(), h.ctrl.create()]);
    expect(h.ctrl.getSnapshot().tabs).toHaveLength(1);

    const offline = h.ctrl.create();
    h.ctrl.update({ ...h.deps, client: null });
    await offline;
    expect(h.ctrl.getSnapshot()).toMatchObject({
      tabs: [],
      unavailable: { reason: "offline" },
    });

    h.ctrl.update(h.deps);
    const left = h.ctrl.create();
    h.ctrl.dispose();
    await left;
    expect(h.ctrl.getSnapshot().tabs).toEqual([]);
  });

  it("还没开出来就关掉唯一的标签：设备回的「已取消」不当成打不开", async () => {
    const h = terminals("/repo/work");
    let cancelled: (err: Error) => void = () => {};
    h.fake.setRequestImpl((method) =>
      method === "terminalOpen"
        ? new Promise((_, reject) => (cancelled = reject))
        : Promise.resolve({}),
    );
    await h.ctrl.create();
    const id = h.ctrl.getSnapshot().activeId!;
    const opening = h.open(id);
    await h.ctrl.close(id);
    cancelled(new RelayError(-32000, "terminal open cancelled"));
    await opening;
    expect(h.ctrl.getSnapshot()).toEqual({
      tabs: [],
      activeId: null,
      unavailable: null,
    });
  });

  it("新标签打不开：报给它自己的面板，已开的标签不收起", async () => {
    const h = terminals("/repo/work");
    await h.ctrl.create();
    const first = h.ctrl.getSnapshot().activeId!;
    await h.open(first);
    await h.ctrl.create();
    const second = h.ctrl.getSnapshot().activeId!;
    const onExit = vi.fn();
    h.ctrl.getTransport(second)!.subscribe(second, { onData: vi.fn(), onExit });
    h.fake.setRequestImpl(async () => {
      throw new RelayError(-32000, "no such directory");
    });
    await h.open(second);
    expect(onExit).toHaveBeenCalledWith({ code: -1, reason: "error" });
    expect(h.ctrl.getSnapshot().unavailable).toBeNull();
    expect(h.ctrl.getSnapshot().tabs.map((t) => t.id)).toContain(first);
  });
});

import {
  ProtobufRpcCodec,
  rpcMethods,
  type ProtobufRpcFrame,
  type RpcNotificationBody,
} from "@agentre-hub/agentre-wire";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type {
  OpenSurfaceCallInput,
  SurfaceCallEnd,
  SurfaceCallMessage,
  SurfacePlugin,
  SurfacePluginEntry,
} from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";
import { api } from "@/lib/api";
import {
  createConsoleSurfacesPort,
  createScopedConsoleSurfacesPort,
  getConsoleSurfacesPort,
  resetConsoleSurfaces,
  type PluginUIListDTO,
} from "@/lib/consoleSurfaces";
import { wipeBusinessData } from "@/lib/localStore";
import { surfaceCallErrors } from "@/lib/pluginCallErrors";
import {
  getPluginCallConnection,
  RelayClient,
  type RelayConnectionLike,
} from "@/lib/relayClient";
import type { RelayChannelHandle, RelayState } from "@/lib/relayConnection";

type RelayChannelHandlers = Parameters<RelayConnectionLike["openChannel"]>[1];

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

vi.mock("@/hooks/use-account-channel", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("@/hooks/use-account-channel")>();
  return {
    ...actual,
    subscribeAccountChannel: vi.fn(() => () => {}),
  };
});

const mockedApi = vi.mocked(api);

const SAMPLE_LIST: PluginUIListDTO = {
  plugins: [
    {
      sync_id: "sync-plg-demo",
      key: "demo-surface",
      name: "Demo Surface",
      version: "1.0.0",
      ui: {
        api: 1,
        entry: { path: "index.html", sha256: "hash-entry", size: 64 },
        claims: [{ placement: "tag", name: "demo-box" }],
        actions: ["call"],
      },
    },
  ],
};

const DEMO_PLUGIN_ENTRY: SurfacePluginEntry<SurfacePlugin> = {
  pluginKey: "demo-surface",
  version: "1.0.0",
  entryHash: "hash-entry",
  ref: {
    actions: ["call"],
    domains: [],
    assets: {},
    config: {},
  },
};

function sampleOpenInput(
  overrides?: Partial<OpenSurfaceCallInput>,
): OpenSurfaceCallInput {
  return {
    sessionId: 1,
    plugin: DEMO_PLUGIN_ENTRY,
    surface: {
      placement: "tag",
      name: "demo-box",
      contentId: "msg-1:tag:demo-box:0:d1",
    },
    tool: "run_action",
    arguments: { x: 1 },
    userActivated: true,
    ...(overrides ?? {}),
  };
}

interface FakeChannelHarness {
  client: RelayClient;
  sent: ProtobufRpcFrame[];
  replyOpen: (
    requestId: bigint,
    opts?: {
      heldOpen?: boolean;
      windowBytes?: number;
      windowMessages?: number;
    },
  ) => void;
  emitNotification: (body: RpcNotificationBody) => void;
  disconnect: (state?: RelayState) => void;
  reconnect: () => Promise<void>;
}

async function createConnectedRelayHarness(): Promise<FakeChannelHarness> {
  let handlers: RelayChannelHandlers | null = null;
  let connState: RelayState = "connected";
  const sent: ProtobufRpcFrame[] = [];

  const connection: RelayConnectionLike = {
    get state() {
      return connState;
    },
    connect: () => Promise.resolve(),
    openChannel: (_target, h): RelayChannelHandle => {
      handlers = h;
      return {
        send(payload: Uint8Array) {
          const decoded = ProtobufRpcCodec.decode(payload);
          sent.push(decoded);
          if (
            decoded.body.case === "typedMethodRequest" &&
            decoded.body.methodId === rpcMethods.authAccount.id
          ) {
            const resp = ProtobufRpcCodec.encodeTypedMethodResponse(
              decoded.id,
              rpcMethods.authAccount,
              {},
            );
            queueMicrotask(() => handlers?.onFrame?.(resp));
          }
        },
        close() {},
      };
    },
  };

  const client = new RelayClient({
    connection,
    target: "conversation:conv-1",
    credential: () => "ticket-1",
  });
  await client.connect();
  sent.length = 0;

  return {
    client,
    sent,
    replyOpen(requestId, opts = {}) {
      const resp = ProtobufRpcCodec.encodeTypedMethodResponse(
        requestId,
        rpcMethods.pluginCallOpen,
        {
          heldOpen: opts.heldOpen ?? false,
          maxMessageBytes: BigInt(256 << 10),
          windowBytes: BigInt(opts.windowBytes ?? 1 << 20),
          windowMessages: BigInt(opts.windowMessages ?? 16),
          connectionWindowBytes: BigInt(4 << 20),
          connectionWindowMessages: BigInt(64),
        },
      );
      handlers?.onFrame?.(resp);
    },
    emitNotification(body) {
      const bytes = ProtobufRpcCodec.encode({ id: 0n, body });
      handlers?.onFrame?.(bytes);
    },
    disconnect(state = "reconnecting") {
      connState = state;
      handlers?.onConnectionState?.(state);
    },
    async reconnect() {
      connState = "connected";
      handlers?.onOpen?.();
      await flushMicrotasks();
    },
  };
}

async function flushMicrotasks() {
  for (let i = 0; i < 6; i += 1) {
    await Promise.resolve();
  }
}

describe("console surface openCall over RelayClient", () => {
  beforeEach(async () => {
    mockedApi.mockReset();
    mockedApi.mockResolvedValue(SAMPLE_LIST);
    resetConsoleSurfaces();
    await i18n.changeLanguage("zh-CN");
  });

  afterEach(() => {
    vi.useRealTimers();
    resetConsoleSurfaces();
  });

  it("opens pluginCallOpen with surface origin, conversationId, and sync_id from registry rows, and delivers messages + result", async () => {
    const harness = await createConnectedRelayHarness();
    const base = createConsoleSurfacesPort();
    const unsub = base.registry.subscribe(() => {});
    await flushMicrotasks();

    const scoped = createScopedConsoleSurfacesPort(base, {
      conversationId: "conv-1",
      getClient: () => harness.client,
    });

    const messages: SurfaceCallMessage[] = [];
    const ends: SurfaceCallEnd[] = [];
    const handle = scoped.port.openCall!(sampleOpenInput());
    handle.onMessage((m) => messages.push(m));
    handle.onEnd((e) => ends.push(e));

    expect(harness.sent).toHaveLength(1);
    const openFrame = harness.sent[0]!;
    expect(openFrame.body.case).toBe("typedMethodRequest");
    if (openFrame.body.case !== "typedMethodRequest") throw new Error("bad");
    expect(openFrame.body.methodId).toBe(rpcMethods.pluginCallOpen.id);
    const req = openFrame.body.value as {
      callId: string;
      conversationId: string;
      pluginSyncId: string;
      tool: string;
      origin: { case?: string; value?: Record<string, unknown> };
    };
    expect(req.conversationId).toBe("conv-1");
    expect(req.pluginSyncId).toBe("sync-plg-demo");
    expect(req.tool).toBe("run_action");
    expect(req.origin).toEqual({
      case: "surface",
      value: expect.objectContaining({
        placement: "tag",
        name: "demo-box",
        contentId: "msg-1:tag:demo-box:0:d1",
        userActivated: true,
      }),
    });

    harness.replyOpen(openFrame.id, { heldOpen: true });
    await flushMicrotasks();

    harness.emitNotification({
      case: "pluginCallMessagesNotification",
      callId: req.callId,
      messages: [
        { seq: 1, type: "text", data: new TextEncoder().encode("step-1") },
      ],
    });
    harness.emitNotification({
      case: "pluginCallEndNotification",
      callId: req.callId,
      reason: "result",
      message: "",
      resultJson: new TextEncoder().encode(JSON.stringify({ done: true })),
      isError: false,
      messages: 1,
    });
    await flushMicrotasks();

    expect(messages).toEqual([{ type: "text", data: "step-1" }]);
    expect(ends).toEqual([{ ok: true, result: { done: true } }]);

    scoped.endCalls();
    unsub();
    base.dispose();
    harness.client.close();
  });

  it("ends immediately with device_offline when no client or client is not connected, without queueing", async () => {
    const base = createConsoleSurfacesPort();
    const unsub = base.registry.subscribe(() => {});
    await flushMicrotasks();

    const scopedNull = createScopedConsoleSurfacesPort(base, {
      conversationId: "conv-1",
      getClient: () => null,
    });
    const endsNull: SurfaceCallEnd[] = [];
    const h1 = scopedNull.port.openCall!(sampleOpenInput());
    h1.onEnd((e) => endsNull.push(e));
    expect(endsNull).toEqual([
      {
        ok: false,
        error: {
          kind: "device_offline",
          message: surfaceCallErrors.text("device_offline"),
        },
      },
    ]);
    // Calling close after end must not deliver a second end.
    h1.close("canceled");
    expect(endsNull).toHaveLength(1);

    const harness = await createConnectedRelayHarness();
    harness.disconnect("reconnecting");
    const scopedOffline = createScopedConsoleSurfacesPort(base, {
      conversationId: "conv-1",
      getClient: () => harness.client,
    });
    const endsOffline: SurfaceCallEnd[] = [];
    const h2 = scopedOffline.port.openCall!(sampleOpenInput());
    h2.onEnd((e) => endsOffline.push(e));
    expect(endsOffline).toEqual([
      {
        ok: false,
        error: {
          kind: "device_offline",
          message: surfaceCallErrors.text("device_offline"),
        },
      },
    ]);
    expect(harness.sent).toHaveLength(0);

    scopedNull.endCalls();
    scopedOffline.endCalls();
    unsub();
    base.dispose();
    harness.client.close();
  });

  it("ends open calls with ui_closed on endCalls (unmount / conversation switch) and on account switch", async () => {
    const harness = await createConnectedRelayHarness();
    const base = getConsoleSurfacesPort();
    const unsub = base.registry.subscribe(() => {});
    await flushMicrotasks();

    const scoped1 = createScopedConsoleSurfacesPort(base, {
      conversationId: "conv-1",
      getClient: () => harness.client,
    });
    const ends1: SurfaceCallEnd[] = [];
    const h1 = scoped1.port.openCall!(sampleOpenInput());
    h1.onEnd((e) => ends1.push(e));
    harness.replyOpen(harness.sent[0]!.id, { heldOpen: true });
    await flushMicrotasks();

    // Unmount / conversation switch
    scoped1.endCalls();
    expect(ends1).toEqual([
      {
        ok: false,
        error: {
          kind: "ui_closed",
          message: surfaceCallErrors.text("ui_closed"),
        },
      },
    ]);
    // Ending twice is idempotent (exactly one end)
    scoped1.endCalls();
    expect(ends1).toHaveLength(1);

    // Account switch (wipeBusinessData -> resetConsoleSurfaces -> base.dispose)
    const scoped2 = createScopedConsoleSurfacesPort(base, {
      conversationId: "conv-1",
      getClient: () => harness.client,
    });
    const ends2: SurfaceCallEnd[] = [];
    const h2 = scoped2.port.openCall!(sampleOpenInput());
    h2.onEnd((e) => ends2.push(e));
    const secondOpen = harness.sent.find(
      (f, idx) =>
        idx > 0 &&
        f.body.case === "typedMethodRequest" &&
        f.body.methodId === rpcMethods.pluginCallOpen.id,
    );
    expect(secondOpen).toBeDefined();
    harness.replyOpen(secondOpen!.id, { heldOpen: true });
    await flushMicrotasks();

    await wipeBusinessData();
    expect(ends2).toEqual([
      {
        ok: false,
        error: {
          kind: "ui_closed",
          message: surfaceCallErrors.text("ui_closed"),
        },
      },
    ]);

    unsub();
    harness.client.close();
  });

  it("ends held-open calls with connection_lost and ordinary calls with outcome_unknown on relay disconnect, and never leaks raw peer messages", async () => {
    const harness = await createConnectedRelayHarness();
    const base = createConsoleSurfacesPort();
    const unsub = base.registry.subscribe(() => {});
    await flushMicrotasks();

    const scoped = createScopedConsoleSurfacesPort(base, {
      conversationId: "conv-1",
      getClient: () => harness.client,
    });

    const heldEnds: SurfaceCallEnd[] = [];
    const ordinaryEnds: SurfaceCallEnd[] = [];

    const hHeld = scoped.port.openCall!(sampleOpenInput({ tool: "stream_it" }));
    hHeld.onEnd((e) => heldEnds.push(e));
    const hOrd = scoped.port.openCall!(sampleOpenInput({ tool: "run_once" }));
    hOrd.onEnd((e) => ordinaryEnds.push(e));

    harness.replyOpen(harness.sent[0]!.id, { heldOpen: true });
    harness.replyOpen(harness.sent[1]!.id, { heldOpen: false });
    await flushMicrotasks();

    harness.disconnect("reconnecting");
    await flushMicrotasks();

    expect(heldEnds).toEqual([
      {
        ok: false,
        error: {
          kind: "connection_lost",
          message: surfaceCallErrors.text("connection_lost"),
        },
      },
    ]);
    expect(ordinaryEnds).toEqual([
      {
        ok: false,
        error: {
          kind: "outcome_unknown",
          message: surfaceCallErrors.text("outcome_unknown"),
        },
      },
    ]);

    // After reconnect, new calls work and raw peer error text is never shown.
    await harness.reconnect();
    const nextEnds: SurfaceCallEnd[] = [];
    const hAfter = scoped.port.openCall!(sampleOpenInput({ tool: "after" }));
    hAfter.onEnd((e) => nextEnds.push(e));
    const openAfter = harness.sent[harness.sent.length - 1]!;
    expect(openAfter.body.case).toBe("typedMethodRequest");
    if (openAfter.body.case !== "typedMethodRequest") throw new Error("bad");
    const callId = (openAfter.body.value as { callId: string }).callId;
    harness.replyOpen(openAfter.id, { heldOpen: false });
    await flushMicrotasks();
    harness.emitNotification({
      case: "pluginCallEndNotification",
      callId,
      reason: "tool_off",
      message: "raw peer secret://internal-host tool disabled",
      resultJson: new Uint8Array(),
      isError: false,
      messages: 0,
    });
    await flushMicrotasks();

    expect(nextEnds).toEqual([
      {
        ok: false,
        error: {
          kind: "tool_off",
          message: surfaceCallErrors.text("tool_off"),
        },
      },
    ]);
    if (nextEnds[0] && !nextEnds[0].ok) {
      expect(nextEnds[0].error.message).not.toContain("internal-host");
      expect(nextEnds[0].error.message).not.toContain("raw peer");
    }

    scoped.endCalls();
    unsub();
    base.dispose();
    harness.client.close();
  });

  it("shares one PluginCallConnection per RelayClient and does not enforce RequestTimeoutMs on pluginCallOpen", async () => {
    vi.useFakeTimers();
    const harness = await createConnectedRelayHarness();
    expect(getPluginCallConnection(harness.client)).toBe(
      getPluginCallConnection(harness.client),
    );

    const base = createConsoleSurfacesPort();
    const unsub = base.registry.subscribe(() => {});
    await flushMicrotasks();

    const scoped = createScopedConsoleSurfacesPort(base, {
      conversationId: "conv-1",
      getClient: () => harness.client,
    });
    const ends: SurfaceCallEnd[] = [];
    const handle = scoped.port.openCall!(sampleOpenInput());
    handle.onEnd((e) => ends.push(e));

    // Advance well past the default 30s RequestTimeoutMs — pluginCallOpen must not time out.
    await vi.advanceTimersByTimeAsync(120_000);
    expect(ends).toHaveLength(0);

    // Cleanly close
    handle.close("canceled");
    expect(ends).toEqual([
      {
        ok: false,
        error: {
          kind: "canceled",
          message: surfaceCallErrors.text("canceled"),
        },
      },
    ]);

    scoped.endCalls();
    unsub();
    base.dispose();
    harness.client.close();
  });

  it("detaches RelayClient notification and disconnect listeners when the last call ends (no listener leaks)", async () => {
    const harness = await createConnectedRelayHarness();
    let activeNotificationListeners = 0;
    let activeDisconnectListeners = 0;
    const origOnNotification = harness.client.onNotification.bind(
      harness.client,
    );
    const origOnDisconnect = harness.client.onDisconnect.bind(harness.client);
    vi.spyOn(harness.client, "onNotification").mockImplementation((l) => {
      activeNotificationListeners += 1;
      const off = origOnNotification(l);
      return () => {
        activeNotificationListeners -= 1;
        off();
      };
    });
    vi.spyOn(harness.client, "onDisconnect").mockImplementation((l) => {
      activeDisconnectListeners += 1;
      const off = origOnDisconnect(l);
      return () => {
        activeDisconnectListeners -= 1;
        off();
      };
    });

    const base = createConsoleSurfacesPort();
    const unsub = base.registry.subscribe(() => {});
    await flushMicrotasks();

    const scoped = createScopedConsoleSurfacesPort(base, {
      conversationId: "conv-1",
      getClient: () => harness.client,
    });

    const handle = scoped.port.openCall!(sampleOpenInput());
    expect(activeNotificationListeners).toBe(1);
    expect(activeDisconnectListeners).toBe(1);

    handle.close("canceled");
    expect(activeNotificationListeners).toBe(0);
    expect(activeDisconnectListeners).toBe(0);

    scoped.endCalls();
    unsub();
    base.dispose();
    harness.client.close();
  });

  it("keeps accepting calls after endCalls, because StrictMode runs the unmount cleanup and keeps the same port", async () => {
    const harness = await createConnectedRelayHarness();
    const base = createConsoleSurfacesPort();
    const unsub = base.registry.subscribe(() => {});
    await flushMicrotasks();
    const scoped = createScopedConsoleSurfacesPort(base, {
      conversationId: "conv-1",
      getClient: () => harness.client,
    });

    scoped.endCalls();
    const ends: SurfaceCallEnd[] = [];
    const handle = scoped.port.openCall!(sampleOpenInput());
    handle.onEnd((e) => ends.push(e));
    expect(harness.sent).toHaveLength(1);
    expect(ends).toEqual([]);

    base.dispose();
    expect(ends).toEqual([surfaceCallErrors.end("ui_closed")]);

    unsub();
    harness.client.close();
  });

  it("delivers the end of a call that is refused before anything is sent", async () => {
    const harness = await createConnectedRelayHarness();
    const base = createConsoleSurfacesPort();
    const unsub = base.registry.subscribe(() => {});
    await flushMicrotasks();
    const scoped = createScopedConsoleSurfacesPort(base, {
      conversationId: "conv-1",
      getClient: () => harness.client,
    });

    const ends: SurfaceCallEnd[] = [];
    const handle = scoped.port.openCall!(
      sampleOpenInput({ arguments: { text: "x".repeat(4 << 20) } }),
    );
    handle.onEnd((e) => ends.push(e));
    expect(harness.sent).toHaveLength(0);
    expect(ends).toEqual([surfaceCallErrors.end("tool_args_too_large")]);

    scoped.endCalls();
    expect(ends).toHaveLength(1);
    unsub();
    base.dispose();
    harness.client.close();
  });
});

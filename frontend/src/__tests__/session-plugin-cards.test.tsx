import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { rpcMethods, SessionLifecycleRunning } from "@agentre-hub/agentre-wire";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "@/lib/api";
import { AccountChannelSyncVersion } from "@/lib/accountChannel";
import {
  useRelayChannel,
  type UseRelayChannelOptions,
} from "@/hooks/use-relay";
import i18n from "@/i18n";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import SessionDetailView from "@/components/session/SessionDetailView";
import { resetLiveTurns } from "@/lib/liveSessions";
import {
  resetConsoleSurfaces,
  type PluginUIListDTO,
} from "@/lib/consoleSurfaces";

const channelListeners = new Set<(signalType: string | null) => void>();

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

vi.mock("@/hooks/use-relay", () => ({ useRelayChannel: vi.fn() }));

vi.mock("@/hooks/use-account-channel", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("@/hooks/use-account-channel")>();
  return {
    ...actual,
    useAccountChannel: () => {},
    subscribeAccountChannel: vi.fn(
      (types: readonly string[], refresh: () => void) => {
        const set = new Set(types);
        const handler = (sig: string | null) => {
          if (sig === null || set.has(sig)) refresh();
        };
        channelListeners.add(handler);
        return () => {
          channelListeners.delete(handler);
        };
      },
    ),
  };
});

const mockedApi = vi.mocked(api);
const mockUseRelay = vi.mocked(useRelayChannel);

function emitChannel(signalType: string | null) {
  for (const l of [...channelListeners]) l(signalType);
}

const deviceRow = {
  id: 1,
  name: "Workstation",
  kind: "agentred",
  fingerprint: "fp-1",
  last_seen_at: 1754000000000,
  status: 1,
  online: true,
};

const baseSummary = {
  conversationId: "42",
  title: "Surface test",
  agentSyncId: "ag-1",
  cwd: "/home/agent/proj",
  backendType: "claudecode",
  lifecycleState: "idle",
  latestSeq: 2,
};

const DEMO_TAG_TEXT = "<demo-widget>hello widget</demo-widget>";

const DEMO_UI_LIST: PluginUIListDTO = {
  plugins: [
    {
      sync_id: "plg-demo",
      key: "demo-widget-plugin",
      name: "Demo Widget",
      version: "1.0.0",
      ui: {
        api: 1,
        entry: { path: "index.html", sha256: "hash-demo-1", size: 64 },
        claims: [{ placement: "tag", name: "demo-widget" }],
        actions: ["message", "draft"],
        domains: [],
      },
      config: {},
    },
  ],
};

let capturedOpts: UseRelayChannelOptions = {};

const fakeNotificationListeners = new Set<(notification: unknown) => void>();
const fakeDisconnectListeners = new Set<() => void>();

const fakeClient = {
  state: "connected" as const,
  request: vi.fn(),
  notify: vi.fn(),
  onNotification: vi.fn((listener: (notification: unknown) => void) => {
    fakeNotificationListeners.add(listener);
    return () => fakeNotificationListeners.delete(listener);
  }),
  onDisconnect: vi.fn((listener: () => void) => {
    fakeDisconnectListeners.add(listener);
    return () => fakeDisconnectListeners.delete(listener);
  }),
  attach: vi.fn(async () => ({})),
  catchUp: vi.fn(async () => {}),
  setCursor: vi.fn(),
  getCursor: vi.fn(() => 0),
  close: vi.fn(),
};

function PluginsRouteStub() {
  const loc = useLocation();
  return <div data-testid="plugins-route">{loc.pathname}</div>;
}

interface AttachedSurface {
  iframe: HTMLIFrameElement;
  messages: Array<Record<string, unknown>>;
  sendRpc: (
    id: number,
    method: string,
    params: Record<string, unknown>,
    userActivated?: boolean,
  ) => void;
  ready: () => Promise<Record<string, unknown>>;
  latestState: () => Record<string, unknown> | undefined;
}

async function attachSurfaceIframe(
  container: HTMLElement,
): Promise<AttachedSurface> {
  const iframe = await waitFor(() => {
    const el = container.querySelector("iframe");
    expect(el).not.toBeNull();
    return el!;
  });
  const messages: Array<Record<string, unknown>> = [];
  const postMessage = vi.fn((msg: Record<string, unknown>) => {
    messages.push(msg);
  });
  const fakeWin = { postMessage } as unknown as Window;
  Object.defineProperty(iframe, "contentWindow", {
    configurable: true,
    value: fakeWin,
  });

  const sendRpc = (
    id: number,
    method: string,
    params: Record<string, unknown>,
    userActivated = true,
  ) => {
    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: "null",
          source: fakeWin,
          data: {
            jsonrpc: "2.0",
            id,
            method,
            params,
            userActivated,
          },
        }),
      );
    });
  };

  return {
    iframe,
    messages,
    sendRpc,
    async ready() {
      sendRpc(1, "surface/ready", { protocolVersion: 1 }, false);
      return await waitFor(() => {
        const reply = messages.find((m) => m.id === 1);
        expect(reply).toBeDefined();
        return reply!.result as Record<string, unknown>;
      });
    },
    latestState() {
      const states = messages.filter((m) => m.method === "surface/state");
      return states.at(-1)?.params as Record<string, unknown> | undefined;
    },
  };
}

function renderSession(opts?: {
  conversationId?: string;
  deviceId?: number | null;
  online?: boolean;
  relayState?: "connected" | "disconnected";
  uiList?: PluginUIListDTO;
  mirrorFrames?: unknown[];
  removedDevice?: { name: string; fingerprint: string };
}) {
  const convId = opts?.conversationId ?? "42";
  const deviceId = opts?.deviceId === undefined ? 1 : opts.deviceId;
  const online = opts?.online ?? true;
  const relayState =
    opts?.relayState ?? (online ? "connected" : "disconnected");
  let currentUiList: PluginUIListDTO = opts?.uiList ?? DEMO_UI_LIST;

  mockedApi.mockImplementation(async (path) => {
    if (path === "/v1/plugins/ui") return currentUiList;
    if (path === "/v1/devices") {
      return { devices: deviceId === null ? [] : [{ ...deviceRow, online }] };
    }
    if (path === "/v1/workspace/agents") return { agents: [] };
    if (path === "/v1/engine/providers") return { providers: [] };
    if (path === "/v1/auth/me") {
      return { id: 1, display_name: "Alice", email: "a@example.com" };
    }
    if (path.startsWith("/v1/agent-sessions?")) {
      if (opts?.mirrorFrames) {
        return {
          total: 1,
          items: [
            {
              conversation_id: convId,
              peer_fingerprint: "fp-1",
              title: "Surface test",
              lifecycle_state: "idle",
            },
          ],
        };
      }
      return { total: 0, items: [] };
    }
    if (path.startsWith("/v1/agent-sessions/transcript")) {
      if (opts?.mirrorFrames) {
        return {
          frames: opts.mirrorFrames,
          cursor: opts.mirrorFrames.length,
          has_more: false,
        };
      }
      return { frames: [], cursor: 0, has_more: false };
    }
    throw new Error(`unexpected: ${path}`);
  });
  mockUseRelay.mockImplementation((_fp, relayOpts) => {
    capturedOpts = relayOpts ?? {};
    return {
      client: (online ? fakeClient : null) as never,
      relayState,
      relayTicket: {
        peerFingerprint: "fp-web",
        clientName: "Browser",
        accessToken: "t",
        expiresAt: Date.now() + 120_000,
      },
      relayTicketError: null,
      handshakeRejection: null,
      reconnect: vi.fn(),
    };
  });

  const view = render(
    <MemoryRouter initialEntries={[`/chat/${convId}`]}>
      <ThemeProvider>
        <Routes>
          <Route
            path="/chat/:id"
            element={
              <SessionDetailView
                deviceId={deviceId}
                conversationId={convId}
                removedDevice={opts?.removedDevice}
              />
            }
          />
          <Route path="/plugins/*" element={<PluginsRouteStub />} />
        </Routes>
      </ThemeProvider>
    </MemoryRouter>,
  );

  return {
    ...view,
    setUiList(next: PluginUIListDTO) {
      currentUiList = next;
    },
  };
}

function composerEditable(): HTMLElement & {
  editor?: { commands: { setContent: (v: string) => void } };
} {
  const el = document.querySelector<HTMLElement>(
    '[data-testid="session-detail-composer"] .ProseMirror',
  );
  if (!el) throw new Error("输入框没渲染出来");
  return el;
}

const originalFetch = globalThis.fetch;

beforeEach(async () => {
  localStorage.clear();
  channelListeners.clear();
  resetConsoleSurfaces();
  await i18n.changeLanguage("en");
  mockedApi.mockReset();
  mockUseRelay.mockReset();
  capturedOpts = {};
  fakeClient.request.mockReset();
  fakeClient.attach.mockClear();
  fakeClient.catchUp.mockClear();
  fakeClient.setCursor.mockReset();
  fakeClient.getCursor.mockReset();
  fakeClient.getCursor.mockReturnValue(0);
  fakeClient.attach.mockImplementation(async () => ({}));
  fakeClient.catchUp.mockImplementation(async () => {});
  resetLiveTurns();
  globalThis.fetch = vi.fn(async (url: string | URL | Request) => {
    const s = String(url);
    if (s.includes("/v1/plugins/files/hash-demo-1")) {
      return new Response(
        new TextEncoder().encode("<html><body>demo</body></html>").buffer,
        { status: 200 },
      );
    }
    return new Response("not found", { status: 404 });
  }) as unknown as typeof fetch;
});

afterEach(() => {
  globalThis.fetch = originalFetch;
});

describe("SessionDetailView 界面插件与端口接线", () => {
  it("没有设备在线时仍能加载并显示界面插件，离线时标明真实不可发送原因", async () => {
    const { container } = renderSession({
      deviceId: 1,
      online: false,
      relayState: "disconnected",
      mirrorFrames: [
        {
          seq: 1,
          method: "runtime.event",
          params: {
            conversationId: "42",
            event: { kind: "text_delta", text: DEMO_TAG_TEXT },
          },
        },
      ],
    });

    const surface = await attachSurfaceIframe(container);
    const ready = await surface.ready();
    const state = ready.state as {
      content: { text: string };
      interaction: { canSend: boolean; reason?: string };
    };
    expect(state.content.text).toBe(DEMO_TAG_TEXT);
    expect(state.interaction.canSend).toBe(false);
    expect(state.interaction.reason).toContain("Workstation");

    // 离线时发送被拒
    surface.sendRpc(2, "surface/send", { text: "confirm", values: { ok: 1 } });
    await waitFor(() => {
      const err = surface.messages.find((m) => m.id === 2);
      expect(err?.error).toBeDefined();
    });
  });

  it("设备已移除（只读）时界面插件仍显示，但不可发送且原因为只读", async () => {
    const { container } = renderSession({
      deviceId: null,
      online: false,
      relayState: "disconnected",
      removedDevice: { name: "Old Box", fingerprint: "fp-old" },
      mirrorFrames: [
        {
          seq: 1,
          method: "runtime.event",
          params: {
            conversationId: "42",
            event: { kind: "text_delta", text: DEMO_TAG_TEXT },
          },
        },
      ],
    });

    const surface = await attachSurfaceIframe(container);
    const ready = await surface.ready();
    const state = ready.state as {
      interaction: { canSend: boolean; reason?: string };
    };
    expect(state.interaction.canSend).toBe(false);
    expect(state.interaction.reason).toBe("Read-only");
  });

  it("停用插件后显示原文，重新启用后恢复界面插件", async () => {
    const { container, setUiList } = renderSession({
      deviceId: 1,
      online: false,
      relayState: "disconnected",
      mirrorFrames: [
        {
          seq: 1,
          method: "runtime.event",
          params: {
            conversationId: "42",
            event: { kind: "text_delta", text: DEMO_TAG_TEXT },
          },
        },
      ],
    });

    await attachSurfaceIframe(container);

    // 停用
    setUiList({ plugins: [] });
    act(() => emitChannel(AccountChannelSyncVersion));
    await waitFor(() => {
      expect(container.querySelector("iframe")).toBeNull();
      expect(container.textContent).toContain("hello widget");
    });

    // 重新启用
    setUiList(DEMO_UI_LIST);
    act(() => emitChannel(AccountChannelSyncVersion));
    await waitFor(() => {
      expect(container.querySelector("iframe")).not.toBeNull();
    });
  });

  it("空闲会话发送 surface/send 走 runtime.run 带 surfaceReplies，成功后定格并清草稿", async () => {
    fakeClient.request.mockImplementation(async (method) => {
      if (method === rpcMethods.sessionList) return { sessions: [baseSummary] };
      if (method === rpcMethods.sessionPendingWaiters)
        return { toolPermissions: [], askUserQuestions: [] };
      if (method === rpcMethods.runtimeRun) return {};
      return {};
    });
    fakeClient.catchUp.mockImplementation(async () => {
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "text_delta", text: DEMO_TAG_TEXT },
        seq: 1,
      });
    });

    const { container } = renderSession();
    const surface = await attachSurfaceIframe(container);
    await surface.ready();

    // 先保存草稿
    surface.sendRpc(2, "surface/draft", { values: { choice: "A" } }, false);
    await waitFor(() => {
      expect(surface.messages.some((m) => m.id === 2)).toBe(true);
    });

    // 发送
    surface.sendRpc(
      3,
      "surface/send",
      { text: "Picked A", values: { choice: "A" } },
      true,
    );

    await waitFor(() => {
      const runCall = fakeClient.request.mock.calls.find(
        ([m]) => m === rpcMethods.runtimeRun,
      );
      expect(runCall).toBeDefined();
      const params = runCall![1] as {
        userText: string;
        surfaceReplies?: Array<{
          message: number;
          surface: string;
          index: number;
          digest: string;
          values: Uint8Array;
          text: string;
        }>;
      };
      expect(params.userText).toBe("Picked A");
      expect(params.surfaceReplies).toHaveLength(1);
      expect(params.surfaceReplies![0]).toMatchObject({
        message: 0,
        surface: "tag:demo-widget",
        index: 0,
        text: "Picked A",
      });
      expect(
        JSON.parse(new TextDecoder().decode(params.surfaceReplies![0].values)),
      ).toEqual({ choice: "A" });
    });

    // 成功后定格（reply 推给 iframe）
    await waitFor(() => {
      const frozen = surface.messages.some(
        (m) =>
          m.method === "surface/state" &&
          (m.params as { reply?: { values?: unknown } })?.reply?.values != null,
      );
      expect(frozen).toBe(true);
    });
  });

  it("运行中会话发送走 runtime.steer 带 surfaceReplies，排队中的回话即刻定格界面", async () => {
    fakeClient.request.mockImplementation(async (method) => {
      if (method === rpcMethods.sessionList) {
        return {
          sessions: [
            { ...baseSummary, lifecycleState: SessionLifecycleRunning },
          ],
        };
      }
      if (method === rpcMethods.sessionPendingWaiters)
        return { toolPermissions: [], askUserQuestions: [] };
      if (method === rpcMethods.runtimeSteer)
        return { queuedId: "q-surf-1", cancellable: true };
      return {};
    });
    fakeClient.catchUp.mockImplementation(async () => {
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "text_delta", text: DEMO_TAG_TEXT },
        seq: 1,
      });
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "user_message", text: "keep going" },
        seq: 2,
      });
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "text_delta", text: "working..." },
        seq: 3,
      });
    });

    const { container } = renderSession();
    const surface = await attachSurfaceIframe(container);
    await surface.ready();

    surface.sendRpc(
      2,
      "surface/send",
      { text: "Queued choice", values: { choice: "B" } },
      true,
    );

    await waitFor(() => {
      const steerCall = fakeClient.request.mock.calls.find(
        ([m]) => m === rpcMethods.runtimeSteer,
      );
      expect(steerCall).toBeDefined();
      const params = steerCall![1] as {
        text: string;
        surfaceReplies?: Array<{ surface: string; text: string }>;
      };
      expect(params.text).toBe("Queued choice");
      expect(params.surfaceReplies?.[0]).toMatchObject({
        surface: "tag:demo-widget",
        text: "Queued choice",
      });
    });

    // 即使还没收到 steer_consumed，queued 里的回话也让界面定格
    await waitFor(() => {
      const frozen = surface.messages.some(
        (m) =>
          m.method === "surface/state" &&
          (m.params as { reply?: { values?: unknown } })?.reply?.values != null,
      );
      expect(frozen).toBe(true);
    });
  });

  it("发送失败时拒绝且不定格，草稿与填写值保留", async () => {
    fakeClient.request.mockImplementation(async (method) => {
      if (method === rpcMethods.sessionList) return { sessions: [baseSummary] };
      if (method === rpcMethods.sessionPendingWaiters)
        return { toolPermissions: [], askUserQuestions: [] };
      if (method === rpcMethods.runtimeRun) {
        throw new Error("transport failed");
      }
      return {};
    });
    fakeClient.catchUp.mockImplementation(async () => {
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "text_delta", text: DEMO_TAG_TEXT },
        seq: 1,
      });
    });

    const { container } = renderSession();
    const surface = await attachSurfaceIframe(container);
    await surface.ready();

    surface.sendRpc(2, "surface/draft", { values: { choice: "keep" } }, false);
    await waitFor(() =>
      expect(surface.messages.some((m) => m.id === 2)).toBe(true),
    );

    surface.sendRpc(
      3,
      "surface/send",
      { text: "Retry me", values: { choice: "keep" } },
      true,
    );

    await waitFor(() => {
      const resp = surface.messages.find((m) => m.id === 3);
      expect(resp?.error).toBeDefined();
    });
    // 没有收到 reply 定格状态
    const frozen = surface.messages.some(
      (m) =>
        m.method === "surface/state" &&
        (m.params as { reply?: { values?: unknown } })?.reply?.values != null,
    );
    expect(frozen).toBe(false);
  });

  it("切换对话时重建 TranscriptUIStateProvider 并关闭上一对话的界面插件，草稿互不串味", async () => {
    mockedApi.mockImplementation(async (path) => {
      if (path === "/v1/plugins/ui") return DEMO_UI_LIST;
      if (path === "/v1/devices")
        return { devices: [{ ...deviceRow, online: false }] };
      if (path === "/v1/workspace/agents") return { agents: [] };
      if (path === "/v1/engine/providers") return { providers: [] };
      if (path === "/v1/auth/me")
        return { id: 1, display_name: "Alice", email: "a@example.com" };
      if (path.startsWith("/v1/agent-sessions?")) {
        const cid =
          new URLSearchParams(path.split("?")[1]).get("session_id") ?? "A";
        return {
          total: 1,
          items: [
            {
              conversation_id: cid,
              peer_fingerprint: "fp-1",
              title: `Conv ${cid}`,
              lifecycle_state: "idle",
            },
          ],
        };
      }
      if (path.startsWith("/v1/agent-sessions/transcript")) {
        const cid =
          new URLSearchParams(path.split("?")[1]).get("session_id") ?? "A";
        return {
          frames: [
            {
              seq: 1,
              method: "runtime.event",
              params: {
                conversationId: cid,
                event: { kind: "text_delta", text: DEMO_TAG_TEXT },
              },
            },
          ],
          cursor: 1,
          has_more: false,
        };
      }
      throw new Error(`unexpected: ${path}`);
    });
    mockUseRelay.mockImplementation(() => ({
      client: null as never,
      relayState: "disconnected",
      relayTicket: null,
      relayTicketError: null,
      handshakeRejection: null,
      reconnect: vi.fn(),
    }));

    const { container, rerender } = render(
      <MemoryRouter initialEntries={["/chat/A"]}>
        <ThemeProvider>
          <SessionDetailView deviceId={1} conversationId="A" />
        </ThemeProvider>
      </MemoryRouter>,
    );

    const surfaceA = await attachSurfaceIframe(container);
    await surfaceA.ready();
    surfaceA.sendRpc(2, "surface/draft", { values: { from: "A" } }, false);
    await waitFor(() =>
      expect(surfaceA.messages.some((m) => m.id === 2)).toBe(true),
    );
    const iframeA = surfaceA.iframe;

    // 切换到对话 B（同组件换 props）
    rerender(
      <MemoryRouter initialEntries={["/chat/B"]}>
        <ThemeProvider>
          <SessionDetailView deviceId={1} conversationId="B" />
        </ThemeProvider>
      </MemoryRouter>,
    );

    await waitFor(() => {
      const current = container.querySelector("iframe");
      expect(current).not.toBeNull();
      expect(current).not.toBe(iframeA);
    });
    const surfaceB = await attachSurfaceIframe(container);
    const readyB = await surfaceB.ready();
    expect(readyB.draft).toBeNull();
  });

  it("插件页面发 ui/message 另起一行填入输入框并带来源标记，不自动发送", async () => {
    fakeClient.request.mockImplementation(async (method) => {
      if (method === rpcMethods.sessionList) return { sessions: [baseSummary] };
      if (method === rpcMethods.sessionPendingWaiters)
        return { toolPermissions: [], askUserQuestions: [] };
      return {};
    });
    fakeClient.catchUp.mockImplementation(async () => {
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: {
          kind: "plugin_page",
          pluginSyncId: "plg-db",
          pluginName: "Database",
          callId: "call-9",
          tool: "query",
          html: "<p>table</p>",
          domains: [],
        },
        seq: 1,
      });
    });

    const { container } = renderSession();

    await waitFor(() => composerEditable());
    act(() => {
      composerEditable().editor?.commands.setContent("<p>先看这行</p>");
    });

    const iframe = await waitFor(() => {
      const el = container.querySelector("iframe");
      expect(el).not.toBeNull();
      return el!;
    });
    const fakeWin = { postMessage: vi.fn() } as unknown as Window;
    Object.defineProperty(iframe, "contentWindow", {
      configurable: true,
      value: fakeWin,
    });

    fireEvent.pointerDown(iframe);
    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: "null",
          source: fakeWin,
          data: {
            jsonrpc: "2.0",
            id: 7,
            method: "ui/message",
            params: {
              role: "user",
              content: [{ type: "text", text: "SELECT count(*) FROM users" }],
            },
          },
        }),
      );
    });

    await waitFor(() => {
      expect(composerEditable().textContent).toContain("先看这行");
      expect(composerEditable().textContent).toContain(
        "SELECT count(*) FROM users",
      );
    });
    const composer = screen.getByTestId("session-detail-composer");
    expect(within(composer).getByText(/Database/)).toBeTruthy();
    expect(
      fakeClient.request.mock.calls.some(([m]) => m === rpcMethods.runtimeRun),
    ).toBe(false);
  });

  it("插件不可用提示条点处理入口导航到 /plugins/<syncId>", async () => {
    fakeClient.request.mockImplementation(async (method) => {
      if (method === rpcMethods.sessionList) return { sessions: [baseSummary] };
      if (method === rpcMethods.sessionPendingWaiters)
        return { toolPermissions: [], askUserQuestions: [] };
      return {};
    });
    fakeClient.catchUp.mockImplementation(async () => {
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: {
          kind: "plugin_notice",
          pluginSyncId: "plg-linear",
          pluginName: "Linear",
          state: "needs_login",
          reason: "token expired",
        },
        seq: 1,
      });
    });

    renderSession();

    const actionBtn = await screen.findByRole("button", {
      name: /sign in|log in|登录/i,
    });
    fireEvent.click(actionBtn);

    await waitFor(() =>
      expect(screen.getByTestId("plugins-route").textContent).toBe(
        "/plugins/plg-linear",
      ),
    );
  });

  it("四选审批卡在 SessionDetailView 里点击「本会话始终允许」发 decision=session", async () => {
    fakeClient.request.mockImplementation(async (method) => {
      if (method === rpcMethods.sessionList) return { sessions: [baseSummary] };
      if (method === rpcMethods.sessionPendingWaiters)
        return { toolPermissions: [], askUserQuestions: [] };
      if (method === rpcMethods.toolApprovalAnswer) return {};
      return {};
    });
    fakeClient.catchUp.mockImplementation(async () => {
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: {
          kind: "tool_approval_requested",
          toolKey: "plugin",
          requestId: "req-4way",
          toolName: "create_issue",
          toolInput: { title: "Bug" },
          pluginSyncId: "plg-github",
          pluginName: "GitHub",
          offers: ["once", "session", "always", "deny"],
        },
        seq: 1,
      });
    });

    renderSession();

    const btn = await screen.findByRole("button", {
      name: "Always Allow This Session",
    });
    fireEvent.click(btn);

    await waitFor(() => {
      const call = fakeClient.request.mock.calls.find(
        ([m]) => m === rpcMethods.toolApprovalAnswer,
      );
      expect(call?.[1]).toEqual({
        conversationId: "42",
        requestId: "req-4way",
        allow: true,
        decision: "session",
      });
    });
  });

  it("插件页面发起 tools/call 经中继打到 PLUGIN_CALL_OPEN（origin=page）并回传结果", async () => {
    fakeClient.request.mockImplementation(async (method, params) => {
      if (method === rpcMethods.sessionList) return { sessions: [baseSummary] };
      if (method === rpcMethods.sessionPendingWaiters)
        return { toolPermissions: [], askUserQuestions: [] };
      if (method === rpcMethods.pluginCallOpen) {
        const wireCallId = (params as { callId: string }).callId;
        queueMicrotask(() => {
          for (const listener of [...fakeNotificationListeners]) {
            listener({
              case: "pluginCallEndNotification",
              callId: wireCallId,
              reason: "result",
              message: "",
              resultJson: new TextEncoder().encode(
                JSON.stringify({ content: [{ type: "text", text: "ok:42" }] }),
              ),
              isError: false,
              messages: 0,
            });
          }
        });
        return {
          heldOpen: false,
          maxMessageBytes: BigInt(256 << 10),
          windowBytes: BigInt(1 << 20),
          windowMessages: BigInt(16),
          connectionWindowBytes: BigInt(4 << 20),
          connectionWindowMessages: BigInt(64),
        };
      }
      return {};
    });
    fakeClient.catchUp.mockImplementation(async () => {
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: {
          kind: "plugin_page",
          pluginSyncId: "plg-db",
          pluginName: "Database",
          callId: "call-10",
          tool: "query",
          html: "<p>table</p>",
          domains: [],
        },
        seq: 1,
      });
    });

    const { container } = renderSession();

    const iframe = await waitFor(() => {
      const el = container.querySelector("iframe");
      expect(el).not.toBeNull();
      return el!;
    });
    const postMessage = vi.fn();
    const fakeWin = { postMessage } as unknown as Window;
    Object.defineProperty(iframe, "contentWindow", {
      configurable: true,
      value: fakeWin,
    });

    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: "null",
          source: fakeWin,
          data: {
            jsonrpc: "2.0",
            id: 11,
            method: "tools/call",
            params: { name: "query", arguments: { sql: "SELECT 1" } },
          },
        }),
      );
    });

    await waitFor(() => {
      const call = fakeClient.request.mock.calls.find(
        ([m]) => m === rpcMethods.pluginCallOpen,
      );
      expect(call).toBeDefined();
      expect(call![1]).toMatchObject({
        conversationId: "42",
        pluginSyncId: "plg-db",
        tool: "query",
        origin: { case: "page", value: { callId: "call-10" } },
      });
    });

    await waitFor(() => {
      expect(postMessage).toHaveBeenCalledWith(
        expect.objectContaining({
          jsonrpc: "2.0",
          id: 11,
          result: expect.objectContaining({
            content: [{ type: "text", text: "ok:42" }],
          }),
        }),
        "*",
      );
    });
  });
});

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
import { beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "@/lib/api";
import {
  useRelayChannel,
  type UseRelayChannelOptions,
} from "@/hooks/use-relay";
import i18n from "@/i18n";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import SessionDetailView from "@/components/session/SessionDetailView";
import { resetLiveTurns } from "@/lib/liveSessions";
import { CARD_DRAFT_STORAGE_PREFIX } from "@/lib/cardDrafts";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

vi.mock("@/hooks/use-relay", () => ({ useRelayChannel: vi.fn() }));

vi.mock("@/hooks/use-account-channel", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("@/hooks/use-account-channel")>();
  return { ...actual, useAccountChannel: () => {} };
});

const mockedApi = vi.mocked(api);
const mockUseRelay = vi.mocked(useRelayChannel);

const deviceRow = {
  id: 1,
  name: "工作站",
  kind: "agentred",
  fingerprint: "fp-1",
  last_seen_at: 1754000000000,
  status: 1,
  online: true,
};

const baseSummary = {
  conversationId: "42",
  title: "测试卡片与插件",
  agentSyncId: "ag-1",
  cwd: "/home/agent/proj",
  backendType: "claudecode",
  lifecycleState: "idle",
  latestSeq: 2,
};

const SAMPLE_CARD = `<card title="存储换算">
  <slider name="tb" label="每月读取" min="1" max="20" step="1" default="8" unit="TB" />
  <input name="owner" label="负责人" />
  <button action="confirm">确认方案</button>
</card>`;

function cardDraftKeys(prefix = CARD_DRAFT_STORAGE_PREFIX): string[] {
  const keys: string[] = [];
  for (let i = 0; i < localStorage.length; i += 1) {
    const k = localStorage.key(i);
    if (k && k.startsWith(prefix)) keys.push(k);
  }
  return keys;
}

let capturedOpts: UseRelayChannelOptions = {};

const fakeClient = {
  request: vi.fn(),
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

function renderSession(opts?: {
  online?: boolean;
  relayState?: "connected" | "disconnected";
}) {
  const online = opts?.online ?? true;
  const relayState =
    opts?.relayState ?? (online ? "connected" : "disconnected");
  mockedApi.mockImplementation(async (path) => {
    if (path === "/v1/devices") {
      return { devices: [{ ...deviceRow, online }] };
    }
    if (path === "/v1/workspace/agents") return { agents: [] };
    if (path === "/v1/engine/providers") return { providers: [] };
    if (path === "/v1/auth/me") {
      return { id: 1, display_name: "Alice", email: "a@example.com" };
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
  return render(
    <MemoryRouter initialEntries={["/chat/42"]}>
      <ThemeProvider>
        <Routes>
          <Route
            path="/chat/42"
            element={<SessionDetailView deviceId={1} conversationId="42" />}
          />
          <Route path="/plugins/*" element={<PluginsRouteStub />} />
        </Routes>
      </ThemeProvider>
    </MemoryRouter>,
  );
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

beforeEach(async () => {
  localStorage.clear();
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
});

describe("SessionDetailView 卡片与插件端口接线", () => {
  it("空闲会话点击卡片按钮走 runtime.run 带 cardAnswer，提交后定格并清草稿", async () => {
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
        event: { kind: "text_delta", text: SAMPLE_CARD },
        seq: 1,
      });
    });

    renderSession();

    const ownerInput = await screen.findByLabelText(/负责人/);
    fireEvent.change(ownerInput, { target: { value: "王五" } });
    // 修改字段后草稿落入 localStorage（按会话隔离）
    await waitFor(() => {
      expect(
        cardDraftKeys(`${CARD_DRAFT_STORAGE_PREFIX}42:`).length,
      ).toBeGreaterThan(0);
    });

    const submitBtn = screen.getByRole("button", { name: "确认方案" });
    fireEvent.click(submitBtn);

    await waitFor(() => {
      const runCall = fakeClient.request.mock.calls.find(
        ([m]) => m === rpcMethods.runtimeRun,
      );
      expect(runCall).toBeDefined();
      const params = runCall![1] as {
        userText: string;
        cardAnswer?: {
          digest: string;
          index: number;
          action: string;
          buttonText: string;
          valuesJson: Uint8Array;
        };
      };
      expect(params.userText).toContain("存储换算");
      expect(params.cardAnswer).toBeDefined();
      expect(params.cardAnswer!.index).toBe(0);
      expect(params.cardAnswer!.action).toBe("confirm");
      expect(params.cardAnswer!.buttonText).toBe("确认方案");
      expect(
        JSON.parse(new TextDecoder().decode(params.cardAnswer!.valuesJson)),
      ).toMatchObject({ tb: 8, owner: "王五" });
    });

    // 定格后按钮变为禁用态且本机卡片草稿随之清除（不影响主题等其他键）
    await waitFor(() => {
      const btn = screen.getByRole("button", { name: "确认方案" });
      expect((btn as HTMLButtonElement).disabled).toBe(true);
    });
    expect(cardDraftKeys()).toEqual([]);
  });

  it("运行中会话点击卡片按钮走 runtime.steer 带 cardAnswer 排队", async () => {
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
        return { queuedId: "q-card-1", cancellable: true };
      return {};
    });
    fakeClient.catchUp.mockImplementation(async () => {
      // 第一条助手消息里的卡片已完结，随后开启了正在运行的新一轮，此时卡片可提交并走 steer。
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "text_delta", text: SAMPLE_CARD },
        seq: 1,
      });
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "user_message", text: "继续分析" },
        seq: 2,
      });
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "text_delta", text: "正在计算…" },
        seq: 3,
      });
    });

    renderSession();

    const submitBtn = await screen.findByRole("button", { name: "确认方案" });
    fireEvent.click(submitBtn);

    await waitFor(() => {
      const steerCall = fakeClient.request.mock.calls.find(
        ([m]) => m === rpcMethods.runtimeSteer,
      );
      expect(steerCall).toBeDefined();
      const params = steerCall![1] as {
        text: string;
        cardAnswer?: {
          digest: string;
          index: number;
          action: string;
          buttonText: string;
          valuesJson: Uint8Array;
        };
      };
      expect(params.text).toContain("存储换算");
      expect(params.cardAnswer?.action).toBe("confirm");
    });
  });

  it("卡片发送失败时不定格，按钮恢复可点击", async () => {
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
        event: { kind: "text_delta", text: SAMPLE_CARD },
        seq: 1,
      });
    });

    renderSession();

    const submitBtn = await screen.findByRole("button", { name: "确认方案" });
    fireEvent.click(submitBtn);

    await waitFor(() =>
      expect(
        fakeClient.request.mock.calls.some(
          ([m]) => m === rpcMethods.runtimeRun,
        ),
      ).toBe(true),
    );
    // 失败后按钮恢复可点，没有被误定格
    await waitFor(() => {
      const btn = screen.getByRole("button", { name: "确认方案" });
      expect((btn as HTMLButtonElement).disabled).toBe(false);
    });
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

    // 真实点击激活后，隔离框才允许向输入框填入文本。
    fireEvent.pointerDown(iframe);
    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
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
    // 输入框区域内出现来源提示且未触发发送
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

  it("插件页面发起 tools/call 经中继打到 PLUGIN_PAGE_CALL 并回传结果", async () => {
    fakeClient.request.mockImplementation(async (method) => {
      if (method === rpcMethods.sessionList) return { sessions: [baseSummary] };
      if (method === rpcMethods.sessionPendingWaiters)
        return { toolPermissions: [], askUserQuestions: [] };
      if (method === rpcMethods.pluginPageCall) {
        return {
          resultJson: new TextEncoder().encode(
            JSON.stringify({ content: [{ type: "text", text: "ok:42" }] }),
          ),
          isError: false,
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
        ([m]) => m === rpcMethods.pluginPageCall,
      );
      expect(call).toBeDefined();
      expect(call![1]).toMatchObject({
        conversationId: "42",
        pluginSyncId: "plg-db",
        callId: "call-10",
        tool: "query",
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

  it("设备离线时会话只读：卡片按钮禁用并说明原因，插件页面仍可看且工具调用被拒", async () => {
    mockedApi.mockImplementation(async (path) => {
      if (path === "/v1/devices") {
        return { devices: [{ ...deviceRow, online: false }] };
      }
      if (path === "/v1/workspace/agents") return { agents: [] };
      if (path === "/v1/engine/providers") return { providers: [] };
      if (path === "/v1/auth/me") {
        return { id: 1, display_name: "Alice", email: "a@example.com" };
      }
      if (path.startsWith("/v1/agent-sessions?")) {
        return {
          total: 1,
          items: [
            {
              conversation_id: "42",
              peer_fingerprint: "fp-1",
              title: "测试卡片与插件",
              lifecycle_state: "idle",
            },
          ],
        };
      }
      if (path.startsWith("/v1/agent-sessions/transcript")) {
        return {
          frames: [
            {
              seq: 1,
              method: "runtime.event",
              params: {
                conversationId: "42",
                event: { kind: "text_delta", text: SAMPLE_CARD },
              },
            },
            {
              seq: 2,
              method: "runtime.event",
              params: {
                conversationId: "42",
                event: {
                  kind: "plugin_page",
                  pluginSyncId: "plg-db",
                  pluginName: "Database",
                  callId: "call-off",
                  tool: "query",
                  html: "<p>offline-view</p>",
                  domains: [],
                },
              },
            },
          ],
          cursor: 2,
          has_more: false,
        };
      }
      throw new Error(`unexpected: ${path}`);
    });
    mockUseRelay.mockImplementation((_fp, relayOpts) => {
      capturedOpts = relayOpts ?? {};
      return {
        client: null,
        relayState: "disconnected",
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

    const { container } = render(
      <MemoryRouter initialEntries={["/chat/42"]}>
        <ThemeProvider>
          <Routes>
            <Route
              path="/chat/42"
              element={<SessionDetailView deviceId={1} conversationId="42" />}
            />
          </Routes>
        </ThemeProvider>
      </MemoryRouter>,
    );

    const submitBtn = await screen.findByRole("button", { name: "确认方案" });
    expect((submitBtn as HTMLButtonElement).disabled).toBe(true);

    const iframe = container.querySelector("iframe");
    expect(iframe).not.toBeNull();
    const postMessage = vi.fn();
    const fakeWin = { postMessage } as unknown as Window;
    Object.defineProperty(iframe!, "contentWindow", {
      configurable: true,
      value: fakeWin,
    });

    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          source: fakeWin,
          data: {
            jsonrpc: "2.0",
            id: 99,
            method: "tools/call",
            params: { name: "query", arguments: {} },
          },
        }),
      );
    });

    await waitFor(() => {
      expect(postMessage).toHaveBeenCalledWith(
        expect.objectContaining({
          jsonrpc: "2.0",
          id: 99,
          error: expect.objectContaining({ code: -32601 }),
        }),
        "*",
      );
    });
  });
});

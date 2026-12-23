/**
 * 会话详情页的模型 pill · CLI 自带模型段（规格 2026-10-26「agentre-server web 控制台」
 * 的「会话模型 pill」）。
 *
 * 共享 pill / 弹层与桌面端同一份；宿主这里接的是：
 *   - 列表经中继向**承载这条会话的机器**查询（listCLIModelsOn 在这里被桩掉，
 *     它自己的往返由 cli-models.test.ts 钉着）；
 *   - 切换经 setSessionCLIModel 写到承载机器，再写回发起端（两处写、全失败才回滚）；
 *   - 承载机是 agentred 且空闲时先 runtimeSetCLIModel 热切（-32010 = 没有在跑的 CLI，
 *     只落库；其它拒绝 = 切换没生效，不写）；
 *   - 一轮进行中选的只挂起，下一轮开始前 pill 写 `<当前> → <新>`；
 *   - 与供应商目标互斥；每一轮 runtime.run 带上会话当前的 CLI 选择。
 */
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import {
  ErrCodeNoActiveTurn,
  rpcMethods,
  SessionLifecycleRunning,
} from "@agentre-hub/agentre-wire";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ThemeProvider } from "@agentre-hub/agentre-ui";
import SessionDetailView from "@/components/session/SessionDetailView";
import { writeCLIModelToOrigin } from "@/components/session/sessionMirror";
import {
  useRelayChannel,
  type UseRelayChannelOptions,
} from "@/hooks/use-relay";
import i18n from "@/i18n";
import { api } from "@/lib/api";
import { listCLIModelsOn } from "@/lib/cliModels";
import { RelayError } from "@/lib/relayClient";
import { resetLiveTurns } from "@/lib/liveSessions";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("@/hooks/use-relay", () => ({ useRelayChannel: vi.fn() }));
vi.mock("@/components/session/sessionMirror", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("@/components/session/sessionMirror")>();
  return { ...actual, writeCLIModelToOrigin: vi.fn(async () => {}) };
});
vi.mock("@/lib/cliModels", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/cliModels")>();
  return { ...actual, listCLIModelsOn: vi.fn() };
});

const mockedApi = vi.mocked(api);
const mockUseRelay = vi.mocked(useRelayChannel);
const mockWriteOrigin = vi.mocked(writeCLIModelToOrigin);
const mockListCLIModels = vi.mocked(listCLIModelsOn);

let capturedOpts: UseRelayChannelOptions = {};

const fakeClient = {
  request: vi.fn(),
  attach: vi.fn(async () => ({})),
  catchUp: vi.fn(async () => {}),
  setCursor: vi.fn(),
  getCursor: vi.fn(() => 0),
  close: vi.fn(),
};

const CLI_CATALOG = {
  models: [
    { value: "sonnet", label: "CLI Sonnet", modelId: "claude-sonnet-4-6" },
    { value: "opus", label: "CLI Opus", modelId: "claude-opus-4-7" },
  ],
  effectiveValue: "sonnet",
  effectiveModelId: "claude-sonnet-4-6",
};

interface Scenario {
  carrierKind?: "agentred" | "desktop";
  origin?: string;
  /** 后端绑定的供应商；空 = CLI 登录态。 */
  backendProvider?: string;
  defaultModel?: string;
  cliModelMode?: string;
  cliModel?: string;
  running?: boolean;
  setSessionCLIModel?: () => unknown;
  runtimeSetCLIModel?: () => unknown;
  /** 账号侧读不出这条后端在承载机上的 CLI 路径覆盖。 */
  overlaysFail?: boolean;
  /** 账号镜像那一行与承载机实况不一致时（镜像还没跟上）单独给镜像的 CLI 选择。 */
  mirror?: { cliModelMode?: string; cliModel?: string };
}

function wire(s: Scenario = {}) {
  const deviceRow = {
    id: 1,
    name: "书房小主机",
    kind: s.carrierKind ?? "agentred",
    fingerprint: "fp-1",
    last_seen_at: 1754000000000,
    status: 1,
    online: true,
  };
  mockedApi.mockImplementation(async (path) => {
    if (path === "/v1/devices") return { devices: [deviceRow] };
    // 账号镜像那一行：承载机不在线时落库的 CLI 选择从这里读。
    if (path === "/v1/agent-sessions?conversation_id=42")
      return {
        items: [
          {
            conversation_id: "42",
            peer_fingerprint: s.origin ?? "",
            device_fingerprint: "fp-1",
            agent_sync_id: "ag-1",
            backend_type: "claudecode",
            cli_model_mode: (s.mirror ?? s).cliModelMode ?? "",
            cli_model: (s.mirror ?? s).cliModel ?? "",
          },
        ],
      };
    if (path.startsWith("/v1/agent-sessions/transcript"))
      return { frames: [], cursor: 0, has_more: false };
    if (path === "/v1/workspace/agents")
      return {
        agents: [
          {
            sync_id: "ag-1",
            name: "Claude",
            engine: {
              sync_id: "backend-1",
              name: "Claude work",
              runtime: "claudecode",
            },
            engine_follows: true,
          },
        ],
      };
    if (path === "/v1/engine/profiles")
      return {
        profiles: [
          {
            sync_id: "backend-1",
            type: "claudecode",
            env_json: "{}",
            device_fingerprint: "fp-1",
            provider_key: s.backendProvider ?? "",
            model_key: s.backendProvider ? "haiku" : "",
            reasoning_effort: "",
            config: {
              defaultPermissionMode: "default",
              defaultModel: s.defaultModel ?? "sonnet",
            },
          },
        ],
      };
    // CLI 路径是「设备 × 运行时」的覆盖（设置 › 设备），不再挂在后端上。
    if (path === "/v1/engine/device-cli-paths") {
      if (s.overlaysFail) throw new Error("overlays unavailable");
      return {
        cli_paths: [
          { runtime: "codex", fingerprint: "fp-1", cli_path: "/opt/codex" },
          { runtime: "claudecode", fingerprint: "fp-2", cli_path: "/x" },
          {
            runtime: "claudecode",
            fingerprint: "fp-1",
            cli_path: "/opt/claude",
          },
        ],
      };
    }
    if (path === "/v1/engine/providers")
      return {
        providers: [
          {
            provider_key: "anthropic",
            name: "Gateway",
            type: "anthropic",
            default_model_key: "haiku",
            enabled: true,
            models: [
              {
                model_key: "haiku",
                model_id: "claude-haiku-4-5",
                name: "Gateway Haiku",
                enabled: true,
              },
            ],
          },
        ],
      };
    throw new Error("unexpected: " + path);
  });
  fakeClient.request.mockImplementation(async (method) => {
    if (method === rpcMethods.sessionList)
      return {
        sessions: [
          {
            conversationId: "42",
            title: "重构登录页",
            agentSyncId: "ag-1",
            cwd: "/home/agent/proj",
            backendType: "claudecode",
            lifecycleState: s.running ? SessionLifecycleRunning : "idle",
            latestSeq: 2,
            peerFingerprint: s.origin,
            providerKey: "",
            modelKey: "",
            cliModelMode: s.cliModelMode ?? "",
            cliModel: s.cliModel ?? "",
          },
        ],
      };
    if (method === rpcMethods.sessionPendingWaiters)
      return { toolPermissions: [], askUserQuestions: [] };
    if (method === rpcMethods.runtimeCapabilities)
      return { capabilities: [], permissionMode: { allowedModes: [] } };
    if (method === rpcMethods.setSessionCLIModel)
      return s.setSessionCLIModel ? s.setSessionCLIModel() : {};
    if (method === rpcMethods.runtimeSetCLIModel)
      return s.runtimeSetCLIModel ? s.runtimeSetCLIModel() : {};
    if (method === rpcMethods.setModelTarget) return {};
    if (method === rpcMethods.runtimeRun) return {};
    throw new Error("unexpected: " + String(method?.name ?? method));
  });
}

function renderPage() {
  mockUseRelay.mockImplementation((_fp, opts) => {
    capturedOpts = opts ?? {};
    return {
      client: fakeClient as never,
      relayState: "connected",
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
        </Routes>
      </ThemeProvider>
    </MemoryRouter>,
  );
}

const pill = () => screen.getByRole("button", { name: /Provider and model/ });

/** 等到 CLI 目录落地（脸上出现解析出来的展示名）。 */
async function awaitFace(text: string) {
  await waitFor(() => expect(pill().textContent).toContain(text), {
    timeout: 3_000,
  });
}

async function pickOption(name: RegExp) {
  fireEvent.click(pill());
  const matches = await screen.findAllByRole("option", { name });
  expect(matches, `弹层里 ${String(name)} 不止一项`).toHaveLength(1);
  fireEvent.click(matches[0]);
}

function calls(method: unknown) {
  return fakeClient.request.mock.calls.filter(([m]) => m === method);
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

async function sendInComposer(text: string) {
  await waitFor(() => composerEditable());
  await waitFor(() =>
    expect(composerEditable().getAttribute("contenteditable")).toBe("true"),
  );
  composerEditable().editor?.commands.setContent(`<p>${text}</p>`);
  fireEvent.keyDown(composerEditable(), { key: "Enter" });
  // 发出后输入框要到下一帧才收回焦点。不等它落下就打开模型弹层，焦点一走弹层就关，
  // 已经找到的那一项点下去什么都不会发生。
  await waitFor(() => expect(document.activeElement).toBe(composerEditable()));
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mockedApi.mockReset();
  mockUseRelay.mockReset();
  capturedOpts = {};
  mockWriteOrigin.mockReset();
  mockWriteOrigin.mockResolvedValue(undefined);
  mockListCLIModels.mockReset();
  mockListCLIModels.mockResolvedValue(CLI_CATALOG);
  fakeClient.request.mockReset();
  fakeClient.attach.mockClear();
  fakeClient.catchUp.mockClear();
  fakeClient.catchUp.mockImplementation(async () => {});
  fakeClient.getCursor.mockReturnValue(0);
  resetLiveTurns();
  localStorage.clear();
});

describe("会话模型 pill · CLI 自带模型的脸", () => {
  it("Given 会话从没在 CLI 段选过 When 打开 Then 脸写「跟随 Agent 绑定 · <后端默认模型>」并带品牌标识，目录问的是承载机", async () => {
    wire({ defaultModel: "sonnet" });
    renderPage();

    await awaitFace("Follow agent binding · CLI Sonnet");
    expect(pill().querySelector("[data-brand]")).not.toBeNull();
    expect(mockListCLIModels).toHaveBeenCalledWith(
      "fp-1",
      expect.objectContaining({ sync_id: "backend-1", type: "claudecode" }),
      { refresh: false },
      "/opt/claude",
    );
  });

  it("Given 承载机实况固定了 opus、账号镜像还没跟上 When 打开 Then 脸按实况写 opus", async () => {
    wire({ cliModelMode: "fixed", cliModel: "opus", mirror: {} });
    renderPage();

    await awaitFace("CLI Opus");
    expect(pill().textContent).not.toContain("Follow agent binding");
  });

  it("Given 承载机实况已回到跟随、账号镜像还停在固定 opus When 打开 Then 脸写跟随 Agent 绑定", async () => {
    wire({ mirror: { cliModelMode: "fixed", cliModel: "opus" } });
    renderPage();

    await awaitFace("Follow agent binding · CLI Sonnet");
  });

  it("Given 会话固定了 CLI 模型 When 打开 Then 脸就写那个模型、不写跟随", async () => {
    wire({ cliModelMode: "fixed", cliModel: "opus" });
    renderPage();

    await awaitFace("CLI Opus");
    expect(pill().textContent).not.toContain("Follow agent binding");
    expect(screen.queryByTestId("provider-pill-dynamic-icon")).toBeNull();
  });

  it("Given 会话跟随 CLI 默认且上一轮报了模型 When 打开 Then 脸写解析到的模型并带 ↻", async () => {
    wire({ cliModelMode: "cli-default" });
    fakeClient.catchUp.mockImplementation(async () => {
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "text_delta", text: "上一轮" },
        seq: 1,
      });
      capturedOpts.onRunResultDone?.({
        conversationId: "42",
        seq: 2,
        model: "claude-opus-4-7",
      } as never);
    });
    renderPage();

    await awaitFace("CLI Opus");
    expect(screen.getByTestId("provider-pill-dynamic-icon")).toBeTruthy();
  });

  // 规格「模型选择的三态与解析」：跟随 Agent 绑定时本轮模型 = 后端设置的默认模型。
  // 后端绑了值，下一轮就以它启动 / 热切过去；上一轮报的是那时的选择跑出来的历史。
  it("Given 跟随 Agent 绑定（后端绑 sonnet）、上一轮报的还是 opus When 打开 Then 脸写「跟随 Agent 绑定 · CLI Sonnet」", async () => {
    wire({ defaultModel: "sonnet" });
    fakeClient.catchUp.mockImplementation(async () => {
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "text_delta", text: "上一轮" },
        seq: 1,
      });
      capturedOpts.onRunResultDone?.({
        conversationId: "42",
        seq: 2,
        model: "claude-opus-4-7",
      } as never);
    });
    renderPage();

    await screen.findByText("上一轮");
    await awaitFace("Follow agent binding · CLI Sonnet");
    expect(pill().textContent).not.toContain("CLI Opus");
  });

  // 硬不变量 3：上一轮跑完之后转录里又落了一条切换 notice，上一轮报的模型就是切换
  // 之前那个选择的——刷新之后不得拿它当跟随 CLI 默认此刻的模型（页内由 hideActual
  // 管，刷新后只剩转录这一条证据）。
  it("Given 跟随 CLI 默认、上一轮报 opus 之后转录里有一条切到跟随 CLI 默认的 notice When 打开 Then 脸写 CLI 生效配置里的模型", async () => {
    wire({ cliModelMode: "cli-default" });
    fakeClient.catchUp.mockImplementation(async () => {
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "text_delta", text: "上一轮" },
        seq: 1,
      });
      capturedOpts.onRunResultDone?.({
        conversationId: "42",
        seq: 2,
        model: "claude-opus-4-7",
      } as never);
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: {
          kind: "unrecognized_block",
          blockType: "notice",
          data: {
            level: "info",
            text: JSON.stringify({
              kind: "cli_model",
              cliModelMode: "cli-default",
            }),
          },
        },
        seq: 3,
      });
    });
    renderPage();

    await screen.findByText("上一轮");
    await awaitFace("CLI Sonnet");
    expect(pill().textContent).not.toContain("CLI Opus");
    expect(screen.getByTestId("provider-pill-dynamic-icon")).toBeTruthy();
  });

  // 路径覆盖读不出来时不能当作「没配」：那样问到的是承载机 PATH 上随便哪一个 CLI，
  // 列出来的未必是这条后端真正会跑的那一个（桌面端 ListCLIModels 同样把这一步的错误
  // 原样交回）。
  it("Given 读不出承载机上的 CLI 路径覆盖 When 打开弹层 Then 不按空路径去问目录，弹层如实写读取失败", async () => {
    wire({ overlaysFail: true });
    renderPage();

    await waitFor(() => expect(pill()).toBeTruthy());
    fireEvent.click(pill());
    expect(await screen.findByText(/overlays unavailable/)).toBeTruthy();
    expect(mockListCLIModels).not.toHaveBeenCalled();
  });

  it("Given 后端绑了 Agentre 供应商 When 打开弹层 Then 没有 CLI 段、也不去问 CLI 目录", async () => {
    wire({ backendProvider: "anthropic" });
    renderPage();

    await awaitFace("Gateway Haiku");
    fireEvent.click(pill());
    await screen.findAllByRole("option", { name: /Gateway Haiku/ });
    expect(screen.queryByRole("option", { name: /CLI Opus/ })).toBeNull();
    expect(mockListCLIModels).not.toHaveBeenCalled();
  });
});

describe("会话模型 pill · 切换写到哪", () => {
  it("Given 桌面端承载、发起端是另一台 When 选一个 CLI 模型 Then 承载机与发起端各写一次 setSessionCLIModel，不热切", async () => {
    wire({ carrierKind: "desktop", origin: "fp-origin" });
    renderPage();
    await awaitFace("CLI Sonnet");

    await pickOption(/CLI Opus/);

    await awaitFace("CLI Opus");
    expect(calls(rpcMethods.setSessionCLIModel)[0]?.[1]).toMatchObject({
      conversationId: "42",
      peerFingerprint: "fp-origin",
      mode: "fixed",
      value: "opus",
    });
    expect(mockWriteOrigin).toHaveBeenCalledWith("fp-origin", {
      conversationId: "42",
      mode: "fixed",
      value: "opus",
    });
    expect(calls(rpcMethods.runtimeSetCLIModel)).toHaveLength(0);
  });

  it("Given 只写成一台 When 选 Then 选择留着并如实说另一台没跟上", async () => {
    wire({ carrierKind: "desktop", origin: "fp-origin" });
    mockWriteOrigin.mockRejectedValueOnce(new Error("origin offline"));
    renderPage();
    await awaitFace("CLI Sonnet");

    await pickOption(/CLI Opus/);

    await awaitFace("CLI Opus");
    expect(
      (await screen.findByTestId("composer-model-note")).textContent,
    ).toContain("has not caught up");
  });

  it("Given 两台都写不进去 When 选 Then 脸不变，弹层底部说切换没生效", async () => {
    wire({
      carrierKind: "desktop",
      origin: "fp-origin",
      setSessionCLIModel: () => {
        throw new Error("carrier says no");
      },
    });
    mockWriteOrigin.mockRejectedValueOnce(new Error("origin offline"));
    renderPage();
    await awaitFace("CLI Sonnet");

    await pickOption(/CLI Opus/);

    expect(await screen.findByText(/Switch did not take effect/)).toBeTruthy();
    // 机器原文只在默认折叠的「详情」里。
    expect(screen.getByText(/carrier says no/).closest("details")?.open).toBe(
      false,
    );
    expect(pill().textContent).toContain("Follow agent binding · CLI Sonnet");
  });

  it("Given agentred 承载且空闲 When 选 Then 先 runtimeSetCLIModel 热切再落库", async () => {
    wire({ carrierKind: "agentred" });
    renderPage();
    await awaitFace("CLI Sonnet");

    await pickOption(/CLI Opus/);

    await awaitFace("CLI Opus");
    const order = fakeClient.request.mock.calls
      .map(([m]) => m)
      .filter(
        (m) =>
          m === rpcMethods.runtimeSetCLIModel ||
          m === rpcMethods.setSessionCLIModel,
      );
    expect(order).toEqual([
      rpcMethods.runtimeSetCLIModel,
      rpcMethods.setSessionCLIModel,
    ]);
    expect(calls(rpcMethods.runtimeSetCLIModel)[0]?.[1]).toMatchObject({
      conversationId: "42",
      value: "opus",
    });
  });

  it("Given agentred 上没有在跑的 CLI（-32010）When 选 Then 只落库", async () => {
    wire({
      carrierKind: "agentred",
      runtimeSetCLIModel: () => {
        throw new RelayError(ErrCodeNoActiveTurn, "no active turn");
      },
    });
    renderPage();
    await awaitFace("CLI Sonnet");

    await pickOption(/CLI Opus/);

    await awaitFace("CLI Opus");
    expect(calls(rpcMethods.setSessionCLIModel)).toHaveLength(1);
    expect(screen.queryByText(/Switch did not take effect/)).toBeNull();
  });

  it("Given agentred 的 CLI 拒绝了这个模型 When 选 Then 不写任何一台，弹层底部说没生效、原文在详情里", async () => {
    wire({
      carrierKind: "agentred",
      origin: "fp-origin",
      runtimeSetCLIModel: () => {
        throw new RelayError(-32000, "model opus not found");
      },
    });
    renderPage();
    await awaitFace("CLI Sonnet");

    await pickOption(/CLI Opus/);

    expect(await screen.findByText(/Switch did not take effect/)).toBeTruthy();
    expect(
      screen.getByText(/model opus not found/).closest("details")?.open,
    ).toBe(false);
    expect(calls(rpcMethods.setSessionCLIModel)).toHaveLength(0);
    expect(mockWriteOrigin).not.toHaveBeenCalled();
    expect(pill().textContent).toContain("Follow agent binding · CLI Sonnet");
  });

  it("Given 一轮正在跑 When 选 Then 只落库不热切，脸写「当前 → 新」", async () => {
    wire({ carrierKind: "agentred", running: true });
    fakeClient.catchUp.mockImplementation(async () => {
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "text_delta", text: "上一轮" },
        seq: 1,
      });
      capturedOpts.onRunResultDone?.({
        conversationId: "42",
        seq: 2,
        model: "claude-sonnet-4-6",
      } as never);
    });
    renderPage();
    await awaitFace("CLI Sonnet");
    await waitFor(() =>
      expect(screen.getByTestId("session-detail-stop")).toBeTruthy(),
    );

    await pickOption(/CLI Opus/);

    await awaitFace("CLI Sonnet → CLI Opus");
    expect(calls(rpcMethods.setSessionCLIModel)).toHaveLength(1);
    expect(calls(rpcMethods.runtimeSetCLIModel)).toHaveLength(0);
  });

  // 规格硬不变量 3：脸写的是 CLI 实际在用 / 下一轮实际会用的那个。web 手里那份「上一轮
  // 报的模型」是历史，不是 CLI 此刻的模型：固定了别的模型之后刷新页面，它不得顶掉选择。
  it("Given 空闲时换成固定 sonnet、上一轮报的还是 opus When 刷新页面 Then 脸写 sonnet", async () => {
    wire({ carrierKind: "desktop", cliModelMode: "fixed", cliModel: "sonnet" });
    fakeClient.catchUp.mockImplementation(async () => {
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "text_delta", text: "上一轮" },
        seq: 1,
      });
      capturedOpts.onRunResultDone?.({
        conversationId: "42",
        seq: 2,
        model: "claude-opus-4-7",
      } as never);
    });
    renderPage();

    await screen.findByText("上一轮");
    await awaitFace("CLI Sonnet");
    expect(pill().textContent).not.toContain("CLI Opus");
  });

  it("Given 刷新时一轮已在跑、本页没选过 When 打开 Then 脸写落库的固定模型，不是挂起态", async () => {
    wire({
      carrierKind: "agentred",
      running: true,
      cliModelMode: "fixed",
      cliModel: "opus",
    });
    fakeClient.catchUp.mockImplementation(async () => {
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "text_delta", text: "上一轮" },
        seq: 1,
      });
      capturedOpts.onRunResultDone?.({
        conversationId: "42",
        seq: 2,
        model: "claude-sonnet-4-6",
      } as never);
    });
    renderPage();
    await screen.findByText("上一轮");
    await waitFor(() =>
      expect(screen.getByTestId("session-detail-stop")).toBeTruthy(),
    );

    await awaitFace("CLI Opus");
    expect(pill().textContent).not.toContain("→");
  });

  // 挂起脸的「当前」那一半 = 正在跑的这一轮开跑时生效的那个选择，不是更早一轮报的模型。
  it("Given 空闲时从 sonnet 换成 opus 并开了下一轮 When 这一轮里再选 sonnet Then 脸写「CLI Opus → CLI Sonnet」", async () => {
    wire({
      carrierKind: "agentred",
      cliModelMode: "fixed",
      cliModel: "sonnet",
    });
    fakeClient.catchUp.mockImplementation(async () => {
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "text_delta", text: "上一轮" },
        seq: 1,
      });
      capturedOpts.onRunResultDone?.({
        conversationId: "42",
        seq: 2,
        model: "claude-sonnet-4-6",
      } as never);
    });
    renderPage();
    await screen.findByText("上一轮");
    await awaitFace("CLI Sonnet");

    await pickOption(/CLI Opus/);
    await awaitFace("CLI Opus");
    await sendInComposer("用 opus 跑这一轮");
    await waitFor(() =>
      expect(screen.getByTestId("session-detail-stop")).toBeTruthy(),
    );

    await pickOption(/^CLI Sonnet/);

    await awaitFace("CLI Opus → CLI Sonnet");
  });

  // 「当前」那一半与挂起之前脸上写的是同一个：跟随 CLI 默认时脸认上一轮报的模型，
  // 挂起那一刻不得换成 CLI 生效配置里的另一个（这一轮没换过选择，上一轮报的仍作数）。
  it("Given 跟随 CLI 默认、上一轮报 opus（生效配置写 sonnet）且一轮在跑 When 选固定 sonnet Then 脸写「CLI Opus → CLI Sonnet」", async () => {
    wire({ carrierKind: "agentred", cliModelMode: "cli-default" });
    fakeClient.catchUp.mockImplementation(async () => {
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "text_delta", text: "上一轮" },
        seq: 1,
      });
      capturedOpts.onRunResultDone?.({
        conversationId: "42",
        seq: 2,
        model: "claude-opus-4-7",
      } as never);
    });
    renderPage();
    await screen.findByText("上一轮");
    await awaitFace("CLI Opus");
    await sendInComposer("还是按 CLI 默认跑");
    await waitFor(() =>
      expect(screen.getByTestId("session-detail-stop")).toBeTruthy(),
    );

    await pickOption(/^CLI Sonnet/);

    await awaitFace("CLI Opus → CLI Sonnet");
  });

  // 选的时候还空闲、落库应答回来之前一轮开跑了：这一轮带着旧选择出发，
  // 新选择只能从下一轮起生效——脸得写挂起，不能说这一轮已经在用新的。
  it("Given 空闲时选 opus、落库应答之前一轮开跑了 When 应答回来 Then 脸写「CLI Sonnet → CLI Opus」", async () => {
    let resolveWrite: (v: unknown) => void = () => {};
    wire({
      carrierKind: "desktop",
      cliModelMode: "fixed",
      cliModel: "sonnet",
      setSessionCLIModel: () =>
        new Promise((resolve) => {
          resolveWrite = resolve;
        }),
    });
    renderPage();
    await awaitFace("CLI Sonnet");

    await pickOption(/CLI Opus/);
    await waitFor(() =>
      expect(calls(rpcMethods.setSessionCLIModel)).toHaveLength(1),
    );
    await sendInComposer("选择还没落下就开跑");
    await waitFor(() =>
      expect(screen.getByTestId("session-detail-stop")).toBeTruthy(),
    );
    await act(async () => resolveWrite({}));

    await awaitFace("CLI Sonnet → CLI Opus");
  });

  it("Given 选择没变 When 再点同一项 Then 什么都不写", async () => {
    wire({ carrierKind: "agentred", cliModelMode: "fixed", cliModel: "opus" });
    renderPage();
    await awaitFace("CLI Opus");

    await pickOption(/CLI Opus/);
    await act(async () => {});

    expect(calls(rpcMethods.setSessionCLIModel)).toHaveLength(0);
    expect(calls(rpcMethods.runtimeSetCLIModel)).toHaveLength(0);
  });
});

describe("会话模型 pill · 与供应商目标互斥、随下一轮过线", () => {
  it("Given 会话固定了 CLI 模型 When 选一个 Agentre 供应商模型 Then CLI 选择清掉，下一轮不再带它", async () => {
    wire({ carrierKind: "agentred", cliModelMode: "fixed", cliModel: "opus" });
    renderPage();
    await awaitFace("CLI Opus");

    await pickOption(/^Gateway Haiku/);

    await awaitFace("Gateway Haiku");
    await sendInComposer("下一轮");
    await waitFor(() => expect(calls(rpcMethods.runtimeRun)).toHaveLength(1));
    const run = calls(rpcMethods.runtimeRun)[0]?.[1] as Record<string, unknown>;
    expect(run).toMatchObject({
      llmProviderKey: "anthropic",
      llmModelKey: "haiku",
    });
    expect(run.cliModelMode ?? "").toBe("");
    expect(run.cliModel ?? "").toBe("");
  });

  it("Given 会话固定了 CLI 模型 When 选回跟随 Agent 绑定 Then 写的是清空的 CLI 选择、不碰供应商目标，下一轮不再带它", async () => {
    wire({ carrierKind: "desktop", cliModelMode: "fixed", cliModel: "opus" });
    renderPage();
    await awaitFace("CLI Opus");

    await pickOption(/Follow agent binding/);

    await awaitFace("Follow agent binding · CLI Sonnet");
    expect(calls(rpcMethods.setSessionCLIModel)[0]?.[1]).toMatchObject({
      conversationId: "42",
      mode: "",
      value: "",
    });
    expect(calls(rpcMethods.setModelTarget)).toHaveLength(0);
    await sendInComposer("回到跟随");
    await waitFor(() => expect(calls(rpcMethods.runtimeRun)).toHaveLength(1));
    const run = calls(rpcMethods.runtimeRun)[0]?.[1] as Record<string, unknown>;
    expect(run.cliModelMode ?? "").toBe("");
  });

  it("Given 选了一个 CLI 模型 When 发下一条 Then runtime.run 带着这次的选择", async () => {
    wire({ carrierKind: "agentred" });
    renderPage();
    await awaitFace("CLI Sonnet");

    await pickOption(/CLI Opus/);
    await awaitFace("CLI Opus");
    await sendInComposer("用新模型");

    await waitFor(() => expect(calls(rpcMethods.runtimeRun)).toHaveLength(1));
    expect(calls(rpcMethods.runtimeRun)[0]?.[1]).toMatchObject({
      cliModelMode: "fixed",
      cliModel: "opus",
    });
  });

  it("Given 会话落库的是跟随 CLI 默认 When 发一条 Then runtime.run 带着它", async () => {
    wire({ carrierKind: "agentred", cliModelMode: "cli-default" });
    renderPage();
    await sendInComposer("照旧");

    await waitFor(() => expect(calls(rpcMethods.runtimeRun)).toHaveLength(1));
    expect(calls(rpcMethods.runtimeRun)[0]?.[1]).toMatchObject({
      cliModelMode: "cli-default",
    });
  });
});

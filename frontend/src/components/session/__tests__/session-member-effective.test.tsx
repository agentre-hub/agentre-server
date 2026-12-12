/**
 * 已有会话的「跟随 Agent」要和新会话、agentred 的这一轮同一口径（规格 2026-12-10 决策 3）：
 * `/v1/workspace/agents` 带成员这一层之后实际跑的模型与力度（effective_model /
 * effective_reasoning_effort），详情页的模型胶囊、力度控件、CLI 跟随值与流式中的型号标签
 * 都按它显示；会话自己设过的值照旧最优先。服务端没带这两个键时退回引擎配置自身的值。
 */
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { rpcMethods } from "@agentre-hub/agentre-wire";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ThemeProvider } from "@agentre-hub/agentre-ui";
import SessionDetailView from "@/components/session/SessionDetailView";
import {
  useRelayChannel,
  type UseRelayChannelOptions,
} from "@/hooks/use-relay";
import i18n from "@/i18n";
import { api } from "@/lib/api";
import { listCLIModelsOn } from "@/lib/cliModels";
import { resetLiveTurns } from "@/lib/liveSessions";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("@/hooks/use-relay", () => ({ useRelayChannel: vi.fn() }));
vi.mock("@/lib/cliModels", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/cliModels")>();
  return { ...actual, listCLIModelsOn: vi.fn() };
});

const mockedApi = vi.mocked(api);
const mockUseRelay = vi.mocked(useRelayChannel);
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
  /** 引擎配置绑的供应商；空 = CLI 登录态。 */
  profileProvider?: string;
  profileModel?: string;
  profileEffort?: string;
  /** 服务端给的成员生效值；不给 = 老服务端没有这两个键。 */
  effectiveModel?: {
    provider_key?: string;
    model_key?: string;
    cli_model?: string;
  };
  effectiveEffort?: string;
  /** 会话行上钉的值（会话覆盖）。 */
  session?: { providerKey?: string; modelKey?: string };
}

function wire(s: Scenario) {
  mockedApi.mockImplementation(async (path) => {
    if (path === "/v1/devices")
      return {
        devices: [
          {
            id: 1,
            name: "书房小主机",
            kind: "agentred",
            fingerprint: "fp-1",
            last_seen_at: 1754000000000,
            status: 1,
            online: true,
          },
        ],
      };
    if (path === "/v1/agent-sessions?conversation_id=42")
      return {
        items: [
          {
            conversation_id: "42",
            device_fingerprint: "fp-1",
            agent_sync_id: "ag-1",
            backend_type: "claudecode",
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
            engine_follows: false,
            ...(s.effectiveModel ? { effective_model: s.effectiveModel } : {}),
            ...(s.effectiveEffort
              ? { effective_reasoning_effort: s.effectiveEffort }
              : {}),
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
            provider_key: s.profileProvider ?? "",
            model_key: s.profileModel ?? "",
            reasoning_effort: s.profileEffort ?? "",
            config: {
              defaultPermissionMode: "default",
              defaultModel: "sonnet",
            },
          },
        ],
      };
    if (path === "/v1/engine/device-cli-paths") return { cli_paths: [] };
    if (path === "/v1/engine/providers")
      return {
        providers: [
          {
            provider_key: "anthropic",
            name: "Gateway",
            type: "anthropic",
            default_model_key: "flash",
            enabled: true,
            models: [
              {
                model_key: "flash",
                model_id: "glm-5.3-flash",
                name: "GLM Flash",
                enabled: true,
              },
              {
                model_key: "big",
                model_id: "glm-5.3",
                name: "GLM Big",
                enabled: true,
              },
              {
                model_key: "mine",
                model_id: "glm-mine",
                name: "GLM Mine",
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
            lifecycleState: "idle",
            latestSeq: 2,
            providerKey: s.session?.providerKey ?? "",
            modelKey: s.session?.modelKey ?? "",
            cliModelMode: "",
            cliModel: "",
          },
        ],
      };
    if (method === rpcMethods.sessionPendingWaiters)
      return { toolPermissions: [], askUserQuestions: [] };
    if (method === rpcMethods.runtimeCapabilities)
      return {
        capabilities: [{ name: "reasoning_effort", enabled: true }],
        permissionMode: { allowedModes: [] },
      };
    if (method === rpcMethods.setSessionReasoningEffort) return {};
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
const effort = () => screen.getByTestId("composer-reasoning-effort");

async function expectFace(get: () => HTMLElement, has: string, not?: string) {
  await waitFor(() => expect(get().textContent).toContain(has), {
    timeout: 3_000,
  });
  if (not) expect(get().textContent).not.toContain(not);
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mockedApi.mockReset();
  mockUseRelay.mockReset();
  capturedOpts = {};
  mockListCLIModels.mockReset();
  mockListCLIModels.mockResolvedValue(CLI_CATALOG);
  fakeClient.request.mockReset();
  fakeClient.catchUp.mockReset();
  fakeClient.catchUp.mockImplementation(async () => {});
  fakeClient.getCursor.mockReturnValue(0);
  resetLiveTurns();
  localStorage.clear();
});

const BOUND = {
  profileProvider: "anthropic",
  profileModel: "flash",
  profileEffort: "medium",
};

describe("已有会话的跟随值 · 成员生效值", () => {
  it("Given 成员覆盖了模型与力度 When 会话没自己设 Then 模型胶囊与力度控件跟随成员生效值", async () => {
    wire({
      ...BOUND,
      effectiveModel: { provider_key: "anthropic", model_key: "big" },
      effectiveEffort: "low",
    });
    renderPage();

    await expectFace(pill, "GLM Big", "GLM Flash");
    await expectFace(effort, "low", "medium");
  });

  it("Given 成员没有覆盖 When 打开 Then 生效值就是引擎配置的值，与以前一致", async () => {
    wire({
      ...BOUND,
      effectiveModel: { provider_key: "anthropic", model_key: "flash" },
      effectiveEffort: "medium",
    });
    renderPage();

    await expectFace(pill, "GLM Flash");
    await expectFace(effort, "medium");
  });

  it("Given 服务端没带生效值（老服务端） When 打开 Then 退回引擎配置自身的值", async () => {
    wire({ ...BOUND });
    renderPage();

    await expectFace(pill, "GLM Flash");
    await expectFace(effort, "medium");
  });

  it("Given 成员覆盖了 CLI 模型 When 会话走 CLI 登录 Then 跟随值是成员覆盖的 CLI 模型", async () => {
    wire({ effectiveModel: { cli_model: "opus" } });
    renderPage();

    await expectFace(pill, "Follow agent binding · CLI Opus", "CLI Sonnet");
  });

  it("Given 会话自己钉了模型与力度 When 成员也有覆盖 Then 会话的值最优先", async () => {
    wire({
      ...BOUND,
      effectiveModel: { provider_key: "anthropic", model_key: "big" },
      effectiveEffort: "low",
      session: { providerKey: "anthropic", modelKey: "mine" },
    });
    renderPage();

    await expectFace(pill, "GLM Mine", "GLM Big");
    // 会话行上的力度走用户在页面里选（summary 的 protobuf 转换不带这一格）：选了就压过成员的 low。
    await expectFace(effort, "low");
    fireEvent.click(effort());
    fireEvent.click(await screen.findByRole("option", { name: "high" }));
    await expectFace(effort, "high", "low");
  });

  it("Given 一轮正在流式输出 When 终态帧还没到 Then 型号标签退到成员生效的模型 ID，不是引擎配置的", async () => {
    wire({
      ...BOUND,
      effectiveModel: { provider_key: "anthropic", model_key: "big" },
      effectiveEffort: "low",
    });
    fakeClient.catchUp.mockImplementation(async () => {
      capturedOpts.onEvent?.({
        conversationId: "42",
        event: { kind: "text_delta", text: "在写了" },
        seq: 1,
      });
    });
    renderPage();

    const meta = await screen.findByRole("button", {
      name: "Token usage details",
    });
    await waitFor(() => expect(meta.textContent).toContain("glm-5.3"));
    expect(meta.textContent).not.toContain("glm-5.3-flash");
  });
});

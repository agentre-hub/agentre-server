import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ThemeProvider } from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";

import { DraftSession } from "@/components/session/newconv/DraftSession";
import type { NewConvAgent } from "@/components/session/newconv/types";
import { useRelayChannel } from "@/hooks/use-relay";
import i18n from "@/i18n";
import { api } from "@/lib/api";
import { deviceCLIPath, listCLIModelsOn } from "@/lib/cliModels";
import {
  dispatchNewConversation,
  fetchDispatchPlan,
  type DispatchPlan,
} from "@/lib/dispatch";
import { ensureRelayTicket } from "@/lib/relayTicket";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("@/lib/dispatch", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/dispatch")>();
  return {
    ...actual,
    fetchDispatchPlan: vi.fn(),
    dispatchNewConversation: vi.fn(),
  };
});
vi.mock("@/lib/relayTicket", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/relayTicket")>();
  return { ...actual, ensureRelayTicket: vi.fn() };
});
vi.mock("@/lib/cliModels", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/cliModels")>();
  return {
    ...actual,
    deviceCLIPath: vi.fn(),
    listCLIModelsOn: vi.fn(),
  };
});
vi.mock("@/hooks/use-relay", () => ({ useRelayChannel: vi.fn() }));
vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn(() => ({ stop: () => {} })) };
});

const mockedApi = vi.mocked(api);
const mockFetchPlan = vi.mocked(fetchDispatchPlan);
const mockDispatch = vi.mocked(dispatchNewConversation);
const mockEnsureRelayTicket = vi.mocked(ensureRelayTicket);
const mockUseRelay = vi.mocked(useRelayChannel);
const mockDeviceCLIPath = vi.mocked(deviceCLIPath);
const mockListCLIModelsOn = vi.mocked(listCLIModelsOn);

const AGENT: NewConvAgent = {
  sync_id: "agent-1",
  name: "Alice",
  avatar_color: "agent-1",
  project_sync_ids: [],
  runnable: true,
  engine: { sync_id: "ep-prov", name: "标准", runtime: "claudecode" },
  engine_follows: false,
};

const ENTRY = {};

function draftOf(agent: NewConvAgent) {
  return (
    <DraftSession
      agents={[agent]}
      agentsStatus={{ state: "ready" }}
      projects={[]}
      projectsStatus={{ state: "ready" }}
      entry={ENTRY}
      onStarted={vi.fn()}
    />
  );
}

/** 模型与力度收在「模型与权限」里。 */
async function openOptions() {
  await waitFor(() =>
    expect(document.activeElement?.className).toContain("ProseMirror"),
  );
  fireEvent.click(await screen.findByRole("button", { name: /^模型与权限/ }));
}

function setupRelay() {
  const request = vi.fn((method: unknown) => {
    if (method === rpcMethods.runtimeCapabilities) {
      return Promise.resolve({
        permissionMode: { allowedModes: [], defaultMode: "" },
        capabilities: [{ name: "reasoning_effort", enabled: true }],
      });
    }
    return Promise.resolve({});
  });
  mockUseRelay.mockReturnValue({
    client: { request } as never,
    relayState: "connected",
  } as never);
}

function mockCatalogApis() {
  mockedApi.mockImplementation((path: string) => {
    if (path === "/v1/engine/providers") {
      return Promise.resolve({
        providers: [
          {
            provider_key: "prov-1",
            name: "Anthropic",
            type: "anthropic",
            default_model_key: "mk-sonnet",
            enabled: true,
            models: [
              {
                model_key: "mk-sonnet",
                model_id: "claude-sonnet-4-5",
                name: "Sonnet 4.5",
                enabled: true,
              },
              {
                model_key: "mk-opus",
                model_id: "claude-opus-4-5",
                name: "Opus 4.5",
                enabled: true,
              },
            ],
          },
        ],
      });
    }
    if (path === "/v1/engine/profiles") {
      return Promise.resolve({
        profiles: [
          {
            sync_id: "ep-prov",
            name: "标准",
            type: "claudecode",
            provider_key: "prov-1",
            model_key: "mk-sonnet",
            reasoning_effort: "medium",
          },
          {
            sync_id: "ep-cli",
            name: "本机 Claude",
            type: "claudecode",
            provider_key: "",
            model_key: "",
            config: { defaultModel: "claude-sonnet-4-5" },
            reasoning_effort: "medium",
          },
        ],
      });
    }
    return Promise.resolve({});
  });
}

function makePlan(overrides: Partial<DispatchPlan>): DispatchPlan {
  return {
    agent_sync_id: "agent-1",
    found: true,
    chosen_by: "account_order",
    engine: { sync_id: "ep-prov", name: "标准", runtime: "claudecode" },
    devices: [
      {
        device_id: 1,
        device_fingerprint: "fp-1",
        device_name: "Mac mini",
        kind: "agentred",
        eligible: true,
        chosen: true,
        reason: {
          code: "",
          last_seen: 0,
          runtime: "",
          labels: [],
          project: "",
          provider: "",
          engine: "",
        },
      },
    ],
    chosen: {
      device_fingerprint: "fp-1",
      device_id: 1,
      device_name: "Mac mini",
      kind: "agentred",
      engine_sync_id: "ep-prov",
      runtime: "claudecode",
    },
    projects: [],
    ...overrides,
  };
}

async function typeAndSend(text: string) {
  let editable:
    | (HTMLElement & {
        editor?: { commands: { setContent: (html: string) => void } };
      })
    | null = null;
  await waitFor(() => {
    editable = document.querySelector<
      HTMLElement & {
        editor?: { commands: { setContent: (html: string) => void } };
      }
    >('[data-testid="session-detail-composer"] .ProseMirror');
    expect(editable?.editor).toBeTruthy();
  });
  editable!.editor!.commands.setContent(`<p>${text}</p>`);
  const send = screen.getByTestId("session-detail-send");
  await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
  fireEvent.click(send);
}

describe("DraftSession: 新会话跟随成员覆盖值（规格 2026-12-10）", () => {
  beforeEach(async () => {
    vi.clearAllMocks();
    await i18n.changeLanguage("zh-CN");
    setupRelay();
    mockCatalogApis();
    mockEnsureRelayTicket.mockResolvedValue({
      peerFingerprint: "browser-1",
    } as never);
    mockDispatch.mockResolvedValue({
      conversationId: "conv-1",
      deviceId: 1,
      deviceFingerprint: "fp-1",
      title: "hello",
      userText: "hello",
      peerFingerprint: "browser-1",
      modelPinned: true,
      reasoningEffortPinned: true,
      savedToAccount: true,
    });
    mockDeviceCLIPath.mockResolvedValue("");
    mockListCLIModelsOn.mockResolvedValue({
      models: [
        {
          value: "claude-opus-4-7",
          label: "Claude Opus 4.7",
          modelId: "claude-opus-4-7",
        },
        {
          value: "claude-sonnet-4-5",
          label: "Claude Sonnet 4.5",
          modelId: "claude-sonnet-4-5",
        },
      ],
      effectiveValue: "claude-sonnet-4-5",
      effectiveModelId: "claude-sonnet-4-5",
    });
  });

  it("供应商来源覆盖 + 力度覆盖：模型胶囊与力度「默认」显示成员值；保持跟随时首轮不发会话覆盖", async () => {
    mockFetchPlan.mockResolvedValue(
      makePlan({
        effective_model: { provider_key: "prov-1", model_key: "mk-opus" },
        effective_reasoning_effort: "xhigh",
      }),
    );

    render(
      <ThemeProvider>
        <MemoryRouter>{draftOf(AGENT)}</MemoryRouter>
      </ThemeProvider>,
    );

    await openOptions();
    // 模型胶囊显示成员覆盖后的 Opus 4.5（而非引擎配置的 Sonnet 4.5）
    await waitFor(() => {
      expect(screen.getByTestId("composer-model-target").textContent).toContain(
        "Opus 4.5",
      );
    });

    // 力度控件显示成员覆盖后的 xhigh（而非引擎配置的 medium）
    const effortBtn = await screen.findByTestId("composer-reasoning-effort");
    expect(effortBtn.textContent).toContain("xhigh");
    fireEvent.click(effortBtn);
    const defaultOption = await screen.findByRole("option", { name: /默认/ });
    expect(defaultOption.textContent).toContain("跟随 Agent");
    expect(defaultOption.textContent).toContain("xhigh");
    // 关闭弹层
    fireEvent.keyDown(document.body, { key: "Escape" });

    // 保持跟随直接发送首轮：不把成员覆盖当作会话覆盖发出
    await typeAndSend("hello");

    await waitFor(() => {
      expect(mockDispatch).toHaveBeenCalledTimes(1);
    });
    const call = mockDispatch.mock.calls[0][0];
    expect(call.modelTarget).toEqual({ providerKey: "", modelKey: "" });
    expect(call.cliModel).toBeUndefined();
    expect(call.reasoningEffort).toBe("");
  });

  it("CLI 来源覆盖：模型胶囊跟随显示成员覆盖的 CLI 模型；保持跟随时首轮 cliModel 为空", async () => {
    mockFetchPlan.mockResolvedValue(
      makePlan({
        engine: {
          sync_id: "ep-cli",
          name: "本机 Claude",
          runtime: "claudecode",
        },
        chosen: {
          device_fingerprint: "fp-1",
          device_id: 1,
          device_name: "Mac mini",
          kind: "agentred",
          engine_sync_id: "ep-cli",
          runtime: "claudecode",
        },
        effective_model: { cli_model: "claude-opus-4-7" },
        effective_reasoning_effort: "medium",
      }),
    );

    render(
      <ThemeProvider>
        <MemoryRouter>
          {draftOf({
            ...AGENT,
            engine: {
              sync_id: "ep-cli",
              name: "本机 Claude",
              runtime: "claudecode",
            },
          })}
        </MemoryRouter>
      </ThemeProvider>,
    );

    await openOptions();
    await waitFor(() => {
      expect(screen.getByTestId("composer-model-target").textContent).toContain(
        "Claude Opus 4.7",
      );
    });
    expect(
      (await screen.findByTestId("composer-reasoning-effort")).textContent,
    ).toContain("medium");

    await typeAndSend("hello cli");

    await waitFor(() => {
      expect(mockDispatch).toHaveBeenCalledTimes(1);
    });
    const call = mockDispatch.mock.calls[0][0];
    expect(call.modelTarget).toEqual({ providerKey: "", modelKey: "" });
    expect(call.cliModel).toEqual({ mode: "", value: "" });
    expect(call.reasoningEffort).toBe("");
  });
});

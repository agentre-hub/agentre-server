/**
 * 会话用量条的上限（agentre spec「上下文长度」）：后端实测 → 供应商模型里填的 →
 * 模型资料（由 server 按模型名查）→ 不显示。
 */
import { rpcMethods, type AnyRpcMethod } from "@agentre-hub/agentre-wire";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import { act, render, renderHook, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import SessionDetailView from "@/components/session/SessionDetailView";
import {
  resolveContextWindow,
  sessionContextReport,
} from "@/components/session/sessionModel";
import {
  useRelayChannel,
  type UseRelayChannelOptions,
} from "@/hooks/use-relay";
import i18n from "@/i18n";
import { api } from "@/lib/api";
import {
  ContextWindowRefreshMs,
  toPickerCatalog,
  useEngineCatalog,
} from "@/lib/engineCatalog";
import { createBrowserEngineSettingsPorts } from "@/lib/enginePorts";
import { resetLiveTurns } from "@/lib/liveSessions";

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

const ev = (event: Record<string, unknown>, seq?: number) => ({
  conversationId: "42",
  sessionId: 0,
  createtime: 0,
  event: event as never,
  seq,
});

const providers = (models: Record<string, unknown>[]) => [
  {
    provider_key: "p",
    name: "P",
    type: "anthropic",
    default_model_key: "a",
    enabled: true,
    models: models as never,
  },
];

describe("sessionContextReport", () => {
  it("实测值 > 0 记下；tokens:0 带模型时作废实测并记下在跑的模型", () => {
    expect(
      sessionContextReport([
        ev({ kind: "context_window_updated", tokens: 200000 }),
        ev({ kind: "context_window_updated", tokens: 0, model: "m2" }),
      ]),
    ).toEqual({ window: 0, model: "m2" });
  });

  it("tokens:0 不带模型什么也没说", () => {
    expect(
      sessionContextReport([
        ev({ kind: "context_window_updated", tokens: 200000 }),
        ev({ kind: "context_window_updated", tokens: 0 }),
      ]),
    ).toEqual({ window: 200000, model: "" });
  });

  it("自动换模型：记账里主线那条是在跑的模型，子代理的不算", () => {
    expect(
      sessionContextReport([
        ev({ kind: "done", model: "old" }),
        ev({ kind: "usage_recorded", model: "new" }),
        ev({ kind: "usage_recorded", model: "sub", subagent: true }),
      ]).model,
    ).toBe("new");
  });

  it("Claude Code 一轮收尾没报窗口：以前那些查表得来的数字作废", () => {
    const frames = [
      ev({ kind: "context_window_updated", tokens: 200000 }),
      ev({ kind: "done", model: "m" }),
      ev({ kind: "done", model: "m" }),
    ];
    expect(sessionContextReport(frames, true).window).toBe(0);
    expect(sessionContextReport(frames, false).window).toBe(200000);
  });
});

describe("resolveContextWindow 的取值顺序", () => {
  const catalog = toPickerCatalog(
    providers([
      {
        model_key: "a",
        model_id: "filled",
        name: "A",
        enabled: true,
        context_window: 1000,
        catalog_context_window: 9000,
      },
      {
        model_key: "b",
        model_id: "follow",
        name: "B",
        enabled: true,
        catalog_context_window: 600000,
      },
    ]),
  );
  const resolve = (
    used: string,
    runtimeWindow = 0,
    catalogWindows: Record<string, number> = {},
  ) =>
    resolveContextWindow({
      runtimeWindow,
      catalog,
      providerKey: "p",
      lastUsedModelId: used,
      pinnedModelId: "",
      catalogWindows,
    });

  it("实测 → 填的 → 资料 → 按模型名查 → 不知道", () => {
    expect(resolve("filled", 5)).toBe(5);
    expect(resolve("filled")).toBe(1000);
    expect(resolve("follow")).toBe(600000);
    expect(resolve("other", 0, { other: 42 })).toBe(42);
    expect(resolve("other")).toBe(0);
  });

  // 后端报的名字常带日期后缀，和供应商模型上写的对不上：用户填过的仍然优先于资料。
  it("在跑的名字不在供应商里时，会话用的那个模型上填的数字优先于模型资料", () => {
    expect(
      resolveContextWindow({
        runtimeWindow: 0,
        catalog,
        providerKey: "p",
        lastUsedModelId: "filled-20260901",
        pinnedModelId: "filled",
        catalogWindows: { "filled-20260901": 9000 },
      }),
    ).toBe(1000);
  });
});

describe("引擎端口的上下文长度", () => {
  beforeEach(() => mockedApi.mockReset());
  const ports = () =>
    createBrowserEngineSettingsPorts({
      unsupportedBackendReason: "",
    } as never);

  it("模型视图同时给出原样值与资料值", async () => {
    mockedApi.mockResolvedValue({
      providers: providers([
        {
          model_key: "a",
          model_id: "x",
          name: "A",
          enabled: true,
          catalog_context_window: 600000,
        },
      ]).map((p) => ({ ...p, masked_tail: "", reach: { mode: "any" } })),
    });
    const adapter = ports();
    const [provider] = await adapter.listProviders();
    const [model] = await adapter.listModels(provider.id);
    expect(model.contextWindow).toBe(0);
    expect(model.catalogContextWindow).toBe(600000);
  });

  it("lookupModel 只知道长度：known:false，长度由 server 查", async () => {
    mockedApi.mockResolvedValue({ context_windows: { "glm-5.4": 600000 } });
    await expect(ports().lookupModel!("glm-5.4")).resolves.toMatchObject({
      contextWindow: 600000,
      known: false,
    });
    expect(mockedApi).toHaveBeenCalledWith(
      "/v1/engine/context-windows?model=glm-5.4",
    );
  });
});

describe("资料改了以后不用刷新就看得到", () => {
  beforeEach(() => {
    mockedApi.mockReset();
    vi.useFakeTimers();
  });
  afterEach(() => vi.useRealTimers());

  it("开着的会话按周期重读引擎目录", async () => {
    let length = 100;
    mockedApi.mockImplementation(async (path) =>
      path === "/v1/engine/providers"
        ? {
            providers: providers([
              {
                model_key: "a",
                model_id: "x",
                name: "A",
                enabled: true,
                catalog_context_window: length,
              },
            ]),
          }
        : { profiles: [] },
    );
    const { result } = renderHook(() =>
      useEngineCatalog({ refreshMs: ContextWindowRefreshMs }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(result.current.catalog[0].models[0].contextWindow).toBe(100);
    length = 200;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ContextWindowRefreshMs);
    });
    expect(result.current.catalog[0].models[0].contextWindow).toBe(200);
  });
});

describe("会话详情的用量条", () => {
  let opts: UseRelayChannelOptions = {};
  const client = {
    request: vi.fn(async (method: AnyRpcMethod) => {
      if (method === rpcMethods.sessionList)
        return {
          sessions: [
            {
              conversationId: "42",
              title: "t",
              agentSyncId: "ag",
              cwd: "/w",
              backendType: "claudecode",
              lifecycleState: "running",
              latestSeq: 3,
            },
          ],
        };
      return { toolPermissions: [], askUserQuestions: [] };
    }),
    attach: vi.fn(async () => ({})),
    catchUp: vi.fn(async () => {
      opts.onEvent?.({
        conversationId: "42",
        event: { kind: "text_delta", text: "开场白" },
        seq: 1,
      });
      opts.onEvent?.({
        conversationId: "42",
        event: { kind: "usage", totalInputTokens: 41200 },
        seq: 2,
      });
    }),
    setCursor: vi.fn(),
    getCursor: vi.fn(() => 0),
    close: vi.fn(),
  };

  beforeEach(async () => {
    await i18n.changeLanguage("en");
    resetLiveTurns();
    mockedApi.mockReset();
    mockedApi.mockImplementation(async (path) => {
      if (path.startsWith("/v1/engine/context-windows"))
        return { context_windows: { "running-model": 412000 } };
      if (path === "/v1/engine/providers") return { providers: [] };
      if (path === "/v1/engine/profiles") return { profiles: [] };
      if (path === "/v1/devices") return { devices: [] };
      throw new Error("unexpected: " + path);
    });
    mockUseRelay.mockImplementation((_fp, o) => {
      opts = o ?? {};
      return {
        client: client as never,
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
      } as never;
    });
  });

  const meterLabel = async () =>
    (
      await screen.findByTestId("composer-context-meter", undefined, {
        timeout: 3_000,
      })
    ).getAttribute("aria-label");

  const open = async () => {
    render(
      <MemoryRouter>
        <ThemeProvider>
          <SessionDetailView deviceId={1} conversationId="42" form="embedded" />
        </ThemeProvider>
      </MemoryRouter>,
    );
    await screen.findByText("开场白");
  };

  it("轮中打开：按在跑的模型（记账帧）向 server 查长度", async () => {
    await open();
    act(() =>
      opts.onEvent?.({
        conversationId: "42",
        event: { kind: "usage_recorded", model: "running-model" },
        seq: 3,
      }),
    );
    expect(await meterLabel()).toBe("Context usage 41.2k / 412k, 10% used");
  });

  it("预览帧 tokens:0 带模型：按那个模型查", async () => {
    await open();
    act(() =>
      opts.onPreviewEvent?.({
        conversationId: "42",
        event: {
          kind: "context_window_updated",
          tokens: 0,
          model: "running-model",
        },
      }),
    );
    expect(await meterLabel()).toBe("Context usage 41.2k / 412k, 10% used");
  });
});

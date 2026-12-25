import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { rpcMethods } from "@agentre-hub/agentre-wire";
import { ThemeProvider } from "@agentre-hub/agentre-ui";

import App from "@/App";
import { api } from "@/lib/api";
import {
  AccountChannelDevicePresence,
  startAccountChannel,
} from "@/lib/accountChannel";
import { deviceRoster } from "@/lib/devices";
import { withRelayClient } from "@/lib/relayClientPool";
import { PLUGIN_OAUTH_CHANNEL_NAME } from "@/pages/pluginOAuthPending";
import i18n from "@/i18n";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return {
    ...actual,
    startAccountChannel: vi.fn(() => ({ stop: () => {} })),
  };
});

vi.mock("@/lib/relayClientPool", () => ({
  withRelayClient: vi.fn(),
}));

const mockedApi = vi.mocked(api);
const mockedWithRelayClient = vi.mocked(withRelayClient);

const signedInMe = {
  user_id: 1,
  email: "dev@agentre.dev",
  display_name: "Dev",
  avatar_url: "",
  github_login: "dev",
  csrf_token: "t",
};

const samplePlugins = [
  {
    sync_id: "plug-gh",
    version: 5,
    updated_at: 1700000000000,
    payload: {
      key: "github",
      name: "GitHub",
      version: "1.0.0",
      description: "GitHub tools",
      enabled: true,
      source: {
        type: "git",
        url: "https://github.com/agentre-hub/extensions",
        commit: "abc1234",
        path: "plugins/github",
        source_sync_id: "__official__",
      },
      manifest: {
        display_name: "GitHub",
        servers: [
          { name: "main", type: "http", url: "https://mcp.github.com" },
        ],
        config: [
          {
            key: "TOKEN",
            title: "Token",
            type: "string",
            secret: true,
            required: true,
          },
        ],
        permissions: ["network"],
      },
      config: {},
      placement: { mode: "session" },
      tool_modes: {},
      agent_sync_ids: [],
    },
  },
];

const sampleDevices = [
  {
    id: 1,
    name: "Mac Studio",
    display_name: "",
    kind: "agentred",
    platform: "darwin",
    version: "0.9.0",
    fingerprint: "fp-online",
    last_seen_at: 1700000000000,
    status: 1,
    online: true,
    is_this_device: false,
    protocol_mismatch: false,
    daemon_commit: "abc",
    daemon_build_known: true,
  },
  {
    id: 2,
    name: "Offline Mac",
    display_name: "",
    kind: "desktop",
    platform: "darwin",
    version: "0.9.0",
    fingerprint: "fp-offline",
    last_seen_at: 1700000000000,
    status: 1,
    online: false,
    is_this_device: false,
    protocol_mismatch: false,
    daemon_commit: "abc",
    daemon_build_known: true,
  },
];

let factsCalls = 0;

function mockConsoleBackend(
  options: { plugins?: typeof samplePlugins; factsState?: string } = {},
) {
  factsCalls = 0;
  const plugins = options.plugins ?? samplePlugins;
  mockedApi.mockImplementation(async (path: string) => {
    if (path === "/v1/auth/me") return signedInMe;
    if (path === "/v1/agent-sessions/attention-count")
      return { needs_attention: 0, unread: 0 };
    if (path === "/v1/devices") return { devices: sampleDevices };
    if (path === "/v1/devices/facts") {
      factsCalls++;
      return {
        devices: [
          {
            device_id: 1,
            fingerprint: "fp-online",
            name: "Mac Studio",
            kind: "agentred",
            reported: true,
            report: {
              plugins: [
                {
                  sync_id: "plug-gh",
                  key: "github",
                  version: "1.0.0",
                  state: options.factsState ?? "ready",
                  secrets_set: ["TOKEN"],
                  tools: [],
                },
                {
                  sync_id: "other-device-local-only",
                  key: "secret-local",
                  version: "0.1.0",
                  state: "ready",
                },
              ],
            },
          },
        ],
      };
    }
    if (path === "/v1/workspace/plugins") return { plugins };
    if (path === "/v1/workspace/plugin-sources") return { sources: [] };
    if (path === "/v1/workspace/org") return { departments: [], agents: [] };
    if (path === "/v1/market/official") {
      return {
        fetchedAt: 1700000000000,
        catalog: {
          fetched_at: 1700000000000,
          plugins: [
            {
              id: "linear",
              kind: "plugin",
              display_name: "Linear",
              description: "Track issues",
              version: "1.0.0",
              path: "plugins/linear",
              manifest: {
                display_name: "Linear",
                permissions: ["network"],
              },
            },
          ],
        },
      };
    }
    throw new Error(`unexpected api call: ${path}`);
  });
}

const originalMatchMedia = window.matchMedia;

function mockViewport(mobile: boolean) {
  window.matchMedia = ((query: string) => ({
    matches: mobile ? query.includes("max-width: 767px") : false,
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
}

function renderAt(path: string) {
  window.history.pushState({}, "", path);
  return render(<App />, { wrapper: ThemeProvider });
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mockedApi.mockReset();
  mockedWithRelayClient.mockReset();
  deviceRoster.invalidate();
  mockViewport(false);
});

afterEach(() => {
  window.matchMedia = originalMatchMedia;
});

describe("Console Plugins page (/plugins & /plugins/:pluginSyncId)", () => {
  it("renders PluginsView on /plugins, hides directory source in Add dialog, and hides other devices' local-only plugins", async () => {
    mockConsoleBackend();
    renderAt("/plugins");

    const ghBtn = await screen.findByRole("button", { name: /GitHub/i });
    expect(ghBtn).toBeTruthy();
    expect(screen.queryByText("secret-local")).toBeNull();

    // 侧栏包含 Plugins 入口
    const nav = screen.getByRole("navigation", { name: "Agentre Server" });
    expect(
      within(nav).getByRole("link", { name: "Plugins" }).getAttribute("href"),
    ).toBe("/plugins");

    // 打开「添加插件」弹窗，控制台隐藏「本地目录」来源
    fireEvent.click(screen.getByRole("button", { name: /Add plugin/i }));
    await screen.findByRole("dialog");
    expect(screen.queryByRole("tab", { name: /directory/i })).toBeNull();
    expect(screen.queryByText(/Local directory/i)).toBeNull();
  });

  it("deep-linking to /plugins/:pluginSyncId selects that plugin directly", async () => {
    mockConsoleBackend();
    renderAt("/plugins/plug-gh");

    expect(
      await screen.findByRole("heading", { level: 1, name: "GitHub" }),
    ).toBeTruthy();
    expect(screen.getByText("Mac Studio")).toBeTruthy();
    expect(screen.getByText("Offline Mac")).toBeTruthy();
  });

  it("deep-linking to an unknown /plugins/:pluginSyncId falls back to list with a clear message", async () => {
    mockConsoleBackend();
    renderAt("/plugins/does-not-exist");

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toMatch(/could not be found/i);
    await waitFor(() => expect(window.location.pathname).toBe("/plugins"));
    expect(screen.getByRole("button", { name: /GitHub/i })).toBeTruthy();
  });

  it("switches to MarketView and displays official catalog items", async () => {
    mockConsoleBackend();
    renderAt("/plugins");

    const marketBtn = await screen.findByRole("button", { name: /Market/i });
    fireEvent.click(marketBtn);

    expect(await screen.findByText("Linear")).toBeTruthy();
    expect(window.location.search).toContain("view=market");
  });

  it("reacts to OAuth callback completion broadcast by refreshing device states", async () => {
    mockConsoleBackend({ factsState: "needs_login" });
    renderAt("/plugins/plug-gh");

    await screen.findByRole("heading", { level: 1, name: "GitHub" });
    const initialCalls = factsCalls;

    const ch = new BroadcastChannel(PLUGIN_OAUTH_CHANNEL_NAME);
    act(() => {
      ch.postMessage({
        type: "completed",
        state: "oauth-st-1",
        status: "success",
      });
    });
    ch.close();

    await waitFor(() => expect(factsCalls).toBeGreaterThan(initialCalls));
  });

  it("mobile viewport reaches /plugins from More: the bottom menu marks More and the header offers a way back", async () => {
    mockViewport(true);
    mockConsoleBackend();
    renderAt("/plugins");

    await screen.findByRole("button", { name: /GitHub/i });
    const bar = screen.getByRole("navigation", { name: "Main navigation" });
    expect(
      within(bar)
        .getByRole("link", { name: "More" })
        .getAttribute("aria-current"),
    ).toBe("page");
    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    await waitFor(() => expect(window.location.pathname).toBe("/more"));
    const row = screen.getByRole("link", { name: "Plugins" });
    expect(row.getAttribute("href")).toBe("/plugins");
    fireEvent.click(row);
    await waitFor(() => expect(window.location.pathname).toBe("/plugins"));
  });

  it("mobile viewport hides AppShell topbar when viewing plugin detail and returns to list via back button", async () => {
    mockViewport(true);
    mockConsoleBackend();
    renderAt("/plugins/plug-gh");

    expect(
      await screen.findByRole("heading", { level: 1, name: "GitHub" }),
    ).toBeTruthy();
    expect(screen.queryByTestId("app-topbar")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    await waitFor(() => expect(window.location.pathname).toBe("/plugins"));
    expect(
      await screen.findByRole("navigation", { name: "Main navigation" }),
    ).toBeTruthy();
  });

  it("手机：详情的返回退回列表那一格，不再压一条；之后系统返回不会又回到详情", async () => {
    mockViewport(true);
    mockConsoleBackend();
    renderAt("/plugins");
    const entries = window.history.length;

    fireEvent.click(await screen.findByRole("button", { name: /GitHub/i }));
    await screen.findByRole("heading", { level: 1, name: "GitHub" });
    fireEvent.click(screen.getByRole("button", { name: "Back" }));

    await waitFor(() => expect(window.location.pathname).toBe("/plugins"));
    expect(window.history.length).toBe(entries + 1);
    expect((window.history.state as { idx?: number }).idx).toBe(0);
  });

  it("手机：市场里开着条目详情时，系统返回先回到市场列表，再返回才离开市场", async () => {
    mockViewport(true);
    mockConsoleBackend();
    renderAt("/plugins");
    fireEvent.click(await screen.findByRole("button", { name: /Market/i }));
    fireEvent.click(await screen.findByText("Linear"));
    await screen.findByRole("heading", { level: 1, name: "Linear" });
    // 市场是插件页里更深的一步，不带底部菜单。
    expect(
      screen.queryByRole("navigation", { name: "Main navigation" }),
    ).toBeNull();

    act(() => window.history.back());
    await waitFor(() =>
      expect(
        screen.queryByRole("heading", { level: 1, name: "Linear" }),
      ).toBeNull(),
    );
    expect(window.location.search).toContain("view=market");
    expect(await screen.findByText("Linear")).toBeTruthy();
    expect(
      screen.queryByRole("navigation", { name: "Main navigation" }),
    ).toBeNull();

    act(() => window.history.back());
    await waitFor(() => expect(window.location.search).toBe(""));
    expect(window.location.pathname).toBe("/plugins");
  });

  it("桌面：离开市场再回来，从市场列表开始，不停在上次看的条目上", async () => {
    mockConsoleBackend();
    renderAt("/plugins");
    fireEvent.click(await screen.findByRole("button", { name: /Market/i }));
    fireEvent.click(await screen.findByText("Linear"));
    await screen.findByRole("heading", { level: 1, name: "Linear" });

    fireEvent.click(screen.getByRole("button", { name: /GitHub/i }));
    await screen.findByRole("heading", { level: 1, name: "GitHub" });
    fireEvent.click(screen.getByRole("button", { name: /Market/i }));
    await screen.findByText("Linear");
    expect(
      screen.queryByRole("heading", { level: 1, name: "Linear" }),
    ).toBeNull();
  });

  it("triggers retry RPC on online device via relay", async () => {
    mockConsoleBackend({ factsState: "failed" });
    const relayReq = vi.fn().mockResolvedValue({
      plugin: { syncId: "plug-gh", key: "github", state: "ready", tools: [] },
    });
    mockedWithRelayClient.mockImplementation(async (_target, fn) =>
      fn({ request: relayReq } as never),
    );

    renderAt("/plugins/plug-gh");
    const retryBtn = await screen.findByRole("button", { name: "Retry" });
    fireEvent.click(retryBtn);

    await waitFor(() =>
      expect(relayReq).toHaveBeenCalledWith(
        rpcMethods.pluginRetry,
        { pluginSyncId: "plug-gh" },
        expect.objectContaining({ timeoutMs: expect.any(Number) }),
      ),
    );
  });

  it("J: coalesces bursts of account channel refreshes into at most one running plus one queued refresh", async () => {
    let onRefreshHandler: ((signalType: string | null) => void) | null = null;
    vi.mocked(startAccountChannel).mockImplementation((opts) => {
      onRefreshHandler = opts.onRefresh;
      return { stop: () => {} };
    });

    let pluginsCallCount = 0;
    const pendingPluginsResolvers: Array<(v: unknown) => void> = [];
    mockedApi.mockImplementation((path: string) => {
      if (path === "/v1/auth/me") return Promise.resolve(signedInMe);
      if (path === "/v1/agent-sessions/attention-count")
        return Promise.resolve({ needs_attention: 0, unread: 0 });
      if (path === "/v1/devices")
        return Promise.resolve({ devices: sampleDevices });
      if (path === "/v1/devices/facts") return Promise.resolve({ devices: [] });
      if (path === "/v1/workspace/plugin-sources")
        return Promise.resolve({ sources: [] });
      if (path === "/v1/workspace/org") return Promise.resolve({ agents: [] });
      if (path === "/v1/workspace/plugins") {
        pluginsCallCount++;
        if (pluginsCallCount === 1) {
          return Promise.resolve({ plugins: samplePlugins });
        }
        return new Promise((resolve) => {
          pendingPluginsResolvers.push(resolve);
        });
      }
      return Promise.reject(new Error(`unexpected: ${path}`));
    });

    renderAt("/plugins");
    await screen.findByRole("button", { name: /GitHub/i });
    expect(pluginsCallCount).toBe(1);
    expect(onRefreshHandler).not.toBeNull();

    // 在第 2 次刷新尚未返回时，模拟 5 帧独立的 device_presence 推送依次到达。
    for (let i = 0; i < 5; i++) {
      act(() => {
        onRefreshHandler?.(AccountChannelDevicePresence);
      });
    }

    await waitFor(() => expect(pendingPluginsResolvers).toHaveLength(1));
    // 运行中只应发出 1 次请求，其余 4 次合并成 1 次排队。
    expect(pluginsCallCount).toBe(2);

    // 第 2 次完成后，只再触发 1 次排队中的刷新（总共 3 次，而不是 6 次）。
    await act(async () => {
      pendingPluginsResolvers[0]({ plugins: samplePlugins });
    });
    await waitFor(() => expect(pendingPluginsResolvers).toHaveLength(2));
    expect(pluginsCallCount).toBe(3);

    await act(async () => {
      pendingPluginsResolvers[1]({ plugins: samplePlugins });
    });
    expect(pluginsCallCount).toBe(3);
  });
});

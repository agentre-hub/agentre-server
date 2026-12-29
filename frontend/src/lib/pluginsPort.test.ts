import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  encodeProgramAppId,
  type MarketCatalogItemView,
} from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";
import { toast } from "sonner";

import i18n from "@/i18n";
import { api, ApiError } from "@/lib/api";
import { PLUGIN_CODES } from "@/lib/errorCodes";
import {
  OFFICIAL_SOURCE_SYNC_ID,
  OFFICIAL_SOURCE_URL,
  PLUGIN_APP_INSTALL_TIMEOUT_MS,
  PLUGIN_CATALOG_TIMEOUT_MS,
  PLUGIN_DEVICE_ACTION_TIMEOUT_MS,
  PLUGIN_OAUTH_START_TIMEOUT_MS,
  PLUGIN_RETRY_TIMEOUT_MS,
  createConsolePluginsPort,
} from "@/lib/pluginsPort";
import {
  ERR_CODE_PLUGIN_NOT_FOUND,
  PluginPortError,
} from "@/lib/pluginRpcErrors";
import { RelayError } from "@/lib/relayClient";
import { withRelayClient } from "@/lib/relayClientPool";
import { machineTarget } from "@/lib/relayTarget";
import {
  PLUGIN_OAUTH_CALLBACK_PATH,
  PLUGIN_OAUTH_STORAGE_PREFIX,
} from "@/pages/pluginOAuthPending";
import { deviceRoster } from "@/lib/devices";
import { isRemovedAppEcho, markAppRemoved } from "@/lib/removedApps";

vi.mock("sonner", () => ({
  toast: {
    info: vi.fn(),
    success: vi.fn(),
    warning: vi.fn(),
    error: vi.fn(),
  },
}));

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

vi.mock("@/lib/relayClientPool", () => ({
  withRelayClient: vi.fn(),
}));

const mockedApi = vi.mocked(api);
const mockedWithRelayClient = vi.mocked(withRelayClient);

function makeDevice(overrides: Record<string, unknown> = {}) {
  return {
    id: 1,
    name: "mac-studio",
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
    daemon_commit: "abc1234",
    daemon_build_known: true,
    ...overrides,
  };
}

function makeSyncedPlugin(overrides: Record<string, unknown> = {}) {
  return {
    sync_id: "plug-gh",
    version: 10,
    updated_at: 1700000000000,
    payload: {
      key: "github",
      name: "GitHub",
      version: "1.0.0",
      description: "GitHub tools",
      enabled: true,
      source: {
        type: "git",
        url: OFFICIAL_SOURCE_URL,
        commit: "1111111",
        path: "plugins/github",
        source_sync_id: OFFICIAL_SOURCE_SYNC_ID,
      },
      manifest: {
        display_name: "GitHub",
        servers: [
          { name: "main", type: "http", url: "https://mcp.github.com" },
        ],
        config: [
          { key: "API_BASE", title: "API Base", type: "string", secret: false },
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
      config: { API_BASE: "https://api.github.com" },
      placement: { mode: "session" },
      tool_modes: { list_issues: "allow" },
      agent_sync_ids: ["ag-1"],
    },
    ...overrides,
  };
}

beforeEach(() => {
  mockedApi.mockReset();
  mockedWithRelayClient.mockReset();
  vi.mocked(toast.info).mockReset();
  vi.mocked(toast.success).mockReset();
  vi.mocked(toast.warning).mockReset();
  vi.mocked(toast.error).mockReset();
  deviceRoster.invalidate();
  sessionStorage.clear();
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("createConsolePluginsPort", () => {
  it("omits pickDirectory so local directory source is hidden in console", () => {
    const port = createConsolePluginsPort();
    expect(port.pickDirectory).toBeUndefined();
  });

  it("merges synced plugins with device facts, hides other devices' local-only plugins, and marks offline/needsUpgrade devices", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/workspace/plugins") {
        return { plugins: [makeSyncedPlugin()] };
      }
      if (path === "/v1/workspace/plugin-sources") {
        return { sources: [] };
      }
      if (path === "/v1/devices") {
        return {
          devices: [
            makeDevice({
              id: 1,
              name: "Online Box",
              fingerprint: "fp-online",
              online: true,
            }),
            makeDevice({
              id: 2,
              name: "Offline Box",
              fingerprint: "fp-offline",
              online: false,
            }),
            makeDevice({
              id: 3,
              name: "Old Box",
              fingerprint: "fp-old",
              online: true,
              protocol_mismatch: true,
            }),
            makeDevice({
              id: 4,
              name: "Browser",
              kind: "web",
              fingerprint: "fp-web",
              online: true,
            }),
          ],
        };
      }
      if (path === "/v1/devices/facts") {
        return {
          devices: [
            {
              device_id: 1,
              fingerprint: "fp-online",
              name: "Online Box",
              kind: "agentred",
              reported: true,
              report: {
                plugins: [
                  {
                    sync_id: "plug-gh",
                    key: "github",
                    version: "1.0.0",
                    state: "ready",
                    secrets_set: ["TOKEN"],
                    tools: [
                      {
                        name: "list_issues",
                        title: "List issues",
                        read_only: true,
                      },
                    ],
                  },
                  {
                    // 另一台设备上的仅本机插件：不在 /v1/workspace/plugins 里，绝不能出现。
                    sync_id: "local-only-99",
                    key: "local-secret-dev",
                    version: "0.1.0",
                    state: "ready",
                  },
                ],
              },
            },
            {
              device_id: 2,
              fingerprint: "fp-offline",
              name: "Offline Box",
              kind: "agentred",
              reported: true,
              report: {
                plugins: [
                  {
                    sync_id: "plug-gh",
                    key: "github",
                    state: "ready",
                  },
                ],
              },
            },
          ],
        };
      }
      throw new Error(`unexpected api call: ${path}`);
    });

    const port = createConsolePluginsPort();
    const list = await port.listPlugins();
    expect(list).toHaveLength(1);
    expect(list[0].syncId).toBe("plug-gh");
    expect(list[0].devices).toHaveLength(3);

    const online = list[0].devices.find((d) => d.fingerprint === "fp-online")!;
    expect(online.online).toBe(true);
    expect(online.state).toBe("ready");
    expect(online.secretsSet).toEqual(["TOKEN"]);
    expect(online.tools).toEqual([
      {
        name: "list_issues",
        title: "List issues",
        description: undefined,
        readOnly: true,
        hidden: undefined,
      },
    ]);

    const offline = list[0].devices.find(
      (d) => d.fingerprint === "fp-offline",
    )!;
    expect(offline.online).toBe(false);
    expect(offline.state).toBe("offline");

    const old = list[0].devices.find((d) => d.fingerprint === "fp-old")!;
    expect(old.needsUpgrade).toBe(true);
  });

  it("maps agent backend support correctly (claudecode/codex/piagent/acp supported; openclaw/hermes/builtin unsupported)", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/workspace/org") {
        return {
          departments: [],
          agents: [
            {
              sync_id: "ag-claude",
              name: "Claude",
              effective_engine: {
                sync_id: "ep-1",
                name: "Claude",
                runtime: "claudecode",
              },
            },
            {
              sync_id: "ag-agy",
              name: "Antigravity",
              effective_engine: {
                sync_id: "ep-agy",
                name: "Antigravity",
                runtime: "antigravity",
              },
            },
            {
              sync_id: "ag-openclaw",
              name: "Claw",
              effective_engine: {
                sync_id: "ep-2",
                name: "OpenClaw",
                runtime: "openclaw",
              },
            },
            {
              sync_id: "ag-default",
              name: "Default",
              effective_engine: { sync_id: "", name: "", runtime: "" },
            },
          ],
        };
      }
      throw new Error(`unexpected api call: ${path}`);
    });

    const port = createConsolePluginsPort();
    const agents = await port.listAgents();
    expect(agents.find((a) => a.syncId === "ag-claude")?.backendSupported).toBe(
      true,
    );
    expect(agents.find((a) => a.syncId === "ag-agy")?.backendSupported).toBe(
      true,
    );
    expect(
      agents.find((a) => a.syncId === "ag-openclaw")?.backendSupported,
    ).toBe(false);
    expect(
      agents.find((a) => a.syncId === "ag-default")?.backendSupported,
    ).toBe(true);
  });

  it("adds remote plugin without secret values in sync payload and distributes headers via PLUGIN_SET_SECRETS", async () => {
    let createdBody: Record<string, unknown> | null = null;
    const relayReq = vi
      .fn()
      .mockResolvedValue({ secretsSet: ["HEADER_AUTHORIZATION"] });
    mockedWithRelayClient.mockImplementation(async (_target, fn) =>
      fn({ request: relayReq } as never),
    );

    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/devices") {
        return {
          devices: [makeDevice({ fingerprint: "fp-online", online: true })],
        };
      }
      if (path === "/v1/devices/facts") {
        return { devices: [] };
      }
      if (path === "/v1/workspace/plugin-sources") {
        return { sources: [] };
      }
      if (path === "/v1/workspace/plugins" && init?.method === "POST") {
        createdBody = JSON.parse(String(init.body)) as Record<string, unknown>;
        return { sync_id: "plug-new", version: 33 };
      }
      if (path === "/v1/workspace/plugins") {
        return {
          plugins: [
            {
              sync_id: "plug-new",
              version: 33,
              updated_at: 1700000000000,
              payload: createdBody?.payload,
            },
          ],
        };
      }
      throw new Error(`unexpected api call: ${path}`);
    });

    const port = createConsolePluginsPort();
    const created = await port.addPlugin({
      type: "remote",
      name: "My Linear",
      url: "https://mcp.linear.app/sse",
      headers: { Authorization: "Bearer super-secret-token" },
    });

    expect(created.syncId).toBe("plug-new");
    expect(JSON.stringify(createdBody)).not.toContain("super-secret-token");
    expect(mockedWithRelayClient).toHaveBeenCalledWith(
      machineTarget("fp-online"),
      expect.any(Function),
    );
    expect(relayReq).toHaveBeenCalledWith(
      rpcMethods.pluginSetSecrets,
      expect.objectContaining({
        subject: { kind: "plugin", id: "plug-new" },
        values: { HEADER_AUTHORIZATION: "Bearer super-secret-token" },
      }),
      { timeoutMs: PLUGIN_DEVICE_ACTION_TIMEOUT_MS },
    );
  });

  it("rejects directory source in addPlugin and offline devices in device actions", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return {
          devices: [makeDevice({ fingerprint: "fp-offline", online: false })],
        };
      }
      throw new Error(`unexpected api call: ${path}`);
    });

    const port = createConsolePluginsPort();
    await expect(
      port.addPlugin({ type: "directory", path: "/tmp/local" }),
    ).rejects.toBeInstanceOf(PluginPortError);

    await expect(
      port.retryDevice("plug-gh", "fp-offline"),
    ).rejects.toMatchObject({ code: "device_offline" });
    await expect(
      port.setSecrets("plug-gh", {
        secrets: { TOKEN: "x" },
        deviceFingerprints: ["fp-offline"],
      }),
    ).rejects.toMatchObject({ code: "device_offline" });
    await expect(
      port.startOAuth("plug-gh", "fp-offline"),
    ).rejects.toMatchObject({ code: "device_offline" });
  });

  it("passes explicit timeoutMs for retry, log, OAuth start, catalog, and appInstall", async () => {
    const replaceSpy = vi.fn();
    const openSpy = vi.spyOn(window, "open").mockReturnValue({
      opener: window,
      closed: false,
      location: { replace: replaceSpy, href: "" },
      close: vi.fn(),
    } as unknown as Window);
    const relayReq = vi.fn().mockImplementation(async (method) => {
      if (method === rpcMethods.pluginRetry) {
        return {
          plugin: {
            syncId: "plug-gh",
            key: "github",
            state: "ready",
            secretsSet: ["TOKEN"],
            tools: [],
          },
        };
      }
      if (method === rpcMethods.pluginLog) {
        return { text: "connected ok" };
      }
      if (method === rpcMethods.pluginOAuthStart) {
        return {
          authorizeUrl: "https://auth.example.com/authorize?state=st-1",
          state: "st-1",
          expiresAt: BigInt(Date.now() + 600_000),
        };
      }
      if (method === rpcMethods.appInstall) {
        return { app: { id: "status-panel" } };
      }
      return {};
    });
    mockedWithRelayClient.mockImplementation(async (_target, fn) =>
      fn({ request: relayReq } as never),
    );
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return {
          devices: [makeDevice({ fingerprint: "fp-online", online: true })],
        };
      }
      throw new Error(`unexpected api call: ${path}`);
    });

    const port = createConsolePluginsPort();
    await port.retryDevice("plug-gh", "fp-online");
    expect(relayReq).toHaveBeenCalledWith(
      rpcMethods.pluginRetry,
      { pluginSyncId: "plug-gh" },
      { timeoutMs: PLUGIN_RETRY_TIMEOUT_MS },
    );

    const log = await port.getDeviceLog("plug-gh", "fp-online");
    expect(log).toBe("connected ok");
    expect(relayReq).toHaveBeenCalledWith(
      rpcMethods.pluginLog,
      { pluginSyncId: "plug-gh" },
      { timeoutMs: PLUGIN_DEVICE_ACTION_TIMEOUT_MS },
    );

    const oauth = await port.startOAuth("plug-gh", "fp-online");
    expect(oauth?.state).toBe("st-1");
    expect(relayReq).toHaveBeenCalledWith(
      rpcMethods.pluginOAuthStart,
      {
        pluginSyncId: "plug-gh",
        redirectUri: `${window.location.origin}${PLUGIN_OAUTH_CALLBACK_PATH}`,
      },
      { timeoutMs: PLUGIN_OAUTH_START_TIMEOUT_MS },
    );
    expect(
      sessionStorage.getItem(`${PLUGIN_OAUTH_STORAGE_PREFIX}st-1`),
    ).toContain("fp-online");
    expect(openSpy).toHaveBeenCalledWith("", "_blank");
    expect(replaceSpy).toHaveBeenCalledWith(
      "https://auth.example.com/authorize?state=st-1",
    );

    const statusPanelId = encodeProgramAppId("fp-online", "status-panel");
    markAppRemoved(statusPanelId);
    const appRes = await port.installFromMarket({
      deviceFingerprint: "fp-online",
      item: {
        id: "official:app:status-panel",
        kind: "app",
        key: "status-panel",
        name: "Status Panel",
        version: "1.0.0",
        description: "Monitor URLs",
        categories: ["dev"],
        sourceSyncId: OFFICIAL_SOURCE_SYNC_ID,
        sourceName: "Official",
        official: true,
        permissions: [],
        appKind: "program",
        sourceSpec: {
          type: "git",
          url: OFFICIAL_SOURCE_URL,
          path: "apps/status-panel",
        },
      },
    });
    expect(appRes).toEqual({ appId: statusPanelId });
    // 刚删过又装上：不再当成删除之前的旧话。
    expect(isRemovedAppEcho(statusPanelId, null)).toBe(false);
    expect(relayReq).toHaveBeenCalledWith(
      rpcMethods.appInstall,
      expect.objectContaining({
        source: expect.objectContaining({
          type: "git",
          url: OFFICIAL_SOURCE_URL,
          path: "apps/status-panel",
        }),
      }),
      { timeoutMs: PLUGIN_APP_INSTALL_TIMEOUT_MS },
    );

    port.dispose();
    openSpy.mockRestore();
  });

  it("lists installed apps through the given apps port, asking a single device when one is named", async () => {
    const apps = {
      listApps: vi.fn(async () => []),
      listAppsOn: vi.fn(async () => []),
    };
    const port = createConsolePluginsPort({ apps });
    await port.listInstalledApps!();
    expect(apps.listApps).toHaveBeenCalledTimes(1);
    await port.listInstalledApps!("fp-online");
    expect(apps.listAppsOn).toHaveBeenCalledWith("fp-online");
    expect(createConsolePluginsPort().listInstalledApps).toBeUndefined();
  });

  it("loads official catalog from server and custom source catalog via PLUGIN_CATALOG on an online device, resolving commit+manifest on git install", async () => {
    let createdPayload: Record<string, unknown> | null = null;
    const customCatalogJson = new TextEncoder().encode(
      JSON.stringify({
        commit: "deadbeef1234",
        fetched_at: 1700000005000,
        plugins: [
          {
            id: "acme-sql",
            kind: "plugin",
            display_name: "Acme SQL",
            description: "Query DB",
            version: "2.0.0",
            path: "plugins/acme-sql",
            manifest: {
              display_name: "Acme SQL",
              servers: [
                {
                  name: "main",
                  type: "stdio",
                  command: "node",
                  args: ["index.js"],
                },
              ],
              permissions: ["subprocess"],
            },
          },
        ],
      }),
    );

    const relayReq = vi.fn().mockResolvedValue({
      catalogJson: customCatalogJson,
      fetchedAt: BigInt(1700000005000),
      error: "",
    });
    mockedWithRelayClient.mockImplementation(async (_target, fn) =>
      fn({ request: relayReq } as never),
    );

    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/market/official") {
        return {
          fetchedAt: 1700000001000,
          catalog: {
            fetched_at: 1700000001000,
            plugins: [
              {
                id: "github",
                kind: "plugin",
                display_name: "GitHub",
                description: "GitHub tools",
                version: "1.1.0",
                path: "plugins/github",
                manifest: {
                  display_name: "GitHub",
                  servers: [
                    {
                      name: "main",
                      type: "http",
                      url: "https://mcp.github.com",
                    },
                  ],
                  permissions: ["network"],
                },
              },
            ],
            apps: [
              {
                id: "status-panel",
                kind: "app",
                name: "状态面板",
                version: "0.1.0",
                path: "status-panel",
                app_kind: "program",
                run: ["node", "server.mjs"],
                config: [
                  {
                    key: "REGION",
                    title: "区域",
                    type: "string",
                    required: true,
                  },
                  { key: "NOTE", title: "备注", type: "string" },
                ],
              },
            ],
          },
        };
      }
      if (path === "/v1/market/sources/src-acme?refresh=1") {
        return { fetchedAt: 0, error: "unreachable" };
      }
      if (path === "/v1/workspace/plugin-sources") {
        return {
          sources: [
            {
              sync_id: "src-acme",
              version: 4,
              updated_at: 1700000000000,
              payload: {
                name: "Acme",
                url: "https://github.com/acme/extensions",
                ref: "main",
              },
            },
          ],
        };
      }
      if (path === "/v1/workspace/plugins" && init?.method === "POST") {
        createdPayload = JSON.parse(String(init.body)) as Record<
          string,
          unknown
        >;
        return { sync_id: "plug-acme", version: 40 };
      }
      if (path === "/v1/workspace/plugins") {
        return { plugins: [] };
      }
      if (path === "/v1/devices") {
        return {
          devices: [makeDevice({ fingerprint: "fp-online", online: true })],
        };
      }
      throw new Error(`unexpected api call: ${path}`);
    });

    const port = createConsolePluginsPort();
    const cat = await port.getCatalog({ refresh: true });
    expect(cat.items.map((i) => i.key)).toEqual([
      "github",
      "status-panel",
      "acme-sql",
    ]);
    // 应用与插件一样会在设备上运行程序，安装确认要说得出命令与必填项。
    expect(cat.items[1]).toMatchObject({
      runsSummary: "node server.mjs",
      runsSubprocess: true,
      needsConfigSummary: "区域",
    });
    expect(relayReq).toHaveBeenCalledWith(
      rpcMethods.pluginCatalog,
      {
        url: "https://github.com/acme/extensions",
        ref: "main",
        refresh: true,
      },
      { timeoutMs: PLUGIN_CATALOG_TIMEOUT_MS },
    );

    const acmeItem = cat.items.find((i) => i.key === "acme-sql")!;
    const installRes = await port.installFromMarket({ item: acmeItem });
    expect(installRes).toEqual({ syncId: "plug-acme" });
    expect(createdPayload).toMatchObject({
      payload: expect.objectContaining({
        key: "acme-sql",
        source: expect.objectContaining({
          type: "git",
          commit: "deadbeef1234",
          path: "plugins/acme-sql",
          source_sync_id: "src-acme",
        }),
        manifest: expect.objectContaining({
          permissions: ["subprocess"],
        }),
      }),
    });
  });

  it("maps duplicate key API error to PluginPortError(duplicate_key) and reports unreachable custom source when all devices offline", async () => {
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/market/official") {
        return { fetchedAt: 1700000001000, catalog: { plugins: [] } };
      }
      if (path === "/v1/market/sources/src-acme") {
        return { fetchedAt: 0, error: "unreachable" };
      }
      if (path === "/v1/workspace/plugin-sources") {
        return {
          sources: [
            {
              sync_id: "src-acme",
              version: 1,
              updated_at: 1,
              payload: { name: "Acme", url: "https://github.com/acme/ext" },
            },
          ],
        };
      }
      if (path === "/v1/workspace/plugins" && init?.method === "POST") {
        throw new ApiError(PLUGIN_CODES.PluginKeyExists, "exists", 409);
      }
      if (path === "/v1/workspace/plugins") {
        return { plugins: [] };
      }
      if (path === "/v1/devices") {
        return {
          devices: [makeDevice({ fingerprint: "fp-off", online: false })],
        };
      }
      throw new Error(`unexpected api call: ${path}`);
    });

    const port = createConsolePluginsPort();
    const cat = await port.getCatalog();
    expect(cat.errorCode).toBe("catalog_fetch_failed");
    expect(cat.error).toBe(i18n.t("apps.market.sourceUnreachableOffline"));
    const sources = await port.listSources();
    expect(sources.find((s) => s.syncId === "src-acme")?.errorCode).toBe(
      "catalog_fetch_failed",
    );

    await expect(
      port.addPlugin({
        type: "remote",
        name: "GitHub",
        url: "https://mcp.github.com",
      }),
    ).rejects.toMatchObject({ code: "duplicate_key" });
  });

  // ── 回归测试 A：OAuth 同步开空白标签页 + 阻止弹窗时 toast action ──────────
  it("A: startOAuth opens blank tab synchronously before any await, clears opener, navigates on success, and closes on failure", async () => {
    const replaceSpy = vi.fn();
    const closeSpy = vi.fn();
    const fakePopup = {
      opener: window,
      closed: false,
      location: { replace: replaceSpy, href: "" },
      close: closeSpy,
    } as unknown as Window;
    const openSpy = vi.spyOn(window, "open").mockReturnValue(fakePopup);

    let resolveDevices!: (v: unknown) => void;
    mockedApi.mockImplementation((path: string) => {
      if (path === "/v1/devices") {
        return new Promise((resolve) => {
          resolveDevices = resolve;
        });
      }
      return Promise.reject(new Error(`unexpected: ${path}`));
    });
    const relayReq = vi.fn().mockResolvedValue({
      authorizeUrl: "https://oauth.example.com/authorize?state=st-sync",
      state: "st-sync",
      expiresAt: 1700000600000,
    });
    mockedWithRelayClient.mockImplementation(async (_t, fn) =>
      fn({ request: relayReq } as never),
    );

    const port = createConsolePluginsPort();
    const startPromise = port.startOAuth("plug-gh", "fp-online");

    // 必须在任何 await 完成前同步打开空白标签页并清空 opener。
    expect(openSpy).toHaveBeenCalledTimes(1);
    expect(openSpy).toHaveBeenCalledWith("", "_blank");
    expect(fakePopup.opener).toBeNull();

    resolveDevices({
      devices: [makeDevice({ fingerprint: "fp-online", online: true })],
    });
    await startPromise;
    expect(replaceSpy).toHaveBeenCalledWith(
      "https://oauth.example.com/authorize?state=st-sync",
    );
    expect(closeSpy).not.toHaveBeenCalled();

    // 失败时关闭空白标签页。
    closeSpy.mockReset();
    replaceSpy.mockReset();
    relayReq.mockRejectedValueOnce(new Error("boom"));
    await expect(port.startOAuth("plug-gh", "fp-online")).rejects.toThrow();
    expect(closeSpy).toHaveBeenCalledTimes(1);

    // 不安全协议 URL 时也必须关闭空白标签页且不跳转。
    closeSpy.mockReset();
    replaceSpy.mockReset();
    relayReq.mockResolvedValueOnce({
      authorizeUrl: "javascript:alert(1)",
      state: "st-bad",
      expiresAt: 1700000600000,
    });
    await port.startOAuth("plug-gh", "fp-online");
    expect(replaceSpy).not.toHaveBeenCalled();
    expect(closeSpy).toHaveBeenCalledTimes(1);
    port.dispose();
  });

  it("A: startOAuth shows a toast with an action button to open authorizeUrl when popup is blocked", async () => {
    const openSpy = vi.spyOn(window, "open").mockReturnValue(null);
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return {
          devices: [makeDevice({ fingerprint: "fp-online", online: true })],
        };
      }
      throw new Error(`unexpected: ${path}`);
    });
    const relayReq = vi.fn().mockResolvedValue({
      authorizeUrl: "https://oauth.example.com/authorize?state=st-blocked",
      state: "st-blocked",
      expiresAt: 1700000600000,
    });
    mockedWithRelayClient.mockImplementation(async (_t, fn) =>
      fn({ request: relayReq } as never),
    );

    const port = createConsolePluginsPort();
    await port.startOAuth("plug-gh", "fp-online");

    expect(toast.info).toHaveBeenCalledTimes(1);
    const [, opts] = vi.mocked(toast.info).mock.calls[0];
    const action = (opts as { action?: { label: string; onClick: () => void } })
      ?.action;
    expect(action).toBeDefined();
    expect(action?.label).toBeTruthy();

    openSpy.mockClear();
    action?.onClick();
    expect(openSpy).toHaveBeenCalledWith(
      "https://oauth.example.com/authorize?state=st-blocked",
      "_blank",
      "noopener,noreferrer",
    );
    port.dispose();
  });

  // ── 回归测试 B：添加插件后对 -32090 退避重试，超时后 toast 点名设备 ─────────
  it("B: addPlugin retries PLUGIN_SET_SECRETS on -32090 per device until synced, and warns naming devices that still fail after 15s", async () => {
    vi.useFakeTimers();
    const createdRow = makeSyncedPlugin({ sync_id: "plug-new" });
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/workspace/plugins" && init?.method === "POST") {
        return { sync_id: "plug-new", version: 1 };
      }
      if (path === "/v1/workspace/plugins") return { plugins: [createdRow] };
      if (path === "/v1/workspace/plugin-sources") return { sources: [] };
      if (path === "/v1/devices") {
        return {
          devices: [
            makeDevice({
              id: 1,
              name: "Mac Fast",
              fingerprint: "fp-fast",
              online: true,
            }),
            makeDevice({
              id: 2,
              name: "Linux Slow",
              fingerprint: "fp-slow",
              online: true,
            }),
          ],
        };
      }
      if (path === "/v1/devices/facts") {
        return { devices: [] };
      }
      throw new Error(`unexpected: ${path}`);
    });

    let fastAttempts = 0;
    let slowAttempts = 0;
    mockedWithRelayClient.mockImplementation(async (target, fn) => {
      const request = vi.fn().mockImplementation(async () => {
        if (target === machineTarget("fp-fast")) {
          fastAttempts++;
          if (fastAttempts < 3) {
            throw new RelayError(ERR_CODE_PLUGIN_NOT_FOUND, "not found");
          }
          return { secretsSet: ["HEADER_AUTHORIZATION"] };
        }
        slowAttempts++;
        throw new RelayError(ERR_CODE_PLUGIN_NOT_FOUND, "not found");
      });
      return fn({ request } as never);
    });

    const port = createConsolePluginsPort();
    const addPromise = port.addPlugin({
      type: "remote",
      name: "Linear",
      url: "https://mcp.linear.app",
      headers: { Authorization: "Bearer super-secret-value-xyz" },
    });

    await vi.advanceTimersByTimeAsync(20_000);
    const view = await addPromise;

    expect(fastAttempts).toBe(3);
    expect(slowAttempts).toBeGreaterThan(2);
    // 已成功的设备覆层包含 secretsSet
    expect(
      view.devices.find((d) => d.fingerprint === "fp-fast")?.secretsSet,
    ).toEqual(["HEADER_AUTHORIZATION"]);
    // 仍未收到密钥的设备通过 toast 点名，且绝不包含密钥值
    expect(toast.warning).toHaveBeenCalledTimes(1);
    const toastMsg = String(vi.mocked(toast.warning).mock.calls[0][0]);
    expect(toastMsg).toContain("Linux Slow");
    expect(toastMsg).not.toContain("Mac Fast");
    expect(toastMsg).not.toContain("super-secret-value-xyz");
  });

  // ── 回归测试 C：设备原因码映射 + missingCommand 提取（真机原文表驱动测试） ───
  it.each([
    {
      name: "Go exec.LookPath missing node in missing_runtime",
      state: "missing_runtime",
      reason: 'exec: "node": executable file not found in $PATH',
      wantCode: "missing_runtime",
      wantCmd: "node",
    },
    {
      name: "pluginhost command not found in missing_runtime",
      state: "missing_runtime",
      reason: "command not found: python3",
      wantCode: "missing_runtime",
      wantCmd: "python3",
    },
    {
      name: "pluginstore ErrMissingRuntime in failed",
      state: "failed",
      reason: "missing runtime: git",
      wantCode: "missing_runtime",
      wantCmd: "git",
    },
    {
      name: "supervise crash loop gave_up in failed",
      state: "failed",
      reason: "process exited (gave_up)",
      wantCode: "crash_loop",
      wantCmd: undefined,
    },
    {
      name: "pluginstore ErrChecksumMismatch in failed",
      state: "failed",
      reason: "archive sha256 mismatch: got deadbeef, want cafebabe",
      wantCode: "checksum_mismatch",
      wantCmd: undefined,
    },
    {
      name: "pluginstore ErrUnsafeArchive path traversal in failed",
      state: "failed",
      reason: 'archive contains unsafe entry: path escapes root: "../evil"',
      wantCode: "path_traversal",
      wantCmd: undefined,
    },
    {
      name: "pluginhost missing files/manifest in failed",
      state: "failed",
      reason: "plugin files and manifest are both missing",
      wantCode: "manifest_invalid",
      wantCmd: undefined,
    },
    {
      name: "plugin.json invalid in failed",
      state: "failed",
      reason: "invalid plugin.json: missing name",
      wantCode: "manifest_invalid",
      wantCmd: undefined,
    },
    {
      name: "pluginhost oauth denied in needs_login",
      state: "needs_login",
      reason: "oauth denied: access_denied",
      wantCode: "oauth_denied",
      wantCmd: undefined,
    },
    {
      name: "pluginhost oauth state expired in needs_login",
      state: "needs_login",
      reason: "oauth login state invalid or expired",
      wantCode: "oauth_timeout",
      wantCmd: undefined,
    },
    {
      name: "pluginhost starting in stopped",
      state: "stopped",
      reason: "starting",
      wantCode: "starting",
      wantCmd: undefined,
    },
  ])(
    "C: toPluginView maps $name to reasonCode=$wantCode missingCommand=$wantCmd",
    async ({ state, reason, wantCode, wantCmd }) => {
      mockedApi.mockImplementation(async (path: string) => {
        if (path === "/v1/workspace/plugins")
          return { plugins: [makeSyncedPlugin()] };
        if (path === "/v1/workspace/plugin-sources") return { sources: [] };
        if (path === "/v1/devices") {
          return {
            devices: [makeDevice({ fingerprint: "fp-online", online: true })],
          };
        }
        if (path === "/v1/devices/facts") {
          return {
            devices: [
              {
                device_id: 1,
                fingerprint: "fp-online",
                name: "mac-studio",
                kind: "agentred",
                reported: true,
                reported_at: 1700000005000,
                report: {
                  plugins: [
                    {
                      sync_id: "plug-gh",
                      key: "github",
                      state,
                      reason,
                    },
                  ],
                },
              },
            ],
          };
        }
        throw new Error(`unexpected: ${path}`);
      });

      const port = createConsolePluginsPort();
      const [plugin] = await port.listPlugins();
      expect(plugin.devices[0].reasonCode).toBe(wantCode);
      expect(plugin.devices[0].missingCommand).toBe(wantCmd);
    },
  );

  // ── 回归测试 D：/v1/devices/facts 失败时不伪造 stopped，保留上次已知状态 ───
  it("D: listPlugins rejects on first facts failure instead of fabricating stopped, and preserves last known facts on later failures", async () => {
    let failFacts = true;
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/workspace/plugins")
        return { plugins: [makeSyncedPlugin()] };
      if (path === "/v1/workspace/plugin-sources") return { sources: [] };
      if (path === "/v1/devices") {
        return {
          devices: [makeDevice({ fingerprint: "fp-online", online: true })],
        };
      }
      if (path === "/v1/devices/facts") {
        if (failFacts) throw new ApiError(50000, "facts unavailable", 503);
        return {
          devices: [
            {
              device_id: 1,
              fingerprint: "fp-online",
              name: "mac-studio",
              kind: "agentred",
              reported: true,
              reported_at: 1700000005000,
              report: {
                plugins: [
                  {
                    sync_id: "plug-gh",
                    key: "github",
                    state: "ready",
                  },
                ],
              },
            },
          ],
        };
      }
      throw new Error(`unexpected: ${path}`);
    });

    const port = createConsolePluginsPort();
    // 首次加载 facts 失败：不得返回假 stopped，应拒绝供页面展示重试。
    await expect(port.listPlugins()).rejects.toThrow();

    // 成功加载一次后，再次失败应保留上次已知的 ready 状态。
    failFacts = false;
    const [first] = await port.listPlugins();
    expect(first.devices[0].state).toBe("ready");

    failFacts = true;
    const [second] = await port.listPlugins();
    expect(second.devices[0].state).toBe("ready");
  });

  // ── 回归测试 E：31601 版本冲突时重载并按字段增量合并重试一次，二次冲突给专用提示 ─
  it("E: patchPlugin reloads and merges only user-changed keys/entries on 31601 without dropping concurrent writes, and reports second conflict", async () => {
    const basePayload = makeSyncedPlugin().payload;
    let serverRow: {
      sync_id: string;
      version: number;
      updated_at: number;
      payload: Omit<
        typeof basePayload,
        "config" | "tool_modes" | "agent_sync_ids"
      > & {
        config: Record<string, string>;
        tool_modes: Record<string, string>;
        agent_sync_ids: string[];
        link: {
          events: Record<string, boolean>;
          include_body: boolean;
          can: { reply: boolean; approve: boolean; create: boolean };
          create_agent_sync_ids: string[];
          default_agent_sync_id: string;
          people: Array<{
            external_id: string;
            name: string;
            bound_at: number;
          }>;
        };
      };
    } = {
      ...makeSyncedPlugin({ version: 10 }),
      payload: {
        ...basePayload,
        config: { API_BASE: "https://old.example.com", KEEP: "v1" },
        tool_modes: { list_issues: "ask", create_pr: "ask" },
        agent_sync_ids: ["ag-1", "ag-2"],
        link: {
          events: { "turn.ended": true, "session.failed": false },
          include_body: false,
          can: { reply: true, approve: false, create: false },
          create_agent_sync_ids: ["ag-1"],
          default_agent_sync_id: "ag-1",
          people: [],
        },
      },
    };

    const updateBodies: Array<Record<string, unknown>> = [];
    let conflictOnRetry = false;

    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/workspace/plugins") return { plugins: [serverRow] };
      if (path === "/v1/workspace/plugin-sources") return { sources: [] };
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      if (path === "/v1/workspace/plugins/update" && init?.method === "POST") {
        const body = JSON.parse(String(init.body)) as Record<string, unknown>;
        updateBodies.push(body);
        if (body.expected_version === 10) {
          // 期间其他端（如 agentred 保存 always allow）已把版本推到 11。
          serverRow = {
            ...serverRow,
            version: 11,
            payload: {
              ...serverRow.payload,
              config: {
                ...serverRow.payload.config,
                OTHER_KEY: "from-other-writer",
              },
              tool_modes: {
                ...serverRow.payload.tool_modes,
                create_pr: "allow",
                other_tool: "allow",
              },
              agent_sync_ids: ["ag-1", "ag-2", "ag-remote"],
              link: {
                ...serverRow.payload.link!,
                events: {
                  ...serverRow.payload.link!.events,
                  "session.failed": true,
                },
                can: { reply: true, approve: true, create: false },
                create_agent_sync_ids: ["ag-1", "ag-remote"],
              },
            },
          };
          throw new ApiError(
            PLUGIN_CODES.PluginVersionConflict,
            "version conflict",
            409,
          );
        }
        if (conflictOnRetry) {
          throw new ApiError(
            PLUGIN_CODES.PluginVersionConflict,
            "version conflict again",
            409,
          );
        }
        serverRow = { ...serverRow, version: 12 };
        return { sync_id: "plug-gh", version: 12 };
      }
      throw new Error(`unexpected: ${path}`);
    });

    const port = createConsolePluginsPort();
    await port.listPlugins();

    // 用户只修改了 list_issues、API_BASE、移除了 ag-2 并新增 ag-3、把 link.includeBody 改为 true。
    await port.patchPlugin("plug-gh", {
      toolModes: { list_issues: "allow", create_pr: "ask" },
      config: { API_BASE: "https://new.example.com", KEEP: "v1" },
      agentSyncIds: ["ag-1", "ag-3"],
      link: {
        events: { "turn.ended": true, "session.failed": false },
        includeBody: true,
        can: { reply: true, approve: false, create: false },
        createAgentSyncIds: ["ag-1", "ag-3"],
        defaultAgentSyncId: "ag-1",
        people: [],
      },
    });

    expect(updateBodies).toHaveLength(2);
    expect(updateBodies[0].expected_version).toBe(10);
    expect(updateBodies[1].expected_version).toBe(11);
    // 合并结果必须保留并发写入方的 create_pr="allow" / other_tool / OTHER_KEY / ag-remote / can.approve=true / session.failed=true
    expect(updateBodies[1].tool_modes).toEqual({
      list_issues: "allow",
      create_pr: "allow",
      other_tool: "allow",
    });
    expect(updateBodies[1].config).toEqual({
      API_BASE: "https://new.example.com",
      KEEP: "v1",
      OTHER_KEY: "from-other-writer",
    });
    expect(updateBodies[1].agent_sync_ids).toEqual([
      "ag-1",
      "ag-remote",
      "ag-3",
    ]);
    expect(updateBodies[1].link).toMatchObject({
      include_body: true,
      events: { "turn.ended": true, "session.failed": true },
      can: { reply: true, approve: true, create: false },
      create_agent_sync_ids: ["ag-1", "ag-remote", "ag-3"],
    });

    // 二次冲突必须报错并给出专用冲突提示（而非 unknown error）。
    serverRow = { ...serverRow, version: 10 };
    await port.listPlugins();
    conflictOnRetry = true;
    await expect(
      port.patchPlugin("plug-gh", { enabled: false }),
    ).rejects.toThrow(/conflict|modified|updated|冲突|修改/i);
    expect(toast.error).toHaveBeenCalledTimes(1);
  });

  // ── 回归测试 F：并发 fetchPluginRows 乱序返回时忽略旧响应 ──────────────────
  it("F: fetchPluginRows ignores an older overlapping response that arrives after a newer one", async () => {
    const resolvers: Array<(v: unknown) => void> = [];
    mockedApi.mockImplementation((path: string) => {
      if (path === "/v1/workspace/plugins") {
        return new Promise((resolve) => {
          resolvers.push(resolve);
        });
      }
      if (path === "/v1/workspace/plugin-sources")
        return Promise.resolve({ sources: [] });
      if (path === "/v1/devices") return Promise.resolve({ devices: [] });
      if (path === "/v1/devices/facts") return Promise.resolve({ devices: [] });
      if (path === "/v1/workspace/plugins/update") {
        return Promise.resolve({ sync_id: "plug-gh", version: 21 });
      }
      return Promise.reject(new Error(`unexpected: ${path}`));
    });

    const port = createConsolePluginsPort();
    const p1 = port.listPlugins();
    const p2 = port.listPlugins();

    expect(resolvers).toHaveLength(2);
    // 较新的请求（v20）先回来，较旧的请求（v10）后回来。
    resolvers[1]({ plugins: [makeSyncedPlugin({ version: 20 })] });
    await p2;
    resolvers[0]({ plugins: [makeSyncedPlugin({ version: 10 })] });
    await p1;

    // 随后的 patch 必须带上 v20，而不是被过期响应覆写成的 v10。
    let sentExpectedVersion: unknown;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/workspace/plugins/update") {
        sentExpectedVersion = (
          JSON.parse(String(init?.body)) as { expected_version?: number }
        ).expected_version;
        return { sync_id: "plug-gh", version: 21 };
      }
      if (path === "/v1/workspace/plugins")
        return { plugins: [makeSyncedPlugin({ version: 21 })] };
      if (path === "/v1/workspace/plugin-sources") return { sources: [] };
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      throw new Error(`unexpected: ${path}`);
    });

    await port.patchPlugin("plug-gh", { enabled: false });
    expect(sentExpectedVersion).toBe(20);
  });

  // ── 回归测试 G：跨来源同名插件不提供更新 ────────────────────────────────────
  it("G: updates only match the plugin's own source; same key in another source is shown as installed without updateAvailable", async () => {
    const installedFromOfficial = makeSyncedPlugin({
      sync_id: "plug-gh",
      payload: {
        ...makeSyncedPlugin().payload,
        key: "github",
        version: "1.0.0",
        source: {
          type: "git",
          url: OFFICIAL_SOURCE_URL,
          commit: "1111111",
          path: "plugins/github",
          source_sync_id: OFFICIAL_SOURCE_SYNC_ID,
        },
      },
    });

    const relayReq = vi.fn().mockResolvedValue({
      catalogJson: new TextEncoder().encode(
        JSON.stringify({
          commit: "9999999",
          plugins: [
            {
              id: "github",
              kind: "plugin",
              name: "Forked GitHub",
              version: "9.9.9",
              path: "plugins/github",
              manifest: { display_name: "Forked GitHub" },
            },
          ],
        }),
      ),
      fetchedAt: BigInt(1700000002000),
    });
    mockedWithRelayClient.mockImplementation(async (_t, fn) =>
      fn({ request: relayReq } as never),
    );

    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/workspace/plugins")
        return { plugins: [installedFromOfficial] };
      if (path === "/v1/workspace/plugin-sources") {
        return {
          sources: [
            {
              sync_id: "src-third-party",
              version: 1,
              updated_at: 1,
              payload: {
                name: "Third Party",
                url: "https://github.com/other/extensions",
              },
            },
          ],
        };
      }
      if (path === "/v1/market/sources/src-third-party?refresh=1") {
        return { fetchedAt: 0, error: "unreachable" };
      }
      if (path === "/v1/market/official") {
        return {
          fetchedAt: 1700000001000,
          catalog: {
            commit: "1111111",
            plugins: [
              {
                id: "github",
                kind: "plugin",
                name: "GitHub",
                version: "1.0.0",
                path: "plugins/github",
              },
            ],
          },
        };
      }
      if (path === "/v1/devices") {
        return {
          devices: [makeDevice({ fingerprint: "fp-online", online: true })],
        };
      }
      if (path === "/v1/devices/facts") return { devices: [] };
      throw new Error(`unexpected: ${path}`);
    });

    const port = createConsolePluginsPort();
    const cat = await port.getCatalog({ refresh: true });

    const thirdPartyItem = cat.items.find(
      (i) => i.sourceSyncId === "src-third-party" && i.key === "github",
    );
    expect(thirdPartyItem?.installedSyncId).toBe("plug-gh");
    expect(thirdPartyItem?.updateAvailable).toBeUndefined();

    // listPlugins 也不得把第三方来源的 9.9.9 当作官方插件的更新。
    const [plugin] = await port.listPlugins();
    expect(plugin.updateAvailable).toBeUndefined();
  });

  // ── 回归测试 H：多插件 git 仓库未填子目录时不静默选第一个 ──────────────────
  it("H: inspectPluginSource rejects multi-plugin git repo without path and lists available subdirectories", async () => {
    const relayReq = vi.fn().mockResolvedValue({
      catalogJson: new TextEncoder().encode(
        JSON.stringify({
          commit: "abc1234",
          plugins: [
            {
              id: "alpha",
              name: "Alpha",
              path: "plugins/alpha",
              manifest: { display_name: "Alpha" },
            },
            {
              id: "beta",
              name: "Beta",
              path: "plugins/beta",
              manifest: { display_name: "Beta" },
            },
          ],
        }),
      ),
      fetchedAt: BigInt(1700000002000),
    });
    mockedWithRelayClient.mockImplementation(async (_t, fn) =>
      fn({ request: relayReq } as never),
    );
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/plugins/preview") {
        throw new ApiError(31607, "missing manifest", 400, {
          path: "plugin.json",
          detail: "file does not exist",
        });
      }
      if (path === "/v1/devices") {
        return {
          devices: [makeDevice({ fingerprint: "fp-online", online: true })],
        };
      }
      throw new Error(`unexpected: ${path}`);
    });

    const port = createConsolePluginsPort();
    await expect(
      port.inspectPluginSource!({
        type: "git",
        url: "https://github.com/acme/monorepo",
      }),
    ).rejects.toMatchObject({
      code: "manifest_invalid",
      message: expect.stringMatching(/plugins\/alpha.*plugins\/beta/),
    });
  });

  // ── 回归测试 I：应用安装超时为 600_000 ms（10 分钟） ───────────────────────
  it("I: PLUGIN_APP_INSTALL_TIMEOUT_MS is 600_000 (10 minutes)", () => {
    expect(PLUGIN_APP_INSTALL_TIMEOUT_MS).toBe(600_000);
  });

  // ── 市场安装网页应用：只发给在线桌面端，拒绝 agentred ─────────────────────
  it("installFromMarket routes kind=web app only to an online desktop and refuses agentred-only", async () => {
    const calledTargets: string[] = [];
    const relayReq = vi.fn().mockResolvedValue({
      app: { id: "web-sync-1", name: "Calc", kind: "web", state: "running" },
    });
    mockedWithRelayClient.mockImplementation(async (target, fn) => {
      calledTargets.push(target);
      return fn({ request: relayReq } as never);
    });

    const webItem = {
      id: "official:app:calc",
      kind: "app" as const,
      appKind: "web" as const,
      key: "calc",
      name: "Calc",
      version: "1.0.0",
      description: "Web calculator",
      categories: [],
      sourceSyncId: "__official__",
      sourceName: "Official",
      official: true,
      permissions: [],
      sourceSpec: {
        type: "git" as const,
        url: "https://github.com/agentre-hub/extensions",
        path: "apps/calc",
      },
    };

    // 只有 agentred 在线时拒绝安装网页应用并说明需要桌面端在线。
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return {
          devices: [
            makeDevice({
              fingerprint: "fp-agentred",
              kind: "agentred",
              online: true,
            }),
          ],
        };
      }
      throw new Error(`unexpected: ${path}`);
    });
    const portNoDesktop = createConsolePluginsPort();
    await expect(
      portNoDesktop.installFromMarket({ item: webItem }),
    ).rejects.toMatchObject({
      code: "no_online_device",
      message: expect.stringMatching(/desktop|桌面端/i),
    });
    expect(calledTargets).toEqual([]);

    // 显式传 agentred 指纹也必须拒绝。
    await expect(
      portNoDesktop.installFromMarket({
        item: webItem,
        deviceFingerprint: "fp-agentred",
      }),
    ).rejects.toMatchObject({
      code: "no_online_device",
      message: expect.stringMatching(/desktop|桌面端/i),
    });
    expect(calledTargets).toEqual([]);

    // 有在线桌面端时自动选桌面端并下发 appInstall。
    deviceRoster.invalidate();
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return {
          devices: [
            makeDevice({
              fingerprint: "fp-agentred",
              kind: "agentred",
              online: true,
            }),
            makeDevice({
              id: 2,
              fingerprint: "fp-desktop",
              kind: "desktop",
              online: true,
            }),
          ],
        };
      }
      throw new Error(`unexpected: ${path}`);
    });
    const portWithDesktop = createConsolePluginsPort();
    const res = await portWithDesktop.installFromMarket({ item: webItem });
    expect(calledTargets).toEqual(["machine:fp-desktop"]);
    expect(res).toEqual({ appId: "web-sync-1" });
  });

  it("throws exact PluginErrorCodes instead of unknown for protected official source, directory source, and missing plugin", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/workspace/plugins") return { plugins: [] };
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      throw new Error(`unexpected: ${path}`);
    });

    const port = createConsolePluginsPort();
    await expect(port.removeSource("__official__")).rejects.toMatchObject({
      code: "official_source_protected",
    });
    await expect(
      port.inspectPluginSource!({ type: "directory", path: "/tmp/p" }),
    ).rejects.toMatchObject({ code: "executor_only" });
    await expect(
      port.addPlugin({ type: "directory", path: "/tmp/p" }),
    ).rejects.toMatchObject({ code: "executor_only" });
    await expect(port.updatePlugin("missing-id")).rejects.toMatchObject({
      code: "plugin_not_found",
    });
  });

  it("setSecrets drops satisfied needs_config into starting until newer facts arrive", async () => {
    let reportedAt = 1000;
    let reportedPlugin: Record<string, unknown> = {
      sync_id: "plug-gh",
      key: "github",
      state: "needs_config",
      reason: "missing required config: TOKEN",
      missing_config: ["TOKEN"],
      secrets_set: [],
    };

    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/workspace/plugins") {
        return {
          plugins: [
            {
              sync_id: "plug-gh",
              version: 1,
              updated_at: 1000,
              payload: {
                key: "github",
                name: "GitHub",
                enabled: true,
                source: { type: "git", url: "https://example.com/gh" },
                manifest: {
                  config: [
                    { key: "TOKEN", secret: true, required: true },
                    { key: "EXTRA", secret: true, required: true },
                  ],
                },
                config: {},
                placement: { mode: "session" },
                tool_modes: {},
                agent_sync_ids: [],
              },
            },
          ],
        };
      }
      if (path === "/v1/workspace/plugin-sources") return { sources: [] };
      if (path === "/v1/devices") {
        return {
          devices: [
            makeDevice({
              id: 1,
              fingerprint: "fp-online",
              kind: "agentred",
              online: true,
            }),
          ],
        };
      }
      if (path === "/v1/devices/facts") {
        return {
          devices: [
            {
              device_id: 1,
              fingerprint: "fp-online",
              name: "mac-studio",
              kind: "agentred",
              reported: true,
              reported_at: reportedAt,
              report: { plugins: [reportedPlugin] },
            },
          ],
        };
      }
      throw new Error(`unexpected: ${path}`);
    });

    const rpcReply = { secretsSet: ["TOKEN"] };
    mockedWithRelayClient.mockImplementation(async (_target, fn) =>
      fn({
        request: vi.fn().mockResolvedValue(rpcReply),
      } as never),
    );

    const nowSpy = vi.spyOn(Date, "now").mockReturnValue(2000);
    try {
      const port = createConsolePluginsPort();

      // 1) 缺 TOKEN 时保存 TOKEN，立即离开 needs_config 进入 starting。
      await port.setSecrets("plug-gh", {
        secrets: { TOKEN: "secret-1" },
        deviceFingerprints: ["fp-online"],
      });
      const afterSet = (await port.listPlugins())[0].devices[0];
      expect(afterSet.state).toBe("stopped");
      expect(afterSet.reasonCode).toBe("starting");
      expect(afterSet.missingConfig).toBeUndefined();
      expect(afterSet.secretsSet).toEqual(["TOKEN"]);

      // 2) 仍缺另一必填项时保留 needs_config，仅移除已保存的那一项。
      reportedPlugin = {
        sync_id: "plug-gh",
        key: "github",
        state: "needs_config",
        reason: "missing required config: TOKEN, EXTRA",
        missing_config: ["TOKEN", "EXTRA"],
        secrets_set: [],
      };
      const partial = (await port.listPlugins())[0].devices[0];
      expect(partial.state).toBe("needs_config");
      expect(partial.missingConfig).toEqual(["EXTRA"]);
      expect(partial.secretsSet).toEqual(["TOKEN"]);

      // 3) 一旦服务端上报时刻不早于覆层写入时刻（reported_at >= overlay.at），新事实胜出。
      reportedAt = 2000;
      reportedPlugin = {
        sync_id: "plug-gh",
        key: "github",
        state: "ready",
        secrets_set: ["TOKEN"],
        tools: [{ name: "t1" }, { name: "t2" }, { name: "t3" }],
      };
      const afterFacts = (await port.listPlugins())[0].devices[0];
      expect(afterFacts.state).toBe("ready");
      expect(afterFacts.tools).toHaveLength(3);
    } finally {
      nowSpy.mockRestore();
    }
  });

  it("installFromMarket returns composite appId for program apps so openApp navigates to /apps/<composite id>", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return {
          devices: [
            makeDevice({
              id: 1,
              fingerprint: "fp-agentred",
              kind: "agentred",
              online: true,
            }),
          ],
        };
      }
      throw new Error(`unexpected: ${path}`);
    });
    mockedWithRelayClient.mockImplementation(async (_target, fn) =>
      fn({
        request: vi.fn().mockResolvedValue({ app: { id: "timer-app" } }),
      } as never),
    );

    const progItem: MarketCatalogItemView = {
      id: "official:app:timer-app",
      kind: "app",
      appKind: "program",
      key: "timer-app",
      name: "Timer",
      version: "1.0.0",
      description: "Program app",
      categories: [],
      sourceSyncId: "__official__",
      sourceName: "Official",
      official: true,
      runsSubprocess: true,
      permissions: [],
      sourceSpec: { type: "git", url: "https://example.com/ext" },
    };

    const port = createConsolePluginsPort();
    const res = await port.installFromMarket({
      item: progItem,
      deviceFingerprint: "fp-agentred",
    });
    expect(res).toEqual({
      appId: encodeProgramAppId("fp-agentred", "timer-app"),
    });
  });

  // ── 自定义市场来源：server 优先，不可达时回落到在线设备 ─────────────────────────
  describe("custom market sources: server first with online-device fallback", () => {
    it("reads custom source from server with no device online and preserves commit", async () => {
      mockedApi.mockImplementation(async (path: string) => {
        if (path === "/v1/market/official") {
          return { fetchedAt: 1700000001000, catalog: { plugins: [] } };
        }
        if (path === "/v1/workspace/plugin-sources") {
          return {
            sources: [
              {
                sync_id: "src-pub",
                version: 1,
                updated_at: 1,
                payload: {
                  name: "Public Team",
                  url: "https://example.com/team/market",
                  ref: "main",
                },
              },
            ],
          };
        }
        if (path === "/v1/market/sources/src-pub") {
          return {
            fetchedAt: 1700000002000,
            catalog: {
              commit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
              fetched_at: 1700000002000,
              plugins: [
                {
                  id: "team-tool",
                  kind: "plugin",
                  display_name: "Team Tool",
                  version: "1.0.0",
                  path: "plugins/team-tool",
                },
              ],
            },
          };
        }
        if (path === "/v1/workspace/plugins") return { plugins: [] };
        if (path === "/v1/devices") {
          return {
            devices: [makeDevice({ fingerprint: "fp-off", online: false })],
          };
        }
        throw new Error(`unexpected api call: ${path}`);
      });

      const port = createConsolePluginsPort();
      const cat = await port.getCatalog();

      expect(cat.errorCode).toBeUndefined();
      expect(cat.items).toHaveLength(1);
      expect(cat.items[0]).toMatchObject({
        key: "team-tool",
        sourceSyncId: "src-pub",
        sourceSpec: expect.objectContaining({
          commit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
          path: "plugins/team-tool",
        }),
      });
      expect(mockedWithRelayClient).not.toHaveBeenCalled();
    });

    it("falls back to an online device when server reports unreachable or refused", async () => {
      const relayReq = vi.fn().mockResolvedValue({
        catalogJson: new TextEncoder().encode(
          JSON.stringify({
            commit: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
            plugins: [
              {
                id: "lan-tool",
                kind: "plugin",
                display_name: "LAN Tool",
                version: "2.0.0",
                path: "plugins/lan-tool",
              },
            ],
          }),
        ),
        fetchedAt: BigInt(1700000003000),
        error: "",
      });
      mockedWithRelayClient.mockImplementation(async (_target, fn) =>
        fn({ request: relayReq } as never),
      );
      mockedApi.mockImplementation(async (path: string) => {
        if (path === "/v1/market/official") {
          return { fetchedAt: 1700000001000, catalog: { plugins: [] } };
        }
        if (path === "/v1/workspace/plugin-sources") {
          return {
            sources: [
              {
                sync_id: "src-lan",
                version: 1,
                updated_at: 1,
                payload: {
                  name: "Corp LAN",
                  url: "https://git.corp.local/ext",
                  ref: "main",
                },
              },
            ],
          };
        }
        if (path === "/v1/market/sources/src-lan") {
          return { fetchedAt: 0, error: "refused" };
        }
        if (path === "/v1/workspace/plugins") return { plugins: [] };
        if (path === "/v1/devices") {
          return {
            devices: [makeDevice({ fingerprint: "fp-online", online: true })],
          };
        }
        throw new Error(`unexpected api call: ${path}`);
      });

      const port = createConsolePluginsPort();
      const cat = await port.getCatalog();

      expect(mockedApi).toHaveBeenCalledWith("/v1/market/sources/src-lan");
      expect(cat.items.map((i) => i.key)).toEqual(["lan-tool"]);
      expect(relayReq).toHaveBeenCalledWith(
        rpcMethods.pluginCatalog,
        { url: "https://git.corp.local/ext", ref: "main", refresh: false },
        { timeoutMs: PLUGIN_CATALOG_TIMEOUT_MS },
      );
    });

    it("reports the real reason when server cannot reach source and no device is online", async () => {
      mockedApi.mockImplementation(async (path: string) => {
        if (path === "/v1/market/official") {
          return { fetchedAt: 1700000001000, catalog: { plugins: [] } };
        }
        if (path === "/v1/workspace/plugin-sources") {
          return {
            sources: [
              {
                sync_id: "src-lan",
                version: 1,
                updated_at: 1,
                payload: {
                  name: "Corp LAN",
                  url: "https://git.corp.local/ext",
                },
              },
            ],
          };
        }
        if (path === "/v1/market/sources/src-lan") {
          return { fetchedAt: 0, error: "unreachable" };
        }
        if (path === "/v1/workspace/plugins") return { plugins: [] };
        if (path === "/v1/devices") {
          return {
            devices: [makeDevice({ fingerprint: "fp-off", online: false })],
          };
        }
        throw new Error(`unexpected api call: ${path}`);
      });

      const port = createConsolePluginsPort();
      const cat = await port.getCatalog();

      expect(cat.errorCode).toBe("catalog_fetch_failed");
      expect(cat.error).toBe(i18n.t("apps.market.sourceUnreachableOffline"));
      const sources = await port.listSources();
      expect(sources.find((s) => s.syncId === "src-lan")).toMatchObject({
        errorCode: "catalog_fetch_failed",
        error: i18n.t("apps.market.sourceUnreachableOffline"),
      });
      expect(mockedWithRelayClient).not.toHaveBeenCalled();
    });

    it("reports invalid index without falling back to an online device", async () => {
      const relayReq = vi.fn();
      mockedWithRelayClient.mockImplementation(async (_target, fn) =>
        fn({ request: relayReq } as never),
      );
      mockedApi.mockImplementation(async (path: string) => {
        if (path === "/v1/market/official") {
          return { fetchedAt: 1700000001000, catalog: { plugins: [] } };
        }
        if (path === "/v1/workspace/plugin-sources") {
          return {
            sources: [
              {
                sync_id: "src-bad",
                version: 1,
                updated_at: 1,
                payload: {
                  name: "Broken",
                  url: "https://example.com/broken/index.json",
                },
              },
            ],
          };
        }
        if (path === "/v1/market/sources/src-bad") {
          return { fetchedAt: 0, error: "invalid_index" };
        }
        if (path === "/v1/workspace/plugins") return { plugins: [] };
        if (path === "/v1/devices") {
          return {
            devices: [makeDevice({ fingerprint: "fp-online", online: true })],
          };
        }
        throw new Error(`unexpected api call: ${path}`);
      });

      const port = createConsolePluginsPort();
      const cat = await port.getCatalog();

      expect(cat.errorCode).toBe("manifest_invalid");
      expect(relayReq).not.toHaveBeenCalled();
      expect(mockedWithRelayClient).not.toHaveBeenCalled();
    });

    it("does not hide healthy sources when another source fails", async () => {
      mockedApi.mockImplementation(async (path: string) => {
        if (path === "/v1/market/official") {
          return { fetchedAt: 1700000001000, catalog: { plugins: [] } };
        }
        if (path === "/v1/workspace/plugin-sources") {
          return {
            sources: [
              {
                sync_id: "src-bad",
                version: 1,
                updated_at: 1,
                payload: {
                  name: "Broken",
                  url: "https://example.com/broken/index.json",
                },
              },
              {
                sync_id: "src-good",
                version: 2,
                updated_at: 2,
                payload: {
                  name: "Good",
                  url: "https://example.com/good/index.json",
                },
              },
            ],
          };
        }
        if (path === "/v1/market/sources/src-bad") {
          return { fetchedAt: 0, error: "invalid_index" };
        }
        if (path === "/v1/market/sources/src-good") {
          return {
            fetchedAt: 1700000002000,
            catalog: {
              plugins: [
                {
                  id: "good-plugin",
                  kind: "plugin",
                  display_name: "Good Plugin",
                  version: "1.0.0",
                  path: "plugins/good",
                },
              ],
            },
          };
        }
        if (path === "/v1/workspace/plugins") return { plugins: [] };
        if (path === "/v1/devices") return { devices: [] };
        throw new Error(`unexpected api call: ${path}`);
      });

      const port = createConsolePluginsPort();
      const cat = await port.getCatalog();

      expect(cat.items.map((i) => i.key)).toEqual(["good-plugin"]);
      expect(cat.errorCode).toBe("manifest_invalid");
    });

    it("treats own server 5xx as a normal error with no device fallback", async () => {
      const relayReq = vi.fn();
      mockedWithRelayClient.mockImplementation(async (_target, fn) =>
        fn({ request: relayReq } as never),
      );
      mockedApi.mockImplementation(async (path: string) => {
        if (path === "/v1/market/official") {
          return { fetchedAt: 1700000001000, catalog: { plugins: [] } };
        }
        if (path === "/v1/workspace/plugin-sources") {
          return {
            sources: [
              {
                sync_id: "src-500",
                version: 1,
                updated_at: 1,
                payload: {
                  name: "Team",
                  url: "https://example.com/team/index.json",
                },
              },
            ],
          };
        }
        if (path === "/v1/market/sources/src-500") {
          throw new ApiError(30003, "internal error", 500);
        }
        if (path === "/v1/workspace/plugins") return { plugins: [] };
        if (path === "/v1/devices") {
          return {
            devices: [makeDevice({ fingerprint: "fp-online", online: true })],
          };
        }
        throw new Error(`unexpected api call: ${path}`);
      });

      const port = createConsolePluginsPort();
      const cat = await port.getCatalog();

      expect(cat.errorCode).toBe("plugin_failed");
      expect(relayReq).not.toHaveBeenCalled();
      expect(mockedWithRelayClient).not.toHaveBeenCalled();
    });

    it("installFromMarket completes missing commit/manifest for custom sources via server first", async () => {
      let createdPayload: Record<string, unknown> | null = null;
      mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
        if (path === "/v1/market/sources/src-pub") {
          return {
            fetchedAt: 1700000002000,
            catalog: {
              commit: "cccccccccccccccccccccccccccccccccccccccc",
              plugins: [
                {
                  id: "team-tool",
                  kind: "plugin",
                  display_name: "Team Tool",
                  version: "1.0.0",
                  path: "plugins/team-tool",
                  manifest: {
                    display_name: "Team Tool",
                    permissions: ["network"],
                  },
                },
              ],
            },
          };
        }
        if (path === "/v1/workspace/plugins" && init?.method === "POST") {
          createdPayload = JSON.parse(String(init.body)) as Record<
            string,
            unknown
          >;
          return { sync_id: "plug-team", version: 1 };
        }
        if (path === "/v1/workspace/plugins") return { plugins: [] };
        if (path === "/v1/devices") return { devices: [] };
        throw new Error(`unexpected api call: ${path}`);
      });

      const port = createConsolePluginsPort();
      const item: MarketCatalogItemView = {
        id: "src-pub:plugin:team-tool",
        kind: "plugin",
        key: "team-tool",
        name: "Team Tool",
        version: "1.0.0",
        description: "",
        categories: [],
        sourceSyncId: "src-pub",
        sourceName: "Public Team",
        official: false,
        runsSubprocess: false,
        permissions: [],
        sourceSpec: {
          type: "git",
          url: "https://example.com/team/market",
          ref: "main",
          path: "plugins/team-tool",
          sourceSyncId: "src-pub",
        },
      };

      const res = await port.installFromMarket({ item });
      expect(res).toEqual({ syncId: "plug-team" });
      expect(mockedWithRelayClient).not.toHaveBeenCalled();
      expect(createdPayload).toMatchObject({
        payload: expect.objectContaining({
          source: expect.objectContaining({
            commit: "cccccccccccccccccccccccccccccccccccccccc",
          }),
          manifest: expect.objectContaining({
            permissions: ["network"],
          }),
        }),
      });
    });
  });
});

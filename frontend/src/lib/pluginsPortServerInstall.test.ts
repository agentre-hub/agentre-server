import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  extractClaimConflicts,
  type MarketCatalogItemView,
} from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";
import { api, ApiError, type ApiInit } from "@/lib/api";
import { deviceRoster } from "@/lib/devices";
import { PLUGIN_UI_CODES } from "@/lib/errorCodes";
import { createConsolePluginsPort } from "@/lib/pluginsPort";
import {
  PLUGIN_UI_API_VERSION,
  PLUGIN_UI_ERROR_MAP,
  PLUGIN_UI_SERVER_TIMEOUT_MS,
  computeLocalClaimConflicts,
  mapPluginUIServerError,
  wirePluginChangesToDiff,
} from "@/lib/pluginsPortServerInstall";
import { withRelayClient } from "@/lib/relayClientPool";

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

function makeUIPluginPreview(overrides: Record<string, unknown> = {}) {
  return {
    key: "acme-plot",
    name: "Acme Plot",
    version: "1.2.0",
    description: "Interactive plots",
    source: {
      type: "git",
      url: "https://example.com/acme/plot",
      ref: "main",
      commit: "deadbeef1234567890",
    },
    manifest: {
      display_name: "Acme Plot",
      placement: "session",
      ui: {
        api: 1,
        entry: {
          path: "ui/index.html",
          sha256: "aaaa1111",
          size: 120,
        },
        assets: [
          {
            path: "ui/bundle.js",
            sha256: "bbbb2222",
            size: 512,
          },
        ],
        claims: [{ placement: "tag", name: "acme-plot" }],
        actions: ["expand", "message"],
        domains: ["https://cdn.example.com"],
      },
    },
    ...overrides,
  };
}

function makeSyncedUIPlugin(overrides: Record<string, unknown> = {}) {
  const preview = makeUIPluginPreview();
  return {
    sync_id: "plug-ui-1",
    version: 3,
    updated_at: 1700000000000,
    payload: {
      key: preview.key,
      name: preview.name,
      version: preview.version,
      description: preview.description,
      enabled: true,
      source: preview.source,
      manifest: preview.manifest,
      config: {},
      placement: { mode: "session" },
      tool_modes: {},
      agent_sync_ids: [],
      auto_grant: false,
      excluded_agent_sync_ids: [],
    },
    ...overrides,
  };
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mockedApi.mockReset();
  mockedWithRelayClient.mockReset();
  deviceRoster.invalidate();
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("wirePluginChangesToDiff", () => {
  it("says whether a server is new or changed, from what to what, and tells an address from a command", () => {
    expect(
      wirePluginChangesToDiff([
        { kind: "server_changed", target: "api", new: "https://b.example/mcp" },
        { kind: "server_changed", target: "cli", old: "node a", new: "node b" },
      ]),
    ).toEqual([
      {
        kind: "url",
        action: "added",
        label: "api",
        detail: "https://b.example/mcp",
      },
      {
        kind: "command",
        action: "changed",
        label: "cli",
        detail: "node a -> node b",
      },
    ]);
  });
});

describe("computeLocalClaimConflicts", () => {
  it("an interface newer than supported neither replaces others nor holds content", () => {
    const ui = (api: number) => ({
      api,
      entry: { path: "ui/index.html", sha256: "aa", size: 1 },
      claims: [{ placement: "tag", name: "demo-chart" }],
    });
    const row = (api: number) => ({
      sync_id: "plug-a",
      payload: { name: "Chart A", enabled: true, manifest: { ui: ui(api) } },
    });
    const current = PLUGIN_UI_API_VERSION;

    expect(
      computeLocalClaimConflicts(ui(current), [row(current)]),
    ).toHaveLength(1);
    expect(
      computeLocalClaimConflicts(ui(current + 1), [row(current)]),
    ).toBeUndefined();
    expect(
      computeLocalClaimConflicts(ui(current), [row(current + 1)]),
    ).toBeUndefined();
  });
});

describe("pluginsPort server install path for UI plugins", () => {
  it("installs, updates, enables, disables, and uninstalls a UI-only plugin with no device online and hides device states", async () => {
    let currentRow: ReturnType<typeof makeSyncedUIPlugin> | null = null;

    mockedApi.mockImplementation(async (path: string, init?: ApiInit) => {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      if (path === "/v1/workspace/plugin-sources") return { sources: [] };
      if (path === "/v1/workspace/plugins") {
        return { plugins: currentRow ? [currentRow] : [] };
      }
      if (path === "/v1/plugins/preview") {
        expect(init?.timeoutMs).toBe(PLUGIN_UI_SERVER_TIMEOUT_MS);
        const isUpdate = Boolean(body.sync_id);
        return makeUIPluginPreview({
          version: isUpdate ? "1.3.0" : "1.2.0",
          source: {
            type: "git",
            url: "https://example.com/acme/plot",
            ref: "main",
            commit: isUpdate ? "cafebabe9999" : "deadbeef1234567890",
          },
        });
      }
      if (path === "/v1/plugins/install") {
        expect(init?.timeoutMs).toBe(PLUGIN_UI_SERVER_TIMEOUT_MS);
        const isUpdate = Boolean(body.sync_id);
        currentRow = makeSyncedUIPlugin({
          sync_id: "plug-ui-1",
          version: isUpdate ? 4 : 3,
          payload: {
            ...makeSyncedUIPlugin().payload,
            version: isUpdate ? "1.3.0" : "1.2.0",
            source: body.source,
          },
        });
        return {
          sync_id: "plug-ui-1",
          version: currentRow.version,
          payload: currentRow.payload,
        };
      }
      if (path === "/v1/plugins/enable") {
        expect(init?.timeoutMs).toBe(PLUGIN_UI_SERVER_TIMEOUT_MS);
        if (currentRow) {
          currentRow = {
            ...currentRow,
            version: currentRow.version + 1,
            payload: { ...currentRow.payload, enabled: true },
          };
        }
        return { version: currentRow?.version ?? 5 };
      }
      if (path === "/v1/workspace/plugins/update") {
        expect(body.enabled).toBe(false);
        if (currentRow) {
          currentRow = {
            ...currentRow,
            version: currentRow.version + 1,
            payload: { ...currentRow.payload, enabled: false },
          };
        }
        return { sync_id: "plug-ui-1", version: currentRow?.version ?? 4 };
      }
      if (path === "/v1/workspace/plugins/delete") {
        currentRow = null;
        return { ok: true };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsolePluginsPort();

    // 1. Preview
    const preview = await port.inspectPluginSource!({
      type: "git",
      url: "https://example.com/acme/plot",
      ref: "main",
    });
    expect(preview.key).toBe("acme-plot");
    expect(preview.ui).toMatchObject({
      api: 1,
      supported: true,
      claims: [{ placement: "tag", name: "acme-plot" }],
      actions: ["expand", "message"],
      domains: ["https://cdn.example.com"],
    });

    // 2. Install (sends exact pinned source & files from preview, with no device online)
    const installed = await port.addPlugin({
      type: "git",
      url: "https://example.com/acme/plot",
      ref: "main",
    });
    expect(installed.syncId).toBe("plug-ui-1");
    expect(installed.devices).toEqual([]);
    const installCall = mockedApi.mock.calls.find(
      (c) => c[0] === "/v1/plugins/install",
    );
    expect(installCall).toBeDefined();
    const installBody = JSON.parse(String(installCall![1]?.body));
    expect(installBody).toMatchObject({
      key: "acme-plot",
      source: {
        type: "git",
        url: "https://example.com/acme/plot",
        ref: "main",
        commit: "deadbeef1234567890",
      },
      files: [
        { path: "ui/index.html", sha256: "aaaa1111", size: 120 },
        { path: "ui/bundle.js", sha256: "bbbb2222", size: 512 },
      ],
    });
    expect(installBody.replace_sync_ids).toBeUndefined();

    // 3. Disable via /v1/workspace/plugins/update
    const disabled = await port.patchPlugin("plug-ui-1", { enabled: false });
    expect(disabled.enabled).toBe(false);
    expect(disabled.devices).toEqual([]);

    // 4. Enable via /v1/plugins/enable (never /v1/workspace/plugins/update)
    const enabled = await port.patchPlugin("plug-ui-1", { enabled: true });
    expect(enabled.enabled).toBe(true);

    // 5. Update via /v1/plugins/preview + /v1/plugins/install
    const updated = await port.updatePlugin("plug-ui-1");
    expect(updated.version).toBe("1.3.0");

    // 6. Uninstall via /v1/workspace/plugins/delete
    await port.uninstallPlugin("plug-ui-1");
    expect(await port.listPlugins()).toEqual([]);
    expect(mockedWithRelayClient).not.toHaveBeenCalled();
  });

  it("handles claim conflict then replace for install, update, and enable", async () => {
    const conflictPayload = [
      {
        sync_id: "plug-existing",
        name: "Existing Plot",
        claims: [{ placement: "tag", name: "acme-plot" }],
      },
    ];
    let currentRow = makeSyncedUIPlugin({
      sync_id: "plug-ui-1",
      payload: { ...makeSyncedUIPlugin().payload, enabled: false },
    });

    const installBodies: Array<Record<string, unknown>> = [];
    const enableBodies: Array<Record<string, unknown>> = [];

    mockedApi.mockImplementation(async (path: string, init?: ApiInit) => {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      if (path === "/v1/workspace/plugin-sources") return { sources: [] };
      if (path === "/v1/workspace/plugins") return { plugins: [currentRow] };
      if (path === "/v1/plugins/preview") {
        return makeUIPluginPreview();
      }
      if (path === "/v1/plugins/install") {
        installBodies.push(body);
        if (!body.replace_sync_ids?.includes("plug-existing")) {
          return { conflicts: conflictPayload };
        }
        currentRow = makeSyncedUIPlugin({
          sync_id: "plug-ui-1",
          version: currentRow.version + 1,
          payload: { ...currentRow.payload, enabled: true, version: "1.2.1" },
        });
        return {
          sync_id: "plug-ui-1",
          version: currentRow.version,
          payload: currentRow.payload,
        };
      }
      if (path === "/v1/plugins/enable") {
        enableBodies.push(body);
        if (!body.replace_sync_ids?.includes("plug-existing")) {
          return { conflicts: conflictPayload };
        }
        currentRow = {
          ...currentRow,
          version: currentRow.version + 1,
          payload: { ...currentRow.payload, enabled: true },
        };
        return { version: currentRow.version };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsolePluginsPort();

    // Install: first call throws claim_conflict, second call sends replace_sync_ids
    await port.inspectPluginSource!({
      type: "git",
      url: "https://example.com/acme/plot",
      ref: "main",
    });
    let caught: unknown;
    try {
      await port.addPlugin({
        type: "git",
        url: "https://example.com/acme/plot",
        ref: "main",
      });
    } catch (err) {
      caught = err;
    }
    expect(extractClaimConflicts(caught)).toEqual({
      conflicts: [
        {
          syncId: "plug-existing",
          name: "Existing Plot",
          claims: [{ placement: "tag", name: "acme-plot" }],
        },
      ],
      localOverride: undefined,
    });
    expect(installBodies[0].replace_sync_ids).toBeUndefined();

    const added = await port.addPlugin({
      type: "git",
      url: "https://example.com/acme/plot",
      ref: "main",
      replaceSyncIds: ["plug-existing"],
    });
    expect(added.syncId).toBe("plug-ui-1");
    expect(installBodies[1].replace_sync_ids).toEqual(["plug-existing"]);

    // Update: conflict then replace
    let updateErr: unknown;
    try {
      await port.updatePlugin("plug-ui-1");
    } catch (err) {
      updateErr = err;
    }
    expect(extractClaimConflicts(updateErr)?.conflicts[0].syncId).toBe(
      "plug-existing",
    );
    const updated = await port.updatePlugin("plug-ui-1", {
      replaceSyncIds: ["plug-existing"],
    });
    expect(updated.version).toBe("1.2.1");

    // Enable: conflict then replace
    let enableErr: unknown;
    try {
      await port.patchPlugin("plug-ui-1", { enabled: true });
    } catch (err) {
      enableErr = err;
    }
    expect(extractClaimConflicts(enableErr)?.conflicts[0].syncId).toBe(
      "plug-existing",
    );
    expect(enableBodies[0].replace_sync_ids).toBeUndefined();

    const enabled = await port.patchPlugin("plug-ui-1", {
      enabled: true,
      replaceSyncIds: ["plug-existing"],
    });
    expect(enabled.enabled).toBe(true);
    expect(enableBodies[1].replace_sync_ids).toEqual(["plug-existing"]);
  });

  it("handles stale preview (31608) by asking for a new preview and clearing cached preview", async () => {
    let previewCalls = 0;
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/plugins/preview") {
        previewCalls++;
        return makeUIPluginPreview();
      }
      if (path === "/v1/plugins/install") {
        throw new ApiError(
          PLUGIN_UI_CODES.PluginPreviewStale,
          "RAW_SERVER_STALE_MSG",
          400,
        );
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsolePluginsPort();
    await port.inspectPluginSource!({
      type: "git",
      url: "https://example.com/acme/plot",
      ref: "main",
    });

    await expect(
      port.addPlugin({
        type: "git",
        url: "https://example.com/acme/plot",
        ref: "main",
      }),
    ).rejects.toSatisfy((err: unknown) => {
      expect(err).toBeInstanceOf(Error);
      const msg = (err as Error).message;
      expect(msg).not.toContain("RAW_SERVER_STALE_MSG");
      expect(msg.toLowerCase()).toContain("preview");
      return true;
    });
    expect(previewCalls).toBe(1);
  });

  it("maps every error code 31603-31609 to localized zh-CN and en reasons without leaking raw server text, and fails if any code is unmapped", async () => {
    const allCodes = [31603, 31604, 31605, 31606, 31607, 31608, 31609] as const;
    expect(Object.values(PLUGIN_UI_CODES).sort()).toEqual([...allCodes]);

    for (const code of allCodes) {
      expect(
        PLUGIN_UI_ERROR_MAP[code],
        `code ${code} must be mapped in PLUGIN_UI_ERROR_MAP`,
      ).toBeDefined();

      const apiErr = new ApiError(code, `RAW_SERVER_TEXT_${code}`, 400);

      await i18n.changeLanguage("en");
      const enMapped = mapPluginUIServerError(apiErr);
      expect(enMapped.code).not.toBe("unknown");
      expect(enMapped.message.length).toBeGreaterThan(0);
      expect(enMapped.message).not.toContain(`RAW_SERVER_TEXT_${code}`);

      await i18n.changeLanguage("zh-CN");
      const zhMapped = mapPluginUIServerError(apiErr);
      expect(zhMapped.code).toBe(enMapped.code);
      expect(zhMapped.message.length).toBeGreaterThan(0);
      expect(zhMapped.message).not.toContain(`RAW_SERVER_TEXT_${code}`);
      expect(zhMapped.message).not.toBe(enMapped.message);
    }

    // 31603 and 31604 must mention local directory on desktop
    await i18n.changeLanguage("en");
    expect(
      mapPluginUIServerError(
        new ApiError(PLUGIN_UI_CODES.PluginSourceRefused, "raw", 400),
      ).message.toLowerCase(),
    ).toContain("local directory");
    expect(
      mapPluginUIServerError(
        new ApiError(PLUGIN_UI_CODES.PluginSourceUnavailable, "raw", 400),
      ).message.toLowerCase(),
    ).toContain("local directory");

    await i18n.changeLanguage("zh-CN");
    expect(
      mapPluginUIServerError(
        new ApiError(PLUGIN_UI_CODES.PluginSourceRefused, "raw", 400),
      ).message,
    ).toContain("本地目录");
    expect(
      mapPluginUIServerError(
        new ApiError(PLUGIN_UI_CODES.PluginSourceUnavailable, "raw", 400),
      ).message,
    ).toContain("本地目录");
  });

  it("falls back to device path for non-UI plugins when server refuses/unavailable, but fails with desktop local-dir hint for UI plugins", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/plugins/preview") {
        throw new ApiError(
          PLUGIN_UI_CODES.PluginSourceRefused,
          "RAW_PRIVATE_ADDR",
          400,
        );
      }
      if (path === "/v1/devices") {
        return {
          devices: [
            {
              id: 1,
              name: "Box",
              display_name: "",
              kind: "agentred",
              platform: "linux",
              version: "1.0.0",
              fingerprint: "fp-1",
              last_seen_at: 1700000000000,
              status: 1,
              online: true,
              is_this_device: false,
              protocol_mismatch: false,
            },
          ],
        };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    // Case 1: plugin WITHOUT UI -> falls back to device path cleanly
    mockedWithRelayClient.mockImplementationOnce(async (_t, fn) =>
      fn({
        request: vi.fn().mockResolvedValue({
          catalogJson: new TextEncoder().encode(
            JSON.stringify({
              commit: "abc111",
              plugins: [
                {
                  id: "internal-tool",
                  name: "Internal Tool",
                  version: "1.0.0",
                  manifest: { display_name: "Internal Tool" },
                },
              ],
            }),
          ),
          fetchedAt: BigInt(1700000000000),
        }),
      } as never),
    );

    const port = createConsolePluginsPort();
    const nonUI = await port.inspectPluginSource!({
      type: "git",
      url: "https://git.internal.corp/acme/tool",
    });
    expect(nonUI.key).toBe("internal-tool");

    // Case 2: plugin WITH UI -> fails with server reason mentioning local directory on desktop
    mockedWithRelayClient.mockImplementationOnce(async (_t, fn) =>
      fn({
        request: vi.fn().mockResolvedValue({
          catalogJson: new TextEncoder().encode(
            JSON.stringify({
              commit: "abc222",
              plugins: [
                {
                  id: "internal-ui",
                  name: "Internal UI",
                  version: "1.0.0",
                  manifest: {
                    display_name: "Internal UI",
                    ui: {
                      api: 1,
                      entry: {
                        path: "ui/index.html",
                        sha256: "1234",
                        size: 10,
                      },
                    },
                  },
                },
              ],
            }),
          ),
          fetchedAt: BigInt(1700000000000),
        }),
      } as never),
    );

    await expect(
      port.inspectPluginSource!({
        type: "git",
        url: "https://git.internal.corp/acme/ui",
      }),
    ).rejects.toSatisfy((err: unknown) => {
      const msg = (err as Error).message;
      expect(msg).not.toContain("RAW_PRIVATE_ADDR");
      expect(msg.toLowerCase()).toContain("local directory");
      return true;
    });
  });

  it("requires device placement for fixed-device UI plugins and sends placement to /v1/plugins/install", async () => {
    const fixedPreview = makeUIPluginPreview({
      manifest: {
        ...makeUIPluginPreview().manifest,
        placement: "device",
        events: ["turn.ended"],
      },
    });
    const installBodies: Array<Record<string, unknown>> = [];

    mockedApi.mockImplementation(async (path: string, init?: ApiInit) => {
      if (path === "/v1/plugins/preview") return fixedPreview;
      if (path === "/v1/plugins/install") {
        const body = JSON.parse(String(init?.body ?? "{}"));
        installBodies.push(body);
        return {
          sync_id: "plug-fixed",
          version: 1,
          payload: {
            ...makeSyncedUIPlugin().payload,
            manifest: fixedPreview.manifest,
            placement: body.placement,
          },
        };
      }
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      if (path === "/v1/workspace/plugin-sources") return { sources: [] };
      if (path === "/v1/workspace/plugins") {
        return {
          plugins: [
            makeSyncedUIPlugin({
              sync_id: "plug-fixed",
              payload: {
                ...makeSyncedUIPlugin().payload,
                manifest: fixedPreview.manifest,
                placement: { mode: "device", device_fingerprint: "fp-chosen" },
              },
            }),
          ],
        };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsolePluginsPort();
    const preview = await port.inspectPluginSource!({
      type: "git",
      url: "https://example.com/acme/plot",
      ref: "main",
    });
    expect(preview.placementRequired).toBe("device");

    // Without deviceFingerprint -> rejected before calling /v1/plugins/install
    await expect(
      port.addPlugin({
        type: "git",
        url: "https://example.com/acme/plot",
        ref: "main",
      }),
    ).rejects.toMatchObject({ code: "device_placement_required" });
    expect(installBodies).toHaveLength(0);

    // With deviceFingerprint -> succeeds and sends placement
    const created = await port.addPlugin({
      type: "git",
      url: "https://example.com/acme/plot",
      ref: "main",
      placement: { mode: "device", deviceFingerprint: "fp-chosen" },
    });
    expect(created.syncId).toBe("plug-fixed");
    expect(installBodies[0].placement).toEqual({
      mode: "device",
      device_fingerprint: "fp-chosen",
    });
  });

  it("installs market items with UI via server preview+install (no device online) and keeps non-UI market items on workspace API", async () => {
    const workspacePosts: Array<Record<string, unknown>> = [];
    mockedApi.mockImplementation(async (path: string, init?: ApiInit) => {
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      if (path === "/v1/workspace/plugin-sources") return { sources: [] };
      if (path === "/v1/workspace/plugins" && init?.method === "POST") {
        workspacePosts.push(JSON.parse(String(init.body ?? "{}")));
        return { sync_id: "plug-market-plain", version: 1 };
      }
      if (path === "/v1/workspace/plugins") return { plugins: [] };
      if (path === "/v1/plugins/preview") return makeUIPluginPreview();
      if (path === "/v1/plugins/install") {
        return {
          sync_id: "plug-market-ui",
          version: 1,
          payload: makeSyncedUIPlugin().payload,
        };
      }
      if (path === "/v1/market/official") {
        return {
          fetchedAt: 1700000000000,
          catalog: {
            commit: "cat-commit-1",
            plugins: [
              {
                id: "acme-plot",
                display_name: "Acme Plot",
                version: "1.2.0",
                path: "plugins/acme-plot",
                manifest: makeUIPluginPreview().manifest,
              },
              {
                id: "plain-helper",
                display_name: "Plain Helper",
                version: "1.0.0",
                path: "plugins/plain-helper",
                manifest: {
                  display_name: "Plain Helper",
                  permissions: ["network"],
                },
              },
            ],
          },
        };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsolePluginsPort();
    const catalog = await port.getCatalog();
    const uiItem = catalog.items.find(
      (i) => i.key === "acme-plot",
    ) as MarketCatalogItemView;
    const plainItem = catalog.items.find(
      (i) => i.key === "plain-helper",
    ) as MarketCatalogItemView;
    expect(uiItem.ui).toBeDefined();
    expect(plainItem.ui).toBeUndefined();

    // UI market item -> /v1/plugins/preview + /v1/plugins/install
    const uiRes = await port.installFromMarket({ item: uiItem });
    expect(uiRes).toEqual({ syncId: "plug-market-ui" });
    expect(mockedApi).toHaveBeenCalledWith(
      "/v1/plugins/preview",
      expect.objectContaining({
        method: "POST",
        timeoutMs: PLUGIN_UI_SERVER_TIMEOUT_MS,
      }),
    );
    expect(mockedApi).toHaveBeenCalledWith(
      "/v1/plugins/install",
      expect.objectContaining({
        method: "POST",
        timeoutMs: PLUGIN_UI_SERVER_TIMEOUT_MS,
      }),
    );
    expect(workspacePosts).toHaveLength(0);

    // Non-UI market item -> /v1/workspace/plugins as today
    const plainRes = await port.installFromMarket({ item: plainItem });
    expect(plainRes).toEqual({ syncId: "plug-market-plain" });
    expect(workspacePosts).toHaveLength(1);
  });

  it("passes a timeout longer than 2 minutes to api() and deduplicates concurrent double clicks", async () => {
    expect(PLUGIN_UI_SERVER_TIMEOUT_MS).toBeGreaterThan(120_000);
    let resolveInstall!: (res: unknown) => void;
    let installCallCount = 0;

    mockedApi.mockImplementation(async (path: string, init?: ApiInit) => {
      if (path === "/v1/plugins/preview") return makeUIPluginPreview();
      if (path === "/v1/plugins/install") {
        expect(init?.timeoutMs).toBe(PLUGIN_UI_SERVER_TIMEOUT_MS);
        installCallCount++;
        return new Promise((resolve) => {
          resolveInstall = resolve;
        });
      }
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      if (path === "/v1/workspace/plugin-sources") return { sources: [] };
      if (path === "/v1/workspace/plugins") {
        return { plugins: [makeSyncedUIPlugin()] };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsolePluginsPort();
    await port.inspectPluginSource!({
      type: "git",
      url: "https://example.com/acme/plot",
      ref: "main",
    });

    // Fire twice concurrently
    const p1 = port.addPlugin({
      type: "git",
      url: "https://example.com/acme/plot",
      ref: "main",
    });
    const p2 = port.addPlugin({
      type: "git",
      url: "https://example.com/acme/plot",
      ref: "main",
    });

    expect(installCallCount).toBe(1);

    resolveInstall({
      sync_id: "plug-ui-1",
      version: 3,
      payload: makeSyncedUIPlugin().payload,
    });

    const [r1, r2] = await Promise.all([p1, p2]);
    expect(r1.syncId).toBe("plug-ui-1");
    expect(r2.syncId).toBe("plug-ui-1");
    expect(installCallCount).toBe(1);
  });

  it("refuses market install when preview reveals unshown capabilities, refreshes cached catalog, accepts after re-confirmation, and allows fewer capabilities", async () => {
    const catalogManifest = {
      display_name: "Acme Plot",
      placement: "session",
      permissions: ["network"],
      ui: {
        api: 1,
        entry: { path: "ui/index.html", sha256: "aaaa1111", size: 120 },
        claims: [{ placement: "tag", name: "acme-plot" }],
        actions: ["expand"],
      },
    };
    const expandedPreview = makeUIPluginPreview({
      manifest: {
        ...catalogManifest,
        ui: {
          ...catalogManifest.ui,
          actions: ["expand", "message"],
        },
      },
    });
    const reducedPreview = makeUIPluginPreview({
      manifest: {
        ...catalogManifest,
        permissions: [],
        ui: {
          ...catalogManifest.ui,
          actions: ["expand"],
        },
      },
    });

    let activePreview = expandedPreview;
    let installCalls = 0;
    mockedApi.mockImplementation(async (path: string, init?: ApiInit) => {
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      if (path === "/v1/workspace/plugin-sources") return { sources: [] };
      if (path === "/v1/workspace/plugins") return { plugins: [] };
      if (path === "/v1/market/official") {
        return {
          fetchedAt: 1700000000000,
          catalog: {
            commit: "cat-1",
            plugins: [
              {
                id: "acme-plot",
                display_name: "Acme Plot",
                version: "1.2.0",
                path: "plugins/acme-plot",
                manifest: catalogManifest,
              },
            ],
          },
        };
      }
      if (path === "/v1/plugins/preview") return activePreview;
      if (path === "/v1/plugins/install") {
        installCalls++;
        return {
          sync_id: "plug-ui-1",
          version: 1,
          payload: makeSyncedUIPlugin().payload,
        };
      }
      throw new Error(`unexpected api: ${path} ${init?.method ?? "GET"}`);
    });

    const port = createConsolePluginsPort();
    const initialCatalog = await port.getCatalog();
    const itemBefore = initialCatalog.items.find((i) => i.key === "acme-plot")!;
    expect(itemBefore.ui?.actions).toEqual(["expand"]);

    // 1. First install refused because preview added "message" action
    await expect(
      port.installFromMarket({ item: itemBefore }),
    ).rejects.toSatisfy((err: unknown) => {
      expect((err as Error).message.toLowerCase()).toContain("preview");
      return true;
    });
    expect(installCalls).toBe(0);

    // 2. Next catalog read reflects the previewed facts
    const refreshedCatalog = await port.getCatalog();
    const itemAfter = refreshedCatalog.items.find(
      (i) => i.key === "acme-plot",
    )!;
    expect(itemAfter.ui?.actions).toEqual(["expand", "message"]);

    // 3. Re-confirming with refreshed item succeeds
    const res = await port.installFromMarket({ item: itemAfter });
    expect(res).toEqual({ syncId: "plug-ui-1" });
    expect(installCalls).toBe(1);

    // 4. Fewer capabilities than shown in catalog is allowed directly
    activePreview = reducedPreview;
    const resReduced = await port.installFromMarket({ item: itemBefore });
    expect(resReduced).toEqual({ syncId: "plug-ui-1" });
    expect(installCalls).toBe(2);
  });

  it("Given a conflict was shown and cancelled, When the source publishes a newer version, Then the next confirmation installs what is on screen", async () => {
    const holder = makeSyncedUIPlugin({
      sync_id: "plug-old",
      payload: {
        ...makeSyncedUIPlugin().payload,
        key: "old-plot",
        name: "Old Plot",
        source: { type: "git", url: "https://example.com/old/plot" },
      },
    });
    let commit = "cat-1";
    let version = "1.2.0";
    const installs: Array<{ source: { commit?: string } }> = [];
    mockedApi.mockImplementation(async (path: string, init?: ApiInit) => {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      if (path === "/v1/workspace/plugin-sources") return { sources: [] };
      if (path === "/v1/workspace/plugins") return { plugins: [holder] };
      if (path === "/v1/market/official") {
        return {
          fetchedAt: 1700000000000,
          catalog: {
            commit,
            plugins: [
              {
                id: "acme-plot",
                display_name: "Acme Plot",
                version,
                path: "plugins/acme-plot",
                manifest: makeUIPluginPreview().manifest,
              },
            ],
          },
        };
      }
      if (path === "/v1/plugins/preview") {
        return makeUIPluginPreview({
          version,
          source: body.source,
          conflicts: [
            {
              sync_id: "plug-old",
              name: "Old Plot",
              claims: [{ placement: "tag", name: "acme-plot" }],
            },
          ],
        });
      }
      if (path === "/v1/plugins/install") {
        installs.push(body);
        return { sync_id: "plug-ui-1", version: 1 };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsolePluginsPort();
    const itemOf = async () =>
      (await port.getCatalog()).items.find((i) => i.key === "acme-plot")!;
    await expect(
      port.installFromMarket({ item: await itemOf() }),
    ).rejects.toMatchObject({ code: "claim_conflict" });

    commit = "cat-2";
    version = "1.3.0";
    const item = await itemOf();
    expect(item.version).toBe("1.3.0");
    await port.installFromMarket({ item, replaceSyncIds: ["plug-old"] });

    expect(installs.map((body) => body.source.commit)).toEqual(["cat-2"]);
  });

  it("Given an update conflict was shown and cancelled, When a newer version is published, Then the next confirmation previews again and installs that version", async () => {
    const official = {
      type: "git",
      url: "https://github.com/agentre-hub/extensions",
      commit: "old111",
      path: "plugins/acme-plot",
      source_sync_id: "__official__",
    };
    let row = makeSyncedUIPlugin({
      payload: { ...makeSyncedUIPlugin().payload, source: official },
    });
    let commit = "cat-1";
    let version = "1.3.0";
    const installs: Array<{ source: { commit?: string } }> = [];
    mockedApi.mockImplementation(async (path: string, init?: ApiInit) => {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      if (path === "/v1/workspace/plugin-sources") return { sources: [] };
      if (path === "/v1/workspace/plugins") return { plugins: [row] };
      if (path === "/v1/market/official") {
        return {
          fetchedAt: 1700000000000,
          catalog: {
            commit,
            plugins: [
              {
                id: "acme-plot",
                version,
                path: "plugins/acme-plot",
                manifest: makeUIPluginPreview().manifest,
              },
            ],
          },
        };
      }
      if (path === "/v1/plugins/preview") {
        return makeUIPluginPreview({
          version,
          source: { ...official, commit },
          conflicts: [
            {
              sync_id: "plug-old",
              name: "Old Plot",
              claims: [{ placement: "tag", name: "acme-plot" }],
            },
          ],
        });
      }
      if (path === "/v1/plugins/install") {
        installs.push(body);
        row = {
          ...row,
          version: row.version + 1,
          payload: { ...row.payload, version, source: body.source },
        };
        return { sync_id: row.sync_id, version: row.version };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsolePluginsPort();
    await port.getCatalog();
    await port.listPlugins();
    await expect(port.updatePlugin("plug-ui-1")).rejects.toMatchObject({
      code: "claim_conflict",
    });

    commit = "cat-2";
    version = "1.4.0";
    await port.getCatalog();
    await port.updatePlugin("plug-ui-1", { replaceSyncIds: ["plug-old"] });

    expect(installs.map((body) => body.source.commit)).toEqual(["cat-2"]);
  });

  it("Given a preview replaced what the market shows, When the source publishes a newer version, Then the market shows and installs that version", async () => {
    let commit = "cat-1";
    let version = "1.2.0";
    const manifest = makeUIPluginPreview().manifest;
    const listed = {
      ...manifest,
      ui: { ...manifest.ui, actions: ["expand"] },
    };
    const installs: Array<{ source: { commit?: string } }> = [];
    mockedApi.mockImplementation(async (path: string, init?: ApiInit) => {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      if (path === "/v1/workspace/plugin-sources") return { sources: [] };
      if (path === "/v1/workspace/plugins") return { plugins: [] };
      if (path === "/v1/market/official") {
        return {
          fetchedAt: 1700000000000,
          catalog: {
            commit,
            plugins: [
              {
                id: "acme-plot",
                version,
                path: "plugins/acme-plot",
                manifest: commit === "cat-1" ? listed : manifest,
              },
            ],
          },
        };
      }
      if (path === "/v1/plugins/preview") {
        return makeUIPluginPreview({ version, source: body.source });
      }
      if (path === "/v1/plugins/install") {
        installs.push(body);
        return { sync_id: "plug-ui-1", version: 1 };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsolePluginsPort();
    const itemOf = async () =>
      (await port.getCatalog()).items.find((i) => i.key === "acme-plot")!;
    await expect(
      port.installFromMarket({ item: await itemOf() }),
    ).rejects.toMatchObject({ code: "update_confirm_required" });
    expect((await itemOf()).ui?.actions).toEqual(["expand", "message"]);

    commit = "cat-2";
    version = "1.3.0";
    const item = await itemOf();
    expect(item.version).toBe("1.3.0");
    await port.installFromMarket({ item });
    expect(installs.map((body) => body.source.commit)).toEqual(["cat-2"]);
  });

  it("refuses updatePlugin when preview.changes contains unshown changes, refreshes cached entry, and accepts after refresh", async () => {
    const installedRow = makeSyncedUIPlugin({
      sync_id: "plug-ui-1",
      version: 3,
      payload: {
        ...makeSyncedUIPlugin().payload,
        version: "1.2.0",
        source: {
          type: "git",
          url: "https://github.com/agentre-hub/extensions",
          commit: "old111",
          path: "plugins/acme-plot",
          source_sync_id: "__official__",
        },
      },
    });
    let currentRow = installedRow;
    let installCalls = 0;

    const previewWithNewAction = makeUIPluginPreview({
      version: "1.3.0",
      source: {
        type: "git",
        url: "https://github.com/agentre-hub/extensions",
        commit: "new222",
        path: "plugins/acme-plot",
        source_sync_id: "__official__",
      },
      manifest: {
        ...makeUIPluginPreview().manifest,
        ui: {
          ...makeUIPluginPreview().manifest.ui,
          actions: ["expand", "message", "draft"],
        },
      },
      changes: [{ kind: "action_added", target: "draft" }],
    });

    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      if (path === "/v1/workspace/plugin-sources") return { sources: [] };
      if (path === "/v1/workspace/plugins") return { plugins: [currentRow] };
      if (path === "/v1/market/official") {
        // Stale catalog says 1.3.0 has NO new actions
        return {
          fetchedAt: 1700000000000,
          catalog: {
            commit: "stale-cat",
            plugins: [
              {
                id: "acme-plot",
                display_name: "Acme Plot",
                version: "1.3.0",
                path: "plugins/acme-plot",
                manifest: makeUIPluginPreview().manifest,
              },
            ],
          },
        };
      }
      if (path === "/v1/plugins/preview") return previewWithNewAction;
      if (path === "/v1/plugins/install") {
        installCalls++;
        currentRow = {
          ...installedRow,
          version: 4,
          payload: {
            ...installedRow.payload,
            version: "1.3.0",
            manifest: previewWithNewAction.manifest,
          },
        };
        return {
          sync_id: "plug-ui-1",
          version: 4,
          payload: currentRow.payload,
        };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsolePluginsPort();
    await port.getCatalog();
    const beforeList = await port.listPlugins();
    expect(beforeList[0].updateAvailable?.changes).toEqual([]);

    // 1. First update refused because preview.changes adds action "draft"
    await expect(port.updatePlugin("plug-ui-1")).rejects.toSatisfy(
      (err: unknown) => {
        expect((err as Error).message.toLowerCase()).toContain("preview");
        return true;
      },
    );
    expect(installCalls).toBe(0);

    // 2. Refreshing plugins shows the real change from preview
    const afterList = await port.listPlugins();
    expect(afterList[0].updateAvailable?.changes).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          kind: "action",
          action: "added",
          label: "draft",
        }),
      ]),
    );

    // 3. Another device installs that version meanwhile: nothing left to update
    currentRow = {
      ...installedRow,
      version: 5,
      payload: {
        ...installedRow.payload,
        version: "1.3.0",
        source: { ...installedRow.payload.source, commit: "stale-cat" },
        manifest: previewWithNewAction.manifest,
      },
    };
    expect((await port.listPlugins())[0].updateAvailable).toBeUndefined();
    currentRow = installedRow;
    await port.listPlugins();

    // 4. Second update succeeds
    const updated = await port.updatePlugin("plug-ui-1");
    expect(updated.version).toBe("1.3.0");
    expect(installCalls).toBe(1);
  });

  it("handles missing root plugin.json (31607): re-previews solo subdir, lists multi-plugin subdirs, asks for subdir when offline, and rejects invalid existing manifest", async () => {
    const missingRootErr = new ApiError(31607, "raw", 400, {
      path: "plugin.json",
      detail: "file does not exist",
    });
    const invalidExistingErr = new ApiError(31607, "raw", 400, {
      path: "plugin.json",
      field: "name",
      detail: "missing required field",
    });

    const previewPaths: Array<string | undefined> = [];
    let onlineDevices: Array<Record<string, unknown>> = [
      {
        id: 1,
        name: "Box",
        display_name: "",
        kind: "agentred",
        platform: "linux",
        version: "1.0.0",
        fingerprint: "fp-1",
        last_seen_at: 1700000000000,
        status: 1,
        online: true,
        is_this_device: false,
        protocol_mismatch: false,
      },
    ];

    mockedApi.mockImplementation(async (path: string, init?: ApiInit) => {
      if (path === "/v1/devices") return { devices: onlineDevices };
      if (path === "/v1/plugins/preview") {
        const body = JSON.parse(String(init?.body ?? "{}"));
        previewPaths.push(body.source?.path);
        if (body.source?.url === "https://example.com/broken-root") {
          throw invalidExistingErr;
        }
        if (!body.source?.path) {
          throw missingRootErr;
        }
        return makeUIPluginPreview({
          source: {
            type: "git",
            url: body.source.url,
            path: body.source.path,
            commit: "solo123",
          },
        });
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsolePluginsPort();

    // Case A: 1 plugin in subdir -> re-previews THAT subdir on server
    mockedWithRelayClient.mockImplementationOnce(async (_t, fn) =>
      fn({
        request: vi.fn().mockResolvedValue({
          catalogJson: new TextEncoder().encode(
            JSON.stringify({
              commit: "solo123",
              plugins: [{ id: "acme-plot", path: "plugins/solo" }],
            }),
          ),
          fetchedAt: BigInt(1700000000000),
        }),
      } as never),
    );
    const solo = await port.inspectPluginSource!({
      type: "git",
      url: "https://example.com/solo-repo",
    });
    expect(solo.source.path).toBe("plugins/solo");
    expect(previewPaths).toEqual([undefined, "plugins/solo"]);

    // Case B: multiple plugins -> shows gitSubdirRequired with list
    mockedWithRelayClient.mockImplementationOnce(async (_t, fn) =>
      fn({
        request: vi.fn().mockResolvedValue({
          catalogJson: new TextEncoder().encode(
            JSON.stringify({
              commit: "mono123",
              plugins: [
                { id: "a", path: "plugins/a" },
                { id: "b", path: "plugins/b" },
              ],
            }),
          ),
          fetchedAt: BigInt(1700000000000),
        }),
      } as never),
    );
    await expect(
      port.inspectPluginSource!({
        type: "git",
        url: "https://example.com/mono-repo",
      }),
    ).rejects.toMatchObject({
      code: "manifest_invalid",
      message: expect.stringMatching(/plugins\/a.*plugins\/b/),
    });

    // Case C: no online device -> asks user to specify subdirectory (en & zh-CN)
    onlineDevices = [];
    deviceRoster.invalidate();
    await i18n.changeLanguage("en");
    await expect(
      port.inspectPluginSource!({
        type: "git",
        url: "https://example.com/offline-mono",
      }),
    ).rejects.toSatisfy((err: unknown) => {
      expect((err as Error).message.toLowerCase()).toContain("subdirectory");
      return true;
    });
    await i18n.changeLanguage("zh-CN");
    await expect(
      port.inspectPluginSource!({
        type: "git",
        url: "https://example.com/offline-mono",
      }),
    ).rejects.toSatisfy((err: unknown) => {
      expect((err as Error).message).toContain("子目录");
      return true;
    });
    await i18n.changeLanguage("en");

    // Case D: existing invalid manifest stays an error without device fallback
    await expect(
      port.inspectPluginSource!({
        type: "git",
        url: "https://example.com/broken-root",
      }),
    ).rejects.toMatchObject({ code: "manifest_invalid" });
    expect(mockedWithRelayClient).toHaveBeenCalledTimes(2);
  });

  it("uses the version returned by /v1/plugins/enable as expected_version when patchPlugin also updates other fields", async () => {
    let currentRow = makeSyncedUIPlugin({
      sync_id: "plug-ui-1",
      version: 5,
      payload: { ...makeSyncedUIPlugin().payload, enabled: false },
    });
    const workspaceUpdateBodies: Array<Record<string, unknown>> = [];

    mockedApi.mockImplementation(async (path: string, init?: ApiInit) => {
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      if (path === "/v1/workspace/plugin-sources") return { sources: [] };
      if (path === "/v1/workspace/plugins") return { plugins: [currentRow] };
      if (path === "/v1/plugins/enable") {
        currentRow = {
          ...currentRow,
          version: 6,
          payload: { ...currentRow.payload, enabled: true },
        };
        return { version: 6 };
      }
      if (path === "/v1/workspace/plugins/update") {
        const body = JSON.parse(String(init?.body ?? "{}"));
        workspaceUpdateBodies.push(body);
        currentRow = {
          ...currentRow,
          version: 7,
          payload: { ...currentRow.payload, config: body.config },
        };
        return { sync_id: "plug-ui-1", version: 7 };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsolePluginsPort();
    await port.listPlugins();
    const res = await port.patchPlugin("plug-ui-1", {
      enabled: true,
      config: { theme: "dark" },
    });
    expect(res.enabled).toBe(true);
    expect(res.config).toEqual({ theme: "dark" });
    expect(workspaceUpdateBodies).toHaveLength(1);
    expect(workspaceUpdateBodies[0].expected_version).toBe(6);
  });
});

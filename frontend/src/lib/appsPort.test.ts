import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { encodeProgramAppId } from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";

import { ApiError, api } from "@/lib/api";
import {
  createConsoleAppsPort,
  joinAppOpenUrl,
  reasonCodeForApp,
  shareToView,
} from "@/lib/appsPort";
import { deviceRoster } from "@/lib/devices";
import { APP_SHARE_CODES } from "@/lib/errorCodes";
import { RelayError } from "@/lib/relayClient";
import { withRelayClient } from "@/lib/relayClientPool";
import { clearAppRemoved } from "@/lib/removedApps";
import { sha256Hex } from "@/lib/sha256";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

vi.mock("@/lib/relayClientPool", () => ({
  withRelayClient: vi.fn(),
}));

const mockedApi = vi.mocked(api);
const mockedWithRelayClient = vi.mocked(withRelayClient);

const sampleDevices = [
  {
    id: 11,
    name: "Mac Studio",
    display_name: "Home Mac",
    kind: "desktop",
    platform: "darwin",
    version: "1.0.0",
    fingerprint: "fp-desktop",
    status: 1,
    online: true,
    last_seen_at: 1700000000000,
    createtime: 1700000000000,
  },
  {
    id: 12,
    name: "Build Box",
    display_name: "",
    kind: "agentred",
    platform: "linux",
    version: "1.0.0",
    fingerprint: "fp-offline",
    status: 1,
    online: false,
    last_seen_at: 1699990000000,
    createtime: 1700000000000,
  },
];

const sampleAgents = [
  {
    sync_id: "ag-1",
    name: "Alice",
    avatar_color: "#3b82f6",
    avatar_icon: "bot",
  },
];

describe("createConsoleAppsPort", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    deviceRoster.invalidate();
    // 删除记录在模块里，不清会带进下一个用例。
    clearAppRemoved(encodeProgramAppId("fp-desktop", "panel"));
  });

  it("merges device facts, live APP_LIST for online devices, synced web apps, and shares with contentOutdated via content_sha256", async () => {
    const htmlV2 = "<h1>Updated Calculator</h1>";
    const htmlV1Hash = sha256Hex("<h1>Old Calculator</h1>");

    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return { devices: sampleDevices };
      if (path === "/v1/devices/facts") {
        return {
          devices: [
            {
              device_id: 11,
              fingerprint: "fp-desktop",
              name: "Home Mac",
              kind: "desktop",
              reported: true,
              reported_at: 1700000000000,
              report: {
                apps: [
                  {
                    id: "status-panel",
                    name: "Status Panel",
                    description: "Checks uptime",
                    version: "1.0.0",
                    kind: "program",
                    state: "stopped",
                    source: "index",
                    autostart: true,
                    uses_agents: true,
                    visitor_aware: true,
                    entry: "/dashboard",
                  },
                ],
              },
            },
            {
              device_id: 12,
              fingerprint: "fp-offline",
              name: "Build Box",
              kind: "agentred",
              reported: true,
              reported_at: 1699990000000,
              report: {
                apps: [
                  {
                    id: "status-panel",
                    name: "Status Panel",
                    description: "Offline instance",
                    version: "1.0.0",
                    kind: "program",
                    state: "running",
                    source: "git",
                    autostart: false,
                  },
                ],
              },
            },
          ],
        };
      }
      if (path === "/v1/workspace/web-apps") {
        return {
          web_apps: [
            {
              sync_id: "web-calc",
              version: 4,
              updated_at: 1700000010000,
              payload: {
                name: "Cost Calc",
                icon: "calculator",
                html: htmlV2,
                origin_conversation_id: "conv-42",
              },
            },
          ],
        };
      }
      if (path === "/v1/app-shares") {
        return {
          shares: [
            {
              id: 501,
              kind: "web",
              ref: "web-calc",
              prefix: "s-abc12345678901234567",
              url: "http://s-abc12345678901234567.fw.localhost:8443/",
              status: "on",
              has_password: true,
              expires_at: 0,
              open_count: 7,
              content_sha256: htmlV1Hash,
            },
          ],
        };
      }
      if (path === "/v1/workspace/agents") return { agents: sampleAgents };
      throw new Error(`unexpected api: ${path}`);
    });

    // 在线设备实时 APP_LIST 返回最新运行状态与待处理 agent 授权请求。
    mockedWithRelayClient.mockImplementation(async (target, fn) => {
      expect(target).toBe("machine:fp-desktop");
      return fn({
        request: vi.fn(async (method) => {
          expect(method).toBe(rpcMethods.appList);
          return {
            apps: [
              {
                id: "status-panel",
                name: "Status Panel",
                description: "Checks uptime",
                version: "1.0.0",
                kind: "program",
                state: "running",
                source: "index",
                autostart: true,
                usesAgents: true,
                configFields: [
                  {
                    key: "INTERVAL",
                    title: "检查间隔",
                    description: "",
                    type: "number",
                    options: [],
                    secret: false,
                    required: false,
                    defaultValue: "60",
                  },
                  {
                    key: "API_KEY",
                    title: "密钥",
                    description: "",
                    type: "string",
                    options: [],
                    secret: true,
                    required: true,
                    defaultValue: "",
                  },
                ],
                config: { INTERVAL: "30" },
                secretsSet: [],
                missingConfig: ["API_KEY"],
                visitorAware: true,
                entry: "/dashboard",
                agentAccess: {
                  enabled: false,
                  agentSyncIds: [],
                  pending: true,
                },
              },
            ],
          };
        }),
      } as never);
    });

    const port = createConsoleAppsPort();
    const apps = await port.listApps();

    // 两台设备同本地 id（status-panel）被唯一编码，互不冲突，加上同步网页应用共 3 条。
    expect(apps).toHaveLength(3);
    const desktopApp = apps.find(
      (a) => a.id === encodeProgramAppId("fp-desktop", "status-panel"),
    );
    const offlineApp = apps.find(
      (a) => a.id === encodeProgramAppId("fp-offline", "status-panel"),
    );
    const webApp = apps.find((a) => a.id === "web-calc");

    expect(desktopApp).toMatchObject({
      kind: "program",
      state: "running",
      deviceFingerprint: "fp-desktop",
      deviceName: "Home Mac",
      deviceOnline: true,
      agentAccess: { enabled: false, agentSyncIds: [], pending: true },
      configFields: [
        {
          key: "INTERVAL",
          title: "检查间隔",
          type: "number",
          required: false,
          default: "60",
        },
        { key: "API_KEY", secret: true, required: true },
      ],
      config: { INTERVAL: "30" },
      missingConfig: ["API_KEY"],
    });
    expect(offlineApp?.configFields).toBeUndefined();
    expect(offlineApp).toMatchObject({
      kind: "program",
      deviceFingerprint: "fp-offline",
      deviceOnline: false,
    });
    expect(webApp).toMatchObject({
      kind: "web",
      name: "Cost Calc",
      html: htmlV2,
      share: {
        enabled: true,
        url: "http://s-abc12345678901234567.fw.localhost:8443/",
        hasPassword: true,
        expiry: "never",
        openCount: 7,
        contentOutdated: true,
      },
    });
  });

  it("carries each app's side panel and whether it allows sharing, from facts, live APP_LIST and synced web apps", async () => {
    const program = { name: "App", kind: "program", state: "running" };
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return { devices: sampleDevices };
      if (path === "/v1/devices/facts") {
        return {
          devices: [
            {
              device_id: 12,
              fingerprint: "fp-offline",
              name: "Build Box",
              kind: "agentred",
              reported: true,
              reported_at: 1699990000000,
              report: {
                apps: [
                  {
                    ...program,
                    id: "declared",
                    panel: {
                      default_slot: "bottomLeft",
                      follow: false,
                      permissions: ["clipboard-read"],
                    },
                    shareable: true,
                  },
                  {
                    ...program,
                    id: "private",
                    panel: { default_slot: "rightTop", follow: true },
                    shareable: false,
                  },
                  { ...program, id: "silent" },
                ],
              },
            },
          ],
        };
      }
      if (path === "/v1/workspace/web-apps") {
        const row = { version: 1, updated_at: 1 };
        return {
          web_apps: [
            { ...row, sync_id: "web-plain", payload: { name: "P", html: "" } },
            {
              ...row,
              sync_id: "web-private",
              payload: {
                name: "S",
                html: "",
                panel: {
                  default_slot: "rightBottom",
                  follow: true,
                  permissions: ["fullscreen", "camera"],
                },
                shareable: false,
              },
            },
          ],
        };
      }
      if (path === "/v1/app-shares") return { shares: [] };
      throw new Error(`unexpected api: ${path}`);
    });
    mockedWithRelayClient.mockImplementation(async (_target, fn) =>
      fn({
        request: vi.fn(async () => ({
          apps: [
            {
              ...program,
              id: "live",
              panel: {
                defaultSlot: "bottomRight",
                follow: false,
                permissions: ["fullscreen"],
              },
              shareable: true,
            },
            {
              ...program,
              id: "live-private",
              panel: {
                defaultSlot: "somewhere",
                follow: true,
                permissions: [],
              },
              shareable: false,
            },
          ],
        })),
      } as never),
    );

    const apps = await createConsoleAppsPort().listApps();
    const seen = (id: string) => {
      const app = apps.find((a) => a.id === id);
      return { panel: app?.panel, shareable: app?.shareable };
    };
    const standard = { defaultSlot: "rightTop", follow: true };

    expect(seen(encodeProgramAppId("fp-offline", "declared"))).toEqual({
      panel: {
        defaultSlot: "bottomLeft",
        follow: false,
        permissions: ["clipboard-read"],
      },
      shareable: true,
    });
    expect(seen(encodeProgramAppId("fp-offline", "private"))).toEqual({
      panel: standard,
      shareable: false,
    });
    // 设备没说可以分享就不能分享，与 server 的判定一致。
    expect(seen(encodeProgramAppId("fp-offline", "silent"))).toEqual({
      panel: standard,
      shareable: false,
    });
    expect(seen(encodeProgramAppId("fp-desktop", "live"))).toEqual({
      panel: {
        defaultSlot: "bottomRight",
        follow: false,
        permissions: ["fullscreen"],
      },
      shareable: true,
    });
    expect(seen(encodeProgramAppId("fp-desktop", "live-private"))).toEqual({
      panel: standard,
      shareable: false,
    });
    expect(seen("web-plain")).toEqual({ panel: standard, shareable: true });
    // 认不得的浏览器权限不放行。
    expect(seen("web-private")).toEqual({
      panel: {
        defaultSlot: "rightBottom",
        follow: true,
        permissions: ["fullscreen"],
      },
      shareable: false,
    });
  });

  it("opens program app via APP_OPEN mapping + port-forward link allocation and joins entry path", async () => {
    const linkCalls: unknown[] = [];
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/devices") return { devices: sampleDevices };
      if (path === "/v1/devices/facts") {
        return {
          devices: [
            {
              device_id: 11,
              fingerprint: "fp-desktop",
              name: "Home Mac",
              kind: "desktop",
              reported: true,
              reported_at: 1700000000000,
              report: {
                apps: [
                  {
                    id: "status-panel",
                    name: "Status Panel",
                    kind: "program",
                    state: "running",
                    entry: "/ui",
                  },
                ],
              },
            },
          ],
        };
      }
      if (path === "/v1/workspace/web-apps") return { web_apps: [] };
      if (path === "/v1/app-shares") return { shares: [] };
      if (path === "/v1/port-forwards/links" && init?.method === "POST") {
        linkCalls.push(JSON.parse(String(init.body)));
        return {
          prefix: "abcd234567ef",
          url: "http://abcd234567ef.fw.localhost:8443/",
        };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    mockedWithRelayClient.mockImplementation(async (_target, fn) => {
      return fn({
        request: vi.fn(async (method) => {
          if (method === rpcMethods.appList) return { apps: [] };
          if (method === rpcMethods.appOpen) {
            return {
              mappingId: 77n,
              localPort: 45123,
              path: "/status?tab=all",
            };
          }
          throw new Error("unexpected rpc");
        }),
      } as never);
    });

    const port = createConsoleAppsPort();
    await port.listApps();
    const url = await port.resolveProgramOpenUrl(
      encodeProgramAppId("fp-desktop", "status-panel"),
    );

    expect(linkCalls).toEqual([{ device_id: 11, mapping_id: 77 }]);
    expect(url).toBe("http://abcd234567ef.fw.localhost:8443/status?tab=all");
    expect(joinAppOpenUrl("http://abcd234567ef.fw.localhost:8443/", "/")).toBe(
      "http://abcd234567ef.fw.localhost:8443/",
    );
  });

  it("uses APP_OPEN mapping_id when sharing a program app and never invents one", async () => {
    const shareOpenBodies: unknown[] = [];
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/devices") return { devices: sampleDevices };
      if (path === "/v1/devices/facts") {
        return {
          devices: [
            {
              device_id: 11,
              fingerprint: "fp-desktop",
              name: "Home Mac",
              kind: "desktop",
              reported: true,
              reported_at: 1700000000000,
              report: {
                apps: [
                  {
                    id: "bot-ui",
                    name: "Bot UI",
                    kind: "program",
                    state: "running",
                    uses_agents: true,
                    visitor_aware: false,
                  },
                ],
              },
            },
          ],
        };
      }
      if (path === "/v1/workspace/web-apps") return { web_apps: [] };
      if (path === "/v1/app-shares" && !init?.method) return { shares: [] };
      if (path.startsWith("/v1/app-shares/by-ref")) {
        throw new ApiError(APP_SHARE_CODES.AppShareNotFound, "not found", 404);
      }
      if (path === "/v1/app-shares" && init?.method === "POST") {
        const body = JSON.parse(String(init.body));
        shareOpenBodies.push(body);
        return {
          share: {
            id: 901,
            kind: "program",
            ref: "bot-ui",
            device_fingerprint: "fp-desktop",
            mapping_id: body.mapping_id,
            prefix: "s-prog1234567890123456",
            url: "http://s-prog1234567890123456.fw.localhost:8443/",
            status: "on",
            has_password: false,
            expires_at: 0,
            open_count: 0,
            visitor_aware: false,
            uses_agents: true,
            agent_ack: true,
            title: "Bot UI",
            content_sha256: "",
          },
        };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    mockedWithRelayClient.mockImplementation(async (_target, fn) => {
      return fn({
        request: vi.fn(async (method) => {
          if (method === rpcMethods.appList) {
            return {
              apps: [
                {
                  id: "bot-ui",
                  name: "Bot UI",
                  kind: "program",
                  state: "running",
                  usesAgents: true,
                  visitorAware: false,
                },
              ],
            };
          }
          if (method === rpcMethods.appOpen) {
            return { mappingId: 321n, localPort: 3001, path: "/" };
          }
          throw new Error("unexpected rpc");
        }),
      } as never);
    });

    const port = createConsoleAppsPort();
    await port.listApps();
    const id = encodeProgramAppId("fp-desktop", "bot-ui");

    // 未勾选确认风险时拒绝开启分享。
    await expect(
      port.updateAppShare(id, {
        enabled: true,
        expiry: "never",
        visitorRiskAcknowledged: false,
      }),
    ).rejects.toThrow();
    expect(shareOpenBodies).toHaveLength(0);

    const share = await port.updateAppShare(id, {
      enabled: true,
      expiry: "7d",
      visitorRiskAcknowledged: true,
    });

    expect(shareOpenBodies).toEqual([
      expect.objectContaining({
        kind: "program",
        ref: "bot-ui",
        device_fingerprint: "fp-desktop",
        mapping_id: 321,
        uses_agents: true,
        visitor_aware: false,
        agent_ack: true,
        expiry: "7d",
      }),
    ]);
    expect(share.enabled).toBe(true);
    expect(share.contentOutdated).toBe(false);
  });

  it("refreshes web app share content snapshot and clears contentOutdated when content_sha256 matches", async () => {
    const html = "<h1>Fresh HTML</h1>";
    const freshHash = sha256Hex(html);
    let contentPutBody: unknown = null;

    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      if (path === "/v1/workspace/web-apps") {
        return {
          web_apps: [
            {
              sync_id: "web-1",
              version: 2,
              updated_at: 1700000000000,
              payload: { name: "Demo", html },
            },
          ],
        };
      }
      if (path === "/v1/app-shares") {
        return {
          shares: [
            {
              id: 88,
              kind: "web",
              ref: "web-1",
              prefix: "s-web12345678901234567",
              url: "http://s-web12345678901234567.fw.localhost:8443/",
              status: "on",
              has_password: false,
              expires_at: 0,
              open_count: 1,
              content_sha256: sha256Hex("<h1>Old HTML</h1>"),
            },
          ],
        };
      }
      if (path.startsWith("/v1/app-shares/by-ref")) {
        return {
          share: {
            id: 88,
            kind: "web",
            ref: "web-1",
            prefix: "s-web12345678901234567",
            url: "http://s-web12345678901234567.fw.localhost:8443/",
            status: "on",
            has_password: false,
            expires_at: 0,
            open_count: 1,
            content_sha256: sha256Hex("<h1>Old HTML</h1>"),
          },
        };
      }
      if (path === "/v1/app-shares/88/content" && init?.method === "PUT") {
        contentPutBody = JSON.parse(String(init.body));
        return {
          share: {
            id: 88,
            kind: "web",
            ref: "web-1",
            prefix: "s-web12345678901234567",
            url: "http://s-web12345678901234567.fw.localhost:8443/",
            status: "on",
            has_password: false,
            expires_at: 0,
            open_count: 1,
            content_sha256: freshHash,
          },
        };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsoleAppsPort();
    const apps = await port.listApps();
    expect(apps[0].share?.contentOutdated).toBe(true);

    const refreshed = await port.refreshWebAppShare!("web-1");
    expect(contentPutBody).toEqual({ html });
    expect(refreshed.contentOutdated).toBe(false);
  });

  it("maps domain-not-configured error (31500) to unavailableReason", async () => {
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      if (path === "/v1/workspace/web-apps") {
        return {
          web_apps: [
            {
              sync_id: "web-1",
              version: 1,
              updated_at: 1700000000000,
              payload: { name: "Demo", html: "<p>hi</p>" },
            },
          ],
        };
      }
      if (path === "/v1/app-shares" && !init?.method) return { shares: [] };
      if (path.startsWith("/v1/app-shares/by-ref")) {
        throw new ApiError(APP_SHARE_CODES.AppShareNotFound, "not found", 404);
      }
      if (path === "/v1/app-shares" && init?.method === "POST") {
        throw new ApiError(
          APP_SHARE_CODES.AppShareDomainNotConfigured,
          "domain not configured",
          503,
        );
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsoleAppsPort();
    await port.listApps();
    const res = await port.updateAppShare("web-1", {
      enabled: true,
      expiry: "7d",
    });
    expect(res.enabled).toBe(false);
    expect(res.unavailableReason).toBe("domain_not_configured");
  });

  it("marks share unavailable when server returns empty url (domain cleared after share created)", () => {
    const view = shareToView(
      {
        id: 10,
        kind: "web",
        ref: "web-1",
        prefix: "s-abcdefghijklmnopqrst",
        url: "",
        status: "on",
        has_password: false,
        expires_at: 0,
        open_count: 2,
      },
      "<p>hi</p>",
    );
    expect(view.unavailableReason).toBe("domain_not_configured");
  });

  it("relays controlApp, updateApp, setAppSecrets, getAppLog, answerAgentAccess, and deletes web vs program apps", async () => {
    const rpcCalls: Array<{ method: unknown; payload: unknown }> = [];
    const deletedWebSyncIds: string[] = [];

    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/devices") return { devices: sampleDevices };
      if (path === "/v1/devices/facts") {
        return {
          devices: [
            {
              device_id: 11,
              fingerprint: "fp-desktop",
              name: "Home Mac",
              kind: "desktop",
              reported: true,
              reported_at: 1700000000000,
              report: {
                apps: [
                  {
                    id: "panel",
                    name: "Panel",
                    kind: "program",
                    state: "stopped",
                  },
                ],
              },
            },
          ],
        };
      }
      if (path === "/v1/workspace/web-apps") {
        return {
          web_apps: [
            {
              sync_id: "web-del",
              version: 1,
              updated_at: 1700000000000,
              payload: { name: "Del Web", html: "<p>x</p>" },
            },
          ],
        };
      }
      if (path === "/v1/app-shares") return { shares: [] };
      if (path.startsWith("/v1/app-shares/by-ref")) {
        throw new ApiError(APP_SHARE_CODES.AppShareNotFound, "not found", 404);
      }
      if (path === "/v1/workspace/web-apps/delete" && init?.method === "POST") {
        deletedWebSyncIds.push(JSON.parse(String(init.body)).sync_id);
        return { sync_id: "web-del", version: 2 };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    mockedWithRelayClient.mockImplementation(async (_target, fn) => {
      return fn({
        request: vi.fn(async (method, payload) => {
          rpcCalls.push({ method, payload });
          if (method === rpcMethods.appList) return { apps: [] };
          if (method === rpcMethods.appControl) {
            return {
              app:
                (payload as { action?: string }).action === "delete"
                  ? undefined
                  : {
                      id: "panel",
                      name: "Panel",
                      kind: "program",
                      state: "running",
                    },
            };
          }
          if (method === rpcMethods.appUpdate) {
            return {
              app: {
                id: "panel",
                name: "Panel",
                kind: "program",
                state: "running",
                autostart: true,
              },
            };
          }
          if (method === rpcMethods.pluginSetSecrets) {
            return { secretsSet: ["API_KEY"] };
          }
          if (method === rpcMethods.appLog) {
            return { text: "server started on :3000\n" };
          }
          if (method === rpcMethods.appSessions) {
            return {
              sessions: [
                {
                  conversationId: "c-1",
                  title: "排查官网",
                  agentSyncId: "ag-1",
                  agentName: "Eva",
                  state: "running",
                  createdAt: 1700000000000n,
                },
                { conversationId: "c-2", title: "x", state: "brand-new" },
              ],
            };
          }
          if (method === rpcMethods.appAgentAnswer) {
            return {
              app: {
                id: "panel",
                name: "Panel",
                kind: "program",
                state: "running",
                agentAccess: {
                  enabled: true,
                  agentSyncIds: ["ag-1"],
                  pending: false,
                },
              },
            };
          }
          throw new Error("unexpected rpc");
        }),
      } as never);
    });

    const port = createConsoleAppsPort();
    await port.listApps();
    const progId = encodeProgramAppId("fp-desktop", "panel");

    const started = await port.controlApp(progId, "start");
    expect(started.state).toBe("running");

    const updated = await port.updateApp(progId, {
      autostart: true,
      config: { PORT: "8080" },
    });
    expect(updated.autostart).toBe(true);

    await port.setAppSecrets(progId, { secrets: { API_KEY: "s3cr3t" } });
    const log = await port.getAppLog(progId);
    expect(log).toBe("server started on :3000\n");

    // 认不出的状态不标，不拿原串当状态显示。
    expect(await port.listAppSessions?.(progId)).toEqual([
      {
        conversationId: "c-1",
        title: "排查官网",
        agentSyncId: "ag-1",
        agentName: "Eva",
        state: "running",
        updatedAt: 1700000000000,
      },
      { conversationId: "c-2", title: "x" },
    ]);

    const answered = await port.answerAgentAccess(progId, {
      allow: true,
      agentSyncIds: ["ag-1"],
    });
    expect(answered.agentAccess).toEqual({
      enabled: true,
      agentSyncIds: ["ag-1"],
      pending: false,
    });

    await port.deleteApp(progId);
    await port.deleteApp("web-del");

    expect(deletedWebSyncIds).toEqual(["web-del"]);
    expect(rpcCalls).toEqual(
      expect.arrayContaining([
        {
          method: rpcMethods.appControl,
          payload: { appId: "panel", action: "start" },
        },
        {
          method: rpcMethods.appUpdate,
          payload: {
            appId: "panel",
            autostart: true,
            config: { PORT: "8080" },
            configSet: true,
          },
        },
        {
          method: rpcMethods.pluginSetSecrets,
          payload: {
            subject: { kind: "app", id: "panel" },
            values: { API_KEY: "s3cr3t" },
            remove: [],
          },
        },
        {
          method: rpcMethods.appLog,
          payload: { appId: "panel" },
        },
        {
          method: rpcMethods.appAgentAnswer,
          payload: { appId: "panel", allow: true, agentSyncIds: ["ag-1"] },
        },
        {
          method: rpcMethods.appControl,
          payload: { appId: "panel", action: "delete" },
        },
      ]),
    );
  });

  it("marks deviceNeedsUpgrade when online device replies -32601 to appList", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return { devices: [sampleDevices[0]] };
      if (path === "/v1/devices/facts") {
        return {
          devices: [
            {
              device_id: 11,
              fingerprint: "fp-desktop",
              name: "Home Mac",
              kind: "desktop",
              reported: true,
              reported_at: 1700000000000,
              report: {
                apps: [
                  {
                    id: "old-app",
                    name: "Old App",
                    kind: "program",
                    state: "stopped",
                  },
                ],
              },
            },
          ],
        };
      }
      if (path === "/v1/workspace/web-apps") return { web_apps: [] };
      if (path === "/v1/app-shares") return { shares: [] };
      throw new Error(`unexpected api: ${path}`);
    });

    mockedWithRelayClient.mockRejectedValue(
      new RelayError(-32601, "method not found"),
    );

    const port = createConsoleAppsPort();
    const apps = await port.listApps();
    expect(apps).toHaveLength(1);
    expect(apps[0].deviceNeedsUpgrade).toBe(true);
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("A: treats an empty APP_LIST from an online device as truth so deleted apps do not come back from facts", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return { devices: sampleDevices };
      if (path === "/v1/devices/facts") {
        return {
          devices: [
            {
              device_id: 11,
              fingerprint: "fp-desktop",
              name: "Home Mac",
              kind: "desktop",
              reported: true,
              reported_at: 1700000000000,
              report: {
                apps: [
                  {
                    id: "deleted-app",
                    name: "Deleted App",
                    kind: "program",
                    state: "running",
                  },
                ],
              },
            },
            {
              device_id: 12,
              fingerprint: "fp-offline",
              name: "Build Box",
              kind: "agentred",
              reported: true,
              reported_at: 1699990000000,
              report: {
                apps: [
                  {
                    id: "offline-app",
                    name: "Offline App",
                    kind: "program",
                    state: "running",
                  },
                ],
              },
            },
          ],
        };
      }
      if (path === "/v1/workspace/web-apps") return { web_apps: [] };
      if (path === "/v1/app-shares") return { shares: [] };
      throw new Error(`unexpected api: ${path}`);
    });

    // 在线设备成功返回空列表：该设备已删除最后一个应用，绝不可从旧 facts 复活。
    mockedWithRelayClient.mockImplementation(async (_target, fn) =>
      fn({
        request: vi.fn(async () => ({ apps: [] })),
      } as never),
    );

    const port = createConsoleAppsPort();
    const apps = await port.listApps();

    expect(
      apps.find(
        (a) => a.id === encodeProgramAppId("fp-desktop", "deleted-app"),
      ),
    ).toBeUndefined();
    // 离线设备仍使用 facts。
    expect(
      apps.find(
        (a) => a.id === encodeProgramAppId("fp-offline", "offline-app"),
      ),
    ).toBeDefined();
  });

  it("B: live overlay only wins over older data and never hides newer APP_LIST or newer facts", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(10_000));

    let factsReportedAt = 9_000;
    let factsState = "stopped";
    let appListImpl: () => Promise<{ apps: unknown[] }> = async () => ({
      apps: [
        {
          id: "crasher",
          name: "Crasher",
          kind: "program",
          state: "stopped",
        },
      ],
    });

    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return { devices: [sampleDevices[0]] };
      if (path === "/v1/devices/facts") {
        return {
          devices: [
            {
              device_id: 11,
              fingerprint: "fp-desktop",
              name: "Home Mac",
              kind: "desktop",
              reported: true,
              reported_at: factsReportedAt,
              report: {
                apps: [
                  {
                    id: "crasher",
                    name: "Crasher",
                    kind: "program",
                    state: factsState,
                    reason: factsState === "failed" ? "exited" : "",
                  },
                ],
              },
            },
          ],
        };
      }
      if (path === "/v1/workspace/web-apps") return { web_apps: [] };
      if (path === "/v1/app-shares") return { shares: [] };
      throw new Error(`unexpected api: ${path}`);
    });

    mockedWithRelayClient.mockImplementation(async (_target, fn) =>
      fn({
        request: vi.fn(async (method) => {
          if (method === rpcMethods.appList) return appListImpl();
          if (method === rpcMethods.appControl) {
            return {
              app: {
                id: "crasher",
                name: "Crasher",
                kind: "program",
                state: "running",
              },
            };
          }
          throw new Error("unexpected rpc");
        }),
      } as never),
    );

    const port = createConsoleAppsPort();
    const progId = encodeProgramAppId("fp-desktop", "crasher");
    await port.listApps();

    // t=10_000: controlApp("start") 记录 running 覆盖。
    await port.controlApp(progId, "start");

    // t=13_000 (仅过 3s，仍在 15s TTL 内): 新发起的 APP_LIST 返回 failed，必须覆盖旧 overlay。
    vi.setSystemTime(new Date(13_000));
    appListImpl = async () => ({
      apps: [
        {
          id: "crasher",
          name: "Crasher",
          kind: "program",
          state: "failed",
          reason: "exited",
        },
      ],
    });
    const afterCrash = await port.listApps();
    expect(afterCrash[0].state).toBe("failed");

    // 反向场景：在 APP_LIST 发起之后才写入 overlay，旧 APP_LIST 晚到时 overlay 胜出。
    vi.setSystemTime(new Date(20_000));
    let resolveEarlyList!: (v: { apps: unknown[] }) => void;
    let markAppListEntered!: () => void;
    const appListEntered = new Promise<void>((resolve) => {
      markAppListEntered = resolve;
    });
    appListImpl = () => {
      markAppListEntered();
      return new Promise((resolve) => {
        resolveEarlyList = resolve;
      });
    };
    const earlyListPromise = port.listApps();
    // 等 listApps 真正发出 appList 请求（startedAt = 20_000）。
    await appListEntered;

    vi.setSystemTime(new Date(20_500));
    await port.controlApp(progId, "start");

    vi.setSystemTime(new Date(21_000));
    resolveEarlyList({
      apps: [
        {
          id: "crasher",
          name: "Crasher",
          kind: "program",
          state: "stopped",
        },
      ],
    });
    const fromEarlyList = await earlyListPromise;
    expect(fromEarlyList[0].state).toBe("running");

    // facts 场景：reported_at 早于 overlay 时 overlay 胜出；晚于 overlay 时 facts 胜出。
    appListImpl = async () => {
      throw new RelayError(-1, "network error");
    };
    factsReportedAt = 20_000;
    factsState = "stopped";
    const withOlderFacts = await port.listApps();
    expect(withOlderFacts[0].state).toBe("running");

    factsReportedAt = 21_500;
    factsState = "failed";
    const withNewerFacts = await port.listApps();
    expect(withNewerFacts[0].state).toBe("failed");
  });

  it("C: returns within ~3s budget using facts for slow device without shortening timeoutMs and notifies late answer", async () => {
    vi.useFakeTimers();

    const fastDevice = {
      ...sampleDevices[0],
      id: 13,
      name: "Fast Box",
      display_name: "Fast Box",
      fingerprint: "fp-fast",
      online: true,
    };

    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return { devices: [sampleDevices[0], fastDevice] };
      }
      if (path === "/v1/devices/facts") {
        return {
          devices: [
            {
              device_id: 11,
              fingerprint: "fp-desktop",
              name: "Home Mac",
              kind: "desktop",
              reported: true,
              reported_at: 1700000000000,
              report: {
                apps: [
                  {
                    id: "slow-app",
                    name: "Slow App",
                    kind: "program",
                    state: "stopped",
                  },
                ],
              },
            },
            {
              device_id: 13,
              fingerprint: "fp-fast",
              name: "Fast Box",
              kind: "desktop",
              reported: true,
              reported_at: 1700000000000,
              report: {
                apps: [
                  {
                    id: "fast-app",
                    name: "Fast App",
                    kind: "program",
                    state: "stopped",
                  },
                ],
              },
            },
          ],
        };
      }
      if (path === "/v1/workspace/web-apps") return { web_apps: [] };
      if (path === "/v1/app-shares") return { shares: [] };
      throw new Error(`unexpected api: ${path}`);
    });

    const recordedTimeouts: Array<number | undefined> = [];
    let resolveSlowAppList!: (v: { apps: unknown[] }) => void;

    mockedWithRelayClient.mockImplementation(async (target, fn) =>
      fn({
        request: vi.fn(
          async (_method, _params, opts?: { timeoutMs?: number }) => {
            recordedTimeouts.push(opts?.timeoutMs);
            if (target === "machine:fp-desktop") {
              return new Promise((resolve) => {
                resolveSlowAppList = resolve;
              });
            }
            return {
              apps: [
                {
                  id: "fast-app",
                  name: "Fast App",
                  kind: "program",
                  state: "running",
                },
              ],
            };
          },
        ),
      } as never),
    );

    const lateUpdates: unknown[][] = [];
    const port = createConsoleAppsPort({
      onLateAppsUpdate: (apps) => lateUpdates.push(apps),
    });

    const listPromise = port.listApps();
    // 推进 3 秒预算，listApps 必须立即返回（不阻塞 15 秒）。
    await vi.advanceTimersByTimeAsync(3_000);
    const initial = await listPromise;

    // RPC 自身 timeoutMs 不得被缩短（避免误触发 relayClient noteRequestTimeout 断开连接）。
    expect(recordedTimeouts).toEqual([15_000, 15_000]);
    expect(
      initial.find((a) => a.id === encodeProgramAppId("fp-fast", "fast-app"))
        ?.state,
    ).toBe("running");
    expect(
      initial.find((a) => a.id === encodeProgramAppId("fp-desktop", "slow-app"))
        ?.state,
    ).toBe("stopped");
    expect(lateUpdates).toHaveLength(0);

    // 慢设备在 6 秒时晚到应答，仍为最新请求时回调更新该设备行。
    await vi.advanceTimersByTimeAsync(3_000);
    resolveSlowAppList({
      apps: [
        {
          id: "slow-app",
          name: "Slow App",
          kind: "program",
          state: "running",
        },
      ],
    });
    await vi.advanceTimersByTimeAsync(0);

    expect(lateUpdates).toHaveLength(1);
    const updatedSlow = (
      lateUpdates[0] as Array<{ id: string; state: string }>
    ).find((a) => a.id === encodeProgramAppId("fp-desktop", "slow-app"));
    expect(updatedSlow?.state).toBe("running");

    // 过期晚到应答守卫：若更新的 listApps 已发起，旧请求的晚到应答不得覆盖回调。
    let resolveStaleSlow!: (v: { apps: unknown[] }) => void;
    let slowCall = 0;
    mockedWithRelayClient.mockImplementation(async (target, fn) =>
      fn({
        request: vi.fn(async () => {
          if (target === "machine:fp-desktop") {
            slowCall += 1;
            if (slowCall === 1) {
              return new Promise((resolve) => {
                resolveStaleSlow = resolve;
              });
            }
            return {
              apps: [
                {
                  id: "slow-app",
                  name: "Slow App",
                  kind: "program",
                  state: "failed",
                  reason: "exited",
                },
              ],
            };
          }
          return { apps: [] };
        }),
      } as never),
    );
    const firstSlowPromise = port.listApps();
    await vi.advanceTimersByTimeAsync(3_000);
    await firstSlowPromise;

    // 发起较新的 listApps 并完成。
    const newer = await port.listApps();
    expect(
      newer.find((a) => a.id === encodeProgramAppId("fp-desktop", "slow-app"))
        ?.state,
    ).toBe("failed");

    // 此时旧请求的慢设备才返回，必须被忽略（lateUpdates 计数不变）。
    resolveStaleSlow({
      apps: [
        {
          id: "slow-app",
          name: "Slow App",
          kind: "program",
          state: "running",
        },
      ],
    });
    await vi.advanceTimersByTimeAsync(0);
    expect(lateUpdates).toHaveLength(1);
  });

  describe("列出应用时有设备应答慢", () => {
    const programApp = (id: string, state: string) => ({
      id,
      name: id,
      kind: "program",
      state,
    });

    /** 一台在线设备，APP_LIST 由用例决定何时应答。 */
    function setupSlowDevice(opts: {
      factsApps?: unknown[];
      webApps?: unknown[];
    }) {
      vi.useFakeTimers();
      mockedApi.mockImplementation(async (path: string) => {
        if (path === "/v1/devices") return { devices: [sampleDevices[0]] };
        if (path === "/v1/devices/facts") {
          return {
            devices: [
              {
                device_id: 11,
                fingerprint: "fp-desktop",
                name: "Home Mac",
                kind: "desktop",
                reported: true,
                reported_at: 1700000000000,
                report: { apps: opts.factsApps ?? [] },
              },
            ],
          };
        }
        if (path === "/v1/workspace/web-apps") {
          return { web_apps: opts.webApps ?? [] };
        }
        if (path === "/v1/app-shares") return { shares: [] };
        throw new Error(`unexpected api: ${path}`);
      });
      const answers: Array<(v: { apps: unknown[] }) => void> = [];
      mockedWithRelayClient.mockImplementation(async (_target, fn) =>
        fn({
          request: vi.fn(
            () => new Promise((resolve) => answers.push(resolve as never)),
          ),
        } as never),
      );
      const late: Array<Array<{ id: string; state?: string }>> = [];
      const port = createConsoleAppsPort({
        onLateAppsUpdate: (apps) => late.push(apps),
      });
      return { port, answers, late };
    }

    const webApp = {
      sync_id: "web-1",
      version: 1,
      updated_at: 1,
      payload: { name: "Cost Calc", icon: "", html: "<p/>" },
    };

    it("先交出手上已有的，不等到 3 秒；设备应答后再补", async () => {
      const { port, answers, late } = setupSlowDevice({
        factsApps: [programApp("panel", "stopped")],
        webApps: [webApp],
      });
      let first: Array<{ id: string; state?: string }> | null = null;
      void port.listApps().then((list) => (first = list));
      await vi.advanceTimersByTimeAsync(500);

      expect(first!.map((a) => a.id)).toEqual(
        expect.arrayContaining([
          "web-1",
          encodeProgramAppId("fp-desktop", "panel"),
        ]),
      );
      expect(port.getLastListMeta().pendingDeviceFps).toEqual(
        new Set(["fp-desktop"]),
      );

      answers[0]({ apps: [programApp("panel", "running")] });
      await vi.advanceTimersByTimeAsync(0);
      expect(late).toHaveLength(1);
      expect(
        late[0].find((a) => a.id === encodeProgramAppId("fp-desktop", "panel"))
          ?.state,
      ).toBe("running");
      expect(port.getLastListMeta().pendingDeviceFps.size).toBe(0);
    });

    it("手上什么都没有时继续等，不谎报「没有应用」；应答一到就交出", async () => {
      const { port, answers, late } = setupSlowDevice({});
      let first: unknown[] | null = null;
      void port.listApps().then((list) => (first = list));
      await vi.advanceTimersByTimeAsync(1_000);
      expect(first).toBeNull();

      answers[0]({ apps: [programApp("panel", "running")] });
      await vi.advanceTimersByTimeAsync(0);
      expect(first).toHaveLength(1);
      expect(late).toHaveLength(0);
    });

    it("第一屏落屏之前又触发了一次刷新，后一次同样不等满 3 秒", async () => {
      const { port } = setupSlowDevice({ webApps: [webApp] });
      void port.listApps();
      await vi.advanceTimersByTimeAsync(300);
      let second: unknown[] | null = null;
      void port.listApps().then((list) => (second = list));
      await vi.advanceTimersByTimeAsync(300);
      expect(second).toHaveLength(1);
    });

    it("设备答过一次之后，再刷新时它应答慢：先用它上次亲口答的，不退回更旧的上报", async () => {
      const { port, answers } = setupSlowDevice({
        factsApps: [
          programApp("panel", "stopped"),
          programApp("gone", "running"),
        ],
      });
      const initial = port.listApps();
      await vi.advanceTimersByTimeAsync(0);
      answers[0]({ apps: [programApp("panel", "running")] });
      await initial;

      let second: Array<{ id: string; state?: string }> | null = null;
      void port.listApps().then((list) => (second = list));
      await vi.advanceTimersByTimeAsync(300);
      expect(second!.map((a) => [a.id, a.state])).toEqual([
        [encodeProgramAppId("fp-desktop", "panel"), "running"],
      ]);
      expect(port.getLastListMeta().pendingDeviceFps).toEqual(
        new Set(["fp-desktop"]),
      );
    });

    it("只问一台设备：要它此刻的实情，不拿上报顶替；离线就说离线", async () => {
      const { port, answers } = setupSlowDevice({
        factsApps: [programApp("old", "running")],
      });
      let apps: Array<{ id: string; deviceName?: string }> | null = null;
      void port.listAppsOn("fp-desktop").then((list) => (apps = list));
      await vi.advanceTimersByTimeAsync(5_000);
      expect(apps).toBeNull();
      answers[0]({ apps: [programApp("panel", "starting")] });
      await vi.advanceTimersByTimeAsync(0);
      expect(apps).toMatchObject([
        {
          id: encodeProgramAppId("fp-desktop", "panel"),
          state: "starting",
          deviceName: "Home Mac",
        },
      ]);
      await expect(port.listAppsOn("fp-offline")).rejects.toMatchObject({
        code: "device_offline",
      });
    });

    describe("刚删掉的应用", () => {
      const panelId = encodeProgramAppId("fp-desktop", "panel");

      /** 列一次（设备答 `panel` 在）再删掉它；上报里始终还是删除之前的样子。 */
      async function listThenDelete() {
        const ctx = setupSlowDevice({
          factsApps: [programApp("panel", "running")],
          webApps: [webApp],
        });
        const initial = ctx.port.listApps();
        await vi.advanceTimersByTimeAsync(0);
        ctx.answers[0]({ apps: [programApp("panel", "running")] });
        await initial;
        const deleting = ctx.port.deleteApp(panelId);
        await vi.advanceTimersByTimeAsync(0);
        ctx.answers[1]({ apps: [] });
        await deleting;
        return ctx;
      }

      it("重新打开应用页、设备还没应答时，不从旧上报里冒回来", async () => {
        const { answers } = await listThenDelete();
        const reopened = createConsoleAppsPort();
        let list: Array<{ id: string }> | null = null;
        void reopened.listApps().then((v) => (list = v));
        await vi.advanceTimersByTimeAsync(300);
        expect(list!.map((a) => a.id)).toEqual(["web-1"]);
        expect(answers).toHaveLength(3);
      });

      it("删除之前发出的列表晚到时，也不把它带回来", async () => {
        const ctx = setupSlowDevice({
          factsApps: [programApp("panel", "running")],
          webApps: [webApp],
        });
        void ctx.port.listApps();
        await vi.advanceTimersByTimeAsync(300);
        const deleting = ctx.port.deleteApp(panelId);
        await vi.advanceTimersByTimeAsync(10);
        ctx.answers[1]({ apps: [] });
        await deleting;
        ctx.answers[0]({ apps: [programApp("panel", "running")] });
        await vi.advanceTimersByTimeAsync(0);
        expect(ctx.late.at(-1)!.map((a) => a.id)).toEqual(["web-1"]);
      });

      it("从市场重新装上后，不等设备应答就显示", async () => {
        const { port } = await listThenDelete();
        clearAppRemoved(panelId);
        const reopened = createConsoleAppsPort();
        let list: Array<{ id: string }> | null = null;
        void reopened.listApps().then((v) => (list = v));
        await vi.advanceTimersByTimeAsync(300);
        expect(list!.map((a) => a.id)).toContain(panelId);
        port.dispose();
      });

      it("删掉之后又装回来，设备一答就显示", async () => {
        const { port, answers } = await listThenDelete();
        await vi.advanceTimersByTimeAsync(10);
        const listing = port.listApps();
        await vi.advanceTimersByTimeAsync(0);
        answers[2]({ apps: [programApp("panel", "running")] });
        expect((await listing).map((a) => a.id)).toContain(panelId);
      });
    });
  });

  it("D: preserves last known shares when /v1/app-shares fails and leaves share undefined when none known yet", async () => {
    let sharesShouldFail = true;
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") return { devices: [] };
      if (path === "/v1/workspace/web-apps") {
        return {
          web_apps: [
            {
              sync_id: "web-calc",
              version: 1,
              updated_at: 1700000000000,
              payload: { name: "Cost Calc", html: "<h1>Hi</h1>" },
            },
          ],
        };
      }
      if (path === "/v1/app-shares") {
        if (sharesShouldFail) {
          throw new ApiError(500, "temporary error", 500);
        }
        return {
          shares: [
            {
              id: 501,
              kind: "web",
              ref: "web-calc",
              prefix: "s-abc12345678901234567",
              url: "http://s-abc12345678901234567.fw.localhost:8443/",
              status: "on",
              has_password: false,
              expires_at: 0,
              open_count: 5,
              content_sha256: sha256Hex("<h1>Hi</h1>"),
            },
          ],
        };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsoleAppsPort();

    // 首次加载 /v1/app-shares 失败：列表正常返回，share 保持 undefined。
    const first = await port.listApps();
    expect(first).toHaveLength(1);
    expect(first[0].share).toBeUndefined();

    // 第二次成功拿到分享状态。
    sharesShouldFail = false;
    const second = await port.listApps();
    expect(second[0].share?.enabled).toBe(true);
    expect(second[0].share?.openCount).toBe(5);

    // 第三次 /v1/app-shares 再次失败：保留上一次已知的分享状态，不静默变回未分享。
    sharesShouldFail = true;
    const third = await port.listApps();
    expect(third[0].share?.enabled).toBe(true);
    expect(third[0].share?.openCount).toBe(5);
  });

  it.each([
    // [state, reason, online, expectedReasonCode, expectedCrashLoop]
    ["running", "", false, "device_offline", false],
    ["failed", "gave_up", false, "device_offline", false],
    ["failed", "gave_up", true, "crash_loop", true],
    ["failed", "crash_loop", true, "crash_loop", true],
    ["failed", "gave_up: exited 4 times", true, "crash_loop", true],
    ["failed", "needs_config", true, "needs_config", false],
    ["stopped", "needs_config", true, "needs_config", false],
    ["failed", "needs_config: API_KEY", true, "needs_config", false],
    ["failed", "start_timeout", true, "app_start_timeout", false],
    ["failed", "start_timeout: 30s elapsed", true, "app_start_timeout", false],
    ["failed", "command_not_found", true, "missing_runtime", false],
    ["failed", "command_not_found: python3", true, "missing_runtime", false],
    [
      "failed",
      "executable file not found in $PATH",
      true,
      "missing_runtime",
      false,
    ],
    ["failed", "invalid_manifest", true, "manifest_invalid", false],
    [
      "failed",
      "invalid_manifest: missing entry",
      true,
      "manifest_invalid",
      false,
    ],
    ["failed", "start_failed", true, "app_failed", false],
    ["failed", "exited", true, "app_failed", false],
    ["failed", "exited: exit status 1", true, "app_failed", false],
    ["running", "", true, undefined, false],
    ["stopped", "", true, undefined, false],
    ["starting", "", true, undefined, false],
  ] as const)(
    "E: reasonCodeForApp(%s, %s, online=%s) => %s / crashLoop=%s",
    (state, reason, online, expectedCode, expectedCrashLoop) => {
      const res = reasonCodeForApp(state, reason, online);
      expect(res).toEqual({
        reasonCode: expectedCode,
        crashLoopStopped: expectedCrashLoop,
      });
    },
  );

  it("F: only refetches /v1/workspace/web-apps on first load, invalidateWebApps(), and web app writes", async () => {
    let webAppsFetches = 0;
    let factsFetches = 0;

    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/devices/facts") {
        factsFetches += 1;
        return { devices: [] };
      }
      if (path === "/v1/workspace/web-apps") {
        webAppsFetches += 1;
        return {
          web_apps: [
            {
              sync_id: "web-1",
              version: 1,
              updated_at: 1700000000000,
              payload: { name: "Web 1", html: "<h1>v1</h1>" },
            },
          ],
        };
      }
      if (path === "/v1/app-shares") return { shares: [] };
      if (path === "/v1/workspace/web-apps/delete" && init?.method === "POST") {
        return { sync_id: "web-1", version: 2 };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsoleAppsPort();

    // 首次加载拉取网页应用。
    await port.listApps();
    expect(webAppsFetches).toBe(1);
    expect(factsFetches).toBe(1);

    // 仅刷新设备/facts（如 presence 变化）时不重拉网页应用。
    await port.listApps();
    expect(webAppsFetches).toBe(1);
    expect(factsFetches).toBe(2);

    // 收到 sync_version 后调用 invalidateWebApps()，下次刷新重拉网页应用。
    port.invalidateWebApps();
    await port.listApps();
    expect(webAppsFetches).toBe(2);

    // 本页删除网页应用后，下次刷新重拉网页应用。
    await port.deleteApp("web-1");
    await port.listApps();
    expect(webAppsFetches).toBe(3);
  });

  it("throws exact PluginErrorCodes instead of unknown for share risk, missing share, bad mapping id, and unsupported kind", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return {
          devices: [
            {
              id: 1,
              name: "Dev-1",
              display_name: "Dev-1",
              kind: "desktop",
              platform: "darwin",
              version: "1.0.0",
              fingerprint: "fp-1",
              status: 1,
              online: true,
              last_seen_at: 1700000000000,
              createtime: 1700000000000,
            },
          ],
        };
      }
      if (path === "/v1/devices/facts") {
        return {
          devices: [
            {
              device_id: 1,
              fingerprint: "fp-1",
              name: "Dev-1",
              kind: "desktop",
              reported: true,
              reported_at: 1700000000000,
              report: {
                apps: [
                  {
                    id: "prog-1",
                    name: "Prog 1",
                    kind: "program",
                    state: "running",
                    uses_agents: true,
                    visitor_aware: false,
                  },
                ],
              },
            },
          ],
        };
      }
      if (path === "/v1/workspace/web-apps") {
        return {
          web_apps: [
            {
              sync_id: "web-1",
              version: 1,
              updated_at: 1700000000000,
              payload: { name: "Web 1", html: "<h1>v1</h1>" },
            },
          ],
        };
      }
      if (path === "/v1/app-shares") return { shares: [] };
      if (path.startsWith("/v1/app-shares/by-ref")) return { share: null };
      throw new Error(`unexpected api: ${path}`);
    });
    mockedWithRelayClient.mockImplementation(async (_target, fn) =>
      fn({
        request: vi.fn(async (method: unknown) => {
          if (method === rpcMethods.appList) {
            return {
              apps: [
                {
                  id: "prog-1",
                  name: "Prog 1",
                  kind: "program",
                  state: "running",
                  usesAgents: true,
                  visitorAware: false,
                },
              ],
            };
          }
          if (method === rpcMethods.appOpen) {
            return { mappingId: 0n, localPort: 0, path: "/" };
          }
          return {};
        }),
      } as never),
    );

    const port = createConsoleAppsPort();
    await port.listApps();
    const progId = encodeProgramAppId("fp-1", "prog-1");

    await expect(
      port.updateAppShare(progId, { enabled: true, expiry: "7d" }),
    ).rejects.toMatchObject({ code: "share_agent_ack_required" });

    await expect(port.rotateAppShare("web-1")).rejects.toMatchObject({
      code: "share_not_found",
    });

    await expect(port.refreshWebAppShare!("web-1")).rejects.toMatchObject({
      code: "share_not_found",
    });

    await expect(port.resolveProgramOpenUrl(progId)).rejects.toMatchObject({
      code: "app_failed",
    });

    await expect(port.controlApp("web-1", "start")).rejects.toMatchObject({
      code: "app_unsupported_kind",
    });

    await expect(port.refreshWebAppShare!(progId)).rejects.toMatchObject({
      code: "app_unsupported_kind",
    });
  });

  it("normalizes app source: empty/directory → directory unmanaged, http(s) URL → market managed with url, agent → agent", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return {
          devices: [
            {
              id: 11,
              name: "Home Mac",
              display_name: "",
              kind: "desktop",
              platform: "darwin",
              version: "1.0.0",
              fingerprint: "fp-desktop",
              online: false,
              status: 1,
            },
          ],
        };
      }
      if (path === "/v1/devices/facts") {
        return {
          devices: [
            {
              device_id: 11,
              fingerprint: "fp-desktop",
              name: "Home Mac",
              kind: "desktop",
              reported: true,
              reported_at: 1700000000000,
              report: {
                apps: [
                  {
                    id: "from-url",
                    name: "Market App",
                    kind: "program",
                    state: "running",
                    source: "https://github.com/agentre-hub/extensions",
                  },
                  {
                    id: "from-http",
                    name: "HTTP Market App",
                    kind: "program",
                    state: "running",
                    source: "http://example.com/MyRepo",
                  },
                  {
                    id: "from-empty",
                    name: "Empty Source App",
                    kind: "program",
                    state: "running",
                    source: "",
                  },
                  {
                    id: "from-dir",
                    name: "Dir App",
                    kind: "program",
                    state: "running",
                    source: "directory",
                  },
                  {
                    id: "from-agent",
                    name: "Agent App",
                    kind: "program",
                    state: "running",
                    source: "agent",
                  },
                ],
              },
            },
          ],
        };
      }
      if (path === "/v1/workspace/web-apps") return { web_apps: [] };
      if (path === "/v1/app-shares") return { shares: [] };
      throw new Error(`unexpected api: ${path}`);
    });

    const port = createConsoleAppsPort();
    const list = await port.listApps();
    const byRaw = new Map(
      list.map((a) => [a.id.split("::")[1], a.source] as const),
    );

    expect(byRaw.get("from-url")).toEqual({
      type: "market",
      managed: true,
      url: "https://github.com/agentre-hub/extensions",
    });
    expect(byRaw.get("from-http")).toEqual({
      type: "market",
      managed: true,
      url: "http://example.com/MyRepo",
    });
    expect(byRaw.get("from-empty")).toEqual({
      type: "directory",
      managed: false,
    });
    expect(byRaw.get("from-dir")).toEqual({
      type: "directory",
      managed: false,
    });
    expect(byRaw.get("from-agent")).toEqual({
      type: "agent",
      managed: false,
    });
  });

  it("joinAppOpenUrl blocks protocol-relative, backslash, and control-char host escapes", () => {
    const base = "https://abc123456789.fw.example.com/";
    expect(joinAppOpenUrl(base, "/dashboard?tab=1")).toBe(
      "https://abc123456789.fw.example.com/dashboard?tab=1",
    );
    expect(joinAppOpenUrl(base, "sub/page")).toBe(
      "https://abc123456789.fw.example.com/sub/page",
    );
    // 协议相对路径、反斜杠与控制字符不得越出端口转发子域主机。
    expect(joinAppOpenUrl(base, "//evil.example/phish")).toBe(base);
    expect(joinAppOpenUrl(base, "/\\evil.example/phish")).toBe(base);
    expect(joinAppOpenUrl(base, "/\t/evil.example/phish")).toBe(base);
    expect(joinAppOpenUrl(base, "///evil.example/phish")).toBe(base);
  });
});

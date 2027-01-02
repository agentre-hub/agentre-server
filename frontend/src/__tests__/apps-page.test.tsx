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
import { ThemeProvider, encodeProgramAppId } from "@agentre-hub/agentre-ui";

import App from "@/App";
import { ApiError, api } from "@/lib/api";
import {
  AccountChannelDevicePresence,
  AccountChannelSyncVersion,
  startAccountChannel,
} from "@/lib/accountChannel";
import { draftStore, NEW_CONVERSATION_DRAFT_KEY } from "@/lib/drafts";
import { deviceFactsRoster } from "@/lib/appAccess";
import { deviceRoster } from "@/lib/devices";
import { APP_SHARE_CODES } from "@/lib/errorCodes";
import { withRelayClient } from "@/lib/relayClientPool";
import { sha256Hex } from "@/lib/sha256";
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

const desktopDevice = {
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
};

const offlineDevice = {
  id: 13,
  name: "Old Laptop",
  display_name: "Old Laptop",
  kind: "agentred",
  platform: "linux",
  version: "1.0.0",
  fingerprint: "fp-offline",
  status: 1,
  online: false,
  last_seen_at: 1699900000000,
  createtime: 1700000000000,
};

const sampleAgents = [
  {
    sync_id: "ag-1",
    name: "Alice",
    avatar_color: "#3b82f6",
    avatar_icon: "bot",
    engine: { sync_id: "ep-1", name: "Claude", runtime: "claudecode" },
  },
];

function mockViewport(mobile: boolean) {
  window.matchMedia = vi.fn().mockImplementation((query: string) => ({
    matches: mobile && query.includes("max-width"),
    media: query,
    onchange: null,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    addListener: vi.fn(),
    removeListener: vi.fn(),
    dispatchEvent: vi.fn(),
  }));
}

function renderAt(path: string) {
  window.history.replaceState({}, "", path);
  return render(
    <ThemeProvider>
      <App />
    </ThemeProvider>,
  );
}

interface FixtureOptions {
  portForward?: { enabled: boolean; same_site: boolean };
  devices?: (typeof desktopDevice)[];
  pendingAgentAccess?: boolean;
  webHtml?: string;
  webShareable?: boolean;
  shareContentSha256?: string;
  shareStatus?: "on" | "off";
  shares?: Record<string, unknown>[];
  marketApps?: Record<string, unknown>[];
  onPostLink?: (body: unknown) => { prefix: string; url: string };
  onSharePost?: (body: unknown) => Record<string, unknown>;
  onSharePatch?: (id: string, body: unknown) => Record<string, unknown>;
  onShareContentPut?: (id: string, body: unknown) => Record<string, unknown>;
}

function setupApi(opts: FixtureOptions = {}) {
  const devices = opts.devices ?? [desktopDevice, offlineDevice];
  const webHtml = opts.webHtml ?? "<h1>Web Calculator</h1>";
  const initialShares: Record<string, unknown>[] = opts.shares ?? [
    ...(opts.shareStatus
      ? [
          {
            id: 501,
            kind: "web",
            ref: "web-calc",
            prefix: "s-abc12345678901234567",
            url: "http://s-abc12345678901234567.fw.localhost:8443/",
            status: opts.shareStatus,
            has_password: false,
            expires_at: 0,
            open_count: 3,
            content_sha256: opts.shareContentSha256 ?? sha256Hex(webHtml),
          },
        ]
      : []),
  ];
  let currentShares = [...initialShares];

  mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
    if (path === "/v1/auth/me") {
      return { ...signedInMe, port_forward: opts.portForward };
    }
    if (path === "/v1/devices") return { devices };
    if (path === "/v1/workspace/agents") return { agents: sampleAgents };
    if (path === "/v1/agent-sessions/attention-count") {
      return { needs_attention: 0, needs_attention_online: 0, unread: 0 };
    }
    if (path === "/v1/release/latest") return { available: false };
    if (path === "/v1/devices/facts") {
      return {
        devices: [
          {
            device_id: desktopDevice.id,
            fingerprint: desktopDevice.fingerprint,
            name: desktopDevice.display_name,
            kind: desktopDevice.kind,
            reported: true,
            reported_at: 1700000000000,
            report: {
              apps: [
                {
                  id: "status-panel",
                  name: "Status Panel",
                  description: "Monitors URLs",
                  version: "1.0.0",
                  kind: "program",
                  state: "running",
                  source: "index",
                  autostart: true,
                  uses_agents: true,
                  visitor_aware: true,
                  entry: "/panel",
                  agent_access: {
                    enabled: false,
                    agent_sync_ids: [],
                    pending: Boolean(opts.pendingAgentAccess),
                  },
                },
              ],
            },
          },
          {
            device_id: offlineDevice.id,
            fingerprint: offlineDevice.fingerprint,
            name: offlineDevice.display_name,
            kind: offlineDevice.kind,
            reported: true,
            reported_at: 1699900000000,
            report: {
              apps: [
                {
                  id: "nightly-runner",
                  name: "Nightly Runner",
                  description: "Offline device app",
                  version: "0.2.0",
                  kind: "program",
                  state: "running",
                  source: "git",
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
            version: 3,
            updated_at: 1700000000000,
            payload: {
              name: "Cost Calc",
              icon: "calculator",
              html: webHtml,
              origin_conversation_id: "conv-1",
              shareable: opts.webShareable,
            },
          },
        ],
      };
    }
    if (path === "/v1/app-shares" && !init?.method) {
      return { shares: currentShares };
    }
    if (path.startsWith("/v1/app-shares/by-ref")) {
      const url = new URL(`http://test${path}`);
      const kind = url.searchParams.get("kind");
      const ref = url.searchParams.get("ref");
      const fp = url.searchParams.get("device_fingerprint") ?? "";
      const found = currentShares.find(
        (s) =>
          s.kind === kind &&
          s.ref === ref &&
          (kind === "web" || (s.device_fingerprint ?? "") === fp),
      );
      if (!found) {
        throw new ApiError(APP_SHARE_CODES.AppShareNotFound, "not found", 404);
      }
      return { share: found };
    }
    if (path === "/v1/app-shares" && init?.method === "POST") {
      const body = JSON.parse(String(init.body));
      const created = opts.onSharePost
        ? opts.onSharePost(body)
        : {
            id: 501,
            kind: body.kind,
            ref: body.ref,
            device_fingerprint: body.device_fingerprint ?? "",
            mapping_id: body.mapping_id ?? 0,
            prefix: "s-abc12345678901234567",
            url: "http://s-abc12345678901234567.fw.localhost:8443/",
            status: "on",
            has_password: Boolean(body.password),
            expires_at: 0,
            open_count: 0,
            content_sha256: body.html ? sha256Hex(body.html) : "",
          };
      currentShares = [created];
      return { share: created };
    }
    if (path.startsWith("/v1/app-shares/") && init?.method === "PATCH") {
      const id = path.split("/").pop()!;
      const body = JSON.parse(String(init.body));
      const updated = opts.onSharePatch
        ? opts.onSharePatch(id, body)
        : {
            ...(currentShares[0] ?? {}),
            status: body.status ?? "on",
          };
      currentShares = [updated];
      return { share: updated };
    }
    if (path.endsWith("/content") && init?.method === "PUT") {
      const id = path.split("/")[3];
      const body = JSON.parse(String(init.body));
      const updated = opts.onShareContentPut
        ? opts.onShareContentPut(id, body)
        : {
            ...(currentShares[0] ?? {}),
            content_sha256: sha256Hex(body.html),
          };
      currentShares = [updated];
      return { share: updated };
    }
    if (path === "/v1/port-forwards/links" && init?.method === "POST") {
      const body = JSON.parse(String(init.body));
      return opts.onPostLink
        ? opts.onPostLink(body)
        : {
            prefix: "abcd234567ef",
            url: "http://abcd234567ef.fw.localhost:8443/",
          };
    }
    if (path === "/v1/workspace/projects") return { projects: [] };
    if (path.startsWith("/v1/agent-sessions")) {
      return { sessions: [], total: 0, has_more: false };
    }
    if (path === "/v1/workspace/plugin-sources") return { sources: [] };
    if (path === "/v1/workspace/plugins") return { plugins: [] };
    if (path === "/v1/market/official") {
      return {
        catalog: {
          plugins: [],
          apps: opts.marketApps ?? [
            {
              id: "status-panel",
              name: "Status Panel",
              version: "1.0.0",
              description: "Uptime monitor",
              app_kind: "program",
              path: "apps/status-panel",
            },
            {
              id: "calc-web",
              name: "Budget Calculator",
              version: "1.0.0",
              description: "Single-file web calculator",
              app_kind: "web",
              path: "apps/calc-web",
            },
          ],
        },
        fetchedAt: 1700000000000,
        stale: false,
      };
    }
    throw new Error(`unexpected api call: ${path}`);
  });
}

const defaultDesktopProtoApps = [
  {
    id: "status-panel",
    name: "Status Panel",
    description: "Monitors URLs",
    version: "1.0.0",
    kind: "program",
    state: "running",
    source: "index",
    autostart: true,
    usesAgents: true,
    visitorAware: true,
    entry: "/panel",
    agentAccess: {
      enabled: false,
      agentSyncIds: [],
      pending: false,
    },
  },
];

describe("Console Apps page (/apps, /apps/:appId, /apps/web/:appId)", () => {
  beforeEach(async () => {
    vi.clearAllMocks();
    deviceRoster.invalidate();
    deviceFactsRoster.invalidate();
    mockViewport(false);
    await i18n.changeLanguage("en");
    mockedWithRelayClient.mockImplementation(async (_t, fn) =>
      fn({
        request: vi.fn(async (method) => {
          if (method === rpcMethods.appList) {
            return { apps: defaultDesktopProtoApps };
          }
          if (method === rpcMethods.appOpen) {
            return { mappingId: 77n, localPort: 3456, path: "/panel" };
          }
          if (method === rpcMethods.appAgentAnswer) {
            return {
              app: {
                id: "status-panel",
                name: "Status Panel",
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
          if (method === rpcMethods.appInstall) {
            return {
              app: {
                id: "installed-app",
                name: "Installed App",
                kind: "program",
                state: "running",
              },
            };
          }
          return {};
        }),
      } as never),
    );
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("renders AppsView on /apps with multi-device program apps + synced web apps and hides local directory add option", async () => {
    setupApi();
    renderAt("/apps");

    expect(await screen.findByText("Status Panel")).toBeTruthy();
    expect(screen.getByText("Nightly Runner")).toBeTruthy();
    expect(screen.getByText("Cost Calc")).toBeTruthy();

    // 侧栏主导航包含 Apps -> /apps。
    const nav = screen.getByRole("navigation");
    expect(
      within(nav).getByRole("link", { name: "Apps" }).getAttribute("href"),
    ).toBe("/apps");

    // 添加菜单不显示「登记本地目录」。
    const addBtn = screen.getByRole("button", { name: /add|添加/i });
    fireEvent.pointerDown(addBtn);
    fireEvent.click(addBtn);
    expect(screen.queryByText(/local directory|登记本地目录/i)).toBeNull();
  });

  it("从别处带着「先看设置」过来：直接停在设置页签", async () => {
    setupApi();
    window.history.replaceState(
      { usr: { appTab: "settings" } },
      "",
      `/apps/${encodeURIComponent(encodeProgramAppId("fp-desktop", "status-panel"))}`,
    );
    render(
      <ThemeProvider>
        <App />
      </ThemeProvider>,
    );
    const tab = await screen.findByRole("tab", { name: "Settings" });
    expect(tab.getAttribute("aria-selected")).toBe("true");
  });

  /** 设备上的应用都在跑，`APP_OPEN` 给出 `/panel`。 */
  function serveRunningApp() {
    mockedWithRelayClient.mockImplementation(async (_t, fn) =>
      fn({
        request: vi.fn(async (method) => {
          if (method === rpcMethods.appList) {
            return { apps: defaultDesktopProtoApps };
          }
          if (method === rpcMethods.appOpen) {
            return { mappingId: 99n, localPort: 4000, path: "/panel" };
          }
          return {};
        }),
      } as never),
    );
  }

  it.each([
    ["宽屏", false],
    ["手机", true],
  ])(
    "转发域与控制台同站时，程序应用直接显示在「界面」页签里（%s）",
    async (_name, mobile) => {
      mockViewport(mobile);
      setupApi({ portForward: { enabled: true, same_site: true } });
      serveRunningApp();
      const openSpy = vi.spyOn(window, "open").mockReturnValue(null);

      renderAt(
        `/apps/${encodeURIComponent(encodeProgramAppId("fp-desktop", "status-panel"))}`,
      );

      const frame = await screen.findByTitle("Status Panel");
      expect(frame.tagName).toBe("IFRAME");
      expect(frame.getAttribute("src")).toBe(
        "http://abcd234567ef.fw.localhost:8443/panel",
      );
      expect(openSpy).not.toHaveBeenCalled();
      // 想单独看仍可在新标签页打开。
      expect(
        screen.getByRole("button", { name: /Open in new tab/i }),
      ).toBeTruthy();
    },
  );

  it.each([
    ["不同站", { enabled: true, same_site: false }],
    ["没有开启转发", { enabled: false, same_site: false }],
  ])("%s时不内嵌，只给新标签页的入口", async (_name, portForward) => {
    setupApi({ portForward });
    serveRunningApp();

    renderAt(
      `/apps/${encodeURIComponent(encodeProgramAppId("fp-desktop", "status-panel"))}`,
    );

    await screen.findByRole("button", { name: /Open in new tab/i });
    expect(screen.queryByTitle("Status Panel")).toBeNull();
    expect(mockedApi).not.toHaveBeenCalledWith(
      "/v1/port-forwards/links",
      expect.anything(),
    );
  });

  it("opens a running program app in a new tab synchronously before awaiting APP_OPEN + port-forward link", async () => {
    setupApi({ portForward: { enabled: true, same_site: false } });
    const callOrder: string[] = [];
    const fakeTab = {
      location: { href: "" },
      opener: window as unknown,
      close: vi.fn(),
    };
    const openSpy = vi.spyOn(window, "open").mockImplementation(() => {
      callOrder.push("window.open");
      return fakeTab as unknown as Window;
    });

    mockedWithRelayClient.mockImplementation(async (_t, fn) =>
      fn({
        request: vi.fn(async (method) => {
          if (method === rpcMethods.appList) {
            return { apps: defaultDesktopProtoApps };
          }
          if (method === rpcMethods.appOpen) {
            callOrder.push("rpc:appOpen");
            return { mappingId: 99n, localPort: 4000, path: "/panel" };
          }
          return {};
        }),
      } as never),
    );

    const progId = encodeProgramAppId("fp-desktop", "status-panel");
    renderAt(`/apps/${encodeURIComponent(progId)}`);

    const openBtn = await screen.findByRole("button", {
      name: /Open in new tab/i,
    });
    fireEvent.click(openBtn);

    await waitFor(() => {
      expect(fakeTab.location.href).toBe(
        "http://abcd234567ef.fw.localhost:8443/panel",
      );
    });
    // 必须先同步打开空白标签页，再 await APP_OPEN，避免被浏览器弹窗拦截。
    expect(callOrder.slice(0, 2)).toEqual(["window.open", "rpc:appOpen"]);
    expect(openSpy).toHaveBeenCalledWith("", "_blank");
  });

  it("renders web app inline SandboxFrame with open-in-new-tab link and standalone /apps/web/:appId sandboxed viewer", async () => {
    setupApi();
    const { unmount } = renderAt("/apps/web-calc");

    await screen.findByText("Cost Calc");
    const newTabLink = screen.getByRole("link", { name: /Open in new tab/i });
    expect(newTabLink.getAttribute("href")).toBe("/apps/web/web-calc");
    expect(newTabLink.getAttribute("target")).toBe("_blank");

    unmount();

    // 独立网页应用查看页渲染隔离框。
    renderAt("/apps/web/web-calc");
    const frame = await screen.findByTitle("Cost Calc");
    expect(frame.tagName).toBe("IFRAME");
    expect(frame.getAttribute("sandbox")).toContain("allow-scripts");
  });

  it("hides every share entry for an app that does not allow sharing", async () => {
    setupApi({ shareStatus: "on", webShareable: false });
    renderAt("/apps/web-calc");

    await screen.findByText("Cost Calc");
    await screen.findByRole("link", { name: /Open in new tab/i });
    expect(screen.queryByRole("button", { name: /share|分享/i })).toBeNull();
  });

  it("supports web app share outdated detection and content snapshot refresh in ShareDialog", async () => {
    const contentPuts: unknown[] = [];
    setupApi({
      webHtml: "<h1>Version 2</h1>",
      shareStatus: "on",
      shareContentSha256: sha256Hex("<h1>Version 1</h1>"),
      onShareContentPut: (_id, body) => {
        contentPuts.push(body);
        return {
          id: 501,
          kind: "web",
          ref: "web-calc",
          prefix: "s-abc12345678901234567",
          url: "http://s-abc12345678901234567.fw.localhost:8443/",
          status: "on",
          has_password: false,
          expires_at: 0,
          open_count: 3,
          content_sha256: sha256Hex("<h1>Version 2</h1>"),
        };
      },
    });
    renderAt("/apps/web-calc");

    await screen.findByText("Cost Calc");
    fireEvent.click(screen.getByRole("button", { name: /shared|已分享/i }));

    const updateBtn = await screen.findByRole("button", {
      name: /update shared content|更新分享内容/i,
    });
    fireEvent.click(updateBtn);

    await waitFor(() => {
      expect(contentPuts).toEqual([{ html: "<h1>Version 2</h1>" }]);
    });
  });

  describe("应用请求使用 Agent", () => {
    /** 设备上那条请求答过之后，再列一次就不在等了。 */
    function setupPendingRequest() {
      setupApi({ pendingAgentAccess: true });
      const answered: unknown[] = [];
      mockedWithRelayClient.mockImplementation(async (_t, fn) =>
        fn({
          request: vi.fn(async (method, payload) => {
            const app = {
              ...defaultDesktopProtoApps[0],
              agentAccess: {
                enabled: answered.length > 0,
                agentSyncIds: answered.length > 0 ? ["ag-1"] : [],
                pending: answered.length === 0,
              },
            };
            if (method === rpcMethods.appAgentAnswer) {
              answered.push(payload);
              return {
                app: {
                  ...app,
                  agentAccess: {
                    enabled: true,
                    agentSyncIds: ["ag-1"],
                    pending: false,
                  },
                },
              };
            }
            if (method === rpcMethods.appList) return { apps: [app] };
            return {};
          }),
        } as never),
      );
      return answered;
    }

    const requestButton = async () => {
      const card = (await screen.findByText("Status Panel")).closest(
        '[data-slot="app-card"]',
      ) as HTMLElement;
      return within(card).findByRole("button", { name: "Review request" });
    };

    it("不自动弹窗：卡片上出现「处理授权」，点了才弹；答完提示就没了", async () => {
      const answered = setupPendingRequest();
      renderAt("/apps");

      const button = await requestButton();
      expect(screen.queryByRole("dialog")).toBeNull();
      fireEvent.click(button);

      const dialog = await screen.findByRole("dialog");
      expect(within(dialog).getByText(/Status Panel/)).toBeTruthy();
      fireEvent.click(within(dialog).getByText("Alice"));
      fireEvent.click(within(dialog).getByRole("button", { name: /^allow$/i }));

      await waitFor(() => {
        expect(answered).toEqual([
          { appId: "status-panel", allow: true, agentSyncIds: ["ag-1"] },
        ]);
      });
      await waitFor(() => {
        expect(screen.queryByRole("dialog")).toBeNull();
        expect(
          screen.queryByRole("button", { name: "Review request" }),
        ).toBeNull();
      });
    });

    it("关掉弹窗不算回答：提示留着，还能再点开", async () => {
      const answered = setupPendingRequest();
      renderAt("/apps");
      fireEvent.click(await requestButton());
      fireEvent.keyDown(await screen.findByRole("dialog"), { key: "Escape" });
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      fireEvent.click(await requestButton());
      expect(await screen.findByRole("dialog")).toBeTruthy();
      expect(answered).toEqual([]);
    });

    it("不在应用页时，导航「应用」上有等授权的条数", async () => {
      setupPendingRequest();
      renderAt("/home/stats");
      const badge = await screen.findByTitle("1 app is waiting for access");
      expect(badge.closest("a")?.getAttribute("href")).toBe("/apps");
    });
  });

  it("navigates to the market's Apps tab when clicking From market on /apps", async () => {
    setupApi();
    renderAt("/apps");

    await screen.findByText("Cost Calc");
    const addBtn = screen.getByRole("button", { name: /add|添加/i });
    fireEvent.pointerDown(addBtn);
    fireEvent.click(addBtn);
    fireEvent.click(
      await screen.findByRole("menuitem", { name: /from market|从市场安装/i }),
    );

    await waitFor(() => {
      expect(window.location.pathname).toBe("/plugins");
      expect(window.location.search).toBe("?view=market&kind=app");
    });
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("mobile viewport reaches /apps from More, and shows a single header in detail", async () => {
    mockViewport(true);
    setupApi();
    renderAt("/apps");

    await screen.findByText("Cost Calc");
    fireEvent.click(
      within(
        screen.getByRole("navigation", { name: "Main navigation" }),
      ).getByRole("link", { name: /^More/ }),
    );
    await waitFor(() => expect(window.location.pathname).toBe("/more"));
    const row = screen.getByRole("link", { name: /^Apps/ });
    expect(row.getAttribute("href")).toBe("/apps");
    fireEvent.click(row);
    await screen.findByText("Cost Calc");

    // 进入详情后隐藏 AppShell 顶栏（不双顶栏）。
    fireEvent.click(screen.getByText("Cost Calc"));
    await waitFor(() =>
      expect(window.location.pathname).toBe("/apps/web-calc"),
    );
    expect(screen.queryByTestId("app-topbar")).toBeNull();
  });

  it("手机：详情的返回退回列表那一格，不再压一条", async () => {
    mockViewport(true);
    setupApi();
    renderAt("/apps");
    const entries = window.history.length;

    fireEvent.click(await screen.findByText("Cost Calc"));
    await waitFor(() =>
      expect(window.location.pathname).toBe("/apps/web-calc"),
    );
    fireEvent.click(screen.getByRole("button", { name: /back/i }));

    await waitFor(() => expect(window.location.pathname).toBe("/apps"));
    expect(window.history.length).toBe(entries + 1);
    expect((window.history.state as { idx?: number }).idx).toBe(0);
  });

  it("deep-linking to unknown /apps/:appId falls back to /apps with a notice", async () => {
    setupApi();
    renderAt("/apps/does-not-exist");

    await waitFor(() => expect(window.location.pathname).toBe("/apps"));
    expect(
      await screen.findByText(/This app could not be found/i),
    ).toBeTruthy();
  });

  it("coalesces burst refresh signals from account channel", async () => {
    let onRefreshHandler: ((type: string) => void) | null = null;
    vi.mocked(startAccountChannel).mockImplementation((opts) => {
      onRefreshHandler = opts.onRefresh;
      return { stop: () => {} };
    });

    setupApi();
    let webAppsCalls = 0;
    const pendingResolvers: Array<(v: unknown) => void> = [];
    const origImpl = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/workspace/web-apps") {
        webAppsCalls += 1;
        if (webAppsCalls > 1) {
          return new Promise((resolve) => {
            pendingResolvers.push(resolve);
          });
        }
      }
      return origImpl(path, init);
    });

    renderAt("/apps");
    await screen.findByText("Cost Calc");
    expect(webAppsCalls).toBe(1);
    expect(onRefreshHandler).not.toBeNull();

    // 触发一次 sync_version 进入在途态，随后在途期间再连发多次信号，合并为最多 1 次排队。
    act(() => {
      onRefreshHandler?.(AccountChannelSyncVersion);
    });
    await waitFor(() => expect(pendingResolvers).toHaveLength(1));
    expect(webAppsCalls).toBe(2);

    for (let i = 0; i < 4; i += 1) {
      act(() => {
        onRefreshHandler?.(
          i % 2 === 0
            ? AccountChannelDevicePresence
            : AccountChannelSyncVersion,
        );
      });
    }
    expect(webAppsCalls).toBe(2);

    await act(async () => {
      pendingResolvers[0]({ web_apps: [] });
    });
    await waitFor(() => expect(pendingResolvers).toHaveLength(2));
    expect(webAppsCalls).toBe(3);

    await act(async () => {
      pendingResolvers[1]({ web_apps: [] });
    });
    expect(webAppsCalls).toBe(3);
  });

  it("F: presence events refresh devices/facts without refetching /v1/workspace/web-apps; sync_version refetches web apps", async () => {
    let onRefreshHandler: ((type: string | null) => void) | null = null;
    vi.mocked(startAccountChannel).mockImplementation((opts) => {
      onRefreshHandler = opts.onRefresh;
      return { stop: () => {} };
    });

    setupApi();
    let webAppsCalls = 0;
    let factsCalls = 0;
    const origImpl = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/workspace/web-apps") webAppsCalls += 1;
      if (path === "/v1/devices/facts") factsCalls += 1;
      return origImpl(path, init);
    });

    renderAt("/apps");
    await screen.findByText("Cost Calc");
    expect(webAppsCalls).toBe(1);
    expect(factsCalls).toBe(1);

    // 仅收到 device_presence：刷新 devices/facts/APP_LIST，不得重拉网页应用 HTML。
    act(() => {
      onRefreshHandler?.(AccountChannelDevicePresence);
    });
    await waitFor(() => expect(factsCalls).toBe(2));
    expect(webAppsCalls).toBe(1);

    // 收到 sync_version：重拉网页应用。
    act(() => {
      onRefreshHandler?.(AccountChannelSyncVersion);
    });
    await waitFor(() => expect(webAppsCalls).toBe(2));
  });

  it("D: when /v1/app-shares fails on first load, renders list without claiming not shared", async () => {
    setupApi();
    const origImpl = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/app-shares" && !init?.method) {
        throw new ApiError(500, "shares unavailable", 500);
      }
      return origImpl(path, init);
    });

    renderAt("/apps");
    expect(await screen.findByText("Cost Calc")).toBeTruthy();
    expect(screen.queryByText(/not shared|未分享/i)).toBeNull();
  });

  it("有设备应答慢时，已经到手的应用先显示出来，不整页等骨架", async () => {
    setupApi({ devices: [desktopDevice] });
    let answer!: (val: unknown) => void;
    mockedWithRelayClient.mockImplementation(async (_target, fn) =>
      fn({
        request: vi.fn(() => new Promise((resolve) => (answer = resolve))),
      } as never),
    );
    renderAt("/apps");

    // 上限要明显短于慢设备的 3 秒预算，否则测不出是不是等满了才画。
    expect(
      await screen.findByText("Cost Calc", {}, { timeout: 1_500 }),
    ).toBeTruthy();
    expect(screen.getByText("Status Panel")).toBeTruthy();
    expect(document.querySelector('[aria-busy="true"]')).toBeNull();

    await act(async () => {
      answer({
        apps: [
          {
            id: "late-app",
            name: "Late App",
            kind: "program",
            state: "running",
          },
        ],
      });
    });
    expect(await screen.findByText("Late App")).toBeTruthy();
    expect(screen.queryByText("Status Panel")).toBeNull();
  });

  it("holds loading instead of bouncing to not-found until target online device answers APP_LIST", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      setupApi({ devices: [desktopDevice] });
      let resolveAppList!: (val: unknown) => void;
      mockedWithRelayClient.mockImplementation(async (_target, fn) =>
        fn({
          request: vi.fn((method) => {
            if (method === rpcMethods.appList) {
              return new Promise((resolve) => {
                resolveAppList = resolve;
              });
            }
            return Promise.resolve({});
          }),
        } as never),
      );

      const newAppId = encodeProgramAppId("fp-desktop", "fresh-app");
      renderAt(`/apps/${encodeURIComponent(newAppId)}`);

      // 超过 3 秒预算后，listApps 会先以空 facts 返回，但 fp-desktop 尚未应答 APP_LIST：
      // 必须留在详情 URL 并显示加载态，不能误跳回 /apps 报找不到。
      await act(async () => {
        await vi.advanceTimersByTimeAsync(3_500);
      });
      expect(window.location.pathname).toBe(
        `/apps/${encodeURIComponent(newAppId)}`,
      );
      expect(screen.queryByText(/This app could not be found/i)).toBeNull();
      expect(document.querySelector('[aria-busy="true"]')).toBeTruthy();

      // 设备晚到应答包含新安装的应用后，直接展示该应用详情。
      await act(async () => {
        resolveAppList({
          apps: [
            {
              id: "fresh-app",
              name: "Fresh Installed App",
              description: "Just installed",
              version: "1.0.0",
              kind: "program",
              state: "running",
              source: "https://github.com/agentre-hub/extensions",
              autostart: true,
              usesAgents: false,
              visitorAware: false,
              entry: "/",
            },
          ],
        });
      });

      expect(
        await screen.findByRole("heading", {
          level: 1,
          name: "Fresh Installed App",
        }),
      ).toBeTruthy();
      expect(window.location.pathname).toBe(
        `/apps/${encodeURIComponent(newAppId)}`,
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it("bounces to not-found once target online device answers APP_LIST without the app", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      setupApi({ devices: [desktopDevice] });
      let resolveAppList!: (val: unknown) => void;
      mockedWithRelayClient.mockImplementation(async (_target, fn) =>
        fn({
          request: vi.fn((method) => {
            if (method === rpcMethods.appList) {
              return new Promise((resolve) => {
                resolveAppList = resolve;
              });
            }
            return Promise.resolve({});
          }),
        } as never),
      );

      const missingId = encodeProgramAppId("fp-desktop", "really-missing");
      renderAt(`/apps/${encodeURIComponent(missingId)}`);

      await act(async () => {
        await vi.advanceTimersByTimeAsync(3_500);
      });
      expect(window.location.pathname).toBe(
        `/apps/${encodeURIComponent(missingId)}`,
      );

      await act(async () => {
        resolveAppList({ apps: [] });
      });

      await waitFor(() => expect(window.location.pathname).toBe("/apps"));
      expect(
        await screen.findByText(/This app could not be found/i),
      ).toBeTruthy();
    } finally {
      vi.useRealTimers();
    }
  });

  it("createWithAgent opens new conversation flow (/chat?compose=1)", async () => {
    setupApi();
    renderAt("/apps");

    await screen.findByText("Cost Calc");
    const addBtn = screen.getByRole("button", { name: /add|添加/i });
    fireEvent.pointerDown(addBtn);
    fireEvent.click(addBtn);
    fireEvent.click(
      await screen.findByRole("menuitem", {
        name: /ask an agent|let an agent|让 agent 做一个/i,
      }),
    );

    expect(await screen.findByTestId("draft-session")).toBeTruthy();
  });

  it("WebAppViewer button fills new conversation draft with source and opens /chat?compose=1", async () => {
    setupApi();
    const putSpy = vi.spyOn(draftStore, "put").mockResolvedValue(undefined);
    vi.spyOn(draftStore, "get").mockResolvedValue(undefined);

    renderAt("/apps/web/web-calc");
    const iframe = (await screen.findByTitle("Cost Calc")) as HTMLIFrameElement;
    const ownWin = { postMessage: vi.fn() };
    Object.defineProperty(iframe, "contentWindow", {
      configurable: true,
      value: ownWin,
    });

    fireEvent.pointerDown(iframe);
    await act(async () => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: "null",
          data: {
            jsonrpc: "2.0",
            id: 1,
            method: "ui/message",
            params: {
              role: "user",
              content: [{ type: "text", text: "Run calculation" }],
            },
          },
          source: ownWin as unknown as MessageEventSource,
        }),
      );
    });

    await waitFor(() => {
      expect(putSpy).toHaveBeenCalledWith(NEW_CONVERSATION_DRAFT_KEY, {
        text: "Run calculation",
        images: [],
        source: "Cost Calc",
      });
    });
    expect(await screen.findByTestId("draft-session")).toBeTruthy();
  });
});

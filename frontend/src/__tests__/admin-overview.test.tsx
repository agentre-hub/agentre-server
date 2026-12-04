/**
 * 管理后台 · 概览（规格「概览」）：四个统计、客户端版本分布、服务状态、最近的管理操作。
 * 四块各取各的数：某一块失败只让那一块显示错误与重试，其余照常。
 *
 * 数据全部虚构；网络层用 fetch 桩，响应形状与 /v1/admin/overview/*、/v1/admin/audit 一致。
 */
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import i18n from "@/i18n";
import Overview from "@/pages/admin/Overview";
import { ThemeProvider } from "@agentre-hub/agentre-ui";

const { adminMe } = vi.hoisted(() => ({
  adminMe: {
    user_id: 1,
    email: "admin@agentre.dev",
    display_name: "Admin User",
    avatar_url: "",
    github_login: "admin",
    csrf_token: "t",
    is_admin: true,
  },
}));

vi.mock("@/hooks/use-me", () => ({
  useMe: () => ({
    me: adminMe,
    status: "ready",
    attempt: 0,
    inFlight: false,
    retry: () => {},
  }),
  abandonMe: () => {},
  invalidateMe: () => {},
  retryMe: () => {},
}));

// 外壳的用户菜单订阅账号通道；这里不建真实 websocket。
vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return {
    ...actual,
    startAccountChannel: vi.fn(() => ({ stop: () => {} })),
  };
});

const CREATED = Date.UTC(2024, 10, 5, 6, 7);

const STATS = {
  accounts: { total: 128, new_7d: 3 },
  devices: { online: 7, total: 9 },
  forwards: 4,
  banned: 2,
};

const VERSIONS = {
  release_check: true,
  latest: { known: true, version: "0.9.5" },
  groups: [
    { kind: "desktop", version: "0.9.4", count: 2 },
    { kind: "desktop", version: "0.9.5", count: 6 },
    { kind: "desktop", version: "dev", count: 1 },
    { kind: "agentred", version: "0.9.3", count: 1 },
    { kind: "agentred", version: "0.9.5", count: 4 },
  ],
};

const SERVICE = {
  version: "0.9.4",
  release_check: true,
  latest: { known: true, version: "0.9.5" },
  db: "ok",
  redis: "down",
  public_url: "https://hub.example.com",
  key: { configured: true, source: "config", file: "" },
  old_keys: 0,
  github: true,
};

const RECENT = {
  items: [
    {
      id: 12,
      created_at: CREATED,
      actor: { id: 7, name: "Ada Admin", email: "ada@example.com" },
      action: "ban",
      object: { type: "account", id: "42", name: "Bob" },
      ip: "203.0.113.7",
      detail: { reason: "Spam" },
    },
  ],
  total: 1,
  actors: [{ id: 7, name: "Ada Admin" }],
};

const fetchMock = vi.fn();

/** api() 只读 status / ok / json()，不必造一个完整的 Response。 */
function jsonResponse(
  data: unknown,
  status = 200,
  code = 0,
  msg = "ok",
): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => ({ code, msg, data }),
  } as Response;
}

function requestPath(input: RequestInfo | URL): string {
  return new URL(String(input), "http://localhost").pathname;
}

function defaultResponse(input: RequestInfo | URL): Response | null {
  const path = requestPath(input);
  if (path === "/v1/admin/overview/stats") return jsonResponse(STATS);
  if (path === "/v1/admin/overview/versions") return jsonResponse(VERSIONS);
  if (path === "/v1/admin/overview/service") return jsonResponse(SERVICE);
  if (path === "/v1/admin/audit") return jsonResponse(RECENT);
  return null;
}

function renderOverview() {
  return render(
    <ThemeProvider>
      <MemoryRouter initialEntries={["/admin/overview"]}>
        <Routes>
          <Route path="/admin/overview" element={<Overview />} />
        </Routes>
      </MemoryRouter>
    </ThemeProvider>,
  );
}

const originalClipboard = Object.getOwnPropertyDescriptor(
  navigator,
  "clipboard",
);

beforeEach(async () => {
  await i18n.changeLanguage("en");
  fetchMock.mockReset();
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  if (originalClipboard)
    Object.defineProperty(navigator, "clipboard", originalClipboard);
  else Reflect.deleteProperty(navigator, "clipboard");
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("admin overview", () => {
  it("Given counts, When the page renders, Then the four tiles show the totals and the 7-day subtitle", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const response = defaultResponse(input);
      if (!response) throw new Error(`unexpected fetch ${requestPath(input)}`);
      return response;
    });
    renderOverview();

    const stats = await screen.findByTestId("overview-stats");
    const accounts = await within(stats).findByTestId("tile-accounts");
    expect(within(accounts).getByTestId("metric-value").textContent).toBe(
      "128",
    );
    expect(within(accounts).getByTestId("metric-sub").textContent).toBe(
      "3 new in 7 days",
    );

    const devices = within(stats).getByTestId("tile-devices");
    expect(within(devices).getByTestId("metric-value").textContent).toBe("7");
    expect(within(devices).getByTestId("metric-unit").textContent).toBe("/ 9");

    expect(
      within(within(stats).getByTestId("tile-forwards")).getByTestId(
        "metric-value",
      ).textContent,
    ).toBe("4");
    expect(
      within(within(stats).getByTestId("tile-banned")).getByTestId(
        "metric-value",
      ).textContent,
    ).toBe("2");
  });

  it("Given the latest release is known, Then only comparable older versions are tagged outdated and dev builds never are", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const response = defaultResponse(input);
      if (!response) throw new Error(`unexpected fetch ${requestPath(input)}`);
      return response;
    });
    renderOverview();

    const desktop = await screen.findByTestId("version-group-desktop");
    expect(within(desktop).getByText("Latest 0.9.5")).toBeTruthy();

    expect(
      within(screen.getByTestId("version-desktop-0.9.4")).getByText("Outdated"),
    ).toBeTruthy();
    expect(
      within(screen.getByTestId("version-desktop-0.9.5")).queryByText(
        "Outdated",
      ),
    ).toBeNull();
    expect(
      within(screen.getByTestId("version-desktop-dev")).queryByText("Outdated"),
    ).toBeNull();
    expect(
      within(screen.getByTestId("version-agentred-0.9.3")).getByText(
        "Outdated",
      ),
    ).toBeTruthy();

    expect(within(desktop).getByText("6 devices")).toBeTruthy();
    expect(
      within(screen.getByTestId("version-group-agentred")).getByText(
        "Latest 0.9.5",
      ),
    ).toBeTruthy();
  });

  it("Given the latest release is unknown, Then no version is tagged and no latest label is shown", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const path = requestPath(input);
      if (path === "/v1/admin/overview/versions")
        return jsonResponse({
          ...VERSIONS,
          release_check: false,
          latest: { known: false, version: "" },
        });
      const response = defaultResponse(input);
      if (!response) throw new Error(`unexpected fetch ${path}`);
      return response;
    });
    renderOverview();

    const versions = await screen.findByTestId("overview-versions");
    await within(versions).findByTestId("version-group-desktop");
    expect(within(versions).queryByText("Outdated")).toBeNull();
    expect(within(versions).queryByText(/^Latest /)).toBeNull();
  });

  it("Given a key from deployment config, When the service card renders, Then rows show status and the key source without a backup line or old keys", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const response = defaultResponse(input);
      if (!response) throw new Error(`unexpected fetch ${requestPath(input)}`);
      return response;
    });
    renderOverview();

    const service = await screen.findByTestId("overview-service");
    expect(within(service).getByText("Server version")).toBeTruthy();
    expect(within(service).getByText("0.9.4")).toBeTruthy();
    expect(within(service).getByText("Latest release")).toBeTruthy();
    expect(within(service).getByText("0.9.5")).toBeTruthy();
    expect(within(service).getByText("Public URL")).toBeTruthy();
    expect(within(service).getByText("https://hub.example.com")).toBeTruthy();
    expect(within(service).getByText("Database")).toBeTruthy();
    expect(within(service).getByText("OK")).toBeTruthy();
    expect(within(service).getByText("Redis")).toBeTruthy();
    expect(within(service).getByText("Unreachable")).toBeTruthy();
    expect(within(service).getByText("Encryption key")).toBeTruthy();
    expect(within(service).getByText("From deployment config")).toBeTruthy();
    expect(within(service).queryByTestId("overview-key-backup")).toBeNull();
    expect(within(service).queryByText("Old keys")).toBeNull();
    expect(within(service).getByText("GitHub sign-in")).toBeTruthy();
  });

  it("Given an auto-generated key file and old keys, Then the backup line names the file, copies its path and old keys are shown", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText },
    });
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const path = requestPath(input);
      if (path === "/v1/admin/overview/service")
        return jsonResponse({
          ...SERVICE,
          key: {
            configured: true,
            source: "file",
            file: "data/secret.key",
          },
          old_keys: 2,
          github: false,
        });
      const response = defaultResponse(input);
      if (!response) throw new Error(`unexpected fetch ${path}`);
      return response;
    });
    renderOverview();

    const service = await screen.findByTestId("overview-service");
    expect(within(service).getByText("Auto-generated key file")).toBeTruthy();
    const backup = within(service).getByTestId("overview-key-backup");
    expect(backup.textContent).toContain(
      "Back this up separately from the database:",
    );
    expect(within(backup).getByText("data/secret.key")).toBeTruthy();
    expect(within(service).getByText("Old keys")).toBeTruthy();
    expect(within(service).getByText("2 keys, can be removed")).toBeTruthy();
    expect(within(service).getByText("Not configured")).toBeTruthy();

    fireEvent.click(within(backup).getByRole("button", { name: "Copy path" }));
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith("data/secret.key"),
    );
  });

  it("Given release checks are off, Then the latest release says not checked", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const path = requestPath(input);
      if (path === "/v1/admin/overview/service")
        return jsonResponse({
          ...SERVICE,
          release_check: false,
          latest: { known: false, version: "" },
        });
      const response = defaultResponse(input);
      if (!response) throw new Error(`unexpected fetch ${path}`);
      return response;
    });
    renderOverview();

    const service = await screen.findByTestId("overview-service");
    expect(within(service).getByText("Latest release")).toBeTruthy();
    expect(within(service).getByText("Not checked")).toBeTruthy();
  });

  it("Given one endpoint fails, Then only that block shows an error and retry loads just it", async () => {
    let statsCalls = 0;
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const path = requestPath(input);
      if (path === "/v1/admin/overview/stats") {
        statsCalls += 1;
        return statsCalls === 1
          ? jsonResponse(null, 500, 500, "boom")
          : jsonResponse(STATS);
      }
      const response = defaultResponse(input);
      if (!response) throw new Error(`unexpected fetch ${path}`);
      return response;
    });
    renderOverview();

    const stats = await screen.findByTestId("overview-stats");
    expect(
      await within(stats).findByText(/Couldn't load the overview stats/),
    ).toBeTruthy();
    expect(within(stats).queryByTestId("tile-accounts")).toBeNull();

    // 其余三块照常显示。
    expect(await screen.findByTestId("version-desktop-0.9.5")).toBeTruthy();
    const service = await screen.findByTestId("overview-service");
    expect(within(service).getByText("Server version")).toBeTruthy();
    const recent = await screen.findByTestId("overview-recent");
    expect(within(recent).getByText("Ban")).toBeTruthy();

    fireEvent.click(within(stats).getByRole("button", { name: "Retry" }));

    expect(await within(stats).findByTestId("tile-accounts")).toBeTruthy();
    expect(within(stats).queryByRole("alert")).toBeNull();
    expect(statsCalls).toBe(2);
  });

  it("Given a settings change among recent actions, Then the row names the section as the audit page does, not the raw id", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const path = requestPath(input);
      if (path === "/v1/admin/audit")
        return jsonResponse({
          items: [
            {
              id: 20,
              created_at: CREATED,
              actor: { id: 7, name: "Ada Admin", email: "ada@example.com" },
              action: "update_settings",
              object: { type: "settings", id: "network", name: "network" },
              ip: "203.0.113.7",
              detail: {
                section: "network",
                changes: [
                  {
                    field: "port_forward_domain",
                    before: "",
                    after: "fw.example.com",
                  },
                ],
              },
            },
          ],
          total: 1,
          actors: [{ id: 7, name: "Ada Admin" }],
        });
      const response = defaultResponse(input);
      if (!response) throw new Error(`unexpected fetch ${path}`);
      return response;
    });
    renderOverview();

    const recent = await screen.findByTestId("overview-recent");
    expect(await within(recent).findByText(/Network/)).toBeTruthy();
    expect(within(recent).queryByText(/network/)).toBeNull();

    await i18n.changeLanguage("zh-CN");
    expect(await within(recent).findByText(/网络/)).toBeTruthy();
    expect(within(recent).queryByText(/network/)).toBeNull();
  });

  it("Given a kind without devices, Then its column says there are none; with both kinds present it does not", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const path = requestPath(input);
      if (path === "/v1/admin/overview/versions")
        return jsonResponse({
          ...VERSIONS,
          groups: [{ kind: "agentred", version: "0.9.5", count: 4 }],
        });
      const response = defaultResponse(input);
      if (!response) throw new Error(`unexpected fetch ${path}`);
      return response;
    });
    renderOverview();

    const desktop = await screen.findByTestId("version-group-desktop");
    expect(
      await within(desktop).findByTestId("version-empty-desktop"),
    ).toBeTruthy();
    expect(within(desktop).getByText("No devices")).toBeTruthy();
    expect(
      within(screen.getByTestId("version-group-agentred")).queryByTestId(
        "version-empty-agentred",
      ),
    ).toBeNull();

    await i18n.changeLanguage("zh-CN");
    expect(await within(desktop).findByText("没有设备")).toBeTruthy();
  });

  it("Given both kinds have devices, Then neither column shows an empty line", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const response = defaultResponse(input);
      if (!response) throw new Error(`unexpected fetch ${requestPath(input)}`);
      return response;
    });
    renderOverview();

    const versions = await screen.findByTestId("overview-versions");
    await within(versions).findByTestId("version-group-desktop");
    expect(within(versions).queryByTestId("version-empty-desktop")).toBeNull();
    expect(within(versions).queryByTestId("version-empty-agentred")).toBeNull();
    expect(within(versions).queryByText("No devices")).toBeNull();
  });

  it("Given recent actions, Then five-request paging is used and view all links to the audit log", async () => {
    const urls: string[] = [];
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      urls.push(String(input));
      const response = defaultResponse(input);
      if (!response) throw new Error(`unexpected fetch ${requestPath(input)}`);
      return response;
    });
    renderOverview();

    const recent = await screen.findByTestId("overview-recent");
    const viewAll = within(recent).getByRole("link", { name: "View all" });
    expect(viewAll.getAttribute("href")).toBe("/admin/audit");
    expect(within(recent).getByText("Ada Admin")).toBeTruthy();
    expect(within(recent).getByText("Ban")).toBeTruthy();
    expect(within(recent).getByText("Bob")).toBeTruthy();
    expect(within(recent).getByText(/Nov 5, 2024/)).toBeTruthy();

    const auditUrl = urls.find((url) => url.includes("/v1/admin/audit"));
    expect(auditUrl).toBeTruthy();
    const query = new URL(auditUrl!, "http://localhost").searchParams;
    expect(query.get("page")).toBe("1");
    expect(query.get("page_size")).toBe("5");
  });
});

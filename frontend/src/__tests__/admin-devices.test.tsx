/**
 * 管理后台 · 全站设备（规格「设备」）：搜索、类型 / 状态 / 版本筛选、服务端分页、
 * 「旧版本」标记（最新版未知与 dev 构建都不标）、所属账号链接、撤销确认，以及
 * 在线态筛选过宽时服务端的 400 提示。
 *
 * 数据全部虚构；网络层用 fetch 桩，响应形状与 task 24 的接口一致。
 */
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "sonner";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import i18n from "@/i18n";
import Devices from "@/pages/admin/Devices";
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

const DAY = 86_400_000;
const CREATED = Date.UTC(2024, 10, 5, 6, 7);
const SEEN = Date.now() - 3 * DAY;

const ITEMS = [
  {
    id: 11,
    name: "studio",
    kind: "desktop",
    platform: "darwin/arm64",
    version: "0.9.4",
    owner: { id: 2, name: "Bob", email: "bob@example.com" },
    online: true,
    last_seen_at: SEEN,
    created_at: CREATED,
  },
  {
    id: 12,
    name: "build-01",
    kind: "agentred",
    platform: "linux/amd64",
    version: "0.9.5",
    owner: { id: 3, name: "Wei", email: "wei@example.com" },
    online: false,
    last_seen_at: SEEN,
    created_at: CREATED,
  },
  {
    id: 13,
    name: "dev-box",
    kind: "desktop",
    platform: "linux/amd64",
    version: "dev",
    owner: { id: 2, name: "Bob", email: "bob@example.com" },
    online: false,
    last_seen_at: SEEN,
    created_at: CREATED,
  },
];

const VERSIONS = [
  { kind: "desktop", version: "0.9.4", count: 1 },
  { kind: "desktop", version: "dev", count: 1 },
  { kind: "agentred", version: "0.9.5", count: 1 },
];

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

function devicesResponse(
  items = ITEMS,
  total = ITEMS.length,
  latest = { known: true, version: "0.9.5" },
) {
  return jsonResponse({ items, total, versions: VERSIONS, latest });
}

function LocationProbe() {
  const { pathname, search } = useLocation();
  return <div data-testid="where">{`${pathname}${search}`}</div>;
}

function renderDevices(initial = "/admin/devices") {
  return render(
    <ThemeProvider>
      <MemoryRouter initialEntries={[initial]}>
        <LocationProbe />
        <Routes>
          <Route path="/admin/devices" element={<Devices />} />
        </Routes>
      </MemoryRouter>
    </ThemeProvider>,
  );
}

function lastUrl(): string {
  const call = fetchMock.mock.calls.at(-1);
  return typeof call?.[0] === "string" ? call[0] : "";
}

function lastQuery(): URLSearchParams {
  return new URL(lastUrl(), "http://localhost").searchParams;
}

function where(): string {
  return screen.getByTestId("where").textContent ?? "";
}

function requestPath(input: RequestInfo | URL): string {
  return new URL(String(input), "http://localhost").pathname;
}

const originalMatchMedia = window.matchMedia;

function mockMobileViewport() {
  window.matchMedia = ((query: string) => ({
    matches: query.includes("max-width: 767px"),
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  window.history.replaceState(null, "");
  fetchMock.mockReset();
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  window.matchMedia = originalMatchMedia;
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("admin devices", () => {
  it("Given devices exist, When the list renders, Then every column is there and only comparable older versions carry the tag", async () => {
    fetchMock.mockResolvedValue(devicesResponse());
    renderDevices();

    const table = await screen.findByTestId("admin-devices-table");
    for (const label of [
      "Device",
      "Type",
      "Version",
      "Account",
      "Status",
      "Last online",
      "Registered",
    ]) {
      expect(
        within(table).getByRole("columnheader", { name: label }),
      ).toBeTruthy();
    }

    expect(screen.getAllByTestId(/^device-row-/)).toHaveLength(3);

    const studio = screen.getByTestId("device-row-11");
    expect(within(studio).getByText("studio")).toBeTruthy();
    expect(within(studio).getByText("darwin/arm64")).toBeTruthy();
    expect(within(studio).getByText("Desktop")).toBeTruthy();
    expect(within(studio).getByText("0.9.4")).toBeTruthy();
    expect(within(studio).getByText("Outdated")).toBeTruthy();
    expect(within(studio).getByText("Online")).toBeTruthy();
    expect(within(studio).getByText("Now")).toBeTruthy();

    const current = screen.getByTestId("device-row-12");
    expect(within(current).getByText("agentred")).toBeTruthy();
    expect(within(current).getByText("0.9.5")).toBeTruthy();
    expect(within(current).queryByText("Outdated")).toBeNull();
    expect(within(current).getByText("Offline")).toBeTruthy();
    expect(within(current).getByText("3 days ago")).toBeTruthy();

    // dev 构建不可比：版本照常显示，但不打旧版本标记。
    const dev = screen.getByTestId("device-row-13");
    expect(within(dev).getByText("dev")).toBeTruthy();
    expect(within(dev).queryByText("Outdated")).toBeNull();

    expect(lastQuery().get("page")).toBe("1");
    expect(lastQuery().get("page_size")).toBe("20");
  });

  it("Given the latest release is unknown, Then no version is tagged outdated", async () => {
    fetchMock.mockResolvedValue(
      devicesResponse(ITEMS, ITEMS.length, { known: false, version: "" }),
    );
    renderDevices();

    await screen.findByTestId("admin-devices-table");
    expect(screen.queryByText("Outdated")).toBeNull();
  });

  it("Given a page in the URL, When search and filters change, Then they map to query parameters and the page restarts", async () => {
    fetchMock.mockResolvedValue(devicesResponse());
    renderDevices("/admin/devices?page=3");

    await screen.findByTestId("admin-devices-table");
    expect(lastQuery().get("page")).toBe("3");

    const search = screen.getByRole("searchbox", {
      name: "Search device or owner email",
    });
    fireEvent.change(search, { target: { value: "bob" } });

    await waitFor(() => expect(lastQuery().get("q")).toBe("bob"), {
      timeout: 3000,
    });
    expect(where()).toContain("q=bob");
    expect(where()).not.toContain("page=");
    expect(lastQuery().get("page")).toBe("1");

    fireEvent.click(screen.getByRole("combobox", { name: "Status" }));
    fireEvent.click(await screen.findByRole("option", { name: "Online" }));
    await waitFor(() => expect(lastQuery().get("status")).toBe("online"));
    expect(where()).toContain("status=online");
    expect(lastQuery().get("page")).toBe("1");

    fireEvent.click(screen.getByRole("combobox", { name: "Type" }));
    fireEvent.click(await screen.findByRole("option", { name: "agentred" }));
    await waitFor(() => expect(lastQuery().get("kind")).toBe("agentred"));
    expect(where()).toContain("kind=agentred");
    expect(lastQuery().get("page")).toBe("1");

    // 版本项按类型区分：选中一条时同时发 version 与它所属的 kind。
    fireEvent.click(screen.getByRole("combobox", { name: "Version" }));
    fireEvent.click(
      await screen.findByRole("option", { name: "Desktop 0.9.4" }),
    );
    await waitFor(() => expect(lastQuery().get("version")).toBe("0.9.4"));
    expect(lastQuery().get("kind")).toBe("desktop");
    expect(where()).toContain("version=0.9.4");
    expect(where()).toContain("kind=desktop");
    expect(lastQuery().get("page")).toBe("1");
  });

  it("Given a device row, Then its owner links to that account", async () => {
    fetchMock.mockResolvedValue(devicesResponse());
    renderDevices();

    await screen.findByTestId("admin-devices-table");
    const owner = within(screen.getByTestId("device-row-11")).getByRole(
      "link",
      { name: /Bob/ },
    );
    expect(owner.getAttribute("href")).toBe("/admin/accounts/2");
  });

  it("Given a page of devices, When the next page is clicked, Then the request and the URL move to page 2", async () => {
    fetchMock.mockResolvedValue(devicesResponse(ITEMS, 45));
    renderDevices();

    await screen.findByTestId("admin-devices-table");
    expect(screen.getByText("Items 1–20 of 45")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Next page" }));

    await waitFor(() => expect(lastQuery().get("page")).toBe("2"));
    expect(where()).toContain("page=2");
  });

  it("Given a row menu, When revoking is confirmed, Then the request is posted, the list refreshes and a toast confirms", async () => {
    const toastSuccess = vi.spyOn(toast, "success");
    let revoked = false;
    let gets = 0;
    fetchMock.mockImplementation(
      async (input: RequestInfo | URL, init?: RequestInit) => {
        const path = requestPath(input);
        const method = (init?.method ?? "GET").toUpperCase();
        if (method === "GET" && path === "/v1/admin/devices") {
          gets += 1;
          return devicesResponse(
            revoked ? ITEMS.filter((item) => item.id !== 11) : ITEMS,
            revoked ? ITEMS.length - 1 : ITEMS.length,
          );
        }
        if (method === "POST" && path === "/v1/admin/devices/11/revoke") {
          revoked = true;
          return jsonResponse({ revoked: true });
        }
        throw new Error(`unexpected fetch ${method} ${path}`);
      },
    );
    renderDevices();

    await screen.findByTestId("admin-devices-table");
    fireEvent.keyDown(screen.getByTestId("device-menu-11"), {
      key: "Enter",
    });
    fireEvent.click(
      await screen.findByRole("menuitem", { name: "Revoke device" }),
    );

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Revoke studio?")).toBeTruthy();
    expect(
      within(dialog).getByText(
        "The device disconnects now; bob@example.com has to authorize it again to reconnect.",
      ),
    ).toBeTruthy();

    fireEvent.click(
      within(dialog).getByRole("button", { name: "Revoke device" }),
    );

    // 同 admin-connections：对话框关闭与列表刷新是两个独立的异步结果，行消失要等刷新落地。
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() =>
      expect(screen.queryByTestId("device-row-11")).toBeNull(),
    );
    expect(gets).toBe(2);
    expect(toastSuccess).toHaveBeenCalledWith("Revoked studio");
  });

  it("Given the online filter would scan too many rows, Then the server message is shown with the filters still in place", async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(
        null,
        400,
        31409,
        "too many devices match; narrow it down by kind or version",
      ),
    );
    renderDevices("/admin/devices?status=online");

    const notice = await screen.findByTestId("devices-too-wide");
    expect(
      within(notice).getByText(
        "Too many devices match. Add a type or version filter to narrow it down.",
      ),
    ).toBeTruthy();
    expect(screen.getByRole("searchbox")).toBeTruthy();
    expect(screen.getByRole("combobox", { name: "Type" })).toBeTruthy();
    expect(screen.getByRole("combobox", { name: "Status" })).toBeTruthy();
    expect(screen.getByRole("combobox", { name: "Version" })).toBeTruthy();
  });

  it("Given no device matches the filters, Then it says so and clear filters removes them all", async () => {
    fetchMock.mockResolvedValue(devicesResponse([], 0));
    renderDevices("/admin/devices?q=zzz&kind=desktop&status=online");

    const empty = await screen.findByTestId("devices-empty");
    expect(within(empty).getByText("No matching devices")).toBeTruthy();
    fireEvent.click(
      within(empty).getByRole("button", { name: "Clear filters" }),
    );

    await waitFor(() => expect(where()).toBe("/admin/devices"));
    await waitFor(() => expect(lastUrl()).not.toContain("q="));
    expect(lastQuery().get("kind")).toBeNull();
    expect(lastQuery().get("status")).toBeNull();
  });

  it("Given the first load fails, Then an error with retry is shown and retry loads the list", async () => {
    fetchMock
      .mockRejectedValueOnce(new Error("network down"))
      .mockResolvedValueOnce(devicesResponse());
    renderDevices();

    const retry = await screen.findByRole("button", { name: "Retry" });
    expect(screen.queryByTestId("admin-devices-table")).toBeNull();

    fireEvent.click(retry);

    const table = await screen.findByTestId("admin-devices-table");
    expect(within(table).getByText("studio")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("Given a phone, Then devices are stacked rows instead of the table", async () => {
    mockMobileViewport();
    fetchMock.mockResolvedValue(devicesResponse());
    renderDevices();

    const list = await screen.findByTestId("devices-mobile-list");
    expect(screen.queryByTestId("admin-devices-table")).toBeNull();

    const studio = screen.getByTestId("device-mobile-row-11");
    expect(within(studio).getByText("studio")).toBeTruthy();
    expect(within(studio).getByText("0.9.4")).toBeTruthy();
    expect(within(studio).getByText("Outdated")).toBeTruthy();
    expect(within(studio).getByText("Online")).toBeTruthy();
    expect(
      within(studio).getByRole("link", { name: /Bob/ }).getAttribute("href"),
    ).toBe("/admin/accounts/2");
    expect(
      within(list).getByRole("button", { name: "Actions for studio" }),
    ).toBeTruthy();
  });
});

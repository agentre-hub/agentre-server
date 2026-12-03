/**
 * 管理后台 · 账号列表（规格「账号」）：搜索、状态 / 角色筛选、服务端分页、
 * 加载中 / 空 / 失败三态、设备最后在线的三种情形，以及窄宽度下收起次要列。
 *
 * 数据全部虚构；网络层用 fetch 桩，响应形状与 task 17 的接口一致。
 */
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import i18n from "@/i18n";
import Accounts from "@/pages/admin/accounts";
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
    id: 1,
    name: "Admin User",
    email: "admin@agentre.dev",
    avatar_url: "",
    status: "active",
    is_admin: true,
    self: true,
    device_count: 2,
    storage_bytes: 1536,
    last_online: { online: true, at: null },
    created_at: CREATED,
  },
  {
    id: 2,
    name: "Bob",
    email: "bob@example.com",
    avatar_url: "",
    status: "banned",
    is_admin: false,
    self: false,
    device_count: 0,
    storage_bytes: 0,
    last_online: { online: false, at: null },
    created_at: CREATED,
  },
  {
    id: 3,
    name: "Wei",
    email: "wei@example.com",
    avatar_url: "",
    status: "active",
    is_admin: false,
    self: false,
    device_count: 1,
    storage_bytes: 5_242_880,
    last_online: { online: false, at: SEEN },
    created_at: CREATED,
  },
];

const fetchMock = vi.fn();

/** api() 只读 status / ok / json()，不必造一个完整的 Response。 */
function jsonResponse(data: unknown, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => ({ code: 0, msg: "ok", data }),
  } as Response;
}

function accountsResponse(items = ITEMS, total = ITEMS.length) {
  return jsonResponse({ items, total });
}

function LocationProbe() {
  const { pathname, search } = useLocation();
  return <div data-testid="where">{`${pathname}${search}`}</div>;
}

function renderAccounts(initial = "/admin/accounts") {
  return render(
    <ThemeProvider>
      <MemoryRouter initialEntries={[initial]}>
        <LocationProbe />
        <Routes>
          <Route path="/admin/accounts/:id?" element={<Accounts />} />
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
});

describe("admin accounts list", () => {
  it("Given accounts exist, When the list renders, Then each row shows every column and the self marker", async () => {
    fetchMock.mockResolvedValue(accountsResponse());
    renderAccounts();

    const table = await screen.findByTestId("admin-accounts-table");
    for (const label of [
      "Account",
      "Status",
      "Role",
      "Devices",
      "Storage",
      "Device last online",
      "Registered",
    ]) {
      expect(
        within(table).getByRole("columnheader", { name: label }),
      ).toBeTruthy();
    }

    expect(screen.getAllByTestId(/^account-row-/)).toHaveLength(3);

    const admin = screen.getByTestId("account-row-1");
    expect(within(admin).getByText("Admin User")).toBeTruthy();
    expect(within(admin).getByText("admin@agentre.dev")).toBeTruthy();
    expect(within(admin).getByText("· you")).toBeTruthy();
    expect(within(admin).getByText("Active")).toBeTruthy();
    expect(within(admin).getByText("Administrator")).toBeTruthy();
    expect(within(admin).getByText("2")).toBeTruthy();
    expect(within(admin).getByText("1.5 KB")).toBeTruthy();
    expect(within(admin).getByText("Online")).toBeTruthy();
    expect(within(admin).getByText(/Nov 5, 2024/)).toBeTruthy();

    const banned = screen.getByTestId("account-row-2");
    expect(within(banned).getByText("Banned")).toBeTruthy();
    expect(within(banned).getByText("—")).toBeTruthy();

    expect(lastUrl()).toContain("/v1/admin/accounts?");
    expect(lastQuery().get("page")).toBe("1");
    expect(lastQuery().get("page_size")).toBe("20");
  });

  it("Given a page in the URL, When the search and filters change, Then they map to query parameters and the page restarts", async () => {
    fetchMock.mockResolvedValue(accountsResponse());
    renderAccounts("/admin/accounts?page=3");

    await screen.findByTestId("admin-accounts-table");
    expect(lastQuery().get("page")).toBe("3");

    const search = screen.getByRole("searchbox", {
      name: "Search name or email",
    });
    fireEvent.change(search, { target: { value: "bo" } });

    await waitFor(() => expect(lastQuery().get("q")).toBe("bo"), {
      timeout: 3000,
    });
    expect(where()).toContain("q=bo");
    expect(where()).not.toContain("page=");
    expect(lastQuery().get("page")).toBe("1");
    const searches = fetchMock.mock.calls.filter(([path]) =>
      String(path).includes("q="),
    );
    expect(searches).toHaveLength(1);

    fireEvent.click(screen.getByRole("combobox", { name: "Status" }));
    expect(
      await screen.findByRole("option", { name: "All statuses" }),
    ).toBeTruthy();
    fireEvent.click(await screen.findByRole("option", { name: "Banned" }));
    await waitFor(() => expect(lastQuery().get("status")).toBe("banned"));
    expect(where()).toContain("status=banned");
    expect(lastQuery().get("page")).toBe("1");

    fireEvent.click(screen.getByRole("combobox", { name: "Role" }));
    expect(
      await screen.findByRole("option", { name: "All roles" }),
    ).toBeTruthy();
    fireEvent.click(
      await screen.findByRole("option", { name: "Administrator" }),
    );
    await waitFor(() => expect(lastQuery().get("role")).toBe("admin"));
    expect(where()).toContain("role=admin");
    expect(lastQuery().get("page")).toBe("1");
  });

  it("Given no device, no recent device and an online device, Then the last-online cell says —, a relative time and Online", async () => {
    fetchMock.mockResolvedValue(accountsResponse());
    renderAccounts();

    await screen.findByTestId("admin-accounts-table");

    const online = screen.getByTestId("account-row-1");
    expect(within(online).getByText("Online")).toBeTruthy();

    const none = screen.getByTestId("account-row-2");
    expect(within(none).getByText("—")).toBeTruthy();

    const seen = screen.getByTestId("account-row-3");
    expect(within(seen).getByText("3 days ago")).toBeTruthy();
  });

  it("Given a page of accounts, When the next page is clicked, Then the request and the URL move to page 2", async () => {
    fetchMock.mockResolvedValue(accountsResponse(ITEMS, 45));
    renderAccounts();

    await screen.findByTestId("admin-accounts-table");
    expect(screen.getByText("Items 1–20 of 45")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Next page" }));

    await waitFor(() => expect(lastQuery().get("page")).toBe("2"));
    expect(where()).toContain("page=2");
  });

  it("Given no account matches the filters, Then it says so and clear filters removes them all", async () => {
    fetchMock.mockResolvedValue(accountsResponse([], 0));
    renderAccounts("/admin/accounts?q=zzz&status=banned&role=admin");

    const empty = await screen.findByTestId("accounts-empty");
    expect(within(empty).getByText("No matching accounts")).toBeTruthy();
    fireEvent.click(
      within(empty).getByRole("button", { name: "Clear filters" }),
    );

    await waitFor(() => expect(where()).toBe("/admin/accounts"));
    await waitFor(() => expect(lastUrl()).not.toContain("q="));
    expect(lastQuery().get("status")).toBeNull();
    expect(lastQuery().get("role")).toBeNull();
  });

  it("Given the first load fails, Then an error with retry is shown and retry loads the list", async () => {
    fetchMock
      .mockRejectedValueOnce(new Error("network down"))
      .mockResolvedValueOnce(accountsResponse());
    renderAccounts();

    const retry = await screen.findByRole("button", { name: "Retry" });
    expect(screen.queryByTestId("admin-accounts-table")).toBeNull();

    fireEvent.click(retry);

    const table = await screen.findByTestId("admin-accounts-table");
    expect(within(table).getByText("Admin User")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("Given an open row, When a row is clicked or Enter is pressed, Then it navigates to the account keeping the query and highlights it", async () => {
    fetchMock.mockResolvedValue(accountsResponse());
    renderAccounts("/admin/accounts?q=bob");

    await screen.findByTestId("admin-accounts-table");

    fireEvent.click(screen.getByTestId("account-row-2"));
    await waitFor(() => expect(where()).toBe("/admin/accounts/2?q=bob"));
    expect(screen.getByTestId("account-row-2").getAttribute("data-state")).toBe(
      "selected",
    );

    // 详情打开时，次要两列收起。
    expect(screen.queryByRole("columnheader", { name: "Storage" })).toBeNull();
    expect(
      screen.queryByRole("columnheader", { name: "Registered" }),
    ).toBeNull();

    fireEvent.keyDown(screen.getByTestId("account-row-3"), { key: "Enter" });
    await waitFor(() => expect(where()).toBe("/admin/accounts/3?q=bob"));
  });

  it("Given a phone, Then the page shows a row list that drills down instead of the table", async () => {
    mockMobileViewport();
    fetchMock.mockResolvedValue(accountsResponse());
    renderAccounts();

    const list = await screen.findByTestId("accounts-mobile-list");
    expect(screen.queryByTestId("admin-accounts-table")).toBeNull();
    expect(within(list).getAllByRole("link")).toHaveLength(3);

    const bob = screen.getByTestId("account-mobile-row-2");
    expect(bob.getAttribute("href")).toBe("/admin/accounts/2");
    expect(within(bob).getByText("Bob")).toBeTruthy();
    expect(within(bob).getByText("Banned")).toBeTruthy();
    expect(within(bob).getByText("—")).toBeTruthy();
  });
});

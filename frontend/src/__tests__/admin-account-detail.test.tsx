/**
 * 管理后台 · 账号详情（规格「账号」）：桌面右侧面板与手机独立页共用一份只读详情，
 * 分节、原始 User-Agent、离线设备的相对最后在线、404 与失败重试，以及关闭时回到
 * 保留筛选的列表。
 *
 * 数据全部虚构；网络层用 fetch 桩，响应形状与 task 18 的接口一致。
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
const USER_AGENT =
  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36";

const DETAIL = {
  account: {
    id: 7,
    name: "Bob Stone",
    email: "bob@example.com",
    avatar_url: "",
    status: "active",
    is_admin: true,
    self: false,
    created_at: CREATED,
  },
  admin_count: 2,
  github_login: "bobhub",
  passkey_count: 2,
  devices: [
    {
      id: 11,
      name: "studio",
      kind: "desktop",
      version: "1.2.3",
      online: true,
      last_seen_at: SEEN,
    },
    {
      id: 12,
      name: "build-01",
      kind: "agentred",
      version: "0.9.5",
      online: false,
      last_seen_at: SEEN,
    },
  ],
  sessions: [
    {
      handle: "h1",
      user_agent: USER_AGENT,
      ip: "203.0.113.9",
      created_at: CREATED,
      last_active_at: Date.now() - 60_000,
      current: false,
    },
  ],
  tokens: [
    {
      id: 21,
      name: "laptop-cli",
      created_at: CREATED,
      last_used_at: 0,
      expires_at: 0,
    },
    {
      id: 22,
      name: "ci",
      created_at: CREATED,
      last_used_at: Date.now() - 2 * DAY,
      expires_at: Date.UTC(2027, 0, 1),
    },
  ],
  data: {
    sync_bytes: 1536,
    saved_sessions: 3,
    saved_session_bytes: 2048,
    providers: 4,
  },
};

const ACCOUNTS = { items: [], total: 0 };

const fetchMock = vi.fn();

/** api() 只读 status / ok / json()，不必造一个完整的 Response。 */
function jsonResponse(data: unknown, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => ({ code: status >= 400 ? status : 0, msg: "ok", data }),
  } as Response;
}

function isDetailUrl(raw: unknown): boolean {
  return /\/v1\/admin\/accounts\/\d+$/.test(
    new URL(String(raw), "http://localhost").pathname,
  );
}

/** 列表与详情走同一个桩：按地址分流，详情永远回这一份。 */
function mockDetail(data: unknown = DETAIL, status = 200) {
  fetchMock.mockImplementation((raw: unknown) =>
    Promise.resolve(
      isDetailUrl(raw) ? jsonResponse(data, status) : jsonResponse(ACCOUNTS),
    ),
  );
}

function LocationProbe() {
  const { pathname, search } = useLocation();
  return <div data-testid="where">{`${pathname}${search}`}</div>;
}

function renderAccounts(initial = "/admin/accounts/7") {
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

describe("admin account detail", () => {
  it("Given a detail response, When it renders, Then the header and every section show their facts", async () => {
    mockDetail();
    renderAccounts("/admin/accounts/7?q=bob");

    const detail = await screen.findByTestId("account-detail");

    expect(within(detail).getByText("Bob Stone")).toBeTruthy();
    expect(within(detail).getByText("bob@example.com")).toBeTruthy();
    expect(within(detail).getByText("Joined Nov 5, 2024")).toBeTruthy();
    expect(within(detail).getByText("Active")).toBeTruthy();
    expect(within(detail).getByText("Administrator")).toBeTruthy();

    expect(
      within(detail).getByRole("heading", { name: "Sign-in methods" }),
    ).toBeTruthy();
    expect(within(detail).getByText("GitHub @bobhub")).toBeTruthy();
    expect(within(detail).getByText("2 keys")).toBeTruthy();

    expect(
      within(detail).getByRole("heading", { name: /^Devices/ }),
    ).toBeTruthy();
    expect(within(detail).getByText("studio")).toBeTruthy();
    expect(within(detail).getByText("Desktop")).toBeTruthy();
    expect(within(detail).getByText("1.2.3")).toBeTruthy();
    expect(within(detail).getByText("Online")).toBeTruthy();

    expect(
      within(detail).getByRole("heading", { name: /^Web sessions/ }),
    ).toBeTruthy();
    expect(within(detail).getByText("203.0.113.9")).toBeTruthy();
    expect(within(detail).getByText(/Active /)).toBeTruthy();

    expect(
      within(detail).getByRole("heading", { name: /^Personal tokens/ }),
    ).toBeTruthy();
    expect(within(detail).getByText("laptop-cli")).toBeTruthy();
    expect(within(detail).getByText("Never used")).toBeTruthy();
    expect(within(detail).getByText("Never expires")).toBeTruthy();
    expect(within(detail).getByText("ci")).toBeTruthy();
    expect(within(detail).getByText("Last used 2 days ago")).toBeTruthy();
    expect(within(detail).getByText("Expires Jan 1, 2027")).toBeTruthy();

    expect(within(detail).getByRole("heading", { name: "Data" })).toBeTruthy();
    expect(within(detail).getByText("1.5 KB")).toBeTruthy();
    expect(within(detail).getByText("3 · 2.0 KB")).toBeTruthy();
    expect(within(detail).getByText("4")).toBeTruthy();
  });

  it("Given a web session, Then the raw User-Agent is shown truncated with the full text in the title", async () => {
    mockDetail();
    renderAccounts();

    const detail = await screen.findByTestId("account-detail");
    const agent = within(detail).getByText(USER_AGENT);
    expect(agent.getAttribute("title")).toBe(USER_AGENT);
    expect(agent.className).toContain("truncate");
  });

  it("Given an offline device, Then it shows its last seen as a relative time", async () => {
    mockDetail();
    renderAccounts();

    const detail = await screen.findByTestId("account-detail");
    const row = within(detail).getByText("build-01").closest("li");
    expect(row).not.toBeNull();
    expect(
      within(row as HTMLElement).getByText("Last seen 3 days ago"),
    ).toBeTruthy();
  });

  it("Given the account does not exist, Then it says so and the back action returns to the filtered list", async () => {
    mockDetail(null, 404);
    renderAccounts("/admin/accounts/99?q=bob");

    expect(await screen.findByText("Account not found")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Back to accounts" }));

    await waitFor(() => expect(where()).toBe("/admin/accounts?q=bob"));
  });

  it("Given the first load fails, Then an error with retry is shown and retry loads the detail", async () => {
    let detailCalls = 0;
    fetchMock.mockImplementation((raw: unknown) => {
      if (!isDetailUrl(raw)) return Promise.resolve(jsonResponse(ACCOUNTS));
      detailCalls += 1;
      return Promise.resolve(
        detailCalls === 1 ? jsonResponse(null, 500) : jsonResponse(DETAIL),
      );
    });
    renderAccounts();

    const retry = await screen.findByRole("button", { name: "Retry" });
    expect(screen.queryByText("Bob Stone")).toBeNull();

    fireEvent.click(retry);

    expect(await screen.findByText("Bob Stone")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("Given the desktop panel, When close is clicked, Then it returns to the list keeping the query", async () => {
    mockDetail();
    renderAccounts("/admin/accounts/7?q=bob&status=active");

    const detail = await screen.findByTestId("account-detail");
    fireEvent.click(
      within(detail).getByRole("button", { name: "Close details" }),
    );

    await waitFor(() =>
      expect(where()).toBe("/admin/accounts?q=bob&status=active"),
    );
  });

  it("Given a phone on the detail route, Then only the detail is rendered and only its endpoint is requested", async () => {
    mockMobileViewport();
    mockDetail();
    renderAccounts("/admin/accounts/7?q=bob");

    const detail = await screen.findByTestId("account-detail");
    expect(within(detail).getByText("Bob Stone")).toBeTruthy();
    expect(screen.queryByTestId("admin-accounts-table")).toBeNull();
    expect(screen.queryByTestId("accounts-mobile-list")).toBeNull();
    expect(screen.queryByRole("searchbox")).toBeNull();

    const urls = fetchMock.mock.calls.map(([raw]) => String(raw));
    expect(urls).toEqual(["/v1/admin/accounts/7"]);
  });
});

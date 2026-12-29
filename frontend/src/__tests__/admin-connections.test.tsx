/**
 * 管理后台 · 连接（规格 2026-12-03「连接」）：端口转发与个人令牌两个标签（选中项在
 * 地址栏、缺省是端口转发）、关闭与撤销的确认流程、端口转发未开启时去设置的入口、
 * 两页各自的空态，以及失败后的重试。
 *
 * 数据全部虚构；网络层用 fetch 桩，响应形状与 `internal/api/admin` 的契约一致。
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
import Connections from "@/pages/admin/Connections";
import { formatDate } from "@/components/admin";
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
const USED = Date.now() - 2 * DAY;
const EXPIRES = Date.UTC(2025, 5, 1, 0, 0);

const BOB = { id: 2, name: "Bob", email: "bob@example.com" };
const WEI = { id: 3, name: "Wei", email: "wei@example.com" };

const FORWARDS = [
  {
    id: 31,
    prefix: "studio",
    account: BOB,
    device: { id: 11, name: "studio" },
    created_at: CREATED,
  },
  {
    id: 32,
    prefix: "build",
    account: WEI,
    device: { id: 12, name: "build-01" },
    created_at: CREATED,
  },
];

const TOKENS = [
  {
    id: 71,
    name: "ci-deploy",
    account: BOB,
    created_at: CREATED,
    last_used_at: USED,
    expires_at: EXPIRES,
  },
  {
    id: 72,
    name: "laptop",
    account: WEI,
    created_at: CREATED,
    last_used_at: 0,
    expires_at: 0,
  },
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

function forwardsResponse(
  items = FORWARDS,
  total = FORWARDS.length,
  enabled = true,
  baseDomain = "fw.example.com",
) {
  return jsonResponse({
    enabled,
    base_domain: enabled ? baseDomain : "",
    items,
    total,
  });
}

function tokensResponse(items = TOKENS, total = TOKENS.length) {
  return jsonResponse({ items, total });
}

function LocationProbe() {
  const { pathname, search } = useLocation();
  return <div data-testid="where">{`${pathname}${search}`}</div>;
}

function renderConnections(initial = "/admin/connections") {
  return render(
    <ThemeProvider>
      <MemoryRouter initialEntries={[initial]}>
        <LocationProbe />
        <Routes>
          <Route path="/admin/connections" element={<Connections />} />
          <Route path="/admin/settings" element={<div>settings page</div>} />
        </Routes>
      </MemoryRouter>
    </ThemeProvider>,
  );
}

function requestPath(input: RequestInfo | URL): string {
  return new URL(String(input), "http://localhost").pathname;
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

beforeEach(async () => {
  await i18n.changeLanguage("en");
  window.history.replaceState(null, "");
  fetchMock.mockReset();
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("admin connections", () => {
  it("Given a *-suffix forward domain, Then the prefix takes the star's place", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL) =>
      requestPath(input) === "/v1/admin/port-forwards"
        ? forwardsResponse(FORWARDS, FORWARDS.length, true, "*-fw.example.com")
        : tokensResponse(),
    );
    renderConnections();

    const row = await screen.findByTestId("forward-row-31");
    expect(within(row).getByText("studio-fw.example.com")).toBeTruthy();
  });

  it("Given forwarded pages exist, When the page opens, Then the forwarding tab is selected and each row shows address, account link, device and creation", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL) =>
      requestPath(input) === "/v1/admin/port-forwards"
        ? forwardsResponse()
        : tokensResponse(),
    );
    renderConnections();

    const table = await screen.findByTestId("portforwards-table");
    for (const label of ["Address", "Account", "Device", "Created"]) {
      expect(
        within(table).getByRole("columnheader", { name: label }),
      ).toBeTruthy();
    }

    const forwardTab = screen.getByRole("tab", { name: "Port forwarding" });
    expect(forwardTab.getAttribute("aria-selected")).toBe("true");
    expect(
      screen
        .getByRole("tab", { name: "Personal tokens" })
        .getAttribute("aria-selected"),
    ).toBe("false");

    const row = screen.getByTestId("forward-row-31");
    const address = within(row).getByText("studio.fw.example.com");
    expect(address.className).toContain("font-mono");
    const account = within(row).getByRole("link", { name: /Bob/ });
    expect(account.getAttribute("href")).toBe("/admin/accounts/2");
    expect(within(row).getByText("studio")).toBeTruthy();
    expect(within(row).getByText(formatDate(CREATED, "en"))).toBeTruthy();
    expect(within(row).getByRole("button", { name: "Close" })).toBeTruthy();

    // 缺省标签就是端口转发：只取这一页端口转发链接。
    expect(lastUrl()).toContain("/v1/admin/port-forwards");
    expect(lastQuery().get("page")).toBe("1");
    expect(lastQuery().get("page_size")).toBe("20");
  });

  it("Given the token tab in the URL, Then tokens render with account links and the last-used / expiry fallbacks", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL) =>
      requestPath(input) === "/v1/admin/port-forwards"
        ? forwardsResponse()
        : tokensResponse(),
    );
    renderConnections("/admin/connections?tab=tokens");

    const table = await screen.findByTestId("tokens-table");
    expect(
      screen
        .getByRole("tab", { name: "Personal tokens" })
        .getAttribute("aria-selected"),
    ).toBe("true");
    for (const label of [
      "Name",
      "Account",
      "Created",
      "Last used",
      "Expires",
    ]) {
      expect(
        within(table).getByRole("columnheader", { name: label }),
      ).toBeTruthy();
    }

    const used = screen.getByTestId("token-row-71");
    const name = within(used).getByText("ci-deploy");
    expect(name.className).toContain("font-mono");
    expect(
      within(used).getByRole("link", { name: /Bob/ }).getAttribute("href"),
    ).toBe("/admin/accounts/2");
    expect(within(used).getByText("2 days ago")).toBeTruthy();
    expect(within(used).getByText(formatDate(EXPIRES, "en"))).toBeTruthy();
    expect(within(used).getByRole("button", { name: "Revoke" })).toBeTruthy();

    const unused = screen.getByTestId("token-row-72");
    expect(within(unused).getByText("Never used")).toBeTruthy();
    expect(within(unused).getByText("No expiry")).toBeTruthy();

    expect(lastUrl()).toContain("/v1/admin/tokens");
    expect(lastQuery().get("page")).toBe("1");
    // 端口转发没有因为打开了令牌页而被取一次。
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("Given the forwarding tab, When another tab is picked, Then the URL carries it and its page restarts", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL) =>
      requestPath(input) === "/v1/admin/port-forwards"
        ? forwardsResponse()
        : tokensResponse(),
    );
    renderConnections("/admin/connections?page=2");

    await screen.findByTestId("portforwards-table");
    fireEvent.click(screen.getByRole("tab", { name: "Personal tokens" }));

    await screen.findByTestId("tokens-table");
    expect(where()).toBe("/admin/connections?tab=tokens");
    expect(lastQuery().get("page")).toBe("1");

    fireEvent.click(screen.getByRole("tab", { name: "Port forwarding" }));
    await screen.findByTestId("portforwards-table");
    expect(where()).toBe("/admin/connections?tab=forwards");
  });

  it("Given a forwarded page, When closing is confirmed, Then the link is deleted, the list refreshes and a toast confirms", async () => {
    const toastSuccess = vi.spyOn(toast, "success");
    let closed = false;
    let gets = 0;
    fetchMock.mockImplementation(
      async (input: RequestInfo | URL, init?: RequestInit) => {
        const path = requestPath(input);
        const method = (init?.method ?? "GET").toUpperCase();
        if (method === "GET" && path === "/v1/admin/port-forwards") {
          gets += 1;
          return closed
            ? forwardsResponse(
                FORWARDS.filter((item) => item.id !== 31),
                1,
              )
            : forwardsResponse();
        }
        if (method === "DELETE" && path === "/v1/admin/port-forwards/31") {
          closed = true;
          return jsonResponse({ closed: true });
        }
        throw new Error(`unexpected fetch ${method} ${path}`);
      },
    );
    renderConnections();

    await screen.findByTestId("portforwards-table");
    fireEvent.click(
      within(screen.getByTestId("forward-row-31")).getByRole("button", {
        name: "Close",
      }),
    );

    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText("Close studio.fw.example.com?"),
    ).toBeTruthy();
    expect(
      within(dialog).getByText("The forwarded page stops working right away."),
    ).toBeTruthy();
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Close forwarding" }),
    );

    // 对话框关闭与列表刷新是两个独立的异步结果：只等 dialog 消失不代表刷新后的渲染已落地，
    // 负载高时 fetch 的 resolve 会晚于这条同步断言，行还在 DOM 里。
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() =>
      expect(screen.queryByTestId("forward-row-31")).toBeNull(),
    );
    expect(gets).toBe(2);
    expect(toastSuccess).toHaveBeenCalledWith("Closed studio.fw.example.com");
  });

  it("Given a personal token, When revoking is confirmed, Then the token is revoked, the list refreshes and a toast confirms", async () => {
    const toastSuccess = vi.spyOn(toast, "success");
    let revoked = false;
    let gets = 0;
    fetchMock.mockImplementation(
      async (input: RequestInfo | URL, init?: RequestInit) => {
        const path = requestPath(input);
        const method = (init?.method ?? "GET").toUpperCase();
        if (method === "GET" && path === "/v1/admin/tokens") {
          gets += 1;
          return revoked
            ? tokensResponse(
                TOKENS.filter((item) => item.id !== 71),
                1,
              )
            : tokensResponse();
        }
        if (method === "POST" && path === "/v1/admin/tokens/71/revoke") {
          revoked = true;
          return jsonResponse({ revoked: true });
        }
        throw new Error(`unexpected fetch ${method} ${path}`);
      },
    );
    renderConnections("/admin/connections?tab=tokens");

    await screen.findByTestId("tokens-table");
    fireEvent.click(
      within(screen.getByTestId("token-row-71")).getByRole("button", {
        name: "Revoke",
      }),
    );

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Revoke ci-deploy?")).toBeTruthy();
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Revoke token" }),
    );

    // 同上：行消失要等刷新落地，不能拿 dialog 关闭当就绪信号。
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() =>
      expect(screen.queryByTestId("token-row-71")).toBeNull(),
    );
    expect(gets).toBe(2);
    expect(toastSuccess).toHaveBeenCalledWith("Revoked ci-deploy");
  });

  it("Given no port-forward domain is set, Then the page says forwarding is off and offers the network settings", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL) =>
      requestPath(input) === "/v1/admin/port-forwards"
        ? forwardsResponse([], 0, false)
        : tokensResponse(),
    );
    renderConnections();

    const off = await screen.findByTestId("portforwards-disabled");
    expect(within(off).getByText("Port forwarding is off")).toBeTruthy();
    expect(screen.queryByTestId("portforwards-table")).toBeNull();

    const link = within(off).getByRole("link", {
      name: "Open network settings",
    });
    expect(link.getAttribute("href")).toBe("/admin/settings?section=network");
  });

  it("Given both lists are empty, Then each tab has its own empty state", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL) =>
      requestPath(input) === "/v1/admin/port-forwards"
        ? forwardsResponse([], 0)
        : tokensResponse([], 0),
    );
    renderConnections();

    const forwardsEmpty = await screen.findByTestId("portforwards-empty");
    expect(within(forwardsEmpty).getByText("No port forwards")).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: "Personal tokens" }));
    const tokensEmpty = await screen.findByTestId("tokens-empty");
    expect(within(tokensEmpty).getByText("No personal tokens")).toBeTruthy();
  });

  it("Given the list fails to load, Then the reason is shown and retrying fetches it again", async () => {
    let fail = true;
    fetchMock.mockImplementation(
      async (input: RequestInfo | URL, init?: RequestInit) => {
        const path = requestPath(input);
        const method = (init?.method ?? "GET").toUpperCase();
        if (method !== "GET" || path !== "/v1/admin/port-forwards") {
          throw new Error(`unexpected fetch ${method} ${path}`);
        }
        if (fail) {
          fail = false;
          return jsonResponse(null, 500, 31000, "internal error");
        }
        return forwardsResponse();
      },
    );
    renderConnections();

    expect(
      await screen.findByText("Could not load port forwards."),
    ).toBeTruthy();
    expect(screen.queryByTestId("portforwards-table")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));

    await screen.findByTestId("portforwards-table");
    expect(screen.getByTestId("forward-row-31")).toBeTruthy();
  });
});

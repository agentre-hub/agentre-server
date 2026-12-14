/**
 * 管理后台 · 用量（规格「用量」）：四格合计（同步数据、保存的对话大小与条数、Git
 * 仓库、合计）、统计时间，以及「占用最多的账号」表（按返回顺序，可点到账号）；没有
 * 数据与加载失败各有状态，手机上逐行堆叠。
 *
 * 数据全部虚构；网络层用 fetch 桩，响应形状与 task 27 的接口一致。
 */
import { fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import i18n from "@/i18n";
import Usage from "@/pages/admin/Usage";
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

const GB = 1024 ** 3;
const MB = 1024 ** 2;
// 本地时区的 14:05，统计时间按 24 小时制显示时分。
const COMPUTED = new Date(2026, 11, 3, 14, 5).getTime();

const TOP = [
  {
    account: { id: 7, name: "Farah Haddad", email: "farah@example.org" },
    sync_bytes: 2.2 * GB,
    saved_sessions: 1240,
    saved_session_bytes: 794 * MB,
    git_bytes: 2 * GB,
    total_bytes: 2.2 * GB + 794 * MB + 2 * GB,
  },
  {
    account: { id: 3, name: "Jamie Rivera", email: "jamie@example.org" },
    sync_bytes: 1020 * MB,
    saved_sessions: 1,
    saved_session_bytes: 354 * MB,
    git_bytes: 128 * MB,
    total_bytes: 1020 * MB + 354 * MB + 128 * MB,
  },
];

const USAGE = {
  computed_at: COMPUTED,
  sync_bytes: 18.4 * GB,
  saved_sessions: 3120,
  saved_session_bytes: 6.2 * GB,
  git_bytes: 4 * GB,
  total_bytes: 28.6 * GB,
  top: TOP,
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

function renderUsage() {
  return render(
    <ThemeProvider>
      <MemoryRouter initialEntries={["/admin/usage"]}>
        <Routes>
          <Route path="/admin/usage" element={<Usage />} />
        </Routes>
      </MemoryRouter>
    </ThemeProvider>,
  );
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
  fetchMock.mockReset();
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  window.matchMedia = originalMatchMedia;
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("admin usage", () => {
  it("Given usage totals, When the page renders, Then the four tiles show formatted sizes and the conversation count", async () => {
    fetchMock.mockResolvedValue(jsonResponse(USAGE));
    renderUsage();

    const sync = await screen.findByTestId("usage-tile-sync");
    expect(within(sync).getByText("Synced data")).toBeTruthy();
    expect(within(sync).getByTestId("metric-value").textContent).toBe("18.4");
    expect(within(sync).getByTestId("metric-unit").textContent).toBe("GB");

    const saved = screen.getByTestId("usage-tile-saved");
    expect(within(saved).getByText("Saved conversations")).toBeTruthy();
    expect(within(saved).getByTestId("metric-value").textContent).toBe("6.2");
    expect(within(saved).getByTestId("metric-unit").textContent).toBe("GB");
    expect(within(saved).getByTestId("metric-sub").textContent).toBe(
      "3,120 conversations",
    );

    const git = screen.getByTestId("usage-tile-git");
    expect(within(git).getByText("Git repositories")).toBeTruthy();
    expect(within(git).getByTestId("metric-value").textContent).toBe("4.0");
    expect(within(git).getByTestId("metric-unit").textContent).toBe("GB");

    const total = screen.getByTestId("usage-tile-total");
    expect(within(total).getByText("Total")).toBeTruthy();
    expect(within(total).getByTestId("metric-value").textContent).toBe("28.6");
    expect(within(total).getByTestId("metric-unit").textContent).toBe("GB");

    expect(fetchMock.mock.calls[0]?.[0]).toBe("/v1/admin/usage");
  });

  it("Given a computed-at time, Then a muted line says when the numbers were computed", async () => {
    fetchMock.mockResolvedValue(jsonResponse(USAGE));
    renderUsage();

    const line = await screen.findByTestId("usage-computed-at");
    expect(line.textContent).toBe("Computed at 14:05");
  });

  it("Given top accounts, Then rows keep the returned order, show each size and link to the account", async () => {
    fetchMock.mockResolvedValue(jsonResponse(USAGE));
    renderUsage();

    const table = await screen.findByTestId("usage-top-table");
    expect(screen.getByText("Largest accounts")).toBeTruthy();
    for (const label of [
      "Account",
      "Synced data",
      "Saved conversations",
      "Repositories",
      "Total",
    ]) {
      expect(
        within(table).getByRole("columnheader", { name: label }),
      ).toBeTruthy();
    }

    const rows = within(table).getAllByTestId(/^usage-row-/);
    expect(rows.map((row) => row.getAttribute("data-testid"))).toEqual([
      "usage-row-7",
      "usage-row-3",
    ]);

    const farah = rows[0];
    expect(within(farah).getByText("2.2 GB")).toBeTruthy();
    expect(within(farah).getByText("794 MB")).toBeTruthy();
    // 保存的对话是条数与大小（规格「用量」），每行也带条数。
    expect(within(farah).getByText("1,240 conversations")).toBeTruthy();
    expect(within(farah).getByText("2.0 GB")).toBeTruthy();
    expect(within(farah).getByText("5.0 GB")).toBeTruthy();
    expect(
      within(farah)
        .getByRole("link", { name: /Farah Haddad/ })
        .getAttribute("href"),
    ).toBe("/admin/accounts/7");

    const jamie = rows[1];
    expect(within(jamie).getByText("1020 MB")).toBeTruthy();
    expect(within(jamie).getByText("354 MB")).toBeTruthy();
    expect(within(jamie).getByText("1 conversation")).toBeTruthy();
    expect(within(jamie).getByText("128 MB")).toBeTruthy();
    expect(within(jamie).getByText("1.5 GB")).toBeTruthy();
    expect(
      within(jamie)
        .getByRole("link", { name: /Jamie Rivera/ })
        .getAttribute("href"),
    ).toBe("/admin/accounts/3");
  });

  it("Given no account holds any data, Then the tiles read 0 B and the table says there is nothing yet", async () => {
    fetchMock.mockResolvedValue(
      jsonResponse({
        computed_at: COMPUTED,
        sync_bytes: 0,
        saved_sessions: 0,
        saved_session_bytes: 0,
        git_bytes: 0,
        total_bytes: 0,
        top: [],
      }),
    );
    renderUsage();

    const empty = await screen.findByTestId("usage-empty");
    expect(within(empty).getByText("No stored data yet")).toBeTruthy();
    expect(screen.queryByTestId("usage-top-table")).toBeNull();
    const total = screen.getByTestId("usage-tile-total");
    expect(within(total).getByTestId("metric-value").textContent).toBe("0");
    expect(within(total).getByTestId("metric-unit").textContent).toBe("B");
  });

  it("Given the request fails, When retry is clicked, Then the page loads again", async () => {
    fetchMock.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    fetchMock.mockResolvedValue(jsonResponse(USAGE));
    renderUsage();

    expect(await screen.findByText(/Couldn't load usage/)).toBeTruthy();
    expect(screen.queryByTestId("usage-tile-sync")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: /Retry/ }));

    expect(await screen.findByTestId("usage-top-table")).toBeTruthy();
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("Given a phone, Then the accounts stack as a list that still links to each account", async () => {
    mockMobileViewport();
    fetchMock.mockResolvedValue(jsonResponse(USAGE));
    renderUsage();

    const list = await screen.findByTestId("usage-mobile-list");
    expect(screen.queryByTestId("usage-top-table")).toBeNull();
    const row = within(list).getByTestId("usage-mobile-row-7");
    expect(within(row).getByText("5.0 GB")).toBeTruthy();
    expect(within(row).getByText("1,240 conversations")).toBeTruthy();
    expect(within(row).getByText("2.0 GB")).toBeTruthy();
    expect(
      within(row)
        .getByRole("link", { name: /Farah Haddad/ })
        .getAttribute("href"),
    ).toBe("/admin/accounts/7");
  });
});

/**
 * 管理后台 · 审计日志（规格「审计日志」）：筛选（操作者 / 操作类型 / 时间范围 / 对象搜索）、
 * 分页、按时间倒序、行展开看详情（设置项 改前 → 改后，封禁原因原文）。
 *
 * 数据全部虚构：操作者 Ada Admin / Wei，对象 Bob，IP 只用文档保留段 203.0.113.0/24。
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

import { api } from "@/lib/api";
import i18n from "@/i18n";
import Audit from "@/pages/admin/Audit";
import { ThemeProvider } from "@agentre-hub/agentre-ui";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
const mockedApi = vi.mocked(api);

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
const AT = Date.UTC(2024, 10, 5, 6, 7);

const ACTOR_ADA = { id: 7, name: "Ada Admin", email: "ada@example.com" };
const ACTOR_WEI = { id: 9, name: "Wei", email: "wei@example.com" };

const RESPONSE = {
  items: [
    {
      id: 12,
      created_at: AT,
      actor: ACTOR_ADA,
      action: "ban",
      object: { type: "account", id: "42", name: "Bob" },
      ip: "203.0.113.7",
      detail: { reason: "Spamming <script> & co" },
    },
    {
      id: 11,
      created_at: AT - 60_000,
      actor: ACTOR_WEI,
      action: "update_settings",
      object: { type: "settings", id: "auth", name: "auth" },
      ip: "198.51.100.9",
      detail: {
        section: "auth",
        changes: [
          { field: "session_ttl", before: 1209600, after: 2592000 },
          { field: "poll_interval", before: 5, after: 60 },
        ],
      },
    },
    {
      id: 10,
      created_at: AT - 120_000,
      actor: ACTOR_ADA,
      action: "unban",
      object: { type: "account", id: "42", name: "Bob" },
      ip: "203.0.113.7",
      detail: null,
    },
  ],
  total: 3,
  actors: [
    { id: 7, name: "Ada Admin" },
    { id: 9, name: "Wei" },
  ],
};

function LocationProbe() {
  const { pathname, search } = useLocation();
  return <div data-testid="where">{`${pathname}${search}`}</div>;
}

function renderAudit(initial = "/admin/audit") {
  return render(
    <ThemeProvider>
      <MemoryRouter initialEntries={[initial]}>
        <LocationProbe />
        <Routes>
          <Route path="*" element={<Audit />} />
        </Routes>
      </MemoryRouter>
    </ThemeProvider>,
  );
}

function lastUrl(): string {
  const call = mockedApi.mock.calls.at(-1);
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
  mockedApi.mockReset();
});

afterEach(() => {
  window.matchMedia = originalMatchMedia;
});

describe("admin audit", () => {
  it("Given the audit log has entries, When the page renders, Then each row shows time, operator, action, object and IP, and destructive actions are marked", async () => {
    mockedApi.mockResolvedValue(RESPONSE);
    renderAudit();

    const table = await screen.findByTestId("admin-audit-table");
    const ban = await screen.findByTestId("audit-row-12");

    expect(lastUrl()).toContain("/v1/admin/audit?");
    expect(lastQuery().get("page")).toBe("1");
    expect(lastQuery().get("page_size")).toBe("20");
    expect(screen.getAllByTestId(/^audit-row-/)).toHaveLength(3);
    expect(within(ban).getByText("Ada Admin")).toBeTruthy();
    expect(within(ban).getByText("ada@example.com")).toBeTruthy();
    expect(within(ban).getByText("Bob")).toBeTruthy();
    expect(within(ban).getByText("203.0.113.7")).toBeTruthy();
    expect(within(ban).getByText(/Nov 5, 2024/)).toBeTruthy();

    // 封禁与删除账号是破坏性动作用 destructive 字色，其余保持正常字色。
    expect(within(ban).getByText("Ban").className).toContain(
      "text-destructive-text",
    );
    const unban = screen.getByTestId("audit-row-10");
    expect(within(unban).getByText("Unban").className).toContain(
      "text-foreground",
    );
    expect(within(unban).getByText("Unban").className).not.toContain(
      "text-destructive-text",
    );

    // 只有带详情的行才有展开控件。
    expect(screen.getByTestId("audit-expand-12")).toBeTruthy();
    expect(screen.queryByTestId("audit-expand-10")).toBeNull();
    expect(within(table).getByText("IP")).toBeTruthy();
  });

  it("Given the operator filter, When another operator is picked, Then the request filters by actor_id, the URL keeps it and the page restarts at 1", async () => {
    mockedApi.mockResolvedValue({ ...RESPONSE, total: 45 });
    renderAudit("/admin/audit?page=3");

    await screen.findByTestId("admin-audit-table");
    expect(lastQuery().get("page")).toBe("3");

    fireEvent.click(screen.getByRole("combobox", { name: "Operator" }));
    expect(
      await screen.findByRole("option", { name: "All operators" }),
    ).toBeTruthy();
    fireEvent.click(await screen.findByRole("option", { name: "Wei" }));

    await waitFor(() => expect(lastQuery().get("actor_id")).toBe("9"));
    expect(lastQuery().get("page")).toBe("1");
    expect(where()).toContain("actor=9");
    expect(where()).not.toContain("page=");
  });

  it("Given the action filter, When an action is picked, Then the options are the translated actions and the request carries that action", async () => {
    mockedApi.mockResolvedValue(RESPONSE);
    renderAudit();

    await screen.findByTestId("admin-audit-table");
    fireEvent.click(screen.getByRole("combobox", { name: "Action" }));

    for (const label of [
      "All actions",
      "Ban",
      "Unban",
      "Delete account",
      "Grant admin",
      "Revoke admin",
      "Sign out everywhere",
      "Revoke device",
      "End session",
      "Revoke token",
      "Close port forward",
      "Update settings",
    ]) {
      expect(await screen.findByRole("option", { name: label })).toBeTruthy();
    }
    fireEvent.click(screen.getByRole("option", { name: "Delete account" }));

    await waitFor(() =>
      expect(lastQuery().get("action")).toBe("delete_account"),
    );
    expect(where()).toContain("action=delete_account");
  });

  it("Given the time range filter, When a range is picked, Then the request asks for entries since that many days ago and the URL keeps the range", async () => {
    mockedApi.mockResolvedValue(RESPONSE);
    renderAudit();

    await screen.findByTestId("admin-audit-table");
    // 默认近 30 天：since_ms 由范围算出来，不写进地址栏。
    const byDefault = Number(lastQuery().get("since_ms"));
    expect(Math.abs(byDefault - (Date.now() - 30 * DAY))).toBeLessThan(10_000);
    expect(where()).not.toContain("since_ms");

    fireEvent.click(screen.getByRole("combobox", { name: "Time range" }));
    for (const label of [
      "Last 7 days",
      "Last 30 days",
      "Last 90 days",
      "All time",
    ]) {
      expect(await screen.findByRole("option", { name: label })).toBeTruthy();
    }
    fireEvent.click(screen.getByRole("option", { name: "Last 90 days" }));

    await waitFor(() => expect(where()).toContain("range=90"));
    await waitFor(() => {
      const since = Number(lastQuery().get("since_ms"));
      expect(Math.abs(since - (Date.now() - 90 * DAY))).toBeLessThan(10_000);
    });

    fireEvent.click(screen.getByRole("combobox", { name: "Time range" }));
    fireEvent.click(await screen.findByRole("option", { name: "All time" }));
    await waitFor(() => expect(lastQuery().get("since_ms")).toBeNull());
    expect(where()).toContain("range=all");
  });

  it("Given the object search, When the operator types, Then one request goes out after the typing settles and the URL keeps the term", async () => {
    mockedApi.mockResolvedValue(RESPONSE);
    renderAudit();

    await screen.findByTestId("admin-audit-table");
    const search = screen.getByRole("searchbox", { name: "Search object" });
    fireEvent.change(search, { target: { value: "bo" } });
    fireEvent.change(search, { target: { value: "bob" } });

    await waitFor(() => expect(lastQuery().get("q")).toBe("bob"), {
      timeout: 3000,
    });
    expect(where()).toContain("q=bob");
    const searches = mockedApi.mock.calls.filter(([path]) =>
      String(path).includes("q="),
    );
    expect(searches).toHaveLength(1);
  });

  it("Given a page of entries, When the next page is clicked, Then the request and the URL move to page 2", async () => {
    mockedApi.mockResolvedValue({ ...RESPONSE, total: 45 });
    renderAudit();

    await screen.findByTestId("admin-audit-table");
    expect(screen.getByText("Items 1–20 of 45")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Next page" }));

    await waitFor(() => expect(lastQuery().get("page")).toBe("2"));
    expect(where()).toContain("page=2");
  });

  it("Given a settings change, When its row is expanded, Then the section and every field show the settings page's labels and before → after with durations in readable units", async () => {
    mockedApi.mockResolvedValue(RESPONSE);
    renderAudit();

    const row = await screen.findByTestId("audit-row-11");
    // 分节名与字段名都取自设置页的语言模块（adminSettings）。
    expect(within(row).getByText("Sign-in & tokens")).toBeTruthy();
    const toggle = screen.getByTestId("audit-expand-11");
    expect(toggle.getAttribute("aria-expanded")).toBe("false");

    fireEvent.click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByText("Web session lifetime")).toBeTruthy();
    expect(screen.getByText("14 days")).toBeTruthy();
    expect(screen.getByText("30 days")).toBeTruthy();
    expect(screen.getByText("Device polling interval")).toBeTruthy();
    expect(screen.getByText("5 seconds")).toBeTruthy();
    expect(screen.getByText("1 minute")).toBeTruthy();
    expect(screen.queryByText("session_ttl")).toBeNull();

    fireEvent.click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByText("Web session lifetime")).toBeNull();
  });

  it("Given a settings change whose section and field have no label, When its row is expanded, Then the raw names are shown instead of a missing translation", async () => {
    mockedApi.mockResolvedValue({
      ...RESPONSE,
      items: [
        {
          id: 13,
          created_at: AT,
          actor: ACTOR_WEI,
          action: "update_settings",
          object: { type: "settings", id: "mystery", name: "mystery" },
          ip: "198.51.100.9",
          detail: {
            section: "mystery",
            changes: [{ field: "mystery_field", before: 1, after: 2 }],
          },
        },
      ],
      total: 1,
    });
    renderAudit();

    const row = await screen.findByTestId("audit-row-13");
    expect(within(row).getByText("mystery")).toBeTruthy();

    fireEvent.click(screen.getByTestId("audit-expand-13"));
    expect(screen.getByText("mystery_field")).toBeTruthy();
  });

  it("Given a ban entry, When its row is expanded, Then the reason is shown verbatim, never translated", async () => {
    mockedApi.mockResolvedValue(RESPONSE);
    renderAudit();

    await screen.findByTestId("audit-row-12");
    fireEvent.click(screen.getByTestId("audit-expand-12"));

    expect(screen.getByText("Reason")).toBeTruthy();
    expect(screen.getByText("Spamming <script> & co")).toBeTruthy();
  });

  it("Given a phone, Then entries are cards that say what was done to whom, when and by whom, instead of a clipped table", async () => {
    mockMobileViewport();
    mockedApi.mockResolvedValue(RESPONSE);
    renderAudit();

    const row = await screen.findByTestId("audit-row-12");
    expect(screen.queryByRole("table")).toBeNull();
    expect(within(row).getByText("Ban").className).toContain(
      "text-destructive-text",
    );
    expect(within(row).getByText("Bob")).toBeTruthy();
    expect(row.textContent).toContain("Ada Admin");
    expect(row.textContent).toContain("2024");
    expect(screen.queryByText("203.0.113.7")).toBeNull();
    // 四个筛选都还在。
    expect(screen.getAllByRole("combobox")).toHaveLength(3);
    expect(screen.getByLabelText("Search object")).toBeTruthy();
  });

  it("Given a phone, When a card with details is tapped, Then it expands in place with the details and the IP; a card without details has nothing to expand", async () => {
    mockMobileViewport();
    mockedApi.mockResolvedValue(RESPONSE);
    renderAudit();

    const row = await screen.findByTestId("audit-row-12");
    const toggle = within(row).getByRole("button", { expanded: false });
    expect(toggle.className).toContain("min-h-11");
    fireEvent.click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(within(row).getByText("Spamming <script> & co")).toBeTruthy();
    expect(within(row).getByText("203.0.113.7")).toBeTruthy();
    fireEvent.click(toggle);
    expect(within(row).queryByText("203.0.113.7")).toBeNull();

    const plain = screen.getByTestId("audit-row-10");
    expect(within(plain).queryByRole("button")).toBeNull();
    expect(plain.querySelector("svg")).toBeNull();
  });

  it("Given nothing matches, Then the page says so instead of showing an empty table", async () => {
    mockedApi.mockResolvedValue({ items: [], total: 0, actors: [] });
    renderAudit();

    expect(await screen.findByTestId("admin-audit-empty")).toBeTruthy();
    expect(screen.getByText("No entries")).toBeTruthy();
    expect(screen.queryByTestId("admin-audit-table")).toBeNull();
  });

  it("Given the first load failed, When retry is pressed, Then the reason is shown with a way back and the rows appear", async () => {
    mockedApi
      .mockRejectedValueOnce(new Error("boom"))
      .mockResolvedValue(RESPONSE);
    renderAudit();

    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(screen.getByText("Couldn't load the audit log.")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));

    expect(await screen.findByTestId("audit-row-12")).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });
});

describe("admin audit of model catalogue changes", () => {
  const MODEL_ITEMS = {
    ...RESPONSE,
    items: [
      {
        id: 31,
        created_at: AT,
        actor: ACTOR_ADA,
        action: "correct_model_price",
        object: { type: "model", id: "", name: "example-large-5" },
        ip: "203.0.113.7",
        detail: {
          name: "example-large-5",
          prices: [
            {
              before: {
                effective_from: "2026-09-01",
                input: 5,
                output: 25,
                cache_read: 0.5,
                cache_write_5m: null,
                cache_write_1h: null,
                source_url: "https://example.com/old",
              },
              after: {
                effective_from: "2026-09-02",
                input: 5.5,
                output: 25,
                cache_read: 0.5,
                cache_write_5m: null,
                cache_write_1h: null,
                source_url: "https://example.com/new",
              },
            },
          ],
        },
      },
      {
        id: 30,
        created_at: AT,
        actor: ACTOR_ADA,
        action: "add_model",
        object: { type: "model", id: "", name: "sample-*" },
        ip: "203.0.113.7",
        detail: {
          name: "sample-*",
          vendor: "Sample Labs",
          context: {
            before: null,
            after: { length: 1050000, source_url: "https://example.com/ctx" },
          },
        },
      },
    ],
    total: 2,
  };

  it("Given model changes, Then each is labelled and its detail reads name, before and after, effective date and source", async () => {
    await i18n.changeLanguage("zh-CN");
    mockedApi.mockResolvedValue(MODEL_ITEMS);
    renderAudit();
    const corrected = await screen.findByTestId("audit-row-31");
    expect(within(corrected).getByText("更正单价")).toBeTruthy();
    expect(
      within(screen.getByTestId("audit-row-30")).getByText("添加模型"),
    ).toBeTruthy();

    fireEvent.click(screen.getByTestId("audit-expand-31"));
    const price = screen.getByTestId("audit-detail-31").textContent!;
    for (const part of [
      "example-large-5",
      "生效日期",
      "2026-09-01",
      "2026-09-02",
      "输入",
      "5.5",
      "缓存读取",
      "写入 1 小时",
      "https://example.com/old",
      "https://example.com/new",
    ])
      expect(price).toContain(part);

    fireEvent.click(screen.getByTestId("audit-expand-30"));
    const added = screen.getByTestId("audit-detail-30").textContent!;
    for (const part of [
      "Sample Labs",
      "上下文长度",
      "1,050,000",
      "https://example.com/ctx",
    ])
      expect(added).toContain(part);
    await i18n.changeLanguage("en");
  });

  it("Given the action filter, Then every model operation can be chosen", async () => {
    mockedApi.mockResolvedValue(RESPONSE);
    renderAudit();
    await screen.findByTestId("admin-audit-table");
    fireEvent.keyDown(screen.getByRole("combobox", { name: "Action" }), {
      key: "ArrowDown",
    });
    for (const label of [
      "Add model",
      "Change price",
      "Correct price",
      "Change context length",
      "Restore built-in model",
      "Delete model",
    ])
      expect(await screen.findByRole("option", { name: label })).toBeTruthy();
  });
});

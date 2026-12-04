/**
 * 管理后台 · 账号详情的逐行撤销（规格「账号」）：设备「撤销」、网页登录「退出」、
 * 个人令牌「撤销」，与账号所有者在自己控制台里做同一件事的效果一致。每条都要先
 * 确认（一句后果），成功之后详情与列表一起刷新，失败留在确认框里一行。管理员自己
 * 正在用的那条网页登录没有按钮，只标「当前」。
 *
 * 数据全部虚构；网络层用 fetch 桩，响应形状与 task 18 / task 20 的接口一致。
 */
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "sonner";
import { MemoryRouter, Route, Routes } from "react-router-dom";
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

const CREATED = Date.UTC(2024, 10, 5, 6, 7);

interface Row {
  devices: Array<{ id: number; name: string }>;
  sessions: Array<{ handle: string; current: boolean }>;
  tokens: Array<{ id: number; name: string }>;
}

/** 详情里只有本任务用到的三段会影响页面：撤掉的那一条要从下一份答复里消失。 */
function detailOf(row: Row) {
  return {
    account: {
      id: 7,
      name: "Bob Stone",
      email: "bob@example.com",
      avatar_url: "",
      status: "active",
      is_admin: false,
      self: false,
      created_at: CREATED,
    },
    admin_count: 2,
    github_login: "bobhub",
    passkey_count: 1,
    devices: row.devices.map((device) => ({
      id: device.id,
      name: device.name,
      kind: "desktop",
      version: "1.2.3",
      online: true,
      last_seen_at: Date.now() - 60_000,
    })),
    sessions: row.sessions.map((session) => ({
      handle: session.handle,
      user_agent: `Mozilla/5.0 (${session.handle})`,
      ip: session.current ? "127.0.0.1" : "203.0.113.9",
      created_at: CREATED,
      last_active_at: Date.now() - 60_000,
      current: session.current,
    })),
    tokens: row.tokens.map((token) => ({
      id: token.id,
      name: token.name,
      created_at: CREATED,
      last_used_at: 0,
      expires_at: 0,
    })),
    data: {
      sync_bytes: 0,
      saved_sessions: 0,
      saved_session_bytes: 0,
      providers: 0,
    },
  };
}

let row: Row = {
  devices: [{ id: 11, name: "studio" }],
  sessions: [
    { handle: "h1", current: false },
    { handle: "h2", current: true },
  ],
  tokens: [{ id: 21, name: "laptop-cli" }],
};
let detail = detailOf(row);
/** 写操作失败时置成 HTTP 状态码。 */
let failWrite: number | null = null;
let writes: string[] = [];
let detailGets = 0;
let listGets = 0;

function envelope(data: unknown, status = 200, code = 0): Response {
  return new Response(
    JSON.stringify({ code, msg: code === 0 ? "ok" : "failed", data }),
    { status, headers: { "Content-Type": "application/json" } },
  );
}

function installFetch(): void {
  writes = [];
  detailGets = 0;
  listGets = 0;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      const path = new URL(url, "http://localhost").pathname;
      if (method === "GET" && path === "/v1/admin/accounts") {
        listGets += 1;
        return envelope({ items: [], total: 0 });
      }
      if (method === "GET" && path === "/v1/admin/accounts/7") {
        detailGets += 1;
        return envelope(detail);
      }
      if (method === "POST") {
        writes.push(path);
        if (failWrite !== null) return envelope(null, failWrite);
        const device = /^\/v1\/admin\/devices\/(\d+)\/revoke$/.exec(path);
        if (device) {
          row = {
            ...row,
            devices: row.devices.filter((d) => d.id !== Number(device[1])),
          };
          detail = detailOf(row);
          return envelope({ revoked: true });
        }
        const token = /^\/v1\/admin\/tokens\/(\d+)\/revoke$/.exec(path);
        if (token) {
          row = {
            ...row,
            tokens: row.tokens.filter((t) => t.id !== Number(token[1])),
          };
          detail = detailOf(row);
          return envelope({ revoked: true });
        }
        const session =
          /^\/v1\/admin\/accounts\/7\/sessions\/([^/]+)\/end$/.exec(path);
        if (session) {
          row = {
            ...row,
            sessions: row.sessions.filter(
              (s) => s.handle !== decodeURIComponent(session[1]),
            ),
          };
          detail = detailOf(row);
          return envelope({ ended: true });
        }
      }
      throw new Error(`unexpected fetch ${method} ${url}`);
    }),
  );
}

function renderAccount() {
  return render(
    <ThemeProvider>
      <MemoryRouter initialEntries={["/admin/accounts/7"]}>
        <Routes>
          <Route path="/admin/accounts/:id?" element={<Accounts />} />
        </Routes>
      </MemoryRouter>
    </ThemeProvider>,
  );
}

function rowOf(text: string): HTMLElement {
  const li = screen.getByText(text).closest("li");
  if (!li) throw new Error(`row for ${text} not found`);
  return li as HTMLElement;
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
  row = {
    devices: [{ id: 11, name: "studio" }],
    sessions: [
      { handle: "h1", current: false },
      { handle: "h2", current: true },
    ],
    tokens: [{ id: 21, name: "laptop-cli" }],
  };
  detail = detailOf(row);
  failWrite = null;
  installFetch();
});

afterEach(() => {
  window.matchMedia = originalMatchMedia;
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("admin account row revokes", () => {
  it("Given a device row, When Revoke is confirmed, Then the device endpoint is posted, the detail refreshes and a toast confirms", async () => {
    const toastSuccess = vi.spyOn(toast, "success");
    renderAccount();
    await screen.findByTestId("account-detail");

    fireEvent.click(
      within(rowOf("studio")).getByRole("button", { name: "Revoke" }),
    );

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Revoke studio?")).toBeTruthy();
    expect(
      within(dialog).getByText(
        "The device disconnects now; it has to be paired again to reconnect.",
      ),
    ).toBeTruthy();
    expect(detailGets).toBe(1);

    fireEvent.click(
      within(dialog).getByRole("button", { name: "Revoke device" }),
    );

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(writes).toEqual(["/v1/admin/devices/11/revoke"]);
    expect(detailGets).toBe(2);
    expect(listGets).toBe(2);
    await waitFor(() => expect(screen.queryByText("studio")).toBeNull());
    expect(toastSuccess).toHaveBeenCalledWith("Revoked studio");
  });

  it("Given a token row, When Revoke is confirmed, Then the token endpoint is posted and the token disappears", async () => {
    renderAccount();
    await screen.findByTestId("account-detail");

    fireEvent.click(
      within(rowOf("laptop-cli")).getByRole("button", { name: "Revoke" }),
    );

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Revoke token laptop-cli?")).toBeTruthy();
    expect(
      within(dialog).getByText("Scripts using this token lose access now."),
    ).toBeTruthy();

    fireEvent.click(
      within(dialog).getByRole("button", { name: "Revoke token" }),
    );

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(writes).toEqual(["/v1/admin/tokens/21/revoke"]);
    expect(detailGets).toBe(2);
    await waitFor(() => expect(screen.queryByText("laptop-cli")).toBeNull());
  });

  it("Given a web session row, When Sign out is confirmed, Then the session endpoint is posted and that row disappears", async () => {
    renderAccount();
    await screen.findByTestId("account-detail");

    fireEvent.click(
      within(rowOf("Mozilla/5.0 (h1)")).getByRole("button", {
        name: "Sign out",
      }),
    );

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Sign out this web session?")).toBeTruthy();
    expect(
      within(dialog).getByText(
        "That browser is signed out and has to sign in again.",
      ),
    ).toBeTruthy();

    fireEvent.click(within(dialog).getByRole("button", { name: "Sign out" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(writes).toEqual(["/v1/admin/accounts/7/sessions/h1/end"]);
    expect(detailGets).toBe(2);
    await waitFor(() =>
      expect(screen.queryByText("Mozilla/5.0 (h1)")).toBeNull(),
    );
    // 自己的当前这条还在，也没有被动过。
    expect(screen.getByText("Mozilla/5.0 (h2)")).toBeTruthy();
  });

  it("Given the admin's own current session, Then it shows a Current tag and no action button", async () => {
    renderAccount();
    await screen.findByTestId("account-detail");

    const current = rowOf("Mozilla/5.0 (h2)");
    expect(within(current).getByText("Current")).toBeTruthy();
    expect(within(current).queryByRole("button")).toBeNull();

    // 别的那一条照常有「退出」。
    expect(
      within(rowOf("Mozilla/5.0 (h1)")).getByRole("button", {
        name: "Sign out",
      }),
    ).toBeTruthy();
  });

  it("Given the write is refused, Then the reason shows inside the still-open confirm and nothing refreshes", async () => {
    failWrite = 500;
    renderAccount();
    await screen.findByTestId("account-detail");

    fireEvent.click(
      within(rowOf("studio")).getByRole("button", { name: "Revoke" }),
    );
    const dialog = await screen.findByRole("dialog");

    fireEvent.click(
      within(dialog).getByRole("button", { name: "Revoke device" }),
    );

    expect(
      await within(dialog).findByText("That didn't go through. Try again."),
    ).toBeTruthy();
    expect(screen.getByRole("dialog")).toBeTruthy();
    expect(writes).toEqual(["/v1/admin/devices/11/revoke"]);
    expect(detailGets).toBe(1);
    expect(screen.getByText("studio")).toBeTruthy();

    // 失败之后按钮回到可点：再点一次能重发。
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Revoke device" }),
    );
    await waitFor(() => expect(writes).toHaveLength(2));
  });

  it("Given a phone, When a row action is confirmed, Then it is the bottom confirm sheet", async () => {
    mockMobileViewport();
    renderAccount();
    await screen.findByTestId("account-detail");

    fireEvent.click(
      within(rowOf("studio")).getByRole("button", { name: "Revoke" }),
    );

    const sheet = await screen.findByTestId("confirm-sheet");
    expect(within(sheet).getByText("Revoke studio?")).toBeTruthy();
    expect(
      within(sheet).getByText(
        "The device disconnects now; it has to be paired again to reconnect.",
      ),
    ).toBeTruthy();

    fireEvent.click(
      within(sheet).getByTestId("account-device-revoke-11-confirm"),
    );

    await waitFor(() =>
      expect(screen.queryByTestId("confirm-sheet")).toBeNull(),
    );
    expect(writes).toEqual(["/v1/admin/devices/11/revoke"]);
  });
});

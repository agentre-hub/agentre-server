/**
 * 管理后台 · 账号动作（规格「账号」）：封禁 / 解封 / 退出所有登录。
 *
 * 覆盖：自己与管理员两种禁用原因、封禁带原因发出的请求体与成功后的刷新（详情与
 * 列表那一行）、解封、别人账号的「退出所有登录」与自己账号的「退出其它登录」、
 * 以及服务端 403 业务码就地显示在仍然打开的确认框里。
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

const DAY = 86_400_000;
const CREATED = Date.UTC(2024, 10, 5, 6, 7);

interface Profile {
  id: number;
  name: string;
  email: string;
  avatar_url: string;
  status: "active" | "banned";
  is_admin: boolean;
  self: boolean;
  created_at: number;
}

function profile(overrides: Partial<Profile> = {}): Profile {
  return {
    id: 7,
    name: "Bob Stone",
    email: "bob@example.com",
    avatar_url: "",
    status: "active",
    is_admin: false,
    self: false,
    created_at: CREATED,
    ...overrides,
  };
}

function detailOf(account: Profile) {
  return {
    account,
    admin_count: 2,
    github_login: "bobhub",
    passkey_count: 1,
    devices: [],
    sessions: [
      {
        handle: "h1",
        user_agent: "Mozilla/5.0",
        ip: "203.0.113.9",
        created_at: CREATED,
        last_active_at: Date.now() - 60_000,
        current: false,
      },
      {
        handle: "h2",
        user_agent: "Mozilla/5.0 (X11)",
        ip: "198.51.100.4",
        created_at: CREATED,
        last_active_at: Date.now() - 2 * DAY,
        current: false,
      },
    ],
    tokens: [],
    data: {
      sync_bytes: 0,
      saved_sessions: 0,
      saved_session_bytes: 0,
      providers: 0,
    },
  };
}

type Action = "ban" | "unban" | "sign-out-all";

interface Write {
  action: Action;
  id: number;
  body: unknown;
}

/** 服务端的答复：默认按动作改状态并成功。 */
type WriteReply = (write: Write) => { status: number; data: unknown };

let detail = detailOf(profile());
let reply: WriteReply = () => ({ status: 200, data: {} });
let writes: Write[] = [];
let listGets = 0;
let detailGets = 0;

function envelope(data: unknown, status = 200, code = 0): Response {
  return new Response(
    JSON.stringify({ code, msg: code === 0 ? "ok" : "failed", data }),
    { status, headers: { "Content-Type": "application/json" } },
  );
}

function installFetch(): void {
  writes = [];
  listGets = 0;
  detailGets = 0;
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
      if (method === "GET" && /^\/v1\/admin\/accounts\/\d+$/.test(path)) {
        detailGets += 1;
        return envelope(detail);
      }
      const action =
        /^\/v1\/admin\/accounts\/(\d+)\/(ban|unban|sign-out-all)$/.exec(path);
      if (method === "POST" && action) {
        const write: Write = {
          action: action[2] as Action,
          id: Number(action[1]),
          body: init?.body ? JSON.parse(String(init.body)) : undefined,
        };
        writes.push(write);
        const answer = reply(write);
        return envelope(answer.data, answer.status);
      }
      throw new Error(`unexpected fetch ${method} ${url}`);
    }),
  );
}

function renderAccount(id: number) {
  return render(
    <ThemeProvider>
      <MemoryRouter initialEntries={[`/admin/accounts/${id}`]}>
        <Routes>
          <Route path="/admin/accounts/:id?" element={<Accounts />} />
        </Routes>
      </MemoryRouter>
    </ThemeProvider>,
  );
}

function actionBar(): HTMLElement {
  return screen.getByTestId("account-detail-actions");
}

async function openAccount(account: Profile) {
  detail = detailOf(account);
  renderAccount(account.id);
  return screen.findByTestId("account-detail");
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
  reply = () => ({ status: 200, data: {} });
  installFetch();
});

afterEach(() => {
  window.matchMedia = originalMatchMedia;
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("admin account actions", () => {
  it("Given your own account, Then ban is disabled with its reason and sign-out covers the other sessions", async () => {
    await openAccount(profile({ id: 1, name: "Admin User", self: true }));

    const ban = within(actionBar()).getByRole("button", { name: "Ban" });
    expect((ban as HTMLButtonElement).disabled).toBe(true);
    expect(
      within(actionBar()).getByText("Not on your own account"),
    ).toBeTruthy();

    fireEvent.click(ban);
    expect(screen.queryByRole("dialog")).toBeNull();

    expect(
      within(actionBar()).getByRole("button", {
        name: "Sign out other sessions",
      }),
    ).toBeTruthy();
    expect(
      within(actionBar()).queryByRole("button", {
        name: "Sign out everywhere",
      }),
    ).toBeNull();
  });

  it("Given another administrator, Then ban is disabled with the remove-admin reason", async () => {
    await openAccount(profile({ is_admin: true }));

    const ban = within(actionBar()).getByRole("button", { name: "Ban" });
    expect((ban as HTMLButtonElement).disabled).toBe(true);
    expect(within(actionBar()).getByText("Remove admin first")).toBeTruthy();
  });

  it("Given the ban dialog, When a reason is typed and confirmed, Then it is posted, the detail and the list refresh and a toast confirms", async () => {
    const toastSuccess = vi.spyOn(toast, "success");
    reply = () => ({ status: 200, data: { status: "banned" } });
    await openAccount(profile());

    fireEvent.click(within(actionBar()).getByRole("button", { name: "Ban" }));

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Ban Bob Stone?")).toBeTruthy();
    expect(
      within(dialog).getByText(
        "Signs them out everywhere, disconnects their devices and blocks sign-in.",
      ),
    ).toBeTruthy();
    expect(within(dialog).getByText("Recorded in the audit log")).toBeTruthy();

    const reason = within(dialog).getByLabelText("Reason (optional)");
    expect((reason as HTMLTextAreaElement).maxLength).toBe(500);
    fireEvent.change(reason, { target: { value: "spam" } });
    expect(within(dialog).getByText("4/500")).toBeTruthy();

    // 成功之后详情与列表都要重新取：先让下一次详情答复变成已封禁。
    reply = () => {
      detail = detailOf(profile({ status: "banned" }));
      return { status: 200, data: { status: "banned" } };
    };
    fireEvent.click(within(dialog).getByRole("button", { name: "Ban" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(writes).toEqual([
      { action: "ban", id: 7, body: { reason: "spam" } },
    ]);
    expect(detailGets).toBe(2);
    expect(listGets).toBe(2);
    expect(await screen.findByRole("button", { name: "Unban" })).toBeTruthy();
    expect(toastSuccess).toHaveBeenCalledWith("Banned Bob Stone");
  });

  // 规格「账号」：不能做的操作显示为禁用并就地写原因。封禁已经结束了它的全部登录。
  it("Given a banned account, Then sign-out is disabled with the reason that the ban already did it", async () => {
    await openAccount(profile({ status: "banned" }));

    const signOut = within(actionBar()).getByRole("button", {
      name: "Sign out everywhere",
    });
    expect((signOut as HTMLButtonElement).disabled).toBe(true);
    expect(
      within(actionBar()).getByText("Already signed out by the ban"),
    ).toBeTruthy();
  });

  it("Given a banned account, When unban is confirmed, Then it is posted and the account refreshes to active", async () => {
    await openAccount(profile({ status: "banned" }));
    reply = () => {
      detail = detailOf(profile());
      return { status: 200, data: { status: "active" } };
    };

    fireEvent.click(within(actionBar()).getByRole("button", { name: "Unban" }));

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Unban Bob Stone?")).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Unban" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(writes).toEqual([{ action: "unban", id: 7, body: undefined }]);
    expect(await screen.findByRole("button", { name: "Ban" })).toBeTruthy();
  });

  it("Given another account, When signing out everywhere, Then the dialog names the device consequence and the action is posted", async () => {
    await openAccount(profile());
    reply = () => ({ status: 200, data: { ended_sessions: 2 } });

    fireEvent.click(
      within(actionBar()).getByRole("button", { name: "Sign out everywhere" }),
    );

    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText("Sign Bob Stone out everywhere?"),
    ).toBeTruthy();
    expect(
      within(dialog).getByText(
        "All web sessions end and devices need to sign in again.",
      ),
    ).toBeTruthy();
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Sign out everywhere" }),
    );

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(writes).toEqual([
      { action: "sign-out-all", id: 7, body: undefined },
    ]);
  });

  it("Given your own account, When signing out other sessions, Then it is a light confirm and only the other sessions are mentioned", async () => {
    await openAccount(profile({ id: 1, name: "Admin User", self: true }));
    reply = () => ({ status: 200, data: { ended_sessions: 1 } });

    fireEvent.click(
      within(actionBar()).getByRole("button", {
        name: "Sign out other sessions",
      }),
    );

    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText("Sign out your other sessions?"),
    ).toBeTruthy();
    expect(
      within(dialog).getByText("Every web session except this one ends."),
    ).toBeTruthy();
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Sign out other sessions" }),
    );

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(writes).toEqual([
      { action: "sign-out-all", id: 1, body: undefined },
    ]);
  });

  it("Given the server refuses with a code, Then the reason shows inside the still-open dialog", async () => {
    await openAccount(profile());

    fireEvent.click(within(actionBar()).getByRole("button", { name: "Ban" }));
    const dialog = await screen.findByRole("dialog");
    // 服务端把这个目标当管理员拒绝：code.AdminTarget（31404）。
    vi.mocked(fetch).mockImplementation(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      const path = new URL(url, "http://localhost").pathname;
      if (method === "POST") {
        return new Response(
          JSON.stringify({
            code: 31404,
            msg: "不能直接操作管理员账号，请先取消管理员",
            data: null,
          }),
          { status: 403, headers: { "Content-Type": "application/json" } },
        );
      }
      if (path === "/v1/admin/accounts") {
        return envelope({ items: [], total: 0 });
      }
      return envelope(detail);
    });

    fireEvent.click(within(dialog).getByRole("button", { name: "Ban" }));

    expect(await within(dialog).findByText("Remove admin first")).toBeTruthy();
    expect(screen.getByRole("dialog")).toBeTruthy();
  });

  it("Given a phone, When the light confirm opens, Then it is the bottom confirm sheet", async () => {
    mockMobileViewport();
    await openAccount(profile({ status: "banned" }));

    fireEvent.click(within(actionBar()).getByRole("button", { name: "Unban" }));

    const sheet = await screen.findByTestId("confirm-sheet");
    expect(within(sheet).getByText("Unban Bob Stone?")).toBeTruthy();
  });
});

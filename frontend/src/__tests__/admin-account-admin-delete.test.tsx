/**
 * 管理后台 · 账号的 ⋯ 菜单（规格「账号」）：设为管理员 / 取消管理员、删除账号。
 *
 * 覆盖：按目标出哪几项（普通账号 / 别的管理员）、最后一位管理员不能取消且原因
 * 读得清、删除对自己与管理员禁用并就地写原因、授予与撤销发出的请求与成功后的
 * 刷新、撤销自己的管理员之后落回控制台、删除框要原样输入邮箱才可点、确认邮箱
 * 按契约放进请求体、成功回到列表并刷新，以及服务端业务码就地显示。
 *
 * 数据全部虚构；网络层用 fetch 桩，响应形状与 task 21 / task 22 的接口一致。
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

const { adminMe, refreshMe } = vi.hoisted(() => ({
  refreshMe: vi.fn(),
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
  refreshMe,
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

function detailOf(account: Profile, adminCount = 2) {
  return {
    account,
    admin_count: adminCount,
    github_login: "bobhub",
    passkey_count: 2,
    devices: [
      {
        id: 11,
        name: "studio",
        kind: "desktop",
        version: "1.2.3",
        online: true,
        last_seen_at: CREATED,
      },
      {
        id: 12,
        name: "build-01",
        kind: "agentred",
        version: "0.9.5",
        online: false,
        last_seen_at: CREATED,
      },
    ],
    sessions: [
      {
        handle: "h1",
        user_agent: "Mozilla/5.0",
        ip: "203.0.113.9",
        created_at: CREATED,
        last_active_at: CREATED,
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
    ],
    data: {
      sync_bytes: 4096,
      saved_sessions: 3,
      saved_session_bytes: 2048,
      providers: 1,
    },
  };
}

type Action = "grant-admin" | "revoke-admin" | "delete";

interface Write {
  action: Action;
  id: number;
  body: unknown;
}

type WriteReply = (write: Write) => {
  status: number;
  data: unknown;
  code?: number;
};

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
        /^\/v1\/admin\/accounts\/(\d+)\/(grant-admin|revoke-admin)$/.exec(path);
      if (method === "POST" && action) {
        const write: Write = {
          action: action[2] as Action,
          id: Number(action[1]),
          body: init?.body ? JSON.parse(String(init.body)) : undefined,
        };
        writes.push(write);
        const answer = reply(write);
        return envelope(answer.data, answer.status, answer.code ?? 0);
      }
      const remove = /^\/v1\/admin\/accounts\/(\d+)$/.exec(path);
      if (method === "DELETE" && remove) {
        const write: Write = {
          action: "delete",
          id: Number(remove[1]),
          body: init?.body ? JSON.parse(String(init.body)) : undefined,
        };
        writes.push(write);
        const answer = reply(write);
        return envelope(answer.data, answer.status, answer.code ?? 0);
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
          <Route
            path="/overview"
            element={<div data-testid="console-overview" />}
          />
        </Routes>
      </MemoryRouter>
    </ThemeProvider>,
  );
}

/** 头部动作条里的 ⋯：键盘 Enter 打开（与 user-menu.test 同一手法）。 */
function openMoreMenu(): HTMLElement {
  fireEvent.keyDown(screen.getByTestId("account-more"), { key: "Enter" });
  return screen.getByRole("menu");
}

async function openAccount(account: Profile, adminCount = 2) {
  detail = detailOf(account, adminCount);
  renderAccount(account.id);
  return screen.findByTestId("account-detail");
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  refreshMe.mockReset();
  reply = () => ({ status: 200, data: {} });
  installFetch();
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("admin account role and delete", () => {
  it("Given a regular account, Then the menu offers make-admin and delete but not remove-admin", async () => {
    await openAccount(profile());

    const menu = openMoreMenu();
    expect(within(menu).getByTestId("account-make-admin")).toBeTruthy();
    expect(within(menu).queryByTestId("account-remove-admin")).toBeNull();

    const remove = within(menu).getByTestId("account-delete");
    expect(remove.getAttribute("aria-disabled")).toBeNull();
    expect(within(remove).getByText("Delete account")).toBeTruthy();
    expect(menu.textContent).not.toContain("Remove admin first");
  });

  it("Given another administrator, Then delete is disabled with the remove-admin reason", async () => {
    await openAccount(profile({ is_admin: true }));

    const menu = openMoreMenu();
    expect(within(menu).getByTestId("account-remove-admin")).toBeTruthy();
    expect(within(menu).queryByTestId("account-make-admin")).toBeNull();

    const remove = within(menu).getByTestId("account-delete");
    expect(remove.getAttribute("aria-disabled")).toBe("true");
    expect(within(remove).getByText("Remove admin first")).toBeTruthy();

    fireEvent.click(remove);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("Given your own account, Then delete is disabled with its own reason", async () => {
    await openAccount(profile({ id: 1, name: "Admin User", self: true }));

    const menu = openMoreMenu();
    const remove = within(menu).getByTestId("account-delete");
    expect(remove.getAttribute("aria-disabled")).toBe("true");
    expect(within(remove).getByText("Not on your own account")).toBeTruthy();
  });

  it("Given the last administrator, Then remove-admin is disabled and its reason is not faded with the item", async () => {
    await openAccount(profile({ is_admin: true }), 1);

    const menu = openMoreMenu();
    const remove = within(menu).getByTestId("account-remove-admin");
    expect(remove.getAttribute("aria-disabled")).toBe("true");
    // 原因行跟着菜单项一起淡到读不清，是共享菜单项的默认；这里必须覆盖掉。
    expect(remove.className).toContain("data-[disabled]:opacity-100");
    expect(
      within(remove).getByText("At least one admin must remain"),
    ).toBeTruthy();

    fireEvent.click(remove);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("Given the make-admin confirm, When confirmed, Then it is posted and the detail and the list refresh", async () => {
    const toastSuccess = vi.spyOn(toast, "success");
    await openAccount(profile());

    fireEvent.click(within(openMoreMenu()).getByTestId("account-make-admin"));

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Make Bob Stone an admin?")).toBeTruthy();
    expect(
      within(dialog).getByText(
        "They can see every account's metadata, ban and delete accounts, and change service settings.",
      ),
    ).toBeTruthy();

    reply = () => {
      detail = detailOf(profile({ is_admin: true }));
      return { status: 200, data: { is_admin: true } };
    };
    fireEvent.click(within(dialog).getByTestId("account-grant-admin-confirm"));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(writes).toEqual([{ action: "grant-admin", id: 7, body: undefined }]);
    expect(detailGets).toBe(2);
    expect(listGets).toBe(2);
    expect(toastSuccess).toHaveBeenCalledWith("Bob Stone is now an admin");
  });

  it("Given another administrator, When remove-admin is confirmed, Then it is posted and the account refreshes", async () => {
    await openAccount(profile({ is_admin: true }));

    fireEvent.click(within(openMoreMenu()).getByTestId("account-remove-admin"));

    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText("Remove admin from Bob Stone?"),
    ).toBeTruthy();
    expect(
      within(dialog).getByText("They lose access to the admin console."),
    ).toBeTruthy();

    reply = () => {
      detail = detailOf(profile());
      return { status: 200, data: { is_admin: false } };
    };
    fireEvent.click(within(dialog).getByTestId("account-revoke-admin-confirm"));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(writes).toEqual([
      { action: "revoke-admin", id: 7, body: undefined },
    ]);
    expect(detailGets).toBe(2);
  });

  it("Given your own admin role and another admin exists, When revoked, Then you land back on the console", async () => {
    await openAccount(
      profile({ id: 1, name: "Admin User", self: true, is_admin: true }),
    );

    fireEvent.click(within(openMoreMenu()).getByTestId("account-remove-admin"));
    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText("Remove admin from Admin User?"),
    ).toBeTruthy();

    reply = () => ({ status: 200, data: { is_admin: false } });
    fireEvent.click(within(dialog).getByTestId("account-revoke-admin-confirm"));

    expect(await screen.findByTestId("console-overview")).toBeTruthy();
    expect(writes).toEqual([
      { action: "revoke-admin", id: 1, body: undefined },
    ]);
    // 身份已经变了：控制台用户菜单里的「管理后台」要随之消失，不能等到重新打开页面。
    expect(refreshMe).toHaveBeenCalledTimes(1);
  });

  it("Given another admin's role is revoked, Then your own identity is not re-checked", async () => {
    await openAccount(profile({ is_admin: true }));

    fireEvent.click(within(openMoreMenu()).getByTestId("account-remove-admin"));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByTestId("account-revoke-admin-confirm"));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(refreshMe).not.toHaveBeenCalled();
  });

  it("Given the delete dialog, Then it lists what goes with the account and only an exact email enables the button", async () => {
    await openAccount(profile());

    fireEvent.click(within(openMoreMenu()).getByTestId("account-delete"));

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Delete Bob Stone?")).toBeTruthy();
    expect(
      within(dialog).getByText("This can't be undone. These go with it:"),
    ).toBeTruthy();
    // 两列清单里的六条数量：设备、同步数据大小、保存的对话、供应商与 key、
    // 通行密钥、个人令牌。
    expect(within(dialog).getByText("2 devices")).toBeTruthy();
    expect(within(dialog).getByText("4.0 KB of synced data")).toBeTruthy();
    expect(within(dialog).getByText("3 saved conversations")).toBeTruthy();
    expect(within(dialog).getByText("1 providers and keys")).toBeTruthy();
    expect(within(dialog).getByText("2 passkeys")).toBeTruthy();
    expect(within(dialog).getByText("1 personal tokens")).toBeTruthy();

    const submit = within(dialog).getByTestId(
      "account-delete-confirm",
    ) as HTMLButtonElement;
    expect(submit.disabled).toBe(true);

    const input = within(dialog).getByLabelText(
      "Type bob@example.com to confirm",
    );
    fireEvent.change(input, { target: { value: "bob@example.co" } });
    expect(submit.disabled).toBe(true);

    // 裁掉两侧空白、不分大小写，其余必须逐字相同。
    fireEvent.change(input, { target: { value: " BOB@Example.com " } });
    expect(submit.disabled).toBe(false);

    reply = () => {
      detail = detailOf(profile());
      return { status: 200, data: { deleted: true } };
    };
    const listBefore = listGets;
    fireEvent.click(submit);

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(writes).toEqual([
      { action: "delete", id: 7, body: { confirm_email: "BOB@Example.com" } },
    ]);
    // 成功之后回到列表并刷新它：详情面板收起，列表重新取。
    await waitFor(() =>
      expect(screen.queryByTestId("account-detail")).toBeNull(),
    );
    expect(listGets).toBeGreaterThan(listBefore);
  });

  it("Given the server disagrees with the typed email, Then the code shows inline and the dialog stays open", async () => {
    await openAccount(profile());

    fireEvent.click(within(openMoreMenu()).getByTestId("account-delete"));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(
      within(dialog).getByLabelText("Type bob@example.com to confirm"),
      { target: { value: "bob@example.com" } },
    );

    // code.AdminConfirmMismatch（31407）。
    reply = () => ({ status: 400, data: null, code: 31407 });
    fireEvent.click(within(dialog).getByTestId("account-delete-confirm"));

    expect(
      await within(dialog).findByText("That email doesn't match this account"),
    ).toBeTruthy();
    expect(screen.getByRole("dialog")).toBeTruthy();
  });

  // 规格「账号」：不能做的操作显示为禁用并就地写原因。已封禁的账号不能设为管理员。
  it("Given a banned account, Then make-admin is disabled with the unban-first reason", async () => {
    await openAccount(profile({ status: "banned" }));

    const menu = openMoreMenu();
    const make = within(menu).getByTestId("account-make-admin");
    expect(make.getAttribute("aria-disabled")).toBe("true");
    expect(make.className).toContain("data-[disabled]:opacity-100");
    expect(within(make).getByText("Unban first")).toBeTruthy();

    fireEvent.click(make);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  // 页面打开之后才被别的管理员封禁：按钮还可点，服务端拒绝的原因就地显示。
  it("Given the account was banned meanwhile, When the server refuses make-admin, Then the reason shows inline", async () => {
    await openAccount(profile());

    fireEvent.click(within(openMoreMenu()).getByTestId("account-make-admin"));
    const dialog = await screen.findByRole("dialog");

    // code.AdminBannedTarget（31406）。
    reply = () => ({ status: 403, data: null, code: 31406 });
    fireEvent.click(within(dialog).getByTestId("account-grant-admin-confirm"));

    expect(
      await within(dialog).findByText(
        "A banned account can't be made an admin",
      ),
    ).toBeTruthy();
    expect(screen.getByRole("dialog")).toBeTruthy();
  });
});

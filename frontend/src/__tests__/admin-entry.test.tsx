/**
 * 管理后台入口（规格「管理员与入口」）：管理员在左下角用户菜单里看到「管理后台」，
 * 非管理员看不到；`/admin/*` 是懒加载的独立分包；非管理员直接访问看到 403 与
 * 「返回控制台」。
 */
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import App, { AdminPage } from "@/App";
import { UserMenu } from "@/components/UserMenu";
import { api } from "@/lib/api";
import i18n from "@/i18n";
import { ThemeProvider } from "@agentre-hub/agentre-ui";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

// 账号块上那颗痣读账号级通道；这里与 user-menu.test.tsx 一样把通道钉住。
vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return {
    ...actual,
    startAccountChannel: vi.fn(() => ({ stop: () => {} })),
  };
});

const mockedApi = vi.mocked(api);

const me = {
  user_id: 1,
  email: "dev@agentre.dev",
  display_name: "Dev User",
  avatar_url: "",
  github_login: "dev",
  csrf_token: "t",
};

const adminMe = { ...me, is_admin: true };
const memberMe = { ...me, is_admin: false };

/** `/v1/auth/me` 的答复，其余是外壳与总览的锦上添花取数（取不到就不画）。 */
function mockApi(identity: typeof me & { is_admin: boolean }) {
  mockedApi.mockImplementation(async (path: string) => {
    if (path === "/v1/auth/me") return identity;
    if (path === "/v1/workspace/agents") return { agents: [] };
    if (path === "/v1/workspace/projects") return { projects: [] };
    if (path.startsWith("/v1/stats/overview"))
      return {
        activity_stats_enabled: false,
        scope: "saved",
        time_zone: "UTC",
        summary: {
          conversations: 0,
          conversations_total: 0,
          streak_days: 0,
          longest_streak_days: 0,
          active_days: 0,
          window_days: 30,
          devices_online: 0,
          devices_total: 0,
        },
        heatmap: { from: "2025-09-01", to: "2026-08-28", days: [] },
        agents: [],
        backends: [],
        models: [],
        projects: [],
      };
    if (path.startsWith("/v1/agent-sessions")) return { total: 0, items: [] };
    if (path === "/v1/passkeys") return { passkeys: [] };
    if (path === "/v1/auth/sessions") return { sessions: [] };
    if (path === "/v1/engine/providers") return { providers: [] };
    if (path === "/v1/engine/profiles") return { profiles: [] };
    if (path === "/v1/devices") return { devices: [] };
    throw new Error(`unexpected api call: ${path}`);
  });
}

function openUserMenu(identity: typeof me & { is_admin: boolean }) {
  render(
    <MemoryRouter>
      <UserMenu me={identity} />
    </MemoryRouter>,
  );
  fireEvent.keyDown(screen.getByRole("button", { name: "Account menu" }), {
    key: "Enter",
  });
  return screen.getByRole("menu");
}

function renderAt(path: string) {
  window.history.pushState({}, "", path);
  // main.tsx 里 App 就套在 ThemeProvider 下，这里照搬同一层。
  return render(<App />, { wrapper: ThemeProvider });
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mockedApi.mockReset();
});

describe("admin console entry", () => {
  it("Given an admin, When the user menu opens, Then it offers 管理后台 linking to /admin", () => {
    const menu = openUserMenu(adminMe);
    const item = within(menu).getByRole("menuitem", {
      name: "Admin console",
    });
    expect(item.getAttribute("href")).toBe("/admin");
  });

  it("Given a non-admin, When the user menu opens, Then there is no admin console item", () => {
    const menu = openUserMenu(memberMe);
    expect(
      within(menu).queryByRole("menuitem", { name: /Admin console/i }),
    ).toBeNull();
    // 非管理员仍是原来的三项：账号与安全、设置、登出。
    expect(within(menu).getAllByRole("menuitem")).toHaveLength(3);
  });

  it("Given the admin route, Then it is a lazily loaded page chunk", async () => {
    expect(typeof AdminPage.preload).toBe("function");
    await expect(AdminPage.preload()).resolves.toBeUndefined();
  });

  it("Given a signed-in non-admin at /admin, When the page loads, Then it shows the 403 and the button returns to the console", async () => {
    mockApi(memberMe);
    renderAt("/admin");

    const forbidden = await screen.findByTestId("admin-forbidden");
    expect(within(forbidden).getByText("No access")).toBeTruthy();
    expect(
      within(forbidden).getByText(
        "The admin console is for administrators only.",
      ),
    ).toBeTruthy();

    fireEvent.click(screen.getByRole("link", { name: "Back to console" }));
    await waitFor(() => expect(window.location.pathname).toBe("/overview"));
  });

  it("Given an admin at /admin, When the page loads, Then the admin container mounts", async () => {
    mockApi(adminMe);
    renderAt("/admin");
    expect(await screen.findByTestId("admin-root")).toBeTruthy();
  });
});

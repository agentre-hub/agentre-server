/**
 * 管理后台外壳与宿主小件（规格「管理员与入口」，设计决策 1–3）：
 *   - 桌面侧栏七项导航、按路径点亮、「管理」标记、底部「返回控制台」与用户菜单；
 *   - /admin 落到 /admin/overview；
 *   - 手机宽度下 ☰ 打开抽屉、下钻页是返回；
 *   - 宿主 kit 的分页、标签输入、禁用原因与取数 hook。
 */
import { useState } from "react";
import {
  act,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  AccountCell,
  DisabledReason,
  Pagination,
  TagInput,
  formatBytes,
  useAdminQuery,
} from "@/components/admin";
import AdminApp from "@/pages/admin/AdminApp";
import i18n from "@/i18n";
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

// 用户菜单的账号级通道：外壳测试不建真实 websocket。
vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return {
    ...actual,
    startAccountChannel: vi.fn(() => ({ stop: () => {} })),
  };
});

const ADMIN_NAV = [
  "Overview",
  "Accounts",
  "Devices",
  "Connections",
  "Usage",
  "Models",
  "Settings",
  "Audit log",
];

function LocationProbe() {
  const location = useLocation();
  return <div data-testid="where">{location.pathname}</div>;
}

function renderAdmin(path: string) {
  return render(
    <ThemeProvider>
      <MemoryRouter initialEntries={[path]}>
        <LocationProbe />
        <Routes>
          <Route path="/admin/*" element={<AdminApp />} />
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
  window.history.replaceState(null, "");
});

afterEach(() => {
  window.matchMedia = originalMatchMedia;
});

describe("admin shell", () => {
  it("Given an admin on a drill-down path, When the shell renders, Then the desktop nav has the seven items, the tag and the console link", async () => {
    renderAdmin("/admin/accounts/12");

    const nav = await screen.findByRole("navigation", {
      name: "Admin navigation",
    });
    const links = within(nav).getAllByRole("link");
    expect(links.map((link) => link.textContent?.trim())).toEqual([
      ...ADMIN_NAV,
      "Back to console",
    ]);
    expect(screen.getByTestId("admin-mode-badge").textContent).toBe("Admin");
    expect(
      within(nav)
        .getByRole("link", { name: "Back to console" })
        .getAttribute("href"),
    ).toBe("/overview");
    expect(
      within(nav)
        .getByRole("link", { name: "Accounts" })
        .getAttribute("aria-current"),
    ).toBe("page");
    expect(
      within(nav)
        .getByRole("link", { name: "Devices" })
        .getAttribute("aria-current"),
    ).toBeNull();
  });

  it("Given /admin, Then it redirects to /admin/overview and lights Overview", async () => {
    renderAdmin("/admin");

    await waitFor(() =>
      expect(screen.getByTestId("where").textContent).toBe("/admin/overview"),
    );
    const nav = screen.getByRole("navigation", { name: "Admin navigation" });
    expect(
      within(nav)
        .getByRole("link", { name: "Overview" })
        .getAttribute("aria-current"),
    ).toBe("page");
  });

  it("Given the shell, When Back to console is clicked, Then it goes to /overview", async () => {
    renderAdmin("/admin/overview");
    const nav = await screen.findByRole("navigation", {
      name: "Admin navigation",
    });

    fireEvent.click(within(nav).getByRole("link", { name: "Back to console" }));

    await waitFor(() =>
      expect(screen.getByTestId("where").textContent).toBe("/overview"),
    );
  });

  it("Given a phone on /admin/devices, When ☰ is pressed, Then the drawer lists the same seven destinations", async () => {
    mockMobileViewport();
    renderAdmin("/admin/devices");

    const topbar = await screen.findByTestId("admin-topbar");
    fireEvent.click(within(topbar).getByRole("button", { name: "Open menu" }));

    const drawer = await screen.findByRole("dialog");
    for (const label of ADMIN_NAV) {
      expect(within(drawer).getByRole("link", { name: label })).toBeTruthy();
    }
    expect(
      within(drawer).getByRole("link", { name: "Back to console" }),
    ).toBeTruthy();
  });

  it("Given a phone, When each admin destination is opened, Then its header has ☰ instead of back", async () => {
    mockMobileViewport();
    const first = renderAdmin("/admin/devices");
    fireEvent.click(await screen.findByRole("button", { name: "Open menu" }));
    const targets = within(await screen.findByRole("dialog"))
      .getAllByRole("link")
      .map((link) => link.getAttribute("href")!)
      .filter((href) => href.startsWith("/admin/"));
    first.unmount();
    expect(targets).toHaveLength(ADMIN_NAV.length);

    for (const path of targets) {
      const view = renderAdmin(path);
      const topbar = await screen.findByTestId("admin-topbar");
      expect(
        within(topbar).queryByRole("button", { name: "Open menu" }),
        path,
      ).not.toBeNull();
      view.unmount();
    }
  });

  it("Given a phone on /admin/accounts/12, Then the header is back and it returns to the accounts list", async () => {
    mockMobileViewport();
    renderAdmin("/admin/accounts/12");

    const topbar = await screen.findByTestId("admin-topbar");
    expect(
      within(topbar).queryByRole("button", { name: "Open menu" }),
    ).toBeNull();
    fireEvent.click(within(topbar).getByRole("button", { name: "Back" }));

    await waitFor(() =>
      expect(screen.getByTestId("where").textContent).toBe("/admin/accounts"),
    );
  });
});

describe("admin kit", () => {
  it("Pagination shows the range and disables the ends", () => {
    const onPage = vi.fn();
    const { rerender } = render(
      <Pagination page={1} pageSize={10} total={25} onPage={onPage} />,
    );

    expect(screen.getByText("Items 1–10 of 25")).toBeTruthy();
    const prev = screen.getByRole("button", { name: "Previous page" });
    expect((prev as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(onPage).toHaveBeenCalledWith(2);

    rerender(<Pagination page={3} pageSize={10} total={25} onPage={onPage} />);
    expect(screen.getByText("Items 21–25 of 25")).toBeTruthy();
    expect(
      (
        screen.getByRole("button", {
          name: "Next page",
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(true);
  });

  function TagHarness() {
    const [tags, setTags] = useState<string[]>([]);
    return (
      <TagInput
        value={tags}
        onChange={setTags}
        ariaLabel="Email domains"
        placeholder="Add a domain"
        validate={(tag) => (tag.includes(".") ? null : "Enter a valid domain")}
      />
    );
  }

  it("TagInput adds with Enter and comma, rejects invalid values and removes the last tag on Backspace", () => {
    render(<TagHarness />);
    const input = screen.getByRole("textbox", { name: "Email domains" });

    fireEvent.change(input, { target: { value: "example.com" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(screen.getByText("example.com")).toBeTruthy();

    fireEvent.change(input, { target: { value: "example.org" } });
    fireEvent.keyDown(input, { key: "," });
    expect(screen.getByText("example.org")).toBeTruthy();

    fireEvent.change(input, { target: { value: "not a domain" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(screen.getByText("Enter a valid domain")).toBeTruthy();
    expect(screen.queryByText("not a domain")).toBeNull();

    fireEvent.change(input, { target: { value: "" } });
    fireEvent.keyDown(input, { key: "Backspace" });
    expect(screen.queryByText("example.org")).toBeNull();
    expect(screen.getByText("example.com")).toBeTruthy();
  });

  it("DisabledReason keeps the reason readable next to a disabled action", () => {
    render(
      <DisabledReason reason="You cannot act on yourself">
        <button type="button" disabled>
          Ban
        </button>
      </DisabledReason>,
    );

    expect(screen.getByText("You cannot act on yourself")).toBeTruthy();
    expect(
      (screen.getByRole("button", { name: "Ban" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
  });

  it("AccountCell shows the avatar, name, email and the self marker", () => {
    render(
      <MemoryRouter>
        <AccountCell
          name="Admin User"
          email="admin@agentre.dev"
          to="/admin/accounts/1"
          self
        />
      </MemoryRouter>,
    );

    const link = screen.getByRole("link");
    expect(link.getAttribute("href")).toBe("/admin/accounts/1");
    expect(screen.getByText("Admin User")).toBeTruthy();
    expect(screen.getByText("admin@agentre.dev")).toBeTruthy();
    expect(screen.getByText("· you")).toBeTruthy();
  });

  it("useAdminQuery goes loading → data, and loading → error → reload", async () => {
    const fetcher = vi.fn().mockResolvedValue({ count: 3 });
    const { result } = renderHook(() => useAdminQuery(fetcher, []));

    expect(result.current.loading).toBe(true);
    await waitFor(() => expect(result.current.loading).toBe(false));
    expect(result.current.data).toEqual({ count: 3 });
    expect(result.current.error).toBeNull();

    const boom = new Error("boom");
    const failing = vi
      .fn()
      .mockRejectedValueOnce(boom)
      .mockResolvedValueOnce({ count: 4 });
    const second = renderHook(() => useAdminQuery(failing, []));
    await waitFor(() => expect(second.result.current.error).toBe(boom));
    expect(second.result.current.loading).toBe(false);

    act(() => second.result.current.reload());
    await waitFor(() =>
      expect(second.result.current.data).toEqual({ count: 4 }),
    );
    expect(second.result.current.error).toBeNull();
    expect(second.result.current.loading).toBe(false);
  });

  it("formatBytes uses binary units", () => {
    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(1536)).toBe("1.5 KB");
  });
});

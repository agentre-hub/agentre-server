/**
 * 页面渲染出错时不再整页空白：
 *   - 外壳（桌面侧栏、手机 ☰）还在，内容区说明这一页出错并给「重新加载」；
 *   - 去别的页就恢复，不用整页刷新；同一页内换地址不重挂实例；
 *   - 外壳或登录前的页也崩了：最外层还有一屏说明。
 */
import { useState } from "react";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Link, MemoryRouter, Route, Routes, useParams } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import AppShell from "@/components/AppShell";
import RequireAuth from "@/components/RequireAuth";
import i18n from "@/i18n";
import { ThemeProvider } from "@agentre-hub/agentre-ui";

const reload = vi.hoisted(() => vi.fn());
vi.mock("@/hooks/use-update-available", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("@/hooks/use-update-available")>();
  return { ...actual, reloadPage: reload };
});

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn().mockRejectedValue(new Error("offline")) };
});

vi.mock("@/hooks/use-me", () => ({
  useMe: () => ({
    me: {
      user_id: 1,
      email: "dev@agentre.dev",
      display_name: "Dev User",
      avatar_url: "",
      github_login: "dev",
      csrf_token: "t",
      is_admin: false,
    },
    status: "ready",
    attempt: 0,
    inFlight: false,
    retry: () => {},
  }),
  abandonMe: () => {},
  invalidateMe: () => {},
  retryMe: () => {},
}));

vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn(() => ({ stop: () => {} })) };
});

const rootApp = vi.hoisted(() => ({
  render: (): React.ReactNode => null,
}));
vi.mock("@/App", () => ({ default: () => rootApp.render() }));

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

/** 页面组件自己取数、计算时出错：外壳是它画的，还没画出来就抛了。 */
function BrokenPage(): React.ReactNode {
  const rows = undefined as unknown as { name: string }[];
  return <AppShell title="Board">{rows.map((r) => r.name)}</AppShell>;
}

let mounts = 0;
function DevicesPage() {
  const { id } = useParams();
  const [mount] = useState(() => ++mounts);
  return (
    <AppShell title="Devices">
      <p>{`device ${id ?? "list"} mount ${mount}`}</p>
      <Link to="/devices/7">open 7</Link>
    </AppShell>
  );
}

function renderApp(path: string) {
  return render(
    <ThemeProvider>
      <MemoryRouter initialEntries={[path]}>
        <Routes>
          <Route
            path="/issues"
            element={
              <RequireAuth>
                <BrokenPage />
              </RequireAuth>
            }
          />
          <Route
            path="/devices/:id?"
            element={
              <RequireAuth>
                <DevicesPage />
              </RequireAuth>
            }
          />
        </Routes>
      </MemoryRouter>
    </ThemeProvider>,
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mounts = 0;
  reload.mockReset();
  // React 把接住的错误照样打到控制台；这里就是要它抛。
  vi.spyOn(console, "error").mockImplementation(() => {});
});

afterEach(() => {
  window.matchMedia = originalMatchMedia;
  vi.restoreAllMocks();
});

describe("登录后的页面渲染出错", () => {
  it("桌面：侧栏还在，内容区说明并给「重新加载」，原始错误收在详情里", () => {
    renderApp("/issues");

    expect(
      within(screen.getByRole("navigation")).getByRole("link", {
        name: "Devices",
      }),
    ).toBeTruthy();
    const notice = screen.getByRole("alert");
    expect(
      within(notice).getByText("This page ran into an error"),
    ).toBeTruthy();

    const details = notice.querySelector("details")!;
    expect(details.open).toBe(false);
    expect(details.textContent).toContain("TypeError");
    expect(details.textContent).toContain("BrokenPage");

    fireEvent.click(within(notice).getByRole("button", { name: "Reload" }));
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it("从侧栏去别的页就恢复；再回到出错的那一页仍然说明", async () => {
    renderApp("/issues");
    fireEvent.click(screen.getByRole("link", { name: "Devices" }));
    expect(await screen.findByText(/device list/)).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();

    fireEvent.click(screen.getByRole("link", { name: "Board" }));
    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(screen.getByRole("navigation")).toBeTruthy();
  });

  it("没出错时换地址不重挂页面实例", async () => {
    renderApp("/devices");
    expect(screen.getByText("device list mount 1")).toBeTruthy();
    fireEvent.click(screen.getByText("open 7"));
    expect(await screen.findByText("device 7 mount 1")).toBeTruthy();
  });

  it("手机：☰ 还在，打开抽屉不把说明冲掉，从抽屉能走", async () => {
    mockMobileViewport();
    renderApp("/issues");
    expect(screen.getByRole("alert")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Open menu" }));
    const drawer = await screen.findByRole("dialog");
    fireEvent.click(within(drawer).getByRole("link", { name: /Devices/ }));

    expect(await screen.findByText(/device list/)).toBeTruthy();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.queryByRole("alert")).toBeNull();
  });
});

describe("最外层兜底", () => {
  it("App 自己崩了：整屏说明与「重新加载」，而不是空白", async () => {
    rootApp.render = () => {
      throw new Error("shell exploded");
    };
    const root = document.createElement("div");
    root.id = "root";
    document.body.append(root);

    await act(async () => {
      await import("@/main");
    });

    const notice = await within(root).findByRole("alert");
    expect(notice.textContent).toContain("Agentre ran into an error");
    fireEvent.click(within(notice).getByRole("button", { name: "Reload" }));
    expect(reload).toHaveBeenCalledTimes(1);
    cleanup();
    root.remove();
  });
});

/**
 * 手机底部菜单、「更多」与「编辑菜单」（规格 2026-12-23 首页改版「手机底部菜单」），取代
 * 2026-11-05 的左抽屉。原来抽屉里的每个入口都要还在：要么在底部菜单上，要么在「更多」里。
 */
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { useState } from "react";
import {
  BrowserRouter,
  Link,
  MemoryRouter,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import AppShell from "@/components/AppShell";
import {
  ACCOUNT_PATH,
  DESTINATIONS,
} from "@/components/console/navDestinations";
import { phoneOpenedFrom } from "@/components/console/phoneNav";
import i18n from "@/i18n";
import * as accountChannel from "@/lib/accountChannel";
import { api } from "@/lib/api";
import {
  PHONE_MENU_DEFAULT,
  PHONE_MENU_KEY,
  writePhoneMenu,
} from "@/lib/phoneMenu";
import EditMenu from "@/pages/EditMenu";
import Home from "@/pages/Home";
import More from "@/pages/More";
import {
  Dialog,
  DialogContent,
  DialogTitle,
  ThemeProvider,
  TouchProvider,
} from "@agentre-hub/agentre-ui";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn(() => ({ stop: () => {} })) };
});

const reviewsNeedMe = vi.hoisted(() => ({
  get: vi.fn<() => Promise<number>>(),
}));
vi.mock("@/lib/reviews", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/reviews")>();
  return {
    ...actual,
    reviewNeedsMeRoster: {
      get: reviewsNeedMe.get,
      fresh: reviewsNeedMe.get,
      invalidate: () => {},
      stored: async () => undefined,
    },
  };
});

const appsWaiting = vi.hoisted(() => ({
  count: vi.fn<() => Promise<number>>(),
}));
vi.mock("@/lib/appAccess", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/appAccess")>();
  return { ...actual, fetchPendingAppAccessCount: appsWaiting.count };
});

const mockedApi = vi.mocked(api);
const originalMatchMedia = window.matchMedia;

function setPhone(phone: boolean) {
  window.matchMedia = ((query: string) => ({
    matches: phone && query.includes("max-width: 767px"),
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
}

function serve(
  attention: unknown = {
    needs_attention: 5,
    needs_attention_online: 2,
    unread: 7,
  },
) {
  mockedApi.mockImplementation(async (path: string) => {
    if (path === "/v1/auth/me")
      return {
        user_id: 1,
        email: "dev@agentre.dev",
        display_name: "Dev User",
        avatar_url: "",
        github_login: "dev",
        csrf_token: "t",
      };
    if (path === "/v1/devices")
      return {
        devices: [1, 2, 3].map((id) => ({
          id,
          name: `device ${id}`,
          display_name: "",
          kind: "agentred",
          fingerprint: `fp-${id}`,
          online: id < 3,
        })),
      };
    if (path === "/v1/agent-sessions/attention-count") {
      if (attention instanceof Error) throw attention;
      return attention;
    }
    throw new Error("unexpected: " + path);
  });
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  localStorage.clear();
  mockedApi.mockReset();
  serve();
  reviewsNeedMe.get.mockReset();
  reviewsNeedMe.get.mockResolvedValue(1);
  appsWaiting.count.mockReset();
  appsWaiting.count.mockResolvedValue(0);
  setPhone(true);
});

afterEach(() => {
  window.matchMedia = originalMatchMedia;
  window.history.replaceState(null, "", "/");
});

/** 地址与系统返回；放在路由之外，每一页都在。 */
function Probe() {
  const { pathname, search } = useLocation();
  const navigate = useNavigate();
  return (
    <>
      <output data-testid="path">{pathname + search}</output>
      <button type="button" onClick={() => navigate(-1)}>
        system-back
      </button>
      <button type="button" onClick={() => navigate("/chat?axis=agent")}>
        scope-chat
      </button>
    </>
  );
}

/** 一页普通的顶层页：壳加一段会滚的内容。 */
function Stub() {
  const { pathname } = useLocation();
  const [sheet, setSheet] = useState(false);
  return (
    <AppShell title={`page ${pathname}`} flush>
      <div data-testid="scroller" className="overflow-y-auto">
        content of {pathname}
      </div>
      <button type="button" onClick={() => setSheet(true)}>
        open sheet
      </button>
      <Dialog open={sheet} onOpenChange={setSheet}>
        <DialogContent aria-describedby={undefined}>
          <DialogTitle>sheet</DialogTitle>
        </DialogContent>
      </Dialog>
    </AppShell>
  );
}

const routes = (
  <ThemeProvider>
    <TouchProvider touch>
      <Probe />
      <Link to="/reviews" state={phoneOpenedFrom("/home")}>
        home-opens-reviews
      </Link>
      <Link to="/chat?filter=running" state={phoneOpenedFrom("/home")}>
        home-opens-chat
      </Link>
      <Routes>
        <Route path="/home" element={<Home />} />
        <Route path="/more" element={<More />} />
        <Route path="/more/menu" element={<EditMenu />} />
        <Route path="*" element={<Stub key="stub" />} />
      </Routes>
    </TouchProvider>
  </ThemeProvider>
);

function renderAt(...entries: string[]) {
  return render(
    <MemoryRouter initialEntries={entries} initialIndex={entries.length - 1}>
      {routes}
    </MemoryRouter>,
  );
}

function renderBrowser(at: string) {
  window.history.replaceState(null, "", at);
  return render(<BrowserRouter>{routes}</BrowserRouter>);
}

const path = () => screen.getByTestId("path").textContent;
const bar = () => screen.getByRole("navigation", { name: "Main navigation" });
const queryBar = () =>
  screen.queryByRole("navigation", { name: "Main navigation" });
const barItem = (name: RegExp) => within(bar()).getByRole("link", { name });
const barLabels = () =>
  within(bar())
    .getAllByRole("link")
    .map((link) => link.getAttribute("data-key"));
const current = () =>
  within(bar())
    .getAllByRole("link")
    .filter((link) => link.getAttribute("aria-current") === "page")
    .map((link) => link.getAttribute("data-key"));
const saved = () => JSON.parse(localStorage.getItem(PHONE_MENU_KEY) ?? "null");

describe("放什么", () => {
  it("默认是首页、对话、看板、设备、更多，没有 ☰ 也没有抽屉", () => {
    renderAt("/chat");
    expect(barLabels()).toEqual(["home", "chat", "issues", "devices", "more"]);
    expect(screen.queryByRole("button", { name: "Open menu" })).toBeNull();
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it.each([
    ["无效的项跳过，重复的只留一个", '["gone","apps","apps",3]', ["apps"]],
    [
      "多出来的不要",
      '["apps","org","reviews","chat"]',
      ["apps", "org", "reviews"],
    ],
    // 活跃统计不再是一个去处：存过它的那一格消失，不补默认的（规格 2026-12-29）。
    ["放过活跃统计的", '["chat","stats","devices"]', ["chat", "devices"]],
    ["只放了活跃统计的", '["stats"]', []],
    ["空列表是有效的选择", "[]", []],
    ["读不出时用默认", "{oops", ["chat", "issues", "devices"]],
    ["不是列表时用默认", '{"a":1}', ["chat", "issues", "devices"]],
  ])("存着的内容：%s", (_name, raw, expected) => {
    localStorage.setItem(PHONE_MENU_KEY, raw);
    renderAt("/home");
    expect(barLabels()).toEqual(["home", ...expected, "more"]);
  });

  it("localStorage 用不了时按默认画，改动这一次照样生效", () => {
    const read = vi.spyOn(localStorage, "getItem").mockImplementation(() => {
      throw new Error("denied");
    });
    const write = vi.spyOn(localStorage, "setItem").mockImplementation(() => {
      throw new Error("denied");
    });
    try {
      renderAt("/more/menu");
      expect(barLabels()).toHaveLength(5);
      fireEvent.click(screen.getByRole("button", { name: "Remove Board" }));
      expect(barLabels()).toEqual(["home", "chat", "devices", "more"]);
    } finally {
      read.mockRestore();
      write.mockRestore();
      // 写得进去了，内存里那一份就作废。
      act(() => writePhoneMenu(PHONE_MENU_DEFAULT));
    }
  });

  it.each([
    ["默认", null],
    ["一个不放", "[]"],
    ["放满别的", '["apps","settings","org"]'],
  ])("入口一个不少也不重复（%s）", async (_name, raw) => {
    if (raw) localStorage.setItem(PHONE_MENU_KEY, raw);
    renderAt("/more");
    const main = screen.getByRole("main");
    await within(main).findByRole("link", { name: /Dev User/ });
    const hrefs = (root: HTMLElement) =>
      within(root)
        .getAllByRole("link")
        .map((link) => link.getAttribute("href")!);
    const all = [...hrefs(bar()), ...hrefs(main)];
    expect([...all].sort()).toEqual(
      ["/home", "/more", ACCOUNT_PATH, ...DESTINATIONS.map((d) => d.to)].sort(),
    );
    // 抽屉时代的去处逐个点名，防止目的地表自己漏了一项还「自洽」。
    for (const to of [
      "/chat",
      "/issues",
      "/reviews",
      "/org",
      "/devices",
      "/automations",
      "/plugins",
      "/apps",
      "/settings",
    ]) {
      expect(all).toContain(to);
    }
    expect(all.some((to) => /overview|stats/.test(to))).toBe(false);
  });
});

describe("更多", () => {
  it("账号在最上面，之后是没放上去的页，最后是主题与语言；审阅与设备写明数量", async () => {
    localStorage.setItem(PHONE_MENU_KEY, '["chat"]');
    renderAt("/more");
    const main = screen.getByRole("main");
    const account = await within(main).findByRole("link", { name: /Dev User/ });
    expect(account.getAttribute("href")).toBe("/account");
    expect(within(account).getByText("dev@agentre.dev")).toBeTruthy();
    expect(within(main).getAllByRole("link")[0]).toBe(account);
    expect(await within(main).findByText("1 to review")).toBeTruthy();
    expect(await within(main).findByText("2 / 3 online")).toBeTruthy();
    expect(
      within(main).getByRole("button", { name: /Language/i }),
    ).toBeTruthy();
    expect(within(main).getByRole("button", { name: /Theme/i })).toBeTruthy();
    expect(within(main).queryByRole("link", { name: /Chat/ })).toBeNull();
  });

  it("右上角进编辑菜单", () => {
    renderAt("/more");
    fireEvent.click(screen.getByRole("link", { name: "Edit menu" }));
    expect(path()).toBe("/more/menu");
    expect(current()).toEqual(["more"]);
    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(path()).toBe("/more");
  });
});

describe("编辑菜单", () => {
  it("加上、移除、上移立即生效，底部菜单当场跟着变", async () => {
    renderAt("/more/menu");
    expect(screen.getByText("3/3")).toBeTruthy();
    // 放满后其余的不能再加。
    const full = screen.getByRole("button", { name: /^Add Reviews/ });
    expect(full.hasAttribute("disabled")).toBe(true);
    // 第一个没有上移。
    expect(screen.queryByRole("button", { name: "Move Chat up" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Move Devices up" }));
    expect(barLabels()).toEqual(["home", "chat", "devices", "issues", "more"]);
    expect(saved()).toEqual(["chat", "devices", "issues"]);

    fireEvent.click(screen.getByRole("button", { name: "Remove Chat" }));
    expect(barLabels()).toEqual(["home", "devices", "issues", "more"]);
    // 移走的那一行到了下面，焦点跟着过去。
    await waitFor(() =>
      expect(document.activeElement).toBe(
        screen.getByRole("button", { name: "Add Chat" }),
      ),
    );

    fireEvent.click(screen.getByRole("button", { name: "Add Reviews" }));
    expect(barLabels()).toEqual([
      "home",
      "devices",
      "issues",
      "reviews",
      "more",
    ]);
  });

  it("上移之后焦点还在上移上：连按两次是移两格，不是移走", async () => {
    renderAt("/more/menu");
    const up = () => screen.getByRole("button", { name: "Move Devices up" });
    up().focus();
    fireEvent.click(up());
    await act(
      () => new Promise<void>((done) => requestAnimationFrame(() => done())),
    );
    expect(document.activeElement).toBe(up());
  });

  it("中间三个可以全部移除；恢复默认回到对话、看板、设备，已是默认时不可用", () => {
    renderAt("/more/menu");
    const reset = screen.getByRole("button", { name: "Reset to default" });
    expect(reset.hasAttribute("disabled")).toBe(true);
    for (const name of ["Chat", "Board", "Devices"])
      fireEvent.click(screen.getByRole("button", { name: `Remove ${name}` }));
    expect(barLabels()).toEqual(["home", "more"]);
    expect(saved()).toEqual([]);
    expect(screen.getByText("Only Home and More are left")).toBeTruthy();

    fireEvent.click(reset);
    expect(barLabels()).toEqual(["home", "chat", "issues", "devices", "more"]);
    expect(reset.hasAttribute("disabled")).toBe(true);
  });

  it("另一个标签页改了，这一页也跟着变", () => {
    renderAt("/home");
    localStorage.setItem(PHONE_MENU_KEY, '["org"]');
    act(() => {
      window.dispatchEvent(
        new StorageEvent("storage", { key: PHONE_MENU_KEY }),
      );
    });
    expect(barLabels()).toEqual(["home", "org", "more"]);
  });
});

describe("出现的位置与页头左侧", () => {
  it.each(["/home", "/more", "/chat", "/issues", "/devices"])(
    "%s：有底部菜单，页头没有返回",
    (at) => {
      renderAt("/prev", at);
      expect(bar()).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Back" })).toBeNull();
    },
  );

  it.each(["/reviews", "/settings", "/org", "/account"])(
    "%s 没放上去：有底部菜单、更多被标记，页头给返回；没有上一处时回更多",
    (at) => {
      renderAt(at);
      expect(current()).toEqual(["more"]);
      fireEvent.click(screen.getByRole("button", { name: "Back" }));
      expect(path()).toBe("/more");
    },
  );

  it("/home/stats 是首页下面的一页：有底部菜单、首页被标记，没有上一处时回首页", () => {
    renderAt("/home/stats");
    expect(current()).toEqual(["home"]);
    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(path()).toBe("/home");
  });

  it.each([
    "/chat/42",
    "/reviews/7",
    "/devices/3",
    "/org/agent/abc",
    "/apps/web-1",
  ])("%s：没有底部菜单，页头是返回", (at) => {
    renderAt(at);
    expect(queryBar()).toBeNull();
    const back = screen.getByRole("button", { name: "Back" });
    expect(back.className).toContain("size-11");
  });

  it("沉浸形态与页内更深的一步不显示", () => {
    const view = render(
      <MemoryRouter initialEntries={["/chat"]}>
        <ThemeProvider>
          <AppShell immersive>draft</AppShell>
        </ThemeProvider>
      </MemoryRouter>,
    );
    expect(queryBar()).toBeNull();
    view.rerender(
      <MemoryRouter initialEntries={["/chat"]}>
        <ThemeProvider>
          <AppShell phoneMenu={false}>step</AppShell>
        </ThemeProvider>
      </MemoryRouter>,
    );
    expect(queryBar()).toBeNull();
  });

  it("有弹层时收起，关掉又回来", async () => {
    renderAt("/chat");
    fireEvent.click(screen.getByRole("button", { name: "open sheet" }));
    const sheet = await screen.findByRole("dialog");
    await waitFor(() =>
      expect(document.querySelector("[data-slot=phone-menu]")).toBeNull(),
    );
    fireEvent.keyDown(sheet, { key: "Escape" });
    await waitFor(() => expect(bar()).toBeTruthy());
  });

  it("内容能滚到菜单上方，菜单让开屏幕底部的横条、压在弹层之下", () => {
    renderAt("/home");
    const shell = screen.getByTestId("app-shell");
    expect(shell.className).toMatch(
      /\[--phone-menu-clearance:.*safe-area-inset-bottom/,
    );
    expect(screen.getByRole("main").className).toContain(
      "pb-(--phone-menu-clearance)",
    );
    expect(bar().className).toContain("safe-area-inset-bottom");
    const z = Number(/(?:^|\s)z-(\d+)/.exec(bar().className)?.[1]);
    expect(z).toBeLessThan(50);
    for (const link of within(bar()).getAllByRole("link")) {
      expect(link.className).toContain("h-12");
      expect(link.className).toContain("whitespace-nowrap");
    }
  });

  it("桌面宽度没有底部菜单；更多与编辑菜单回到首页", () => {
    setPhone(false);
    renderAt("/more");
    expect(path()).toBe("/home");
    expect(queryBar()).toBeNull();
  });
});

describe("软键盘", () => {
  it("升起时收起，落下又回来", () => {
    const original = Object.getOwnPropertyDescriptor(window, "visualViewport");
    const vv = Object.assign(new EventTarget(), {
      height: 768,
      offsetTop: 0,
      scale: 1,
    });
    Object.defineProperty(window, "visualViewport", {
      configurable: true,
      value: vv,
    });
    const move = (height: number) =>
      act(() => {
        vv.height = height;
        vv.dispatchEvent(new Event("resize"));
      });
    try {
      renderAt("/chat");
      expect(bar()).toBeTruthy();
      move(400);
      expect(queryBar()).toBeNull();
      move(768);
      expect(bar()).toBeTruthy();
    } finally {
      if (original) Object.defineProperty(window, "visualViewport", original);
      else delete (window as { visualViewport?: unknown }).visualViewport;
    }
  });
});

describe("切换与返回", () => {
  it("菜单之间来回切换不堆历史，系统返回回到进来之前", () => {
    renderAt("/prev", "/chat");
    for (const name of [/Devices/, /Board/, /Home/, /More/, /Chat/])
      fireEvent.click(barItem(name));
    expect(path()).toBe("/chat");
    fireEvent.click(screen.getByText("system-back"));
    expect(path()).toBe("/prev");
  });

  it("从更多进列表页：更多被标记、页头返回回到更多", () => {
    renderAt("/chat", "/more");
    fireEvent.click(
      within(screen.getByRole("main")).getByRole("link", { name: /Reviews/ }),
    );
    expect(path()).toBe("/reviews");
    expect(current()).toEqual(["more"]);
    fireEvent.click(screen.getByText("system-back"));
    expect(path()).toBe("/more");
  });

  it("从首页打开审阅：标记留在首页，页头给返回", () => {
    renderAt("/home");
    fireEvent.click(screen.getByText("home-opens-reviews"));
    expect(current()).toEqual(["home"]);
    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(path()).toBe("/home");
  });

  it("从首页打开菜单上的页同样留在首页；点那一项就换成它自己", () => {
    renderAt("/home");
    fireEvent.click(screen.getByText("home-opens-chat"));
    expect(current()).toEqual(["home"]);
    expect(screen.getByRole("button", { name: "Back" })).toBeTruthy();
    fireEvent.click(barItem(/Chat/));
    expect(path()).toBe("/chat");
    expect(current()).toEqual(["chat"]);
    expect(screen.queryByRole("button", { name: "Back" })).toBeNull();
  });

  it("真实历史：更多 → 审阅 → 点对话，更多那一格被换掉，来回几次历史也不变长", async () => {
    renderBrowser("/prev");
    // 垫一格，让「更多」有上一处。
    act(() => {
      window.history.replaceState({ idx: 0 }, "", "/prev");
    });
    fireEvent.click(screen.getByText("scope-chat"));
    await waitFor(() => expect(path()).toBe("/chat?axis=agent"));
    for (let i = 0; i < 3; i++) {
      fireEvent.click(barItem(/More/));
      await waitFor(() => expect(path()).toBe("/more"));
      fireEvent.click(
        within(screen.getByRole("main")).getByRole("link", { name: /Reviews/ }),
      );
      await waitFor(() => expect(path()).toBe("/reviews"));
      fireEvent.click(barItem(/Chat/));
      await waitFor(() => expect(path()).toBe("/chat?axis=agent"));
      expect((window.history.state as { idx: number }).idx).toBe(1);
    }
    // 从更多进的页上点「更多」就是退回去，不是再压一格。
    fireEvent.click(barItem(/More/));
    await waitFor(() => expect(path()).toBe("/more"));
    fireEvent.click(
      within(screen.getByRole("main")).getByRole("link", { name: /Reviews/ }),
    );
    await waitFor(() => expect(path()).toBe("/reviews"));
    fireEvent.click(barItem(/More/));
    await waitFor(() => expect(path()).toBe("/more"));
    expect((window.history.state as { idx: number }).idx).toBe(1);
  });

  it("地址上的筛选在切换后保留", () => {
    renderAt("/devices");
    fireEvent.click(screen.getByText("scope-chat"));
    fireEvent.click(barItem(/Board/));
    expect(barItem(/Chat/).getAttribute("href")).toBe("/chat?axis=agent");
    fireEvent.click(barItem(/Chat/));
    expect(path()).toBe("/chat?axis=agent");
  });
});

describe("滚动", () => {
  function sized(el: HTMLElement) {
    Object.defineProperty(el, "scrollHeight", {
      configurable: true,
      value: 2000,
    });
    Object.defineProperty(el, "clientHeight", {
      configurable: true,
      value: 500,
    });
  }

  it("再点当前页回到顶部，不换地址", () => {
    renderAt("/prev", "/chat");
    const el = screen.getByTestId("scroller");
    const scrollTo = vi.fn();
    el.scrollTo = scrollTo as typeof el.scrollTo;
    el.scrollTop = 400;
    fireEvent.click(barItem(/Chat/));
    expect(scrollTo).toHaveBeenCalledWith(expect.objectContaining({ top: 0 }));
    fireEvent.click(screen.getByText("system-back"));
    expect(path()).toBe("/prev");
  });

  it("切走再切回来，停在原来的位置", async () => {
    renderAt("/chat");
    const el = screen.getByTestId("scroller");
    sized(el);
    el.scrollTop = 400;
    fireEvent.scroll(el);
    fireEvent.click(barItem(/Home/));
    fireEvent.click(barItem(/Chat/));
    const again = screen.getByTestId("scroller");
    expect(again).not.toBe(el);
    // 内容晚一步才撑开：撑开之后放回去。
    again.scrollTop = 0;
    sized(again);
    again.append(document.createElement("p"));
    await waitFor(() => expect(again.scrollTop).toBe(400));
  });

  it("够高之后上面的骨架才换成内容、位置被带偏：再放回去，也不把带偏的位置记下来", async () => {
    renderAt("/chat");
    const el = screen.getByTestId("scroller");
    sized(el);
    el.scrollTop = 400;
    fireEvent.scroll(el);
    fireEvent.click(barItem(/Home/));
    fireEvent.click(barItem(/Chat/));
    const again = screen.getByTestId("scroller");
    sized(again);
    again.append(document.createElement("p"));
    await waitFor(() => expect(again.scrollTop).toBe(400));
    // 上面几块变矮，浏览器跟着内容挪了位置。
    again.scrollTop = 250;
    fireEvent.scroll(again);
    again.append(document.createElement("p"));
    await waitFor(() => expect(again.scrollTop).toBe(400));

    again.scrollTop = 250;
    fireEvent.scroll(again);
    fireEvent.click(barItem(/Home/));
    fireEvent.click(barItem(/Chat/));
    const third = screen.getByTestId("scroller");
    sized(third);
    third.append(document.createElement("p"));
    await waitFor(() => expect(third.scrollTop).toBe(400));
  });

  it("放回去之后再点当前页：回到顶部，内容再变也不拉回去", async () => {
    renderAt("/chat");
    const el = screen.getByTestId("scroller");
    sized(el);
    el.scrollTop = 400;
    fireEvent.scroll(el);
    fireEvent.click(barItem(/Home/));
    fireEvent.click(barItem(/Chat/));
    const again = screen.getByTestId("scroller");
    sized(again);
    again.append(document.createElement("p"));
    await waitFor(() => expect(again.scrollTop).toBe(400));
    again.scrollTo = ((o: ScrollToOptions) => {
      again.scrollTop = o.top ?? 0;
    }) as typeof again.scrollTo;
    fireEvent.pointerDown(barItem(/Chat/));
    fireEvent.click(barItem(/Chat/));
    expect(again.scrollTop).toBe(0);
    again.append(document.createElement("p"));
    await act(async () => {});
    expect(again.scrollTop).toBe(0);
  });

  it("回来时内容比原来短：停在够得着的最低处，不回到顶部", async () => {
    renderAt("/chat");
    const el = screen.getByTestId("scroller");
    sized(el);
    el.scrollTop = 400;
    fireEvent.scroll(el);
    fireEvent.click(barItem(/Home/));
    fireEvent.click(barItem(/Chat/));
    const again = screen.getByTestId("scroller");
    // 真浏览器会把超出的位置收回到底：这里最多滚 250。
    let top = 0;
    Object.defineProperty(again, "scrollTop", {
      configurable: true,
      get: () => top,
      set: (v: number) => {
        top = Math.min(v, 250);
      },
    });
    act(() => {
      again.append(document.createElement("p"));
    });
    await waitFor(() => expect(again.scrollTop).toBe(250));
  });

  it("内容撑开之前人已经动手滚了，就不再替他挪", async () => {
    renderAt("/chat");
    const el = screen.getByTestId("scroller");
    sized(el);
    el.scrollTop = 400;
    fireEvent.scroll(el);
    fireEvent.click(barItem(/Home/));
    fireEvent.click(barItem(/Chat/));
    const again = screen.getByTestId("scroller");
    // jsdom 不会把超出的位置收回来，先当作还没撑开时停在顶上。
    again.scrollTop = 0;
    fireEvent.touchStart(again);
    sized(again);
    again.append(document.createElement("p"));
    await act(async () => {});
    expect(again.scrollTop).toBe(0);
  });
});

describe("数字", () => {
  it("首页 = 在线设备上等我的对话 + 等我处理的审阅；对话不带数字，未读不算", async () => {
    renderAt("/chat");
    expect(await within(barItem(/Home/)).findByText("3")).toBeTruthy();
    expect(barItem(/Home/).textContent).toContain("3 things need you");
    expect(within(barItem(/Chat/)).queryByText(/\d/)).toBeNull();
  });

  it("正在首页时不显示", async () => {
    renderAt("/home");
    await waitFor(() => expect(reviewsNeedMe.get).toHaveBeenCalled());
    await act(async () => {});
    expect(within(barItem(/Home/)).queryByText("3")).toBeNull();
    fireEvent.click(barItem(/Chat/));
    expect(await within(barItem(/Home/)).findByText("3")).toBeTruthy();
  });

  it.each(["对话", "审阅"])(
    "%s 取不到时不显示，也不显示一半",
    async (which) => {
      if (which === "对话") serve(new Error("down"));
      else reviewsNeedMe.get.mockRejectedValue(new Error("down"));
      renderAt("/more");
      await screen.findByText(/online/).catch(() => null);
      await act(async () => {});
      expect(within(barItem(/Home/)).queryByText(/\d/)).toBeNull();
    },
  );

  it("后来取不到就收起，不停在旧数字上；设备上线时重数", async () => {
    renderAt("/chat");
    await within(barItem(/Home/)).findByText("3");
    const signal = (type: string) =>
      act(() => {
        vi.mocked(accountChannel.startAccountChannel)
          .mock.calls.at(-1)![0]
          .onRefresh(type);
      });

    serve({ needs_attention: 5, needs_attention_online: 4, unread: 0 });
    signal(accountChannel.AccountChannelDevicePresence);
    expect(await within(barItem(/Home/)).findByText("5")).toBeTruthy();

    serve(new Error("down"));
    signal(accountChannel.AccountChannelMirrorChanged);
    await waitFor(() =>
      expect(within(barItem(/Home/)).queryByText(/\d/)).toBeNull(),
    );
  });

  it("应用等授权：在菜单上时数字在应用上，不在时更多带标记", async () => {
    appsWaiting.count.mockResolvedValue(2);
    const first = renderAt("/chat");
    await waitFor(() =>
      expect(barItem(/More/).textContent).toContain(
        "2 apps are waiting for access",
      ),
    );
    expect(within(barItem(/More/)).queryByText("2")).toBeNull();
    first.unmount();

    localStorage.setItem(PHONE_MENU_KEY, '["apps"]');
    renderAt("/chat");
    expect(await within(barItem(/Apps/)).findByText("2")).toBeTruthy();
    expect(barItem(/More/).textContent).toBe("More");
  });
});

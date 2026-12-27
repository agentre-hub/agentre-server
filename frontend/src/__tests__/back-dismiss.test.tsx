/**
 * 手机上的浮层进历史（规格 2026-11-25 D1）：浮层开着时历史里有一条它的记号，
 * 系统返回退掉这一条 = 关浮层、停在原页；从界面关掉浮层则把这一条退掉，历史不变长。
 * 用 MemoryRouter 的 navigate(-1) 当「系统返回」。
 */
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import {
  StrictMode,
  useLayoutEffect,
  useState,
  type ComponentProps,
  type ReactNode,
} from "react";
import { vi } from "vitest";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
  ThemeProvider,
  TouchProvider,
} from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";
import SessionDetailHeader from "@/components/session/SessionDetailHeader";
import SessionReasoningEffortControl from "@/components/session/SessionReasoningEffortControl";
import type { MirrorIndexRow } from "@/pages/chat/chatRows";
import { PhoneChatIndex } from "@/pages/chat/PhoneChatIndex";
import { PhoneScopeSheet } from "@/pages/chat/PhoneScopeSheet";
import { FirstSaveDialog } from "@/pages/Chat";
import { ProjectDialogs } from "@/pages/chat/ProjectDialogs";
import {
  BrowserRouter,
  MemoryRouter,
  Router,
  UNSAFE_createBrowserHistory,
  useLocation,
  useNavigate,
  useNavigationType,
} from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { ConfirmSheet } from "@/components/console/ConfirmSheet";
import { useBackDismiss, useDropOrphanLayers } from "@/hooks/use-back-dismiss";

const originalMatchMedia = window.matchMedia;

function setViewport(mobile: boolean) {
  window.matchMedia = ((query: string) => ({
    matches: mobile && query.includes("max-width: 767px"),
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
});

afterEach(() => {
  window.matchMedia = originalMatchMedia;
});

function Overlay({ name }: { name: string }) {
  const [open, setOpen] = useState(false);
  useBackDismiss(open, () => setOpen(false));
  return (
    <div>
      <button onClick={() => setOpen(true)}>open-{name}</button>
      {open && (
        <div data-testid={`overlay-${name}`}>
          <button onClick={() => setOpen(false)}>close-{name}</button>
        </div>
      )}
    </div>
  );
}

function Probe() {
  const location = useLocation();
  const navigate = useNavigate();
  const type = useNavigationType();
  return (
    <div>
      <span data-testid="path">{location.pathname}</span>
      <span data-testid="navtype">{type}</span>
      <button onClick={() => navigate(-1)}>system-back</button>
      <button onClick={() => navigate("/other")}>go-other</button>
      <button onClick={() => navigate("/page?x=1", { replace: true })}>
        replace-self
      </button>
    </div>
  );
}

function renderPage(names: string[] = ["a"]) {
  return render(
    <MemoryRouter initialEntries={["/prev", "/page"]} initialIndex={1}>
      <Probe />
      {names.map((n) => (
        <Overlay key={n} name={n} />
      ))}
    </MemoryRouter>,
  );
}

const path = () => screen.getByTestId("path").textContent;
const back = () => fireEvent.click(screen.getByText("system-back"));

describe("useBackDismiss", () => {
  it("手机：系统返回关掉浮层并停在原页", () => {
    setViewport(true);
    renderPage();
    fireEvent.click(screen.getByText("open-a"));
    expect(screen.getByTestId("overlay-a")).toBeTruthy();
    back();
    expect(screen.queryByTestId("overlay-a")).toBeNull();
    expect(path()).toBe("/page");
  });

  it("手机：从界面关浮层把记号退掉，历史不变长（再返回直接回上一页）", () => {
    setViewport(true);
    renderPage();
    fireEvent.click(screen.getByText("open-a"));
    fireEvent.click(screen.getByText("close-a"));
    expect(screen.queryByTestId("overlay-a")).toBeNull();
    expect(path()).toBe("/page");
    back();
    expect(path()).toBe("/prev");
  });

  it("手机：嵌套的浮层由内向外逐层关", () => {
    setViewport(true);
    renderPage(["a", "b"]);
    fireEvent.click(screen.getByText("open-a"));
    fireEvent.click(screen.getByText("open-b"));
    back();
    expect(screen.queryByTestId("overlay-b")).toBeNull();
    expect(screen.getByTestId("overlay-a")).toBeTruthy();
    back();
    expect(screen.queryByTestId("overlay-a")).toBeNull();
    expect(path()).toBe("/page");
    back();
    expect(path()).toBe("/prev");
  });

  it("手机：浮层开着时路由换走，浮层跟着收起，也不再多退一格", () => {
    setViewport(true);
    renderPage();
    fireEvent.click(screen.getByText("open-a"));
    fireEvent.click(screen.getByText("go-other"));
    expect(path()).toBe("/other");
    expect(screen.queryByTestId("overlay-a")).toBeNull();
    expect(path()).toBe("/other");
  });

  it("手机：浮层开着时页面 replace 了地址，浮层留着，返回键仍先关浮层", () => {
    setViewport(true);
    renderPage();
    fireEvent.click(screen.getByText("open-a"));
    fireEvent.click(screen.getByText("replace-self"));
    expect(screen.getByTestId("overlay-a")).toBeTruthy();
    back();
    expect(screen.queryByTestId("overlay-a")).toBeNull();
    expect(path()).toBe("/page");
    // replace 没有多留一条：再返回直接回上一页。
    back();
    expect(path()).toBe("/prev");
  });

  it("手机：两层嵌套开着时页面 replace 了地址，两层都留着，返回由内向外逐层关，历史不多一格", () => {
    setViewport(true);
    renderPage(["a", "b"]);
    fireEvent.click(screen.getByText("open-a"));
    fireEvent.click(screen.getByText("open-b"));
    fireEvent.click(screen.getByText("replace-self"));
    expect(screen.getByTestId("overlay-a")).toBeTruthy();
    expect(screen.getByTestId("overlay-b")).toBeTruthy();
    back();
    expect(screen.queryByTestId("overlay-b")).toBeNull();
    expect(screen.getByTestId("overlay-a")).toBeTruthy();
    back();
    expect(screen.queryByTestId("overlay-a")).toBeNull();
    expect(path()).toBe("/page");
    back();
    expect(path()).toBe("/prev");
  });

  it("桌面：不碰历史，开关浮层都不产生导航", () => {
    setViewport(false);
    renderPage();
    fireEvent.click(screen.getByText("open-a"));
    expect(screen.getByTestId("navtype").textContent).toBe("POP");
    fireEvent.click(screen.getByText("close-a"));
    expect(screen.getByTestId("navtype").textContent).toBe("POP");
    act(() => back());
    expect(path()).toBe("/prev");
  });
});

describe("useBackDismiss 的 enabled", () => {
  function Forced({ on }: { on: boolean }) {
    const [open, setOpen] = useState(false);
    useBackDismiss(open, () => setOpen(false), on);
    return (
      <>
        <button onClick={() => setOpen(true)}>open-forced</button>
        {open ? <div data-testid="forced" /> : null}
      </>
    );
  }
  const page = (on: boolean) => (
    <MemoryRouter initialEntries={["/prev", "/page"]} initialIndex={1}>
      <Probe />
      <Forced on={on} />
    </MemoryRouter>
  );

  it("桌面宽度也能占一格；中途不再占满一屏时那一格退掉，浮层自己不关", () => {
    setViewport(false);
    const { rerender } = render(page(true));
    fireEvent.click(screen.getByText("open-forced"));
    back();
    expect(screen.queryByTestId("forced")).toBeNull();
    expect(path()).toBe("/page");

    fireEvent.click(screen.getByText("open-forced"));
    rerender(page(false));
    expect(screen.getByTestId("forced")).toBeTruthy();
    back();
    expect(path()).toBe("/prev");
  });
});

describe("useDropOrphanLayers：没有浮层认领的记号", () => {
  function Page() {
    useDropOrphanLayers();
    return <Overlay name="a" />;
  }
  const page = (entries: unknown[], index: number) => (
    <StrictMode>
      <MemoryRouter
        initialEntries={
          entries as ComponentProps<typeof MemoryRouter>["initialEntries"]
        }
        initialIndex={index}
      >
        <Probe />
        <Forward />
        <Page />
      </MemoryRouter>
    </StrictMode>
  );
  function Forward() {
    const navigate = useNavigate();
    return <button onClick={() => navigate(1)}>system-forward</button>;
  }
  const layered = (level: number) => ({
    pathname: "/page",
    state: { agentreBackDismiss: level },
  });

  it("浮层开着时刷新：记号收掉，再返回直接回上一页", () => {
    setViewport(true);
    render(page(["/prev", "/page", layered(1), layered(2)], 3));
    expect(screen.queryByTestId("overlay-a")).toBeNull();
    back();
    expect(path()).toBe("/prev");
  });

  it("关掉之后按前进：回到原处，浮层照样能开能关", () => {
    setViewport(true);
    render(page(["/prev", "/page"], 1));
    fireEvent.click(screen.getByText("open-a"));
    back();
    fireEvent.click(screen.getByText("system-forward"));
    fireEvent.click(screen.getByText("system-forward"));
    expect(screen.queryByTestId("overlay-a")).toBeNull();
    fireEvent.click(screen.getByText("open-a"));
    expect(screen.getByTestId("overlay-a")).toBeTruthy();
    back();
    expect(screen.queryByTestId("overlay-a")).toBeNull();
    expect(path()).toBe("/page");
    back();
    expect(path()).toBe("/prev");
  });

  it("浮层正开着、或正从界面关掉：不多退一格", () => {
    setViewport(true);
    render(page(["/prev", "/page"], 1));
    fireEvent.click(screen.getByText("open-a"));
    expect(screen.getByTestId("overlay-a")).toBeTruthy();
    fireEvent.click(screen.getByText("close-a"));
    expect(path()).toBe("/page");
    back();
    expect(path()).toBe("/prev");
  });

  it("直接打开地址：不碰历史", () => {
    setViewport(true);
    render(page(["/page"], 0));
    expect(screen.getByTestId("navtype").textContent).toBe("POP");
    expect(path()).toBe("/page");
  });
});

function Shell({ children }: { children: React.ReactNode }) {
  return (
    <MemoryRouter initialEntries={["/prev", "/chat"]} initialIndex={1}>
      <ThemeProvider>
        <TouchProvider touch>
          <Probe />
          {children}
        </TouchProvider>
      </ThemeProvider>
    </MemoryRouter>
  );
}

describe("各处浮层接上了返回键", () => {
  it("范围弹层：系统返回关掉它，停在原页", () => {
    setViewport(true);
    function Host() {
      const [open, setOpen] = useState(false);
      return (
        <>
          <button onClick={() => setOpen(true)}>show-scope</button>
          <PhoneScopeSheet
            open={open}
            onOpenChange={setOpen}
            tab="project"
            onTabChange={() => {}}
            selected={{ kind: "all" }}
            projects={[]}
            agentGroups={[]}
            machines={[]}
            onSelect={() => {}}
          />
        </>
      );
    }
    render(
      <Shell>
        <Host />
      </Shell>,
    );
    fireEvent.click(screen.getByText("show-scope"));
    expect(screen.getByRole("dialog")).toBeTruthy();
    back();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(path()).toBe("/chat");
  });

  it("对话信息：系统返回关掉它，停在原页", () => {
    setViewport(true);
    render(
      <Shell>
        <SessionDetailHeader
          isPage
          immersive
          sid="s1"
          identity={null}
          agent={null}
          agentPending={false}
          project={null}
          displayTitle="标题"
          machineName="box"
          machineOnline
          status="connected"
          running={false}
          decisionPending={false}
          stopping={false}
        />
      </Shell>,
    );
    fireEvent.click(screen.getByTestId("session-detail-menu-trigger"));
    expect(screen.getByRole("dialog")).toBeTruthy();
    back();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(path()).toBe("/chat");
  });

  it("新建项目弹层：系统返回关掉它，停在原页", () => {
    setViewport(true);
    function Host() {
      const [open, setOpen] = useState(false);
      const close = () => setOpen(false);
      return (
        <>
          <button onClick={() => setOpen(true)}>show-create</button>
          <ProjectDialogs
            create={{
              parent: open ? null : false,
              parentOptions: [],
              ports: { create: vi.fn() } as never,
              close,
              onCreated: close,
            }}
            settings={{
              project: null,
              parentOptions: [],
              ports: {} as never,
              close: () => {},
              onChanged: () => {},
            }}
            deletion={{
              project: null,
              childCount: 0,
              offlineMachines: [],
              ports: {} as never,
              close: () => {},
              onDeleted: () => {},
            }}
          />
        </>
      );
    }
    render(
      <Shell>
        <Host />
      </Shell>,
    );
    fireEvent.click(screen.getByText("show-create"));
    expect(screen.getByRole("dialog")).toBeTruthy();
    back();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(path()).toBe("/chat");
  });

  it("删除项目在手机上是底部抽屉：红色删除键在上，整宽 44px，取消在下", () => {
    setViewport(true);
    render(
      <Shell>
        <ProjectDialogs
          create={{
            parent: false,
            parentOptions: [],
            ports: {} as never,
            close: () => {},
            onCreated: () => {},
          }}
          settings={{
            project: null,
            parentOptions: [],
            ports: {} as never,
            close: () => {},
            onChanged: () => {},
          }}
          deletion={{
            project: { id: "p1", name: "Web" },
            childCount: 0,
            offlineMachines: [],
            ports: {} as never,
            close: () => {},
            onDeleted: () => {},
          }}
        />
      </Shell>,
    );
    const footer = screen.getByTestId("delete-project-footer");
    const buttons = footer.querySelectorAll("button");
    expect(buttons[0].getAttribute("data-testid")).toBe(
      "delete-project-submit",
    );
    expect(buttons[0].className).toContain("w-full");
    expect(buttons[0].className).toContain("min-h-11");
    expect(buttons[1].className).toContain("min-h-11");
  });

  it("第一次保存的说明框：系统返回关掉它，停在原页", () => {
    setViewport(true);
    function Host() {
      const [open, setOpen] = useState(false);
      return (
        <>
          <button onClick={() => setOpen(true)}>show-save</button>
          <FirstSaveDialog
            open={open}
            onOpenChange={setOpen}
            onConfirm={() => {}}
          />
        </>
      );
    }
    render(
      <Shell>
        <Host />
      </Shell>,
    );
    fireEvent.click(screen.getByText("show-save"));
    expect(screen.getByRole("dialog")).toBeTruthy();
    back();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(path()).toBe("/chat");
  });

  it("思考力度选择：系统返回关掉弹层，停在原页", async () => {
    setViewport(true);
    render(
      <Shell>
        <SessionReasoningEffortControl
          value=""
          backendValue=""
          onChange={() => {}}
        />
      </Shell>,
    );
    const trigger = screen.getByTestId("composer-reasoning-effort");
    fireEvent.click(trigger);
    await waitFor(() =>
      expect(trigger.getAttribute("aria-expanded")).toBe("true"),
    );
    back();
    await waitFor(() =>
      expect(trigger.getAttribute("aria-expanded")).toBe("false"),
    );
    expect(path()).toBe("/chat");
  });

  function renderIndex(rows: MirrorIndexRow[] = []) {
    const noop = vi.fn();
    function Host() {
      const [q, setQ] = useState("");
      return (
        <PhoneChatIndex
          scopeKey="all"
          scopeTitle="All"
          subtitle={{ text: "" }}
          onOpenScope={noop}
          onCompose={noop}
          searchQuery={q}
          onSearchChange={setQ}
          searchCount={0}
          settled
          rows={rows}
          filter="all"
          onFilterChange={noop}
          counts={{ attention: 0, running: 0, unread: 0 }}
          agents={[]}
          projects={[]}
          hideAgent={false}
          sessionPath={() => "/chat/x"}
          stopTurnOf={() => undefined}
          filterAgentOf={() => undefined}
          filterMachineOf={() => undefined}
          onDelete={noop}
          onSave={noop}
          hasOnlineMachine
          onFindOnMachine={noop}
          hasMore={false}
          loadingMore={false}
          loadMoreFailed={false}
          onLoadMore={noop}
        />
      );
    }
    return render(
      <Shell>
        <Host />
      </Shell>,
    );
  }

  it("搜索态：系统返回退出搜索，停在原页", () => {
    setViewport(true);
    renderIndex();
    fireEvent.click(
      screen.getByRole("button", { name: "Search conversation titles" }),
    );
    expect(screen.getByRole("searchbox")).toBeTruthy();
    back();
    expect(screen.queryByRole("searchbox")).toBeNull();
    expect(path()).toBe("/chat");
  });

  it("搜索态：点「取消」后焦点落回搜索键（触发它的控件已卸载过一次）", () => {
    setViewport(true);
    renderIndex();
    const search = screen.getByRole("button", {
      name: "Search conversation titles",
    });
    fireEvent.click(search);
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("searchbox")).toBeNull();
    expect(document.activeElement).toBe(
      screen.getByRole("button", { name: "Search conversation titles" }),
    );
    // 取消把记号退掉了：再返回回到上一页。
    back();
    expect(path()).toBe("/prev");
  });

  // 长按菜单（D1 / I1 收尾）：菜单是 Radix 的，自己不进历史；宿主用包的
  // onMenuOpenChange 登记记号，返回键走 menuOpen={false} 关掉它。
  const phoneRow = (key: string, title: string) =>
    ({
      key,
      id: key,
      conversationId: key,
      sessionId: 0,
      title,
      lifecycleState: "idle",
      updatedAt: Date.now(),
      machineFingerprint: "fp",
      deviceId: 1,
      saved: true,
    }) as unknown as MirrorIndexRow;

  function longPress(title: string) {
    fireEvent.contextMenu(screen.getByText(title));
  }

  it("长按菜单：系统返回只关菜单，停在原页", async () => {
    setViewport(true);
    renderIndex([phoneRow("a", "第一条")]);
    expect(path()).toBe("/chat");
    longPress("第一条");
    expect(screen.getByRole("menu")).toBeTruthy();
    back();
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    expect(path()).toBe("/chat");
    // 记号已被返回键用掉：再返回才是上一页。
    back();
    expect(path()).toBe("/prev");
  });

  it("长按菜单：选一项关菜单后记号退掉，历史不变长", async () => {
    setViewport(true);
    renderIndex([phoneRow("a", "第一条")]);
    longPress("第一条");
    fireEvent.click(screen.getByRole("menuitem", { name: /Delete/i }));
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    expect(path()).toBe("/chat");
    back();
    expect(path()).toBe("/prev");
  });

  it("长按菜单：先后长按两行，各行菜单各自开关，返回一次只收最后那个", async () => {
    setViewport(true);
    renderIndex([phoneRow("a", "第一条"), phoneRow("b", "第二条")]);
    longPress("第一条");
    expect(screen.getAllByRole("menu")).toHaveLength(1);
    longPress("第二条");
    await waitFor(() => expect(screen.getAllByRole("menu")).toHaveLength(1));
    back();
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    expect(path()).toBe("/chat");
    back();
    expect(path()).toBe("/prev");
  });

  it("桌面宽度：长按菜单不碰历史", async () => {
    setViewport(false);
    renderIndex([phoneRow("a", "第一条")]);
    longPress("第一条");
    expect(screen.getByRole("menu")).toBeTruthy();
    fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    // 没压过记号：一次返回就回上一页。
    back();
    expect(path()).toBe("/prev");
  });

  it("长按菜单贴在被按的那一行下方（包的锚定记号），行是 44px 触屏档", () => {
    setViewport(true);
    renderIndex([phoneRow("a", "第一条")]);
    longPress("第一条");
    const menu = screen.getByRole("menu");
    expect(menu.dataset.slot).toBe("context-menu-content");
    // 锚定过的菜单带 data-anchor-side（jsdom 量位置全是 0，只认包写的这一记号）。
    expect(["below", "above"]).toContain(menu.dataset.anchorSide);
    for (const item of screen.getAllByRole("menuitem"))
      expect(item.className).toContain("min-h-11");
  });
});

/**
 * 浏览器里 history.go 是异步的（jsdom 同样排进任务队列）：一层关、一层开落在同一次
 * 提交里时，关的那层退记号与开的那层压记号会交错。这里用 BrowserRouter 跑真实的
 * 异步返回，而不是 MemoryRouter 的同步 go。
 */
describe("浏览器异步返回下：从一层浮层里开另一层", () => {
  const winPath = () => window.location.pathname;
  const browserBack = () => act(() => window.history.back());
  const layerOf = () =>
    (window.history.state?.usr as Record<string, unknown> | undefined)
      ?.agentreBackDismiss;

  beforeEach(() => {
    window.history.replaceState(null, "", "/prev");
    window.history.pushState(null, "", "/chat");
  });

  it("对话信息 → 删除：确认 sheet 开着，系统返回只关 sheet、停在原页", async () => {
    setViewport(true);
    function Host() {
      const [confirm, setConfirm] = useState(false);
      return (
        <>
          <SessionDetailHeader
            isPage
            immersive
            sid="s1"
            identity={null}
            agent={null}
            agentPending={false}
            project={null}
            displayTitle="标题"
            machineName="box"
            machineOnline
            status="connected"
            running={false}
            decisionPending={false}
            stopping={false}
            onDelete={() => setConfirm(true)}
          />
          <ConfirmSheet
            open={confirm}
            title="delete?"
            actions={[{ label: "do-delete", onSelect: () => {} }]}
            onCancel={() => setConfirm(false)}
          />
        </>
      );
    }
    render(
      <BrowserRouter>
        <ThemeProvider>
          <TouchProvider touch>
            <Host />
          </TouchProvider>
        </ThemeProvider>
      </BrowserRouter>,
    );
    fireEvent.click(screen.getByTestId("session-detail-menu-trigger"));
    await waitFor(() => expect(layerOf()).toBe(1));
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    // 记号由信息层直接让给 sheet，没有要等的：sheet 一露面就能按返回。
    await screen.findByTestId("confirm-sheet");

    browserBack();
    await waitFor(() =>
      expect(screen.queryByTestId("confirm-sheet")).toBeNull(),
    );
    expect(winPath()).toBe("/chat");
    browserBack();
    await waitFor(() => expect(winPath()).toBe("/prev"));
  });

  it("••• 菜单项开确认层（菜单项先单独提交、菜单后关）：返回只关确认层，历史不多一格", async () => {
    setViewport(true);
    function Host() {
      const [menu, setMenu] = useState(false);
      const [confirm, setConfirm] = useState(false);
      useBackDismiss(menu, () => setMenu(false));
      return (
        <>
          <DropdownMenu open={menu} onOpenChange={setMenu}>
            <DropdownMenuTrigger>more</DropdownMenuTrigger>
            <DropdownMenuContent>
              <DropdownMenuItem onSelect={() => setConfirm(true)}>
                ask
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
          <ConfirmSheet
            open={confirm}
            title="sure?"
            actions={[{ label: "yes", onSelect: () => {} }]}
            onCancel={() => setConfirm(false)}
          />
        </>
      );
    }
    render(
      <BrowserRouter>
        <ThemeProvider>
          <Host />
        </ThemeProvider>
      </BrowserRouter>,
    );
    fireEvent.pointerDown(screen.getByText("more"), {
      button: 0,
      ctrlKey: false,
    });
    await screen.findByRole("menu");
    await waitFor(() => expect(layerOf()).toBe(1));
    fireEvent.click(screen.getByText("ask"));
    await screen.findByTestId("confirm-sheet");
    // 确认层压在菜单上面（第 2 层）；等菜单那一格真的退掉。
    await waitFor(() => expect(layerOf()).toBe(1));
    expect(screen.getByTestId("confirm-sheet")).toBeTruthy();

    browserBack();
    await waitFor(() =>
      expect(screen.queryByTestId("confirm-sheet")).toBeNull(),
    );
    expect(winPath()).toBe("/chat");
    browserBack();
    await waitFor(() => expect(winPath()).toBe("/prev"));
  });
});

/**
 * BrowserRouter 用 transition 提交地址：记号已经压进历史、React 却还没提交新地址，页面
 * 忙时这一段能拖很久，其间到的几次变化最后只提交最新的那一个。`HeldRouter` 用同一份
 * 浏览器历史，把这一段固定住，不靠抢时间。
 */
describe("浏览器历史已经变了、地址还没提交", () => {
  const winPath = () => window.location.pathname;
  const layerOf = () =>
    (window.history.state?.usr as Record<string, unknown> | undefined)
      ?.agentreBackDismiss;
  type Committed = Pick<
    ReturnType<typeof UNSAFE_createBrowserHistory>,
    "action" | "location"
  >;
  let held = false;
  let commitLatest = () => {};

  function HeldRouter({ children }: { children: ReactNode }) {
    const [history] = useState(() =>
      UNSAFE_createBrowserHistory({ v5Compat: true }),
    );
    const [committed, setCommitted] = useState<Committed>({
      action: history.action,
      location: history.location,
    });
    useLayoutEffect(() => {
      commitLatest = () =>
        setCommitted({ action: history.action, location: history.location });
      return history.listen(() => {
        if (!held) commitLatest();
      });
    }, [history]);
    return (
      <Router
        location={committed.location}
        navigationType={committed.action}
        navigator={history}
      >
        {children}
      </Router>
    );
  }
  const holdLocation = () => {
    held = true;
  };
  const commitLocation = () => {
    held = false;
    act(() => commitLatest());
  };
  /** 按一下系统返回，等浏览器真的退到位。 */
  const browserBack = () =>
    act(async () => {
      const popped = new Promise((resolve) =>
        window.addEventListener("popstate", resolve, { once: true }),
      );
      window.history.back();
      await popped;
    });

  /** 一次点击里关 a 开 b；`order` 是两层的 effect 先后。 */
  function Swap({ order }: { order: "close-first" | "open-first" }) {
    const [a, setA] = useState(false);
    const [b, setB] = useState(false);
    const layerA = (
      <Layer key="a" name="a" open={a} close={() => setA(false)} />
    );
    const layerB = (
      <Layer key="b" name="b" open={b} close={() => setB(false)} />
    );
    return (
      <>
        <button onClick={() => setA(true)}>open-a</button>
        <button
          onClick={() => {
            setA(false);
            setB(true);
          }}
        >
          swap
        </button>
        {order === "close-first" ? [layerA, layerB] : [layerB, layerA]}
      </>
    );
  }
  function Layer({
    name,
    open,
    close,
  }: {
    name: string;
    open: boolean;
    close: () => void;
  }) {
    useBackDismiss(open, close);
    return open ? <div data-testid={`overlay-${name}`} /> : null;
  }
  const renderSwap = (order: "close-first" | "open-first") =>
    render(
      <HeldRouter>
        <Swap order={order} />
      </HeldRouter>,
    );

  beforeEach(() => {
    setViewport(true);
    window.history.replaceState(null, "", "/prev");
    window.history.pushState(null, "", "/chat");
  });
  afterEach(() => {
    held = false;
  });

  it("刚打开就按返回：关掉这一层，停在原页", async () => {
    render(
      <HeldRouter>
        <Overlay name="a" />
      </HeldRouter>,
    );
    holdLocation();
    fireEvent.click(screen.getByText("open-a"));
    expect(layerOf()).toBe(1);

    await browserBack();
    commitLocation();

    expect(screen.queryByTestId("overlay-a")).toBeNull();
    expect(winPath()).toBe("/chat");
    await browserBack();
    expect(winPath()).toBe("/prev");
  });

  it("前一层的记号还在退，紧接着（另一次提交）又开一层：等退完再压，历史不多一格", async () => {
    render(
      <HeldRouter>
        <Overlay name="a" />
        <Overlay name="b" />
      </HeldRouter>,
    );
    fireEvent.click(screen.getByText("open-a"));
    const keyOfA = window.history.state?.key;
    fireEvent.click(screen.getByText("close-a"));
    fireEvent.click(screen.getByText("open-b"));
    await waitFor(() => {
      expect(layerOf()).toBe(1);
      expect(window.history.state?.key).not.toBe(keyOfA);
    });

    await browserBack();

    await waitFor(() => expect(screen.queryByTestId("overlay-b")).toBeNull());
    expect(winPath()).toBe("/chat");
    await browserBack();
    expect(winPath()).toBe("/prev");
  });

  it("新的一层正在接过下面那层的记号时按返回：关掉新的一层，停在原页", async () => {
    render(
      <HeldRouter>
        <Overlay name="a" />
        <Overlay name="b" />
      </HeldRouter>,
    );
    fireEvent.click(screen.getByText("open-a"));
    await act(async () => {});
    fireEvent.click(screen.getByText("open-b"));
    await act(async () => {});
    expect(layerOf()).toBe(2);
    holdLocation();
    const popped = new Promise((resolve) =>
      window.addEventListener("popstate", resolve, { once: true }),
    );
    fireEvent.click(screen.getByText("close-a"));
    await act(async () => {
      await popped;
    });
    expect(layerOf()).toBe(1);

    await browserBack();
    commitLocation();

    expect(screen.queryByTestId("overlay-b")).toBeNull();
    expect(winPath()).toBe("/chat");
    await browserBack();
    expect(winPath()).toBe("/prev");
  });

  for (const landed of [true, false]) {
    it(`换地址和换层落在同一次提交里（前一层的地址${landed ? "已" : "还没"}提交）：新的一层压自己的记号`, async () => {
      function FollowSearch() {
        const { search } = useLocation();
        const navigate = useNavigate();
        const [a, setA] = useState(false);
        const [b, setB] = useState(true);
        const onX = search === "?x=1";
        return (
          <>
            <button onClick={() => setA(true)}>open-a</button>
            <button onClick={() => navigate("/chat?x=1")}>go-x</button>
            <Layer name="a" open={a && !onX} close={() => setA(false)} />
            <Layer name="b" open={b && onX} close={() => setB(false)} />
          </>
        );
      }
      render(
        <HeldRouter>
          <FollowSearch />
        </HeldRouter>,
      );
      if (!landed) holdLocation();
      fireEvent.click(screen.getByText("open-a"));
      await act(async () => {});
      fireEvent.click(screen.getByText("go-x"));
      commitLocation();
      expect(screen.getByTestId("overlay-b")).toBeTruthy();
      expect(layerOf()).toBe(1);

      await browserBack();

      await waitFor(() => expect(screen.queryByTestId("overlay-b")).toBeNull());
      expect(window.location.search).toBe("?x=1");
    });
  }

  it("浮层开着时页面 replace 了地址：收记号的那一退不算按返回，浮层留着", async () => {
    function ReplaceSearch() {
      const navigate = useNavigate();
      return (
        <button onClick={() => navigate("/chat?x=1", { replace: true })}>
          replace-x
        </button>
      );
    }
    render(
      <HeldRouter>
        <Overlay name="a" />
        <ReplaceSearch />
      </HeldRouter>,
    );
    fireEvent.click(screen.getByText("open-a"));
    await act(async () => {});
    const popped = new Promise((resolve) =>
      window.addEventListener("popstate", resolve, { once: true }),
    );
    fireEvent.click(screen.getByText("replace-x"));
    await act(async () => {
      await popped;
    });
    await waitFor(() => expect(layerOf()).toBe(1));
    expect(window.location.search).toBe("?x=1");
    expect(screen.getByTestId("overlay-a")).toBeTruthy();

    await browserBack();

    await waitFor(() => expect(screen.queryByTestId("overlay-a")).toBeNull());
    expect(winPath()).toBe("/chat");
  });

  for (const order of ["close-first", "open-first"] as const) {
    it(`已经按了返回、地址还没提交时又换层（${order}）：不会多退一格离开原页`, async () => {
      renderSwap(order);
      fireEvent.click(screen.getByText("open-a"));
      await act(async () => {});
      holdLocation();
      await browserBack();
      fireEvent.click(screen.getByText("swap"));
      commitLocation();
      // 多退的那一格是异步的：等一次真的往返，确认没有排着的返回。
      await act(async () => {
        const popped = new Promise((resolve) =>
          window.addEventListener("popstate", resolve, { once: true }),
        );
        window.history.forward();
        await popped;
      });
      expect(winPath()).toBe("/chat");
    });
  }

  for (const order of ["close-first", "open-first"] as const) {
    it(`一层换成另一层后马上按返回（${order}）：只关新的一层，停在原页`, async () => {
      renderSwap(order);
      fireEvent.click(screen.getByText("open-a"));
      expect(layerOf()).toBe(1);
      fireEvent.click(screen.getByText("swap"));

      await browserBack();

      await waitFor(() => expect(screen.queryByTestId("overlay-b")).toBeNull());
      expect(winPath()).toBe("/chat");
      await browserBack();
      expect(winPath()).toBe("/prev");
    });

    it(`前一层的地址还没提交就换成另一层（${order}）：历史不多一格，一次返回就关`, async () => {
      renderSwap(order);
      holdLocation();
      fireEvent.click(screen.getByText("open-a"));
      fireEvent.click(screen.getByText("swap"));
      commitLocation();
      expect(screen.getByTestId("overlay-b")).toBeTruthy();

      await browserBack();

      await waitFor(() => expect(screen.queryByTestId("overlay-b")).toBeNull());
      expect(winPath()).toBe("/chat");
      await browserBack();
      expect(winPath()).toBe("/prev");
    });
  }
});

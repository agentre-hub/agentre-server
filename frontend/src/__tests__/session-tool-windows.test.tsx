/**
 * 控制台会话页的右侧栏：桌面宽度用共享骨架（图标条、停靠、浮动、最大化、布局记忆），
 * 大纲与会话信息只读已保存的会话内容。
 */
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";
import {
  MemoryRouter,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import SessionDetailView from "@/components/session/SessionDetailView";
import {
  loadMirrorTail,
  type MirrorSessionItem,
} from "@/components/session/sessionMirror";
import { useConsoleToolWindows } from "@/components/session/toolwindows";
import {
  consoleToolWindowLayout,
  TOOL_WINDOW_LAYOUT_KEY,
} from "@/components/session/toolwindows/layout";
import {
  conversationCreatedAt,
  sessionUsageTotals,
} from "@/components/session/toolwindows/session-info";
import type { SessionEventFrame } from "@/components/session/transcriptFrame";
import { useIsMobile } from "@/components/use-is-mobile";
import { useRelayChannel } from "@/hooks/use-relay";
import i18n from "@/i18n";
import { api } from "@/lib/api";
import {
  makeDevice,
  makeMirrorRow,
  makeReviewList,
  pbCapabilities,
  pbPendingWaiters,
  pbSessionList,
} from "./review-fixtures";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn(() => ({ stop: () => {} })) };
});
vi.mock("@/hooks/use-relay", () => ({ useRelayChannel: vi.fn() }));
vi.mock("@/components/session/sessionMirror", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("@/components/session/sessionMirror")>();
  return { ...actual, loadMirrorTail: vi.fn() };
});
vi.mock("@/components/session/toolwindows", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("@/components/session/toolwindows")>();
  return {
    ...actual,
    useConsoleToolWindows: vi.fn(actual.useConsoleToolWindows),
  };
});
vi.mock("@/components/use-is-mobile", () => ({
  useIsMobile: vi.fn(() => false),
}));

const mockedApi = vi.mocked(api);
const mockedTail = vi.mocked(loadMirrorTail);

// 2024-11-29T21:20:00.000Z
const CREATED_AT = 1_732_915_200_000;
const CONV = `${CREATED_AT.toString(16)
  .padStart(12, "0")
  .replace(/^(.{8})/, "$1-")}-7000-8000-00000000c001`;

let seq = 0;
function frame(event: Record<string, unknown>): SessionEventFrame {
  seq += 1;
  return {
    seq,
    event,
    sessionId: 1,
    createtime: CREATED_AT + seq * 60_000,
  } as unknown as SessionEventFrame;
}

function turns(): SessionEventFrame[] {
  return [
    frame({ kind: "user_message", text: "修一下导出" }),
    frame({ kind: "text_delta", text: "改好了" }),
    frame({
      kind: "usage_recorded",
      dedupeId: "u1",
      model: "claude-sonnet-4-6",
      inputTokens: 1200,
      outputTokens: 300,
      cacheReadTokens: 9000,
    }),
    frame({ kind: "done", model: "claude-sonnet-4-6" }),
    frame({ kind: "user_message", text: "再补一条测试" }),
    frame({ kind: "text_delta", text: "补好了" }),
    frame({ kind: "done", model: "claude-sonnet-4-6" }),
  ];
}

function mirrorTail(events: SessionEventFrame[], hasBefore = false) {
  mockedTail.mockResolvedValue({
    events,
    lastSeq: seq,
    oldestSeq: 1,
    hasBefore,
    frameCount: events.length,
  });
}

/** 设备离线、中继没连上：窗口只有已保存的内容可用。 */
function offline() {
  vi.mocked(useRelayChannel).mockReturnValue({
    client: null,
    relayState: "disconnected",
    relayTicket: null,
    relayTicketError: null,
    handshakeRejection: null,
    reconnect: vi.fn(),
  } as unknown as ReturnType<typeof useRelayChannel>);
  mockedApi.mockImplementation(async (path: string) => {
    if (path === "/v1/auth/me")
      return {
        user_id: 1,
        csrf_token: "t",
        is_admin: false,
        port_forward: { enabled: true, same_site: true },
      };
    if (path === "/v1/devices")
      return { devices: [makeDevice({ online: false })] };
    if (path === "/v1/workspace/agents")
      return { agents: [{ sync_id: "agent-coder", name: "后端工程师" }] };
    if (path === "/v1/workspace/projects") return { projects: [] };
    if (path === "/v1/engine/providers") return { providers: [] };
    if (path === "/v1/engine/profiles") return { profiles: [] };
    if (path === "/v1/reviews") return makeReviewList([]);
    return {};
  });
}

/** 账号里有一个网页应用，设备都离线。 */
function withWebApp() {
  const base = mockedApi.getMockImplementation()!;
  mockedApi.mockImplementation(async (path: string, init) => {
    if (path === "/v1/workspace/web-apps")
      return {
        web_apps: [
          {
            sync_id: "notes",
            version: 1,
            updated_at: 1,
            payload: { name: "便签", html: "<p>便签内容</p>" },
          },
        ],
      };
    return base(path, init);
  });
}

function detail(row: Partial<MirrorSessionItem> = {}) {
  return (
    <SessionDetailView
      deviceId={1}
      conversationId={row.conversation_id ?? CONV}
      initialRow={makeMirrorRow({
        conversation_id: CONV,
        agent_sync_id: "agent-coder",
        ...row,
      })}
      form="embedded"
    />
  );
}

function view(row: Partial<MirrorSessionItem> = {}) {
  return (
    <ThemeProvider>
      <MemoryRouter initialEntries={["/chat"]}>{detail(row)}</MemoryRouter>
    </ThemeProvider>
  );
}

/** 已登记的窗口，按默认槽位的顺序。 */
const WINDOW_NAMES = [
  "大纲",
  "变更",
  "审阅",
  "网页预览",
  "目录",
  "关联",
  "会话信息",
  "终端",
];

const icon = (name: string) =>
  within(screen.getByTestId("tool-window-strip")).getByRole("button", { name });
const shownWindow = (id: string) =>
  document.querySelector<HTMLElement>(`[data-tool-window="${id}"]`);

beforeEach(async () => {
  vi.mocked(useIsMobile).mockReturnValue(false);
  localStorage.clear();
  consoleToolWindowLayout.rehydrate();
  mockedApi.mockReset();
  mockedTail.mockReset();
  seq = 0;
  await i18n.changeLanguage("zh-CN");
  offline();
  mirrorTail(turns());
});

describe("右侧栏骨架", () => {
  it("图标条只列接上了数据的窗口与「添加应用」", async () => {
    render(view());
    const strip = await screen.findByTestId("tool-window-strip");
    expect(
      within(strip)
        .getAllByRole("button")
        .map((b) => b.getAttribute("aria-label")),
    ).toEqual([...WINDOW_NAMES.slice(0, -1), "添加应用", "终端"]);
  });

  it("对话自己画内容页，工具窗与图标条在它旁边", async () => {
    render(view());
    const strip = await screen.findByTestId("tool-window-strip");
    fireEvent.click(icon("大纲"));

    const root = screen.getByTestId("session-detail-view");
    expect(root.hasAttribute("data-own-sheet")).toBe(true);
    const sheet = root.querySelector<HTMLElement>(".content-sheet")!;
    expect(
      sheet.contains(screen.getByTestId("session-detail-transcript")),
    ).toBe(true);
    expect(sheet.contains(strip)).toBe(false);
    expect(sheet.contains(shownWindow("outline"))).toBe(false);
  });

  it("开着什么、放在哪、怎么放存在浏览器本地，刷新后照旧", async () => {
    const first = render(view());
    await screen.findByTestId("tool-window-strip");
    fireEvent.click(icon("大纲"));
    fireEvent.click(icon("会话信息"));
    act(() => consoleToolWindowLayout.getState().setMode("outline", "float"));
    first.unmount();
    expect(localStorage.getItem(TOOL_WINDOW_LAYOUT_KEY)).not.toBeNull();

    act(() => consoleToolWindowLayout.rehydrate());
    render(view());
    await screen.findByTestId("tool-window-strip");
    expect(shownWindow("outline")?.dataset.floating).toBe("true");
    expect(shownWindow("sessionInfo")).toBeTruthy();
  });

  it("有项目与没有项目的对话，右侧各记一份", async () => {
    const { rerender } = render(view({ project_sync_id: "p1" }));
    await screen.findByTestId("tool-window-strip");
    fireEvent.click(icon("大纲"));
    expect(shownWindow("outline")).toBeTruthy();

    rerender(view({ conversation_id: `${CONV.slice(0, -1)}2` }));
    expect(shownWindow("outline")).toBeNull();
    fireEvent.click(icon("会话信息"));

    rerender(view({ project_sync_id: "p1" }));
    expect(shownWindow("outline")).toBeTruthy();
    expect(shownWindow("sessionInfo")).toBeNull();
  });

  it("布局里不认识的窗口不显示，记录留着", async () => {
    localStorage.setItem(
      TOOL_WINDOW_LAYOUT_KEY,
      JSON.stringify({
        state: {
          slotOf: { "app:gone": "rightBottom" },
          shown: { rightTop: null, rightBottom: "app:gone" },
        },
      }),
    );
    consoleToolWindowLayout.rehydrate();
    render(view({ project_sync_id: "p1" }));
    await screen.findByTestId("tool-window-strip");
    expect(document.querySelector("[data-tool-window]")).toBeNull();
    fireEvent.click(icon("大纲"));

    const saved = JSON.parse(localStorage.getItem(TOOL_WINDOW_LAYOUT_KEY)!);
    expect(saved.state.slotOf["app:gone"]).toBe("rightBottom");
    expect(saved.state.shown).toMatchObject({
      rightTop: "outline",
      rightBottom: "app:gone",
    });
  });

  it("焦点在窗口里：Esc 回到输入框、最大化组合键切换；⇧Esc 归浏览器，不拦", async () => {
    render(view());
    await screen.findByTestId("tool-window-strip");
    fireEvent.click(icon("大纲"));
    const frame = shownWindow("outline")!;
    expect(document.activeElement).toBe(frame);

    const maximize = { key: "'", code: "Quote", ctrlKey: true, shiftKey: true };
    fireEvent.keyDown(frame, maximize);
    expect(shownWindow("outline")?.dataset.maximized).toBe("true");
    fireEvent.keyDown(shownWindow("outline")!, maximize);
    expect(shownWindow("outline")?.dataset.maximized).toBe("false");

    // fireEvent 返回 false = 有人 preventDefault 了。
    expect(
      fireEvent.keyDown(shownWindow("outline")!, {
        key: "Escape",
        shiftKey: true,
      }),
    ).toBe(true);
    expect(fireEvent.keyDown(shownWindow("outline")!, { key: "Escape" })).toBe(
      false,
    );
  });

  it("第一次打开与桌面端一样：有项目的对话显示变更与目录，没有项目的收着", async () => {
    const shown = () =>
      [...document.querySelectorAll<HTMLElement>("[data-tool-window]")].map(
        (el) => el.dataset.toolWindow,
      );
    const { unmount } = render(view({ project_sync_id: "p1" }));
    await screen.findByTestId("tool-window-strip");
    expect(shown()).toEqual(["changes", "directory"]);
    unmount();

    render(view());
    await screen.findByTestId("tool-window-strip");
    expect(shown()).toEqual([]);
  });

  it("交给窗口「在不在账号里」：没有这一行时是否，存进来之后是", async () => {
    const saved = () =>
      vi.mocked(useConsoleToolWindows).mock.lastCall?.[0].savedToAccount;
    const page = (row?: MirrorSessionItem) => (
      <ThemeProvider>
        <MemoryRouter initialEntries={["/chat"]}>
          <SessionDetailView
            deviceId={1}
            conversationId={CONV}
            initialRow={row}
            form="embedded"
          />
        </MemoryRouter>
      </ThemeProvider>
    );
    mirrorTail([]);
    const { rerender } = render(page());
    await waitFor(() => expect(mockedTail).toHaveBeenCalled());
    await act(async () => {});
    expect(saved()).toBe(false);

    rerender(page(makeMirrorRow({ conversation_id: CONV })));
    expect(saved()).toBe(true);
  });

  it("图标条末尾能加应用：选中就打开，别的项目里没有它", async () => {
    withWebApp();
    const { rerender } = render(view({ project_sync_id: "p1" }));
    await screen.findByTestId("tool-window-strip");
    fireEvent.click(await screen.findByRole("button", { name: "添加应用" }));
    fireEvent.click(await screen.findByRole("button", { name: /便签/ }));
    await waitFor(() => expect(shownWindow("app:web:notes")).toBeTruthy());
    const page = await screen.findByTitle("便签");
    expect(page.getAttribute("srcdoc")).toContain("便签内容");

    rerender(
      view({
        project_sync_id: "p2",
        conversation_id: `${CONV.slice(0, -1)}2`,
      }),
    );
    expect(
      within(screen.getByTestId("tool-window-strip")).queryByRole("button", {
        name: "便签",
      }),
    ).toBeNull();
  });

  it("手机宽度没有图标条与工具窗，对话不另画内容页", async () => {
    vi.mocked(useIsMobile).mockReturnValue(true);
    act(() => consoleToolWindowLayout.getState().show("outline"));
    render(view());
    await screen.findByText("改好了");
    expect(screen.queryByTestId("tool-window-strip")).toBeNull();
    expect(document.querySelector("[data-tool-window]")).toBeNull();
    expect(document.querySelector(".content-sheet")).toBeNull();
  });
});

describe("大纲（设备离线）", () => {
  it("按轮列出用户消息，点一条把转录滚过去", async () => {
    render(view());
    await screen.findByText("改好了");
    fireEvent.click(icon("大纲"));
    const outline = within(shownWindow("outline")!);
    expect(outline.getByText("修一下导出")).toBeTruthy();
    expect(outline.getByText("第 2 轮")).toBeTruthy();

    const scrolled: (string | null)[] = [];
    const original = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function (this: Element) {
      scrolled.push(this.getAttribute("data-message-id"));
    };
    try {
      fireEvent.click(outline.getByText("再补一条测试"));
    } finally {
      Element.prototype.scrollIntoView = original;
    }
    const row = screen
      .getByTestId("session-detail-transcript")
      .querySelector(`[data-message-id="${scrolled[0]}"]`);
    expect(row?.textContent).toContain("再补一条测试");
  });

  it("只载入了后面一段时，不说「第 N 轮」；「加载更早的」读完整段后才说", async () => {
    mirrorTail(turns(), true);
    render(view());
    await screen.findByText("改好了");
    fireEvent.click(icon("大纲"));
    const outline = within(shownWindow("outline")!);
    expect(outline.getByText("修一下导出")).toBeTruthy();
    expect(outline.queryByText(/第 \d 轮/)).toBeNull();

    mirrorTail([
      { ...frame({ kind: "user_message", text: "最早的一句" }), seq: 0 },
    ]);
    fireEvent.click(outline.getByRole("button", { name: /更早/ }));
    expect(await outline.findByText("最早的一句")).toBeTruthy();
    expect(outline.getByText("第 3 轮")).toBeTruthy();
    expect(outline.queryByRole("button", { name: /更早/ })).toBeNull();
  });

  it("高亮此刻看着的那一轮：看着回答时算在它的提问上", async () => {
    let report: IntersectionObserverCallback = () => {};
    vi.stubGlobal(
      "IntersectionObserver",
      class {
        constructor(cb: IntersectionObserverCallback) {
          report = cb;
        }
        observe() {}
        unobserve() {}
        disconnect() {}
      },
    );
    try {
      render(view());
      await screen.findByText("补好了");
      fireEvent.click(icon("大纲"));
      const answer = screen
        .getByText("补好了")
        .closest<HTMLElement>("[data-message-id]")!;
      act(() =>
        report(
          [{ isIntersecting: true, target: answer }] as never,
          {} as IntersectionObserver,
        ),
      );
      expect(
        within(shownWindow("outline")!)
          .getByText("再补一条测试")
          .closest("button")
          ?.getAttribute("aria-current"),
      ).toBe("true");
    } finally {
      vi.unstubAllGlobals();
    }
  });
});

describe("会话信息（设备离线）", () => {
  const row = (key: string) =>
    screen.queryByTestId(`session-info-row-${key}`)?.textContent;

  it("显示已保存内容里有的，取不到的整行不出现，没有「复制启动命令」", async () => {
    render(view());
    await screen.findByText("改好了");
    fireEvent.click(icon("会话信息"));

    expect(row("agent")).toContain("后端工程师");
    expect(row("model")).toContain("claude-sonnet-4-6");
    expect(row("created")).toContain(new Date(CREATED_AT).toLocaleString());
    expect(row("created")).toContain("2 轮");
    expect(row("usage")).toMatch(/1\.2k.*300.*9(\.0)?k/i);
    for (const key of ["engine", "memory", "location", "cliSession"])
      expect(row(key)).toBeUndefined();
    expect(
      within(shownWindow("sessionInfo")!).queryByText(/启动命令/),
    ).toBeNull();
  });

  it("历史没全载入时，不报轮数与累计用量", async () => {
    mirrorTail(turns(), true);
    render(view());
    await screen.findByText("改好了");
    fireEvent.click(icon("会话信息"));
    expect(row("created")).not.toMatch(/\d 轮/);
    expect(row("usage")).toBeUndefined();
  });

  it("创建时间取自会话号；不是 v7 的认不出", () => {
    expect(conversationCreatedAt(CONV)).toBe(CREATED_AT);
    expect(
      conversationCreatedAt("0193a000-0000-4000-8000-00000000c001"),
    ).toBeNull();
    expect(conversationCreatedAt("42")).toBeNull();
  });

  it("累计用量：同一笔重送只算一次，子代理也算；一笔都没有是 null", () => {
    const usage = (dedupeId: string, inputTokens: number, subagent = false) =>
      frame({ kind: "usage_recorded", dedupeId, inputTokens, subagent });
    expect(
      sessionUsageTotals([usage("a", 10), usage("a", 10), usage("b", 5, true)]),
    ).toEqual({ input: 15, output: 0, cacheHits: 0 });
    expect(sessionUsageTotals([frame({ kind: "done" })])).toBeNull();
  });
});

/** 会话区放不下「对话 + 停靠的窗口」：手机、窄的桌面窗口。 */
describe("占满一屏的窗口", () => {
  let areaWidth = 0;
  let observers: { cb: () => void; el?: Element }[] = [];

  function LocationProbe() {
    const location = useLocation();
    const navigate = useNavigate();
    return (
      <>
        <span data-testid="path">{location.pathname}</span>
        <button onClick={() => navigate(-1)}>system-back</button>
      </>
    );
  }

  function openAt(width: number, row: Partial<MirrorSessionItem> = {}) {
    areaWidth = width;
    return render(
      <ThemeProvider>
        <MemoryRouter initialEntries={["/prev", "/chat"]} initialIndex={1}>
          <LocationProbe />
          <Routes>
            <Route path="/chat" element={detail(row)} />
            <Route path="*" element={null} />
          </Routes>
        </MemoryRouter>
      </ThemeProvider>,
    );
  }

  function resize(width: number) {
    areaWidth = width;
    act(() => {
      for (const o of observers) if (o.el?.matches("[data-own-sheet]")) o.cb();
    });
  }

  const tools = () => screen.findByRole("button", { name: "工具" });
  const sheet = () => screen.queryByRole("dialog", { name: "工具" });
  const back = () => fireEvent.click(screen.getByText("system-back"));
  const path = () => screen.getByTestId("path").textContent;
  async function open(name: string) {
    fireEvent.click(await tools());
    fireEvent.click(within(sheet()!).getByRole("button", { name }));
    return screen.findByRole("dialog", { name });
  }

  beforeEach(() => {
    observers = [];
    vi.stubGlobal(
      "ResizeObserver",
      class {
        entry: { cb: () => void; el?: Element };
        constructor(cb: () => void) {
          this.entry = { cb };
          observers.push(this.entry);
        }
        observe(el: Element) {
          this.entry.el = el;
        }
        unobserve() {}
        disconnect() {
          observers = observers.filter((o) => o !== this.entry);
        }
      },
    );
    vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockImplementation(
      function (this: HTMLElement) {
        return this.hasAttribute("data-own-sheet") ? areaWidth : 0;
      },
    );
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("分界按会话区的宽度：618px 起停靠，再窄就从页头「工具」进，什么都不自动弹出", async () => {
    act(() => consoleToolWindowLayout.getState().show("outline"));
    openAt(617, { project_sync_id: "p1" });
    await tools();
    expect(screen.queryByTestId("tool-window-strip")).toBeNull();
    expect(shownWindow("outline")).toBeNull();
    expect(screen.queryByRole("dialog")).toBeNull();

    resize(618);
    expect(screen.getByTestId("tool-window-strip")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "工具" })).toBeNull();
    // 停靠着的窗口记录没丢，变宽就回来。
    expect(shownWindow("outline")).toBeTruthy();
  });

  it("占满一屏的窗口变宽后停靠回来，历史里那一格退掉；最大化的变窄后接着占满一屏", async () => {
    openAt(500);
    await open("大纲");
    resize(900);
    expect(screen.queryByRole("dialog", { name: "大纲" })).toBeNull();
    expect(shownWindow("outline")).toBeTruthy();

    act(() => consoleToolWindowLayout.getState().toggleMaximize("outline"));
    resize(500);
    expect(await screen.findByRole("dialog", { name: "大纲" })).toBeTruthy();
    resize(900);
    back();
    expect(path()).toBe("/prev");
  });

  it("跨过分界：对话不重挂", async () => {
    openAt(900);
    const transcript = await screen.findByTestId("session-detail-transcript");
    resize(500);
    expect(screen.getByTestId("session-detail-transcript")).toBe(transcript);
  });

  it("弹层列出全部窗口，应用组里只有「添加应用」；直接换窗口；返回键先弹层、再窗口、再离开会话", async () => {
    openAt(500);
    fireEvent.click(await tools());
    expect(
      within(sheet()!)
        .getAllByRole("button")
        .map((b) => b.getAttribute("aria-label") ?? b.textContent),
    ).toEqual([...WINDOW_NAMES, "添加应用"]);
    const apps = within(sheet()!).getByRole("group", { name: "应用" });
    expect(within(apps).getAllByRole("button")).toHaveLength(1);
    back();
    await waitFor(() => expect(sheet()).toBeNull());
    expect(path()).toBe("/chat");

    const transcript = screen.getByTestId("session-detail-transcript");
    const outline = await open("大纲");
    fireEvent.click(within(outline).getByRole("button", { name: "切换窗口" }));
    fireEvent.click(within(sheet()!).getByRole("button", { name: "会话信息" }));
    expect(
      await screen.findByRole("dialog", { name: "会话信息" }),
    ).toBeTruthy();
    expect(screen.queryByRole("dialog", { name: "大纲" })).toBeNull();

    fireEvent.click(
      within(screen.getByRole("dialog", { name: "会话信息" })).getByRole(
        "button",
        { name: "切换窗口" },
      ),
    );
    back();
    await waitFor(() => expect(sheet()).toBeNull());
    expect(screen.getByRole("dialog", { name: "会话信息" })).toBeTruthy();
    back();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(path()).toBe("/chat");
    // 会话一直在底下：同一个转录，滚动位置与草稿都在。
    expect(screen.getByTestId("session-detail-transcript")).toBe(transcript);
    back();
    expect(path()).toBe("/prev");
  });

  it("从弹层里加应用：选中后占满一屏；返回键先收选择，再关窗口，最后离开会话", async () => {
    withWebApp();
    openAt(500);
    const add = async () => {
      fireEvent.click(await tools());
      fireEvent.click(
        await within(sheet()!).findByRole("button", { name: "添加应用" }),
      );
      return screen.findByRole("dialog", { name: "添加应用" });
    };
    await add();
    back();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(path()).toBe("/chat");

    fireEvent.click(
      await within(await add()).findByRole("button", { name: /便签/ }),
    );
    expect(await screen.findByRole("dialog", { name: "便签" })).toBeTruthy();
    expect(screen.queryByRole("dialog", { name: "添加应用" })).toBeNull();
    back();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(path()).toBe("/chat");

    // 加过的应用就在弹层里，另成一组。
    fireEvent.click(await tools());
    expect(
      within(within(sheet()!).getByRole("group", { name: "应用" })).getByRole(
        "button",
        { name: "便签" },
      ),
    ).toBeTruthy();
    back();
    await waitFor(() => expect(sheet()).toBeNull());
    back();
    expect(path()).toBe("/prev");
  });

  it("从窗口页头返回：焦点回到「工具」，历史不多一格", async () => {
    openAt(500);
    const info = await open("会话信息");
    fireEvent.click(within(info).getByRole("button", { name: "返回" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const button = await tools();
    await waitFor(() => expect(document.activeElement).toBe(button));
    back();
    expect(path()).toBe("/prev");
  });

  it("在大纲里点一轮：窗口收起，转录滚过去", async () => {
    openAt(500);
    const outline = await open("大纲");
    const scrolled = vi.spyOn(Element.prototype, "scrollIntoView");
    fireEvent.click(within(outline).getByText("再补一条测试"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(
      scrolled.mock.contexts.some((el) =>
        (el as HTMLElement).textContent?.includes("再补一条测试"),
      ),
    ).toBe(true);
    expect(path()).toBe("/chat");
    back();
    expect(path()).toBe("/prev");
  });

  it("iOS 弹键盘：整屏窗口对齐到键盘以上那一块", async () => {
    const listeners = new Set<() => void>();
    const vv = {
      height: 768,
      offsetTop: 0,
      scale: 1,
      addEventListener: (_: string, l: () => void) => listeners.add(l),
      removeEventListener: (_: string, l: () => void) => listeners.delete(l),
    };
    vi.stubGlobal("visualViewport", vv);
    openAt(390);
    const info = await open("会话信息");
    Object.assign(vv, { height: 420, offsetTop: 40 });
    act(() => listeners.forEach((l) => l()));
    expect(info.style.height).toBe("420px");
    expect(info.style.top).toBe("40px");
    // iPhone 主屏幕 App：键盘上方那条系统工具条浮在窗口上，再让开它的高度。
    vi.stubGlobal("CSS", { supports: () => true });
    vi.stubGlobal("navigator", {
      userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X)",
      standalone: true,
    });
    act(() => listeners.forEach((l) => l()));
    expect(info.style.height).toBe("362px");
    vi.unstubAllGlobals();
    vi.stubGlobal("visualViewport", vv);
    Object.assign(vv, { height: 768, offsetTop: 0 });
    act(() => listeners.forEach((l) => l()));
    expect(info.style.height).toBe("");
  });
});

describe("设备在线", () => {
  /** 会话页接上设备；`answer` 答窗口自己的请求，会话页要的那几样这里答。 */
  function connect(
    session: () => Record<string, unknown>,
    answer: (method: unknown, body: Record<string, unknown>) => unknown,
  ) {
    const request = vi.fn(
      async (method: unknown, body: Record<string, unknown>) => {
        if (method === rpcMethods.sessionList)
          return pbSessionList({
            sessions: [{ conversationId: CONV, title: "修导出", ...session() }],
          });
        if (method === rpcMethods.sessionPendingWaiters)
          return pbPendingWaiters({});
        if (method === rpcMethods.runtimeCapabilities)
          return pbCapabilities({});
        return answer(method, body);
      },
    );
    const client = {
      request,
      attach: vi.fn().mockResolvedValue({ latestSeq: 0 }),
      catchUp: vi.fn().mockResolvedValue(undefined),
      setCursor: vi.fn(),
      getCursor: vi.fn(() => 0),
      close: vi.fn(),
    };
    let relay: Parameters<typeof useRelayChannel>[1];
    vi.mocked(useRelayChannel).mockImplementation((_target, opts) => {
      relay = opts;
      return {
        client,
        relayState: "connected",
        relayTicket: null,
        relayTicketError: null,
        handshakeRejection: null,
        reconnect: vi.fn(),
      } as unknown as ReturnType<typeof useRelayChannel>;
    });
    const devices = { devices: [makeDevice({ online: true })] };
    const rest = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, init) =>
      path === "/v1/devices" ? devices : rest(path, init),
    );
    return {
      client,
      sent: (method: unknown) =>
        request.mock.calls.filter(([m]) => m === method).map(([, b]) => b),
      endTurn: () =>
        act(async () =>
          relay?.onRunResultDone?.(
            { conversationId: CONV } as never,
            Date.now(),
          ),
        ),
    };
  }

  afterEach(() => void vi.restoreAllMocks());

  it("会话目录在别处改了：打开「目录」读新目录；一轮结束时会话页与窗口合起来只问一次", async () => {
    let cwd = "/srv/old";
    let now = Date.now();
    vi.spyOn(Date, "now").mockImplementation(() => now);
    const { client, sent, endTurn } = connect(
      () => ({ cwd }),
      () => ({ path: "", entries: [], truncated: false, notARepo: true }),
    );
    const asked = () => sent(rpcMethods.sessionList).length;
    const roots = () => sent(rpcMethods.workspaceFsListDir).map((b) => b.root);

    render(view());
    await waitFor(() => expect(client.catchUp).toHaveBeenCalled());
    await act(async () => {});
    expect(asked()).toBe(1);

    cwd = "/srv/new";
    now += 60_000;
    fireEvent.click(icon("目录"));
    await waitFor(() => expect(roots().at(-1)).toBe("/srv/new"));
    await act(async () => {});
    expect(roots()).not.toContain("/srv/old");
    expect(asked()).toBe(2);

    const reads = roots().length;
    await endTurn();
    await waitFor(() => expect(roots().length).toBe(reads + 1));
    expect(asked()).toBe(3);
  });

  it.each([
    [
      "桌面端、命令行发起的带上发起端",
      { peerFingerprint: "fp-desktop" },
      "fp-desktop",
    ],
    ["控制台自己发起的不点名", {}, ""],
  ])("「网页预览」列会话的端口：%s", async (_, session, origin) => {
    const { client, sent } = connect(
      () => ({ cwd: "/srv/work", ...session }),
      () => ({ processes: [{ pid: 1, command: "vite", ports: [5173] }] }),
    );
    render(view());
    await waitFor(() => expect(client.catchUp).toHaveBeenCalled());
    fireEvent.click(icon("网页预览"));

    await waitFor(() =>
      expect(sent(rpcMethods.runtimeListSessionProcesses)).toEqual([
        { conversationId: CONV, peerFingerprint: origin },
      ]),
    );
  });

  it("「变更」没打开也有计数：打开会话只取一次，打开窗口不多取，一轮结束刷新", async () => {
    let changes = [{ path: "a.ts", status: "modified" }];
    const { client, sent, endTurn } = connect(
      () => ({ cwd: "/srv/work" }),
      () => ({ notARepo: false, changes }),
    );
    const reads = () => sent(rpcMethods.workspaceFsGitChanges).length;
    render(view());
    await waitFor(() => expect(client.catchUp).toHaveBeenCalled());
    await waitFor(() => expect(icon("变更").textContent).toContain("1"));
    await act(async () => {});
    expect(reads()).toBe(1);
    expect(sent(rpcMethods.sessionList)).toHaveLength(1);

    fireEvent.click(icon("变更"));
    await within(shownWindow("changes")!).findByText("a.ts");
    fireEvent.click(icon("变更"));
    expect(shownWindow("changes")).toBeNull();
    expect(reads()).toBe(1);

    changes = [...changes, { path: "b.ts", status: "added" }];
    await endTurn();
    await waitFor(() => expect(icon("变更").textContent).toContain("2"));
    expect(reads()).toBe(2);
    expect(sent(rpcMethods.sessionList)).toHaveLength(2);
  });

  it("手机「工具」弹层里的「变更」带计数", async () => {
    vi.mocked(useIsMobile).mockReturnValue(true);
    connect(
      () => ({ cwd: "/srv/work" }),
      () => ({
        notARepo: false,
        changes: [
          { path: "a.ts", status: "modified" },
          { path: "b.ts", status: "added" },
        ],
      }),
    );
    render(view());
    fireEvent.click(await screen.findByRole("button", { name: "工具" }));
    const tile = within(screen.getByRole("dialog", { name: "工具" })).getByRole(
      "button",
      { name: "变更" },
    );
    await waitFor(() => expect(tile.textContent).toContain("2"));
  });

  it("「网页预览」随页面一起打开：等认出发起端再列，不先问错一次", async () => {
    consoleToolWindowLayout.getState().setScope("project");
    consoleToolWindowLayout.getState().show("webPreview");
    const { sent } = connect(
      () => ({ cwd: "/srv/work", peerFingerprint: "fp-desktop" }),
      () => ({ processes: [] }),
    );
    render(view({ project_sync_id: "p1" }));
    await waitFor(() =>
      expect(
        sent(rpcMethods.runtimeListSessionProcesses).length,
      ).toBeGreaterThan(0),
    );
    expect(
      sent(rpcMethods.runtimeListSessionProcesses).map(
        (b) => b.peerFingerprint,
      ),
    ).not.toContain("");
  });
});

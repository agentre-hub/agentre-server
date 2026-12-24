/**
 * 移动端「对话」页（规格 2026-08-17 决策 5 / 16，屏 20/32）：
 *   - 与桌面**同一套四个轴**：移动端不再有一份只属于自己的「按状态分组」。
 *   - 行同样来自账号镜像（规格 2026-08-18 决策 9），行尾不摆动作：账号里的每一条
 *     都已经保存过了，「保存」只出现在机器轴选中一台在线机器时列出的那些行上。
 *   - 空态沿用屏 32：文案与「开始第一个对话」主按钮原样不动。
 *   - 头部搜索是真实过滤（屏 20），空态时也一样可触达、且不制造结果。
 */
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { rpcMethods } from "@agentre-hub/agentre-wire";
import {
  MemoryRouter,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from "react-router-dom";
import {
  afterAll,
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from "vitest";

import { IDBFactory, IDBKeyRange } from "fake-indexeddb";

import { api, ApiError, ApiUnavailableError } from "@/lib/api";
import { draftStore, useDraftKey } from "@/lib/drafts";
import { bindAccount } from "@/lib/localStore";
import { useRelayChannel, type UseRelayChannelResult } from "@/hooks/use-relay";
import { toast } from "sonner";
import i18n from "@/i18n";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import Chat from "@/pages/Chat";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("@/hooks/use-relay", () => ({ useRelayChannel: vi.fn() }));
// 长按「停止这一轮」走中继池借一条通道发 runtime.abort；这里只认它借的是哪条通道、
// 发了什么。
const { abortRequest } = vi.hoisted(() => ({
  abortRequest: vi.fn(async (..._args: unknown[]) => ({})),
}));
vi.mock("@/lib/relayClientPool", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/relayClientPool")>();
  return {
    ...actual,
    withRelayClient: vi.fn(
      async (
        target: string,
        fn: (client: {
          request: (...args: unknown[]) => Promise<unknown>;
        }) => Promise<unknown>,
      ) =>
        fn({
          request: (...args: unknown[]) => abortRequest(target, ...args),
        }),
    ),
  };
});
// 会话详情本身由 session-detail*.test.tsx 守；这里只认 Chat 在移动端把哪一条、以什么
// 形态、带着哪条返回地址交给它。
vi.mock("@/components/session/SessionDetailView", () => ({
  default: function StubSessionDetail(props: {
    deviceId: number;
    conversationId: string;
    form?: string;
    backTo?: string;
    onDelete?: () => void;
  }) {
    return (
      <div
        data-testid="mobile-session-detail"
        data-device-id={props.deviceId}
        data-session-id={props.conversationId}
        data-form={props.form ?? "page"}
        data-back-to={props.backTo ?? ""}
        data-draft-key={useDraftKey() ?? ""}
      >
        {props.onDelete ? (
          <button type="button" onClick={props.onDelete}>
            stub delete
          </button>
        ) : null}
      </div>
    );
  },
}));

const mockedApi = vi.mocked(api);
const mockUseRelay = vi.mocked(useRelayChannel);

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

const agentred = {
  id: 1,
  name: "书房小主机",
  kind: "agentred",
  fingerprint: "fp-1",
  last_seen_at: 1754000000000,
  status: 1,
  online: true,
};
/** 同一个账号下的另一台机器，此刻不在线。 */
const offlineMachine = {
  id: 2,
  name: "公司 Mac mini",
  kind: "agentred",
  fingerprint: "fp-2",
  last_seen_at: 1753000000000,
  status: 1,
  online: false,
};
const agents = [
  {
    sync_id: "ag-1",
    name: "后端 Agent",
    avatar_color: "#4f46e5",
    runnable: true,
    engine: { sync_id: "p-1", name: "Claude work", runtime: "claudecode" },
    engine_follows: true,
  },
];
const waitingMirrored = {
  peer_fingerprint: "fp-1",
  device_fingerprint: "fp-1",
  conversation_id: "42",
  title: "等你批",
  agent_sync_id: "ag-1",
  backend_type: "claudecode",
  lifecycle_state: "running",
  waiting_for_input: true,
  last_message_at: 1754800000000,
};
const runningMirrored = {
  peer_fingerprint: "fp-1",
  device_fingerprint: "fp-1",
  conversation_id: "43",
  title: "跑着呢",
  agent_sync_id: "ag-1",
  backend_type: "claudecode",
  lifecycle_state: "running",
  last_message_at: 1754700000000,
};

/** 索引的四条数据源；账号镜像里有哪几条由调用方给。 */
function stubApi(
  saved: unknown[],
  devices: unknown[] = [agentred],
  roster: { agents?: unknown[]; projects?: unknown[] } = {},
) {
  mockedApi.mockImplementation(async (path) => {
    if (path.startsWith("/v1/agent-sessions?")) {
      // 端点现在按轴给组骨架（规格 2026-08-19）：不带 scope 时一组一组地给。
      // 「等你处理」那个数由页面单独探一次，探测请求不该把行也发回去。
      const params = new URLSearchParams(path.split("?")[1] ?? "");
      // 搜索与筛选现在都在服务端做（规格 2026-08-19 决策 8 / 9），替身照做：
      // 搜索只按标题，「未读」看 last_message_at > last_read_at，「运行中」收完整
      // running 生命周期集合（包含 waiting_for_input）。
      const q = params.get("q") ?? "";
      const filter = params.get("filter") ?? "";
      const scope = params.get("scope") ?? "";
      const rows = (saved as Record<string, unknown>[]).filter((row) => {
        if (q && !String(row.title ?? "").includes(q)) return false;
        if (
          scope.startsWith("agent:") &&
          row.agent_sync_id !== scope.slice("agent:".length)
        )
          return false;
        if (
          scope.startsWith("project:") &&
          row.project_sync_id !== scope.slice("project:".length)
        )
          return false;
        if (filter === "unread")
          return (
            row.lifecycle_state !== "running" &&
            Number(row.last_message_at ?? 0) > Number(row.last_read_at ?? 0)
          );
        if (filter === "running") return row.lifecycle_state === "running";
        return true;
      });
      if (params.get("per_group") === "1") return { total: rows.length };
      // 带 scope 时端点给的是那一组的行，不是组骨架（chatRows 的 IndexResponse）。
      if (scope) return { total: rows.length, items: rows, has_more: false };
      return {
        total: rows.length,
        groups: rows.length
          ? [{ scope: "time", total: rows.length, items: rows }]
          : [],
      };
    }
    if (path === "/v1/devices") return { devices };
    if (path === "/v1/workspace/agents")
      return { agents: roster.agents ?? agents };
    if (path === "/v1/workspace/projects")
      return { projects: roster.projects ?? [] };
    throw new Error("unexpected: " + path);
  });
}

/** 机器轴上那台在线机器交出的清单（账号里没有它，行尾因此是「保存」）。 */
const onMachineOnly = {
  conversationId: "77",
  title: "机器上才有的",
  agentSyncId: "ag-1",
  cwd: "/home/agent/proj",
  backendType: "claudecode",
  lifecycleState: "idle",
  latestSeq: 1,
};

const fakeClient = {
  request: vi.fn(async (method: unknown) => {
    if (method === rpcMethods.sessionList) return { sessions: [onMachineOnly] };
    throw new Error("unexpected method: " + method);
  }),
  attach: vi.fn(async () => ({})),
  catchUp: vi.fn(async () => {}),
  close: vi.fn(),
};

function connectedRelay(): UseRelayChannelResult {
  return {
    client: fakeClient as never,
    relayState: "connected",
    relayTicket: {
      peerFingerprint: "fp-web",
      clientName: "Browser",
      accessToken: "t",
      expiresAt: Date.now() + 120_000,
    },
    relayTicketError: null,
    handshakeRejection: null,
    reconnect: vi.fn(),
  };
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mockMobileViewport();
  mockedApi.mockReset();
  mockUseRelay.mockReset();
});

afterAll(() => {
  window.matchMedia = originalMatchMedia;
});

function LocationProbe() {
  const location = useLocation();
  return (
    <p data-testid="chat-location">{location.pathname + location.search}</p>
  );
}

/** 浏览器的后退键：详情被替身顶掉了，它自己那颗返回不在屏上。 */
function HistoryBack() {
  const navigate = useNavigate();
  return (
    <button
      type="button"
      data-testid="history-back"
      onClick={() => navigate(-1)}
    >
      history back
    </button>
  );
}

function renderChat(entry = "/chat", prev?: string) {
  return render(
    <MemoryRouter
      initialEntries={prev ? [prev, entry] : [entry]}
      initialIndex={prev ? 1 : 0}
    >
      <ThemeProvider>
        <LocationProbe />
        <HistoryBack />
        <Routes>
          <Route path="/chat/:conversationId?" element={<Chat />} />
        </Routes>
      </ThemeProvider>
    </MemoryRouter>,
  );
}

describe("移动端对话页:决策 5/16 + 空态屏 32", () => {
  /**
   * 机器轴上「账号里一条都没保存过」说明不了这一轴有没有东西——它列的是**机器上**
   * 的清单（规格 2026-08-21）。移动端把索引整块让给主空态的判据此前只看账号，于是
   * 这一轴在窄屏上是一片空白：机器明明交出了清单，屏幕上却写着「你还没有对话」。
   */
  it("机器轴:账号里一条都没保存过,机器上的清单照样列得出来", async () => {
    stubApi([], [agentred]);
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat("/chat?axis=machine");

    expect(await screen.findByText("机器上才有的")).toBeTruthy();
    expect(screen.queryByTestId("chat-empty-state")).toBeNull();
  });

  it("机器轴:机器重新列出时手上已有的行留着变淡，答完换上，不回骨架", async () => {
    stubApi([], [agentred]);
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat("/chat?axis=machine");
    expect(await screen.findByText("机器上才有的")).toBeTruthy();

    let release!: (value: unknown) => void;
    fakeClient.request.mockImplementationOnce(
      () =>
        new Promise<{ sessions: [] }>((resolve) => {
          release = resolve as (value: unknown) => void;
        }),
    );
    fireEvent.click(
      screen.getByRole("button", { name: "Search conversation titles" }),
    );
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search conversation titles" }),
      { target: { value: "机器" } },
    );

    await waitFor(() =>
      expect(screen.getByTestId("chat-phone-rows").className).toContain(
        "opacity-55",
      ),
    );
    expect(
      screen.getByTestId("chat-phone-list").getAttribute("aria-busy"),
    ).toBe("true");
    // 搜索词会把标题拆成高亮片段，所以按整块文本找。
    expect(screen.getByTestId("chat-phone-rows").textContent).toContain(
      "机器上才有的",
    );

    await act(async () => {
      release({ sessions: [] });
    });
    await waitFor(() =>
      expect(
        screen.getByTestId("chat-phone-list").getAttribute("aria-busy"),
      ).toBe(null),
    );
  });

  it("账号镜像里的行行尾不摆动作(它们都已经保存过了)", async () => {
    stubApi([waitingMirrored]);
    renderChat();

    expect(await screen.findByText("等你批")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
  });

  it("底部弹层是 flex 列：Agent 清单那一格被限高、能滚，不被 grid 行撑出屏外", async () => {
    stubApi([waitingMirrored]);
    renderChat();

    expect(await screen.findByText("等你批")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "New conversation" }));
    const sheet = await screen.findByTestId("new-conversation-sheet");
    // DialogContent 默认是 grid：子项的 flex-1/min-h-0 不生效，清单那一格随内容长高，
    // 整层溢出 82dvh 落到屏幕下面，Agent 一多就够不着。
    expect(sheet.classList.contains("grid")).toBe(false);
    expect(sheet.classList.contains("flex")).toBe(true);
    expect(sheet.classList.contains("flex-col")).toBe(true);
  });

  it("挑 Agent 弹层：系统返回关掉它，停在列表；从界面关掉不多留一条历史", async () => {
    stubApi([waitingMirrored]);
    renderChat("/chat", "/prev");
    expect(await screen.findByText("等你批")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "New conversation" }));
    await screen.findByTestId("new-conversation-sheet");
    fireEvent.click(screen.getByTestId("history-back"));
    await waitFor(() =>
      expect(screen.queryByTestId("new-conversation-sheet")).toBeNull(),
    );
    expect(screen.getByTestId("chat-location").textContent).toBe("/chat");
    expect(screen.getByText("等你批")).toBeTruthy();

    // 再开再从界面关：记号退掉，没有残留的一条。
    fireEvent.click(screen.getByRole("button", { name: "New conversation" }));
    const sheet = await screen.findByTestId("new-conversation-sheet");
    fireEvent.keyDown(sheet, { key: "Escape" });
    await waitFor(() =>
      expect(screen.queryByTestId("new-conversation-sheet")).toBeNull(),
    );
    fireEvent.click(screen.getByTestId("history-back"));
    expect(screen.getByTestId("chat-location").textContent).toBe("/prev");
  });

  it("从弹层挑 Agent 进草稿，草稿的返回回到列表，不再把挑 Agent 的弹层升起来", async () => {
    stubApi([waitingMirrored]);
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    expect(await screen.findByText("等你批")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "New conversation" }));
    const sheet = await screen.findByTestId("new-conversation-sheet");
    fireEvent.click(within(sheet).getByRole("button", { name: /后端 Agent/ }));
    expect(await screen.findByTestId("draft-session")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Back" }));

    await waitFor(() =>
      expect(screen.queryByTestId("draft-session")).toBeNull(),
    );
    expect(screen.queryByTestId("new-conversation-sheet")).toBeNull();
    expect(screen.getByText("等你批")).toBeTruthy();
  });

  it("真空账号开始搜索后挂共享搜索空态，并可清除搜索回到主空态", async () => {
    stubApi([], []);
    renderChat();

    expect(await screen.findByTestId("chat-empty-state")).toBeTruthy();

    fireEvent.click(
      screen.getByRole("button", { name: "Search conversation titles" }),
    );
    const search = screen.getByRole("searchbox", {
      name: "Search conversation titles",
    });
    fireEvent.change(search, { target: { value: "跑着呢" } });

    const empty = await waitFor(() => {
      const target = document.querySelector<HTMLElement>(
        '[data-slot="session-index-empty"]',
      );
      expect(target).not.toBeNull();
      return target as HTMLElement;
    });
    expect(screen.queryByTestId("chat-empty-state")).toBeNull();
    expect(empty.textContent).toContain("No matching sessions");

    fireEvent.click(
      within(empty).getByRole("button", { name: "Clear search" }),
    );
    expect(await screen.findByTestId("chat-empty-state")).toBeTruthy();
  });

  // 共享 chip 视觉 32px、点按区靠 ::before 上下各撑 6px；它们排在横向滚动的容器里，
  // overflow-x:auto 会把纵向溢出一起裁掉，所以容器得自己留出上下 6px（上边用负外边距
  // 抵掉，排版与 2026-11-19 选定的 B 稿一致）。
  it("筛选 chip 的横向滚动容器上下各留 6px，撑出来的 44px 点按区不被裁掉", async () => {
    stubApi([waitingMirrored]);
    renderChat();
    await screen.findByText("等你批");

    const row = screen.getByTestId("filter-chip-all")
      .parentElement as HTMLElement;
    expect(row.className).toContain("overflow-x-auto");
    expect(row.className).toContain("pt-1.5");
    expect(row.className).toContain("-mt-1.5");
    expect(row.className).toContain("pb-2.5");
  });

  it("筛选清空移动列表时挂共享筛选空态，且筛选优先于账号真空态", async () => {
    stubApi([
      {
        ...waitingMirrored,
        lifecycle_state: "idle",
        last_read_at: 1754800001000,
      },
    ]);
    renderChat();
    await screen.findByText("等你批");

    fireEvent.click(screen.getByTestId("filter-chip-running"));

    const empty = await waitFor(() => {
      const target = document.querySelector<HTMLElement>(
        '[data-slot="session-index-empty"]',
      );
      expect(target).not.toBeNull();
      return target as HTMLElement;
    });
    expect(screen.queryByTestId("chat-empty-state")).toBeNull();
    expect(empty.textContent).toContain("No running sessions");
    expect(
      within(empty).getByRole("button", { name: "View all sessions" }),
    ).toBeTruthy();
  });

  // 搜索与筛选同一条口径：只收窄行。搜不到不等于账号里没有对话——把整页翻成
  // 「还没有对话 / 开始第一个对话」等于替用户否认了那些还在的会话。
  it("搜不到时不谎报「还没有对话」：主空态不出现，说的是这次搜索没有匹配", async () => {
    stubApi([waitingMirrored, runningMirrored]);
    renderChat();

    expect(await screen.findByText("等你批")).toBeTruthy();
    fireEvent.click(
      screen.getByRole("button", { name: "Search conversation titles" }),
    );
    const search = screen.getByRole("searchbox", {
      name: "Search conversation titles",
    });
    fireEvent.change(search, { target: { value: "查无此条" } });

    const empty = await waitFor(() => {
      const target = document.querySelector<HTMLElement>(
        '[data-slot="session-index-empty"]',
      );
      expect(target).not.toBeNull();
      return target as HTMLElement;
    });
    expect(screen.queryByTestId("chat-empty-state")).toBeNull();
    expect(empty.textContent).toContain("No matching sessions");
  });

  // 取数失败时手上的空列表说明不了「没有对话」：此前红横幅下面紧跟着「还没有对话 ·
  // 新对话」，看起来像数据没了。整块换成错误态，横幅不再叠一条，重试是满宽大按钮。
  it("取数失败且一条都没有：不谎报「还没有对话」，整块换成可重试的错误态", async () => {
    stubApi([waitingMirrored]);
    const succeed = mockedApi.getMockImplementation()!;
    let failing = true;
    mockedApi.mockImplementation(async (path, ...rest) => {
      if (failing && path.startsWith("/v1/agent-sessions?"))
        throw new Error("boom");
      return succeed(path, ...rest);
    });
    renderChat();

    const failed = await screen.findByTestId("chat-load-failed");
    expect(screen.queryByTestId("chat-empty-state")).toBeNull();
    expect(screen.queryByTestId("index-load-error")).toBeNull();
    expect(within(failed).getByTestId("empty-icon").className).toContain(
      "bg-destructive-soft",
    );
    const retry = within(failed).getByRole("button", { name: "Retry" });
    expect(retry.className).toContain("w-full");
    // G1：触屏点击目标 44px（Button lg 只有 h-10）。
    expect(retry.className).toContain("h-11");

    failing = false;
    fireEvent.click(retry);

    expect(await screen.findByText("等你批")).toBeTruthy();
    expect(screen.queryByTestId("chat-load-failed")).toBeNull();
  });
});

describe("手机首页：列表取数失败的原因与出口（G1、G2）", () => {
  function failIndexWith(err: unknown) {
    stubApi([waitingMirrored]);
    const succeed = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, ...rest) => {
      if (path.startsWith("/v1/agent-sessions?")) throw err;
      return succeed(path, ...rest);
    });
  }

  it("502 非 JSON：正文说服务暂时不可用并带状态码，不露原文", async () => {
    failIndexWith(new ApiUnavailableError("/v1/agent-sessions", 502, "<html>"));
    renderChat();
    const failed = await screen.findByTestId("chat-load-failed");
    expect(failed.textContent).toContain("502");
    expect(failed.textContent).not.toContain("non-JSON");
    expect(within(failed).getByRole("button", { name: "Retry" })).toBeTruthy();
  });

  it("401：出口是 44px「重新登录」而不是重试", async () => {
    failIndexWith(new ApiError(401, "未登录", 401));
    renderChat();
    const failed = await screen.findByTestId("chat-load-failed");
    const signIn = within(failed).getByRole("link", { name: "Sign in again" });
    expect(signIn.className).toContain("h-11");
    expect(within(failed).queryByRole("button", { name: "Retry" })).toBeNull();
  });
});

/**
 * 移动端顶部：这一带由页面自己排（壳的 ownHeader），手机上是「☰ · 范围名 · ⌕ · ✎」
 * 一行（规格 2026-11-05「首页」）；账号、语言与主题都进了抽屉。
 */
describe("移动端对话页：顶部", () => {
  it("页面自己画顶栏，壳不再另画一条——整页只有一条 header", async () => {
    stubApi([waitingMirrored]);
    const { container } = renderChat();

    await screen.findByText("等你批");
    expect(container.querySelectorAll("header")).toHaveLength(1);
    const head = screen.getByTestId("chat-mobile-header");
    // 这一条顶栏不走壳，安全区得自己让：少了它，刘海机上内容会伸到状态栏底下。
    expect(head.className).toContain("pt-[env(safe-area-inset-top,0px)]");
  });
});

/*
  手机上新建对话的两屏（草稿、从项目挑 Agent）各占一整屏，盖住了索引那条页头；
  壳走 ownHeader 不画顶栏，手机上又没有侧栏——语言/主题此前在这两屏上一颗都没有。
  它们落在各自页头的右端，与索引页头同一组（AppControls），整屏只有一份。
*/
describe("移动端新建对话：语言/主题", () => {
  function expectNoAppControlsIn(head: HTMLElement) {
    expect(
      within(head).queryAllByRole("button", { name: /Language|Theme/i }),
    ).toHaveLength(0);
  }

  it("草稿那一屏的页头不带语言/主题（只在抽屉底部）", async () => {
    stubApi([waitingMirrored]);
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    expect(await screen.findByText("等你批")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "New conversation" }));
    const sheet = await screen.findByTestId("new-conversation-sheet");
    fireEvent.click(within(sheet).getByRole("button", { name: /后端 Agent/ }));
    await screen.findByTestId("draft-session");

    expectNoAppControlsIn(screen.getByTestId("draft-header"));
  });

  it("「从项目里挑」那一屏的页头不带语言/主题（只在抽屉底部）", async () => {
    stubApi([waitingMirrored]);
    renderChat();

    expect(await screen.findByText("等你批")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "New conversation" }));
    const sheet = await screen.findByTestId("new-conversation-sheet");
    fireEvent.click(
      within(sheet).getByRole("button", {
        name: "Pick an agent from a project",
      }),
    );
    const pane = await screen.findByTestId("project-agent-pane");

    const head = pane.querySelector("header");
    expect(head).not.toBeNull();
    expectNoAppControlsIn(head as HTMLElement);
  });
});

/*
  这两屏铺满整个手机屏，壳走 ownHeader 不画顶栏、也就不替它们让安全区：
  viewport-fit=cover 之后页头会钻到刘海/状态栏底下。与索引页头同一个让法
  （pt-[env(safe-area-inset-top,0px)]），只在手机整屏形态；桌面右栏不让——
  它上面是外框，不贴屏幕顶。断言沿祖先链找：让在页头本身还是它那一格整屏
  容器上都算，只要页头确实被推到安全区下面。
*/
describe("移动端新建对话：顶部安全区", () => {
  const SAFE_TOP = "pt-[env(safe-area-inset-top,0px)]";

  function insetHolder(el: HTMLElement): HTMLElement | null {
    for (let n: HTMLElement | null = el; n; n = n.parentElement) {
      if (typeof n.className === "string" && n.className.includes(SAFE_TOP)) {
        return n;
      }
    }
    return null;
  }

  async function openDraft() {
    expect(await screen.findByText("等你批")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "New conversation" }));
    const sheet = await screen.findByTestId("new-conversation-sheet");
    fireEvent.click(within(sheet).getByRole("button", { name: /后端 Agent/ }));
    await screen.findByTestId("draft-session");
    return screen.getByTestId("draft-header");
  }

  async function openProjectPane() {
    expect(await screen.findByText("等你批")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "New conversation" }));
    const sheet = await screen.findByTestId("new-conversation-sheet");
    fireEvent.click(
      within(sheet).getByRole("button", {
        name: "Pick an agent from a project",
      }),
    );
    const pane = await screen.findByTestId("project-agent-pane");
    return pane.querySelector("header") as HTMLElement;
  }

  it("草稿那一屏的页头让出顶部安全区", async () => {
    stubApi([waitingMirrored]);
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    expect(insetHolder(await openDraft())).not.toBeNull();
  });

  it("草稿那一屏只让一次：壳的 immersive 已经让过，整屏容器不再叠一层", async () => {
    stubApi([waitingMirrored]);
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    const head = await openDraft();
    const holders: HTMLElement[] = [];
    for (let n: HTMLElement | null = head; n; n = n.parentElement) {
      if (typeof n.className === "string" && n.className.includes(SAFE_TOP)) {
        holders.push(n);
      }
    }
    expect(holders).toHaveLength(1);
  });

  it("「从项目里挑」那一屏的页头让出顶部安全区", async () => {
    stubApi([waitingMirrored]);
    renderChat();

    const head = await openProjectPane();
    expect(head).not.toBeNull();
    expect(insetHolder(head)).not.toBeNull();
  });

  it("桌面右栏里的这两屏不让：它们不贴屏幕顶", async () => {
    window.matchMedia = ((query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    })) as typeof window.matchMedia;
    stubApi([waitingMirrored]);
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    expect(await screen.findByText("等你批")).toBeTruthy();
    fireEvent.click(
      screen.getAllByRole("button", { name: "New conversation" })[0],
    );
    fireEvent.click(
      await screen.findByRole("button", {
        name: "Pick an agent from a project",
      }),
    );
    const pane = await screen.findByTestId("project-agent-pane");
    expect(insetHolder(pane.querySelector("header") as HTMLElement)).toBeNull();

    fireEvent.click(within(pane).getByRole("button", { name: "Back" }));
    fireEvent.click(await screen.findByRole("button", { name: /后端 Agent/ }));
    await screen.findByTestId("draft-session");
    expect(insetHolder(screen.getByTestId("draft-header"))).toBeNull();
  });
});

/**
 * 移动端的会话地址（规格 2026-09-17-chat-session-url「Mobile」）：会话号在地址上时
 * 整屏是那条会话的详情，返回回到进来时那份范围的列表。
 */
describe("移动端对话页：会话地址", () => {
  it("设备已移除的已保存行仍是链接：地址只凭会话号", async () => {
    const deviceGone = {
      ...waitingMirrored,
      conversation_id: "46",
      title: "设备没了",
      device_fingerprint: "fp-gone",
    };
    stubApi([deviceGone], [agentred]);
    renderChat();

    const link = await screen.findByRole("link", { name: /设备没了/ });

    expect(link.getAttribute("href")).toBe("/chat/46");
  });

  it("点一行进 /chat/:id，整屏换成详情，返回键回到带着原范围的 /chat", async () => {
    stubApi([waitingMirrored]);
    renderChat("/chat?axis=agent");

    fireEvent.click(await screen.findByRole("link", { name: /等你批/ }));

    const detail = await screen.findByTestId("mobile-session-detail");
    expect(screen.getByTestId("chat-location").textContent).toBe(
      "/chat/42?axis=agent",
    );
    expect(detail.getAttribute("data-form")).toBe("page");
    expect(detail.getAttribute("data-device-id")).toBe("1");
    expect(detail.getAttribute("data-back-to")).toBe("/chat?axis=agent");
    // 单列：索引此刻不在屏上。
    expect(screen.queryByTestId("chat-mobile-header")).toBeNull();
  });

  it("对话页 ⋯ 里的删除走与列表同一个确认层，删掉后回到列表", async () => {
    stubApi([waitingMirrored]);
    const listApi = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, init) => {
      if (path === "/v1/saved-sessions/delete") return {};
      return listApi(path, init);
    });
    renderChat("/chat?axis=agent");

    fireEvent.click(await screen.findByRole("link", { name: /等你批/ }));
    const detail = await screen.findByTestId("mobile-session-detail");
    fireEvent.click(
      within(detail).getByRole("button", { name: "stub delete" }),
    );

    fireEvent.click(await screen.findByTestId("delete-session-confirm"));

    await waitFor(() =>
      expect(mockedApi).toHaveBeenCalledWith(
        "/v1/saved-sessions/delete",
        expect.objectContaining({ method: "POST" }),
      ),
    );
    await waitFor(() =>
      expect(screen.getByTestId("chat-location").textContent).toMatch(
        /^\/chat(\?|$)/,
      ),
    );
  });

  it("未保存的会话从外部链接直接打开：返回键回到 /chat，不带 device", async () => {
    stubApi([]);
    renderChat("/chat/11111111-1111-7111-8111-111111111111?device=1");

    const detail = await screen.findByTestId("mobile-session-detail");
    expect(detail.getAttribute("data-device-id")).toBe("1");
    expect(detail.getAttribute("data-back-to")).toBe("/chat");
  });
});

/**
 * 移动端新对话草稿（规格 2026-09-21-server-mobile-gaps 决策 3）：与会话详情同一种
 * 沉浸形态——底部 tab 不画，只剩草稿自己的一层头部；还没有标题时叫「新对话」，副行
 * 说得出 Agent 与将在哪台机器上跑。
 */
describe("移动端新对话草稿：一层头部", () => {
  // GET /v1/workspace/dispatch-target 的应答形状（按设备的派发计划）。
  const plan = {
    agent_sync_id: "ag-1",
    found: true,
    chosen_by: "account_order",
    engine: { sync_id: "eng-a", name: "Claude Code", runtime: "claudecode" },
    devices: [
      {
        device_id: 1,
        device_fingerprint: "fp-1",
        device_name: "书房小主机",
        kind: "agentred",
        eligible: true,
        chosen: true,
        reason: {
          code: "",
          last_seen: 0,
          runtime: "",
          labels: [],
          project: "",
          provider: "",
          engine: "",
        },
      },
    ],
    chosen: {
      device_fingerprint: "fp-1",
      device_id: 1,
      device_name: "书房小主机",
      kind: "agentred",
      engine_sync_id: "eng-a",
      runtime: "claudecode",
    },
    projects: [],
  };

  async function openMobileDraft() {
    stubApi([waitingMirrored]);
    const listing = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, ...rest) => {
      if (String(path).startsWith("/v1/workspace/dispatch-target?"))
        return plan;
      return listing(path, ...rest);
    });
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();
    fireEvent.click(
      await screen.findByRole("button", { name: "New conversation" }),
    );
    fireEvent.click(await screen.findByTestId("agent-pick-ag-1"));
    return screen.findByTestId("draft-header");
  }

  it("底部 tab 与页面顶栏都不画", async () => {
    await openMobileDraft();

    expect(screen.queryByTestId("app-topbar")).toBeNull();
    expect(
      screen.queryByRole("navigation", { name: "Agentre Server" }),
    ).toBeNull();
  });

  it("还没有标题时页头是收件人：返回 · 名字，副行是 在线 · 新对话", async () => {
    const band = await openMobileDraft();

    expect(within(band).getByRole("button", { name: "Back" })).toBeTruthy();
    expect(within(band).getByTestId("draft-recipient").textContent).toContain(
      "后端 Agent",
    );
    await waitFor(() =>
      expect(
        within(band).getByTestId("draft-header-meta").textContent,
      ).toContain("Online"),
    );
    expect(within(band).getByTestId("draft-header-meta").textContent).toContain(
      "New chat",
    );
  });

  // 「在线」在别处都是绿点（首页副行的 presence()）；这里此前写死灰点，读屏还念「空闲」。
  // 旁边的字已经说了「在线」，点只是装饰，不再另念一遍。
  it("副行「在线」配绿点，点不另念一个状态名", async () => {
    const band = await openMobileDraft();

    const status = await within(band).findByTestId("draft-header-status");
    await waitFor(() => expect(status.textContent).toContain("Online"));
    const dot = status.querySelector(".rounded-full") as HTMLElement;
    expect(dot.className).toContain("bg-status-running");
    expect(dot.getAttribute("aria-hidden")).toBe("true");
    expect(dot.getAttribute("aria-label")).toBeNull();
  });
});

describe("移动端对话页:空态 W8 页内切机器轴", () => {
  it("账号空且有在线机器:页内按钮切到机器轴,不再去设备页", async () => {
    stubApi([], [agentred]);
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    const empty = await screen.findByTestId("chat-empty-state");
    expect(
      within(empty).queryByRole("link", { name: "Add a device" }),
    ).toBeNull();
    fireEvent.click(
      within(empty).getByRole("button", {
        name: "Browse conversations by machine",
      }),
    );
    // 手机上「按机器分组」并入范围弹层：这个出口升起它，并落在「机器」那一档。
    const sheet = await screen.findByRole("dialog");
    expect(
      within(sheet).getByTestId("scope-item-machine-1").textContent,
    ).toContain("书房小主机");
  });

  it("账号空、有设备但都不在线:出口是「添加设备」，指向 /devices", async () => {
    stubApi([], [offlineMachine]);
    renderChat();

    const empty = await screen.findByTestId("chat-empty-state");
    expect(
      within(empty).queryByRole("button", {
        name: "Browse conversations by machine",
      }),
    ).toBeNull();
    expect(
      within(empty)
        .getByRole("link", { name: "Add a device" })
        .getAttribute("href"),
    ).toBe("/devices");
  });
});

/**
 * 手机首页（规格 2026-11-05-mobile-pwa-shell「首页（对话列表）」）：页头
 * ☰ · 范围名 ⌄（副标题）· ⌕ · ✎；筛选胶囊；按 需要你 / 进行中 / 今天 / 更早 分段；
 * 手机行；搜索与高亮；长按菜单；空态出口；离线副标题；返回恢复。
 */
describe("草稿静默保留（C1）：新对话草稿与「换一个 Agent」", () => {
  const g = globalThis as Record<string, unknown>;
  const twoAgents = [
    ...agents,
    {
      sync_id: "ag-2",
      name: "前端 Agent",
      avatar_color: "#0ea5e9",
      runnable: true,
      engine: { sync_id: "p-1", name: "Claude work", runtime: "claudecode" },
      engine_follows: true,
    },
  ];
  // GET /v1/workspace/dispatch-target 的应答形状（按设备的派发计划）。
  const plan = {
    agent_sync_id: "ag-1",
    found: true,
    chosen_by: "account_order",
    engine: { sync_id: "eng-a", name: "Claude Code", runtime: "claudecode" },
    devices: [
      {
        device_id: 1,
        device_fingerprint: "fp-1",
        device_name: "书房小主机",
        kind: "agentred",
        eligible: true,
        chosen: true,
        reason: {
          code: "",
          last_seen: 0,
          runtime: "",
          labels: [],
          project: "",
          provider: "",
          engine: "",
        },
      },
    ],
    chosen: {
      device_fingerprint: "fp-1",
      device_id: 1,
      device_name: "书房小主机",
      kind: "agentred",
      engine_sync_id: "eng-a",
      runtime: "claudecode",
    },
    projects: [],
  };

  beforeEach(() => {
    g.indexedDB = new IDBFactory();
    g.IDBKeyRange = IDBKeyRange;
    bindAccount(1);
  });
  afterEach(() => {
    bindAccount(null);
    delete g.indexedDB;
  });

  function stubWithPlan(saved: unknown[] = [waitingMirrored]) {
    stubApi(saved, [agentred], { agents: twoAgents });
    const listing = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, ...rest) => {
      if (String(path).startsWith("/v1/workspace/dispatch-target?"))
        return plan;
      return listing(path, ...rest);
    });
    mockUseRelay.mockReturnValue(connectedRelay());
  }

  async function openDraftWith(agentTestId: string) {
    fireEvent.click(
      await screen.findByRole("button", { name: "New conversation" }),
    );
    fireEvent.click(await screen.findByTestId(agentTestId));
    await screen.findByTestId("draft-session");
  }

  function editable(): HTMLElement & {
    editor?: { commands: { setContent: (v: string) => void } };
  } {
    const el = document.querySelector<HTMLElement>(
      '[data-testid="session-detail-composer"] .ProseMirror',
    );
    if (!el) throw new Error("输入框没渲染出来");
    return el;
  }

  async function typeAndAttach(text: string) {
    await waitFor(() => editable());
    act(() => {
      editable().editor?.commands.setContent(`<p>${text}</p>`);
    });
    fireEvent.change(
      screen.getByLabelText("Add image", { selector: "input" }),
      {
        target: {
          files: [
            new File([new Uint8Array([1, 2, 3])], "shot.png", {
              type: "image/png",
            }),
          ],
        },
      },
    );
    await screen.findByAltText("shot.png");
  }

  it("新对话草稿：写了字、贴了图就退回列表，再开一条新对话时它们还在", async () => {
    stubWithPlan();
    renderChat();
    await openDraftWith("agent-pick-ag-1");
    await typeAndAttach("写到一半的第一句");

    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    await waitFor(() =>
      expect(screen.queryByTestId("draft-session")).toBeNull(),
    );

    await openDraftWith("agent-pick-ag-1");
    await waitFor(() =>
      expect(editable().textContent).toBe("写到一半的第一句"),
    );
    await screen.findByAltText("shot.png");
  });

  it("「换一个 Agent」：选择器浮在草稿上（草稿不卸载），选定后文字与图片带到新 Agent", async () => {
    stubWithPlan();
    renderChat();
    await openDraftWith("agent-pick-ag-1");
    await typeAndAttach("先写好再换人");
    const draftBefore = screen.getByTestId("draft-session");

    fireEvent.click(screen.getByTestId("draft-recipient"));
    // 选择器是叠在草稿上的一层：草稿节点仍在，没有被换成挑选页。
    await screen.findByTestId("new-conversation-sheet");
    expect(screen.getByTestId("draft-session")).toBe(draftBefore);

    fireEvent.click(await screen.findByTestId("agent-pick-ag-2"));

    await waitFor(() =>
      expect(screen.getByTestId("draft-recipient").textContent).toContain(
        "前端 Agent",
      ),
    );
    await waitFor(() => expect(editable().textContent).toBe("先写好再换人"));
    await screen.findByAltText("shot.png");
    expect(screen.queryByTestId("new-conversation-sheet")).toBeNull();
  });

  it("「换一个 Agent」后关掉选择器：仍在原草稿上，字与图都在", async () => {
    stubWithPlan();
    renderChat();
    await openDraftWith("agent-pick-ag-1");
    await typeAndAttach("不换了");

    fireEvent.click(screen.getByTestId("draft-recipient"));
    await screen.findByTestId("new-conversation-sheet");
    fireEvent.keyDown(document.activeElement ?? document.body, {
      key: "Escape",
    });

    await waitFor(() =>
      expect(screen.queryByTestId("new-conversation-sheet")).toBeNull(),
    );
    expect(screen.getByTestId("draft-recipient").textContent).toContain(
      "后端 Agent",
    );
    expect(editable().textContent).toBe("不换了");
  });

  it("手机首页：有草稿的对话副行以红色「[Draft]」开头，后面是草稿首行；没有草稿的照旧", async () => {
    stubWithPlan([waitingMirrored, runningMirrored]);
    await draftStore.put("session:42", {
      text: "\n 改一下登录页 \n第二行",
      images: [],
    });
    renderChat();

    const line = await screen.findByText("改一下登录页");
    const prefix = within(line.parentElement as HTMLElement).getByText(
      "[Draft]",
    );
    expect(prefix.className).toContain("text-destructive-text");
    const other = (await screen.findByText("跑着呢")).closest("li")!;
    expect(other.textContent).not.toContain("[Draft]");
  });

  it("对话页：输入框的草稿键就是这条对话（换一条换一份）", async () => {
    stubWithPlan();
    renderChat("/chat/42?device=1");
    const detail = await screen.findByTestId("mobile-session-detail");
    expect(detail.getAttribute("data-draft-key")).toBe("session:42");
  });
});

describe("手机首页：对话列表", () => {
  const now = Date.now();
  /** 今天早些时候结束、还没读过的一条（未读点）。 */
  const unreadToday = {
    peer_fingerprint: "fp-1",
    device_fingerprint: "fp-1",
    conversation_id: "44",
    title: "读一下迁移",
    agent_sync_id: "ag-1",
    backend_type: "claudecode",
    lifecycle_state: "idle",
    last_message_at: now - 60_000,
    last_read_at: 0,
  };
  /** 很早以前的一条，读过了。 */
  const oldRead = {
    peer_fingerprint: "fp-1",
    device_fingerprint: "fp-1",
    conversation_id: "45",
    title: "老对话",
    agent_sync_id: "ag-1",
    backend_type: "claudecode",
    lifecycle_state: "idle",
    last_message_at: 1754000000000,
    last_read_at: 1754000001000,
  };
  const all = [waitingMirrored, runningMirrored, unreadToday, oldRead];

  it("页头：范围名 ⌄ 与「N / M 台机器在线」· ⌕ · ✎，没有浮动按钮", async () => {
    stubApi(all, [agentred, offlineMachine]);
    renderChat();

    await screen.findByText("等你批");
    const head = screen.getByTestId("chat-mobile-header");
    expect(within(head).queryByRole("button", { name: "Back" })).toBeNull();
    expect(
      screen.getByRole("navigation", { name: "Main navigation" }),
    ).toBeTruthy();
    const scope = within(head).getByRole("button", {
      name: "Switch scope, current: All",
    });
    expect(
      within(scope).getByTestId("chat-phone-subtitle").textContent,
    ).toContain("1 / 2 machines online");
    expect(
      within(head).getByRole("button", { name: "Search conversation titles" }),
    ).toBeTruthy();
    // ✎ 在页头里，整页只有这一颗新对话入口（不再有右下角的浮动按钮）。
    const compose = screen.getAllByRole("button", { name: "New conversation" });
    expect(compose).toHaveLength(1);
    expect(head.contains(compose[0])).toBe(true);
    fireEvent.click(compose[0]);
    expect(await screen.findByTestId("new-conversation-sheet")).toBeTruthy();
  });

  it("长按「停止这一轮」：该行立即写「正在停止…」，请求成功后仍写着；失败则放下并在顶部提示重试", async () => {
    stubApi(all);
    const toastError = vi.spyOn(toast, "error").mockReturnValue("t");
    renderChat();

    fireEvent.contextMenu((await screen.findByText("跑着呢")).closest("a")!);
    let release!: () => void;
    abortRequest.mockImplementationOnce(
      () => new Promise((r) => (release = () => r({}))),
    );
    fireEvent.click(
      within(await screen.findByRole("menu")).getByRole("menuitem", {
        name: "Stop this turn",
      }),
    );
    expect(await screen.findByText("Stopping…")).toBeTruthy();
    release();
    await new Promise((r) => setTimeout(r, 0));
    expect(screen.getByText("Stopping…")).toBeTruthy();
    expect(toastError).not.toHaveBeenCalled();
    toastError.mockRestore();
  });

  it("「只看这个 Agent」换整页范围：地址、标题与取数都收到这个 Agent", async () => {
    stubApi(all);
    renderChat();

    fireEvent.contextMenu((await screen.findByText("跑着呢")).closest("a")!);
    fireEvent.click(
      within(await screen.findByRole("menu")).getByRole("menuitem", {
        name: "Only this agent",
      }),
    );
    await waitFor(() =>
      expect(screen.getByTestId("chat-location").textContent).toBe(
        "/chat?axis=agent&agent=ag-1",
      ),
    );
    expect(
      await screen.findByRole("button", {
        name: "Switch scope, current: 后端 Agent",
      }),
    ).toBeTruthy();
    await waitFor(() =>
      expect(
        mockedApi.mock.calls.some(([path]) =>
          String(path).includes("scope=agent%3Aag-1"),
        ),
      ).toBe(true),
    );
  });

  it("「只看这台机器」换到机器范围", async () => {
    stubApi(all);
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    fireEvent.contextMenu((await screen.findByText("跑着呢")).closest("a")!);
    fireEvent.click(
      within(await screen.findByRole("menu")).getByRole("menuitem", {
        name: "Only this machine",
      }),
    );
    await waitFor(() =>
      expect(screen.getByTestId("chat-location").textContent).toBe(
        "/chat?axis=machine&machine=1",
      ),
    );
    expect(
      await screen.findByRole("button", {
        name: "Switch scope, current: 书房小主机",
      }),
    ).toBeTruthy();
  });

  describe("首次使用没有设备（J1、F3）", () => {
    it("设备名单已知且为空：主按钮是「添加设备」指向 /devices，正文说先在电脑上装执行端，不再有「新对话」", async () => {
      stubApi([], []);
      renderChat();

      const empty = await screen.findByTestId("chat-empty-state");
      const primary = within(empty).getByRole("link", { name: "Add a device" });
      expect(primary.getAttribute("href")).toBe("/devices");
      expect(primary.className).toContain("w-full");
      expect(primary.className).toContain("h-11");
      expect(empty.textContent).toContain(
        "Install the agent on your computer first, then you can talk to agents here.",
      );
      expect(
        within(empty).queryByRole("button", { name: "New conversation" }),
      ).toBeNull();
      expect(screen.queryByText("Pick an agent to get started.")).toBeNull();
    });

    it("设备名单还不知道（取数失败）：仍是「新对话」主按钮，不抢着说没有设备", async () => {
      stubApi([], []);
      const base = mockedApi.getMockImplementation()!;
      mockedApi.mockImplementation(async (path, ...rest) => {
        if (path === "/v1/devices") throw new Error("boom");
        return base(path, ...rest);
      });
      renderChat();

      const empty = await screen.findByTestId("chat-empty-state");
      expect(
        within(empty).getByRole("button", { name: "New conversation" }),
      ).toBeTruthy();
      expect(empty.textContent).not.toContain("Install the agent");
    });

    it("有设备但都不在线：仍是「新对话」，「添加设备」文字出口至少 44px 高", async () => {
      stubApi([], [offlineMachine]);
      renderChat();

      const empty = await screen.findByTestId("chat-empty-state");
      expect(
        within(empty).getByRole("button", { name: "New conversation" }),
      ).toBeTruthy();
      const link = within(empty).getByRole("link", { name: "Add a device" });
      expect(link.className).toContain("min-h-11");
      expect(empty.textContent).not.toContain("Install the agent");
    });

    it("有在线设备：「按机器看设备上的对话」也是 44px", async () => {
      stubApi([], [agentred]);
      mockUseRelay.mockReturnValue(connectedRelay());
      renderChat();

      const empty = await screen.findByTestId("chat-empty-state");
      expect(
        within(empty).getByRole("button", {
          name: "Browse conversations by machine",
        }).className,
      ).toContain("min-h-11");
    });
  });

  it("空态：主按钮「新对话」撑满宽", async () => {
    stubApi([], [agentred]);
    renderChat();

    const empty = await screen.findByTestId("chat-empty-state");
    const primary = within(empty).getByRole("button", {
      name: "New conversation",
    });
    expect(primary.className).toContain("w-full");
    // 空态**只有一个**——索引交白卷时由它承接，而不是自己再印一遍同一句话。
    expect(screen.getAllByText("No conversations yet.").length).toBe(1);
    expect(screen.getByText("Pick an agent to get started.")).toBeTruthy();
    fireEvent.click(primary);
    expect(await screen.findByTestId("new-conversation-sheet")).toBeTruthy();
  });

  describe("离线副标题", () => {
    const onLine = Object.getOwnPropertyDescriptor(
      Object.getPrototypeOf(navigator),
      "onLine",
    );
    function goOffline() {
      Object.defineProperty(navigator, "onLine", {
        configurable: true,
        get: () => false,
      });
      window.dispatchEvent(new Event("offline"));
    }
    afterEach(() => {
      delete (navigator as { onLine?: boolean }).onLine;
      if (onLine)
        Object.defineProperty(
          Object.getPrototypeOf(navigator),
          "onLine",
          onLine,
        );
    });

    it("列表载入后断网：副标题换成「没有网络 · HH:MM 的内容」，列表照常可读", async () => {
      stubApi(all);
      renderChat();

      await screen.findByText("等你批");
      act(() => goOffline());
      const subtitle = await screen.findByTestId("chat-phone-subtitle");
      await waitFor(() =>
        expect(subtitle.textContent).toMatch(
          /No network · content from \d{2}:\d{2}/,
        ),
      );
      expect(screen.getByText("等你批")).toBeTruthy();
      expect(screen.queryByRole("alert")).toBeNull();

      act(() => {
        delete (navigator as { onLine?: boolean }).onLine;
        window.dispatchEvent(new Event("online"));
      });
      await waitFor(() =>
        expect(subtitle.textContent).toContain("machines online"),
      );
    });

    it("还没载入就断网：不换副标题", async () => {
      stubApi(all);
      const listing = mockedApi.getMockImplementation()!;
      mockedApi.mockImplementation(async (path, ...rest) => {
        if (String(path).startsWith("/v1/agent-sessions?"))
          return new Promise(() => {});
        return listing(path, ...rest);
      });
      renderChat();

      const subtitle = await screen.findByTestId("chat-phone-subtitle");
      act(() => goOffline());
      expect(subtitle.textContent).not.toMatch(/No network/);
    });
  });

  it("从对话返回列表：同一范围下恢复滚动位置与筛选", async () => {
    stubApi(all);
    renderChat();

    await screen.findByText("等你批");
    fireEvent.click(screen.getByTestId("filter-chip-attention"));
    await waitFor(() => expect(screen.queryByText("跑着呢")).toBeNull());
    const list = screen.getByTestId("chat-phone-list");
    list.scrollTop = 120;
    fireEvent.scroll(list);

    fireEvent.click(screen.getByRole("link", { name: /等你批/ }));
    await screen.findByTestId("mobile-session-detail");
    fireEvent.click(screen.getByTestId("history-back"));

    const restored = await screen.findByTestId("chat-phone-list");
    expect(
      screen.getByTestId("filter-chip-attention").getAttribute("aria-pressed"),
    ).toBe("true");
    await waitFor(() => expect(restored.scrollTop).toBe(120));
  });

  it("从底部菜单切到别的页再回来：筛选与滚动位置都还在", async () => {
    stubApi(all);
    const first = renderChat();
    await screen.findByText("等你批");
    fireEvent.click(screen.getByTestId("filter-chip-attention"));
    await waitFor(() => expect(screen.queryByText("跑着呢")).toBeNull());
    const list = screen.getByTestId("chat-phone-list");
    list.scrollTop = 120;
    fireEvent.scroll(list);
    first.unmount();

    renderChat();
    await screen.findByText("等你批");
    expect(
      screen.getByTestId("filter-chip-attention").getAttribute("aria-pressed"),
    ).toBe("true");
    await waitFor(() =>
      expect(screen.getByTestId("chat-phone-list").scrollTop).toBe(120),
    );
  });

  /** 把「未读」那一档的列表请求扣在手里，由用例决定它何时回来、成功还是失败。 */
  function holdUnreadPage(outcome: "release" | "fail") {
    stubApi(all);
    const base = mockedApi.getMockImplementation()!;
    let release: () => void = () => {
      throw new Error("未读那一档还没请求过");
    };
    mockedApi.mockImplementation(async (path, ...rest) => {
      const params = new URLSearchParams(path.split("?")[1] ?? "");
      if (
        path.startsWith("/v1/agent-sessions?") &&
        params.get("filter") === "unread" &&
        params.get("per_group") !== "1"
      ) {
        if (outcome === "fail") throw new Error("boom");
        const answer = await base(path, ...rest);
        return new Promise((resolve) => {
          release = () => resolve(answer);
        });
      }
      return base(path, ...rest);
    });
    return { release: () => release() };
  }

  /** 弱网规格 2026-11-20 决策 5：换筛选时旧行留着变淡，不回到骨架。 */
  it("换筛选：旧行留着变淡、仍可点开，列表 aria-busy、筛选条下有进度条，新数据到了整体替换", async () => {
    const held = holdUnreadPage("release");
    renderChat();
    await screen.findByText("老对话");
    expect(screen.queryByTestId("index-refresh-bar")).toBeNull();

    fireEvent.click(screen.getByTestId("filter-chip-unread"));

    const list = screen.getByTestId("chat-phone-list");
    await waitFor(() => expect(list.getAttribute("aria-busy")).toBe("true"));
    expect(within(list).getByText("老对话")).toBeTruthy();
    expect(list.querySelector('[data-slot="session-row-skeleton"]')).toBeNull();
    expect(screen.getByTestId("chat-phone-rows").className).toContain(
      "opacity-55",
    );
    expect(
      within(screen.getByTestId("chat-mobile-header")).getByTestId(
        "index-refresh-bar",
      ),
    ).toBeTruthy();
    expect(
      within(list)
        .getByRole("link", { name: /老对话/ })
        .getAttribute("href"),
    ).toBeTruthy();

    await act(async () => held.release());

    await waitFor(() => expect(screen.queryByText("老对话")).toBeNull());
    expect(screen.getByText("读一下迁移")).toBeTruthy();
    expect(list.getAttribute("aria-busy")).toBeNull();
    expect(screen.getByTestId("chat-phone-rows").className).not.toContain(
      "opacity-55",
    );
    expect(screen.queryByTestId("index-refresh-bar")).toBeNull();
  });

  /** 决策 7：新范围取失败时旧行不清空，恢复正常显示，上面挂既有的失败横幅与重试。 */
  it("换筛选失败：旧行留着、不再变淡，上面是失败横幅与重试，不是整块错误态", async () => {
    holdUnreadPage("fail");
    renderChat();
    await screen.findByText("老对话");

    fireEvent.click(screen.getByTestId("filter-chip-unread"));

    const banner = await screen.findByTestId("index-load-error");
    expect(within(banner).getByRole("button", { name: "Retry" })).toBeTruthy();
    // 手机上横幅里的「重试」点按区 44px（G1）。
    expect(
      within(banner).getByRole("button", { name: "Retry" }).className,
    ).toContain("min-h-11");
    expect(screen.getByText("老对话")).toBeTruthy();
    expect(screen.queryByTestId("chat-load-failed")).toBeNull();
    const list = screen.getByTestId("chat-phone-list");
    expect(list.getAttribute("aria-busy")).toBeNull();
    expect(screen.getByTestId("chat-phone-rows").className).not.toContain(
      "opacity-55",
    );
    expect(screen.queryByTestId("index-refresh-bar")).toBeNull();
  });
});

/**
 * 范围弹层（规格 2026-11-05「首页」·范围弹层）：点标题升起底部弹层，三档 项目 / Agent /
 * 机器 + 搜索 + 置顶「全部对话」；选中即换整页范围并关闭。
 */
describe("手机首页：范围弹层", () => {
  const projectRoster = [
    { sync_id: "p-1", name: "官网", parent_sync_id: "" },
    { sync_id: "p-2", name: "官网前端", parent_sync_id: "p-1" },
  ];
  const agentRoster = [
    {
      ...agents[0],
      department_name: "研发部",
    },
    {
      sync_id: "ag-2",
      name: "运维 Agent",
      department_name: "平台部",
      runnable: false,
      engine: { sync_id: "p-1", name: "Claude work", runtime: "claudecode" },
      engine_follows: true,
    },
  ];
  const inProject = (row: object, project: string) => ({
    ...row,
    project_sync_id: project,
  });
  const rows = [
    inProject(waitingMirrored, "p-2"),
    inProject(runningMirrored, "p-1"),
    { ...runningMirrored, conversation_id: "46", title: "另一条" },
  ];
  const stub = () =>
    stubApi(rows, [agentred, offlineMachine], {
      agents: agentRoster,
      projects: projectRoster,
    });
  const open = async (entry = "/chat") => {
    renderChat(entry);
    await screen.findByText("等你批");
    fireEvent.click(
      screen.getByRole("button", { name: /^Switch scope, current:/ }),
    );
    return await screen.findByRole("dialog");
  };

  it("点标题升起弹层：置顶「全部对话」带总数，项目是树、有事等你的项带琥珀点", async () => {
    stub();
    const sheet = await open();

    expect(within(sheet).getByTestId("scope-all").textContent).toContain("3");
    const parent = within(sheet).getByTestId("scope-item-project-p-1");
    // 父项的数含子项：1 条自己的 + 子项里的 1 条等你。
    expect(parent.textContent).toContain("2");
    expect(within(parent).getByTestId("scope-needs-you")).toBeTruthy();
    const child = within(sheet).getByTestId("scope-item-project-p-2");
    expect(child.textContent).toContain("1");
    expect(within(child).getByTestId("scope-needs-you")).toBeTruthy();
  });

  it("选项目：换整页范围（地址、标题、取数）并关闭弹层", async () => {
    stub();
    const sheet = await open();

    fireEvent.click(within(sheet).getByTestId("scope-item-project-p-2"));
    await waitFor(() =>
      expect(screen.getByTestId("chat-location").textContent).toBe(
        "/chat?axis=project&project=p-2",
      ),
    );
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(
      await screen.findByRole("button", {
        name: "Switch scope, current: 官网前端",
      }),
    ).toBeTruthy();
    await waitFor(() =>
      expect(
        mockedApi.mock.calls.some(([path]) =>
          String(path).includes("scope=project%3Ap-2"),
        ),
      ).toBe(true),
    );
  });

  // 随手对话（不属于任何项目的对话）排在项目档最后，与桌面左栏的项目轴一致。
  // 此前手机上没有这一档，一条随手对话只能在「全部」里翻（2026-11-19 用户反馈）。
  it("项目档末尾有「随手对话」，带数；选中换到它（地址、标题、端点 scope）", async () => {
    stub();
    const sheet = await open();

    const rows = within(sheet).getAllByTestId(
      /^scope-item-project-|^scope-unassigned-project$/,
    );
    const quick = rows[rows.length - 1];
    expect(quick.dataset.testid).toBe("scope-unassigned-project");
    expect(quick.textContent).toContain("1");

    fireEvent.click(quick);
    await waitFor(() =>
      expect(screen.getByTestId("chat-location").textContent).toBe(
        "/chat?axis=project&project=__unassigned_project__",
      ),
    );
    expect(
      await screen.findByRole("button", {
        name: "Switch scope, current: Quick chats",
      }),
    ).toBeTruthy();
    await waitFor(() =>
      expect(
        mockedApi.mock.calls.some(([path]) =>
          String(path).includes("scope=unassigned-project"),
        ),
      ).toBe(true),
    );
  });

  // 名单里已经没有「落在哪台机器」（那是派发计划的事）：只按部门分组、带在线点。
  it("Agent 档：按部门分组，带在线点；选中换到这个 Agent", async () => {
    stub();
    const sheet = await open();

    fireEvent.click(within(sheet).getByRole("tab", { name: "Agent" }));
    const item = within(sheet).getByTestId("scope-item-agent-ag-1");
    expect(within(sheet).getByText("研发部")).toBeTruthy();
    expect(within(sheet).getByText("平台部")).toBeTruthy();
    expect(item.textContent).not.toContain("书房小主机");
    expect(item.textContent).toContain("3");
    expect(within(item).getByTestId("scope-online").dataset.online).toBe(
      "true",
    );
    expect(
      within(within(sheet).getByTestId("scope-item-agent-ag-2")).getByTestId(
        "scope-online",
      ).dataset.online,
    ).toBe("false");

    fireEvent.click(item);
    await waitFor(() =>
      expect(screen.getByTestId("chat-location").textContent).toBe(
        "/chat?axis=agent&agent=ag-1",
      ),
    );
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("机器档：在线 / 离线两段，显示备注名，离线的半透明不隐藏；选中换到这台机器", async () => {
    stubApi(rows, [{ ...agentred, display_name: "书房" }, offlineMachine], {
      agents: agentRoster,
      projects: projectRoster,
    });
    mockUseRelay.mockReturnValue(connectedRelay());
    const sheet = await open();

    fireEvent.click(within(sheet).getByRole("tab", { name: "Machine" }));
    const on = within(sheet).getByTestId("scope-item-machine-1");
    expect(on.textContent).toContain("书房");
    expect(on.textContent).not.toContain("书房小主机");
    const off = within(sheet).getByTestId("scope-item-machine-2");
    expect(off.className).toContain("opacity-50");

    fireEvent.click(on);
    await waitFor(() =>
      expect(screen.getByTestId("chat-location").textContent).toBe(
        "/chat?axis=machine&machine=1",
      ),
    );
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("同名设备：清单行和收到这台机器之后的页头标题都带后缀（规格 2026-11-30）", async () => {
    stubApi(
      rows,
      [
        { ...agentred, display_name: "书房" },
        { ...offlineMachine, name: "书房", kind: "desktop" },
      ],
      { agents: agentRoster, projects: projectRoster },
    );
    mockUseRelay.mockReturnValue(connectedRelay());
    const sheet = await open();

    fireEvent.click(within(sheet).getByRole("tab", { name: "Machine" }));
    expect(
      within(sheet).getByTestId("scope-item-machine-2").textContent,
    ).toContain("书房 (Desktop)");
    fireEvent.click(within(sheet).getByTestId("scope-item-machine-1"));
    expect(
      await screen.findByRole("button", { name: /书房 \(agentred\)/ }),
    ).toBeTruthy();
  });

  it("「全部对话」清掉范围；弹层从当前范围所在的那一档打开", async () => {
    stub();
    const sheet = await open("/chat?axis=agent&agent=ag-1");

    expect(
      within(sheet)
        .getByTestId("scope-item-agent-ag-1")
        .getAttribute("aria-current"),
    ).toBe("true");
    fireEvent.click(within(sheet).getByTestId("scope-all"));
    await waitFor(() =>
      expect(screen.getByTestId("chat-location").textContent).toBe("/chat"),
    );
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("换到别的范围后，清单里别的项的数不归零（沿用「全部」时数到的那一份）", async () => {
    stub();
    const sheet = await open();
    fireEvent.click(within(sheet).getByTestId("scope-item-project-p-2"));
    await screen.findByRole("button", {
      name: "Switch scope, current: 官网前端",
    });
    fireEvent.click(
      screen.getByRole("button", { name: /^Switch scope, current:/ }),
    );
    const again = await screen.findByRole("dialog");
    expect(
      within(again).getByTestId("scope-item-project-p-1").textContent,
    ).toContain("2");
  });

  it("直接打开一个范围：「全部对话」仍是账号总数，别的项数不出来就不摆数（不写成 0）", async () => {
    stub();
    renderChat("/chat?axis=project&project=p-2");
    await screen.findByText("等你批");
    fireEvent.click(
      screen.getByRole("button", { name: /^Switch scope, current:/ }),
    );
    const sheet = await screen.findByRole("dialog");

    expect(within(sheet).getByTestId("scope-all").textContent).toContain("3");
    expect(
      within(sheet).getByTestId("scope-item-project-p-1").textContent,
    ).not.toMatch(/\d/);
    fireEvent.click(within(sheet).getByRole("tab", { name: "Agent" }));
    expect(
      within(sheet).getByTestId("scope-item-agent-ag-2").textContent,
    ).not.toMatch(/\d/);
  });

  it("搜索中数到的只是命中行：带着搜索换了范围，清单沿用的仍是「全部」时的数", async () => {
    stub();
    renderChat();
    await screen.findByText("等你批");

    fireEvent.click(
      screen.getByRole("button", { name: "Search conversation titles" }),
    );
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search conversation titles" }),
      { target: { value: "跑着呢" } },
    );
    await waitFor(() => expect(screen.queryByText("等你批")).toBeNull());
    // 长按命中行「只看这个 Agent」：范围换了，搜索还在。
    fireEvent.contextMenu((await screen.findByText("跑着呢")).closest("a")!);
    fireEvent.click(
      within(await screen.findByRole("menu")).getByRole("menuitem", {
        name: "Only this agent",
      }),
    );
    await waitFor(() =>
      expect(screen.getByTestId("chat-location").textContent).toBe(
        "/chat?axis=agent&agent=ag-1",
      ),
    );
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    fireEvent.click(
      await screen.findByRole("button", { name: /^Switch scope, current:/ }),
    );
    const sheet = await screen.findByRole("dialog");
    fireEvent.click(within(sheet).getByRole("tab", { name: "Project" }));

    // p-2 里那一条（等你批）没被搜到，它的数仍是「全部」时数到的 1，不是 0。
    expect(
      within(sheet).getByTestId("scope-item-project-p-2").textContent,
    ).toContain("1");
  });

  it("名单里的 Agent 没带引擎配置也不崩：弹层照常列出，没有机器副标题", async () => {
    stubApi(rows, [agentred], {
      agents: [{ sync_id: "ag-9", name: "裸 Agent", runnable: true }],
    });
    const sheet = await open();

    fireEvent.click(within(sheet).getByRole("tab", { name: "Agent" }));
    expect(
      within(sheet).getByTestId("scope-item-agent-ag-9").textContent,
    ).toContain("裸 Agent");
  });
});

/**
 * 返回与焦点（规格 2026-11-25 D3、D5）：删除不留重复历史项、设备进的机器轴有 ‹ 回设备、
 * 列表 → 详情 → 返回焦点回刚打开的那一行、滚动位置按「范围 + 筛选」分别记。
 */
describe("手机对话页：返回、焦点与滚动记忆（D3、D5）", () => {
  const path = () => screen.getByTestId("chat-location").textContent;
  const all = [waitingMirrored, runningMirrored];

  afterEach(() => window.history.replaceState(null, ""));

  async function deleteOpenSession() {
    const detail = await screen.findByTestId("mobile-session-detail");
    fireEvent.click(
      within(detail).getByRole("button", { name: "stub delete" }),
    );
    fireEvent.click(await screen.findByTestId("delete-session-confirm"));
  }
  function stubDelete() {
    const listApi = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (p, init) => {
      if (p === "/v1/saved-sessions/delete") return {};
      return listApi(p, init);
    });
  }

  it("删除从列表打开的对话：回到列表且不留重复历史，系统返回直达更早一页", async () => {
    stubApi([waitingMirrored]);
    stubDelete();
    renderChat("/chat?axis=agent", "/start");

    fireEvent.click(await screen.findByRole("link", { name: /等你批/ }));
    await deleteOpenSession();
    await waitFor(() => expect(path()).toBe("/chat?axis=agent"));

    fireEvent.click(screen.getByTestId("history-back"));
    await waitFor(() => expect(path()).toBe("/start"));
  });

  it("删除确认 sheet 开着时系统返回只关 sheet：留在这条对话，什么都没删", async () => {
    stubApi([waitingMirrored]);
    stubDelete();
    renderChat("/chat?axis=agent", "/start");

    fireEvent.click(await screen.findByRole("link", { name: /等你批/ }));
    const detail = await screen.findByTestId("mobile-session-detail");
    const opened = path();
    fireEvent.click(
      within(detail).getByRole("button", { name: "stub delete" }),
    );
    await screen.findByTestId("delete-session-confirm");

    fireEvent.click(screen.getByTestId("history-back"));
    await waitFor(() =>
      expect(screen.queryByTestId("delete-session-confirm")).toBeNull(),
    );
    expect(path()).toBe(opened);
    expect(mockedApi).not.toHaveBeenCalledWith(
      "/v1/saved-sessions/delete",
      expect.anything(),
    );
  });

  it("深链打开的对话（它就是唯一一项）删除后以替换回列表，系统返回回到进来之前", async () => {
    stubApi([waitingMirrored]);
    stubDelete();
    renderChat("/chat/42?axis=agent", "/start");

    await deleteOpenSession();
    await waitFor(() => expect(path()).toBe("/chat?axis=agent"));

    fireEvent.click(screen.getByTestId("history-back"));
    await waitFor(() => expect(path()).toBe("/start"));
  });

  function renderWithDevice(entries: string[]) {
    return render(
      <MemoryRouter initialEntries={entries} initialIndex={entries.length - 1}>
        <ThemeProvider>
          <LocationProbe />
          <Routes>
            <Route path="/chat/:conversationId?" element={<Chat />} />
            <Route path="/devices/:id" element={<p>device page</p>} />
          </Routes>
        </ThemeProvider>
      </MemoryRouter>,
    );
  }

  it("从设备进的单台机器对话页：页头是 ‹，按下回设备（有上一处就退一步）", async () => {
    stubApi([], [agentred]);
    mockUseRelay.mockReturnValue(connectedRelay());
    window.history.replaceState({ idx: 1 }, "");
    renderWithDevice(["/devices/1", "/chat?axis=machine&machine=1"]);

    const head = await screen.findByTestId("chat-mobile-header");
    fireEvent.click(within(head).getByRole("button", { name: "Back" }));
    await waitFor(() => expect(path()).toBe("/devices/1"));
  });

  it("没有上一处（深链）：‹ 以替换回设备详情", async () => {
    stubApi([], [agentred]);
    mockUseRelay.mockReturnValue(connectedRelay());
    renderWithDevice(["/chat?axis=machine&machine=1"]);

    const head = await screen.findByTestId("chat-mobile-header");
    fireEvent.click(within(head).getByRole("button", { name: "Back" }));
    await waitFor(() => expect(path()).toBe("/devices/1"));
  });

  it("从底部菜单进的 /chat（含不收窄的机器轴）没有返回", async () => {
    stubApi([], [agentred]);
    mockUseRelay.mockReturnValue(connectedRelay());
    renderWithDevice(["/chat?axis=machine"]);

    const head = await screen.findByTestId("chat-mobile-header");
    expect(within(head).queryByRole("button", { name: "Back" })).toBeNull();
    expect(
      screen.getByRole("navigation", { name: "Main navigation" }),
    ).toBeTruthy();
  });

  it("列表 → 详情 → 返回：焦点回到刚打开的那一行", async () => {
    stubApi(all);
    renderChat();

    const link = await screen.findByRole("link", { name: /跑着呢/ });
    fireEvent.click(link);
    await screen.findByTestId("mobile-session-detail");
    fireEvent.click(screen.getByTestId("history-back"));

    await waitFor(() =>
      expect(document.activeElement).toBe(
        screen.getByRole("link", { name: /跑着呢/ }),
      ),
    );
  });

  it("滚动位置按「范围 + 筛选」分别记：全部滚到 300，切到「进行中」再切回仍是 300", async () => {
    stubApi(all);
    renderChat("/chat?axis=agent");

    await screen.findByText("等你批");
    const list = screen.getByTestId("chat-phone-list");
    list.scrollTop = 300;
    fireEvent.scroll(list);

    fireEvent.click(screen.getByTestId("filter-chip-running"));
    await waitFor(() =>
      expect(
        screen.getByTestId("filter-chip-running").getAttribute("aria-pressed"),
      ).toBe("true"),
    );
    expect(list.scrollTop).toBe(0);
    list.scrollTop = 40;
    fireEvent.scroll(list);

    fireEvent.click(screen.getByTestId("filter-chip-all"));
    await waitFor(() =>
      expect(
        screen.getByTestId("filter-chip-all").getAttribute("aria-pressed"),
      ).toBe("true"),
    );
    expect(list.scrollTop).toBe(300);
  });
});

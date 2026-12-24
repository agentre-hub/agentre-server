/**
 * 「对话」页 = 这一端唯一的会话索引（规格 2026-08-17 决策 1），数据源改镜像
 * （规格 2026-08-18 决策 9）：
 *   - 行来自 server 的镜像（GET /v1/agent-sessions），不再逐台机器经中继实时
 *     解析，也不再上送 (机器指纹, cwd) 探针——项目归属随摘要一起下来（决策 12）。
 *   - 机器离线只是行上的一个状态（第二行末尾一段字），标题 / 状态 / 归属照常，
 *     行照常点得进去；「暂时看不到」那一整类行不再存在（决策 10）。
 *   - 机器轴选中一台**在线**机器时，索引额外列出那台机器上有、账号里还没保存的
 *     对话，行尾是「保存」（决策 11）。
 *   - 删除在行的右键菜单里，一次确认，文案按执行机在线与否分两套（决策 6 / 16）。
 *   - 这个账号第一次保存时先把「内容会存在 server 上」说清楚（隐私与承诺的变更）。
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
import { useEffect } from "react";
import {
  MemoryRouter,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { api, ApiError } from "@/lib/api";
import { useRelayChannel, type UseRelayChannelResult } from "@/hooks/use-relay";
import i18n from "@/i18n";
import * as accountChannel from "@/lib/accountChannel";
import { formatRelativeTime } from "@/lib/sessionView";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import Chat from "@/pages/Chat";
import { edgeClasses } from "./helpers/edge-classes";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("@/hooks/use-relay", () => ({ useRelayChannel: vi.fn() }));
vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn(() => ({ stop: () => {} })) };
});
// 桌面右栏嵌的是 task 5 的真实 SessionDetailView（其真实 relay/审批行为由
// session-detail.test.tsx 守）；本文件把真实详情 mock 成探针，只断言 Chat 以正确的
// deviceId/conversationId/form 消费它。
/**
 * 详情每次拿到的 onMarkedRead。它的**引用**是被守的东西：真实详情把这个 prop 列进
 * 了「session.list + attach + 补齐」那条 effect 的依赖数组，换一次引用就是让正开着
 * 的那条对话重跑一遍握手。
 */
const { markedReadProps } = vi.hoisted(() => ({
  markedReadProps: [] as unknown[],
}));

vi.mock("@/components/session/SessionDetailView", () => ({
  __esModule: true,
  default: (props: {
    deviceId: number;
    conversationId: string;
    peerFingerprint?: string;
    form?: "page" | "embedded";
    initialRow?: { conversation_id: string; title?: string };
    onMarkedRead?: (conversationId: string, lastReadAt: number) => void;
  }) => {
    markedReadProps.push(props.onMarkedRead);
    return (
      <div
        data-testid="embedded-session-detail"
        data-device-id={props.deviceId}
        data-session-id={props.conversationId}
        data-peer-fingerprint={props.peerFingerprint ?? ""}
        data-initial-row={props.initialRow?.conversation_id ?? ""}
        data-form={props.form ?? "page"}
      >
        embedded-detail
        {/* 真实详情把它标在哪个身份上、以及 /v1/agent-sessions/read 回的那个时刻
          原样递上来（时刻晚于 mirrored() 的 last_message_at，因此这一行从此不再
          算未读）。 */}
        <button
          type="button"
          onClick={() =>
            props.onMarkedRead?.(props.conversationId, 1754800001000)
          }
        >
          marked-read
        </button>
      </div>
    );
  },
}));

const mockedApi = vi.mocked(api);
const mockUseRelay = vi.mocked(useRelayChannel);
const mockedStartChannel = vi.mocked(accountChannel.startAccountChannel);

/** 把一条信号送进这个标签页共用的那条通道。 */
function deliver(signalType: string): void {
  const call = mockedStartChannel.mock.calls.at(-1);
  expect(call).toBeDefined();
  call![0].onRefresh(signalType);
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
const offlineMachine = {
  id: 2,
  name: "公司 Mac mini",
  kind: "agentred",
  fingerprint: "fp-2",
  last_seen_at: 1753000000000,
  status: 1,
  online: false,
};
const desktop = {
  id: 3,
  name: "工作 MacBook",
  kind: "desktop",
  fingerprint: "fp-desktop",
  last_seen_at: 1754000000000,
  status: 1,
  online: true,
};
const agents = [
  {
    sync_id: "ag-1",
    name: "后端 Agent",
    avatar_color: "agent-3",
    avatar_icon: "bot",
    runnable: true,
    engine: { sync_id: "p-1", name: "Claude work", runtime: "claudecode" },
    engine_follows: true,
  },
];

/** 镜像里的一条：身份是（发起端指纹, 那一端的会话标识），没有 cwd（R19）。 */
function mirrored(over: Record<string, unknown> = {}) {
  return {
    peer_fingerprint: "fp-1",
    device_fingerprint:
      over.device_fingerprint ?? over.peer_fingerprint ?? "fp-1",
    conversation_id: "42",
    title: "重构登录页",
    agent_sync_id: "ag-1",
    backend_type: "claudecode",
    lifecycle_state: "idle",
    last_message_at: 1754800000000,
    ...over,
  };
}

/**
 * 机器上报的一条（只有机器轴选中一台在线机器时才用得到）。
 *
 * 带着 `peerFingerprint: "fp-1"` 是照实模拟：这是一条**在这台机器上**开的对话
 * （桌面端 / 本机 daemon），daemon 的 `session.list` 对浏览器这个调用方会如实交出
 * 它的发起端。省略 origin 说的是另一件事——「发起端就是本次调用的这一端」，也就是
 * 浏览器自己（见 chatRows.machineRowOrigin）；拿它当「这台机器」用会把两个身份
 * 混作一谈。
 */
const summary = {
  conversationId: "42",
  peerFingerprint: "fp-1",
  title: "重构登录页",
  agentSyncId: "ag-1",
  cwd: "/home/agent/proj",
  backendType: "claudecode",
  lifecycleState: "idle",
  latestSeq: 2,
};

const fakeClient = {
  request: vi.fn(),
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

/** 没有通道目标时 hook 的样子：没选中对话的那一页也挂着它，用来探权限与模型。 */
function idleRelay(): UseRelayChannelResult {
  return {
    ...connectedRelay(),
    client: null,
    relayState: "disconnected",
    relayTicket: null,
  };
}

/**
 * 机器轴一进来就对**每台在线机器**各开一条中继连接（规格 2026-08-21 决策 1），
 * 因此替身要按指纹分：两台机器共用一个 fake client 的话，两组列出来的是同一份。
 * 客户端按指纹缓存住——每次渲染现造一个的话，解析器会被它自己的依赖变化反复叫醒。
 */
const clientsByFingerprint = new Map<string, typeof fakeClient>();

function relayByMachine(sessionsByFingerprint: Record<string, unknown[]>) {
  mockUseRelay.mockImplementation((target) => {
    // hook 的入参现在是**通道目标**（决策 10/11）：机器轴走 machine:<fingerprint>。
    const fp = (target ?? "").replace(/^machine:/, "");
    let client = clientsByFingerprint.get(fp);
    if (!client) {
      client = {
        request: vi.fn(async (method: unknown) => {
          if (method === rpcMethods.sessionList)
            return {
              sessions: sessionsByFingerprint[fp] ?? [],
            };
          throw new Error("unexpected method: " + method);
        }),
        attach: vi.fn(async () => ({})),
        catchUp: vi.fn(async () => {}),
        close: vi.fn(),
      };
      clientsByFingerprint.set(fp, client);
    }
    return { ...connectedRelay(), client: client as never };
  });
}

/** 这一轮里索引每次请求带的参数，按发生顺序记下来供断言。 */
let indexRequests: URLSearchParams[] = [];

/**
 * 索引的四条数据源：镜像索引 / 设备 / Agent / 项目树。
 *
 * 索引那条现在带查询参数（axis/scope/cursor/q/filter…），因此按前缀匹配并把参数
 * 记下来。默认把 over.mirror 那批行摆成一个组骨架——「不带 scope 就给该轴全部组」
 * 是端点的形状，测试替身照着它来，否则守的就不是真实契约。
 */
function stubApi(
  over: Partial<{
    mirror: unknown[];
    devices: unknown[];
    agents: unknown[];
    projects: unknown[];
    total: number;
    index: (params: URLSearchParams) => unknown;
  }> = {},
) {
  mockedApi.mockImplementation(async (path) => {
    if (path.startsWith("/v1/agent-sessions?")) {
      const params = new URLSearchParams(path.split("?")[1] ?? "");
      if (isIdlePageRequest(params)) return { total: 0, items: [] };
      indexRequests.push(params);
      if (over.index) return over.index(params);
      const items = over.mirror ?? [];
      return {
        total: over.total ?? items.length,
        groups: [{ scope: "time", total: over.total ?? items.length, items }],
      };
    }
    if (path === "/v1/devices") return { devices: over.devices ?? [] };
    // 右栏「等你处理」问的审阅：没有。
    if (path.startsWith("/v1/reviews"))
      return {
        revision: "0",
        items: [],
        status_counts: {},
        needs_me_count: 0,
        open_count: 0,
      };
    if (path === "/v1/workspace/agents")
      return { agents: over.agents ?? agents };
    if (path === "/v1/workspace/projects")
      return { projects: over.projects ?? [] };
    throw new Error("unexpected: " + path);
  });
}

/**
 * 「未读」chip 上那个数要的是完整集合上的真数，页面为它单独问一次
 * （axis=time&filter=unread&per_group=1）。断言索引本身时把这一条排掉，否则读到的
 * 永远是那次探测的参数。
 */
function isWaitingProbe(params: URLSearchParams): boolean {
  return (
    params.get("filter") === "unread" &&
    params.get("per_group") === "1" &&
    params.get("axis") === "time"
  );
}

/**
 * 没选中对话的那一页自己问的（等你处理的 200 条一页、新结果的最近 50 条）。它们由
 * new-conversation-page.test.tsx 守；这里断言的是左列，一律当作「什么都没有」。
 */
function isIdlePageRequest(params: URLSearchParams): boolean {
  return (
    params.get("scope") === "time" &&
    ["200", "50"].includes(params.get("limit") ?? "")
  );
}

/** 收窄范围下单独补的账号总数探测；当前范围请求从不长成这个形状。 */
function isAccountTotalProbe(params: URLSearchParams): boolean {
  return (
    params.get("axis") === "time" &&
    params.get("per_group") === "1" &&
    !params.has("filter") &&
    !params.has("q") &&
    !params.has("scope") &&
    !params.has("cursor")
  );
}

/** 最后一次当前范围索引请求的参数（不含独立计数探测）。 */
function lastIndexRequest(): URLSearchParams {
  const real = indexRequests.filter(
    (p) => !isWaitingProbe(p) && !isAccountTotalProbe(p),
  );
  const last = real[real.length - 1];
  if (!last) throw new Error("索引一次都没有请求过");
  return last;
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mockedApi.mockReset();
  mockUseRelay.mockReset();
  mockUseRelay.mockReturnValue(idleRelay());
  indexRequests = [];
  markedReadProps.length = 0;
  clientsByFingerprint.clear();
  fakeClient.request.mockReset();
  fakeClient.request.mockImplementation(async (method: unknown) => {
    if (method === rpcMethods.sessionList) return { sessions: [summary] };
    throw new Error("unexpected method: " + method);
  });
});

/**
 * 地址探针：会话选中的真源是地址（规格 2026-09-17-chat-session-url 决策 5），
 * 断言要读得到 pathname + search，也要按得动浏览器的后退 / 前进。
 */
let historyGo: (delta: number) => void = () => {};

function LocationProbe() {
  const location = useLocation();
  const navigate = useNavigate();
  useEffect(() => {
    historyGo = (delta) => void navigate(delta);
  }, [navigate]);
  return (
    <p data-testid="chat-location">{location.pathname + location.search}</p>
  );
}

function currentLocation(): string {
  return screen.getByTestId("chat-location").textContent ?? "";
}

function renderChat(entry = "/chat") {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <ThemeProvider>
        <LocationProbe />
        <Routes>
          <Route path="/chat/:conversationId?" element={<Chat />} />
        </Routes>
      </ThemeProvider>
    </MemoryRouter>,
  );
}

/** 等右栏输入框拿到焦点：之后打开的弹层才不会被这一次聚焦关掉。 */
async function composerFocused(): Promise<void> {
  await waitFor(() =>
    expect(
      screen.getByTestId("draft-session").querySelector(".ProseMirror"),
    ).toBe(document.activeElement),
  );
}

async function waitForSlot(name: string): Promise<HTMLElement> {
  return waitFor(() => {
    const element = document.querySelector<HTMLElement>(
      `[data-slot="${name}"]`,
    );
    expect(element).not.toBeNull();
    return element as HTMLElement;
  });
}

describe("对话页 = 统一会话索引", () => {
  it("空态有在线机器:分组方式里就有「机器」这一档,不绕去设备页", async () => {
    stubApi({ devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    expect(await waitForSlot("session-index-empty")).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Add a device" })).toBeNull();
    await composerFocused();
    fireEvent.pointerDown(screen.getByTestId("axis-picker"), { button: 0 });
    fireEvent.click(screen.getByTestId("axis-option-machine"));
    expect(currentLocation()).toBe("/chat?axis=machine");
  });

  it("空态:桌面 320px 左列 + 右侧就是新对话,TopBar 只注入连接态", async () => {
    stubApi();
    renderChat();

    // 桌面档的这一页自己画顶带：壳那条 52px 顶栏不再叠在上面，页标题也不重复
    // ——左侧导航同一时刻正高亮着「对话」。
    expect(screen.queryByTestId("app-topbar")).toBeNull();
    // 桌面形态:320px 左会话列表列 + 右侧详情区。宽度现在是内联的（可拖拽调），
    // 320 只是没拖过时的起点。
    const listCol = screen.getByTestId("chat-list-col");
    expect(listCol.style.width).toBe("320px");
    expect(screen.getByTestId("chat-detail")).toBeTruthy();
    // 时间轴没有任何行时由共享页面空态承接；右侧不用先点一下就能写。
    expect(await waitForSlot("session-index-empty")).toBeTruthy();
    expect(
      await screen.findByRole("heading", { name: "What needs doing?" }),
    ).toBeTruthy();
    await composerFocused();
    // 账号里一条都没有：侧栏「对话」那枚徽标只在 >0 时渲染，所以链接里没有数。
    expect(screen.getByRole("link", { name: /Chat/ }).textContent).toBe("Chat");
    expect(screen.queryByText("Desktop connected")).toBeNull();
  });

  /*
    转录上方此前叠着两条带：壳的 52px 顶栏（只放一个与侧栏高亮重复的「Chat」
    标题 + 连接态 + 语言/主题）和 89px 的详情头部，合计 141px 只承载了一行标题
    与一行 meta。两条并成一条：这一页自己画顶带，左列顶行与它同高（56px，与共享包
    SessionHeaderBand 同一档，2026-10-20）。

    无边框改版（规格 2026-10-15「对话页没有顶栏」）：语言 / 主题属于外框，不能
    落进内容页的角上——壳在侧栏底部摆了那一对，这一页不再自己摆第二份。两条
    顶行也不再各画一条底线，靠留白与色阶分开。
  */
  it("桌面顶带：两列顶行同为 56px、不画线；语言/主题只在外框的侧栏上", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    renderChat();

    await screen.findByRole("link", { name: /重构登录页/ });
    expect(screen.queryByTestId("app-topbar")).toBeNull();

    const listHead = screen.getByTestId("chat-list-head");
    expect(listHead.className).toMatch(/(^|\s)h-14(\s|$)/);
    expect(edgeClasses(listHead)).toEqual([]);
    // 右栏不再单独压一条带：第一样东西就是新对话那一页。
    const page = await screen.findByTestId("draft-session");
    expect(within(page).queryByTestId("draft-header")).toBeNull();

    // 整页只有一对语言 / 主题，落在外框（侧栏）上，内容页里一个都没有。
    const languages = screen.getAllByRole("button", { name: /Language/i });
    expect(languages).toHaveLength(1);
    expect(languages[0].closest("nav")).not.toBeNull();
    const sheet = screen.getByTestId("app-sheet");
    expect(
      within(sheet).queryByRole("button", { name: /Language/i }),
    ).toBeNull();
    expect(within(sheet).queryByRole("button", { name: /Theme/i })).toBeNull();
    // 「桌面端已连接」也不在这条带上：实时性收成账号块那一个出口。
    expect(within(page).queryByText("Desktop connected")).toBeNull();
  });

  /*
    页面布局由外壳声明（规格 2026-10-15「页面布局由外壳声明」）：会话列表列是
    索引列，交给壳摆在外框上；详情才是内容页。列自己不再涂 bg-card。
  */
  it("会话列表列落在外框的索引槽里，详情在内容页里", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    renderChat();

    await screen.findByRole("link", { name: /重构登录页/ });
    const listCol = screen.getByTestId("chat-list-col");
    expect(screen.getByTestId("app-index").contains(listCol)).toBe(true);
    expect(listCol.className).toContain("bg-chrome");
    expect(listCol.className).not.toMatch(/bg-card/);
    expect(edgeClasses(listCol)).toEqual([]);

    const sheet = screen.getByTestId("app-sheet");
    expect(sheet.contains(listCol)).toBe(false);
    expect(sheet.contains(screen.getByTestId("chat-detail"))).toBe(true);
  });

  it("选中一条对话：详情头部里没有语言/主题，右栏也不再多叠一条带", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    renderChat();

    fireEvent.click(await screen.findByRole("link", { name: /重构登录页/ }));
    await screen.findByTestId("embedded-session-detail");
    const sheet = screen.getByTestId("app-sheet");
    expect(
      within(sheet).queryByRole("button", { name: /Language/i }),
    ).toBeNull();
    expect(
      screen.getAllByRole("button", { name: /Language/i })[0].closest("nav"),
    ).not.toBeNull();
    // 详情头部自己就是顶带，右栏不该再单画一条——那正是要消掉的那 52px。
    expect(screen.queryByTestId("chat-chrome")).toBeNull();
  });

  /**
   * 右栏的两种空：「一条都没有」和「有，只是还没选」不是同一句话。
   * 两支共用 chat.noSessions 时，左栏明明列着几条，右栏却说「还没有对话」。
   */
  it("有会话但还没选中:右栏就是新对话,不说「还没有对话」", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    renderChat();

    await screen.findByRole("link", { name: /重构登录页/ });
    const detail = screen.getByTestId("chat-detail");
    expect(await within(detail).findByTestId("draft-session")).toBeTruthy();
    expect(within(detail).queryByText("No conversations yet.")).toBeNull();
  });

  /**
   * 决策 9：行来自镜像。首屏因此不等中继，也不再有「保存名单只有指向」那条链路——
   * 三个旧请求（GET /v1/saved-sessions、逐台 session.list、cwd 探针）一个都不该再发。
   */
  it("行来自镜像：只问 /v1/agent-sessions，不问保存名单、不连中继、不上送 cwd 探针", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    renderChat();

    const link = await screen.findByRole("link", { name: /重构登录页/ });
    expect(link.getAttribute("href")).toBe("/chat/42");
    const paths = mockedApi.mock.calls.map((c) => c[0]);
    expect(paths.some((p) => p.startsWith("/v1/agent-sessions?"))).toBe(true);
    expect(paths).not.toContain("/v1/saved-sessions");
    expect(paths).not.toContain("/v1/workspace/session-projects");
    // 默认范围下不为了列一行去连任何一台机器（首屏不等中继）。
    expect(mockUseRelay.mock.calls.every(([target]) => !target)).toBe(true);
    expect(fakeClient.request).not.toHaveBeenCalled();

    // 点行:桌面右栏嵌入真实详情视图(deviceId/conversationId, form=embedded)。
    fireEvent.click(link);
    const embedded = await screen.findByTestId("embedded-session-detail");
    expect(embedded.getAttribute("data-device-id")).toBe("1");
    expect(embedded.getAttribute("data-session-id")).toBe("42");
    expect(embedded.getAttribute("data-form")).toBe("embedded");
    // 详情要按镜像的身份取历史（发起端指纹 + 会话标识），机器离线时那是唯一的
    // 来源；不传的话详情只能反过来去认领自己那一行，同号会话还可能认岔。
    expect(embedded.getAttribute("data-peer-fingerprint")).toBe("fp-1");
    expect(screen.getByRole("link", { name: "Chat" }).textContent).toBe("Chat");
    expect(screen.queryByText("Desktop connected")).toBeNull();
  });

  it("浏览器发起、agentred 承载的项目会话：按承载机器打开详情", async () => {
    stubApi({
      mirror: [
        mirrored({
          peer_fingerprint: "fp-web",
          device_fingerprint: "fp-1",
          project_sync_id: "p-1",
          title: "从浏览器派发的会话",
        }),
      ],
      devices: [agentred],
      projects: [
        {
          sync_id: "p-1",
          name: "agentre-server",
          color: "agent-11",
          sort_order: 0,
        },
      ],
    });
    renderChat("/chat?axis=project");

    fireEvent.click(
      await screen.findByRole("link", { name: /从浏览器派发的会话/ }),
    );

    const embedded = await screen.findByTestId("embedded-session-detail");
    expect(embedded.getAttribute("data-device-id")).toBe("1");
    expect(embedded.getAttribute("data-session-id")).toBe("42");
    expect(embedded.getAttribute("data-peer-fingerprint")).toBe("fp-web");
  });

  /**
   * 本轮的主场景（决策 10）：执行机关掉之后，那条对话回到它该在的项目组里，
   * 标题 / 状态 / 归属一应俱全，「离线」退化成第二行末尾的一段字——不再是
   * 「暂时看不到」那一组里一条读不出标题、点不动的灰行。
   */
  it("机器离线时对话回到它该在的组里：标题/归属照常，只在第二行标离线，且点得进去", async () => {
    stubApi({
      mirror: [
        mirrored({
          peer_fingerprint: "fp-2",
          conversation_id: "7",
          title: "接口迁移的第二批",
          project_sync_id: "p-1",
        }),
      ],
      devices: [offlineMachine],
      projects: [
        {
          sync_id: "p-1",
          name: "agentre-server",
          color: "agent-11",
          sort_order: 0,
        },
      ],
    });
    renderChat();

    // 它在自己的项目组里，不在任何「暂时看不到」组里。
    expect(await screen.findByText("接口迁移的第二批")).toBeTruthy();
    expect(screen.getByText("agentre-server")).toBeTruthy();
    expect(screen.queryByText("Not visible right now")).toBeNull();
    // 第二行：机器名 + 离线。
    const second = screen.getByTestId("row-secondary-7");
    expect(second.textContent).toContain("公司 Mac mini");
    // 离线是机器名后面的一枚图标（名「离线」），不再是一段字。
    expect(within(second).getByRole("img", { name: "Offline" })).toBeTruthy();
    // 行是可点的真链接（不是灰行）。
    const link = screen.getByRole("link", { name: /接口迁移的第二批/ });
    expect(link.getAttribute("href")).toBe("/chat/7");
    expect(link.getAttribute("aria-disabled")).toBeNull();
    // 离线机器不去连中继。
    expect(mockUseRelay.mock.calls.every(([target]) => !target)).toBe(true);
  });

  it("项目归属随摘要下来（决策 12）：project_sync_id 就是项目轴的组键，没有探针", async () => {
    stubApi({
      mirror: [mirrored({ project_sync_id: "p-1" })],
      devices: [agentred],
      projects: [
        {
          sync_id: "p-1",
          name: "agentre-server",
          color: "agent-11",
          sort_order: 0,
        },
      ],
    });
    renderChat();

    expect(await screen.findByText("agentre-server")).toBeTruthy();
    expect(screen.getByText("Quick chats")).toBeTruthy();
    expect(
      mockedApi.mock.calls.some(
        (c) => c[0] === "/v1/workspace/session-projects",
      ),
    ).toBe(false);
  });

  it("判不出项目的会话进「随手对话」（决策 7：三个兜底组各自独立）", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    renderChat();

    expect(await screen.findByText("重构登录页")).toBeTruthy();
    expect(screen.getByText("Quick chats")).toBeTruthy();
  });

  it("行尾的时间是最后活动时间(last_message_at);老会话缺这一列时不猜一个时刻", async () => {
    const lastActive = 1754800000000;
    stubApi({
      mirror: [
        mirrored({ last_message_at: lastActive }),
        mirrored({
          conversation_id: "43",
          title: "老会话",
          last_message_at: 0,
        }),
      ],
      devices: [agentred],
    });
    renderChat();

    await screen.findByText("重构登录页");
    const shown = screen.getByText(formatRelativeTime(lastActive, "en"));
    expect(shown.getAttribute("datetime")).toBe(
      new Date(lastActive).toISOString(),
    );
    expect(document.querySelectorAll("time").length).toBe(1);
  });

  it("搜索把词交给服务端，行由服务端收窄，导航不混入对话计数", async () => {
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 0 };
        const q = params.get("q");
        const items = q
          ? [mirrored({ conversation_id: "43", title: "修 bug" })]
          : [mirrored(), mirrored({ conversation_id: "43", title: "修 bug" })];
        return {
          total: items.length,
          groups: [{ scope: "time", total: items.length, items }],
        };
      },
    });
    renderChat();

    await screen.findByText("重构登录页");
    const search = screen.getByRole("searchbox", {
      name: "Search conversations",
    });
    fireEvent.change(search, { target: { value: "修 bug" } });

    await waitFor(() => expect(lastIndexRequest().get("q")).toBe("修 bug"));
    await waitFor(() => expect(screen.queryByText("重构登录页")).toBeNull());
    expect(screen.getByText("修 bug")).toBeTruthy();
    expect(screen.getByRole("link", { name: "Chat" }).textContent).toBe("Chat");

    fireEvent.change(search, { target: { value: "" } });
    await waitFor(() => expect(screen.getByText("重构登录页")).toBeTruthy());
  });

  it("搜索只按标题：机器名 / Agent 名 / 项目名不再参与匹配", async () => {
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 0 };
        // 服务端只按标题匹配（规格 2026-08-19 决策 8）：敲 Agent 名一条都不收。
        const q = params.get("q");
        const items = !q || "重构登录页".includes(q) ? [mirrored()] : [];
        return {
          total: items.length,
          groups: items.length
            ? [{ scope: "time", total: items.length, items }]
            : [],
        };
      },
      projects: [
        {
          sync_id: "p-1",
          name: "agentre-server",
          color: "agent-11",
          sort_order: 0,
        },
      ],
    });
    renderChat();
    await screen.findByText("重构登录页");
    const search = screen.getByRole("searchbox", {
      name: "Search conversations",
    });

    fireEvent.change(search, { target: { value: "后端 Agent" } });
    await waitFor(() =>
      expect(
        document.querySelector('[data-slot="session-index-empty"]'),
      ).toBeTruthy(),
    );
    // 空态说的是「这次搜索没有匹配」，不是「你还没有对话」。
    expect(
      document.querySelector('[data-slot="session-index-empty"]')?.textContent,
    ).toContain("No matching sessions");

    fireEvent.change(search, { target: { value: "重构" } });
    await waitFor(() => expect(screen.getByText("重构登录页")).toBeTruthy());
  });
});

// 规格 2026-08-21：机器轴**一进来**就是每台在线机器此刻自己的清单——不再有
// 「在这台机器上找」那一层，也没有机器选择器。索引因此列出那些机器上有、账号里
// 还没保存的对话，行尾是「保存」（决策 11 的口径从「选中的那一台」扩到「每一台」）。
// 设备下钻带过来的 `?machine=` 只收**范围**，不是把那一层选择器请回来。
describe("对话页:机器轴", () => {
  const stranger = {
    ...summary,
    conversationId: "77",
    title: "临时跑一下 benchmark",
  };

  function stubMachineScope(over: Partial<{ mirror: unknown[] }> = {}) {
    stubApi({ mirror: over.mirror ?? [], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    // 关键词由**机器**筛（wire 的 SessionListRequest.keyword），假机器照做：
    // 客户端不再在收到之后重筛一遍，重筛会把机器按 agent 名 / 项目名命中的丢掉。
    fakeClient.request.mockImplementation(
      async (method: unknown, params: unknown) => {
        if (method !== rpcMethods.sessionList) {
          throw new Error("unexpected method: " + method);
        }
        const keyword = (params as { keyword?: string })?.keyword ?? "";
        const all = [summary, stranger];
        return {
          sessions: keyword
            ? all.filter((x) =>
                x.title.toLowerCase().includes(keyword.toLowerCase()),
              )
            : all,
        };
      },
    );
  }

  it("那台机器上有、账号里还没有的一同列出，行尾是「保存」", async () => {
    stubMachineScope({ mirror: [mirrored()] });
    renderChat("/chat?axis=machine");

    expect(await screen.findByText("临时跑一下 benchmark")).toBeTruthy();
    // 已经在账号里的那条只出现一次，且不摆保存。
    expect(screen.getAllByText("重构登录页").length).toBe(1);
    expect(screen.getAllByRole("button", { name: "Save" }).length).toBe(1);
    // 挑一台机器这件事不再存在：它就是索引里的一个组。
    expect(screen.queryByTestId("machine-picker")).toBeNull();
  });

  /**
   * 这一条是本轮的主张本身：进机器轴**不用再点任何东西**，每台在线机器各自一组、
   * 各列各自此刻上报的那份。此前一次只看得见选中的那一台。
   */
  it("多台在线机器：各自一组，各列各自实时上报的那份", async () => {
    stubApi({ mirror: [], devices: [agentred, desktop] });
    relayByMachine({
      "fp-1": [{ ...summary, conversationId: "61", title: "小主机上跑着的" }],
      "fp-desktop": [
        {
          ...summary,
          conversationId: "62",
          peerFingerprint: "fp-desktop",
          title: "MacBook 上跑着的",
        },
      ],
    });
    renderChat("/chat?axis=machine");

    // 组头与行来自**两条不同的异步路径**：组来自设备列表，行来自按机器发的会话
    // 查询。等到组不等于等到行——组先渲染出来、行还没落进去的那一瞬，同步的
    // getByText 就扑空（把机器那条路径延迟 300ms 即可稳定复现）。所以两样都等。
    const box = await screen.findByTestId("group-device-1");
    await within(box).findByText("小主机上跑着的");
    const laptop = await screen.findByTestId("group-device-3");
    await within(laptop).findByText("MacBook 上跑着的");
    // 两组各问各的机器，没有谁替谁答。这一条**必须**放在两组都到齐之后：否则
    // 「那台机器的行还没到」会被读成「没有谁替谁答」，断言等于没测。
    expect(within(box).queryByText("MacBook 上跑着的")).toBeNull();
  });

  it("按下「保存」把这一条写进账号（POST /v1/saved-sessions），行随即变成账号里的一条", async () => {
    const posted: unknown[] = [];
    stubMachineScope({ mirror: [mirrored()] });
    const base = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, init) => {
      if (path === "/v1/saved-sessions" && init?.method === "POST") {
        posted.push(JSON.parse(String(init.body)));
        return {};
      }
      return base(path, init);
    });
    renderChat("/chat?axis=machine");

    await screen.findByText("临时跑一下 benchmark");
    fireEvent.click(screen.getByTestId("row-save-77"));

    await waitFor(() =>
      expect(posted).toEqual([
        {
          device_fingerprint: "fp-1",
          peer_fingerprint: "fp-1",
          conversation_id: "77",
        },
      ]),
    );
    // 保存之后它不再是「还没保存」的那种：行尾不再有保存。
    await waitFor(() => expect(screen.queryByTestId("row-save-77")).toBeNull());
  });

  /**
   * 桌面端列出的会话可能其实是它旁边那台 agentred 在执行（SessionSummary 的
   * carrierFingerprint）。保存时承载端记的是执行它的那台，而不是列出它的那台
   * （规格 2026-11-12 决策 18 消费端；已保存的旧行不回填，决策 19）。
   */
  describe("保存时的承载端", () => {
    async function saveDesktopListed(carrierFingerprint?: string) {
      const posted: Record<string, unknown>[] = [];
      // 账号里已有保存过的：否则第一次保存会先弹说明框。
      stubApi({ mirror: [mirrored()], devices: [agentred, desktop] });
      relayByMachine({
        "fp-desktop": [
          {
            ...summary,
            conversationId: "88",
            peerFingerprint: "fp-desktop",
            title: "桌面端列出的",
            ...(carrierFingerprint ? { carrierFingerprint } : {}),
          },
        ],
      });
      const base = mockedApi.getMockImplementation()!;
      mockedApi.mockImplementation(async (path, init) => {
        if (path === "/v1/saved-sessions" && init?.method === "POST") {
          posted.push(JSON.parse(String(init.body)));
          return {};
        }
        return base(path, init);
      });
      renderChat("/chat?axis=machine");
      await screen.findByText("桌面端列出的");
      fireEvent.click(screen.getByTestId("row-save-88"));
      await waitFor(() => expect(posted.length).toBe(1));
      return posted[0];
    }

    it("执行端是本账号的设备：记为执行端，而不是列出它的桌面端", async () => {
      expect(await saveDesktopListed("fp-1")).toEqual({
        device_fingerprint: "fp-1",
        peer_fingerprint: "fp-desktop",
        conversation_id: "88",
      });
    });

    it("执行端不是本账号的设备（未知 / 已移除）：仍记列出它的那台机器", async () => {
      expect(await saveDesktopListed("fp-gone")).toEqual({
        device_fingerprint: "fp-desktop",
        peer_fingerprint: "fp-desktop",
        conversation_id: "88",
      });
    });

    it("没有 carrierFingerprint（本机会话）：记列出它的那台机器", async () => {
      expect(await saveDesktopListed()).toEqual({
        device_fingerprint: "fp-desktop",
        peer_fingerprint: "fp-desktop",
        conversation_id: "88",
      });
    });
  });

  /**
   * 保存写失败此前是一个空 catch：乐观行撤回、界面一声不吭。用户按下「保存」，
   * 行闪一下就没了 —— 与「我大概没点中」长得一模一样，而真相是 server 拒了这次写。
   *
   * 撤回本身是对的（账号里确实没有它）。缺的是把这件事说出来，并给一条重试的路：
   * 失败的原因十有八九是一次抖动，而重新找到那一行再点一次是纯粹的额外劳动。
   */
  it("保存写失败：说出来并给重试，不再默默把行撤回", async () => {
    let failNext = true;
    const posted: unknown[] = [];
    stubMachineScope({ mirror: [mirrored()] });
    const base = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, init) => {
      if (path === "/v1/saved-sessions" && init?.method === "POST") {
        posted.push(JSON.parse(String(init.body)));
        if (failNext) throw new Error("boom");
        return {};
      }
      return base(path, init);
    });
    renderChat("/chat?axis=machine");

    await screen.findByText("临时跑一下 benchmark");
    fireEvent.click(screen.getByTestId("row-save-77"));

    // 说出来：那一条为什么没进账号。
    const alert = await screen.findByTestId("index-save-error");
    expect(alert.textContent).toContain("临时跑一下 benchmark");
    // 失败条靠红底说话，不再围一圈红边（无边框改版）。
    expect(edgeClasses(alert)).toEqual([]);
    // 行回到「还没保存」那一档 —— 账号里确实没有它，界面不装作有。
    expect(screen.getByTestId("row-save-77")).toBeTruthy();

    // 重试走的是同一条写，不必回去重新找那一行。
    failNext = false;
    fireEvent.click(within(alert).getByRole("button"));

    await waitFor(() => expect(posted.length).toBe(2));
    expect(posted[1]).toEqual(posted[0]);
    // 成功之后横幅收起来，行也不再摆「保存」。
    await waitFor(() =>
      expect(screen.queryByTestId("index-save-error")).toBeNull(),
    );
    await waitFor(() => expect(screen.queryByTestId("row-save-77")).toBeNull());
  });

  /**
   * 那台机器上有一条**别人发起**的对话（从 web 控制台派出去的：执行端是这台机器，
   * 而 agentred 把它键在浏览器的中继标识下，session.list 照样报回来）。保存它时
   * 两个指纹必须分开报。
   *
   * 混作一谈的后果不是保存失败，而是保存**成功**、镜像却永远匹配不上它——账号里
   * 明明有，左栏一行都没有。所以这一条盯的是发出去的那份载荷，不是界面。
   */
  it("保存别的端发起、这台机器承载的那条:机器与发起端分开报", async () => {
    const posted: unknown[] = [];
    const fromBrowser = {
      ...summary,
      conversationId: "88",
      title: "从控制台开的",
      peerFingerprint: "991b9464868dfb6340bd09eeef14f196",
    };
    // 账号里先有一条：否则按下保存会先弹「内容会存在服务器上」那张说明，
    // 而这一条量的是载荷，不是那张说明。
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(async (method: unknown) => {
      if (method === rpcMethods.sessionList) return { sessions: [fromBrowser] };
      throw new Error("unexpected method: " + method);
    });
    const base = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, init) => {
      if (path === "/v1/saved-sessions" && init?.method === "POST") {
        posted.push(JSON.parse(String(init.body)));
        return {};
      }
      return base(path, init);
    });
    renderChat("/chat?axis=machine");

    await screen.findByText("从控制台开的");
    // 机器轴上行键带着那台机器（deviceId），因为同一条对话在两台机器上各有一份是常态。
    fireEvent.click(await screen.findByTestId("row-save-1:88"));

    await waitFor(() =>
      expect(posted).toEqual([
        {
          device_fingerprint: "fp-1",
          peer_fingerprint: "991b9464868dfb6340bd09eeef14f196",
          conversation_id: "88",
        },
      ]),
    );
  });

  /**
   * 这一条盯的是**省略 origin 的语义**。`session.list` 只在「发起端不是调用方自己」
   * 时才交出 `peerFingerprint`（daemon 的 session_catchup.List：`row.PeerFingerprint
   * != peer` 才写）。所以从这个浏览器派发出去的对话，机器报回来的那份是**空的**，
   * 而它的账号身份是浏览器自己的中继标识（`relayTicket.peerFingerprint`）。
   *
   * 空 origin 兜底成「这台机器自己」的话，行键就变成 `<机器指纹>:<会话号>`，跟镜像里
   * 那条 `<浏览器标识>:<会话号>` 永远对不上：账号里明明保存了，机器轴上每一条都还
   * 挂着「保存」；按下去写进去的又是一条以机器指纹冒充发起端的假记录。
   */
  it("这台机器上、由本浏览器发起的那条:空 origin 认作本浏览器,已保存的不再摆「保存」", async () => {
    // 关键：机器报回来的这一条**不带** origin —— 它是从这个浏览器派出去的。
    const fromThisBrowser = {
      ...summary,
      conversationId: "99",
      peerFingerprint: undefined,
      title: "控制台开的",
    };
    stubApi({
      mirror: [
        mirrored({
          peer_fingerprint: "fp-web",
          device_fingerprint: "fp-1",
          conversation_id: "99",
          title: "控制台开的",
        }),
      ],
      devices: [agentred],
    });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(async (method: unknown) => {
      if (method === rpcMethods.sessionList)
        return { sessions: [fromThisBrowser] };
      throw new Error("unexpected method: " + method);
    });
    renderChat("/chat?axis=machine");

    await screen.findByText("控制台开的");
    // 账号里已经有它了：行尾不该再有「保存」。
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
    expect(screen.queryByTestId("row-save-99")).toBeNull();
  });

  it("离线的机器:组头在、标离线、一行都不列(规格 2026-08-19 决策 11)", async () => {
    stubApi({
      mirror: [
        mirrored({
          peer_fingerprint: "fp-2",
          conversation_id: "7",
          title: "离线那条",
        }),
      ],
      devices: [offlineMachine],
    });
    renderChat("/chat?axis=machine");

    // 这一档要回答的是「那台机器上有什么」，机器不在线时它答不出——列出镜像里的
    // 那些等于答了另一个问题。但机器本身仍要在列表上，并如实说它离线。
    const box = await screen.findByTestId("group-device-2");
    expect(within(box).getByText("公司 Mac mini")).toBeTruthy();
    expect(screen.getByTestId("group-offline-device-2")).toBeTruthy();
    expect(screen.queryByText("离线那条")).toBeNull();
    // 「你还没有对话」在这里是假话：账号里那些还在，只是这台机器答不出。
    expect(
      document.querySelector('[data-slot="session-index-empty"]'),
    ).toBeNull();
    expect(fakeClient.request).not.toHaveBeenCalled();
  });

  it("选中的机器在线:列的就是它上报的那份,镜像里它没有的那条不出现", async () => {
    stubMachineScope({
      mirror: [
        mirrored(),
        // 发起自这台机器、账号里还留着，但机器本地已经没有了的一条。
        mirrored({ conversation_id: "99", title: "机器上已经没有了" }),
      ],
    });
    renderChat("/chat?axis=machine");

    expect(await screen.findByText("临时跑一下 benchmark")).toBeTruthy();
    expect(screen.getByText("重构登录页")).toBeTruthy();
    expect(screen.queryByText("机器上已经没有了")).toBeNull();
  });

  // 搜索在这一档由机器自己做：整份拉回来再在浏览器里筛，机器上有几千条对话时就是
  // 几千份摘要过线，其中绝大多数与搜索无关。
  it("机器那一档的搜索下推给机器，回来的就是命中项", async () => {
    stubMachineScope({ mirror: [mirrored()] });
    renderChat("/chat?axis=machine");
    await screen.findByText("临时跑一下 benchmark");

    fireEvent.change(
      screen.getByRole("searchbox", {
        name: "Search conversations",
      }),
      { target: { value: "benchmark" } },
    );

    await waitFor(() => expect(screen.queryByText("重构登录页")).toBeNull());
    // 「重构登录页」消失只说明搜索请求已经下推、列表被清过一遍；命中项是那次请求
    // 回来之后才重新落进去的。同步 getBy 会正好落在清空与落回之间（CI 上偶发，
    // 报的是「找不到临时跑一下 benchmark」，而失败时 DOM 里其实已经有它）。
    // 等命中项出现，判据不变：被筛掉的那条不回来，该回来的那条在。
    expect(await screen.findByText("临时跑一下 benchmark")).toBeTruthy();
  });

  it("机器搜索命中 daemon 新标题时，仍从不带搜索的账号镜像识别已保存", async () => {
    stubApi({
      mirror: [mirrored({ title: "镜像旧标题" })],
      devices: [agentred],
    });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(
      async (_method: unknown, params: unknown) => ({
        sessions:
          (params as { keyword?: string }).keyword === "fresh"
            ? [{ ...summary, title: "fresh daemon title" }]
            : [{ ...summary, title: "镜像旧标题" }],
      }),
    );
    renderChat("/chat?axis=machine");
    await screen.findByText("镜像旧标题");
    const requestsBeforeSearch = indexRequests.length;

    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search conversations" }),
      { target: { value: "fresh" } },
    );

    expect(await screen.findByText("fresh daemon title")).toBeTruthy();
    expect(screen.queryByTestId("row-save-42")).toBeNull();
    expect(lastIndexRequest().get("q")).toBeNull();
    expect(
      indexRequests
        .slice(requestsBeforeSearch)
        .every((params) => params.get("q") === null),
    ).toBe(true);
  });

  it("机器那一档的 chips 也就地过滤这份清单(规格 2026-08-19 决策 12)", async () => {
    const running = {
      ...summary,
      conversationId: "78",
      title: "正在跑",
      lifecycleState: "running",
    };
    stubApi({ mirror: [], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(async () => ({
      sessions: [summary, running],
    }));
    renderChat("/chat?axis=machine");
    await screen.findByText("正在跑");

    fireEvent.click(screen.getByTestId("filter-chip-running"));

    // 判据与镜像那几档逐字一致：「运行中」= running 且不等输入。
    await waitFor(() => expect(screen.queryByText("重构登录页")).toBeNull());
    expect(screen.getByText("正在跑")).toBeTruthy();
  });

  it("机器筛选会翻完 daemon 各页：首屏零命中时仍列后页命中，并用筛后真数控制溢出", async () => {
    const laterRunning = Array.from({ length: 6 }, (_, index) => ({
      ...summary,
      conversationId: String(200 + index),
      title: `后页运行中 ${index}`,
      lifecycleState: "running",
    }));
    stubApi({ mirror: [], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(
      async (_method: unknown, params: unknown) => {
        const cursor = (params as { cursor?: string })?.cursor ?? "";
        return cursor === "later"
          ? {
              sessions: laterRunning,
              cursor: "",
              hasMore: false,
              total: 7,
            }
          : {
              sessions: [summary],
              cursor: "later",
              hasMore: true,
              total: 7,
            };
      },
    );
    renderChat("/chat?axis=machine");
    await screen.findByText("重构登录页");

    fireEvent.click(screen.getByTestId("filter-chip-running"));

    expect(await screen.findByText("后页运行中 0")).toBeTruthy();
    expect(screen.queryByText("后页运行中 5")).toBeNull();
    const trigger = screen.getByText("View all 6 sessions");
    expect(screen.queryByText("View all 7 sessions")).toBeNull();

    fireEvent.click(trigger);
    expect(await screen.findByText("后页运行中 5")).toBeTruthy();
    expect(
      fakeClient.request.mock.calls.some(
        ([, params]) => (params as { cursor?: string }).cursor === "later",
      ),
    ).toBe(true);
  });

  it("机器筛选遇到不前进的游标会转为不可达，不把部分结果冒充完整结果", async () => {
    const laterRunning = {
      ...summary,
      conversationId: "299",
      title: "重复游标页里的命中",
      lifecycleState: "running",
    };
    stubApi({ mirror: [], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(
      async (_method: unknown, params: unknown) => {
        const cursor = (params as { cursor?: string })?.cursor ?? "";
        return cursor === "same"
          ? {
              sessions: [laterRunning],
              cursor: "same",
              hasMore: true,
              total: 2,
            }
          : {
              sessions: [summary],
              cursor: "same",
              hasMore: true,
              total: 2,
            };
      },
    );
    renderChat("/chat?axis=machine");
    await screen.findByText("重构登录页");

    fireEvent.click(screen.getByTestId("filter-chip-running"));

    await waitFor(() =>
      expect(screen.getByTestId("group-state-device-1").textContent).toBe(
        "Unreachable",
      ),
    );
    expect(screen.queryByText("重复游标页里的命中")).toBeNull();
    const repeated = fakeClient.request.mock.calls.filter(
      ([, params]) => (params as { cursor?: string }).cursor === "same",
    );
    expect(repeated).toHaveLength(1);
  });

  it("机器筛选的旧翻页结果不会盖掉新的筛选范围", async () => {
    const staleRunning = {
      ...summary,
      conversationId: "399",
      title: "迟到的运行中",
      lifecycleState: "running",
    };
    let resolveStale!: (page: {
      sessions: (typeof summary)[];
      cursor: string;
      hasMore: boolean;
      total: number;
    }) => void;
    const stalePage = new Promise<{
      sessions: (typeof summary)[];
      cursor: string;
      hasMore: boolean;
      total: number;
    }>((resolve) => {
      resolveStale = resolve;
    });
    let firstPageRequests = 0;
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(
      async (_method: unknown, params: unknown) => {
        const cursor = (params as { cursor?: string })?.cursor ?? "";
        if (cursor === "slow") return stalePage;
        firstPageRequests += 1;
        return firstPageRequests === 2
          ? {
              sessions: [summary],
              cursor: "slow",
              hasMore: true,
              total: 2,
            }
          : {
              sessions: [summary],
              cursor: "",
              hasMore: false,
              total: 1,
            };
      },
    );
    renderChat("/chat?axis=machine");
    await screen.findByText("重构登录页");

    fireEvent.click(screen.getByTestId("filter-chip-running"));
    await waitFor(() =>
      expect(
        fakeClient.request.mock.calls.some(
          ([, params]) => (params as { cursor?: string }).cursor === "slow",
        ),
      ).toBe(true),
    );
    fireEvent.click(screen.getByTestId("filter-chip-unread"));
    expect(await screen.findByText("重构登录页")).toBeTruthy();

    await act(async () => {
      resolveStale({
        sessions: [staleRunning],
        cursor: "",
        hasMore: false,
        total: 2,
      });
    });
    await waitFor(() => expect(screen.queryByText("迟到的运行中")).toBeNull());
    expect(screen.getByText("重构登录页")).toBeTruthy();
  });

  // 筛选认 daemon 的实时生命周期；镜像只提供 saved、last_read_at 与项目归属。
  it("镜像还写 idle、daemon 已 running：仍列为运行中且保持已保存", async () => {
    stubApi({
      mirror: [mirrored({ lifecycle_state: "idle" })],
      devices: [agentred],
    });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockResolvedValue({
      sessions: [{ ...summary, lifecycleState: "running" }],
    });
    renderChat("/chat?axis=machine");
    await screen.findByText("重构登录页");

    fireEvent.click(screen.getByTestId("filter-chip-running"));

    expect(await screen.findByText("重构登录页")).toBeTruthy();
    expect(screen.queryByTestId("row-save-42")).toBeNull();
    expect(lastIndexRequest().get("filter")).toBeNull();
  });

  it("镜像还写 running、daemon 已 idle：不再留在运行中筛选", async () => {
    stubApi({
      mirror: [mirrored({ lifecycle_state: "running" })],
      devices: [agentred],
    });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockResolvedValue({ sessions: [summary] });
    renderChat("/chat?axis=machine");
    await screen.findByText("重构登录页");

    fireEvent.click(screen.getByTestId("filter-chip-running"));

    await waitFor(() => expect(screen.queryByText("重构登录页")).toBeNull());
  });

  it("机器重新列出时手上已有行的组留着旧行变淡，答完一次换上，不先宣告筛选为空", async () => {
    let release!: (value: unknown) => void;
    const pending = new Promise((resolve) => {
      release = resolve;
    });
    let requests = 0;
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(() => {
      requests += 1;
      return requests === 1
        ? Promise.resolve({
            sessions: [{ ...summary, lifecycleState: "running" }],
          })
        : pending;
    });
    renderChat("/chat?axis=machine");
    await screen.findByText("重构登录页");

    fireEvent.click(screen.getByTestId("filter-chip-running"));

    const group = await screen.findByTestId("group-device-1");
    await waitFor(() => expect(group.getAttribute("aria-busy")).toBe("true"));
    // 旧行原位留着、变淡、不出骨架，也没有「筛选为空」。
    expect(screen.getByText("重构登录页")).toBeTruthy();
    expect(group.className).toContain("opacity-55");
    expect(
      group.querySelector('[data-slot="session-row-skeleton"]'),
    ).toBeNull();
    expect(group.textContent).not.toContain("No sessions match this filter");

    await act(async () => {
      release({ sessions: [] });
    });

    await waitFor(() => expect(screen.queryByText("重构登录页")).toBeNull());
    expect(screen.getByTestId("group-device-1").getAttribute("aria-busy")).toBe(
      null,
    );
    expect(screen.getByTestId("group-device-1").className).not.toContain(
      "opacity-55",
    );
  });

  it("机器还一份清单都没交出时，它的组显示连接中骨架而不变淡", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(() => new Promise(() => {}));
    renderChat("/chat?axis=machine");

    const group = await screen.findByTestId("group-device-1");
    await waitFor(() =>
      expect(
        group.querySelector('[data-slot="session-row-skeleton"]'),
      ).not.toBeNull(),
    );
    expect(group.getAttribute("aria-busy")).toBe("true");
    expect(group.className).not.toContain("opacity-55");
  });

  // 「未读」在这一档有一条额外的判据：还没保存进账号的那些不算未读——它们压根
  // 不在你的账号里，「读没读过」无从谈起。机器上有、账号里没有的正是这一档的主角。
  it("机器那一档的「未读」不收还没保存进账号的那些", async () => {
    const onMachineOnly = {
      ...summary,
      conversationId: "78",
      title: "机器上才有的",
      updatedAt: 1754800000000,
    };
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(async () => ({
      sessions: [summary, onMachineOnly],
    }));
    renderChat("/chat?axis=machine");
    await screen.findByText("机器上才有的");

    fireEvent.click(screen.getByTestId("filter-chip-unread"));

    await waitFor(() => expect(screen.queryByText("机器上才有的")).toBeNull());
    // 账号里那条从没打开过（last_read_at 缺省 0），所以它是未读的。
    expect(screen.getByText("重构登录页")).toBeTruthy();
  });

  it("daemon 已报告活动时间时不让更晚的镜像时间制造未读", async () => {
    stubApi({
      mirror: [mirrored({ last_message_at: 200, last_read_at: 150 })],
      devices: [agentred],
    });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockResolvedValue({
      sessions: [{ ...summary, lastMessageAt: 100 }],
    });
    renderChat("/chat?axis=machine");
    await screen.findByText("重构登录页");

    fireEvent.click(screen.getByTestId("filter-chip-unread"));

    await waitFor(() => expect(screen.queryByText("重构登录页")).toBeNull());
  });

  // 已读那一半：账号里那条如果读过了（last_read_at 晚于最后活动），这一档也不该收。
  it("机器那一档的「未读」认账号里的 last_read_at，不是「有就算未读」", async () => {
    stubApi({
      mirror: [mirrored({ last_message_at: 1000, last_read_at: 2000 })],
      devices: [agentred],
    });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(async () => ({
      sessions: [summary],
    }));
    renderChat("/chat?axis=machine");
    await screen.findByText("重构登录页");

    fireEvent.click(screen.getByTestId("filter-chip-unread"));

    await waitFor(() => expect(screen.queryByText("重构登录页")).toBeNull());
  });

  it("机器上会话多时也先只列几条,其余走「查看全部 N」——N 是它上报的总数", async () => {
    const many = Array.from({ length: 8 }, (_, i) => ({
      ...summary,
      conversationId: String(100 + i),
      title: `机器上第 ${i} 条`,
    }));
    stubApi({ mirror: [], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(async () => ({
      sessions: many,
    }));
    renderChat("/chat?axis=machine");

    expect(await screen.findByText("机器上第 0 条")).toBeTruthy();
    // 先只列几条：第 6 条之后的还在「查看全部」后面。
    expect(screen.queryByText("机器上第 7 条")).toBeNull();

    await composerFocused();
    fireEvent.click(await screen.findByText("View all 8 sessions"));

    expect(await screen.findByText("机器上第 7 条")).toBeTruthy();
  });

  // 机器轴此前整份取:session.list 不带 limit,那台机器上有多少条就过线多少条,
  // 「查看全部」再把它们一次性画出来 —— 几千条时页面就卡在那儿。页因此下推给机器。
  it("机器轴按页问机器要清单,不再一次要整份", async () => {
    stubMachineScope();
    renderChat("/chat?axis=machine");

    await screen.findByText("临时跑一下 benchmark");
    const [, params] = fakeClient.request.mock.calls[0] as [unknown, unknown];
    expect((params as { limit?: number }).limit).toBeGreaterThan(0);
  });

  it("「查看全部 N」按机器给的游标续取下一页,而不是一次画完全部", async () => {
    const page = (from: number, to: number) =>
      Array.from({ length: to - from }, (_, i) => ({
        ...summary,
        conversationId: String(100 + from + i),
        title: `机器上第 ${from + i} 条`,
      }));
    stubApi({ mirror: [], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(
      async (_method: unknown, params: unknown) => {
        const cursor = (params as { cursor?: string })?.cursor ?? "";
        return cursor === "5"
          ? { sessions: page(5, 8), cursor: "", hasMore: false, total: 8 }
          : { sessions: page(0, 5), cursor: "5", hasMore: true, total: 8 };
      },
    );
    renderChat("/chat?axis=machine");

    // 组头写的是机器上报的总数,不是这一页有几条。
    await composerFocused();
    fireEvent.click(await screen.findByText("View all 8 sessions"));

    // 弹层先摆已经在手的那一页,第 7 条要等游标那一次才来。
    // (真实浏览器里滚到底由 IntersectionObserver 自动续取;jsdom 没有它,按钮同源。)
    expect(await screen.findByText("机器上第 4 条")).toBeTruthy();
    expect(screen.queryByText("机器上第 7 条")).toBeNull();

    const overflow = await screen.findByTestId("session-group-overflow-list");
    const content = overflow.parentElement;
    expect(content).not.toBeNull();
    fireEvent.click(
      within(content as HTMLElement).getByRole("button", {
        name: "Load more",
      }),
    );

    expect(await screen.findByText("机器上第 7 条")).toBeTruthy();
    const cursors = fakeClient.request.mock.calls.map(
      ([, params]) => (params as { cursor?: string })?.cursor ?? "",
    );
    expect(cursors).toContain("5");
  });

  it("新搜索的 daemon 先返回而镜像仍在途时，不用上一范围镜像发布机器行", async () => {
    const pendingMirror = new Promise<never>(() => {});
    let holdFreshMirror = false;
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 0 };
        if (isAccountTotalProbe(params)) return { total: 1 };
        if (holdFreshMirror) return pendingMirror;
        return {
          total: 1,
          groups: [
            {
              scope: "machine:fp-1",
              total: 1,
              items: [mirrored({ title: "旧范围镜像" })],
            },
          ],
        };
      },
    });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(
      async (_method: unknown, params: unknown) =>
        (params as { keyword?: string }).keyword === "fresh"
          ? { sessions: [{ ...summary, title: "新范围机器行" }] }
          : { sessions: [{ ...summary, title: "旧范围机器行" }] },
    );
    renderChat("/chat?axis=machine");
    await screen.findByText("旧范围机器行");
    holdFreshMirror = true;

    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search conversations" }),
      {
        target: { value: "fresh" },
      },
    );
    await waitFor(() =>
      expect(fakeClient.request).toHaveBeenCalledWith(
        rpcMethods.sessionList,
        expect.objectContaining({ keyword: "fresh" }),
      ),
    );

    const group = screen.getByTestId("group-device-1");
    expect(
      group.querySelector('[data-slot="session-row-skeleton"]'),
    ).toBeTruthy();
    expect(screen.queryByText("旧范围机器行")).toBeNull();
    expect(screen.queryByText("新范围机器行")).toBeNull();
  });

  it("普通机器 overflow 遇到不前进的游标时保留已列行并给出重试", async () => {
    const head = Array.from({ length: 5 }, (_, index) => ({
      ...summary,
      conversationId: `head-${index}`,
      title: `首页 ${index}`,
    }));
    stubApi({ mirror: [], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockResolvedValue({
      sessions: head,
      cursor: "same",
      hasMore: true,
      total: 8,
    });
    renderChat("/chat?axis=machine");

    await composerFocused();
    fireEvent.click(await screen.findByText("View all 8 sessions"));
    const overflow = await screen.findByTestId("session-group-overflow-list");
    fireEvent.click(
      within(overflow.parentElement as HTMLElement).getByRole("button", {
        name: "Load more",
      }),
    );

    expect(
      await within(overflow.parentElement as HTMLElement).findByRole("button", {
        name: "Retry",
      }),
    ).toBeTruthy();
    expect(within(overflow).getByText("首页 0")).toBeTruthy();
  });

  it("普通机器 overflow 遇到多步游标环时保留已列行并给出重试", async () => {
    const page = (id: string, title: string) => ({
      ...summary,
      conversationId: id,
      title,
    });
    stubApi({ mirror: [], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(
      async (_method: unknown, params: unknown) => {
        const cursor = (params as { cursor?: string }).cursor;
        if (cursor === "c1") {
          return {
            sessions: [page("page-2", "第二页")],
            cursor: "c2",
            hasMore: true,
            total: 7,
          };
        }
        if (cursor === "c2") {
          return {
            sessions: [page("page-3", "循环页")],
            cursor: "c1",
            hasMore: true,
            total: 7,
          };
        }
        return {
          sessions: Array.from({ length: 5 }, (_, index) =>
            page(`head-${index}`, `首页 ${index}`),
          ),
          cursor: "c1",
          hasMore: true,
          total: 7,
        };
      },
    );
    renderChat("/chat?axis=machine");

    await composerFocused();
    fireEvent.click(await screen.findByText("View all 7 sessions"));
    const overflow = await screen.findByTestId("session-group-overflow-list");
    const dialog = overflow.parentElement as HTMLElement;
    fireEvent.click(within(dialog).getByRole("button", { name: "Load more" }));
    expect(await within(overflow).findByText("第二页")).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Load more" }));

    expect(
      await within(dialog).findByRole("button", { name: "Retry" }),
    ).toBeTruthy();
    expect(within(overflow).getByText("第二页")).toBeTruthy();
    expect(within(overflow).queryByText("循环页")).toBeNull();
  });

  /**
   * 这一档的镜像行不再渲染，只用来标「已保存」与补项目归属（决策 8）：每组默认
   * 只回 5 条的话，一台机器上保存过第 6 条起就会被标成「还没保存」。
   */
  it("机器轴那一次镜像请求把每组条数提到服务端上限", async () => {
    stubMachineScope();
    renderChat("/chat?axis=machine");

    await screen.findByText("临时跑一下 benchmark");
    expect(lastIndexRequest().get("per_group")).toBe("50");
  });

  it("机器未读筛选会翻完账号镜像，超过每组 50 条的已保存会话仍不显示保存", async () => {
    const firstPage = Array.from({ length: 50 }, (_, index) =>
      mirrored({
        conversation_id: `saved-${index}`,
        title: `前页已保存 ${index}`,
        last_message_at: 2000 + index,
      }),
    );
    const tail = mirrored({
      conversation_id: "saved-tail",
      title: "第 51 条已保存未读",
      last_message_at: 3000,
    });
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 51 };
        if (isAccountTotalProbe(params)) return { total: 51 };
        if (params.get("scope") === "machine:fp-1") {
          return { total: 51, items: [tail], has_more: false };
        }
        return {
          total: 51,
          groups: [
            {
              scope: "machine:fp-1",
              total: 51,
              items: firstPage,
              cursor: "after-50",
              has_more: true,
            },
          ],
        };
      },
    });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockResolvedValue({
      sessions: [
        {
          ...summary,
          conversationId: "saved-tail",
          title: "第 51 条已保存未读",
          lastMessageAt: 3000,
        },
      ],
    });
    renderChat("/chat?axis=machine");

    await screen.findByText("第 51 条已保存未读");
    fireEvent.click(screen.getByTestId("filter-chip-unread"));

    expect(await screen.findByText("第 51 条已保存未读")).toBeTruthy();
    await waitFor(() =>
      expect(screen.queryByTestId("row-save-saved-tail")).toBeNull(),
    );
    expect(
      indexRequests.some(
        (params) =>
          params.get("scope") === "machine:fp-1" &&
          params.get("cursor") === "after-50" &&
          params.get("filter") === null,
      ),
    ).toBe(true);
  });

  it("机器默认筛选翻到后页时，第 51 条账号镜像仍保持已保存", async () => {
    const mirrorHead = Array.from({ length: 50 }, (_, index) =>
      mirrored({
        conversation_id: `saved-${index}`,
        title: `前页已保存 ${index}`,
      }),
    );
    const tail = mirrored({
      conversation_id: "saved-tail",
      title: "后页已保存",
      last_message_at: 1000,
    });
    const daemonHead = Array.from({ length: 20 }, (_, index) => ({
      ...summary,
      conversationId: `daemon-${index}`,
      title: `机器首页 ${index}`,
    }));
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 51 };
        if (isAccountTotalProbe(params)) return { total: 51 };
        if (params.get("scope") === "machine:fp-1") {
          return { total: 51, items: [tail], has_more: false };
        }
        return {
          total: 51,
          groups: [
            {
              scope: "machine:fp-1",
              total: 51,
              items: mirrorHead,
              cursor: "after-50",
              has_more: true,
            },
          ],
        };
      },
    });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(
      async (_method: unknown, params: unknown) =>
        (params as { cursor?: string }).cursor === "daemon-next"
          ? {
              sessions: [
                {
                  ...summary,
                  conversationId: "saved-tail",
                  title: "后页已保存",
                },
              ],
            }
          : {
              sessions: daemonHead,
              cursor: "daemon-next",
              hasMore: true,
              total: 21,
            },
    );
    renderChat("/chat?axis=machine");

    await composerFocused();
    fireEvent.click(await screen.findByText("View all 21 sessions"));
    const overflow = await screen.findByTestId("session-group-overflow-list");
    fireEvent.click(
      within(overflow.parentElement as HTMLElement).getByRole("button", {
        name: "Load more",
      }),
    );

    expect(await screen.findByText("后页已保存")).toBeTruthy();
    expect(screen.queryByTestId("row-save-saved-tail")).toBeNull();
  });

  it("机器在线、清单还没回来:组头标「连接中」,不先编一句「还没有对话」", async () => {
    stubApi({ mirror: [], devices: [agentred] });
    const pending = {
      request: vi.fn(() => new Promise(() => {})),
      attach: vi.fn(async () => ({})),
      catchUp: vi.fn(async () => {}),
      close: vi.fn(),
    };
    mockUseRelay.mockReturnValue({
      ...connectedRelay(),
      client: pending as never,
    });
    renderChat("/chat?axis=machine");

    expect(await screen.findByTestId("group-state-device-1")).toBeTruthy();
    expect(screen.queryByText("No sessions")).toBeNull();
  });

  /**
   * 机器选择器下线了（决策 5），但**范围**没有：`?machine=<设备标识>` 把这一轴收
   * 到一台上，`/devices/:deviceId/sessions`（「查看这台机器的对话」）重定向过来
   * 时带的就是它。收范围的是地址，不是页面里的一个控件——选择器仍然不存在。
   */
  it("地址上带着 ?machine= 就只列那一台机器", async () => {
    stubApi({ mirror: [], devices: [agentred, desktop] });
    relayByMachine({
      "fp-1": [{ ...summary, conversationId: "61", title: "小主机上跑着的" }],
      "fp-desktop": [
        {
          ...summary,
          conversationId: "62",
          peerFingerprint: "fp-desktop",
          title: "MacBook 上跑着的",
        },
      ],
    });
    renderChat("/chat?axis=machine&machine=1");

    expect(await screen.findByText("小主机上跑着的")).toBeTruthy();
    expect(screen.queryByText("MacBook 上跑着的")).toBeNull();
    expect(screen.queryByTestId("group-device-3")).toBeNull();
    expect(screen.queryByTestId("machine-picker")).toBeNull();
  });

  /** 范围之外的东西不算范围：认不出的 `?machine=` 退回「每台各一组」。 */
  it("?machine= 不是设备标识时当没带：仍是每台在线机器各一组", async () => {
    stubApi({ mirror: [], devices: [agentred, desktop] });
    relayByMachine({
      "fp-1": [{ ...summary, conversationId: "61", title: "小主机上跑着的" }],
      "fp-desktop": [
        {
          ...summary,
          conversationId: "62",
          peerFingerprint: "fp-desktop",
          title: "MacBook 上跑着的",
        },
      ],
    });
    renderChat("/chat?axis=machine&machine=fp-1");

    expect(await screen.findByText("小主机上跑着的")).toBeTruthy();
    expect(screen.getByText("MacBook 上跑着的")).toBeTruthy();
  });

  /**
   * 同一条对话会被**两台**机器同时报上来：daemon 按账号可见性列出别的对端发起的
   * 会话（`session.list` 的 accountWide 分支），并在那些条目上标出 origin 指纹，
   * 而发起的那台机器自己也照样报它。两行于是同属一条对话、分列两个组。
   *
   * 索引里的行键必须仍然一行一个：↑↓ 用 `findIndex(key)` 找光标、用
   * `[data-nav-target=key]` 送真焦点，两行同键的话两个都落在第一份上——光标卡在
   * 第一台机器那一行，↓ 再也走不到它下面的任何一行。
   */
  it("同一条对话被两台机器同时报上来:两行各是一行,↓ 走得过去", async () => {
    stubApi({ mirror: [], devices: [agentred, desktop] });
    relayByMachine({
      // 发起端是 MacBook，它自己报的那条不带 origin（「省略 = 调用方自己的对端」）。
      "fp-desktop": [
        {
          ...summary,
          conversationId: "88",
          peerFingerprint: "fp-desktop",
          title: "两台都在报的",
        },
      ],
      // 跑在小主机上，因此小主机也报它，并如实标出发起端。
      "fp-1": [
        {
          ...summary,
          conversationId: "88",
          title: "两台都在报的",
          peerFingerprint: "fp-desktop",
        },
      ],
    });
    renderChat("/chat?axis=machine");

    await waitFor(() =>
      expect(screen.getAllByText("两台都在报的").length).toBe(2),
    );
    const nav = screen.getByTestId("session-index-nav");
    fireEvent.keyDown(nav, { key: "ArrowDown" });
    const first = document.activeElement;
    expect(first?.textContent).toContain("两台都在报的");

    fireEvent.keyDown(nav, { key: "ArrowDown" });
    expect(document.activeElement).not.toBe(first);
  });

  /**
   * 一台机器交出的清单只在**这条连接**上成立。离开这个轴时连接就关了（解析器
   * 卸载），再回来是一次新的连接：它开口之前这一组答不出「上面有什么」。
   *
   * 把上一次的那份留着顶，屏幕上就是一份没有任何东西为它背书的清单——期间那台
   * 机器上跑完的、新开的、被删掉的都不算数，而组头还说着「已连上」。
   */
  it("离开机器轴再回来:重新问过之前不拿上一次的清单顶着", async () => {
    stubApi({ mirror: [], devices: [agentred] });
    let asked = 0;
    mockUseRelay.mockReturnValue({
      ...connectedRelay(),
      client: {
        request: vi.fn((method: unknown) => {
          if (method !== rpcMethods.sessionList) {
            throw new Error("unexpected method: " + method);
          }
          asked += 1;
          // 回来那一次故意不答：这时组里该是「连接中」，不是上一次那份。
          return asked === 1
            ? Promise.resolve({
                sessions: [{ ...summary, title: "上一次问到的" }],
              })
            : new Promise(() => {});
        }),
        attach: vi.fn(async () => ({})),
        catchUp: vi.fn(async () => {}),
        close: vi.fn(),
      } as never,
    });
    renderChat("/chat?axis=machine");
    await screen.findByText("上一次问到的");

    fireEvent.pointerDown(screen.getByTestId("axis-picker"), { button: 0 });
    fireEvent.click(screen.getByTestId("axis-option-project"));
    await waitFor(() => expect(screen.queryByText("上一次问到的")).toBeNull());
    fireEvent.pointerDown(screen.getByTestId("axis-picker"), { button: 0 });
    fireEvent.click(screen.getByTestId("axis-option-machine"));

    await waitFor(() => expect(asked).toBe(2));
    expect(screen.getByTestId("group-state-device-1").textContent).toBe(
      "Connecting",
    );
    expect(screen.queryByText("上一次问到的")).toBeNull();
  });
});

/**
 * 隐私与承诺的变更：「保存」这个动作同时是同意的表达，因此这个账号**第一次**保存
 * 时要把「内容会存在 server 上」说清楚，而不是藏在一个图标里。
 */
describe("对话页:第一次保存时的说明", () => {
  const stranger = {
    ...summary,
    conversationId: "77",
    title: "临时跑一下 benchmark",
  };

  function stubFirstSave(mirror: unknown[], sessions: unknown[] = [stranger]) {
    stubApi({ mirror, devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(async () => ({
      sessions,
    }));
    const base = mockedApi.getMockImplementation()!;
    const posted: unknown[] = [];
    mockedApi.mockImplementation(async (path, init) => {
      if (path === "/v1/saved-sessions" && init?.method === "POST") {
        posted.push(JSON.parse(String(init.body)));
        return {};
      }
      return base(path, init);
    });
    return posted;
  }

  it("账号里一条都还没保存过时:先弹说明,说清内容会存在服务器上,确认之后才真的保存", async () => {
    const posted = stubFirstSave([]);
    renderChat("/chat?axis=machine");

    await screen.findByText("临时跑一下 benchmark");
    fireEvent.click(screen.getByTestId("row-save-77"));

    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByRole("heading", {
        name: "Save this conversation to your account?",
      }),
    ).toBeTruthy();
    expect(dialog.textContent).toContain("stored on Agentre's server");
    // 说明弹出来的那一刻还没有写任何东西。
    expect(posted).toEqual([]);

    fireEvent.click(screen.getByTestId("first-save-confirm"));
    await waitFor(() =>
      expect(posted).toEqual([
        {
          device_fingerprint: "fp-1",
          peer_fingerprint: "fp-1",
          conversation_id: "77",
        },
      ]),
    );
  });

  it("说明里取消 = 什么都不保存", async () => {
    const posted = stubFirstSave([]);
    renderChat("/chat?axis=machine");

    await screen.findByText("临时跑一下 benchmark");
    fireEvent.click(screen.getByTestId("row-save-77"));
    await screen.findByRole("dialog");
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(posted).toEqual([]);
  });

  // 「第一次」的判据是账号里保存过几条，那个数在保存成功的那一刻就变了。不跟着动的
  // 话，同一次访问里每按一次「保存」都要再看一遍同意说明——第二条起它说的已经不是
  // 事实了（账号里明明已经有一条）。
  it("第一条存进去之后就不再是第一次:第二条直接保存,不再弹说明", async () => {
    const another = {
      ...stranger,
      conversationId: "78",
      title: "再来一条没保存的",
    };
    const posted = stubFirstSave([], [stranger, another]);
    renderChat("/chat?axis=machine");

    await screen.findByText("临时跑一下 benchmark");
    fireEvent.click(screen.getByTestId("row-save-77"));
    fireEvent.click(await screen.findByTestId("first-save-confirm"));
    await waitFor(() => expect(posted).toHaveLength(1));

    fireEvent.click(screen.getByTestId("row-save-78"));
    await waitFor(() => expect(posted).toHaveLength(2));
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("账号里已经有保存过的对话时不再弹（说过一次就够了）", async () => {
    const posted = stubFirstSave([mirrored()]);
    renderChat("/chat?axis=machine");

    await screen.findByText("临时跑一下 benchmark");
    fireEvent.click(screen.getByTestId("row-save-77"));

    await waitFor(() =>
      expect(posted).toEqual([
        {
          device_fingerprint: "fp-1",
          peer_fingerprint: "fp-1",
          conversation_id: "77",
        },
      ]),
    );
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});

/**
 * 删除（决策 6 / 16）：行的右键菜单 → 一次确认 → 两边一起清。确认文案按执行机
 * 在线与否分两套；执行端是桌面端时说明被删掉的是那台电脑上这条对话本身。
 */
function stubDelete(over: Partial<{ mirror: unknown[]; devices: unknown[] }>) {
  stubApi({
    mirror: over.mirror ?? [mirrored()],
    devices: over.devices ?? [agentred],
  });
  const base = mockedApi.getMockImplementation()!;
  const posted: unknown[] = [];
  mockedApi.mockImplementation(async (path, init) => {
    if (path === "/v1/saved-sessions/delete" && init?.method === "POST") {
      posted.push(JSON.parse(String(init.body)));
      return { machine_status: "deleted" };
    }
    return base(path, init);
  });
  return posted;
}

describe("对话页:删除一条对话", () => {
  // 同名设备（规格 2026-11-30）：确认里点名的那台机器用账号名（备注名优先）。
  it("设备起过备注名:确认里说的是账号名,不是自报的主机名", async () => {
    stubDelete({
      devices: [{ ...agentred, display_name: "办公室的 Mac" }],
    });
    renderChat();

    await screen.findByText("重构登录页");
    fireEvent.contextMenu(screen.getByText("重构登录页"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));

    const body =
      (await screen.findByTestId("delete-session-body")).textContent ?? "";
    expect(body).toContain("办公室的 Mac");
    expect(body).not.toContain("书房小主机");
  });

  it("机器在线:右键 → 确认里说清两边一起清 → 真的删,行随即消失", async () => {
    const posted = stubDelete({});
    renderChat();

    await screen.findByText("重构登录页");
    fireEvent.contextMenu(screen.getByText("重构登录页"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));

    const body =
      (await screen.findByTestId("delete-session-body")).textContent ?? "";
    expect(body).toContain("书房小主机");
    expect(body).toContain("also deleted from");
    // 确认之前一个字都没写出去。
    expect(posted).toEqual([]);

    fireEvent.click(screen.getByTestId("delete-session-confirm"));
    await waitFor(() =>
      // 只要身份：承载它的机器与发起端都由服务端自己查出来（决策 1）。
      expect(posted).toEqual([{ conversation_id: "42" }]),
    );
    await waitFor(() => expect(screen.queryByText("重构登录页")).toBeNull());
  });

  it("删光之后回到「你还没有对话」，导航始终不带计数", async () => {
    stubDelete({});
    renderChat();

    await screen.findByText("重构登录页");
    expect(screen.getByRole("link", { name: "Chat" }).textContent).toBe("Chat");

    fireEvent.contextMenu(screen.getByText("重构登录页"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));
    fireEvent.click(await screen.findByTestId("delete-session-confirm"));

    await waitFor(() => expect(screen.queryByText("重构登录页")).toBeNull());
    expect(screen.getByRole("link", { name: /Chat/ }).textContent).toBe("Chat");
    expect(await waitForSlot("session-index-empty")).toBeTruthy();
    expect(screen.getByTestId("draft-session")).toBeTruthy();
  });

  it("机器离线:确认里说的是「账号里当场删掉,那台机器下次上线时补删」", async () => {
    stubDelete({
      mirror: [mirrored({ peer_fingerprint: "fp-2", conversation_id: "7" })],
      devices: [offlineMachine],
    });
    renderChat();

    await screen.findByText("重构登录页");
    fireEvent.contextMenu(screen.getByText("重构登录页"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));

    const body =
      (await screen.findByTestId("delete-session-body")).textContent ?? "";
    expect(body).toContain("公司 Mac mini");
    expect(body).toContain("is offline");
    expect(body).toContain("next time it comes online");
  });

  it("执行端是桌面端:确认里说明被删掉的是那台电脑上这条对话本身（决策 16）", async () => {
    stubDelete({
      mirror: [mirrored({ peer_fingerprint: "fp-desktop" })],
      devices: [desktop],
    });
    renderChat();

    await screen.findByText("重构登录页");
    fireEvent.contextMenu(screen.getByText("重构登录页"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));

    const body =
      (await screen.findByTestId("delete-session-body")).textContent ?? "";
    expect(body).toContain("工作 MacBook");
    expect(body).toContain("the conversation itself on that computer");
  });

  /**
   * 弱网规格 2026-11-20 决策 6 的缓存不能把删掉的那条带回来：它按范围存着上一次的
   * 结果，删掉之后切到另一个看过的范围，那份缓存里还有它。
   */
  it("删掉一条之后切到看过的另一个筛选：那份缓存里的它不再闪回来", async () => {
    let deleted = false;
    let holdRunning = false;
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 0 };
        if (isAccountTotalProbe(params)) return { total: deleted ? 1 : 2 };
        const doomed = mirrored({ conversation_id: "42", title: "要删的" });
        const kept = mirrored({ conversation_id: "43", title: "留着的" });
        if (params.get("filter") === "running") {
          if (holdRunning) return new Promise(() => {});
          const items = deleted ? [] : [doomed];
          return {
            total: items.length,
            groups: [{ scope: "time", total: items.length, items }],
          };
        }
        const items = deleted ? [kept] : [doomed, kept];
        return {
          total: items.length,
          groups: [{ scope: "time", total: items.length, items }],
        };
      },
    });
    const base = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, init) => {
      if (path === "/v1/saved-sessions/delete") {
        deleted = true;
        return { machine_status: "deleted" };
      }
      return base(path, init);
    });
    renderChat("/chat?axis=time");
    await screen.findByText("留着的");
    fireEvent.click(screen.getByTestId("filter-chip-running"));
    await waitFor(() => expect(screen.queryByText("留着的")).toBeNull());
    fireEvent.click(screen.getByTestId("filter-chip-all"));
    await screen.findByText("留着的");

    fireEvent.contextMenu(screen.getByText("要删的"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));
    fireEvent.click(await screen.findByTestId("delete-session-confirm"));
    await waitFor(() => expect(screen.queryByText("要删的")).toBeNull());
    // 服务端随后发来的镜像变更：重取落地，乐观的「删掉」那一层随之撤掉。
    await act(async () => {
      deliver(accountChannel.AccountChannelMirrorChanged);
    });
    await waitFor(() =>
      expect(
        indexRequests.filter((p) => !p.has("filter") && !p.has("per_group"))
          .length,
      ).toBe(3),
    );

    holdRunning = true;
    fireEvent.click(screen.getByTestId("filter-chip-running"));
    expect(screen.queryByText("要删的")).toBeNull();
  });

  it("删除没成功时不装作它没了:行还在,确认层留在原地", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    const base = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, init) => {
      if (path === "/v1/saved-sessions/delete") throw new Error("boom");
      return base(path, init);
    });
    renderChat();

    await screen.findByText("重构登录页");
    fireEvent.contextMenu(screen.getByText("重构登录页"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));
    fireEvent.click(await screen.findByTestId("delete-session-confirm"));

    await waitFor(() =>
      expect(
        (screen.getByTestId("delete-session-confirm") as HTMLButtonElement)
          .disabled,
      ).toBe(false),
    );
    expect(screen.getByText("重构登录页")).toBeTruthy();
    expect(screen.getByTestId("delete-session-body")).toBeTruthy();
  });

  it("取消确认 = 什么都不删,行还在", async () => {
    const posted = stubDelete({});
    renderChat();

    await screen.findByText("重构登录页");
    fireEvent.contextMenu(screen.getByText("重构登录页"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));
    await screen.findByTestId("delete-session-body");
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

    await waitFor(() =>
      expect(screen.queryByTestId("delete-session-body")).toBeNull(),
    );
    expect(posted).toEqual([]);
    expect(screen.getByText("重构登录页")).toBeTruthy();
  });
});

/**
 * 索引分页（规格 2026-08-19）：行、计数、搜索与筛选全部由服务端按当前轴给出。
 * 这一组守的是「浏览器不再自己在整份行上算」——那正是分页之后会悄悄变成半个谎的
 * 三件事。
 */
describe("索引按轴分页", () => {
  it("首屏按当前轴要组骨架，行来自 groups", async () => {
    stubApi({ devices: [agentred], mirror: [mirrored()] });
    renderChat("/chat?axis=agent");

    await screen.findByText("重构登录页");
    expect(lastIndexRequest().get("axis")).toBe("agent");
    expect(lastIndexRequest().get("scope")).toBeNull();
  });

  it("服务端 total 再大也不渲染到对话导航", async () => {
    stubApi({ devices: [agentred], mirror: [mirrored()], total: 137 });
    renderChat();

    await screen.findByText("重构登录页");
    expect(screen.getByRole("link", { name: "Chat" }).textContent).toBe("Chat");
  });

  it("筛选后的镜像远端变化时仍刷新账号总数，筛空时说得出这一档之外还有几条", async () => {
    let accountTotal = 0;
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 0 };
        if (params.get("filter") === "running") return { total: 0, groups: [] };
        return { total: accountTotal, groups: [] };
      },
    });
    renderChat();
    await waitForSlot("session-index-empty");

    fireEvent.click(screen.getByTestId("filter-chip-running"));
    await waitFor(() =>
      expect(lastIndexRequest().get("filter")).toBe("running"),
    );
    const list = screen.getByTestId("chat-list-col");
    await waitFor(() =>
      expect(
        within(list).queryByRole("button", { name: "View all sessions" }),
      ).toBeNull(),
    );

    accountTotal = 1;
    await act(async () => {
      deliver(accountChannel.AccountChannelMirrorChanged);
    });

    expect(
      await within(list).findByRole("button", { name: "View all sessions" }),
    ).toBeTruthy();
  });

  it("时间轴继续只用平铺加载更多：__all__ 真数超过首屏也不长出分组弹层入口", async () => {
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 0 };
        return {
          total: 9,
          groups: [
            {
              scope: "time",
              total: 9,
              cursor: "next",
              has_more: true,
              items: [mirrored()],
            },
          ],
        };
      },
    });
    renderChat("/chat?axis=time");

    await screen.findByText("重构登录页");
    expect(screen.queryByText("View all 9 sessions")).toBeNull();
    expect(screen.getByRole("button", { name: "Load more" })).toBeTruthy();
  });

  it("搜索走服务端且只按标题：请求带 q，本地不再过滤", async () => {
    stubApi({ devices: [agentred], mirror: [mirrored()] });
    renderChat();
    await screen.findByText("重构登录页");

    fireEvent.change(screen.getByRole("searchbox"), {
      target: { value: "登录" },
    });

    await waitFor(() => expect(lastIndexRequest().get("q")).toBe("登录"));
    // 换了搜索词就是换了一个集合，位置必须回到起点
    expect(lastIndexRequest().get("cursor")).toBeNull();
  });

  it("筛选 chip 走服务端：请求带 filter", async () => {
    stubApi({ devices: [agentred], mirror: [mirrored()] });
    renderChat();
    await screen.findByText("重构登录页");

    fireEvent.click(screen.getByTestId("filter-chip-running"));

    await waitFor(() =>
      expect(lastIndexRequest().get("filter")).toBe("running"),
    );
  });

  /**
   * 弱网规格 2026-11-20 决策 5：换范围时旧行留在原位、变淡，筛选条下一条细进度条、
   * 列表 aria-busy；新数据到了整体替换。骨架只留给第一次加载——此前这里整块换回
   * 骨架，弱网下每点一次筛选就闪一次。
   */
  it("非机器轴切换筛选时旧行留着变淡、仍可点开，新范围到了整体替换", async () => {
    let release!: (value: unknown) => void;
    const pending = new Promise((resolve) => {
      release = resolve;
    });
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 0 };
        if (isAccountTotalProbe(params)) return { total: 1 };
        if (params.get("filter") === "running") return pending;
        return {
          total: 1,
          groups: [
            { scope: "time", total: 1, items: [mirrored({ title: "旧范围" })] },
          ],
        };
      },
    });
    renderChat("/chat?axis=time");
    await screen.findByText("旧范围");
    expect(screen.queryByTestId("index-refresh-bar")).toBeNull();

    fireEvent.click(screen.getByTestId("filter-chip-running"));
    await waitFor(() =>
      expect(lastIndexRequest().get("filter")).toBe("running"),
    );

    const list = screen.getByTestId("chat-list-col");
    expect(within(list).getByText("旧范围")).toBeTruthy();
    expect(list.querySelector('[data-slot="session-row-skeleton"]')).toBeNull();
    const rows = within(list).getByTestId("session-index-rows");
    expect(rows.getAttribute("aria-busy")).toBe("true");
    expect(rows.className).toContain("opacity-55");
    expect(within(list).getByTestId("index-refresh-bar")).toBeTruthy();

    // 变淡不等于禁用：旧行照样点得开。
    fireEvent.click(within(list).getByRole("link", { name: /旧范围/ }));
    await waitFor(() => expect(currentLocation()).toMatch(/^\/chat\/42/));

    await act(async () => {
      release({
        total: 1,
        groups: [
          {
            scope: "time",
            total: 1,
            items: [mirrored({ conversation_id: "50", title: "新范围" })],
          },
        ],
      });
    });

    expect(await within(list).findByText("新范围")).toBeTruthy();
    expect(within(list).queryByText("旧范围")).toBeNull();
    expect(within(list).queryByTestId("index-refresh-bar")).toBeNull();
    expect(
      within(list).getByTestId("session-index-rows").getAttribute("aria-busy"),
    ).toBeNull();
  });

  /** 决策 6：本页看过的组合立即显示（不变淡），同时后台静默刷新，有变化再替换。 */
  it("切回本页看过的筛选：立即显示上次的结果、不变淡，静默刷新后替换", async () => {
    let release!: (value: unknown) => void;
    const pending = new Promise((resolve) => {
      release = resolve;
    });
    let allRounds = 0;
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 0 };
        if (isAccountTotalProbe(params)) return { total: 2 };
        if (params.get("filter") === "running") {
          return {
            total: 1,
            groups: [
              {
                scope: "time",
                total: 1,
                items: [mirrored({ conversation_id: "43", title: "跑着的" })],
              },
            ],
          };
        }
        allRounds += 1;
        if (allRounds > 1) return pending;
        return {
          total: 1,
          groups: [
            {
              scope: "time",
              total: 1,
              items: [mirrored({ title: "全部那份" })],
            },
          ],
        };
      },
    });
    renderChat("/chat?axis=time");
    await screen.findByText("全部那份");

    fireEvent.click(screen.getByTestId("filter-chip-running"));
    await screen.findByText("跑着的");

    fireEvent.click(screen.getByTestId("filter-chip-all"));

    const list = screen.getByTestId("chat-list-col");
    expect(within(list).getByText("全部那份")).toBeTruthy();
    expect(within(list).queryByText("跑着的")).toBeNull();
    expect(within(list).queryByTestId("index-refresh-bar")).toBeNull();
    expect(
      within(list).getByTestId("session-index-rows").getAttribute("aria-busy"),
    ).toBeNull();
    await waitFor(() => expect(allRounds).toBe(2));

    await act(async () => {
      release({
        total: 1,
        groups: [
          {
            scope: "time",
            total: 1,
            items: [mirrored({ conversation_id: "51", title: "全部刷新后" })],
          },
        ],
      });
    });
    expect(await within(list).findByText("全部刷新后")).toBeTruthy();
    expect(within(list).queryByText("全部那份")).toBeNull();
  });

  /**
   * 决策 4：刷新信号不作废在飞的那一轮列表请求——它回来照常落地；在飞期间又来的
   * 信号攒成**一次**补取，等它回来再发。此前每条信号都当场作废上一轮再重发，弱网下
   * 信号一秒一条，列表可能永远落不了地。
   */
  it("刷新信号不作废在飞的列表请求：它照常落地，之后只补取一次", async () => {
    let release!: (value: unknown) => void;
    const pending = new Promise((resolve) => {
      release = resolve;
    });
    let releaseFollowUp!: (value: unknown) => void;
    const followUp = new Promise((resolve) => {
      releaseFollowUp = resolve;
    });
    const page = (title: string) => ({
      total: 1,
      groups: [{ scope: "time", total: 1, items: [mirrored({ title })] }],
    });
    let rounds = 0;
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 0 };
        rounds += 1;
        if (rounds === 1) return page("第一版");
        if (rounds === 2) return pending;
        return followUp;
      },
    });
    renderChat("/chat?axis=time");
    await screen.findByText("第一版");

    await act(async () => {
      deliver(accountChannel.AccountChannelMirrorChanged);
    });
    await waitFor(() => expect(rounds).toBe(2));
    await act(async () => {
      deliver(accountChannel.AccountChannelMirrorChanged);
      deliver(accountChannel.AccountChannelMirrorChanged);
    });
    // 在飞的那一轮还没回来：不另起一轮。
    expect(rounds).toBe(2);

    await act(async () => {
      release(page("第二版"));
    });
    // 那一轮没被作废：它的结果落了地，随后才补取一次。
    expect(await screen.findByText("第二版")).toBeTruthy();
    await waitFor(() => expect(rounds).toBe(3));
    await act(async () => {
      releaseFollowUp(page("第三版"));
    });
    expect(await screen.findByText("第三版")).toBeTruthy();
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    expect(rounds).toBe(3);
  });

  it("时间轴滚到底取下一页并追加，不重复已有的行", async () => {
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 0 };
        return !params.get("cursor")
          ? {
              total: 2,
              groups: [
                {
                  scope: "time",
                  total: 2,
                  cursor: "1754800000000.1",
                  has_more: true,
                  items: [mirrored({ conversation_id: "42", title: "第一页" })],
                },
              ],
            }
          : {
              total: 2,
              cursor: "1754700000000.2",
              has_more: false,
              items: [mirrored({ conversation_id: "43", title: "第二页" })],
            };
      },
    });
    renderChat("/chat?axis=time");
    await screen.findByText("第一页");

    fireEvent.click(await screen.findByRole("button", { name: "Load more" }));

    await screen.findByText("第二页");
    expect(screen.getByText("第一页")).toBeTruthy();
    expect(lastIndexRequest().get("scope")).toBe("time");
    expect(lastIndexRequest().get("cursor")).toBe("1754800000000.1");
  });

  /**
   * 镜像变更的信号在一轮对话跑起来之后**每秒**来一条（服务端按账号攒批，见
   * mirror_svc/notify.go）。它说的是「该拉了」，不是「回到第一页」——把翻出来的页
   * 扔掉，等于 agent 一开口，用户往下翻的位置每秒被拽回顶上一次。
   */
  it("就地重取不把翻出来的页扔掉：信号一秒一条，位置不能跟着被拽回去", async () => {
    // 信号到达之后，第一页上多出一条刚活跃的对话——拿它当「这一遍重取确实落地了」
    // 的凭据，否则断言会跑在往返之前，什么都证明不了。
    let refreshed = false;
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 0 };
        if (params.get("cursor")) {
          return {
            total: 2,
            cursor: "1754700000000.2",
            has_more: false,
            items: [mirrored({ conversation_id: "43", title: "第二页" })],
          };
        }
        return {
          total: refreshed ? 3 : 2,
          groups: [
            {
              scope: "time",
              total: refreshed ? 3 : 2,
              cursor: "1754800000000.1",
              has_more: true,
              items: refreshed
                ? [
                    mirrored({ conversation_id: "44", title: "刚来的" }),
                    mirrored({ conversation_id: "42", title: "第一页" }),
                  ]
                : [mirrored({ conversation_id: "42", title: "第一页" })],
            },
          ],
        };
      },
    });
    renderChat("/chat?axis=time");
    await screen.findByText("第一页");
    fireEvent.click(await screen.findByRole("button", { name: "Load more" }));
    await screen.findByText("第二页");

    refreshed = true;
    deliver(accountChannel.AccountChannelMirrorChanged);

    // 重取那一遍落地了（新行进来了），而翻出来的第二页留在原地。
    expect(await screen.findByText("刚来的")).toBeTruthy();
    expect(screen.getByText("第一页")).toBeTruthy();
    expect(screen.getByText("第二页")).toBeTruthy();
  });

  /** 反面：没翻过页的，就地重取照旧跟着第一页走——「还有下一页」这件事由它说了算。 */
  it("没翻过页时，就地重取仍以第一页的说法为准", async () => {
    let more = true;
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 0 };
        return {
          total: 1,
          groups: [
            {
              scope: "time",
              total: 1,
              cursor: "1754800000000.1",
              has_more: more,
              items: [mirrored({ conversation_id: "42", title: "第一页" })],
            },
          ],
        };
      },
    });
    renderChat("/chat?axis=time");
    expect(
      await screen.findByRole("button", { name: "Load more" }),
    ).toBeTruthy();

    more = false;
    deliver(accountChannel.AccountChannelMirrorChanged);

    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Load more" })).toBeNull(),
    );
  });

  it("下一页失败时已列出的行留在原地，并给得出重试", async () => {
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 0 };
        if (!params.get("cursor")) {
          return {
            total: 2,
            groups: [
              {
                scope: "time",
                total: 2,
                cursor: "1754800000000.1",
                has_more: true,
                items: [mirrored({ title: "第一页" })],
              },
            ],
          };
        }
        throw new Error("boom");
      },
    });
    renderChat("/chat?axis=time");
    await screen.findByText("第一页");

    fireEvent.click(await screen.findByRole("button", { name: "Load more" }));

    const list = screen.getByTestId("chat-list-col");
    expect(
      await within(list).findByRole("button", { name: "Retry" }),
    ).toBeTruthy();
    expect(screen.getByText("第一页")).toBeTruthy();
  });
});

/**
 * 组的真数与按组翻页（规格 2026-08-19 决策 6）：N 由服务端给，点开之后按这一组的
 * scope 继续翻，范围参数一并带上。
 */
describe("索引：每组的真数与「查看全部 N」", () => {
  it("组头上的 N 来自服务端，点开按这一组的 scope 翻页且带上当前搜索", async () => {
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 0 };
        if (params.get("scope") === "agent:ag-1") {
          return {
            total: 9,
            has_more: false,
            items: [mirrored({ conversation_id: "44", title: "翻出来的" })],
          };
        }
        return {
          total: 9,
          groups: [
            {
              scope: "agent:ag-1",
              total: 9,
              items: [mirrored()],
            },
          ],
        };
      },
    });
    renderChat("/chat?axis=agent");
    await screen.findByText("重构登录页");

    await composerFocused();
    fireEvent.click(await screen.findByText("View all 9 sessions"));

    expect(await screen.findByText("翻出来的")).toBeTruthy();
    expect(lastIndexRequest().get("scope")).toBe("agent:ag-1");
    expect(lastIndexRequest().get("axis")).toBe("agent");
  });

  /*
    索引在**每一条** mirror_changed 上重取（一轮对话跑起来时约每秒一条），而弹层
    的首页 effect 认的是 `loadGroupPage` 的身份。那个回调此前把
    `sessionIndex.mirrorRows` 列进了依赖 —— 它是一个 useMemo，每次取数都换成新
    数组，于是弹层每秒把自己叫醒重跑一次第一页，用户已经翻进来的行跟着被扔掉。
  */
  it("索引重取不把「查看全部」弹层里已经翻进来的行扔掉", async () => {
    stubApi({
      devices: [agentred],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 0 };
        if (params.get("scope") === "agent:ag-1") {
          return params.get("cursor")
            ? {
                total: 9,
                has_more: false,
                items: [mirrored({ conversation_id: "45", title: "第二页的" })],
              }
            : {
                total: 9,
                has_more: true,
                cursor: "c1",
                items: [mirrored({ conversation_id: "44", title: "第一页的" })],
              };
        }
        return {
          total: 9,
          groups: [{ scope: "agent:ag-1", total: 9, items: [mirrored()] }],
        };
      },
    });
    renderChat("/chat?axis=agent");
    await screen.findByText("重构登录页");

    await composerFocused();
    fireEvent.click(await screen.findByText("View all 9 sessions"));
    const overflow = await screen.findByTestId("session-group-overflow-list");
    await within(overflow).findByText("第一页的");
    const content = overflow.parentElement;
    expect(content).not.toBeNull();
    fireEvent.click(
      within(content as HTMLElement).getByRole("button", {
        name: "Load more",
      }),
    );
    await within(overflow).findByText("第二页的");

    await act(async () => {
      deliver(accountChannel.AccountChannelMirrorChanged);
    });

    // 翻进来的那一页留在原地：重取说的是「账号里那份变了」，不是「你翻到哪儿了作废」。
    expect(within(overflow).getByText("第二页的")).toBeTruthy();
  });
});

/**
 * 顶栏与搜索框（2026-08-20 对话页 UI/UX 改版）。
 *
 * 顶栏此前摆了三样东西，其中两样各自有问题：一个**没有标签的裸数字**（读者认不出
 * 它是「这个账号有几条对话」），和一颗「去设备上找对话」（它指向 /devices 再下钻，
 * 而机器轴就在这一页回答同一个问题）。对话总数放到导航项右侧容易被误读成未读数，
 * 因此顶栏和侧栏都不再渲染它。
 *
 * 搜索框的文案则是**过期**的：规格 2026-08-19 决策 8 把搜索收窄成只按标题，而
 * appShell.searchPlaceholder 还写着「搜索 Agent、设备、记录」——承诺的三样有两样
 * 已经搜不到了。
 */
describe("对话页：顶栏与搜索框", () => {
  it("顶栏和侧栏都不渲染对话总数", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    await screen.findByText("重构登录页");
    expect(screen.queryByTestId("chat-count")).toBeNull();
    expect(screen.getByRole("link", { name: "Chat" }).textContent).toBe("Chat");
  });

  it("删除的乐观覆盖层不会让导航出现计数", async () => {
    stubDelete({});
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    await screen.findByText("重构登录页");
    expect(screen.getByRole("link", { name: "Chat" }).textContent).toBe("Chat");

    fireEvent.contextMenu(screen.getByText("重构登录页"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));
    fireEvent.click(await screen.findByTestId("delete-session-confirm"));

    await waitFor(() => expect(screen.queryByText("重构登录页")).toBeNull());
    expect(screen.getByRole("link", { name: "Chat" }).textContent).toBe("Chat");
  });

  it("顶栏不再摆「去设备上找对话」：机器轴就在这一页回答同一个问题", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    await screen.findByText("重构登录页");
    // 文案键 chat.findOnDevice 也一并删了（没有第二处用它），所以这里写死旧文案。
    expect(
      screen.queryByRole("link", {
        name: "Find conversations on your devices",
      }),
    ).toBeNull();
  });

  it("搜索框说的是「搜索对话」——搜索只按标题（决策 8），旧文案承诺的三样有两样搜不到", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    await screen.findByText("重构登录页");
    expect(
      screen.getByRole("searchbox", { name: "Search conversations" }),
    ).toBeTruthy();
    expect(
      screen.queryByRole("searchbox", {
        name: "Search agents, devices, and records",
      }),
    ).toBeNull();
  });
});

/**
 * 已读状态（2026-08-20 对话页 UI/UX 改版）。
 *
 * 「未读」此前不是一件真事：那一档叫过「未读」，判据却一直是 waitingForInput，
 * 规格 2026-08-17 决策 3 因此把名字改成了「等你处理」。现在它有了自己的列
 * （migration 202608200001 的 last_read_at），判据与桌面端 attention-store 的
 * lastMessageAt > lastReadAt 逐字一致。
 */
describe("对话页：未读", () => {
  it("第三个 chip 是「未读」，点了带 filter=unread 去服务端", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    await screen.findByText("重构登录页");
    const chip = screen.getByTestId("filter-chip-unread");
    expect(chip.textContent).toContain("Unread");
    fireEvent.click(chip);

    await waitFor(() =>
      expect(lastIndexRequest().get("filter")).toBe("unread"),
    );
  });

  it("chip 上那个数问的是完整集合下的未读数（不是这一页里数出来的）", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    await screen.findByText("重构登录页");
    await waitFor(() =>
      expect(
        indexRequests.some(
          (p) =>
            p.get("filter") === "unread" &&
            p.get("per_group") === "1" &&
            p.get("axis") === "time",
        ),
      ).toBe(true),
    );
  });

  /**
   * 「打开即已读」是**每次点进一条对话**都会走的那条路，因此它多发几条请求，代价
   * 是按点击次数算的。
   *
   * 服务端为此专门把新的已读时刻回给了客户端（MarkSessionReadResponse.last_read_at
   * 「供客户端就地覆盖那一行」），页面据此改自己手里那一行就够了——重取一遍索引
   * 拿回来的是同一份数据，只是多了两条请求（当前范围一条、完整集合上的未读数一条）。
   *
   * 这一条此前叫「详情确认标记已读后**立即重取索引**并清掉旧的未读数」：用户可见的
   * 那一半（未读数掉下来）原样留着，换掉的是它拿什么去兑现。
   */
  it("详情确认标记已读后就地清掉未读数，不再重取一遍索引", async () => {
    stubApi({
      mirror: [mirrored()],
      devices: [agentred],
      index: () => {
        const items = [mirrored()];
        return { total: 1, groups: [{ scope: "time", total: 1, items }] };
      },
    });
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    await screen.findByText("重构登录页");
    expect(screen.getByTestId("filter-chip-unread").textContent).toContain("1");
    fireEvent.click(screen.getByText("重构登录页"));
    await screen.findByTestId("embedded-session-detail");

    // 服务端此后一直说「还有 1 条未读」：这一格掉下来只可能是就地改的，不可能是
    // 重取回来的。
    const before = indexRequests.length;
    fireEvent.click(screen.getByRole("button", { name: "marked-read" }));

    await waitFor(() =>
      expect(
        screen.getByTestId("filter-chip-unread").textContent,
      ).not.toContain("1"),
    );
    expect(indexRequests.length).toBe(before);
  });

  /**
   * 点一行进右栏时，索引取回来的**那一行**要整个递下去。
   *
   * 详情拿它当替补摘要（标题 / Agent 身份 / 离线时的模型那一格），此前是详情自己
   * 回头向服务端要一遍 `/v1/agent-sessions?conversation_id=`——一条纯重复的请求，而且
   * 头部要等它往返回来才认得出这是哪条对话。「详情拿到之后怎么用」由
   * session-detail.test.tsx 守，这里守的是宿主确实给了。
   */
  it("点一行进右栏：把索引取回来的那一整行递给详情", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    await screen.findByText("重构登录页");
    fireEvent.click(screen.getByText("重构登录页"));

    const detail = await screen.findByTestId("embedded-session-detail");
    expect(detail.getAttribute("data-initial-row")).toBe("42");
  });

  /**
   * 递给详情的 onMarkedRead 必须**引用恒定**。
   *
   * 真实详情把它列进了「session.list + attach + 按游标补齐」那条 effect 的依赖数组
   * （SessionDetailView 里那一处）。换一次引用，正开着的那条对话就重跑一遍那整套握手
   * ——而索引一收到镜像变更信号就会重取，也就是说对面每说一句话，这边正在读的这条
   * 对话都要重新 attach 一次。本轮是来省请求的，那样是反着加。
   *
   * 此前这个 prop 是 refetch（useCallback 空依赖，恒定），换成就地标记之后很容易
   * 顺手把行钉进依赖——这条就是钉住那件事的。
   */
  it("递给详情的已读回调引用恒定：索引重取不会让它重新 attach", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    await screen.findByText("重构登录页");
    fireEvent.click(screen.getByText("重构登录页"));
    await screen.findByTestId("embedded-session-detail");
    const first = markedReadProps.at(-1);
    expect(first).toBeTypeOf("function");

    // 别的端跑出来一条新消息：索引整份重取，行因此是全新的一批。
    const before = indexRequests.length;
    deliver(accountChannel.AccountChannelMirrorChanged);
    await waitFor(() => expect(indexRequests.length).toBeGreaterThan(before));

    expect(markedReadProps.at(-1)).toBe(first);
  });
});

/**
 * 项目设置弹窗读的必须是**重取回来的**项目，不是打开那一刻的快照
 * （规格 2026-08-20「项目上能改什么」：加/删一个成员之后，弹窗显示的是服务端
 * 确认过的状态）。快照的话，加完成员这一屏一动不动——用户看到的是「加不上」。
 */
describe("对话页：项目设置弹窗", () => {
  // jsdom 没有 scrollIntoView（真浏览器有）：focus 直落那一节要用它。
  const originalScrollIntoView = HTMLElement.prototype.scrollIntoView;
  beforeEach(() => {
    HTMLElement.prototype.scrollIntoView = vi.fn();
  });
  afterEach(() => {
    HTMLElement.prototype.scrollIntoView = originalScrollIntoView;
  });

  /** 项目树按当前成员现算，写成功之后重取到的就是新的那一份。 */
  function stubProjectApi(
    initialMembers: { sync_id: string; agent_sync_id: string }[] = [],
    agentRows: unknown[] = agents,
  ) {
    let members = initialMembers;
    mockedApi.mockImplementation(async (path: string) => {
      if (path.startsWith("/v1/agent-sessions?")) {
        const items = [mirrored({ project_sync_id: "p-1" })];
        return {
          total: items.length,
          groups: [{ scope: "time", total: items.length, items }],
        };
      }
      if (path === "/v1/devices") return { devices: [agentred] };
      if (path === "/v1/workspace/agents") return { agents: agentRows };
      if (path.startsWith("/v1/workspace/projects/machines"))
        return { machines: [] };
      if (path === "/v1/workspace/projects")
        return {
          projects: [
            {
              sync_id: "p-1",
              name: "agentre-server",
              color: "agent-11",
              sort_order: 0,
              configured: true,
              members,
            },
          ],
        };
      if (path === "/v1/workspace/org/project-members") {
        members = [{ sync_id: "pa-1", agent_sync_id: "ag-1" }];
        return { sync_id: "pa-1", version: 1 };
      }
      throw new Error("unexpected: " + path);
    });
  }

  it("成员候选行上画的是那个 Agent 自己的图标，不是名字首字", async () => {
    // 桌面端的成员浮层与设置弹窗一直画图标（它把 avatarIcon 递进去），本站这一格
    // 从来没读过 avatar_icon —— 同一个 Agent 在两个宿主的同一处长成两个样子。
    stubProjectApi();
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    await screen.findByText("agentre-server");
    fireEvent.pointerDown(screen.getByTestId("project-menu-p-1"), {
      button: 0,
      ctrlKey: false,
    });
    fireEvent.click(screen.getByTestId("project-menu-item-settings"));
    fireEvent.click(await screen.findByTestId("project-member-add-open"));

    const candidate = await screen.findByTestId("project-member-add-ag-1");
    expect(
      within(candidate)
        .getByRole("img", { name: "后端 Agent" })
        .querySelector("svg")
        ?.getAttribute("class"),
    ).toContain("lucide-bot");
  });

  /**
   * 预设头像（共享包 bf46e288，规格 2026-11-02「预置头像」）：`avatar_icon` 里存的是
   * `preset:<组>-<名字>`。本站此前把 key 先过一遍 `iconNode` 再当节点递下去，而节点
   * 会盖过 `avatarIconKey` —— 成员行与候选行因此永远画不出预设。
   */
  const presetAgents = [
    {
      ...agents[0],
      avatar_icon: "preset:agent-tester",
      project_sync_ids: ["p-1"],
    },
    {
      sync_id: "ag-2",
      name: "Docs Agent",
      avatar_color: "agent-7",
      avatar_icon: "bot",
      runnable: true,
      engine: { sync_id: "p-1", name: "Claude work", runtime: "claudecode" },
      engine_follows: true,
    },
    {
      sync_id: "ag-3",
      name: "Ghost Agent",
      avatar_color: "agent-9",
      avatar_icon: "preset:nope",
      project_sync_ids: ["p-1"],
      runnable: true,
      engine: { sync_id: "p-1", name: "Claude work", runtime: "claudecode" },
      engine_follows: true,
    },
  ];

  it("成员行与候选行都认预设 key：预设图 / 图标 / 认不出退回首字母", async () => {
    stubProjectApi([{ sync_id: "pa-1", agent_sync_id: "ag-1" }], presetAgents);
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    await screen.findByText("agentre-server");
    fireEvent.pointerDown(screen.getByTestId("project-menu-p-1"), {
      button: 0,
      ctrlKey: false,
    });
    fireEvent.click(screen.getByTestId("project-menu-item-settings"));

    const memberRow = await screen.findByTestId("project-member-row-pa-1");
    expect(
      within(memberRow)
        .getByRole("img", { name: "后端 Agent" })
        .querySelector("img")
        ?.getAttribute("src"),
    ).toContain("agent-tester");

    fireEvent.click(await screen.findByTestId("project-member-add-open"));
    expect(
      within(await screen.findByTestId("project-member-add-ag-2"))
        .getByRole("img", { name: "Docs Agent" })
        .querySelector("svg")
        ?.getAttribute("class"),
    ).toContain("lucide-bot");
    const fallback = within(
      await screen.findByTestId("project-member-add-ag-3"),
    ).getByRole("img", { name: "Ghost Agent" });
    expect(fallback.textContent).toBe("G");
    expect(fallback.querySelector("img, svg")).toBeNull();
  });

  /** 项目组头那颗 ＋ 里的成员记号与设置弹窗同一条：同一个 Agent 在同一页两处不能两个样。 */
  it("项目组头的 ＋ 里，成员记号也认预设 key", async () => {
    stubProjectApi(
      [
        { sync_id: "pa-1", agent_sync_id: "ag-1" },
        { sync_id: "pa-2", agent_sync_id: "ag-3" },
      ],
      presetAgents,
    );
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    fireEvent.click(await screen.findByTestId("project-add-p-1"));
    expect(
      within(await screen.findByTestId("project-member-option-ag-1"))
        .getByRole("img", { name: "后端 Agent" })
        .querySelector("img")
        ?.getAttribute("src"),
    ).toContain("agent-tester");
    const fallback = within(
      screen.getByTestId("project-member-option-ag-3"),
    ).getByRole("img", { name: "Ghost Agent" });
    expect(fallback.textContent).toBe("G");
    expect(fallback.querySelector("img, svg")).toBeNull();
  });

  it("加一个成员之后，弹窗里的清单当场就变——它读的是重取回来的项目", async () => {
    stubProjectApi();
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    await screen.findByText("agentre-server");
    // ⋮ →「项目设置…」：Radix 的菜单开在 pointerdown 上。「成员…」那条深链已经
    // 并回设置（2026-08-27），成员这一节就在弹窗里。
    fireEvent.pointerDown(screen.getByTestId("project-menu-p-1"), {
      button: 0,
      ctrlKey: false,
    });
    fireEvent.click(screen.getByTestId("project-menu-item-settings"));

    // 候选收进了选人层：先把它打开。
    fireEvent.click(await screen.findByTestId("project-member-add-open"));
    fireEvent.click(await screen.findByTestId("project-member-add-ag-1"));
    // 加完之后这一行必须出现：它是「服务端确认过的状态」。
    expect(
      await screen.findByTestId("project-member-remove-pa-1"),
    ).toBeTruthy();
  });
});

/**
 * 子项目的 ＋ 要列出**继承自父项目**的成员（与桌面端 project-group-header.tsx
 * 同一条：直属 + 继承，继承那几条挂角标）。
 *
 * 此前这里只列 `project.members`，那是服务端如实回的**直接**成员——子项目自己没加
 * 过人时 ＋ 里是「这个项目还没有成员」，而同一个账号在「从项目里挑一个 Agent」那
 * 一屏（membersOfProject）却列得出父项目的 Agent。同一个产品两处口径不一致。
 */
describe("对话页：子项目的 ＋", () => {
  /** 父项目 p-1 有一个成员，子项目 p-2 一个都没加。 */
  function stubProjectTree() {
    mockedApi.mockImplementation(async (path: string) => {
      if (path.startsWith("/v1/agent-sessions?")) {
        const items = [mirrored({ project_sync_id: "p-1" })];
        return {
          total: items.length,
          groups: [{ scope: "time", total: items.length, items }],
        };
      }
      if (path === "/v1/devices") return { devices: [agentred] };
      if (path === "/v1/workspace/agents")
        return { agents: [{ ...agents[0], project_sync_ids: ["p-1"] }] };
      if (path.startsWith("/v1/workspace/projects/machines"))
        return { machines: [] };
      if (path === "/v1/workspace/projects")
        return {
          projects: [
            {
              sync_id: "p-1",
              name: "agentre-server",
              color: "agent-11",
              sort_order: 0,
              configured: true,
              members: [{ sync_id: "pa-1", agent_sync_id: "ag-1" }],
            },
            {
              sync_id: "p-2",
              name: "frontend",
              color: "agent-7",
              parent_sync_id: "p-1",
              sort_order: 1,
              configured: true,
            },
          ],
        };
      throw new Error("unexpected: " + path);
    });
  }

  it("继承来的那个成员点得到，且开出来的对话归子项目", async () => {
    stubProjectTree();
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    // 零对话的项目也出组头（规格 2026-08-21），子项目因此有自己的 ＋。
    await screen.findByText("frontend");
    /*
      这个子项目只继承到**一个**成员，所以 ＋ 直接开对话、不弹浮层（规格
      2026-08-22 决策 10：弹出来只是多一次点击，没有可选项）。「继承」那枚角标与
      两个以上时的浮层长相归共享包测，这里问的是本站独有的那一件事 ——
      递进去的是继承后的成员集，且开出来的草稿归**子项目**而不是成员来自的父项目。
    */
    fireEvent.click(screen.getByTestId("project-add-p-2"));

    const draft = await screen.findByTestId("draft-session");
    expect(
      await within(draft).findByRole("button", { name: /^Agent: 后端 Agent$/ }),
    ).toBeTruthy();
    expect(
      await within(draft).findByRole("button", {
        name: /^Project: .*frontend$/,
      }),
    ).toBeTruthy();
  });
});

/**
 * Agent 轴的组头上那颗 ＋（共享包 6568f81d）。项目组头与「随手对话」组头一直有
 * ＋，Agent 组头没有——同一份索引里换一条轴，「在这一组里开一条」这个入口就没了，
 * 而桌面端 AgentGroup 上那颗一直在。
 */
describe("对话页：Agent 组头的 ＋", () => {
  it("点它直接开这个 Agent 的草稿，不必先绕一遍「挑一个 Agent」", async () => {
    stubApi({ mirror: [mirrored()] });
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    await screen.findByText("重构登录页");
    fireEvent.pointerDown(screen.getByTestId("axis-picker"), { button: 0 });
    fireEvent.click(screen.getByTestId("axis-option-agent"));

    const header = (await screen.findAllByTestId("group-header")).find((el) =>
      el.textContent?.includes("后端 Agent"),
    );
    if (!header) throw new Error("Agent 轴上没有这个 Agent 的组头");
    fireEvent.click(within(header).getByTestId("group-header-plus"));

    // 落到的是草稿本身（compose 的 draft 档），不是「挑一个 Agent」那一屏。
    const draft = await screen.findByTestId("draft-session");
    expect(
      await within(draft).findByRole("button", { name: /^Agent: 后端 Agent$/ }),
    ).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});

/**
 * 索引取不出来时不再顶掉整页（规格 2026-08-21 决策 14）。
 *
 * 此前是 `if (loadError) return <AppShell><Alert/></AppShell>`：侧栏还在，内容区
 * 一无所有，连个重试都没有，只能刷新浏览器。而失败的只是「列哪些行」这一件事。
 */
describe("对话页：索引取数失败", () => {
  /** /v1/agent-sessions 头一次失败，之后成功。 */
  function stubFailingIndex() {
    let failed = false;
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/workspace/agents") return { agents: [] };
      if (path.startsWith("/v1/workspace/projects")) return { projects: [] };
      if (path.startsWith("/v1/agent-sessions?")) {
        const params = new URLSearchParams(path.split("?")[1] ?? "");
        if (isIdlePageRequest(params)) return { total: 0, items: [] };
        indexRequests.push(params);
        if (!failed) {
          failed = true;
          throw new Error("boom");
        }
        return { total: 0, groups: [], unread: { total: 0 } };
      }
      throw new Error("unexpected: " + path);
    });
  }

  it("失败的只是「列哪些行」：轴选择器与筛选 chips 照常在,不是一块空白", async () => {
    stubFailingIndex();
    renderChat();

    expect(await screen.findByTestId("index-load-error")).toBeTruthy();
    expect(screen.getByRole("group", { name: "Filter sessions" })).toBeTruthy();
  });

  // 规格 W5：失败的是对话列表，不该说成「无法加载你的设备列表」（张冠李戴的兜底）。
  it("失败条说的是对话列表，不是设备列表", async () => {
    stubFailingIndex();
    renderChat();

    const banner = await screen.findByTestId("index-load-error");
    expect(banner.textContent).toContain("Could not load your conversations.");
    expect(banner.textContent).not.toContain("devices");
  });

  /**
   * 决策 7：新范围没取回来时旧行不清空——清空之后用户既看不到旧的也看不到新的。
   * 旧行恢复正常显示（不再变淡），上面挂既有的失败横幅与重试。
   */
  it("新筛选请求失败时旧行留着、恢复正常显示，上面是失败横幅与重试", async () => {
    stubApi({
      mirror: [mirrored()],
      index: (params) => {
        if (isWaitingProbe(params)) return { total: 0 };
        if (isAccountTotalProbe(params)) return { total: 1 };
        if (params.get("filter") === "running") throw new Error("boom");
        return {
          total: 1,
          groups: [{ scope: "time", total: 1, items: [mirrored()] }],
        };
      },
    });
    renderChat();
    await screen.findByText("重构登录页");

    fireEvent.click(screen.getByTestId("filter-chip-running"));

    const banner = await screen.findByTestId("index-load-error");
    expect(within(banner).getByRole("button", { name: "Retry" })).toBeTruthy();
    expect(screen.getByText("重构登录页")).toBeTruthy();
    const rows = screen.getByTestId("session-index-rows");
    expect(rows.getAttribute("aria-busy")).toBeNull();
    expect(rows.className).not.toContain("opacity-55");
    expect(screen.queryByTestId("index-refresh-bar")).toBeNull();
  });

  // W23：登录失效时横幅说「请重新登录」，出口就得是重新登录，而不是一颗按了也没用的重试。
  it("401：给「重新登录」链接（带 next），不给重试", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/workspace/agents") return { agents: [] };
      if (path.startsWith("/v1/workspace/projects")) return { projects: [] };
      if (path.startsWith("/v1/agent-sessions?"))
        throw new ApiError(30004, "未登录", 401);
      throw new Error("unexpected: " + path);
    });
    renderChat();

    const banner = await screen.findByTestId("index-load-error");
    const link = within(banner).getByRole("link", { name: "Sign in again" });
    expect(link.getAttribute("href")).toMatch(/^\/login\?next=%2F/);
    expect(within(banner).queryByRole("button", { name: "Retry" })).toBeNull();
  });

  // 规格 2026-11-25 K3：网络回来（online）、回到前台时，失败的列表自己再取一次。
  it("网络恢复：失败的列表自动重取一次，成功即撤掉横幅", async () => {
    stubFailingIndex();
    renderChat();

    await screen.findByTestId("index-load-error");
    const before = indexRequests.length;
    act(() => {
      window.dispatchEvent(new Event("online"));
    });

    await waitFor(() => {
      expect(screen.queryByTestId("index-load-error")).toBeNull();
    });
    expect(indexRequests.length).toBeGreaterThan(before);
  });

  it("列表没失败：网络恢复不多取一次", async () => {
    stubApi({ mirror: [mirrored()] });
    renderChat();
    await screen.findByText("重构登录页");
    await waitFor(() => expect(indexRequests.length).toBeGreaterThan(0));
    const before = indexRequests.length;
    const devicesBefore = mockedApi.mock.calls.filter(
      (c) => c[0] === "/v1/devices",
    ).length;

    act(() => {
      window.dispatchEvent(new Event("online"));
    });
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20));
    });

    expect(indexRequests.length).toBe(before);
    expect(
      mockedApi.mock.calls.filter((c) => c[0] === "/v1/devices").length,
    ).toBe(devicesBefore);
  });

  it("设备 / Agent 名单读失败：网络恢复后自动重读一次", async () => {
    let rostersFail = true;
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        if (rostersFail) throw new Error("offline");
        return { devices: [agentred] };
      }
      if (path === "/v1/workspace/agents") return { agents };
      if (path.startsWith("/v1/workspace/projects")) return { projects: [] };
      if (path.startsWith("/v1/agent-sessions?")) {
        const params = new URLSearchParams(path.split("?")[1] ?? "");
        if (isIdlePageRequest(params)) return { total: 0, items: [] };
        indexRequests.push(params);
        return { total: 0, groups: [], unread: { total: 0 } };
      }
      throw new Error("unexpected: " + path);
    });
    renderChat();
    const deviceReads = () =>
      mockedApi.mock.calls.filter((c) => c[0] === "/v1/devices").length;
    await waitFor(() => expect(deviceReads()).toBeGreaterThan(0));
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20));
    });
    const before = deviceReads();

    rostersFail = false;
    act(() => {
      window.dispatchEvent(new Event("online"));
    });

    await waitFor(() => expect(deviceReads()).toBeGreaterThan(before));
  });

  it("带一个重试,按下去真的重新取一次", async () => {
    stubFailingIndex();
    renderChat();

    const banner = await screen.findByTestId("index-load-error");
    // 失败条靠红底说话，不再围一圈红边（无边框改版）。
    expect(edgeClasses(banner)).toEqual([]);
    const before = indexRequests.length;
    await act(async () => {
      within(banner).getByRole("button").click();
    });
    await waitFor(() => {
      expect(indexRequests.length).toBeGreaterThan(before);
    });
    // 取回来了就把横幅撤掉，不留一条已经不成立的错误。
    await waitFor(() => {
      expect(screen.queryByTestId("index-load-error")).toBeNull();
    });
  });
});

/**
 * 首屏改骨架（规格 2026-08-21 决策 12）。
 *
 * 此前三处各一行 `common.loading`「加载中…」：左列、右栏、移动端。版面全空，
 * 数据回来时整列跳一次。
 */
describe("对话页：首屏", () => {
  it("还没取回来时列表位置是骨架,不是一行「加载中…」", async () => {
    let release: (() => void) | null = null;
    const held = new Promise<void>((r) => {
      release = r;
    });
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/workspace/agents") return { agents: [] };
      if (path.startsWith("/v1/workspace/projects")) return { projects: [] };
      if (path.startsWith("/v1/agent-sessions?")) {
        await held;
        return { total: 0, groups: [], unread: { total: 0 } };
      }
      throw new Error("unexpected: " + path);
    });

    renderChat();

    const skeleton = await waitFor(() => {
      const element = document.querySelector<HTMLElement>(
        '[data-slot="session-row-skeleton"]',
      );
      expect(element).not.toBeNull();
      return element as HTMLElement;
    });
    // 纯装饰：正在取这件事由 aria-busy 说，几条灰条不必再念一遍。
    expect(skeleton.getAttribute("aria-hidden")).toBe("true");
    expect(screen.queryByText("Loading…")).toBeNull();

    await act(async () => {
      release?.();
      await held;
    });
    await waitFor(() => {
      expect(
        document.querySelector('[data-slot="session-row-skeleton"]'),
      ).toBeNull();
    });
  });
});

/**
 * 规格 2026-08-21-root-project-entry 决策 1 / 3。
 *
 * 在此之前，能建项目的只有组头菜单的「新建子项目…」，它必定带一个父项目。
 * 控件行这一颗是**唯一**能建出顶层项目的地方——账号里一个项目都没有时，
 * 第一个项目也从这里建。
 */
describe("对话页：从控件行建顶层项目", () => {
  it("点它开的是不带父项目的新建弹窗", async () => {
    stubApi({
      projects: [
        { sync_id: "p-1", name: "后端", color: "agent-1", sort_order: 0 },
      ],
    });
    renderChat();

    fireEvent.click(await screen.findByTestId("index-new-project"));

    // 「New project」而不是「New project under 后端」：父项目为空。
    expect(await screen.findByText("New project")).toBeTruthy();
    expect(screen.queryByText(/New project under/)).toBeNull();
  });

  it("账号里一个项目都没有时它照样在：第一个项目就是从这里建的", async () => {
    stubApi({ projects: [] });
    renderChat();

    expect(await screen.findByTestId("index-new-project")).toBeTruthy();
  });
});

describe("对话页跟着通道走", () => {
  const listed = {
    peer_fingerprint: "fp-1",
    conversation_id: "1",
    title: "写个爬虫",
    lifecycle_state: "running",
    last_message_at: 1754000000000,
  };

  // 这一页是用户最容易撞见「没实时同步」的地方：会话索引此前只在范围（轴 / 搜索 /
  // 筛选）变化或本端派发之后才重取，别的端跑出来的新消息一律要刷新整页才看得到。
  it("镜像变更的信号一到，索引当场重取", async () => {
    stubApi({ devices: [agentred] });
    renderChat();
    await waitForSlot("session-index-empty");
    const before = indexRequests.length;

    stubApi({ devices: [agentred], mirror: [listed] });
    deliver(accountChannel.AccountChannelMirrorChanged);

    expect(await screen.findByText("写个爬虫")).toBeTruthy();
    expect(indexRequests.length).toBeGreaterThan(before);
  });

  // 行上的机器名与 Agent 名来自另外两份名单，它们各有各的信号来源。
  it("设备上线与同步版本推进各自重取自己那一份名单", async () => {
    stubApi({ devices: [] });
    renderChat();
    await waitForSlot("session-index-empty");
    mockedApi.mockClear();
    stubApi({ devices: [agentred] });

    deliver(accountChannel.AccountChannelDevicePresence);
    await waitFor(() =>
      expect(
        mockedApi.mock.calls.some(([p]) => String(p) === "/v1/devices"),
      ).toBe(true),
    );
    expect(
      mockedApi.mock.calls.some(([p]) =>
        String(p).startsWith("/v1/agent-sessions?"),
      ),
    ).toBe(false);

    mockedApi.mockClear();
    deliver(accountChannel.AccountChannelSyncVersion);
    await waitFor(() =>
      expect(
        mockedApi.mock.calls.some(
          ([p]) => String(p) === "/v1/workspace/agents",
        ),
      ).toBe(true),
    );
    expect(
      mockedApi.mock.calls.some(([p]) =>
        String(p).startsWith("/v1/agent-sessions?"),
      ),
    ).toBe(false);
  });
});

/**
 * 左栏的高亮说的是「右栏此刻开着哪一条」。
 *
 * 开「新对话」时右栏归 compose 那一路，没有任何一条对话开着；此时左栏还标着
 * 上一条的话，人会以为自己在往那条对话里写。派发之后右栏换成刚开的那一条，
 * 高亮也该跟着落到它身上。
 */
/**
 * 会话的地址（规格 2026-09-17-chat-session-url）：右栏开着哪一条由地址决定。
 * 用户主动打开 push，系统性离开（删除当前这条、进新对话、保存后去掉 device）replace。
 */
describe("对话页：会话地址", () => {
  const CID = "01a0ae6a-4e9e-7d68-92ee-0ec6937b6db8";
  const stranger = {
    ...summary,
    conversationId: "77",
    title: "临时跑一下 benchmark",
  };

  function stubMachineWithStranger() {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    mockUseRelay.mockReturnValue(connectedRelay());
    fakeClient.request.mockImplementation(async (method: unknown) => {
      if (method === rpcMethods.sessionList)
        return { sessions: [summary, stranger] };
      throw new Error("unexpected method: " + method);
    });
  }

  it("点一行 push 到 /chat/:id 并打开右栏；后退回空态，前进再打开", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    renderChat();

    fireEvent.click(await screen.findByRole("link", { name: /重构登录页/ }));
    await waitFor(() => expect(currentLocation()).toBe("/chat/42"));
    const detail = await screen.findByTestId("embedded-session-detail");
    expect(detail.getAttribute("data-device-id")).toBe("1");
    expect(detail.getAttribute("data-initial-row")).toBe("42");

    act(() => historyGo(-1));
    await waitFor(() => expect(currentLocation()).toBe("/chat"));
    expect(screen.queryByTestId("embedded-session-detail")).toBeNull();
    expect(await screen.findByTestId("draft-session")).toBeTruthy();

    act(() => historyGo(1));
    await waitFor(() => expect(currentLocation()).toBe("/chat/42"));
    expect(await screen.findByTestId("embedded-session-detail")).toBeTruthy();
  });

  it("再点一次正开着的那条不多记一格历史：后退一次就离开它", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    renderChat();

    fireEvent.click(await screen.findByRole("link", { name: /重构登录页/ }));
    await waitFor(() => expect(currentLocation()).toBe("/chat/42"));
    fireEvent.click(screen.getByRole("link", { name: /重构登录页/ }));

    act(() => historyGo(-1));
    await waitFor(() => expect(currentLocation()).toBe("/chat"));
  });

  it("打开会话时保留左栏的范围参数", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    renderChat("/chat?axis=agent");

    const link = await screen.findByRole("link", { name: /重构登录页/ });
    expect(link.getAttribute("href")).toBe("/chat/42?axis=agent");
    fireEvent.click(link);
    await waitFor(() => expect(currentLocation()).toBe("/chat/42?axis=agent"));
  });

  /**
   * 承载设备已从账号移除（spec 2026-11-30）：镜像里还有这一条，/v1/devices 却认不出
   * 它的机器。已保存的行凭会话号就有地址，点开照常 push，详情自己去认领那一条。
   */
  it("承载设备已移除的已保存行仍点得开：push 到 /chat/:id，带着范围、不带 device", async () => {
    const gone = mirrored({
      peer_fingerprint: "fp-gone",
      device_fingerprint: "fp-gone",
      removed_device: { name: "旧笔记本" },
    });
    stubApi({
      devices: [agentred],
      index: (params) =>
        params.get("conversation_id")
          ? { total: 1, items: [gone] }
          : { total: 1, groups: [{ scope: "time", total: 1, items: [gone] }] },
    });
    renderChat("/chat?axis=agent");

    const link = await screen.findByRole("link", { name: /重构登录页/ });
    expect(link.getAttribute("href")).toBe("/chat/42?axis=agent");
    fireEvent.click(link);
    await waitFor(() => expect(currentLocation()).toBe("/chat/42?axis=agent"));
  });

  it("没保存进账号的行带 device；打开后右栏连的就是那台机器", async () => {
    stubMachineWithStranger();
    renderChat("/chat?axis=machine");

    const link = await screen.findByRole("link", {
      name: /临时跑一下 benchmark/,
    });
    expect(link.getAttribute("href")).toBe("/chat/77?axis=machine&device=1");
    fireEvent.click(link);
    await waitFor(() =>
      expect(currentLocation()).toBe("/chat/77?axis=machine&device=1"),
    );
    const detail = await screen.findByTestId("embedded-session-detail");
    expect(detail.getAttribute("data-device-id")).toBe("1");
    expect(detail.getAttribute("data-session-id")).toBe("77");
  });

  it("直接打开会话地址：索引里有这一行就直接用它，不再单独认领", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    renderChat("/chat/42");

    const detail = await screen.findByTestId("embedded-session-detail");
    expect(detail.getAttribute("data-device-id")).toBe("1");
    expect(detail.getAttribute("data-session-id")).toBe("42");
    const claims = mockedApi.mock.calls
      .map((c) => c[0])
      .filter((p) => p.includes("conversation_id="));
    expect(claims).toEqual([]);
  });

  it("直接打开索引里没有的会话：按地址认出机器后打开右栏", async () => {
    stubApi({ mirror: [], devices: [agentred] });
    renderChat(`/chat/${CID}?device=1`);

    const detail = await screen.findByTestId("embedded-session-detail");
    expect(detail.getAttribute("data-device-id")).toBe("1");
    expect(detail.getAttribute("data-session-id")).toBe(CID);
  });

  it("删掉右栏正开着的那条：replace 回 /chat，后退不会回到已删除的会话", async () => {
    stubDelete({});
    renderChat();

    fireEvent.click(await screen.findByRole("link", { name: /重构登录页/ }));
    await waitFor(() => expect(currentLocation()).toBe("/chat/42"));
    fireEvent.contextMenu(screen.getByRole("link", { name: /重构登录页/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));
    fireEvent.click(await screen.findByTestId("delete-session-confirm"));

    await waitFor(() => expect(currentLocation()).toBe("/chat"));
    expect(screen.queryByTestId("embedded-session-detail")).toBeNull();
    // replace 掉的是 /chat/42 那一格：再退一步落在进页面时那一格，不是被删的会话。
    act(() => historyGo(-1));
    await waitFor(() => expect(currentLocation()).toBe("/chat"));
    expect(screen.queryByTestId("embedded-session-detail")).toBeNull();
  });

  it("开着一条时进「新对话」：replace 回 /chat", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    renderChat("/chat?axis=agent");

    fireEvent.click(await screen.findByRole("link", { name: /重构登录页/ }));
    await waitFor(() => expect(currentLocation()).toBe("/chat/42?axis=agent"));
    fireEvent.click(screen.getByRole("button", { name: "New conversation" }));

    await screen.findByTestId("draft-session");
    await waitFor(() => expect(currentLocation()).toBe("/chat?axis=agent"));
    act(() => historyGo(-1));
    await waitFor(() => expect(currentLocation()).toBe("/chat?axis=agent"));
  });

  it("地址带着 compose=1 进来时同样离开当前会话", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    renderChat("/chat/42?compose=1");

    await screen.findByTestId("draft-session");
    await waitFor(() => expect(currentLocation()).toBe("/chat"));
  });

  it("保存右栏正开着的那条：写成之后 replace 去掉 device，右栏不重挂", async () => {
    stubMachineWithStranger();
    const base = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, init) => {
      if (path === "/v1/saved-sessions" && init?.method === "POST") return {};
      return base(path, init);
    });
    renderChat("/chat?axis=machine");

    fireEvent.click(
      await screen.findByRole("link", { name: /临时跑一下 benchmark/ }),
    );
    await waitFor(() =>
      expect(currentLocation()).toBe("/chat/77?axis=machine&device=1"),
    );
    const before = await screen.findByTestId("embedded-session-detail");

    fireEvent.click(screen.getByTestId("row-save-77"));

    await waitFor(() =>
      expect(currentLocation()).toBe("/chat/77?axis=machine"),
    );
    expect(screen.getByTestId("embedded-session-detail")).toBe(before);
    act(() => historyGo(-1));
    await waitFor(() => expect(currentLocation()).toBe("/chat?axis=machine"));
  });

  it("开着「新对话」时前进到一条会话的地址：右栏跟着地址打开那一条", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    renderChat();

    fireEvent.click(await screen.findByRole("link", { name: /重构登录页/ }));
    await waitFor(() => expect(currentLocation()).toBe("/chat/42"));
    act(() => historyGo(-1));
    await waitFor(() => expect(currentLocation()).toBe("/chat"));
    fireEvent.click(
      screen.getAllByRole("button", { name: "New conversation" })[0],
    );
    await screen.findByTestId("draft-session");

    act(() => historyGo(1));
    await waitFor(() => expect(currentLocation()).toBe("/chat/42"));
    expect(await screen.findByTestId("embedded-session-detail")).toBeTruthy();
    expect(screen.queryByTestId("draft-session")).toBeNull();
  });

  /**
   * 已保存的会话地址不带 `?device=`，而机器轴上同一条对话常被发起端与承载机器各报
   * 一行。认哪一行不能看分组先后：账号那一行记着承载机器，右栏连的、左栏标的都该是它。
   */
  it("机器轴上两台都报同一条已保存会话：右栏连承载机器，高亮落在承载机器那一行", async () => {
    stubApi({
      mirror: [
        mirrored({
          conversation_id: "88",
          peer_fingerprint: "fp-desktop",
          device_fingerprint: "fp-1",
          title: "两台都在报的",
        }),
      ],
      // 发起端排在前面：按先后认的话会认到它身上。
      devices: [desktop, agentred],
    });
    const reported = {
      ...summary,
      conversationId: "88",
      peerFingerprint: "fp-desktop",
      title: "两台都在报的",
    };
    relayByMachine({ "fp-desktop": [reported], "fp-1": [reported] });
    renderChat("/chat?axis=machine");

    const hostRow = await within(
      await screen.findByTestId("group-device-1"),
    ).findByRole("link", { name: /两台都在报的/ });
    const originRow = await within(
      screen.getByTestId("group-device-3"),
    ).findByRole("link", { name: /两台都在报的/ });
    fireEvent.click(hostRow);

    await waitFor(() =>
      expect(currentLocation()).toBe("/chat/88?axis=machine"),
    );
    const detail = await screen.findByTestId("embedded-session-detail");
    expect(detail.getAttribute("data-device-id")).toBe("1");
    expect(hostRow.getAttribute("aria-current")).toBe("true");
    expect(originRow.getAttribute("aria-current")).toBeNull();
  });

  it("刷新时历史记录里残留的派发种子不参与寻址：按地址重新认领", async () => {
    stubApi({ mirror: [], devices: [agentred] });
    // 浏览器刷新会保留 history.state：模拟派发时写进去的那份种子还在。
    render(
      <MemoryRouter
        initialEntries={[
          {
            pathname: `/chat/${CID}`,
            state: { deviceId: 1, title: "派发时的标题" },
          },
        ]}
      >
        <ThemeProvider>
          <LocationProbe />
          <Routes>
            <Route path="/chat/:conversationId?" element={<Chat />} />
          </Routes>
        </ThemeProvider>
      </MemoryRouter>,
    );

    // 镜像里没有、地址也没带 device：只能是「找不到」，不拿残留的机器顶上。
    await waitFor(() =>
      expect(screen.queryByTestId("embedded-session-detail")).toBeNull(),
    );
    expect(await screen.findByTestId("session-not-found")).toBeTruthy();
    expect(screen.queryByTestId("embedded-session-detail")).toBeNull();
  });
});

describe("对话页：左栏高亮跟着右栏走", () => {
  it("开「新对话」：上一条不再标成正开着的那一条", async () => {
    stubApi({ mirror: [mirrored()], devices: [agentred] });
    renderChat();

    fireEvent.click(await screen.findByRole("link", { name: /重构登录页/ }));
    await screen.findByTestId("embedded-session-detail");
    expect(
      screen
        .getByRole("link", { name: /重构登录页/ })
        .getAttribute("aria-current"),
    ).toBe("true");

    fireEvent.click(screen.getByRole("button", { name: "New conversation" }));
    await screen.findByTestId("draft-session");

    expect(
      screen
        .getByRole("link", { name: /重构登录页/ })
        .getAttribute("aria-current"),
    ).toBeNull();
  });
});

/**
 * 左列可拖拽调宽（本轮 UI/UX）。
 *
 * 320px 对两类人都不对：只列着几条短标题的人希望它让位给转录，而按项目分组、
 * 标题写满一行的人在 320px 里读到的全是省略号。这是个人偏好，不是能挑出一个
 * 正确值的参数——所以交给拖，并且记住。
 *
 * 拖拽本身（document 级监听、量程封顶、抬起才落盘）是共享包 ResizableSidebar
 * 的行为，钉在那边的用例里。这里只钉**这一页接对了**：起点、量程、持久化 key，
 * 以及那条手柄真的在左列上。
 */
describe("对话页左列可调宽", () => {
  beforeEach(() => localStorage.removeItem("agentre.sidebarWidth.chat"));
  afterEach(() => localStorage.removeItem("agentre.sidebarWidth.chat"));

  it("左列是带拖拽手柄的 aside，没拖过时 320px", async () => {
    stubApi();
    renderChat();

    const listCol = screen.getByTestId("chat-list-col");
    expect(listCol.tagName).toBe("ASIDE");
    expect(listCol.style.width).toBe("320px");

    const handle = within(listCol).getByRole("separator");
    expect(handle.getAttribute("aria-orientation")).toBe("vertical");
    // 量程要报得出来：拖到哪儿算到头，键盘/读屏用户不能只靠手感。
    expect(handle.getAttribute("aria-valuemin")).toBe("220");
    expect(handle.getAttribute("aria-valuemax")).toBe("640");
    expect(handle.getAttribute("aria-valuenow")).toBe("320");
  });

  it("上次拖到的宽度还在——换一页回来不用重拖一次", async () => {
    localStorage.setItem("agentre.sidebarWidth.chat", "460");
    stubApi();
    renderChat();

    expect(screen.getByTestId("chat-list-col").style.width).toBe("460px");
  });

  it("存坏的值不当真：越界的记录按量程收回来", async () => {
    localStorage.setItem("agentre.sidebarWidth.chat", "9999");
    stubApi();
    renderChat();

    expect(screen.getByTestId("chat-list-col").style.width).toBe("640px");
  });
});

/** 索引及账号级名单未完成时不展示分组结论。 */
describe("对话页：名单还没回来时不摆结论", () => {
  const ULID = "01M190XT33REGJEMH1NABCDEF";

  it("项目名单还悬着时索引不摆行：不写项目标识，也不把有项目的会话说成随手对话", async () => {
    let release: (() => void) | null = null;
    const held = new Promise<void>((r) => {
      release = r;
    });
    mockedApi.mockImplementation(async (path: string) => {
      if (path.startsWith("/v1/agent-sessions?")) {
        const params = new URLSearchParams(path.split("?")[1] ?? "");
        if (isIdlePageRequest(params)) return { total: 0, items: [] };
        indexRequests.push(params);
        const items = [mirrored({ project_sync_id: ULID })];
        return {
          total: items.length,
          groups: [{ scope: "time", total: items.length, items }],
        };
      }
      if (path === "/v1/devices") return { devices: [agentred] };
      if (path === "/v1/workspace/agents") return { agents };
      if (path === "/v1/workspace/projects") {
        await held;
        return {
          projects: [{ sync_id: ULID, name: "agentre-server", sort_order: 0 }],
        };
      }
      throw new Error("unexpected: " + path);
    });
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    // 索引已完成，项目名单仍在加载。
    await waitFor(() => expect(indexRequests.length).toBeGreaterThan(1));
    await act(async () => {
      await Promise.resolve();
    });
    expect(screen.queryByText(new RegExp(ULID))).toBeNull();
    expect(screen.queryByText("Quick chats")).toBeNull();
    expect(
      document.querySelector('[data-slot="session-row-skeleton"]'),
    ).toBeTruthy();

    await act(async () => {
      release?.();
      await held;
    });
    expect(await screen.findByText("agentre-server")).toBeTruthy();
    expect(screen.queryByText(new RegExp(ULID))).toBeNull();
  });

  it("设备名单还悬着时机器轴不摆组头：认不出的机器不算离线", async () => {
    let release: (() => void) | null = null;
    const held = new Promise<void>((r) => {
      release = r;
    });
    mockedApi.mockImplementation(async (path: string) => {
      if (path.startsWith("/v1/agent-sessions?")) {
        const params = new URLSearchParams(path.split("?")[1] ?? "");
        if (isIdlePageRequest(params)) return { total: 0, items: [] };
        indexRequests.push(params);
        const items = [mirrored()];
        return {
          total: items.length,
          groups: [{ scope: "time", total: items.length, items }],
        };
      }
      if (path === "/v1/devices") {
        await held;
        return { devices: [agentred] };
      }
      if (path === "/v1/workspace/agents") return { agents };
      if (path === "/v1/workspace/projects") return { projects: [] };
      throw new Error("unexpected: " + path);
    });
    relayByMachine({ "fp-1": [] });
    renderChat("/chat?axis=machine");

    await waitFor(() => expect(indexRequests.length).toBeGreaterThan(1));
    await act(async () => {
      await Promise.resolve();
    });
    // 设备名单未完成时不展示机器分组。
    expect(screen.queryByText("No conversations yet")).toBeNull();
    expect(screen.queryByText("Unknown machine")).toBeNull();
    expect(screen.queryByText("Offline")).toBeNull();
    expect(
      document.querySelector('[data-slot="session-row-skeleton"]'),
    ).toBeTruthy();

    await act(async () => {
      release?.();
      await held;
    });
    expect(await screen.findByText("书房小主机")).toBeTruthy();
    expect(screen.queryByText("Offline")).toBeNull();
  });

  it("哪几台机器要等下次上线才跟着删还没问出来时，删除确认不开", async () => {
    let release: (() => void) | null = null;
    const held = new Promise<void>((r) => {
      release = r;
    });
    mockedApi.mockImplementation(async (path: string) => {
      if (path.startsWith("/v1/agent-sessions?")) {
        const items = [mirrored({ project_sync_id: "p-1" })];
        return {
          total: items.length,
          groups: [{ scope: "time", total: items.length, items }],
        };
      }
      if (path === "/v1/devices") return { devices: [agentred] };
      if (path === "/v1/workspace/agents") return { agents };
      if (path.startsWith("/v1/workspace/projects/machines")) {
        await held;
        return {
          machines: [
            {
              device_id: 2,
              device_name: "公司 Mac mini",
              kind: "agentred",
              fingerprint: "fp-2",
              online: false,
              configured: true,
            },
          ],
        };
      }
      if (path === "/v1/workspace/projects")
        return {
          projects: [
            {
              sync_id: "p-1",
              name: "agentre-server",
              sort_order: 0,
              configured: true,
              members: [],
            },
          ],
        };
      throw new Error("unexpected: " + path);
    });
    mockUseRelay.mockReturnValue(connectedRelay());
    renderChat();

    await screen.findByText("agentre-server");
    fireEvent.pointerDown(screen.getByTestId("project-menu-p-1"), {
      button: 0,
      ctrlKey: false,
    });
    fireEvent.click(screen.getByTestId("project-menu-item-delete"));

    // 离线机器列表未完成时不展示确认框。
    await act(async () => {
      await Promise.resolve();
    });
    expect(screen.queryByTestId("delete-project-offline")).toBeNull();

    await act(async () => {
      release?.();
      await held;
    });
    const line = await screen.findByTestId("delete-project-offline");
    expect(line.textContent).toContain("公司 Mac mini");
  });
});

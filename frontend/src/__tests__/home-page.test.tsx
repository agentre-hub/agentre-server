/**
 * 首页（规格 2026-12-23-home-redesign「首页」）。
 *
 * 待处理那一半走真的 useAttentionItems：标题上的件数与导航上的数是不是同一个，只有真的
 * 数据路径答得出来。卡片自己的动作在共享包里测，按设备读取与提交在 attention-items。
 */
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { create } from "@bufbuild/protobuf";
import { rpcMethods } from "@agentre-hub/agentre-wire";
import { ThemeProvider, TouchProvider } from "@agentre-hub/agentre-ui";
import { IDBFactory, IDBKeyRange } from "fake-indexeddb";
import {
  MemoryRouter,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import AppShell from "@/components/AppShell";
import { useRelayChannel } from "@/hooks/use-relay";
import i18n from "@/i18n";
import {
  AccountChannelMirrorChanged,
  AccountChannelUsageUpdated,
  startAccountChannel,
} from "@/lib/accountChannel";
import { api } from "@/lib/api";
import {
  dispatchNewConversation,
  fetchDispatchPlan,
  type DispatchedSession,
} from "@/lib/dispatch";
import { draftStore, NEW_CONVERSATION_DRAFT_KEY } from "@/lib/drafts";
import { accountStore, bindAccount } from "@/lib/localStore";
import { resetLiveSessionsCache } from "@/lib/reviews";
import { ensureRelayTicket } from "@/lib/relayTicket";
import Chat from "@/pages/Chat";
import Home from "@/pages/Home";
import { makeReviewItem, makeReviewList } from "./review-fixtures";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn(() => ({ stop: () => {} })) };
});
vi.mock("@/lib/dispatch", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/dispatch")>();
  return {
    ...actual,
    fetchDispatchPlan: vi.fn(),
    dispatchNewConversation: vi.fn(),
  };
});
vi.mock("@/lib/relayTicket", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/relayTicket")>();
  return { ...actual, ensureRelayTicket: vi.fn() };
});
vi.mock("@/hooks/use-relay", () => ({ useRelayChannel: vi.fn() }));
vi.mock("@/lib/relayClientPool", () => ({
  acquireRelayClient: async () => ({
    client: {
      state: "connected",
      reopen: async () => {},
      request: async (_method: unknown, params: { conversationId: string }) =>
        create(rpcMethods.sessionPendingWaiters.response, {
          toolPermissions: [
            {
              requestId: `r-${params.conversationId}`,
              toolName: "Bash",
              input: new TextEncoder().encode('{"command":"make migrate"}'),
            },
          ],
        }),
    },
    release: () => {},
  }),
  withRelayClient: async () => {
    throw new Error("unused");
  },
  relayClientPool: { subscribeSignals: () => () => {} },
}));
// 对话页落地时交给详情的是什么，由这一层说；详情自己在 session-detail 里测。
vi.mock("@/components/session/ResolvedSessionDetail", () => ({
  default: (props: Record<string, unknown>) => (
    <pre data-testid="detail">{JSON.stringify(props)}</pre>
  ),
}));

const mockedApi = vi.mocked(api);
const g = globalThis as unknown as Record<string, unknown>;
const originalMatchMedia = window.matchMedia;

/** 本地时间的正午：「今天」两头都有余地。 */
const NOW = new Date(2026, 11, 24, 12, 0, 0).getTime();
const MIN = 60_000;
const at = (hour: number, minute = 0) =>
  new Date(2026, 11, 24, hour, minute).getTime();

type Row = Record<string, unknown> & { conversation_id: string };
function session(id: string, over: Record<string, unknown> = {}): Row {
  return {
    conversation_id: id,
    peer_fingerprint: "fp-web",
    device_fingerprint: "fp-build",
    title: `对话 ${id}`,
    agent_sync_id: "ag-1",
    project_sync_id: "p-1",
    backend_type: "claudecode",
    lifecycle_state: "idle",
    last_message_at: NOW - 10 * MIN,
    last_read_at: NOW,
    ...over,
  };
}
const waiting = (id: string, over = {}) =>
  session(id, { lifecycle_state: "running", waiting_for_input: true, ...over });
const running = (id: string, over = {}) =>
  session(id, { lifecycle_state: "running", ...over });
const unread = (id: string, over = {}) =>
  session(id, { last_read_at: 0, ...over });
/** 看过的、没在跑的。 */
const seen = (id: string, over = {}) => session(id, over);
const failed = (id: string, over = {}) =>
  unread(id, { lifecycle_state: "failed", ...over });

const device = (
  id: number,
  fingerprint: string,
  name: string,
  over: Record<string, unknown> = {},
) => ({
  id,
  fingerprint,
  name,
  display_name: "",
  kind: "agentred",
  online: true,
  status: 1,
  ...over,
});

const tokens = (input: number) => ({
  input,
  output: 0,
  cache_read: 0,
  cache_write: 0,
});
const usageReady = {
  status: "ready",
  overview: {
    empty: false,
    today: "2026-12-24",
    from: "2026-12-18",
    heatmap: [],
    days: [
      { day: "2026-12-18", main: tokens(4_000_000), subagent: tokens(0) },
      { day: "2026-12-23", main: tokens(1_000_000), subagent: tokens(0) },
      {
        day: "2026-12-24",
        main: tokens(2_000_000),
        subagent: tokens(500_000),
      },
    ],
    agents: [],
    projects: [],
    models: [],
    devices: [],
  },
};
const money = (cents: number) => ({
  usd: String(cents / 100),
  cents,
  under_one_cent: false,
});
const billReady = {
  status: "ready",
  bill: {
    month: "2026-12",
    this_month: "2026-12",
    first_month: "2026-12",
    from: "2026-12-01",
    to: "2026-12-24",
    total: money(18_250),
    providers: money(18_250),
    unbound: money(0),
    days: [],
    groups: [],
    agents: [],
    projects: [],
    devices: [],
  },
};

const statsReady = (over: Record<string, unknown> = {}) => ({
  activity_stats_enabled: true,
  scope: "full",
  time_zone: "Asia/Shanghai",
  summary: {
    conversations: 30,
    conversations_total: 486,
    streak_days: 12,
    longest_streak_days: 23,
    active_days: 7,
    window_days: 7,
    devices_online: 1,
    devices_total: 1,
  },
  heatmap: {
    from: "2025-12-25",
    to: "2026-12-24",
    days: [{ day: "2026-12-24", count: 4 }],
  },
  agents: [],
  backends: [],
  models: [],
  projects: [],
  ...over,
});
const noConversations = {
  ...statsReady().summary,
  conversations: 0,
  conversations_total: 0,
  streak_days: 0,
};

const automation = (id: string, name: string, cron = "", over = {}) => ({
  sync_id: id,
  name,
  enabled: true,
  schedule_enabled: cron !== "",
  schedule_cron: cron,
  schedule_timezone: Intl.DateTimeFormat().resolvedOptions().timeZone,
  ...over,
});

const world = {
  sessions: [] as Row[],
  devices: [] as ReturnType<typeof device>[],
  reviews: [] as ReturnType<typeof makeReviewItem>[],
  automations: [] as ReturnType<typeof automation>[],
  lastRuns: [] as Record<string, unknown>[],
  stats: statsReady() as unknown,
  usage: usageReady as unknown,
  bill: billReady as unknown,
  /** 这些路径取不到；写成 `路径?片段` 时只有带那一段的才取不到。 */
  fail: new Set<string>(),
  /** 这些路径一直不应答。 */
  hang: new Set<string>(),
};

const matches = (set: Set<string>, path: string) =>
  [...set].some((key) => {
    const [route, part] = key.split("?");
    return path.split("?")[0] === route && (!part || path.includes(part));
  });

function serve() {
  mockedApi.mockImplementation((async (path: string, init?: RequestInit) => {
    if (matches(world.hang, path)) return new Promise(() => {});
    if (matches(world.fail, path)) throw new Error("取不到 " + path);
    const [route, query] = path.split("?");
    const params = new URLSearchParams(query);
    const isRunning = (s: Row) =>
      s.lifecycle_state === "running" || !!s.bg_running;
    switch (route) {
      case "/v1/auth/me":
        return {
          user_id: 1,
          email: "dev@example.com",
          display_name: "Dev",
          avatar_url: "",
          github_login: "dev",
          csrf_token: "t",
        };
      case "/v1/agent-sessions": {
        const rows = world.sessions
          .filter((s) => params.get("filter") !== "running" || isRunning(s))
          .sort(
            (a, b) => Number(b.last_message_at) - Number(a.last_message_at),
          );
        return params.get("scope")
          ? {
              items: rows.slice(0, Number(params.get("limit") ?? 50)),
              total: rows.length,
            }
          : {
              total: rows.length,
              groups: rows.length
                ? [{ scope: "time", total: rows.length, items: rows }]
                : [],
            };
      }
      case "/v1/agent-sessions/attention-count": {
        const online = new Set(
          world.devices.filter((d) => d.online).map((d) => d.fingerprint),
        );
        const rows = world.sessions.filter((s) => s.waiting_for_input);
        return {
          needs_attention: rows.length,
          needs_attention_online: rows.filter((s) =>
            online.has(String(s.device_fingerprint)),
          ).length,
          unread: 0,
        };
      }
      case "/v1/agent-sessions/lookup":
        return { items: world.sessions };
      case "/v1/devices":
        return { devices: world.devices };
      case "/v1/workspace/agents":
        return {
          agents: [
            {
              sync_id: "ag-1",
              name: "后端工程师",
              runnable: true,
              engine: { sync_id: "e-1", name: "默认", runtime: "claudecode" },
              engine_follows: true,
            },
          ],
        };
      case "/v1/workspace/projects":
        return { projects: [{ sync_id: "p-1", name: "官网" }] };
      case "/v1/reviews":
        return makeReviewList(world.reviews);
      case "/v1/workspace/automations":
        return { automations: world.automations };
      case "/v1/automations/last-runs":
        return { runs: world.lastRuns };
      case "/v1/stats/overview":
        return world.stats;
      case "/v1/usage/overview":
        return world.usage;
      case "/v1/usage/bill":
        return world.bill;
      default:
        throw new Error(`unexpected: ${init?.method ?? "GET"} ${path}`);
    }
  }) as never);
}

const callsTo = (route: string, part = "") =>
  mockedApi.mock.calls.filter(
    ([p]) => String(p).split("?")[0] === route && String(p).includes(part),
  ).length;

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

function Probe() {
  const { pathname, search, state } = useLocation();
  const nav = useNavigate();
  return (
    <>
      <output data-testid="path">{pathname + search}</output>
      <output data-testid="state">{JSON.stringify(state)}</output>
      <button type="button" onClick={() => void nav(-1)}>
        go-back
      </button>
      <button type="button" onClick={() => void nav("/home")}>
        go-home
      </button>
    </>
  );
}

function renderHome({ phone = false, chat = false } = {}) {
  setPhone(phone);
  return render(
    <MemoryRouter initialEntries={["/home"]}>
      <ThemeProvider>
        <TouchProvider touch={phone}>
          <Probe />
          <Routes>
            <Route path="/home" element={<Home />} />
            {chat ? (
              <Route path="/chat/:conversationId?" element={<Chat />} />
            ) : null}
            <Route path="*" element={<AppShell>other page</AppShell>} />
          </Routes>
        </TouchProvider>
      </ThemeProvider>
    </MemoryRouter>,
  );
}

const path = () => screen.getByTestId("path").textContent;
const title = () => screen.getByRole("heading", { level: 1 });
const headline = (text: string) =>
  waitFor(() => expect(title().textContent).toContain(text));
const block = (name: string) => screen.findByRole("region", { name });
const noBlock = (name: string) =>
  expect(screen.queryByRole("region", { name })).toBeNull();
const hrefs = (root: HTMLElement) =>
  within(root)
    .getAllByRole("link")
    .map((a) => a.getAttribute("href"));
const rowHrefs = (root: HTMLElement) =>
  hrefs(root).filter((h) => /^\/chat\/./.test(h!));

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  await i18n.changeLanguage("zh-CN");
  localStorage.clear();
  g.indexedDB = new IDBFactory();
  g.IDBKeyRange = IDBKeyRange;
  bindAccount(1);
  resetLiveSessionsCache();
  Object.assign(world, {
    sessions: [],
    devices: [device(1, "fp-build", "构建服务器")],
    reviews: [],
    automations: [],
    lastRuns: [],
    stats: statsReady(),
    usage: usageReady,
    bill: billReady,
  });
  world.fail.clear();
  world.hang.clear();
  mockedApi.mockReset();
  serve();
  vi.mocked(fetchDispatchPlan).mockReset();
  vi.mocked(fetchDispatchPlan).mockReturnValue(new Promise(() => {}));
  vi.mocked(dispatchNewConversation).mockReset();
  vi.mocked(ensureRelayTicket).mockResolvedValue({} as never);
  vi.mocked(useRelayChannel).mockReturnValue({
    client: null,
    relayState: "disconnected",
  } as never);
});

afterEach(() => {
  bindAccount(null);
  delete g.indexedDB;
  window.matchMedia = originalMatchMedia;
  vi.useRealTimers();
});

describe("标题与待处理", () => {
  const busy = () => {
    world.devices = [
      device(1, "fp-build", "构建服务器"),
      device(2, "fp-home", "台式机", { online: false }),
    ];
    world.sessions = [
      waiting("w1"),
      waiting("w2"),
      waiting("away", { device_fingerprint: "fp-home" }),
      unread("u1"),
    ];
    world.reviews = [makeReviewItem({ needs_me: true })];
  };

  it("件数 = 在线设备上等我的对话 + 等我的审阅；离线的照列、不计，未读不算", async () => {
    busy();
    renderHome();
    await headline("3 件事等你");
    const queue = await screen.findByTestId("attention-queue");
    expect(queue.textContent).toContain("对话 away");
    fireEvent.click(within(queue).getByRole("button", { name: /对话 w1/ }));
    expect(await within(queue).findByText(/make migrate/)).toBeTruthy();
  });

  it("离开首页后，导航上的数与刚才的标题相同", async () => {
    busy();
    renderHome({ phone: true });
    await headline("3 件事等你");
    const nav = screen.getByRole("navigation", { name: "主导航" });
    expect(within(nav).getByRole("link", { name: /首页/ }).textContent).toBe(
      "首页",
    );
    fireEvent.click(within(nav).getByRole("link", { name: /看板/ }));
    await waitFor(() =>
      expect(
        within(screen.getByRole("navigation", { name: "主导航" })).getByRole(
          "link",
          { name: /首页/ },
        ).textContent,
      ).toContain("3 件事等你"),
    );
  });

  it("没有事：写「没有要处理的」，不画卡片", async () => {
    world.sessions = [seen("s1")];
    renderHome();
    await headline("没有要处理的");
    expect(screen.queryByTestId("attention-queue")).toBeNull();
  });

  it("超过 20 件：列 20 件，给「全部」", async () => {
    world.sessions = Array.from({ length: 23 }, (_, i) => waiting(`w${i}`));
    renderHome();
    await headline("23 件事等你");
    const all = screen.getByRole("link", { name: "全部待处理" });
    expect(all.getAttribute("href")).toBe("/chat");
  });

  it("点一件打开对话或审阅；返回回到首页", async () => {
    world.sessions = [waiting("w1")];
    renderHome();
    fireEvent.click(await screen.findByRole("button", { name: /对话 w1/ }));
    expect(path()).toBe("/chat/w1");
    expect(screen.getByTestId("state").textContent).toContain("/home");
    fireEvent.click(screen.getByText("go-back"));
    await headline("1 件事等你");
  });
});

describe("新结果与进行中", () => {
  const minutes = (n: number) => ({ last_message_at: NOW - n * MIN });

  it("新结果是出错没看过的与未读的，按活动时间倒序；桌面最多三条，更多给「全部」", async () => {
    world.sessions = [
      session("read", minutes(1)),
      failed("seen", { ...minutes(1), last_read_at: NOW }),
      unread("u1", minutes(2)),
      failed("bad", minutes(5)),
      unread("u2", minutes(8)),
      unread("u3", minutes(9)),
    ];
    renderHome();
    const results = await block("新结果");
    expect(rowHrefs(results)).toEqual(["/chat/u1", "/chat/bad", "/chat/u2"]);
    const bad = within(results).getByRole("link", { name: /对话 bad/ });
    expect(bad.textContent).toContain("出错");
    expect(bad.textContent).toContain("后端工程师 · 官网 · 构建服务器");
    expect(bad.textContent).toContain("5 分钟前");
    expect(
      within(results)
        .getByRole("link", { name: "全部新结果" })
        .getAttribute("href"),
    ).toBe("/chat");
    noBlock("进行中");
  });

  it("进行中含后台仍在工作的，不含等我的；「全部」去「运行中」", async () => {
    world.sessions = [
      waiting("w1"),
      running("r1", minutes(1)),
      session("bg", { ...minutes(2), bg_running: true }),
      running("r2", minutes(3)),
      running("r3", minutes(4)),
    ];
    renderHome();
    const live = await block("进行中");
    expect(rowHrefs(live)).toEqual(["/chat/r1", "/chat/bg", "/chat/r2"]);
    expect(
      within(live)
        .getByRole("link", { name: "全部进行中" })
        .getAttribute("href"),
    ).toBe("/chat?filter=running");
    noBlock("新结果");
  });

  it("「全部进行中」打开时筛选就在「运行中」；换了筛选，地址不再说运行中", async () => {
    world.sessions = [1, 2, 3, 4].map((n) => running(`r${n}`, minutes(n)));
    renderHome({ chat: true });
    fireEvent.click(
      await within(await block("进行中")).findByRole("link", {
        name: "全部进行中",
      }),
    );
    expect(path()).toBe("/chat?filter=running");
    // 对话页自己的列表读取按项目分组；不带筛选的一次都不该有。
    await waitFor(() =>
      expect(callsTo("/v1/agent-sessions", "axis=project")).toBeGreaterThan(0),
    );
    for (const [p] of mockedApi.mock.calls)
      if (String(p).includes("axis=project") && !String(p).includes("unread"))
        expect(String(p)).toContain("filter=running");
    fireEvent.click(await screen.findByRole("button", { name: /^全部/ }));
    await waitFor(() => expect(path()).toBe("/chat"));
  });

  it("不多时不给「全部」", async () => {
    world.sessions = [unread("u1")];
    renderHome();
    expect(hrefs(await block("新结果"))).toEqual(["/chat/u1"]);
  });

  it("手机：每行只有标题与时间或状态，最多五条，默认摊开、可以收起，收起后写几条出错", async () => {
    world.sessions = [
      ...[1, 2, 3, 4, 5].map((n) => unread(`u${n}`, minutes(n))),
      failed("bad", minutes(6)),
      running("r1", minutes(1)),
    ];
    renderHome({ phone: true });
    const results = await block("新结果");
    expect(rowHrefs(results)).toHaveLength(5);
    expect(
      within(results).getByRole("link", { name: "全部新结果" }),
    ).toBeTruthy();
    const row = within(results).getByRole("link", { name: /对话 u1/ });
    expect(row.textContent).toContain("1 分钟前");
    expect(row.textContent).not.toContain("后端工程师");

    const fold = within(results).getByRole("button", { name: /新结果/ });
    expect(fold.getAttribute("aria-expanded")).toBe("true");
    fireEvent.click(fold);
    expect(fold.getAttribute("aria-expanded")).toBe("false");
    expect(within(results).queryByRole("link")).toBeNull();
    expect(fold.textContent).toContain("1 条出错");

    // 去看一条再回来，收着的还是收着：位置才对得上。
    fireEvent.click(
      within(await block("进行中")).getByRole("link", { name: /对话 r1/ }),
    );
    expect(path()).toBe("/chat/r1");
    fireEvent.click(screen.getByText("go-back"));
    expect(
      within(await block("新结果"))
        .getByRole("button", { name: /新结果/ })
        .getAttribute("aria-expanded"),
    ).toBe("false");
  });

  it("去别的页的链接都带来处：手机上标记留在首页", async () => {
    world.sessions = [unread("u1")];
    renderHome({ phone: true });
    fireEvent.click(
      within(await block("新结果")).getByRole("link", { name: /对话 u1/ }),
    );
    expect(screen.getByTestId("state").textContent).toContain(
      '"phoneFrom":"/home"',
    );
  });
});

describe("设备与今天的自动化", () => {
  it("设备：在线的在前，写在跑几条，最多五台", async () => {
    world.devices = [
      device(1, "fp-off", "旧笔记本", { online: false }),
      device(2, "fp-build", "构建服务器"),
      device(3, "fp-3", "三号"),
      device(4, "fp-4", "四号"),
      device(5, "fp-5", "五号"),
      device(6, "fp-6", "六号"),
      device(7, "fp-cli", "命令行", { kind: "cli" }),
    ];
    world.sessions = [running("r1"), running("r2"), waiting("w1")];
    renderHome();
    const devices = await block("设备");
    await waitFor(() => expect(devices.textContent).toContain("2 条在跑"));
    const rows = within(devices).getAllByRole("listitem");
    expect(rows).toHaveLength(5);
    expect(rows[0].textContent).toContain("构建服务器");
    expect(devices.textContent).toContain("5/6");
    expect(devices.textContent).not.toContain("旧笔记本");
    expect(devices.textContent).not.toContain("命令行");
    expect(hrefs(devices)).toEqual(["/devices"]);
  });

  it("今天的自动化：跑过的写成功或失败，还没跑的写几点", async () => {
    world.automations = [
      automation("a1", "依赖更新检查", "0 18 * * *"),
      automation("a2", "每日构建报告", "0 9 * * *"),
      automation("a3", "清理旧分支", "0 3 * * *"),
      automation("a4", "停用的", "0 20 * * *", { enabled: false }),
      automation("a5", "昨天跑的"),
    ];
    world.lastRuns = [
      { automation_sync_id: "a2", status: "completed", fired_at: at(9) },
      { automation_sync_id: "a3", status: "script_failed", fired_at: at(3) },
      { automation_sync_id: "a5", status: "completed", fired_at: at(0) - 1 },
    ];
    renderHome();
    const autos = await block("今天的自动化");
    const rows = within(autos).getAllByRole("listitem");
    expect(rows.map((r) => r.textContent)).toEqual([
      "依赖更新检查18:00",
      "每日构建报告09:00",
      "清理旧分支03:00",
    ]);
    expect(within(rows[0]).getByRole("img", { name: "待运行" })).toBeTruthy();
    expect(within(rows[2]).getByRole("img", { name: "失败" })).toBeTruthy();
    expect(hrefs(autos)).toEqual(["/automations"]);
  });

  it("今天没有自动化就没有这一块", async () => {
    world.automations = [automation("a5", "没有计划")];
    renderHome();
    await block("设备");
    await waitFor(() => noBlock("今天的自动化"));
  });

  it("手机上内容够多时没有这两块，也不去读自动化", async () => {
    world.sessions = [unread("u1"), unread("u2"), running("r1")];
    world.automations = [automation("a1", "依赖更新检查", "0 18 * * *")];
    renderHome({ phone: true });
    await headline("没有要处理的");
    noBlock("设备");
    noBlock("今天的自动化");
    expect(callsTo("/v1/workspace/automations")).toBe(0);
  });
});

describe("活跃统计", () => {
  const STATS = "/home/stats";
  const PRIVACY = "/settings?section=privacy";
  const regions = () =>
    screen.getAllByRole("region").map((r) => r.getAttribute("aria-label"));
  const off = (over = {}) => {
    world.stats = statsReady({
      activity_stats_enabled: false,
      scope: "saved",
      ...over,
    });
    world.usage = { status: "not_enabled" };
    world.bill = { status: "not_enabled" };
  };
  /** 上了色的格子：有活动的那几天。 */
  const lit = (root: HTMLElement) =>
    root.querySelectorAll(
      '[data-testid="heat-cell"][data-level]:not([data-level="0"])',
    ).length;

  it("桌面：最后一块，热力图写近七天与连续天数，右边是近七天用量；悬停看那一天", async () => {
    world.automations = [automation("a1", "依赖更新检查", "0 18 * * *")];
    renderHome();
    const stats = await block("活跃统计");
    await within(stats).findByText("2.5M");
    await waitFor(() =>
      expect(stats.textContent).toContain("近 7 天 30 条对话 · 连续活跃 12 天"),
    );
    expect(within(stats).getByTestId("heatmap-grid")).toBeTruthy();
    expect(lit(stats)).toBe(1);
    expect(within(stats).getByTestId("heat-legend")).toBeTruthy();
    expect(stats.textContent).toContain("$182.50");
    const bars = within(stats).getAllByTestId("usage-week-bar");
    expect(bars).toHaveLength(7);
    fireEvent.mouseEnter(bars[0]);
    expect(within(stats).getByText("4.0M")).toBeTruthy();
    expect(hrefs(stats)).toEqual([STATS]);
    await block("今天的自动化");
    expect(regions().slice(-3)).toEqual(["设备", "今天的自动化", "活跃统计"]);
    noBlock("用量");
    expect(callsTo("/v1/usage/overview", "range=7d")).toBe(1);
    expect(callsTo("/v1/stats/overview", "range=7d")).toBe(1);
  });

  it.each([
    ["忙的时候", () => [waiting("w1"), unread("u1"), running("r1")]],
    ["内容少的时候", () => [seen("s1")]],
    ["一条对话都没有", () => []],
  ])("手机：%s都在最下面，只有热力图与一行数字", async (_name, rows) => {
    world.sessions = rows();
    renderHome({ phone: true });
    const stats = await block("活跃统计");
    await waitFor(() =>
      expect(stats.textContent).toContain(
        "连续 12 天今天 2.5M Token · 本月 $182.50",
      ),
    );
    await screen.findByRole("heading", { level: 1 });
    expect(regions().at(-1)).toBe("活跃统计");
    expect(within(stats).getByTestId("heatmap-grid")).toBeTruthy();
    expect(within(stats).queryByTestId("heat-legend")).toBeNull();
    expect(within(stats).queryAllByTestId("usage-week-bar")).toEqual([]);
    expect(stats.textContent).not.toContain("点一格");
    // 读屏与键盘只有「详情」一个去处；热力图整张可点，格子不进焦点顺序。
    expect(
      within(stats)
        .getAllByRole("link")
        .map((a) => a.getAttribute("aria-label")),
    ).toEqual(["活跃统计详情"]);
    expect(
      within(stats).getByTestId("heatmap-grid").closest("[inert]"),
    ).toBeTruthy();
    fireEvent.click(within(stats).getByTestId("heatmap-grid").closest("a")!);
    expect(path()).toBe(STATS);
    expect(screen.getByTestId("state").textContent).toBe(
      JSON.stringify({ phoneFrom: "/home" }),
    );
  });

  it("没开启但有存过的对话：热力图照画，说清还差什么，给去处", async () => {
    off();
    const view = renderHome();
    let stats = await block("活跃统计");
    const enable = await within(stats).findByRole("link", { name: "去开启" });
    expect(enable.getAttribute("href")).toBe(PRIVACY);
    expect(stats.textContent).toContain("只统计已保存到账号的对话");
    await waitFor(() => expect(lit(stats)).toBe(1));
    expect(stats.textContent).toContain("连续活跃 12 天");
    expect(stats.textContent).not.toContain("Token ·");
    view.unmount();

    renderHome({ phone: true });
    stats = await block("活跃统计");
    const link = await within(stats).findByRole("link", {
      name: "开启 Token 与费用统计",
    });
    expect(link.getAttribute("href")).toBe(PRIVACY);
    await waitFor(() => expect(stats.textContent).toContain("连续 12 天"));
  });

  it("没开启时本来就没有账单：它取不到不报错", async () => {
    off();
    world.fail.add("/v1/usage/bill");
    renderHome();
    const stats = await block("活跃统计");
    await within(stats).findByRole("link", { name: "去开启" });
    await waitFor(() => expect(lit(stats)).toBe(1));
    expect(callsTo("/v1/usage/bill")).toBe(1);
    expect(stats.textContent).not.toContain("没能读到用量");
    expect(within(stats).queryByRole("button", { name: "重试" })).toBeNull();
  });

  it.each([false, true])(
    "没开启也没有对话：只有一行，不画热力图（手机 %s）",
    async (phone) => {
      off({ summary: noConversations });
      renderHome({ phone });
      const stats = await block("活跃统计");
      await within(stats).findByText("还没开启活跃统计");
      expect(
        within(stats)
          .getByRole("link", { name: "去开启" })
          .getAttribute("href"),
      ).toBe(PRIVACY);
      expect(within(stats).queryByTestId("heatmap-grid")).toBeNull();
    },
  );

  it("开启了还没有数据：空的格子，数字是 0", async () => {
    world.stats = statsReady({
      summary: noConversations,
      heatmap: { from: "2025-12-25", to: "2026-12-24", days: [] },
    });
    renderHome();
    const stats = await block("活跃统计");
    await waitFor(() =>
      expect(stats.textContent).toContain("近 7 天 0 条对话 · 连续活跃 0 天"),
    );
    expect(lit(stats)).toBe(0);
  });

  it("还没取到：先画没有颜色的格子，不写数字", async () => {
    world.hang.add("/v1/stats/overview");
    world.hang.add("/v1/usage/overview");
    renderHome();
    const stats = await block("活跃统计");
    expect(within(stats).getByTestId("heatmap-grid")).toBeTruthy();
    expect(lit(stats)).toBe(0);
    expect(stats.textContent).not.toMatch(/条对话|天 0|Token/);
  });

  it.each([false, true])(
    "只有本月费用还没取到：别的数照写，那一处是骨架（手机 %s）",
    async (phone) => {
      world.hang.add("/v1/usage/bill");
      renderHome({ phone });
      const stats = await block("活跃统计");
      await waitFor(() => expect(stats.textContent).toMatch(/连续.*2\.5M/));
      expect(stats.textContent).toContain("本月");
      expect(stats.textContent).not.toContain("$");
      expect(stats.querySelectorAll(".animate-pulse")).toHaveLength(1);
    },
  );

  it.each([
    ["热力图", "/v1/stats/overview", "没能读到活跃情况", "2.5M", "连续"],
    ["用量", "/v1/usage/overview", "没能读到用量", "连续", "2.5M"],
  ])(
    "%s取不到：另一半照常，不写成 0，可以重试",
    async (_name, route, message, kept, lost) => {
      for (const phone of [false, true]) {
        world.fail.add(route);
        const view = renderHome({ phone });
        const stats = await block("活跃统计");
        const retry = await within(stats).findByRole("button", {
          name: "重试",
        });
        expect(stats.textContent).toContain(message);
        await waitFor(() => expect(stats.textContent).toContain(kept));
        expect(stats.textContent).not.toContain(lost);
        world.fail.clear();
        fireEvent.click(retry);
        await waitFor(() => expect(stats.textContent).toContain(lost));
        expect(
          within(stats).queryByRole("button", { name: "重试" }),
        ).toBeNull();
        view.unmount();
      }
    },
  );

  describe("有变化就自动更新", () => {
    const signal = (type: string) =>
      act(() =>
        vi.mocked(startAccountChannel).mock.calls.at(-1)![0].onRefresh(type),
      );
    const streak = (days: number) => ({
      summary: { ...statsReady().summary, streak_days: days },
    });

    it("开启时跟着用量更新；会话镜像变了数字不会变，不重取", async () => {
      renderHome();
      const stats = await block("活跃统计");
      await waitFor(() =>
        expect(stats.textContent).toContain("连续活跃 12 天"),
      );
      const asked = callsTo("/v1/stats/overview");
      signal(AccountChannelMirrorChanged);
      expect(callsTo("/v1/stats/overview")).toBe(asked);

      world.stats = statsReady(streak(13));
      signal(AccountChannelUsageUpdated);
      await waitFor(() =>
        expect(stats.textContent).toContain("连续活跃 13 天"),
      );
    });

    it("没开启时数的是存过的对话，跟着会话镜像更新", async () => {
      off();
      renderHome();
      const stats = await block("活跃统计");
      await waitFor(() =>
        expect(stats.textContent).toContain("连续活跃 12 天"),
      );
      off(streak(13));
      signal(AccountChannelMirrorChanged);
      await waitFor(() =>
        expect(stats.textContent).toContain("连续活跃 13 天"),
      );
    });
  });
});

describe("内容少的时候", () => {
  const many = (n: number) =>
    Array.from({ length: n }, (_, i) =>
      seen(`s${i + 1}`, { last_message_at: NOW - (i + 1) * 60 * MIN }),
    );
  const ids = (from: number, to: number) =>
    Array.from({ length: to - from + 1 }, (_, i) => `/chat/s${from + i}`);

  it("只有事等我：旁边补最近对话，最多五条，不含等我的", async () => {
    world.sessions = [waiting("w1"), ...many(9)];
    renderHome();
    await headline("1 件事等你");
    const recent = await block("最近对话");
    expect(rowHrefs(recent)).toEqual(ids(1, 5));
    expect(
      within(recent).getByRole("link", { name: "全部对话" }).textContent,
    ).toBe("全部");
  });

  it("什么都没有：最近对话最多八条；手机五条，不能收起", async () => {
    world.sessions = many(9);
    const view = renderHome();
    await headline("没有要处理的");
    expect(rowHrefs(await block("最近对话"))).toEqual(ids(1, 8));
    view.unmount();

    renderHome({ phone: true });
    const recent = await block("最近对话");
    expect(rowHrefs(recent)).toEqual(ids(1, 5));
    expect(within(recent).queryByRole("button")).toBeNull();
  });

  it("新结果与进行中合计不到三条才补，三块合计五条", async () => {
    world.sessions = [unread("u1"), running("r1"), ...many(9)];
    const view = renderHome();
    expect(rowHrefs(await block("最近对话"))).toEqual(ids(1, 3));
    expect(rowHrefs(await block("新结果"))).toEqual(["/chat/u1"]);
    expect(rowHrefs(await block("进行中"))).toEqual(["/chat/r1"]);
    view.unmount();

    world.sessions = [unread("u1"), running("r1"), running("r2"), ...many(9)];
    renderHome();
    await waitFor(async () =>
      expect(rowHrefs(await block("进行中"))).toHaveLength(2),
    );
    noBlock("最近对话");
  });

  it("进行中还没读到：先不摆最近对话", async () => {
    world.sessions = many(3);
    world.hang.add("/v1/agent-sessions?filter=running");
    renderHome();
    await waitFor(() =>
      expect(callsTo("/v1/agent-sessions", "filter=all")).toBeGreaterThan(0),
    );
    await block("设备");
    await act(async () => {});
    noBlock("最近对话");
  });

  it("手机：待处理没有可列的，补自动化与设备，排在活跃统计上面", async () => {
    world.automations = [automation("a1", "依赖更新检查", "0 18 * * *")];
    world.sessions = many(2);
    renderHome({ phone: true });
    await block("今天的自动化");
    await block("设备");
    expect(
      screen.getAllByRole("region").map((r) => r.getAttribute("aria-label")),
    ).toEqual(["最近对话", "今天的自动化", "设备", "活跃统计"]);
  });

  it("手机：有事等我时只补最近对话，设备与自动化不摆也不读", async () => {
    world.sessions = [waiting("w1"), ...many(2)];
    renderHome({ phone: true });
    await headline("1 件事等你");
    await block("最近对话");
    noBlock("设备");
    noBlock("今天的自动化");
    expect(callsTo("/v1/workspace/automations")).toBe(0);
  });

  it("一条对话都没有：输入框展开、聚焦、不收起，不写「没有要处理的」", async () => {
    renderHome();
    await headline("要做什么？");
    const editor = await waitFor(() => {
      const el = document.querySelector<HTMLElement>(
        '[data-testid="session-detail-composer"] .ProseMirror',
      );
      expect(el).toBeTruthy();
      return el!;
    });
    await waitFor(() => expect(document.activeElement).toBe(editor));
    fireEvent.keyDown(editor, { key: "Escape", keyCode: 27 });
    fireEvent.pointerDown(document.body);
    expect(editor.isConnected).toBe(true);
    expect(document.body.textContent).not.toContain("没有要处理的");
    noBlock("最近对话");
    await block("设备");
    await block("活跃统计");
  });

  it("新账号写到一半时有了第一条对话：输入框与写的字都不动", async () => {
    renderHome();
    await headline("要做什么？");
    const find = () =>
      document.querySelector<
        HTMLElement & {
          editor?: { commands: { setContent: (v: string) => void } };
        }
      >('[data-testid="session-detail-composer"] .ProseMirror');
    await waitFor(() => expect(find()).toBeTruthy());
    const editor = find()!;
    act(() => {
      editor.editor?.commands.setContent("<p>写到一半</p>");
    });

    world.sessions = [running("r1")];
    act(() =>
      vi
        .mocked(startAccountChannel)
        .mock.calls.at(-1)![0]
        .onRefresh(AccountChannelMirrorChanged),
    );
    await headline("没有要处理的");
    await block("进行中");
    expect(find()).toBe(editor);
    expect(editor.textContent).toContain("写到一半");
  });

  it("手机上一条对话都没有：写「还没有对话」，那一行照常打开新建对话页", async () => {
    renderHome({ phone: true });
    await headline("还没有对话");
    fireEvent.click(screen.getByTestId("new-conversation-entry"));
    expect(path()).toBe("/chat?compose=1");
  });

  it("本机存的上一份说没有不算数；读不到时也不当成新账号", async () => {
    await accountStore.put("roster-recent-sessions", "latest", []);
    world.fail.add("/v1/agent-sessions?filter=all");
    renderHome();
    await within(await block("新结果")).findByRole("button", { name: "重试" });
    await headline("没有要处理的");
  });
});

describe("各种状态", () => {
  it("第一次加载：骨架，不先说「没有要处理的」；要做什么照常可用", async () => {
    world.hang.add("/v1/agent-sessions");
    renderHome();
    expect(await screen.findByTestId("new-conversation-entry")).toBeTruthy();
    await screen.findByTestId("home-loading");
    await act(async () => {});
    expect(title().getAttribute("aria-busy")).toBe("true");
    expect(document.body.textContent).not.toContain("没有要处理的");
  });

  it("审阅先到、对话后到：等两边都有结果再摆，摊开的总是最上面那一件", async () => {
    world.sessions = [waiting("w1", { last_message_at: NOW })];
    world.reviews = [
      makeReviewItem({
        needs_me: true,
        title: "看看分支",
        updatetime: NOW - 60 * MIN,
      }),
    ];
    const answer = mockedApi.getMockImplementation()!;
    let release = () => {};
    const held = new Promise<void>((go) => (release = go));
    mockedApi.mockImplementation((async (p: string, init?: RequestInit) => {
      if (p.includes("filter=running")) await held;
      return answer(p, init);
    }) as never);
    renderHome();
    await waitFor(() => expect(callsTo("/v1/reviews")).toBeGreaterThan(0));
    await act(async () => {});
    expect(screen.queryByTestId("attention-queue")).toBeNull();
    expect(screen.getByTestId("home-loading")).toBeTruthy();

    release();
    const queue = await screen.findByTestId("attention-queue");
    expect(await within(queue).findByText(/make migrate/)).toBeTruthy();
    expect(within(queue).queryByRole("button", { name: "去审阅" })).toBeNull();
  });

  it("有上次的内容：先摆上次的，标明正在更新，确认之前不能批准", async () => {
    await accountStore.put("roster-waiting-sessions", "latest", {
      rows: [waiting("w1")],
      complete: true,
    });
    await accountStore.put("roster-devices", "latest", world.devices);
    await accountStore.put("attention-details", "latest", {
      w1: {
        kind: "permission",
        requestId: "r-w1",
        toolName: "Bash",
        toolInput: { command: "make migrate" },
      },
    });
    world.hang.add("/v1/agent-sessions");
    renderHome();
    const queue = await screen.findByTestId("attention-queue");
    expect(await screen.findByText("正在更新")).toBeTruthy();
    expect(title().textContent).not.toMatch(/\d/);
    const allow = within(queue).queryByRole("button", { name: /允许/ });
    expect(allow === null || allow.hasAttribute("disabled")).toBe(true);
  });

  it("对话取不到：说原因、可重试，审阅照常显示，标题不写件数", async () => {
    world.sessions = [waiting("w1")];
    world.reviews = [makeReviewItem({ needs_me: true, title: "看看分支" })];
    world.fail.add("/v1/agent-sessions?filter=running");
    renderHome();
    const queue = await screen.findByTestId("attention-queue");
    expect(queue.textContent).toContain("看看分支");
    const failure = await screen.findByTestId("home-attention-failed");
    expect(failure.textContent).toContain("没能读到等你处理的对话");
    expect(title().textContent).toBe("待处理");

    world.fail.clear();
    fireEvent.click(within(failure).getByRole("button", { name: "重试" }));
    await headline("2 件事等你");
    expect(screen.queryByTestId("home-attention-failed")).toBeNull();
  });

  it("审阅取不到：对话照常显示", async () => {
    world.sessions = [waiting("w1")];
    world.fail.add("/v1/reviews");
    renderHome();
    expect(
      (await screen.findByTestId("home-attention-failed")).textContent,
    ).toContain("没能读到等你处理的审阅");
    expect(screen.getByTestId("attention-queue").textContent).toContain(
      "对话 w1",
    );
  });

  it.each([
    ["新结果", "/v1/agent-sessions?filter=all"],
    ["今天的自动化", "/v1/automations/last-runs"],
    ["活跃统计", "/v1/usage/overview"],
  ])("%s 取不到只影响它自己，可以重试", async (name, route) => {
    world.sessions = [unread("u1"), running("r1")];
    world.automations = [automation("a1", "依赖更新检查", "0 18 * * *")];
    world.fail.add(route);
    renderHome();
    const broken = await block(name);
    const retry = await within(broken).findByRole("button", { name: "重试" });
    for (const other of [
      "进行中",
      "新结果",
      "今天的自动化",
      "活跃统计",
      "设备",
    ]) {
      if (other === name) continue;
      expect(
        within(await block(other)).queryByRole("button", { name: "重试" }),
      ).toBeNull();
    }
    world.fail.clear();
    fireEvent.click(retry);
    await waitFor(() =>
      expect(within(broken).queryByRole("button", { name: "重试" })).toBeNull(),
    );
  });

  it("没有设备：只有「先连上一台设备」与「添加设备」", async () => {
    world.devices = [device(9, "fp-cli", "命令行", { kind: "cli" })];
    world.sessions = [unread("u1")];
    renderHome();
    await headline("先连上一台设备");
    expect(
      screen.getByRole("link", { name: "添加设备" }).getAttribute("href"),
    ).toBe("/devices");
    expect(screen.queryByTestId("new-conversation-entry")).toBeNull();
    noBlock("新结果");
    noBlock("设备");
    noBlock("活跃统计");
  });
});

describe("要做什么", () => {
  beforeEach(() => {
    world.sessions = [seen("s1")];
  });
  const editable = () =>
    document.querySelector<
      HTMLElement & {
        editor?: { commands: { setContent: (v: string) => void } };
      }
    >('[data-testid="session-detail-composer"] .ProseMirror');
  const started: DispatchedSession = {
    conversationId: "99",
    deviceId: 1,
    deviceFingerprint: "fp-build",
    peerFingerprint: "fp-web",
    title: "改登录页",
    userText: "把登录页改成蓝色",
    modelPinned: false,
    reasoningEffortPinned: true,
    savedToAccount: true,
  };
  const plan = {
    agent_sync_id: "ag-1",
    found: true,
    chosen_by: "account_order",
    engine: { sync_id: "e-1", name: "默认", runtime: "claudecode" },
    devices: [],
    projects: [],
    chosen: {
      device_fingerprint: "fp-build",
      device_id: 1,
      device_name: "构建服务器",
      kind: "agentred",
      engine_sync_id: "e-1",
      runtime: "claudecode",
    },
  };

  async function submit() {
    fireEvent.click(await screen.findByTestId("new-conversation-entry"));
    await waitFor(() => expect(editable()).toBeTruthy());
    act(() => {
      editable()!.editor?.commands.setContent("<p>把登录页改成蓝色</p>");
    });
    const button = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(button.hasAttribute("disabled")).toBe(false));
    fireEvent.click(button);
  }
  async function send() {
    await submit();
    return waitFor(
      () =>
        JSON.parse(
          screen.getByTestId("detail").textContent ?? "null",
        ) as Record<string, never>,
    );
  }

  it("发出后进入那条对话，带着标题、刚说的话、Agent 与没钉住的模型；返回回到首页", async () => {
    vi.mocked(fetchDispatchPlan).mockResolvedValue(plan as never);
    vi.mocked(dispatchNewConversation).mockResolvedValue(started);
    renderHome({ chat: true });
    const detail = await send();
    expect(path()).toBe("/chat/99");
    expect(detail).toMatchObject({
      conversationId: "99",
      seed: { deviceId: 1, peerFingerprint: "fp-web" },
      initialTitle: "改登录页",
      initialUserText: "把登录页改成蓝色",
      initialAgent: { sync_id: "ag-1" },
    });
    expect(detail.initialModelNote).toBeTruthy();
    expect(detail.initialEffortNote).toBeUndefined();
    fireEvent.click(screen.getByText("go-back"));
    await headline("没有要处理的");
  });

  it("没存进账号：带上设备打开，并在对话列表里说明、给重试", async () => {
    vi.mocked(fetchDispatchPlan).mockResolvedValue(plan as never);
    vi.mocked(dispatchNewConversation).mockResolvedValue({
      ...started,
      savedToAccount: false,
    });
    renderHome({ chat: true });
    await send();
    expect(path()).toBe("/chat/99?device=1");
    expect(await screen.findByTestId("index-save-error")).toBeTruthy();
  });

  it("正在发出时去了别的页：发成了不把人拉走，没发成那句话留作草稿", async () => {
    vi.mocked(fetchDispatchPlan).mockResolvedValue(plan as never);
    const leaveWhileSending = async () => {
      let settle!: {
        resolve: (value: DispatchedSession) => void;
        reject: (reason: Error) => void;
      };
      vi.mocked(dispatchNewConversation).mockReset();
      vi.mocked(dispatchNewConversation).mockReturnValue(
        new Promise((resolve, reject) => {
          settle = { resolve, reject };
        }),
      );
      await submit();
      await waitFor(() => expect(dispatchNewConversation).toHaveBeenCalled());
      fireEvent.click(screen.getByRole("link", { name: /^看板/ }));
      expect(path()).toBe("/issues");
      return settle;
    };
    renderHome({ chat: true });

    const first = await leaveWhileSending();
    await act(async () => first.resolve(started));
    expect(path()).toBe("/issues");

    fireEvent.click(screen.getByText("go-home"));
    const second = await leaveWhileSending();
    await act(async () => second.reject(new Error("relay down")));
    await waitFor(async () =>
      expect((await draftStore.get(NEW_CONVERSATION_DRAFT_KEY))?.text).toBe(
        "把登录页改成蓝色",
      ),
    );
    expect(path()).toBe("/issues");
  });

  it("从项目列表里新建项目：对话框开着时输入框不收", async () => {
    renderHome();
    fireEvent.click(await screen.findByTestId("new-conversation-entry"));
    await waitFor(() => expect(editable()).toBeTruthy());
    fireEvent.click(screen.getByRole("button", { name: /^项目/ }));
    fireEvent.click(await screen.findByRole("button", { name: "新建项目" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.pointerDown(dialog);
    act(() => within(dialog).getAllByRole("textbox")[0].focus());
    expect(editable()).toBeTruthy();
  });
});

describe("返回时的位置（桌面宽度）", () => {
  it("系统返回回到原来的位置；重新点进来从头开始", async () => {
    world.sessions = [unread("u1")];
    renderHome();
    const link = () =>
      block("新结果").then((b) =>
        within(b).getByRole("link", { name: /对话 u1/ }),
      );
    const tall = () => {
      const main = screen.getByRole("main");
      Object.defineProperty(main, "scrollHeight", {
        configurable: true,
        value: 2000,
      });
      return main;
    };
    await link();
    const main = tall();
    main.scrollTop = 300;
    fireEvent.scroll(main);
    fireEvent.click(await link());
    const proto = Object.getOwnPropertyDescriptor(
      Element.prototype,
      "scrollHeight",
    )!;
    Object.defineProperty(Element.prototype, "scrollHeight", {
      configurable: true,
      get: () => 2000,
    });
    try {
      fireEvent.click(screen.getByText("go-back"));
      await link();
      await waitFor(() => expect(screen.getByRole("main").scrollTop).toBe(300));
      fireEvent.click(await link());
      fireEvent.click(screen.getByText("go-home"));
      await link();
      expect(screen.getByRole("main").scrollTop).toBe(0);
    } finally {
      Object.defineProperty(Element.prototype, "scrollHeight", proto);
    }
  });
});

describe("手机页头", () => {
  it("首页没有页头条，第一行就是「要做什么？」；底部菜单照常", async () => {
    renderHome({ phone: true });
    await screen.findByTestId("new-conversation-entry");
    expect(screen.queryByTestId("app-topbar")).toBeNull();
    expect(screen.getByRole("navigation", { name: "主导航" })).toBeTruthy();
  });
});

/**
 * 从 web 发起新对话（R15 / R16 / R17，测试接缝 8 的 web 侧）。
 *
 * 形态是「挑一个 Agent → 一条还没发第一句的对话」，不再是三步弹层：
 *   - R15：派发计划按序逐档给出原因；一档都不可用时不静默失败，逐档摆出来。
 *   - R17：发起前就说明 org / subagent / hook 在这个目标下能不能用——不是等
 *     工具调用失败了才报错。
 *   - R16：派发成功后这条已进账号，直接去读它的实时流——桌面就地换右栏，
 *     移动端没有第二栏可落，才跳到会话页。
 *   - 「在哪台机器上跑」挑定一档后，计划必须**按那一档**重取（指纹与 cwd 只在
 *     chosen 上），挑中的档跑不了时不回落。
 *   - 还没发出去时左栏不多出任何一行：它还不是一条会话。
 */
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  AccountChannelDevicePresence,
  AccountChannelSyncVersion,
  ErrCodeProtocolVersion,
  rpcMethods,
} from "@agentre-hub/agentre-wire";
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

import { startAccountChannel } from "@/lib/accountChannel";
import { ApiError, ApiTimeoutError, api } from "@/lib/api";
import { listCLIModelsOn } from "@/lib/cliModels";
import {
  DispatchRunError,
  DispatchTimeoutError,
  dispatchNewConversation,
  fetchDispatchPlan,
  type DispatchPlan,
} from "@/lib/dispatch";
import { readRecentAgents } from "@/lib/recentAgents";
import { ensureRelayTicket } from "@/lib/relayTicket";
import { RelayError, relayRequestTimeoutError } from "@/lib/relayClient";
import { installClipboard, restoreClipboardEnv } from "@/test/clipboard";
import { useRelayChannel } from "@/hooks/use-relay";
import i18n from "@/i18n";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import Chat from "@/pages/Chat";
import { NewConversationPane } from "@/components/session/newconv/NewConversationPane";
import { ProjectAgentPane } from "@/components/session/newconv/ProjectAgentPane";
import type {
  NewConvAgent,
  NewConvProject,
} from "@/components/session/newconv/types";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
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
vi.mock("@/lib/cliModels", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/cliModels")>();
  return { ...actual, listCLIModelsOn: vi.fn() };
});
vi.mock("@/hooks/use-relay", () => ({ useRelayChannel: vi.fn() }));
// 账号级实时通道自己要取一张票据（它就是靠票据接入的）。这个文件断言的是**挑
// Agent 那条路**不取票据，所以把通道挡在外面，别让它替被测的那条路背锅。
vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn(() => ({ stop: () => {} })) };
});

const mockedApi = vi.mocked(api);
const mockFetchPlan = vi.mocked(fetchDispatchPlan);
const mockDispatch = vi.mocked(dispatchNewConversation);
const mockEnsureRelayTicket = vi.mocked(ensureRelayTicket);
const mockUseRelay = vi.mocked(useRelayChannel);

const agents = [
  {
    sync_id: "agent-1",
    name: "Backend Agent",
    avatar_color: "agent-1",
    // Agent 自己选的图标键（共享包 org/icon-registry 的 key）。
    avatar_icon: "bot",
    project_sync_ids: ["proj-1"],
    runnable: true,
    engine: { sync_id: "p-1", name: "Claude work", runtime: "claudecode" },
    engine_follows: true,
  },
  {
    sync_id: "agent-2",
    name: "Docs Agent",
    avatar_color: "agent-11",
    project_sync_ids: ["proj-root"],
    runnable: false,
    engine: { sync_id: "p-1", name: "Claude work", runtime: "claudecode" },
    engine_follows: true,
  },
];

/**
 * 预设头像那一组用的 Agent 名单（共享包 bf46e288，规格 2026-11-02「预置头像」）：
 * 认得出的预设、图标词表里的 key、认不出的预设 key 各一个。
 */
const presetAgents = [
  { ...agents[0], avatar_icon: "preset:agent-tester" },
  {
    ...agents[1],
    avatar_icon: "terminal",
    runnable: true,
    project_sync_ids: ["proj-1"],
  },
  {
    ...agents[1],
    sync_id: "agent-3",
    name: "Ghost Agent",
    avatar_icon: "preset:nope",
    project_sync_ids: ["proj-1"],
  },
];

const projects = [
  {
    sync_id: "proj-root",
    name: "agentre-server",
    color: "agent-1",
    configured: true,
    members: [],
  },
  {
    sync_id: "proj-1",
    name: "frontend",
    color: "agent-1",
    parent_sync_id: "proj-root",
    configured: true,
    members: [{ sync_id: "pa-1", agent_sync_id: "agent-1" }],
  },
];

function reason(code: string, extra: Record<string, unknown> = {}) {
  return {
    code,
    last_seen: 0,
    runtime: "",
    labels: [],
    project: "",
    provider: "",
    engine: "",
    ...extra,
  };
}

/** GET /v1/workspace/dispatch-target 的应答：按派发顺序逐台判定，选中 Study Mini。 */
const availablePlan: DispatchPlan = {
  agent_sync_id: "agent-1",
  found: true,
  chosen_by: "account_order",
  engine: { sync_id: "p-1", name: "Claude work", runtime: "claudecode" },
  devices: [
    {
      device_id: 20,
      device_fingerprint: "fp-a",
      device_name: "Study Mini",
      kind: "agentred",
      eligible: true,
      chosen: true,
      reason: reason(""),
    },
    {
      device_id: 21,
      device_fingerprint: "fp-b",
      device_name: "MacBook Pro",
      kind: "agentred",
      eligible: true,
      chosen: false,
      reason: reason(""),
    },
  ],
  chosen: {
    device_fingerprint: "fp-a",
    device_id: 20,
    device_name: "Study Mini",
    kind: "agentred",
    engine_sync_id: "p-1",
    runtime: "claudecode",
  },
  projects: [{ sync_id: "proj-1", name: "frontend", configured: true }],
};

/** 手动挑了 MacBook Pro 之后服务端重算的那一份。 */
const pickedPlan: DispatchPlan = {
  ...availablePlan,
  chosen_by: "manual",
  devices: availablePlan.devices.map((d) => ({
    ...d,
    chosen: d.device_fingerprint === "fp-b",
  })),
  chosen: {
    device_fingerprint: "fp-b",
    device_id: 21,
    device_name: "MacBook Pro",
    kind: "agentred",
    engine_sync_id: "p-1",
    runtime: "claudecode",
  },
};

const allUnavailablePlan: DispatchPlan = {
  agent_sync_id: "agent-2",
  found: false,
  engine: { sync_id: "p-1", name: "Claude work", runtime: "claudecode" },
  devices: [
    {
      device_id: 22,
      device_fingerprint: "fp-c",
      device_name: "Home desktop",
      kind: "desktop",
      eligible: false,
      chosen: false,
      reason: reason("not_paired"),
    },
    {
      device_id: 21,
      device_fingerprint: "fp-d",
      device_name: "Office Mac mini",
      kind: "agentred",
      eligible: false,
      chosen: false,
      reason: reason("offline"),
    },
    {
      device_id: 23,
      device_fingerprint: "fp-e",
      device_name: "Lab box",
      kind: "agentred",
      eligible: false,
      chosen: false,
      reason: reason("runtime_missing", { runtime: "claudecode" }),
    },
  ],
  chosen: null,
  projects: [],
};

const relayTicket = {
  peerFingerprint: "fp-web",
  clientName: "Chrome · macOS",
  accessToken: "web-jwt",
  expiresAt: Date.now() + 120_000,
};

/** 账号里镜像着的一条真实会话（左栏据此列出一行）。 */
const mirroredSession = {
  peer_fingerprint: "fp-a",
  // 承载它的那台机器：索引行按这一维认设备（详情要连的就是它）。服务端从保存名单
  // 投影出来，每一条镜像行上都有。
  device_fingerprint: "fp-a",
  conversation_id: "42",
  title: "重构登录页",
  agent_sync_id: "agent-1",
  backend_type: "claudecode",
  lifecycle_state: "idle",
  last_message_at: 1754800000000,
};

function stubReads(
  over: Record<string, unknown> = {},
  sessions: unknown[] = [],
  /** 这一条用例要的 Agent 名单。默认就是上面那份（上一个参数已占着会话行）。 */
  agentRows: unknown[] = agents,
) {
  mockedApi.mockImplementation(async (path: string) => {
    if (path.startsWith("/v1/agent-sessions?"))
      return {
        total: sessions.length,
        groups: sessions.length
          ? [{ scope: "time", total: sessions.length, items: sessions }]
          : [],
      };
    // 设备名单与「账号里保存过几条对话」无关：派发计划里那台机器本来就在账号下，
    // 详情页要靠这一份认出承载它的是谁（认不出就整屏只剩一条「读不到设备」）。
    if (path === "/v1/devices")
      return {
        devices: [
          {
            id: 20,
            name: "Study Mini",
            kind: "agentred",
            fingerprint: "fp-a",
            online: true,
            status: 1,
          },
        ],
      };
    if (path.startsWith("/v1/workspace/agents")) return { agents: agentRows };
    if (path.startsWith("/v1/workspace/projects")) return { projects };
    for (const [prefix, value] of Object.entries(over)) {
      if (path.startsWith(prefix)) return value;
    }
    throw new Error("unexpected: " + path);
  });
}

/** MemoryRouter 不碰 `window.location`，要读地址就得在 router 里问。 */
function LocationProbe() {
  const location = useLocation();
  return (
    <>
      <p data-testid="location-path">{location.pathname}</p>
      <p data-testid="location-search">{location.search}</p>
    </>
  );
}

function currentPath(): string {
  return screen.getByTestId("location-path").textContent ?? "";
}

function currentSearch(): string {
  return screen.getByTestId("location-search").textContent ?? "";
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

/** 走到「一条还没发第一句的对话」：点当前形态的新建入口 → 挑第一个 Agent。 */
async function openDraft() {
  fireEvent.click(
    await screen.findByRole("button", {
      name: /^(Start your first conversation|New conversation)$/,
    }),
  );
  fireEvent.click(await screen.findByTestId("agent-pick-agent-1"));
  return screen.findByTestId("draft-session");
}

/**
 * 草稿里的输入框就是共享包的 `AIChatInput`（TipTap），驱动方式与会话详情那边
 * 一模一样：`fireEvent.change` / `.value` 都对它不成立，从 `editor.view.dom.editor`
 * 上驱动（理由见 session-detail.test.tsx 的同名注释）。
 */
function draftEditable(): HTMLElement & {
  editor?: { commands: { setContent: (v: string) => void } };
} {
  const el = document.querySelector<HTMLElement>(
    '[data-testid="session-detail-composer"] .ProseMirror',
  );
  if (!el) throw new Error("输入框没渲染出来");
  return el;
}

/** 等输入框那一 chunk 加载完（它是动态 import 切出去的）。 */
async function awaitDraftComposer() {
  await waitFor(() => draftEditable());
}

async function typeInDraft(text: string) {
  await awaitDraftComposer();
  draftEditable().editor?.commands.setContent(`<p>${text}</p>`);
}

/** 往草稿的输入框里贴一张图（走它自己那个隐藏的 file input）。 */
async function attachImageInDraft() {
  await awaitDraftComposer();
  fireEvent.change(screen.getByLabelText("Add image", { selector: "input" }), {
    target: {
      files: [
        new File([new Uint8Array([1, 2, 3])], "shot.png", {
          type: "image/png",
        }),
      ],
    },
  });
  await within(composerRoot()).findByAltText("shot.png");
}

/**
 * 输入框自己那棵子树。发送按钮是 `type="submit"`,所以它的 form 就是 composer。
 *
 * 这一带找图必须圈定在这里:派发在飞那一屏(DraftPending)与失败气泡走
 * SendAttachments,用的是**同一个 alt**(文件名)—— 全局 findByAltText 会被它们
 * 抢先满足,于是「图回到输入框」这条判据实际验的是「图还在这一页上」,什么都没验到。
 * 这是它在整套并发下偶发红、单跑必绿的来源(两处别的面谁先出现取决于调度)。
 */
function composerRoot(): HTMLElement {
  const form = screen.getByTestId("session-detail-send").closest("form");
  if (!form) {
    throw new Error("发送按钮不在 form 里:composerRoot 的锚点已失效");
  }
  return form;
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  localStorage.clear();
  mockedApi.mockReset();
  mockFetchPlan.mockReset();
  mockDispatch.mockReset();
  mockEnsureRelayTicket.mockReset();
  mockUseRelay.mockReset();
  mockUseRelay.mockReturnValue({
    client: null,
    relayState: "disconnected",
    relayTicket: null,
    relayTicketError: null,
    handshakeRejection: null,
    reconnect: vi.fn(),
  });
});

// 复制诊断信息那几条换过剪贴板，别带进后面的用例。
afterEach(() => {
  restoreClipboardEnv();
});

/**
 * 「新建一个会话」这个出口从别处进来时的落点。
 *
 * 会话详情的「机器离线」横幅给的就是这一个出口（两端统一）：那条对话钉在一台
 * 够不着的机器上，续轮不会改派，唯一走得通的路是另起一条。详情离 Chat 隔着好几层，
 * 所以它靠 URL 说这件事，而不是靠一个层层往下递的回调。
 */
describe("从别处进来的「新建一个会话」", () => {
  it("Given /chat?compose=1, When 进页面, Then 直接停在挑 Agent 那一屏", async () => {
    stubReads();
    renderChat("/chat?compose=1");

    expect(await screen.findByTestId("agent-pick-agent-1")).toBeTruthy();
  });

  it("Given 已经开了, When 看地址, Then compose 参数已经消掉", async () => {
    // 留着的话，之后每一次刷新 / 前进后退都会把人重新丢回挑 Agent 那一屏——
    // 它说的是「刚才要新建」这件一次性的事，不是页面此刻的范围。
    stubReads();
    renderChat("/chat?compose=1&axis=project");

    await screen.findByTestId("agent-pick-agent-1");
    await waitFor(() => {
      const search = currentSearch();
      expect(search).not.toContain("compose");
      // 别把同一屏别的范围一起冲掉：轴是页面此刻的范围，不是一次性的意图。
      expect(search).toContain("axis=project");
    });
  });
});

/**
 * 「还没取到」不是「一个都没有」。
 *
 * `/v1/workspace/agents` 是页面挂载时才发的一次请求，而 `agents` 的初值是空数组
 * ——`/chat?compose=1` 直接落在挑 Agent 那一屏（会话详情「机器离线」横幅给的正是
 * 这个出口），于是那一个往返里屏幕上写的是「账号里还没有 Agent，去桌面端建一个」。
 * 那句话是**肯定的**，而此刻还没有任何依据说它。
 *
 * 与「切对话闪红横幅」「切机器摆旧机器状态」是同一类错：瞬态被说成了终态。这一档
 * 的正确表达是骨架——占住位置、说「在来」，不说任何一句可能是假的话。
 */
describe("挑 Agent：清单还在路上时不谎报「一个都没有」", () => {
  it("Given Agent 清单还没回来, When 停在挑 Agent 那一屏, Then 摆骨架而不是空态", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path.startsWith("/v1/agent-sessions?"))
        return { total: 0, groups: [] };
      if (path === "/v1/devices") return { devices: [] };
      // 这一次永不落定：这就是「还没取到」的那一段。
      if (path.startsWith("/v1/workspace/agents")) return new Promise(() => {});
      if (path.startsWith("/v1/workspace/projects")) return { projects: [] };
      throw new Error("unexpected: " + path);
    });

    renderChat("/chat?compose=1");

    await screen.findByTestId("new-conversation-pane");
    expect(screen.queryByTestId("agent-pick-empty")).toBeNull();
    expect(screen.getByTestId("agent-pick-skeleton")).toBeTruthy();
  });
});

describe("挑一个 Agent", () => {
  it("有生效配置但此刻没有设备能跑的 Agent 仍可挑，行尾说清楚为什么", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(allUnavailablePlan);
    renderChat();

    fireEvent.click(
      await screen.findByRole("button", {
        name: "Start your first conversation",
      }),
    );

    const blocked = await screen.findByTestId("agent-pick-agent-2");
    expect(blocked.hasAttribute("disabled")).toBe(false);
    // 名单只知道「此刻有没有设备能跑它」：原因说缺的是哪一环（逐台原因在派发计划里）。
    expect(screen.getByTestId("agent-pick-agent-2-target").textContent).toBe(
      "No device can run it right now",
    );

    fireEvent.click(blocked);
    expect(await screen.findByTestId("draft-session")).toBeTruthy();
  });

  it("Agent 选过图标时清单里画的是那一枚，不是名字首字母", async () => {
    stubReads();
    renderChat();

    fireEvent.click(
      await screen.findByRole("button", {
        name: "Start your first conversation",
      }),
    );

    const row = await screen.findByTestId("agent-pick-agent-1");
    expect(
      within(row)
        .getByRole("img", { name: "Backend Agent" })
        .querySelector("svg")
        ?.getAttribute("class"),
    ).toContain("lucide-bot");
  });

  it("挑选 Agent 的清单认预设 key：预设图 / 图标 / 认不出退回首字母", async () => {
    stubReads({}, [], presetAgents);
    renderChat();

    fireEvent.click(
      await screen.findByRole("button", {
        name: "Start your first conversation",
      }),
    );

    const presetRow = await screen.findByTestId("agent-pick-agent-1");
    expect(
      within(presetRow)
        .getByRole("img", { name: "Backend Agent" })
        .querySelector("img")
        ?.getAttribute("src"),
    ).toContain("agent-tester");
    expect(
      within(screen.getByTestId("agent-pick-agent-2"))
        .getByRole("img", { name: "Docs Agent" })
        .querySelector("svg")
        ?.getAttribute("class"),
    ).toContain("lucide-terminal");
    const fallback = within(screen.getByTestId("agent-pick-agent-3")).getByRole(
      "img",
      { name: "Ghost Agent" },
    );
    expect(fallback.textContent).toBe("GA");
    expect(fallback.querySelector("img, svg")).toBeNull();
  });

  it("只取一次光杆 Agent 清单，不为此把这台浏览器注册成设备", async () => {
    stubReads();
    renderChat();

    fireEvent.click(
      await screen.findByRole("button", {
        name: "Start your first conversation",
      }),
    );
    await screen.findByTestId("agent-pick-agent-1");
    expect(
      mockedApi.mock.calls.some(([path]) => path === "/v1/workspace/agents"),
    ).toBe(true);
    expect(mockEnsureRelayTicket).not.toHaveBeenCalled();
  });
});

describe("一条还没发第一句的对话", () => {
  it("摆出「将在 X 上运行」，而且左栏不多出任何一行", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    renderChat();
    await openDraft();

    expect(
      (await screen.findByTestId("new-session-device-line")).textContent,
    ).toContain("Study Mini");
    // 还没发出去 = 还不是一条会话：列表里不该凭空多一行。
    //
    // 盯的是**会话行**（行是链接，带 data-nav-target），不是组头：项目轴的组头
    // 来自账号的项目名单，与有没有会话无关，一条对话都没有时它照样在
    // （规格 2026-08-21-root-project-entry 决策 4）。拿 `group-` 当「列表是空的」
    // 的替身，量的就不再是这条用例要说的那件事。
    expect(screen.queryByTestId("draft-session")).toBeTruthy();
    expect(document.querySelectorAll("[data-nav-target]")).toHaveLength(0);
    // 「一条都还没有」这件事在项目轴上由每个空组自己说（2026-09-05 起页面级那一句
    // 让位给组头，与桌面端一致），所以读的是组里那一句而不是页面级那一颗。
    expect(screen.getAllByText("No sessions").length).toBeGreaterThan(0);
  });

  it("没打字时发不出去；打了字发出去 → 派发、记住这个 Agent、就地进入这条新会话", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    mockDispatch.mockResolvedValue({
      conversationId: "99",
      deviceId: 20,
      deviceFingerprint: "fp-a",
      peerFingerprint: "fp-web",
      title: "跑一下失败的测试",
      userText: "跑一下失败的测试",
      modelPinned: true,
      reasoningEffortPinned: true,
      savedToAccount: true,
    });
    renderChat();
    await openDraft();

    await awaitDraftComposer();
    const send = screen.getByTestId("session-detail-send");
    expect(send.hasAttribute("disabled")).toBe(true);

    await typeInDraft("跑一下失败的测试");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    await waitFor(() => expect(mockDispatch).toHaveBeenCalledTimes(1));
    expect(mockDispatch.mock.calls[0][0].message).toBe("跑一下失败的测试");
    // 桌面端**不换页**：挑 Agent / 选项目 / 草稿这三步都在右栏里走完，最后一步
    // 却把整个两栏掀掉的话，左栏那份上下文凭空没了。落地形态与「点左栏一条已有
    // 对话」同一套：右栏就地换成这条新会话的真实详情。
    expect(await screen.findByTestId("session-detail-view")).toBeTruthy();
    expect(screen.getByTestId("chat-detail")).toBeTruthy();
    // 地址跟着到这条新会话：已进账号的不带机器。刷新、新标签都回到它。
    expect(currentPath()).toBe("/chat/99");
    expect(currentSearch()).toBe("");
    // 「最近用过」记在派发成功之后。
    expect(readRecentAgents()).toEqual(["agent-1"]);
  });

  /**
   * 草稿里贴的图必须跟着第一句话走。
   *
   * 输入框(共享包的 `ChatComposer`)把图片按钮摆着、缩略图也贴上了,提交时
   * `images` 是 `onSubmit` 的第二个参数 —— 而这一页此前写的是
   * `onSubmit={(text) => void start(text)}`,第二个参数根本不接。于是图在**这里**
   * 就没了:派发照常成功,第一句话是纯文本,屏幕上不报一个字。
   *
   * 断言落在交给 `dispatchNewConversation` 的那一份输入上(编码成 `userBlocks` 是
   * 派发自己的事,由 dispatch.test.ts 钉)。
   */
  it("草稿里贴的图跟着第一句话交给派发,不在这一页被丢掉", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    mockDispatch.mockResolvedValue({
      conversationId: "99",
      deviceId: 20,
      deviceFingerprint: "fp-a",
      peerFingerprint: "fp-web",
      title: "这张图哪里不对",
      userText: "这张图哪里不对",
      modelPinned: true,
      reasoningEffortPinned: true,
      savedToAccount: true,
    });
    renderChat();
    await openDraft();
    await typeInDraft("这张图哪里不对");
    await attachImageInDraft();

    fireEvent.click(screen.getByTestId("session-detail-send"));

    await waitFor(() => expect(mockDispatch).toHaveBeenCalledTimes(1));
    expect(mockDispatch.mock.calls[0][0]).toMatchObject({
      message: "这张图哪里不对",
      images: [{ mediaType: "image/png", name: "shot.png" }],
    });
  });

  /**
   * 只贴图、一个字不打同样发得出去。
   *
   * 提交键在「有图」时就是启用的(共享包 `SubmitControl` 的 `empty && !hasImages`),
   * 而这一页的 `start` 起手是 `if (!message.trim()) return` —— 按下去一声不吭什么
   * 都没发生,是一次死点击。会话详情那条路早就允许这一档
   * （`if (!body && !message.images?.length) return`）。
   */
  it("只贴图不打字照样发得出去,不是一次死点击", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    // 派发一直在飞：下面那条标题断言量的是「已经交出去、还没落地」的那一段,
    // 落地了这一屏就换成详情了。
    mockDispatch.mockImplementation(() => new Promise(() => {}));
    renderChat();
    await openDraft();
    await attachImageInDraft();

    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    await waitFor(() => expect(mockDispatch).toHaveBeenCalledTimes(1));
    expect(mockDispatch.mock.calls[0][0]).toMatchObject({
      message: "",
      images: [{ name: "shot.png" }],
    });
    // 标题由第一句话派生,而这一条**没有**第一句话 —— `deriveTitle("")` 是空串,
    // 顶带照着它写就成了一条连标题槽都空掉的对话。这一档还没有别的名字,就还叫它
    // 开头那个名字,不摆一个空标题。
    expect(
      within(screen.getByTestId("draft-header")).getByRole("heading", {
        name: "New chat · Backend Agent",
      }),
    ).toBeTruthy();
  });

  /**
   * 落地那一屏的**第一帧**就该写着这条对话是谁在跑。
   *
   * 上一屏是用户亲手挑的 Agent —— 名字、调色板色、图标全在这一页手里。可交接时只
   * 递了标题与那句话，于是详情页要绕一整圈网络把已知的东西重新问回来：先由账号镜像
   * 那一行 / `session.list` 认出 agentSyncId（刚派发出去的对话账号里还没有那一行），
   * 再拿它去 `/v1/workspace/agents` 换名字。整段空窗里抬头一个字都说不出。
   *
   * 与 `initialTitle` / `initialUserText` 同一条路子：这一页知道的，就不该让用户在
   * 下一屏重等一圈。
   */
  it("落地那一屏第一帧就写着 Agent 名：上一屏已经知道的，不必再问一圈", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    mockDispatch.mockResolvedValue({
      conversationId: "99",
      deviceId: 20,
      deviceFingerprint: "fp-a",
      peerFingerprint: "fp-web",
      title: "跑一下失败的测试",
      userText: "跑一下失败的测试",
      modelPinned: true,
      reasoningEffortPinned: true,
      savedToAccount: true,
    });
    renderChat();
    await openDraft();

    await awaitDraftComposer();
    await typeInDraft("跑一下失败的测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    /*
      这一屏的名字只可能来自交接带过来的那一份：中继没连上（`session.list` 无从谈起），
      账号镜像里也还没有这条刚派发出去的对话（`/v1/agent-sessions?` 回的是空），
      所以详情页自己那两条来路一条都答不出 agentSyncId。
    */
    const view = await screen.findByTestId("session-detail-view");
    await waitFor(() =>
      expect(
        within(view).getByTestId("session-detail-status").textContent,
      ).toContain("Backend Agent"),
    );
  });

  /**
   * 派发在飞的那一小段，屏幕上该是**这条对话已经开始了**的样子：自己刚说的那句话
   * 落进转录、下面转着三个点 —— 与桌面端 `doSend` 同时插入 user + assistant 占位
   * 之后的形态一致，也与紧接着落地的会话详情连得上（同一批组件、同一个位置）。
   *
   * 此前这里是空态原样留着、底下补一行小字「Starting…」：用户刚敲下回车，输入框
   * 已经被清空，而屏幕上一个字都没有他刚说的那句话 —— 唯一的反馈是一行会消失的
   * 状态文案，跟桌面端不是一回事。
   */
  it("派发在飞：自己那句话落进转录，三点转起来，不再是一行「Starting…」", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    // 派发一直在飞：这条用例量的就是「在飞的那一段」长什么样。
    mockDispatch.mockImplementation(() => new Promise(() => {}));
    renderChat();
    await openDraft();

    await typeInDraft("跑一下失败的测试");
    await waitFor(() =>
      expect(
        screen.getByTestId("session-detail-send").hasAttribute("disabled"),
      ).toBe(false),
    );
    fireEvent.click(screen.getByTestId("session-detail-send"));

    // 顶带的标题这一刻也换成了这一句（同一个 deriveTitle），所以按转录那一段找。
    const pending = await screen.findByTestId("draft-pending");
    expect(within(pending).getByText("跑一下失败的测试")).toBeTruthy();
    expect(screen.getByRole("status", { name: "Generating" })).toBeTruthy();
    expect(screen.queryByText("Starting…")).toBeNull();

    const avatars = pending.querySelectorAll('[role="img"]');
    expect(avatars).toHaveLength(2);
    expect(avatars[0].className).toContain("size-7");
    expect(avatars[1].className).toContain("size-7");
  });

  /**
   * 右栏进了新会话、左栏却列不出它，等于告诉用户「这条不在你账号里」——而
   * `dispatchNewConversation` 派发成功后就已经把它写进 /v1/saved-sessions 了。
   * 因此这一刻要重取一次索引，让它作为一行落到左栏里。
   */
  it("派发成功后重取索引：新会话作为一行落进左栏", async () => {
    const listed: unknown[] = [];
    mockedApi.mockImplementation(async (path: string) => {
      if (path.startsWith("/v1/agent-sessions?"))
        return {
          total: listed.length,
          groups: listed.length
            ? [{ scope: "time", total: listed.length, items: listed }]
            : [],
        };
      if (path === "/v1/devices")
        return {
          devices: [
            {
              id: 20,
              name: "Study Mini",
              kind: "agentred",
              fingerprint: "fp-a",
              online: true,
              status: 1,
            },
          ],
        };
      if (path.startsWith("/v1/workspace/agents")) return { agents };
      if (path.startsWith("/v1/workspace/projects")) return { projects };
      throw new Error("unexpected: " + path);
    });
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    mockDispatch.mockImplementation(async () => {
      // 派发成功 = 那台机器上真多了一条会话，并已保存进账号：下一次取索引
      // 才有这一行。
      listed.push({
        ...mirroredSession,
        conversation_id: "99",
        title: "跑一下失败的测试",
      });
      return {
        conversationId: "99",
        deviceId: 20,
        deviceFingerprint: "fp-a",
        peerFingerprint: "fp-web",
        title: "跑一下失败的测试",
        userText: "跑一下失败的测试",
        modelPinned: true,
        reasoningEffortPinned: true,
        savedToAccount: true,
      };
    });
    renderChat();
    await openDraft();

    await typeInDraft("跑一下失败的测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    await waitFor(() => expect(mockDispatch).toHaveBeenCalledTimes(1));
    expect(
      await screen.findByRole("link", { name: /跑一下失败的测试/ }),
    ).toBeTruthy();
  });

  /**
   * 上一条的反面，也是这一路唯一会让用户彻底看不懂的那个画面：会话**真的**在那台
   * 机器上跑起来了（runtime.run 回了 ack），但发起即保存那一次写没成，于是右栏开着
   * 它、左栏一行都没有 —— 与「派发根本没成功」长得一模一样。
   *
   * 此前 dispatch 里那一步是个空 catch，界面因此一个字都不说（2026-09-05 dev 库
   * 漂移那次，server 连着三次 500，控制台完全无感）。现在它如实报回
   * savedToAccount:false，页面据此说清楚并给一条重试的路。
   */
  it("派发成功但没能存进账号：说清楚会话已经跑起来了，并给重试", async () => {
    const listed: unknown[] = [];
    const posted: unknown[] = [];
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/saved-sessions" && init?.method === "POST") {
        posted.push(JSON.parse(String(init.body)));
        // 重试这一次写成了：账号里从此有它。
        listed.push({
          ...mirroredSession,
          conversation_id: "99",
          title: "跑一下失败的测试",
        });
        return {};
      }
      if (path.startsWith("/v1/agent-sessions?"))
        return {
          total: listed.length,
          groups: listed.length
            ? [{ scope: "time", total: listed.length, items: listed }]
            : [],
        };
      if (path === "/v1/devices")
        return {
          devices: [
            {
              id: 20,
              name: "Study Mini",
              kind: "agentred",
              fingerprint: "fp-a",
              online: true,
              status: 1,
            },
          ],
        };
      if (path.startsWith("/v1/workspace/agents")) return { agents };
      if (path.startsWith("/v1/workspace/projects")) return { projects };
      throw new Error("unexpected: " + path);
    });
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    // 派发成功，但那一步收尾的写没成：会话在机器上跑着，账号里没有它。
    mockDispatch.mockResolvedValue({
      conversationId: "99",
      deviceId: 20,
      deviceFingerprint: "fp-a",
      peerFingerprint: "fp-web",
      title: "跑一下失败的测试",
      userText: "跑一下失败的测试",
      modelPinned: true,
      reasoningEffortPinned: true,
      savedToAccount: false,
    });
    renderChat();
    await openDraft();

    await typeInDraft("跑一下失败的测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    await waitFor(() => expect(mockDispatch).toHaveBeenCalledTimes(1));
    // 账号里没有它：地址带上承载它的机器，刷新之后才认得回来。
    await waitFor(() => expect(currentPath()).toBe("/chat/99"));
    expect(currentSearch()).toBe("?device=20");
    // 左栏说得出「为什么这里没有它」，而不是一片空白。
    const alert = await screen.findByTestId("index-save-error");
    expect(alert.textContent).toContain("跑一下失败的测试");

    // 重试原样再发一次那份载荷（两半指纹照旧分开报）。
    fireEvent.click(within(alert).getByRole("button"));
    await waitFor(() =>
      expect(posted).toEqual([
        {
          device_fingerprint: "fp-a",
          peer_fingerprint: "fp-web",
          conversation_id: "99",
        },
      ]),
    );
    // 写成之后横幅收起来，这一行真的落进左栏；地址不再需要那台机器。
    await waitFor(() =>
      expect(screen.queryByTestId("index-save-error")).toBeNull(),
    );
    await waitFor(() => expect(currentSearch()).toBe(""));
    expect(currentPath()).toBe("/chat/99");
    expect(
      await screen.findByRole("link", { name: /跑一下失败的测试/ }),
    ).toBeTruthy();
  });

  // 用户的原话是「直接进入空白的对话框，让用户自己输入，和桌面端交互一样」。
  // 第一句和第二句用两个不同的输入框，就不是同一个交互：一个有 @ 提及 / 斜杠
  // 命令 / 快捷键提示，另一个是裸 textarea。
  it("第一句用的就是后续消息那个输入框，不是另做一个", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    renderChat();
    await openDraft();
    await awaitDraftComposer();

    expect(screen.getByTestId("session-detail-composer")).toBeTruthy();
    expect(screen.queryByTestId("draft-composer")).toBeNull();
  });

  it("空白对话框不展示预设的快捷开头", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    renderChat();
    await openDraft();
    await awaitDraftComposer();

    expect(screen.queryByText("Explain this project")).toBeNull();
    expect(screen.queryByText("Look at the failing test")).toBeNull();
    expect(screen.queryByText("Continue the last migration")).toBeNull();
  });

  it("派发失败时不记「最近用过」——开不起来的那次不算用过", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    mockDispatch.mockRejectedValue(new Error("relay down"));
    renderChat();
    await openDraft();

    await typeInDraft("hi");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    await waitFor(() => expect(mockDispatch).toHaveBeenCalled());
    expect(readRecentAgents()).toEqual([]);
  });

  it("计划取不到时不谎称「现在没有能跑的设备」，并给一条重试", async () => {
    stubReads();
    let calls = 0;
    mockFetchPlan.mockImplementation(async () => {
      calls += 1;
      if (calls === 1) throw new Error("plan unavailable");
      return availablePlan;
    });
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    renderChat();
    await openDraft();

    // 「这次没问到计划」和「问到了，一台都跑不了」是两件事。此前 planError 落到
    // 最后一支，输入框下沿写的是后者——一句此刻无从证实的话。
    const failed = await screen.findByTestId("draft-plan-failed");
    await waitFor(() =>
      expect(screen.queryByText("No device can run it right now")).toBeNull(),
    );

    fireEvent.click(within(failed).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(calls).toBe(2));
    expect(screen.queryByTestId("draft-plan-failed")).toBeNull();
  });

  it("计划因断网取不到：说的是计划这件事（不是设备列表），原文只进诊断", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    installClipboard(writeText);
    stubReads();
    mockFetchPlan.mockRejectedValue(new TypeError("Failed to fetch"));
    renderChat();
    await openDraft();

    const failed = await screen.findByTestId("draft-plan-failed");
    expect(failed.textContent).toContain(
      "Could not check which devices can run this — the network seems to be down.",
    );
    expect(failed.textContent).not.toContain("Failed to fetch");
    expect(failed.textContent).not.toContain("Could not load your devices");
    within(failed).getByRole("button", { name: "Retry" });

    fireEvent.click(
      within(failed).getByRole("button", { name: "Copy diagnostics" }),
    );
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(
        expect.stringContaining("Failed to fetch"),
      ),
    );
  });

  it("计划被拒（无权限）：不贴服务端的中文 msg，也不给没用的重试", async () => {
    stubReads();
    mockFetchPlan.mockRejectedValue(new ApiError(30005, "无权访问", 403));
    renderChat();
    await openDraft();

    const failed = await screen.findByTestId("draft-plan-failed");
    expect(failed.textContent).toContain(
      "you don't have permission to do this",
    );
    expect(failed.textContent).not.toContain("无权访问");
    expect(within(failed).queryByRole("button", { name: "Retry" })).toBeNull();
    within(failed).getByRole("button", { name: "Copy diagnostics" });
  });

  it("派发失败时用户那句话还回输入框，不随占位一起消失", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    mockDispatch.mockRejectedValue(new Error("relay down"));
    renderChat();
    await openDraft();

    await typeInDraft(
      "把登录页的按钮改成蓝色，另外顺手把那个 flaky 的用例修了",
    );
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    // 提交那一刻输入框已被清空，唯一显示这句话的是派发占位；失败时占位跟着卸载，
    // 屏幕上只剩一行红字，用户写的整段话就没了。SendFailureBubble 立的规矩正相反：
    // 用户写的字要留在屏幕上，复制得走。
    await waitFor(() => expect(mockDispatch).toHaveBeenCalled());
    await waitFor(() =>
      expect(draftEditable().textContent).toContain(
        "把登录页的按钮改成蓝色，另外顺手把那个 flaky 的用例修了",
      ),
    );
  });

  /**
   * 图与字同进同退。
   *
   * 上一条钉的是「那句话还回输入框」,走的是 `AIChatInputHandle.loadDraft` ——
   * 而那只句柄只认文本:富文本编辑器里没有附件这一维,附件住在
   * `ChatComposer` 自己的 state 里。于是失败之后字回来了、图没回来,用户按回车
   * 重发的是一条**和他刚写的不一样**的消息,而屏幕上没有任何东西说图丢了。
   *
   * 包早就备好了这条路（`ChatComposerHandle.restoreDraft(text, images)`),缺的只是
   * 这一端没把那只句柄接出来。
   */
  it("派发失败时贴的图与那句话一起还回输入框", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    mockDispatch.mockRejectedValue(new Error("relay down"));
    renderChat();
    await openDraft();

    await typeInDraft("这张图哪里不对");
    await attachImageInDraft();
    fireEvent.click(screen.getByTestId("session-detail-send"));

    await waitFor(() => expect(mockDispatch).toHaveBeenCalled());
    await waitFor(() =>
      expect(draftEditable().textContent).toContain("这张图哪里不对"),
    );
    // 缩略图回到输入框里 —— 不是回到某条气泡上:草稿这一屏没有转录流,输入框就是
    // 这句话唯一的容身处。
    //
    // 等而不是同步取:上面那句 waitFor 分不开「字还没被清掉」与「字已经还回来了」,
    // 它可能在**清空之前**就满足。此处曾在整套并发下红过一次(找不到 alt text
    // shot.png)。图迟早要出现,等它不改变判据。
    //
    // 图上哪儿等同样是判据的一部分:只在**输入框子树**里找(见 composerRoot)。
    // 失败气泡也画这张图,全局找的话这一句会在气泡出现时就满足 —— 而气泡正是
    // 图**没**回到输入框时出现的那一屏,等错了地方就把这条判据整个架空。
    await within(composerRoot()).findByAltText("shot.png");
  });

  it("Given coding 已连接但远端 CLI 启动失败, When 发第一句, Then 说清是那台机器没启动起来，原文只进诊断，并给重试", async () => {
    const raw = 'exec: "claude": executable file not found in $PATH';
    const writeText = vi.fn().mockResolvedValue(undefined);
    installClipboard(writeText);
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    mockDispatch.mockRejectedValue(
      new DispatchRunError(new RelayError(-32603, raw)),
    );
    renderChat();
    await openDraft();

    await typeInDraft("检查一下");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    // 不贴 agentred 回的英文原话，也不误报连不上：那台机器连上了，只是没启动起来。
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Study Mini couldn't start the agent.");
    expect(alert.textContent).not.toContain(raw);
    expect(alert.textContent).not.toContain("Could not reach Study Mini");

    // 原文只进「复制诊断信息」。
    fireEvent.click(
      within(alert).getByRole("button", { name: "Copy diagnostics" }),
    );
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(expect.stringContaining(raw)),
    );

    // 未知类的出口是重试：同一句话再交一次。
    mockDispatch.mockClear();
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    await waitFor(() =>
      expect(mockDispatch).toHaveBeenCalledWith(
        expect.objectContaining({ message: "检查一下" }),
      ),
    );
  });

  /**
   * 失败后那句话已经还回输入框、改得动；用户改过再按「重试」，交出去的必须是输入框
   * 里此刻的那一句——按旧的那句重发，等于把他刚改的字清掉、发一条他已经不想发的话。
   */
  it("派发失败后改过输入框再按重试：交出去的是改过的那一句", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    mockDispatch.mockRejectedValue(
      new DispatchRunError(new RelayError(-32603, "boom")),
    );
    renderChat();
    await openDraft();

    await typeInDraft("检查一下");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);
    const alert = await screen.findByRole("alert");
    await waitFor(() =>
      expect(draftEditable().textContent).toContain("检查一下"),
    );

    await typeInDraft("检查一下登录页");
    mockDispatch.mockClear();
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    await waitFor(() =>
      expect(mockDispatch).toHaveBeenCalledWith(
        expect.objectContaining({ message: "检查一下登录页" }),
      ),
    );
    expect(mockDispatch).toHaveBeenCalledTimes(1);
  });

  it("派发时两端协议版本不一致：出口是去设备页，不给重试", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    mockDispatch.mockRejectedValue(
      new DispatchRunError(
        new RelayError(ErrCodeProtocolVersion, "protocol version mismatch"),
      ),
    );
    renderChat();
    await openDraft();

    await typeInDraft("检查一下");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Both sides must use the same version");
    expect(alert.textContent).not.toContain("protocol version mismatch");
    expect(
      within(alert)
        .getByRole("link", { name: "Go to devices" })
        .getAttribute("href"),
    ).toBe("/devices");
    expect(within(alert).queryByRole("button", { name: "Retry" })).toBeNull();
  });
});

describe("在哪台设备上跑（共享包设备芯片）", () => {
  it("弹层按派发顺序列设备，挑一台「只影响这一次」：作为 device 重取计划", async () => {
    stubReads();
    mockFetchPlan.mockImplementation(async (input) =>
      input.device === "fp-b" ? pickedPlan : availablePlan,
    );
    renderChat();
    await openDraft();

    fireEvent.click(await screen.findByTestId("new-session-device-chip"));
    const picker = await screen.findByTestId("new-session-device-picker");
    expect(picker.textContent).toContain("This session only");
    fireEvent.click(within(picker).getByRole("radio", { name: /MacBook Pro/ }));

    await waitFor(() =>
      expect(mockFetchPlan).toHaveBeenCalledWith(
        expect.objectContaining({ agentSyncId: "agent-1", device: "fp-b" }),
      ),
    );
    await waitFor(() =>
      expect(
        screen.getByTestId("new-session-device-chip").textContent,
      ).toContain("MacBook Pro"),
    );
  });

  it.each([
    { how: "设备清单变了（移除）", signal: AccountChannelDevicePresence },
    {
      how: "同步对象变了（供应商、引擎配置）",
      signal: AccountChannelSyncVersion,
    },
  ])(
    "开着草稿时$how：不换入参也重取计划，那一行换成新的结论",
    async ({ signal }) => {
      stubReads();
      let removed = false;
      mockFetchPlan.mockImplementation(async () =>
        removed
          ? {
              ...pickedPlan,
              devices: pickedPlan.devices.filter(
                (d) => d.device_fingerprint === "fp-b",
              ),
            }
          : availablePlan,
      );
      renderChat();
      await openDraft();
      await waitFor(() =>
        expect(
          screen.getByTestId("new-session-device-chip").textContent,
        ).toContain("Study Mini"),
      );
      const before = mockFetchPlan.mock.calls.length;

      removed = true;
      const onRefresh = vi
        .mocked(startAccountChannel)
        .mock.calls.at(-1)?.[0].onRefresh;
      act(() => onRefresh?.(signal));

      await waitFor(() =>
        expect(
          screen.getByTestId("new-session-device-chip").textContent,
        ).toContain("MacBook Pro"),
      );
      expect(mockFetchPlan.mock.calls.length).toBe(before + 1);
      expect(mockFetchPlan.mock.calls.at(-1)?.[0]).toEqual(
        mockFetchPlan.mock.calls[before - 1]?.[0],
      );
    },
  );

  it("跑不了的设备在弹层里置灰、写原因、不可选", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue({
      ...availablePlan,
      devices: [
        availablePlan.devices[0],
        {
          ...availablePlan.devices[1],
          eligible: false,
          reason: reason("label_missing", { labels: ["gpu"] }),
        },
      ],
    });
    renderChat();
    await openDraft();

    fireEvent.click(await screen.findByTestId("new-session-device-chip"));
    const picker = await screen.findByTestId("new-session-device-picker");
    const blocked = within(picker).getByRole("radio", { name: /MacBook Pro/ });
    expect(blocked.hasAttribute("disabled")).toBe(true);
    expect(blocked.textContent).toContain("Missing label gpu");
  });

  it("一台都跑不了时逐设备给原因，发送停用，「安装」打开设备页并展开那一台", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(allUnavailablePlan);
    renderChat();
    await openDraft();

    const block = await screen.findByTestId("new-session-no-device");
    expect(block.textContent).toContain("has no device that can run it");
    expect(block.textContent).toContain("This computer isn't paired with it");
    expect(block.textContent).toContain("Offline");
    fireEvent.click(within(block).getByRole("button", { name: "Install" }));
    await waitFor(() => expect(currentPath()).toBe("/devices"));
    expect(currentSearch()).toBe("?device=fp-e");
  });

  it("Given a device that lacks the project's path, When Add path is clicked, Then project settings open on that device's path field", async () => {
    stubReads();
    const reads = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) =>
      path.startsWith("/v1/workspace/projects/machines?")
        ? {
            machines: [
              {
                device_id: 20,
                device_name: "Study Mini",
                kind: "agentred",
                fingerprint: "fp-a",
                online: true,
                configured: true,
                path: "/srv/frontend",
                location_sync_id: "loc-a",
              },
              {
                device_id: 21,
                device_name: "Office Mac mini",
                kind: "agentred",
                fingerprint: "fp-d",
                online: true,
                configured: false,
                path: "",
                location_sync_id: "",
              },
            ],
          }
        : reads(path, init),
    );
    // 选了项目之后那台设备才因为「没有这个项目的路径」跑不了。
    mockFetchPlan.mockImplementation(async (input) =>
      input.projectSyncId === "proj-1"
        ? {
            ...allUnavailablePlan,
            agent_sync_id: "agent-1",
            devices: [
              {
                ...allUnavailablePlan.devices[1],
                reason: reason("no_project_path", { project: "frontend" }),
              },
            ],
          }
        : availablePlan,
    );
    renderChat();
    await openDraft();

    fireEvent.click(await screen.findByTestId("draft-project-chip"));
    fireEvent.click(await screen.findByTestId("draft-project-proj-1"));
    const block = await screen.findByTestId("new-session-no-device");
    fireEvent.click(within(block).getByRole("button", { name: "Add path" }));

    // 项目设置开着、机器清单已读回（有路径的那台照常列着）。
    await screen.findByTestId("project-path-row-fp-a");
    // 那台设备没有路径、本来收在「＋」后面：直落到它，就地列出来并把光标放进路径框。
    const row = screen.getByTestId("project-path-row-fp-d");
    expect(row.getAttribute("data-focused")).toBe("true");
    await waitFor(() =>
      expect(document.activeElement).toBe(
        screen.getByTestId("project-path-input-fp-d"),
      ),
    );
  });

  it("另一份引擎配置能跑时给「这次改用」，点了只改本会话：按它重取计划", async () => {
    stubReads({
      "/v1/engine/profiles": {
        profiles: [
          { sync_id: "p-1", name: "Claude work", type: "claudecode" },
          { sync_id: "p-2", name: "Codex spare", type: "codex" },
        ],
      },
      "/v1/engine/providers": { providers: [] },
    });
    mockFetchPlan.mockImplementation(async (input) =>
      input.engineSyncId === "p-2"
        ? {
            ...availablePlan,
            engine: { ...availablePlan.engine, sync_id: "p-2" },
          }
        : { ...allUnavailablePlan, agent_sync_id: "agent-1" },
    );
    renderChat();
    await openDraft();

    const use = await screen.findByRole("button", {
      name: "Use “Codex spare” this time",
    });
    fireEvent.click(use);
    await waitFor(() =>
      expect(screen.queryByTestId("new-session-no-device")).toBeNull(),
    );
    expect(screen.getByTestId("new-session-device-chip").textContent).toContain(
      "Study Mini",
    );
  });

  it("绑定了项目时可「设为项目默认设备」：写在项目上，重取计划", async () => {
    stubReads({
      "/v1/workspace/org/projects/update": { sync_id: "proj-1", version: 2 },
    });
    mockFetchPlan.mockResolvedValue(availablePlan);
    renderChat();
    await openDraft();

    fireEvent.click(await screen.findByTestId("draft-project-chip"));
    fireEvent.click(await screen.findByTestId("draft-project-proj-1"));
    await waitFor(() =>
      expect(mockFetchPlan).toHaveBeenCalledWith(
        expect.objectContaining({ projectSyncId: "proj-1" }),
      ),
    );
    fireEvent.click(await screen.findByTestId("new-session-device-chip"));
    fireEvent.click(
      await screen.findByRole("button", {
        name: "Make it the project default",
      }),
    );

    await waitFor(() =>
      expect(mockedApi).toHaveBeenCalledWith(
        "/v1/workspace/org/projects/update",
        expect.objectContaining({
          method: "POST",
          body: JSON.stringify({
            sync_id: "proj-1",
            default_device_fingerprint: "fp-a",
          }),
        }),
      ),
    );
  });
});

/**
 * 模型胶囊顶部的「引擎配置」一节（规格 2026-11-25「会话」）：默认是成员生效的那份，可为
 * 本会话换一份，换了就按它重算派发计划。
 */
describe("新会话换引擎配置", () => {
  it("胶囊弹层列出全部引擎配置并标成员默认；换一份后按它重取计划", async () => {
    stubReads({
      "/v1/engine/profiles": {
        profiles: [
          { sync_id: "p-1", name: "Claude work", type: "claudecode" },
          { sync_id: "p-2", name: "Codex spare", type: "codex" },
        ],
      },
      "/v1/engine/providers": { providers: [] },
    });
    mockFetchPlan.mockResolvedValue(availablePlan);
    renderChat();
    await openDraft();
    await awaitDraftComposer();

    fireEvent.click(await screen.findByTestId("composer-model-target"));
    const section = await screen.findByRole("radiogroup", {
      name: "Engine profile",
    });
    const own = within(section).getByRole("radio", { name: /Claude work/ });
    expect(own.getAttribute("aria-checked")).toBe("true");
    expect(own.textContent).toContain("Member default");

    fireEvent.click(
      within(section).getByRole("radio", { name: /Codex spare/ }),
    );
    await waitFor(() =>
      expect(mockFetchPlan).toHaveBeenCalledWith(
        expect.objectContaining({ engineSyncId: "p-2" }),
      ),
    );
  });
});

describe("在哪个项目里跑", () => {
  it("默认不指定项目；挑了项目就带着它重取计划，标题也跟着说", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    renderChat();
    await openDraft();

    expect(
      (await screen.findByTestId("draft-project-chip")).textContent,
    ).toContain("No project");

    fireEvent.click(screen.getByTestId("draft-project-chip"));
    fireEvent.click(await screen.findByTestId("draft-project-proj-1"));

    await waitFor(() =>
      expect(mockFetchPlan).toHaveBeenCalledWith(
        expect.objectContaining({ projectSyncId: "proj-1" }),
      ),
    );
    expect(
      await screen.findByText(/Start a project conversation with/),
    ).toBeTruthy();
  });

  /**
   * 换项目只是**重算一遍计划**，不是换一条对话。
   *
   * 此前重算期间 `plan` 整个落回 null，而这一屏底下每一样都挂在它上面：执行目标
   * 那一行、项目 chip、模型 / 档位 / 力度三颗控件一起卸掉，中继连的那台机器也跟着
   * 变 null —— 一次往返里整个右栏拆了重搭，连接也白断一次（换项目根本不换机器）。
   */
  it("重算计划时右栏不拆：那一行、chip 与控件都留在原地，中继也不断开", async () => {
    stubReads();
    let releaseSecond: ((plan: DispatchPlan) => void) | null = null;
    let calls = 0;
    mockFetchPlan.mockImplementation(async () => {
      calls += 1;
      if (calls === 1) return availablePlan;
      // 第二次一直在飞：这条用例量的就是「在飞的那一段」右栏长什么样。
      return new Promise<DispatchPlan>((resolve) => {
        releaseSecond = resolve;
      });
    });
    renderChat();
    await openDraft();
    await screen.findByTestId("new-session-device-line");
    await awaitDraftComposer();
    const machineBefore = mockUseRelay.mock.calls.at(-1)?.[0];

    fireEvent.click(screen.getByTestId("draft-project-chip"));
    fireEvent.click(await screen.findByTestId("draft-project-proj-1"));
    await waitFor(() => expect(calls).toBe(2));

    expect(screen.queryByTestId("new-session-device-line")).toBeTruthy();
    // chip 上已经是新挑的那个项目：它是本地选择，不必等计划回来。
    expect(screen.getByTestId("draft-project-chip").textContent).toContain(
      "frontend",
    );
    expect(screen.queryByTestId("composer-model-target")).toBeTruthy();
    // 换的是项目不是机器：这条连接没有任何理由断一次再连回来。
    expect(mockUseRelay.mock.calls.at(-1)?.[0]).toBe(machineBefore);
    expect(releaseSecond).toBeTruthy();
  });
});

describe("从项目里挑一个 Agent", () => {
  it("直接成员与继承自父项目分成两组", async () => {
    stubReads();
    renderChat();

    fireEvent.click(
      await screen.findByRole("button", {
        name: "Start your first conversation",
      }),
    );
    fireEvent.click(await screen.findByTestId("new-conversation-from-project"));

    // 树按父在前：默认停在根项目 agentre-server，它的直接成员是 Docs Agent。
    expect(await screen.findByTestId("project-members-direct")).toBeTruthy();
    expect(screen.getByTestId("project-agent-agent-2")).toBeTruthy();

    // 换到子项目 frontend：Backend Agent 是直接成员，Docs Agent 从父项目继承。
    fireEvent.click(screen.getByTestId("project-node-proj-1"));
    expect(await screen.findByTestId("project-agent-agent-1")).toBeTruthy();
    expect(screen.getByTestId("project-members-inherited")).toBeTruthy();
  });

  /**
   * 一个项目都还没有时，右边那一半此前照样摆着「这个项目里还没有 Agent」——而根本
   * 没有「这个项目」：左边写着「还没有项目」，右边同时在谈论一个不存在的项目。
   * 两句话一起出现，用户读到的是「有个项目，只是空的」，于是去找那个项目。
   *
   * 空态要说的是真话：一个项目都没有，并且说清楚该去哪儿建。
   */
  it("一个项目都没有时:不谈论不存在的项目,并指出去哪儿建", async () => {
    stubReads();
    // stubReads 的 over 只兜住它自己没答的路径，项目那一条它先答了：这一条要的正是
    // 「一个项目都没有」，所以把那一路单独盖掉。
    const base = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, init) =>
      path.startsWith("/v1/workspace/projects")
        ? { projects: [] }
        : base(path, init),
    );
    renderChat();

    fireEvent.click(
      await screen.findByRole("button", {
        name: "Start your first conversation",
      }),
    );
    fireEvent.click(await screen.findByTestId("new-conversation-from-project"));

    await screen.findByTestId("project-agent-pane");
    expect(screen.queryByTestId("project-agents-empty")).toBeNull();
    expect(screen.getByTestId("project-none-yet")).toBeTruthy();
  });

  it("从项目里挑中一个照样进那条还没发第一句的对话", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    renderChat();

    fireEvent.click(
      await screen.findByRole("button", {
        name: "Start your first conversation",
      }),
    );
    fireEvent.click(await screen.findByTestId("new-conversation-from-project"));
    fireEvent.click(screen.getByTestId("project-node-proj-1"));
    fireEvent.click(await screen.findByTestId("project-agent-agent-1"));

    expect(await screen.findByTestId("draft-session")).toBeTruthy();
  });
});

/**
 * 「挑一个 Agent」的三种空，与会话索引空态同一条判据（`session-index.test.tsx`
 * 「空态与失败的出路」）：说清楚**什么**空了、外面还有什么、给一条回程。
 *
 * 此前这一格是一行 14px 灰字，而且账号里没有 Agent 时借的是**总览页**的
 * `overview.empty`。借键有两个后果：总览改一句文案会连带改这里；总览删/改名时
 * 这里不报错，只在运行时把裸键号印到界面上（`sessionIndex.search.empty` 已经
 * 这样咬过一次）。
 */
describe("挑一个 Agent：空的时候说什么", () => {
  const agent: NewConvAgent = {
    sync_id: "a-1",
    name: "Reviewer",
    runnable: true,
    engine: { sync_id: "p-1", name: "Claude work", runtime: "claudecode" },
    engine_follows: true,
  };

  function renderPane(agents: NewConvAgent[]) {
    return render(
      <MemoryRouter>
        <ThemeProvider>
          <NewConversationPane
            agents={agents}
            recentIds={[]}
            onPick={vi.fn()}
            onFromProject={vi.fn()}
          />
        </ThemeProvider>
      </MemoryRouter>,
    );
  }

  it("账号里一个 Agent 都没有：这一句归自己，不借总览页的键", () => {
    renderPane([]);

    const empty = screen.getByTestId("agent-pick-empty");
    expect(empty.textContent).not.toContain("overview.");
    expect(empty.textContent).not.toContain("chat.");
    // 只说「还没有 Agent」是半句：得说清楚它们从哪来，否则读者不知道下一步。
    expect(empty.textContent).toContain("desktop");
  });

  // 说清「Agent 从哪来」还只是半条：读者读完知道要去登记设备，却仍不知道在哪儿
  // 登记。这一屏与设置页那条「先登记一台设备」是同一个死角，那边给的正是「去设备页」。
  it("账号里一个 Agent 都没有：给一条去设备页的出口，不止是描述桌面端", () => {
    renderPane([]);

    const empty = screen.getByTestId("agent-pick-empty");
    const exit = within(empty).getByRole("link", { name: "Go to devices" });
    expect(exit.getAttribute("href")).toBe("/devices");
  });

  it("搜索搜空了：说的是这次搜索,并给一条清除搜索的回程", () => {
    renderPane([agent]);

    fireEvent.change(screen.getByRole("searchbox", { name: "Search agents" }), {
      target: { value: "zzz" },
    });

    const empty = screen.getByTestId("agent-pick-empty");
    expect(empty.textContent).toContain("No agents match your search");
    fireEvent.click(screen.getByRole("button", { name: "Clear search" }));

    // 清完之后清单回来了，空态收走。
    expect(screen.queryByTestId("agent-pick-empty")).toBeNull();
    expect(screen.getByText("Reviewer")).toBeTruthy();
  });
});

/**
 * 「从项目里挑一个」的两种空与上面同一条。它们此前也是一行 14px 灰字——同一个
 * 「新建对话」流里三种空态三种形，读者读到的分量不一样，可它们说的是同一级别的事。
 */
describe("从项目里挑：空的时候用同一种形", () => {
  function renderProjectPane(
    projects: NewConvProject[],
    props: { onNewProject?: () => void } = {},
  ) {
    return render(
      <ThemeProvider>
        <ProjectAgentPane
          projects={projects}
          agents={[]}
          onPick={vi.fn()}
          onBack={vi.fn()}
          {...props}
        />
      </ThemeProvider>,
    );
  }

  it("一个项目都没有：走共享 EmptyState，且说清建完还要做什么", () => {
    renderProjectPane([]);

    const empty = screen.getByTestId("project-none-yet");
    // 共享 EmptyState 的图标圈：证明这里不是第三种手搓形态。
    expect(within(empty).getByTestId("empty-icon")).toBeTruthy();
    // 建项目只是第一步：项目里没有成员时这一屏照样开不了对话。
    expect(empty.textContent).toContain("add an agent");
  });

  // 这一句此前是「先在左栏的「项目」旁边新建一个项目」——那颗按钮并不在项目组头
  // 旁边，它在索引控件行的右端，而且只在「项目」轴上出现。指路会随布局改错，
  // 空态自己给一颗按钮不会。
  it("一个项目都没有：空态自己给得出「新建项目」，不指路到别的栏", () => {
    const onNewProject = vi.fn();
    renderProjectPane([], { onNewProject });

    const empty = screen.getByTestId("project-none-yet");
    fireEvent.click(within(empty).getByRole("button", { name: "New project" }));

    expect(onNewProject).toHaveBeenCalledTimes(1);
  });

  // 组件那颗按钮要真开得出弹窗，得页面把 `openCreate` 递下来——不递的话按钮连
  // 渲染都不该渲染，而不是渲染出一颗点了没反应的。
  it("Given 账号里一个项目都没有, When 在这一屏点「新建项目」, Then 新建项目弹窗开出来", async () => {
    stubReads();
    const base = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, init) =>
      path.startsWith("/v1/workspace/projects")
        ? { projects: [] }
        : base(path, init),
    );
    renderChat();

    fireEvent.click(
      await screen.findByRole("button", {
        name: "Start your first conversation",
      }),
    );
    fireEvent.click(await screen.findByTestId("new-conversation-from-project"));
    const empty = await screen.findByTestId("project-none-yet");
    fireEvent.click(within(empty).getByRole("button", { name: "New project" }));

    const dialog = await screen.findByRole("dialog");
    expect(dialog.textContent).toContain("New project");
  });

  it("项目选过图标时左树与右侧标题画的是同一枚：字形只有一种", () => {
    // 这一屏上同一个项目出现两次（左边树里一次、右半屏标题上一次）。解 key 那一步
    // 在共享包里，本站只要把 icon 一起递下去；漏递哪一处，那一处就退回项目名首字。
    renderProjectPane([
      { sync_id: "p-1", name: "server", color: "agent-3", icon: "code-xml" },
    ]);

    const glyphs = screen.getAllByRole("img", { name: "server" });
    expect(glyphs).toHaveLength(2);
    for (const glyph of glyphs) {
      expect(glyph.querySelector("svg")?.getAttribute("class")).toContain(
        "lucide-code-xml",
      );
    }
  });

  it("Agent 的图标在「从项目里挑」这一屏同样画得出来", () => {
    render(
      <ThemeProvider>
        <ProjectAgentPane
          projects={[{ sync_id: "proj-1", name: "server" }]}
          agents={agents}
          onPick={vi.fn()}
          onBack={vi.fn()}
        />
      </ThemeProvider>,
    );

    const avatar = screen.getByRole("img", { name: "Backend Agent" });
    expect(avatar.querySelector("svg")?.getAttribute("class")).toContain(
      "lucide-bot",
    );
  });

  it("「从项目里挑」认预设 key：预设图 / 图标 / 认不出退回首字母", () => {
    render(
      <ThemeProvider>
        <ProjectAgentPane
          projects={[{ sync_id: "proj-1", name: "server" }]}
          agents={presetAgents}
          onPick={vi.fn()}
          onBack={vi.fn()}
        />
      </ThemeProvider>,
    );

    expect(
      within(screen.getByTestId("project-agent-agent-1"))
        .getByRole("img", { name: "Backend Agent" })
        .querySelector("img")
        ?.getAttribute("src"),
    ).toContain("agent-tester");
    expect(
      within(screen.getByTestId("project-agent-agent-2"))
        .getByRole("img", { name: "Docs Agent" })
        .querySelector("svg")
        ?.getAttribute("class"),
    ).toContain("lucide-terminal");
    const fallback = within(
      screen.getByTestId("project-agent-agent-3"),
    ).getByRole("img", { name: "Ghost Agent" });
    expect(fallback.textContent).toBe("GA");
    expect(fallback.querySelector("img, svg")).toBeNull();
  });

  it("项目里一个 Agent 都没有：同一种形，并说清 Agent 从哪来", () => {
    renderProjectPane([{ sync_id: "p-1", name: "server" }]);

    const empty = screen.getByTestId("project-agents-empty");
    expect(within(empty).getByTestId("empty-icon")).toBeTruthy();
    expect(empty.textContent).toContain("desktop");
  });
});

/**
 * 项目树同样是「还没取到」与「一个都没有」共用一个空清单（`/v1/workspace/projects`
 * 单独取，`projects` 的初值是空数组）。两件事在这一屏上说的话完全不同，而且第二
 * 条错得更久：选中项是 `useState` 的**初值**，项目晚一步到的话它永远停在 null
 * ——左边树里项目都列出来了，右半屏还挂着「还没有项目，去建一个」，除非用户自己
 * 点一下。这不是闪一下，是卡住。
 */
describe("从项目里挑：清单还在路上", () => {
  function renderProjectPane(
    projects: NewConvProject[],
    props: { projectsSettled?: boolean } = {},
  ) {
    return render(
      <ThemeProvider>
        <ProjectAgentPane
          projects={projects}
          agents={[]}
          onPick={vi.fn()}
          onBack={vi.fn()}
          {...props}
        />
      </ThemeProvider>,
    );
  }

  it("Given 项目还没问回来, When 打开这一屏, Then 摆骨架而不是「还没有项目」", () => {
    renderProjectPane([], { projectsSettled: false });

    expect(screen.queryByTestId("project-none-yet")).toBeNull();
    expect(screen.queryByText("No projects yet.")).toBeNull();
    expect(screen.getByTestId("project-tree-skeleton")).toBeTruthy();
  });

  it("Given 项目晚一步才到, When 它到了, Then 选中跟上第一个,不永久停在空态", () => {
    const { rerender } = renderProjectPane([], { projectsSettled: false });

    rerender(
      <ThemeProvider>
        <ProjectAgentPane
          projects={[{ sync_id: "p-1", name: "server" }]}
          agents={[]}
          onPick={vi.fn()}
          onBack={vi.fn()}
        />
      </ThemeProvider>,
    );

    expect(screen.queryByTestId("project-none-yet")).toBeNull();
    // 选中落在第一个项目上：右半屏谈的是它（这个项目里一个 Agent 都没有）。
    expect(screen.getByTestId("project-agents-empty")).toBeTruthy();
  });

  // 上面两条钉的是组件自己；这一条钉的是**接线**——「问过了没有」这一格由页面持有，
  // 不传下去的话组件那两条守卫一次都走不到（挑 Agent 那一处此前正是这么漏的）。
  it("Given 页面上项目那一路还没回来, When 走到这一屏, Then 摆的是骨架", async () => {
    stubReads();
    const base = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, init) =>
      path.startsWith("/v1/workspace/projects")
        ? new Promise(() => {}) // 永不落定
        : base(path, init),
    );
    renderChat();

    fireEvent.click(
      await screen.findByRole("button", {
        name: "Start your first conversation",
      }),
    );
    fireEvent.click(await screen.findByTestId("new-conversation-from-project"));

    await screen.findByTestId("project-agent-pane");
    expect(screen.queryByTestId("project-none-yet")).toBeNull();
    expect(screen.getByTestId("project-tree-skeleton")).toBeTruthy();
  });
});

describe("开着新对话时还回得去", () => {
  // 桌面右栏被「新对话」接管之后，左栏那一列会话仍然点得动——点了就该回到那条
  // 会话。不清掉 compose 的话，点哪一行右栏都纹丝不动，人被困在挑 Agent 那一屏，
  // 除了真开一条对话没有别的出路。
  it("点左栏的一条会话，右栏从新对话回到那条会话", async () => {
    stubReads({}, [mirroredSession]);
    renderChat();

    fireEvent.click(
      await screen.findByRole("button", { name: "New conversation" }),
    );
    expect(await screen.findByTestId("new-conversation-pane")).toBeTruthy();

    fireEvent.click(await screen.findByText("重构登录页"));

    await waitFor(() =>
      expect(screen.queryByTestId("new-conversation-pane")).toBeNull(),
    );
  });

  /*
    同一段空窗也落在左栏点行上：右栏要重新去问一次 `/v1/agent-sessions?conversation_id=`,
    而那一行的标题**就在刚点的那一行上**。等一次往返只为拿回已经有的东西,期间头部
    写着裸会话号。

    断言就落在点击**返回的那一刻**:`fireEvent.click` 会把渲染与 effect 刷掉,但
    那次取数的 promise 还没兑现 —— 这一帧正是用户看到闪动的那一帧。
  */
  it("点行进右栏那一刻,头部写的是这一行的标题,不是裸会话号", async () => {
    stubReads({}, [mirroredSession]);
    renderChat();

    fireEvent.click(await screen.findByText("重构登录页"));

    expect(
      within(screen.getByTestId("session-detail-identity")).getByRole("heading")
        .textContent,
    ).toBe("重构登录页");
  });

  it("从 draft 那一步点回一条会话同样回得去", async () => {
    stubReads({}, [mirroredSession]);
    mockFetchPlan.mockResolvedValue(availablePlan);
    renderChat();

    fireEvent.click(
      await screen.findByRole("button", { name: "New conversation" }),
    );
    fireEvent.click(await screen.findByTestId("agent-pick-agent-1"));
    expect(await screen.findByTestId("draft-session")).toBeTruthy();

    fireEvent.click(screen.getByText("重构登录页"));

    await waitFor(() =>
      expect(screen.queryByTestId("draft-session")).toBeNull(),
    );
  });
});

/**
 * 项目组头上那颗 ＋ 问的是「**在这个项目里**开对话」（规格 2026-08-20 决策 10），
 * 不是「挑一个 Agent」。它落进草稿时项目必须已经填好——否则那颗 ＋ 与顶栏那颗
 * 「新对话」做的是同一件事，组头这个入口等于在说谎，用户还得再挑一次项目。
 */
describe("从项目组头的 ＋ 开对话", () => {
  it("项目跟着一起带进草稿：计划按这个项目算，chip 上也是它", async () => {
    stubReads({}, [{ ...mirroredSession, project_sync_id: "proj-1" }]);
    mockFetchPlan.mockResolvedValue(availablePlan);
    renderChat();

    // Radix 的浮层开在 pointerdown 上，不是 click。
    const add = await screen.findByTestId("project-add-proj-1");
    fireEvent.pointerDown(add, { button: 0, ctrlKey: false });
    fireEvent.click(add);
    fireEvent.click(await screen.findByTestId("project-member-option-agent-1"));

    expect(await screen.findByTestId("draft-session")).toBeTruthy();
    await waitFor(() =>
      expect(mockFetchPlan).toHaveBeenCalledWith(
        expect.objectContaining({
          agentSyncId: "agent-1",
          projectSyncId: "proj-1",
        }),
      ),
    );
    expect(
      (await screen.findByTestId("draft-project-chip")).textContent,
    ).toContain("frontend");
    // 页头 meta 里项目那一段是会截断的长名：共享包的段默认 shrink-0，这一段要声明
    // 可缩，盒被压窄时省略号才出得来。
    const projectPart = await screen.findByTestId("draft-header-meta-project");
    expect(projectPart.textContent).toContain("frontend");
    expect(projectPart.className).toMatch(/(^|\s)min-w-0(\s|$)/);
    expect(projectPart.className).not.toMatch(/(^|\s)shrink-0(\s|$)/);
  });
});

/**
 * 窄屏没有第二栏可以落这条新会话：挑 Agent 是底部弹层、草稿占满整屏，派发成功
 * 之后只能下钻到会话页——那也正是移动端读一条已有对话的形态（索引行就是链接）。
 */
describe("移动端派发成功后的落地", () => {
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

  afterAll(() => {
    window.matchMedia = originalMatchMedia;
  });

  it("跳到会话页，而不是留在索引上", async () => {
    mockMobileViewport();
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    mockDispatch.mockResolvedValue({
      conversationId: "99",
      deviceId: 20,
      deviceFingerprint: "fp-a",
      peerFingerprint: "fp-web",
      title: "跑一下失败的测试",
      userText: "跑一下失败的测试",
      modelPinned: true,
      reasoningEffortPinned: true,
      savedToAccount: true,
    });
    renderChat();
    await openDraft();

    await typeInDraft("跑一下失败的测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    await waitFor(() => expect(mockDispatch).toHaveBeenCalledTimes(1));
    // 单列没有第二栏：整屏换成这条会话的详情，地址是它自己的。
    await waitFor(() => expect(currentPath()).toBe("/chat/99"));
    expect(await screen.findByTestId("session-detail-view")).toBeTruthy();
  });
});

/**
 * 草稿页底栏的两颗控件（规格 2026-08-24-draft-session-composer-pills）。
 *
 * 此前这一屏一颗都没有：用户在发出第一句之前既看不见这一轮会用哪个档位、哪个
 * 模型，也改不了——要等派发成功进了详情页才第一次见到它们。而桌面端在同一处
 * （chat-panel 的「还没有对话」那一路）两颗都在。
 *
 * 档位只能问执行端本人：服务端不掌握任何后端的档位集合。所以这一屏在计划落定时
 * 就连上选中那台机器，问 `runtime.capabilities` 与 `runtime.session.list`。
 */
describe("草稿页的权限档位与模型控件", () => {
  const engineReads = {
    "/v1/engine/profiles": {
      profiles: [
        {
          sync_id: "p-1",
          provider_key: "pk-1",
          model_key: "mk-1",
          // 空 = 管理员没在 Agent 后端上预设档位。这一格非空的用例各自就地覆盖，
          // 免得「账号侧压过执行端」那条口径悄悄渗进本来无关的几条里。
          config: { defaultPermissionMode: "" },
        },
      ],
    },
    "/v1/engine/providers": {
      providers: [
        {
          provider_key: "pk-1",
          name: "Anthropic",
          type: "anthropic",
          default_model_key: "mk-1",
          enabled: true,
          models: [
            {
              model_key: "mk-1",
              model_id: "claude-sonnet-4-6",
              name: "Sonnet",
              enabled: true,
            },
            {
              model_key: "mk-2",
              model_id: "claude-opus-4-6",
              name: "Opus",
              enabled: true,
            },
          ],
        },
      ],
    },
  };

  /**
   * 让这一屏连上选中那台机器，并规定它怎么回答能力与清单两问。
   *
   * 清单里顺带放一条 99 号会话：派发成功后右栏就地换成它的真实详情，那一屏
   * 同样要靠这条连接把摘要问出来。
   */
  function stubMachine(
    caps: unknown,
    list: unknown = {
      sessions: [
        {
          conversationId: "99",
          title: "跑一下失败的测试",
          agentSyncId: "agent-1",
          backendType: "claudecode",
          lifecycleState: "idle",
          latestSeq: 0,
          peerFingerprint: "fp-a",
        },
      ],
    },
    relayState: "connected" | "reconnecting" = "connected",
  ) {
    const request = vi.fn(async (method: unknown) => {
      if (method === rpcMethods.runtimeCapabilities) {
        if (caps instanceof Error) throw caps;
        return caps;
      }
      if (method === rpcMethods.sessionList) return list;
      if (method === rpcMethods.sessionPendingWaiters)
        return { toolPermissions: [], askUserQuestions: [] };
      return {};
    });
    mockUseRelay.mockReturnValue({
      client: {
        request,
        attach: vi.fn(async () => ({})),
        catchUp: vi.fn(async () => {}),
        setCursor: vi.fn(),
        getCursor: vi.fn(() => 0),
        close: vi.fn(),
      } as never,
      relayState,
      relayTicket,
      relayTicketError: null,
      handshakeRejection: null,
      reconnect: vi.fn(),
    });
    return request;
  }

  // 同一份应答里另一格：`capabilities` 是一串 {name, enabled}。
  const capsWithEffort = {
    capabilities: [{ name: "reasoning_effort", enabled: true }],
    permissionMode: { allowedModes: [] },
  };

  // Protobuf 的 RuntimeCapabilitiesResponse：档位在自己那一格 permission_mode 上。
  const fourModes = {
    capabilities: [],
    permissionMode: {
      allowedModes: ["default", "acceptEdits", "plan", "bypassPermissions"],
      defaultMode: "acceptEdits",
      order: ["default", "acceptEdits", "plan", "bypassPermissions"],
      switchableDuringTurn: true,
    },
  };

  beforeEach(() => {
    stubReads(engineReads);
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    mockDispatch.mockResolvedValue({
      conversationId: "99",
      deviceId: 20,
      deviceFingerprint: "fp-a",
      peerFingerprint: "fp-web",
      title: "跑一下失败的测试",
      userText: "跑一下失败的测试",
      modelPinned: true,
      reasoningEffortPinned: true,
      savedToAccount: true,
    });
  });

  it("Given 计划落定, When 打开草稿, Then 两颗控件都在，档位起手值是执行端报的默认档", async () => {
    stubMachine(fourModes);
    renderChat();
    await openDraft();
    await awaitDraftComposer();

    const pill = await screen.findByRole("button", { name: /Permission mode/ });
    // 账号侧没有预设（engineReads 里那一格是空串），此时起手值取执行端自己报的
    // DefaultMode，不是本站写死的第一档。
    expect(pill.textContent).toContain("Accept Edits");
    expect(screen.getByTestId("composer-model-target")).toBeTruthy();
  });

  /**
   * 账号侧那一档必须压过执行端报的 DefaultMode。
   *
   * claudecode 的 DefaultMode 是 runtime 能力矩阵里写死的常量 "acceptEdits"
   * （agentre `runtimes/claudecode/runtime.go`），不是「这台机器的偏好」；把它排在
   * 管理员预设前面，等于让 Agent 上配的 bypass 永远够不着。而且这一档会**显式**
   * 随第一句过线，执行端 `CreatePermissionMode` 收到非空值就直接采信，连它自己那
   * 条 backend 兜底也一并跳过——所以这不只是显示错，会话是真的按错的档起手的。
   *
   * 顺序与桌面端 `normalizePermissionMode(raw, allowed, defaultMode, backendDefault)`
   * 同一份实现，也与本站会话详情页同一条口径。
   */
  it("Given Agent 后端预设了 bypass, When 打开草稿, Then 起手值是账号侧那一档并随第一句过线", async () => {
    stubReads({
      ...engineReads,
      "/v1/engine/profiles": {
        profiles: [
          {
            sync_id: "p-1",
            provider_key: "pk-1",
            model_key: "mk-1",
            config: { defaultPermissionMode: "bypassPermissions" },
          },
        ],
      },
    });
    stubMachine(fourModes);
    renderChat();
    await openDraft();
    await awaitDraftComposer();

    // pill 这个**元素**随输入框一起渲染，而它脸上的字来自机器能力那条查询——
    // 等到元素不等于等到字。同步读会读到还没落定的那一版。
    const pill = await screen.findByRole("button", { name: /Permission mode/ });
    await waitFor(() => expect(pill.textContent).toContain("Bypass"));

    await typeInDraft("跑一下失败的测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    await waitFor(() => expect(mockDispatch).toHaveBeenCalledTimes(1));
    expect(mockDispatch.mock.calls[0][0].permissionMode).toBe(
      "bypassPermissions",
    );
  });

  /**
   * 归一化的另一半：账号侧那一档如果不在这台机器报的集合里（换了执行目标、或后端
   * 换了种类），它就不算数，退回执行端的默认档，而不是把一个这台机器不认的字面量
   * 摆上去、再随第一句发出去让执行端报非法。
   */
  it("Given 账号侧那一档不在这台机器的集合里, When 打开草稿, Then 退回执行端的默认档", async () => {
    stubReads({
      ...engineReads,
      "/v1/engine/profiles": {
        profiles: [
          {
            sync_id: "p-1",
            provider_key: "pk-1",
            model_key: "mk-1",
            config: { defaultPermissionMode: "bypassPermissions" },
          },
        ],
      },
    });
    stubMachine({
      capabilities: [],
      permissionMode: {
        allowedModes: ["default", "plan"],
        defaultMode: "default",
        order: ["default", "plan"],
        switchableDuringTurn: true,
      },
    });
    renderChat();
    await openDraft();
    await awaitDraftComposer();

    const pill = await screen.findByRole("button", { name: /Permission mode/ });
    expect(pill.textContent).toContain("Default");
    expect(pill.textContent).not.toContain("Bypass");
  });

  it("Given 机器答不出档位, When 打开草稿, Then 直接说明问不到，不显示 unknown 档位", async () => {
    stubMachine(new Error("machine says no"));
    renderChat();
    await openDraft();
    await awaitDraftComposer();

    expect(
      screen.queryByRole("button", { name: /Permission mode/ }),
    ).toBeNull();
    expect(
      await screen.findByText(
        "This machine cannot list permission modes right now",
      ),
    ).toBeTruthy();
  });

  // 与上一条是两件不同的事，但只有上一条值得说：这一条是稳定答案（这个后端没有
  // 权限门），底栏空着就是完整的答案，与桌面端同一处置；上一条是本该有档却问不
  // 出来，属于异常，仍要说。
  it("Given 后端本来就没有权限门, When 打开草稿, Then 控件整颗不摆，且档位不随第一句过线", async () => {
    const request = stubMachine({
      capabilities: [],
      permissionMode: { allowedModes: [] },
    });
    renderChat();
    await openDraft();
    await awaitDraftComposer();

    // 应答已消费：底栏要说的话此刻早该在了。
    await waitFor(() =>
      expect(request).toHaveBeenCalledWith(
        rpcMethods.runtimeCapabilities,
        expect.anything(),
      ),
    );
    expect(
      screen.queryByRole("button", { name: /Permission mode/ }),
    ).toBeNull();
    expect(
      screen.queryByText("This backend has no permission modes"),
    ).toBeNull();

    await typeInDraft("hi");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    await waitFor(() => expect(mockDispatch).toHaveBeenCalledTimes(1));
    // piagent 那一路把 RunParams.PermissionMode 当远端 generation token 比对，
    // 塞一个真档位进去会让那一轮被判成 stale —— 闸门是「执行端报了非空集合」，
    // 不是在本站按后端类型写死一条黑名单。
    expect(mockDispatch.mock.calls[0][0].permissionMode).toBeUndefined();
  });

  it("Given 旧连接正在重连, When 发第一句, Then 不把未就绪 client 交给派发", async () => {
    stubMachine(fourModes, undefined, "reconnecting");
    renderChat();
    await openDraft();
    await awaitDraftComposer();

    await typeInDraft("hi");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    await waitFor(() => expect(mockDispatch).toHaveBeenCalledTimes(1));
    expect(mockDispatch.mock.calls[0][0].client).toBeUndefined();
  });

  it("Given Agent 后端绑了模型, When 打开草稿, Then 模型 pill 是跟随绑定态并写出解析到的模型", async () => {
    stubMachine(fourModes);
    renderChat();
    await openDraft();
    await awaitDraftComposer();

    const pill = await screen.findByRole("button", {
      name: /Provider and model/,
    });
    // 同上：元素先在，字后到。模型名是这两句里最晚落定的那一样，等它。
    // 脸上写的是展示名而不是模型 ID —— 与桌面端、与包里触发器同一条口径。
    await waitFor(() => expect(pill.textContent).toContain("Sonnet"));
    expect(pill.textContent).not.toContain("claude-sonnet-4-6");
    expect(pill.textContent).toContain("Follow agent binding");
  });

  it("Given 用户改了档位又挑了模型, When 发出第一句, Then 两样都随它过线", async () => {
    stubMachine(fourModes);
    renderChat();
    await openDraft();
    await awaitDraftComposer();

    // 菜单项来自各自那条目录查询：把菜单点开不等于选项已经在里面了。
    fireEvent.click(
      await screen.findByRole("button", { name: /Permission mode/ }),
    );
    fireEvent.click(await screen.findByRole("option", { name: /Plan/ }));
    const modelPill = await screen.findByRole("button", {
      name: /Provider and model/,
    });
    fireEvent.click(modelPill);
    fireEvent.click(await screen.findByRole("option", { name: /Opus/ }));
    // 点中不等于选中：挑的那一档要先落进控件自己的状态，才谈得上随第一句过线。
    // 判据取控件脸上的字——这是它对外唯一说得出「我此刻带着什么」的地方。脸上
    // 写的是展示名，与菜单里那一项同名（与上一条用例同一条口径）。
    await waitFor(() => expect(modelPill.textContent).toContain("Opus"));

    await typeInDraft("跑一下失败的测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    await waitFor(() => expect(mockDispatch).toHaveBeenCalledTimes(1));
    const input = mockDispatch.mock.calls[0][0];
    expect(input.permissionMode).toBe("plan");
    expect(input.modelTarget).toEqual({
      providerKey: "pk-1",
      modelKey: "mk-2",
    });
  });

  // 草稿里挑的模型在派发成功那一刻才随会话落库；「最近使用」只记落了库的目标，与
  // 桌面端同一条规则（共享 recents 的约定：由消费方在保存成功后记录）。
  it("Given 用户挑了模型, When 第一句派发成功, Then 这一目标进入最近使用", async () => {
    stubMachine(fourModes);
    renderChat();
    await openDraft();
    await awaitDraftComposer();

    const modelPill = await screen.findByRole("button", {
      name: /Provider and model/,
    });
    fireEvent.click(modelPill);
    fireEvent.click(await screen.findByRole("option", { name: /Opus/ }));
    await waitFor(() => expect(modelPill.textContent).toContain("Opus"));
    // 只是挑中还没落库：不进最近使用。
    expect(
      localStorage.getItem("agentre.modelTargetPicker.recent.v1.chat.local"),
    ).toBeNull();

    await typeInDraft("跑一下失败的测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    await waitFor(() =>
      expect(
        JSON.parse(
          localStorage.getItem(
            "agentre.modelTargetPicker.recent.v1.chat.local",
          ) ?? "null",
        ),
      ).toEqual([{ providerKey: "pk-1", modelKey: "mk-2" }]),
    );
  });

  it("Given 用户挑了模型, When 第一句派发失败, Then 不进最近使用", async () => {
    stubMachine(fourModes);
    mockDispatch.mockRejectedValue(new Error("relay down"));
    renderChat();
    await openDraft();
    await awaitDraftComposer();

    const modelPill = await screen.findByRole("button", {
      name: /Provider and model/,
    });
    fireEvent.click(modelPill);
    fireEvent.click(await screen.findByRole("option", { name: /Opus/ }));
    await waitFor(() => expect(modelPill.textContent).toContain("Opus"));

    await typeInDraft("跑一下失败的测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    await waitFor(() => expect(mockDispatch).toHaveBeenCalledTimes(1));
    // 失败会把这句话还回输入框 —— 等它落定，确认失败分支已经走完。
    await waitFor(() =>
      expect(draftEditable().textContent).toContain("跑一下失败的测试"),
    );
    expect(
      localStorage.getItem("agentre.modelTargetPicker.recent.v1.chat.local"),
    ).toBeNull();
  });

  /**
   * 草稿页的第三颗控件：会话级思考力度（规格 2026-09-01）。草稿态还没有会话行，
   * 所选档位是纯瞬态的，随第一句一并过线（并由派发在 ack 之后补钉）。
   *
   * 支不支持同样问执行端本人：能力位为假（openclaw）时整颗不渲染。
   */
  it("Given 后端声明 reasoning_effort, When 选一档并发出第一句, Then 它随第一句过线", async () => {
    stubMachine(capsWithEffort);
    renderChat();
    await openDraft();
    await awaitDraftComposer();

    fireEvent.click(
      await screen.findByRole("button", { name: /Reasoning effort/ }),
    );
    fireEvent.click(screen.getByRole("option", { name: "xhigh" }));

    await typeInDraft("跑一下失败的测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    await waitFor(() => expect(mockDispatch).toHaveBeenCalledTimes(1));
    expect(mockDispatch.mock.calls[0][0].reasoningEffort).toBe("xhigh");
  });

  it("Given 后端没有这个能力, When 打开草稿, Then 力度控件整颗不摆", async () => {
    const request = stubMachine(fourModes);
    renderChat();
    await openDraft();
    await awaitDraftComposer();

    await waitFor(() =>
      expect(request).toHaveBeenCalledWith(
        rpcMethods.runtimeCapabilities,
        expect.anything(),
      ),
    );
    expect(screen.queryByTestId("composer-reasoning-effort")).toBeNull();
  });

  // 钉不住不影响这条对话开起来（第一轮就是按所选模型跑的），但后续轮次会回到跟随
  // 绑定。不说的话，详情页会对着一条其实没钉住的对话显示「跟随 Agent 绑定」，
  // 而用户明明选过 —— 一句他无法证伪的假话。
  it("Given 模型没能钉住, When 进了这条新对话, Then 详情页如实说出来", async () => {
    // 详情那一屏要认得出承载它的那台机器（/v1/devices 非空）才铺得开输入框。
    stubReads(engineReads, [mirroredSession]);
    stubMachine(fourModes);
    mockDispatch.mockResolvedValue({
      conversationId: "99",
      deviceId: 20,
      deviceFingerprint: "fp-a",
      peerFingerprint: "fp-web",
      title: "跑一下失败的测试",
      userText: "跑一下失败的测试",
      modelPinned: false,
      reasoningEffortPinned: true,
      savedToAccount: true,
    });
    // 左栏已经有一行了，空态那颗主动作不在：走 compose 那个入口进草稿。
    renderChat("/chat?compose=1");
    fireEvent.click(await screen.findByTestId("agent-pick-agent-1"));
    await screen.findByTestId("draft-session");
    await awaitDraftComposer();

    await typeInDraft("跑一下失败的测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    expect(await screen.findByTestId("session-detail-view")).toBeTruthy();
    await waitFor(
      () =>
        expect(screen.getByTestId("composer-model-note").textContent).toBe(
          "This conversation could not pin your model choice; the first turn used it, later turns follow the agent binding",
        ),
      { timeout: 3000 },
    );
  });

  /*
    力度没能钉住，与模型没能钉住是同一件事：第一轮按所选档位跑了，后续轮次会回到
    跟随引擎配置。不说的话，详情页会对着一条其实没钉住的对话显示「默认」，而用户
    明明选过 —— 一句他无法证伪的假话，正是这一轮规格在治的东西。
  */
  it("Given 力度没能钉住, When 进了这条新对话, Then 详情页如实说出来", async () => {
    stubReads(engineReads, [mirroredSession]);
    stubMachine(capsWithEffort);
    mockDispatch.mockResolvedValue({
      conversationId: "99",
      deviceId: 20,
      deviceFingerprint: "fp-a",
      peerFingerprint: "fp-web",
      title: "跑一下失败的测试",
      userText: "跑一下失败的测试",
      modelPinned: true,
      reasoningEffortPinned: false,
      savedToAccount: true,
    });
    renderChat("/chat?compose=1");
    fireEvent.click(await screen.findByTestId("agent-pick-agent-1"));
    await screen.findByTestId("draft-session");
    await awaitDraftComposer();

    await typeInDraft("跑一下失败的测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    expect(await screen.findByTestId("session-detail-view")).toBeTruthy();
    await waitFor(
      () =>
        expect(screen.getByTestId("composer-effort-note").textContent).toBe(
          "This conversation could not pin your reasoning effort; the first turn used it, later turns follow the engine profile",
        ),
      { timeout: 3000 },
    );
  });

  /*
    交接那一拍的标题。

    右栏换成真详情时，这一屏什么都还没问到：`session.list` 要等中继票 + WS +
    attach，账号镜像那一行要等一次 HTTP。两条都没落地时头部退回 `#<身份前 8 位>` ——
    一串十六进制，既不是这条对话的名字，也不是用户认得的任何东西。实测在联调
    机上摆了约 800 毫秒，正好是「消息发出去之后画面在闪」的那一段。

    而这个名字**派发那一刻就在手里**：标题就是 `deriveTitle(第一句话)`，
    `dispatchNewConversation` 自己算出来送给 daemon 的那一份。交接时把它一起递
    过来，头部第一帧就说得出这条对话叫什么，不必等任何一次往返。
  */
  it("Given 摘要与镜像都还没落地, When 右栏换成详情, Then 头部写的是刚发出去那一句,不是裸身份", async () => {
    stubReads(engineReads, [mirroredSession]);
    // 清单里**没有** 99 号：摘要这条来路就停在这儿。镜像那一行是 42 号，也配不上
    // ——两条来路都空着，正是交接那一拍的样子，只是把它定住了。
    stubMachine(fourModes, { sessions: [] });
    mockDispatch.mockResolvedValue({
      conversationId: "99",
      deviceId: 20,
      deviceFingerprint: "fp-a",
      peerFingerprint: "fp-web",
      title: "跑一下失败的测试",
      userText: "跑一下失败的测试",
      modelPinned: true,
      reasoningEffortPinned: true,
      savedToAccount: true,
    });
    renderChat("/chat?compose=1");
    fireEvent.click(await screen.findByTestId("agent-pick-agent-1"));
    await screen.findByTestId("draft-session");
    await awaitDraftComposer();

    await typeInDraft("跑一下失败的测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    expect(await screen.findByTestId("session-detail-view")).toBeTruthy();
    await waitFor(() =>
      expect(
        within(screen.getByTestId("session-detail-identity")).getByRole(
          "heading",
        ).textContent,
      ).toBe("跑一下失败的测试"),
    );
    expect(screen.queryByText("#99")).toBeNull();
  });

  // 没有选中的机器就没有「哪个后端」这一问：此刻摆一颗禁用的 pill 是在暗示
  // 「有台机器只是暂时答不上来」。
  it("Given 一档都不可用, When 打开草稿, Then 两颗控件整块不摆", async () => {
    stubMachine(fourModes);
    mockFetchPlan.mockResolvedValue(allUnavailablePlan);
    renderChat();
    await openDraft();
    await screen.findByTestId("new-session-no-device");

    expect(screen.queryByTestId("composer-model-target")).toBeNull();
    expect(
      screen.queryByRole("button", { name: /Permission mode/ }),
    ).toBeNull();
  });
});

/**
 * 草稿页模型 pill 的 CLI 自带模型段（规格 2026-10-26）：同一颗 pill、选择随第一句
 * 过线（不追加 notice），与供应商目标互斥，没选就什么都不带。
 */
describe("草稿页的 CLI 自带模型", () => {
  const cliCatalog = {
    models: [
      { value: "sonnet", label: "CLI Sonnet", modelId: "claude-sonnet-4-6" },
      { value: "opus", label: "CLI Opus", modelId: "claude-opus-4-7" },
    ],
    effectiveValue: "sonnet",
    effectiveModelId: "claude-sonnet-4-6",
  };
  const providers = {
    providers: [
      {
        provider_key: "pk-1",
        name: "Anthropic",
        type: "anthropic",
        default_model_key: "mk-1",
        enabled: true,
        models: [
          {
            model_key: "mk-1",
            model_id: "claude-sonnet-4-6",
            name: "Sonnet",
            enabled: true,
          },
        ],
      },
    ],
  };
  const cliBackend = {
    sync_id: "p-1",
    type: "claudecode",
    provider_key: "",
    model_key: "",
    env_json: "",
    reasoning_effort: "",
    config: { defaultPermissionMode: "" },
  };

  function stubCLIMachine() {
    const request = vi.fn(async (method: unknown) => {
      if (method === rpcMethods.sessionList)
        return {
          sessions: [
            {
              conversationId: "99",
              title: "跑一下失败的测试",
              agentSyncId: "agent-1",
              backendType: "claudecode",
              lifecycleState: "idle",
              latestSeq: 0,
              peerFingerprint: "fp-a",
            },
          ],
        };
      if (method === rpcMethods.sessionPendingWaiters)
        return { toolPermissions: [], askUserQuestions: [] };
      return {};
    });
    mockUseRelay.mockReturnValue({
      client: {
        request,
        attach: vi.fn(async () => ({})),
        catchUp: vi.fn(async () => {}),
        setCursor: vi.fn(),
        getCursor: vi.fn(() => 0),
        close: vi.fn(),
      } as never,
      relayState: "connected",
      relayTicket,
      relayTicketError: null,
      handshakeRejection: null,
      reconnect: vi.fn(),
    });
  }

  beforeEach(() => {
    stubReads({
      "/v1/engine/profiles": { profiles: [cliBackend] },
      "/v1/engine/providers": providers,
      "/v1/engine/device-cli-paths": { cli_paths: [] },
    });
    vi.mocked(listCLIModelsOn).mockReset();
    vi.mocked(listCLIModelsOn).mockResolvedValue(cliCatalog);
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    stubCLIMachine();
    mockDispatch.mockResolvedValue({
      conversationId: "99",
      deviceId: 20,
      deviceFingerprint: "fp-a",
      peerFingerprint: "fp-web",
      title: "跑一下失败的测试",
      userText: "跑一下失败的测试",
      modelPinned: true,
      reasoningEffortPinned: true,
      savedToAccount: true,
    });
  });

  async function openPill() {
    renderChat();
    await openDraft();
    await awaitDraftComposer();
    const pill = await screen.findByRole("button", {
      name: /Provider and model/,
    });
    await waitFor(() => expect(pill.textContent).toContain("CLI Sonnet"), {
      timeout: 3_000,
    });
    return pill;
  }

  async function send() {
    await typeInDraft("跑一下失败的测试");
    const btn = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(btn.hasAttribute("disabled")).toBe(false));
    fireEvent.click(btn);
    await waitFor(() => expect(mockDispatch).toHaveBeenCalledTimes(1));
    return mockDispatch.mock.calls[0][0];
  }

  it("Given 挑了一项 CLI 模型, When 发出第一句, Then 选择随派发交出去", async () => {
    const pill = await openPill();
    fireEvent.click(pill);
    fireEvent.click(await screen.findByRole("option", { name: /CLI Opus/ }));
    await waitFor(() => expect(pill.textContent).toContain("CLI Opus"));

    const input = await send();
    expect(input.cliModel).toEqual({ mode: "fixed", value: "opus" });
    expect(input.modelTarget?.providerKey ?? "").toBe("");
  });

  it("Given 没动过 pill, When 发出第一句, Then 不交出 CLI 选择", async () => {
    await openPill();
    const input = await send();
    expect(input.cliModel?.mode ?? "").toBe("");
  });

  it("Given 先挑了 CLI 模型再挑供应商目标, When 发出第一句, Then 只交出供应商目标", async () => {
    const pill = await openPill();
    fireEvent.click(pill);
    fireEvent.click(await screen.findByRole("option", { name: /CLI Opus/ }));
    await waitFor(() => expect(pill.textContent).toContain("CLI Opus"));
    fireEvent.click(pill);
    fireEvent.click(await screen.findByRole("option", { name: /^Sonnet/ }));
    await waitFor(() => expect(pill.textContent).not.toContain("CLI Opus"));

    const input = await send();
    expect(input.modelTarget).toEqual({
      providerKey: "pk-1",
      modelKey: "mk-1",
    });
    expect(input.cliModel?.mode ?? "").toBe("");
  });

  // 「跟随 Agent 绑定」那一项在 CLI 段出现时走的是供应商目标的 onChange（两格皆空），
  // 它同样是「回到跟随」——不能只清供应商目标而把上一次挑的 CLI 模型留着带过线。
  it("Given 挑了 CLI 模型后又选回跟随 Agent 绑定, When 发出第一句, Then 不交出 CLI 选择", async () => {
    const pill = await openPill();
    fireEvent.click(pill);
    fireEvent.click(await screen.findByRole("option", { name: /CLI Opus/ }));
    await waitFor(() => expect(pill.textContent).toContain("CLI Opus"));
    fireEvent.click(pill);
    fireEvent.click(
      await screen.findByRole("option", { name: /Follow agent binding/ }),
    );
    await waitFor(() => expect(pill.textContent).not.toContain("CLI Opus"));

    const input = await send();
    expect(input.cliModel?.mode ?? "").toBe("");
    expect(input.modelTarget?.providerKey ?? "").toBe("");
  });

  it("Given Agent 绑着供应商, When 发出第一句, Then 不交出 CLI 选择", async () => {
    stubReads({
      "/v1/engine/profiles": {
        profiles: [{ ...cliBackend, provider_key: "pk-1", model_key: "mk-1" }],
      },
      "/v1/engine/providers": providers,
      "/v1/engine/device-cli-paths": { cli_paths: [] },
    });
    renderChat();
    await openDraft();
    await awaitDraftComposer();
    await screen.findByRole("button", { name: /Provider and model/ });
    const input = await send();
    expect(input.cliModel?.mode ?? "").toBe("");
  });
});

/**
 * 交接那一拍：右栏从草稿换成真详情，而转录的两条来路都还在路上（账号镜像是一次
 * HTTP，中继要票 + WS + attach + 补齐）。
 *
 * 草稿那一屏在派发在飞时已经把用户刚说的那句话与三点画出来了；交接之后详情从空
 * 事件表起手，于是那一段被一片骨架顶掉，等两条来路之一落地才回来 —— 用户发出第一句
 * 之后眼看着自己的话消失、界面重搭一遍，而那正是他最想知道「开起来了没有」的时候。
 */
describe("交接那一拍：刚发出去的第一句不掉下去", () => {
  beforeEach(() => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    mockDispatch.mockResolvedValue({
      conversationId: "99",
      deviceId: 20,
      deviceFingerprint: "fp-a",
      peerFingerprint: "fp-web",
      title: "跑一下失败的测试",
      userText: "跑一下失败的测试",
      modelPinned: true,
      reasoningEffortPinned: true,
      savedToAccount: true,
    });
  });

  it("Given 转录两条来路都还没落地, When 右栏换成详情, Then 那句话与三点接着留在转录里", async () => {
    renderChat("/chat?compose=1");
    fireEvent.click(await screen.findByTestId("agent-pick-agent-1"));
    await screen.findByTestId("draft-session");
    await typeInDraft("跑一下失败的测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    const view = await screen.findByTestId("session-detail-view");
    expect(within(view).queryByTestId("draft-pending")).toBeNull();

    // 标题那一格也写着同一句，所以只认转录那一带。
    const scroll = await screen.findByTestId("session-detail-scroll");
    await waitFor(() =>
      expect(within(scroll).queryByText("跑一下失败的测试")).toBeTruthy(),
    );
    expect(screen.getByRole("status", { name: "Generating" })).toBeTruthy();
    // 手上有东西可画就不摆骨架：骨架说的是「什么都还没有」。
    expect(within(scroll).queryByTestId("transcript-skeleton")).toBeNull();
  });

  /**
   * 派发成功之后那台机器随即掉线（派发那一刻它还在）。
   *
   * 接力那一条只在「还有理由认为转录会来」时算数：机器够不着时它得让位给那句
   * 「读不到」，否则三点会对着一台没人在的机器一直转 —— 那是在替远端撒谎，
   * 与转录那边「通道断了就先说通道」是同一条规矩。
   */
  it("Given 派发完那台机器就掉线, When 右栏换成详情, Then 让位给「读不到」而不是一直转三点", async () => {
    stubReads();
    // 设备名单那一路 stubReads 自己答（恒为在线），要的正好相反：包一层，只把
    // 这一条换掉 —— 派发那一刻它还在，落地那一屏问到的已经是离线。
    const reads = mockedApi.getMockImplementation();
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) =>
      path === "/v1/devices"
        ? {
            devices: [
              {
                id: 20,
                name: "Study Mini",
                kind: "agentred",
                fingerprint: "fp-a",
                online: false,
                status: 1,
              },
            ],
          }
        : reads!(path, init),
    );
    renderChat("/chat?compose=1");
    fireEvent.click(await screen.findByTestId("agent-pick-agent-1"));
    await screen.findByTestId("draft-session");
    await typeInDraft("跑一下失败的测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    expect(
      await screen.findByTestId("session-history-unavailable"),
    ).toBeTruthy();
    expect(screen.queryByRole("status", { name: "Generating" })).toBeNull();
  });
});

/**
 * 顶带：**四态同一副外壳**（桌面端 chat-panel-header 的规格 2026-08-23 决策 2/3）。
 *
 * 「还没发第一句」与「这条对话已经开着」在桌面端是同一条带，只是标题与 meta 各段
 * 换了内容。控制台此前是两副头：草稿那副 `py-3` + 24px 头像，右栏顶上还另叠着一条
 * chat-chrome；第一句一发出去，chrome 整条消失、头换成详情那副 —— 顶部整体塌一截，
 * 转录整体上跳。
 *
 * 现在两处共用共享包的 `SessionHeaderBand`（56px、自带顶带底色、一行标题、没有
 * 32px 身份方块，2026-10-20），这一组用例盯的就是「同一副」。
 */
describe("草稿与详情共用同一条顶带", () => {
  /**
   * 顶带里没有 32px 身份方块：这两屏都不带 leading，带的第一格就是标题 + meta
   * 那一列，直接孩子里也没有 role=img。
   */
  function expectNoIdentityBlock(band: HTMLElement) {
    const meta = band.querySelector('[data-testid$="-meta"]');
    expect(meta).toBeTruthy();
    expect(band.firstElementChild?.contains(meta)).toBe(true);
    for (const child of band.children) {
      expect(child.getAttribute("role")).not.toBe("img");
    }
  }

  it("草稿的顶带与发出去之后那条同形：56px、顶带底色、身份是 meta 里的 14px 头像，桌面右栏只此一条带", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    mockDispatch.mockResolvedValue({
      conversationId: "99",
      deviceId: 20,
      deviceFingerprint: "fp-a",
      peerFingerprint: "fp-web",
      title: "跑一下失败的测试",
      userText: "跑一下失败的测试",
      modelPinned: true,
      reasoningEffortPinned: true,
      savedToAccount: true,
    });
    renderChat();
    await openDraft();

    const draftBand = screen.getByTestId("draft-header");
    expect(draftBand.className).toMatch(/(^|\s)h-14(\s|$)/);
    expect(draftBand.className).toContain("bg-sheet-header");
    expect(draftBand.className).toContain("@container/header");
    expectNoIdentityBlock(draftBand);
    expect(
      within(screen.getByTestId("draft-header-meta-agent")).getByRole("img", {
        name: "Backend Agent",
      }).className,
    ).toContain("size-3.5");
    // 草稿那条带**就是**右栏的顶带，chat-chrome 因此不再另画一条 —— 那正是发出
    // 第一句时会凭空消失的那一条。
    expect(screen.queryByTestId("chat-chrome")).toBeNull();
    // 语言 / 主题属于外框（规格 2026-10-15「对话页没有顶栏」）：桌面上整页只有
    // 侧栏底部那一对，草稿这条带里一个都没有。
    expect(
      within(draftBand).queryByRole("button", { name: /Language/i }),
    ).toBeNull();
    expect(
      within(draftBand).queryByRole("button", { name: /Theme/i }),
    ).toBeNull();
    const languages = screen.getAllByRole("button", { name: /Language/i });
    expect(languages).toHaveLength(1);
    expect(languages[0].closest("nav")).not.toBeNull();

    await typeInDraft("跑一下失败的测试");
    await waitFor(() =>
      expect(
        screen.getByTestId("session-detail-send").hasAttribute("disabled"),
      ).toBe(false),
    );
    fireEvent.click(screen.getByTestId("session-detail-send"));

    await screen.findByTestId("session-detail-view");
    const liveBand = screen.getByTestId("session-detail-identity");
    expect(liveBand.className).toMatch(/(^|\s)h-14(\s|$)/);
    expect(liveBand.className).toContain("bg-sheet-header");
    expect(liveBand.className).toContain("@container/header");
    expectNoIdentityBlock(liveBand);
  });

  it("标题槽先写「新对话 · Agent」；第一句一交出去就换成那句话本身", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    // 派发一直在飞：量的是「已经交出去、还没落地」的那一段。
    mockDispatch.mockImplementation(() => new Promise(() => {}));
    renderChat();
    await openDraft();

    const band = () => screen.getByTestId("draft-header");
    expect(
      within(band()).getByRole("heading", { name: "New chat · Backend Agent" }),
    ).toBeTruthy();
    // meta 行的第一段与详情那条同形同序：小头像 + Agent 名；还没交出去是空闲，
    // 头像角上不挂状态点。
    expect(screen.getByTestId("draft-header-meta").textContent).toContain(
      "Backend Agent",
    );
    expect(screen.queryByTestId("draft-header-status-badge")).toBeNull();

    await typeInDraft("跑一下失败的测试");
    await waitFor(() =>
      expect(
        screen.getByTestId("session-detail-send").hasAttribute("disabled"),
      ).toBe(false),
    );
    fireEvent.click(screen.getByTestId("session-detail-send"));

    // 标题这一刻就是详情落地后会显示的那一个（同一个 deriveTitle 算的同一件事），
    // 于是右栏换成真详情时标题一个字都不动。
    await waitFor(() =>
      expect(
        within(band()).getByRole("heading", { name: "跑一下失败的测试" }),
      ).toBeTruthy(),
    );
    // 交出去那一刻就转绿：状态点挂到小头像右下角。
    const badge = within(
      screen.getByTestId("draft-header-meta-agent"),
    ).getByTestId("draft-header-status-badge");
    expect(badge.getAttribute("aria-label")).toBe("Running");
  });

  /**
   * 草稿这一屏的 Agent 记号也认预设（共享包 bf46e288，规格 2026-11-02「预置头像」）。
   * 顶带与派发中那一段转录是两处独立的渲染，任何一处只递名字与颜色，它就会在
   * 同一个 Agent 上退回一个首字。
   */
  it("草稿的顶带与派发中的转录都画 Agent 的预设图", async () => {
    stubReads({}, [], presetAgents);
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    // 派发一直在飞：量的是「已经交出去、还没落地」的那一段转录。
    mockDispatch.mockImplementation(() => new Promise(() => {}));
    renderChat();
    await openDraft();

    expect(
      within(screen.getByTestId("draft-header-meta-agent"))
        .getByRole("img", { name: "Backend Agent" })
        .querySelector("img")
        ?.getAttribute("src"),
    ).toContain("agent-tester");

    await typeInDraft("跑一下失败的测试");
    await waitFor(() =>
      expect(
        screen.getByTestId("session-detail-send").hasAttribute("disabled"),
      ).toBe(false),
    );
    fireEvent.click(screen.getByTestId("session-detail-send"));

    const pending = await screen.findByTestId("draft-pending");
    expect(
      pending.querySelector('[role="img"] img')?.getAttribute("src"),
    ).toContain("agent-tester");
  });
});

/**
 * 手机形态的新对话（规格 2026-11-05「新对话」、决策 4）：✎ 弹「选 Agent」，
 * 选定后新对话页与对话页同构——收件人页头、空态、同一个触屏输入框。
 */
describe("手机上的新对话", () => {
  const originalMatchMedia = window.matchMedia;

  beforeEach(() => {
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
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
  });

  afterEach(() => {
    window.matchMedia = originalMatchMedia;
  });

  async function openPhoneSheet() {
    renderChat();
    fireEvent.click(
      await screen.findByRole("button", { name: "New conversation" }),
    );
    return screen.findByTestId("new-conversation-sheet");
  }

  async function openPhoneDraft() {
    const sheet = await openPhoneSheet();
    fireEvent.click(within(sheet).getByTestId("agent-pick-agent-1"));
    return screen.findByTestId("draft-session");
  }

  // 手机草稿页的三行事实替掉了桌面那一带，但计划「走不下去」仍要有出路：取不到计划给
  // 重试，一台都跑不了逐设备给原因（手动挑的那台跑不了时服务端自己退回下一级）。
  it("计划取不到：手机上也有「重试」，点了重取，失败说明随之消失", async () => {
    let calls = 0;
    mockFetchPlan.mockImplementation(async () => {
      calls += 1;
      if (calls === 1) throw new Error("plan unavailable");
      return availablePlan;
    });
    await openPhoneDraft();

    const failed = await screen.findByTestId("draft-plan-failed");
    fireEvent.click(within(failed).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(calls).toBe(2));
    await waitFor(() =>
      expect(screen.queryByTestId("draft-plan-failed")).toBeNull(),
    );
    expect(
      within(screen.getByTestId("draft-fact-target")).getByText("Study Mini"),
    ).toBeTruthy();
  });

  it("手机上「运行在」那一行就是共享包的设备芯片：挑一台只影响这一次", async () => {
    mockFetchPlan.mockImplementation(async (input) =>
      input.device === "fp-b" ? pickedPlan : availablePlan,
    );
    await openPhoneDraft();

    const row = await screen.findByTestId("draft-fact-target");
    fireEvent.click(await within(row).findByTestId("new-session-device-chip"));
    const picker = await screen.findByTestId("new-session-device-picker");
    fireEvent.click(within(picker).getByRole("radio", { name: /MacBook Pro/ }));

    await waitFor(() =>
      expect(mockFetchPlan).toHaveBeenCalledWith(
        expect.objectContaining({ device: "fp-b" }),
      ),
    );
    expect(
      await within(screen.getByTestId("draft-fact-target")).findByText(
        "MacBook Pro",
      ),
    ).toBeTruthy();
  });

  it("一台都跑不了：手机上也逐设备给原因", async () => {
    mockFetchPlan.mockResolvedValue(allUnavailablePlan);
    await openPhoneDraft();

    const block = await screen.findByTestId("new-session-no-device");
    expect(block.textContent).toContain("This computer isn't paired with it");
    expect(block.textContent).toContain("Offline");
  });

  it("点收件人换 Agent：回到「选 Agent」弹层，列表的范围留在地址上", async () => {
    renderChat("/chat?axis=agent&agent=agent-1");
    fireEvent.click(
      await screen.findByRole("button", { name: "New conversation" }),
    );
    const sheet = await screen.findByTestId("new-conversation-sheet");
    fireEvent.click(within(sheet).getByTestId("agent-pick-agent-1"));
    await screen.findByTestId("draft-session");

    fireEvent.click(screen.getByTestId("draft-recipient"));
    expect(await screen.findByTestId("new-conversation-sheet")).toBeTruthy();
    await waitFor(() =>
      expect(new URLSearchParams(currentSearch()).get("axis")).toBe("agent"),
    );
    expect(new URLSearchParams(currentSearch()).get("agent")).toBe("agent-1");
    expect(new URLSearchParams(currentSearch()).get("compose")).toBeNull();
  });

  it("手机草稿页头只有返回与收件人，不摆语言/主题按钮（它们只在抽屉底部）", async () => {
    await openPhoneDraft();
    const header = screen.getByTestId("draft-header");
    expect(
      within(header).queryAllByRole("button", { name: /Language|Theme/i }),
    ).toHaveLength(0);
    expect(within(header).queryByTestId("draft-recipient")).not.toBeNull();
    expect(
      within(header)
        .getAllByRole("button")
        .map(
          (b) => b.getAttribute("data-testid") ?? b.getAttribute("aria-label"),
        ),
    ).toEqual(["Back", "draft-recipient"]);
  });

  it("手机草稿页头与落地后的对话页头同高（52px）、返回同一枚 ‹：草稿换成真对话时页头不跳", async () => {
    await openPhoneDraft();
    const header = screen.getByTestId("draft-header");
    expect(header.className).toContain("h-[52px]");
    expect(header.className).not.toContain("h-14");
    // 与落地后的手机对话页头同色：白底，不画分隔线。
    expect(header.className).toMatch(/(^|\s)bg-sheet(\s|$)/);
    expect(header.className).not.toMatch(/(^|\s)border-b(\s|$)/);
    const back = within(header).getByRole("button", { name: "Back" });
    expect(back.querySelector("svg")?.getAttribute("class")).toContain(
      "lucide-chevron-left",
    );
  });

  it("手机「从项目里挑」页头只有返回与标题，不摆语言/主题按钮", async () => {
    const sheet = await openPhoneSheet();
    fireEvent.click(within(sheet).getByTestId("sheet-from-project"));
    const pane = await screen.findByTestId("project-agent-pane");
    const header = pane.querySelector("header");
    expect(header).not.toBeNull();
    expect(
      within(header as HTMLElement).queryAllByRole("button", {
        name: /Language|Theme/i,
      }),
    ).toHaveLength(0);
  });

  it("✎ 弹出的是共享包 DialogShell 的底部弹层，三段与「从项目里挑」都在，没有生效配置的不可点且写明原因", async () => {
    const sheet = await openPhoneSheet();
    expect(sheet.closest('[data-slot="dialog-shell-content"]')).not.toBeNull();
    expect(within(sheet).getByTestId("agent-group-available")).toBeTruthy();
    // agent-2 有生效配置，只是此刻没有设备能跑：仍可挑，原因写在行尾。
    const blocked = within(sheet).getByTestId("agent-pick-agent-2");
    expect(blocked.hasAttribute("disabled")).toBe(false);
    expect(
      within(sheet).getByTestId("agent-pick-agent-2-target").textContent,
    ).toBe("No device can run it right now");
    expect(
      within(sheet).getByRole("button", { name: /Docs Agent/ }),
    ).toBeTruthy();
    expect(within(sheet).getByTestId("sheet-from-project")).toBeTruthy();
  });

  it("选定后页头是收件人：返回 · 头像 · 名字 ⌄ / 在线 · 新对话", async () => {
    await openPhoneDraft();
    const header = screen.getByTestId("draft-header");
    expect(within(header).getByRole("button", { name: "Back" })).toBeTruthy();
    const recipient = within(header).getByTestId("draft-recipient");
    expect(recipient.textContent).toContain("Backend Agent");
    await waitFor(() =>
      expect(screen.getByTestId("draft-header-meta").textContent).toContain(
        "Online",
      ),
    );
    expect(screen.getByTestId("draft-header-meta").textContent).toContain(
      "New chat",
    );
  });

  it("空态：头像 + 一句话 + 项目 / 运行在 / 模型三行事实 + 接着最近的对话", async () => {
    await openPhoneDraft();
    const empty = await screen.findByTestId("draft-phone-empty");
    expect(within(empty).getByTestId("draft-empty-avatar")).toBeTruthy();
    expect(empty.textContent).toContain(
      "Start a conversation with Backend Agent",
    );
    const facts = await screen.findByTestId("draft-facts");
    expect(
      within(facts).getByTestId("draft-fact-project").textContent,
    ).toContain("No project");
    await waitFor(() =>
      expect(
        within(facts).getByTestId("draft-fact-target").textContent,
      ).toContain("Study Mini"),
    );
    expect(within(facts).getByTestId("draft-fact-model")).toBeTruthy();
    expect(screen.getByTestId("draft-continue-recent")).toBeTruthy();
  });

  it("点「项目」那一行开项目选择，选定后事实行跟着换", async () => {
    await openPhoneDraft();
    await screen.findByTestId("draft-facts");
    await waitFor(() =>
      expect(
        screen.getByTestId("draft-fact-project").hasAttribute("disabled"),
      ).toBe(false),
    );
    fireEvent.click(screen.getByTestId("draft-fact-project"));
    fireEvent.click(await screen.findByTestId("draft-project-proj-1"));
    await waitFor(() =>
      expect(screen.getByTestId("draft-fact-project").textContent).toContain(
        "frontend",
      ),
    );
  });

  it("有字时空态收成只剩三行事实；清空后回来", async () => {
    await openPhoneDraft();
    await screen.findByTestId("draft-phone-empty");
    await typeInDraft("手机上的看板");
    await waitFor(() =>
      expect(screen.queryByTestId("draft-phone-empty")).toBeNull(),
    );
    expect(screen.queryByTestId("draft-empty-avatar")).toBeNull();
    expect(screen.queryByTestId("draft-continue-recent")).toBeNull();
    expect(screen.getByTestId("draft-facts")).toBeTruthy();
    await typeInDraft("");
    expect(await screen.findByTestId("draft-phone-empty")).toBeTruthy();
  });

  it("输入框是触屏档：回车换行（enterkeyhint=enter）", async () => {
    await openPhoneDraft();
    await awaitDraftComposer();
    expect(draftEditable().getAttribute("enterkeyhint")).toBe("enter");
  });

  it("输入框还空着（胶囊）时点「模型」那一行：直接开模型选择 sheet", async () => {
    await openPhoneDraft();
    await screen.findByTestId("draft-phone-empty");
    await waitFor(() =>
      expect(
        screen.getByTestId("draft-fact-model").hasAttribute("disabled"),
      ).toBe(false),
    );
    fireEvent.click(screen.getByTestId("draft-fact-model"));
    expect(await screen.findByTestId("model-target-sheet")).toBeTruthy();
  });

  it("接着最近的对话：回到列表并按这个 Agent 收窄", async () => {
    await openPhoneDraft();
    fireEvent.click(await screen.findByTestId("draft-continue-recent"));
    await waitFor(() => expect(currentSearch()).toContain("agent=agent-1"));
    expect(currentSearch()).toContain("axis=agent");
    expect(screen.queryByTestId("draft-session")).toBeNull();
  });

  it("点收件人名字可以换一个 Agent（再弹「选 Agent」）", async () => {
    stubReads(
      {},
      [],
      [...agents, { ...agents[0], sync_id: "agent-4", name: "Third Agent" }],
    );
    await openPhoneDraft();
    fireEvent.click(screen.getByTestId("draft-recipient"));
    const sheet = await screen.findByTestId("new-conversation-sheet");
    fireEvent.click(within(sheet).getByTestId("agent-pick-agent-4"));
    await waitFor(() =>
      expect(screen.getByTestId("draft-recipient").textContent).toContain(
        "Third Agent",
      ),
    );
  });

  /** 规格 G1：名单读失败时不说「还没有 Agent / 项目」，原位一行说明 + 44px 重试。 */
  it("Agent 名单读失败：不出「还没有 Agent」，原位说明 + 44px 重试，重试后列出来", async () => {
    stubReads();
    const succeed = mockedApi.getMockImplementation()!;
    let failing = true;
    mockedApi.mockImplementation(async (path: string, ...rest) => {
      if (failing && path.startsWith("/v1/workspace/agents"))
        throw new ApiTimeoutError("/v1/workspace/agents", 15000);
      return succeed(path, ...rest);
    });
    const sheet = await openPhoneSheet();
    const failed = await within(sheet).findByTestId("agent-pick-failed");
    expect(within(sheet).queryByTestId("agent-pick-empty")).toBeNull();
    expect(failed.textContent).not.toContain("timed out");
    const retry = within(failed).getByRole("button", { name: "Retry" });
    expect(retry.className).toContain("min-h-11");
    failing = false;
    fireEvent.click(retry);
    expect(await within(sheet).findByTestId("agent-pick-agent-1")).toBeTruthy();
  });

  it("项目树读失败：不出「还没有项目」，原位说明 + 重试", async () => {
    stubReads();
    const succeed = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path: string, ...rest) => {
      if (path.startsWith("/v1/workspace/projects"))
        throw new ApiTimeoutError("/v1/workspace/projects", 15000);
      return succeed(path, ...rest);
    });
    const sheet = await openPhoneSheet();
    fireEvent.click(within(sheet).getByTestId("sheet-from-project"));
    const pane = await screen.findByTestId("project-agent-pane");
    const failed = await within(pane).findByTestId("project-tree-failed");
    expect(pane.textContent).not.toContain(i18n.t("chat.noProjects"));
    expect(within(failed).getByRole("button", { name: "Retry" })).toBeTruthy();
  });
});

/**
 * 手机上新对话的各步骤进历史（规格 2026-11-25 D2）：挑 Agent 弹层、「从项目里挑」整屏、
 * 草稿整屏各有自己的历史项；系统返回 = 页头 ‹ 做的那件事，草稿按 C1 本来就保留。
 */
describe("手机上新对话各步骤进历史", () => {
  const originalMatchMedia = window.matchMedia;

  function HistoryProbe() {
    const navigate = useNavigate();
    const location = useLocation();
    return (
      <>
        <span data-testid="history-path">{location.pathname}</span>
        <button onClick={() => navigate(-1)}>system-back</button>
      </>
    );
  }

  beforeEach(() => {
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
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
  });

  afterEach(() => {
    window.matchMedia = originalMatchMedia;
  });

  function renderWithHistory() {
    return render(
      <MemoryRouter initialEntries={["/prev", "/chat"]} initialIndex={1}>
        <ThemeProvider>
          <HistoryProbe />
          <Routes>
            <Route path="/prev" element={<p>previous page</p>} />
            <Route path="/chat/:conversationId?" element={<Chat />} />
          </Routes>
        </ThemeProvider>
      </MemoryRouter>,
    );
  }
  const systemBack = () => fireEvent.click(screen.getByText("system-back"));
  const historyPath = () => screen.getByTestId("history-path").textContent;

  async function openSheet() {
    renderWithHistory();
    fireEvent.click(
      await screen.findByRole("button", { name: "New conversation" }),
    );
    return screen.findByTestId("new-conversation-sheet");
  }

  // 草稿页上的浮层（D1）：项目、运行在两行事实开出的选择弹层，系统返回先关它、停在草稿页。
  it.each([
    ["draft-fact-project", "draft-project-none"],
    ["new-session-device-chip", "new-session-device-picker"],
  ])(
    "草稿页上点 %s 开的选择弹层：系统返回只关弹层，草稿页还在",
    async (fact, inside) => {
      const sheet = await openSheet();
      fireEvent.click(within(sheet).getByTestId("agent-pick-agent-1"));
      await screen.findByTestId("draft-session");
      await waitFor(() =>
        expect(screen.getByTestId(fact).hasAttribute("disabled")).toBe(false),
      );
      fireEvent.click(screen.getByTestId(fact));
      await screen.findByTestId(inside);

      systemBack();

      await waitFor(() => expect(screen.queryByTestId(inside)).toBeNull());
      expect(screen.getByTestId("draft-session")).toBeTruthy();
      expect(historyPath()).toBe("/chat");
    },
  );

  it("挑 Agent 进草稿：系统返回回到列表（不是上一页、也不是弹层），再返回才离开", async () => {
    const sheet = await openSheet();
    fireEvent.click(within(sheet).getByTestId("agent-pick-agent-1"));
    await screen.findByTestId("draft-session");

    systemBack();

    await waitFor(() =>
      expect(screen.queryByTestId("draft-session")).toBeNull(),
    );
    expect(screen.queryByTestId("new-conversation-sheet")).toBeNull();
    expect(historyPath()).toBe("/chat");

    systemBack();
    expect(historyPath()).toBe("/prev");
  });

  it("草稿页头 ‹ 回列表后，历史没有多留的一条：再返回就是上一页", async () => {
    const sheet = await openSheet();
    fireEvent.click(within(sheet).getByTestId("agent-pick-agent-1"));
    await screen.findByTestId("draft-session");

    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    await waitFor(() =>
      expect(screen.queryByTestId("draft-session")).toBeNull(),
    );

    systemBack();
    expect(historyPath()).toBe("/prev");
  });

  it("「从项目里挑」整屏：系统返回回到挑 Agent 弹层，再返回回列表，再返回离开", async () => {
    const sheet = await openSheet();
    fireEvent.click(within(sheet).getByTestId("sheet-from-project"));
    await screen.findByTestId("project-agent-pane");

    systemBack();
    expect(await screen.findByTestId("new-conversation-sheet")).toBeTruthy();
    expect(screen.queryByTestId("project-agent-pane")).toBeNull();
    expect(historyPath()).toBe("/chat");

    systemBack();
    await waitFor(() =>
      expect(screen.queryByTestId("new-conversation-sheet")).toBeNull(),
    );
    expect(historyPath()).toBe("/chat");

    systemBack();
    expect(historyPath()).toBe("/prev");
  });

  it("草稿上点收件人换 Agent：系统返回先收选择器、草稿还在，再返回才回列表", async () => {
    const sheet = await openSheet();
    fireEvent.click(within(sheet).getByTestId("agent-pick-agent-1"));
    await screen.findByTestId("draft-session");
    fireEvent.click(screen.getByTestId("draft-recipient"));
    await screen.findByTestId("new-conversation-sheet");

    systemBack();
    await waitFor(() =>
      expect(screen.queryByTestId("new-conversation-sheet")).toBeNull(),
    );
    expect(screen.getByTestId("draft-session")).toBeTruthy();

    systemBack();
    await waitFor(() =>
      expect(screen.queryByTestId("draft-session")).toBeNull(),
    );
    expect(historyPath()).toBe("/chat");
  });

  it("发出第一句落到会话页：草稿的记号被会话地址换掉，历史里没有带记号的残留", async () => {
    mockDispatch.mockResolvedValue({
      conversationId: "99",
      deviceId: 20,
      deviceFingerprint: "fp-a",
      peerFingerprint: "fp-web",
      title: "跑一下失败的测试",
      userText: "跑一下失败的测试",
      modelPinned: true,
      reasoningEffortPinned: true,
      savedToAccount: true,
    });
    const sheet = await openSheet();
    fireEvent.click(within(sheet).getByTestId("agent-pick-agent-1"));
    await screen.findByTestId("draft-session");
    await typeInDraft("跑一下失败的测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);
    await waitFor(() => expect(historyPath()).toBe("/chat/99"));

    // 会话地址换掉了草稿的记号：返回一次回到列表（不是一个带记号的 /chat），再一次才离开。
    systemBack();
    await waitFor(() => expect(historyPath()).toBe("/chat"));
    expect(screen.queryByTestId("draft-session")).toBeNull();
    systemBack();
    expect(historyPath()).toBe("/prev");
  });

  it("桌面宽度不碰历史", async () => {
    window.matchMedia = originalMatchMedia;
    renderWithHistory();
    fireEvent.click(
      await screen.findByRole("button", {
        name: /^(Start your first conversation|New conversation)$/,
      }),
    );
    fireEvent.click(await screen.findByTestId("agent-pick-agent-1"));
    await screen.findByTestId("draft-session");
    systemBack();
    expect(historyPath()).toBe("/prev");
  });
});

/**
 * 新对话派发超时（规格 F5、W11）：请求可能已经送达，那条对话也许已经在那台机器上开了。
 * 此时说「可能已经开始了」、引导去列表看，而不是给「重试」——重试会铸一个新编号，
 * 一条变两条。
 */
describe("新对话派发超时：可能已经开始了", () => {
  it("派发等应答超时：抛 DispatchTimeoutError（带原因），而不是「连不上」", async () => {
    const actual =
      await vi.importActual<typeof import("@/lib/dispatch")>("@/lib/dispatch");
    const client = {
      request: vi.fn().mockRejectedValue(relayRequestTimeoutError()),
      close: vi.fn(),
    };
    await expect(
      actual.dispatchNewConversation({
        plan: availablePlan,
        message: "hi",
        sourceClient: relayTicket,
        client: client as never,
      }),
    ).rejects.toBeInstanceOf(actual.DispatchTimeoutError);
    expect(client.request).toHaveBeenCalledTimes(1);
  });

  it("草稿页：说「可能已经开始了」，给「去列表看看」，没有「重试」，不再派发第二次", async () => {
    stubReads();
    mockFetchPlan.mockResolvedValue(availablePlan);
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    mockDispatch.mockRejectedValue(
      new DispatchTimeoutError(relayRequestTimeoutError()),
    );
    renderChat();
    await openDraft();
    await typeInDraft("检查一下");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("may have already started");
    expect(within(alert).queryByRole("button", { name: "Retry" })).toBeNull();
    // 字还回输入框：不丢。
    await waitFor(() =>
      expect(draftEditable().textContent).toContain("检查一下"),
    );
    expect(mockDispatch).toHaveBeenCalledTimes(1);

    fireEvent.click(
      within(alert).getByRole("button", { name: "Check the list" }),
    );
    await waitFor(() => expect(currentSearch()).toContain("agent=agent-1"));
    expect(mockDispatch).toHaveBeenCalledTimes(1);
  });
});

describe("新会话挂图与仅文本模型提示", () => {
  const providersFixture = {
    providers: [
      {
        provider_key: "pk-ds",
        name: "DeepSeek",
        type: "openai",
        default_model_key: "mk-r1",
        enabled: true,
        models: [
          {
            model_key: "mk-r1",
            model_id: "deepseek-r1",
            name: "DeepSeek R1",
            enabled: true,
            text_only: true,
          },
          {
            model_key: "mk-vl",
            model_id: "deepseek-vl",
            name: "DeepSeek VL",
            enabled: true,
            text_only: false,
          },
        ],
      },
    ],
  };

  it("桌面新会话：成员覆盖为仅文本模型时挂图显示提示，且仍可派发", async () => {
    stubReads({
      "/v1/engine/profiles": {
        profiles: [
          {
            sync_id: "p-1",
            provider_key: "pk-ds",
            model_key: "mk-vl",
            config: {},
          },
        ],
      },
      "/v1/engine/providers": providersFixture,
    });
    mockFetchPlan.mockResolvedValue({
      ...availablePlan,
      effective_model: { provider_key: "pk-ds", model_key: "mk-r1" },
    });
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);
    mockDispatch.mockImplementation(() => new Promise(() => {}));

    renderChat();
    await openDraft();
    await attachImageInDraft();

    expect(
      await screen.findByText(
        "DeepSeek R1 does not support image input; images may not be recognized",
      ),
    ).toBeTruthy();

    fireEvent.click(screen.getByTestId("session-detail-send"));
    await waitFor(() => expect(mockDispatch).toHaveBeenCalledTimes(1));
  });

  it("CLI 自身登录态新会话挂图不提示", async () => {
    stubReads({
      "/v1/engine/profiles": {
        profiles: [
          {
            sync_id: "p-1",
            provider_key: "",
            model_key: "",
            config: {},
          },
        ],
      },
      "/v1/engine/providers": providersFixture,
    });
    mockFetchPlan.mockResolvedValue({
      ...availablePlan,
      effective_model: { provider_key: "", model_key: "" },
    });
    mockEnsureRelayTicket.mockResolvedValue(relayTicket);

    renderChat();
    await openDraft();
    await attachImageInDraft();

    expect(screen.queryByText(/does not support image input/)).toBeNull();
  });

  it("触屏新会话（PhoneDraft）：仅文本模型挂图同样显示提示", async () => {
    const originalMatchMedia = window.matchMedia;
    window.matchMedia = ((query: string) => ({
      matches: query.includes("max-width"),
      media: query,
      onchange: null,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    })) as typeof window.matchMedia;
    try {
      stubReads({
        "/v1/engine/profiles": {
          profiles: [
            {
              sync_id: "p-1",
              provider_key: "pk-ds",
              model_key: "",
              config: {},
            },
          ],
        },
        "/v1/engine/providers": providersFixture,
      });
      mockFetchPlan.mockResolvedValue(availablePlan);
      mockEnsureRelayTicket.mockResolvedValue(relayTicket);

      renderChat();
      await openDraft();
      await attachImageInDraft();

      expect(
        await screen.findByText(
          "DeepSeek R1 does not support image input; images may not be recognized",
        ),
      ).toBeTruthy();
    } finally {
      window.matchMedia = originalMatchMedia;
    }
  });
});

/**
 * 新建对话页：打开就能写，Agent、项目、
 * 设备在页内换；对话页没选中对话时右栏就是它，下方是待处理卡片或新结果。
 *
 * 派发、失败与各控件的细节在 new-conversation.test.tsx。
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
  type AttentionItem,
  loadRecentCombos,
  recordRecentCombo,
  ThemeProvider,
} from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";
import {
  MemoryRouter,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from "react-router-dom";
import { useEffect, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useAttentionItems } from "@/hooks/use-attention-items";
import { backDismissLayerOf } from "@/hooks/use-back-dismiss";
import { useRelayChannel } from "@/hooks/use-relay";
import i18n from "@/i18n";
import { api } from "@/lib/api";
import {
  dispatchNewConversation,
  fetchDispatchPlan,
  type DispatchPlan,
} from "@/lib/dispatch";
import { ensureRelayTicket } from "@/lib/relayTicket";
import Chat from "@/pages/Chat";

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
// 输入框那一 chunk 照真的加载；要演「慢网络下它晚到」「没取到」时用这道闸压住。
const { composerGate } = vi.hoisted(() => ({
  composerGate: { wait: null as Promise<void> | null, failed: false },
}));
vi.mock(
  "@/components/session/useSessionComposerModule",
  async (importOriginal) => {
    const actual =
      await importOriginal<
        typeof import("@/components/session/useSessionComposerModule")
      >();
    return {
      useSessionComposerModule: () => {
        const real = actual.useSessionComposerModule();
        const [open, setOpen] = useState(composerGate.wait === null);
        useEffect(() => {
          void composerGate.wait?.then(() => setOpen(true));
        }, []);
        if (composerGate.failed) return { module: null, failed: true };
        return open ? real : { module: null, failed: false };
      },
    };
  },
);
vi.mock("@/hooks/use-relay", () => ({ useRelayChannel: vi.fn() }));
vi.mock("@/hooks/use-attention-items", () => ({ useAttentionItems: vi.fn() }));
vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn(() => ({ stop: () => {} })) };
});

const mockedApi = vi.mocked(api);
const mockFetchPlan = vi.mocked(fetchDispatchPlan);
const mockDispatch = vi.mocked(dispatchNewConversation);
const mockAttention = vi.mocked(useAttentionItems);

const engine = { sync_id: "p-1", name: "Claude work", runtime: "claudecode" };
const agents = [
  {
    sync_id: "agent-1",
    name: "Backend Agent",
    runnable: true,
    engine,
    engine_follows: true,
  },
  {
    sync_id: "agent-2",
    name: "Docs Agent",
    project_sync_ids: ["proj-root"],
    runnable: true,
    engine,
    engine_follows: true,
  },
  {
    sync_id: "agent-3",
    name: "Bare Agent",
    runnable: false,
    engine: { sync_id: "", name: "", runtime: "" },
    engine_follows: true,
  },
];
/** 名单的次序故意与侧栏的不同：侧栏按 sort_order，子项目跟在父项目下面。 */
const projects = [
  {
    sync_id: "proj-child",
    name: "frontend",
    parent_sync_id: "proj-root",
    sort_order: 1,
  },
  { sync_id: "proj-late", name: "zeta", sort_order: 9 },
  { sync_id: "proj-root", name: "server", sort_order: 1, configured: true },
];

const noReason = {
  code: "",
  last_seen: 0,
  runtime: "",
  labels: [],
  project: "",
  provider: "",
  engine: "",
};

function planFor(agentSyncId: string, device = "fp-a"): DispatchPlan {
  const name = device === "fp-a" ? "Study Mini" : "MacBook Pro";
  return {
    agent_sync_id: agentSyncId,
    found: true,
    chosen_by: "account_order",
    engine,
    devices: [
      ["fp-a", "Study Mini", 20],
      ["fp-b", "MacBook Pro", 21],
    ].map(([fp, label, id]) => ({
      device_id: id as number,
      device_fingerprint: fp as string,
      device_name: label as string,
      kind: "agentred",
      eligible: true,
      chosen: fp === device,
      reason: noReason,
    })),
    chosen: {
      device_fingerprint: device,
      device_id: 20,
      device_name: name,
      kind: "agentred",
      engine_sync_id: "p-1",
      runtime: "claudecode",
    },
    // 只有一个项目在这台机器上配了路径。
    projects: [{ sync_id: "proj-root", name: "server", configured: true }],
  };
}

/** 连上的执行端：报两档权限；`capabilities` 里带 reasoning_effort 才有力度。 */
function connectedRelay({
  capabilities = [{ name: "reasoning_effort", enabled: true }],
  answer,
}: {
  capabilities?: unknown[];
  /** 覆盖能力查询的应答（问不出、一直没回来）。 */
  answer?: () => Promise<unknown>;
} = {}) {
  vi.mocked(useRelayChannel).mockReturnValue({
    client: {
      request: vi.fn(async (method: unknown) =>
        method === rpcMethods.runtimeCapabilities
          ? answer
            ? answer()
            : {
                permissionMode: {
                  allowedModes: ["default", "plan", "bypassPermissions"],
                  defaultMode: "default",
                  order: ["default", "plan", "bypassPermissions"],
                },
                capabilities,
              }
          : {},
      ),
    } as never,
    relayState: "connected",
    relayTicket: null,
    relayTicketError: null,
    handshakeRejection: null,
    reconnect: vi.fn(),
  });
}

function blockedPlan(agentSyncId: string): DispatchPlan {
  return {
    ...planFor(agentSyncId),
    found: false,
    chosen: null,
    devices: [
      {
        device_id: 20,
        device_fingerprint: "fp-a",
        device_name: "Study Mini",
        kind: "agentred",
        eligible: false,
        chosen: false,
        reason: { ...noReason, code: "not_logged_in", runtime: "claudecode" },
      },
    ],
  };
}

function session(id: string, over: Record<string, unknown> = {}) {
  return {
    peer_fingerprint: "fp-a",
    device_fingerprint: "fp-a",
    conversation_id: id,
    title: `会话 ${id}`,
    agent_sync_id: "agent-1",
    project_sync_id: "proj-root",
    backend_type: "claudecode",
    lifecycle_state: "idle",
    last_message_at: 1754800000000,
    last_read_at: 1754800000001,
    ...over,
  };
}

let agentsReply: () => unknown;
let projectRows: Record<string, unknown>[];
let sessions: ReturnType<typeof session>[];

function stubApi() {
  mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
    if (path.startsWith("/v1/agent-sessions?")) {
      const params = new URLSearchParams(path.split("?")[1]);
      return params.get("scope")
        ? { total: sessions.length, items: sessions }
        : {
            total: sessions.length,
            groups: sessions.length
              ? [{ scope: "time", total: sessions.length, items: sessions }]
              : [],
          };
    }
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
    if (path.startsWith("/v1/workspace/agents")) return agentsReply();
    if (path === "/v1/workspace/org/projects" && init?.method === "POST") {
      projectRows = [...projectRows, { sync_id: "proj-new", name: "fresh" }];
      return { sync_id: "proj-new" };
    }
    if (path.startsWith("/v1/workspace/projects"))
      return { projects: projectRows };
    throw new Error("unexpected: " + path);
  });
}

function attention(items: AttentionItem[] = []) {
  mockAttention.mockReturnValue({
    items,
    count: items.length,
    hasMore: false,
    status: "ready",
    readOnly: false,
    conversationsError: null,
    reviewsError: null,
    reload: vi.fn(),
    addressOf: (item) => `/chat/${item.id.split(":")[1]}`,
    onRetry: vi.fn(),
    onAnswerPermission: vi.fn(async () => "done" as const),
    onAnswerQuestion: vi.fn(async () => "done" as const),
  });
}

const waitingItem: AttentionItem = {
  id: "conversation:7",
  title: "加一列索引",
  agent: { name: "Backend Agent" },
  since: 1754800000000,
  detail: {
    kind: "permission",
    requestId: "r-1",
    toolName: "Bash",
    toolInput: { command: "make migrate" },
  },
};

function Probe() {
  const location = useLocation();
  const nav = useNavigate();
  return (
    <>
      <p data-testid="path">{location.pathname + location.search}</p>
      <p data-testid="layer">{backDismissLayerOf(location.state)}</p>
      <button type="button" onClick={() => void nav(-1)}>
        go-back
      </button>
      <button type="button" onClick={() => void nav("/chat?compose=1")}>
        go-compose
      </button>
    </>
  );
}

function renderAt(entry = "/chat") {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <ThemeProvider>
        <Probe />
        <Routes>
          <Route path="/chat/:conversationId?" element={<Chat />} />
          <Route path="/apps" element={<p>apps page</p>} />
        </Routes>
      </ThemeProvider>
    </MemoryRouter>,
  );
}

const path = () => screen.getByTestId("path").textContent;

function editable() {
  const el = document.querySelector<
    HTMLElement & {
      editor?: { commands: { setContent: (v: string) => void } };
    }
  >('[data-testid="session-detail-composer"] .ProseMirror');
  if (!el) throw new Error("输入框没渲染出来");
  return el;
}

async function type(text: string) {
  await waitFor(() => editable());
  act(() => {
    editable().editor?.commands.setContent(text ? `<p>${text}</p>` : "");
  });
}

/** 打开后焦点会落进输入框；在那之前打开的选择列表会因为失焦收起，等它落定。 */
async function openPage(entry = "/chat") {
  const view = renderAt(entry);
  await waitFor(() => expect(document.activeElement).toBe(editable()));
  return view;
}

const agentChip = () => screen.findByRole("button", { name: /^Agent: / });
const projectChip = () => screen.findByRole("button", { name: /^Project: / });

/** 选项的可读名里还带着头像或项目图标的字，按结尾认。 */
const option = (name: string) =>
  screen.findByRole("option", { name: new RegExp(`${name}$`) });

async function pick(chip: () => Promise<HTMLElement>, name: string) {
  fireEvent.click(await chip());
  fireEvent.click(await option(name));
}

const originalMatchMedia = window.matchMedia;
function phone() {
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
  composerGate.wait = null;
  composerGate.failed = false;
  await i18n.changeLanguage("en");
  localStorage.clear();
  agentsReply = () => ({ agents });
  projectRows = projects;
  sessions = [];
  mockedApi.mockReset();
  mockFetchPlan.mockReset();
  mockDispatch.mockReset();
  mockAttention.mockReset();
  attention();
  stubApi();
  mockFetchPlan.mockImplementation(async (input) =>
    planFor(input.agentSyncId, input.device ?? "fp-a"),
  );
  vi.mocked(ensureRelayTicket).mockResolvedValue({
    peerFingerprint: "fp-web",
    clientName: "Chrome",
    accessToken: "t",
    expiresAt: Date.now() + 120_000,
  });
  vi.mocked(useRelayChannel).mockReturnValue({
    client: null,
    relayState: "disconnected",
    relayTicket: null,
    relayTicketError: null,
    handshakeRejection: null,
    reconnect: vi.fn(),
  });
});

afterEach(() => {
  window.matchMedia = originalMatchMedia;
});

describe("打开就能写", () => {
  it("没选中对话时右栏就是新建对话页：标题、焦点在输入框，默认取第一个能开对话的 Agent", async () => {
    renderAt();

    const detail = screen.getByTestId("chat-detail");
    expect(
      await within(detail).findByRole("heading", { name: "What needs doing?" }),
    ).toBeTruthy();
    expect((await agentChip()).textContent).toContain("Backend Agent");
    expect((await projectChip()).textContent).toContain("No project");
    await waitFor(() => expect(document.activeElement).toBe(editable()));
  });

  it("输入框还在路上：原位摆占位条，不空着", async () => {
    composerGate.wait = new Promise(() => {});
    phone();
    renderAt("/chat?compose=1");

    expect(await screen.findByTestId("composer-loading")).toBeTruthy();
  });

  it("输入框没取到：原位说清楚并给「重新加载」，选择按钮照旧", async () => {
    composerGate.failed = true;
    phone();
    renderAt("/chat?compose=1");

    await agentChip();
    const notice = screen.getByRole("alert");
    expect(notice.textContent).toContain("The message box didn't load");
    expect(within(notice).getByRole("button", { name: "Reload" })).toBeTruthy();
  });

  describe("输入框晚到时不抢焦点", () => {
    let arrive!: () => void;
    beforeEach(() => {
      composerGate.wait = new Promise((resolve) => (arrive = resolve));
    });

    const composerArrives = () =>
      act(async () => {
        arrive();
        await waitFor(() => editable());
        // 编辑器自己的自动聚焦晚一拍。
        await new Promise((r) => setTimeout(r, 100));
      });

    it("正在搜索的照常打字", async () => {
      renderAt();
      const search = screen.getByRole("searchbox");
      act(() => search.focus());

      await composerArrives();

      expect(document.activeElement).toBe(search);
    });

    it("手机上已经打开的选择列表不被关掉", async () => {
      phone();
      renderAt("/chat?compose=1");
      fireEvent.click(await agentChip());
      await screen.findByRole("listbox");

      await composerArrives();

      expect(screen.getByRole("listbox")).toBeTruthy();
    });

    it("输入框刚摆出来就去开选择列表，列表不被随后的聚焦关掉", async () => {
      phone();
      renderAt("/chat?compose=1");
      const chip = await agentChip();
      // 轮询赶不上：输入框进到页面里的那一刻就点。
      const clicked = new Promise<void>((resolve) => {
        const observer = new MutationObserver(() => {
          if (!document.querySelector("[contenteditable='true']")) return;
          observer.disconnect();
          fireEvent.click(chip);
          resolve();
        });
        observer.observe(document.body, { childList: true, subtree: true });
      });

      await composerArrives();
      await clicked;

      expect(screen.getByRole("listbox")).toBeTruthy();
    });
  });

  it("沿用本设备上次发出时的 Agent 与项目；记着的已经不在时跳到下一条规则", async () => {
    recordRecentCombo({ agentId: "agent-2", projectId: "proj-root" });
    const first = renderAt();
    // 选择按钮可能比名单先到：等它写上名字。
    await waitFor(async () =>
      expect((await agentChip()).textContent).toContain("Docs Agent"),
    );
    expect((await projectChip()).textContent).toContain("server");
    first.unmount();

    recordRecentCombo({ agentId: "agent-gone", projectId: "proj-root" });
    renderAt();
    await waitFor(async () =>
      expect((await agentChip()).textContent).toContain("Backend Agent"),
    );
    expect((await projectChip()).textContent).toContain("No project");
  });

  it("「+」直接回到这一页，不先弹菜单；已经在这一页时把焦点放回输入框，选择与字都不动", async () => {
    await openPage();
    await pick(agentChip, "Docs Agent");
    await type("写到一半");
    editable().blur();

    fireEvent.click(screen.getByRole("button", { name: "New conversation" }));

    await waitFor(() => expect(document.activeElement).toBe(editable()));
    expect((await agentChip()).textContent).toContain("Docs Agent");
    expect(editable().textContent).toContain("写到一半");
  });
});

describe("页内换 Agent、项目、设备", () => {
  it("换 Agent：文字、图片与输入框本身都留着，计划按新的 Agent 重算，上一个的设备不再顶着", async () => {
    await openPage();
    await type("把登录页改成蓝色");
    fireEvent.change(
      screen.getByLabelText("Add image", { selector: "input" }),
      {
        target: {
          files: [
            new File([new Uint8Array([1])], "shot.png", { type: "image/png" }),
          ],
        },
      },
    );
    await screen.findByAltText("shot.png");
    const before = editable();
    // 新 Agent 的计划先不回来：旧计划说的是另一个 Agent，不能拿它顶着、更不能拿它发。
    let answer: (plan: DispatchPlan) => void = () => {};
    mockFetchPlan.mockImplementation(
      (input) =>
        new Promise((resolve) => {
          answer = () => resolve(planFor(input.agentSyncId, "fp-b"));
        }),
    );

    await pick(agentChip, "Docs Agent");

    expect(editable()).toBe(before);
    expect(editable().textContent).toContain("把登录页改成蓝色");
    expect(screen.getByAltText("shot.png")).toBeTruthy();
    expect(mockFetchPlan).toHaveBeenLastCalledWith(
      expect.objectContaining({ agentSyncId: "agent-2" }),
    );
    expect(
      screen.getByTestId("new-session-device-chip").textContent,
    ).not.toContain("Study Mini");
    expect(
      screen.getByTestId("session-detail-send").hasAttribute("disabled"),
    ).toBe(true);

    await act(async () => answer(planFor("agent-2")));
    await waitFor(() =>
      expect(
        screen.getByTestId("new-session-device-chip").textContent,
      ).toContain("MacBook Pro"),
    );
    expect(
      screen.getByTestId("session-detail-send").hasAttribute("disabled"),
    ).toBe(false);
  });

  it("没有引擎配置的 Agent 排在后面、写明原因、不能选，留着去配置的入口", async () => {
    await openPage();
    fireEvent.click(await agentChip());

    const options = await screen.findAllByRole("option");
    expect(options.at(-1)?.textContent).toContain("Bare Agent");
    expect(options.at(-1)?.getAttribute("aria-disabled")).toBe("true");
    expect(options.at(-1)?.textContent).toContain(i18n.t("overview.noEngine"));
    fireEvent.click(
      within(options.at(-1)!).getByRole("button", { name: "Configure" }),
    );
    expect(path()).toBe("/org/agent/agent-3");
  });

  it("项目的成员（含继承的）排在最前", async () => {
    await openPage();
    await pick(projectChip, "frontend");
    fireEvent.click(await agentChip());

    expect((await screen.findAllByRole("option"))[0].textContent).toContain(
      "Docs Agent",
    );
  });

  it("项目清单是账号的整棵树、次序同侧栏，不只是这台机器上配了路径的", async () => {
    await openPage();
    fireEvent.click(await projectChip());

    const names = (await screen.findAllByRole("option")).map(
      (o) =>
        /(No project|server|frontend|zeta)$/.exec(o.textContent ?? "")?.[1],
    );
    expect(names).toEqual(["No project", "server", "frontend", "zeta"]);
    fireEvent.click(await option("frontend"));
    await waitFor(() =>
      expect(mockFetchPlan).toHaveBeenLastCalledWith(
        expect.objectContaining({ projectSyncId: "proj-child" }),
      ),
    );
  });

  it("项目清单底部能新建项目，建好就选中它", async () => {
    await openPage();
    await type("别弄丢我");
    fireEvent.click(await projectChip());
    const list = (await screen.findByRole("listbox")).parentElement!;
    fireEvent.click(within(list).getByRole("button", { name: "New project" }));

    const dialog = await screen.findByRole("dialog", { name: "New project" });
    fireEvent.change(within(dialog).getAllByRole("textbox")[0], {
      target: { value: "fresh" },
    });
    fireEvent.click(within(dialog).getByTestId("project-create-submit"));

    await waitFor(async () =>
      expect((await projectChip()).textContent).toContain("fresh"),
    );
    expect(editable().textContent).toContain("别弄丢我");
  });

  it("「最近用过」点一下同时换 Agent 与项目，字不动", async () => {
    recordRecentCombo({ agentId: "agent-2", projectId: "proj-root" });
    recordRecentCombo({ agentId: "agent-3", projectId: "proj-root" });
    recordRecentCombo({ agentId: "agent-1", projectId: "" });
    await openPage();
    await type("还没写完");

    // 不能用的组合不列。
    expect(screen.queryByRole("button", { name: /Bare Agent ·/ })).toBeNull();
    fireEvent.click(
      await screen.findByRole("button", { name: /Docs Agent · server$/ }),
    );

    expect((await agentChip()).textContent).toContain("Docs Agent");
    expect((await projectChip()).textContent).toContain("server");
    expect(editable().textContent).toContain("还没写完");
  });

  it("名单取不到：在选择列表里说明并重试，不说「没有 Agent」；这期间照样能写", async () => {
    let calls = 0;
    agentsReply = () => {
      calls += 1;
      if (calls === 1) throw new Error("boom");
      return { agents };
    };
    await openPage();
    await type("先写着");
    fireEvent.click(await agentChip());

    expect(await screen.findByText("Couldn't load agents")).toBeTruthy();
    expect(screen.queryByText("No agents yet")).toBeNull();
    expect(
      screen.getByTestId("session-detail-send").hasAttribute("disabled"),
    ).toBe(true);

    const failed = screen.getByTestId("new-conversation-picker-failed");
    fireEvent.click(within(failed).getByRole("button", { name: "Retry" }));
    expect(await option("Backend Agent")).toBeTruthy();
    expect(editable().textContent).toContain("先写着");
  });

  it("没有设备能跑：可以继续写、不能发，下方写原因与修复；修好后字还在、能发", async () => {
    let fixed = false;
    mockFetchPlan.mockImplementation(async (input) =>
      fixed ? planFor(input.agentSyncId) : blockedPlan(input.agentSyncId),
    );
    await openPage();

    const problem = await screen.findByTestId("new-session-device-problem");
    expect(within(problem).getByRole("button")).toBeTruthy();
    expect(screen.getByTestId("new-session-device-chip").textContent).toContain(
      "No device can run it",
    );
    await type("修好就发");
    expect(editable().getAttribute("contenteditable")).toBe("true");
    const send = screen.getByTestId("session-detail-send");
    expect(send.hasAttribute("disabled")).toBe(true);
    fireEvent.keyDown(editable(), { key: "Enter" });
    expect(mockDispatch).not.toHaveBeenCalled();

    fixed = true;
    // 换一下项目就会重算。
    await pick(projectChip, "server");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    expect(editable().textContent).toContain("修好就发");
    expect(screen.queryByTestId("new-session-device-problem")).toBeNull();
  });

  it.each([
    ["账号里一台设备都没有：去添加设备", {}, "Add a device", "/devices"],
    [
      "入口点名的 Agent 没有引擎配置：去配置它",
      { agentId: "agent-3" },
      "Configure",
      "/org/agent/agent-3",
    ],
  ])("%s", async (_name, entry, link, href) => {
    mockFetchPlan.mockImplementation(async (input) => ({
      ...blockedPlan(input.agentSyncId),
      devices: [],
    }));
    renderAt("/chat?axis=agent");
    if ("agentId" in entry) {
      const header = (await screen.findAllByTestId("group-header")).find((el) =>
        el.textContent?.includes("Bare Agent"),
      )!;
      fireEvent.click(within(header).getByTestId("group-header-plus"));
    }
    const exit = await screen.findByRole("link", { name: link });
    expect(exit.getAttribute("href")).toBe(href);
  });

  it("模型与权限直接摆在输入框底行、写着当前值，点一次就能改；没有的项不列；换 Agent 后回到默认", async () => {
    connectedRelay({ capabilities: [] });
    await openPage();
    const mode = await screen.findByRole("button", {
      name: /^Permission mode.*Default/,
    });
    expect(screen.getByTestId("composer-model-target")).toBeTruthy();
    // 这个后端没有力度这一项：不列。
    expect(screen.queryByTestId("composer-reasoning-effort")).toBeNull();
    // 顶行是谁、在哪做；底行是怎么做。
    const before = (el: Element) =>
      Boolean(
        el.compareDocumentPosition(editable()) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      );
    expect(before(await agentChip())).toBe(true);
    expect(before(mode)).toBe(false);

    fireEvent.click(mode);
    fireEvent.click(await screen.findByRole("option", { name: /Plan/ }));
    expect(
      await screen.findByRole("button", { name: /^Permission mode.*Plan/ }),
    ).toBeTruthy();

    await pick(agentChip, "Docs Agent");
    expect(
      await screen.findByRole("button", { name: /^Permission mode.*Default/ }),
    ).toBeTruthy();
  });
});

describe("选完之后焦点回到输入框，能接着写", () => {
  /** 浮层收完、焦点落定之后仍在输入框里。 */
  async function backInEditor() {
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() => expect(document.activeElement).toBe(editable()));
  }

  it.each([
    ["桌面宽度", () => {}],
    ["手机", phone],
  ])("%s：Agent、项目、设备", async (_name, setup) => {
    setup();
    await openPage("/chat?compose=1");
    await pick(agentChip, "Docs Agent");
    await backInEditor();
    await pick(projectChip, "server");
    await backInEditor();
    fireEvent.click(await screen.findByTestId("new-session-device-chip"));
    fireEvent.click(await screen.findByRole("radio", { name: /MacBook Pro/ }));
    await backInEditor();
  });

  it("「最近用过」", async () => {
    recordRecentCombo({ agentId: "agent-2", projectId: "proj-root" });
    recordRecentCombo({ agentId: "agent-1", projectId: "" });
    await openPage();
    const recent = await screen.findByRole("button", {
      name: /Docs Agent · server$/,
    });
    recent.focus();
    fireEvent.click(recent);
    await backInEditor();
  });

  it("从选择列表新建项目，建好关上对话框之后", async () => {
    await openPage();
    fireEvent.click(await projectChip());
    const list = (await screen.findByRole("listbox")).parentElement!;
    fireEvent.click(within(list).getByRole("button", { name: "New project" }));
    const dialog = await screen.findByRole("dialog", { name: "New project" });
    fireEvent.change(within(dialog).getAllByRole("textbox")[0], {
      target: { value: "fresh" },
    });
    fireEvent.click(within(dialog).getByTestId("project-create-submit"));
    await waitFor(async () =>
      expect((await projectChip()).textContent).toContain("fresh"),
    );
    await backInEditor();
  });

  it("选完马上打开另一个选择列表：不被迟到的聚焦关掉", async () => {
    await openPage();
    const project = await projectChip();
    await pick(agentChip, "Docs Agent");
    fireEvent.click(project);
    await act(() => new Promise((done) => setTimeout(done, 100)));
    expect(screen.getByRole("listbox")).toBeTruthy();
  });

  it("按 Esc 没选：焦点回到原来的按钮", async () => {
    await openPage();
    const chip = await agentChip();
    fireEvent.click(chip);
    fireEvent.keyDown(await screen.findByRole("combobox"), { key: "Escape" });
    await waitFor(() => expect(document.activeElement).toBe(chip));
  });
});

describe("发出之后", () => {
  it("发成了才记「最近用过」", async () => {
    mockDispatch.mockRejectedValueOnce(new Error("relay down"));
    await openPage();
    await pick(projectChip, "server");
    await type("跑一下测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);
    await screen.findByRole("alert");
    expect(loadRecentCombos()).toEqual([]);

    mockDispatch.mockResolvedValue({
      conversationId: "99",
      deviceId: 20,
      deviceFingerprint: "fp-a",
      peerFingerprint: "fp-web",
      title: "跑一下测试",
      userText: "跑一下测试",
      modelPinned: true,
      reasoningEffortPinned: true,
      savedToAccount: true,
    });
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);
    await waitFor(() => expect(path()).toBe("/chat/99"));
    expect(loadRecentCombos()).toEqual([
      { agentId: "agent-1", projectId: "proj-root" },
    ]);
  });
});

describe("正在发出时点开了左栏的另一条", () => {
  it("发成之后仍停在那一条，左栏重取一次", async () => {
    sessions = [session("7")];
    let done!: (value: Awaited<ReturnType<typeof mockDispatch>>) => void;
    mockDispatch.mockReturnValue(
      new Promise((resolve) => {
        done = resolve;
      }),
    );
    await openPage();
    await type("跑一下测试");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);
    await waitFor(() => expect(mockDispatch).toHaveBeenCalled());
    fireEvent.click(await screen.findByText("会话 7"));
    await waitFor(() => expect(path()).toBe("/chat/7"));

    sessions = [session("7"), session("99", { title: "跑一下测试" })];
    await act(async () =>
      done({
        conversationId: "99",
        deviceId: 20,
        deviceFingerprint: "fp-a",
        peerFingerprint: "fp-web",
        title: "跑一下测试",
        userText: "跑一下测试",
        modelPinned: true,
        reasoningEffortPinned: true,
        savedToAccount: true,
      }),
    );
    expect(path()).toBe("/chat/7");
    expect(await screen.findByText("跑一下测试")).toBeTruthy();
  });
});

describe("对话页没选中对话时，下方的待处理与新结果", () => {
  it("有事等着：列出待处理卡片；开始写字就收起，清空后回来，不重读展开的那一件", async () => {
    attention([waitingItem]);
    renderAt();

    const queue = await screen.findByTestId("attention-queue");
    expect(
      screen.getByRole("heading", { name: /Waiting for you/ }),
    ).toBeTruthy();
    expect(mockAttention).toHaveBeenLastCalledWith({ active: true });

    await type("先交代一件事");
    await waitFor(() => expect(queue.closest("[hidden]")).not.toBeNull());
    expect(mockAttention).toHaveBeenLastCalledWith({ active: false });

    await type("");
    await waitFor(() => expect(queue.closest("[hidden]")).toBeNull());
    expect(screen.getByTestId("attention-queue")).toBe(queue);
  });

  it("宽度够：收起的行也写 Agent、项目、设备和时间；时间跟着走", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      attention([
        waitingItem,
        {
          ...waitingItem,
          id: "conversation:8",
          title: "补一个测试",
          projectName: "server",
          deviceName: "Study Mini",
          since: Date.now() - 2 * 60_000,
        },
      ]);
      renderAt();

      const row = await screen.findByRole("button", { name: /补一个测试/ });
      expect(row.textContent).toContain("Backend Agent · server · Study Mini");
      const before = row.textContent;
      await act(() => vi.advanceTimersByTimeAsync(5 * 60_000));
      expect(row.textContent).not.toBe(before);
    } finally {
      vi.useRealTimers();
    }
  });

  it("点标题打开那条对话，左栏的范围留着", async () => {
    attention([waitingItem]);
    renderAt("/chat?axis=agent");

    fireEvent.click(await screen.findByRole("button", { name: /加一列索引/ }));
    expect(path()).toBe("/chat/7?axis=agent");
  });

  it("没有事等着：最多三条新结果，按活动时间倒序，出错的写明", async () => {
    sessions = [
      session("read"),
      session("u1", { last_message_at: 500, last_read_at: 0 }),
      session("u2", { last_message_at: 400, last_read_at: 0 }),
      session("u3", { last_message_at: 300, last_read_at: 0 }),
      session("bad", {
        last_message_at: 450,
        last_read_at: 0,
        lifecycle_state: "failed",
      }),
      session("busy", { lifecycle_state: "running", last_read_at: 0 }),
    ];
    renderAt();

    const section = await screen.findByRole("region", { name: "New results" });
    const rows = within(section).getAllByRole("link");
    expect(rows.map((r) => r.getAttribute("href"))).toEqual([
      "/chat/u1",
      "/chat/bad",
      "/chat/u2",
    ]);
    expect(rows[1].textContent).toContain("Error");
    expect(rows[1].textContent).toContain("Backend Agent");

    await type("写点什么");
    await waitFor(() => expect(section.closest("[hidden]")).not.toBeNull());
  });

  it("有事等着时不列新结果；还没读到时两样都不列", async () => {
    sessions = [session("u1", { last_read_at: 0 })];
    attention([waitingItem]);
    renderAt();
    await screen.findByTestId("attention-queue");
    await screen.findByRole("link", { name: /会话 u1/ });
    expect(screen.queryByRole("region", { name: "New results" })).toBeNull();
  });

  it("开着一条对话时、手机上，都不读待处理", async () => {
    sessions = [session("42")];
    const opened = renderAt("/chat/42");
    await screen.findByRole("link", { name: /会话 42/ });
    expect(mockAttention).not.toHaveBeenCalled();
    opened.unmount();

    phone();
    renderAt("/chat?compose=1");
    await screen.findByTestId("draft-session");
    expect(mockAttention).not.toHaveBeenCalled();
  });
});

describe("手机：整屏的新建对话页", () => {
  beforeEach(phone);

  it("点 ✎ 直接是整屏页：页头写谁在哪做，没有底部菜单，标题与最近用过在上、按钮行在输入框上方", async () => {
    recordRecentCombo({ agentId: "agent-2", projectId: "proj-root" });
    renderAt();
    fireEvent.click(
      (await screen.findAllByRole("button", { name: "New conversation" }))[0],
    );

    const head = await screen.findByTestId("draft-header");
    await waitFor(() =>
      expect(
        within(head).getByTestId("new-conversation-place").textContent,
      ).toContain("server · Study Mini"),
    );
    expect(
      screen.getByRole("heading", { name: "What needs doing?" }),
    ).toBeTruthy();
    expect(screen.queryByRole("navigation", { name: /menu/i })).toBeNull();
    expect(
      await screen.findByRole("heading", { name: "Recently used" }),
    ).toBeTruthy();
    const chips = screen.getByTestId("draft-chips");
    expect(within(chips).getAllByRole("button").length).toBeGreaterThan(2);
    expect(chips.className).toContain("overflow-x-auto");
    await waitFor(() => editable());
    expect(chips.contains(editable())).toBe(false);

    fireEvent.click(within(head).getByRole("button", { name: "Back" }));
    await screen.findByTestId("chat-phone-list");
    expect(path()).toBe("/chat");
  });

  const strip = () => screen.getByTestId("draft-chips");
  const stripLabels = () =>
    within(strip())
      .getAllByRole("button")
      .map((b) => b.getAttribute("aria-label") ?? "");

  it("按钮行：模型、力度、权限在最前，之后是 Agent、项目、设备，各写当前值", async () => {
    connectedRelay();
    renderAt("/chat?compose=1");
    await within(await screen.findByTestId("draft-chips")).findByRole(
      "button",
      { name: /^Permission mode/ },
    );
    const labels = stripLabels();
    expect(labels).toHaveLength(6);
    [
      /model/i,
      /reasoning effort/i,
      /^Permission mode.*Default/,
      /^Agent: /,
      /^Project: /,
      /Study Mini/,
    ].forEach((name, i) => expect(labels[i]).toMatch(name));
  });

  it("从底部列表改一项：即时生效、列表关上，写了一半的还在；页头与按钮行一致", async () => {
    connectedRelay();
    renderAt("/chat?compose=1");
    await type("写到一半");
    fireEvent.click(await agentChip());
    const sheet = await screen.findByRole("dialog");
    fireEvent.click(within(sheet).getByRole("option", { name: /Docs Agent$/ }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByTestId("new-conversation-place").textContent).toContain(
      "Docs Agent",
    );

    // 反过来从页头改。
    fireEvent.click(screen.getByTestId("new-conversation-place"));
    const place = await screen.findByRole("dialog");
    fireEvent.click(within(place).getByRole("tab", { name: "Project" }));
    fireEvent.click(within(place).getByRole("option", { name: /zeta$/ }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(
      within(strip()).getByRole("button", { name: "Project: zeta" }),
    ).toBeTruthy();
    expect(editable().textContent).toBe("写到一半");

    fireEvent.click(
      await within(strip()).findByRole("button", { name: /^Permission mode/ }),
    );
    fireEvent.click(await screen.findByRole("option", { name: /Bypass/ }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(
      within(strip()).getByRole("button", { name: /^Permission mode.*Bypass/ }),
    ).toBeTruthy();
  });

  it("没有设备能跑：页头与设备按钮都写明，模型、力度、权限先不显示，仍能写不能发", async () => {
    connectedRelay();
    mockFetchPlan.mockImplementation(async ({ agentSyncId }) =>
      blockedPlan(agentSyncId),
    );
    renderAt("/chat?compose=1");
    await type("先写着");
    await waitFor(() =>
      expect(
        screen.getByTestId("new-conversation-place").textContent,
      ).toContain("No device can run it"),
    );
    expect(
      within(strip()).getByTestId("new-session-device-chip").textContent,
    ).toContain("No device can run it");
    expect(stripLabels()).toHaveLength(3);
    expect(
      screen.getByTestId("session-detail-send").hasAttribute("disabled"),
    ).toBe(true);
  });

  it("执行端列不出权限档位：权限按钮写「不可用」，点不开", async () => {
    connectedRelay({ answer: () => Promise.reject(new Error("nope")) });
    renderAt("/chat?compose=1");
    const chip = await screen.findByTestId("composer-permission-unavailable");
    expect(chip.textContent).toContain("Permissions unavailable");
    expect(chip.hasAttribute("disabled")).toBe(true);
  });

  it("还没问到能力时先占位，问到后换成按钮", async () => {
    let answer: (v: unknown) => void = () => {};
    connectedRelay({
      answer: () => new Promise((resolve) => (answer = resolve)),
    });
    renderAt("/chat?compose=1");
    expect(await screen.findByTestId("strip-pending")).toBeTruthy();
    await waitFor(() =>
      expect(screen.getByTestId("composer-model-target")).toBeTruthy(),
    );
    await act(async () =>
      answer({
        permissionMode: {
          allowedModes: ["default", "plan"],
          defaultMode: "default",
          order: ["default", "plan"],
        },
        capabilities: [],
      }),
    );
    expect(screen.queryByTestId("strip-pending")).toBeNull();
    expect(
      within(strip()).getByRole("button", { name: /^Permission mode/ }),
    ).toBeTruthy();
  });

  it("输入提示是「写下任务」，不是「回复」", async () => {
    renderAt("/chat?compose=1");
    await waitFor(() => editable());
    await waitFor(() =>
      expect(
        document
          .querySelector("[data-placeholder]")
          ?.getAttribute("data-placeholder"),
      ).toBe("Describe the task"),
    );
  });

  it("从别的页面打开：返回与系统返回都回到那一页", async () => {
    renderAt("/apps");
    fireEvent.click(screen.getByText("go-compose"));
    await screen.findByTestId("draft-session");
    expect(path()).toBe("/chat");
    fireEvent.click(await screen.findByRole("button", { name: "Back" }));
    expect(await screen.findByText("apps page")).toBeTruthy();

    fireEvent.click(screen.getByText("go-compose"));
    await screen.findByTestId("draft-session");
    fireEvent.click(screen.getByText("go-back"));
    expect(await screen.findByText("apps page")).toBeTruthy();
  });

  it("直接打开的链接没有来处：返回落到对话列表", async () => {
    renderAt("/chat?compose=1");
    fireEvent.click(await screen.findByRole("button", { name: "Back" }));
    expect(await screen.findByTestId("chat-phone-list")).toBeTruthy();
  });

  it("选择列表开着时系统返回先关它，停在这一页", async () => {
    renderAt("/apps");
    fireEvent.click(screen.getByText("go-compose"));
    await waitFor(() => expect(document.activeElement).toBe(editable()));
    fireEvent.click(await agentChip());
    await screen.findByRole("listbox");
    // 弹层自己那一格历史落定之后再返回。
    await waitFor(() =>
      expect(screen.getByTestId("layer").textContent).toBe("1"),
    );

    fireEvent.click(screen.getByText("go-back"));
    await waitFor(() => expect(screen.queryByRole("listbox")).toBeNull());
    expect(screen.getByTestId("draft-session")).toBeTruthy();
    fireEvent.click(screen.getByText("go-back"));
    expect(await screen.findByText("apps page")).toBeTruthy();
  });

  it("发出后用会话地址换掉这一页：再返回就是打开它的地方", async () => {
    mockDispatch.mockResolvedValue({
      conversationId: "99",
      deviceId: 20,
      deviceFingerprint: "fp-a",
      peerFingerprint: "fp-web",
      title: "hi",
      userText: "hi",
      modelPinned: true,
      reasoningEffortPinned: true,
      savedToAccount: true,
    });
    renderAt("/apps");
    fireEvent.click(screen.getByText("go-compose"));
    await type("hi");
    const send = screen.getByTestId("session-detail-send");
    await waitFor(() => expect(send.hasAttribute("disabled")).toBe(false));
    fireEvent.click(send);
    await waitFor(() => expect(path()).toBe("/chat/99"));
    fireEvent.click(screen.getByText("go-back"));
    expect(await screen.findByText("apps page")).toBeTruthy();
  });
});

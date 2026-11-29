/**
 * 控制台 /issues（规格 2026-08-27「`agentre-server` 端」）。
 *
 * 这一页**没有自己的呈现件**：板、筛选、范围选择器、任务表单与标签管理全是
 * `@agentre-hub/agentre-ui` 的看板一族，两端渲染同一份。所以这里钉的是宿主那一半
 * ——取数走那八条端点、六个筛选翻成 query string、写回去落在哪条路径上，以及 web
 * 与桌面端**唯一**的那处功能差别：机器那颗 pill 只能从账号里已有的后端里挑一个。
 */
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ThemeProvider } from "@agentre-hub/agentre-ui";

import App from "@/App";
import i18n from "@/i18n";
import { api } from "@/lib/api";
import Issues from "@/pages/Issues";
import { installClipboard, restoreClipboardEnv } from "@/test/clipboard";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

const mockedApi = vi.mocked(api);

const board = {
  issues: [
    {
      sync_id: "iss-1",
      title: "Fix the login redirect",
      description: "it loops",
      stage: "todo",
      position: 1,
      project_sync_id: "proj-web",
      agent_sync_id: "agent-alice",
      // 这份引擎配置在账号里已经没有了（在别处删掉的）。
      engine_profile_sync_id: "profile-9",
      device_fingerprint: "",
      closed_at: 0,
      created_at: 1_700_000_000_000,
      updated_at: 1_700_000_100_000,
      labels: [
        { sync_id: "lab-bug", name: "bug", tone: "red", usage_count: 0 },
      ],
    },
    {
      sync_id: "iss-2",
      title: "Ship the board",
      description: "",
      stage: "doing",
      position: 1,
      project_sync_id: "",
      closed_at: 0,
      created_at: 1_700_000_000_000,
      updated_at: 1_700_000_200_000,
      labels: [],
    },
  ],
  labels: [{ sync_id: "lab-bug", name: "bug", tone: "red", usage_count: 4 }],
  stage_counts: { todo: 1, doing: 1, review: 0, done: 0 },
  stage_totals: { todo: 1, doing: 1, review: 0, done: 2 },
  project_counts: [
    { project_sync_id: "proj-web", count: 5 },
    { project_sync_id: "", count: 1 },
  ],
};

const projects = [
  { sync_id: "proj-web", name: "Web", color: "agent-1", sort_order: 0 },
  {
    sync_id: "proj-api",
    name: "API",
    color: "agent-2",
    // 项目自己选的图标键（共享包 org/icon-registry 的 key）。
    icon: "code-xml",
    parent_sync_id: "proj-web",
    sort_order: 0,
  },
];

const agents = [
  {
    sync_id: "agent-alice",
    name: "Alice",
    avatar_color: "agent-3",
    engine: {
      sync_id: "profile-1",
      name: "Claude Code",
      runtime: "claudecode",
    },
    engine_follows: true,
    runnable: true,
  },
];

/** 账号里的引擎配置（/v1/engine/profiles）：任务的「引擎配置」一项从这里挑。 */
const profiles = [
  {
    sync_id: "profile-1",
    name: "Claude Code",
    type: "claudecode",
    provider_key: "",
    model_key: "",
    reasoning_effort: "",
  },
  {
    sync_id: "profile-2",
    name: "Codex",
    type: "codex",
    provider_key: "",
    model_key: "",
    reasoning_effort: "",
  },
];

function reason(code: string) {
  return {
    code,
    last_seen: 0,
    runtime: "",
    labels: [],
    project: "",
    provider: "",
    engine: "",
  };
}

/** 派发计划（/v1/workspace/dispatch-target）：任务的「设备」一项的候选与能否运行。 */
const dispatchPlan = {
  agent_sync_id: "agent-alice",
  found: true,
  chosen_by: "account_order",
  engine: { sync_id: "profile-1", name: "Claude Code", runtime: "claudecode" },
  devices: [
    {
      device_id: 1,
      device_fingerprint: "fp-mac",
      device_name: "MacBook",
      kind: "desktop",
      eligible: true,
      chosen: true,
      reason: reason(""),
    },
    {
      device_id: 2,
      device_fingerprint: "fp-builder",
      device_name: "builder",
      kind: "agentred",
      eligible: false,
      chosen: false,
      reason: reason("app_not_running"),
    },
  ],
  chosen: {
    device_fingerprint: "fp-mac",
    device_id: 1,
    device_name: "MacBook",
    kind: "desktop",
    engine_sync_id: "profile-1",
    runtime: "claudecode",
  },
  projects: [],
};

/** 最近一次看板取数的 query string。 */
function lastBoardQuery(): URLSearchParams {
  const calls = mockedApi.mock.calls.filter(([path]) =>
    String(path).startsWith("/v1/workspace/issues?"),
  );
  const last = calls.at(-1);
  if (!last) throw new Error("看板还没有取过数");
  return new URLSearchParams(String(last[0]).split("?")[1]);
}

/** 写那七条：路径 + 请求体。 */
function lastWrite(path: string): Record<string, unknown> {
  const call = mockedApi.mock.calls.filter(([p]) => p === path).at(-1);
  if (!call) throw new Error(`没有请求打到 ${path}`);
  return JSON.parse(String((call[1] as RequestInit).body));
}

function mockBoardApi(agentRows: unknown[] = agents) {
  mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
    if (init?.method === "POST") return { sync_id: "new-sync-id", version: 1 };
    if (path.startsWith("/v1/workspace/issues")) return board;
    if (path === "/v1/workspace/projects") return { projects };
    if (path === "/v1/workspace/agents") return { agents: agentRows };
    if (path.startsWith("/v1/workspace/dispatch-target?")) return dispatchPlan;
    if (path === "/v1/engine/providers") return { providers: [] };
    if (path === "/v1/engine/profiles") return { profiles };
    if (path === "/v1/devices") return { devices: [] };
    if (path === "/v1/auth/me")
      return {
        user_id: 1,
        email: "dev@agentre.dev",
        display_name: "Dev",
        avatar_url: "",
        github_login: "dev",
        csrf_token: "t",
      };
    throw new Error(`unexpected request: ${path}`);
  });
}

async function renderBoard() {
  const view = render(
    <MemoryRouter initialEntries={["/issues"]}>
      <Issues />
    </MemoryRouter>,
    { wrapper: ThemeProvider },
  );
  await screen.findByTestId("issue-board");
  return view;
}

/** Radix 的 dropdown 开在 pointerdown 上，popover 开在 click 上：两下都发。 */
function open(trigger: HTMLElement) {
  fireEvent.pointerDown(trigger, { button: 0, ctrlKey: false });
  fireEvent.click(trigger);
}

afterEach(() => {
  restoreClipboardEnv();
});

beforeEach(async () => {
  mockedApi.mockReset();
  await i18n.changeLanguage("en");
});

describe("/issues renders the shared board family", () => {
  it("draws the account's tasks with the shared IssueBoard, not a server-local copy", async () => {
    mockBoardApi();
    await renderBoard();

    const todo = screen.getByTestId("board-column-todo");
    expect(within(todo).getByText("Fix the login redirect")).toBeTruthy();
    expect(
      within(screen.getByTestId("board-column-doing")).getByText(
        "Ship the board",
      ),
    ).toBeTruthy();
  });

  it("is reachable from the sidebar as its own destination", async () => {
    mockBoardApi();
    await renderBoard();

    expect(
      screen.getByRole("link", { name: "Board" }).getAttribute("href"),
    ).toBe("/issues");
  });

  it("serves /issues from the router rather than the catch-all 404", async () => {
    mockBoardApi();
    window.history.pushState({}, "", "/issues");
    render(<App />, { wrapper: ThemeProvider });

    expect(await screen.findByTestId("issue-board")).toBeTruthy();
  });
});

describe("看板取不回来时", () => {
  it("说得出事实的一句话，带重试；原文不上屏，只进复制诊断信息", async () => {
    mockBoardApi();
    const ok = mockedApi.getMockImplementation()!;
    let failBoard = true;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (failBoard && String(path).startsWith("/v1/workspace/issues?")) {
        throw new Error("rpc error: code = Internal desc = boom-go-text");
      }
      return ok(path, init);
    });

    render(
      <MemoryRouter initialEntries={["/issues"]}>
        <Issues />
      </MemoryRouter>,
      { wrapper: ThemeProvider },
    );

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("The board didn't load.");
    expect(alert.textContent).not.toContain("boom-go-text");

    // 重试重新打看板读端点，成功后提示消失、看板出现。
    failBoard = false;
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    await screen.findByTestId("issue-board");
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  });

  // 重试在途时按钮要停住：第二次也失败的话提示一个字都不变，用户分不清自己是不是
  // 点空了，只会连点（与总览统计那条重试同一条规矩）。
  it("重试在途时重试按钮停住，不让连点", async () => {
    mockBoardApi();
    const ok = mockedApi.getMockImplementation()!;
    let calls = 0;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (String(path).startsWith("/v1/workspace/issues?")) {
        calls += 1;
        if (calls === 1) throw new Error("boom");
        return new Promise(() => {});
      }
      return ok(path, init);
    });

    render(
      <MemoryRouter initialEntries={["/issues"]}>
        <Issues />
      </MemoryRouter>,
      { wrapper: ThemeProvider },
    );

    const alert = await screen.findByRole("alert");
    const retry = within(alert).getByRole("button", { name: "Retry" });
    fireEvent.click(retry);
    await waitFor(() => expect(retry.hasAttribute("disabled")).toBe(true));
  });

  it("复制诊断信息复制的是原文", async () => {
    mockBoardApi();
    const ok = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (String(path).startsWith("/v1/workspace/issues?")) {
        throw new Error("rpc error: code = Internal desc = boom-go-text");
      }
      return ok(path, init);
    });
    const writeText = vi.fn().mockResolvedValue(undefined);
    installClipboard(writeText);

    render(
      <MemoryRouter initialEntries={["/issues"]}>
        <Issues />
      </MemoryRouter>,
      { wrapper: ThemeProvider },
    );
    const alert = await screen.findByRole("alert");
    fireEvent.click(
      within(alert).getByRole("button", { name: "Copy diagnostics" }),
    );
    await waitFor(() => expect(writeText).toHaveBeenCalled());
    expect(String(writeText.mock.calls[0][0])).toContain("boom-go-text");
  });
});

describe("the six filters travel to the server", () => {
  it("narrows to a project subtree by sync id", async () => {
    mockBoardApi();
    await renderBoard();

    open(screen.getByTestId("scope-trigger"));
    fireEvent.click(await screen.findByText("API"));

    await waitFor(() => {
      expect(lastBoardQuery().get("project_sync_id")).toBe("proj-api");
    });
    expect(lastBoardQuery().get("scope")).toBe("project");
  });

  it("范围选择器里的项目画的是它自己那枚图标，不是项目名首字", async () => {
    // 字形与解 key 都在共享包里，本站只要把 icon 带进 ScopeProjectNode；
    // 漏带这一格，选择器里三个项目就只剩三个字母。
    mockBoardApi();
    await renderBoard();

    open(screen.getByTestId("scope-trigger"));
    await screen.findByText("API");

    const glyph = screen.getAllByRole("img", { name: "API" })[0];
    expect(glyph.querySelector("svg")?.getAttribute("class")).toContain(
      "lucide-code-xml",
    );
  });

  it("asks for no ordering at all — the board's order is the one people dragged", async () => {
    mockBoardApi();
    await renderBoard();

    // 决策 10「不给看板加排序」：线上再没有一条能盖掉 position 的次序。
    expect(lastBoardQuery().has("sort")).toBe(false);
  });

  it("sends 「全部满足」 rather than 「任意一个」 once the user asks for it", async () => {
    mockBoardApi();
    await renderBoard();

    open(screen.getByTestId("filter-trigger"));
    fireEvent.click(await screen.findByTestId("filter-match-all"));

    await waitFor(() => {
      expect(lastBoardQuery().get("label_match_all")).toBe("true");
    });
  });
});

describe("card actions land on the write endpoints", () => {
  it("moves a card by sync id, not by a made-up number", async () => {
    mockBoardApi();
    await renderBoard();

    const todo = screen.getByTestId("board-column-todo");
    open(within(todo).getByTestId(/^board-card-menu-/));
    open(await screen.findByText("Move to"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Review" }));

    await waitFor(() => {
      expect(lastWrite("/v1/workspace/issues/move")).toMatchObject({
        sync_id: "iss-1",
        stage: "review",
      });
    });
  });

  it("offers no start-session item and no linked-session block on the web host", async () => {
    mockBoardApi();
    await renderBoard();

    const todo = screen.getByTestId("board-column-todo");
    open(within(todo).getByTestId(/^board-card-menu-/));
    await screen.findByRole("menuitem", { name: "Delete" });

    expect(
      screen.queryByRole("menuitem", { name: /Start session/i }),
    ).toBeNull();
    expect(screen.queryByText(/Linked sessions/i)).toBeNull();
  });

  it("deletes a card by sync id", async () => {
    mockBoardApi();
    await renderBoard();

    const todo = screen.getByTestId("board-column-todo");
    open(within(todo).getByTestId(/^board-card-menu-/));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));

    await waitFor(() => {
      expect(lastWrite("/v1/workspace/issues/delete")).toEqual({
        sync_id: "iss-1",
      });
    });
  });
});

describe("the task form writes what the browser is allowed to write", () => {
  it("creates a task with the stage and project it inherited", async () => {
    mockBoardApi();
    await renderBoard();

    fireEvent.click(screen.getByRole("button", { name: "New task" }));
    fireEvent.change(await screen.findByTestId("task-title"), {
      target: { value: "Write it down" },
    });
    fireEvent.click(screen.getByTestId("task-form-submit"));

    await waitFor(() => {
      expect(lastWrite("/v1/workspace/issues")).toMatchObject({
        title: "Write it down",
        stage: "todo",
      });
    });
  });

  it("starts in the column whose + opened it", async () => {
    mockBoardApi();
    await renderBoard();

    fireEvent.click(screen.getByTestId("board-column-add-review"));
    fireEvent.change(await screen.findByTestId("task-title"), {
      target: { value: "Review this" },
    });
    fireEvent.click(screen.getByTestId("task-form-submit"));

    await waitFor(() => {
      expect(lastWrite("/v1/workspace/issues")).toMatchObject({
        title: "Review this",
        stage: "review",
      });
    });
  });

  it("keeps none of the engine, device and model once the agent is cleared", async () => {
    mockBoardApi();
    await renderBoard();

    fireEvent.click(screen.getByRole("button", { name: "New task" }));
    fireEvent.change(await screen.findByTestId("task-title"), {
      target: { value: "No one yet" },
    });
    open(await screen.findByTestId("task-pill-agent"));
    fireEvent.click(await screen.findByRole("menuitem", { name: /Alice/ }));
    open(await screen.findByTestId("board-engine-pill"));
    fireEvent.click(await screen.findByTestId("board-engine-row-profile-2"));
    open(await screen.findByTestId("board-device-pill"));
    fireEvent.click(await screen.findByTestId("board-device-row-fp-mac"));

    // 再把 Agent 摘掉：后几颗 pill 随即变回禁用态，刚选的引擎配置与设备已经解释不通了。
    open(screen.getByTestId("task-pill-agent"));
    fireEvent.click(screen.getByTestId("task-agent-none"));
    fireEvent.click(screen.getByTestId("task-form-submit"));

    await waitFor(() => {
      expect(lastWrite("/v1/workspace/issues")).toMatchObject({
        agent_sync_id: "",
        engine_profile_sync_id: "",
        device_fingerprint: "",
        llm_provider_key: "",
        llm_model_key: "",
      });
    });
  });

  // 引擎配置与设备两项（规格 2026-11-25「看板任务」）：都可空；设备候选与能否运行来自派发
  // 函数，按任务的成员、项目与所选引擎配置算，跑不了的留在列表里写原因、不可选。
  it("saves the picked engine profile and device; the device list comes from dispatch for that profile", async () => {
    mockBoardApi();
    await renderBoard();

    fireEvent.click(screen.getByRole("button", { name: "New task" }));
    fireEvent.change(await screen.findByTestId("task-title"), {
      target: { value: "Run it there" },
    });
    open(await screen.findByTestId("task-pill-agent"));
    fireEvent.click(await screen.findByRole("menuitem", { name: /Alice/ }));

    open(await screen.findByTestId("board-engine-pill"));
    const engineRows = await screen.findAllByTestId(/^board-engine-row-/);
    // 「跟随成员」+ 账号里的两份引擎配置。
    expect(engineRows).toHaveLength(profiles.length + 1);
    fireEvent.click(screen.getByTestId("board-engine-row-profile-2"));

    await waitFor(() =>
      expect(
        mockedApi.mock.calls.some(
          ([path]) =>
            String(path).startsWith("/v1/workspace/dispatch-target?") &&
            String(path).includes("agent_sync_id=agent-alice") &&
            String(path).includes("engine_sync_id=profile-2"),
        ),
      ).toBe(true),
    );
    open(await screen.findByTestId("board-device-pill"));
    const blocked = await screen.findByTestId("board-device-row-fp-builder");
    expect(blocked.hasAttribute("disabled")).toBe(true);
    expect(blocked.textContent).toContain(
      "Agentre isn't running on that computer",
    );
    fireEvent.click(screen.getByTestId("board-device-row-fp-mac"));
    fireEvent.click(screen.getByTestId("task-form-submit"));

    await waitFor(() => {
      expect(lastWrite("/v1/workspace/issues")).toMatchObject({
        agent_sync_id: "agent-alice",
        engine_profile_sync_id: "profile-2",
        device_fingerprint: "fp-mac",
      });
    });
  });

  // 钉住的那份引擎配置在别处被删掉了：pill 早就画成「跟随成员」（清单里找不到它），值却
  // 还是那个已经消失的标识，保存时服务端按引用核对直接拒，而界面上没有任何一个字段能让
  // 用户改正。
  it("drops a pin whose engine profile is gone from the account, so the save is not rejected on a dead reference", async () => {
    mockBoardApi();
    await renderBoard();

    fireEvent.click(
      within(screen.getByTestId("board-column-todo")).getByText(
        "Fix the login redirect",
      ),
    );
    await screen.findByTestId("task-form");
    await screen.findByTestId("board-engine-pill");
    fireEvent.click(screen.getByTestId("task-form-submit"));

    await waitFor(() => {
      expect(lastWrite("/v1/workspace/issues/update")).toMatchObject({
        engine_profile_sync_id: "",
      });
    });
  });
});

/**
 * 看板上的 Agent 记号（共享包 bf46e288，规格 2026-11-02「预置头像」）。
 *
 * 任务里的 Agent 选择是共享包 `TaskExecPills` 画的，`BoardAgentOption.avatarIcon`
 * 就是 `avatar_icon` 原样。本站此前只递名字和颜色，于是同一个 Agent 在组织面画得出
 * 预设、在任务的 Agent 选择里退回首字母。
 */
describe("任务里的 Agent 选择认预设 key", () => {
  const pickerAgents = [
    { ...agents[0], avatar_icon: "preset:agent-tester" },
    {
      ...agents[0],
      sync_id: "agent-bob",
      name: "Bob",
      avatar_icon: "bot",
    },
    {
      ...agents[0],
      sync_id: "agent-carol",
      name: "Carol",
      avatar_icon: "preset:nope",
    },
  ];

  /** Agent 菜单里的那一行（id 是宿主现编的数字，只能按名字找）。 */
  function agentOption(name: string): HTMLElement {
    const option = screen
      .getAllByTestId(/^task-agent-/)
      .find((el) => el.textContent?.includes(name));
    if (!option) throw new Error(`Agent 菜单里没有「${name}」`);
    return option;
  }

  it("预设 key 画成预设图、图标 key 画图标、认不出的 key 退回首字母", async () => {
    mockBoardApi(pickerAgents);
    await renderBoard();

    fireEvent.click(screen.getByRole("button", { name: "New task" }));
    open(await screen.findByTestId("task-pill-agent"));

    expect(
      within(agentOption("Alice"))
        .getByRole("img", { name: "Alice" })
        .querySelector("img")
        ?.getAttribute("src"),
    ).toContain("agent-tester");
    expect(
      within(agentOption("Bob"))
        .getByRole("img", { name: "Bob" })
        .querySelector("svg")
        ?.getAttribute("class"),
    ).toContain("lucide-bot");
    const fallback = within(agentOption("Carol")).getByRole("img", {
      name: "Carol",
    });
    expect(fallback.textContent).toBe("C");
    expect(fallback.querySelector("img, svg")).toBeNull();
  });
});

describe("label management", () => {
  it("creates a label through the labels endpoint", async () => {
    mockBoardApi();
    await renderBoard();

    open(screen.getByTestId("filter-trigger"));
    fireEvent.click(await screen.findByTestId("filter-manage-labels"));
    fireEvent.change(await screen.findByTestId("label-new-name"), {
      target: { value: "infra" },
    });
    fireEvent.click(screen.getByTestId("label-create"));

    await waitFor(() => {
      expect(lastWrite("/v1/workspace/issues/labels")).toMatchObject({
        name: "infra",
      });
    });
  });
});

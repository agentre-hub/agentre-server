/** 控制台「关联」工具窗：看板任务、派发记录与同一份代码，数据只来自账号，设备离线照常可用。 */
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import { MemoryRouter, useLocation } from "react-router-dom";
import { Toaster } from "sonner";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { useConsoleToolWindows } from "@/components/session/toolwindows";
import { ConsoleToolWindowLayout } from "@/components/session/toolwindows/ConsoleToolWindowLayout";
import {
  consoleToolWindowLayout,
  TOOL_WINDOW_LAYOUT_KEY,
} from "@/components/session/toolwindows/layout";
import type { ConsoleToolWindowSession } from "@/components/session/toolwindows/session";
import i18n from "@/i18n";
import {
  AccountChannelMirrorChanged,
  AccountChannelSyncVersion,
  startAccountChannel,
} from "@/lib/accountChannel";
import { api } from "@/lib/api";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn(() => ({ stop: () => {} })) };
});
vi.mock("@/lib/reviewPorts", () => ({
  createWebReviewPorts: () => ({
    listForConversation: vi.fn().mockResolvedValue([]),
    subscribe: () => () => {},
  }),
}));

const mockedApi = vi.mocked(api);
const CONV = "019378a0-0000-7000-8000-000000000001";
const OTHER = "019378a0-0000-7000-8000-000000000002";

interface Task {
  sync_id: string;
  title: string;
  stage: string;
}

/** 账号里的任务与各会话的关联；写接口真的改它。 */
let tasks: Task[];
let links: Record<string, string[]>;
let failReads: boolean;
let failWrites: boolean;
/** 派发记录与同一份代码：按会话给一份 server 的应答，没有就是三组全空。 */
let related: Record<string, Record<string, unknown[]>>;

function server(path: string, init?: RequestInit): unknown {
  const url = new URL(path, "http://x");
  const base = "/v1/workspace/session-issues";
  if (url.pathname === "/v1/workspace/session-relations") {
    const conv = url.searchParams.get("conversation_id")!;
    return { dispatched_by: [], dispatched: [], sharing: [], ...related[conv] };
  }
  if (!url.pathname.startsWith(base)) return {};
  if (init?.method !== "POST") {
    if (failReads) throw new Error("dial tcp: connection refused");
    const conv = url.searchParams.get("conversation_id")!;
    const linked = links[conv] ?? [];
    if (url.pathname === base) {
      return {
        issues: tasks
          .filter((i) => linked.includes(i.sync_id))
          .map((i) => ({ ...i, other_session_count: 0 })),
      };
    }
    const keyword = url.searchParams.get("keyword") ?? "";
    return {
      issues: tasks
        .filter((i) => i.title.includes(keyword))
        .map((i) => ({ ...i, linked: linked.includes(i.sync_id) })),
    };
  }
  if (failWrites) throw new Error("object not found");
  const body = JSON.parse(String(init.body)) as {
    conversation_id: string;
    issue_sync_id: string;
    title: string;
  };
  const linked = (links[body.conversation_id] ??= []);
  if (url.pathname === `${base}/create`) {
    const id = `new-${tasks.length}`;
    tasks.push({ sync_id: id, title: body.title || "会话标题", stage: "todo" });
    linked.push(id);
  } else if (url.pathname === `${base}/delete`) {
    links[body.conversation_id] = linked.filter(
      (id) => id !== body.issue_sync_id,
    );
  } else {
    linked.push(body.issue_sync_id);
  }
  return { sync_id: "l1", version: 1 };
}

function makeSession(
  conversation = CONV,
  savedToAccount = true,
): ConsoleToolWindowSession {
  return {
    conversation,
    savedToAccount,
    hasProject: true,
    messages: [],
    events: [],
    earlier: {
      source: "mirror",
      history: 1,
      oldestSeq: 1,
      hasBefore: false,
      loading: false,
      capped: false,
      failed: false,
      failures: 0,
    },
    loadEarlier: vi.fn(),
    scrollRef: { current: null },
    scrollToMessage: vi.fn(),
    jumpToBottom: vi.fn(),
    info: {
      agent: null,
      modelLabel: "",
      reasoningEffort: "",
      permissionMode: "",
      contextWindow: 0,
      cliSessionId: "",
    },
    arrange: {
      context: {} as never,
      agentName: undefined,
      sendNow: vi.fn(),
    },
    device: null,
    deviceOnline: false,
    client: null,
    cwd: "",
    openFile: vi.fn(() => false),
    refreshCwd: async () => "",
    turnEpoch: 0,
  };
}

function Page({ session }: { session: ConsoleToolWindowSession }) {
  const { windows } = useConsoleToolWindows(session);
  const { pathname, search } = useLocation();
  return (
    <>
      <output data-testid="address">{pathname + search}</output>
      <ConsoleToolWindowLayout
        windows={windows}
        hasProject={session.hasProject}
        docked={true}
      >
        <div>transcript</div>
      </ConsoleToolWindowLayout>
    </>
  );
}

function view(conversation?: string, savedToAccount?: boolean) {
  return (
    <ThemeProvider>
      <MemoryRouter initialEntries={["/chat"]}>
        <Page session={makeSession(conversation, savedToAccount)} />
        <Toaster />
      </MemoryRouter>
    </ThemeProvider>
  );
}

const relations = () =>
  within(
    document.querySelector<HTMLElement>('[data-tool-window="relations"]')!,
  );

beforeEach(async () => {
  localStorage.removeItem(TOOL_WINDOW_LAYOUT_KEY);
  consoleToolWindowLayout.rehydrate();
  consoleToolWindowLayout.getState().setScope("project");
  consoleToolWindowLayout.getState().show("relations");
  vi.mocked(startAccountChannel).mockClear();
  tasks = [
    { sync_id: "i1", title: "修导出", stage: "doing" },
    { sync_id: "i2", title: "补文档", stage: "todo" },
  ];
  links = { [CONV]: ["i1"], [OTHER]: ["i2"] };
  failReads = false;
  failWrites = false;
  related = {};
  mockedApi.mockReset();
  mockedApi.mockImplementation(async (path, init) => server(path, init));
  await i18n.changeLanguage("zh-CN");
});

describe("关联窗口（设备离线）", () => {
  it("列出本会话关联的任务；空着的组整组不出现", async () => {
    render(view());
    await relations().findByText("修导出");
    expect(relations().queryByText("补文档")).toBeNull();
    expect(
      relations()
        .getAllByRole("heading", { level: 4 })
        .map((h) => h.textContent),
    ).toEqual(["任务"]);
    expect(relations().queryByText("这部分加载失败")).toBeNull();
  });

  it("点任务去看板打开它", async () => {
    render(view());
    fireEvent.click(await relations().findByText("修导出"));
    expect(screen.getByTestId("address").textContent).toBe("/issues?task=i1");
  });

  it("新建任务、关联已有任务、取消关联之后列表跟着变", async () => {
    render(view());
    await relations().findByText("修导出");

    fireEvent.click(relations().getByRole("button", { name: "新建任务" }));
    await relations().findByText("会话标题");

    fireEvent.click(relations().getByRole("button", { name: "关联任务" }));
    fireEvent.click(await screen.findByRole("option", { name: /补文档/ }));
    await relations().findByText("补文档");

    fireEvent.click(await screen.findByRole("option", { name: /修导出/ }));
    await waitFor(() => expect(relations().queryByText("修导出")).toBeNull());
  });

  it("写入失败时说操作失败，不贴机器原文，列表不动", async () => {
    failWrites = true;
    render(view());
    await relations().findByText("修导出");
    fireEvent.click(relations().getByRole("button", { name: "新建任务" }));
    await screen.findByText("操作失败");
    expect(document.body.textContent).not.toContain("object not found");
    expect(relations().getByText("修导出")).toBeTruthy();
  });

  it("取数失败只标在任务那一组，可以重试", async () => {
    failReads = true;
    render(view());
    await relations().findByText("这部分加载失败");
    expect(relations().getAllByText("这部分加载失败")).toHaveLength(1);
    expect(document.body.textContent).not.toContain("dial tcp");
    failReads = false;
    fireEvent.click(relations().getByRole("button", { name: "重试" }));
    await relations().findByText("修导出");
  });

  it("别处改了关联，账号通道一响就重取", async () => {
    render(view());
    await relations().findByText("修导出");
    links[CONV].push("i2");
    const { onRefresh } = vi.mocked(startAccountChannel).mock.calls[0][0];
    act(() => onRefresh(AccountChannelSyncVersion));
    await relations().findByText("补文档");
  });

  it("换一条会话只看得到那条的关联", async () => {
    const { rerender } = render(view());
    await relations().findByText("修导出");
    rerender(view(OTHER));
    await relations().findByText("补文档");
    expect(relations().queryByText("修导出")).toBeNull();
  });

  it("派发记录写对方会话的标题、状态与耗时；没保存到账号的标出来、点不动", async () => {
    related[CONV] = {
      dispatched_by: [
        {
          sync_id: "d-1",
          method: "agent_call",
          status: "running",
          started_at: 1000,
          duration_ms: 1,
        },
      ],
      dispatched: [
        {
          sync_id: "d-2",
          conversation_id: OTHER,
          title: "跑一遍测试",
          method: "agrctl_send",
          status: "completed",
          started_at: 1000,
          duration_ms: 185_000,
        },
      ],
    };
    render(view());
    const unsaved = (
      await relations().findByText("未保存到账号")
    ).closest<HTMLButtonElement>("button")!;
    expect(unsaved.disabled).toBe(true);
    fireEvent.click(unsaved);
    expect(screen.getByTestId("address").textContent).toBe("/chat");

    const child = relations().getByText("跑一遍测试").closest("button")!;
    expect(child.textContent).toContain("3m 05s");
    fireEvent.click(child);
    expect(screen.getByTestId("address").textContent).toBe(`/chat/${OTHER}`);
  });

  it("会话开始或不再运行时，同一份代码跟着变，任务不重取", async () => {
    render(view());
    await relations().findByText("修导出");
    const taskReads = () =>
      mockedApi.mock.calls.filter(([p]) => p.includes("/session-issues?"))
        .length;
    const before = taskReads();

    related[CONV] = {
      sharing: [{ conversation_id: OTHER, title: "同目录", status: "running" }],
    };
    const { onRefresh } = vi.mocked(startAccountChannel).mock.calls[0][0];
    act(() => onRefresh(AccountChannelMirrorChanged));
    await relations().findByText("同目录");
    related[CONV] = {};
    act(() => onRefresh(AccountChannelMirrorChanged));
    await waitFor(() => expect(relations().queryByText("同目录")).toBeNull());
    expect(taskReads()).toBe(before);
  });

  it("没保存到账号的会话没有这个窗口，也不发请求；保存之后出现", async () => {
    const { rerender } = render(view(CONV, false));
    await screen.findByTestId("tool-window-strip");
    expect(screen.queryByRole("button", { name: "关联" })).toBeNull();
    expect(document.querySelector('[data-tool-window="relations"]')).toBeNull();
    expect(
      mockedApi.mock.calls.filter(([p]) => p.includes("/workspace/session-")),
    ).toEqual([]);

    rerender(view(CONV, true));
    await relations().findByText("修导出");
  });
});

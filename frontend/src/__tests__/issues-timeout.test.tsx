/**
 * 新建任务超时（规格 2026-11-25 F5 看板部分、W13）：请求发出去了、可能已经建好。
 * 错误块只写「网络超时，可能已经建好了」+「刷新看看」，不露英文原文；点「刷新看看」先
 * 重读看板——认得出刚提交的那条就直接打开它，认不出才允许再提交；刷新在途不能再发
 * 第二个 POST。
 *
 * 认的规则：重读结果里有一条「提交前看板上没有的 sync_id」，且标题（去空白）、项目、
 * Agent 与用户提交的一致。同名旧任务因此不会被误认，时钟偏差也不影响。
 */
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { toast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ThemeProvider } from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";
import { api, ApiTimeoutError, ApiUnavailableError } from "@/lib/api";
import Issues from "@/pages/Issues";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("sonner", async (importOriginal) => {
  const actual = await importOriginal<typeof import("sonner")>();
  return { ...actual, toast: { ...actual.toast, error: vi.fn() } };
});

const mockedApi = vi.mocked(api);
const originalMatchMedia = window.matchMedia;

const issue = (id: string, title: string) => ({
  sync_id: id,
  title,
  description: "",
  stage: "todo",
  position: 1,
  project_sync_id: "",
  closed_at: 0,
  created_at: 1_700_000_000_000,
  updated_at: 1_700_000_100_000,
  labels: [],
});

let serverIssues: ReturnType<typeof issue>[] = [];
/** 非空时，下一次看板读等它放行（模拟刷新在途）。 */
let gate: Promise<void> | null = null;
let boardReadFails = false;
let serverLabels: {
  sync_id: string;
  name: string;
  tone: string;
  usage_count: number;
}[] = [];

/** 服务端按 keyword 过滤；没有 keyword 参数就是全量。 */
const boardOf = (path = "") => {
  const keyword = new URLSearchParams(path.split("?")[1] ?? "").get("keyword");
  const issues = keyword
    ? serverIssues.filter((row) =>
        row.title.toLowerCase().includes(keyword.toLowerCase()),
      )
    : serverIssues;
  return {
    issues,
    labels: serverLabels,
    stage_counts: { todo: issues.length, doing: 0, review: 0, done: 0 },
    stage_totals: { todo: issues.length, doing: 0, review: 0, done: 0 },
    project_counts: [],
  };
};

const creates = () =>
  mockedApi.mock.calls.filter(
    ([p, init]) =>
      p === "/v1/workspace/issues" && (init as RequestInit)?.method === "POST",
  );

async function renderBoard(phone: boolean) {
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
  mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
    if (init?.method === "POST") {
      throw new ApiTimeoutError(path, 15_000);
    }
    if (path.startsWith("/v1/workspace/issues")) {
      if (gate) await gate;
      if (boardReadFails) throw new Error("offline");
      return boardOf(path);
    }
    if (path === "/v1/workspace/projects") return { projects: [] };
    if (path === "/v1/workspace/agents") return { agents: [] };
    if (path === "/v1/engine/providers") return { providers: [] };
    if (path === "/v1/engine/profiles") return { profiles: [] };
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
  render(
    <MemoryRouter initialEntries={["/issues"]}>
      <Issues />
    </MemoryRouter>,
    { wrapper: ThemeProvider },
  );
  await screen.findByTestId("issue-board");
}

/** 打开新建表单、填标题、提交，等到超时那一行出来。 */
async function submitUntilTimeout(title = "Phone task") {
  fireEvent.click(screen.getAllByRole("button", { name: "New task" })[0]);
  fireEvent.change(await screen.findByTestId("task-title"), {
    target: { value: title },
  });
  fireEvent.click(screen.getByTestId("task-form-submit"));
  await screen.findByTestId("task-form-error");
}

const refreshButton = () =>
  screen.getByRole("button", { name: "Refresh to check" });

beforeEach(async () => {
  serverIssues = [issue("iss-old", "Old one")];
  gate = null;
  boardReadFails = false;
  serverLabels = [
    { sync_id: "lab-old", name: "infra", tone: "gray", usage_count: 0 },
  ];
  mockedApi.mockReset();
  vi.mocked(toast.error).mockReset();
  await i18n.changeLanguage("en");
});

afterEach(() => {
  window.matchMedia = originalMatchMedia;
});

describe.each([
  ["手机", true],
  ["桌面", false],
])("新建任务超时 · %s", (_name, phone) => {
  it("只写一行说明 + 刷新按钮，不露请求超时的英文原文", async () => {
    await renderBoard(phone);
    await submitUntilTimeout();

    const error = screen.getByTestId("task-form-error");
    expect(error.textContent).not.toMatch(/request timed out after/i);
    expect(error.textContent).toMatch(/may already have been created/i);
    expect(refreshButton()).toBeTruthy();
  });

  it("刷新后认出刚提交的那条：直接打开它，不再 POST", async () => {
    await renderBoard(phone);
    await submitUntilTimeout();
    serverIssues = [issue("iss-new", "Phone task"), ...serverIssues];

    fireEvent.click(refreshButton());

    await waitFor(() =>
      expect(screen.getByTestId("task-title")).toHaveProperty(
        "value",
        "Phone task",
      ),
    );
    // 表单换成了「编辑这条」：面包屑不再是「新建任务」，超时那一行也没了。
    expect(screen.getByTestId("task-form-breadcrumb").textContent).not.toMatch(
      /New task/,
    );
    expect(screen.queryByTestId("task-form-error")).toBeNull();
    expect(creates()).toHaveLength(1);
  });

  it("刷新后没有这一条：留在表单、允许再提交", async () => {
    await renderBoard(phone);
    await submitUntilTimeout();

    fireEvent.click(refreshButton());
    await waitFor(() =>
      expect(
        mockedApi.mock.calls.filter(([p]) =>
          String(p).startsWith("/v1/workspace/issues?"),
        ).length +
          mockedApi.mock.calls.filter(([p]) => p === "/v1/workspace/issues")
            .length,
      ).toBeGreaterThan(2),
    );

    const submit = screen.getByTestId("task-form-submit");
    expect(submit).toHaveProperty("disabled", false);
    fireEvent.click(submit);
    await waitFor(() => expect(creates()).toHaveLength(2));
  });

  it("同名的旧任务不算：提交前就在板上的那条不会被认成刚建的", async () => {
    serverIssues = [issue("iss-old", "Phone task")];
    await renderBoard(phone);
    await submitUntilTimeout("Phone task");

    fireEvent.click(refreshButton());

    await waitFor(() =>
      expect(screen.getByTestId("task-form-submit")).toHaveProperty(
        "disabled",
        false,
      ),
    );
    expect(screen.getByTestId("task-form-breadcrumb").textContent).toMatch(
      /New task/,
    );
  });

  it("刷新本身失败：说一声、表单留着、不自动重发", async () => {
    await renderBoard(phone);
    await submitUntilTimeout();
    boardReadFails = true;

    fireEvent.click(refreshButton());

    await waitFor(() => expect(toast.error).toHaveBeenCalled());
    expect(screen.getByTestId("task-form")).toBeTruthy();
    expect(creates()).toHaveLength(1);
  });

  it("超时后不点「刷新看看」直接再提交：先刷新，认出来就直接打开，不发第二个 POST", async () => {
    await renderBoard(phone);
    await submitUntilTimeout();
    serverIssues = [issue("iss-new", "Phone task"), ...serverIssues];

    fireEvent.click(screen.getByTestId("task-form-submit"));

    await waitFor(() =>
      expect(
        screen.getByTestId("task-form-breadcrumb").textContent,
      ).not.toMatch(/New task/),
    );
    expect(creates()).toHaveLength(1);
  });

  it("超时后直接再提交、刷新本身也失败：不当成没建，不发第二个 POST", async () => {
    await renderBoard(phone);
    await submitUntilTimeout();
    boardReadFails = true;

    fireEvent.click(screen.getByTestId("task-form-submit"));

    await waitFor(() => expect(toast.error).toHaveBeenCalled());
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(creates()).toHaveLength(1);
  });

  it("刷新在途时再点提交不发第二个 POST；等刷新认出来就直接打开", async () => {
    await renderBoard(phone);
    await submitUntilTimeout();
    serverIssues = [issue("iss-new", "Phone task"), ...serverIssues];
    let release!: () => void;
    gate = new Promise<void>((resolve) => (release = resolve));

    fireEvent.click(refreshButton());
    fireEvent.click(screen.getByTestId("task-form-submit"));
    await Promise.resolve();
    expect(creates()).toHaveLength(1);

    release();
    await waitFor(() =>
      expect(
        screen.getByTestId("task-form-breadcrumb").textContent,
      ).not.toMatch(/New task/),
    );
    expect(creates()).toHaveLength(1);
  });
});

describe("看板有筛选时的超时查找（F5）", () => {
  const filterBy = async (keyword: string) => {
    fireEvent.change(screen.getByPlaceholderText("Search tasks…"), {
      target: { value: keyword },
    });
    await waitFor(() =>
      expect(
        mockedApi.mock.calls.some(([p]) =>
          String(p).includes(`keyword=${keyword}`),
        ),
      ).toBe(true),
    );
  };

  it("刚建的那条被关键词筛掉了也认得出：直接打开，不再 POST；板上仍是筛过的", async () => {
    await renderBoard(false);
    await filterBy("Old");
    await submitUntilTimeout("Phone task");
    serverIssues = [issue("iss-new", "Phone task"), ...serverIssues];

    fireEvent.click(refreshButton());

    await waitFor(() =>
      expect(
        screen.getByTestId("task-form-breadcrumb").textContent,
      ).not.toMatch(/New task/),
    );
    expect(creates()).toHaveLength(1);
    // 看板自己仍按关键词显示：新那条不在板上。
    expect(screen.getByTestId("issue-board").textContent).not.toContain(
      "Phone task",
    );
  });

  it("被筛掉的同名旧任务不算刚建的：没建成时仍允许再提交", async () => {
    serverIssues = [
      issue("iss-old", "Old one"),
      issue("iss-hid", "Phone task"),
    ];
    await renderBoard(false);
    await filterBy("Old");
    await submitUntilTimeout("Phone task");

    fireEvent.click(refreshButton());

    await waitFor(() =>
      expect(screen.getByTestId("task-form-submit")).toHaveProperty(
        "disabled",
        false,
      ),
    );
    expect(screen.getByTestId("task-form-breadcrumb").textContent).toMatch(
      /New task/,
    );
    fireEvent.click(screen.getByTestId("task-form-submit"));
    await waitFor(() => expect(creates()).toHaveLength(2));
  });
});

/**
 * 并发的两个请求在服务端没有先后保证（多副本、连接池里各走各的）：「提交前」的基线读若
 * 与 POST 同时发出，它完全可能在 POST 落库之后才被处理——那份「提交前」里已经有了刚建的
 * 那条，刷新时它就成了「早就在的」，界面说没找到、允许再提交，再提交就建出第二条。
 */
describe("基线读不能晚于 POST 被处理（F5）", () => {
  /** POST 落库（服务端已经有了这条）然后才超时；此后的读都看得见它。 */
  const commitThenTimeout = () => {
    const base = mockedApi.getMockImplementation()!;
    let committed: () => void = () => {};
    const postCommitted = new Promise<void>((resolve) => {
      committed = resolve;
    });
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/workspace/issues" && init?.method === "POST") {
        serverIssues = [issue("iss-new", "Phone task"), ...serverIssues];
        committed();
        throw new ApiTimeoutError(path, 15_000);
      }
      // 与 POST 同时在飞的全量读：服务端在 POST 落库之后才处理它。
      if (path === "/v1/workspace/issues" && !init?.method) {
        // 等 POST 落库；POST 一直没来（它在等这次读）就在 50ms 后照常答。
        await Promise.race([
          postCommitted,
          new Promise<void>((r) => setTimeout(r, 50)),
        ]);
        return boardOf(path);
      }
      return base(path, init);
    });
  };

  it.each([
    ["看板没筛选", ""],
    ["看板有关键词筛选", "Old"],
  ])("%s：刷新认得出刚建的那条，不允许再提交", async (_name, keyword) => {
    await renderBoard(false);
    if (keyword) {
      fireEvent.change(screen.getByPlaceholderText("Search tasks…"), {
        target: { value: keyword },
      });
      await waitFor(() =>
        expect(
          mockedApi.mock.calls.some(([p]) =>
            String(p).includes(`keyword=${keyword}`),
          ),
        ).toBe(true),
      );
      await waitFor(() =>
        expect(screen.getByTestId("issue-board").textContent).toContain(
          "Old one",
        ),
      );
    }
    commitThenTimeout();
    await submitUntilTimeout("Phone task");

    fireEvent.click(refreshButton());

    await waitFor(() =>
      expect(
        screen.getByTestId("task-form-breadcrumb").textContent,
      ).not.toMatch(/New task/),
    );
    expect(creates()).toHaveLength(1);
  });
});

describe("新建标签超时（F5、W13）", () => {
  const labelPosts = () =>
    mockedApi.mock.calls.filter(
      ([p, init]) =>
        p === "/v1/workspace/issues/labels" &&
        (init as RequestInit)?.method === "POST",
    );

  const openLabels = async (name: string) => {
    await renderBoard(true);
    // 手机上筛选收在页头的搜索键里。
    fireEvent.click(
      await screen.findByRole("button", { name: "Search tasks…" }),
    );
    fireEvent.pointerDown(screen.getByTestId("filter-trigger"), {
      button: 0,
      ctrlKey: false,
    });
    fireEvent.click(screen.getByTestId("filter-trigger"));
    fireEvent.click(await screen.findByTestId("filter-manage-labels"));
    const input = await screen.findByTestId("label-new-name");
    fireEvent.change(input, { target: { value: name } });
    return input;
  };
  const refreshButton = () =>
    within(screen.getByTestId("label-manager-error")).getByRole("button", {
      name: /refresh/i,
    });

  it("超时不自动重读：一行提示 + 「刷新看看」，不露英文原文，输入保留", async () => {
    const input = await openLabels("infra");
    const reads = () =>
      mockedApi.mock.calls.filter(
        ([p, i]) =>
          String(p).startsWith("/v1/workspace/issues") &&
          !(i as RequestInit)?.method,
      ).length;
    const before = reads();
    fireEvent.click(screen.getByTestId("label-create"));
    const error = await screen.findByTestId("label-manager-error");
    expect(error.textContent).not.toMatch(/timed out after|\/v1\//i);
    expect(refreshButton()).toBeTruthy();
    expect(input).toHaveProperty("value", "infra");
    expect(reads()).toBe(before);
  });

  it("刷新看看：服务端其实建好了（提交前没见过 + 同名）就当作建成：输入清空", async () => {
    const input = await openLabels("infra");
    fireEvent.click(screen.getByTestId("label-create"));
    await screen.findByTestId("label-manager-error");
    serverLabels = [
      ...serverLabels,
      { sync_id: "lab-new", name: "infra", tone: "gray", usage_count: 0 },
    ];
    fireEvent.click(refreshButton());
    await waitFor(() => expect(input).toHaveProperty("value", ""));
    expect(screen.queryByTestId("label-manager-error")).toBeNull();
    expect(labelPosts()).toHaveLength(1);
  });

  it("刷新看看：没找到，说一句，输入保留、可以再提交", async () => {
    await openLabels("infra");
    fireEvent.click(screen.getByTestId("label-create"));
    await screen.findByTestId("label-manager-error");
    fireEvent.click(refreshButton());
    await waitFor(() =>
      expect(screen.getByTestId("label-manager-error").textContent).toMatch(
        /wasn't found|submit it again|not found/i,
      ),
    );
    expect(screen.getByTestId("label-new-name")).toHaveProperty(
      "value",
      "infra",
    );
    fireEvent.click(screen.getByTestId("label-create"));
    await waitFor(() => expect(labelPosts()).toHaveLength(2));
  });

  it("POST 不等任何读：基线用内存里的名单，读被挂住时 POST 也已发出", async () => {
    await renderBoard(true);
    // 手机上筛选收在页头的搜索键里。
    fireEvent.click(
      await screen.findByRole("button", { name: "Search tasks…" }),
    );
    fireEvent.pointerDown(screen.getByTestId("filter-trigger"), {
      button: 0,
      ctrlKey: false,
    });
    fireEvent.click(screen.getByTestId("filter-trigger"));
    fireEvent.click(await screen.findByTestId("filter-manage-labels"));
    fireEvent.change(await screen.findByTestId("label-new-name"), {
      target: { value: "infra" },
    });
    gate = new Promise(() => {});
    fireEvent.click(screen.getByTestId("label-create"));
    await waitFor(() => expect(labelPosts()).toHaveLength(1));
  });
});

describe("编辑任务超时（F5、G2）", () => {
  it("保存超时不露英文原文", async () => {
    await renderBoard(true);
    fireEvent.click(await screen.findByText("Old one"));
    fireEvent.change(await screen.findByTestId("task-title"), {
      target: { value: "Old one edited" },
    });
    fireEvent.click(screen.getByTestId("task-form-submit"));
    const error = await screen.findByTestId("task-form-error");
    expect(error.textContent).not.toMatch(/timed out|\/v1\//);
    expect(error.textContent).toBeTruthy();
  });
});

describe("标签写失败的说法（G2）", () => {
  it("新建标签遇到 502 门户页：说服务暂时不可用（502），不露 non-JSON 原文", async () => {
    await renderBoard(true);
    const base = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (init?.method === "POST")
        throw new ApiUnavailableError(path, 502, "<html>");
      return base(path, init);
    });
    // 手机上筛选收在页头的搜索键里。
    fireEvent.click(
      await screen.findByRole("button", { name: "Search tasks…" }),
    );
    fireEvent.pointerDown(screen.getByTestId("filter-trigger"), {
      button: 0,
      ctrlKey: false,
    });
    fireEvent.click(screen.getByTestId("filter-trigger"));
    fireEvent.click(await screen.findByTestId("filter-manage-labels"));
    fireEvent.change(await screen.findByTestId("label-new-name"), {
      target: { value: "ops" },
    });
    fireEvent.click(screen.getByTestId("label-create"));
    const error = await screen.findByTestId("label-manager-error");
    expect(error.textContent).toContain("502");
    expect(error.textContent).not.toMatch(/non-JSON|\/v1\//);
  });
});

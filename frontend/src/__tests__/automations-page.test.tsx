/**
 * 网页控制台 `/automations`（规格 2026-12-10-automation「界面」「网页端差异」）。
 *
 * 这一页**没有自己的呈现件**：壳、左栏、头部、运行记录页签与设置编辑器都是
 * `@agentre-hub/agentre-ui` 的自动化一族，两端渲染同一份。所以这里钉的是宿主那一半：
 * 七条 HTTP 端点、指针语义（只发改过的键）、拒绝码落到字段、Webhook 的地址与签名
 * 密钥、运行记录与会话打开，以及网页端那三处功能差别。
 */
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { formatAutomationClock, ThemeProvider } from "@agentre-hub/agentre-ui";

import App from "@/App";
import i18n from "@/i18n";
import { backDismissLayerOf } from "@/hooks/use-back-dismiss";
import * as accountChannel from "@/lib/accountChannel";
import { ApiError, api } from "@/lib/api";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return {
    ...actual,
    startAccountChannel: vi.fn(() => ({ stop: () => {} })),
  };
});

const mockedApi = vi.mocked(api);
const mockedStartChannel = vi.mocked(accountChannel.startAccountChannel);

/** 把一条账号通道信号送进这个标签页共用的那条通道。 */
function deliver(signalType: string): void {
  const call = mockedStartChannel.mock.calls.at(-1);
  expect(call).toBeDefined();
  act(() => call![0].onRefresh(signalType));
}

const me = {
  user_id: 1,
  email: "dev@agentre.dev",
  display_name: "Dev",
  avatar_url: "",
  github_login: "dev",
  csrf_token: "t",
};

/** GET /v1/devices：两台桌面端 + 一台 agentred（后者不能做执行设备）。 */
const devices = [
  {
    id: 1,
    name: "mac-mini",
    display_name: "",
    kind: "desktop",
    platform: "darwin",
    version: "1.0.0",
    fingerprint: "fp-mac",
    last_seen_at: 0,
    status: 1,
    online: true,
    is_this_device: false,
    protocol_mismatch: false,
    daemon_commit: "",
    daemon_build_known: false,
  },
  {
    id: 2,
    name: "nuc",
    display_name: "",
    kind: "desktop",
    platform: "linux",
    version: "1.0.0",
    fingerprint: "fp-nuc",
    last_seen_at: 0,
    status: 1,
    online: false,
    is_this_device: false,
    protocol_mismatch: false,
    daemon_commit: "",
    daemon_build_known: false,
  },
  {
    id: 3,
    name: "builder",
    display_name: "",
    kind: "agentred",
    platform: "linux",
    version: "1.0.0",
    fingerprint: "fp-builder",
    last_seen_at: 0,
    status: 1,
    online: true,
    is_this_device: false,
    protocol_mismatch: false,
    daemon_commit: "",
    daemon_build_known: false,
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

const projects = [
  { sync_id: "proj-web", name: "Web", color: "agent-1", sort_order: 0 },
];

const profiles = [
  {
    sync_id: "profile-1",
    name: "Claude Code",
    type: "claudecode",
    provider_key: "anthropic",
    model_key: "claude-x",
    reasoning_effort: "",
    config: { defaultPermissionMode: "default" },
  },
];

function automation(over: Record<string, unknown> = {}) {
  return {
    sync_id: "auto-1",
    name: "review",
    enabled: true,
    execution_device_fingerprint: "fp-mac",
    schedule_enabled: true,
    schedule_cron: "0 9 * * 1-5",
    schedule_timezone: "Asia/Shanghai",
    webhook_enabled: true,
    source_enabled: true,
    source_interpreter: "bash",
    source_interpreter_path: "",
    source_script: "echo hi",
    source_env: [
      { key: "BRANCH", value: "main", secret: false },
      { key: "TOKEN", secret: true },
    ],
    project_sync_id: "proj-web",
    agent_sync_id: "agent-alice",
    session_device_fingerprint: "",
    llm_provider_key: "anthropic",
    llm_model_key: "claude-x",
    permission_mode: "",
    prompt: "review {{items}}",
    ...over,
  };
}

function run(over: Record<string, unknown> = {}) {
  return {
    run_uid: "run-1",
    revision: 2,
    automation_sync_id: "auto-1",
    status: "completed",
    trigger: "webhook",
    fired_at: 1_700_000_000_000,
    started_at: 1_700_000_001_000,
    finished_at: 1_700_000_008_000,
    duration_ms: 7_000,
    item_count: 1,
    items: [{ title: "PR #41", dedupe_key: "gh-41" }],
    prompt: "review these",
    reason: "",
    conversation_id: "conv-1",
    session_title: "review · 12-14",
    session_device_fingerprint: "fp-nuc",
    session_device_name: "nuc",
    ...over,
  };
}

/** 有修改时详情头部与编辑器底部各有一枚「保存」，点哪一枚都一样。 */
function clickSave(): void {
  fireEvent.click(screen.getAllByRole("button", { name: "Save" })[0]!);
}

interface MockOptions {
  automations?: unknown[];
  runs?: unknown[];
  lastRuns?: unknown[];
  runResult?: unknown;
  webhook?: unknown;
  /** 写端点抛出的失败（按路径）。 */
  failWrites?: Record<string, unknown>;
  /** 读端点抛出的失败（按路径前缀）。 */
  failReads?: Record<string, unknown>;
  detail?: Record<string, unknown>;
  runsDelayMs?: number;
  devices?: unknown[];
}

function mockApi(options: MockOptions = {}) {
  const state = {
    automations: options.automations ?? [automation()],
    runs: options.runs ?? [run()],
    lastRuns: options.lastRuns ?? [],
    devices: options.devices ?? devices,
  };
  mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
    const method = (init?.method ?? "GET").toUpperCase();
    for (const [prefix, failure] of Object.entries(options.failReads ?? {})) {
      if (method === "GET" && path.startsWith(prefix)) throw failure;
    }
    if (method === "POST") {
      const failure = options.failWrites?.[path];
      if (failure) throw failure;
      if (path === "/v1/automations/run") {
        return (
          options.runResult ?? {
            event_id: "evt-1",
            device: { fingerprint: "fp-mac", name: "mac-mini", online: true },
          }
        );
      }
      if (path === "/v1/automations/webhook") {
        return (
          options.webhook ?? {
            url: "https://app.example/v1/automations/hook/tok123",
            has_secret: false,
          }
        );
      }
      if (
        path === "/v1/automations/webhook/rotate" ||
        path === "/v1/automations/webhook/secret"
      ) {
        return (
          options.webhook ?? {
            url: "https://app.example/v1/automations/hook/tok456",
            has_secret: true,
          }
        );
      }
      if (path === "/v1/workspace/automations") {
        return { sync_id: "auto-new", version: 1 };
      }
      return { sync_id: "auto-1", version: 2 };
    }
    if (path.startsWith("/v1/workspace/automations/detail")) {
      const syncId = new URLSearchParams(path.split("?")[1]).get("sync_id");
      return {
        automation:
          options.detail?.[syncId ?? ""] ??
          state.automations.find(
            (item) => (item as { sync_id: string }).sync_id === syncId,
          ) ??
          automation(),
      };
    }
    if (path === "/v1/workspace/automations") {
      return { automations: state.automations };
    }
    if (path.startsWith("/v1/automations/runs?")) {
      if (options.runsDelayMs) {
        await new Promise((resolve) =>
          setTimeout(resolve, options.runsDelayMs),
        );
      }
      const syncId = new URLSearchParams(path.split("?")[1]).get(
        "automation_sync_id",
      );
      return {
        runs: state.runs.filter(
          (item) =>
            (item as { automation_sync_id: string }).automation_sync_id ===
            syncId,
        ),
      };
    }
    if (path === "/v1/automations/last-runs") {
      return { runs: state.lastRuns };
    }
    if (path === "/v1/workspace/projects") return { projects };
    if (path === "/v1/workspace/agents") return { agents };
    if (path.startsWith("/v1/workspace/dispatch-target?")) {
      return {
        agent_sync_id: "agent-alice",
        found: true,
        chosen_by: "account_order",
        engine: null,
        devices: [],
        chosen: null,
        projects: [],
      };
    }
    if (path === "/v1/agent-sessions/attention-count")
      return { needs_attention: 0, unread: 0 };
    if (path.startsWith("/v1/workspace/issues"))
      return {
        issues: [],
        labels: [],
        stage_counts: {},
        stage_totals: {},
        project_counts: [],
      };
    if (path === "/v1/engine/providers") return { providers: [] };
    if (path === "/v1/engine/profiles") return { profiles };
    if (path === "/v1/devices") return { devices: state.devices };
    if (path === "/v1/auth/me") return me;
    // 只钉住本页与它导航到的页面要的那几条；其余 GET 一律空应答（导航到 /chat 之后
    // 对话页自己会拉一串会话端点，本文件不关心它们的内容）。
    if (method === "GET") return {};
    throw new Error(`unexpected request: ${method} ${path}`);
  });
  return state;
}

/** 某个写端点的请求体。 */
function lastWrite(path: string): Record<string, unknown> {
  const writes = writeCalls(path);
  const body = writes.at(-1);
  if (!body) throw new Error(`没有写请求打到 ${path}`);
  return body;
}

function writeCalls(path: string): Record<string, unknown>[] {
  return mockedApi.mock.calls
    .filter(([p, init]) => p === path && (init?.method ?? "GET") === "POST")
    .map(([, init]) => JSON.parse(String((init as RequestInit).body)));
}

async function renderPage() {
  window.history.replaceState({}, "", "/automations");
  const view = render(<App />, { wrapper: ThemeProvider });
  await screen.findByTestId("automations-page");
  return view;
}

/** 编辑器里那个「名称」输入框。 */
async function nameInput(): Promise<HTMLInputElement> {
  return (await screen.findByLabelText("Name")) as HTMLInputElement;
}

/** 编辑器里那个「提示词」文本框。 */
async function promptInput(): Promise<HTMLTextAreaElement> {
  return (await screen.findByLabelText("Prompt")) as HTMLTextAreaElement;
}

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

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mockedApi.mockReset();
  mockedStartChannel.mockClear();
  window.history.replaceState({}, "", "/");
});

afterEach(() => {
  toast.dismiss();
  vi.useRealTimers();
  window.matchMedia = originalMatchMedia;
  window.history.replaceState({}, "", "/");
});

describe("列表与详情", () => {
  it("用共享的自动化页画出账号里的自动化与设置编辑器", async () => {
    mockApi();
    await renderPage();

    // 左栏一行 + 头部标题都来自共享包。
    expect((await screen.findAllByText("review")).length).toBeGreaterThan(0);
    expect(await nameInput()).toHaveProperty("value", "review");
    expect(await promptInput()).toHaveProperty("value", "review {{items}}");
    // 账号里的桌面端出现在执行设备下拉里（agentred 不在）。
    expect(await screen.findByLabelText("Execution device")).toBeTruthy();
  });

  it("「下次」按 cron 与时区算出来：头部说已保存的，编辑器跟着草稿变，到点后换成再下一次", async () => {
    // 2026-12-22 周二 08:59（上海）；这条是工作日 9:00。
    vi.useFakeTimers({
      now: Date.parse("2026-12-22T00:59:00Z"),
      shouldAdvanceTime: true,
    });
    const clock = (iso: string) =>
      `Next ${formatAutomationClock(Date.parse(iso))}`;
    mockApi();
    await renderPage();
    await nameInput();
    // 头部与编辑器副标题各一处。
    expect(screen.getAllByText(clock("2026-12-22T01:00:00Z"))).toHaveLength(2);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(2 * 60_000);
    });
    expect(screen.getAllByText(clock("2026-12-23T01:00:00Z"))).toHaveLength(2);

    fireEvent.change(screen.getByLabelText("Cron expression"), {
      target: { value: "0 9 1 1 *" },
    });
    expect(screen.getByText(clock("2027-01-01T01:00:00Z"))).toBeTruthy();
  });

  it("没有自动化时是空态与新建入口", async () => {
    mockApi({ automations: [] });
    await renderPage();
    expect(
      (await screen.findAllByText("No automations yet")).length,
    ).toBeGreaterThan(0);
    expect(screen.getByTestId("automation-create")).toBeTruthy();
  });

  it("读取失败时说得出原因并带重试", async () => {
    mockApi();
    const ok = mockedApi.getMockImplementation()!;
    let fail = true;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (fail && path === "/v1/workspace/automations") {
        throw new Error("rpc boom-go-text");
      }
      return ok(path, init);
    });
    await renderPage();

    const notice = await screen.findByText("Failed to load automations");
    expect(notice).toBeTruthy();
    // 认不出原因时原文只在默认折叠的「详情」里，也不把标题换个说法再说一遍。
    expect(screen.getByText(/boom-go-text/).closest("details")?.open).toBe(
      false,
    );
    expect(screen.queryByText(/didn't load/)).toBeNull();
    fail = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await nameInput()).toHaveProperty("value", "review");
  });
});

describe("首屏加载与后台刷新交叠", () => {
  it.each(["refresh-first", "initial-first"] as const)(
    "首屏列表在途时来账号信号（%s）：两笔都回来后离开加载态，最新一期胜出，并补齐运行状态与执行设备",
    async (order) => {
      mockApi({
        lastRuns: [
          {
            automation_sync_id: "auto-1",
            status: "completed",
            fired_at: 1_700_000_000_000,
          },
        ],
      });
      const ok = mockedApi.getMockImplementation()!;
      const pendingLists: Array<{
        resolve: (value: unknown) => void;
        payload: unknown;
      }> = [];
      let listCount = 0;
      mockedApi.mockImplementation((path: string, init?: RequestInit) => {
        if (
          path === "/v1/workspace/automations" &&
          (init?.method ?? "GET") === "GET"
        ) {
          listCount += 1;
          const first = listCount === 1;
          return new Promise((resolve) => {
            pendingLists.push({
              resolve,
              payload: {
                automations: [
                  automation({
                    sync_id: "auto-1",
                    name: first ? "stale review" : "fresh review",
                  }),
                  automation({ sync_id: "auto-2", name: "digest" }),
                ],
              },
            });
          });
        }
        return ok(path, init);
      });

      window.history.replaceState({}, "", "/automations");
      render(<App />, { wrapper: ThemeProvider });
      await screen.findByTestId("automations-page");
      expect(await screen.findByText("Loading automations...")).toBeTruthy();
      await waitFor(() => expect(pendingLists).toHaveLength(1));

      // 首屏列表还没回来，账号通道先说工作区变了：后台刷新接踵发出。
      deliver(accountChannel.AccountChannelSyncVersion);
      await waitFor(() => expect(pendingLists).toHaveLength(2));

      const [initial, refresh] = pendingLists;
      const settleOrder =
        order === "refresh-first" ? [refresh, initial] : [initial, refresh];
      for (const request of settleOrder) {
        await act(async () => {
          request.resolve(request.payload);
          await Promise.resolve();
        });
      }

      expect(screen.queryByText("Loading automations...")).toBeNull();
      expect(
        (await screen.findAllByText("fresh review")).length,
      ).toBeGreaterThan(0);
      expect(screen.queryByText("stale review")).toBeNull();
      expect(await nameInput()).toHaveProperty("value", "fresh review");
      expect(await screen.findByText(/Last .* · Completed/)).toBeTruthy();
      expect(await screen.findByText("Runs on mac-mini")).toBeTruthy();
    },
  );
});

describe("保存：指针语义与拒绝码", () => {
  it("只改提示词时，请求体里只有 prompt 一个键", async () => {
    mockApi();
    await renderPage();
    const prompt = await promptInput();
    fireEvent.change(prompt, { target: { value: "new prompt" } });
    clickSave();

    await waitFor(() =>
      expect(writeCalls("/v1/workspace/automations/update")).toHaveLength(1),
    );
    const body = lastWrite("/v1/workspace/automations/update");
    expect(Object.keys(body).sort()).toEqual(["prompt", "sync_id"]);
    expect(body.prompt).toBe("new prompt");
  });

  it("拒绝码落到对应字段，带服务端那句话", async () => {
    mockApi({
      failWrites: {
        "/v1/workspace/automations/update": new ApiError(
          31705,
          "名称已被占用",
          422,
        ),
      },
    });
    await renderPage();
    const prompt = await promptInput();
    fireEvent.change(prompt, { target: { value: "changed" } });
    clickSave();

    // 31705 = 名称重复：那句话落在名称字段下面。
    const input = await nameInput();
    await waitFor(() =>
      expect(input.getAttribute("aria-invalid")).toBe("true"),
    );
    expect(screen.getByText("名称已被占用")).toBeTruthy();
  });

  it("认不出的失败落到页面级提示，不吞掉", async () => {
    mockApi({
      failWrites: {
        "/v1/workspace/automations/update": new ApiError(30000, "boom", 500),
      },
    });
    await renderPage();
    fireEvent.change(await promptInput(), { target: { value: "changed" } });
    clickSave();
    expect(await screen.findByText("boom")).toBeTruthy();
  });

  it("新建：定义全量发出，落库后换成新条目", async () => {
    mockApi({
      automations: [],
      detail: {
        "auto-new": automation({ sync_id: "auto-new", name: "fresh" }),
      },
    });
    await renderPage();
    fireEvent.click(await screen.findByTestId("automation-create"));

    fireEvent.change(await nameInput(), { target: { value: "fresh" } });
    fireEvent.change(await promptInput(), { target: { value: "hello" } });
    clickSave();

    await waitFor(() =>
      expect(writeCalls("/v1/workspace/automations")).toHaveLength(1),
    );
    const body = lastWrite("/v1/workspace/automations");
    expect(body.name).toBe("fresh");
    expect(body.prompt).toBe("hello");
    expect(body.agent_sync_id).toBe("agent-alice");
    expect(body.source_enabled).toBe(false);
    // 网页端新建出来的自动化是**启用**的（与桌面端一致；服务端缺省是停用）。
    expect(body.enabled).toBe(true);
    // 落库之后详情区读的是刚建的那一条。
    await waitFor(async () =>
      expect(await nameInput()).toHaveProperty("value", "fresh"),
    );
  });
});

describe("立即运行（经收件箱）", () => {
  it("执行设备在线：提示「已发送给 <设备名>」", async () => {
    mockApi();
    await renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Run now" }));

    await waitFor(() =>
      expect(screen.getByText("Sent to mac-mini.")).toBeTruthy(),
    );
    expect(lastWrite("/v1/automations/run")).toEqual({
      automation_sync_id: "auto-1",
    });
  });

  it("执行设备离线：提示上线后 24 小时内执行", async () => {
    mockApi({
      runResult: {
        event_id: "evt-2",
        device: { fingerprint: "fp-nuc", name: "nuc", online: false },
      },
    });
    await renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Run now" }));

    await waitFor(() =>
      expect(
        screen.getByText(
          "The device is offline; it runs within 24 hours of coming back online.",
        ),
      ).toBeTruthy(),
    );
  });

  it("收件箱排满（429）时说一句可读的话", async () => {
    mockApi({
      failWrites: {
        "/v1/automations/run": new ApiError(31700, "inbox full", 429),
      },
    });
    await renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Run now" }));

    await waitFor(() =>
      expect(
        screen.getByText("This automation's queue is full. Try again later."),
      ).toBeTruthy(),
    );
  });
});

describe("网页端差异", () => {
  it("试运行不可用并说明只能在执行设备上", async () => {
    mockApi();
    await renderPage();
    const dryRun = await screen.findByRole("button", { name: "Dry run" });
    expect(dryRun.hasAttribute("disabled")).toBe(true);
    expect(dryRun.getAttribute("title")).toBe(
      "A dry run only works on the execution device.",
    );
    expect(
      screen.getByText("A dry run only works on the execution device."),
    ).toBeTruthy();
  });

  it("密钥环境变量只显示键与「密钥」开关，没有值输入框", async () => {
    mockApi();
    await renderPage();
    // 密钥行：值一格写「只存在执行设备上」，改不了。
    expect(await screen.findByText("Stored only on mac-mini")).toBeTruthy();
    const valueInputs = screen.queryAllByLabelText("Value");
    // 只有非密钥那一行有值输入框。
    expect(valueInputs).toHaveLength(1);
    expect((valueInputs[0] as HTMLInputElement).value).toBe("main");
  });

  it("Webhook 已保存开启：显示地址与签名密钥状态", async () => {
    mockApi();
    await renderPage();
    expect(
      await screen.findByText("https://app.example/v1/automations/hook/tok123"),
    ).toBeTruthy();
    expect(lastWrite("/v1/automations/webhook")).toEqual({
      automation_sync_id: "auto-1",
    });
  });

  it("草稿里刚打开 Webhook 时提示先保存，不去取地址", async () => {
    mockApi({ automations: [automation({ webhook_enabled: false })] });
    await renderPage();
    fireEvent.click(await screen.findByRole("switch", { name: "Webhook" }));

    expect(
      await screen.findByText("Webhook URL will appear after saving"),
    ).toBeTruthy();
    expect(writeCalls("/v1/automations/webhook")).toHaveLength(0);
  });

  it("重新生成地址：二次确认后换掉显示的那一条", async () => {
    mockApi();
    await renderPage();
    await screen.findByText("https://app.example/v1/automations/hook/tok123");

    fireEvent.click(screen.getByRole("button", { name: "Regenerate" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Regenerate" }));

    await waitFor(() =>
      expect(lastWrite("/v1/automations/webhook/rotate")).toEqual({
        automation_sync_id: "auto-1",
      }),
    );
    expect(
      await screen.findByText("https://app.example/v1/automations/hook/tok456"),
    ).toBeTruthy();
  });

  it("设置签名密钥：只发密钥本身，不回显", async () => {
    mockApi();
    await renderPage();
    await screen.findByText("https://app.example/v1/automations/hook/tok123");

    fireEvent.click(screen.getByRole("button", { name: "Set signing secret" }));
    fireEvent.change(screen.getByLabelText("Signing secret"), {
      target: { value: "s3cret" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Save secret" }));

    await waitFor(() =>
      expect(lastWrite("/v1/automations/webhook/secret")).toEqual({
        automation_sync_id: "auto-1",
        secret: "s3cret",
      }),
    );
    // 保存之后输入框收起，页面上不再有那串密钥。
    await waitFor(() =>
      expect(screen.queryByLabelText("Signing secret")).toBeNull(),
    );
    expect(document.body.textContent).not.toContain("s3cret");
  });

  it("这个部署发不出地址（503）时给一句可读的话", async () => {
    mockApi({
      failWrites: {
        "/v1/automations/webhook": new ApiError(
          31701,
          "webhook unavailable",
          503,
        ),
      },
    });
    await renderPage();
    expect(
      await screen.findByText(
        "This deployment can't issue webhook addresses yet.",
      ),
    ).toBeTruthy();
  });
});

describe("运行记录", () => {
  it("列出记录、能打开会话（/chat/<对话标识>）", async () => {
    mockApi();
    await renderPage();
    fireEvent.click(await screen.findByRole("tab", { name: /Runs/ }));

    expect(await screen.findByText("PR #41")).toBeTruthy();
    const open = await screen.findByRole("button", { name: /Open session/ });
    expect(open.hasAttribute("disabled")).toBe(false);
    fireEvent.click(open);
    // 与侧栏打开会话同一条地址；设备离线 / 已移除由对话页自己说。
    await waitFor(() => expect(window.location.pathname).toBe("/chat/conv-1"));
  });

  it("没有可打开的会话时不画打开按钮", async () => {
    mockApi({
      runs: [
        run({ conversation_id: "", session_title: "", status: "skipped" }),
      ],
    });
    await renderPage();
    fireEvent.click(await screen.findByRole("tab", { name: /Runs/ }));
    expect((await screen.findAllByText("Skipped")).length).toBeGreaterThan(0);
    expect(screen.queryByRole("button", { name: /Open session/ })).toBeNull();
  });

  it("切换自动化时丢掉上一条的迟到运行记录", async () => {
    mockApi({
      automations: [
        automation({ sync_id: "auto-1", name: "review" }),
        automation({ sync_id: "auto-2", name: "digest" }),
      ],
      runsDelayMs: 40,
    });
    await renderPage();
    fireEvent.click(await screen.findByRole("tab", { name: /Runs/ }));

    // 第一条那次还在路上就切走：它回来时不许写到第二条的运行记录页签上。
    fireEvent.click(await screen.findByText("digest"));
    await waitFor(() =>
      expect(
        mockedApi.mock.calls.some(([path]) =>
          String(path).includes("automation_sync_id=auto-2"),
        ),
      ).toBe(true),
    );
    // 等 auto-1 的迟到响应落地。
    await new Promise((resolve) => setTimeout(resolve, 80));
    expect(screen.queryByText("PR #41")).toBeNull();
    expect(await screen.findByText("No runs yet")).toBeTruthy();
  });
});

describe("未保存的修改", () => {
  it("切另一条时先问；确认后才换草稿", async () => {
    mockApi({
      automations: [
        automation({ sync_id: "auto-1", name: "review" }),
        automation({ sync_id: "auto-2", name: "digest" }),
      ],
    });
    await renderPage();
    fireEvent.change(await promptInput(), { target: { value: "edited" } });

    fireEvent.click(await screen.findByText("digest"));
    expect(
      await screen.findByText('Discard changes to "review"?'),
    ).toBeTruthy();
    // 还在原草稿上。
    expect((await promptInput()).value).toBe("edited");

    fireEvent.click(screen.getByRole("button", { name: "Discard" }));
    await waitFor(async () =>
      expect(await nameInput()).toHaveProperty("value", "digest"),
    );
  });

  it("点别的导航项离开这一页时先问；确认后才走", async () => {
    mockApi();
    await renderPage();
    fireEvent.change(await promptInput(), { target: { value: "edited" } });

    // 侧栏的「看板」链接：脏态下捕获阶段被挡下，弹放弃确认。
    fireEvent.click(screen.getByRole("link", { name: "Board" }));
    expect(
      await screen.findByText('Discard changes to "review"?'),
    ).toBeTruthy();
    expect(window.location.pathname).toBe("/automations");

    fireEvent.click(screen.getByRole("button", { name: "Discard" }));
    await waitFor(() => expect(window.location.pathname).toBe("/issues"));
  });

  it("后台刷新不覆盖未保存的编辑", async () => {
    const state = mockApi();
    await renderPage();
    fireEvent.change(await promptInput(), { target: { value: "edited" } });

    // 账号通道说工作区变了：列表重读，但草稿里那句用户刚写的不许被盖回去。
    state.automations = [automation({ prompt: "from another device" })];
    deliver(accountChannel.AccountChannelSyncVersion);

    await waitFor(() =>
      expect(
        mockedApi.mock.calls.filter(
          ([path]) => path === "/v1/workspace/automations",
        ).length,
      ).toBeGreaterThan(1),
    );
    expect((await promptInput()).value).toBe("edited");
  });

  it("别处删掉正在编辑的那条：告知用户并切走", async () => {
    const state = mockApi({
      automations: [
        automation({ sync_id: "auto-1", name: "review" }),
        automation({ sync_id: "auto-2", name: "digest" }),
      ],
    });
    await renderPage();
    fireEvent.change(await promptInput(), { target: { value: "edited" } });

    state.automations = [automation({ sync_id: "auto-2", name: "digest" })];
    deliver(accountChannel.AccountChannelSyncVersion);

    expect(
      await screen.findByText(
        '"review" was deleted elsewhere, so your edits were dropped.',
      ),
    ).toBeTruthy();
    await waitFor(async () =>
      expect(await nameInput()).toHaveProperty("value", "digest"),
    );
  });
});

describe("启停与删除", () => {
  it("删除正在编辑的那条：清掉草稿并落到下一条", async () => {
    const state = mockApi({
      automations: [
        automation({ sync_id: "auto-1", name: "review" }),
        automation({ sync_id: "auto-2", name: "digest" }),
      ],
    });
    await renderPage();

    // 头部「更多操作」→ 删除 → 二次确认。
    // Radix 的菜单在 pointerdown 上打开；打开后其余界面进了 aria-hidden。
    fireEvent.pointerDown(
      await screen.findByRole("button", { name: "More actions" }),
      { button: 0, ctrlKey: false },
    );
    fireEvent.click(await screen.findByRole("menuitem", { name: /Delete/ }));

    const dialog = await screen.findByRole("dialog");
    state.automations = [automation({ sync_id: "auto-2", name: "digest" })];
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));

    await waitFor(() =>
      expect(writeCalls("/v1/workspace/automations/delete")).toEqual([
        { sync_id: "auto-1" },
      ]),
    );
    await waitFor(async () =>
      expect(await nameInput()).toHaveProperty("value", "digest"),
    );
  });

  it("停用：写 toggle 并重读列表", async () => {
    const state = mockApi();
    await renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Disable" }));

    await waitFor(() =>
      expect(lastWrite("/v1/workspace/automations/toggle")).toEqual({
        sync_id: "auto-1",
        enabled: false,
      }),
    );
    expect(state.automations).toHaveLength(1);
  });
});

describe("执行设备与窄屏", () => {
  it("执行设备下拉只列账号里的桌面端，带在线态", async () => {
    mockApi();
    await renderPage();
    fireEvent.click(await screen.findByLabelText("Execution device"));

    const options = await screen.findAllByRole("option");
    const labels = options.map((option) => option.textContent);
    expect(labels.some((label) => label?.includes("mac-mini"))).toBe(true);
    expect(labels.some((label) => label?.includes("nuc"))).toBe(true);
    // agentred 不能做执行设备。
    expect(labels.some((label) => label?.includes("builder"))).toBe(false);
  });

  it("窄屏：先给列表，点一行进详情，返回键回列表", async () => {
    mockMobileViewport();
    mockApi();
    await renderPage();

    const view = await waitFor(() => {
      const element = document.querySelector("[data-mobile-view]");
      expect(element?.getAttribute("data-mobile-view")).toBe("list");
      return element as HTMLElement;
    });
    expect(view.className).toContain("[&_main]:hidden");
    expect(screen.getByTestId("automations-mobile-header")).toBeTruthy();
    const bar = () =>
      screen.queryByRole("navigation", { name: "Main navigation" });
    expect(bar()).toBeTruthy();

    fireEvent.click(await screen.findByText("review"));
    await waitFor(() => {
      expect(
        document
          .querySelector("[data-mobile-view]")
          ?.getAttribute("data-mobile-view"),
      ).toBe("detail");
    });
    expect(bar()).toBeNull();
    expect(screen.getByTestId("app-shell").className).not.toContain(
      "--phone-menu-clearance",
    );
    // 详情里有一枚返回键（回列表，而不是离开这一页）。
    expect(screen.getByLabelText("Back")).toBeTruthy();
    fireEvent.click(screen.getByLabelText("Back"));
    await waitFor(() =>
      expect(
        document
          .querySelector("[data-mobile-view]")
          ?.getAttribute("data-mobile-view"),
      ).toBe("list"),
    );
  });
});

describe("手机上的详情", () => {
  const view = () =>
    document
      .querySelector("[data-mobile-view]")
      ?.getAttribute("data-mobile-view");

  it("名字只在页头出现一次；左栏不再自带标题与「＋」", async () => {
    mockMobileViewport();
    mockApi();
    await renderPage();
    const header = await screen.findByTestId("automations-mobile-header");
    const aside = document.querySelector("aside")!;
    expect(within(aside).queryByRole("heading")).toBeNull();
    expect(
      within(aside).queryByRole("button", { name: "New automation" }),
    ).toBeNull();
    expect(
      within(header).getByRole("button", { name: "New automation" }),
    ).toBeTruthy();

    fireEvent.click(await screen.findByText("review"));
    await waitFor(() => expect(view()).toBe("detail"));
    expect(within(header).getByText("review")).toBeTruthy();
    expect(screen.queryAllByRole("heading", { name: "review" })).toHaveLength(
      0,
    );
  });

  it("有修改时详情顶上就能保存，不用滚到底", async () => {
    mockMobileViewport();
    mockApi();
    await renderPage();
    fireEvent.click(await screen.findByText("review"));
    fireEvent.change(await promptInput(), { target: { value: "edited" } });

    const saves = await screen.findAllByRole("button", { name: "Save" });
    fireEvent.click(saves[0]!);
    await waitFor(() =>
      expect(
        mockedApi.mock.calls.some(
          ([, init]) =>
            typeof init?.body === "string" && init.body.includes("edited"),
        ),
      ).toBe(true),
    );
  });

  it("开着一条运行记录时，返回先回到记录列表，再返回才回自动化列表", async () => {
    mockMobileViewport();
    mockApi();
    await renderPage();
    fireEvent.click(await screen.findByText("review"));
    fireEvent.click(await screen.findByRole("tab", { name: /Runs/ }));
    // 开着记录时窄屏把记录列表那一栏藏起来。
    const row = () => document.querySelector("[data-run-id]")!;
    const recordOpen = () =>
      row().parentElement!.className.includes("automation:hidden");
    await waitFor(() => expect(row()).toBeTruthy());
    fireEvent.click(row());
    await waitFor(() => expect(recordOpen()).toBe(true));

    fireEvent.click(screen.getByLabelText("Back"));
    await waitFor(() => expect(recordOpen()).toBe(false));
    expect(view()).toBe("detail");

    fireEvent.click(screen.getByLabelText("Back"));
    await waitFor(() => expect(view()).toBe("list"));
  });
});

describe("按运行状态轮询", () => {
  it("还有未收尾的运行记录时按周期重读", async () => {
    vi.useFakeTimers();
    mockApi({ runs: [run({ status: "running" })] });
    window.history.replaceState({}, "", "/automations");
    render(<App />, { wrapper: ThemeProvider });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(100);
    });
    const runsCalls = () =>
      mockedApi.mock.calls.filter(([path]) =>
        String(path).startsWith("/v1/automations/runs?"),
      ).length;
    const before = runsCalls();
    expect(before).toBeGreaterThan(0);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_100);
    });
    expect(runsCalls()).toBeGreaterThan(before);
  });

  it("记录都收尾了就不再轮询", async () => {
    vi.useFakeTimers();
    mockApi({ runs: [run({ status: "completed" })] });
    window.history.replaceState({}, "", "/automations");
    render(<App />, { wrapper: ThemeProvider });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(100);
    });
    const runsCalls = () =>
      mockedApi.mock.calls.filter(([path]) =>
        String(path).startsWith("/v1/automations/runs?"),
      ).length;
    const before = runsCalls();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(12_000);
    });
    expect(runsCalls()).toBe(before);
  });
});

describe("基线是草稿起步时的那一份快照", () => {
  it("后台刷新带来别人改的字段：保存只发我改的那个键，之后显示别人那一版", async () => {
    const state = mockApi();
    await renderPage();
    fireEvent.change(await promptInput(), { target: { value: "mine" } });

    // 别人把 cron 从 A 改成 B：列表与详情都换成了 B。
    state.automations = [automation({ schedule_cron: "0 10 * * *" })];
    deliver(accountChannel.AccountChannelSyncVersion);
    await waitFor(() =>
      expect(
        mockedApi.mock.calls.filter(
          ([path]) => path === "/v1/workspace/automations",
        ).length,
      ).toBeGreaterThan(1),
    );

    clickSave();
    await waitFor(() =>
      expect(writeCalls("/v1/workspace/automations/update")).toHaveLength(1),
    );
    // 只发我改过的 prompt：cron 不是我改的，不该被写回 A。
    expect(
      Object.keys(lastWrite("/v1/workspace/automations/update")).sort(),
    ).toEqual(["prompt", "sync_id"]);
    // 保存之后编辑器显示的是服务端那一版（cron B）。
    await waitFor(() =>
      expect(screen.getByLabelText("Cron expression")).toHaveProperty(
        "value",
        "0 10 * * *",
      ),
    );
  });
});

describe("窄屏：新建也在详情里", () => {
  it("点「＋」进编辑器；未改动时返回回到列表", async () => {
    mockMobileViewport();
    mockApi();
    await renderPage();

    const header = screen.getByTestId("automations-mobile-header");
    fireEvent.click(
      within(header).getByRole("button", { name: "New automation" }),
    );
    await waitFor(() =>
      expect(
        document
          .querySelector("[data-mobile-view]")
          ?.getAttribute("data-mobile-view"),
      ).toBe("detail"),
    );
    // 编辑器真的画出来了（不是「没有自动化」的空态）。
    expect(await nameInput()).toHaveProperty("value", "");

    fireEvent.click(screen.getByLabelText("Back"));
    await waitFor(() =>
      expect(
        document
          .querySelector("[data-mobile-view]")
          ?.getAttribute("data-mobile-view"),
      ).toBe("list"),
    );
  });

  it("新建草稿有改动时返回先问", async () => {
    mockMobileViewport();
    mockApi();
    await renderPage();

    fireEvent.click(
      within(screen.getByTestId("automations-mobile-header")).getByRole(
        "button",
        { name: "New automation" },
      ),
    );
    fireEvent.change(await nameInput(), { target: { value: "draft name" } });

    fireEvent.click(screen.getByLabelText("Back"));
    expect(
      await screen.findByText('Discard changes to "draft name"?'),
    ).toBeTruthy();
    // 还在草稿上。
    expect((await nameInput()).value).toBe("draft name");

    fireEvent.click(screen.getByRole("button", { name: "Discard" }));
    await waitFor(() =>
      expect(
        document
          .querySelector("[data-mobile-view]")
          ?.getAttribute("data-mobile-view"),
      ).toBe("list"),
    );
  });
});

describe("手机：有未保存修改时按系统返回", () => {
  const view = () =>
    document
      .querySelector("[data-mobile-view]")
      ?.getAttribute("data-mobile-view");
  // 收起确认框要先退掉它的记号、再给草稿补压一条，两步都是异步的；落定后才按得到返回。
  const settled = () =>
    waitFor(() =>
      expect(
        backDismissLayerOf(
          (window.history.state as { usr?: unknown } | null)?.usr,
        ),
      ).toBe(1),
    );
  const back = () => act(() => window.history.back());
  const TITLE = 'Discard changes to "draft name"?';

  async function openDirtyDraft() {
    mockMobileViewport();
    mockApi();
    window.history.replaceState({}, "", "/home/stats");
    window.history.pushState({}, "", "/automations");
    render(<App />, { wrapper: ThemeProvider });
    const header = await screen.findByTestId("automations-mobile-header");
    fireEvent.click(
      within(header).getByRole("button", { name: "New automation" }),
    );
    fireEvent.change(await nameInput(), { target: { value: "draft name" } });
  }

  it("选「继续编辑」之后再按一次仍然先问，修改不丢", async () => {
    await openDirtyDraft();
    for (let i = 0; i < 3; i += 1) {
      await settled();
      back();
      expect(await screen.findByText(TITLE)).toBeTruthy();
      fireEvent.click(screen.getByRole("button", { name: "Keep editing" }));
      await waitFor(() => expect(screen.queryByText(TITLE)).toBeNull());
      expect(window.location.pathname).toBe("/automations");
      expect((await nameInput()).value).toBe("draft name");
    }
  });

  it("确认框开着时再按返回只是收起它，草稿还在，之后仍然先问", async () => {
    await openDirtyDraft();
    back();
    await screen.findByText(TITLE);
    back();
    await waitFor(() => expect(screen.queryByText(TITLE)).toBeNull());
    expect(window.location.pathname).toBe("/automations");
    expect((await nameInput()).value).toBe("draft name");
    await settled();
    back();
    expect(await screen.findByText(TITLE)).toBeTruthy();
  });

  it("选「放弃」回到列表", async () => {
    await openDirtyDraft();
    back();
    await screen.findByText(TITLE);
    fireEvent.click(screen.getByRole("button", { name: "Discard" }));
    await waitFor(() => expect(view()).toBe("list"));
    expect(window.location.pathname).toBe("/automations");
  });

  it("从抽屉去别的页：确认放弃后真的到那一页", async () => {
    await openDirtyDraft();
    // 详情页头是返回键，抽屉开不了；页面里的站内链接走同一道拦截。
    const link = document.createElement("a");
    link.href = "/devices";
    document.body.append(link);
    fireEvent.click(link);
    await screen.findByText(TITLE);
    fireEvent.click(screen.getByRole("button", { name: "Discard" }));
    await waitFor(() => expect(window.location.pathname).toBe("/devices"));
    await act(() => new Promise((resolve) => setTimeout(resolve, 100)));
    expect(window.location.pathname).toBe("/devices");
    link.remove();
  });
});

describe("立即运行之后的守望", () => {
  const runsCalls = () =>
    mockedApi.mock.calls.filter(([path]) =>
      String(path).startsWith("/v1/automations/runs?"),
    ).length;
  const lastRunsCalls = () =>
    mockedApi.mock.calls.filter(
      ([path]) => path === "/v1/automations/last-runs",
    ).length;

  async function settle(): Promise<void> {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(100);
    });
  }

  it("发给在线的执行设备之后，按周期重读运行记录直到新的那一条出现", async () => {
    vi.useFakeTimers();
    const state = mockApi({ runs: [] });
    window.history.replaceState({}, "", "/automations");
    render(<App />, { wrapper: ThemeProvider });
    await settle();

    fireEvent.click(screen.getByRole("button", { name: "Run now" }));
    await settle();
    const afterRun = runsCalls();
    expect(afterRun).toBeGreaterThan(0);

    // 执行设备那边开始跑了：一条新的记录出现（触发时刻不早于这次请求）。
    state.runs = [run({ status: "completed", fired_at: Date.now() })];
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_100);
    });
    expect(runsCalls()).toBeGreaterThan(afterRun);
    expect(lastRunsCalls()).toBeGreaterThan(0);

    // 记录已经出现（而且收尾了）：守望停下，不在空转上花请求。
    const settled = runsCalls();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(12_000);
    });
    expect(runsCalls()).toBe(settled);
  });

  it("执行设备离线：不发出去守望", async () => {
    vi.useFakeTimers();
    mockApi({
      runs: [],
      runResult: {
        event_id: "evt-2",
        device: { fingerprint: "fp-nuc", name: "nuc", online: false },
      },
    });
    window.history.replaceState({}, "", "/automations");
    render(<App />, { wrapper: ThemeProvider });
    await settle();

    fireEvent.click(screen.getByRole("button", { name: "Run now" }));
    await settle();
    const afterRun = runsCalls();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(12_000);
    });
    expect(runsCalls()).toBe(afterRun);
  });

  it("两分钟还没等到就停", async () => {
    vi.useFakeTimers();
    mockApi({ runs: [] });
    window.history.replaceState({}, "", "/automations");
    render(<App />, { wrapper: ThemeProvider });
    await settle();

    fireEvent.click(screen.getByRole("button", { name: "Run now" }));
    await settle();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(125_000);
    });
    const stopped = runsCalls();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(12_000);
    });
    expect(runsCalls()).toBe(stopped);
  });

  it("切到别的自动化就停", async () => {
    vi.useFakeTimers();
    mockApi({
      runs: [],
      automations: [
        automation({ sync_id: "auto-1", name: "review" }),
        automation({ sync_id: "auto-2", name: "digest" }),
      ],
    });
    window.history.replaceState({}, "", "/automations");
    render(<App />, { wrapper: ThemeProvider });
    await settle();

    fireEvent.click(screen.getByRole("button", { name: "Run now" }));
    await settle();
    fireEvent.click(screen.getByText("digest"));
    await settle();
    const switched = runsCalls();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(12_000);
    });
    expect(runsCalls()).toBe(switched);
  });

  it("回到前台时静默重读运行记录与最近一次运行", async () => {
    mockApi();
    await renderPage();
    await nameInput();
    const beforeRuns = runsCalls();
    const beforeLast = lastRunsCalls();

    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      get: () => "visible",
    });
    try {
      act(() => {
        document.dispatchEvent(new Event("visibilitychange"));
      });
      await waitFor(() => expect(runsCalls()).toBeGreaterThan(beforeRuns));
      expect(lastRunsCalls()).toBeGreaterThan(beforeLast);
    } finally {
      delete (document as { visibilityState?: unknown }).visibilityState;
    }
  });
});

describe("写成功、读回失败", () => {
  it("不报成保存失败，退出新建态，还能直接运行刚建的那条", async () => {
    mockApi({ automations: [] });
    const ok = mockedApi.getMockImplementation()!;
    let fail = false;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (
        fail &&
        (init?.method ?? "GET") === "GET" &&
        path.startsWith("/v1/workspace/automations")
      ) {
        throw new Error("read back boom");
      }
      return ok(path, init);
    });
    await renderPage();
    fireEvent.click(await screen.findByTestId("automation-create"));
    fireEvent.change(await nameInput(), { target: { value: "fresh" } });
    fireEvent.change(await promptInput(), { target: { value: "hello" } });
    clickSave();
    // 写已经发出去了（POST 在点击里同步发出）：之后的所有读都失败。
    fail = true;

    await waitFor(() =>
      expect(writeCalls("/v1/workspace/automations")).toHaveLength(1),
    );
    // 写成功就是成功：草稿留着、不报字段错误。
    expect((await nameInput()).value).toBe("fresh");
    expect(screen.queryByText("read back boom")).toBeNull();
    expect(
      await screen.findByText("Saved, but the list could not be refreshed."),
    ).toBeTruthy();

    // 这一状态下「立即运行」跑的是刚建出来的那条。
    fireEvent.click(screen.getByRole("button", { name: "Run now" }));
    await waitFor(() =>
      expect(lastWrite("/v1/automations/run")).toEqual({
        automation_sync_id: "auto-new",
      }),
    );
  });
});

describe("执行设备清单读不到时", () => {
  it("保留上一次的清单，并说一句正在重试", async () => {
    mockApi();
    await renderPage();
    await screen.findByLabelText("Execution device");

    // 下一次读失败（设备上下线信号会触发它）。
    const ok = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/devices") throw new Error("devices boom");
      return ok(path, init);
    });
    deliver(accountChannel.AccountChannelDevicePresence);

    expect(
      await screen.findByText(
        "Couldn't load this account's desktops; retrying.",
      ),
    ).toBeTruthy();
    // 下拉没有因此变空：上一次那份还在。
    fireEvent.click(screen.getByLabelText("Execution device"));
    const options = await screen.findAllByRole("option");
    expect(
      options.some((option) => option.textContent?.includes("mac-mini")),
    ).toBe(true);
  });

  it("账号里真的没有桌面端：说清为什么选不了", async () => {
    mockApi({ devices: [] });
    await renderPage();
    expect(
      await screen.findByText(
        "This account has no desktop yet — an automation needs one as its execution device.",
      ),
    ).toBeTruthy();
  });
});

describe("并发与时序边界", () => {
  it("重新生成 Webhook 地址在途时切走再切回，迟到的旧写响应不能覆盖最新的地址", async () => {
    mockApi({
      automations: [
        automation({
          sync_id: "auto-1",
          name: "review",
          webhook_enabled: true,
        }),
        automation({
          sync_id: "auto-2",
          name: "digest",
          webhook_enabled: false,
        }),
      ],
    });
    const ok = mockedApi.getMockImplementation()!;
    let releaseStaleRotate: ((value: unknown) => void) | null = null;
    let openCount = 0;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/automations/webhook/rotate") {
        return new Promise((resolve) => {
          releaseStaleRotate = resolve;
        });
      }
      if (path === "/v1/automations/webhook") {
        openCount += 1;
        return {
          url:
            openCount === 1
              ? "https://app.example/v1/automations/hook/tok123"
              : "https://app.example/v1/automations/hook/tok789",
          has_secret: false,
        };
      }
      return ok(path, init);
    });
    await renderPage();
    await screen.findByText("https://app.example/v1/automations/hook/tok123");

    // 发起重新生成（挂起中）。
    fireEvent.click(screen.getByRole("button", { name: "Regenerate" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Regenerate" }));
    await waitFor(() => expect(releaseStaleRotate).not.toBeNull());

    // 切去另一条再切回来：新一轮拉取拿到最新地址 tok789。
    fireEvent.click(screen.getByText("digest"));
    fireEvent.click(screen.getByText("review"));
    expect(
      await screen.findByText("https://app.example/v1/automations/hook/tok789"),
    ).toBeTruthy();

    // 切走前那次旧的 rotate 迟到返回 tok456：必须丢掉，不能把 tok789 盖回 tok456。
    await act(async () => {
      releaseStaleRotate?.({
        url: "https://app.example/v1/automations/hook/tok456",
        has_secret: false,
      });
    });
    expect(
      screen.getByText("https://app.example/v1/automations/hook/tok789"),
    ).toBeTruthy();
    expect(
      screen.queryByText("https://app.example/v1/automations/hook/tok456"),
    ).toBeNull();
  });

  it("保存进行中时禁用立即运行，避免并发发出第二次新建请求", async () => {
    mockApi({ automations: [] });
    const ok = mockedApi.getMockImplementation()!;
    let releaseCreate: ((value: unknown) => void) | null = null;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/workspace/automations" && init?.method === "POST") {
        return new Promise((resolve) => {
          releaseCreate = resolve;
        });
      }
      return ok(path, init);
    });
    await renderPage();
    fireEvent.click(await screen.findByTestId("automation-create"));
    fireEvent.change(await nameInput(), { target: { value: "fresh" } });
    fireEvent.change(await promptInput(), { target: { value: "hello" } });

    clickSave();
    await waitFor(() => expect(releaseCreate).not.toBeNull());

    const runButton = screen.getByRole("button", {
      name: "Save & Run",
    }) as HTMLButtonElement;
    expect(runButton.disabled).toBe(true);
    fireEvent.click(runButton);
    expect(writeCalls("/v1/workspace/automations")).toHaveLength(1);

    await act(async () => {
      releaseCreate?.({ sync_id: "auto-new", version: 2 });
    });
  });

  it("立即运行在 HTTP 往返期间执行设备就已开跑时，守望仍能认出新记录并停止轮询", async () => {
    vi.useFakeTimers();
    const state = mockApi({ runs: [] });
    const ok = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/automations/run") {
        // 请求发出后 10ms 执行设备就收信开跑（fired_at 落在往返途中），响应在 50ms 才回到浏览器。
        const firedDuringRoundTrip = Date.now() + 10;
        await new Promise((resolve) => setTimeout(resolve, 50));
        state.runs = [
          run({
            run_uid: "run-fast",
            status: "completed",
            fired_at: firedDuringRoundTrip,
          }),
        ];
        return {
          event_id: "evt-fast",
          device: { fingerprint: "fp-mac", name: "mac-mini", online: true },
        };
      }
      return ok(path, init);
    });

    window.history.replaceState({}, "", "/automations");
    render(<App />, { wrapper: ThemeProvider });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(100);
    });

    fireEvent.click(screen.getByRole("button", { name: "Run now" }));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(100);
    });
    // 第一次轮询（5s）读到 run-fast（已收尾），应立刻停掉守望。
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_100);
    });
    const afterFirstPoll = mockedApi.mock.calls.filter(([p]) =>
      String(p).startsWith("/v1/automations/runs?"),
    ).length;

    await act(async () => {
      await vi.advanceTimersByTimeAsync(12_000);
    });
    expect(
      mockedApi.mock.calls.filter(([p]) =>
        String(p).startsWith("/v1/automations/runs?"),
      ).length,
    ).toBe(afterFirstPoll);
  });
});

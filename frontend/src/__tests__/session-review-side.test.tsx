/**
 * 控制台对话侧边「审阅」工具窗与「整理成审阅」（桌面右栏与手机整屏层）。
 *
 * 通知只有一条来路：同一帧既交给详情视图自己的中继回调，也交给别处借着同一条通道的
 * 监听者（`relayClientPool` 的扇出）。替身照这个形状投递，不单喂其中一边。
 */
import { useState } from "react";
import {
  act,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  AccountChannelMirrorChanged,
  AccountChannelSyncVersion,
  EventUserMessage,
  rpcMethods,
  SessionLifecycleIdle,
  SessionLifecycleRunning,
  type EventFrame,
  type RunResultDoneFrame,
} from "@agentre-hub/agentre-wire";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { Toaster } from "sonner";
import { beforeEach, describe, expect, it, vi } from "vitest";

import SessionDetailView from "@/components/session/SessionDetailView";
import { useArrangeReview } from "@/components/session/SessionReviewPanel";
import { consoleToolWindowLayout } from "@/components/session/toolwindows/layout";
import { useIsMobile } from "@/components/use-is-mobile";
import {
  useRelayChannel,
  type UseRelayChannelOptions,
} from "@/hooks/use-relay";
import type { Me } from "@/hooks/use-me";
import i18n from "@/i18n";
import { api, ApiError } from "@/lib/api";
import { RelayError, type RelayState } from "@/lib/relayClient";
import type { RelayListener } from "@/lib/relayClientPool";
import { resetMessageQueues } from "@/lib/messageQueueStore";
import { arrangeSent, beginArrange, resetArranging } from "@/lib/reviewArrange";
import { resetSentDeliveryKeys } from "@/lib/reviewPorts";
import {
  resetLiveSessionsCache,
  type ReviewDetailResponseDTO,
  type ReviewListResponseDTO,
} from "@/lib/reviews";
import type { MirrorSessionItem } from "@/components/session/sessionMirror";
import {
  makeDevice,
  makeHostedRange,
  makeMirrorRow,
  makeReviewDetail,
  makeReviewItem,
  makeReviewList,
  pbCapabilities,
  pbPendingWaiters,
  pbRun,
  pbSessionList,
  shortIdOf,
  steerConsumedFrame,
  textFrame,
  turnDoneFrame,
} from "./review-fixtures";

import { QueueHost } from "./helpers/queue-host";

const channel = vi.hoisted(() => ({
  subs: new Set<{
    signalTypes?: readonly string[];
    onRefresh: (signalType: string | null) => void;
  }>(),
}));

vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return {
    ...actual,
    startAccountChannel: (
      opts: Parameters<typeof actual.startAccountChannel>[0],
    ) => {
      channel.subs.add(opts);
      return { stop: () => void channel.subs.delete(opts) };
    },
  };
});

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

vi.mock("@/hooks/use-relay", () => ({ useRelayChannel: vi.fn() }));

const poolListeners = vi.hoisted(() => new Set<unknown>());
vi.mock("@/lib/relayClientPool", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/relayClientPool")>();
  return {
    ...actual,
    acquireRelayClient: vi.fn(
      async (_target: string, listener: RelayListener) => {
        poolListeners.add(listener);
        return {
          client: {},
          ticket: {},
          release: () => void poolListeners.delete(listener),
        };
      },
    ),
  };
});

vi.mock("@/components/use-is-mobile", () => ({
  useIsMobile: vi.fn(() => false),
}));

const mockedApi = vi.mocked(api);
const mockUseRelay = vi.mocked(useRelayChannel);

const CONV = "0193a000-0000-7000-8000-00000000c001";
const OTHER_CONV = "0193a000-0000-7000-8000-00000000c002";
// 同一天里的 ULID 前缀一样，短标识取的是末 8 位。
const REV_A = "01KCJ7Q2M4T8XH3Z5W9REV00A1";
const REV_B = "01KCJ7Q2M4T8XH3Z5W9REV00B2";
const ITEM_THREAD = "01KCJ7Q2M4T8XH3Z5W9THR00C3";

let viewOpts: UseRelayChannelOptions = {};

const fakeClient = {
  request: vi.fn(),
  attach: vi.fn(),
  catchUp: vi.fn(),
  setCursor: vi.fn(),
  getCursor: vi.fn(() => 0),
  close: vi.fn(),
};

/** 一帧持久 / 预览事件：扇给这条通道上的每一个监听者。 */
function emitFrame(frame: EventFrame, preview = true) {
  const at = 1754000000000;
  const pick = preview ? "onPreviewEvent" : "onEvent";
  act(() => {
    viewOpts[pick]?.(frame, at);
    for (const l of [...poolListeners]) (l as RelayListener)[pick]?.(frame, at);
  });
}

function emitDone(frame: RunResultDoneFrame) {
  const at = 1754000000000;
  act(() => {
    viewOpts.onRunResultDone?.(frame, at);
    for (const l of [...poolListeners])
      (l as RelayListener).onRunResultDone?.(frame, at);
  });
}

function emitSignal(type: string) {
  act(() => {
    for (const sub of [...channel.subs]) {
      if (!sub.signalTypes || sub.signalTypes.includes(type))
        sub.onRefresh(type);
    }
  });
}

interface Env {
  reviews: ReviewListResponseDTO;
  details: Record<string, ReviewDetailResponseDTO>;
  /** 审阅详情读不到时抛的错（按引用短标识）。 */
  detailError: Error | null;
  /** 详情读取的闸：给了就等它放行（按短标识）。 */
  detailGate: Record<string, Promise<void>>;
  rows: MirrorSessionItem[];
  arrange: { text: string } | Error;
  lifecycle: string;
  /** 取文案的闸：给了就等它放行。 */
  arrangeGate: Promise<void> | null;
  relayState: RelayState;
  backendType: string;
  sandbox: string;
  steerError: Error | null;
  runError: Error | null;
}

let env: Env;
let host: QueueHost;

function callsTo(path: string) {
  return mockedApi.mock.calls.filter(([p]) => p === path).length;
}

function rpcCalls(method: unknown) {
  return fakeClient.request.mock.calls.filter(([m]) => m === method);
}

function installEnv() {
  env = {
    reviews: makeReviewList([]),
    details: {},
    detailError: null,
    detailGate: {},
    rows: [makeMirrorRow({ conversation_id: CONV })],
    arrange: { text: "请把当前工作整理并提交为一份审阅：" },
    lifecycle: SessionLifecycleIdle,
    arrangeGate: null,
    relayState: "connected",
    backendType: "claudecode",
    sandbox: "",
    steerError: null,
    runError: null,
  };

  resetMessageQueues();
  host = new QueueHost(CONV, (frame) =>
    act(() => viewOpts.onMessageQueue?.(frame)),
  );
  fakeClient.request.mockReset();
  fakeClient.attach.mockReset().mockResolvedValue({ latestSeq: 0 });
  fakeClient.catchUp.mockReset().mockResolvedValue(undefined);
  fakeClient.request.mockImplementation(
    async (
      method: unknown,
      params: { conversationIds?: string[]; queuedId?: string },
    ) => {
      if (method === rpcMethods.sessionList) {
        return pbSessionList({
          sessions: (params.conversationIds ?? []).map((conversationId) => ({
            conversationId,
            title: "整理 token 刷新",
            agentSyncId: "agent-coder",
            cwd: "/Users/dev/agentre",
            backendType: env.backendType,
            lifecycleState: env.lifecycle,
          })),
        });
      }
      if (method === rpcMethods.sessionPendingWaiters)
        return pbPendingWaiters({});
      if (method === rpcMethods.runtimeCapabilities) {
        return pbCapabilities({
          permissionMode: {
            allowedModes: ["default", "plan"],
            defaultMode: "default",
          },
        });
      }
      if (method === rpcMethods.runtimeRun) {
        if (env.runError) throw env.runError;
        return pbRun({ conversationId: CONV });
      }
      if (method === rpcMethods.runtimeSteer) {
        if (env.steerError) throw env.steerError;
        return host.steer(params);
      }
      if (method === rpcMethods.runtimeCancelSteer)
        return host.cancelSteer(params);
      return {};
    },
  );

  mockUseRelay.mockImplementation((_target, opts) => {
    viewOpts = opts ?? {};
    return {
      client: fakeClient as never,
      relayState: env.relayState,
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
  });

  mockedApi.mockReset();
  mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
    if (path === "/v1/auth/me") {
      return {
        user_id: 1,
        email: "alice@example.com",
        display_name: "Alice",
        avatar_url: "",
        github_login: "",
        csrf_token: "csrf",
        is_admin: false,
      } satisfies Me;
    }
    if (path === "/v1/agent-sessions/attention-count")
      return { needs_attention: 0, needs_attention_online: 0, unread: 0 };
    if (path === "/v1/devices") return { devices: [makeDevice()] };
    if (path === "/v1/workspace/agents") {
      return {
        agents: [
          {
            sync_id: "agent-coder",
            name: "后端工程师",
            avatar_color: "agent-5",
            engine: { sync_id: "eng-1", runtime: env.backendType },
          },
        ],
      };
    }
    if (path === "/v1/engine/providers") return { providers: [] };
    if (path === "/v1/engine/profiles") {
      return {
        profiles: [
          {
            sync_id: "eng-1",
            name: "默认",
            type: env.backendType,
            provider_key: "",
            model_key: "",
            env_json: "",
            reasoning_effort: "",
            config: env.sandbox ? { sandbox: env.sandbox } : {},
            account_default: true,
            agent_count: 1,
          },
        ],
      };
    }
    if (path === "/v1/workspace/projects") return { projects: [] };
    if (path === "/v1/git/repos") return { items: [] };
    if (path.startsWith("/v1/git/repos/") && path.includes("/range"))
      return makeHostedRange();
    if (path === "/v1/reviews") return env.reviews;
    if (path === "/v1/reviews/arrange") {
      await env.arrangeGate;
      if (env.arrange instanceof Error) throw env.arrange;
      return env.arrange;
    }
    if (path.startsWith("/v1/reviews/")) {
      // 与 review.MatchID 同一口径：整串，或不少于 8 位的后缀。
      const ref = decodeURIComponent(path.slice("/v1/reviews/".length));
      await env.detailGate[ref];
      if (env.detailError) throw env.detailError;
      const id = Object.keys(env.details).find(
        (k) => k === ref || (ref.length >= 8 && k.endsWith(ref)),
      );
      if (!id) throw new ApiError(21318, "审阅不存在", 404);
      return env.details[id];
    }
    if (path === "/v1/agent-sessions/lookup") {
      const body = JSON.parse(String(init?.body)) as {
        conversation_ids: string[];
      };
      return {
        items: env.rows.filter((r) =>
          body.conversation_ids.includes(r.conversation_id),
        ),
      };
    }
    if (path.startsWith("/v1/agent-sessions/transcript"))
      return { frames: [], cursor: 0, has_more: false };
    if (path.startsWith("/v1/agent-sessions?")) {
      const conversation_id =
        new URLSearchParams(path.split("?")[1]).get("conversation_id") ?? "";
      return { items: [makeMirrorRow({ conversation_id })] };
    }
    return {};
  });
}

function LocationProbe() {
  const loc = useLocation();
  return (
    <div data-testid="location">
      {loc.pathname}
      {loc.search}
    </div>
  );
}

function Harness({ form }: { form: "embedded" | "page" }) {
  const [conversation, setConversation] = useState<string | null>(CONV);
  return (
    <>
      <button onClick={() => setConversation(CONV)}>open-a</button>
      <button onClick={() => setConversation(OTHER_CONV)}>open-b</button>
      <button onClick={() => setConversation(null)}>leave</button>
      {conversation ? (
        <SessionDetailView
          deviceId={1}
          conversationId={conversation}
          form={form}
        />
      ) : null}
    </>
  );
}

async function renderDetail(form: "embedded" | "page" = "embedded") {
  const view = render(
    <ThemeProvider>
      <MemoryRouter initialEntries={["/chat"]}>
        <Routes>
          <Route path="/chat" element={<Harness form={form} />} />
          <Route path="*" element={null} />
        </Routes>
        <LocationProbe />
        <Toaster />
      </MemoryRouter>
    </ThemeProvider>,
  );
  await waitFor(() => expect(fakeClient.catchUp).toHaveBeenCalled());
  return view;
}

function toolButton() {
  return screen.findByRole("button", { name: "审阅" });
}

/** 桌面右侧那扇审阅窗。 */
function pane() {
  return document.querySelector<HTMLElement>('[data-tool-window="review"]');
}

async function openPanel() {
  fireEvent.click(await toolButton());
  return screen.findByTestId("review-side-panel");
}

/** 等「整理成审阅」可点（连接、摘要、引擎配置都就位）再点下去。 */
async function clickArrange() {
  const btn = await screen.findByTestId<HTMLButtonElement>(
    "side-review-organize",
  );
  await waitFor(() =>
    expect(
      screen.getByTestId<HTMLButtonElement>("side-review-organize").disabled,
    ).toBe(false),
  );
  fireEvent.click(btn);
}

function organizing() {
  return (
    screen
      .getByTestId("side-review-organize")
      .getAttribute("data-organizing") === "true"
  );
}

async function expectOrganizing(on: boolean) {
  await waitFor(() => expect(organizing()).toBe(on));
}

/** 让已经排上队的异步续段都跑完：断言「没有变」之前先给它变的机会。 */
async function settle() {
  await act(async () => {
    await new Promise((r) => setTimeout(r, 30));
  });
}

async function arrangeWhileBusy() {
  env.lifecycle = SessionLifecycleRunning;
  env.rows = [
    makeMirrorRow({
      conversation_id: CONV,
      lifecycle_state: SessionLifecycleRunning,
    }),
  ];
  await renderDetail();
  await openPanel();
  await clickArrange();
  await waitFor(() =>
    expect(rpcCalls(rpcMethods.runtimeSteer)).toHaveLength(1),
  );
  const queuedId = rpcCalls(rpcMethods.runtimeSteer)[0][1].queuedId as string;
  await expectOrganizing(true);
  await settle();
  return queuedId;
}

beforeEach(async () => {
  vi.mocked(useIsMobile).mockReturnValue(false);
  sessionStorage.clear();
  localStorage.clear();
  consoleToolWindowLayout.rehydrate();
  resetArranging();
  resetSentDeliveryKeys();
  resetLiveSessionsCache();
  await i18n.changeLanguage("zh-CN");
  installEnv();
});

describe("「审阅」工具窗：登记与圆点", () => {
  function pendingReview() {
    const review = makeReviewItem({
      sync_id: REV_A,
      short_id: shortIdOf(REV_A),
      origin_conversation: CONV,
      host_kind: "server",
      status: "pending",
      needs_me: true,
    });
    env.reviews = makeReviewList([review]);
    env.details = { [REV_A]: makeReviewDetail({ review }) };
    return review;
  }

  it("默认收起；点图标展开，再点或点关闭收起；点代码文件去审阅模块的那个文件", async () => {
    pendingReview();
    await renderDetail();

    const btn = await toolButton();
    expect(btn.getAttribute("aria-pressed")).toBe("false");
    expect(pane()).toBeNull();

    fireEvent.click(btn);
    expect(pane()).toBeTruthy();
    expect(btn.getAttribute("aria-pressed")).toBe("true");
    fireEvent.click(btn);
    expect(pane()).toBeNull();
    fireEvent.click(btn);
    fireEvent.click(within(pane()!).getByRole("button", { name: "隐藏" }));
    expect(pane()).toBeNull();
    expect(document.activeElement).toBe(btn);

    fireEvent.click(btn);
    fireEvent.click(await screen.findByTestId("side-review-code-file"));
    await waitFor(() =>
      expect(screen.getByTestId("location").textContent).toBe(
        `/reviews/${REV_A}?tab=files&file=src%2Fmain.ts`,
      ),
    );
  });

  it("圆点：有待我处理的审阅就亮；agent 在等我回答也亮，随账号通道更新", async () => {
    const review = makeReviewItem({
      sync_id: REV_A,
      short_id: shortIdOf(REV_A),
      origin_conversation: CONV,
      status: "changes",
      needs_me: false,
    });
    env.reviews = makeReviewList([review], "1.1");
    await renderDetail();
    await waitFor(() =>
      expect(callsTo("/v1/agent-sessions/lookup")).toBeGreaterThan(0),
    );
    await settle();
    expect(screen.queryByTestId("tool-window-alert-dot")).toBeNull();

    env.rows = [
      makeMirrorRow({
        conversation_id: CONV,
        lifecycle_state: SessionLifecycleRunning,
        waiting_for_input: true,
      }),
    ];
    emitSignal(AccountChannelMirrorChanged);
    expect(await screen.findByTestId("tool-window-alert-dot")).toBeTruthy();

    env.reviews = makeReviewList([{ ...review, status: "merged" }], "2.1");
    emitSignal(AccountChannelSyncVersion);
    await waitFor(() =>
      expect(screen.queryByTestId("tool-window-alert-dot")).toBeNull(),
    );
  });

  it("别的会话的审阅不点亮圆点；指派给这条会话审的也算它的", async () => {
    const other = makeReviewItem({
      sync_id: REV_A,
      short_id: shortIdOf(REV_A),
      origin_conversation: OTHER_CONV,
      needs_me: true,
      reviewers: [{ kind: "user" }],
    });
    env.reviews = makeReviewList([other], "1.1");
    await renderDetail();
    await waitFor(() => expect(callsTo("/v1/reviews")).toBeGreaterThan(0));
    await settle();
    expect(screen.queryByTestId("tool-window-alert-dot")).toBeNull();

    env.reviews = makeReviewList(
      [
        {
          ...other,
          reviewers: [
            {
              kind: "agent",
              agent_sync_id: "agent-coder",
              conversation: CONV,
              device_fingerprint: "fp-mac",
            },
          ],
        },
      ],
      "2.1",
    );
    emitSignal(AccountChannelSyncVersion);
    expect(await screen.findByTestId("tool-window-alert-dot")).toBeTruthy();
  });

  // page 形态外面还有外壳：侧栏角标读的是同一份列表。
  it.each(["embedded", "page"] as const)(
    "审阅变了一次只取一次列表：侧边开着也一样（%s）",
    async (form) => {
      const review = pendingReview();
      await renderDetail(form);
      await openPanel();
      await screen.findByTestId("side-review-code-file");
      await settle();

      env.reviews = makeReviewList([{ ...review, title: "改了标题" }], "9.9");
      const before = callsTo("/v1/reviews");
      emitSignal(AccountChannelSyncVersion);
      await settle();
      await settle();
      expect(callsTo("/v1/reviews") - before).toBe(1);
    },
  );
});

describe("「整理成审阅」", () => {
  it("文案由服务端给，经中继发出；处理它的那一轮结束仍没有审阅就恢复可点", async () => {
    await renderDetail();
    await openPanel();
    await clickArrange();

    await waitFor(() =>
      expect(rpcCalls(rpcMethods.runtimeRun)).toHaveLength(1),
    );
    expect(
      mockedApi.mock.calls.find(([p]) => p === "/v1/reviews/arrange")?.[1],
    ).toEqual({
      method: "POST",
      body: JSON.stringify({ conversation: CONV }),
    });
    expect(rpcCalls(rpcMethods.runtimeRun)[0][1]).toMatchObject({
      conversationId: CONV,
      userText: "请把当前工作整理并提交为一份审阅：",
    });
    await expectOrganizing(true);

    emitFrame(textFrame(CONV, "先看一下改动"));
    await settle();
    expect(organizing()).toBe(true);

    emitDone(turnDoneFrame(CONV));
    await expectOrganizing(false);
  });

  it("点两下只发一次", async () => {
    await renderDetail();
    await openPanel();
    await clickArrange();
    fireEvent.click(screen.getByTestId("side-review-organize"));
    await settle();
    expect(callsTo("/v1/reviews/arrange")).toBe(1);
    expect(rpcCalls(rpcMethods.runtimeRun)).toHaveLength(1);
  });

  it("会话忙时排队：前一轮结束不算，被取走的那一轮结束才算", async () => {
    const queuedId = await arrangeWhileBusy();

    // 前一轮结束，这条还排着（例如前面排了一条压缩命令，它单独占一轮）。
    emitDone(turnDoneFrame(CONV));
    await settle();
    expect(organizing()).toBe(true);

    // 轮末取走：agentred 先发「取走了」，紧接着是**前**一轮的终态，然后才开新的一轮。
    emitFrame(textFrame(CONV, "压缩完成"));
    emitFrame(steerConsumedFrame(CONV, [queuedId]));
    emitDone(turnDoneFrame(CONV));
    await settle();
    expect(organizing()).toBe(true);

    emitFrame(textFrame(CONV, "我来整理"));
    emitDone(turnDoneFrame(CONV));
    await expectOrganizing(false);
  });

  it("在当前这一轮里就被取走：这一轮结束即恢复可点", async () => {
    const queuedId = await arrangeWhileBusy();
    emitFrame(steerConsumedFrame(CONV, [queuedId]));
    emitFrame(textFrame(CONV, "顺手整理一下"));
    emitDone(turnDoneFrame(CONV));
    await expectOrganizing(false);
  });

  it("别人排的消息被取走不影响它", async () => {
    await arrangeWhileBusy();
    emitFrame(steerConsumedFrame(CONV, ["someone-else"]));
    emitFrame(textFrame(CONV, "处理别的"));
    emitDone(turnDoneFrame(CONV));
    await settle();
    expect(organizing()).toBe(true);
  });

  it("收起再打开侧边、离开再回到这条会话，「整理中」都还在；别的会话不受影响", async () => {
    await arrangeWhileBusy();

    fireEvent.click(await toolButton());
    expect(screen.queryByTestId("review-side-panel")).toBeNull();
    await openPanel();
    await expectOrganizing(true);

    fireEvent.click(screen.getByText("open-b"));
    await openPanelIfClosed();
    await expectOrganizing(false);

    fireEvent.click(screen.getByText("leave"));
    fireEvent.click(screen.getByText("open-a"));
    await openPanelIfClosed();
    await expectOrganizing(true);
  });

  it("这条会话出现审阅就结束整理中", async () => {
    await arrangeWhileBusy();
    const review = makeReviewItem({
      sync_id: REV_A,
      short_id: shortIdOf(REV_A),
      origin_conversation: CONV,
    });
    env.reviews = makeReviewList([review], "2.1");
    env.details = { [REV_A]: makeReviewDetail({ review }) };
    emitSignal(AccountChannelSyncVersion);
    await waitFor(() =>
      expect(
        screen.getByTestId("review-side-panel").getAttribute("data-review-id"),
      ).toBe(REV_A),
    );

    // 审阅随后被删掉：回到空态时按钮是可点的，不是还卡在整理中。
    env.reviews = makeReviewList([], "3.1");
    emitSignal(AccountChannelSyncVersion);
    await expectOrganizing(false);
  });

  it("排着的那条被撤回，整理中随之结束", async () => {
    await arrangeWhileBusy();
    fireEvent.click(
      await screen.findByRole("button", { name: /撤回|移除|取消/ }),
    );
    await waitFor(() =>
      expect(rpcCalls(rpcMethods.runtimeCancelSteer)).toHaveLength(1),
    );
    await expectOrganizing(false);
  });

  it("取走与轮末都没看到（监听还没挂上）：执行端队列里已经没有它就恢复可点", async () => {
    const queuedId = await arrangeWhileBusy();
    host.remove(queuedId);
    await expectOrganizing(false);
  });

  it("取文案失败、中继拒绝：按钮处说明原因并恢复可点，再点即重试", async () => {
    env.arrange = new ApiError(500, "boom", 500);
    await renderDetail();
    await openPanel();
    await clickArrange();
    expect(
      (await screen.findByTestId("side-review-arrange-error")).textContent,
    ).toContain("整理成审阅");
    expect(organizing()).toBe(false);

    env.arrange = { text: "请整理" };
    env.runError = new RelayError(-32000, "磁盘写满了", null);
    env.steerError = new RelayError(-32000, "磁盘写满了", null);
    await clickArrange();
    await waitFor(() =>
      expect(
        screen.getByTestId("side-review-arrange-error").textContent,
      ).toContain("磁盘写满了"),
    );
    expect(organizing()).toBe(false);

    env.runError = null;
    await clickArrange();
    await expectOrganizing(true);
    expect(screen.queryByTestId("side-review-arrange-error")).toBeNull();
  });

  it("文案还在取就去了别的会话：不发给那一条，回来时说没发出去、可以再点", async () => {
    let release = () => {};
    env.arrangeGate = new Promise((r) => (release = r));
    await renderDetail();
    await openPanel();
    await clickArrange();
    fireEvent.click(screen.getByText("open-b"));
    // 等那一条也连好、发得出去了再放行：否则「没发」说明不了什么。
    await waitFor(() =>
      expect(
        screen.getByTestId<HTMLButtonElement>("side-review-organize").disabled,
      ).toBe(false),
    );
    release();
    await settle();
    expect(rpcCalls(rpcMethods.runtimeRun)).toHaveLength(0);

    fireEvent.click(screen.getByText("open-a"));
    expect(await screen.findByTestId("side-review-arrange-error")).toBeTruthy();
    expect(organizing()).toBe(false);
  });

  it("没连上时不可点；已经发出去的那条不受断线影响", async () => {
    await renderDetail();
    await openPanel();
    await clickArrange();
    await waitFor(() =>
      expect(rpcCalls(rpcMethods.runtimeRun)).toHaveLength(1),
    );
    await expectOrganizing(true);
    env.relayState = "reconnecting";
    emitFrame(textFrame(CONV, "整理中"));
    await settle();
    expect(organizing()).toBe(true);

    emitDone(turnDoneFrame(CONV));
    await waitFor(() =>
      expect(
        screen.getByTestId("side-review-arrange-reason").textContent,
      ).toContain("还没连上"),
    );
  });

  it("设备被移除：整理中也不再等，说明原因", () => {
    beginArrange(CONV);
    arrangeSent(CONV);
    const { result, rerender } = renderHook(
      ({ removed }) =>
        useArrangeReview({
          conversation: CONV,
          context: { removed, ready: !removed, backendType: "claudecode" },
          sendNow: async () => ({ ok: true }),
          onFocusMessage: () => {},
        }),
      { initialProps: { removed: false } },
    );
    expect(result.current.state).toBe("arranging");
    rerender({ removed: true });
    expect(result.current).toEqual({
      state: "unavailable",
      reason: "承载这条会话的设备已从账号移除，无法整理成审阅",
    });
  });

  it.each([
    ["codex", "read-only", "只读沙箱"],
    ["builtin", "", "内置"],
    ["openclaw", "", "无法运行 agrctl"],
  ])("%s（%s）跑不了 agrctl：不可点并说明原因", async (type, sandbox, text) => {
    env.backendType = type;
    env.sandbox = sandbox;
    await renderDetail();
    await openPanel();
    await waitFor(() =>
      expect(
        screen.getByTestId("side-review-arrange-reason").textContent,
      ).toContain(text),
    );
    expect(
      screen.getByTestId<HTMLButtonElement>("side-review-organize").disabled,
    ).toBe(true);
  });

  it("Codex 的可写沙箱照常可点", async () => {
    env.backendType = "codex";
    env.sandbox = "workspace-write";
    await renderDetail();
    await openPanel();
    await clickArrange();
    await expectOrganizing(true);
  });
});

describe("对话里的审阅消息", () => {
  function twoReviews() {
    const a = makeReviewItem({
      sync_id: REV_A,
      short_id: shortIdOf(REV_A),
      title: "审阅甲",
      origin_conversation: CONV,
      updatetime: 1700000000000,
    });
    const b = makeReviewItem({
      sync_id: REV_B,
      short_id: shortIdOf(REV_B),
      title: "审阅乙",
      origin_conversation: CONV,
      updatetime: 1700000099000,
    });
    env.reviews = makeReviewList([a, b]);
    env.details = {
      [REV_A]: makeReviewDetail({
        review: a,
        threads: [
          {
            sync_id: ITEM_THREAD,
            review_sync_id: REV_A,
            round: 2,
            anchor: "checklist",
            item_id: "chk-1",
            resolved: false,
            draft: false,
            createtime: 1700000012000,
            updatetime: 1700000012000,
            comments: [],
          },
        ],
      }),
      [REV_B]: makeReviewDetail({ review: b }),
    };
  }

  let seq = 0;
  /** 往转录里放一条审阅消息，交回它上面那颗可点的标识。 */
  async function message(text: string): Promise<HTMLElement> {
    const before = screen.queryAllByTestId("chat-review-ref").length;
    seq += 1;
    emitFrame(
      { conversationId: CONV, seq, event: { kind: EventUserMessage, text } },
      false,
    );
    await waitFor(() =>
      expect(screen.getAllByTestId("chat-review-ref")).toHaveLength(before + 1),
    );
    return screen.getAllByTestId("chat-review-ref").at(-1)!;
  }

  function shownReview() {
    return screen
      .queryByTestId("review-side-panel")
      ?.getAttribute("data-review-id");
  }

  const changes = (id: string, title: string) =>
    `审阅 ${shortIdOf(id)}（${title}，第 2 轮）需要修改。\n请修复边界处理。`;

  it("点标识打开侧边并定位到那一份审阅，而不是默认的最近一份", async () => {
    twoReviews();
    await renderDetail();
    fireEvent.click(await message(changes(REV_A, "审阅甲")));
    await waitFor(() => expect(shownReview()).toBe(REV_A));
  });

  it("点清单条目上的回复：定位到那一条", async () => {
    twoReviews();
    const scrolled: string[] = [];
    const original = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function (this: Element) {
      scrolled.push(this.getAttribute("data-checklist-id") ?? "");
    };
    try {
      await renderDetail();
      fireEvent.click(
        await message(
          `审阅 ${shortIdOf(REV_A)}（审阅甲）对话串 [${shortIdOf(ITEM_THREAD)}] 有新回复：\n补充一下`,
        ),
      );
      await waitFor(() => expect(scrolled).toContain("chk-1"));
    } finally {
      Element.prototype.scrollIntoView = original;
    }
  });

  it("审阅属于别的会话：去审阅模块，不在侧边开一个空的", async () => {
    twoReviews();
    const other = makeReviewItem({
      sync_id: REV_B,
      short_id: shortIdOf(REV_B),
      origin_conversation: OTHER_CONV,
      reviewers: [{ kind: "user" }],
    });
    env.details[REV_B] = makeReviewDetail({ review: other });
    await renderDetail();
    fireEvent.click(await message(changes(REV_B, "审阅乙")));
    await waitFor(() =>
      expect(screen.getByTestId("location").textContent).toBe(
        `/reviews/${REV_B}`,
      ),
    );
  });

  it("审阅已经不在了、或读不出来：说出来，侧边不打开", async () => {
    await renderDetail();
    fireEvent.click(await message(changes(REV_A, "审阅甲")));
    expect(await screen.findByText("该审阅已不存在")).toBeTruthy();
    expect(screen.queryByTestId("review-side-panel")).toBeNull();

    env.detailError = new ApiError(500, "boom", 500);
    fireEvent.click(screen.getByTestId("chat-review-ref"));
    expect(
      await screen.findByText(/服务暂时不可用|没能打开|出错/),
    ).toBeTruthy();
    expect(screen.queryByTestId("review-side-panel")).toBeNull();
  });

  it("连点两条：先点的那条后回来，也停在后点的那一条", async () => {
    twoReviews();
    let release = () => {};
    env.detailGate[shortIdOf(REV_A)] = new Promise((r) => (release = r));
    await renderDetail();
    const refA = await message(changes(REV_A, "审阅甲"));
    const refB = await message(changes(REV_B, "审阅乙"));
    fireEvent.click(refA);
    fireEvent.click(refB);
    await waitFor(() => expect(shownReview()).toBe(REV_B));
    release();
    await settle();
    expect(shownReview()).toBe(REV_B);
  });

  it("点了消息又去点工具图标：以后点的为准，旧的定位不再把窗口翻开、也不再生效", async () => {
    twoReviews();
    let release = () => {};
    env.detailGate[shortIdOf(REV_A)] = new Promise((r) => (release = r));
    await renderDetail();
    const refA = await message(changes(REV_A, "审阅甲"));
    const btn = await toolButton();
    fireEvent.click(refA);
    fireEvent.click(btn);
    await waitFor(() => expect(shownReview()).toBe(REV_B));
    fireEvent.click(btn);
    release();
    await settle();
    expect(screen.queryByTestId("review-side-panel")).toBeNull();

    // 定位过一次之后收起、再从图标打开：是重新打开，不是再跳一遍。
    fireEvent.click(refA);
    await waitFor(() => expect(shownReview()).toBe(REV_A));
    fireEvent.click(btn);
    fireEvent.click(btn);
    await waitFor(() => expect(shownReview()).toBe(REV_B));
  });

  it("换了会话之后才回来的定位不落到新会话上", async () => {
    twoReviews();
    let release = () => {};
    env.detailGate[shortIdOf(REV_A)] = new Promise((r) => (release = r));
    await renderDetail();
    fireEvent.click(await message(changes(REV_A, "审阅甲")));
    fireEvent.click(screen.getByText("open-b"));
    release();
    await settle();
    expect(screen.queryByTestId("review-side-panel")).toBeNull();
  });
});

describe("手机形态", () => {
  it("从页头「工具」进；占满一屏，返回收起、焦点回到入口；整理中照常；待处理时入口带圆点", async () => {
    vi.mocked(useIsMobile).mockReturnValue(true);
    await renderDetail("page");
    expect(screen.queryByTestId("tool-window-strip")).toBeNull();
    const tools = await screen.findByRole("button", { name: "工具" });
    const transcript = screen.getByTestId("session-detail-scroll");
    expect(screen.queryByTestId("session-tools-alert")).toBeNull();

    fireEvent.click(tools);
    fireEvent.click(
      within(await screen.findByRole("dialog", { name: "工具" })).getByRole(
        "button",
        { name: "审阅" },
      ),
    );
    const layer = await screen.findByRole("dialog", { name: "审阅" });
    await clickArrange();
    await expectOrganizing(true);
    expect(within(layer).getByTestId("review-side-panel")).toBeTruthy();

    fireEvent.click(within(layer).getByRole("button", { name: "返回" }));
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "审阅" })).toBeNull(),
    );
    expect(document.activeElement).toBe(tools);
    // 会话没有卸载：还是那条滚动带，滚动位置与草稿都在。
    expect(screen.getByTestId("session-detail-scroll")).toBe(transcript);

    env.reviews = makeReviewList(
      [
        makeReviewItem({
          sync_id: REV_A,
          short_id: shortIdOf(REV_A),
          origin_conversation: CONV,
          needs_me: true,
        }),
      ],
      "2.1",
    );
    emitSignal(AccountChannelSyncVersion);
    expect(await screen.findByTestId("session-tools-alert")).toBeTruthy();
    // 圆点对读屏有文字。
    expect(
      document.getElementById(tools.getAttribute("aria-describedby")!)
        ?.textContent,
    ).toBe("需要留意");
  });
});

async function openPanelIfClosed() {
  if (!pane()) fireEvent.click(await toolButton());
  await screen.findByTestId("side-review-organize");
}

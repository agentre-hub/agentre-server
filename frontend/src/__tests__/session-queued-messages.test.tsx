/**
 * 运行中发消息：送出、排队条上的操作、未发送的去向，以及引擎为排队消息自开的一轮
 * （规格 agentre 2026-12-23-running-message-delivery、2026-12-24-shared-message-queue）。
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
  ErrCodeAborted,
  ErrCodeNoActiveTurn,
  ErrCodeOutcomeUnknown,
  rpcMethods,
  type AnyRpcMethod,
} from "@agentre-hub/agentre-wire";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import { MemoryRouter } from "react-router-dom";
import { toast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import SessionDetailView from "@/components/session/SessionDetailView";
import {
  useRelayChannel,
  type UseRelayChannelOptions,
} from "@/hooks/use-relay";
import i18n from "@/i18n";
import { api } from "@/lib/api";
import { resetLiveTurns } from "@/lib/liveSessions";
import {
  RelayError,
  relayRequestTimeoutError,
  type RelayState,
} from "@/lib/relayClient";
import { browserDisplayName } from "@/lib/relayTicket";

import { QueueHost } from "./helpers/queue-host";

vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  api: vi.fn(),
}));
vi.mock("@/hooks/use-relay", () => ({ useRelayChannel: vi.fn() }));
vi.mock("@/hooks/use-account-channel", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/use-account-channel")>()),
  useAccountChannel: () => {},
}));

const OTHER = "22222222-2222-7222-8222-222222222222";
/** 每个用例一条新会话：队列按会话留在模块里。 */
let CID = "";
let conversations = 0;
let host: QueueHost;
let relayState: RelayState;

/** 执行端答的那条会话；用例要它闲着时改这里。 */
let lifecycleState = "running";
/** 执行端对各方法的回答；没写的照默认。 */
let answers: Map<AnyRpcMethod, (params: Record<string, unknown>) => unknown>;
let page: UseRelayChannelOptions = {};

const claude = {
  modes: ["insert", "after_turn", "now"],
  nowKeepsCommands: true,
  withdrawInserted: true,
  receipts: true,
  imagesMidTurn: true,
};

const client = {
  request: vi.fn(async (method: AnyRpcMethod, params: unknown) => {
    const answer = answers.get(method);
    if (answer) return answer(params as Record<string, unknown>);
    throw new Error("unexpected request");
  }),
  attach: vi.fn(async () => ({ latestSeq: 0 })),
  catchUp: vi.fn(async () => {}),
  setCursor: vi.fn(),
  getCursor: vi.fn(() => 0),
  close: vi.fn(),
  hostRunId: "",
  messageQueue: vi.fn((id: string) =>
    id === CID ? host.frame().snapshot : undefined,
  ),
};

const originalMatchMedia = window.matchMedia;

beforeEach(async () => {
  await i18n.changeLanguage("zh-CN");
  resetLiveTurns();
  CID = `11111111-1111-7111-8111-${String(++conversations).padStart(12, "0")}`;
  host = new QueueHost(CID, (frame) => act(() => page.onMessageQueue?.(frame)));
  relayState = "connected";
  client.request.mockClear();
  client.catchUp.mockReset().mockResolvedValue(undefined);
  client.hostRunId = host.hostRunId;
  lifecycleState = "running";
  answers = new Map<AnyRpcMethod, (p: Record<string, unknown>) => unknown>([
    [
      rpcMethods.sessionList,
      (p) => ({
        sessions: (p.conversationIds as string[]).map((conversationId) => ({
          conversationId,
          title: "重构登录页",
          cwd: "/home/agent/proj",
          backendType: "claudecode",
          lifecycleState,
          latestSeq: 0,
        })),
      }),
    ],
    [
      rpcMethods.sessionPendingWaiters,
      () => ({ toolPermissions: [], askUserQuestions: [] }),
    ],
    [
      rpcMethods.runtimeCapabilities,
      () => ({ capabilities: [], delivery: claude }),
    ],
    [rpcMethods.runtimeSteer, (p) => host.steer(p)],
    [rpcMethods.runtimeCancelSteer, (p) => host.cancelSteer(p)],
    [rpcMethods.runtimeRun, () => ({})],
    [rpcMethods.runtimeAbort, () => ({})],
  ]);
  vi.mocked(api).mockImplementation(async (path) => {
    if (path === "/v1/devices")
      return {
        devices: [
          {
            id: 1,
            name: "书房小主机",
            kind: "agentred",
            fingerprint: "fp-1",
            last_seen_at: 1754000000000,
            status: 1,
            online: true,
          },
          {
            id: 2,
            name: "mbp.local",
            display_name: "客厅电脑",
            kind: "desktop",
            fingerprint: "fp-3",
          },
        ],
      };
    throw new Error("unexpected: " + path);
  });
  vi.mocked(useRelayChannel).mockImplementation((_target, opts) => {
    page = opts ?? {};
    return {
      client: client as never,
      relayState,
      relayTicket: {
        peerFingerprint: "fp-web",
        clientName: "Browser",
        accessToken: "t",
        expiresAt: Date.now() + 120_000,
      },
      relayTicketError: null,
      handshakeRejection: null,
      nextRetryAt: null,
      reconnect: vi.fn(),
    } as never;
  });
});

afterEach(() => {
  window.matchMedia = originalMatchMedia;
  vi.restoreAllMocks();
});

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

function editor(): HTMLElement & {
  editor?: { commands: { setContent: (html: string) => void } };
} {
  const el = document.querySelector<HTMLElement>(
    '[data-testid="session-detail-composer"] .ProseMirror',
  );
  if (!el) throw new Error("输入框没渲染出来");
  return el;
}

const paragraphs = () =>
  Array.from(editor().querySelectorAll("p")).map((p) => p.textContent ?? "");

const view = (id: string) => (
  <MemoryRouter initialEntries={[`/chat/${id}`]}>
    <ThemeProvider>
      <SessionDetailView deviceId={1} conversationId={id} form="page" />
    </ThemeProvider>
  </MemoryRouter>
);

async function open() {
  const page = render(view(CID));
  await waitFor(() =>
    expect(editor().getAttribute("contenteditable")).toBe("true"),
  );
  await waitFor(() => expect(client.catchUp).toHaveBeenCalled());
  await act(async () => {});
  /** 右栏同实例换到另一条会话。 */
  const show = async (id: string) => {
    client.catchUp.mockClear();
    page.rerender(view(id));
    await waitFor(() => expect(client.catchUp).toHaveBeenCalled());
    await act(async () => {});
  };
  const connection = async (state: RelayState) => {
    relayState = state;
    page.rerender(view(CID));
    await act(async () => {});
  };
  return { ...page, show, connection };
}

async function send(text: string, ...files: string[]) {
  await waitFor(() =>
    expect(editor().getAttribute("contenteditable")).toBe("true"),
  );
  if (text) act(() => editor().editor?.commands.setContent(`<p>${text}</p>`));
  if (files.length > 0) {
    fireEvent.change(screen.getByLabelText("添加图片", { selector: "input" }), {
      target: {
        files: files.map(
          (name) =>
            new File([new Uint8Array([1, 2, 3])], name, { type: "image/png" }),
        ),
      },
    });
    for (const name of files) await screen.findByAltText(name);
  }
  fireEvent.click(await screen.findByTestId("session-detail-send"));
  await act(async () => {});
}

const requests = (method: AnyRpcMethod) =>
  client.request.mock.calls
    .filter(([m]) => m === method)
    .map(([, params]) => params as Record<string, unknown>);

/** 输入框里贴着的那张 PNG。 */
const attachedImages = () =>
  document.querySelectorAll(
    '[data-testid="session-detail-composer"] img[src="data:image/png;base64,AQID"]',
  );

const queueBar = () => screen.queryByRole("region", { name: "排队中的消息" });

const row = (text: string) =>
  within(within(queueBar()!).getByText(text).closest("li")!);

const button = (name: string) => screen.findByRole("button", { name });

const event = (seq: number, body: Record<string, unknown>) =>
  act(() => page.onEvent?.({ conversationId: CID, seq, event: body } as never));

const consumed = (...ids: string[]) =>
  act(() =>
    page.onPreviewEvent?.({
      conversationId: CID,
      event: {
        kind: "steer_consumed",
        steers: ids.map((queuedId) => ({ queuedId, text: "" })),
      },
    } as never),
  );

const endTurn = (done: Record<string, unknown> = {}) =>
  act(() => page.onRunResultDone?.({ conversationId: CID, ...done } as never));

const stopped = {
  stopErrMsg: "agentruntime: aborted",
  stopErrCode: ErrCodeAborted,
};

const pngBlock = {
  type: "image",
  data: new TextEncoder().encode(
    JSON.stringify({ media_type: "image/png", source: { inline: "AQID" } }),
  ),
};

const pending = (method: AnyRpcMethod) => {
  let accept: (value?: unknown) => void = () => {};
  let refuse: (err: unknown) => void = () => {};
  answers.set(
    method,
    (p) =>
      new Promise((resolve, reject) => {
        accept = (value) =>
          resolve(
            value ??
              (method === rpcMethods.runtimeSteer
                ? host.steer(p)
                : host.cancelSteer(p)),
          );
        refuse = reject;
      }),
  );
  return {
    accept: (value?: unknown) => act(async () => accept(value)),
    refuse: (err: unknown) => act(async () => refuse(err)),
  };
};

const pressStop = () =>
  fireEvent.click(
    within(screen.getByTestId("session-composer-band")).getByRole("button", {
      name: "停止",
    }),
  );

describe("运行中发送", () => {
  it("文字与图片直接排队，不选送达方式；排队条写明会怎么送达", async () => {
    await open();
    await send("看这张图", "shot.png");

    const [sent, ...rest] = requests(rpcMethods.runtimeSteer);
    expect(rest).toEqual([]);
    expect(sent).toMatchObject({
      conversationId: CID,
      queuedId: expect.stringMatching(/.+/),
      text: "看这张图",
      userBlocks: [pngBlock],
      // 账号连接不带设备名；不写明，桌面端只能显示一串指纹。
      sourceDeviceName: browserDisplayName(),
    });
    expect(sent).not.toHaveProperty("mode");
    expect(requests(rpcMethods.runtimeRun)).toHaveLength(0);
    expect(screen.queryByTestId("send-failure")).toBeNull();

    const bar = within(queueBar()!);
    expect(bar.getAllByText("看这张图")).toHaveLength(1);
    expect(bar.getByRole("img", { name: "1 张图片" })).toBeTruthy();
    expect(await button("当前步骤结束后插入，点击改为完成后发送")).toBeTruthy();
    expect(paragraphs()).toEqual([""]);
    expect(screen.queryByAltText("shot.png")).toBeNull();
  });

  it("按下发送就显示正在发送；快照先于应答到达时只显示一次", async () => {
    const steer = pending(rpcMethods.runtimeSteer);
    await open();
    await send("先显示出来");
    expect(
      row("先显示出来").getByRole("img", { name: "正在发送…" }),
    ).toBeTruthy();

    const [{ queuedId }] = requests(rpcMethods.runtimeSteer);
    host.receive({ id: queuedId as string, text: "先显示出来" });
    expect(within(queueBar()!).getAllByText("先显示出来")).toHaveLength(1);
    expect(await button("撤回到输入框")).toBeTruthy();

    await steer.accept({ queuedId, queueRevision: 1n });
    expect(within(queueBar()!).getAllByText("先显示出来")).toHaveLength(1);
  });

  it("应答之前就被读走：应答回来也不再挂着", async () => {
    const steer = pending(rpcMethods.runtimeSteer);
    await open();
    await send("马上读走");
    const [{ queuedId }] = requests(rpcMethods.runtimeSteer);
    host.receive({ id: queuedId as string, text: "马上读走" });
    consumed(queuedId as string);
    host.remove(queuedId as string);

    await steer.accept({ queuedId, queueRevision: 1n });
    expect(queueBar()).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("只有图片也能发", async () => {
    await open();
    await send("", "a.png", "b.png");

    expect(requests(rpcMethods.runtimeSteer)[0]).toMatchObject({
      text: "",
      userBlocks: [pngBlock, pngBlock],
    });
    expect(within(queueBar()!).getByText("2 张图片")).toBeTruthy();
  });

  it("能力按这条会话问；当前轮收不了图片的引擎，等应答时就写明完成后发送", async () => {
    answers.set(rpcMethods.runtimeCapabilities, () => ({
      capabilities: [],
      delivery: { ...claude, imagesMidTurn: false },
    }));
    pending(rpcMethods.runtimeSteer);
    await open();
    expect(requests(rpcMethods.runtimeCapabilities)).toContainEqual({
      backendType: "claudecode",
      conversationId: CID,
    });
    await send("看图", "shot.png");

    expect(await screen.findByRole("img", { name: "完成后发送" })).toBeTruthy();
  });

  it("发送键的提示跟着这条会话的能力走", async () => {
    answers.set(rpcMethods.runtimeCapabilities, () => ({
      capabilities: [],
      delivery: { ...claude, modes: ["after_turn", "now"] },
    }));
    await open();
    act(() => editor().editor?.commands.setContent("<p>草稿</p>"));

    await waitFor(() =>
      expect(screen.getByTestId("session-detail-send").title).toBe(
        "完成后发送 (Enter)",
      ),
    );
  });

  it("以为闲着、其实在跑：开轮被拒后带着图片改为排队", async () => {
    lifecycleState = "idle";
    answers.set(rpcMethods.runtimeRun, () => {
      throw new RelayError(-32016, "session running");
    });
    await open();
    await send("看这张图", "shot.png");

    await waitFor(() =>
      expect(requests(rpcMethods.runtimeSteer)[0]).toMatchObject({
        text: "看这张图",
        userBlocks: [pngBlock],
      }),
    );
    expect(queueBar()).toBeTruthy();
    expect(screen.queryByTestId("send-failure")).toBeNull();
  });

  it("那一轮刚好自己结束：改为开新的一轮，图片一起带上，排队条撤掉", async () => {
    await open();
    host.running = false;
    await send("继续", "shot.png");

    await waitFor(() =>
      expect(requests(rpcMethods.runtimeRun)[0]).toMatchObject({
        userText: "继续",
        userBlocks: [pngBlock],
      }),
    );
    expect(queueBar()).toBeNull();
  });

  it("图片太大被对端拒收：说出原因，图文都留着，不再换一条路重发", async () => {
    const refusal = "attachments exceed the 6990506 byte budget";
    answers.set(rpcMethods.runtimeSteer, () => {
      throw new RelayError(-32602, refusal);
    });
    await open();
    await send("看图", "shot.png");

    const bubble = await screen.findByTestId("send-failure");
    expect(bubble.dataset.failureKind).toBe("rejected");
    expect(bubble.textContent).toContain(refusal);
    expect(within(bubble).getByAltText("shot.png")).toBeTruthy();
    expect(queueBar()).toBeNull();
    expect(requests(rpcMethods.runtimeRun)).toHaveLength(0);
  });
});

describe("每个界面看到同一份", () => {
  it("别处发来的一条立刻出现并标明来源；控制台自己与执行端那台机器各按各的标", async () => {
    await open();
    host.receive(
      {
        id: "ctl",
        text: "脚本插的话",
        source: { origin: { kind: "agrctl", name: "agrctl" } },
      },
      {
        id: "phone",
        text: "手机发的",
        source: { device: "fp-web", name: "Browser" },
      },
      {
        id: "peer",
        text: "另一台电脑发的",
        source: { device: "fp-2", name: "办公室" },
      },
      { id: "unnamed", text: "没报名字的电脑发的", source: { device: "fp-3" } },
      { id: "typed", text: "在小主机上敲的" },
    );

    expect(row("脚本插的话").getByText("来自 agrctl")).toBeTruthy();
    expect(row("手机发的").queryByText(/^来自/)).toBeNull();
    expect(row("另一台电脑发的").getByText("来自 办公室")).toBeTruthy();
    expect(row("没报名字的电脑发的").getByText("来自 客厅电脑")).toBeTruthy();
    expect(row("在小主机上敲的").getByText("来自 书房小主机")).toBeTruthy();
  });

  it("打开时就有的队列与未发送立刻显示；换会话再回来也一样", async () => {
    host.queued.push({ id: "a", text: "刷新前排的" });
    host.undelivered.push({ id: "b", text: "刷新前没送到的" });
    const { show } = await open();
    expect(row("刷新前排的")).toBeTruthy();
    expect(
      within(screen.getByRole("alert")).getByText("刷新前没送到的"),
    ).toBeTruthy();

    await show(OTHER);
    expect(queueBar()).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();

    // 离开期间在别处处理掉了一条。
    host.muted = true;
    host.remove("a");
    await show(CID);
    expect(screen.queryByText("刷新前排的")).toBeNull();
    expect(screen.getByText("刷新前没送到的")).toBeTruthy();
  });

  it("别的会话的队列不进这一屏", async () => {
    await open();
    act(() =>
      page.onMessageQueue?.({
        conversationId: OTHER,
        snapshot: {
          ...host.frame().snapshot,
          revision: 9,
          queued: [
            {
              ...new QueueHost(OTHER, () => {}).frame().snapshot.queued[0],
              id: "x",
              text: "别人的",
              imageCount: 0,
              source: {},
            },
          ] as never,
        },
      }),
    );
    expect(queueBar()).toBeNull();
  });

  it("在别处处理了：排队条与横幅跟着消失，不报错", async () => {
    const error = vi.spyOn(toast, "error");
    await open();
    host.receive({ id: "a", text: "排着的" });
    host.change(() => host.undelivered.push({ id: "b", text: "没送到的" }));
    expect(screen.getByRole("alert")).toBeTruthy();

    host.remove("a", "b");
    expect(queueBar()).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(error).not.toHaveBeenCalled();
    expect(paragraphs()).toEqual([""]);
  });
});

describe("排队条上的操作", () => {
  it("点行首图标改为完成后发送：带编号与 changeMode，图标随新快照变", async () => {
    await open();
    await send("先别动数据库");
    const [{ queuedId }] = requests(rpcMethods.runtimeSteer);
    fireEvent.click(await button("当前步骤结束后插入，点击改为完成后发送"));

    await waitFor(() =>
      expect(requests(rpcMethods.runtimeSteer)[1]).toEqual({
        conversationId: CID,
        queuedId,
        mode: "after_turn",
        changeMode: true,
      }),
    );
    expect(await button("完成后发送，点击改为插入当前轮")).toBeTruthy();
  });

  it("「立即」连点只发一次，写明会不会中止命令", async () => {
    await open();
    await send("看这里");
    const now = await button("立即插入");
    const steer = pending(rpcMethods.runtimeSteer);
    fireEvent.click(now);
    fireEvent.click(now);
    await act(async () => {});

    expect(
      requests(rpcMethods.runtimeSteer).filter((p) => p.changeMode),
    ).toEqual([expect.objectContaining({ mode: "now" })]);
    await steer.accept();
    expect(screen.queryByRole("button", { name: "立即插入" })).toBeNull();
  });

  it("命令会被中止的引擎写「停止当前步骤并发送」", async () => {
    host.nowKeepsCommands = false;
    await open();
    await send("看这里");
    expect(await button("停止当前步骤并发送")).toBeTruthy();
  });

  it("撤回别处发来的长消息：领到完整正文与原图，接在草稿后面", async () => {
    await open();
    host.receive({
      id: "long",
      text: "很长的一段，后面还有很多",
      excerpt: "很长的一段…",
      userBlocks: [{ type: "text", data: new Uint8Array() }, pngBlock],
      source: { device: "fp-2", name: "办公室" },
    });
    act(() => editor().editor?.commands.setContent("<p>还没写完</p>"));
    fireEvent.click(await button("撤回到输入框"));

    await waitFor(() =>
      expect(paragraphs()).toEqual([
        "还没写完",
        "",
        "很长的一段，后面还有很多",
      ]),
    );
    expect(requests(rpcMethods.runtimeCancelSteer)).toEqual([
      {
        conversationId: CID,
        claimId: expect.stringMatching(/.+/),
        scope: "queued",
        queuedIds: ["long"],
      },
    ]);
    await waitFor(() => expect(attachedImages()).toHaveLength(1));
    expect(queueBar()).toBeNull();
  });

  it("撤回时刚好被读走或在别处处理了：不放回输入框，不报错，等快照来收", async () => {
    const error = vi.spyOn(toast, "error");
    await open();
    await send("先别动数据库");
    const withdraw = await button("撤回到输入框");
    host.muted = true;
    host.remove(requests(rpcMethods.runtimeSteer)[0].queuedId as string);
    fireEvent.click(withdraw);
    await act(async () => {});
    host.muted = false;
    host.publish();

    expect(paragraphs()).toEqual([""]);
    expect(queueBar()).toBeNull();
    expect(error).not.toHaveBeenCalled();
  });

  it("撤回的应答丢了：条目留着并说出来；再点用同一个领取号，内容拿得回来", async () => {
    const error = vi.spyOn(toast, "error");
    await open();
    await send("先别动数据库");
    // 执行端已经交出内容，应答没回来。
    answers.set(rpcMethods.runtimeCancelSteer, (p) => {
      host.cancelSteer(p);
      throw relayRequestTimeoutError();
    });
    fireEvent.click(await button("撤回到输入框"));

    await waitFor(() => expect(error).toHaveBeenCalledTimes(1));
    expect(row("先别动数据库")).toBeTruthy();
    expect(paragraphs()).toEqual([""]);

    answers.set(rpcMethods.runtimeCancelSteer, (p) => host.cancelSteer(p));
    fireEvent.click(await button("撤回到输入框"));
    await waitFor(() => expect(paragraphs()).toEqual(["先别动数据库"]));
    expect(
      new Set(requests(rpcMethods.runtimeCancelSteer).map((p) => p.claimId))
        .size,
    ).toBe(1);
    expect(queueBar()).toBeNull();
  });

  describe("断线时点的撤回，重连后自动核对", () => {
    /** 点撤回时断了线；`arrived` 是请求其实到了执行端。 */
    const withdrawOffline = async (arrived: boolean) => {
      vi.spyOn(toast, "error");
      const { connection } = await open();
      host.receive({ id: "a", text: "先别动数据库" });
      answers.set(rpcMethods.runtimeCancelSteer, (p) => {
        host.muted = true;
        if (arrived) host.cancelSteer(p);
        throw new RelayError(-1, "relay: 连接已断开");
      });
      fireEvent.click(await button("撤回到输入框"));
      await act(async () => {});
      await connection("reconnecting");
      expect(row("先别动数据库")).toBeTruthy();
      vi.mocked(toast.error).mockClear();
      answers.set(rpcMethods.runtimeCancelSteer, (p) => host.cancelSteer(p));
      return async () => {
        await connection("connected");
        host.muted = false;
        host.publish();
        await act(async () => {});
      };
    };
    const claimIds = () =>
      requests(rpcMethods.runtimeCancelSteer).map((p) => p.claimId);

    it("执行端已经交出来了：用同一个领取号要回，放进输入框", async () => {
      const reconnect = await withdrawOffline(true);
      await reconnect();

      await waitFor(() => expect(paragraphs()).toEqual(["先别动数据库"]));
      expect(new Set(claimIds()).size).toBe(1);
      expect(queueBar()).toBeNull();
    });

    it("期间在别处处理掉了：那一行消失，不放回输入框也不报错", async () => {
      const reconnect = await withdrawOffline(false);
      host.remove("a");
      await reconnect();

      await waitFor(() => expect(queueBar()).toBeNull());
      expect(paragraphs()).toEqual([""]);
      expect(toast.error).not.toHaveBeenCalled();
    });

    it("执行端还列着它：不替用户补撤，照常排着", async () => {
      const reconnect = await withdrawOffline(false);
      const asked = claimIds().length;
      await reconnect();

      expect(row("先别动数据库")).toBeTruthy();
      expect(claimIds()).toHaveLength(asked);
      expect(paragraphs()).toEqual([""]);
    });
  });

  it("撤回途中换了会话：不落进眼下的输入框，回到原会话时放进去", async () => {
    const { show } = await open();
    await send("先别动数据库");
    const cancel = pending(rpcMethods.runtimeCancelSteer);
    fireEvent.click(await button("撤回到输入框"));
    await show(OTHER);
    await cancel.accept();
    expect(paragraphs()).toEqual([""]);

    await show(CID);
    await waitFor(() => expect(paragraphs()).toEqual(["先别动数据库"]));
  });

  it("删除连点只发一次、不要内容；清空交给执行端按它此刻的队列", async () => {
    await open();
    await send("第一条");
    await send("第二条");
    const [first] = requests(rpcMethods.runtimeSteer).map((p) => p.queuedId);
    const remove = row("第一条").getByRole("button", {
      name: "删除这条排队消息",
    });
    fireEvent.click(remove);
    fireEvent.click(remove);
    await waitFor(() => expect(screen.queryByText("第一条")).toBeNull());
    expect(requests(rpcMethods.runtimeCancelSteer)).toEqual([
      {
        conversationId: CID,
        claimId: expect.any(String),
        scope: "queued",
        queuedIds: [first],
        discard: true,
      },
    ]);

    fireEvent.click(await button("清空排队消息"));
    await waitFor(() => expect(queueBar()).toBeNull());
    expect(requests(rpcMethods.runtimeCancelSteer).at(-1)).toEqual({
      conversationId: CID,
      claimId: expect.any(String),
      scope: "queued",
      discard: true,
    });
    expect(paragraphs()).toEqual([""]);
  });

  it("执行端说撤不掉的一条：照画，不摆撤回与删除", async () => {
    await open();
    host.receive({ id: "a", text: "已经交出去的", cancellable: false });

    expect(
      row("已经交出去的").getByRole("img", { name: "已送出，撤不回" }),
    ).toBeTruthy();
    expect(row("已经交出去的").queryAllByRole("button")).toEqual([]);
  });

  it("对端说这一条撤不了：锁在原位并挂上它的说明", async () => {
    await open();
    await send("先别动数据库");
    answers.set(rpcMethods.runtimeCancelSteer, () => {
      throw new RelayError(-32603, "这条已经撤不回了");
    });
    fireEvent.click(await button("撤回到输入框"));

    expect(
      await screen.findByRole("img", { name: "这条已经撤不回了" }),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "撤回到输入框" })).toBeNull();
    expect(paragraphs()).toEqual([""]);
  });
});

describe("未发送", () => {
  it("正常结束：没赶上的仍排着，等执行端接着送", async () => {
    await open();
    await send("做完再看这个");
    endTurn();

    expect(queueBar()).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(requests(rpcMethods.runtimeRun)).toHaveLength(0);
    expect(requests(rpcMethods.runtimeCancelSteer)).toHaveLength(0);
  });

  it("被停止：不论谁发的都进「未发送」，恢复时完整内容一起回到输入框", async () => {
    await open();
    await send("看这张图", "shot.png");
    host.receive({ id: "ctl", text: "脚本插的话" });
    host.interrupt();
    endTurn(stopped);

    const banner = await screen.findByRole("alert");
    expect(within(banner).getByText("看这张图")).toBeTruthy();
    expect(within(banner).getByText("脚本插的话")).toBeTruthy();
    // 执行端保管着，浏览器不再自己去撤。
    expect(requests(rpcMethods.runtimeCancelSteer)).toHaveLength(0);

    fireEvent.click(await button("恢复为草稿"));
    await waitFor(() =>
      expect(paragraphs()).toEqual(["看这张图", "", "脚本插的话"]),
    );
    await waitFor(() => expect(attachedImages()).toHaveLength(1));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(requests(rpcMethods.runtimeCancelSteer)).toMatchObject([
      { scope: "undelivered" },
    ]);
  });

  it("一个应答装不下：换新的领取号接着领，中途丢了应答从那一页重试", async () => {
    await open();
    host.pageSize = 1;
    host.change(() =>
      host.undelivered.push(
        { id: "a", text: "第一条" },
        { id: "b", text: "第二条" },
        { id: "c", text: "第三条" },
      ),
    );
    let calls = 0;
    answers.set(rpcMethods.runtimeCancelSteer, (p) => {
      const answer = host.cancelSteer(p);
      if (++calls === 2) throw relayRequestTimeoutError();
      return answer;
    });
    fireEvent.click(await button("恢复为草稿"));

    await waitFor(() =>
      expect(paragraphs()).toEqual(["第一条", "", "第二条", "", "第三条"]),
    );
    const claims = requests(rpcMethods.runtimeCancelSteer).map(
      (p) => p.claimId,
    );
    expect(claims).toHaveLength(4);
    expect(claims[1]).toBe(claims[2]);
    expect(new Set(claims).size).toBe(3);
  });

  it("分几页领、自动重试还没答完队列又变了：同一页要了两遍，内容也只放回一次", async () => {
    vi.spyOn(toast, "error");
    const { connection } = await open();
    host.pageSize = 1;
    host.change(() =>
      host.undelivered.push(
        { id: "a", text: "第一条" },
        { id: "b", text: "第二条" },
        { id: "c", text: "第三条" },
      ),
    );
    // 第一页到手；第二页执行端交了出来，应答丢了。
    let calls = 0;
    answers.set(rpcMethods.runtimeCancelSteer, (p) => {
      const answer = host.cancelSteer(p);
      if (++calls > 1) throw new RelayError(-1, "relay: 连接已断开");
      return answer;
    });
    fireEvent.click(await button("恢复为草稿"));
    await waitFor(() => expect(calls).toBe(3));

    const held: (() => void)[] = [];
    answers.set(rpcMethods.runtimeCancelSteer, async (p) => {
      await new Promise<void>((resolve) => held.push(resolve));
      return host.cancelSteer(p);
    });
    await connection("reconnecting");
    await connection("connected");
    host.receive({ id: "d", text: "别处发来的" });
    await waitFor(() => expect(held).toHaveLength(2));
    while (held.length > 0) {
      const now = held.splice(0);
      await act(async () => now.forEach((answer) => answer()));
    }

    expect(paragraphs()).toEqual(["第一条", "", "第二条"]);
    expect(host.undelivered.map((m) => m.id)).toEqual(["c"]);
  });

  it("已经摆进横幅的一条又被读走：从横幅摘掉", async () => {
    await open();
    host.change(() => host.undelivered.push({ id: "a", text: "其实读到了" }));
    expect(screen.getByRole("alert")).toBeTruthy();

    consumed("a");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("丢弃：执行端不交回内容，所有界面一起消失", async () => {
    await open();
    host.change(() => host.undelivered.push({ id: "a", text: "不要了" }));
    fireEvent.click(await button("丢弃"));

    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
    expect(requests(rpcMethods.runtimeCancelSteer)).toMatchObject([
      { scope: "undelivered", discard: true },
    ]);
    expect(paragraphs()).toEqual([""]);
  });

  it("点了停止之后对端才说没有在跑的一轮：留在「未发送」，不自己开新的一轮", async () => {
    const steer = pending(rpcMethods.runtimeSteer);
    await open();
    await send("这条别自己跑");
    pressStop();
    await steer.refuse(new RelayError(ErrCodeNoActiveTurn, "no active turn"));

    const banner = await screen.findByRole("alert");
    expect(within(banner).getByText("这条别自己跑")).toBeTruthy();
    expect(requests(rpcMethods.runtimeRun)).toHaveLength(0);
    expect(screen.queryByTestId("send-failure")).toBeNull();
  });

  it("发送途中那一轮出错收场：同样留在「未发送」", async () => {
    const steer = pending(rpcMethods.runtimeSteer);
    await open();
    await send("晚一步");
    endTurn({ stopErrMsg: "boom" });
    await steer.refuse(new RelayError(ErrCodeNoActiveTurn, "no active turn"));

    expect(
      within(await screen.findByRole("alert")).getByText("晚一步"),
    ).toBeTruthy();
    expect(requests(rpcMethods.runtimeRun)).toHaveLength(0);
  });
});

describe("断线与重启", () => {
  it("断线时留着最后看到的队列，重连后以执行端那一份为准", async () => {
    const { connection } = await open();
    host.receive({ id: "a", text: "断线前排的" });
    await connection("reconnecting");
    expect(row("断线前排的")).toBeTruthy();

    host.muted = true;
    host.remove("a");
    host.muted = false;
    await connection("connected");
    host.publish();
    expect(queueBar()).toBeNull();
  });

  it("应答丢了：仍显示正在发送，不挂失败气泡；重连后执行端列着它就接着排", async () => {
    const steer = pending(rpcMethods.runtimeSteer);
    const { connection } = await open();
    await send("说不清到没到");
    const [{ queuedId }] = requests(rpcMethods.runtimeSteer);
    await connection("reconnecting");
    await steer.refuse(new RelayError(-1, "relay: 连接已断开"));

    expect(
      row("说不清到没到").getByRole("img", { name: "正在发送…" }),
    ).toBeTruthy();
    expect(screen.queryByTestId("send-failure")).toBeNull();
    expect(requests(rpcMethods.runtimeRun)).toHaveLength(0);

    await connection("connected");
    host.receive({ id: queuedId as string, text: "说不清到没到" });
    expect(await button("撤回到输入框")).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("重连后队列里没有它：补齐的对话里有就是送达了，没有才列为未发送", async () => {
    const { connection } = await open();
    answers.set(rpcMethods.runtimeSteer, () => {
      throw new RelayError(-1, "relay: 连接已断开");
    });
    await send("送到了的");
    await send("没送到的");
    await connection("reconnecting");

    // 补齐回来之前不下结论。
    let caughtUp: () => void = () => {};
    client.catchUp.mockImplementation(
      () => new Promise<void>((resolve) => (caughtUp = resolve)),
    );
    await connection("connected");
    host.publish();
    await act(async () => {});
    expect(screen.queryByRole("alert")).toBeNull();

    event(8, { kind: "user_message", text: "送到了的" });
    await act(async () => caughtUp());
    const banner = await screen.findByRole("alert");
    expect(within(banner).getByText("没送到的")).toBeTruthy();
    expect(within(banner).queryByText("送到了的")).toBeNull();
    expect(queueBar()).toBeNull();
  });

  it("等应答超时而连接还在：再看一次执行端的队列，没有就按对话核对", async () => {
    const steer = pending(rpcMethods.runtimeSteer);
    await open();
    await send("石沉大海");
    await steer.refuse(relayRequestTimeoutError());

    expect(
      within(await screen.findByRole("alert")).getByText("石沉大海"),
    ).toBeTruthy();
  });

  it("桌面端说结果不明：等它的下一份队列，不拿手里那份下结论", async () => {
    const steer = pending(rpcMethods.runtimeSteer);
    await open();
    await send("转交途中断了");
    await steer.refuse(
      new RelayError(ErrCodeOutcomeUnknown, "outcome unknown"),
    );
    await act(async () => {});

    expect(
      row("转交途中断了").getByRole("img", { name: "正在发送…" }),
    ).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByTestId("send-failure")).toBeNull();
  });

  it("执行端重启：自己发的列为未发送，内容还在本页；别处发的不保留", async () => {
    await open();
    await send("重启前排的", "shot.png");
    host.receive({ id: "ctl", text: "脚本插的话" });
    host.restart();

    const banner = await screen.findByRole("alert");
    expect(within(banner).getByText("重启前排的")).toBeTruthy();
    expect(screen.queryByText("脚本插的话")).toBeNull();
    fireEvent.click(await button("恢复为草稿"));
    await waitFor(() => expect(paragraphs()).toEqual(["重启前排的"]));
    expect(await screen.findByAltText("shot.png")).toBeTruthy();
    expect(requests(rpcMethods.runtimeCancelSteer)).toHaveLength(0);
  });

  const stopKey = () =>
    within(screen.getByTestId("session-composer-band")).queryByRole("button", {
      name: "停止",
    });

  it("执行端重启后重连：那一轮已经不在跑，停止键跟着收起", async () => {
    const { connection } = await open();
    expect(stopKey()).toBeTruthy();
    await connection("reconnecting");
    lifecycleState = "interrupted";
    await connection("connected");

    await waitFor(() => expect(stopKey()).toBeNull());
  });

  it("重连后它还在跑：停止键一直都在", async () => {
    const { connection } = await open();
    await connection("reconnecting");
    await connection("connected");
    await act(async () => {});
    expect(stopKey()).toBeTruthy();
  });

  it.each([
    ["它还在跑：停止键留着", "running", true],
    ["它是断线期间开的、也随重启没了：照样收起", "interrupted", false],
  ])("问完之后又看到开了一轮，再问一次，%s", async (_, then, shown) => {
    const { connection } = await open();
    await connection("reconnecting");
    lifecycleState = "interrupted";
    let caughtUp: () => void = () => {};
    client.catchUp.mockImplementation(
      () => new Promise<void>((resolve) => (caughtUp = resolve)),
    );
    await connection("connected");
    act(() =>
      page.onAutonomousTurnStarted?.({
        conversationId: CID,
        trigger: "queued_message",
      } as never),
    );
    lifecycleState = then;
    client.catchUp.mockResolvedValue(undefined);
    await act(async () => caughtUp());
    if (shown) {
      await act(async () => {});
      expect(stopKey()).toBeTruthy();
    } else await waitFor(() => expect(stopKey()).toBeNull());
  });

  it("重连后马上发了一条、执行端还没应答：清单还说没在跑，也不把它收掉", async () => {
    lifecycleState = "idle";
    const { connection } = await open();
    await connection("reconnecting");
    const answerList = answers.get(rpcMethods.sessionList)!;
    let listed: () => void = () => {};
    answers.set(rpcMethods.sessionList, async (p) => {
      answers.set(rpcMethods.sessionList, answerList);
      await new Promise<void>((resolve) => (listed = resolve));
      return answerList(p);
    });
    const run = pending(rpcMethods.runtimeRun);
    await connection("connected");
    await send("重连后马上发的");
    // 应答之前提交位是「发送中」，这一轮在不在跑看头部。
    const running = () => screen.queryAllByText("运行中").length > 0;
    expect(running()).toBe(true);
    await act(async () => listed());
    await act(async () => {});
    expect(running()).toBe(true);

    lifecycleState = "running";
    await run.accept({});
    await act(async () => {});
    expect(running()).toBe(true);
    expect(stopKey()).toBeTruthy();
  });

  it("离开期间执行端重启、会话又接不回来：回来时按重启处理", async () => {
    const { show } = await open();
    await send("重启前排的");
    await show(OTHER);
    host.muted = true;
    host.restart();
    client.hostRunId = host.hostRunId;
    client.messageQueue.mockImplementation(() => undefined);
    try {
      await show(CID);
      expect(
        within(await screen.findByRole("alert")).getByText("重启前排的"),
      ).toBeTruthy();
    } finally {
      client.messageQueue.mockImplementation((id: string) =>
        id === CID ? host.frame().snapshot : undefined,
      );
    }
  });
});

describe("引擎为排队消息自开的一轮", () => {
  it("开轮帧清掉它回答的那几条，用户的话只画一遍，图片也在", async () => {
    await open();
    await send("看这张图", "shot.png");
    const [{ queuedId }] = requests(rpcMethods.runtimeSteer);
    event(1, { kind: "text_delta", text: "上一段回复" });
    endTurn({ seq: 2 });
    act(() =>
      page.onAutonomousTurnStarted?.({
        conversationId: CID,
        trigger: "queued_message",
        queued: [{ queuedId, text: "看这张图" }],
      } as never),
    );

    await waitFor(() => expect(queueBar()).toBeNull());
    event(3, { kind: "user_message", text: "看这张图" });
    event(4, {
      kind: "image",
      mediaType: "image/png",
      source: { inline: "AQID" },
    });
    event(5, { kind: "text_delta", text: "图里是登录页" });

    expect(await screen.findByText("图里是登录页")).toBeTruthy();
    expect(screen.getAllByText("看这张图")).toHaveLength(1);
    expect(
      Array.from(document.querySelectorAll("img")).filter(
        (img) => img.getAttribute("src") === "data:image/png;base64,AQID",
      ),
    ).toHaveLength(1);
    // 停止键回来了：这是正在跑的一轮。
    expect(
      within(screen.getByTestId("session-composer-band")).getByRole("button", {
        name: "停止",
      }),
    ).toBeTruthy();
  });

  it("收尾时写进来的注记画在那条消息下面，不当成新的一轮", async () => {
    await open();
    endTurn(stopped);
    event(7, {
      kind: "user_message",
      text: "停之前发的",
      note: "sent_before_stop",
    });

    expect(await screen.findByText("停之前发的")).toBeTruthy();
    expect(screen.getByText("停止前已送出，AI 之后可能会看到")).toBeTruthy();
    expect(
      within(screen.getByTestId("session-composer-band")).queryByRole(
        "button",
        { name: "停止" },
      ),
    ).toBeNull();
  });

  it("别处发来的一条只有图片：同样点亮在跑", async () => {
    lifecycleState = "idle";
    await open();
    event(1, {
      kind: "image",
      mediaType: "image/png",
      source: { inline: "AQID" },
      startsMessage: true,
    });

    await waitFor(() =>
      expect(
        within(screen.getByTestId("session-composer-band")).getByRole(
          "button",
          { name: "停止" },
        ),
      ).toBeTruthy(),
    );
  });
});

describe("手机", () => {
  it("操作收进一颗菜单，每一项写着文字", async () => {
    phone();
    await open();
    await send("先别动数据库");
    const menu = await button("操作");
    expect(menu.className).toContain("size-11");
    expect(screen.queryByRole("button", { name: "撤回到输入框" })).toBeNull();
    fireEvent.keyDown(menu, { key: "Enter" });

    expect(await screen.findByText("当前步骤结束后插入")).toBeTruthy();
    expect(
      screen.getAllByRole("menuitem").map((item) => item.textContent),
    ).toEqual(["改为完成后发送", "立即插入", "撤回到输入框", "删除"]);
    fireEvent.click(screen.getByRole("menuitem", { name: "改为完成后发送" }));
    await waitFor(() =>
      expect(requests(rpcMethods.runtimeSteer)[1]).toMatchObject({
        mode: "after_turn",
        changeMode: true,
      }),
    );
  });

  it("停止后没送达的图文从执行端领回、自动放回输入框，只放一遍", async () => {
    phone();
    await open();
    await send("看这张图", "shot.png");
    host.interrupt();
    endTurn(stopped);

    await waitFor(() => expect(paragraphs()).toEqual(["看这张图"]));
    expect(screen.getByText("1 条插话没送到，已放回输入框")).toBeTruthy();
    expect(host.undelivered).toEqual([]);
    host.publish();
    await act(async () => {});
    expect(paragraphs()).toEqual(["看这张图"]);
    expect(attachedImages()).toHaveLength(1);
    expect(requests(rpcMethods.runtimeCancelSteer)).toHaveLength(1);
  });

  it("只自动放回本页发出的；别处发来的摆横幅，由用户决定", async () => {
    phone();
    await open();
    await send("手机上发的");
    host.receive({ id: "ctl", text: "脚本插的话" });
    host.interrupt();

    await waitFor(() => expect(paragraphs()).toEqual(["手机上发的"]));
    const banner = await screen.findByRole("alert");
    expect(within(banner).getByText("脚本插的话")).toBeTruthy();
    expect(within(banner).queryByText("手机上发的")).toBeNull();
    expect(host.undelivered.map((m) => m.id)).toEqual(["ctl"]);

    fireEvent.click(await button("恢复为草稿"));
    await waitFor(() =>
      expect(paragraphs().filter(Boolean)).toEqual([
        "手机上发的",
        "脚本插的话",
      ]),
    );
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("刷新之后仍认得哪些是本页发的，照样自动放回", async () => {
    phone();
    sessionStorage.setItem(`agentre:own-queued:${CID}`, JSON.stringify(["a"]));
    host.undelivered.push({ id: "a", text: "刷新前发的" });
    await open();

    await waitFor(() => expect(paragraphs()).toEqual(["刷新前发的"]));
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("没领成：不反复重试，改为横幅由用户处理", async () => {
    phone();
    const error = vi.spyOn(toast, "error");
    await open();
    await send("没领回来的");
    answers.set(rpcMethods.runtimeCancelSteer, () => {
      throw new RelayError(-32603, "磁盘写满了");
    });
    host.interrupt();

    expect(
      within(await screen.findByRole("alert")).getByText("没领回来的"),
    ).toBeTruthy();
    host.publish();
    await act(async () => {});
    expect(requests(rpcMethods.runtimeCancelSteer)).toHaveLength(1);
    expect(error).toHaveBeenCalledTimes(1);
  });
});

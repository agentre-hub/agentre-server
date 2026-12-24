/**
 * 运行中发消息：送出、排队条上的操作、轮末与停止的去向，以及引擎为排队消息自开的一轮
 * （规格 agentre 2026-12-23-running-message-delivery）。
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
  ErrCodeSteerNotFound,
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
import { RelayError } from "@/lib/relayClient";

vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  api: vi.fn(),
}));
vi.mock("@/hooks/use-relay", () => ({ useRelayChannel: vi.fn() }));
vi.mock("@/hooks/use-account-channel", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/use-account-channel")>()),
  useAccountChannel: () => {},
}));

const CID = "11111111-1111-7111-8111-111111111111";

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
};

const originalMatchMedia = window.matchMedia;

beforeEach(async () => {
  await i18n.changeLanguage("zh-CN");
  resetLiveTurns();
  client.request.mockClear();
  lifecycleState = "running";
  answers = new Map<AnyRpcMethod, (p: Record<string, unknown>) => unknown>([
    [
      rpcMethods.sessionList,
      () => ({
        sessions: [
          {
            conversationId: CID,
            title: "重构登录页",
            cwd: "/home/agent/proj",
            backendType: "claudecode",
            lifecycleState,
            latestSeq: 0,
          },
        ],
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
    [
      rpcMethods.runtimeSteer,
      (p) => ({
        queuedId: p.queuedId,
        mode: p.mode || "insert",
        state: p.mode === "after_turn" ? "after_turn" : "waiting_step",
        cancellable: true,
        canSendNow: true,
      }),
    ],
    [rpcMethods.runtimeCancelSteer, (p) => ({ removed: [p.queuedId] })],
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
        ],
      };
    throw new Error("unexpected: " + path);
  });
  vi.mocked(useRelayChannel).mockImplementation((_target, opts) => {
    page = opts ?? {};
    return {
      client: client as never,
      relayState: "connected",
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

async function open() {
  render(
    <MemoryRouter initialEntries={[`/chat/${CID}`]}>
      <ThemeProvider>
        <SessionDetailView deviceId={1} conversationId={CID} form="page" />
      </ThemeProvider>
    </MemoryRouter>,
  );
  await waitFor(() =>
    expect(editor().getAttribute("contenteditable")).toBe("true"),
  );
  await waitFor(() => expect(client.catchUp).toHaveBeenCalled());
  await act(async () => {});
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

const queueBar = () => screen.queryByRole("region", { name: "排队中的消息" });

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

describe("运行中发送", () => {
  it("文字与图片直接排队，不选送达方式；排队条写明会怎么送达", async () => {
    await open();
    await send("看这张图", "shot.png");

    await waitFor(() =>
      expect(requests(rpcMethods.runtimeSteer)).toHaveLength(1),
    );
    const [sent] = requests(rpcMethods.runtimeSteer);
    expect(sent).toMatchObject({
      conversationId: CID,
      text: "看这张图",
      userBlocks: [pngBlock],
    });
    expect(sent).not.toHaveProperty("mode");
    expect(requests(rpcMethods.runtimeRun)).toHaveLength(0);
    expect(screen.queryByTestId("send-failure")).toBeNull();

    const bar = within(queueBar()!);
    expect(bar.getByText("看这张图")).toBeTruthy();
    expect(bar.getByRole("img", { name: "1 张图片" })).toBeTruthy();
    expect(await button("当前步骤结束后插入，点击改为完成后发送")).toBeTruthy();
    expect(paragraphs()).toEqual([""]);
    expect(screen.queryByAltText("shot.png")).toBeNull();
  });

  it("只有图片也能发", async () => {
    await open();
    await send("", "a.png", "b.png");

    await waitFor(() =>
      expect(requests(rpcMethods.runtimeSteer)[0]).toMatchObject({
        text: "",
        userBlocks: [pngBlock, pngBlock],
      }),
    );
    expect(within(queueBar()!).getByText("2 张图片")).toBeTruthy();
  });

  it("能力按这条会话问；当前轮收不了图片的引擎，带图的一条写明完成后发送", async () => {
    answers.set(rpcMethods.runtimeCapabilities, () => ({
      capabilities: [],
      delivery: { ...claude, imagesMidTurn: false },
    }));
    answers.set(rpcMethods.runtimeSteer, (p) => ({
      queuedId: p.queuedId,
      mode: "after_turn",
      state: "after_turn",
      cancellable: true,
      canSendNow: true,
    }));
    await open();
    expect(requests(rpcMethods.runtimeCapabilities)).toContainEqual({
      backendType: "claudecode",
      conversationId: CID,
    });
    await send("看图", "shot.png");

    expect(
      await screen.findByRole("img", {
        name: "图片插不进当前轮，完成后发送",
      }),
    ).toBeTruthy();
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
    answers.set(rpcMethods.runtimeSteer, () => {
      throw new RelayError(ErrCodeNoActiveTurn, "no active turn");
    });
    await open();
    await send("继续", "shot.png");

    await waitFor(() =>
      expect(requests(rpcMethods.runtimeRun)[0]).toMatchObject({
        userText: "继续",
        userBlocks: [pngBlock],
      }),
    );
    expect(queueBar()).toBeNull();
  });

  it("图片太大被对端拒收：与开新一轮时同一句说法，图文都留着", async () => {
    const refusal = "attachments exceed the 6990506 byte budget";
    answers.set(rpcMethods.runtimeSteer, () => {
      throw new RelayError(-32602, refusal);
    });
    answers.set(rpcMethods.runtimeRun, () => {
      throw new RelayError(-32603, "busy");
    });
    await open();
    await send("看图", "shot.png");

    const bubble = await screen.findByTestId("send-failure");
    expect(bubble.dataset.failureKind).toBe("rejected");
    expect(bubble.textContent).toContain(refusal);
    expect(within(bubble).getByAltText("shot.png")).toBeTruthy();
    expect(queueBar()).toBeNull();
  });
});

describe("排队条上的操作", () => {
  it("点行首图标改为完成后发送：带编号与 changeMode，图标随新回执变", async () => {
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
    let settle: (value: unknown) => void = () => {};
    await open();
    await send("看这里");
    const now = await button("立即插入");
    answers.set(
      rpcMethods.runtimeSteer,
      () => new Promise((resolve) => (settle = resolve)),
    );
    fireEvent.click(now);
    fireEvent.click(now);
    await act(async () => {});

    expect(
      requests(rpcMethods.runtimeSteer).filter((p) => p.changeMode),
    ).toEqual([expect.objectContaining({ mode: "now" })]);
    await act(async () =>
      settle({ mode: "now", state: "sent", cancellable: false }),
    );
    expect(screen.queryByRole("button", { name: "立即插入" })).toBeNull();
  });

  it("命令会被中止的引擎写「停止当前步骤并发送」", async () => {
    answers.set(rpcMethods.runtimeCapabilities, () => ({
      capabilities: [],
      delivery: { ...claude, nowKeepsCommands: false },
    }));
    await open();
    await send("看这里");
    expect(await button("停止当前步骤并发送")).toBeTruthy();
  });

  it("撤回：对端确认之后文字和图片一起回到输入框，接在草稿后面", async () => {
    await open();
    await send("看这张图", "shot.png");
    act(() => editor().editor?.commands.setContent("<p>还没写完</p>"));
    fireEvent.click(await button("撤回到输入框"));

    await waitFor(() =>
      expect(paragraphs()).toEqual(["还没写完", "", "看这张图"]),
    );
    expect(await screen.findByAltText("shot.png")).toBeTruthy();
    expect(queueBar()).toBeNull();
  });

  it("撤回或改方式时刚好被读走：不放回输入框，锁住等它进转录", async () => {
    await open();
    await send("先别动数据库");
    answers.set(rpcMethods.runtimeCancelSteer, () => {
      throw new RelayError(ErrCodeSteerNotFound, "steer not found");
    });
    fireEvent.click(await button("撤回到输入框"));

    expect(
      await screen.findByRole("img", { name: "已送出，撤不回" }),
    ).toBeTruthy();
    expect(paragraphs()).toEqual([""]);
    // 没有等来消费事件（别的设备撤的）：这一轮不论怎么结束都不算没送达。
    endTurn();
    await waitFor(() => expect(queueBar()).toBeNull());
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("断线没说成的撤回：放开还能再点，并说出来", async () => {
    const error = vi.spyOn(toast, "error");
    await open();
    await send("先别动数据库");
    answers.set(rpcMethods.runtimeCancelSteer, () => {
      throw new RelayError(-1, "relay: 请求超时");
    });
    fireEvent.click(await button("撤回到输入框"));

    await waitFor(() => expect(error).toHaveBeenCalledTimes(1));
    expect(((await button("撤回到输入框")) as HTMLButtonElement).disabled).toBe(
      false,
    );
  });

  it("删除连点只发一次；清空带空编号，按对端说的移除", async () => {
    await open();
    await send("第一条");
    await send("第二条");
    const [first, second] = requests(rpcMethods.runtimeSteer).map(
      (p) => p.queuedId as string,
    );
    const [remove] = await screen.findAllByRole("button", {
      name: "删除这条排队消息",
    });
    fireEvent.click(remove);
    fireEvent.click(remove);
    await waitFor(() => expect(screen.queryByText("第一条")).toBeNull());
    expect(requests(rpcMethods.runtimeCancelSteer)).toEqual([
      { conversationId: CID, queuedId: first },
    ]);

    answers.set(rpcMethods.runtimeCancelSteer, () => ({ removed: [second] }));
    fireEvent.click(await button("清空排队消息"));
    await waitFor(() => expect(queueBar()).toBeNull());
    expect(requests(rpcMethods.runtimeCancelSteer).at(-1)).toEqual({
      conversationId: CID,
      queuedId: "",
    });
  });
});

describe("一轮结束与停止", () => {
  it("正常结束：没赶上的仍排着，等执行端接着送", async () => {
    await open();
    await send("做完再看这个");
    await button("撤回到输入框");
    endTurn();

    expect(queueBar()).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(requests(rpcMethods.runtimeRun)).toHaveLength(0);
  });

  it("被停止：没送达的图文进「未发送」，恢复时一起回到输入框", async () => {
    await open();
    await send("看这张图", "shot.png");
    await button("撤回到输入框");
    endTurn(stopped);

    const banner = await screen.findByRole("alert");
    expect(within(banner).getByText("看这张图")).toBeTruthy();
    fireEvent.click(await button("恢复为草稿"));
    await waitFor(() => expect(paragraphs()).toEqual(["看这张图"]));
    expect(await screen.findByAltText("shot.png")).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("点了停止之后对端才说没有在跑的一轮：留在「未发送」，不自己开新的一轮", async () => {
    let refuse: (err: unknown) => void = () => {};
    answers.set(
      rpcMethods.runtimeSteer,
      () => new Promise((_, reject) => (refuse = reject)),
    );
    await open();
    await send("这条别自己跑");
    fireEvent.click(
      within(screen.getByTestId("session-composer-band")).getByRole("button", {
        name: "停止",
      }),
    );
    await act(async () =>
      refuse(new RelayError(ErrCodeNoActiveTurn, "no active turn")),
    );

    const banner = await screen.findByRole("alert");
    expect(within(banner).getByText("这条别自己跑")).toBeTruthy();
    expect(requests(rpcMethods.runtimeRun)).toHaveLength(0);
    expect(screen.queryByTestId("send-failure")).toBeNull();
  });

  it("应答比出错收场晚到：交还用户的同时撤掉执行端那一份", async () => {
    let accept: (value: unknown) => void = () => {};
    answers.set(
      rpcMethods.runtimeSteer,
      () => new Promise((resolve) => (accept = resolve)),
    );
    await open();
    await send("晚一步");
    endTurn({ stopErrMsg: "boom" });
    await act(async () =>
      accept({ queuedId: "host-1", mode: "insert", cancellable: true }),
    );

    expect(
      within(await screen.findByRole("alert")).getByText("晚一步"),
    ).toBeTruthy();
    await waitFor(() =>
      expect(requests(rpcMethods.runtimeCancelSteer)).toEqual([
        { conversationId: CID, queuedId: "host-1" },
      ]),
    );
    // 执行端其实已经读走了它：横幅跟着收起。
    consumed("host-1");
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  });

  it("应答与出错收场挤在同一次渲染里：照样撤掉执行端那一份", async () => {
    let accept: (value: unknown) => void = () => {};
    answers.set(
      rpcMethods.runtimeSteer,
      () => new Promise((resolve) => (accept = resolve)),
    );
    await open();
    await send("挤在一起");
    const onRunResultDone = page.onRunResultDone;
    await act(async () => {
      accept({ queuedId: "host-1", mode: "insert", cancellable: true });
      await new Promise((resolve) => setTimeout(resolve));
      onRunResultDone?.({ conversationId: CID, stopErrMsg: "boom" } as never);
    });

    expect(
      within(await screen.findByRole("alert")).getByText("挤在一起"),
    ).toBeTruthy();
    expect(requests(rpcMethods.runtimeCancelSteer)).toEqual([
      { conversationId: CID, queuedId: "host-1" },
    ]);
  });

  it("「已取走」在断线期间错过：会话闲下来之后不再挂着", async () => {
    await open();
    await send("先别动数据库");
    await button("撤回到输入框");
    lifecycleState = "idle";
    endTurn();

    await waitFor(() => expect(queueBar()).toBeNull());
    expect(screen.queryByRole("alert")).toBeNull();
  });
});

describe("引擎为排队消息自开的一轮", () => {
  it("开轮帧清掉它回答的那几条，用户的话只画一遍，图片也在", async () => {
    await open();
    await send("看这张图", "shot.png");
    await button("撤回到输入框");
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

  it("停止后没送达的图文自动放回输入框，只放一遍", async () => {
    phone();
    let accept: (value: unknown) => void = () => {};
    answers.set(
      rpcMethods.runtimeSteer,
      () => new Promise((resolve) => (accept = resolve)),
    );
    await open();
    await send("看这张图", "shot.png");
    endTurn(stopped);

    await waitFor(() => expect(paragraphs()).toEqual(["看这张图"]));
    // 执行端换了编号的应答这时才到：不能当成新的一条再放一遍。
    await act(async () => accept({ queuedId: "host-1", cancellable: true }));
    expect(paragraphs()).toEqual(["看这张图"]);
    expect(screen.getAllByAltText("shot.png")).toHaveLength(1);
    expect(screen.getByText("1 条插话没送到，已放回输入框")).toBeTruthy();
  });
});

/**
 * 贴在一条消息上的图,从按下发送到它落地为止,一路都还在。
 *
 * 发送这条路上有三处会把用户刚贴的图弄丢,而三处都**不报错**:
 *
 *   1. 重连期间排的那一条(决策 6)只排了 `body` 一个字符串,连上之后重发的那条是
 *      纯文本 —— 图在排队那一瞬间就没了;
 *   2. 任何一次发送失败,失败气泡(决策 7)只留文本。而输入框在提交那一刻已经被
 *      `ChatComposer` 清空,图既不在气泡里、也不在输入框里,那颗「重发」发出去的
 *      是一条**和用户写的不一样**的消息;
 *   3. 选路回落（以为闲着、其实在跑）只带着文字换到 `runtime.steer`:图静默丢了,
 *      这次发送却报成功。
 *
 * 三条的判据都是同一句:**用户贴的东西,和他写的字一样重要**。
 */
import {
  act,
  renderHook,
  render,
  screen,
  within,
} from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { encodeRpcMethodRequest, rpcMethods } from "@agentre-hub/agentre-wire";
import type { SessionSummary } from "@agentre-hub/agentre-wire";

import { RelayError, RequestTimeoutMs } from "@/lib/relayClient";

import "@/i18n";
import PendingSendBubble from "@/components/session/PendingSendBubble";
import SendFailureBubble from "@/components/session/SendFailureBubble";
import { edgeClasses } from "./helpers/edge-classes";
import {
  useSessionSend,
  useTurnActivity,
} from "@/components/session/useSessionSend";
import { useSteerQueue } from "@/components/session/useSteerQueue";
import type { SessionViewStatus } from "@/lib/sessionView";

const summary = {
  conversationId: "A",
  title: "重构登录页",
  agentSyncId: "ag-1",
  cwd: "/home/agent/proj",
  backendType: "claudecode",
  lifecycleState: "idle",
} as unknown as SessionSummary;

const relayTicket = {
  peerFingerprint: "fp-web",
  clientName: "Browser",
  accessToken: "t",
  expiresAt: Date.now() + 120_000,
};

const client = { request: vi.fn(), catchUp: vi.fn(async () => {}) };

/** 一张 1×3 字节的假 png,`inline` 那一半是 base64 的 `AQID`。 */
const shot = {
  dataUrl: "data:image/png;base64,AQID",
  mediaType: "image/png",
  name: "shot.png",
};

/** 这一份就是 `runtime.run` 上该出现的那一块。 */
const shotBlock = {
  type: "image",
  data: new TextEncoder().encode(
    JSON.stringify({ media_type: "image/png", source: { inline: "AQID" } }),
  ),
};

function useSend(status: SessionViewStatus) {
  const turn = useTurnActivity("A");
  // 队列是这一屏本地的乐观状态，走 steer 的那条路会往里挂条目；这几条用例测的是
  // 发送本身，真接一只就够（不桩它，免得漏掉「chip 没挂上」这类回归）。
  const steerQueue = useSteerQueue();
  const send = useSessionSend({
    did: 1,
    sid: "A",
    originProp: undefined,
    status,
    summary,
    relayTicket: relayTicket as never,
    clientRef: { current: client as never },
    originRef: { current: undefined },
    turn,
    effectiveTarget: { providerKey: "", modelKey: "" },
    effectivePermissionMode: "default",
    setPinnedAgentredUnavailable: () => {},
    steerQueue,
  });
  return { turn, send };
}

/** 这几次 `runtime.run` 各自带的 `userBlocks`。 */
function runBlocks(): unknown[] {
  return client.request.mock.calls
    .filter(([method]) => method === rpcMethods.runtimeRun)
    .map(([, params]) => (params as Record<string, unknown>).userBlocks);
}

/** 两个数与 `pkg/wire/wirelimits` 同值：一帧载荷的上限，一条消息附件原始字节的总量上限。 */
const MaxPayloadBytes = 10_485_760;
const MaxAttachmentBytes = 6_990_506;

beforeEach(() => {
  client.request.mockReset();
});

describe("发送路径上的附件", () => {
  it("Given 发送失败, When 那条落进失败气泡, Then 图跟着字一起留在气泡里", async () => {
    client.request.mockRejectedValue(new Error("boom"));
    const { result } = renderHook(() => useSend("connected"));

    await act(async () => {
      await result.current.send.sendMessage({
        text: "这张图哪里不对",
        images: [shot],
      });
    });

    // 字留下了、图没留下的话,「重发」发出去的是另一条消息 —— 而用户看着屏幕上
    // 那条以为自己重发的是刚写的那条。
    expect(result.current.send.failedSends[0]).toMatchObject({
      text: "这张图哪里不对",
      images: [shot],
    });
  });

  it("Given 重发一条带图的失败消息, When 它发出去, Then 图还在这一次 run 上", async () => {
    client.request.mockRejectedValueOnce(new Error("boom"));
    const { result } = renderHook(() => useSend("connected"));

    await act(async () => {
      await result.current.send.sendMessage({
        text: "这张图哪里不对",
        images: [shot],
      });
    });
    client.request.mockResolvedValue({});
    const failure = result.current.send.failedSends[0];
    await act(async () => {
      await result.current.send.retryFailedSend(failure);
    });

    expect(runBlocks()).toEqual([[shotBlock], [shotBlock]]);
    expect(result.current.send.failedSends).toEqual([]);
  });

  it("Given 重连期间发一条带图的, When 连接回来, Then 排着的那条把图一起发出去", async () => {
    client.request.mockResolvedValue({});
    const { result, rerender } = renderHook(
      ({ status }) => useSend(status as SessionViewStatus),
      { initialProps: { status: "reconnecting" as SessionViewStatus } },
    );

    await act(async () => {
      await result.current.send.sendMessage({
        text: "这张图哪里不对",
        images: [shot],
      });
    });
    // 排着队时一帧都不该发出去（决策 6）。
    expect(client.request).not.toHaveBeenCalled();

    await act(async () => {
      rerender({ status: "connected" as SessionViewStatus });
    });

    expect(runBlocks()).toEqual([[shotBlock]]);
  });

  it("Given 这一轮其实在跑而 run 被拒, When 回落去 steer, Then 图跟着一起排进去", async () => {
    client.request.mockImplementation(async (method) => {
      // 对端说「这条会话已经在跑了」——一个正经的 peer 错误码,归 rejected。
      if (method === rpcMethods.runtimeRun) {
        throw new RelayError(-32001, "a turn is already running");
      }
      return { queuedId: "q-1", cancellable: true };
    });
    const { result } = renderHook(() => useSend("connected"));

    await act(async () => {
      await result.current.send.sendMessage({
        text: "这张图哪里不对",
        images: [shot],
      });
    });

    expect(
      client.request.mock.calls.find(
        ([method]) => method === rpcMethods.runtimeSteer,
      )?.[1],
    ).toMatchObject({ text: "这张图哪里不对", userBlocks: [shotBlock] });
    expect(result.current.send.failedSends).toEqual([]);
  });

  /*
    中继一帧的上限管的是整条连接：超了不是这一次发送失败，而是 socket 被拆、所有会话
    一起重连。输入框按附件总量封顶（MaxAttachmentBytes），这里守的是：封顶的那一条编成
    插话之后仍装得进一帧，等应答的上限也按体积放宽。
  */
  it("Given 附件用满预算, When 运行中发出, Then 装得进中继的一帧,等应答的上限放宽", async () => {
    client.request.mockResolvedValue({ queuedId: "q-1", cancellable: true });
    const { result } = renderHook(() => useSend("connected"));
    act(() => result.current.turn.markTurnActive(true));
    const inline = "A".repeat(Math.ceil((MaxAttachmentBytes * 4) / 3));
    await act(async () => {
      await result.current.send.sendMessage({
        text: "全在这了",
        images: [{ ...shot, dataUrl: `data:image/png;base64,${inline}` }],
      });
    });

    const [method, params, options] = client.request.mock.calls.find(
      ([m]) => m === rpcMethods.runtimeSteer,
    )!;
    expect(
      encodeRpcMethodRequest(1n, method, params).byteLength,
    ).toBeLessThanOrEqual(MaxPayloadBytes);
    expect(options.timeoutMs).toBeGreaterThan(RequestTimeoutMs);
  });

  it("Given 没带图, When run 被拒, Then 回落去 steer 这条路一如从前", async () => {
    client.request.mockImplementation(async (method) => {
      if (method === rpcMethods.runtimeRun) {
        throw new RelayError(-32001, "a turn is already running");
      }
      return { queuedId: "q-1", cancellable: true };
    });
    const { result } = renderHook(() => useSend("connected"));

    await act(async () => {
      await result.current.send.sendMessage({ text: "只有文字" });
    });

    expect(
      client.request.mock.calls.filter(
        ([method]) => method === rpcMethods.runtimeSteer,
      ),
    ).toHaveLength(1);
    expect(result.current.send.failedSends).toEqual([]);
  });

  /**
   * 一条消息在屏幕上只该有一个去处。
   *
   * 「重发失败时**原地更新**那一条」是这条流的既定规矩（决策 7 的注释里写着:同一段
   * 字在流里出现两次只会让人以为自己发了两遍）。而 `sendMessage` 里那两档「一帧都
   * 没发出去」的早退 —— 重连排队与「还没就绪」—— 都没有把 `replacing` 往下传:
   * 从一条失败气泡上按「重发」而这时连接正在重连,那一条会被排进队,**同时**原来
   * 那条气泡还留在流里。同一条消息于是同时以两个身份摆在屏幕上,一个说排着队、
   * 一个说没发出去,而它们其实是同一条。
   */
  it("Given 从失败气泡重发, When 这时正在重连, Then 它排进队而不是另外再留一条旧气泡", async () => {
    client.request.mockRejectedValue(new Error("boom"));
    const { result, rerender } = renderHook(
      ({ status }) => useSend(status as SessionViewStatus),
      { initialProps: { status: "connected" as SessionViewStatus } },
    );

    await act(async () => {
      await result.current.send.sendMessage({ text: "这张图哪里不对" });
    });
    const failure = result.current.send.failedSends[0];
    expect(failure).toBeTruthy();

    rerender({ status: "reconnecting" as SessionViewStatus });
    await act(async () => {
      await result.current.send.retryFailedSend(failure);
    });

    expect(result.current.send.pendingSend).toMatchObject({
      text: "这张图哪里不对",
    });
    expect(result.current.send.failedSends).toEqual([]);
  });
});

describe("排队与失败那两条气泡里的附件", () => {
  it("Given 一条带图的排着队, When 渲染气泡, Then 图摆在字旁边", () => {
    render(
      <PendingSendBubble
        text="这张图哪里不对"
        images={[shot]}
        onCancel={() => {}}
      />,
    );

    const row = screen.getByTestId("send-pending");
    expect(within(row).getByAltText("shot.png").getAttribute("src")).toBe(
      shot.dataUrl,
    );
    // 「还没出去」靠时钟与那行标题说，气泡与缩略图都不再描边（无边框改版）。
    expect(edgeClasses(row)).toEqual([]);
  });

  it("Given 一条带图的没发出去, When 渲染气泡, Then 图摆在字旁边", () => {
    render(
      <SendFailureBubble
        failure={{
          id: "f1",
          text: "这张图哪里不对",
          kind: "notSent",
          images: [shot],
        }}
        onRetry={() => {}}
        onDiscard={() => {}}
      />,
    );

    const row = screen.getByTestId("send-failure");
    expect(within(row).getByAltText("shot.png").getAttribute("src")).toBe(
      shot.dataUrl,
    );
    // 红底说「没发出去」，气泡与缩略图都不再描边（无边框改版）。
    expect(edgeClasses(row)).toEqual([]);
  });
});

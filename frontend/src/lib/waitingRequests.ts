/**
 * 向一台设备问「这条对话此刻在等哪几件事」，给不打开对话的地方用（待处理卡片）。
 */
import { rpcMethods } from "@agentre-hub/agentre-wire";
import type { MessageShape } from "@bufbuild/protobuf";
import type { AttentionDetail } from "@agentre-hub/agentre-ui";

import { disconnected, type RelayClient } from "@/lib/relayClient";
import { acquireRelayClient, type RelayLease } from "@/lib/relayClientPool";
import { machineTarget } from "@/lib/relayTarget";

type Response = MessageShape<typeof rpcMethods.sessionPendingWaiters.response>;

/** 能在卡片里当场处理的一次请求。 */
export type WaitingRequest = Extract<
  AttentionDetail,
  { kind: "permission" | "question" }
>;

/** 到点或上一级取消时中止。到点由这里自己放弃，见 readWaitingRequests。 */
export function deadline(
  ms: number,
  parent?: AbortSignal,
): { signal: AbortSignal; clear(): void } {
  const own = new AbortController();
  const abort = () => own.abort();
  const timer = setTimeout(abort, ms);
  if (parent?.aborted) abort();
  parent?.addEventListener("abort", abort);
  return {
    signal: own.signal,
    clear: () => {
      clearTimeout(timer);
      parent?.removeEventListener("abort", abort);
    },
  };
}

/** 中止时立刻以「连接未就绪」收场；`late` 收拾之后才到的结果。 */
function untilAborted<T>(
  promise: Promise<T>,
  signal: AbortSignal,
  late?: (value: T) => void,
): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const abort = () => reject(disconnected());
    if (signal.aborted) abort();
    else signal.addEventListener("abort", abort, { once: true });
    promise.then(
      (value) => {
        signal.removeEventListener("abort", abort);
        if (signal.aborted) late?.(value);
        else resolve(value);
      },
      (err: unknown) => {
        signal.removeEventListener("abort", abort);
        reject(err as Error);
      },
    );
  });
}

/**
 * 借一条到这台设备的通道，等它真的能发请求了再交出。
 *
 * 不用池子自己的 waitForConnect：它等的是**首次**握手，回到前台、连接正在重拨的那一下
 * 会当场交出一条还发不了请求的通道。
 */
export async function connectDevice(
  fingerprint: string,
  signal: AbortSignal,
): Promise<RelayLease> {
  let refused = false;
  let changed = () => {};
  const lease = await untilAborted(
    acquireRelayClient(
      machineTarget(fingerprint),
      {
        onStateChange: () => changed(),
        onHandshakeRejected: () => {
          refused = true;
          changed();
        },
      },
      { waitForConnect: false },
    ),
    signal,
    (late) => late.release(),
  );
  const { client } = lease;
  // 上一位使用方留下的死通道（被服务端单独关掉）不会自己回来。
  if (client.state === "disconnected") client.reopen().catch(() => {});
  try {
    await untilAborted(
      new Promise<void>((resolve, reject) => {
        changed = () => {
          if (client.state === "connected") resolve();
          else if (refused || client.state === "signedOut")
            reject(disconnected());
        };
        changed();
      }),
      signal,
    );
    return lease;
  } catch (err) {
    lease.release();
    throw err;
  }
}

/**
 * 这条对话此刻在等的请求，授权在前、提问在后（与 `waiterBlocks` 同一顺序）。
 *
 * 到点由 `signal` 放弃，不给 timeoutMs：客户端自己的超时会记到整条账号连接头上，
 * 连着两次就换 socket —— 一台慢设备不该断掉别的设备。
 */
export async function readWaitingRequests(
  client: RelayClient,
  target: { conversationId: string; peerFingerprint?: string },
  signal: AbortSignal,
): Promise<WaitingRequest[]> {
  const response = await untilAborted(
    client.request(rpcMethods.sessionPendingWaiters, target, { signal }),
    signal,
  );
  return waitingRequestsOf(response).filter((r) => r.requestId);
}

/** 机器回的待决清单 → 界面用的形状，一条不少（没带请求号的也在）。 */
export function waitingRequestsOf(response: Response): WaitingRequest[] {
  return [
    ...response.toolPermissions.map(toPermission),
    ...response.askUserQuestions.map(toQuestion),
  ];
}

function toPermission(p: Response["toolPermissions"][number]): WaitingRequest {
  return {
    kind: "permission",
    requestId: p.requestId,
    toolName: p.toolName,
    toolInput: toolInputOf(p.input),
  };
}

/** 认不出形状的入参原样摆出来：看不见要执行什么就让人批，比难看更糟。 */
function toolInputOf(raw: Uint8Array): Record<string, unknown> {
  if (raw.byteLength === 0) return {};
  const text = new TextDecoder().decode(raw);
  let value: unknown = text;
  try {
    value = JSON.parse(text);
  } catch {
    // 不是 JSON：按原文。
  }
  if (value === null) return {};
  return typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : { input: value };
}

function toQuestion(a: Response["askUserQuestions"][number]): WaitingRequest {
  return {
    kind: "question",
    requestId: a.requestId,
    // 标量在线上没有「缺席」：零值不落键，与事件流归约出来的同形。
    questions: a.questions.map((q) => ({
      ...(q.id ? { id: q.id } : {}),
      question: q.question,
      ...(q.header ? { header: q.header } : {}),
      ...(q.multiSelect ? { multiSelect: true } : {}),
      ...(q.isOther ? { isOther: true } : {}),
      ...(q.isSecret ? { isSecret: true } : {}),
      ...(q.disallowOther ? { disallowOther: true } : {}),
      options: q.options.map((o) => ({
        label: o.label,
        ...(o.description ? { description: o.description } : {}),
      })),
    })),
  };
}

/** 排队条背后的动作：规则归共享包的 `messageQueueActions`，这里接上中继 RPC。 */
import {
  applyQueueSnapshot,
  messageQueueActions,
  type ClaimedMessage,
  type MessageClaimRequest,
  type MessageQueueActions,
  type MessageQueueFailure,
} from "@agentre-hub/agentre-ui";
import {
  ErrCodeNoActiveTurn,
  ErrCodeOutcomeUnknown,
  ErrCodeSteerNotFound,
  rpcMethods,
} from "@agentre-hub/agentre-wire";

import { messageQueueStore } from "@/lib/messageQueueStore";
import {
  payloadBytes,
  requestTimeoutFor,
  UploadProgressMinBytes,
} from "@/lib/outbox";
import { disconnected, RelayError, type RelayClient } from "@/lib/relayClient";
import { browserDisplayName } from "@/lib/relayTicket";
import { classifySendFailure } from "@/lib/sessionView";
import {
  decodeUserImages,
  encodeSurfaceReply,
  encodeUserBlocks,
} from "@/lib/userBlocks";

/** 一个领取应答最大多少：一帧的载荷上限。 */
const MaxClaimBytes = 10 * 1024 * 1024;

export interface QueueConversation {
  /** 发出这个动作时的连接；没有为 null。换了对话之后的重试也用这一个。 */
  client: RelayClient | null;
  conversationId: string;
  /** 发起端指纹，与 run / abort 一样要带回。 */
  origin: string | undefined;
  /** 领取应答说移出队列的编号。 */
  onRemoved?: (ids: readonly string[]) => void;
}

/** 认出排队请求抛的错；`note` 是对端自己那句说明。 */
export function queueFailure(err: unknown): MessageQueueFailure {
  if (!(err instanceof RelayError)) return { kind: "rejected" };
  switch (err.code) {
    case ErrCodeNoActiveTurn:
      return { kind: "no_turn" };
    case ErrCodeSteerNotFound:
      return { kind: "gone" };
    case ErrCodeOutcomeUnknown:
      return { kind: "lost" };
  }
  const { kind, detail } = classifySendFailure(err);
  if (kind === "transport") return { kind: "lost" };
  return { kind: "rejected", note: detail };
}

/** 自己不留状态：每次动作按那一刻的连接建一个。 */
export function relayQueueActions({
  client,
  conversationId,
  origin,
  onRemoved,
}: QueueConversation): MessageQueueActions {
  const store = messageQueueStore(conversationId);
  const address = {
    conversationId,
    ...(origin ? { peerFingerprint: origin } : {}),
  };
  const connected = () => {
    if (!client) throw disconnected();
    return client;
  };
  let timedOut = false;

  const claimPage = async (request: MessageClaimRequest) => {
    const { claimId, scope, ids, discard } = request;
    const { queued = [], undelivered = [] } = store.get().snapshot ?? {};
    const images =
      !discard &&
      [...queued, ...undelivered].some(
        (e) => e.imageCount > 0 && (!ids || ids.includes(e.id)),
      );
    const params = {
      ...address,
      claimId,
      scope,
      ...(ids ? { queuedIds: ids } : {}),
      ...(discard ? { discard } : {}),
    };
    try {
      const page = await (images
        ? connected().request(rpcMethods.runtimeCancelSteer, params, {
            timeoutMs: requestTimeoutFor(MaxClaimBytes),
          })
        : connected().request(rpcMethods.runtimeCancelSteer, params));
      onRemoved?.(page.removed);
      return page;
    } catch (err: unknown) {
      // 没发出去的可能是一次重试，内容上一次就交出来了：同样按应答丢了算，留着再要。
      if (err instanceof RelayError && err.notSent)
        throw new RelayError(-1, err.message, err);
      throw err;
    }
  };

  const actions = messageQueueActions(store, {
    async steer({ queuedId, text, images, surfaceReply }) {
      const userBlocks = encodeUserBlocks(images);
      const params = {
        ...address,
        queuedId,
        text,
        // 账号连接不带设备名：别处据此标明来源，与 runtime.run 同一格。
        sourceDeviceName: browserDisplayName(),
        ...(userBlocks ? { userBlocks } : {}),
        ...(surfaceReply
          ? { surfaceReplies: [encodeSurfaceReply(surfaceReply)] }
          : {}),
      };
      // 大图与开新一轮同一条规矩：等应答的上限按体积放宽。
      const bytes = payloadBytes({ text, images });
      try {
        const { queueRevision } = await (bytes < UploadProgressMinBytes
          ? connected().request(rpcMethods.runtimeSteer, params)
          : connected().request(rpcMethods.runtimeSteer, params, {
              timeoutMs: requestTimeoutFor(bytes),
            }));
        return { queueRevision: Number(queueRevision) };
      } catch (err: unknown) {
        timedOut = err instanceof RelayError && err.timedOut;
        throw err;
      }
    },
    changeMode: (queuedId, mode) =>
      connected().request(rpcMethods.runtimeSteer, {
        ...address,
        queuedId,
        mode,
        changeMode: true,
      }),
    claim: (request) => claimAll(request, claimPage),
    failure: queueFailure,
  });

  /** 超时而连接没断：不会有重连后的补发，问一个来回，再看一次手里那份队列。 */
  async function lookAgain(c: RelayClient): Promise<void> {
    try {
      await c.catchUp(conversationId, origin);
    } catch {
      // 问不到就等重连后的补发。
      return;
    }
    const snapshot = c.messageQueue(conversationId);
    if (snapshot) store.update((s) => applyQueueSnapshot(s, snapshot));
  }

  return {
    ...actions,
    async submit(message, options) {
      const sent = await actions.submit(message, options);
      if (sent.status === "unknown" && timedOut && client)
        void lookAgain(client);
      return sent;
    },
  };
}

/**
 * 领了一部分、应答丢在半路的领取，按领取号记着已经到手的几页：重试从丢的那一页接着要，执行端
 * 按那一页的号交回同一份。同一个号可以同时有几次在途（自动重试与用户再点），所以每一页放在自己
 * 的位置上，不接在末尾。
 */
const partial = new Map<string, ClaimedMessage[][]>();

type ClaimPage = (request: MessageClaimRequest) => Promise<{
  contents: readonly {
    queuedId: string;
    text: string;
    userBlocks: Parameters<typeof decodeUserImages>[0];
  }[];
  more: boolean;
}>;

/** 一个应答装不下时换新的领取号接着领，直到领完。 */
async function claimAll(
  request: MessageClaimRequest,
  claimPage: ClaimPage,
): Promise<ClaimedMessage[]> {
  const pages = partial.get(request.claimId) ?? [];
  partial.set(request.claimId, pages);
  try {
    let more = true;
    for (let at = pages.length; more; at++) {
      const claimId = at === 0 ? request.claimId : `${request.claimId}.${at}`;
      const page = await claimPage({ ...request, claimId });
      pages[at] = page.contents.map(({ queuedId, text, userBlocks }) => ({
        id: queuedId,
        text,
        images: decodeUserImages(userBlocks),
      }));
      ({ more } = page);
    }
  } catch (err: unknown) {
    if (queueFailure(err).kind === "lost") throw err;
    partial.delete(request.claimId);
    // 已经到手的执行端不再保管，不能跟着这一页一起丢；没领走的还在它那里。
    if (pages.length === 0) throw err;
  }
  partial.delete(request.claimId);
  return pages.flat();
}

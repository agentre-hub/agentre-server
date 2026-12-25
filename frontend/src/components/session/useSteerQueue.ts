import {
  applyQueueSnapshot,
  queueView,
  settleMissing,
  type ChatComposerHandle,
  type ConsumedSteerRef,
  type DeliveredRow,
  type MessageQueueSnapshot,
  type MessageQueueViewer,
  type QueuedItem,
  type SteerDraft,
} from "@agentre-hub/agentre-ui";
import { EventImage, EventUserMessage } from "@agentre-hub/agentre-wire";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type RefObject,
} from "react";

import type { SessionEventFrame } from "@/components/session/transcriptFrame";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { draftStore, useDraftKey } from "@/lib/drafts";
import {
  leaveMessageQueue,
  messageQueueStore,
  takeReturnedDraft,
  useMessageQueue,
  useReturnedDraft,
} from "@/lib/messageQueueStore";
import type { RelayClient } from "@/lib/relayClient";

/**
 * 一条对话排队中与未发送的消息（规格 agentre 2026-12-24-shared-message-queue）：以执行端推来的
 * 快照为准，状态在 `@/lib/messageQueueStore`，规则在共享包。排队条上的动作在
 * useSteerQueueActions，发进正在跑的一轮在 useSessionSend。
 */
export function useSteerQueue(
  sid: string,
  { localFingerprint, host, resolveDeviceName }: MessageQueueViewer,
): { queued: QueuedItem[]; undelivered: QueuedItem[] } {
  const queue = useMessageQueue(sid);
  return useMemo(
    () => queueView(queue, { localFingerprint, host, resolveDeviceName }),
    [queue, localFingerprint, host, resolveDeviceName],
  );
}

/** 收下执行端的一份快照。 */
export function receiveQueueSnapshot(
  sid: string,
  snapshot: MessageQueueSnapshot,
): void {
  messageQueueStore(sid).update((s) => applyQueueSnapshot(s, snapshot));
}

/**
 * 推送之外的几件事：同一条通道上换看这条对话时读客户端手里那份；去向不明的消息等对话补齐后
 * 核对；离开时放下。
 */
export function useSteerQueueSync({
  sid,
  client,
  live,
  hostedByAgentred,
  originRef,
  frames,
}: {
  sid: string;
  client: RelayClient | null;
  /** 连着，而且这条对话已经接上、补齐过一遍。 */
  live: boolean;
  /** 队列就由这条通道对面的进程保管；桌面端可能是在转发 agentred 的。 */
  hostedByAgentred: boolean;
  originRef: RefObject<string | undefined>;
  /** 对话里的持久帧。 */
  frames: readonly SessionEventFrame[];
}): void {
  const store = useMemo(() => messageQueueStore(sid), [sid]);
  const missing = useMessageQueue(sid).local.some((m) => m.phase === "missing");

  useEffect(() => {
    const snapshot = client?.messageQueue?.(sid);
    if (snapshot) receiveQueueSnapshot(sid, snapshot);
  }, [client, sid]);
  useEffect(() => () => leaveMessageQueue(sid), [sid]);

  // agentred 重启打断的会话接不回来，不会再推队列：进程号换了就是空的。
  useAliveEffect(
    (alive) => {
      if (!client || !live || !hostedByAgentred) return;
      const { snapshot, local } = store.get();
      if (client.messageQueue?.(sid) || (!snapshot && local.length === 0))
        return;
      client.catchUp(sid, originRef.current).then(
        () => {
          const { hostRunId } = client;
          if (!alive() || !hostRunId || client.messageQueue?.(sid)) return;
          receiveQueueSnapshot(sid, {
            hostRunId,
            revision: 0,
            queued: [],
            undelivered: [],
          });
        },
        () => {},
      );
    },
    [client, live, hostedByAgentred, sid, store],
  );

  /** 每补齐一次换一个新的。 */
  const [caughtUp, setCaughtUp] = useState({});
  useAliveEffect(
    (alive) => {
      if (!missing || !client || !live) return;
      client.catchUp(sid, originRef.current).then(
        () => {
          if (alive()) setCaughtUp({});
        },
        // 补不齐就等下一次重连。
        () => {},
      );
    },
    [missing, client, live, sid],
  );
  const checkedWith = useRef(caughtUp);
  useEffect(() => {
    // 对话没补齐之前核对，送达了的会被当成没送到。
    if (missing && checkedWith.current === caughtUp) return;
    checkedWith.current = caughtUp;
    const open = store
      .get()
      .local.some(
        (m) =>
          m.phase === "missing" || (m.phase === "undelivered" && !m.certain),
      );
    if (open) store.update((s) => settleMissing(s, deliveredRows(frames)));
  }, [missing, caughtUp, frames, store]);
}

/** 对话里的用户消息。只有图片的那条没有 `user_message`，由它的第一张图起头。 */
function deliveredRows(frames: readonly SessionEventFrame[]): DeliveredRow[] {
  return frames.flatMap(({ seq, event }) => {
    const { kind, text, startsMessage } = event as {
      kind?: string;
      text?: string;
      startsMessage?: boolean;
    };
    if (seq === undefined) return [];
    if (kind === EventUserMessage) return { seq, text: text ?? "" };
    return kind === EventImage && startsMessage ? { seq, text: "" } : [];
  });
}

/**
 * 从一帧 `steer_consumed` 里取出「后端取走了哪几条」。
 *
 * 载荷形状是 wire 的 `ConsumedSteer`（`queued_id` / `text` / 来源两格），经中继的
 * Protobuf → 视图事件那一跳之后是小驼峰。取不出数组时交回空表：这一帧说不出任何
 * 条目，就什么都不消费——按文本乱猜会把别人排的那条算到自己头上。
 */
export function consumedSteerRefs(event: unknown): ConsumedSteerRef[] {
  return steerRefs((event as { steers?: unknown } | undefined)?.steers);
}

/**
 * 引擎为排队消息自开的一轮回答了哪几条（开轮帧的 `queued`）。这几条没有单独的
 * `steer_consumed`。
 */
export function queuedTurnRefs(
  frame: { queued?: unknown } | undefined,
): ConsumedSteerRef[] {
  return steerRefs(frame?.queued);
}

/** 这几条进了对话的消息的编号。 */
export const deliveredIds = (refs: readonly ConsumedSteerRef[]): string[] =>
  refs.flatMap(({ queuedId }) => queuedId || []);

function steerRefs(steers: unknown): ConsumedSteerRef[] {
  if (!Array.isArray(steers)) return [];
  return steers.map((steer) => {
    const s = steer as { queuedId?: unknown; text?: unknown };
    return {
      queuedId: typeof s.queuedId === "string" ? s.queuedId : undefined,
      text: typeof s.text === "string" ? s.text : undefined,
    };
  });
}

/** 自动放回输入框、用户还没动过的那一段。 */
type PutBack = SteerDraft & { sid: string; count: number };

/**
 * 撤回、恢复交回来的内容落进输入框（appendDraft：空行分隔、接在后面不覆盖，图片一并放回）。
 *
 * `auto`（手机）：这个页面自己发出、没送到的不挂「恢复为草稿 / 丢弃」条，自动从执行端领回来放好，
 * 由一行说明告知（规格 2026-11-05 对话页「排队与放回」）。别处发来的，以及没领成的（不反复试），
 * 留在 `needsAction` 里照横幅处理。
 *
 * - 输入框不在树上（只读带、审批停靠）时不领，等它回来；放回之后输入框被摘下又装回（那段字随旧的
 *   输入框一起没了）时重新放一次 —— 说明还写着「已放回」，输入框里就得真有。
 * - 放回之后用户动了输入框（包里的 `onAppendEdited`），说明就收起，从此没有「清掉」。
 *   `notice.onClear` 只撤掉这次放回的那一段（输入框自那次追加后没变才撤得动）。
 */
export function usePutBackUndelivered({
  sid,
  auto,
  connected,
  composerMounted,
  undelivered,
  putBack,
  composerHandleRef,
}: {
  sid: string;
  auto: boolean;
  /** 连着才领得回来。 */
  connected: boolean;
  /** 输入框此刻在树上。 */
  composerMounted: boolean;
  undelivered: QueuedItem[];
  /** 领回这几条交给输入框；没领成为 false。 */
  putBack: (ids: string[]) => Promise<boolean>;
  composerHandleRef?: RefObject<ChatComposerHandle | null>;
}): {
  notice: { count: number; onClear: () => void } | null;
  /** 接到输入框的 `onAppendEdited` 上；桌面不接。 */
  onAppendEdited: (() => void) | undefined;
  /** 要用户自己处置的那几条。 */
  needsAction: QueuedItem[];
} {
  const [failed, setFailed] = useState<readonly string[]>([]);
  const [landed, setLanded] = useState<PutBack | null>(null);
  if (landed && landed.sid !== sid) setLanded(null);

  const tried = useRef(new Set<string>());
  useEffect(() => {
    if (!auto || !connected || !composerMounted) return;
    const fresh = undelivered
      .filter((q) => q.own && !tried.current.has(q.id))
      .map((q) => q.id);
    if (fresh.length === 0) return;
    for (const id of fresh) tried.current.add(id);
    void putBack(fresh).then((ok) => {
      if (!ok) setFailed((ids) => [...ids, ...fresh]);
    });
  }, [auto, connected, composerMounted, undelivered, putBack]);

  const returned = useReturnedDraft(sid);
  const draftKey = useDraftKey();
  /** 说明里的那一段在不在眼下这只输入框里。 */
  const inComposer = useRef(false);
  useAliveEffect(
    (alive) => {
      if (!returned || !composerMounted) return;
      // 刚挂上的输入框先恢复存着的草稿；抢在它前面放，那一份就不恢复了。
      const restored = draftKey ? draftStore.get(draftKey) : Promise.resolve();
      void restored.then(() => {
        const handle = composerHandleRef?.current;
        const draft = alive() && handle ? takeReturnedDraft(sid) : undefined;
        if (!handle || !draft) return;
        const { text, images, undelivered: count } = draft;
        handle.appendDraft(text, images);
        if (count === 0) return;
        inComposer.current = true;
        setLanded((was) => ({
          sid,
          count: (was?.count ?? 0) + count,
          ...joinDrafts(was, draft),
        }));
      });
    },
    [returned, composerMounted, sid, draftKey],
  );
  useEffect(() => {
    if (!composerMounted) {
      inComposer.current = false;
      return;
    }
    const handle = composerHandleRef?.current;
    if (!landed || !handle || inComposer.current) return;
    inComposer.current = true;
    handle.appendDraft(landed.text, landed.images);
  }, [landed, composerMounted, composerHandleRef]);

  const settle = useCallback(() => setLanded(null), []);
  return {
    notice:
      landed && composerMounted
        ? {
            count: landed.count,
            onClear: () => {
              composerHandleRef?.current?.removeLastAppend();
              settle();
            },
          }
        : null,
    onAppendEdited: auto ? settle : undefined,
    needsAction: auto
      ? undelivered.filter((q) => !q.own || failed.includes(q.id))
      : undelivered,
  };
}

const joinDrafts = (a: SteerDraft | null, b: SteerDraft): SteerDraft => ({
  text: [a?.text, b.text].filter(Boolean).join("\n\n"),
  images: [...(a?.images ?? []), ...b.images],
});

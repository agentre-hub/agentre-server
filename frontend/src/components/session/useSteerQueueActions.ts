import {
  toSteerReceipt,
  type ChatComposerHandle,
  type SteerDeliveryMode,
  type SteerDeliveryProfile,
} from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";
import { useCallback, useRef, type RefObject } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import type { SteerQueue } from "@/components/session/useSteerQueue";
import { describeFailure } from "@/lib/describeFailure";
import type { RelayClient } from "@/lib/relayClient";
import { untrackQueuedSteer } from "@/lib/reviewQueued";
import { classifySendFailure } from "@/lib/sessionView";
import { isSteerGone } from "@/lib/steerDelivery";

export interface UseSteerQueueActionsOptions {
  sid: string;
  clientRef: RefObject<RelayClient | null>;
  originRef: RefObject<string | undefined>;
  /** 此刻挂着的是哪一条会话：应答回来前换了会话，那条字不落进眼下这只输入框。 */
  targetKeyRef: RefObject<string>;
  composerHandleRef: RefObject<ChatComposerHandle | null>;
  steerQueue: SteerQueue;
  /** 问一次这条会话此刻的送达能力；问不到交回上一份，不抛错。 */
  loadDelivery: () => Promise<SteerDeliveryProfile | null>;
}

export interface SteerQueueActions {
  /** 撤回一条（空编号 = 清空整条队列）。 */
  cancel: (queuedId: string) => Promise<void>;
  /** 把一条撤回到输入框，文字与图片一并放回。 */
  withdraw: (queuedId: string) => Promise<void>;
  /** 改送达方式；`now` 即「立即」。 */
  changeMode: (queuedId: string, mode: SteerDeliveryMode) => Promise<void>;
  /** 轮末没送达的那几条领回输入框，接在现有草稿后面。 */
  restoreDropped: () => void;
}

/**
 * 排队条上的那几个动作。送进正在跑的一轮不在这里（见 useSessionSend 的 steerTurn）。
 *
 * 撤掉了哪几条**由对端说了算**：按它返回的 removed 移除，不点一下就乐观清掉 —— 它可能
 * 刚好在这一瞬被 AI 取走了。那时对端答「没有这一条」，它留在原位锁住，等紧接着的消费事件
 * 来收；没说成的（断线、超时）放开还能再点，另弹一句。
 */
export function useSteerQueueActions({
  sid,
  clientRef,
  originRef,
  targetKeyRef,
  composerHandleRef,
  steerQueue,
  loadDelivery,
}: UseSteerQueueActionsOptions): SteerQueueActions {
  const { t } = useTranslation();

  const requestCancel = useCallback(
    async (client: RelayClient, queuedId: string): Promise<string[]> => {
      const { removed } = await client.request(rpcMethods.runtimeCancelSteer, {
        conversationId: sid,
        ...(originRef.current ? { peerFingerprint: originRef.current } : {}),
        queuedId,
      });
      for (const id of removed) untrackQueuedSteer(sid, id);
      return removed;
    },
    [originRef, sid],
  );

  const notify = useCallback(
    (err: unknown, what: string) =>
      toast.error(describeFailure(err, { t, what }).message, {
        id: `steer-queue-${sid}`,
      }),
    [sid, t],
  );

  /** 撤回没成：是对端答的就锁住，是没说成的就放开并出声。 */
  const settleCancelFailure = useCallback(
    (ids: string[], err: unknown) => {
      const failure = classifySendFailure(err);
      for (const id of ids) {
        if (isSteerGone(err)) steerQueue.markTaken(id);
        else if (failure.kind === "rejected")
          steerQueue.refuseCancel(id, failure.detail);
      }
      if (failure.kind !== "rejected")
        notify(err, t("session.queue.cancelFailedWhat"));
    },
    [notify, steerQueue, t],
  );

  /** 正在删除（或清空）的：它们没有在途标记可看，靠这里挡住连点。 */
  const cancelling = useRef(new Set<string>());
  const cancel = useCallback(
    async (queuedId: string) => {
      const client = clientRef.current;
      if (!client || cancelling.current.has(queuedId)) return;
      cancelling.current.add(queuedId);
      try {
        steerQueue.drop(await requestCancel(client, queuedId));
      } catch (err) {
        settleCancelFailure(
          queuedId
            ? [queuedId]
            : steerQueue.items.filter((q) => q.cancellable).map((q) => q.id),
          err,
        );
      } finally {
        cancelling.current.delete(queuedId);
      }
    },
    [clientRef, requestCancel, settleCancelFailure, steerQueue],
  );

  const withdraw = useCallback(
    async (queuedId: string) => {
      const client = clientRef.current;
      const item = steerQueue.find(queuedId);
      if (!client || !item || item.withdrawing || item.changing) return;
      const issuedFor = targetKeyRef.current;
      steerQueue.markWithdrawing(queuedId, true);
      try {
        const removed = await requestCancel(client, queuedId);
        // 等应答的这会儿它可能已经不在队列里：被取走了的转录里已经有了，轮末算作没送达的
        // 由横幅（手机是输入框）交还。两种再放一次都成了两份。
        if (steerQueue.whereIs(queuedId) !== "queued") return;
        steerQueue.drop(removed);
        if (removed.includes(queuedId) && targetKeyRef.current === issuedFor) {
          composerHandleRef.current?.appendDraft(item.text, item.images);
        }
      } catch (err) {
        settleCancelFailure([queuedId], err);
      } finally {
        steerQueue.markWithdrawing(queuedId, false);
      }
    },
    [
      clientRef,
      composerHandleRef,
      requestCancel,
      settleCancelFailure,
      steerQueue,
      targetKeyRef,
    ],
  );

  const changeMode = useCallback(
    async (queuedId: string, mode: SteerDeliveryMode) => {
      const client = clientRef.current;
      const item = steerQueue.find(queuedId);
      if (!client || !item || item.pending) return;
      if (item.withdrawing || item.changing) return;
      steerQueue.markChanging(queuedId, mode === "now" ? "now" : "mode");
      try {
        const [response, profile] = await Promise.all([
          client.request(rpcMethods.runtimeSteer, {
            conversationId: sid,
            ...(originRef.current
              ? { peerFingerprint: originRef.current }
              : {}),
            queuedId,
            mode,
            changeMode: true,
          }),
          loadDelivery(),
        ]);
        steerQueue.applyReceipt(
          queuedId,
          toSteerReceipt(response, profile, {
            requested: mode,
            hasImages: !!item.images?.length,
          }),
        );
      } catch (err) {
        if (isSteerGone(err)) {
          steerQueue.markTaken(queuedId);
          return;
        }
        steerQueue.markChanging(queuedId, null);
        notify(err, t("session.queue.changeFailedWhat"));
      }
    },
    [clientRef, loadDelivery, notify, originRef, sid, steerQueue, t],
  );

  const restoreDropped = useCallback(() => {
    const { text, images } = steerQueue.takeDropped();
    if (text || images.length > 0)
      composerHandleRef.current?.appendDraft(text, images);
  }, [composerHandleRef, steerQueue]);

  return { cancel, withdraw, changeMode, restoreDropped };
}

import {
  useUnansweredClaims,
  type MessageQueueActions,
  type SteerDeliveryMode,
  type SteerDraft,
} from "@agentre-hub/agentre-ui";
import { useMemo, type RefObject } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { describeFailure } from "@/lib/describeFailure";
import { relayQueueActions } from "@/lib/messageQueueRpc";
import {
  messageQueueStore,
  returnDraft,
  useMessageQueue,
} from "@/lib/messageQueueStore";
import type { RelayClient } from "@/lib/relayClient";

export interface SteerQueueActions {
  remove: (queuedId: string) => void;
  clear: () => void;
  /** 把一条撤回到输入框，文字与图片一并放回。 */
  withdraw: (queuedId: string) => void;
  /** 改送达方式；`now` 即「立即」。 */
  changeMode: (queuedId: string, mode: SteerDeliveryMode) => void;
  /** 未发送的全部领回输入框。 */
  restore: () => void;
  discard: () => void;
  /** 自动领回这几条没送到的；有没领成的为 false，已经弹过说明。 */
  putBack: (ids: string[]) => Promise<boolean>;
}

/**
 * 排队条上的那几个动作：规则在 `relayQueueActions` 背后的共享包里，这里只管交回的内容放哪、
 * 失败怎么说。内容按对话放（`returnDraft`），应答回来前换了对话也不会落进眼下这只输入框。
 */
export function useSteerQueueActions({
  sid,
  clientRef,
  originRef,
  live,
}: {
  sid: string;
  clientRef: RefObject<RelayClient | null>;
  originRef: RefObject<string | undefined>;
  /** 连着，而且会话已经接上。 */
  live: boolean;
}): SteerQueueActions {
  const { t } = useTranslation();
  useUnansweredClaims({
    queue: useMessageQueue(sid),
    store: useMemo(() => messageQueueStore(sid), [sid]),
    connected: live,
    actions: () =>
      relayQueueActions({
        client: clientRef.current,
        conversationId: sid,
        origin: originRef.current,
      }),
    giveBack: (draft) => returnDraft(sid, draft),
  });

  return useMemo(() => {
    const attempt = async (
      act: (actions: MessageQueueActions) => Promise<unknown>,
      what = t("session.queue.cancelFailedWhat"),
    ): Promise<boolean> => {
      try {
        await act(
          relayQueueActions({
            client: clientRef.current,
            conversationId: sid,
            origin: originRef.current,
          }),
        );
        return true;
      } catch (err) {
        toast.error(describeFailure(err, { t, what }).message, {
          id: `steer-queue-${sid}`,
        });
        return false;
      }
    };
    const giveBack = (draft: SteerDraft | null, undelivered = 0) => {
      if (draft) returnDraft(sid, draft, undelivered);
    };
    return {
      remove: (id) => void attempt((a) => a.remove(id)),
      clear: () => void attempt((a) => a.clear()),
      withdraw: (id) =>
        void attempt(async (a) => giveBack(await a.withdraw(id))),
      changeMode: (id, mode) =>
        void attempt(
          (a) => a.changeMode(id, mode),
          t("session.queue.changeFailedWhat"),
        ),
      restore: () => void attempt(async (a) => giveBack(await a.restore())),
      discard: () => void attempt((a) => a.discard()),
      putBack: (ids) =>
        attempt(async (a) => {
          const taken: SteerDraft[] = [];
          try {
            // 逐条领才知道拿到了几条：别处可能先处理掉一部分。
            for (const id of ids) {
              const draft = await a.restore([id]);
              if (draft) taken.push(draft);
            }
          } finally {
            for (const draft of taken) giveBack(draft, 1);
          }
        }),
    };
  }, [clientRef, originRef, sid, t]);
}

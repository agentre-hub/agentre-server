import {
  adoptSteerHandle,
  consumeSteers,
  dropSteers,
  emptySteerQueue,
  enqueueSteer,
  markSteerNotCancellable,
  markSteerWithdrawing,
  settleSteerTurn,
  type ConsumedSteerRef,
  type QueuedItem,
  type SteerQueueState,
  type SurfaceRepliesPort,
  type SurfaceReply,
} from "@agentre-hub/agentre-ui";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type RefObject,
} from "react";
import type { ChatComposerHandle } from "@agentre-hub/agentre-ui";

/**
 * 这一轮里排着的那几条插话（规格 2026-09-08-console-steer-queue）。
 *
 * 状态迁移全在共享包的 steer-queue 那份纯归约里，两端同一套规矩；这只 hook 只做
 * 宿主自己那两件事：**按 (设备, 会话) 持有**，以及轮末被丢弃的那几条暂存在哪。
 *
 * 队列是**这一屏本地的乐观状态**：协议上没有「列出未消费 steer」这一问，所以别的
 * 端排进去的消息在被消费之前这里看不见（消费事件到时它的句柄对不上任何一条 chip，
 * 归约会原样放过）。
 */
export interface SteerQueue {
  /** 此刻排着的那几条。 */
  items: QueuedItem[];
  /** 轮末没被取走、暂存起来等用户处置的那几条；空 = 没有。 */
  dropped: QueuedItem[];
  /** 提交那一刻先挂上去（本地句柄，还不可撤销）。 */
  enqueue: (localId: string, text: string, surfaceReply?: SurfaceReply) => void;
  /** 还没进入对话、仍排着队或待处置的界面插件回话（供 `SurfaceRepliesPort.queued` 订阅）。 */
  queuedSurfaceReplies: NonNullable<SurfaceRepliesPort["queued"]>;
  /** 应答回来了：换成执行端认的那个句柄。 */
  adopt: (
    localId: string,
    handle: { queuedId: string; cancellable: boolean },
  ) => void;
  /** 后端取走了这几条（`steer_consumed`）；已经挪进 dropped 的也一并摘掉。 */
  consume: (consumed: ConsumedSteerRef[]) => void;
  /** 撤回成功、或这条根本没发出去。 */
  drop: (ids: string[]) => void;
  /** 撤回被对端拒了：这条留在原位、转成撤不掉，并挂上对端那句话。 */
  refuseCancel: (id: string, note?: string) => void;
  /** 「撤回到输入框」在途：挂上 / 摘掉这一条的撤回中标记。 */
  markWithdrawing: (id: string, withdrawing: boolean) => void;
  /**
   * 一轮结束（`ok` = 正常结束）：没送达的挪进 dropped 等用户处置，不静默清掉。哪几条
   * 算没送达由共享包判（`settleSteerTurn`）。
   */
  endTurn: (ok: boolean) => void;
  /** 用户把被丢弃的那几条领回去了（或选择丢弃）。 */
  clearDropped: () => void;
  /** 换了会话：整份重来。 */
  reset: () => void;
}

/**
 * 队列与「被丢弃的那一份」放在**同一格 state** 里。
 *
 * 拆成两格的话，轮末那一步（把还剩的挪进 dropped 再清空队列）就得在一个 setState
 * 的更新函数里调另一个 setState —— 更新函数会被 React 重跑（StrictMode 下必然），
 * 而那是个副作用。一格里一次算完，它就还是个纯函数。
 */
type QueueWithDropped = {
  queue: SteerQueueState;
  dropped: QueuedItem[];
};

const EMPTY: QueueWithDropped = { queue: emptySteerQueue, dropped: [] };
const NO_SURFACE_REPLIES: readonly SurfaceReply[] = [];

export function useSteerQueue(): SteerQueue {
  const [state, setState] = useState<QueueWithDropped>(EMPTY);
  const repliesSnapshotRef =
    useRef<readonly SurfaceReply[]>(NO_SURFACE_REPLIES);
  const repliesListenersRef = useRef<Set<() => void>>(new Set());

  const replies = useMemo<readonly SurfaceReply[]>(() => {
    const list = [
      ...state.queue.items.filter((item) => !item.pending),
      ...state.dropped,
    ].flatMap((item) => item.surfaceReply ?? []);
    return list.length === 0 ? NO_SURFACE_REPLIES : list;
  }, [state.queue.items, state.dropped]);

  useLayoutEffect(() => {
    if (repliesSnapshotRef.current === replies) return;
    repliesSnapshotRef.current = replies;
    for (const listener of [...repliesListenersRef.current]) listener();
  }, [replies]);

  const queuedSurfaceReplies = useMemo<
    NonNullable<SurfaceRepliesPort["queued"]>
  >(
    () => ({
      getSnapshot: () => repliesSnapshotRef.current,
      subscribe(listener) {
        const listeners = repliesListenersRef.current;
        listeners.add(listener);
        return () => {
          listeners.delete(listener);
        };
      },
    }),
    [],
  );

  const update = useCallback(
    (fn: (queue: SteerQueueState) => SteerQueueState) => {
      setState((prev) => {
        const queue = fn(prev.queue);
        return queue === prev.queue ? prev : { ...prev, queue };
      });
    },
    [],
  );

  const enqueue = useCallback(
    (localId: string, text: string, surfaceReply?: SurfaceReply) => {
      update((queue) => {
        const next = enqueueSteer(queue, { id: localId, text });
        if (!surfaceReply) return next;
        const items = [...next.items];
        const last = items[items.length - 1];
        if (last) {
          items[items.length - 1] = { ...last, surfaceReply };
        }
        return { ...next, items };
      });
    },
    [update],
  );

  const adopt = useCallback(
    (localId: string, handle: { queuedId: string; cancellable: boolean }) => {
      update((queue) => adoptSteerHandle(queue, localId, handle));
    },
    [update],
  );

  const consume = useCallback((consumed: ConsumedSteerRef[]) => {
    if (consumed.length === 0) return;
    const ids = new Set(consumed.map((c) => c.queuedId).filter(Boolean));
    setState((prev) => {
      const queue = consumeSteers(prev.queue, consumed);
      const dropped = prev.dropped.some((q) => ids.has(q.id))
        ? prev.dropped.filter((q) => !ids.has(q.id))
        : prev.dropped;
      return queue === prev.queue && dropped === prev.dropped
        ? prev
        : { queue, dropped };
    });
  }, []);

  const drop = useCallback(
    (ids: string[]) => {
      update((queue) => dropSteers(queue, ids));
    },
    [update],
  );

  const refuseCancel = useCallback(
    (id: string, note?: string) => {
      update((queue) => markSteerNotCancellable(queue, id, note));
    },
    [update],
  );

  const markWithdrawing = useCallback(
    (id: string, withdrawing: boolean) => {
      update((queue) => markSteerWithdrawing(queue, id, withdrawing));
    },
    [update],
  );

  /*
    轮末残留不静默清掉：用户刚敲完的那段字凭空消失、且无从补救，比多一条横幅糟得多
    （规格决策 4）。已经有一份暂存着时接在它后面：那一份还等着用户处置，而新的这批在
    执行端那一份已经撤掉了（见 SessionDetailView 的收尾），这里不留就彻底没了。
  */
  const endTurn = useCallback((ok: boolean) => {
    setState((prev) => {
      const { queue, undelivered } = settleSteerTurn(prev.queue, ok);
      if (undelivered.length === 0) return prev;
      return {
        queue,
        dropped: [...prev.dropped, ...undelivered],
      };
    });
  }, []);

  const clearDropped = useCallback(
    () =>
      setState((prev) =>
        prev.dropped.length === 0 ? prev : { ...prev, dropped: [] },
      ),
    [],
  );

  const reset = useCallback(() => setState(EMPTY), []);

  return {
    items: state.queue.items,
    dropped: state.dropped,
    enqueue,
    queuedSurfaceReplies,
    adopt,
    consume,
    drop,
    refuseCancel,
    markWithdrawing,
    endTurn,
    clearDropped,
    reset,
  };
}

/**
 * 从一帧 `steer_consumed` 里取出「后端取走了哪几条」。
 *
 * 载荷形状是 wire 的 `ConsumedSteer`（`queued_id` / `text` / 来源两格），经中继的
 * Protobuf → 视图事件那一跳之后是小驼峰。取不出数组时交回空表：这一帧说不出任何
 * 条目，就什么都不消费——按文本乱猜会把别人排的那条算到自己头上。
 */
export function consumedSteerRefs(event: unknown): ConsumedSteerRef[] {
  const steers = (event as { steers?: unknown } | undefined)?.steers;
  if (!Array.isArray(steers)) return [];
  return steers.map((steer) => {
    const s = steer as { queuedId?: unknown; text?: unknown };
    return {
      queuedId: typeof s.queuedId === "string" ? s.queuedId : undefined,
      text: typeof s.text === "string" ? s.text : undefined,
    };
  });
}

/**
 * 手机上轮末没送到的插话：不挂「恢复为草稿 / 丢弃」条，而是按「恢复为草稿」同一条规矩
 * （appendDraft：空行分隔、接在后面不覆盖）自动放回输入框，由一行说明告知（规格
 * 2026-11-05 对话页「排队与放回」）。
 *
 * - `dropped` 里每一条（按编号）放回一次：后来又有一批没送到只放新的，其中一条后来才
 *   被取走也不会把剩下的再放一遍。换会话时队列整份重置，dropped 随之清空，不会把上一条
 *   的字放进新会话的输入框。
 * - 输入框不在树上（只读带、审批停靠）时 dropped 原样留着，等它回来再放；放回之后
 *   输入框被摘下又装回（那段字随旧的输入框一起没了）时重新放一次 —— 说明还写着
 *   「已放回」，输入框里就得真有。
 * - 放回之后用户动了输入框（包里的 `onAppendEdited`，交给输入框接上），说明就收起，
 *   从此没有「清掉」。清掉与收起都是把 dropped 清空，说明由 `dropped` 是否为空推出。
 *
 * `notice.onClear` 只撤掉这次放回的那一段（输入框自那次追加后没变才撤得动）。
 */
export function usePutBackUndelivered({
  enabled,
  composerMounted,
  dropped,
  clearDropped,
  composerHandleRef,
}: {
  enabled: boolean;
  /** 输入框此刻在树上。不在（只读带、审批停靠）时 dropped 原样留着，等它回来再放回。 */
  composerMounted: boolean;
  dropped: QueuedItem[];
  clearDropped: () => void;
  composerHandleRef?: RefObject<ChatComposerHandle | null>;
}): {
  notice: { count: number; onClear: () => void } | null;
  /** 接到输入框的 `onAppendEdited` 上；桌面（未启用）不接。 */
  onAppendEdited: (() => void) | undefined;
} {
  const putBack = useRef(new Set<string>());
  useEffect(() => {
    if (!enabled || !composerMounted) {
      // 输入框不在：下次装回来的是一只空的，那一批要重新放。
      putBack.current.clear();
      return;
    }
    const fresh = dropped.filter((q) => !putBack.current.has(q.id));
    const handle = composerHandleRef?.current;
    if (fresh.length === 0 || !handle) return;
    for (const q of fresh) putBack.current.add(q.id);
    handle.appendDraft(fresh.map((q) => q.text).join("\n\n"));
  }, [enabled, composerMounted, dropped, composerHandleRef]);

  const shown = enabled && composerMounted && dropped.length > 0;
  return {
    notice: shown
      ? {
          count: dropped.length,
          onClear: () => {
            composerHandleRef?.current?.removeLastAppend();
            clearDropped();
          },
        }
      : null,
    onAppendEdited: enabled ? clearDropped : undefined,
  };
}

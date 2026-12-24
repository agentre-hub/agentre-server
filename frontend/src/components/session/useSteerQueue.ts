import {
  adoptSteerHandle,
  applySteerReceipt,
  consumeSteers,
  dropSteers,
  emptySteerQueue,
  enqueueSteer,
  landSteerReplies,
  markSteerChanging,
  markSteerNotCancellable,
  markSteerTaken,
  markSteerWithdrawing,
  settleSteerTurn,
  steerDraft,
  steerSurfaceReplies,
  type ChatComposerHandle,
  type ConsumedSteerRef,
  type QueuedItem,
  type SteerDraft,
  type SteerQueueState,
  type SteerReceipt,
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

/**
 * 这一轮里排着的那几条插话（规格 2026-09-08-console-steer-queue）。
 *
 * 状态迁移全在共享包的 steer-queue 那份纯归约里，两端同一套规矩；这只 hook 只做
 * 宿主自己那两件事：**按 (设备, 会话) 持有**，以及轮末被丢弃的那几条暂存在哪。发请求
 * 的那几个动作在 useSteerQueueActions 与 useSessionSend 里。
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
  /** 这一刻这条在哪（异步应答回来时现读，不看渲染那一份）；都不在为 null。 */
  whereIs: (id: string) => "queued" | "dropped" | null;
  /** 这一刻的这一条；已经不在了为 undefined。 */
  find: (id: string) => QueuedItem | undefined;
  /** 这一刻排着、应答已经回来的那几条的编号。 */
  queuedIds: () => string[];
  /** 提交那一刻先挂上去（本地句柄，还不可撤销）。 */
  enqueue: (
    item: Pick<QueuedItem, "id" | "text" | "mode" | "images" | "surfaceReply">,
  ) => void;
  /** 还没进入对话、仍排着队或待处置的界面插件回话（供 `SurfaceRepliesPort.queued` 订阅）。 */
  queuedSurfaceReplies: NonNullable<SurfaceRepliesPort["queued"]>;
  /** 应答回来了：换成执行端认的那个句柄，填上回执。 */
  adopt: (localId: string, handle: { queuedId: string } & SteerReceipt) => void;
  /** 后端取走了这几条（`steer_consumed`）；已经挪进 dropped 的也一并摘掉。 */
  consume: (consumed: ConsumedSteerRef[]) => void;
  /** 撤回成功、或这条根本没发出去。 */
  drop: (ids: string[]) => void;
  /** 这一条不会送达了：挪进 dropped 等用户处置。 */
  undeliver: (id: string) => void;
  /** 撤回被对端拒了：这条留在原位、转成撤不掉，并挂上对端那句话。 */
  refuseCancel: (id: string, note?: string) => void;
  /** 引擎那边已经没有这一条：多半刚被读走，等消费事件来收。 */
  markTaken: (id: string) => void;
  /** 「撤回到输入框」在途：挂上 / 摘掉这一条的撤回中标记。 */
  markWithdrawing: (id: string, withdrawing: boolean) => void;
  /** 改送达方式在途：挂上 / 摘掉（null）标记。 */
  markChanging: (id: string, changing: "mode" | "now" | null) => void;
  /** 改送达方式成了：按新回执更新这一条。 */
  applyReceipt: (id: string, receipt: SteerReceipt) => void;
  /**
   * 一轮结束（`ok` = 正常结束）：没送达的挪进 dropped 等用户处置，不静默清掉。哪几条
   * 算没送达由共享包判（`settleSteerTurn`）。
   */
  endTurn: (ok: boolean) => void;
  /** 用户点了停止。要在请求发出之前调。 */
  noteStop: () => void;
  /** 点过几次停止：停止之后没送到的不能自己开启新的一轮，据此认出「其间停过」。 */
  stopCount: () => number;
  /** 取走被丢弃的那几条，交回它们的文字与图片。 */
  takeDropped: () => SteerDraft;
  /** 用户把被丢弃的那几条领回去了（或选择丢弃）。 */
  clearDropped: () => void;
  /** 换了会话：整份重来。 */
  reset: () => void;
}

/** 队列与「被丢弃的那一份」放在同一格里：轮末那一步要一次挪完。 */
type QueueWithDropped = {
  queue: SteerQueueState;
  dropped: QueuedItem[];
};

const EMPTY: QueueWithDropped = { queue: emptySteerQueue, dropped: [] };
const NO_SURFACE_REPLIES: readonly SurfaceReply[] = [];

/** 记住的已取走编号条数上限，理由同共享包的同名记录。 */
const CONSUMED_MEMORY = 64;

export function useSteerQueue(): SteerQueue {
  const [state, setState] = useState<QueueWithDropped>(EMPTY);
  const repliesSnapshotRef =
    useRef<readonly SurfaceReply[]>(NO_SURFACE_REPLIES);
  const repliesListenersRef = useRef<Set<() => void>>(new Set());

  const replies = useMemo<readonly SurfaceReply[]>(() => {
    const list = steerSurfaceReplies(state.queue, state.dropped);
    return list.length === 0 ? NO_SURFACE_REPLIES : list;
  }, [state.queue, state.dropped]);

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
  // 异步应答回来时要读「此刻」的那一份，渲染那一份可能还没跟上；两者一律经 write 一起写。
  const latest = useRef<QueueWithDropped>(EMPTY);
  /**
   * 取走事件先于应答到达的那些编号。共享归约里也记着一份，但一轮出错收场时那份随队列一起
   * 清空，而那条还等着应答的消息已经挪进 dropped。
   */
  const consumedEarly = useRef<string[]>([]);
  /**
   * 挪进 dropped 之后应答才到的那几条：执行端的编号 → 本地编号。dropped 里的编号不换 ——
   * 手机按编号记着哪几条已经放回输入框，换了会再放一遍。
   */
  const droppedAliases = useRef(new Map<string, string>());
  const stops = useRef(0);

  const write = useCallback(
    (fn: (prev: QueueWithDropped) => QueueWithDropped) => {
      const prev = latest.current;
      const next = fn(prev);
      if (next.queue === prev.queue && next.dropped === prev.dropped) return;
      latest.current = next;
      setState(next);
    },
    [],
  );
  const update = useCallback(
    (fn: (queue: SteerQueueState) => SteerQueueState) =>
      write((prev) => ({ ...prev, queue: fn(prev.queue) })),
    [write],
  );

  const find = useCallback((id: string) => {
    const { queue, dropped } = latest.current;
    return [...queue.items, ...dropped].find((q) => q.id === id);
  }, []);
  const whereIs = useCallback((id: string) => {
    const { queue, dropped } = latest.current;
    if (queue.items.some((q) => q.id === id)) return "queued";
    return dropped.some((q) => q.id === id) ? "dropped" : null;
  }, []);

  const queuedIds = useCallback(
    () => latest.current.queue.items.filter((q) => !q.pending).map((q) => q.id),
    [],
  );

  const enqueue = useCallback<SteerQueue["enqueue"]>(
    (item) => update((queue) => enqueueSteer(queue, item)),
    [update],
  );

  const remove = useCallback(
    (ids: string[]) =>
      write((prev) => ({
        queue: prev.queue.items.some((q) => ids.includes(q.id))
          ? dropSteers(prev.queue, ids)
          : prev.queue,
        dropped: prev.dropped.some((q) => ids.includes(q.id))
          ? prev.dropped.filter((q) => !ids.includes(q.id))
          : prev.dropped,
      })),
    [write],
  );

  const adopt = useCallback<SteerQueue["adopt"]>(
    (localId, handle) => {
      if (consumedEarly.current.includes(handle.queuedId)) {
        remove([localId]);
        return;
      }
      if (whereIs(localId) === "dropped") {
        droppedAliases.current.set(handle.queuedId, localId);
        return;
      }
      update((queue) => adoptSteerHandle(queue, localId, handle));
    },
    [remove, update, whereIs],
  );

  const consume = useCallback(
    (consumed: ConsumedSteerRef[]) => {
      if (consumed.length === 0) return;
      const ids = new Set(
        consumed.flatMap(({ queuedId: id }) =>
          id ? [id, droppedAliases.current.get(id) ?? id] : [],
        ),
      );
      consumedEarly.current = [
        ...consumedEarly.current,
        ...[...ids].filter((id) => {
          const item = find(id);
          return !item || !!item.pending;
        }),
      ].slice(-CONSUMED_MEMORY);
      write((prev) => ({
        queue: landSteerReplies(
          consumeSteers(prev.queue, consumed),
          prev.dropped.filter((q) => ids.has(q.id)),
        ),
        dropped: prev.dropped.some((q) => ids.has(q.id))
          ? prev.dropped.filter((q) => !ids.has(q.id))
          : prev.dropped,
      }));
    },
    [find, write],
  );

  const undeliver = useCallback(
    (id: string) =>
      write((prev) => ({
        queue: dropSteers(prev.queue, [id]),
        dropped: [
          ...prev.dropped,
          ...prev.queue.items.filter((q) => q.id === id),
        ],
      })),
    [write],
  );

  const refuseCancel = useCallback(
    (id: string, note?: string) =>
      update((queue) => markSteerNotCancellable(queue, id, note)),
    [update],
  );
  const markTaken = useCallback(
    (id: string) => update((queue) => markSteerTaken(queue, id)),
    [update],
  );
  const markWithdrawing = useCallback(
    (id: string, withdrawing: boolean) =>
      update((queue) => markSteerWithdrawing(queue, id, withdrawing)),
    [update],
  );
  const markChanging = useCallback<SteerQueue["markChanging"]>(
    (id, changing) => update((queue) => markSteerChanging(queue, id, changing)),
    [update],
  );
  const applyReceipt = useCallback<SteerQueue["applyReceipt"]>(
    (id, receipt) => update((queue) => applySteerReceipt(queue, id, receipt)),
    [update],
  );

  /*
    轮末残留不静默清掉：用户刚敲完的那段字凭空消失、且无从补救，比多一条横幅糟得多
    （规格决策 4）。已经有一份暂存着时接在它后面。没有残留时队列照样可能变了：引擎说已经
    没有了的那几条此刻离开队列（见 settleSteerTurn）。
  */
  const endTurn = useCallback(
    (ok: boolean) =>
      write((prev) => {
        const { queue, undelivered } = settleSteerTurn(prev.queue, ok);
        return {
          queue,
          dropped:
            undelivered.length > 0
              ? [...prev.dropped, ...undelivered]
              : prev.dropped,
        };
      }),
    [write],
  );

  const clearDropped = useCallback(
    () =>
      write((prev) =>
        prev.dropped.length === 0 ? prev : { ...prev, dropped: [] },
      ),
    [write],
  );
  const takeDropped = useCallback(() => {
    const draft = steerDraft(latest.current.dropped);
    clearDropped();
    return draft;
  }, [clearDropped]);

  const noteStop = useCallback(() => {
    stops.current += 1;
  }, []);
  const stopCount = useCallback(() => stops.current, []);

  const reset = useCallback(() => {
    latest.current = EMPTY;
    consumedEarly.current = [];
    droppedAliases.current.clear();
    setState(EMPTY);
  }, []);

  return {
    items: state.queue.items,
    dropped: state.dropped,
    whereIs,
    find,
    queuedIds,
    enqueue,
    queuedSurfaceReplies,
    adopt,
    consume,
    drop: remove,
    undeliver,
    refuseCancel,
    markTaken,
    markWithdrawing,
    markChanging,
    applyReceipt,
    endTurn,
    noteStop,
    stopCount,
    takeDropped,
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
  return steerRefs((event as { steers?: unknown } | undefined)?.steers);
}

/**
 * 引擎为排队消息自开的一轮回答了哪几条（开轮帧的 `queued`）。这几条没有单独的
 * `steer_consumed`，排队清单只能凭这一格清掉。
 */
export function queuedTurnRefs(
  frame: { queued?: unknown } | undefined,
): ConsumedSteerRef[] {
  return steerRefs(frame?.queued);
}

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

/**
 * 手机上轮末没送到的插话：不挂「恢复为草稿 / 丢弃」条，而是按「恢复为草稿」同一条规矩
 * （appendDraft：空行分隔、接在后面不覆盖，图片一并放回）自动放回输入框，由一行说明告知（规格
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
    const { text, images } = steerDraft(fresh);
    handle.appendDraft(text, images);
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

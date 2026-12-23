/**
 * 「整理中」：哪些会话刚按过「整理成审阅」、还没有结果。
 *
 * 服务端与执行端都不记这件事，所以由这个浏览器从看得见的帧里推出来。它结束于三件事
 * 之一：这条会话出现了审阅（`endArrange`，由看列表的那一方说）、那条消息被撤回、或
 * **处理那条消息的那一轮**结束。最后一件不能写成「任意一轮结束」：会话忙时这条消息
 * 排在后面，眼下这一轮结束时它还没轮到。
 *
 * 状态按会话记在模块里（并进 sessionStorage），不放在组件里：收起侧边、切走再回来、
 * 刷新页面，它都还在。
 */
import { EventSteerConsumed } from "@agentre-hub/agentre-wire";

import {
  consumedSteerRefs,
  queuedTurnRefs,
} from "@/components/session/useSteerQueue";
import { acquireRelayClient, type RelayLease } from "@/lib/relayClientPool";
import { conversationTarget } from "@/lib/relayTarget";
import {
  peekTrackedQueuedIds,
  subscribeQueuedChanges,
  trackQueuedSteer,
} from "@/lib/reviewQueued";

const STORAGE_KEY = "agentre:review-arranging";

/**
 * 账号镜像比执行端慢几秒：一轮刚开起来时它可能还说着「空闲」。没见它说过「在跑」的
 * 那一段里，这么久之内的「空闲」不算数。
 */
const MIRROR_LAG_MS = 10_000;

/**
 * - `sending`：文案在取、消息在发；
 * - `queued`：排着，等执行端取走；
 * - `taken`：刚被取走，之后还没有别的帧。执行端在轮末取走时，紧跟着的是**前一轮**的
 *   终态；在轮内取走时，后面一定先有这一轮的输出。凭这一点分得清接下来那个终态属于谁；
 * - `running`：处理它的那一轮在跑。
 */
type Arrange =
  | { phase: "sending"; seen: TurnSignal[] }
  | { phase: "queued"; queuedId: string; sawBusy: boolean }
  | { phase: "taken" | "running"; since: number; sawBusy: boolean };

type TurnSignal =
  | { kind: "consumed"; ids: readonly string[] }
  | { kind: "output" }
  | { kind: "turnEnded"; ok: boolean };

const records = new Map<string, Arrange>();
const watches = new Map<string, { lease: RelayLease | null }>();
const listeners = new Set<() => void>();
let hydrated = false;

/** 一个信号之后的状态；null = 整理中结束。 */
function next(record: Arrange, signal: TurnSignal): Arrange | null {
  switch (record.phase) {
    case "sending": {
      // 取走那一帧可能比 steer 的应答先到，而句柄要等应答才知道：先记着，见 arrangeSent。
      const last = record.seen.at(-1);
      if (signal.kind !== "consumed" && !last) return record;
      if (signal.kind === "output" && last?.kind === "output") return record;
      return { phase: "sending", seen: [...record.seen, signal] };
    }
    case "queued":
      return signal.kind === "consumed" && signal.ids.includes(record.queuedId)
        ? { phase: "taken", since: Date.now(), sawBusy: record.sawBusy }
        : record;
    case "taken":
      if (signal.kind === "consumed") return record;
      // 没有正常收尾的一轮，执行端不会替用户接着开下一轮。
      if (signal.kind === "turnEnded" && !signal.ok) return null;
      return { ...record, phase: "running" };
    case "running":
      return signal.kind === "turnEnded" ? null : record;
  }
}

function persist(): void {
  try {
    // 还在发送的那条不存：刷新之后没有人知道它发没发出去。
    const kept = [...records].filter(([, r]) => r.phase !== "sending");
    if (kept.length === 0) sessionStorage.removeItem(STORAGE_KEY);
    else
      sessionStorage.setItem(
        STORAGE_KEY,
        JSON.stringify(Object.fromEntries(kept)),
      );
  } catch {
    // 存储不可用时只留在内存里。
  }
}

function parseStored(conversation: string, value: unknown): Arrange | null {
  if (typeof value !== "object" || value === null) return null;
  const { phase, queuedId, since } = value as Record<string, unknown>;
  if (phase === "queued") {
    return typeof queuedId === "string" &&
      peekTrackedQueuedIds(conversation).includes(queuedId)
      ? { phase, queuedId, sawBusy: false }
      : null;
  }
  return (phase === "taken" || phase === "running") && typeof since === "number"
    ? { phase, since, sawBusy: false }
    : null;
}

function hydrate(): void {
  if (hydrated) return;
  hydrated = true;
  try {
    const raw = sessionStorage.getItem(STORAGE_KEY);
    if (!raw) return;
    const stored = JSON.parse(raw) as unknown;
    if (typeof stored !== "object" || stored === null) return;
    for (const [conversation, value] of Object.entries(stored)) {
      const record = parseStored(conversation, value);
      if (record) records.set(conversation, record);
    }
  } catch {
    // 读不出来就当没有。
  }
}

function write(conversation: string, record: Arrange | null): void {
  const before = records.has(conversation);
  if (record) records.set(conversation, record);
  else records.delete(conversation);
  persist();
  if (record) watch(conversation);
  else unwatch(conversation);
  if (before !== records.has(conversation)) {
    for (const cb of [...listeners]) cb();
  }
}

function apply(conversation: string, signal: TurnSignal): void {
  const record = records.get(conversation);
  if (!record) return;
  const after = next(record, signal);
  if (after !== record) write(conversation, after);
}

/** 借一份租约看这条会话的帧。与详情视图同一条通道，视图收掉之后它接着看。 */
function watch(conversation: string): void {
  if (watches.has(conversation)) return;
  const holder: { lease: RelayLease | null } = { lease: null };
  watches.set(conversation, holder);
  const consumed = (refs: ReturnType<typeof consumedSteerRefs>) =>
    apply(conversation, {
      kind: "consumed",
      ids: refs.flatMap((ref) => (ref.queuedId ? [ref.queuedId] : [])),
    });
  const onFrame = (frame: { event?: unknown }) => {
    const kind = (frame.event as { kind?: string } | undefined)?.kind;
    if (kind === EventSteerConsumed) consumed(consumedSteerRefs(frame.event));
    else apply(conversation, { kind: "output" });
  };
  acquireRelayClient(
    conversationTarget(conversation),
    {
      onEvent: onFrame,
      onPreviewEvent: onFrame,
      onAutonomousTurnStarted: (frame) => {
        // 引擎自开的一轮：它回答的那几条写在开轮帧上，接下来的终态就是这一轮的。
        consumed(queuedTurnRefs(frame));
        apply(conversation, { kind: "output" });
      },
      onRunResultDone: (frame) =>
        apply(conversation, { kind: "turnEnded", ok: !frame.stopErrMsg }),
    },
    { waitForConnect: false },
  ).then(
    (lease) => {
      if (watches.get(conversation) === holder) holder.lease = lease;
      else lease.release();
    },
    () => {
      if (watches.get(conversation) === holder) watches.delete(conversation);
    },
  );
}

function unwatch(conversation: string): void {
  const holder = watches.get(conversation);
  watches.delete(conversation);
  holder?.lease?.release();
}

// 撤回，或查到会话已空闲：排着的那条不会再有人处理。取走也跟着记账走一遍——句柄一旦
// 从那本账上摘下来，就再也等不到后两种通知；自己的租约已经看到过的话，这里是空操作。
subscribeQueuedChanges((conversation, change) => {
  if (change.kind === "consumed") {
    apply(conversation, { kind: "consumed", ids: change.ids });
    return;
  }
  if (change.kind !== "withdrawn" && change.kind !== "idle") return;
  const record = records.get(conversation);
  if (record?.phase === "queued" && change.ids.includes(record.queuedId))
    write(conversation, null);
});

export function isArranging(conversation: string): boolean {
  hydrate();
  return records.has(conversation);
}

export function subscribeArranging(cb: () => void): () => void {
  hydrate();
  for (const conversation of records.keys()) watch(conversation);
  listeners.add(cb);
  return () => {
    listeners.delete(cb);
  };
}

/** 按下按钮。已经在整理中时返回 false，调用方不再发第二条。 */
export function beginArrange(conversation: string): boolean {
  if (isArranging(conversation)) return false;
  write(conversation, { phase: "sending", seen: [] });
  return true;
}

/** 消息交出去了：带句柄的是排进了正在跑的那一轮，没有的是它自己开了一轮。 */
export function arrangeSent(conversation: string, queuedId?: string): void {
  const record = records.get(conversation);
  if (record?.phase !== "sending") return;
  if (!queuedId) {
    write(conversation, {
      phase: "running",
      since: Date.now(),
      sawBusy: false,
    });
    return;
  }
  const at = record.seen.findIndex(
    (s) => s.kind === "consumed" && s.ids.includes(queuedId),
  );
  if (at < 0) {
    write(conversation, { phase: "queued", queuedId, sawBusy: false });
    trackQueuedSteer(conversation, queuedId);
    return;
  }
  // 应答回来之前就已经被取走：把它之后看到的那几个信号补上。
  let after: Arrange | null = {
    phase: "taken",
    since: Date.now(),
    sawBusy: false,
  };
  for (const signal of record.seen.slice(at + 1)) {
    if (after) after = next(after, signal);
  }
  write(conversation, after);
}

/** 没发出去，或这条会话已经有审阅了。 */
export function endArrange(conversation: string): void {
  if (isArranging(conversation)) write(conversation, null);
}

/**
 * 批量查询说了这条会话此刻的状态。终态帧可能漏看（视图关着、断线期间），查到空闲就
 * 收尾。排着的那条不在这里判：它跟着排队记账走（见上面的订阅）。
 */
export function noteArrangeLookup(
  conversation: string,
  state: "running" | "waiting" | "idle",
  requestedAt: number,
): void {
  hydrate();
  const record = records.get(conversation);
  if (!record || record.phase === "sending") return;
  if (state !== "idle") {
    if (!record.sawBusy) write(conversation, { ...record, sawBusy: true });
    return;
  }
  if (record.phase === "queued") return;
  if (record.sawBusy || requestedAt - record.since >= MIRROR_LAG_MS)
    write(conversation, null);
}

/** 仅单测隔离用。 */
export function resetArranging(): void {
  for (const conversation of [...watches.keys()]) unwatch(conversation);
  records.clear();
  hydrated = false;
  for (const cb of [...listeners]) cb();
}

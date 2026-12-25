/**
 * 审阅投递里还排着的那几条。状态以执行端推来的队列为准（`messageQueueStore`，与会话页同一份），
 * 这里只记「哪几条是审阅发出去的」，并为它们所在的对话借一条中继租约、接上对话收队列。
 *
 * 一条不在队列里了（送达、撤回、转为未发送、执行端重启）就摘掉；一条对话没有可摘的了就释放租约。
 * 这个页面排的并进 sessionStorage，刷新后接着看；别的界面排的从评论上写的编号得知，
 * 队列列出它之前不算排队中。
 */
import { applyQueueSnapshot } from "@agentre-hub/agentre-ui";
import {
  ErrCodeNoActiveTurn,
  ErrCodeSessionNotFound,
  rpcMethods,
  sessionListFromProtobuf,
} from "@agentre-hub/agentre-wire";

import { relayQueueActions } from "@/lib/messageQueueRpc";
import {
  keepMessageQueue,
  messageQueueStore,
  subscribeMessageQueues,
} from "@/lib/messageQueueStore";
import {
  RelayError,
  type MessageQueueFrame,
  type RelayClient,
} from "@/lib/relayClient";
import { acquireRelayClient, type RelayLease } from "@/lib/relayClientPool";
import { conversationTarget, machineTarget } from "@/lib/relayTarget";
import { sessionViewOwnsCursor } from "@/lib/sessionViewCursor";

const QUEUED_STORAGE_KEY = "agentre:review-queued-steers";
const QUEUED_FP_STORAGE_KEY = "agentre:review-queued-steers-fp";

interface Delivery {
  /** 队列到了这一版还没列出它，就是已经不在了；刷新后读回来的是 0：哪一份都作数。 */
  revision: number;
  /** 记它时队列所在的执行端进程；换了进程，旧队列里的就没了。 */
  hostRunId?: string;
  /** 队列列出过它。 */
  listed?: boolean;
  /** 只在评论上见过它的编号，还没有哪份队列列出它。 */
  unconfirmed?: boolean;
}

/** 审阅那边要知道的变化。`turnEnded` 只说一轮结束了，句柄一条没动。 */
export interface ReviewQueueChange {
  kind: "added" | "gone" | "turnEnded";
  ids: readonly string[];
}

type ReviewQueueListener = (
  conversationId: string,
  change: ReviewQueueChange,
) => void;

const deliveries = new Map<string, Map<string, Delivery>>();
const fingerprints = new Map<string, string>();
const watches = new Map<string, { lease: RelayLease | null }>();
const listeners = new Set<ReviewQueueListener>();
/** 已经不在队列里的。评论上一直写着编号，不能每读一次就再去看一遍。 */
const over = new Set<string>();
let hydrated = false;

function hydrate(): void {
  if (hydrated) return;
  hydrated = true;
  try {
    const stored = JSON.parse(
      sessionStorage.getItem(QUEUED_STORAGE_KEY) ?? "{}",
    ) as Record<string, unknown>;
    const storedFps = JSON.parse(
      sessionStorage.getItem(QUEUED_FP_STORAGE_KEY) ?? "{}",
    ) as Record<string, unknown>;
    for (const [conversation, list] of Object.entries(stored ?? {})) {
      if (!Array.isArray(list)) continue;
      const ids = list.filter(
        (x): x is string => typeof x === "string" && x.length > 0,
      );
      if (ids.length === 0) continue;
      deliveries.set(
        conversation,
        new Map(ids.map((id) => [id, { revision: 0 }])),
      );
      const fp = storedFps?.[conversation];
      if (typeof fp === "string" && fp.trim()) {
        fingerprints.set(conversation, fp.trim());
      }
    }
  } catch {
    // 读不出来就当没有。
  }
}

const confirmedIds = (conversationId: string): string[] =>
  [...(deliveries.get(conversationId) ?? [])].flatMap(([id, delivery]) =>
    delivery.unconfirmed ? [] : id,
  );

function persist(): void {
  try {
    const ids = [...deliveries.keys()]
      .map((c) => [c, confirmedIds(c)] as const)
      .filter(([, open]) => open.length > 0);
    const fps = ids.flatMap(([c]) => {
      const fp = fingerprints.get(c);
      return fp ? [[c, fp] as const] : [];
    });
    if (ids.length === 0) sessionStorage.removeItem(QUEUED_STORAGE_KEY);
    else
      sessionStorage.setItem(
        QUEUED_STORAGE_KEY,
        JSON.stringify(Object.fromEntries(ids)),
      );
    if (fps.length === 0) sessionStorage.removeItem(QUEUED_FP_STORAGE_KEY);
    else
      sessionStorage.setItem(
        QUEUED_FP_STORAGE_KEY,
        JSON.stringify(Object.fromEntries(fps)),
      );
  } catch {
    // 存储不可用时只留在内存里。
  }
}

function notify(conversationId: string, change: ReviewQueueChange): void {
  for (const listener of [...listeners]) listener(conversationId, change);
}

function release(conversationId: string): void {
  const watch = watches.get(conversationId);
  if (!watch) return;
  watches.delete(conversationId);
  keepMessageQueue(conversationId, false);
  watch.lease?.release();
}

function forget(conversationId: string, ids: readonly string[]): void {
  const open = deliveries.get(conversationId);
  if (!open) return;
  const shown = confirmedIds(conversationId);
  const gone = ids.filter((id) => open.delete(id));
  if (gone.length === 0) return;
  for (const id of gone) over.add(id);
  if (open.size === 0) {
    deliveries.delete(conversationId);
    fingerprints.delete(conversationId);
    release(conversationId);
  }
  persist();
  const left = gone.filter((id) => shown.includes(id));
  if (left.length > 0) notify(conversationId, { kind: "gone", ids: left });
}

/**
 * 按此刻那份队列摘掉已经不在的。`current`：这一份是接上对话后收到的，没列出来就是没在排；
 * 会话页留着的那份可能更旧，说明不了。
 */
function settle(conversationId: string, current = false): void {
  const open = deliveries.get(conversationId);
  const snapshot = messageQueueStore(conversationId).get().snapshot;
  if (!open || !snapshot) return;
  const gone: string[] = [];
  const added: string[] = [];
  for (const [id, delivery] of open) {
    if (snapshot.queued.some((m) => m.id === id)) {
      if (delivery.unconfirmed) added.push(id);
      delivery.unconfirmed = false;
      delivery.listed = true;
      delivery.hostRunId = snapshot.hostRunId;
    } else if (delivery.unconfirmed) {
      if (current) gone.push(id);
    } else if (
      delivery.listed ||
      snapshot.undelivered.some((m) => m.id === id) ||
      (delivery.hostRunId && delivery.hostRunId !== snapshot.hostRunId) ||
      snapshot.revision >= delivery.revision
    ) {
      gone.push(id);
    }
  }
  if (added.length > 0) {
    persist();
    notify(conversationId, { kind: "added", ids: added });
  }
  forget(conversationId, gone);
}

// 队列也可能是会话页收进来的。
subscribeMessageQueues(() => {
  for (const conversationId of [...deliveries.keys()]) settle(conversationId);
});

function receive({ conversationId, snapshot }: MessageQueueFrame): void {
  messageQueueStore(conversationId).update((s) =>
    applyQueueSnapshot(s, snapshot),
  );
  settle(conversationId, true);
}

/**
 * 接上这条对话：执行端接上时把当前队列发来一份。交回发起端指纹；这条对话已经接不回来
 * （执行端重启打断了它、或删掉了）交回 null，它的队列也就没了。
 */
async function attach(
  client: RelayClient,
  conversationId: string,
): Promise<{ origin: string | undefined } | null> {
  let origin: string | undefined;
  let known = false;
  try {
    const list = sessionListFromProtobuf(
      await client.request(rpcMethods.sessionList, {
        conversationIds: [conversationId],
      }),
    );
    origin =
      list.sessions
        .find((s) => s.conversationId === conversationId)
        ?.peerFingerprint?.trim() || undefined;
    known = true;
  } catch {
    // 问不到发起端就按自己接。
  }
  try {
    const { latestSeq } = await client.attach(conversationId, origin);
    // 这里不读历史：游标还在起点的话挪到最新，免得下一帧被当成跳号、整段补拉。
    // 会话页开着时游标归它。
    if (
      latestSeq > 0 &&
      !sessionViewOwnsCursor(conversationId) &&
      !client.isCatchingUp(conversationId) &&
      client.getCursor(conversationId, origin) === 0
    ) {
      client.setCursor(conversationId, latestSeq, origin);
    }
  } catch (err: unknown) {
    const lost =
      err instanceof RelayError &&
      (err.code === ErrCodeNoActiveTurn ||
        (known && err.code === ErrCodeSessionNotFound));
    if (lost) return null;
    throw err;
  }
  return { origin };
}

function watch(conversationId: string): void {
  if (watches.has(conversationId)) return;
  const holder: { lease: RelayLease | null } = { lease: null };
  watches.set(conversationId, holder);
  keepMessageQueue(conversationId, true);

  const connect = () => {
    if (!holder.lease || watches.get(conversationId) !== holder) return;
    const asked = [...(deliveries.get(conversationId)?.keys() ?? [])];
    attach(holder.lease.client, conversationId).then(
      (attached) => {
        if (!attached) forget(conversationId, asked);
      },
      // 机器不在线等：重连上了再接。
      () => {},
    );
  };
  const fp = fingerprints.get(conversationId);
  acquireRelayClient(
    fp ? machineTarget(fp) : conversationTarget(conversationId),
    {
      onMessageQueue: (frame) => {
        if (frame.conversationId === conversationId) receive(frame);
      },
      onStateChange: (state) => {
        if (state === "connected") connect();
      },
      onRunResultDone: () =>
        notify(conversationId, { kind: "turnEnded", ids: [] }),
    },
    { waitForConnect: false },
  ).then(
    (lease) => {
      if (watches.get(conversationId) !== holder) {
        lease.release();
        return;
      }
      holder.lease = lease;
      if (lease.client.state === "connected") connect();
    },
    // 下一次读这条对话时再借。
    () => {
      if (watches.get(conversationId) === holder) release(conversationId);
    },
  );
}

/** 记下审阅排进一条对话的一条。`queueRevision` 是排队应答里那时的队列版本。 */
export function trackReviewDelivery(
  conversationId: string,
  queuedId: string,
  {
    deviceFingerprint,
    queueRevision,
  }: { deviceFingerprint?: string; queueRevision?: number } = {},
): void {
  if (!conversationId || !queuedId) return;
  hydrate();
  const open = deliveries.get(conversationId) ?? new Map<string, Delivery>();
  deliveries.set(conversationId, open);
  const fp = deviceFingerprint?.trim();
  if (fp) fingerprints.set(conversationId, fp);
  const known = open.get(queuedId);
  const added = !known || known.unconfirmed === true;
  if (added) {
    const snapshot = messageQueueStore(conversationId).get().snapshot;
    open.set(queuedId, {
      // 应答没给版本时，手里这份早于它，下一份起才说得上。
      revision: queueRevision || (snapshot ? snapshot.revision + 1 : 0),
      hostRunId: snapshot?.hostRunId,
    });
  }
  persist();
  watch(conversationId);
  if (added) notify(conversationId, { kind: "added", ids: [queuedId] });
  settle(conversationId);
}

/** 评论上写着它排进了这条对话，可能是别的界面排的，也可能早就送达了：以队列为准。 */
export function expectReviewDelivery(
  conversationId: string,
  queuedId: string,
  deviceFingerprint?: string,
): void {
  hydrate();
  const open = deliveries.get(conversationId) ?? new Map<string, Delivery>();
  if (over.has(queuedId) || open.has(queuedId)) return;
  open.set(queuedId, { revision: 0, unconfirmed: true });
  deliveries.set(conversationId, open);
  const fp = deviceFingerprint?.trim();
  if (fp && !fingerprints.has(conversationId)) {
    fingerprints.set(conversationId, fp);
  }
  settle(conversationId);
}

/** 此刻排着的那几条。只读，不为它借租约。 */
export function peekReviewQueuedIds(conversationId: string): string[] {
  hydrate();
  return confirmedIds(conversationId);
}

/** 同上，并接着看它。`busy`：对话正在跑，别的界面排的那几条也可能还在。 */
export function getReviewQueuedIds(
  conversationId: string,
  busy = false,
): string[] {
  if (
    peekReviewQueuedIds(conversationId).length > 0 ||
    (busy && deliveries.has(conversationId))
  ) {
    watch(conversationId);
  }
  return peekReviewQueuedIds(conversationId);
}

export function subscribeReviewQueue(cb: ReviewQueueListener): () => void {
  listeners.add(cb);
  return () => {
    listeners.delete(cb);
  };
}

/**
 * 撤回排着的一条：与排队条的「删除」同一个动作。交回有没有撤到；送达了、别处处理了、撤不回
 * 都是 false。
 */
export async function withdrawReviewDelivery(
  client: RelayClient,
  conversationId: string,
  queuedId: string,
): Promise<boolean> {
  const attached = await attach(client, conversationId);
  if (!attached) return false;
  const snapshot = client.messageQueue(conversationId);
  if (snapshot) receive({ conversationId, snapshot });
  let removed = false;
  await relayQueueActions({
    client,
    conversationId,
    origin: attached.origin,
    onRemoved: (ids) => {
      removed ||= ids.includes(queuedId);
    },
  }).remove(queuedId);
  if (removed) forget(conversationId, [queuedId]);
  return removed;
}

/** 仅单测隔离用。 */
export function resetReviewQueueWatch(): void {
  for (const conversationId of [...watches.keys()]) release(conversationId);
  deliveries.clear();
  fingerprints.clear();
  over.clear();
  hydrated = false;
  try {
    sessionStorage.removeItem(QUEUED_STORAGE_KEY);
    sessionStorage.removeItem(QUEUED_FP_STORAGE_KEY);
  } catch {
    // 忽略。
  }
}

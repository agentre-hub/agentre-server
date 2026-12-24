/**
 * 本浏览器在审阅中通过 runtime.steer 排队的句柄追踪（见 useSteerQueue.ts）。
 *
 * 协议无法列出远端排队消息，所以只在 sessionStorage + 内存中记下本浏览器排入的
 * (conversationId, queuedId)。仅为当前存在排队句柄的会话借用一条中继事件租约，
 * 该会话不再有排队项时立即释放租约。一条句柄只有三种离开的办法：
 *
 *  - 被取走（`steer_consumed`）。轮末执行端按批接着送，送出的那几条也先发这一帧；引擎
 *    为它自开一轮时没有这一帧，写在开轮帧的 `queued` 里；
 *  - 被撤回（对端确认移除）；
 *  - 查到会话已经空闲：不在跑也不在等回答的会话没有排着的消息。取走与轮末两帧都可能
 *    落在租约挂上之前，漏掉了就只有这一条能把它摘下来。
 *
 * 轮末本身不摘：前一轮结束时它可能还排着（前面那条是单独占一轮的压缩命令，或那一轮
 * 出错收场，执行端把它留给下一轮）。
 */
import { EventSteerConsumed } from "@agentre-hub/agentre-wire";

import {
  consumedSteerRefs,
  queuedTurnRefs,
} from "@/components/session/useSteerQueue";
import { acquireRelayClient, type RelayLease } from "@/lib/relayClientPool";
import { conversationTarget, machineTarget } from "@/lib/relayTarget";

const QUEUED_STORAGE_KEY = "agentre:review-queued-steers";
const QUEUED_FP_STORAGE_KEY = "agentre:review-queued-steers-fp";

const queuedByConv = new Map<string, Set<string>>();
const deviceFingerprintByConv = new Map<string, string>();
const leasesByConv = new Map<
  string,
  { lease: RelayLease | null; active: boolean }
>();
/** 排队记账变了：哪几条、怎么变的。`turnEnded` 只说一轮结束了，句柄一条没动。 */
export interface QueuedChange {
  kind: "added" | "consumed" | "withdrawn" | "idle" | "turnEnded";
  ids: readonly string[];
}

type QueuedListener = (conversationId: string, change: QueuedChange) => void;

const listeners = new Set<QueuedListener>();

let hydrated = false;

function hydrateFromStorage(): void {
  if (hydrated) return;
  hydrated = true;
  try {
    const raw = sessionStorage.getItem(QUEUED_STORAGE_KEY);
    if (!raw) return;
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    if (!parsed || typeof parsed !== "object") return;
    for (const [conv, list] of Object.entries(parsed)) {
      if (!Array.isArray(list)) continue;
      const ids = list.filter(
        (x): x is string => typeof x === "string" && x.length > 0,
      );
      if (ids.length > 0) {
        queuedByConv.set(conv, new Set(ids));
      }
    }
    const rawFP = sessionStorage.getItem(QUEUED_FP_STORAGE_KEY);
    if (rawFP) {
      const parsedFP = JSON.parse(rawFP) as Record<string, unknown>;
      if (parsedFP && typeof parsedFP === "object") {
        for (const [conv, fp] of Object.entries(parsedFP)) {
          if (typeof fp === "string" && fp.trim() && queuedByConv.has(conv)) {
            deviceFingerprintByConv.set(conv, fp.trim());
          }
        }
      }
    }
  } catch {
    // 受限环境忽略存储读取失败。
  }
}

function persistToStorage(): void {
  try {
    const obj: Record<string, string[]> = {};
    const fps: Record<string, string> = {};
    for (const [conv, set] of queuedByConv) {
      if (set.size > 0) {
        obj[conv] = Array.from(set);
        const fp = deviceFingerprintByConv.get(conv);
        if (fp) fps[conv] = fp;
      }
    }
    if (Object.keys(obj).length === 0) {
      sessionStorage.removeItem(QUEUED_STORAGE_KEY);
      sessionStorage.removeItem(QUEUED_FP_STORAGE_KEY);
    } else {
      sessionStorage.setItem(QUEUED_STORAGE_KEY, JSON.stringify(obj));
      if (Object.keys(fps).length === 0) {
        sessionStorage.removeItem(QUEUED_FP_STORAGE_KEY);
      } else {
        sessionStorage.setItem(QUEUED_FP_STORAGE_KEY, JSON.stringify(fps));
      }
    }
  } catch {
    // 忽略存储配额错误。
  }
}

function notify(conversationId: string, change: QueuedChange): void {
  for (const cb of [...listeners]) cb(conversationId, change);
}

function releaseLeaseIfEmpty(conversationId: string): void {
  const set = queuedByConv.get(conversationId);
  if (set && set.size > 0) return;
  queuedByConv.delete(conversationId);
  deviceFingerprintByConv.delete(conversationId);
  const holder = leasesByConv.get(conversationId);
  if (!holder) return;
  holder.active = false;
  leasesByConv.delete(conversationId);
  holder.lease?.release();
}

function ensureConversationWatch(conversationId: string): void {
  if (leasesByConv.has(conversationId)) return;
  const holder: { lease: RelayLease | null; active: boolean } = {
    lease: null,
    active: true,
  };
  leasesByConv.set(conversationId, holder);

  const consume = (refs: ReturnType<typeof consumedSteerRefs>) => {
    const ids = refs
      .map((r) => r.queuedId)
      .filter((id): id is string => Boolean(id));
    if (ids.length > 0) removeQueuedIds(conversationId, ids, "consumed");
  };
  const handleSteerEvent = (frame: { event?: unknown }) => {
    const kind = (frame.event as { kind?: string } | undefined)?.kind;
    if (kind === EventSteerConsumed) consume(consumedSteerRefs(frame.event));
  };

  const fp = deviceFingerprintByConv.get(conversationId);
  void acquireRelayClient(
    fp ? machineTarget(fp) : conversationTarget(conversationId),
    {
      onEvent: handleSteerEvent,
      onPreviewEvent: handleSteerEvent,
      onAutonomousTurnStarted: (frame) => consume(queuedTurnRefs(frame)),
      onRunResultDone: () => {
        // 让在看的那些重新查一次：空闲了的话，剩下的由那次应答摘掉。
        notify(conversationId, { kind: "turnEnded", ids: [] });
      },
    },
    { waitForConnect: false },
  )
    .then((lease) => {
      if (!holder.active) {
        lease.release();
        return;
      }
      holder.lease = lease;
    })
    .catch(() => {
      if (leasesByConv.get(conversationId) === holder) {
        leasesByConv.delete(conversationId);
      }
    });
}

function removeQueuedIds(
  conversationId: string,
  ids: readonly string[],
  kind: "consumed" | "withdrawn" | "idle",
): void {
  hydrateFromStorage();
  const set = queuedByConv.get(conversationId);
  if (!set) return;
  const removed = ids.filter((id) => set.delete(id));
  if (removed.length === 0) return;
  releaseLeaseIfEmpty(conversationId);
  persistToStorage();
  notify(conversationId, { kind, ids: removed });
}

/**
 * 查到这条会话已空闲：摘掉 `ids`——**发出那次查询时**就排着的那几条。之后才排进去的
 * 不在其内，那份应答说的是它们之前的事。
 */
export function settleQueuedOnIdle(
  conversationId: string,
  ids: readonly string[],
): void {
  removeQueuedIds(conversationId, ids, "idle");
}

export function trackQueuedSteer(
  conversationId: string,
  queuedId: string,
  deviceFingerprint?: string,
): void {
  if (!conversationId || !queuedId) return;
  hydrateFromStorage();
  let set = queuedByConv.get(conversationId);
  if (!set) {
    set = new Set();
    queuedByConv.set(conversationId, set);
  }
  const fp = deviceFingerprint?.trim();
  const fpUpdated = Boolean(
    fp && deviceFingerprintByConv.get(conversationId) !== fp,
  );
  if (fp) deviceFingerprintByConv.set(conversationId, fp);
  const added = !set.has(queuedId);
  set.add(queuedId);
  ensureConversationWatch(conversationId);
  if (added || fpUpdated) {
    persistToStorage();
  }
  if (added) {
    notify(conversationId, { kind: "added", ids: [queuedId] });
  }
}

/** 对端确认移除了这一条（撤回）。 */
export function untrackQueuedSteer(
  conversationId: string,
  queuedId: string,
): void {
  removeQueuedIds(conversationId, [queuedId], "withdrawn");
}

/** 此刻排着的那几条。只读，不为它借租约。 */
export function peekTrackedQueuedIds(conversationId: string): string[] {
  hydrateFromStorage();
  return Array.from(queuedByConv.get(conversationId) ?? []);
}

export function getTrackedQueuedIds(conversationId: string): string[] {
  const ids = peekTrackedQueuedIds(conversationId);
  if (ids.length > 0) ensureConversationWatch(conversationId);
  return ids;
}

export function subscribeQueuedChanges(cb: QueuedListener): () => void {
  listeners.add(cb);
  return () => {
    listeners.delete(cb);
  };
}

/** 仅单测隔离用。 */
export function resetTrackedQueuedSteers(): void {
  for (const [, holder] of leasesByConv) {
    holder.active = false;
    holder.lease?.release();
  }
  leasesByConv.clear();
  queuedByConv.clear();
  deviceFingerprintByConv.clear();
  hydrated = false;
  try {
    sessionStorage.removeItem(QUEUED_STORAGE_KEY);
    sessionStorage.removeItem(QUEUED_FP_STORAGE_KEY);
  } catch {
    // 忽略。
  }
}

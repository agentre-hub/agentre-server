/**
 * 本浏览器在审阅中通过 runtime.steer 排队的句柄追踪（见 useSteerQueue.ts）。
 *
 * 协议无法列出远端排队消息，所以只在 sessionStorage + 内存中记下本浏览器排入的
 * (conversationId, queuedId)。仅为当前存在排队句柄的会话借用一条中继事件租约，
 * 收到 `steer_consumed` 或轮末 `onRunResultDone`（或主动撤回成功）时摘除句柄，
 * 该会话不再有排队项时立即释放租约。
 */
import { EventSteerConsumed } from "@agentre-hub/agentre-wire";

import { consumedSteerRefs } from "@/components/session/useSteerQueue";
import { acquireRelayClient, type RelayLease } from "@/lib/relayClientPool";
import { conversationTarget } from "@/lib/relayTarget";

const QUEUED_STORAGE_KEY = "agentre:review-queued-steers";

const queuedByConv = new Map<string, Set<string>>();
const leasesByConv = new Map<
  string,
  { lease: RelayLease | null; active: boolean }
>();
const listeners = new Set<(conversationId: string) => void>();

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
  } catch {
    // 受限环境忽略存储读取失败。
  }
}

function persistToStorage(): void {
  try {
    const obj: Record<string, string[]> = {};
    for (const [conv, set] of queuedByConv) {
      if (set.size > 0) obj[conv] = Array.from(set);
    }
    if (Object.keys(obj).length === 0) {
      sessionStorage.removeItem(QUEUED_STORAGE_KEY);
    } else {
      sessionStorage.setItem(QUEUED_STORAGE_KEY, JSON.stringify(obj));
    }
  } catch {
    // 忽略存储配额错误。
  }
}

function notify(conversationId: string): void {
  for (const cb of [...listeners]) cb(conversationId);
}

function releaseLeaseIfEmpty(conversationId: string): void {
  const set = queuedByConv.get(conversationId);
  if (set && set.size > 0) return;
  queuedByConv.delete(conversationId);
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

  const handleSteerEvent = (frame: { event?: unknown }) => {
    const kind = (frame.event as { kind?: string } | undefined)?.kind;
    if (kind !== EventSteerConsumed) return;
    const refs = consumedSteerRefs(frame.event);
    const ids = refs
      .map((r) => r.queuedId)
      .filter((id): id is string => Boolean(id));
    if (ids.length > 0) removeQueuedIds(conversationId, ids);
  };

  void acquireRelayClient(
    conversationTarget(conversationId),
    {
      onEvent: handleSteerEvent,
      onPreviewEvent: handleSteerEvent,
      onRunResultDone: () => {
        clearQueuedForConversation(conversationId);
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

function removeQueuedIds(conversationId: string, ids: readonly string[]): void {
  hydrateFromStorage();
  const set = queuedByConv.get(conversationId);
  if (!set) return;
  let changed = false;
  for (const id of ids) {
    if (set.delete(id)) changed = true;
  }
  if (!changed) return;
  releaseLeaseIfEmpty(conversationId);
  persistToStorage();
  notify(conversationId);
}

export function clearQueuedForConversation(conversationId: string): void {
  hydrateFromStorage();
  const set = queuedByConv.get(conversationId);
  if (!set || set.size === 0) return;
  set.clear();
  releaseLeaseIfEmpty(conversationId);
  persistToStorage();
  notify(conversationId);
}

export function trackQueuedSteer(
  conversationId: string,
  queuedId: string,
): void {
  if (!conversationId || !queuedId) return;
  hydrateFromStorage();
  let set = queuedByConv.get(conversationId);
  if (!set) {
    set = new Set();
    queuedByConv.set(conversationId, set);
  }
  const added = !set.has(queuedId);
  set.add(queuedId);
  ensureConversationWatch(conversationId);
  if (added) {
    persistToStorage();
    notify(conversationId);
  }
}

export function untrackQueuedSteer(
  conversationId: string,
  queuedId: string,
): void {
  removeQueuedIds(conversationId, [queuedId]);
}

export function getTrackedQueuedIds(conversationId: string): string[] {
  hydrateFromStorage();
  const set = queuedByConv.get(conversationId);
  if (!set || set.size === 0) return [];
  ensureConversationWatch(conversationId);
  return Array.from(set);
}

export function subscribeQueuedChanges(
  cb: (conversationId: string) => void,
): () => void {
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
  hydrated = false;
  try {
    sessionStorage.removeItem(QUEUED_STORAGE_KEY);
  } catch {
    // 忽略。
  }
}

/**
 * 每条对话排队中与未发送的消息。状态怎么变归共享包的纯函数，这里只按对话存放：请求在途时右栏
 * 可能已经换了一条对话，应答照样要落回它自己那一格。
 */
import {
  createMessageQueue,
  ownMessageIds,
  queuedReplies,
  type MessageQueueState,
  type MessageQueueStore,
  type SteerDraft,
  type SurfaceRepliesPort,
} from "@agentre-hub/agentre-ui";
import { useSyncExternalStore } from "react";

/**
 * 撤回、恢复交回来，还没放进输入框的内容。`undelivered` 是其中自动领回的没送到的条数，
 * 手机上的说明要写。
 */
export type ReturnedDraft = SteerDraft & { undelivered: number };

const queues = new Map<string, MessageQueueState>();
const drafts = new Map<string, ReturnedDraft>();
const listeners = new Set<() => void>();
const kept = new Set<string>();

function notify(): void {
  for (const listener of [...listeners]) listener();
}

/** 任何一条对话的队列或交回的草稿变了。 */
export function subscribeMessageQueues(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

const ownIdsKey = (conversationId: string) =>
  `agentre:own-queued:${conversationId}`;

function readOwnIds(conversationId: string): string[] {
  try {
    const stored: unknown = JSON.parse(
      sessionStorage.getItem(ownIdsKey(conversationId)) ?? "[]",
    );
    return Array.isArray(stored)
      ? stored.filter((id): id is string => typeof id === "string")
      : [];
  } catch {
    return [];
  }
}

/** 记下这个页面发出、还没了结的编号，刷新后仍认得哪些是自己发的；了结了的不再占着。 */
function saveOwnIds(conversationId: string, state: MessageQueueState): void {
  const { snapshot, local, unanswered } = state;
  let ids = ownMessageIds(state);
  // 队列还没到之前说不出哪几条了结了。
  if (snapshot) {
    const open = new Set(
      [
        ...snapshot.queued,
        ...snapshot.undelivered,
        ...local,
        ...unanswered.flatMap((claim) => claim.entries),
      ].map((message) => message.id),
    );
    ids = ids.filter((id) => open.has(id));
  }
  try {
    const key = ownIdsKey(conversationId);
    if (ids.length > 0) sessionStorage.setItem(key, JSON.stringify(ids));
    else sessionStorage.removeItem(key);
  } catch {
    // 存储不可用时只是刷新后认不出。
  }
}

function queueOf(conversationId: string): MessageQueueState {
  let queue = queues.get(conversationId);
  if (!queue) {
    queue = createMessageQueue(readOwnIds(conversationId));
    queues.set(conversationId, queue);
  }
  return queue;
}

/** 一条对话的那一格，交给共享包的 `messageQueueActions`。 */
export const messageQueueStore = (
  conversationId: string,
): MessageQueueStore => ({
  get: () => queueOf(conversationId),
  update: (fn) => {
    const current = queueOf(conversationId);
    const next = fn(current);
    if (next === current) return;
    queues.set(conversationId, next);
    saveOwnIds(conversationId, next);
    notify();
  },
});

/** 订阅一条对话的队列；别的对话变了不重渲染。 */
export const useMessageQueue = (conversationId: string): MessageQueueState =>
  useSyncExternalStore(subscribeMessageQueues, () => queueOf(conversationId));

/** 界面插件据此判断「是否已经回答过」。 */
export const queuedSurfaceReplies = (
  conversationId: string,
): NonNullable<SurfaceRepliesPort["queued"]> => ({
  getSnapshot: () => queuedReplies(queueOf(conversationId)),
  subscribe: subscribeMessageQueues,
});

/**
 * 不再看这条对话了。执行端那一份再打开时会重新给；只有这个页面留着原文的、应答还没回来的
 * 才接着留。别处还要看的（`keepMessageQueue`）也留着。
 */
export function leaveMessageQueue(conversationId: string): void {
  if (kept.has(conversationId)) return;
  const { local, unanswered, busy } = queueOf(conversationId);
  if (local.length > 0 || unanswered.length > 0 || Object.keys(busy).length > 0)
    return;
  queues.delete(conversationId);
}

/** 会话页之外还有人在看这条对话的队列（审阅投递），离开会话页时不丢。 */
export function keepMessageQueue(conversationId: string, keep: boolean): void {
  if (keep) kept.add(conversationId);
  else kept.delete(conversationId);
}

/** 交回的内容先放在这里，由显示这条对话的输入框取走。 */
export function returnDraft(
  conversationId: string,
  { text, images }: SteerDraft,
  undelivered = 0,
): void {
  const waiting = drafts.get(conversationId);
  drafts.set(conversationId, {
    text: [waiting?.text, text].filter(Boolean).join("\n\n"),
    images: [...(waiting?.images ?? []), ...images],
    undelivered: (waiting?.undelivered ?? 0) + undelivered,
  });
  notify();
}

export function takeReturnedDraft(
  conversationId: string,
): ReturnedDraft | undefined {
  const draft = drafts.get(conversationId);
  if (drafts.delete(conversationId)) notify();
  return draft;
}

export const useReturnedDraft = (
  conversationId: string,
): ReturnedDraft | undefined =>
  useSyncExternalStore(subscribeMessageQueues, () =>
    drafts.get(conversationId),
  );

/** 测试隔离用。生产代码不该调。 */
export function resetMessageQueues(): void {
  queues.clear();
  drafts.clear();
  kept.clear();
  notify();
}

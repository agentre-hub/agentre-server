/**
 * 「待处理」的两份来源：等我批准或回答的对话，等我处理的审阅。
 *
 * 判据与导航上「首页」那个数同一条（服务端 `attentionExpr` 的 waiting_for_input、
 * `fetchReviewNeedsMeCount`）：标题说几件，列出来就得是那几件。
 */
import {
  collectWorkConversations,
  deriveWork,
  needsMe,
} from "@agentre-hub/agentre-ui";
import {
  AccountChannelDevicePresence,
  AccountChannelMirrorChanged,
  AccountChannelSyncVersion,
} from "@agentre-hub/agentre-wire";

import { api } from "@/lib/api";
import { attentionRoster } from "@/lib/attentionCount";
import {
  collectReviewConversationDevices,
  fetchLiveSessionsMap,
  reviewListRoster,
  toMinimalWorkSummary,
  type ReviewItemDTO,
} from "@/lib/reviews";
import { createRoster, type Roster } from "@/lib/rosterFetch";
import type { IndexResponse, MirroredSession } from "@/pages/chat/chatRows";

export interface SessionScan {
  rows: MirroredSession[];
  /** 为假 = 账号里的对话太多没翻完，实际可能更多。 */
  complete: boolean;
}

/** 服务端一页的上限。 */
const PAGE = 200;
const MAX_PAGES = 5;

async function scan(filter: "running" | "all"): Promise<SessionScan> {
  const rows: MirroredSession[] = [];
  let cursor = "";
  for (let page = 0; page < MAX_PAGES; page++) {
    const params = new URLSearchParams({
      axis: "time",
      scope: "time",
      filter,
      limit: String(PAGE),
      ...(cursor ? { cursor } : {}),
    });
    const res = await api<IndexResponse>(`/v1/agent-sessions?${params}`);
    rows.push(...(res.items ?? []));
    if (!res.has_more || !res.cursor) return { rows, complete: true };
    cursor = res.cursor;
  }
  return { rows, complete: false };
}

/** 账号里运行中的对话：首页的「进行中」与下面的等我处理共用这一次读取。 */
export const runningSessionsRoster = createRoster(
  () => scan("running"),
  [AccountChannelMirrorChanged],
  "roster-running-sessions",
);

const waitingIn = ({ rows, complete }: SessionScan): SessionScan => ({
  rows: rows.filter((s) => s.waiting_for_input),
  complete,
});

/**
 * 索引没有「等我处理」这一档筛选。等我的对话那一轮必定还没结束，所以翻「运行中」；
 * 计数说还有别的（状态与等待短暂对不上），再翻一遍全部。
 */
async function fetchWaitingSessions(): Promise<SessionScan> {
  const [running, counts] = await Promise.all([
    runningSessionsRoster.get().then(waitingIn),
    attentionRoster.fresh().catch(() => null),
  ]);
  if (!running.complete || !counts) return running;
  if (running.rows.length >= counts.needsAttention) return running;
  const all = waitingIn(await scan("all"));
  const rows = new Map(
    [...all.rows, ...running.rows].map((s) => [s.conversation_id, s]),
  );
  return {
    rows: [...rows.values()],
    complete: all.complete || rows.size >= counts.needsAttention,
  };
}

const waitingRoster = createRoster(
  fetchWaitingSessions,
  [AccountChannelMirrorChanged],
  "roster-waiting-sessions",
);

export const waitingSessionsRoster: Roster<SessionScan> = {
  ...waitingRoster,
  // 它从「运行中」里挑：只作废自己的话，处理完重读拿到的还是处理之前那一份。
  invalidate: () => {
    runningSessionsRoster.invalidate();
    waitingRoster.invalidate();
  },
};

/** `fetchReviewNeedsMeCount` 数的那几份审阅本身。 */
async function fetchReviewsNeedingMe(): Promise<ReviewItemDTO[]> {
  const items = (await reviewListRoster.get()).items ?? [];
  const devices = new Map<string, string>();
  const linked = new Map<string, ReturnType<typeof toMinimalWorkSummary>>();
  const conversations = new Set<string>();
  for (const item of items) {
    if (item.needs_me || item.status === "merged" || item.status === "closed")
      continue;
    const summary = toMinimalWorkSummary(item);
    const ids = collectWorkConversations(summary);
    if (ids.length === 0) continue;
    linked.set(item.sync_id, summary);
    collectReviewConversationDevices(item, devices);
    for (const id of ids) conversations.add(id);
  }
  const live =
    conversations.size > 0
      ? await fetchLiveSessionsMap([...conversations], devices)
      : {};
  return items.filter((item) => {
    if (item.needs_me) return true;
    const summary = linked.get(item.sync_id);
    return !!summary && needsMe(summary, deriveWork(summary, live));
  });
}

export const reviewsNeedingMeRoster = createRoster(
  fetchReviewsNeedingMe,
  [
    AccountChannelSyncVersion,
    AccountChannelMirrorChanged,
    AccountChannelDevicePresence,
  ],
  "roster-reviews-needing-me",
);

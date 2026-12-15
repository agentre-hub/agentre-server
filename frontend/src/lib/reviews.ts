/**
 * 控制台审阅与附件的 HTTP 客户端（契约 C5）。
 *
 * 所有标识一律为 sync_id，不含桌面端本地自增编号；写入返回 `deliveries[]`，由
 * `reviewPorts.ts` 经中继投递到对应会话。
 */
import {
  AccountChannelDevicePresence,
  AccountChannelMirrorChanged,
  AccountChannelSyncVersion,
} from "@agentre-hub/agentre-wire";
import {
  collectWorkConversations,
  deriveWork,
  MAX_ATTACHMENT_BYTES,
  needsMe,
  type Attachment,
  type LiveSessionState,
  type LiveSessionsMap,
  type ReviewStatus,
  type ReviewSummary,
} from "@agentre-hub/agentre-ui";

import { api, ApiError, getCsrfToken } from "@/lib/api";
import { fetchDevices, type DeviceItem } from "@/lib/devices";
import { noteArrangeLookup } from "@/lib/reviewArrange";
import {
  getTrackedQueuedIds,
  peekTrackedQueuedIds,
  settleQueuedOnIdle,
} from "@/lib/reviewQueued";
import { createRoster } from "@/lib/rosterFetch";
import type { MirrorSessionItem } from "@/components/session/sessionMirror";

export interface ReviewCommitDTO {
  sha: string;
  subject: string;
}

export interface ReviewAttachmentInputDTO {
  sha256: string;
  name: string;
  mime?: string;
  width?: number;
  height?: number;
}

export interface ReviewAttachmentDTO {
  id: string;
  sha256: string;
  name: string;
  mime?: string;
  size: number;
  width?: number;
  height?: number;
  uploaded: boolean;
}

export interface ReviewEvidenceDTO {
  kind: "attachment" | "file" | "commit";
  ref: string;
  label?: string;
}

export interface ReviewChecklistItemDTO {
  id?: string;
  title: string;
  note?: string;
  state: "done" | "partial" | "skipped";
  reason?: string;
  evidence?: ReviewEvidenceDTO[];
}

export interface ReviewChecklistItemViewDTO {
  item: ReviewChecklistItemDTO;
  change?: string;
  previous?: ReviewChecklistItemDTO;
  published_mark?: string;
  draft_mark?: string;
  effective_mark?: string;
  kept_approved?: boolean;
}

export interface ReviewManifestDiffItemDTO {
  attachment: ReviewAttachmentDTO;
  prev?: ReviewAttachmentDTO;
  change: string;
}

export interface ReviewRoundDTO {
  round: number;
  at: number;
  actor_kind: string;
  actor_agent_sync_id?: string;
  note?: string;
  attachments?: ReviewAttachmentDTO[];
  manifest_diff?: ReviewManifestDiffItemDTO[];
  checklist?: ReviewChecklistItemDTO[];
  head_sha?: string;
  base_sha?: string;
  commits?: ReviewCommitDTO[];
}

export interface ReviewReviewerDTO {
  kind: string;
  agent_sync_id?: string;
  conversation?: string;
  device_fingerprint?: string;
  verdict?: string;
  verdict_round?: number;
}

export interface ReviewDeliveryDTO {
  role?: string;
  conversation?: string;
  device_fingerprint?: string;
  agent_sync_id?: string;
  project_sync_id?: string;
  text: string;
  comment_id?: string;
}

export interface ReviewItemDTO {
  sync_id: string;
  short_id: string;
  project_sync_id: string;
  title: string;
  source_branch?: string;
  base_branch?: string;
  has_code: boolean;
  origin_kind: string;
  origin_agent_sync_id?: string;
  origin_conversation?: string;
  origin_title?: string;
  origin_device_fingerprint?: string;
  reviewers: ReviewReviewerDTO[];
  human_verdict?: string;
  human_verdict_round: number;
  host_kind?: string;
  host_device_fingerprint?: string;
  host_path?: string;
  issue_sync_id?: string;
  status: string;
  round: number;
  head_sha?: string;
  approved_head?: string;
  merged_sha?: string;
  merge_method?: string;
  upstream_state?: string;
  upstream_error?: string;
  createtime: number;
  updatetime: number;
  needs_me: boolean;
  unresolved_count: number;
  draft_count: number;
  unseen_count: number;
  attachment_count: number;
  checklist_count: number;
}

export interface ReviewActivityDTO {
  sync_id: string;
  review_sync_id: string;
  kind: string;
  actor_kind: string;
  actor_agent_sync_id?: string;
  at: number;
  round: number;
  note?: string;
  attachments?: ReviewAttachmentDTO[];
  checklist?: ReviewChecklistItemDTO[];
  head_sha?: string;
  base_sha?: string;
  commits?: ReviewCommitDTO[];
  verdict?: string;
  comment_count?: number;
  thread_sync_ids?: string[];
  summary?: string;
  fix_agent_sync_id?: string;
  to_agent_sync_id?: string;
  merge_method?: string;
  merged_sha?: string;
  ok?: boolean;
  reason?: string;
}

export interface ReviewCommentDTO {
  sync_id: string;
  review_sync_id: string;
  thread_sync_id?: string;
  actor_kind: string;
  actor_agent_sync_id?: string;
  body?: string;
  attachments?: ReviewAttachmentDTO[];
  to_agent_sync_ids?: string[];
  delivered_conversation?: string;
  delivered_queue_id?: string;
  createtime: number;
}

export interface ReviewThreadDTO {
  sync_id: string;
  review_sync_id: string;
  round: number;
  anchor: string;
  path?: string;
  attachment_sha256?: string;
  side?: string;
  start_line?: number;
  end_line?: number;
  x?: number;
  y?: number;
  item_id?: string;
  snippet?: string;
  resolved: boolean;
  draft: boolean;
  chat_reply_conversation?: string;
  chat_reply_message?: string;
  chat_reply_agent_sync_id?: string;
  chat_reply_at?: number;
  createtime: number;
  updatetime: number;
  comments: ReviewCommentDTO[];
}

export interface ReviewListResponseDTO {
  /** 随账号下任何审阅数据变化（评论、标记、撤回都算），不受筛选影响。 */
  revision: string;
  items: ReviewItemDTO[];
  status_counts: Record<string, number>;
  needs_me_count: number;
  open_count: number;
}

export interface ReviewDetailResponseDTO {
  review: ReviewItemDTO;
  rounds: ReviewRoundDTO[];
  checklist: ReviewChecklistItemViewDTO[];
  activities: ReviewActivityDTO[];
  plain_comments: ReviewCommentDTO[];
  threads: ReviewThreadDTO[];
}

export interface ReviewMutationResponseDTO {
  sync_id: string;
  version: number;
  deliveries?: ReviewDeliveryDTO[];
}

export interface ReviewThreadMutationResponseDTO {
  sync_id: string;
  comment_sync_id?: string;
  version: number;
}

export function fetchReviews(query?: {
  status?: string;
  project_sync_id?: string;
  keyword?: string;
  needs_me?: boolean;
}): Promise<ReviewListResponseDTO> {
  const qs = new URLSearchParams();
  if (query?.status) qs.set("status", query.status);
  if (query?.project_sync_id) qs.set("project_sync_id", query.project_sync_id);
  if (query?.keyword) qs.set("keyword", query.keyword);
  if (query?.needs_me) qs.set("needs_me", "true");
  const suffix = qs.toString() ? `?${qs.toString()}` : "";
  return api<ReviewListResponseDTO>(`/v1/reviews${suffix}`);
}

export function fetchReviewDetail(
  id: string,
): Promise<ReviewDetailResponseDTO> {
  return api<ReviewDetailResponseDTO>(`/v1/reviews/${encodeURIComponent(id)}`);
}

function write<T>(
  path: string,
  method: "POST" | "PATCH" | "PUT" | "DELETE",
  body?: unknown,
): Promise<T> {
  return api<T>(path, {
    method,
    ...(body !== undefined ? { body: JSON.stringify(body) } : {}),
  }).finally(() => {
    reviewListRoster.invalidate();
    reviewNeedsMeRoster.invalidate();
  });
}

export function createReview(
  body: Record<string, unknown>,
): Promise<ReviewMutationResponseDTO> {
  return write("/v1/reviews", "POST", body);
}

export function patchReview(
  id: string,
  body: {
    role: "origin" | "reviewer";
    agent_sync_id?: string;
    conversation: string;
    device_fingerprint?: string;
    origin_title?: string;
  },
): Promise<ReviewMutationResponseDTO> {
  return write(`/v1/reviews/${encodeURIComponent(id)}`, "PATCH", body);
}

export function readyReview(
  id: string,
  body: Record<string, unknown>,
): Promise<ReviewMutationResponseDTO> {
  return write(`/v1/reviews/${encodeURIComponent(id)}/ready`, "POST", body);
}

export function submitReview(
  id: string,
  body: Record<string, unknown>,
): Promise<ReviewMutationResponseDTO> {
  return write(`/v1/reviews/${encodeURIComponent(id)}/submit`, "POST", body);
}

export function closeReview(id: string): Promise<ReviewMutationResponseDTO> {
  return write(`/v1/reviews/${encodeURIComponent(id)}/close`, "POST", {});
}

export function reopenReview(id: string): Promise<ReviewMutationResponseDTO> {
  return write(`/v1/reviews/${encodeURIComponent(id)}/reopen`, "POST", {});
}

export function markReviewMerged(
  id: string,
  body: { head_sha: string; method: "squash" | "merge"; merged_sha: string },
): Promise<ReviewMutationResponseDTO> {
  return write(`/v1/reviews/${encodeURIComponent(id)}/merged`, "POST", body);
}

export function recordReviewUpstream(
  id: string,
  body: { ok: boolean; reason?: string },
): Promise<ReviewMutationResponseDTO> {
  return write(`/v1/reviews/${encodeURIComponent(id)}/upstream`, "POST", body);
}

export function createReviewThread(
  id: string,
  body: Record<string, unknown>,
): Promise<ReviewThreadMutationResponseDTO> {
  return write(`/v1/reviews/${encodeURIComponent(id)}/threads`, "POST", body);
}

export function updateReviewThread(
  id: string,
  tid: string,
  body: Record<string, unknown>,
): Promise<ReviewThreadMutationResponseDTO> {
  return write(
    `/v1/reviews/${encodeURIComponent(id)}/threads/${encodeURIComponent(tid)}`,
    "PATCH",
    body,
  );
}

export function deleteReviewThread(
  id: string,
  tid: string,
): Promise<ReviewThreadMutationResponseDTO> {
  return write(
    `/v1/reviews/${encodeURIComponent(id)}/threads/${encodeURIComponent(tid)}`,
    "DELETE",
  );
}

export function createReviewComment(
  id: string,
  body: Record<string, unknown>,
): Promise<ReviewMutationResponseDTO> {
  return write(`/v1/reviews/${encodeURIComponent(id)}/comments`, "POST", body);
}

export function updateReviewComment(
  id: string,
  cid: string,
  body: { delivered_conversation?: string; delivered_queue_id?: string },
): Promise<ReviewMutationResponseDTO> {
  return write(
    `/v1/reviews/${encodeURIComponent(id)}/comments/${encodeURIComponent(cid)}`,
    "PATCH",
    body,
  );
}

export function deleteReviewComment(
  id: string,
  cid: string,
): Promise<ReviewMutationResponseDTO> {
  return write(
    `/v1/reviews/${encodeURIComponent(id)}/comments/${encodeURIComponent(cid)}`,
    "DELETE",
  );
}

export function setReviewChecklistMark(
  id: string,
  itemId: string,
  mark: string,
): Promise<ReviewMutationResponseDTO> {
  return write(
    `/v1/reviews/${encodeURIComponent(id)}/marks/${encodeURIComponent(itemId)}`,
    "PUT",
    { mark },
  );
}

export function addReviewReviewer(
  id: string,
  agentSyncId: string,
): Promise<ReviewMutationResponseDTO> {
  return write(
    `/v1/reviews/${encodeURIComponent(id)}/reviewers/${encodeURIComponent(agentSyncId)}`,
    "PUT",
    {},
  );
}

export function removeReviewReviewer(
  id: string,
  agentSyncId: string,
): Promise<ReviewMutationResponseDTO> {
  return write(
    `/v1/reviews/${encodeURIComponent(id)}/reviewers/${encodeURIComponent(agentSyncId)}`,
    "DELETE",
  );
}

export function resumeReviewAgent(
  id: string,
  agentSyncId: string,
): Promise<ReviewMutationResponseDTO> {
  return write(`/v1/reviews/${encodeURIComponent(id)}/resume`, "POST", {
    agent_sync_id: agentSyncId,
  });
}

export interface ArrangeReviewResponseDTO {
  text: string;
}

/**
 * 取「整理成审阅」的提示词。模板归服务端的 Go 侧；浏览器看不到工作区，所以不报
 * `has_code`，取的是「如有代码改动」那一版措辞。
 */
export function arrangeReviewPrompt(
  conversation: string,
): Promise<ArrangeReviewResponseDTO> {
  return api<ArrangeReviewResponseDTO>("/v1/reviews/arrange", {
    method: "POST",
    body: JSON.stringify({ conversation }),
  });
}

const LOOKUP_CHUNK_SIZE = 500;

/** 最近一次成功读到的单条会话实时状态：后续查表失败时保留它，不把整屏翻成 unknown。 */
const lastKnownLive = new Map<string, LiveSessionState>();

/** 合并并发/突发的批量查表：在飞一条，后续请求并入下一轮尾补一起查。 */
let lookupInFlight: Promise<void> | null = null;
let lookupPendingIds = new Set<string>();
let lookupTrailingPromise: Promise<void> | null = null;

async function runBatchLookup(ids: string[]): Promise<void> {
  if (ids.length === 0) return;
  // 发请求那一刻排着的是哪几条：应答在路上时又排进去的，这次应答说不着它们。
  const requestedAt = Date.now();
  const queuedAtRequest = new Map(
    ids.map((conv) => [conv, peekTrackedQueuedIds(conv)]),
  );
  const [devices, items] = await Promise.all([
    fetchDevices(),
    (async () => {
      const all: MirrorSessionItem[] = [];
      for (let i = 0; i < ids.length; i += LOOKUP_CHUNK_SIZE) {
        const chunk = ids.slice(i, i + LOOKUP_CHUNK_SIZE);
        const res = await api<{ items?: MirrorSessionItem[] }>(
          "/v1/agent-sessions/lookup",
          {
            method: "POST",
            body: JSON.stringify({ conversation_ids: chunk }),
          },
        );
        if (res.items?.length) all.push(...res.items);
      }
      return all;
    })(),
  ]);

  const onlineByFp = new Map(
    devices.map((d: DeviceItem) => [d.fingerprint, d.online === true]),
  );
  const byConv = new Map(items.map((r) => [r.conversation_id, r]));

  for (const conv of ids) {
    const row = byConv.get(conv);
    if (!row || onlineByFp.get(row.device_fingerprint) !== true) {
      lastKnownLive.set(conv, { state: "unknown", since: 0, queuedIds: [] });
      continue;
    }
    const state: LiveSessionState["state"] = row.waiting_for_input
      ? "waiting"
      : row.lifecycle_state === "running"
        ? "running"
        : "idle";
    if (state === "idle") {
      settleQueuedOnIdle(conv, queuedAtRequest.get(conv) ?? []);
    }
    noteArrangeLookup(conv, state, requestedAt);
    lastKnownLive.set(conv, {
      state,
      since: row.last_message_at ?? 0,
      sessionId: conv,
      queuedIds: getTrackedQueuedIds(conv),
    });
  }
}

function scheduleCoalescedLookup(ids: string[]): Promise<void> {
  if (!lookupInFlight) {
    const run = runBatchLookup(ids)
      .catch(() => {
        // 查表失败保留 lastKnownLive 中的上一次已知状态，不翻成 unknown。
      })
      .finally(() => {
        if (lookupInFlight === run) lookupInFlight = null;
      });
    lookupInFlight = run;
    return run;
  }

  for (const id of ids) lookupPendingIds.add(id);
  if (!lookupTrailingPromise) {
    lookupTrailingPromise = lookupInFlight.then(() => {
      const batch = Array.from(lookupPendingIds);
      lookupPendingIds = new Set();
      lookupTrailingPromise = null;
      if (batch.length === 0) return;
      return scheduleCoalescedLookup(batch);
    });
  }
  return lookupTrailingPromise;
}

/** 仅单测隔离用。 */
export function resetLiveSessionsCache(): void {
  lastKnownLive.clear();
  lookupInFlight = null;
  lookupPendingIds = new Set();
  lookupTrailingPromise = null;
}

/** 查询一组会话的实时状态（单次批量 POST /v1/agent-sessions/lookup + 并发合并 + 失败保留上次状态）。 */
export async function fetchLiveSessionsMap(
  conversations: string[],
): Promise<LiveSessionsMap> {
  const unique = Array.from(new Set(conversations.filter(Boolean)));
  if (unique.length === 0) return {};
  await scheduleCoalescedLookup(unique);

  const out: LiveSessionsMap = {};
  for (const conv of unique) {
    const known = lastKnownLive.get(conv);
    if (known) {
      out[conv] =
        known.state === "unknown"
          ? known
          : { ...known, queuedIds: getTrackedQueuedIds(conv) };
    } else {
      out[conv] = { state: "unknown", since: 0, queuedIds: [] };
    }
  }
  return out;
}

/**
 * 仅凭 `GET /v1/reviews` 构造足以判断所属会话与 `needsMe` 的最小 `ReviewSummary`，
 * 避免在对话页默认收起侧边栏时额外触发 projects / agents / devices / git repos 查表。
 */
export function toMinimalWorkSummary(
  item: ReviewItemDTO,
  // 直接作为 Array.prototype.map 的回调时第二个参数会是索引，这里只认设备名单。
  deviceMap?: ReadonlyMap<string, { id: number }> | number,
): ReviewSummary {
  const reviewers: ReviewSummary["reviewers"] = (item.reviewers ?? []).map(
    (r) =>
      r.kind === "agent" && r.agent_sync_id
        ? { kind: "agent" as const, id: r.agent_sync_id, name: "", color: "" }
        : { kind: "me" as const },
  );
  const reviewerConversations: Record<string, string> = {};
  const reviewerVerdicts: Record<
    string,
    { verdict: "changes" | "approve"; round: number }
  > = {};
  for (const r of item.reviewers ?? []) {
    if (r.kind === "agent" && r.agent_sync_id) {
      if (r.conversation)
        reviewerConversations[r.agent_sync_id] = r.conversation;
      if (
        (r.verdict === "changes" || r.verdict === "approve") &&
        (r.verdict_round ?? 0) > 0
      ) {
        reviewerVerdicts[r.agent_sync_id] = {
          verdict: r.verdict,
          round: r.verdict_round ?? 0,
        };
      }
    }
  }
  const originFp = item.origin_device_fingerprint?.trim();
  const originDevice =
    originFp && deviceMap && typeof deviceMap !== "number"
      ? deviceMap.get(originFp)
      : undefined;
  const origin: ReviewSummary["origin"] = item.origin_conversation
    ? {
        kind: "session",
        sessionId: item.origin_conversation,
        conversation: item.origin_conversation,
        title: item.origin_title || item.title,
        agent: item.origin_agent_sync_id
          ? {
              kind: "agent",
              id: item.origin_agent_sync_id,
              name: "",
              color: "",
            }
          : { kind: "me" },
        ...(originDevice ? { device: String(originDevice.id) } : {}),
      }
    : { kind: "me" };
  return {
    id: item.sync_id,
    title: item.title,
    project: { id: item.project_sync_id, name: "", color: "", icon: "" },
    status: (item.status || "pending") as ReviewStatus,
    round: item.round,
    unresolved: item.unresolved_count,
    reviewers,
    ...(Object.keys(reviewerConversations).length > 0
      ? { reviewerConversations }
      : {}),
    ...(Object.keys(reviewerVerdicts).length > 0 ? { reviewerVerdicts } : {}),
    origin,
    updatedAt: item.updatetime,
    needsMe: item.needs_me,
  };
}

/**
 * 不带筛选的那份审阅列表，全站共用一次取数：侧栏角标、看板胶囊、审阅页与对话侧边
 * 读的是同一份，一次变化只该问一遍。账号信号到来时由通道的分发作废，本页自己的写入
 * 由 `write` 作废。
 */
export const reviewListRoster = createRoster(
  () => fetchReviews(),
  [AccountChannelSyncVersion],
);

/**
 * 侧栏「审阅」待处理数量：与列表页「等你处理 · N」口径一致，同时计入后端 `needs_me`
 * 以及关联 agent 会话正在等待我回答（`waiting`）的审阅。
 */
export async function fetchReviewNeedsMeCount(): Promise<number> {
  const res = await reviewListRoster.get();
  const items = res.items ?? [];
  if (items.length === 0) return res.needs_me_count ?? 0;

  let count = 0;
  const candidates: ReviewSummary[] = [];
  const convSet = new Set<string>();
  for (const item of items) {
    if (item.needs_me) {
      count += 1;
      continue;
    }
    if (item.status === "merged" || item.status === "closed") continue;
    const summary = toMinimalWorkSummary(item);
    const convs = collectWorkConversations(summary);
    if (convs.length > 0) {
      candidates.push(summary);
      for (const c of convs) convSet.add(c);
    }
  }
  if (candidates.length > 0 && convSet.size > 0) {
    const live = await fetchLiveSessionsMap(Array.from(convSet));
    for (const summary of candidates) {
      if (needsMe(summary, deriveWork(summary, live))) {
        count += 1;
      }
    }
  }
  return count;
}

export const reviewNeedsMeRoster = createRoster(
  fetchReviewNeedsMeCount,
  [
    AccountChannelSyncVersion,
    AccountChannelMirrorChanged,
    AccountChannelDevicePresence,
  ],
  "roster-review-needs-me",
);

// ─── 附件上传与下载 ──────────────────────────────────────────────────────────

const SHA256_K = new Uint32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1,
  0x923f82a4, 0xab1c5ed5, 0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3,
  0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174, 0xe49b69c1, 0xefbe4786,
  0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147,
  0x06ca6351, 0x14292967, 0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13,
  0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85, 0xa2bfe8a1, 0xa81a664b,
  0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a,
  0x5b9cca4f, 0x682e6ff3, 0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208,
  0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
]);

/** 纯 JS SHA-256 兜底：控制台可能部署在明文 HTTP 下，此时 crypto.subtle 不存在。 */
function sha256Fallback(data: Uint8Array): string {
  const bitLen = data.length * 8;
  const padLen = ((data.length + 9 + 63) & ~63) >>> 0;
  const buf = new Uint8Array(padLen);
  buf.set(data);
  buf[data.length] = 0x80;
  const view = new DataView(buf.buffer);
  view.setUint32(padLen - 8, Math.floor(bitLen / 0x100000000), false);
  view.setUint32(padLen - 4, bitLen >>> 0, false);

  let h0 = 0x6a09e667;
  let h1 = 0xbb67ae85;
  let h2 = 0x3c6ef372;
  let h3 = 0xa54ff53a;
  let h4 = 0x510e527f;
  let h5 = 0x9b05688c;
  let h6 = 0x1f83d9ab;
  let h7 = 0x5be0cd19;
  const w = new Uint32Array(64);

  for (let off = 0; off < padLen; off += 64) {
    for (let i = 0; i < 16; i++) w[i] = view.getUint32(off + i * 4, false);
    for (let i = 16; i < 64; i++) {
      const s0 =
        ((w[i - 15] >>> 7) | (w[i - 15] << 25)) ^
        ((w[i - 15] >>> 18) | (w[i - 15] << 14)) ^
        (w[i - 15] >>> 3);
      const s1 =
        ((w[i - 2] >>> 17) | (w[i - 2] << 15)) ^
        ((w[i - 2] >>> 19) | (w[i - 2] << 13)) ^
        (w[i - 2] >>> 10);
      w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0;
    }
    let a = h0;
    let b = h1;
    let c = h2;
    let d = h3;
    let e = h4;
    let f = h5;
    let g = h6;
    let h = h7;
    for (let i = 0; i < 64; i++) {
      const S1 =
        ((e >>> 6) | (e << 26)) ^
        ((e >>> 11) | (e << 21)) ^
        ((e >>> 25) | (e << 7));
      const ch = (e & f) ^ (~e & g);
      const temp1 = (h + S1 + ch + SHA256_K[i] + w[i]) >>> 0;
      const S0 =
        ((a >>> 2) | (a << 30)) ^
        ((a >>> 13) | (a << 19)) ^
        ((a >>> 22) | (a << 10));
      const maj = (a & b) ^ (a & c) ^ (b & c);
      const temp2 = (S0 + maj) >>> 0;
      h = g;
      g = f;
      f = e;
      e = (d + temp1) >>> 0;
      d = c;
      c = b;
      b = a;
      a = (temp1 + temp2) >>> 0;
    }
    h0 = (h0 + a) >>> 0;
    h1 = (h1 + b) >>> 0;
    h2 = (h2 + c) >>> 0;
    h3 = (h3 + d) >>> 0;
    h4 = (h4 + e) >>> 0;
    h5 = (h5 + f) >>> 0;
    h6 = (h6 + g) >>> 0;
    h7 = (h7 + h) >>> 0;
  }
  return [h0, h1, h2, h3, h4, h5, h6, h7]
    .map((n) => n.toString(16).padStart(8, "0"))
    .join("");
}

export async function sha256Hex(buffer: ArrayBuffer): Promise<string> {
  if (typeof crypto !== "undefined" && crypto.subtle?.digest) {
    const hash = await crypto.subtle.digest("SHA-256", buffer);
    return Array.from(new Uint8Array(hash))
      .map((b) => b.toString(16).padStart(2, "0"))
      .join("");
  }
  return sha256Fallback(new Uint8Array(buffer));
}

function readImageDimensions(
  file: File,
): Promise<{ width: number; height: number } | null> {
  if (!file.type.startsWith("image/") || typeof Image === "undefined") {
    return Promise.resolve(null);
  }
  if (typeof URL === "undefined" || typeof URL.createObjectURL !== "function") {
    return Promise.resolve(null);
  }
  return new Promise((resolve) => {
    const url = URL.createObjectURL(file);
    const img = new Image();
    img.onload = () => {
      URL.revokeObjectURL(url);
      resolve(
        img.naturalWidth > 0 && img.naturalHeight > 0
          ? { width: img.naturalWidth, height: img.naturalHeight }
          : null,
      );
    };
    img.onerror = () => {
      URL.revokeObjectURL(url);
      resolve(null);
    };
    img.src = url;
  });
}

export function reviewAttachmentUrl(
  a: Pick<Attachment, "sha256" | "id" | "name" | "mime">,
): string {
  const hash = a.sha256 || a.id;
  const qs = new URLSearchParams();
  if (a.name) qs.set("name", a.name);
  if (a.mime) qs.set("mime", a.mime);
  const suffix = qs.toString() ? `?${qs.toString()}` : "";
  return `/v1/attachments/${encodeURIComponent(hash)}${suffix}`;
}

export async function uploadReviewAttachment(
  file: File,
  onProgress?: (progress: number) => void,
): Promise<Attachment> {
  if (file.size > MAX_ATTACHMENT_BYTES) {
    throw new ApiError(413, "too_large", 413);
  }
  const buf = await file.arrayBuffer();
  const [sha256, dims] = await Promise.all([
    sha256Hex(buf),
    readImageDimensions(file),
  ]);
  const url = `/v1/attachments/${encodeURIComponent(sha256)}`;

  await new Promise<void>((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open("PUT", url, true);
    xhr.withCredentials = true;
    xhr.setRequestHeader(
      "Content-Type",
      file.type || "application/octet-stream",
    );
    const csrf = getCsrfToken();
    if (csrf) xhr.setRequestHeader("X-CSRF-Token", csrf);
    if (xhr.upload && onProgress) {
      xhr.upload.onprogress = (ev) => {
        if (ev.lengthComputable && ev.total > 0) {
          onProgress(Math.min(100, Math.round((ev.loaded / ev.total) * 100)));
        }
      };
    }
    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) {
        onProgress?.(100);
        resolve();
        return;
      }
      let errCode = String(xhr.status);
      try {
        const parsed = JSON.parse(xhr.responseText) as { error?: string };
        if (parsed.error) errCode = parsed.error;
      } catch {
        // 非 JSON 错误体直接用状态码。
      }
      const err = new ApiError(xhr.status, errCode, xhr.status);
      // 端口契约：超出托管配额以 reason="quotaFull" 拒绝，界面就地显示「托管空间已满」。
      if (xhr.status === 507 || errCode === "quota") {
        reject(Object.assign(err, { reason: "quotaFull" as const }));
        return;
      }
      reject(err);
    };
    xhr.onerror = () => reject(new Error("network error"));
    xhr.onabort = () => reject(new Error("upload aborted"));
    xhr.send(buf);
  });

  const mime = file.type || "application/octet-stream";
  const attachment: Attachment = {
    id: sha256.slice(0, 12),
    sha256,
    name: file.name,
    size: file.size,
    mime,
    url: reviewAttachmentUrl({
      id: sha256.slice(0, 12),
      sha256,
      name: file.name,
      mime,
    }),
    ...(dims ? { width: dims.width, height: dims.height } : {}),
  };
  return attachment;
}

export function downloadReviewAttachment(a: Attachment): void {
  const url = a.url || reviewAttachmentUrl(a);
  const link = document.createElement("a");
  link.href = url;
  link.download = a.name || a.id;
  link.rel = "noopener noreferrer";
  document.body.appendChild(link);
  link.click();
  link.remove();
}

export async function readReviewAttachmentText(a: Attachment): Promise<string> {
  const url = a.url || reviewAttachmentUrl(a);
  const res = await fetch(url, { credentials: "include" });
  if (!res.ok) {
    throw new ApiError(res.status, `attachment ${res.status}`, res.status);
  }
  return res.text();
}

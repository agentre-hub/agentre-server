/**
 * 控制台审阅与附件的 HTTP 客户端（契约 C5）。
 *
 * 所有标识一律为 sync_id，不含桌面端本地自增编号；写入返回 `deliveries[]`，由
 * `reviewPorts.ts` 经中继投递到对应会话。
 */
import type { MessageShape } from "@bufbuild/protobuf";
import {
  AccountChannelDevicePresence,
  AccountChannelMirrorChanged,
  AccountChannelSyncVersion,
  rpcMethods,
  sessionListFromProtobuf,
  type EventFrame,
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
import {
  acquireRelayClient,
  withRelayClient,
  type RelayLease,
} from "@/lib/relayClientPool";
import { machineTarget } from "@/lib/relayTarget";
import { noteArrangeLookup } from "@/lib/reviewArrange";
import {
  getTrackedQueuedIds,
  peekTrackedQueuedIds,
  settleQueuedOnIdle,
} from "@/lib/reviewQueued";
import { createRoster, type Roster } from "@/lib/rosterFetch";
import {
  loadMirrorTail,
  type MirrorSessionItem,
} from "@/components/session/sessionMirror";
import type { SessionEventFrame } from "@/components/session/transcriptFrame";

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
    reviewsNeedingMeRoster.invalidate();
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
/** 单次 sessionList 点名上限（与协议 SessionListMaxIDs 对齐），避免单次请求超限被对端拒绝。 */
const RELAY_LIST_CHUNK_SIZE = 200;
/** 桌面端未镜像会话拉取当前步骤时，仅回溯尾部有限帧，控制单次中继拉取开销。 */
const RELAY_STEP_TAIL_LIMIT = 200;
/** 单次轮询顺着 hasMore 继续补拉的页数上限，避免一段长转录把一次轮询拖成几十次中继请求。 */
const RELAY_STEP_MAX_PAGES = 5;

/**
 * 桌面端未镜像会话已拉到的最末 seq：sessionPull 的 cursor 是开区间，下次轮询从这里接着往前拉。
 * 不记游标就只能每轮用同一个尾部窗口重读，会话跑过超过一页的新帧后这一步就永远停在早先那里。
 */
const relayStepCursor = new Map<string, number>();
/** 每条会话当前轮最近一次读到的工具步骤：新的一页里没有工具调用时沿用它，遇到轮次边界清掉。 */
const relayStepSeen = new Map<string, string>();

/** 最近一次成功读到的单条会话实时状态：后续查表失败时保留它，不把整屏翻成 unknown。 */
const lastKnownLive = new Map<string, LiveSessionState>();
/** 最近一次经中继读到仍处于 running / waiting 的未镜像会话，供 subscribeLive 决定是否轻轮询。 */
const relayActiveConvs = new Set<string>();
/**
 * 桌面端未镜像会话的通道实时帧监听（按设备指纹分组）：
 * 桌面端 peerstream 的 sessionPull 只返回 attach 冻结的高水位（1..H），之后的同轮新工具调用与
 * 轮次边界只经通道实时推送（onEvent / onRunResultDone）。因此在会话处于 running / waiting 期间
 * 持有租约并把实时帧折进 relayStepSeen，离开活动态后释放租约。
 */
interface RelayLiveWatch {
  lease: RelayLease | null;
  ready: Promise<void>;
  active: boolean;
  convs: Set<string>;
}
const relayLiveWatches = new Map<string, RelayLiveWatch>();
const relayWatchFpByConv = new Map<string, string>();
/**
 * 正在由活跃的 subscribeLive 订阅关注的 conversation（引用计数）：
 * 仅当至少一个活跃订阅在看这条会话时才常驻持有 RelayLiveWatch 通道租约，
 * 避免侧栏角标等一次性查表或「退订时查表仍在飞」把租约永久留在池里，
 * 也避免多份 ReviewPorts 实例互相清掉对方仍在用的监听。
 */
const relayStepSubRefs = new Map<string, number>();

/** 声明一组会话有活跃的实时订阅需要维持通道步骤监听，返回幂等释放函数。 */
export function retainRelayStepSubscriptions(
  conversations: readonly string[],
): () => void {
  const unique = Array.from(
    new Set(conversations.map((c) => c.trim()).filter(Boolean)),
  );
  for (const conv of unique) {
    relayStepSubRefs.set(conv, (relayStepSubRefs.get(conv) ?? 0) + 1);
  }
  let released = false;
  return () => {
    if (released) return;
    released = true;
    for (const conv of unique) {
      const next = (relayStepSubRefs.get(conv) ?? 0) - 1;
      if (next <= 0) {
        relayStepSubRefs.delete(conv);
        unwatchRelayStep(conv);
      } else {
        relayStepSubRefs.set(conv, next);
      }
    }
  };
}

/**
 * 正在会话详情页打开中的 conversation（引用计数）：这些会话的共享 RelayClient 游标由
 * SessionDetailView 自己接管与补齐，审阅侧的旁路拉取不得推进其游标，避免打断转录补齐。
 */
const sessionViewCursorRefs = new Map<string, number>();

/** 声明某条会话正由会话详情页主导共享 RelayClient 游标，返回幂等释放函数。 */
export function retainSessionViewCursor(conversationId: string): () => void {
  const conv = conversationId.trim();
  if (!conv) return () => {};
  sessionViewCursorRefs.set(conv, (sessionViewCursorRefs.get(conv) ?? 0) + 1);
  let released = false;
  return () => {
    if (released) return;
    released = true;
    const next = (sessionViewCursorRefs.get(conv) ?? 0) - 1;
    if (next <= 0) sessionViewCursorRefs.delete(conv);
    else sessionViewCursorRefs.set(conv, next);
  };
}

/**
 * 有会话进出「等我回答」时要报信的地方（侧栏「审阅」角标）。只在桌面端的会话没有任何账号
 * 信号，审阅页的实时查询看到它转入等待时，角标只能从这里知道该重数了。
 */
const waitingChangeListeners = new Set<() => void>();

/** 订阅「某条审阅关联会话进出等我回答」；返回取消订阅。 */
export function subscribeReviewLiveWaitingChanges(cb: () => void): () => void {
  waitingChangeListeners.add(cb);
  return () => {
    waitingChangeListeners.delete(cb);
  };
}

function notifyWaitingChanged(): void {
  // 那份名单在 10 秒复用窗口里，不作废就会拿回旧数。
  reviewsNeedingMeRoster.invalidate();
  for (const cb of [...waitingChangeListeners]) cb();
}

/** 合并并发/突发的批量查表：在飞一条，后续请求并入下一轮尾补一起查。 */
let lookupInFlight: Promise<void> | null = null;
let lookupPendingIds = new Set<string>();
let lookupPendingDevices = new Map<string, string>();
let lookupTrailingPromise: Promise<void> | null = null;

const REVIEW_ACTIVITY_TEXT_MAX_RUNES = 120;

const TOOL_INPUT_SUMMARY_KEYS = [
  "description",
  "command",
  "file_path",
  "path",
  "pattern",
  "url",
  "query",
  "prompt",
] as const;

type SessionPendingWaitersResponse = MessageShape<
  typeof rpcMethods.sessionPendingWaiters.response
>;

/** 折叠多余空白为单行，并按 Unicode 码点上限截断补省略号（与桌面端 review.go 的 boundOneLine 同口径）。 */
export function boundOneLine(
  s: string,
  maxRunes = REVIEW_ACTIVITY_TEXT_MAX_RUNES,
): string {
  const joined = s.trim().split(/\s+/).filter(Boolean).join(" ");
  if (!joined) return "";
  const runes = Array.from(joined);
  if (maxRunes <= 0 || runes.length <= maxRunes) return joined;
  if (maxRunes === 1) return "…";
  return `${runes.slice(0, maxRunes - 1).join("")}…`;
}

function decodeToolInput(raw: unknown): Record<string, unknown> | undefined {
  if (ArrayBuffer.isView(raw)) {
    if (raw.byteLength === 0) return undefined;
    try {
      const parsed: unknown = JSON.parse(new TextDecoder().decode(raw));
      return parsed && typeof parsed === "object" && !Array.isArray(parsed)
        ? (parsed as Record<string, unknown>)
        : undefined;
    } catch {
      return undefined;
    }
  }
  if (raw && typeof raw === "object" && !Array.isArray(raw)) {
    return raw as Record<string, unknown>;
  }
  return undefined;
}

function summarizeToolInput(
  input: Record<string, unknown> | undefined,
): string {
  if (!input) return "";
  for (const key of TOOL_INPUT_SUMMARY_KEYS) {
    const val = input[key];
    if (typeof val === "string") {
      const trimmed = val.trim();
      if (trimmed) return trimmed;
    }
  }
  return "";
}

/** 格式化工具活动文案为「工具名: 简短摘要」并折叠截断为单行（与桌面端 review.go 同口径）。 */
export function formatToolActivityText(name: string, input?: unknown): string {
  const n = name.trim();
  const d = summarizeToolInput(decodeToolInput(input));
  const combined = n && d ? `${n}: ${d}` : n || d;
  return boundOneLine(combined, REVIEW_ACTIVITY_TEXT_MAX_RUNES);
}

/** 从 Protobuf sessionPendingWaiters 响应里提取展示用的待回答问题或待批准工具摘要。 */
function extractAskFromWaiters(
  res: SessionPendingWaitersResponse,
): string | undefined {
  const asks = res.askUserQuestions ?? [];
  for (let i = asks.length - 1; i >= 0; i--) {
    for (const q of asks[i]?.questions ?? []) {
      const text = boundOneLine(q.question.trim() || q.header.trim());
      if (text) return text;
    }
  }
  const perms = res.toolPermissions ?? [];
  for (let i = perms.length - 1; i >= 0; i--) {
    const tp = perms[i];
    if (!tp) continue;
    const text = formatToolActivityText(tp.toolName, tp.input);
    if (text) return text;
  }
  return undefined;
}

/** 从镜像尾部帧里提取当前轮最近一次工具调用摘要；遇到轮次边界即停，不借用上一轮的旧步骤。 */
function extractLatestToolStepFromEvents(
  events: readonly SessionEventFrame[],
): string | undefined {
  for (let i = events.length - 1; i >= 0; i--) {
    const raw = events[i]?.event;
    if (!raw || typeof raw !== "object") continue;
    const ev = raw as Record<string, unknown>;
    const kind = ev.kind;
    if (kind === "done" || kind === "user_message") break;
    if (kind === "tool_use_start" || kind === "tool_use") {
      const name =
        (typeof ev.name === "string" ? ev.name : "") ||
        (typeof ev.toolName === "string" ? ev.toolName : "");
      const text = formatToolActivityText(name, ev.input);
      if (text) return text;
    }
  }
  return undefined;
}

async function fetchWaitingAsks(
  waitingRows: readonly MirrorSessionItem[],
): Promise<Map<string, string>> {
  const out = new Map<string, string>();
  if (waitingRows.length === 0) return out;
  // 同一台机器上的多条等待会话共用一次中继通道，避免逐条开通道。
  const byFp = new Map<string, MirrorSessionItem[]>();
  for (const row of waitingRows) {
    const list = byFp.get(row.device_fingerprint) ?? [];
    list.push(row);
    byFp.set(row.device_fingerprint, list);
  }
  await Promise.all(
    Array.from(byFp.entries()).map(([fp, rows]) =>
      withRelayClient(machineTarget(fp), async (client) => {
        await Promise.all(
          rows.map(async (row) => {
            try {
              const raw = await client.request(
                rpcMethods.sessionPendingWaiters,
                {
                  conversationId: row.conversation_id,
                  ...(row.peer_fingerprint
                    ? { peerFingerprint: row.peer_fingerprint }
                    : {}),
                },
              );
              const ask = extractAskFromWaiters(raw);
              if (ask) out.set(row.conversation_id, ask);
            } catch {
              // 单条会话查待决失败降级为空文案，不影响同批其他会话。
            }
          }),
        );
      }).catch(() => {
        // 机器通道不可达时降级为空文案，不影响实时状态本身。
      }),
    ),
  );
  return out;
}

async function fetchRunningSteps(
  runningConvs: readonly string[],
): Promise<Map<string, string>> {
  const out = new Map<string, string>();
  if (runningConvs.length === 0) return out;
  await Promise.all(
    runningConvs.map(async (conv) => {
      try {
        const tail = await loadMirrorTail(conv, 0);
        const step = extractLatestToolStepFromEvents(tail.events);
        if (step) out.set(conv, step);
      } catch {
        // 转录尾部不可读时降级为空文案，不影响实时状态本身。
      }
    }),
  );
  return out;
}

type SessionPullNotifications = MessageShape<
  typeof rpcMethods.sessionPull.response
>["notifications"];

/**
 * 按 seq 升序收下一页持久帧，推进该会话的当前步骤：工具调用刷新步骤，轮次边界
 * （done / userMessage / runResultDone）清掉。步骤因此跨页、跨轮询保留，但不会借用上一轮的旧步骤。
 */
function foldStepPage(
  conversationId: string,
  notifications: SessionPullNotifications,
): void {
  const floor = relayStepCursor.get(conversationId) ?? 0;
  for (const notification of notifications) {
    const seq = Number(notification?.seq ?? 0n);
    if (Number.isFinite(seq) && seq > 0 && seq <= floor) continue;
    const payload = notification?.payload?.payload;
    if (!payload) continue;
    if (
      payload.case === "runResultDone" ||
      payload.case === "autonomousTurnDone" ||
      payload.case === "turnStarted" ||
      payload.case === "autonomousTurnStarted"
    ) {
      relayStepSeen.delete(conversationId);
      continue;
    }
    if (
      payload.case !== "runtimeEvent" &&
      payload.case !== "autonomousTurnEvent"
    ) {
      continue;
    }
    const ev = payload.value?.event;
    if (!ev) continue;
    if (ev.case === "done" || ev.case === "userMessage") {
      relayStepSeen.delete(conversationId);
      continue;
    }
    if (ev.case === "toolCall") {
      const text = formatToolActivityText(ev.value.name, ev.value.input);
      if (text) relayStepSeen.set(conversationId, text);
    }
  }
}

function foldLiveStepEvent(frame: EventFrame): void {
  const conv = frame.conversationId;
  if (!conv) return;
  const fp = relayWatchFpByConv.get(conv);
  if (!fp || !relayLiveWatches.get(fp)?.convs.has(conv)) return;
  if (
    typeof frame.seq === "number" &&
    Number.isFinite(frame.seq) &&
    frame.seq > 0
  ) {
    const floor = relayStepCursor.get(conv) ?? 0;
    if (frame.seq <= floor) return;
    relayStepCursor.set(conv, frame.seq);
  }
  const raw = frame.event;
  if (!raw || typeof raw !== "object") return;
  const ev = raw as Record<string, unknown>;
  const kind = ev.kind;
  if (kind === "done" || kind === "user_message") {
    relayStepSeen.delete(conv);
    return;
  }
  if (kind === "tool_use_start" || kind === "tool_use") {
    const name =
      (typeof ev.name === "string" ? ev.name : "") ||
      (typeof ev.toolName === "string" ? ev.toolName : "");
    const text = formatToolActivityText(name, ev.input);
    if (text) relayStepSeen.set(conv, text);
  }
}

function foldLiveTurnBoundary(
  conversationId: string | undefined,
  seq: number | undefined,
): void {
  if (!conversationId) return;
  const fp = relayWatchFpByConv.get(conversationId);
  if (!fp || !relayLiveWatches.get(fp)?.convs.has(conversationId)) return;
  if (typeof seq === "number" && Number.isFinite(seq) && seq > 0) {
    const floor = relayStepCursor.get(conversationId) ?? 0;
    if (seq <= floor) return;
    relayStepCursor.set(conversationId, seq);
  }
  relayStepSeen.delete(conversationId);
}

export function unwatchRelayStep(conv: string): void {
  const fp = relayWatchFpByConv.get(conv);
  if (!fp) return;
  relayWatchFpByConv.delete(conv);
  const watch = relayLiveWatches.get(fp);
  if (!watch) return;
  watch.convs.delete(conv);
  if (watch.convs.size > 0) return;
  watch.active = false;
  relayLiveWatches.delete(fp);
  watch.lease?.release();
}

/** 在向空闲的桌面端会话发新轮前提前挂上通道实时监听，免得宽限内已 attach 通道的首批新帧在轮询前漏掉。 */
export function prepareRelayStepWatch(fp: string, conv: string): Promise<void> {
  return ensureRelayStepWatch(fp, conv);
}

function cleanupFailedWatch(fp: string, watch: RelayLiveWatch): void {
  if (relayLiveWatches.get(fp) !== watch) return;
  relayLiveWatches.delete(fp);
  for (const c of watch.convs) {
    if (relayWatchFpByConv.get(c) === fp) {
      relayWatchFpByConv.delete(c);
    }
  }
}

async function ensureRelayStepWatch(fp: string, conv: string): Promise<void> {
  if (!relayStepSubRefs.has(conv)) return;
  const prevFp = relayWatchFpByConv.get(conv);
  if (prevFp && prevFp !== fp) {
    unwatchRelayStep(conv);
  }
  relayWatchFpByConv.set(conv, fp);
  const existing = relayLiveWatches.get(fp);
  if (existing) {
    existing.convs.add(conv);
    await existing.ready;
    return;
  }
  const watch: RelayLiveWatch = {
    lease: null,
    ready: Promise.resolve(),
    active: true,
    convs: new Set([conv]),
  };
  const ready = (async () => {
    try {
      const lease = await acquireRelayClient(
        machineTarget(fp),
        {
          onEvent: (frame) => foldLiveStepEvent(frame),
          onRunResultDone: (frame) =>
            foldLiveTurnBoundary(frame.conversationId, frame.seq),
          onTurnStarted: (frame) =>
            foldLiveTurnBoundary(frame.conversationId, frame.seq),
          onAutonomousTurnStarted: (frame) =>
            foldLiveTurnBoundary(frame.conversationId, frame.seq),
        },
        { waitForConnect: false },
      );
      if (!lease) {
        cleanupFailedWatch(fp, watch);
        return;
      }
      if (!watch.active || relayLiveWatches.get(fp) !== watch) {
        lease.release();
        return;
      }
      watch.lease = lease;
    } catch {
      cleanupFailedWatch(fp, watch);
    }
  })();
  watch.ready = ready;
  relayLiveWatches.set(fp, watch);
  await ready;
}

interface RelayLiveEntry {
  state: "running" | "waiting" | "idle";
  since: number;
  step?: string;
  ask?: string;
}

/**
 * 对账号镜像未命中的会话按设备分组经中继查询实时状态：
 * 同设备共用一条通道，一次 sessionList 批量查态，仅为 waiting / running 补查问题或当前步骤。
 * 任一设备或单条会话失败均降级为 unknown（或空文案），不向外抛出。
 */
async function fetchRelayLiveByDevice(
  relayByFp: ReadonlyMap<string, string[]>,
): Promise<Map<string, RelayLiveEntry>> {
  const out = new Map<string, RelayLiveEntry>();
  if (relayByFp.size === 0) return out;

  await Promise.all(
    Array.from(relayByFp.entries()).map(([fp, convIds]) =>
      withRelayClient(machineTarget(fp), async (client) => {
        const summaryByConv = new Map<
          string,
          ReturnType<typeof sessionListFromProtobuf>["sessions"][number]
        >();
        for (let i = 0; i < convIds.length; i += RELAY_LIST_CHUNK_SIZE) {
          const chunk = convIds.slice(i, i + RELAY_LIST_CHUNK_SIZE);
          const raw = await client.request(rpcMethods.sessionList, {
            conversationIds: chunk,
          });
          const list = sessionListFromProtobuf(raw);
          for (const s of list.sessions) {
            summaryByConv.set(s.conversationId, s);
          }
        }

        await Promise.all(
          convIds.map(async (conv) => {
            const summary = summaryByConv.get(conv);
            if (!summary) return;
            const state: "running" | "waiting" | "idle" =
              summary.waitingForInput
                ? "waiting"
                : summary.lifecycleState === "running"
                  ? "running"
                  : "idle";
            const since = summary.lastMessageAt ?? 0;
            const peerFp = summary.peerFingerprint?.trim() || "";
            const peerParam = peerFp ? { peerFingerprint: peerFp } : {};

            let ask: string | undefined;
            let step: string | undefined;
            if (state === "waiting") {
              await ensureRelayStepWatch(fp, conv);
              try {
                const raw = await client.request(
                  rpcMethods.sessionPendingWaiters,
                  { conversationId: conv, ...peerParam },
                );
                ask = extractAskFromWaiters(raw);
              } catch {
                // 单条待决查询失败降级为空文案，保留 waiting 状态本身。
              }
            } else if (state === "running") {
              await ensureRelayStepWatch(fp, conv);
              try {
                const isCatchingUp = () =>
                  typeof client.isCatchingUp === "function" &&
                  client.isCatchingUp(conv);
                const hasCursorAPI =
                  typeof client.getCursor === "function" &&
                  typeof client.setCursor === "function";
                const viewOwnsCursor = () => sessionViewCursorRefs.has(conv);
                const canAdvanceCursor = () =>
                  hasCursorAPI && !viewOwnsCursor() && !isCatchingUp();
                // 共享 RelayClient 正在 catchUp，或会话详情页挂载中且游标仍在 0（尚未完成接管补齐）时，
                // 不得旁路发 attach / sessionPull：桌面端 PullPeerSession 追平高水位会立刻唤醒
                // flush worker 推送 seq=H+1，若主游标尚未到 H 会被当跳号永久丢弃；由主补齐把帧喂给监听即可。
                const deferToOwner =
                  isCatchingUp() ||
                  (viewOwnsCursor() &&
                    hasCursorAPI &&
                    client.getCursor(conv, peerFp || undefined) === 0);
                if (!deferToOwner) {
                  // 桌面端 sessionList 的 latestSeq 恒为 0，且 sessionPull 要求先 attach 建订阅；
                  // 使用 client.attach 复用客户端幂等缓存，避免每轮刷新重复注册订阅者。
                  let latestSeq = summary.latestSeq ?? 0;
                  try {
                    const attached = await client.attach(
                      conv,
                      peerFp || undefined,
                    );
                    if (attached.latestSeq > latestSeq) {
                      latestSeq = attached.latestSeq;
                    }
                  } catch {
                    // agentred 对部分终态可能拒 attach，仍尝试直接 pull。
                  }
                  // attach 等待期间若主视图或 catchUp 接管了游标且尚未追平高水位，同样让位不拉。
                  const ownerBehindHighWater =
                    isCatchingUp() ||
                    (viewOwnsCursor() &&
                      hasCursorAPI &&
                      latestSeq > 0 &&
                      client.getCursor(conv, peerFp || undefined) < latestSeq);
                  if (!ownerBehindHighWater) {
                    // 桌面端 PullPeerSession 追平高水位时会先唤醒 flush worker 推送 seq=H+1 再回 RPC 应答；
                    // 在无会话详情页接管且不在 catchUp 时先预推到 latestSeq，避免并发到达的实时帧被当跳号丢掉。
                    if (
                      latestSeq > 0 &&
                      canAdvanceCursor() &&
                      client.getCursor(conv, peerFp || undefined) < latestSeq
                    ) {
                      client.setCursor(conv, latestSeq, peerFp || undefined);
                    }
                    // 幂等 attach 交回的 latestSeq 停在首次接管那一刻，之后不再增长：只按它回溯尾部一页
                    // 会一直重读同一段旧窗口。已拉到的地方才是真正的前沿，从它接着拉；落后超过一页时
                    // 只补尾部窗口（更早的帧对「最近一次工具调用」已经没有意义）。
                    const prevCursor = relayStepCursor.get(conv) ?? 0;
                    let from = Math.max(
                      prevCursor,
                      latestSeq - RELAY_STEP_TAIL_LIMIT,
                    );
                    // 拉取起点越过未读区间时，跳过的内容里可能含轮次边界，先清掉旧步骤以免串轮。
                    if (from > prevCursor) {
                      relayStepSeen.delete(conv);
                    }
                    for (let page = 0; page < RELAY_STEP_MAX_PAGES; page += 1) {
                      const pulled = await client.request(
                        rpcMethods.sessionPull,
                        {
                          conversationId: conv,
                          ...peerParam,
                          cursor: BigInt(from),
                          limit: RELAY_STEP_TAIL_LIMIT,
                        },
                      );
                      foldStepPage(conv, pulled.notifications ?? []);
                      const next = Number(pulled.cursor ?? BigInt(from));
                      // 空页时对端回报的游标原样不动；没有前进就不再重拉同一页。
                      if (!Number.isFinite(next) || next <= from) break;
                      from = next;
                      if (from > (relayStepCursor.get(conv) ?? 0)) {
                        relayStepCursor.set(conv, from);
                      }
                      if (!pulled.hasMore) break;
                    }
                    // 同步推进 RelayClient 游标到已拉前沿（绝不回退；不打断正在补齐的会话详情页）。
                    if (
                      from > 0 &&
                      canAdvanceCursor() &&
                      client.getCursor(conv, peerFp || undefined) < from
                    ) {
                      client.setCursor(conv, from, peerFp || undefined);
                    }
                  }
                }
                step = relayStepSeen.get(conv);
              } catch {
                // 尾部帧不可读时降级为空文案，保留 running 状态本身。
              }
            }
            out.set(conv, {
              state,
              since,
              ...(step ? { step } : {}),
              ...(ask ? { ask } : {}),
            });
          }),
        );
      }).catch(() => {
        // 机器通道不可达或 sessionList 失败时该设备下未镜像会话降级为 unknown。
      }),
    ),
  );
  return out;
}

async function runBatchLookup(
  ids: string[],
  deviceByConv?: ReadonlyMap<string, string>,
): Promise<void> {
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

  const resolved: Array<{
    conv: string;
    row?: MirrorSessionItem;
    state: "running" | "waiting" | "idle" | "unknown";
  }> = [];
  const waitingRows: MirrorSessionItem[] = [];
  const runningConvs: string[] = [];
  const relayByFp = new Map<string, string[]>();

  for (const conv of ids) {
    const row = byConv.get(conv);
    if (!row) {
      const fp = deviceByConv?.get(conv)?.trim();
      if (fp && onlineByFp.get(fp) === true) {
        const list = relayByFp.get(fp) ?? [];
        list.push(conv);
        relayByFp.set(fp, list);
      }
      resolved.push({ conv, state: "unknown" });
      continue;
    }
    if (onlineByFp.get(row.device_fingerprint) !== true) {
      resolved.push({ conv, state: "unknown" });
      continue;
    }
    const state: "running" | "waiting" | "idle" = row.waiting_for_input
      ? "waiting"
      : row.lifecycle_state === "running"
        ? "running"
        : "idle";
    if (state === "waiting") waitingRows.push(row);
    else if (state === "running") runningConvs.push(conv);
    resolved.push({ conv, row, state });
  }

  // 仅为 waiting / running 会话补充问题或当前步骤；未镜像但设备在线的会话按设备批量走中继。
  const [askByConv, stepByConv, relayByConv] = await Promise.all([
    fetchWaitingAsks(waitingRows),
    fetchRunningSteps(runningConvs),
    fetchRelayLiveByDevice(relayByFp),
  ]);

  // 首次看到的会话不算变化：发起这次查询的调用方自己就会用上它。
  const before = new Map(ids.map((conv) => [conv, lastKnownLive.get(conv)]));
  for (const { conv, row, state } of resolved) {
    if (!row) {
      const relay = relayByConv.get(conv);
      if (!relay) {
        relayActiveConvs.delete(conv);
        relayStepSeen.delete(conv);
        unwatchRelayStep(conv);
        lastKnownLive.set(conv, { state: "unknown", since: 0, queuedIds: [] });
        continue;
      }
      if (relay.state === "running" || relay.state === "waiting") {
        relayActiveConvs.add(conv);
      } else {
        relayActiveConvs.delete(conv);
        relayStepSeen.delete(conv);
        unwatchRelayStep(conv);
        settleQueuedOnIdle(conv, queuedAtRequest.get(conv) ?? []);
      }
      noteArrangeLookup(conv, relay.state, requestedAt);
      lastKnownLive.set(conv, {
        state: relay.state,
        since: relay.since,
        ...(relay.step ? { step: relay.step } : {}),
        ...(relay.ask ? { ask: relay.ask } : {}),
        sessionId: conv,
        queuedIds: getTrackedQueuedIds(conv),
      });
      continue;
    }
    relayActiveConvs.delete(conv);
    relayStepSeen.delete(conv);
    relayStepCursor.delete(conv);
    unwatchRelayStep(conv);
    if (state === "unknown") {
      lastKnownLive.set(conv, { state: "unknown", since: 0, queuedIds: [] });
      continue;
    }
    if (state === "idle") {
      settleQueuedOnIdle(conv, queuedAtRequest.get(conv) ?? []);
    }
    noteArrangeLookup(conv, state, requestedAt);
    const step = state === "running" ? stepByConv.get(conv) : undefined;
    const ask = state === "waiting" ? askByConv.get(conv) : undefined;
    lastKnownLive.set(conv, {
      state,
      since: row.last_message_at ?? 0,
      ...(step ? { step } : {}),
      ...(ask ? { ask } : {}),
      sessionId: conv,
      queuedIds: getTrackedQueuedIds(conv),
    });
  }
  for (const [conv, prev] of before) {
    if (!prev) continue;
    const wasWaiting = prev.state === "waiting";
    const isWaiting = lastKnownLive.get(conv)?.state === "waiting";
    if (wasWaiting !== isWaiting) {
      notifyWaitingChanged();
      break;
    }
  }
}

function scheduleCoalescedLookup(
  ids: string[],
  deviceByConv?: ReadonlyMap<string, string>,
): Promise<void> {
  if (!lookupInFlight) {
    const run = runBatchLookup(ids, deviceByConv)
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
  if (deviceByConv) {
    for (const [conv, fp] of deviceByConv) {
      if (fp) lookupPendingDevices.set(conv, fp);
    }
  }
  if (!lookupTrailingPromise) {
    lookupTrailingPromise = lookupInFlight.then(() => {
      const batch = Array.from(lookupPendingIds);
      const devices = lookupPendingDevices;
      lookupPendingIds = new Set();
      lookupPendingDevices = new Map();
      lookupTrailingPromise = null;
      if (batch.length === 0) return;
      return scheduleCoalescedLookup(batch, devices);
    });
  }
  return lookupTrailingPromise;
}

/** 仅单测隔离用。 */
export function resetLiveSessionsCache(): void {
  lastKnownLive.clear();
  relayActiveConvs.clear();
  relayStepCursor.clear();
  relayStepSeen.clear();
  for (const watch of relayLiveWatches.values()) {
    watch.active = false;
    watch.lease?.release();
  }
  relayLiveWatches.clear();
  relayWatchFpByConv.clear();
  relayStepSubRefs.clear();
  sessionViewCursorRefs.clear();
  lookupInFlight = null;
  lookupPendingIds = new Set();
  lookupPendingDevices = new Map();
  lookupTrailingPromise = null;
}

/** 判断某条会话最近一次是否通过中继查得仍处于活动态（未镜像会话无 MirrorChanged 信号）。 */
export function isRelayActiveConversation(conv: string): boolean {
  return relayActiveConvs.has(conv);
}

/** 查询一组会话的实时状态（单次批量 POST /v1/agent-sessions/lookup + 未镜像会话按设备回退中继 + 并发合并 + 失败保留上次状态）。 */
export async function fetchLiveSessionsMap(
  conversations: string[],
  deviceByConv?: ReadonlyMap<string, string>,
): Promise<LiveSessionsMap> {
  const unique = Array.from(new Set(conversations.filter(Boolean)));
  if (unique.length === 0) return {};
  await scheduleCoalescedLookup(unique, deviceByConv);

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
 * 收集单份审阅上所有关联会话的承载设备指纹（来源会话按 resolveOriginDeviceFingerprint 解析，
 * 审阅者会话取各自的 device_fingerprint），供未镜像会话经中继回退查询实时状态。
 */
export function collectReviewConversationDevices(
  item: Pick<
    ReviewItemDTO,
    | "origin_conversation"
    | "origin_device_fingerprint"
    | "host_kind"
    | "host_device_fingerprint"
    | "reviewers"
  >,
  target: Map<string, string>,
): void {
  const originConv = item.origin_conversation?.trim();
  const originFp = resolveOriginDeviceFingerprint(item);
  if (originConv && originFp) target.set(originConv, originFp);
  for (const r of item.reviewers ?? []) {
    const conv = r.conversation?.trim();
    const fp = r.device_fingerprint?.trim();
    if (conv && fp) target.set(conv, fp);
  }
}

/**
 * 解析来源会话的承载设备指纹：优先使用 `origin_device_fingerprint`；
 * 早期建在机器宿主上的审阅未记录来源设备时回退到 `host_device_fingerprint`，
 * 托管或无机器宿主的审阅不回退，保持按会话寻址。
 */
export function resolveOriginDeviceFingerprint(
  item: Pick<
    ReviewItemDTO,
    "origin_device_fingerprint" | "host_kind" | "host_device_fingerprint"
  >,
): string | undefined {
  const originFp = item.origin_device_fingerprint?.trim();
  if (originFp) return originFp;
  if (item.host_kind === "machine") {
    const hostFp = item.host_device_fingerprint?.trim();
    if (hostFp) return hostFp;
  }
  return undefined;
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
  const originFp = resolveOriginDeviceFingerprint(item);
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
 * 等我处理的那几份审阅，与列表页「等你处理 · N」口径一致：后端说的 `needs_me`，加上关联
 * 会话正在等待我回答（`waiting`）的。
 */
async function fetchReviewsNeedingMe(): Promise<ReviewItemDTO[]> {
  const items = (await reviewListRoster.get()).items ?? [];
  const candidates = new Map<string, ReviewSummary>();
  const conversations = new Set<string>();
  const deviceByConv = new Map<string, string>();
  for (const item of items) {
    if (item.needs_me || item.status === "merged" || item.status === "closed")
      continue;
    const summary = toMinimalWorkSummary(item);
    const ids = collectWorkConversations(summary);
    if (ids.length === 0) continue;
    candidates.set(item.sync_id, summary);
    collectReviewConversationDevices(item, deviceByConv);
    for (const id of ids) conversations.add(id);
  }
  const live =
    conversations.size > 0
      ? await fetchLiveSessionsMap([...conversations], deviceByConv)
      : {};
  return items.filter((item) => {
    if (item.needs_me) return true;
    const summary = candidates.get(item.sync_id);
    return !!summary && needsMe(summary, deriveWork(summary, live));
  });
}

/** 首页「待处理」列的是它本身，导航上的数是它的条数：同一份，不会一个变了另一个没变。 */
export const reviewsNeedingMeRoster = createRoster(
  fetchReviewsNeedingMe,
  [
    AccountChannelSyncVersion,
    AccountChannelMirrorChanged,
    AccountChannelDevicePresence,
  ],
  "roster-reviews-needing-me",
);

export const reviewNeedsMeRoster: Roster<number> = {
  get: async () => (await reviewsNeedingMeRoster.get()).length,
  fresh: async () => (await reviewsNeedingMeRoster.fresh()).length,
  invalidate: () => reviewsNeedingMeRoster.invalidate(),
  stored: async () => (await reviewsNeedingMeRoster.stored())?.length,
};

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

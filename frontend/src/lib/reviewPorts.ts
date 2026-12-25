/**
 * 控制台审阅页面的 ReviewPorts 适配器（契约 C4 / C5 / C6）。
 *
 * - 审阅元数据与写入走 `/v1/reviews…`，附件走 `/v1/attachments/:sha256`；
 * - 托管审阅的分支、diff、文件内容与合并走 `/v1/git/repos/:project/…`；
 * - 机器宿主的审阅经中继调 `workspaceFsGitHeads` / `Range` / `FileAt` / `Merge`；
 * - 写操作返回的 `deliveries[]` 由浏览器经中继投递到已有会话（忙时回落 steer 排队）
 *   或经 `dispatchNewConversation` 新开会话并回写关联。
 */
import {
  ErrCodeInternal,
  ErrCodeMethodNotFound,
  ErrCodeProtocolVersion,
  ErrCodeSessionRunning,
  ErrCodeSyncVersionMismatch,
  rpcMethods,
} from "@agentre-hub/agentre-wire";
import {
  classifyDeliverableKind,
  MAX_LINE_COMMENTABLE_BYTES,
  parseUpstreamReason,
  type ActionResult,
  type Attachment,
  type ChecklistEvidence,
  type ChecklistItem,
  type ChecklistMark,
  type CreateReviewResult,
  type DeliverableAttachment,
  type DeliverablesResult,
  type DeliveryResult,
  type DiffRange,
  type FilesResult,
  type HostUnavailableReason,
  type LiveSessionState,
  type LiveSessionsMap,
  type MergeMethod,
  type MergeRefusal,
  type MergeResult,
  type NewReviewInput,
  type Person,
  type ProjectBranchesResult,
  type ReviewAgent,
  type ReviewDetail,
  type ReviewFileChange,
  type ReviewHost,
  type ReviewOrigin,
  type ReviewPorts,
  type ReviewProject,
  type ReviewStatus,
  type ReviewSummary,
  type ReviewTaskLink,
  type ReviewTaskOption,
  type ReviewThread,
  type Round,
  type ThreadAnchor,
  type ThreadMessage,
  type TimelineEvent,
  type UpstreamResult,
  type WithdrawResult,
} from "@agentre-hub/agentre-ui";

import { orderProjectTree } from "@/components/session/newconv/projectTree";
import type { NewConvAgent } from "@/components/session/newconv/types";
import i18n from "@/i18n";
import {
  AccountChannelDevicePresence,
  AccountChannelMirrorChanged,
  AccountChannelSyncVersion,
} from "@/lib/accountChannel";
import { fetchAgents } from "@/lib/agents";
import {
  deviceDisplayName,
  fetchDevices,
  type DeviceItem,
} from "@/lib/devices";
import { loadLocalDraft, saveLocalDraft } from "@/lib/localDrafts";
import { describeFailure } from "@/lib/describeFailure";
import { dispatchNewConversation, fetchDispatchPlan } from "@/lib/dispatch";
import {
  extractGitErrorData,
  fetchGitRepos,
  fetchHostedGitFile,
  fetchHostedGitHeads,
  fetchHostedGitRange,
  mergeHostedGit,
  pushHostedGitUpstream,
  type GitFileChangeItem,
  type GitRepoItem,
} from "@/lib/gitHosting";
import { subscribeAccountChannel } from "@/hooks/use-account-channel";
import { fetchBoard, type IssueItem } from "@/lib/issues";
import {
  fetchProjectMachines,
  fetchProjects,
  type ProjectNode,
} from "@/lib/projects";
import { randomId } from "@/lib/randomId";
import { RelayError } from "@/lib/relayClient";
import { withRelayClient } from "@/lib/relayClientPool";
import { conversationTarget, machineTarget } from "@/lib/relayTarget";
import { browserDisplayName, ensureRelayTicket } from "@/lib/relayTicket";
import {
  expectReviewDelivery,
  resetReviewQueueWatch,
  subscribeReviewQueue,
  trackReviewDelivery,
  withdrawReviewDelivery,
} from "@/lib/reviewQueueWatch";
import {
  addReviewReviewer,
  closeReview,
  collectReviewConversationDevices,
  createReview,
  createReviewComment,
  createReviewThread,
  deleteReviewComment,
  deleteReviewThread,
  downloadReviewAttachment,
  fetchLiveSessionsMap,
  fetchReviewDetail,
  isRelayActiveConversation,
  markReviewMerged,
  patchReview,
  prepareRelayStepWatch,
  readReviewAttachmentText,
  readyReview,
  recordReviewUpstream,
  removeReviewReviewer,
  retainRelayStepSubscriptions,
  unwatchRelayStep,
  reopenReview,
  resetLiveSessionsCache,
  resolveOriginDeviceFingerprint,
  resumeReviewAgent,
  reviewAttachmentUrl,
  reviewListRoster,
  setReviewChecklistMark,
  submitReview,
  updateReviewComment,
  updateReviewThread,
  uploadReviewAttachment,
  type ReviewActivityDTO,
  type ReviewAttachmentDTO,
  type ReviewAttachmentInputDTO,
  type ReviewChecklistItemViewDTO,
  type ReviewCommentDTO,
  type ReviewDeliveryDTO,
  type ReviewDetailResponseDTO,
  type ReviewItemDTO,
  type ReviewThreadDTO,
} from "@/lib/reviews";

/** 交付说明在共享审阅组件中的伪附件标识（与 agentre-ui deliverables-view.tsx 一致）。 */
const NOTE_KEY = "__note__";
/** 草稿存储的分区名；对话用自己的编号分区，不会撞上。 */
const INPUT_DRAFT_SCOPE = "review-input";

type FileAtResult = Awaited<ReturnType<NonNullable<ReviewPorts["fileAt"]>>>;
type ReplyThreadInput = Parameters<ReviewPorts["reply"]>[2];
type CommentReviewInput = Parameters<ReviewPorts["comment"]>[1];
type SubmitReviewInput = Parameters<ReviewPorts["submit"]>[1];

// ─── 刷新幂等：写操作与投递之间发生页面刷新时，同一条 delivery 不发第二遍 ──

const SENT_DELIVERY_STORAGE_KEY = "agentre:review-sent-deliveries";
const MAX_SENT_DELIVERY_KEYS = 300;
const sentDeliveryMemory = new Set<string>();

function loadSentDeliveryKeys(): Set<string> {
  const out = new Set<string>(sentDeliveryMemory);
  try {
    const raw = sessionStorage.getItem(SENT_DELIVERY_STORAGE_KEY);
    if (raw) {
      const parsed = JSON.parse(raw);
      if (Array.isArray(parsed)) {
        for (const item of parsed) {
          if (typeof item === "string") out.add(item);
        }
      }
    }
  } catch {
    // 隐私模式或受限环境无法读 sessionStorage 时退回内存集合。
  }
  return out;
}

function recordSentDeliveryKey(key: string): void {
  sentDeliveryMemory.add(key);
  try {
    const all = Array.from(loadSentDeliveryKeys());
    const trimmed =
      all.length > MAX_SENT_DELIVERY_KEYS
        ? all.slice(all.length - MAX_SENT_DELIVERY_KEYS)
        : all;
    sessionStorage.setItem(SENT_DELIVERY_STORAGE_KEY, JSON.stringify(trimmed));
  } catch {
    // 忽略存储配额错误。
  }
}

/** 仅单测隔离用。 */
export function resetSentDeliveryKeys(): void {
  sentDeliveryMemory.clear();
  resetReviewQueueWatch();
  resetLiveSessionsCache();
  try {
    sessionStorage.removeItem(SENT_DELIVERY_STORAGE_KEY);
  } catch {
    // 忽略。
  }
}

function deliveryIdempotencyKey(
  syncId: string,
  version: number,
  index: number,
  d: ReviewDeliveryDTO,
): string {
  return `${syncId}:${version}:${index}:${d.conversation ?? ""}:${d.agent_sync_id ?? ""}:${d.comment_id ?? ""}`;
}

// ─── 合并提交文案（与 pkg/syncwire/review/merge_text.go 完全一致） ───────────

function buildMergeMessage(
  reviewTitle: string,
  method: MergeMethod,
  commits: readonly { subject: string }[],
): { title: string; body: string } {
  const subjects: string[] = [];
  for (const c of commits) {
    const s = c.subject.trim();
    if (s) subjects.push(s);
  }
  const title = method === "merge" ? `合并审阅：${reviewTitle}` : reviewTitle;
  return { title, body: subjects.join("\n") };
}

// ─── 纯映射函数 ─────────────────────────────────────────────────────────────

function toReviewAgent(a: NewConvAgent): ReviewAgent {
  return {
    kind: "agent",
    id: a.sync_id,
    name: a.name,
    color: a.avatar_color || "",
    ...(a.avatar_icon ? { avatarIcon: a.avatar_icon } : {}),
  };
}

function resolvePerson(
  actorKind: string,
  agentSyncId: string | undefined,
  agentMap: ReadonlyMap<string, ReviewAgent>,
): Person {
  if (actorKind === "agent" && agentSyncId) {
    return (
      agentMap.get(agentSyncId) ?? {
        kind: "agent",
        id: agentSyncId,
        name: agentSyncId.slice(0, 8),
        color: "",
      }
    );
  }
  return { kind: "me" };
}

function toReviewProject(
  projectSyncId: string,
  projectMap: ReadonlyMap<string, ReviewProject>,
): ReviewProject {
  return (
    projectMap.get(projectSyncId) ?? {
      id: projectSyncId,
      name: projectSyncId.slice(0, 8),
      color: "",
      icon: "",
    }
  );
}

function toReviewHost(
  item: ReviewItemDTO,
  deviceMap: ReadonlyMap<string, DeviceItem>,
): ReviewHost | undefined {
  if (!item.has_code) return undefined;
  if (item.host_kind === "server") {
    return { kind: "server", online: true };
  }
  const fp = item.host_device_fingerprint ?? "";
  const dev = fp ? deviceMap.get(fp) : undefined;
  return {
    kind: dev?.kind === "agentred" ? "agentred" : "local",
    deviceName: dev ? deviceDisplayName(dev) : fp.slice(0, 12) || undefined,
    online: dev?.online === true,
  };
}

function toReviewOrigin(
  item: ReviewItemDTO,
  agentMap: ReadonlyMap<string, ReviewAgent>,
  deviceMap: ReadonlyMap<string, DeviceItem>,
): ReviewOrigin {
  // 契约 C5：origin_conversation 非空时一律按 session 展示，无论 origin_kind 写什么。
  if (item.origin_conversation) {
    const agent = item.origin_agent_sync_id
      ? resolvePerson("agent", item.origin_agent_sync_id, agentMap)
      : { kind: "me" as const };
    // 来源会话在账号设备里认得到承载机器时带上它的设备 id，供网页端打开会话时寻址；
    // 早期机器宿主审阅未记录 origin_device_fingerprint 时回退宿主设备。
    const originFp = resolveOriginDeviceFingerprint(item);
    const device = originFp ? deviceMap.get(originFp) : undefined;
    return {
      kind: "session",
      sessionId: item.origin_conversation,
      conversation: item.origin_conversation,
      title: item.origin_title || item.title,
      agent,
      ...(device ? { device: String(device.id) } : {}),
    };
  }
  if (item.origin_kind === "agent" && item.origin_agent_sync_id) {
    return {
      kind: "agent",
      agent: resolvePerson("agent", item.origin_agent_sync_id, agentMap),
    };
  }
  return { kind: "me" };
}

function toAttachment(a: ReviewAttachmentDTO): Attachment {
  const mime = a.mime || "application/octet-stream";
  const id = a.id || a.sha256.slice(0, 12);
  const url = a.uploaded
    ? reviewAttachmentUrl({ id, sha256: a.sha256, name: a.name, mime })
    : undefined;
  return {
    id,
    sha256: a.sha256,
    name: a.name,
    size: a.size,
    mime,
    ...(url ? { url } : {}),
    ...(a.width ? { width: a.width } : {}),
    ...(a.height ? { height: a.height } : {}),
    ...(!a.uploaded ? { unavailable: { reason: "offline" } } : {}),
  };
}

function toAttachmentInput(a: Attachment): ReviewAttachmentInputDTO {
  return {
    sha256: a.sha256 || a.id,
    name: a.name,
    mime: a.mime,
    ...(a.width ? { width: a.width } : {}),
    ...(a.height ? { height: a.height } : {}),
  };
}

function toReviewSummary(
  item: ReviewItemDTO,
  projectMap: ReadonlyMap<string, ReviewProject>,
  agentMap: ReadonlyMap<string, ReviewAgent>,
  deviceMap: ReadonlyMap<string, DeviceItem>,
  issueMap: ReadonlyMap<string, IssueItem>,
): ReviewSummary {
  const reviewers: Person[] = (item.reviewers ?? []).map((r) =>
    resolvePerson(r.kind, r.agent_sync_id, agentMap),
  );
  if (reviewers.length === 0) reviewers.push({ kind: "me" });

  const reviewerConversations: Record<string, string> = {};
  const reviewerVerdicts: Record<
    string,
    { verdict: "changes" | "approve"; round: number }
  > = {};
  for (const r of item.reviewers ?? []) {
    if (r.kind === "agent" && r.agent_sync_id) {
      if (r.conversation) {
        reviewerConversations[r.agent_sync_id] = r.conversation;
      }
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

  // 看板里找不到关联任务时留空，不伪造 stage="todo"（与桌面端一致）。
  const issue = item.issue_sync_id
    ? issueMap.get(item.issue_sync_id)
    : undefined;
  const task: ReviewTaskLink | undefined = issue
    ? {
        id: issue.sync_id,
        title: issue.title,
        stage: issue.stage,
      }
    : undefined;

  return {
    id: item.sync_id,
    // 网页端不显示桌面本地编号（number 省略）。
    title: item.title,
    project: toReviewProject(item.project_sync_id, projectMap),
    ...(item.has_code
      ? {
          code: {
            source: item.source_branch ?? "",
            base: item.base_branch ?? "",
          },
        }
      : {}),
    ...(item.attachment_count > 0 || item.checklist_count > 0
      ? {
          deliverable: {
            hasNote: false,
            fileCount: item.attachment_count,
            imageCount: 0,
            totalAttachments: item.attachment_count,
            ...(item.checklist_count > 0
              ? { checklistCount: item.checklist_count }
              : {}),
          },
        }
      : {}),
    status: (item.status || "pending") as ReviewStatus,
    round: item.round,
    unresolved: item.unresolved_count,
    ...(item.unseen_count > 0
      ? { unreviewedChecklist: item.unseen_count }
      : {}),
    reviewers,
    ...(Object.keys(reviewerConversations).length > 0
      ? { reviewerConversations }
      : {}),
    ...(Object.keys(reviewerVerdicts).length > 0 ? { reviewerVerdicts } : {}),
    origin: toReviewOrigin(item, agentMap, deviceMap),
    ...(item.has_code ? { host: toReviewHost(item, deviceMap) } : {}),
    updatedAt: item.updatetime,
    needsMe: item.needs_me,
    ...(task ? { task } : {}),
  };
}

function toChecklistEvidence(
  e: { kind: "attachment" | "file" | "commit"; ref: string; label?: string },
  attByName: ReadonlyMap<string, Attachment>,
): ChecklistEvidence {
  if (e.kind === "attachment") {
    const found = attByName.get(e.ref);
    return {
      kind: "attachment",
      attachmentId: found?.id ?? e.ref,
      label: e.label || e.ref,
    };
  }
  if (e.kind === "commit") {
    return {
      kind: "commit",
      sha: e.ref,
      ...(e.label ? { label: e.label } : {}),
    };
  }
  return {
    kind: "file",
    path: e.ref,
    ...(e.label ? { label: e.label } : {}),
  };
}

function toChecklistItem(
  view: ReviewChecklistItemViewDTO,
  attByName: ReadonlyMap<string, Attachment>,
): ChecklistItem {
  const item = view.item;
  const mark =
    view.published_mark === "approved" || view.published_mark === "changes"
      ? view.published_mark
      : undefined;
  const draftMark =
    view.draft_mark === "approved" || view.draft_mark === "changes"
      ? view.draft_mark
      : undefined;
  const changed =
    view.change === "added" ||
    view.change === "updated" ||
    view.change === "removed"
      ? view.change
      : undefined;
  return {
    id: item.id || item.title,
    title: item.title,
    ...(item.note ? { note: item.note } : {}),
    state: item.state,
    ...(item.reason ? { reason: item.reason } : {}),
    ...(item.evidence?.length
      ? {
          evidence: item.evidence.map((e) => toChecklistEvidence(e, attByName)),
        }
      : {}),
    ...(changed ? { changed } : {}),
    ...(view.previous
      ? {
          previous: {
            title: view.previous.title,
            note: view.previous.note,
            state: view.previous.state,
            reason: view.previous.reason,
          },
        }
      : {}),
    ...(mark ? { mark } : {}),
    ...(draftMark ? { draftMark } : {}),
    ...(view.kept_approved ? { keptApproved: true } : {}),
  };
}

function toThreadMessage(
  c: ReviewCommentDTO,
  agentMap: ReadonlyMap<string, ReviewAgent>,
): ThreadMessage {
  return {
    id: c.sync_id,
    author: resolvePerson(c.actor_kind, c.actor_agent_sync_id, agentMap),
    at: c.createtime,
    body: c.body ?? "",
    ...(c.attachments?.length
      ? { attachments: c.attachments.map(toAttachment) }
      : {}),
    ...(c.delivered_conversation
      ? { deliveredConversation: c.delivered_conversation }
      : {}),
    ...(c.delivered_queue_id ? { deliveredQueueId: c.delivered_queue_id } : {}),
  };
}

function toThreadAnchor(
  t: ReviewThreadDTO,
  attBySha: ReadonlyMap<string, Attachment>,
  checklistTitleById: ReadonlyMap<string, string>,
  imagePinIndex: number,
): ThreadAnchor {
  const side = t.side === "base" ? ("original" as const) : undefined;
  const att = t.attachment_sha256
    ? attBySha.get(t.attachment_sha256)
    : undefined;
  // 附件的版本标识用短 id（与 item.id 同口径）。
  const attId =
    att?.id ?? (t.attachment_sha256 ? t.attachment_sha256.slice(0, 12) : "");
  // 文件跨轮靠文件名识别；两个文件内容相同时哈希也相同，所以以落库的 path 为准。
  const attName = t.path || att?.name || attId;
  switch (t.anchor) {
    case "note_line":
      return {
        kind: "attachmentLine",
        attachmentId: NOTE_KEY,
        name: NOTE_KEY,
        ...(side ? { side } : {}),
        startLine: t.start_line ?? 1,
        endLine: t.end_line ?? t.start_line ?? 1,
      };
    case "file_line":
      return {
        kind: "attachmentLine",
        attachmentId: attId,
        name: attName,
        ...(side ? { side } : {}),
        startLine: t.start_line ?? 1,
        endLine: t.end_line ?? t.start_line ?? 1,
      };
    case "image":
      return {
        kind: "imagePin",
        attachmentId: attId,
        name: attName,
        x: t.x ?? 0,
        y: t.y ?? 0,
        pin: imagePinIndex,
      };
    case "file":
      return {
        kind: "attachmentFile",
        attachmentId: attId,
        name: attName,
      };
    case "checklist":
      return {
        kind: "checklistItem",
        itemId: t.item_id ?? "",
        title: checklistTitleById.get(t.item_id ?? "") ?? t.item_id ?? "",
      };
    default:
      return {
        kind: "codeLine",
        path: t.path ?? "",
        ...(side ? { side } : {}),
        startLine: t.start_line ?? 1,
        endLine: t.end_line ?? t.start_line ?? 1,
      };
  }
}

function toTimelineEvents(
  activities: ReviewActivityDTO[],
  plainComments: ReviewCommentDTO[],
  agentMap: ReadonlyMap<string, ReviewAgent>,
): { events: TimelineEvent[]; lastUpstreamAt: number | null } {
  const events: TimelineEvent[] = [];
  let lastUpstreamAt: number | null = null;

  for (const a of activities) {
    const actor = resolvePerson(a.actor_kind, a.actor_agent_sync_id, agentMap);
    switch (a.kind) {
      case "created":
        events.push({ id: a.sync_id, at: a.at, actor, kind: "created" });
        break;
      case "pushed":
        events.push({
          id: a.sync_id,
          at: a.at,
          actor,
          kind: "pushed",
          round: a.round,
          ...(a.commits?.length ? { commits: a.commits } : {}),
          ...(a.attachments?.length
            ? { updatedFiles: a.attachments.map((att) => att.name) }
            : {}),
        });
        break;
      case "submitted":
        events.push({
          id: a.sync_id,
          at: a.at,
          actor,
          kind: "submitted",
          round: a.round,
          verdict: a.verdict === "approve" ? "approve" : "changes",
          count: a.comment_count ?? 0,
          ...(a.summary ? { summary: a.summary } : {}),
          ...(a.attachments?.length
            ? { attachments: a.attachments.map(toAttachment) }
            : {}),
          ...(a.thread_sync_ids?.length
            ? { threadIds: a.thread_sync_ids }
            : {}),
          ...(a.fix_agent_sync_id
            ? {
                fixAgent: resolvePerson("agent", a.fix_agent_sync_id, agentMap),
              }
            : {}),
        });
        break;
      case "requested":
        if (a.to_agent_sync_id) {
          const to = resolvePerson("agent", a.to_agent_sync_id, agentMap);
          if (to.kind === "agent") {
            events.push({
              id: a.sync_id,
              at: a.at,
              actor,
              kind: "requested",
              to,
            });
          }
        }
        break;
      case "merged":
        events.push({
          id: a.sync_id,
          at: a.at,
          actor,
          kind: "merged",
          method: a.merge_method === "merge" ? "merge" : "squash",
          sha: a.merged_sha ?? "",
        });
        break;
      case "upstream": {
        if (lastUpstreamAt === null || a.at > lastUpstreamAt) {
          lastUpstreamAt = a.at;
        }
        const parsed = parseUpstreamReason(a.reason);
        events.push({
          id: a.sync_id,
          at: a.at,
          actor,
          kind: "upstream",
          ok: a.ok === true,
          ...parsed,
        });
        break;
      }
      case "closed":
        events.push({ id: a.sync_id, at: a.at, actor, kind: "closed" });
        break;
      case "reopened":
        events.push({ id: a.sync_id, at: a.at, actor, kind: "reopened" });
        break;
    }
  }
  for (const c of plainComments) {
    events.push({
      id: c.sync_id,
      at: c.createtime,
      actor: resolvePerson(c.actor_kind, c.actor_agent_sync_id, agentMap),
      kind: "commented",
      body: c.body ?? "",
      ...(c.attachments?.length
        ? { attachments: c.attachments.map(toAttachment) }
        : {}),
      ...(c.delivered_conversation
        ? { deliveredConversation: c.delivered_conversation }
        : {}),
      ...(c.delivered_queue_id
        ? { deliveredQueueId: c.delivered_queue_id }
        : {}),
    });
  }
  events.sort((a, b) => a.at - b.at);
  return { events, lastUpstreamAt };
}

function buildAttachmentLookups(rounds: ReviewDetailResponseDTO["rounds"]): {
  attBySha: Map<string, Attachment>;
  attByName: Map<string, Attachment>;
  shaById: Map<string, string>;
} {
  const attBySha = new Map<string, Attachment>();
  const attByName = new Map<string, Attachment>();
  const shaById = new Map<string, string>();
  for (const r of rounds ?? []) {
    for (const raw of r.attachments ?? []) {
      const att = toAttachment(raw);
      if (raw.sha256) {
        attBySha.set(raw.sha256, att);
        shaById.set(att.id, raw.sha256);
        shaById.set(raw.sha256, raw.sha256);
      }
      attByName.set(att.name, att);
    }
    for (const m of r.manifest_diff ?? []) {
      for (const raw of [m.attachment, m.prev]) {
        if (!raw) continue;
        const att = toAttachment(raw);
        if (raw.sha256) {
          if (!attBySha.has(raw.sha256)) attBySha.set(raw.sha256, att);
          shaById.set(att.id, raw.sha256);
          shaById.set(raw.sha256, raw.sha256);
        }
        if (!attByName.has(att.name)) attByName.set(att.name, att);
      }
    }
  }
  return { attBySha, attByName, shaById };
}

function toReviewDetail(
  resp: ReviewDetailResponseDTO,
  projectMap: ReadonlyMap<string, ReviewProject>,
  agentMap: ReadonlyMap<string, ReviewAgent>,
  deviceMap: ReadonlyMap<string, DeviceItem>,
  issueMap: ReadonlyMap<string, IssueItem>,
  repoMap: ReadonlyMap<string, GitRepoItem>,
): ReviewDetail {
  const summary = toReviewSummary(
    resp.review,
    projectMap,
    agentMap,
    deviceMap,
    issueMap,
  );
  const { attBySha, attByName } = buildAttachmentLookups(resp.rounds);

  const rounds: Round[] = (resp.rounds ?? []).map((r) => {
    const updatedFiles = (r.manifest_diff ?? [])
      .filter((m) => m.change === "added" || m.change === "modified")
      .map((m) => m.attachment.name);
    return {
      n: r.round,
      ...(r.head_sha ? { head: r.head_sha } : {}),
      ...(r.base_sha ? { base: r.base_sha } : {}),
      at: r.at,
      commits: r.commits ?? [],
      ...(updatedFiles.length > 0 ? { updatedFiles } : {}),
      ...(r.note ? { note: r.note } : {}),
    };
  });

  const currentRound =
    (resp.rounds ?? []).find((r) => r.round === resp.review.round) ??
    (resp.rounds ?? [])[(resp.rounds ?? []).length - 1];

  const checklist = (resp.checklist ?? []).map((cv) =>
    toChecklistItem(cv, attByName),
  );
  const checklistTitleById = new Map<string, string>();
  for (const c of checklist) checklistTitleById.set(c.id, c.title);

  const pinCountByFile = new Map<string, number>();
  const threads: ReviewThread[] = (resp.threads ?? []).map((t) => {
    // 同一个文件的标点跨版本连续编号，新旧两版并排时号码不重复。
    const key = t.path || t.attachment_sha256 || "";
    const pinIdx =
      t.anchor === "image" ? (pinCountByFile.get(key) ?? 0) + 1 : 0;
    if (t.anchor === "image") pinCountByFile.set(key, pinIdx);
    return {
      id: t.sync_id,
      round: t.round,
      anchor: toThreadAnchor(t, attBySha, checklistTitleById, pinIdx),
      ...(t.snippet ? { snippet: t.snippet } : {}),
      resolved: t.resolved,
      ...(t.draft ? { draft: true } : {}),
      ...(t.chat_reply_conversation
        ? {
            chatReplyRef: {
              sessionId: t.chat_reply_conversation,
              ...(t.chat_reply_message
                ? { messageId: t.chat_reply_message }
                : {}),
              agent: resolvePerson(
                t.chat_reply_agent_sync_id ? "agent" : "user",
                t.chat_reply_agent_sync_id,
                agentMap,
              ),
              at: t.chat_reply_at ?? t.updatetime,
            },
          }
        : {}),
      messages: (t.comments ?? []).map((c) => toThreadMessage(c, agentMap)),
    };
  });

  const { events: timeline, lastUpstreamAt } = toTimelineEvents(
    resp.activities ?? [],
    resp.plain_comments ?? [],
    agentMap,
  );

  const repo = repoMap.get(resp.review.project_sync_id);
  let upstream: ReviewDetail["upstream"];
  if (resp.review.host_kind === "server" && repo?.upstream_url) {
    const state = resp.review.upstream_state;
    upstream = {
      url: repo.upstream_url,
      ...(state === "ok" || state === "failed"
        ? {
            lastSync: {
              ok: state === "ok",
              at: lastUpstreamAt ?? resp.review.updatetime,
              ...parseUpstreamReason(resp.review.upstream_error),
            },
          }
        : {}),
    };
  }

  return {
    ...summary,
    // 交付说明没有自己的附件：本轮附件是交付物里各自的一项，不再挂到说明下面重复一遍。
    description: currentRound?.note ?? "",
    ...(checklist.length > 0 ? { checklist } : {}),
    rounds,
    threads,
    timeline,
    ...(upstream ? { upstream } : {}),
  };
}

// ─── 文件与错误映射 ──────────────────────────────────────────────────────────

function mapFileStatus(
  status: string,
): "modified" | "added" | "deleted" | "renamed" {
  switch (status) {
    case "A":
      return "added";
    case "D":
      return "deleted";
    case "R":
      return "renamed";
    default:
      return "modified";
  }
}

function toReviewFileChange(f: {
  path: string;
  oldPath?: string;
  old_path?: string;
  status: string;
  added?: number;
  deleted?: number;
  binary?: boolean;
  oldSize?: number | bigint;
  old_size?: number;
  newSize?: number | bigint;
  new_size?: number;
}): ReviewFileChange {
  const oldPath = f.oldPath || f.old_path;
  const oldSize = f.oldSize !== undefined ? Number(f.oldSize) : f.old_size;
  const newSize = f.newSize !== undefined ? Number(f.newSize) : f.new_size;
  return {
    path: f.path,
    ...(oldPath ? { oldPath } : {}),
    status: mapFileStatus(f.status),
    ...(f.added !== undefined ? { added: f.added } : {}),
    ...(f.deleted !== undefined ? { deleted: f.deleted } : {}),
    ...(f.binary ? { binary: true } : {}),
    ...(oldSize !== undefined ? { oldSize } : {}),
    ...(newSize !== undefined ? { newSize } : {}),
  };
}

function classifyRelayHostFailure(err: unknown): HostUnavailableReason {
  if (err instanceof RelayError) {
    if (
      err.code === ErrCodeMethodNotFound ||
      err.code === ErrCodeProtocolVersion ||
      err.code === ErrCodeSyncVersionMismatch
    ) {
      return "outdated";
    }
    if (err.code === -1) return "offline";
  }
  return "offline";
}

function classifyGitErrorCode(code: string): HostUnavailableReason {
  if (
    code === "not_a_repo" ||
    code === "ref_not_found" ||
    code === "no_remote_base"
  ) {
    return "missing";
  }
  return "offline";
}

/** 经中继调机器宿主失败时的合并拒绝：对方版本过旧写明要升级，其余按宿主不可用。 */
function relayMergeFailure(err: unknown): MergeResult {
  return {
    ok: false,
    reason:
      classifyRelayHostFailure(err) === "outdated"
        ? "hostOutdated"
        : "hostUnavailable",
    detail: err instanceof Error ? err.message : undefined,
  };
}

function mapMergeRefusal(code: string): MergeRefusal | null {
  switch (code) {
    case "conflict":
      return "conflict";
    case "base_checked_out":
      return "baseCheckedOut";
    case "source_moved":
      return "sourceMoved";
    case "host_unavailable":
      return "hostUnavailable";
    case "push_rejected":
      return "pushRejected";
    case "auth_failed":
      return "authFailed";
    case "network":
      return "network";
    case "not_approved":
      return "notApproved";
    default:
      return null;
  }
}

function decodeBase64Utf8(b64: string): string {
  if (!b64) return "";
  const bin = atob(b64);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  return new TextDecoder().decode(bytes);
}

function decodeBytesUtf8(raw: Uint8Array | undefined): string {
  if (!raw || raw.byteLength === 0) return "";
  return new TextDecoder().decode(raw);
}

function mapManifestStatus(change: string): DeliverableAttachment["status"] {
  switch (change) {
    case "added":
      return "added";
    case "modified":
      return "modified";
    case "removed":
    case "deleted":
      return "deleted";
    default:
      return "unchanged";
  }
}

function toThreadCreatePayload(
  t: {
    anchor: ThreadAnchor;
    body: string;
    attachments?: Attachment[];
    round?: number;
    snippet?: string;
  },
  shaById: ReadonlyMap<string, string>,
): Record<string, unknown> {
  const resolveSha = (id: string) => shaById.get(id) ?? id;
  const base: Record<string, unknown> = {
    body: t.body,
    ...(t.round ? { round: t.round } : {}),
    ...(t.snippet ? { snippet: t.snippet } : {}),
    ...(t.attachments?.length
      ? { attachments: t.attachments.map(toAttachmentInput) }
      : {}),
  };
  switch (t.anchor.kind) {
    case "codeLine":
      return {
        ...base,
        anchor: "code",
        path: t.anchor.path,
        side: t.anchor.side === "original" ? "base" : "source",
        start_line: t.anchor.startLine,
        end_line: t.anchor.endLine,
      };
    case "attachmentLine":
      if (t.anchor.attachmentId === NOTE_KEY) {
        return {
          ...base,
          anchor: "note_line",
          side: t.anchor.side === "original" ? "base" : "source",
          start_line: t.anchor.startLine,
          end_line: t.anchor.endLine,
        };
      }
      return {
        ...base,
        anchor: "file_line",
        path: t.anchor.name,
        attachment_sha256: resolveSha(t.anchor.attachmentId),
        side: t.anchor.side === "original" ? "base" : "source",
        start_line: t.anchor.startLine,
        end_line: t.anchor.endLine,
      };
    case "imagePin":
      return {
        ...base,
        anchor: "image",
        path: t.anchor.name,
        attachment_sha256: resolveSha(t.anchor.attachmentId),
        x: t.anchor.x,
        y: t.anchor.y,
      };
    case "attachmentFile":
      return {
        ...base,
        anchor: "file",
        path: t.anchor.name,
        attachment_sha256: resolveSha(t.anchor.attachmentId),
      };
    case "checklistItem":
      return {
        ...base,
        anchor: "checklist",
        item_id: t.anchor.itemId,
      };
  }
}

function serializeLiveMap(map: LiveSessionsMap): string {
  const keys = Object.keys(map).sort();
  return JSON.stringify(
    keys.map((k) => {
      const s: LiveSessionState = map[k];
      return [
        k,
        s.state,
        s.since,
        s.step ?? "",
        s.ask ?? "",
        s.sessionId ?? "",
        s.queuedIds,
      ];
    }),
  );
}

const reviewComments = (resp: ReviewDetailResponseDTO): ReviewCommentDTO[] => [
  ...(resp.plain_comments ?? []),
  ...(resp.threads ?? []).flatMap((t) => t.comments ?? []),
];

// ─── 适配器工厂 ─────────────────────────────────────────────────────────────

export function createWebReviewPorts(): ReviewPorts {
  const listeners = new Set<() => void>();
  let channelOff: (() => void) | null = null;
  // 上次读到的审阅数据修订号：同步信号也会由无关数据触发，只有它变了才刷新。
  let lastRevision: string | null = null;

  // 并发共享同一条在飞 GET /v1/reviews/:id，落定后立即移除（绝不复用陈旧快照）。
  const inFlightDetail = new Map<string, Promise<ReviewDetailResponseDTO>>();
  // 仅给 fileAt 保留上一次详情里的宿主定位字段，避免每次按需读文件都重拉整份审阅。
  const lastHostByReview = new Map<
    string,
    {
      projectSyncId: string;
      hostKind: string;
      hostFp: string;
      hostPath: string;
    }
  >();
  // 缓存成功加载的 diff（按提交范围索引），避免仅评论变化时重拉同一段 git diff。
  const filesCache = new Map<string, FilesResult>();

  // subscribeLive 订阅集合（按 MirrorChanged + DevicePresence + 队列变化刷新；
  // 未镜像到账号的桌面端会话在活动态下补轻轮询，以感知 running → waiting → idle 变化）。
  interface LiveSub {
    conversations: string[];
    cb: () => void;
    lastProjection: string | null;
  }
  const liveSubs = new Set<LiveSub>();
  let liveChannelOff: (() => void) | null = null;
  let liveQueueUnsub: (() => void) | null = null;
  let liveRelayPollTimer: ReturnType<typeof setInterval> | null = null;
  const RELAY_ACTIVE_POLL_MS = 3000;

  /** 见过的审阅元数据与关联会话设备指纹，用于未镜像会话的中继查态与旧审阅投递回退。 */
  const lastReviewMeta = new Map<string, ReviewItemDTO>();
  const conversationDevices = new Map<string, string>();
  function rememberReviewMeta(item: ReviewItemDTO): void {
    lastReviewMeta.set(item.sync_id, item);
    collectReviewConversationDevices(item, conversationDevices);
  }

  /** 评论上写着编号的那几条可能还排着，不论是谁、在哪个界面排进去的。 */
  function expectReviewDeliveries(resp: ReviewDetailResponseDTO): void {
    for (const c of reviewComments(resp)) {
      const conv = c.delivered_conversation;
      if (conv && c.delivered_queue_id) {
        expectReviewDelivery(
          conv,
          c.delivered_queue_id,
          conversationDevices.get(conv),
        );
      }
    }
  }

  function notifyListeners(): void {
    // 通知监听者前先清掉在飞 GET，避免写后刷新复用写前发起的旧请求。
    inFlightDetail.clear();
    for (const cb of [...listeners]) cb();
  }

  /** 本端写完：监听者随后读到哪个修订号，就以哪个为准。 */
  function emit(): void {
    lastRevision = null;
    notifyListeners();
  }

  async function checkReviewChangesAndEmit(): Promise<void> {
    try {
      const list = await reviewListRoster.get();
      if (lastRevision !== null && list.revision === lastRevision) return;
      lastRevision = list.revision;
      notifyListeners();
    } catch {
      // 忽略单次探测失败，兜底轮询会再试。
    }
  }

  function ensureSubscription(): void {
    channelOff ??= subscribeAccountChannel([AccountChannelSyncVersion], () => {
      void checkReviewChangesAndEmit();
    });
  }

  function releaseSubscription(): void {
    if (listeners.size > 0) return;
    channelOff?.();
    channelOff = null;
  }

  function notifyLiveSubsFromMap(
    subs: Iterable<LiveSub>,
    map: LiveSessionsMap,
  ): void {
    for (const sub of subs) {
      if (!liveSubs.has(sub) || sub.conversations.length === 0) continue;
      const slice: LiveSessionsMap = {};
      for (const c of sub.conversations) {
        if (map[c]) slice[c] = map[c];
      }
      const next = serializeLiveMap(slice);
      if (sub.lastProjection !== null && next === sub.lastProjection) {
        continue;
      }
      const changed = sub.lastProjection !== null;
      sub.lastProjection = next;
      if (changed && liveSubs.has(sub)) sub.cb();
    }
  }

  function syncRelayActivePoll(): void {
    let needPoll = false;
    for (const sub of liveSubs) {
      if (sub.conversations.some((c) => isRelayActiveConversation(c))) {
        needPoll = true;
        break;
      }
    }
    if (needPoll && liveRelayPollTimer === null) {
      liveRelayPollTimer = setInterval(() => {
        void refreshAllLiveSubs();
      }, RELAY_ACTIVE_POLL_MS);
    } else if (!needPoll && liveRelayPollTimer !== null) {
      clearInterval(liveRelayPollTimer);
      liveRelayPollTimer = null;
    }
  }

  async function refreshAllLiveSubs(onlyConvId?: string): Promise<void> {
    const targets = [...liveSubs].filter(
      (s) =>
        s.conversations.length > 0 &&
        (!onlyConvId || s.conversations.includes(onlyConvId)),
    );
    if (targets.length === 0) return;
    const union = new Set<string>();
    for (const sub of targets) {
      for (const c of sub.conversations) union.add(c);
    }
    try {
      const map = await fetchLiveSessionsMap(
        Array.from(union),
        conversationDevices,
      );
      notifyLiveSubsFromMap(targets, map);
      syncRelayActivePoll();
    } catch {
      // 忽略单次探测失败。
    }
  }

  function ensureLiveSubscription(): void {
    liveChannelOff ??= subscribeAccountChannel(
      [AccountChannelMirrorChanged, AccountChannelDevicePresence],
      () => {
        void refreshAllLiveSubs();
      },
    );
    liveQueueUnsub ??= subscribeReviewQueue((convId) => {
      void refreshAllLiveSubs(convId);
    });
  }

  function releaseLiveSubscription(): void {
    if (liveSubs.size > 0) {
      syncRelayActivePoll();
      return;
    }
    liveChannelOff?.();
    liveChannelOff = null;
    liveQueueUnsub?.();
    liveQueueUnsub = null;
    if (liveRelayPollTimer !== null) {
      clearInterval(liveRelayPollTimer);
      liveRelayPollTimer = null;
    }
  }

  /** 见过的附件短 id → 完整哈希。共享组件按锚点里的短 id 取旧版本，服务端只认完整哈希。 */
  const knownSha = new Map<string, string>();
  function withFullSha(a: Attachment): Attachment {
    const sha = knownSha.get(a.sha256 || a.id);
    return sha ? { ...a, sha256: sha } : a;
  }

  function loadDetailShared(id: string): Promise<ReviewDetailResponseDTO> {
    const existing = inFlightDetail.get(id);
    if (existing) return existing;
    const req = fetchReviewDetail(id)
      .then((resp) => {
        rememberReviewMeta(resp.review);
        expectReviewDeliveries(resp);
        lastHostByReview.set(id, {
          projectSyncId: resp.review.project_sync_id,
          hostKind: resp.review.host_kind ?? "",
          hostFp: resp.review.host_device_fingerprint ?? "",
          hostPath: resp.review.host_path ?? "",
        });
        for (const [k, v] of buildAttachmentLookups(resp.rounds).shaById) {
          knownSha.set(k, v);
        }
        return resp;
      })
      .finally(() => {
        if (inFlightDetail.get(id) === req) {
          inFlightDetail.delete(id);
        }
      });
    inFlightDetail.set(id, req);
    return req;
  }

  async function loadLookups(): Promise<{
    projects: ProjectNode[];
    projectMap: Map<string, ReviewProject>;
    agents: ReviewAgent[];
    agentMap: Map<string, ReviewAgent>;
    devices: DeviceItem[];
    deviceMap: Map<string, DeviceItem>;
    issues: IssueItem[];
    issueMap: Map<string, IssueItem>;
    repos: GitRepoItem[];
    repoMap: Map<string, GitRepoItem>;
  }> {
    const [projects, rawAgents, devices, board, repos] = await Promise.all([
      fetchProjects().catch(() => [] as ProjectNode[]),
      fetchAgents().catch(() => [] as NewConvAgent[]),
      fetchDevices().catch(() => [] as DeviceItem[]),
      fetchBoard("").catch(() => ({ issues: [] as IssueItem[] })),
      fetchGitRepos().catch(() => [] as GitRepoItem[]),
    ]);

    const ordered = orderProjectTree(
      projects.map((p) => ({
        sync_id: p.syncId,
        name: p.name,
        color: p.color,
        icon: p.icon,
        parent_sync_id: p.parentSyncId,
        sort_order: p.sortOrder,
      })),
    );
    const projectMap = new Map<string, ReviewProject>();
    for (const row of ordered) {
      projectMap.set(row.project.sync_id, {
        id: row.project.sync_id,
        name: row.project.name,
        color: row.project.color ?? "",
        icon: row.project.icon ?? "",
        depth: row.depth,
        ...(row.project.parent_sync_id
          ? { parentId: row.project.parent_sync_id }
          : {}),
      });
    }

    const agents = rawAgents.map(toReviewAgent);
    const agentMap = new Map<string, ReviewAgent>();
    for (const a of agents) agentMap.set(a.id, a);

    const deviceMap = new Map<string, DeviceItem>();
    for (const d of devices) deviceMap.set(d.fingerprint, d);

    const issues = board.issues ?? [];
    const issueMap = new Map<string, IssueItem>();
    for (const iss of issues) issueMap.set(iss.sync_id, iss);

    const repoMap = new Map<string, GitRepoItem>();
    for (const r of repos) repoMap.set(r.project_sync_id, r);

    return {
      projects,
      projectMap,
      agents,
      agentMap,
      devices,
      deviceMap,
      issues,
      issueMap,
      repos,
      repoMap,
    };
  }

  /**
   * 投递写操作返回的 deliveries[]。
   * - 页面刷新后不重发（sessionStorage + 内存去重）；
   * - 已有会话：先 runtimeRun，正忙时回落 runtimeSteer 排队并追踪队列句柄；
   * - 单收件人评论排队时才 PATCH 记录 delivered_conversation + delivered_queue_id；
   * - 新会话：走 dispatchNewConversation 并 PATCH 关联到审阅；
   * - 失败时不静默重试，原样上报 failed 并保留审阅变更。
   */
  async function deliverAll(
    reviewId: string,
    syncId: string,
    version: number,
    deliveries: ReviewDeliveryDTO[] | undefined,
  ): Promise<DeliveryResult | undefined> {
    if (!deliveries || deliveries.length === 0) return undefined;

    const sentKeys = loadSentDeliveryKeys();
    const commentRecipientCount = new Map<string, number>();
    for (const d of deliveries) {
      if (d.comment_id) {
        commentRecipientCount.set(
          d.comment_id,
          (commentRecipientCount.get(d.comment_id) ?? 0) + 1,
        );
      }
    }

    let anyFailed = false;
    let anyQueued = false;
    let firstError: string | undefined;

    for (let i = 0; i < deliveries.length; i++) {
      const d = deliveries[i];
      const key = deliveryIdempotencyKey(syncId, version, i, d);
      if (sentKeys.has(key)) continue;
      recordSentDeliveryKey(key);

      try {
        if (d.conversation) {
          let targetFp = d.device_fingerprint?.trim() || undefined;
          // 早期机器宿主审阅未写 origin_device_fingerprint 时，投递与「来自」链接采用同一套回退解析。
          if (!targetFp) {
            const reviewMeta =
              lastReviewMeta.get(reviewId) ??
              (await loadDetailShared(reviewId)
                .then((r) => r.review)
                .catch(() => undefined));
            if (reviewMeta) {
              targetFp = findConversationDeviceFingerprint(
                reviewMeta,
                d.conversation,
              );
            }
          }
          const convId = d.conversation;
          if (targetFp) {
            conversationDevices.set(convId, targetFp);
          }
          const watchedInLive = [...liveSubs].some((s) =>
            s.conversations.includes(convId),
          );
          let armedWatch = false;
          if (watchedInLive && targetFp) {
            await prepareRelayStepWatch(targetFp, convId);
            armedWatch = true;
          }
          let outcome: { state: "sent" | "queued"; queuedId?: string };
          try {
            outcome = await deliverToConversation(convId, d.text, targetFp);
          } catch (deliverErr) {
            if (armedWatch && !isRelayActiveConversation(convId)) {
              unwatchRelayStep(convId);
            }
            throw deliverErr;
          }
          if (outcome.state === "sent") {
            // 未镜像的桌面端会话从 idle 重新跑起来时没有账号信号：立即刷新相关订阅并恢复轻轮询。
            void refreshAllLiveSubs(convId);
          }
          if (outcome.state === "queued") {
            anyQueued = true;
            // 仅当该评论恰好投递给 1 个会话且处于排队中时才记录队列句柄，
            // 多个收件人不记录（撤回无法保证同时撤掉每一份副本）。
            if (
              d.comment_id &&
              outcome.queuedId &&
              commentRecipientCount.get(d.comment_id) === 1
            ) {
              await updateReviewComment(reviewId, d.comment_id, {
                delivered_conversation: d.conversation,
                delivered_queue_id: outcome.queuedId,
              });
            }
          }
        } else if (d.agent_sync_id) {
          const plan = await fetchDispatchPlan({
            agentSyncId: d.agent_sync_id,
            projectSyncId: d.project_sync_id || undefined,
          });
          if (!plan.chosen) {
            throw new Error(i18n.t("reviews.delivery.noAvailableDevice"));
          }
          const ticket = await ensureRelayTicket();
          const dispatched = await dispatchNewConversation({
            plan,
            message: d.text,
            sourceClient: ticket,
          });
          if (dispatched.conversationId && dispatched.deviceFingerprint) {
            conversationDevices.set(
              dispatched.conversationId,
              dispatched.deviceFingerprint,
            );
          }
          const role = d.role === "reviewer" ? "reviewer" : "origin";
          await patchReview(reviewId, {
            role,
            agent_sync_id: d.agent_sync_id,
            conversation: dispatched.conversationId,
            device_fingerprint: dispatched.deviceFingerprint,
            ...(role === "origin" ? { origin_title: dispatched.title } : {}),
          });
        }
      } catch (err) {
        anyFailed = true;
        if (!firstError) {
          firstError = err instanceof Error ? err.message : String(err);
        }
      }
    }

    if (anyFailed) return { state: "failed", error: firstError };
    if (anyQueued) return { state: "queued" };
    return { state: "sent" };
  }

  function findConversationDeviceFingerprint(
    review: {
      origin_conversation?: string;
      origin_device_fingerprint?: string;
      host_kind?: string;
      host_device_fingerprint?: string;
      reviewers?: Array<{
        conversation?: string;
        device_fingerprint?: string;
      }>;
    },
    conversationId: string,
  ): string | undefined {
    if (review.origin_conversation === conversationId) {
      const fp = resolveOriginDeviceFingerprint(review);
      if (fp) return fp;
    }
    const reviewer = (review.reviewers ?? []).find(
      (r) => r.conversation === conversationId && r.device_fingerprint,
    );
    return reviewer?.device_fingerprint || undefined;
  }

  async function deliverToConversation(
    conversationId: string,
    text: string,
    deviceFingerprint?: string,
  ): Promise<{ state: "sent" | "queued"; queuedId?: string }> {
    let ticket: { peerFingerprint?: string } | null = null;
    try {
      ticket = (await ensureRelayTicket()) ?? null;
    } catch {
      ticket = null;
    }
    // 有承载机器指纹时走 machineTarget（未保存的桌面会话在服务端无索引，只能按机器寻址），
    // 缺指纹时回落 conversationTarget（已保存 / 镜像会话）。
    const fp = deviceFingerprint?.trim();
    const relayTarget = fp
      ? machineTarget(fp)
      : conversationTarget(conversationId);
    return withRelayClient(relayTarget, async (client) => {
      try {
        await client.request(rpcMethods.runtimeRun, {
          conversationId,
          userText: text,
          ...(ticket?.peerFingerprint
            ? { sourceDevice: ticket.peerFingerprint }
            : {}),
          sourceDeviceName: browserDisplayName(),
        });
        return { state: "sent" as const };
      } catch (err) {
        // 对端正忙（runtimeRun 拒绝）时回落 runtimeSteer 排入队列：agentred 明说
        // 「会话运行中」（-32016）；桌面对端的 ChatSendInFlight 落成 -32603。
        const busy =
          err instanceof RelayError &&
          (err.code === ErrCodeSessionRunning || err.code === ErrCodeInternal);
        if (!busy) throw err;
        const localId = randomId();
        const steer = await client.request(rpcMethods.runtimeSteer, {
          conversationId,
          queuedId: localId,
          text,
          sourceDeviceName: browserDisplayName(),
        });
        const qid = steer.queuedId || localId;
        trackReviewDelivery(conversationId, qid, {
          deviceFingerprint,
          queueRevision: Number(steer.queueRevision),
        });
        return {
          state: "queued" as const,
          queuedId: qid,
        };
      }
    });
  }

  function resolveDiffRefs(
    resp: ReviewDetailResponseDTO,
    range: DiffRange,
  ): { base: string; head: string; direct: boolean } | null {
    const rev = resp.review;
    const rounds = resp.rounds ?? [];
    if (range.kind === "round") {
      const target = rounds.find((r) => r.round === range.n);
      if (!target?.head_sha) return null;
      return {
        base: target.base_sha || rev.base_branch || "",
        head: target.head_sha,
        direct: false,
      };
    }
    if (range.kind === "incremental" && rounds.length >= 2) {
      const cur = rounds[rounds.length - 1];
      const prev = rounds[rounds.length - 2];
      if (prev?.head_sha && cur?.head_sha) {
        return { base: prev.head_sha, head: cur.head_sha, direct: true };
      }
    }
    const latest = rounds[rounds.length - 1];
    const head = rev.head_sha || latest?.head_sha || rev.source_branch || "";
    // 全部改动优先用最新轮次记录的 base_sha（已合并审阅仍能看到 diff），缺失时才回落基线分支名。
    const base = latest?.base_sha || rev.base_branch || "";
    if (!base || !head) return null;
    return { base, head, direct: false };
  }

  async function pickProjectGitHost(projectId: string): Promise<
    | { kind: "server" }
    | {
        kind: "machine";
        fingerprint: string;
        path: string;
        host: ReviewHost;
      }
    | { kind: "unavailable"; reason: HostUnavailableReason; host?: ReviewHost }
  > {
    const repos = await fetchGitRepos().catch(() => [] as GitRepoItem[]);
    const repo = repos.find(
      (r) => r.project_sync_id === projectId && r.enabled,
    );
    if (repo) return { kind: "server" };

    const machines = await fetchProjectMachines(projectId).catch(() => []);
    const configured = machines.filter((m) => m.configured && m.path);
    if (configured.length === 0) {
      return { kind: "unavailable", reason: "missing" };
    }
    const chosen =
      configured.find((m) => m.isDefault && m.online) ??
      configured.find((m) => m.online) ??
      configured.find((m) => m.isDefault) ??
      configured[0];

    const host: ReviewHost = {
      kind: chosen.kind === "agentred" ? "agentred" : "local",
      deviceName: chosen.deviceName,
      online: chosen.online,
    };
    if (!chosen.online) {
      return { kind: "unavailable", reason: "offline", host };
    }
    return {
      kind: "machine",
      fingerprint: chosen.fingerprint,
      path: chosen.path,
      host,
    };
  }

  async function readHostHeadsAndCommits(
    projectId: string,
    hostKind: "server" | "machine",
    hostFp: string,
    hostPath: string,
    baseBranch: string,
    sourceBranch: string,
  ): Promise<{
    head_sha: string;
    base_sha: string;
    commits: { sha: string; subject: string }[];
  }> {
    if (hostKind === "server") {
      const [headsRes, rangeRes] = await Promise.all([
        fetchHostedGitHeads(projectId),
        fetchHostedGitRange(projectId, baseBranch, sourceBranch, false),
      ]);
      const baseHead =
        headsRes.heads.find((h) => h.name === baseBranch)?.sha ||
        rangeRes.base_sha;
      const sourceHead =
        headsRes.heads.find((h) => h.name === sourceBranch)?.sha ||
        rangeRes.head;
      return {
        head_sha: sourceHead,
        base_sha: baseHead,
        commits: (rangeRes.commits ?? []).map((c) => ({
          sha: c.sha,
          subject: c.subject,
        })),
      };
    }

    return withRelayClient(machineTarget(hostFp), async (client) => {
      const [headsRes, rangeRes] = await Promise.all([
        client.request(rpcMethods.workspaceFsGitHeads, { root: hostPath }),
        client.request(rpcMethods.workspaceFsGitRange, {
          root: hostPath,
          base: baseBranch,
          head: sourceBranch,
          direct: false,
        }),
      ]);
      if (headsRes.errorCode) {
        throw new Error(headsRes.detail || headsRes.errorCode);
      }
      if (rangeRes.errorCode) {
        throw new Error(rangeRes.detail || rangeRes.errorCode);
      }
      const heads = headsRes.heads ?? [];
      // 轮次的 base_sha 必须是基线分支当前提交，而非 merge-base 分叉点。
      const baseHead =
        heads.find((h) => h.name === baseBranch)?.sha || rangeRes.baseSha || "";
      const sourceHead =
        heads.find((h) => h.name === sourceBranch)?.sha || rangeRes.head || "";
      return {
        head_sha: sourceHead,
        base_sha: baseHead,
        commits: (rangeRes.commits ?? []).map((c) => ({
          sha: c.sha,
          subject: c.subject,
        })),
      };
    });
  }

  async function readLiveSourceHead(
    projectId: string,
    hostKind: "server" | "machine",
    hostFp: string,
    hostPath: string,
    sourceBranch: string,
  ): Promise<string> {
    if (hostKind === "server") {
      const headsRes = await fetchHostedGitHeads(projectId);
      return headsRes.heads.find((h) => h.name === sourceBranch)?.sha ?? "";
    }
    return withRelayClient(machineTarget(hostFp), async (client) => {
      const headsRes = await client.request(rpcMethods.workspaceFsGitHeads, {
        root: hostPath,
      });
      if (headsRes.errorCode) {
        throw new Error(headsRes.detail || headsRes.errorCode);
      }
      return (
        (headsRes.heads ?? []).find((h) => h.name === sourceBranch)?.sha ?? ""
      );
    });
  }

  async function readMergeCommits(
    projectId: string,
    hostKind: "server" | "machine",
    hostFp: string,
    hostPath: string,
    baseBranch: string,
    headSha: string,
  ): Promise<{ sha: string; subject: string }[]> {
    if (hostKind === "server") {
      const rangeRes = await fetchHostedGitRange(
        projectId,
        baseBranch,
        headSha,
        false,
      );
      return (rangeRes.commits ?? []).map((c) => ({
        sha: c.sha,
        subject: c.subject,
      }));
    }
    return withRelayClient(machineTarget(hostFp), async (client) => {
      const rangeRes = await client.request(rpcMethods.workspaceFsGitRange, {
        root: hostPath,
        base: baseBranch,
        head: headSha,
        direct: false,
      });
      if (rangeRes.errorCode) {
        throw new Error(rangeRes.detail || rangeRes.errorCode);
      }
      return (rangeRes.commits ?? []).map((c) => ({
        sha: c.sha,
        subject: c.subject,
      }));
    });
  }

  async function recordMergedWithOneRetry(
    id: string,
    body: { head_sha: string; method: MergeMethod; merged_sha: string },
  ) {
    try {
      return await markReviewMerged(id, body);
    } catch {
      try {
        return await markReviewMerged(id, body);
      } catch (retryErr) {
        throw new Error(i18n.t("reviews.merge.recordFailed"), {
          cause: retryErr,
        });
      }
    }
  }

  async function checkIncrementalBaseUpdated(
    resp: ReviewDetailResponseDTO,
    hostKind: "server" | "machine",
    fp: string,
    root: string,
  ): Promise<boolean> {
    const rounds = resp.rounds ?? [];
    if (rounds.length < 2) return false;
    const prev = rounds[rounds.length - 2];
    const cur = rounds[rounds.length - 1];
    if (!prev?.base_sha || !prev.head_sha || !cur?.base_sha || !cur.head_sha) {
      return false;
    }
    try {
      if (hostKind === "server") {
        const [prevRng, curRng] = await Promise.all([
          fetchHostedGitRange(
            resp.review.project_sync_id,
            prev.base_sha,
            prev.head_sha,
            false,
          ),
          fetchHostedGitRange(
            resp.review.project_sync_id,
            cur.base_sha,
            cur.head_sha,
            false,
          ),
        ]);
        return Boolean(
          prevRng.merge_base &&
          curRng.merge_base &&
          prevRng.merge_base !== curRng.merge_base,
        );
      }
      return await withRelayClient(machineTarget(fp), async (client) => {
        const [prevRng, curRng] = await Promise.all([
          client.request(rpcMethods.workspaceFsGitRange, {
            root,
            base: prev.base_sha!,
            head: prev.head_sha!,
            direct: false,
          }),
          client.request(rpcMethods.workspaceFsGitRange, {
            root,
            base: cur.base_sha!,
            head: cur.head_sha!,
            direct: false,
          }),
        ]);
        if (prevRng.errorCode || curRng.errorCode) return false;
        return Boolean(
          prevRng.mergeBase &&
          curRng.mergeBase &&
          prevRng.mergeBase !== curRng.mergeBase,
        );
      });
    } catch {
      // 额外分叉点探测失败不能拖垮主 diff。
      return false;
    }
  }

  return {
    async list(): Promise<ReviewSummary[]> {
      const [res, lookups] = await Promise.all([
        reviewListRoster.get(),
        loadLookups(),
      ]);
      // 只记第一次读到的：晚开的那一处先读到了新数据时，别处手上还是旧的，抬高这一格
      // 会让随后的信号被当成「没变」，它们就一直停在旧的上面。
      lastRevision ??= res.revision;
      for (const item of res.items) rememberReviewMeta(item);
      return res.items.map((item) =>
        toReviewSummary(
          item,
          lookups.projectMap,
          lookups.agentMap,
          lookups.deviceMap,
          lookups.issueMap,
        ),
      );
    },

    async get(id: string): Promise<ReviewDetail> {
      const [resp, lookups] = await Promise.all([
        loadDetailShared(id),
        loadLookups(),
      ]);
      return toReviewDetail(
        resp,
        lookups.projectMap,
        lookups.agentMap,
        lookups.deviceMap,
        lookups.issueMap,
        lookups.repoMap,
      );
    },

    async files(id: string, range: DiffRange): Promise<FilesResult> {
      const [resp, devices] = await Promise.all([
        loadDetailShared(id),
        fetchDevices().catch(() => [] as DeviceItem[]),
      ]);
      const deviceMap = new Map(devices.map((d) => [d.fingerprint, d]));
      const host = toReviewHost(resp.review, deviceMap) ?? {
        kind: "server",
        online: false,
      };
      const refs = resolveDiffRefs(resp, range);
      if (!refs) {
        return { ok: true, files: [] };
      }

      const rangeKey = range.kind === "round" ? `r:${range.n}` : range.kind;
      const cacheKey = `${id}:${rangeKey}:${refs.base}:${refs.head}`;
      const cached = filesCache.get(cacheKey);
      if (cached) return cached;

      if (resp.review.host_kind === "server") {
        try {
          const res = await fetchHostedGitRange(
            resp.review.project_sync_id,
            refs.base,
            refs.head,
            refs.direct,
          );
          const baseUpdated =
            range.kind === "incremental"
              ? await checkIncrementalBaseUpdated(resp, "server", "", "")
              : undefined;
          const result: FilesResult = {
            ok: true,
            files: (res.files ?? []).map((f: GitFileChangeItem) =>
              toReviewFileChange(f),
            ),
            baseCommit: res.merge_base || refs.base,
            headCommit: res.head || refs.head,
            ...(baseUpdated !== undefined ? { baseUpdated } : {}),
            truncated: res.truncated,
          };
          filesCache.set(cacheKey, result);
          return result;
        } catch (err) {
          const gitErr = extractGitErrorData(err);
          if (gitErr) {
            return {
              ok: false,
              reason: classifyGitErrorCode(gitErr.code),
              host,
              detail: gitErr.detail,
            };
          }
          return {
            ok: false,
            reason: "hosting",
            host,
            detail: err instanceof Error ? err.message : undefined,
          };
        }
      }

      const fp = resp.review.host_device_fingerprint ?? "";
      const root = resp.review.host_path ?? "";
      if (!fp || !root) {
        return { ok: false, reason: "missing", host };
      }
      if (!host.online) {
        return { ok: false, reason: "offline", host };
      }

      try {
        const res = await withRelayClient(machineTarget(fp), (client) =>
          client.request(rpcMethods.workspaceFsGitRange, {
            root,
            base: refs.base,
            head: refs.head,
            direct: refs.direct,
          }),
        );
        if (res.errorCode) {
          return {
            ok: false,
            reason: classifyGitErrorCode(res.errorCode),
            host,
            detail: res.detail,
          };
        }
        const baseUpdated =
          range.kind === "incremental"
            ? await checkIncrementalBaseUpdated(resp, "machine", fp, root)
            : undefined;
        const result: FilesResult = {
          ok: true,
          files: (res.files ?? []).map(toReviewFileChange),
          baseCommit: res.mergeBase || refs.base,
          headCommit: res.head || refs.head,
          ...(baseUpdated !== undefined ? { baseUpdated } : {}),
          truncated: res.truncated === true,
        };
        filesCache.set(cacheKey, result);
        return result;
      } catch (err) {
        return {
          ok: false,
          reason: classifyRelayHostFailure(err),
          host,
          detail: err instanceof Error ? err.message : undefined,
        };
      }
    },

    async fileAt(
      id: string,
      commit: string,
      path: string,
    ): Promise<FileAtResult> {
      let hostInfo = lastHostByReview.get(id);
      if (!hostInfo) {
        const resp = await loadDetailShared(id);
        hostInfo = {
          projectSyncId: resp.review.project_sync_id,
          hostKind: resp.review.host_kind ?? "",
          hostFp: resp.review.host_device_fingerprint ?? "",
          hostPath: resp.review.host_path ?? "",
        };
      }
      if (hostInfo.hostKind === "server") {
        const res = await fetchHostedGitFile(
          hostInfo.projectSyncId,
          commit,
          path,
        );
        return {
          content: res.exists ? decodeBase64Utf8(res.content) : "",
          exists: res.exists,
          ...(res.too_large ? { tooLarge: true } : {}),
        };
      }
      const res = await withRelayClient(
        machineTarget(hostInfo.hostFp),
        (client) =>
          client.request(rpcMethods.workspaceFsGitFileAt, {
            root: hostInfo.hostPath,
            commit,
            path,
          }),
      );
      if (res.errorCode) {
        throw new Error(res.detail || res.errorCode);
      }
      return {
        content: res.exists ? decodeBytesUtf8(res.content) : "",
        exists: res.exists === true,
        ...(res.tooLarge ? { tooLarge: true } : {}),
      };
    },

    async deliverables(
      id: string,
      range: DiffRange,
    ): Promise<DeliverablesResult> {
      const resp = await loadDetailShared(id);
      const { attByName } = buildAttachmentLookups(resp.rounds);
      const rounds = resp.rounds ?? [];
      const targetRound =
        range.kind === "round"
          ? rounds.find((r) => r.round === range.n)
          : rounds[rounds.length - 1];
      const prevRound =
        range.kind === "incremental" && rounds.length >= 2
          ? rounds[rounds.length - 2]
          : undefined;

      const diffs = targetRound?.manifest_diff ?? [];
      const mappedEntries = diffs.map((m) => ({
        raw: m,
        status: mapManifestStatus(m.change),
      }));
      // 增量视图过滤未变更附件（与桌面端一致）。
      const visible =
        range.kind === "incremental"
          ? mappedEntries.filter((e) => e.status !== "unchanged")
          : mappedEntries;

      const items: DeliverableAttachment[] = await Promise.all(
        visible.map(async ({ raw: m, status }) => {
          const att = toAttachment(m.attachment);
          const prevAtt = m.prev ? toAttachment(m.prev) : undefined;
          const kind = classifyDeliverableKind(att);
          let modified: string | undefined;
          let original: string | undefined;
          if (
            (kind === "markdown" || kind === "text") &&
            m.attachment.uploaded &&
            status !== "deleted" &&
            att.size <= MAX_LINE_COMMENTABLE_BYTES
          ) {
            modified = await readReviewAttachmentText(att).catch(
              () => undefined,
            );
          }
          if (
            (kind === "markdown" || kind === "text") &&
            prevAtt &&
            m.prev?.uploaded &&
            prevAtt.size <= MAX_LINE_COMMENTABLE_BYTES
          ) {
            original = await readReviewAttachmentText(prevAtt).catch(
              () => undefined,
            );
          }
          return {
            id: att.id,
            sha256: att.sha256,
            name: att.name,
            kind,
            mime: att.mime,
            size: att.size,
            status,
            ...(modified !== undefined ? { modified } : {}),
            ...(original !== undefined ? { original } : {}),
            ...(att.url ? { url: att.url } : {}),
            ...(prevAtt ? { prevId: prevAtt.id } : {}),
            ...(prevAtt?.url ? { prevUrl: prevAtt.url } : {}),
            ...(att.width ? { width: att.width } : {}),
            ...(att.height ? { height: att.height } : {}),
            ...(att.unavailable ? { unavailable: att.unavailable } : {}),
          };
        }),
      );

      return {
        note: targetRound?.note ?? "",
        noteAttachments: [],
        ...(prevRound
          ? {
              noteChanged: (targetRound?.note ?? "") !== (prevRound.note ?? ""),
            }
          : {}),
        checklist: (resp.checklist ?? []).map((cv) =>
          toChecklistItem(cv, attByName),
        ),
        items,
      };
    },

    async addThread(id, t): Promise<void> {
      const resp = await loadDetailShared(id);
      const { shaById } = buildAttachmentLookups(resp.rounds);
      await createReviewThread(id, toThreadCreatePayload(t, shaById));
      emit();
    },

    async updateDraft(id, threadId, body, attachments): Promise<void> {
      await updateReviewThread(id, threadId, {
        body,
        ...(attachments
          ? { attachments: attachments.map(toAttachmentInput) }
          : {}),
      });
      emit();
    },

    async deleteDraft(id, threadId): Promise<void> {
      await deleteReviewThread(id, threadId);
      emit();
    },

    async reply(
      id: string,
      threadId: string,
      input: ReplyThreadInput,
    ): Promise<void | ActionResult> {
      const res = await createReviewComment(id, {
        thread_sync_id: threadId,
        body: input.body,
        ...(input.attachments?.length
          ? { attachments: input.attachments.map(toAttachmentInput) }
          : {}),
        ...(input.toAgentIds?.length ? { to_agents: input.toAgentIds } : {}),
      });
      const delivery = await deliverAll(
        id,
        res.sync_id,
        res.version,
        res.deliveries,
      );
      emit();
      return delivery ? { delivery } : undefined;
    },

    commentPublishesDrafts: true,

    describeFailure(err: unknown, what: string) {
      const failure = describeFailure(err, { t: i18n.t.bind(i18n), what });
      return { message: failure.message, detail: failure.diagnostic };
    },

    // 没发出去的意见、回复与行评论：与对话卡片草稿同一处本机存储，登出时一起清掉。
    loadInputDraft: (key) => loadLocalDraft(`${INPUT_DRAFT_SCOPE}:${key}`),
    saveInputDraft: (key, values) =>
      saveLocalDraft(`${INPUT_DRAFT_SCOPE}:${key}`, values),

    async comment(
      id: string,
      input: CommentReviewInput,
    ): Promise<void | ActionResult> {
      const res = await createReviewComment(id, {
        body: input.body,
        ...(input.publishDrafts ? { publish_drafts: true } : {}),
        ...(input.attachments?.length
          ? { attachments: input.attachments.map(toAttachmentInput) }
          : {}),
        ...(input.toAgentIds?.length ? { to_agents: input.toAgentIds } : {}),
      });
      const delivery = await deliverAll(
        id,
        res.sync_id,
        res.version,
        res.deliveries,
      );
      emit();
      return delivery ? { delivery } : undefined;
    },

    async setReviewer(
      id: string,
      agentId: string,
      on: boolean,
    ): Promise<void | ActionResult> {
      // 移开前记下这位审阅者正在审的会话：移开成功后随之停止，被拒绝时不停。
      // 读不到详情时只是不停会话，不挡移开本身。
      let stopReviewer: (() => Promise<unknown>) | undefined;
      if (!on) {
        const before = await loadDetailShared(id).catch(() => undefined);
        const conv =
          (before?.review.reviewers ?? []).find(
            (r) => r.kind === "agent" && r.agent_sync_id === agentId,
          )?.conversation ?? "";
        if (before && conv) {
          const fp = findConversationDeviceFingerprint(before.review, conv);
          const relayTarget = fp ? machineTarget(fp) : conversationTarget(conv);
          stopReviewer = () =>
            withRelayClient(relayTarget, (client) =>
              client.request(rpcMethods.runtimeAbort, { conversationId: conv }),
            );
        }
      }
      const res = on
        ? await addReviewReviewer(id, agentId)
        : await removeReviewReviewer(id, agentId);
      // 停止失败（会话已结束、机器离线）不影响已完成的移开；也不等它：机器不回应时
      // 「审阅已通过」的投递与界面刷新不能被一起拖住。
      void stopReviewer?.().catch(() => {});
      // 移开可能让审阅变成已通过：server 带回的「审阅已通过」消息照常投递。
      const delivery = await deliverAll(
        id,
        res.sync_id,
        res.version,
        res.deliveries,
      );
      emit();
      // 人已经加上或移开；消息没送到由投递结果说，不能报成「没能移开」。
      return delivery ? { delivery } : undefined;
    },

    async withdraw(id: string, messageId: string): Promise<WithdrawResult> {
      const resp = await loadDetailShared(id);
      const comment = reviewComments(resp).find((c) => c.sync_id === messageId);
      if (!comment?.delivered_conversation || !comment.delivered_queue_id) {
        throw new Error(i18n.t("reviews.withdraw.alreadyTaken"));
      }
      const conv = comment.delivered_conversation;
      const qid = comment.delivered_queue_id;
      const fp = findConversationDeviceFingerprint(resp.review, conv);
      const relayTarget = fp ? machineTarget(fp) : conversationTarget(conv);
      const removed = await withRelayClient(relayTarget, (client) =>
        withdrawReviewDelivery(client, conv, qid),
      );
      if (!removed) {
        throw new Error(i18n.t("reviews.withdraw.alreadyTaken"));
      }
      await deleteReviewComment(id, messageId);
      emit();
      return {
        body: comment.body ?? "",
        ...(comment.attachments?.length
          ? { attachments: comment.attachments.map(toAttachment) }
          : {}),
      };
    },

    async stopWork(id: string, agentId: string): Promise<void> {
      const resp = await loadDetailShared(id);
      const reviewerConv = (resp.review.reviewers ?? []).find(
        (r) => r.kind === "agent" && r.agent_sync_id === agentId,
      )?.conversation;
      const conv =
        reviewerConv ||
        (resp.review.origin_agent_sync_id === agentId
          ? resp.review.origin_conversation
          : undefined);
      // 与桌面端一致：找不到这个 agent 的会话就报错，不能当成已停止。
      if (!conv) throw new Error(i18n.t("reviews.work.conversationNotFound"));
      const fp = findConversationDeviceFingerprint(resp.review, conv);
      const relayTarget = fp ? machineTarget(fp) : conversationTarget(conv);
      await withRelayClient(relayTarget, (client) =>
        client.request(rpcMethods.runtimeAbort, { conversationId: conv }),
      );
      emit();
    },

    async resumeWork(id: string, agentId: string): Promise<void> {
      const res = await resumeReviewAgent(id, agentId);
      const delivery = await deliverAll(
        id,
        res.sync_id,
        res.version,
        res.deliveries,
      );
      emit();
      if (delivery?.state === "failed") {
        throw new Error(delivery.error || i18n.t("reviews.delivery.failed"));
      }
    },

    async resolveThread(
      id: string,
      threadId: string,
      resolved: boolean,
    ): Promise<void> {
      await updateReviewThread(id, threadId, { resolved });
      emit();
    },

    async setChecklistMark(
      id: string,
      itemId: string,
      mark: ChecklistMark | null,
    ): Promise<void> {
      await setReviewChecklistMark(id, itemId, mark ?? "");
      emit();
    },

    async approveAllChecklist(id: string): Promise<void> {
      const resp = await loadDetailShared(id);
      // 与桌面端 review_svc 同一口径：跳过本轮已移除的条目，只标「已完成」且没有生效标记的。
      const pending = (resp.checklist ?? []).filter(
        (c) =>
          c.change !== "removed" &&
          c.item.state === "done" &&
          !c.effective_mark,
      );
      try {
        for (const item of pending) {
          if (item.item.id) {
            await setReviewChecklistMark(id, item.item.id, "approved");
          }
        }
      } finally {
        emit();
      }
    },

    async submit(
      id: string,
      input: SubmitReviewInput,
    ): Promise<void | ActionResult> {
      const res = await submitReview(id, {
        verdict: input.verdict,
        summary: input.summary,
        viewed_round: input.viewedRound,
        ...(input.fixAgentId ? { fix_agent_sync_id: input.fixAgentId } : {}),
        ...(input.attachments?.length
          ? { attachments: input.attachments.map(toAttachmentInput) }
          : {}),
        ...(input.toAgentIds?.length ? { to_agents: input.toAgentIds } : {}),
      });
      const delivery = await deliverAll(
        id,
        res.sync_id,
        res.version,
        res.deliveries,
      );
      emit();
      return delivery ? { delivery } : undefined;
    },

    async ready(id: string): Promise<void | ActionResult> {
      const resp = await loadDetailShared(id);
      const rev = resp.review;
      const body: Record<string, unknown> = {};
      if (rev.has_code && rev.base_branch && rev.source_branch) {
        const hostKind = rev.host_kind === "server" ? "server" : "machine";
        const gitInfo = await readHostHeadsAndCommits(
          rev.project_sync_id,
          hostKind,
          rev.host_device_fingerprint ?? "",
          rev.host_path ?? "",
          rev.base_branch,
          rev.source_branch,
        );
        body.head_sha = gitInfo.head_sha;
        body.base_sha = gitInfo.base_sha;
        body.commits = gitInfo.commits;
      }
      const res = await readyReview(id, body);
      const delivery = await deliverAll(
        id,
        res.sync_id,
        res.version,
        res.deliveries,
      );
      filesCache.clear();
      emit();
      return delivery ? { delivery } : undefined;
    },

    async merge(id: string, method: MergeMethod): Promise<MergeResult> {
      const resp = await loadDetailShared(id);
      const rev = resp.review;

      // 合并前置检查（对齐 pkg/syncwire/review.CanMerge：has_code → not_approved → source_moved）。
      if (!rev.has_code || !rev.base_branch || !rev.source_branch) {
        return { ok: false, reason: "hostUnavailable" };
      }
      if (rev.status !== "approved") {
        return { ok: false, reason: "notApproved" };
      }
      const hostKind = rev.host_kind === "server" ? "server" : "machine";
      const fp = rev.host_device_fingerprint ?? "";
      const root = rev.host_path ?? "";
      if (hostKind === "machine" && (!fp || !root)) {
        return { ok: false, reason: "hostUnavailable" };
      }

      let liveHead = "";
      try {
        liveHead = await readLiveSourceHead(
          rev.project_sync_id,
          hostKind,
          fp,
          root,
          rev.source_branch,
        );
      } catch (err) {
        return relayMergeFailure(err);
      }
      if (!liveHead || !rev.approved_head || liveHead !== rev.approved_head) {
        return { ok: false, reason: "sourceMoved" };
      }

      // 合并提交文案与 pkg/syncwire/review.MergeMessage 一致：正文来自宿主的 base..head 提交标题。
      let commits: { sha: string; subject: string }[];
      try {
        commits = await readMergeCommits(
          rev.project_sync_id,
          hostKind,
          fp,
          root,
          rev.base_branch,
          liveHead,
        );
      } catch {
        const latest = (resp.rounds ?? [])[(resp.rounds ?? []).length - 1];
        commits = latest?.commits ?? [];
      }
      const { title, body } = buildMergeMessage(rev.title, method, commits);

      if (hostKind === "server") {
        let mergeRes;
        try {
          mergeRes = await mergeHostedGit(rev.project_sync_id, {
            review: id,
            base: rev.base_branch,
            source: rev.source_branch,
            expected_source: liveHead,
            method,
            title,
            body,
          });
        } catch (err) {
          const gitErr = extractGitErrorData(err);
          if (gitErr) {
            const refusal = mapMergeRefusal(gitErr.code);
            if (!refusal) {
              throw new Error(gitErr.detail || gitErr.code || "merge failed", {
                cause: err,
              });
            }
            return {
              ok: false,
              reason: refusal,
              detail: gitErr.detail,
              files: gitErr.files,
            };
          }
          return {
            ok: false,
            reason: "hostUnavailable",
            detail: err instanceof Error ? err.message : undefined,
          };
        }

        const mergedMut = await recordMergedWithOneRetry(id, {
          head_sha: liveHead,
          method,
          merged_sha: mergeRes.merged_sha,
        });

        let upstreamResult: UpstreamResult | undefined;
        if (mergeRes.upstream && mergeRes.upstream.state !== "none") {
          const ok = mergeRes.upstream.state === "ok";
          const storedReason = mergeRes.upstream.code
            ? mergeRes.upstream.detail
              ? `${mergeRes.upstream.code}: ${mergeRes.upstream.detail}`
              : mergeRes.upstream.code
            : mergeRes.upstream.detail || "";
          // /upstream 落库失败不能跳过后续投递，也不能把已完成的合并翻成失败。
          await recordReviewUpstream(id, {
            ok,
            ...(storedReason ? { reason: storedReason } : {}),
          }).catch(() => {});
          upstreamResult = {
            ok,
            ...(ok ? {} : parseUpstreamReason(storedReason)),
          };
        }

        const delivery = await deliverAll(
          id,
          mergedMut.sync_id,
          mergedMut.version,
          mergedMut.deliveries,
        );
        emit();
        return {
          ok: true,
          ...(upstreamResult ? { upstream: upstreamResult } : {}),
          ...(delivery ? { delivery } : {}),
        };
      }

      // 机器宿主：经中继调用 workspaceFsGitMerge，再调 POST /merged（失败重试一次）。
      let rpcRes;
      try {
        rpcRes = await withRelayClient(machineTarget(fp), (client) =>
          client.request(rpcMethods.workspaceFsGitMerge, {
            root,
            base: rev.base_branch!,
            source: rev.source_branch!,
            expectedSource: liveHead,
            method,
            title,
            body,
          }),
        );
      } catch (err) {
        return relayMergeFailure(err);
      }
      if (rpcRes.errorCode) {
        const refusal = mapMergeRefusal(rpcRes.errorCode);
        if (!refusal) {
          throw new Error(rpcRes.detail || rpcRes.errorCode || "merge failed");
        }
        return {
          ok: false,
          reason: refusal,
          detail: rpcRes.detail,
          files: rpcRes.files,
        };
      }
      const mergedMut = await recordMergedWithOneRetry(id, {
        head_sha: liveHead,
        method,
        merged_sha: rpcRes.mergedSha,
      });
      const delivery = await deliverAll(
        id,
        mergedMut.sync_id,
        mergedMut.version,
        mergedMut.deliveries,
      );
      emit();
      return { ok: true, ...(delivery ? { delivery } : {}) };
    },

    async retryUpstream(id: string): Promise<UpstreamResult> {
      const resp = await loadDetailShared(id);
      const rev = resp.review;
      const res = await pushHostedGitUpstream(
        rev.project_sync_id,
        rev.base_branch,
      );
      const ok = res.upstream.state === "ok";
      const storedReason = res.upstream.code
        ? res.upstream.detail
          ? `${res.upstream.code}: ${res.upstream.detail}`
          : res.upstream.code
        : res.upstream.detail || "";
      await recordReviewUpstream(id, {
        ok,
        ...(storedReason ? { reason: storedReason } : {}),
      });
      emit();
      return {
        ok,
        ...(ok ? {} : parseUpstreamReason(storedReason)),
      };
    },

    async setClosed(id: string, closed: boolean): Promise<void> {
      if (closed) await closeReview(id);
      else await reopenReview(id);
      emit();
    },

    async create(input: NewReviewInput): Promise<CreateReviewResult> {
      const payload: Record<string, unknown> = {
        project_sync_id: input.projectId,
        title: input.title,
        note: input.description,
        origin_kind: input.originSessionId ? "session" : "user",
        ...(input.originSessionId
          ? { origin_conversation: input.originSessionId }
          : {}),
        ...(input.taskId ? { issue_sync_id: input.taskId } : {}),
        reviewers:
          input.reviewer.kind === "agent"
            ? [{ kind: "agent", agent_sync_id: input.reviewer.id }]
            : [{ kind: "user" }],
      };

      const attachments = [
        ...(input.descriptionAttachments ?? []),
        ...(input.deliverables ?? []),
      ];
      if (attachments.length > 0) {
        payload.attachments = attachments.map(toAttachmentInput);
      }

      if (input.code) {
        payload.source_branch = input.code.source;
        payload.base_branch = input.code.base;
        const picked = await pickProjectGitHost(input.projectId);
        if (picked.kind === "unavailable") {
          throw new Error(
            `${i18n.t("reviews.create.hostUnavailable")}: ${picked.reason}`,
          );
        }
        if (picked.kind === "server") {
          payload.host_kind = "server";
          const gitInfo = await readHostHeadsAndCommits(
            input.projectId,
            "server",
            "",
            "",
            input.code.base,
            input.code.source,
          );
          payload.head_sha = gitInfo.head_sha;
          payload.base_sha = gitInfo.base_sha;
          payload.commits = gitInfo.commits;
        } else {
          payload.host_kind = "machine";
          payload.host_device_fingerprint = picked.fingerprint;
          payload.host_path = picked.path;
          const gitInfo = await readHostHeadsAndCommits(
            input.projectId,
            "machine",
            picked.fingerprint,
            picked.path,
            input.code.base,
            input.code.source,
          );
          payload.head_sha = gitInfo.head_sha;
          payload.base_sha = gitInfo.base_sha;
          payload.commits = gitInfo.commits;
        }
      }

      const res = await createReview(payload);
      const delivery = await deliverAll(
        res.sync_id,
        res.sync_id,
        res.version,
        res.deliveries,
      );
      emit();
      return delivery ? { id: res.sync_id, delivery } : res.sync_id;
    },

    async projects(): Promise<ReviewProject[]> {
      const lookups = await loadLookups();
      return Array.from(lookups.projectMap.values());
    },

    async branches(projectId: string): Promise<ProjectBranchesResult> {
      const picked = await pickProjectGitHost(projectId);
      if (picked.kind === "unavailable") {
        return {
          ok: false,
          reason: picked.reason,
          ...(picked.host ? { host: picked.host } : {}),
        };
      }
      if (picked.kind === "server") {
        try {
          const res = await fetchHostedGitHeads(projectId);
          return {
            ok: true,
            branches: (res.heads ?? []).map((h) => h.name),
            defaultBase: res.default_base || "main",
            host: { kind: "server", online: true },
            hosted: true,
          };
        } catch (err) {
          return {
            ok: false,
            reason: "hosting",
            host: { kind: "server", online: false },
            detail: err instanceof Error ? err.message : undefined,
          };
        }
      }

      try {
        const res = await withRelayClient(
          machineTarget(picked.fingerprint),
          (client) =>
            client.request(rpcMethods.workspaceFsGitHeads, {
              root: picked.path,
            }),
        );
        if (res.errorCode) {
          return {
            ok: false,
            reason: classifyGitErrorCode(res.errorCode),
            host: picked.host,
            detail: res.detail,
          };
        }
        return {
          ok: true,
          branches: (res.heads ?? []).map((h) => h.name),
          defaultBase: res.defaultBase || "main",
          host: picked.host,
          hosted: false,
        };
      } catch (err) {
        return {
          ok: false,
          reason: classifyRelayHostFailure(err),
          host: picked.host,
          detail: err instanceof Error ? err.message : undefined,
        };
      }
    },

    async agents(): Promise<ReviewAgent[]> {
      const raw = await fetchAgents().catch(() => [] as NewConvAgent[]);
      return raw.map(toReviewAgent);
    },

    async tasks(): Promise<ReviewTaskOption[]> {
      const board = await fetchBoard("").catch(() => ({
        issues: [] as IssueItem[],
      }));
      return (board.issues ?? []).map((iss) => ({
        id: iss.sync_id,
        title: iss.title,
        stage: iss.stage || "todo",
        projectId: iss.project_sync_id ?? "",
      }));
    },

    uploadAttachment: uploadReviewAttachment,
    attachmentUrl: async (a) => a.url || reviewAttachmentUrl(withFullSha(a)),
    downloadAttachment: (a) => downloadReviewAttachment(withFullSha(a)),
    attachmentText: (a) => readReviewAttachmentText(withFullSha(a)),

    async liveSessions(conversations: string[]): Promise<LiveSessionsMap> {
      const map = await fetchLiveSessionsMap(
        conversations,
        conversationDevices,
      );
      // 任何查表把未镜像桌面端会话识别为 running / waiting 时，都要同步启动活动态轻轮询。
      syncRelayActivePoll();
      return map;
    },

    subscribeLive(conversations: string[], cb: () => void): () => void {
      const unique = Array.from(new Set(conversations.filter(Boolean)));
      const sub: LiveSub = {
        conversations: unique,
        cb,
        lastProjection: null,
      };
      liveSubs.add(sub);
      const releaseStepSubs = retainRelayStepSubscriptions(unique);
      ensureLiveSubscription();
      void fetchLiveSessionsMap(unique, conversationDevices)
        .then((map) => {
          notifyLiveSubsFromMap([sub], map);
          syncRelayActivePoll();
        })
        .catch(() => {});
      return () => {
        liveSubs.delete(sub);
        releaseStepSubs();
        releaseLiveSubscription();
      };
    },

    subscribe(cb: () => void): () => void {
      listeners.add(cb);
      ensureSubscription();
      return () => {
        listeners.delete(cb);
        releaseSubscription();
      };
    },
  };
}

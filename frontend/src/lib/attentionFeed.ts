/**
 * 待处理卡片背后的那份状态：有哪些对话与审阅在等我、每条对话等的是什么、提交走到哪。
 *
 * 不认识 React：`useAttentionItems` 管它什么时候开（在用且页面可见）、什么时候停，
 * 并把这里的事实配上文案。一个账号一份，换账号就换一份新的。
 */
import type {
  AttentionDetail,
  AttentionOutcome,
} from "@agentre-hub/agentre-ui";

import type { NewConvAgent } from "@/components/session/newconv/types";
import { agentRoster } from "@/lib/agents";
import { attentionRoster } from "@/lib/attentionCount";
import {
  reviewsNeedingMeRoster,
  waitingSessionsRoster,
  type WaitingSessions,
} from "@/lib/attentionSources";
import { decisionTarget, withTimeoutName } from "@/lib/decisionRequests";
import { deviceRoster, type DeviceItem } from "@/lib/devices";
import { accountStore } from "@/lib/localStore";
import { projectRoster, type ProjectNode } from "@/lib/projects";
import { disconnected, type RelayClient } from "@/lib/relayClient";
import { reviewListRoster, type ReviewItemDTO } from "@/lib/reviews";
import {
  connectDevice,
  deadline,
  readWaitingRequests,
  type WaitingRequest,
} from "@/lib/waitingRequests";
import type { MirroredSession } from "@/pages/chat/chatRows";

/** 一次最多列几件（规格「首页 › 待处理」）。 */
const MAX_ITEMS = 20;
/** 同时连几台设备、一台设备上同时问几条对话。 */
const DEVICES_AT_ONCE = 4;
const READS_PER_DEVICE = 4;
/** 一台设备这一轮读取（含连上它）的上限，提交前连上与预检各自的上限也是它。 */
const READ_TIMEOUT_MS = 10_000;
/** 一次变化常常带来好几类信号，等这么久并成一次重读。 */
const SIGNAL_WINDOW_MS = 100;
const DETAILS_KIND = "attention-details";
const DETAILS_KEY = "latest";

/** 会被账号信号单独叫醒的三份读取。 */
export type AttentionTopic = "conversations" | "reviews" | "names";

export type AttentionStatus =
  | "loading"
  /** 摆着本机存的上一份，最新的还没到。 */
  | "stale"
  | "ready"
  /** 有一半没取到，或没取全：列出来的是真的，件数说不准。 */
  | "partial"
  | "failed";

export type AttentionEntry =
  | {
      kind: "conversation";
      id: string;
      session: MirroredSession;
      detail: AttentionDetail;
    }
  | {
      kind: "review";
      id: string;
      review: ReviewItemDTO;
      detail: AttentionDetail;
    };

export interface AttentionView {
  entries: AttentionEntry[];
  /** null = 说不准，不写数字。 */
  count: number | null;
  hasMore: boolean;
  status: AttentionStatus;
  readOnly: boolean;
  conversationsError: unknown;
  reviewsError: unknown;
  devices: DeviceItem[];
  agents: NewConvAgent[];
  projects: ProjectNode[];
}

/** 一份来源。`live` = 这一次打开之后真的从服务端取到过，不是本机存的上一份。 */
interface Side<T> {
  value: T | null;
  live: boolean;
  error: unknown;
}
const emptySide = <T>(): Side<T> => ({ value: null, live: false, error: null });

/** 一条对话最近一次读到的待决。`requests` 为 null = 没读到。 */
interface Read {
  requests: WaitingRequest[] | null;
  /** 读的那一刻，服务端那一行的样子。 */
  row: string;
}

/** 我们在这条对话上提交过。那之后短时间内「清单空着」说的是它刚被处理掉。 */
interface Answered {
  row: string;
  /** 提交确定生效（或已在别处处理）。 */
  settled: boolean;
  at: number;
}

/** 服务端那一行的活动状态。标题与已读不算：它们变了不说明又在等人。 */
function activityOf(s: MirroredSession): string {
  return [s.lifecycle_state, s.last_message_at, s.bg_running].join("|");
}

const conversationKey = (id: string) => `conversation:${id}`;
const reviewKey = (id: string) => `review:${id}`;

/**
 * 同一份读取至多一次在飞：在飞时再来的信号并成读完之后的一次补读；`force` 顶替在飞的
 * 那次。被顶替、被取消的那次，signal 已中止，它的结果不算数。
 */
class SingleRead {
  private running: AbortController | null = null;
  private again = false;

  run(task: (signal: AbortSignal) => Promise<void>, force = false): void {
    if (this.running && !force) {
      this.again = true;
      return;
    }
    this.running?.abort();
    const mine = new AbortController();
    this.running = mine;
    this.again = false;
    void task(mine.signal).finally(() => {
      if (this.running !== mine) return;
      this.running = null;
      if (this.again) this.run(task);
    });
  }

  get busy(): boolean {
    return this.running !== null;
  }

  cancel(): void {
    this.running?.abort();
    this.running = null;
    this.again = false;
  }
}

/** 至多 `max` 个同时跑，其余排队。 */
function limiter(max: number) {
  let busy = 0;
  const queue: (() => void)[] = [];
  return async <T>(task: () => Promise<T>): Promise<T> => {
    if (busy >= max) await new Promise<void>((go) => queue.push(go));
    else busy += 1;
    try {
      return await task();
    } finally {
      const next = queue.shift();
      if (next) next();
      else busy -= 1;
    }
  };
}

export class AttentionFeed {
  private conversations = emptySide<WaitingSessions>();
  private reviews = emptySide<ReviewItemDTO[]>();
  private devices: DeviceItem[] | null = null;
  private agents: NewConvAgent[] | null = null;
  private projects: ProjectNode[] | null = null;

  private readonly reads = new Map<string, Read>();
  private readonly answered = new Map<string, Answered>();
  /** 已经处理掉的请求号。请求号不重复使用，不必清。 */
  private readonly settledRequests = new Set<string>();
  /** 见过的每一行：提交时那一行可能已经离开名单，设备与发起端仍要认得出。 */
  private readonly known = new Map<string, MirroredSession>();
  private storedDetails: Record<string, WaitingRequest> = {};

  private readonly topicReads: Record<AttentionTopic, SingleRead> = {
    conversations: new SingleRead(),
    reviews: new SingleRead(),
    names: new SingleRead(),
  };
  private readonly deviceReads = new Map<string, SingleRead>();
  private readonly deviceSlots = limiter(DEVICES_AT_ONCE);

  private running = false;
  private restored = false;
  /** 事件的先后，用来认出「提交之前就发出去、之后才到」的名单。 */
  private clock = 0;
  private woken = new Set<AttentionTopic>();
  private timer: ReturnType<typeof setTimeout> | undefined;

  private view: AttentionView;
  private readonly listeners = new Set<() => void>();

  /** `account` 只作身份：换了账号由宿主另建一份。 */
  constructor(readonly account: number | null) {
    this.view = this.project();
  }

  readonly subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };
  readonly getView = (): AttentionView => this.view;

  // ── 什么时候读 ──────────────────────────────────────────────────────────

  start(): void {
    this.running = true;
    void this.restore();
    this.load("conversations");
    this.load("reviews");
    this.load("names");
  }

  /** 停下：在飞的一律作废。已经摆出来的留着，回来时先看得到。 */
  stop(): void {
    this.running = false;
    clearTimeout(this.timer);
    this.timer = undefined;
    this.woken.clear();
    for (const read of Object.values(this.topicReads)) read.cancel();
    for (const read of this.deviceReads.values()) read.cancel();
  }

  /** 账号信号。停着的时候不理：开始时本来就全读一遍。 */
  wake(topic: AttentionTopic): void {
    if (!this.running) return;
    this.woken.add(topic);
    this.timer ??= setTimeout(() => {
      this.timer = undefined;
      const topics = [...this.woken];
      this.woken.clear();
      for (const t of topics) this.load(t);
    }, SIGNAL_WINDOW_MS);
  }

  /** 用户的重试：不复用刚取过的那一份，也不等在飞的那次。 */
  readonly reload = (): void => {
    if (!this.running) return;
    waitingSessionsRoster.invalidate();
    deviceRoster.invalidate();
    reviewListRoster.invalidate();
    reviewsNeedingMeRoster.invalidate();
    this.load("conversations", true);
    this.load("reviews", true);
    this.load("names", true);
  };

  /** 一件事的「重试」，以及超时之后的重新读取。 */
  readonly retry = (key: string): void => {
    if (!this.running) return;
    const session = this.sessionOf(key);
    if (!session || !this.conversations.live) {
      this.reload();
      return;
    }
    const read = this.reads.get(session.conversation_id);
    if (read && read.requests === null) {
      this.reads.delete(session.conversation_id);
      this.publish();
    }
    this.readDevice(session.device_fingerprint, true);
  };

  private load(topic: AttentionTopic, force = false): void {
    const task = {
      conversations: this.loadConversations,
      reviews: this.loadReviews,
      names: this.loadNames,
    }[topic];
    this.topicReads[topic].run(task, force);
  }

  // ── 名单 ────────────────────────────────────────────────────────────────

  private readonly loadConversations = async (
    signal: AbortSignal,
  ): Promise<void> => {
    const askedAt = ++this.clock;
    try {
      // 谁在线与谁在等是同一个答案的两半：缺了在线态，件数与能不能处理都说不出来。
      const [sessions, devices] = await Promise.all([
        waitingSessionsRoster.get(),
        deviceRoster.get(),
      ]);
      if (signal.aborted) return;
      this.devices = devices;
      this.conversations = { value: sessions, live: true, error: null };
      this.reconcile(sessions.rows, askedAt);
      this.publish();
      this.readVisible();
    } catch (error) {
      if (signal.aborted) return;
      this.conversations = { ...this.conversations, error };
      this.publish();
    }
  };

  private readonly loadReviews = async (signal: AbortSignal): Promise<void> => {
    try {
      const value = await reviewsNeedingMeRoster.get();
      if (signal.aborted) return;
      this.reviews = { value, live: true, error: null };
    } catch (error) {
      if (signal.aborted) return;
      this.reviews = { ...this.reviews, error };
    }
    this.publish();
  };

  /** 名字取不到不算取不到事情：照样列出来，只是少几个字。 */
  private readonly loadNames = async (signal: AbortSignal): Promise<void> => {
    await Promise.all([
      agentRoster.get().then(
        (agents) => {
          if (signal.aborted) return;
          this.agents = agents;
          this.publish();
        },
        () => {},
      ),
      projectRoster.get().then(
        (projects) => {
          if (signal.aborted) return;
          this.projects = projects;
          this.publish();
        },
        () => {},
      ),
    ]);
  };

  /** 本机存的上一份：只填还空着的那几格，从不盖掉取回来的。 */
  private async restore(): Promise<void> {
    if (this.restored) return;
    this.restored = true;
    const [sessions, devices, reviews, agents, projects, details] =
      await Promise.all([
        waitingSessionsRoster.stored(),
        deviceRoster.stored(),
        reviewsNeedingMeRoster.stored(),
        agentRoster.stored(),
        projectRoster.stored(),
        accountStore.get<Record<string, WaitingRequest>>(
          DETAILS_KIND,
          DETAILS_KEY,
        ),
      ]);
    if (!this.running) {
      this.restored = false;
      return;
    }
    this.storedDetails = details ?? {};
    this.agents ??= agents ?? null;
    this.projects ??= projects ?? null;
    if (!this.conversations.live && sessions && devices) {
      this.devices ??= devices;
      this.conversations = { ...this.conversations, value: sessions };
    }
    if (!this.reviews.live && reviews) {
      this.reviews = { ...this.reviews, value: reviews };
    }
    this.publish();
  }

  /** 新名单落定：对齐「刚处理过」的那几条，丢掉不再等的与离线的读数。 */
  private reconcile(rows: readonly MirroredSession[], askedAt: number): void {
    const waiting = new Map(rows.map((s) => [s.conversation_id, s]));
    for (const s of rows) this.known.set(s.conversation_id, s);
    for (const [id, done] of this.answered) {
      const row = waiting.get(id);
      if (askedAt > done.at) {
        if (!row) this.answered.delete(id);
      } else if (row) {
        // 这份名单早于那次提交：里面的变化发生在处理之前，只是现在才看到。
        const read = this.reads.get(id);
        if (read?.row === done.row) read.row = activityOf(row);
        done.row = activityOf(row);
      }
    }
    for (const id of this.reads.keys()) {
      const row = waiting.get(id);
      if (!row || !this.online(row.device_fingerprint)) this.reads.delete(id);
    }
  }

  // ── 向设备读取 ──────────────────────────────────────────────────────────

  /**
   * 眼下要读、也读得到的那几条对话：列出来的，加上刚处理完暂时不列的（它可能马上又有
   * 下一次请求）。
   */
  private readable(): MirroredSession[] {
    const listed = new Set(this.view.entries.map((e) => e.id));
    return (this.conversations.value?.rows ?? []).filter(
      (s) =>
        this.online(s.device_fingerprint) &&
        (listed.has(conversationKey(s.conversation_id)) ||
          this.detailOf(s) === null),
    );
  }

  private readVisible(): void {
    if (!this.running || !this.conversations.live) return;
    for (const fp of new Set(this.readable().map((s) => s.device_fingerprint)))
      this.readDevice(fp);
  }

  /**
   * 只读还没读过的那几条。`finishing` 是正在收尾的那台设备；别的在读的设备收尾时会自己
   * 再看一遍，这里不叫它们重读。
   */
  private readUnread(finishing?: string): void {
    if (!this.running || !this.conversations.live) return;
    const unread = this.readable().filter(
      (s) => !this.reads.has(s.conversation_id),
    );
    for (const fp of new Set(unread.map((s) => s.device_fingerprint))) {
      if (fp === finishing || !this.deviceReads.get(fp)?.busy)
        this.readDevice(fp);
    }
  }

  private readDevice(fp: string, force = false): void {
    let read = this.deviceReads.get(fp);
    if (!read) this.deviceReads.set(fp, (read = new SingleRead()));
    read.run(
      (signal) => this.deviceSlots(() => this.readWaiting(fp, signal)),
      force,
    );
  }

  private async readWaiting(fp: string, parent: AbortSignal): Promise<void> {
    if (parent.aborted) return;
    const targets = this.readable().filter((s) => s.device_fingerprint === fp);
    if (targets.length === 0) return;
    const limit = deadline(READ_TIMEOUT_MS, parent);
    try {
      const lease = await connectDevice(fp, limit.signal);
      try {
        const slot = limiter(READS_PER_DEVICE);
        await Promise.all(
          targets.map((s) =>
            slot(async () => {
              const requests = await readWaitingRequests(
                lease.client,
                decisionTarget(s.conversation_id, s.peer_fingerprint),
                limit.signal,
              ).catch(() => null);
              if (!parent.aborted) this.landRead(s, requests);
            }),
          ),
        );
      } finally {
        lease.release();
      }
    } catch {
      if (parent.aborted) return;
      for (const s of targets) this.landRead(s, null);
    } finally {
      limit.clear();
    }
    if (parent.aborted) return;
    this.persistDetails();
    // 有几条因此从列表里撤下时，后面顶上来的还没读过。
    this.readUnread(fp);
  }

  private landRead(s: MirroredSession, requests: WaitingRequest[] | null) {
    const id = s.conversation_id;
    // 刷新没读到时留着上次那一次请求：人可能正看着它，而提交前本来就会再确认一遍。
    if (requests === null && this.openRequest(id)) return;
    this.reads.set(id, { requests, row: activityOf(s) });
    this.publish();
  }

  private persistDetails(): void {
    const details: Record<string, WaitingRequest> = {};
    for (const id of this.reads.keys()) {
      const open = this.openRequest(id);
      if (open) details[id] = open;
    }
    void accountStore.put(DETAILS_KIND, DETAILS_KEY, details);
  }

  // ── 提交 ────────────────────────────────────────────────────────────────

  /**
   * 处理一次请求。页面切走不取消它：人已经点下去了。
   *
   * 从不自动重发；失败原样抛出，由卡片说明并给重试。
   */
  async answer(
    key: string,
    requestId: string,
    submit: (
      client: RelayClient,
      target: ReturnType<typeof decisionTarget>,
    ) => Promise<{ alreadyHandled?: boolean }>,
  ): Promise<AttentionOutcome> {
    const session = this.sessionOf(key);
    if (!session) throw disconnected();
    const target = decisionTarget(
      session.conversation_id,
      session.peer_fingerprint,
    );
    const connecting = deadline(READ_TIMEOUT_MS);
    const lease = await connectDevice(
      session.device_fingerprint,
      connecting.signal,
    ).finally(connecting.clear);
    try {
      const checking = deadline(READ_TIMEOUT_MS);
      const waiting = await readWaitingRequests(
        lease.client,
        target,
        checking.signal,
      )
        // 没问出来不是「已经处理了」：照常提交，重复提交由设备收敛。
        .catch(() => null)
        .finally(checking.clear);
      if (waiting && !waiting.some((r) => r.requestId === requestId)) {
        this.settle(session, requestId);
        return "gone";
      }
      // 先记下：应答还在路上时重读可能已经看不到它了。
      this.markAnswered(session, false);
      const result = await withTimeoutName(() => submit(lease.client, target));
      this.settle(session, requestId);
      return result.alreadyHandled ? "gone" : "done";
    } finally {
      lease.release();
    }
  }

  private markAnswered(session: MirroredSession, settled: boolean): void {
    const id = session.conversation_id;
    this.answered.set(id, {
      row: activityOf(this.known.get(id) ?? session),
      settled,
      at: ++this.clock,
    });
  }

  private settle(session: MirroredSession, requestId: string): void {
    const id = session.conversation_id;
    this.settledRequests.add(requestId);
    this.markAnswered(session, true);
    this.reads.delete(id);
    waitingSessionsRoster.invalidate();
    attentionRoster.invalidate();
    this.publish();
    if (!this.running) return;
    this.persistDetails();
    // 同一条对话可能还有下一次请求在等。
    this.readDevice(session.device_fingerprint, true);
    this.readUnread();
  }

  // ── 投影 ────────────────────────────────────────────────────────────────

  private sessionOf(key: string): MirroredSession | undefined {
    return this.known.get(key.replace(/^conversation:/, ""));
  }

  private online(fp: string): boolean {
    return !!this.devices?.some((d) => d.fingerprint === fp && d.online);
  }

  private openRequest(id: string): WaitingRequest | undefined {
    return this.reads
      .get(id)
      ?.requests?.find((r) => !this.settledRequests.has(r.requestId));
  }

  /** 这条对话此刻该写什么；null = 刚处理完，先不列。 */
  private detailOf(s: MirroredSession): AttentionDetail | null {
    const id = s.conversation_id;
    if (!this.online(s.device_fingerprint)) return { kind: "offline" };
    if (!this.conversations.live) {
      const failed = this.conversations.error !== null;
      return this.storedDetails[id] ?? { kind: failed ? "failed" : "loading" };
    }
    const open = this.openRequest(id);
    if (open) return open;
    const read = this.reads.get(id);
    const done = this.answered.get(id);
    if (read?.requests) {
      // 「清单空着」与那次提交说的是同一件事，除非服务端那一行之后又变过。
      return done?.row === read.row ? null : { kind: "inConversation" };
    }
    if (done?.settled && done.row === activityOf(s)) return null;
    return { kind: read ? "failed" : "loading" };
  }

  private publish(): void {
    this.view = this.project();
    for (const listener of [...this.listeners]) listener();
  }

  private project(): AttentionView {
    const { conversations, reviews } = this;
    const active: { at: number; entry: AttentionEntry }[] = [];
    const offline: { at: number; entry: AttentionEntry }[] = [];
    for (const session of conversations.value?.rows ?? []) {
      const detail = this.detailOf(session);
      if (!detail) continue;
      (detail.kind === "offline" ? offline : active).push({
        at: session.last_message_at ?? 0,
        entry: {
          kind: "conversation",
          id: conversationKey(session.conversation_id),
          session,
          detail,
        },
      });
    }
    for (const review of reviews.value ?? []) {
      active.push({
        at: review.updatetime,
        entry: {
          kind: "review",
          id: reviewKey(review.sync_id),
          review,
          detail: {
            kind: "review",
            round: review.round,
            unresolved: review.unresolved_count,
          },
        },
      });
    }
    const newest = (a: { at: number }, b: { at: number }) => b.at - a.at;
    const all = [...active.sort(newest), ...offline.sort(newest)];
    const complete = conversations.value?.complete !== false;
    const status = this.statusOf(all.length > 0, complete);
    return {
      entries: all.slice(0, MAX_ITEMS).map((x) => x.entry),
      count: status === "ready" ? active.length : null,
      hasMore: all.length > MAX_ITEMS || !complete,
      status,
      readOnly: !conversations.live,
      conversationsError: conversations.error,
      reviewsError: reviews.error,
      devices: this.devices ?? [],
      agents: this.agents ?? [],
      projects: this.projects ?? [],
    };
  }

  private statusOf(showing: boolean, complete: boolean): AttentionStatus {
    const sides = [this.conversations, this.reviews];
    const failed = sides.filter((s) => s.error !== null).length;
    if (failed === sides.length) return "failed";
    if (sides.some((s) => !s.live && s.error === null)) {
      const stored = sides.some((s) => !s.live && s.value !== null);
      return stored && showing ? "stale" : "loading";
    }
    return failed > 0 || !complete ? "partial" : "ready";
  }
}

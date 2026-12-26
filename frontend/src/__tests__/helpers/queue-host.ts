/**
 * 演一条会话的执行端排队：收下插话、改送达方式、交出被领取的内容，每次变化都发完整的一份
 * 快照。规则只演页面看得见的那一半，与 agentre 的 turnhandover 对应。
 */
import {
  ErrCodeNoActiveTurn,
  ErrCodeSteerNotFound,
} from "@agentre-hub/agentre-wire";
import type { MessageQueueEntry } from "@agentre-hub/agentre-ui";

import { RelayError, type MessageQueueFrame } from "@/lib/relayClient";

export interface HostMessage {
  id: string;
  text: string;
  userBlocks?: { type: string; data: Uint8Array }[];
  source?: MessageQueueEntry["source"];
  mode?: string;
  surfaceReplies?: MessageQueueEntry["surfaceReplies"];
  /** 快照里只给开头一段时写在这里；完整的在 `text`，领取时才交出。 */
  excerpt?: string;
  cancellable?: boolean;
}

type Params = Record<string, unknown>;

export class QueueHost {
  hostRunId = "run-1";
  queued: HostMessage[] = [];
  undelivered: HostMessage[] = [];
  /** 引擎的「立即」会不会保住正在跑的命令。 */
  nowKeepsCommands = true;
  /** 收下新的一条时默认的送达方式。 */
  defaultMode = "insert";
  running = true;
  /** 没有别的人来看之前先攒着，由用例自己发（演应答先到 / 快照先到）。 */
  muted = false;
  /** 一个领取应答最多装几条。 */
  pageSize = 100;
  private revision = 0;
  private claims = new Map<
    string,
    { removed: string[]; contents: unknown[]; more: boolean }
  >();

  constructor(
    readonly conversationId: string,
    private readonly emit: (frame: MessageQueueFrame) => void,
  ) {}

  /** `RelayClient.messageQueue` 手里的那一份。 */
  frame(): MessageQueueFrame {
    return {
      conversationId: this.conversationId,
      snapshot: {
        hostRunId: this.hostRunId,
        revision: this.revision,
        queued: this.queued.map((m) => this.entry(m)),
        undelivered: this.undelivered.map((m) => this.entry(m)),
      },
    };
  }

  publish(): void {
    if (!this.muted) this.emit(this.frame());
  }

  change(fn: () => void): void {
    fn();
    this.revision += 1;
    this.publish();
  }

  /** 别处发来的一条。 */
  receive(...messages: HostMessage[]): void {
    this.change(() => this.queued.push(...messages));
  }

  /** AI 读走了，或在别处处理了。 */
  remove(...ids: string[]): void {
    this.change(() => {
      const keep = (m: HostMessage) => !ids.includes(m.id);
      this.queued = this.queued.filter(keep);
      this.undelivered = this.undelivered.filter(keep);
    });
  }

  /** 这一轮被停下或出错：排着的全部进「未发送」。 */
  interrupt(): void {
    this.running = false;
    this.change(() => {
      this.undelivered.push(...this.queued);
      this.queued = [];
    });
  }

  restart(): void {
    this.hostRunId += "+";
    this.revision = 0;
    this.queued = [];
    this.undelivered = [];
    this.publish();
  }

  steer(params: Params) {
    if (params.changeMode) {
      const message = this.queued.find((m) => m.id === params.queuedId);
      if (!message)
        throw new RelayError(ErrCodeSteerNotFound, "steer not found");
      this.change(() => (message.mode = params.mode as string));
      return { queuedId: message.id };
    }
    if (!this.running)
      throw new RelayError(ErrCodeNoActiveTurn, "no active turn");
    this.receive({
      id: params.queuedId as string,
      text: params.text as string,
      userBlocks: params.userBlocks as HostMessage["userBlocks"],
      surfaceReplies: (
        params.surfaceReplies as { values: Uint8Array }[] | undefined
      )?.map((reply) => ({
        ...reply,
        values: JSON.parse(new TextDecoder().decode(reply.values)),
      })) as HostMessage["surfaceReplies"],
      source: { device: "fp-web", name: "Browser" },
      mode: (params.mode as string) || this.defaultMode,
    });
    return {
      queuedId: params.queuedId,
      cancellable: true,
      queueRevision: BigInt(this.revision),
    };
  }

  cancelSteer(params: Params) {
    const claimId = params.claimId as string;
    const known = this.claims.get(claimId);
    if (known) return known;
    const scope = params.scope as "queued" | "undelivered";
    const ids = (params.queuedIds as string[] | undefined) ?? [];
    const matching = this[scope].filter(
      (m) =>
        (ids.length === 0 || ids.includes(m.id)) && (m.cancellable ?? true),
    );
    if (matching.length === 0 && ids.length > 0)
      throw new RelayError(ErrCodeSteerNotFound, "steer not found");
    const taken = matching.slice(0, this.pageSize);
    const answer = {
      removed: taken.map((m) => m.id),
      contents: params.discard
        ? []
        : taken.map((m) => ({
            queuedId: m.id,
            text: m.text,
            userBlocks: m.userBlocks ?? [],
          })),
      more: matching.length > taken.length,
    };
    this.claims.set(claimId, answer);
    this.remove(...answer.removed);
    return answer;
  }

  private entry(m: HostMessage): MessageQueueEntry {
    const mode = m.mode ?? this.defaultMode;
    const cancellable = m.cancellable ?? true;
    return {
      id: m.id,
      text: m.excerpt ?? m.text,
      imageCount: m.userBlocks?.length ?? 0,
      source: m.source ?? {},
      mode,
      state:
        mode === "now"
          ? "sent"
          : mode === "after_turn"
            ? "after_turn"
            : "waiting_step",
      cancellable: cancellable && mode !== "now",
      canSendNow: cancellable && mode !== "now",
      canSwitchMode: cancellable && mode !== "now",
      nowKeepsCommands: this.nowKeepsCommands,
      imagesBlockInsert: false,
      ...(m.surfaceReplies ? { surfaceReplies: m.surfaceReplies } : {}),
    };
  }
}

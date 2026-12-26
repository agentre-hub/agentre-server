import type { RefObject } from "react";

import type { PreviewAnchor, TranscriptMessage } from "@agentre-hub/agentre-ui";

import type { ArrangeContext } from "@/components/session/SessionReviewPanel";
import type { SessionEventFrame } from "@/components/session/transcriptFrame";
import type { SendMessageOutcome } from "@/components/session/useSessionSend";
import type { EarlierState } from "@/components/session/useTranscriptScrollback";
import type { DeviceItem } from "@/lib/devices";
import type { RelayClient } from "@/lib/relayClient";

/**
 * 会话页交给各个工具窗的那一份事实。各窗口从这里取自己要的，不去碰会话页；窗口内容要
 * 的东西经 props 传，不经 React context —— 声明了 keepAlive 的内容渲染在常驻层里，读不到
 * 会话页里的 context。
 */
export interface ConsoleToolWindowSession {
  conversation: string;
  /**
   * 这条对话的项目（同步标识）；null = 没有项目，undefined = 还不知道。右侧的布局按有没有
   * 项目分两份记，应用按项目记。
   */
  projectId: string | null | undefined;
  /** 账号里有这条对话。false 也包括还没问到、没读到：账号侧的内容只在 true 时给。 */
  savedToAccount: boolean;
  /** 转录里此刻画着的消息。历史是分页的：只有已载入的那些。 */
  messages: TranscriptMessage[];
  /** 上面那些消息的来源帧；用量记账帧只在这里。 */
  events: readonly SessionEventFrame[];
  /** 更早的历史读到哪一步。 */
  earlier: EarlierState;
  /** 接着往回读一页。 */
  loadEarlier: () => void;
  /** 转录的滚动带：大纲据它认此刻看着哪一轮。 */
  scrollRef: RefObject<HTMLElement | null>;
  /** 把转录滚到这条已载入的消息，并不再自动跟到底部。 */
  scrollToMessage: (messageId: number) => void;
  jumpToBottom: () => void;

  /** 会话信息要的几样；取不到的留空，那一行不显示。 */
  info: {
    agent: { name: string; avatar_color?: string; avatar_icon?: string } | null;
    modelLabel: string;
    reasoningEffort: string;
    permissionMode: string;
    contextWindow: number;
    /** 引擎自己的会话号：只有执行端的实况里有。 */
    cliSessionId: string;
  };

  arrange: {
    context: ArrangeContext;
    agentName: string | undefined;
    sendNow: (text: string) => Promise<SendMessageOutcome>;
  };

  /** 会话所在的设备；null = 还没取到，或已从账号移除。 */
  device: DeviceItem | null;
  /** 那台设备此刻在不在线；null = 不知道。 */
  deviceOnline: boolean | null;
  /** 到那台设备的中继；没连上时是 null。 */
  client: RelayClient | null;
  /** 会话目录，来自设备的实况（server 不下发它）：没连上时是空串。 */
  cwd: string;
  /** 按目录取数之前调它：重问设备，交回此刻的目录。几个窗口一起调只问一次。 */
  refreshCwd: () => Promise<string>;
  /** 会话的发起端，见 SummaryQuery。按会话向设备要东西时要带上它。 */
  askOrigin: () => Promise<string>;
  /** 用会话页的文件预览打开；此刻读不了文件时返回 false。 */
  openFile: (path: string, anchor?: PreviewAnchor) => boolean;
  /** 看着几轮跑完了：变一次，读设备的窗口重读一次。 */
  turnEpoch: number;
}

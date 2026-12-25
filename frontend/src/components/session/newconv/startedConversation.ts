import type { DispatchedSession } from "@/lib/dispatch";
import { sessionAddress } from "@/lib/sessionAddress";

import type { NewConvAgent } from "./types";

/**
 * 刚发出去那一刻这一屏知道得比详情早的那几样（规格 2026-09-17-chat-session-url
 * 「Desktop」：这些种子不进地址，刷新后按正常路径重新获取）。
 *
 * 标题、刚说的那句话、挑的 Agent、没钉住的模型 / 力度说明、轮次开始的时刻，以及承载
 * 它的机器——那条对话此刻还不在索引里，不带机器的话右栏要先绕一趟认领才连得上。
 */
export interface DraftSeed {
  conversationId: string;
  deviceId: number;
  peerFingerprint?: string;
  title?: string;
  userText?: string;
  agent: NewConvAgent;
  modelNote?: string;
  effortNote?: string;
  turnStartedAt: number;
}

export interface StartedConversation {
  seed: DraftSeed;
  /** 要打开的地址；没存进账号的带上它所在的设备。 */
  address: (search?: string) => string;
  /** 没存进账号：对话列表据此说明，并给重试。 */
  unsaved: {
    conversationId: string;
    title: string;
    machineFingerprint: string;
    peerFingerprint: string;
  } | null;
}

/**
 * 新建对话发出去之后怎么打开它。发起处不论是对话页还是首页，落地的都是同一套。
 *
 * `peerFingerprint` 记的是**发起端**——从控制台派发出去的对话发起端是这个浏览器，承载
 * 它的才是那台设备，两者不是同一个值。它不参与寻址（身份是 conversation_id）。
 */
export function startedConversation(
  result: DispatchedSession,
  agent: NewConvAgent,
  t: (key: string) => string,
): StartedConversation {
  const { conversationId, deviceId, peerFingerprint, title } = result;
  return {
    seed: {
      conversationId,
      deviceId,
      peerFingerprint,
      title,
      userText: result.userText,
      agent,
      // 钉不住不影响这条对话开起来（第一轮就是按所选的跑的），但后续轮次会回到跟随
      // Agent 绑定与引擎配置——详情页必须如实说出来。
      modelNote: result.modelPinned
        ? undefined
        : t("session.composerControls.modelNotPinnedOnStart"),
      effortNote: result.reasoningEffortPinned
        ? undefined
        : t("session.composerControls.effortNotPinnedOnStart"),
      // 详情装载时只看得到「对端已经在跑」，那种轮次一律不计时；开始的时刻由这里交。
      turnStartedAt: Date.now(),
    },
    address: (search) =>
      sessionAddress(
        conversationId,
        result.savedToAccount ? {} : { device: deviceId },
        search,
      ),
    unsaved: result.savedToAccount
      ? null
      : {
          conversationId,
          title: title ?? "",
          machineFingerprint: result.deviceFingerprint,
          peerFingerprint,
        },
  };
}

/**
 * 从别的页发出时，交给马上要打开的对话页。只留在内存里：放进历史记录的话，刷新之后
 * 还会拿着派发那一刻的机器去连。
 */
let handedOver: StartedConversation | null = null;

export function handOverStarted(started: StartedConversation): void {
  handedOver = started;
}

/** 交过来的正是这一条才给。 */
export function peekStarted(
  conversationId: string | null,
): StartedConversation | null {
  return handedOver?.seed.conversationId === conversationId ? handedOver : null;
}

export function clearStarted(): void {
  handedOver = null;
}

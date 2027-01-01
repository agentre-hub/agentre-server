/**
 * 侧栏与手机底部菜单「首页」那颗角标的取数（审阅那一半见 `@/lib/reviews`）。
 *
 * 单开一条端点而不是让外壳去拉一页会话索引：这条路在**每一次进入任何页面**时都会跑
 * 一遍，而一页摘要里的标题、游标、项目归属一个都用不上。
 *
 * 判据（「需要你」是哪几档）住在服务端仓储的 `attentionExpr`，与索引上那几个筛选
 * chip 共用同一处——侧栏说有 3 条等你、点进去筛选却是 2 条，是一种没有任何地方会
 * 报错、而用户一眼就看得见的错。
 */
import {
  AccountChannelDevicePresence,
  AccountChannelMirrorChanged,
} from "@agentre-hub/agentre-wire";

import { api } from "@/lib/api";
import { createRoster, type Roster } from "@/lib/rosterFetch";

/**
 * 账号里此刻需要你的对话条数，按理由分开给。
 *
 * 两个数而不是一个：角标只有一个数字位（画的是它们的和），但它底下是两件事，说明
 * 文字要把它们分开说。在服务端合成一个数交出来的话，那句话就再也拆不回来了。
 */
export interface AttentionCounts {
  /** 有待决的审批 / 提问挡在那里。0 是答案，不是「没问出来」。 */
  needsAttention: number;
  /** 上面那些等待里，所在设备此刻在线的条数。 */
  needsAttentionOnline: number;
  /** 有新东西你还没看过，且没有更强的理由（不在跑、不等你按、上一轮也没跑挂）。 */
  unread: number;
}

/** 线上载荷（下划线键）。 */
interface AttentionCountPayload {
  needs_attention: number;
  needs_attention_online: number;
  unread: number;
}

export async function fetchAttentionCounts(): Promise<AttentionCounts> {
  const r = await api<AttentionCountPayload>(
    "/v1/agent-sessions/attention-count",
  );
  return {
    needsAttention: r.needs_attention,
    needsAttentionOnline: r.needs_attention_online,
    unread: r.unread,
  };
}

/**
 * 共享的那一份计数（`@/lib/rosterFetch`）：外壳随每个页面重新挂上，10 秒内复用上一次
 * 的数，不为一次换页再数一遍。镜像变了的信号作废它——数字只会落后到下一条信号为止。
 */
export const attentionRoster: Roster<AttentionCounts> = createRoster(
  fetchAttentionCounts,
  // 设备上下线会改变 needsAttentionOnline，会话本身一个都没变。
  [AccountChannelMirrorChanged, AccountChannelDevicePresence],
  "roster-attention",
);

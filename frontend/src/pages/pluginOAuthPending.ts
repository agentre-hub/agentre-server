/**
 * 控制台插件 OAuth 登录的同源待完成状态交接：
 * 发起页在打开授权页前按 state 写入 sessionStorage，并可选监听 BroadcastChannel；
 * 回调页（/oauth/plugin/callback）按 state 取回 {fingerprint, pluginSyncId} 并立即消费，
 * 完成 PLUGIN_OAUTH_FINISH 后通过 BroadcastChannel 仅发送状态结果给发起页。
 */

export const PLUGIN_OAUTH_CALLBACK_PATH = "/oauth/plugin/callback";
export const PLUGIN_OAUTH_STORAGE_PREFIX = "agentre:plugin-oauth:";
export const PLUGIN_OAUTH_CHANNEL_NAME = "agentre:plugin-oauth";

/** 默认 OAuth 登录有效期：10 分钟。 */
const DEFAULT_PENDING_TTL_MS = 10 * 60 * 1000;
const BROADCAST_LOOKUP_TIMEOUT_MS = 1200;

export interface PendingPluginOAuth {
  fingerprint: string;
  pluginSyncId: string;
  expiresAt?: number;
}

export type PluginOAuthCompletionStatus =
  "success" | "cancelled" | "expired" | "offline" | "failed";

type ChannelMessage =
  | { type: "lookup"; state: string }
  | { type: "found"; state: string; pending: PendingPluginOAuth }
  | {
      type: "completed";
      state: string;
      status: PluginOAuthCompletionStatus;
    };

function storageKey(state: string): string {
  return `${PLUGIN_OAUTH_STORAGE_PREFIX}${state}`;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

function isValidPending(value: unknown): value is PendingPluginOAuth {
  if (!isRecord(value)) return false;
  if (
    typeof value.fingerprint !== "string" ||
    value.fingerprint.trim() === ""
  ) {
    return false;
  }
  if (
    typeof value.pluginSyncId !== "string" ||
    value.pluginSyncId.trim() === ""
  ) {
    return false;
  }
  if (value.expiresAt !== undefined && typeof value.expiresAt !== "number") {
    return false;
  }
  return true;
}

function isLookupMessage(
  value: unknown,
): value is { type: "lookup"; state: string } {
  return (
    isRecord(value) &&
    value.type === "lookup" &&
    typeof value.state === "string" &&
    value.state.length > 0
  );
}

function isFoundMessage(
  value: unknown,
): value is { type: "found"; state: string; pending: PendingPluginOAuth } {
  return (
    isRecord(value) &&
    value.type === "found" &&
    typeof value.state === "string" &&
    value.state.length > 0 &&
    isValidPending(value.pending)
  );
}

/** 发起页调用：把待完成的 OAuth 登录写入当前标签页的 sessionStorage。 */
export function savePendingPluginOAuth(
  state: string,
  pending: PendingPluginOAuth,
): void {
  if (!state) return;
  const record: PendingPluginOAuth = {
    fingerprint: pending.fingerprint,
    pluginSyncId: pending.pluginSyncId,
    expiresAt: pending.expiresAt ?? Date.now() + DEFAULT_PENDING_TTL_MS,
  };
  try {
    sessionStorage.setItem(storageKey(state), JSON.stringify(record));
  } catch {
    // 隐私模式或存储受限时退回 BroadcastChannel 交接。
  }
}

/**
 * 发起页调用：监听同源 BroadcastChannel，回应回调页对 state 的查询（应对新标签页不继承 sessionStorage 的场景）。
 * 返回取消监听函数。
 */
export function registerPendingPluginOAuthResponder(
  state: string,
  pending: PendingPluginOAuth,
): () => void {
  if (!state || typeof BroadcastChannel === "undefined") {
    return () => {};
  }
  const record: PendingPluginOAuth = {
    fingerprint: pending.fingerprint,
    pluginSyncId: pending.pluginSyncId,
    expiresAt: pending.expiresAt ?? Date.now() + DEFAULT_PENDING_TTL_MS,
  };
  const ch = new BroadcastChannel(PLUGIN_OAUTH_CHANNEL_NAME);
  const onMessage = (event: MessageEvent) => {
    if (isLookupMessage(event.data) && event.data.state === state) {
      ch.postMessage({
        type: "found",
        state,
        pending: record,
      } satisfies ChannelMessage);
    }
  };
  ch.addEventListener("message", onMessage);
  return () => {
    ch.removeEventListener("message", onMessage);
    ch.close();
  };
}

/** 回调页调用：按 state 取回并一次性消费待完成记录；优先读 sessionStorage，找不到再走 BroadcastChannel 询问发起页。 */
export async function resolvePendingPluginOAuth(
  state: string,
): Promise<PendingPluginOAuth | null> {
  if (!state) return null;

  try {
    const key = storageKey(state);
    const raw = sessionStorage.getItem(key);
    if (raw !== null) {
      sessionStorage.removeItem(key);
      const parsed: unknown = JSON.parse(raw);
      if (isValidPending(parsed)) {
        return parsed;
      }
    }
  } catch {
    // 忽略损坏的存储项，继续尝试 BroadcastChannel。
  }

  if (typeof BroadcastChannel === "undefined") {
    return null;
  }

  return new Promise<PendingPluginOAuth | null>((resolve) => {
    const ch = new BroadcastChannel(PLUGIN_OAUTH_CHANNEL_NAME);
    let settled = false;
    const finish = (value: PendingPluginOAuth | null) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      ch.removeEventListener("message", onMessage);
      ch.close();
      resolve(value);
    };
    const onMessage = (event: MessageEvent) => {
      if (isFoundMessage(event.data) && event.data.state === state) {
        finish(event.data.pending);
      }
    };
    const timer = setTimeout(() => finish(null), BROADCAST_LOOKUP_TIMEOUT_MS);
    ch.addEventListener("message", onMessage);
    ch.postMessage({ type: "lookup", state } satisfies ChannelMessage);
  });
}

/** 回调页调用：通过 BroadcastChannel 仅将最终状态通知发起页，不携带原始错误详情。 */
export function notifyPluginOAuthCompleted(
  state: string,
  status: PluginOAuthCompletionStatus,
): void {
  if (!state || typeof BroadcastChannel === "undefined") return;
  try {
    const ch = new BroadcastChannel(PLUGIN_OAUTH_CHANNEL_NAME);
    ch.postMessage({
      type: "completed",
      state,
      status,
    } satisfies ChannelMessage);
    ch.close();
  } catch {
    // 广播失败不影响当前页展示。
  }
}

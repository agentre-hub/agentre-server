/**
 * 对话卡片未发送字段值的本机草稿存储（localStorage）。
 *
 * 网页端的转录行仍使用常量 `TranscriptSessionId = 1`，共享包传入的草稿键因此不含
 * 真实对话号；这里以 `conversationId` 作前缀隔离不同会话，避免滚动离开、切换会话
 * 或刷新后互相覆盖。存储不可用或配额满时静默退回「不持久化」，绝不打断卡片交互。
 */

export const CARD_DRAFT_STORAGE_PREFIX = "agentre:card-draft:";

export function cardDraftStorageKey(
  conversationId: string,
  key: string,
): string {
  return `${CARD_DRAFT_STORAGE_PREFIX}${conversationId}:${key}`;
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

/** 读取指定会话里一张卡片的未发送草稿；不存在、损坏或存储不可用时返回 undefined。 */
export function loadCardDraft(
  conversationId: string,
  key: string,
): Record<string, unknown> | undefined {
  if (!conversationId || !key) return undefined;
  try {
    const raw = localStorage.getItem(cardDraftStorageKey(conversationId, key));
    if (!raw) return undefined;
    const parsed: unknown = JSON.parse(raw);
    return isPlainRecord(parsed) ? { ...parsed } : undefined;
  } catch {
    return undefined;
  }
}

/** 保存或清除指定会话里一张卡片的未发送草稿；传 null 或空对象时移除。 */
export function saveCardDraft(
  conversationId: string,
  key: string,
  values: Record<string, unknown> | null,
): void {
  if (!conversationId || !key) return;
  const storageKey = cardDraftStorageKey(conversationId, key);
  try {
    if (values === null || Object.keys(values).length === 0) {
      localStorage.removeItem(storageKey);
      return;
    }
    localStorage.setItem(storageKey, JSON.stringify(values));
  } catch {
    // 隐私模式或配额满时静默忽略，卡片内存态仍保持正常交互。
  }
}

/** 登出或切换账号时清除本机全部卡片草稿，不动界面偏好等其他 localStorage 键。 */
export function clearAllCardDrafts(): void {
  try {
    const toRemove: string[] = [];
    for (let i = 0; i < localStorage.length; i += 1) {
      const k = localStorage.key(i);
      if (k && k.startsWith(CARD_DRAFT_STORAGE_PREFIX)) {
        toRemove.push(k);
      }
    }
    for (const k of toRemove) {
      localStorage.removeItem(k);
    }
  } catch {
    // 存储不可用时无需清理。
  }
}

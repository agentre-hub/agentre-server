/**
 * 本机草稿存储（localStorage + LRU 上限），委托共享包 `createLocalDraftStore`。
 *
 * 草稿只留在当前浏览器，跨滚动卸载、切会话与刷新恢复；登出或切换账号时经 `clearAllLocalDrafts` 清空。
 */

import {
  createLocalDraftStore,
  LOCAL_DRAFT_STORAGE_PREFIX,
  MAX_LOCAL_DRAFTS,
  type LocalDraftStore,
  type SaveLocalDraftOptions,
} from "@agentre-hub/agentre-ui";

export {
  LOCAL_DRAFT_STORAGE_PREFIX,
  MAX_LOCAL_DRAFTS,
  type LocalDraftStore,
  type SaveLocalDraftOptions,
};

function getBrowserStorage(): Storage | null {
  try {
    return typeof localStorage === "object" && localStorage !== null
      ? localStorage
      : null;
  } catch {
    return null;
  }
}

export const localDraftStore: LocalDraftStore = createLocalDraftStore({
  getStorage: getBrowserStorage,
});

/** 读取一条未发送草稿；不存在、损坏或存储不可用时返回 undefined。 */
export function loadLocalDraft(
  key: string,
): Record<string, unknown> | undefined {
  return localDraftStore.load(key);
}

/** 保存或清除一条未发送草稿；传 null 或空对象时移除。 */
export function saveLocalDraft(
  key: string,
  values: Record<string, unknown> | null,
  options?: SaveLocalDraftOptions,
): void {
  localDraftStore.save(key, values, options);
}

/** 清除所有键以 prefix 开头的草稿，并同步清理 LRU 索引。 */
export function removeLocalDraftsByPrefix(prefix: string): void {
  localDraftStore.removeByPrefix(prefix);
}

/** 登出或切换账号时清除本机全部草稿，不动界面偏好等其他 localStorage 键。 */
export function clearAllLocalDrafts(): void {
  localDraftStore.clearAll();
}

/**
 * 控制台界面插件未发送草稿的本机存储适配器，委托共享包 `createSurfaceDraftsPort`。
 *
 * 控制台转录行使用常量 `TranscriptSessionId = 1`，因此按真实 `conversationId` 隔离不同会话。
 */

import {
  clearSurfaceDraftsByScope,
  createSurfaceDraftsPort,
  formatSurfaceDraftKey,
  type SurfaceDraftsPort,
  type SurfaceIdentity,
} from "@agentre-hub/agentre-ui";

import { localDraftStore } from "@/lib/localDrafts";

export function surfaceDraftKey(
  conversationId: string,
  identity: SurfaceIdentity,
): string {
  return formatSurfaceDraftKey(conversationId, identity);
}

export function createConsoleSurfaceDraftsPort(
  conversationId: string,
): SurfaceDraftsPort {
  return createSurfaceDraftsPort({
    store: localDraftStore,
    scope: conversationId,
  });
}

/** 删除会话时清掉该会话在本机留下的全部界面插件草稿。 */
export function clearConversationSurfaceDrafts(conversationId: string): void {
  clearSurfaceDraftsByScope(localDraftStore, conversationId);
}

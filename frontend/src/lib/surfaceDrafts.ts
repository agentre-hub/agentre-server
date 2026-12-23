/**
 * 控制台界面插件未发送草稿的本机存储适配器，复用 `localDrafts.ts` 的 localStorage + LRU 池。
 *
 * 控制台转录行使用常量 `TranscriptSessionId = 1`，因此按真实 `conversationId` 隔离不同会话。
 */

import {
  MAX_SURFACE_VALUES_BYTES,
  type SurfaceDraftsPort,
  type SurfaceIdentity,
} from "@agentre-hub/agentre-ui";

import {
  loadLocalDraft,
  removeLocalDraftsByPrefix,
  saveLocalDraft,
} from "@/lib/localDrafts";

const SURFACE_DRAFT_PREFIX = "surface:";

function conversationPrefixOf(conversationId: string): string {
  return `${SURFACE_DRAFT_PREFIX}${conversationId}:`;
}

export function surfaceDraftKey(
  conversationId: string,
  identity: SurfaceIdentity,
): string {
  return `${conversationPrefixOf(conversationId)}${identity.message}:${identity.surface}:${identity.index}:${identity.digest}`;
}

export function createConsoleSurfaceDraftsPort(
  conversationId: string,
): SurfaceDraftsPort {
  return {
    load(_sessionId, identity) {
      if (!conversationId) return undefined;
      return loadLocalDraft(surfaceDraftKey(conversationId, identity));
    },
    save(_sessionId, identity, values) {
      if (!conversationId) return;
      saveLocalDraft(surfaceDraftKey(conversationId, identity), values, {
        maxBytes: MAX_SURFACE_VALUES_BYTES,
      });
    },
  };
}

/** 删除会话时清掉该会话在本机留下的全部界面插件草稿。 */
export function clearConversationSurfaceDrafts(conversationId: string): void {
  if (!conversationId) return;
  removeLocalDraftsByPrefix(conversationPrefixOf(conversationId));
}

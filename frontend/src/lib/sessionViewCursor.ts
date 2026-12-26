/**
 * 正在会话详情页打开中的 conversation（引用计数）：这些会话的共享 RelayClient 游标由
 * SessionDetailView 自己接管与补齐，审阅侧的旁路读取不得推进其游标，避免打断转录补齐。
 */
const refs = new Map<string, number>();

/** 声明某条会话正由会话详情页主导共享 RelayClient 游标，返回幂等释放函数。 */
export function retainSessionViewCursor(conversationId: string): () => void {
  const conv = conversationId.trim();
  if (!conv) return () => {};
  refs.set(conv, (refs.get(conv) ?? 0) + 1);
  let released = false;
  return () => {
    if (released) return;
    released = true;
    const next = (refs.get(conv) ?? 0) - 1;
    if (next <= 0) refs.delete(conv);
    else refs.set(conv, next);
  };
}

export const sessionViewOwnsCursor = (conversationId: string): boolean =>
  refs.has(conversationId);

/** 仅单测隔离用。 */
export function resetSessionViewCursors(): void {
  refs.clear();
}

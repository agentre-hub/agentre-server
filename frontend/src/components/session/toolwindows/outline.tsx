import {
  deriveOutline,
  OutlinePanel,
  useVisibleMessageId,
} from "@agentre-hub/agentre-ui";
import type {
  OutlineSource,
  ToolWindowDefinition,
} from "@agentre-hub/agentre-ui";
import { ListTree } from "lucide-react";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";

import type { ConsoleToolWindowSession } from "./session";
import { historyComplete } from "./history";

type OutlineProps = Pick<
  ConsoleToolWindowSession,
  "messages" | "earlier" | "loadEarlier" | "scrollRef" | "scrollToMessage"
>;

function OutlineContent({
  messages,
  earlier,
  loadEarlier,
  scrollRef,
  scrollToMessage,
}: OutlineProps) {
  const visible = useVisibleMessageId(scrollRef);
  // 一问一答都算在那条用户消息头上：高亮停在同一行，直到下一轮进入视野。
  const active = useMemo(() => {
    let turn: number | null = null;
    for (const m of messages) {
      if (m.role === "user") turn = m.id;
      if (String(m.id) === visible) return turn;
    }
    return null;
  }, [messages, visible]);

  const complete = historyComplete(earlier);
  const items = useMemo(() => {
    const all = deriveOutline(messages);
    // 只载入了后面一段时，从 1 数起的轮次是错的。
    return complete ? all : all.map((it) => ({ ...it, turn: undefined }));
  }, [messages, complete]);

  const { hasBefore, loading, failed } = earlier;
  const source = useMemo<OutlineSource>(
    () => ({
      items,
      activeMessageId: active === null ? null : String(active),
      onSelect: (id) => scrollToMessage(Number(id)),
      earlier: hasBefore ? { loading, failed, onLoad: loadEarlier } : undefined,
    }),
    [items, active, scrollToMessage, hasBefore, loading, failed, loadEarlier],
  );
  return <OutlinePanel source={source} />;
}

/** 「大纲」：按轮列出已载入的用户消息，点一条把转录滚过去。只用已保存的会话内容。 */
export function useOutlineWindow({
  messages,
  earlier,
  loadEarlier,
  scrollRef,
  scrollToMessage,
}: ConsoleToolWindowSession): ToolWindowDefinition {
  const { t } = useTranslation();
  return useMemo(
    () => ({
      id: "outline",
      label: t("session.toolWindows.outline"),
      icon: ListTree,
      content: (
        <OutlineContent
          messages={messages}
          earlier={earlier}
          loadEarlier={loadEarlier}
          scrollRef={scrollRef}
          scrollToMessage={scrollToMessage}
        />
      ),
    }),
    [t, messages, earlier, loadEarlier, scrollRef, scrollToMessage],
  );
}

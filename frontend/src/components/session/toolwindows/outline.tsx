import { deriveOutline, OutlinePanel } from "@agentre-hub/agentre-ui";
import type { ToolWindowDefinition } from "@agentre-hub/agentre-ui";
import { ListTree } from "lucide-react";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";

import type { ConsoleToolWindowSession } from "./session";
import { historyComplete } from "./history";

type OutlineProps = Pick<
  ConsoleToolWindowSession,
  "messages" | "scrollToMessage"
> & {
  /** 从对话的开头起全都载入了：轮次才数得对。 */
  complete: boolean;
};

function OutlineContent({ messages, scrollToMessage, complete }: OutlineProps) {
  const source = useMemo(
    () => ({
      items: deriveOutline(messages),
      activeMessageId: null,
      onSelect: (id: string) => scrollToMessage(Number(id)),
    }),
    [messages, scrollToMessage],
  );
  return (
    <div
      data-turns={complete ? "exact" : "partial"}
      // 只载入了后面一段时，从 1 数起的轮次是错的：把「· 第 N 轮」那两格收起来。
      className="flex min-h-0 flex-1 flex-col data-[turns=partial]:[&_[data-testid=outline-time-row]>span:nth-child(2)]:hidden data-[turns=partial]:[&_[data-testid=outline-time-row]>span:nth-child(3)]:hidden"
    >
      <OutlinePanel source={source} />
    </div>
  );
}

/** 「大纲」：按轮列出已载入的用户消息，点一条把转录滚过去。只用已保存的会话内容。 */
export function useOutlineWindow({
  messages,
  scrollToMessage,
  earlier,
}: ConsoleToolWindowSession): ToolWindowDefinition {
  const { t } = useTranslation();
  const complete = historyComplete(earlier);
  return useMemo(
    () => ({
      id: "outline",
      label: t("session.toolWindows.outline"),
      icon: ListTree,
      content: (
        <OutlineContent
          messages={messages}
          scrollToMessage={scrollToMessage}
          complete={complete}
        />
      ),
    }),
    [t, messages, scrollToMessage, complete],
  );
}

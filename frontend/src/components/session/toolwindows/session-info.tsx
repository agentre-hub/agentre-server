import { EventUsageRecorded } from "@agentre-hub/agentre-wire";
import { computeContextUsage, SessionInfoPanel } from "@agentre-hub/agentre-ui";
import type {
  SessionInfoView,
  SessionUsageTotals,
  ToolWindowDefinition,
} from "@agentre-hub/agentre-ui";
import { Info } from "lucide-react";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";

import type { SessionEventFrame } from "@/components/session/transcriptFrame";
import { isConversationId } from "@/lib/conversationId";

import { historyComplete } from "./history";
import type { ConsoleToolWindowSession } from "./session";

/** 会话号是 UUIDv7：前 48 位就是发起端建档那一刻（毫秒）。认不出时返回 null。 */
export function conversationCreatedAt(conversation: string): number | null {
  if (!isConversationId(conversation) || conversation[14] !== "7") return null;
  return parseInt(conversation.slice(0, 8) + conversation.slice(9, 13), 16);
}

/**
 * 执行端账本里这条会话花掉的 token，含子代理。账本的一行恒是一帧，断线补齐可能重送，
 * 按去重号只算一次。一帧都没有（在桌面端本机跑的会话不发这种帧）时返回 null。
 */
export function sessionUsageTotals(
  events: readonly SessionEventFrame[],
): SessionUsageTotals | null {
  const seen = new Set<string>();
  const total = { input: 0, output: 0, cacheHits: 0 };
  let any = false;
  for (const frame of events) {
    const event = frame.event as
      | {
          kind?: string;
          dedupeId?: string;
          inputTokens?: number;
          outputTokens?: number;
          cacheReadTokens?: number;
        }
      | undefined;
    if (event?.kind !== EventUsageRecorded) continue;
    if (event.dedupeId) {
      if (seen.has(event.dedupeId)) continue;
      seen.add(event.dedupeId);
    }
    any = true;
    total.input += event.inputTokens ?? 0;
    total.output += event.outputTokens ?? 0;
    total.cacheHits += event.cacheReadTokens ?? 0;
  }
  return any ? total : null;
}

type SessionInfoProps = Pick<
  ConsoleToolWindowSession,
  "conversation" | "messages" | "events" | "earlier" | "info"
>;

/**
 * 引擎配置、记忆、位置三行不给：server 与设备都没说这条会话钉在哪份引擎配置上、带了哪些
 * 记忆、目录是不是 worktree。
 */
function SessionInfoContent({
  conversation,
  messages,
  events,
  earlier,
  info,
}: SessionInfoProps) {
  const complete = historyComplete(earlier);
  const view = useMemo<SessionInfoView>(
    () => ({
      agent: info.agent && {
        name: info.agent.name,
        color: info.agent.avatar_color,
        iconKey: info.agent.avatar_icon,
      },
      modelLabel: info.modelLabel,
      reasoningEffort: info.reasoningEffort,
      permissionMode: info.permissionMode,
      contextUsage: computeContextUsage(messages, info.contextWindow),
      usage: complete ? sessionUsageTotals(events) : null,
      createdAt: conversationCreatedAt(conversation),
      turns: complete ? messages.filter((m) => m.role === "user").length : null,
      cliSessionId: info.cliSessionId,
    }),
    [conversation, messages, events, complete, info],
  );
  return <SessionInfoPanel view={view} />;
}

/** 「会话信息」：只读的一列事实，取不到的不显示。设备离线照常可用。 */
export function useSessionInfoWindow({
  conversation,
  messages,
  events,
  earlier,
  info,
}: ConsoleToolWindowSession): ToolWindowDefinition {
  const { t } = useTranslation();
  return useMemo(
    () => ({
      id: "sessionInfo",
      label: t("session.toolWindows.sessionInfo"),
      icon: Info,
      content: (
        <SessionInfoContent
          conversation={conversation}
          messages={messages}
          events={events}
          earlier={earlier}
          info={info}
        />
      ),
    }),
    [t, conversation, messages, events, earlier, info],
  );
}

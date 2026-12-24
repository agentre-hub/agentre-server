import { AttentionQueue } from "@agentre-hub/agentre-ui";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate } from "react-router-dom";

import { FailureNotice } from "@/components/console";
import { SessionLine, useNewResults } from "@/components/session/SessionLine";
import type { NewConvAgent } from "@/components/session/newconv/types";
import { useAttentionItems } from "@/hooks/use-attention-items";
import { useNow } from "@/hooks/use-now";
import { useRecentSessions } from "@/hooks/use-recent-sessions";
import { describeFailure } from "@/lib/describeFailure";
import type { DeviceItem } from "@/lib/devices";
import type { ProjectNode } from "@/lib/projects";
import { chatIndexAddress, sessionAddress } from "@/lib/sessionAddress";

const MAX_RESULTS = 3;

/**
 * 对话页没选中对话时，输入框下方的那一块：等你处理的事；确知没有时改为最多三条新结果
 * （规格 2026-12-23「新建对话」）。读取只在 `active` 时进行。
 */
export function IdleAttention({
  active,
  agents,
  projects,
  devices,
}: {
  active: boolean;
  agents: NewConvAgent[];
  projects: ProjectNode[];
  devices: DeviceItem[];
}) {
  const { t } = useTranslation();
  const nav = useNavigate();
  const now = useNow();
  const { search } = useLocation();
  const waiting = useAttentionItems({ active });
  const { items, count, status } = waiting;
  // 处理完的几条要留在原位，列表空了也不拆；一条都没留下时整块由 CSS 收掉。
  const [shown, setShown] = useState(items.length > 0);
  if (items.length > 0 && !shown) setShown(true);

  const nothingWaiting = status === "ready" && items.length === 0;
  const results = useNewResults(
    useRecentSessions(active && nothingWaiting).value,
    { agents, projects, devices },
  ).slice(0, MAX_RESULTS);
  const failure = waiting.conversationsError ?? waiting.reviewsError;

  return (
    <div className="flex flex-col gap-6">
      {shown ? (
        <section className="flex flex-col gap-2 has-[>div:empty]:hidden">
          <h2 className="flex items-baseline gap-2 px-1 text-sm font-semibold">
            {t("chat.newPage.waiting")}
            {count ? (
              <span className="text-xs font-normal text-muted-foreground">
                {count}
              </span>
            ) : null}
          </h2>
          <div>
            <AttentionQueue
              wide
              now={now}
              items={items}
              readOnly={waiting.readOnly}
              onOpen={(item) => {
                const to = waiting.addressOf(item);
                // 打开对话时左列的范围留着。
                const scope = chatIndexAddress(search).slice("/chat".length);
                void nav(to.startsWith("/chat/") ? to + scope : to);
              }}
              onAnswerPermission={waiting.onAnswerPermission}
              onAnswerQuestion={waiting.onAnswerQuestion}
              onRetry={waiting.onRetry}
            />
          </div>
        </section>
      ) : null}
      {failure ? (
        <div
          data-testid="idle-attention-failed"
          className="flex flex-wrap items-center gap-2 px-1 text-xs text-muted-foreground"
        >
          <FailureNotice
            failure={describeFailure(failure, {
              t,
              what: t("chat.newPage.waitingFailedWhat"),
            })}
            onRetry={waiting.reload}
          />
        </div>
      ) : null}
      {nothingWaiting && results.length > 0 ? (
        <section
          aria-label={t("chat.newPage.results")}
          className="flex flex-col gap-1"
        >
          <h2 className="px-1 pb-1 text-sm font-semibold">
            {t("chat.newPage.results")}
          </h2>
          {results.map((result) => (
            <SessionLine
              key={result.id}
              line={result}
              to={sessionAddress(result.id, {}, search)}
              now={now}
            />
          ))}
        </section>
      ) : null}
    </div>
  );
}

import {
  RelationsPanel,
  useRelations,
  type ToolWindowDefinition,
} from "@agentre-hub/agentre-ui";
import { Link2 } from "lucide-react";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";

import { useAccountChannel } from "@/hooks/use-account-channel";
import { AccountChannelSyncVersion } from "@/lib/accountChannel";
import { createRelationsPort } from "@/lib/relationsPort";

import type { ConsoleToolWindowSession } from "./session";

/** 「关联」：本会话关联的看板任务。数据都在账号里，桌面端改了经账号通道跟上。 */
export function useRelationsWindow({
  conversation,
}: ConsoleToolWindowSession): ToolWindowDefinition {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [refreshSignal, setRefreshSignal] = useState(0);
  useAccountChannel([AccountChannelSyncVersion], () =>
    setRefreshSignal((n) => n + 1),
  );

  const port = useMemo(
    () => createRelationsPort(conversation, (to) => void navigate(to)),
    [conversation, navigate],
  );
  const relations = useRelations({
    port,
    scopeKey: conversation,
    refreshSignal,
  });

  return useMemo(
    () => ({
      id: "relations",
      label: t("session.toolWindows.relations"),
      icon: Link2,
      count: relations.count,
      countBadge: false,
      content: (
        // 换会话就是另一份：开着的搜索弹层里是上一条会话的候选，不能留给下一条去点。
        <RelationsPanel key={conversation} port={port} relations={relations} />
      ),
    }),
    [t, conversation, port, relations],
  );
}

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
import {
  AccountChannelMirrorChanged,
  AccountChannelSyncVersion,
} from "@/lib/accountChannel";
import { createRelationsPort } from "@/lib/relationsPort";

import type { ConsoleToolWindowSession } from "./session";

/**
 * 「关联」：看板任务、派发记录、同一份代码上在跑的会话。数据都在账号里，没保存到账号的会话
 * 没有这个窗口。
 */
export function useRelationsWindow({
  conversation,
  savedToAccount,
}: ConsoleToolWindowSession): ToolWindowDefinition[] {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [refreshSignal, setRefreshSignal] = useState(0);

  const port = useMemo(
    () =>
      createRelationsPort(
        conversation,
        (to) => void navigate(to),
        t("chat.untitled"),
      ),
    [conversation, navigate, t],
  );
  const relations = useRelations({
    port,
    scopeKey: conversation,
    enabled: savedToAccount,
    refreshSignal,
  });

  // 关联与派发记录是同步对象；会话的标题、保存与否、在不在跑来自会话镜像，它变得勤，只重取
  // 用得到它的三组。
  useAccountChannel([AccountChannelSyncVersion], () =>
    setRefreshSignal((n) => n + 1),
  );
  useAccountChannel([AccountChannelMirrorChanged], () => {
    relations.reloadGroup("dispatchedBy");
    relations.reloadGroup("dispatched");
    relations.reloadGroup("sharing");
  });

  return useMemo(
    () =>
      savedToAccount
        ? [
            {
              id: "relations",
              label: t("session.toolWindows.relations"),
              icon: Link2,
              count: relations.count,
              countBadge: false,
              content: (
                // 换会话就是另一份：开着的搜索弹层里是上一条会话的候选，不能留给下一条去点。
                <RelationsPanel
                  key={conversation}
                  port={port}
                  relations={relations}
                />
              ),
            },
          ]
        : [],
    [t, savedToAccount, conversation, port, relations],
  );
}

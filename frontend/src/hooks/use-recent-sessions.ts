import { AccountChannelMirrorChanged } from "@agentre-hub/agentre-wire";
import { useState } from "react";

import { useAccountChannel } from "@/hooks/use-account-channel";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { api } from "@/lib/api";
import { createRoster } from "@/lib/rosterFetch";
import type { IndexResponse, MirroredSession } from "@/pages/chat/chatRows";

/** 新结果从最近活动的这么多条里挑（规格「首页 › 新结果」）。 */
const RECENT_LIMIT = 50;

/** 账号里最近活动的对话，不受对话页此刻的筛选与搜索影响。 */
const recentSessionsRoster = createRoster(async (): Promise<
  MirroredSession[]
> => {
  const params = new URLSearchParams({
    axis: "time",
    scope: "time",
    filter: "all",
    limit: String(RECENT_LIMIT),
  });
  const res = await api<IndexResponse>(`/v1/agent-sessions?${params}`);
  return res.items ?? [];
}, [AccountChannelMirrorChanged]);

/** 只在 `active` 时读取；还没读到过是 null。停下时手上那份留着。 */
export function useRecentSessions(active: boolean): MirroredSession[] | null {
  const [rows, setRows] = useState<MirroredSession[] | null>(null);
  const [round, setRound] = useState(0);
  useAccountChannel([AccountChannelMirrorChanged], () =>
    setRound((n) => n + 1),
  );
  useAliveEffect(
    (alive) => {
      if (!active) return;
      recentSessionsRoster
        .fresh()
        .then((next) => {
          if (alive()) setRows(next);
        })
        // 取不到时留着上一份：左列的同一批对话自己会说没取到。
        .catch(() => {});
    },
    [active, round],
  );
  return rows;
}

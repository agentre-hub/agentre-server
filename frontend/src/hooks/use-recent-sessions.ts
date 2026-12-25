import { AccountChannelMirrorChanged } from "@agentre-hub/agentre-wire";

import { useLiveRoster, type LiveRoster } from "@/hooks/use-live-roster";
import { api } from "@/lib/api";
import {
  runningSessionsRoster,
  type SessionScan,
} from "@/lib/attentionSources";
import { createRoster } from "@/lib/rosterFetch";
import type { IndexResponse, MirroredSession } from "@/pages/chat/chatRows";

/** 新结果从最近活动的这么多条里挑（规格「首页 › 新结果」）。 */
const RECENT_LIMIT = 50;

/** 账号里最近活动的对话，不受对话页此刻的筛选与搜索影响。 */
const recentSessionsRoster = createRoster(
  async (): Promise<MirroredSession[]> => {
    const params = new URLSearchParams({
      axis: "time",
      scope: "time",
      filter: "all",
      limit: String(RECENT_LIMIT),
    });
    const res = await api<IndexResponse>(`/v1/agent-sessions?${params}`);
    return res.items ?? [];
  },
  [AccountChannelMirrorChanged],
  "roster-recent-sessions",
);

const SIGNALS = [AccountChannelMirrorChanged];

/** 最近活动的那些；只在 `active` 时读取。 */
export function useRecentSessions(
  active: boolean,
): LiveRoster<MirroredSession[]> {
  return useLiveRoster(recentSessionsRoster, SIGNALS, { active });
}

/** 账号里运行中的那些，含等我的。 */
export function useRunningSessions(): LiveRoster<SessionScan> {
  return useLiveRoster(runningSessionsRoster, SIGNALS);
}

import { AgentAvatar } from "@agentre-hub/agentre-ui";
import { TriangleAlert } from "lucide-react";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";

import type { NewConvAgent } from "@/components/session/newconv/types";
import { attentionReasonOf, attentionPillText } from "@/lib/attentionAdapter";
import { machineLabelLookup, type DeviceItem } from "@/lib/devices";
import type { ProjectNode } from "@/lib/projects";
import { formatRelativeTime } from "@/lib/sessionView";
import { toMirrorRow, type MirroredSession } from "@/pages/chat/chatRows";

export interface NewResult {
  id: string;
  title: string;
  agent: { name: string; color?: string; iconKey?: string };
  projectName?: string;
  deviceName?: string;
  /** 上一轮出错且还没看过；否则是未读。 */
  failed: boolean;
  updatedAt: number;
}

/** 从最近活动的对话里挑新结果：出错且没看过的在前，再是未读的，各按时间倒序。 */
export function useNewResults(
  sessions: readonly MirroredSession[] | null,
  names: {
    agents: readonly NewConvAgent[];
    projects: readonly ProjectNode[];
    devices: DeviceItem[];
  },
): NewResult[] {
  const { t } = useTranslation();
  const { agents, projects, devices } = names;
  return useMemo(() => {
    const byFingerprint = new Map(devices.map((d) => [d.fingerprint, d]));
    const labels = machineLabelLookup(devices);
    return (sessions ?? [])
      .flatMap((s): NewResult[] => {
        const row = toMirrorRow(s, byFingerprint, t);
        const reason = attentionReasonOf(row);
        if (reason !== "error" && reason !== "unread") return [];
        const agent = agents.find((a) => a.sync_id === row.agentSyncId);
        return [
          {
            id: row.conversationId,
            title: row.title,
            agent: {
              name: agent?.name ?? t("sessionIndex.group.unnamedAgent"),
              color: agent?.avatar_color,
              iconKey: agent?.avatar_icon,
            },
            projectName: projects.find((p) => p.syncId === row.projectSyncId)
              ?.name,
            deviceName: labels.byFingerprint(row.machineFingerprint)?.name,
            failed: reason === "error",
            updatedAt: row.updatedAt,
          },
        ];
      })
      .sort(
        (a, b) =>
          Number(b.failed) - Number(a.failed) || b.updatedAt - a.updatedAt,
      );
  }, [sessions, agents, projects, devices, t]);
}

/** 新结果的一行：标题、Agent · 项目 · 设备与时间；出错的写明。 */
export function NewResultRow({
  result,
  to,
}: {
  result: NewResult;
  to: string;
}) {
  const { i18n } = useTranslation();
  const where = [result.agent.name, result.projectName, result.deviceName]
    .filter(Boolean)
    .join(" · ");
  const failedLabel = attentionPillText("error");
  return (
    <Link
      to={to}
      className="flex min-h-12 min-w-0 items-center gap-3 rounded-xl px-4 py-1.5 outline-none hover:bg-field-fill focus-visible:focus-outline-inset"
    >
      <AgentAvatar
        name={result.agent.name}
        color={result.agent.color}
        iconKey={result.agent.iconKey}
        size="sm"
      />
      <span className="min-w-0 flex-1">
        <span className="block truncate text-sm">{result.title}</span>
        <span className="block truncate text-xs text-muted-foreground">
          {where}
        </span>
      </span>
      {result.failed ? (
        <span className="flex shrink-0 items-center gap-1 text-xs text-destructive-text">
          <TriangleAlert className="size-3.5" aria-hidden="true" />
          {failedLabel}
        </span>
      ) : null}
      <span className="shrink-0 text-xs text-muted-foreground">
        {formatRelativeTime(result.updatedAt, i18n.language)}
      </span>
    </Link>
  );
}

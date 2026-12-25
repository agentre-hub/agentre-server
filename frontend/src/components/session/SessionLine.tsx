import {
  AgentAvatar,
  StatusMark,
  formatRelativeTime,
  useUiTranslation,
} from "@agentre-hub/agentre-ui";
import { TriangleAlert } from "lucide-react";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";

import type { NewConvAgent } from "@/components/session/newconv/types";
import { attentionPillText, attentionReasonOf } from "@/lib/attentionAdapter";
import { machineLabelLookup, type DeviceItem } from "@/lib/devices";
import type { ProjectNode } from "@/lib/projects";
import { toMirrorRow, type MirroredSession } from "@/pages/chat/chatRows";

/** 新结果、进行中与最近对话的一条对话。 */
export interface SessionLineView {
  id: string;
  title: string;
  agent: { name: string; color?: string; iconKey?: string };
  projectName?: string;
  deviceName?: string;
  /** `failed` = 上一轮出错且还没看过；`seen` = 看过了、没在跑。 */
  state: "failed" | "unread" | "running" | "seen";
  updatedAt: number;
}

export interface SessionNames {
  agents: readonly NewConvAgent[];
  projects: readonly ProjectNode[];
  devices: DeviceItem[];
}

const STATE_OF: Partial<Record<string, SessionLineView["state"]>> = {
  error: "failed",
  unread: "unread",
  running: "running",
  bg_running: "running",
};

function useSessionLines(
  sessions: readonly MirroredSession[] | null,
  { agents, projects, devices }: SessionNames,
): SessionLineView[] {
  const { t } = useTranslation();
  return useMemo(() => {
    const byFingerprint = new Map(devices.map((d) => [d.fingerprint, d]));
    const labels = machineLabelLookup(devices);
    return (sessions ?? [])
      .flatMap((s): SessionLineView[] => {
        const row = toMirrorRow(s, byFingerprint, t);
        const reason = attentionReasonOf(row);
        const state = reason === null ? "seen" : STATE_OF[reason];
        if (!state) return [];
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
            state,
            updatedAt: row.updatedAt,
          },
        ];
      })
      .sort((a, b) => b.updatedAt - a.updatedAt);
  }, [sessions, agents, projects, devices, t]);
}

/** 新结果：出错且没看过的，以及未读的，按活动时间倒序。 */
export function useNewResults(
  sessions: readonly MirroredSession[] | null,
  names: SessionNames,
): SessionLineView[] {
  const lines = useSessionLines(sessions, names);
  return useMemo(
    () => lines.filter((l) => l.state === "failed" || l.state === "unread"),
    [lines],
  );
}

/** 最近对话：看过的、没在跑也不在等我的，按活动时间倒序。 */
export function useSeenLines(
  sessions: readonly MirroredSession[] | null,
  names: SessionNames,
): SessionLineView[] {
  const lines = useSessionLines(sessions, names);
  return useMemo(() => lines.filter((l) => l.state === "seen"), [lines]);
}

/** 进行中：在跑或后台仍有 Agent 在工作、又不在等我的。 */
export function useRunningLines(
  sessions: readonly MirroredSession[] | null,
  names: SessionNames,
): SessionLineView[] {
  const lines = useSessionLines(sessions, names);
  return useMemo(() => lines.filter((l) => l.state === "running"), [lines]);
}

/**
 * 一行：标题、Agent · 项目 · 设备、状态与时间。`compact`（手机）只留标题，与时间或
 * 状态二者之一。
 */
export function SessionLine({
  line,
  to,
  linkState,
  compact = false,
  now,
}: {
  line: SessionLineView;
  to: string;
  linkState?: unknown;
  compact?: boolean;
  /** 「几分钟前」从这一刻算；不给就用挂上来的那一刻。 */
  now?: number;
}) {
  // 与待处理卡片同一份写法，两处摆在一屏上。
  const { t } = useUiTranslation();
  const [mountedAt] = useState(Date.now);
  const where = [line.agent.name, line.projectName, line.deviceName]
    .filter(Boolean)
    .join(" · ");
  const failedLabel = attentionPillText("error");
  const status =
    line.state === "failed" ? (
      <span className="flex shrink-0 items-center gap-1 text-xs text-destructive-text">
        <TriangleAlert className="size-3.5" aria-hidden="true" />
        {failedLabel}
      </span>
    ) : line.state === "running" ? (
      <StatusMark state="running" className="shrink-0" />
    ) : null;
  return (
    <Link
      to={to}
      state={linkState}
      className="flex min-h-12 min-w-0 items-center gap-3 rounded-xl px-4 py-1.5 outline-none hover:bg-field-fill focus-visible:focus-outline-inset"
    >
      <AgentAvatar
        name={line.agent.name}
        color={line.agent.color}
        iconKey={line.agent.iconKey}
        size="sm"
      />
      <span className="min-w-0 flex-1">
        <span className="block truncate text-sm">{line.title}</span>
        {compact ? null : (
          <span className="block truncate text-xs text-muted-foreground">
            {where}
          </span>
        )}
      </span>
      {status}
      {compact && status ? null : (
        <span className="shrink-0 text-xs text-muted-foreground">
          {formatRelativeTime(line.updatedAt, now ?? mountedAt, t)}
        </span>
      )}
    </Link>
  );
}

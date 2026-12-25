/**
 * 「关联」工具窗的控制台端口：本会话关联的看板任务，读写都走 server，设备离线照常可用。
 *
 * 任务一律用同步标识（`sync_id`）指代；桌面端本机的任务编号不下发，所以不给
 * `displayNumber`。派发记录与「同一份代码上在跑」还没有来源，那三组恒为空——面板对空组
 * 整组不显示。
 */
import type { RelationsPort } from "@agentre-hub/agentre-ui";

import { api } from "@/lib/api";
import type { OrgWriteResponse } from "@/lib/issues";
import { sessionAddress } from "@/lib/sessionAddress";

const BASE = "/v1/workspace/session-issues";

interface SessionIssueItem {
  sync_id: string;
  title: string;
  stage: string;
  other_session_count: number;
}

interface SessionIssueCandidateItem {
  sync_id: string;
  title: string;
  stage: string;
  linked: boolean;
}

export function createRelationsPort(
  conversationId: string,
  navigate: (to: string) => void,
): RelationsPort {
  const query = (extra: Record<string, string> = {}) =>
    new URLSearchParams({ conversation_id: conversationId, ...extra });
  const write = <T>(path: string, fields: Record<string, string>) =>
    api<T>(path, {
      method: "POST",
      body: JSON.stringify({ conversation_id: conversationId, ...fields }),
    });

  return {
    async listTasks() {
      const { issues } = await api<{ issues: SessionIssueItem[] }>(
        `${BASE}?${query()}`,
      );
      return issues.map((i) => ({
        id: i.sync_id,
        title: i.title,
        stage: i.stage,
        otherSessionCount: i.other_session_count,
      }));
    },
    listDispatchedBy: async () => [],
    listDispatched: async () => [],
    listSharing: async () => [],

    openTask: (taskId) =>
      navigate(`/issues?task=${encodeURIComponent(taskId)}`),
    openSession: (sessionId) => navigate(sessionAddress(sessionId)),

    async searchTasks(keyword) {
      const { issues } = await api<{ issues: SessionIssueCandidateItem[] }>(
        `${BASE}/candidates?${query({ keyword })}`,
      );
      return issues.map((i) => ({
        id: i.sync_id,
        title: i.title,
        stage: i.stage,
        linked: i.linked,
      }));
    },
    async linkTask(taskId) {
      await write<OrgWriteResponse>(BASE, { issue_sync_id: taskId });
    },
    async createLinkedTask(title) {
      await write<OrgWriteResponse>(`${BASE}/create`, { title });
    },
    async unlinkTask(taskId) {
      await write<unknown>(`${BASE}/delete`, { issue_sync_id: taskId });
    },
  };
}

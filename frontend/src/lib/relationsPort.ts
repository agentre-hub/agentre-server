/**
 * 「关联」工具窗的控制台端口：看板任务、派发记录与同一份代码上在跑的会话，都走 server，
 * 设备离线照常可用。
 *
 * 任务一律用同步标识（`sync_id`）指代；桌面端本机的任务编号不下发，所以不给
 * `displayNumber`。被派发的会话是不是隔离的也不给：面板对隔离的那一行展开最后一条回复，
 * 而控制台没有这份内容。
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

/** 对方没有保存在当前账号里时，没有 `conversation_id` 与 `title`。 */
interface SessionDispatchItem {
  sync_id: string;
  conversation_id?: string;
  title?: string;
  agent_name?: string;
  method: string;
  status: string;
  started_at: number;
  duration_ms: number;
}

interface SessionRelationsResponse {
  dispatched_by: SessionDispatchItem[];
  dispatched: SessionDispatchItem[];
  sharing: {
    conversation_id: string;
    title?: string;
    agent_name?: string;
    status: string;
  }[];
}

/** `untitled`：对方保存了、只是还没有标题时显示的名字。 */
export function createRelationsPort(
  conversationId: string,
  navigate: (to: string) => void,
  untitled: string,
): RelationsPort {
  const query = (extra: Record<string, string> = {}) =>
    new URLSearchParams({ conversation_id: conversationId, ...extra });
  const write = <T>(path: string, fields: Record<string, string>) =>
    api<T>(path, {
      method: "POST",
      body: JSON.stringify({ conversation_id: conversationId, ...fields }),
    });

  // 面板同一刻分三次来要，server 一次答完。只并这一刻的：在途的那次可能问在变化之前，之后的
  // 刷新不能复用它。
  let batch: Promise<SessionRelationsResponse> | null = null;
  const fetchRelations = () =>
    (batch ??= Promise.resolve().then(() => {
      batch = null;
      return api<SessionRelationsResponse>(
        `/v1/workspace/session-relations?${query()}`,
      );
    }));
  const dispatch = (d: SessionDispatchItem) => ({
    dispatchId: d.sync_id,
    sessionId: d.conversation_id,
    title: d.conversation_id ? d.title || untitled : "",
    agentName: d.agent_name,
    method: d.method,
    createdAt: d.started_at,
    savedToAccount: Boolean(d.conversation_id),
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
    async listDispatchedBy() {
      return (await fetchRelations()).dispatched_by.map(dispatch);
    },
    async listDispatched() {
      return (await fetchRelations()).dispatched.map((d) => ({
        ...dispatch(d),
        status: d.status,
        durationMs: d.duration_ms,
      }));
    },
    async listSharing() {
      return (await fetchRelations()).sharing.map((s) => ({
        sessionId: s.conversation_id,
        title: s.title || untitled,
        agentName: s.agent_name,
        status: s.status,
      }));
    },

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

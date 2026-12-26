import {
  rpcMethods,
  sessionListFromProtobuf,
  type SessionSummary,
} from "@agentre-hub/agentre-wire";
import { useCallback, useLayoutEffect, useRef, type RefObject } from "react";

import type { RelayClient } from "@/lib/relayClient";

/** 答复回来后这么久之内再要目录，直接用它：接连打开几个窗口只问一次。 */
const REUSE_MS = 2_000;

interface Target {
  sid: string;
  /** 连着的中继；没连上是 null。 */
  client: RelayClient | null;
  /** 看着几轮跑完了：又跑完一轮，之前问的就不算数。 */
  epoch: number;
}

interface Query extends Target {
  /** 发问那一刻看到开始过几轮。 */
  turnsStarted: number;
  answer: Promise<SessionSummary | null>;
  /** 还没答是 null。 */
  answeredAt: number | null;
}

export interface SummaryQuery {
  /** 问执行端要这条会话的摘要；清单里没有它时是 null，问不到时抛错。 */
  askSummary: () => Promise<SessionSummary | null>;
  /**
   * 会话此刻的目录：先重问一次执行端，没连上或问不到时是手上那个。桌面端改了项目的本机
   * 路径不会通知过来，空闲的会话全靠取数之前这一问。
   */
  refreshCwd: () => Promise<string>;
  /**
   * 会话的发起端：设备按 (发起端, 会话) 认会话，桌面端、命令行发起的要点名。空串 = 这个
   * 浏览器自己发起的。发起端不会变，问到过就不再问。
   */
  askOrigin: () => Promise<string>;
}

const originOf = (summary: SessionSummary | null) =>
  summary?.peerFingerprint?.trim() ?? "";

/**
 * 重问会话摘要。会话页（打开、重连、每轮结束）与读目录的窗口共用：正在问的、刚问到的只有
 * 一份；答复不按发问的次序回来时，目录以后问的为准。
 */
export function useSummaryQuery({
  sid,
  client,
  epoch,
  turnsStartedRef,
  cwd,
  onCwd,
}: Target & {
  /** 看着几轮开始了：之前问的说不出新的这一轮在不在跑，不能再用。 */
  turnsStartedRef: RefObject<number>;
  cwd: string;
  /** 重问得到的目录；只会是眼下这条会话的。 */
  onCwd: (cwd: string) => void;
}): SummaryQuery {
  const now = useRef({ sid, client, epoch, cwd, onCwd });
  const last = useRef<Query | null>(null);
  const issued = useRef(0);
  const newest = useRef({ sid: "", order: 0, cwd: "", origin: "" });

  // 窗口在自己的 effect 里取数，那时已经要读到这一次渲染的会话与连接。
  useLayoutEffect(() => {
    // 断过线：之前那一份不算刚问到的，哪怕接回来的是同一个客户端。
    if (client !== now.current.client) last.current = null;
    now.current = { sid, client, epoch, cwd, onCwd };
  });

  const askSummary = useCallback(() => {
    const { sid, client, epoch } = now.current;
    if (!client) return Promise.reject(new Error("not connected"));
    const turnsStarted = turnsStartedRef.current;
    const prev = last.current;
    if (
      prev?.sid === sid &&
      prev.epoch === epoch &&
      prev.turnsStarted === turnsStarted &&
      (prev.answeredAt === null || Date.now() - prev.answeredAt < REUSE_MS)
    )
      return prev.answer;

    const order = ++issued.current;
    const read = async () => {
      // 点名要这一条，而不是把整台机器的清单翻一遍去找它：那台机器上可能有几千条对话。
      const raw = await client.request(rpcMethods.sessionList, {
        conversationIds: [sid],
      });
      query.answeredAt = Date.now();
      const summary =
        sessionListFromProtobuf(raw).sessions.find(
          (s) => s.conversationId === sid,
        ) ?? null;
      if (!summary) return null;
      if (newest.current.sid === sid && newest.current.order > order)
        return { ...summary, cwd: newest.current.cwd };
      newest.current = {
        sid,
        order,
        cwd: summary.cwd ?? "",
        origin: originOf(summary),
      };
      return summary;
    };
    const query: Query = {
      sid,
      client,
      epoch,
      turnsStarted,
      answeredAt: null,
      answer: read(),
    };
    last.current = query;
    query.answer.catch(() => {
      if (last.current === query) last.current = null;
    });
    return query.answer;
  }, [turnsStartedRef]);

  const refreshCwd = useCallback(async () => {
    const asked = now.current;
    if (!asked.client) return asked.cwd;
    const summary = await askSummary().catch(() => null);
    if (!summary) return asked.cwd;
    const fresh = summary.cwd ?? "";
    if (now.current.sid === asked.sid && now.current.client === asked.client)
      now.current.onCwd(fresh);
    return fresh;
  }, [askSummary]);

  const askOrigin = useCallback(async () => {
    if (newest.current.sid === now.current.sid) return newest.current.origin;
    return originOf(await askSummary());
  }, [askSummary]);

  return { askSummary, refreshCwd, askOrigin };
}

import { useEffect, useMemo, useSyncExternalStore } from "react";
import { useTranslation } from "react-i18next";

import {
  AGENTRE_UI_NAMESPACE,
  type AttentionItem,
  type AttentionQueueProps,
} from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";

import { useAccountChannel } from "@/hooks/use-account-channel";
import { useMe } from "@/hooks/use-me";
import { useRetryOnRecovery } from "@/hooks/use-retry-on-recovery";
import {
  AccountChannelDevicePresence,
  AccountChannelMirrorChanged,
  AccountChannelSyncVersion,
} from "@/lib/accountChannel";
import {
  AttentionFeed,
  type AttentionEntry,
  type AttentionStatus,
  type AttentionView,
} from "@/lib/attentionFeed";
import { reviewsNeedingMeRoster } from "@/lib/attentionSources";
import { wireAnswers } from "@/lib/decisionRequests";
import { machineLabelLookup } from "@/lib/devices";
import {
  resolveOriginDeviceFingerprint,
  subscribeReviewLiveWaitingChanges,
} from "@/lib/reviews";
import { sessionAddress } from "@/lib/sessionAddress";
import { sessionTitle } from "@/lib/sessionView";

/** 直接喂给 `AttentionQueue` 的那几格，加上页面写标题与失败说明要的。 */
export interface AttentionItemsState extends Required<
  Pick<
    AttentionQueueProps,
    "readOnly" | "onAnswerPermission" | "onAnswerQuestion" | "onRetry"
  >
> {
  items: AttentionItem[];
  /** 「N 件事等你」的 N；null = 说不准，不写数字。 */
  count: number | null;
  /** 还有没列出来的：给「全部」。 */
  hasMore: boolean;
  status: AttentionStatus;
  conversationsError: unknown;
  reviewsError: unknown;
  reload(): void;
  /** 打开这件事要去的地址。 */
  addressOf(item: AttentionItem): string;
}

type Translate = (key: string, opts?: Record<string, unknown>) => string;

/**
 * 待处理卡片要的全部数据：等我的对话与审阅、每件等的是什么、怎么提交。
 *
 * 只在 `active` 且页面可见时读取；停下时已经摆出来的留着，在飞的作废。
 */
export function useAttentionItems({
  active,
}: {
  active: boolean;
}): AttentionItemsState {
  const { t } = useTranslation();
  const { me } = useMe();
  const account = me?.user_id ?? null;
  const feed = useMemo(() => new AttentionFeed(account), [account]);
  const view = useSyncExternalStore(feed.subscribe, feed.getView);
  const visible = useSyncExternalStore(subscribeVisibility, pageVisible);
  const reading = active && visible;

  useEffect(() => {
    if (!reading) return;
    feed.start();
    return () => feed.stop();
  }, [feed, reading]);

  useAccountChannel(
    [AccountChannelMirrorChanged, AccountChannelDevicePresence],
    () => feed.wake("conversations"),
  );
  useAccountChannel(
    [
      AccountChannelSyncVersion,
      AccountChannelMirrorChanged,
      AccountChannelDevicePresence,
    ],
    () => feed.wake("reviews"),
  );
  useAccountChannel([AccountChannelSyncVersion], () => feed.wake("names"));
  // 只在桌面端的会话没有账号信号，见 use-nav-counts 同一处。
  useEffect(
    () =>
      subscribeReviewLiveWaitingChanges(() => {
        reviewsNeedingMeRoster.invalidate();
        feed.wake("reviews");
      }),
    [feed],
  );
  useRetryOnRecovery(view.conversationsError ?? view.reviewsError, feed.reload);

  const items = useMemo(() => toItems(view, t), [view, t]);
  const ports = useMemo(
    () => ({
      reload: feed.reload,
      onRetry: (item: AttentionItem) => feed.retry(item.id),
      onAnswerPermission: ((item, input) =>
        feed.answer(item.id, input.requestId, (client, target) =>
          client.request(rpcMethods.runtimeSubmitToolPermission, {
            ...target,
            ...input,
          }),
        )) satisfies AttentionQueueProps["onAnswerPermission"],
      onAnswerQuestion: ((item, input) =>
        feed.answer(item.id, input.requestId, (client, target) =>
          client.request(rpcMethods.runtimeSubmitAnswer, {
            ...target,
            requestId: input.requestId,
            answers: wireAnswers(input.answers),
            skipped: false,
          }),
        )) satisfies AttentionQueueProps["onAnswerQuestion"],
    }),
    [feed],
  );

  return {
    items,
    count: view.count,
    hasMore: view.hasMore,
    status: view.status,
    readOnly: view.readOnly,
    conversationsError: view.conversationsError,
    reviewsError: view.reviewsError,
    addressOf,
    ...ports,
  };
}

function pageVisible(): boolean {
  return document.visibilityState !== "hidden";
}

function subscribeVisibility(notify: () => void): () => void {
  document.addEventListener("visibilitychange", notify);
  return () => document.removeEventListener("visibilitychange", notify);
}

/** 处理过、已经撤下的那一行仍能点开，所以只看 id，不回头查列表。 */
function addressOf(item: AttentionItem): string {
  const at = item.id.indexOf(":");
  const id = item.id.slice(at + 1);
  return item.id.slice(0, at) === "review"
    ? `/reviews/${encodeURIComponent(id)}`
    : sessionAddress(id);
}

/** 把事实配上名字与文案。 */
function toItems(view: AttentionView, t: Translate): AttentionItem[] {
  const agents = new Map(view.agents.map((a) => [a.sync_id, a]));
  const projects = new Map(view.projects.map((p) => [p.syncId, p.name]));
  const devices = machineLabelLookup(view.devices);

  const agentOf = (syncId: string | undefined): AttentionItem["agent"] => {
    const agent = syncId ? agents.get(syncId) : undefined;
    if (!agent) return { name: t("sessionIndex.group.unnamedAgent") };
    return {
      name: agent.name,
      ...(agent.avatar_color ? { color: agent.avatar_color } : {}),
      ...(agent.avatar_icon ? { iconKey: agent.avatar_icon } : {}),
    };
  };
  const placeOf = (projectId?: string, fingerprint?: string) => {
    const projectName = projectId ? projects.get(projectId) : undefined;
    const deviceName = fingerprint
      ? devices.byFingerprint(fingerprint)?.name
      : undefined;
    return {
      ...(projectName ? { projectName } : {}),
      ...(deviceName ? { deviceName } : {}),
    };
  };

  return view.entries.map((entry: AttentionEntry): AttentionItem => {
    if (entry.kind === "conversation") {
      const s = entry.session;
      return {
        id: entry.id,
        title: sessionTitle(
          {
            title: s.title,
            backendType: s.backend_type,
            lifecycleState: s.lifecycle_state ?? "",
          },
          t,
        ),
        agent: agentOf(s.agent_sync_id),
        ...placeOf(s.project_sync_id, s.device_fingerprint),
        since: s.last_message_at ?? 0,
        detail: entry.detail,
      };
    }
    const r = entry.review;
    return {
      id: entry.id,
      title: r.title,
      agent: r.origin_agent_sync_id
        ? agentOf(r.origin_agent_sync_id)
        : { name: t("review.me", { ns: AGENTRE_UI_NAMESPACE }) },
      ...placeOf(r.project_sync_id, resolveOriginDeviceFingerprint(r)),
      since: r.updatetime,
      detail: entry.detail,
    };
  });
}

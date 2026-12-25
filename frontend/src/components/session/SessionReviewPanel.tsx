/**
 * 对话侧边的「审阅」工具窗在控制台这一侧的装配层。
 *
 * 面板本身在共享包里（`ReviewSidePanel`）；这里只做宿主的事：手机上占满一屏的那一层、
 * 图标圆点、「整理成审阅」那颗按钮此刻能不能按与在不在整理中、以及对话里那条审阅消息
 * 指的是哪一份审阅。桌面摆在右侧栏里，开关与定位见 toolwindows/review.tsx。
 */
import { ArrowLeft } from "lucide-react";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";

import {
  collectWorkConversations,
  hasConversationNeedsMeReview,
  ReviewSidePanel,
  reviewsForConversation,
  useTheme,
  type ArrangeReviewState,
  type LiveSessionsMap,
  type ParsedReviewMessage,
  type ReviewPorts,
  type ReviewSideFocusTarget,
  type ReviewSummary,
} from "@agentre-hub/agentre-ui";

import {
  reviewAddress,
  ReviewHost,
  useReviewNav,
} from "@/components/reviews/ReviewHost";
import type { SendMessageOutcome } from "@/components/session/useSessionSend";
import { describeFailure } from "@/lib/describeFailure";
import {
  arrangeSent,
  beginArrange,
  endArrange,
  isArranging,
  subscribeArranging,
} from "@/lib/reviewArrange";
import {
  arrangeReviewPrompt,
  fetchReviewDetail,
  retainSessionViewCursor,
  reviewListRoster,
  toMinimalWorkSummary,
} from "@/lib/reviews";

const NO_LIVE: LiveSessionsMap = {};

function useIsArranging(conversation: string): boolean {
  return useSyncExternalStore(subscribeArranging, () =>
    isArranging(conversation),
  );
}

/**
 * 这条会话的审阅：有没有、有没有在等我的。
 *
 * 列表只取最小的那一份（`toMinimalWorkSummary`）：侧边默认收着，为一颗圆点去取项目、
 * Agent、设备、仓库四张表不值得。实时状态走端口的 `subscribeLive`，不轮询。
 */
export function useConversationReviews(
  conversation: string,
  ports: ReviewPorts,
): { hasReviews: boolean; needsMe: boolean } {
  const [reviews, setReviews] = useState<ReviewSummary[]>([]);
  const [live, setLive] = useState<LiveSessionsMap>(NO_LIVE);
  const arranging = useIsArranging(conversation);

  useEffect(() => {
    if (!conversation) return;
    return retainSessionViewCursor(conversation);
  }, [conversation]);

  useEffect(() => {
    let latest = 0;
    const refresh = () => {
      const turn = ++latest;
      reviewListRoster.get().then(
        (res) => {
          if (turn === latest)
            setReviews((res.items ?? []).map(toMinimalWorkSummary));
        },
        () => {
          // 取不到就留着上一份：侧边打开时面板自己会说明失败。
        },
      );
    };
    refresh();
    const off = ports.subscribe(refresh);
    return () => {
      latest = -1;
      off();
    };
  }, [ports]);

  const matched = useMemo(
    () => reviewsForConversation(reviews, conversation),
    [reviews, conversation],
  );
  const hasReviews = matched.length > 0;

  useEffect(() => {
    if (hasReviews) endArrange(conversation);
  }, [hasReviews, conversation]);

  // 整理中也要盯着这条会话：轮末那一帧漏看时，靠查到它空闲来收尾（见 reviewArrange）。
  const watchedKey = useMemo(() => {
    const watched = new Set(
      matched.flatMap((r) => collectWorkConversations(r)),
    );
    if (arranging) watched.add(conversation);
    return [...watched].join("\0");
  }, [matched, arranging, conversation]);

  useEffect(() => {
    if (!watchedKey || !ports.liveSessions) return;
    const watched = watchedKey.split("\0");
    const load = ports.liveSessions;
    let alive = true;
    const refresh = () => {
      void Promise.resolve(load(watched)).then((map) => {
        if (alive) setLive(map);
      });
    };
    refresh();
    const off = ports.subscribeLive?.(watched, refresh);
    return () => {
      alive = false;
      off?.();
    };
  }, [watchedKey, ports]);

  const needsMe = useMemo(
    () => hasConversationNeedsMeReview(matched, conversation, live),
    [matched, conversation, live],
  );
  return { hasReviews, needsMe };
}

/** 会话能不能按「整理成审阅」要看的那几样。 */
export interface ArrangeContext {
  /** 承载设备已从账号移除。 */
  removed: boolean;
  /** 此刻就发得出去：连上了，执行端的会话摘要也到了。 */
  ready: boolean;
  backendType?: string;
  /** 引擎配置的沙箱档，只有 Codex 有。 */
  sandbox?: string;
}

/**
 * 「整理成审阅」那颗按钮的状态。
 *
 * 跑不了 agrctl 的判据与桌面端 `chat_svc.CanBackendRunAgrctl` 逐条一致：那边由 Go 判，
 * 控制台手上是同一份引擎配置。权限模式（含计划模式）不在其内，两端都照发。
 */
export function useArrangeReview({
  conversation,
  context,
  agentName,
  sendNow,
  onFocusMessage,
}: {
  conversation: string;
  context: ArrangeContext;
  agentName?: string;
  sendNow: (text: string) => Promise<SendMessageOutcome>;
  onFocusMessage: () => void;
}): ArrangeReviewState {
  const { t } = useTranslation();
  const arranging = useIsArranging(conversation);
  /** 按会话记：换到别的会话再回来，失败仍说在它自己的按钮下面。 */
  const [failure, setFailure] = useState<{
    conversation: string;
    message: string;
  } | null>(null);

  // 取文案要一个往返，回来时要用那一刻的发送（连接可能已经换过），并认得出人走没走。
  const currentRef = useRef<{
    conversation: string;
    sendNow: typeof sendNow;
  } | null>(null);
  useEffect(() => {
    currentRef.current = { conversation, sendNow };
    return () => {
      currentRef.current = null;
    };
  }, [conversation, sendNow]);

  const onArrange = useCallback(() => {
    if (!beginArrange(conversation)) return;
    setFailure(null);
    const fail = (message: string) => {
      endArrange(conversation);
      setFailure({ conversation, message });
    };
    const describe = (err: unknown) =>
      describeFailure(err, { t, what: t("reviews.side.arrangeFailed") })
        .message;
    void (async () => {
      let text: string;
      try {
        ({ text } = await arrangeReviewPrompt(conversation));
      } catch (err) {
        fail(describe(err));
        return;
      }
      const current = currentRef.current;
      // 人已经去了别的会话：此刻的发送属于那一条，不能拿它发。
      const outcome: SendMessageOutcome =
        current?.conversation === conversation
          ? await current.sendNow(text)
          : { ok: false };
      if (outcome.ok) {
        arrangeSent(conversation, outcome.queuedId);
        return;
      }
      fail(
        outcome.detail ||
          (outcome.error === undefined
            ? t("reviews.side.arrangeFailed")
            : describe(outcome.error)),
      );
    })();
  }, [conversation, t]);

  // 已经发出去的不受连接起落影响：断线几秒不代表 agent 停了。设备被移除则等不到下文了。
  if (arranging && !context.removed)
    return { state: "arranging", agentName, onFocusMessage };
  const reason = unavailableReason(context, t);
  if (reason) return { state: "unavailable", reason };
  return {
    state: "idle",
    onArrange,
    error: failure?.conversation === conversation ? failure.message : undefined,
  };
}

function unavailableReason(
  { removed, ready, backendType, sandbox }: ArrangeContext,
  t: (key: string) => string,
): string | null {
  if (removed) return t("reviews.side.arrangeUnavailable.removed");
  switch (backendType) {
    case "builtin":
      return t("reviews.side.arrangeUnavailable.builtin");
    case "codex":
      if (sandbox?.trim() === "read-only")
        return t("reviews.side.arrangeUnavailable.codexReadOnly");
      break;
    // 还不知道是哪个后端（摘要没到）：由下面的 ready 说。
    case undefined:
    case "":
    case "claudecode":
    case "piagent":
      break;
    default:
      return t("reviews.side.arrangeUnavailable.unsupported");
  }
  return ready ? null : t("reviews.side.arrangeUnavailable.offline");
}

/** 一条审阅消息指的是什么。`inConversation` 为假 = 侧边里没有这一份，要去审阅模块。 */
export interface ReviewMessageTarget {
  inConversation: boolean;
  focus: Pick<ReviewSideFocusTarget, "reviewId" | "threadId" | "itemId">;
}

/**
 * 消息里只有短标识（同步标识的末 8 位）。审阅由服务端按它认（`review.MatchID`），
 * 对话串在取回的详情里按同一口径找。审阅不在了或读不到时原样抛出，由调用方说出来。
 */
export async function resolveReviewMessage(
  message: ParsedReviewMessage,
  conversation: string,
): Promise<ReviewMessageTarget> {
  const { review, threads } = await fetchReviewDetail(message.reviewShortId);
  const short = message.threadShortId?.toUpperCase();
  const thread = short
    ? threads?.find((th) => th.sync_id.toUpperCase().endsWith(short))
    : undefined;
  return {
    inConversation:
      review.origin_conversation === conversation ||
      (review.reviewers ?? []).some((r) => r.conversation === conversation),
    focus: {
      reviewId: review.sync_id,
      threadId: thread?.sync_id,
      itemId: thread?.anchor === "checklist" ? thread.item_id : undefined,
    },
  };
}

/** 「审阅」窗口的内容。 */
export function SessionReviewContent({
  conversation,
  ports,
  arrange,
  focusTarget,
}: {
  conversation: string;
  ports: ReviewPorts;
  arrange: ArrangeReviewState;
  focusTarget: ReviewSideFocusTarget | null;
}) {
  const navigate = useNavigate();
  const nav = useReviewNav();
  const { effectiveTheme } = useTheme();
  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
      <ReviewHost>
        <ReviewSidePanel
          conversation={conversation}
          ports={ports}
          nav={nav}
          theme={effectiveTheme}
          arrange={arrange}
          focusTarget={focusTarget}
          // 控制台没有编辑区：代码文件去审阅模块看。
          onOpenCodeFile={(path, reviewId) =>
            navigate(reviewAddress(reviewId, path))
          }
        />
      </ReviewHost>
    </div>
  );
}

/** 手机上的「审阅」：占满一屏。 */
export function SessionReviewLayer({
  onClose,
  children,
}: {
  onClose: () => void;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const label = t("reviews.side.tabLabel");
  return (
    <section
      role="dialog"
      aria-modal="true"
      aria-label={label}
      data-testid="session-review-layer"
      // 与文件预览那一层同一个做法：盖住会话而不卸载它，滚动位置与草稿都留着。
      className="fixed inset-0 z-50 flex flex-col bg-sheet pb-[env(safe-area-inset-bottom,0px)] pt-[env(safe-area-inset-top,0px)]"
    >
      <header className="flex shrink-0 items-center gap-1 py-1.5 pl-1 pr-4">
        <button
          type="button"
          aria-label={t("reviews.side.back")}
          onClick={onClose}
          className="flex size-10 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
        >
          <ArrowLeft className="size-5" aria-hidden="true" />
        </button>
        <h2 className="min-w-0 flex-1 truncate text-sm font-semibold text-foreground">
          {label}
        </h2>
      </header>
      {children}
    </section>
  );
}

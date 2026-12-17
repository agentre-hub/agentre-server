/**
 * 对话侧边的「审阅」工具窗在控制台这一侧的装配层。
 *
 * 面板本身在共享包里（`ReviewSidePanel`）；这里只做宿主的事：它摆在哪（桌面是右栏加
 * 图标条，手机是整屏一层）、图标圆点、「整理成审阅」那颗按钮此刻能不能按与在不在
 * 整理中、以及对话里那条审阅消息指的是哪一份审阅。
 */
import { ArrowLeft, GitPullRequestArrow, X } from "lucide-react";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { toast } from "sonner";

import {
  Button,
  cn,
  collectWorkConversations,
  hasConversationNeedsMeReview,
  ResizableSidebar,
  ReviewSidePanel,
  reviewsForConversation,
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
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
import { useTargetGuard } from "@/hooks/use-target-guard";
import { ApiError } from "@/lib/api";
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

/**
 * 工具窗开没开、要定位到哪。
 *
 * 打开它的有两处：对话里的审阅消息，与图标 / 页头入口。前者要先问一趟服务端才知道指的
 * 是哪一份，回来时用户可能又点了别处，所以每一次点击都领一个新号，只有仍是最后一次的
 * 那个才算数。从图标开关不带目标，顺带放下上一次的定位——面板每次打开都是重新挂上的，
 * 留着它会把用户又带回早先那条消息。
 */
export function useReviewWindow(conversation: string): {
  open: boolean;
  focusTarget: ReviewSideFocusTarget | null;
  toggle: () => void;
  close: () => void;
  openMessage: (message: ParsedReviewMessage) => void;
} {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const guardConversation = useTargetGuard(conversation);
  const lastClick = useRef(0);
  const [open, setOpen] = useState(false);
  const [focus, setFocus] = useState<{
    conversation: string;
    target: ReviewSideFocusTarget;
  } | null>(null);

  const close = useCallback(() => {
    lastClick.current += 1;
    setFocus(null);
    setOpen(false);
  }, []);
  const toggle = useCallback(() => {
    lastClick.current += 1;
    setFocus(null);
    setOpen((cur) => !cur);
  }, []);

  const openMessage = useCallback(
    (message: ParsedReviewMessage) => {
      const nonce = ++lastClick.current;
      const stillHere = guardConversation();
      resolveReviewMessage(message, conversation).then(
        (found) => {
          if (!stillHere() || nonce !== lastClick.current) return;
          if (!found.inConversation) {
            navigate(reviewAddress(found.focus.reviewId));
            return;
          }
          setFocus({ conversation, target: { ...found.focus, nonce } });
          setOpen(true);
        },
        (err: unknown) => {
          if (!stillHere()) return;
          toast.error(
            err instanceof ApiError && err.status === 404
              ? t("reviews.side.openNotFound")
              : describeFailure(err, { t, what: t("reviews.side.openFailed") })
                  .message,
          );
        },
      );
    },
    [conversation, guardConversation, navigate, t],
  );

  return {
    open,
    focusTarget: focus?.conversation === conversation ? focus.target : null,
    toggle,
    close,
    openMessage,
  };
}

/** 桌面端最右侧的图标条。 */
export function SessionReviewToolStrip({
  open,
  needsMe,
  onToggle,
}: {
  open: boolean;
  needsMe: boolean;
  onToggle: () => void;
}) {
  const { t } = useTranslation();
  const label = t("reviews.side.tabLabel");
  return (
    <div
      data-testid="tool-window-strip"
      className="flex w-9 shrink-0 flex-col items-center gap-1 bg-chrome py-2"
    >
      <TooltipProvider delayDuration={300}>
        <Tooltip>
          <TooltipTrigger asChild>
            <button
              type="button"
              data-testid="tool-window-btn-review"
              aria-label={label}
              aria-pressed={open}
              onClick={onToggle}
              className={cn(
                "relative flex size-7 cursor-pointer items-center justify-center rounded-md transition-colors focus-visible:focus-outline",
                open
                  ? "bg-accent text-accent-foreground"
                  : "text-muted-foreground hover:bg-accent/60 hover:text-foreground",
              )}
            >
              <GitPullRequestArrow className="size-4" aria-hidden="true" />
              {needsMe ? (
                <span
                  data-testid="tool-window-dot-review"
                  aria-hidden="true"
                  className="absolute top-1 right-1 size-1.5 rounded-full bg-primary"
                />
              ) : null}
            </button>
          </TooltipTrigger>
          <TooltipContent side="left">{label}</TooltipContent>
        </Tooltip>
      </TooltipProvider>
    </div>
  );
}

/** 工具窗打开时的主体：桌面是可拖宽的右栏，手机（`layer`）是整屏一层。 */
export function SessionReviewPane({
  conversation,
  ports,
  arrange,
  focusTarget,
  onClose,
  besidePreview,
  layer,
}: {
  conversation: string;
  ports: ReviewPorts;
  arrange: ArrangeReviewState;
  focusTarget: ReviewSideFocusTarget | null;
  onClose: () => void;
  /** 左边同时开着文件预览那一列（定宽 420）：可拖的宽度要把它也让出来。 */
  besidePreview: boolean;
  layer: boolean;
}) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const nav = useReviewNav();
  const { effectiveTheme } = useTheme();
  const label = t("reviews.side.tabLabel");

  const panel = (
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
  );

  if (layer) {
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
        <div className="flex min-h-0 flex-1 flex-col">{panel}</div>
      </section>
    );
  }

  return (
    <ResizableSidebar
      persistenceKey="session-review"
      ariaLabel={label}
      testId="tool-window-pane"
      edge="left"
      surface="sheet"
      defaultWidth={400}
      // 面板从 280px 起可用；对话自己至少留 360px（再加 36px 的图标条，以及开着的预览列）。
      className={cn(
        "min-w-[280px]",
        besidePreview ? "max-w-[calc(100%-816px)]" : "max-w-[calc(100%-396px)]",
      )}
    >
      <div className="flex h-10 shrink-0 items-center gap-2 bg-sheet-header pl-3 pr-2">
        <GitPullRequestArrow
          className="size-3.5 shrink-0 text-muted-foreground"
          aria-hidden="true"
        />
        <h2 className="min-w-0 flex-1 truncate text-xs font-semibold text-foreground">
          {label}
        </h2>
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          data-testid="tool-window-close"
          aria-label={t("reviews.side.close")}
          onClick={onClose}
          className="cursor-pointer text-muted-foreground hover:text-foreground"
        >
          <X className="size-3.5" aria-hidden="true" />
        </Button>
      </div>
      <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
        {panel}
      </div>
    </ResizableSidebar>
  );
}

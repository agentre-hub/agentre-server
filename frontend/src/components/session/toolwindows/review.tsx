import { selectIsToolWindowShown } from "@agentre-hub/agentre-ui";
import type {
  ParsedReviewMessage,
  ReviewSideFocusTarget,
  ToolWindowDefinition,
} from "@agentre-hub/agentre-ui";
import { GitPullRequestArrow } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { toast } from "sonner";

import { reviewAddress } from "@/components/reviews/ReviewHost";
import {
  resolveReviewMessage,
  SessionReviewContent,
  useArrangeReview,
  useConversationReviews,
} from "@/components/session/SessionReviewPanel";
import { useTargetGuard } from "@/hooks/use-target-guard";
import { ApiError } from "@/lib/api";
import { describeFailure } from "@/lib/describeFailure";
import { createWebReviewPorts } from "@/lib/reviewPorts";

import { consoleToolWindowLayout, type ConsoleToolWindowId } from "./layout";
import type { ConsoleToolWindowSession } from "./session";

const REVIEW = "review" satisfies ConsoleToolWindowId;

export interface ReviewWindow {
  window: ToolWindowDefinition;
  openMessage: (message: ParsedReviewMessage) => void;
  /** 用户自己开关了这个窗口：放下还在问的、以及上一次的定位。 */
  forgetTarget: () => void;
}

/** 「审阅」：图标圆点说有没有在等我的；从对话里的审阅消息也能打开并定位。 */
export function useReviewWindow(
  session: ConsoleToolWindowSession,
  {
    reveal,
    hidePhoneWindow,
  }: {
    /** 把窗口摆到用户眼前（桌面显示、手机整屏打开）。 */
    reveal: (id: ConsoleToolWindowId) => void;
    hidePhoneWindow: () => void;
  },
): ReviewWindow {
  const { conversation, arrange, jumpToBottom } = session;
  const { t } = useTranslation();
  const ports = useMemo(() => createWebReviewPorts(), []);
  const { needsMe } = useConversationReviews(conversation, ports);
  const { focusTarget, openMessage, forgetTarget } = useReviewTarget(
    conversation,
    reveal,
  );

  const arrangeState = useArrangeReview({
    conversation,
    context: arrange.context,
    agentName: arrange.agentName,
    sendNow: arrange.sendNow,
    // 那条消息就在转录末尾（排着时在输入框上沿）；手机上得先把盖住它的这一屏收起来。
    onFocusMessage: () => {
      hidePhoneWindow();
      jumpToBottom();
    },
  });

  const definition: ToolWindowDefinition = {
    id: REVIEW,
    label: t("reviews.side.tabLabel"),
    icon: GitPullRequestArrow,
    alert: needsMe,
    content: (
      <SessionReviewContent
        conversation={conversation}
        ports={ports}
        arrange={arrangeState}
        focusTarget={focusTarget}
      />
    ),
  };
  return { window: definition, openMessage, forgetTarget };
}

/**
 * 要定位到哪一份审阅。
 *
 * 打开窗口的有两处：对话里的审阅消息，与图标 / 页头入口。前者要先问一趟服务端才知道指的
 * 是哪一份，回来时用户可能又点了别处，所以每一次点击都领一个新号，只有仍是最后一次的
 * 那个才算数。用户自己开关窗口时放下上一次的定位——面板每次打开都是重新挂上的，留着它
 * 会把用户又带回早先那条消息。
 */
function useReviewTarget(
  conversation: string,
  reveal: (id: ConsoleToolWindowId) => void,
): {
  focusTarget: ReviewSideFocusTarget | null;
  openMessage: (message: ParsedReviewMessage) => void;
  forgetTarget: () => void;
} {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const guardConversation = useTargetGuard(conversation);
  const lastClick = useRef(0);
  const [focus, setFocus] = useState<{
    conversation: string;
    target: ReviewSideFocusTarget;
  } | null>(null);

  const forgetTarget = useCallback(() => {
    lastClick.current += 1;
    setFocus(null);
  }, []);

  // 桌面上窗口由共享骨架开关（图标、标题栏、菜单），这里只看得到它在不在。
  const revealing = useRef(false);
  useEffect(() => {
    const isShown = selectIsToolWindowShown(REVIEW);
    let shown = isShown(consoleToolWindowLayout.getState());
    return consoleToolWindowLayout.subscribe(() => {
      const next = isShown(consoleToolWindowLayout.getState());
      if (next === shown) return;
      shown = next;
      if (!revealing.current) forgetTarget();
    });
  }, [forgetTarget]);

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
          revealing.current = true;
          reveal(REVIEW);
          revealing.current = false;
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
    [conversation, guardConversation, navigate, reveal, t],
  );

  return {
    focusTarget: focus?.conversation === conversation ? focus.target : null,
    openMessage,
    forgetTarget,
  };
}

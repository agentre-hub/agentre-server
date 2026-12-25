import type { ToolWindowDefinition } from "@agentre-hub/agentre-ui";
import { useCallback, useState } from "react";

import { useIsMobile } from "@/components/use-is-mobile";
import { useBackDismiss } from "@/hooks/use-back-dismiss";

import { AccountContent, accountEpoch } from "./account-content";
import { consoleToolWindowLayout, type ConsoleToolWindowId } from "./layout";
import { useOutlineWindow } from "./outline";
import { useReviewWindow, type ReviewWindow } from "./review";
import { useSessionInfoWindow } from "./session-info";
import type { ConsoleToolWindowSession } from "./session";

export interface ConsoleToolWindows {
  /** 已接上数据的窗口。桌面的图标条与手机的「工具」弹层用同一份。 */
  windows: ToolWindowDefinition[];
  /** 手机上此刻占满一屏的窗口；null = 没开着。桌面宽度不看它。 */
  phoneWindow: string | null;
  openPhoneWindow: (id: string) => void;
  closePhoneWindow: () => void;
  /** 对话里的审阅消息：打开审阅并定位到它说的那一份。 */
  openReviewMessage: ReviewWindow["openMessage"];
}

/**
 * 控制台对话右侧的窗口清单。加一个窗口：自己一个文件，导出一个
 * `useXxxWindow(session)` 返回它的定义（应用那种多个的返回数组），在下面登记一行。数据还
 * 没接上的不登记。
 */
export function useConsoleToolWindows(
  session: ConsoleToolWindowSession,
): ConsoleToolWindows {
  const isMobile = useIsMobile();
  const [phoneWindow, setPhoneWindow] = useState<string | null>(null);

  const reveal = useCallback(
    (id: ConsoleToolWindowId) => {
      if (isMobile) setPhoneWindow(id);
      else consoleToolWindowLayout.getState().show(id);
    },
    [isMobile],
  );
  const hidePhoneWindow = useCallback(() => setPhoneWindow(null), []);

  const outline = useOutlineWindow(session);
  const review = useReviewWindow(session, { reveal, hidePhoneWindow });
  const sessionInfo = useSessionInfoWindow(session);

  const [epoch] = useState(accountEpoch);
  const windows = [outline, review.window, sessionInfo].flat().map((w) =>
    w.keepAlive === undefined
      ? w
      : {
          ...w,
          content: <AccountContent epoch={epoch}>{w.content}</AccountContent>,
        },
  );

  const { forgetTarget } = review;
  const openPhoneWindow = useCallback(
    (id: string) => {
      forgetTarget();
      setPhoneWindow(id);
    },
    [forgetTarget],
  );
  const closePhoneWindow = useCallback(() => {
    forgetTarget();
    setPhoneWindow(null);
  }, [forgetTarget]);
  // 手机上这一屏占一格历史，系统返回先收它；桌面宽度下这只 hook 什么都不做。
  useBackDismiss(phoneWindow !== null, closePhoneWindow);

  return {
    windows,
    phoneWindow,
    openPhoneWindow,
    closePhoneWindow,
    openReviewMessage: review.openMessage,
  };
}

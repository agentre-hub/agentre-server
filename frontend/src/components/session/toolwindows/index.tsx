import type { ToolWindowDefinition } from "@agentre-hub/agentre-ui";
import { useCallback, useMemo, useState } from "react";

import { AccountContent, accountEpoch } from "./account-content";
import { useAppPanels, type ConsoleAppPanels } from "./app-panels";
import { useChangesWindow } from "./changes";
import { useDirectoryWindow } from "./directory";
import { useOutlineWindow } from "./outline";
import { useRelationsWindow } from "./relations";
import { useReviewWindow, type ReviewWindow } from "./review";
import { useSessionInfoWindow } from "./session-info";
import type { ConsoleToolWindowSession } from "./session";
import { useToolWindowSurface, type ToolWindowSurface } from "./surface";
import { useTerminalWindow } from "./terminal";
import { useWebPreviewWindow } from "./web-preview";

export interface ConsoleToolWindows {
  /** 已接上数据的窗口。停靠时的图标条与「工具」弹层用同一份。 */
  windows: ToolWindowDefinition[];
  /** 从哪里添加应用。 */
  apps: Pick<ConsoleAppPanels, "addButton" | "renderPicker">;
  surface: ToolWindowSurface;
  /** 用户在「工具」弹层里选了一个窗口。 */
  selectWindow: (id: string) => void;
  /** 对话里的审阅消息：打开审阅并定位到它说的那一份。 */
  openReviewMessage: ReviewWindow["openMessage"];
}

/**
 * 控制台对话右侧的窗口清单。加一个窗口：自己一个文件，导出一个
 * `useXxxWindow(session)` 返回它的定义（应用那种多个的返回数组），在下面登记一行。数据还
 * 没接上的不登记。
 */
export function useConsoleToolWindows(
  page: ConsoleToolWindowSession,
): ConsoleToolWindows {
  const surface = useToolWindowSurface();
  const session = useReturningSession(page, surface);

  const outline = useOutlineWindow(session);
  const changes = useChangesWindow(session);
  const review = useReviewWindow(session, surface.reveal);
  const webPreview = useWebPreviewWindow(session);
  const directory = useDirectoryWindow(session);
  const relations = useRelationsWindow(session);
  const sessionInfo = useSessionInfoWindow(session);
  const terminal = useTerminalWindow(session);
  const apps = useAppPanels(session);
  const registered = [
    outline,
    changes,
    review.window,
    webPreview,
    directory,
    relations,
    sessionInfo,
    terminal,
    apps.windows,
  ];

  const [epoch] = useState(accountEpoch);
  const windows = registered.flat().map((w) =>
    w.keepAlive === undefined
      ? w
      : {
          ...w,
          content: <AccountContent epoch={epoch}>{w.content}</AccountContent>,
        },
  );

  const { forgetTarget } = review;
  const { reveal } = surface;
  const selectWindow = useCallback(
    (id: string) => {
      forgetTarget();
      reveal(id);
    },
    [forgetTarget, reveal],
  );

  return {
    windows,
    apps,
    surface,
    selectWindow,
    openReviewMessage: review.openMessage,
  };
}

/** 窗口里的动作要用户回去看对话或文件时，先收起占满一屏的窗口。 */
function useReturningSession(
  page: ConsoleToolWindowSession,
  { screen, closeScreen, afterScreen }: ToolWindowSurface,
): ConsoleToolWindowSession {
  const { scrollToMessage, jumpToBottom, openFile, cwd } = page;
  const covered = screen !== null;
  const actions = useMemo(
    () =>
      covered
        ? {
            scrollToMessage: (id: number) => {
              closeScreen();
              scrollToMessage(id);
            },
            jumpToBottom: () => {
              closeScreen();
              jumpToBottom();
            },
            openFile: ((path, anchor) => {
              if (!cwd) return false;
              afterScreen(() => openFile(path, anchor));
              return true;
            }) satisfies ConsoleToolWindowSession["openFile"],
          }
        : { scrollToMessage, jumpToBottom, openFile },
    [
      covered,
      closeScreen,
      afterScreen,
      scrollToMessage,
      jumpToBottom,
      openFile,
      cwd,
    ],
  );
  return { ...page, ...actions };
}

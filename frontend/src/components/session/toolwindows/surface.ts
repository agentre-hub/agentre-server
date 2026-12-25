import { useCallback, useEffect, useRef, useState } from "react";
import { useLocation } from "react-router-dom";

import { useIsMobile } from "@/components/use-is-mobile";
import {
  backDismissLayerOf,
  useBackDismiss,
  useDropOrphanLayers,
} from "@/hooks/use-back-dismiss";

import { consoleToolWindowLayout } from "./layout";

/**
 * 会话区至少要这么宽才停靠窗口：可读的对话 360 + 最窄的右侧窗口 220 + 图标条 38，都是
 * 共享骨架自己的下限。再窄，骨架会把对话挤没。
 */
const MIN_DOCKED_WIDTH = 360 + 220 + 38;

export interface ToolWindowSurface {
  /** 挂在会话页的根上：按它的实际宽度决定停靠还是占满一屏。 */
  areaRef: (el: HTMLElement | null) => (() => void) | void;
  /**
   * 窗口占满一屏、从页头「工具」进；false = 停靠在对话旁边。null = 还没量过宽度（只在
   * 画出来之前）。
   */
  compact: boolean | null;
  /** 此刻占满一屏的窗口；只在 compact 时有意义。 */
  screen: string | null;
  sheetOpen: boolean;
  setSheetOpen: (open: boolean) => void;
  /** 把窗口摆到用户眼前：停靠着显示，或占满一屏。 */
  reveal: (id: string) => void;
  /** 收起占满一屏的那个，回到对话。 */
  closeScreen: () => void;
  /** 回到对话之后再做：历史里的那一格要先退掉，后压的才不会被一起带走。 */
  afterScreen: (run: () => void) => void;
}

/** 窗口摆在哪：停靠在对话旁边，或在窄的会话区里一次一个占满一屏。 */
export function useToolWindowSurface(): ToolWindowSurface {
  const isMobile = useIsMobile();
  const [narrow, setNarrow] = useState<boolean | null>(null);
  const compact = isMobile || narrow;
  const [screen, setScreen] = useState<string | null>(null);
  const [sheetOpen, setSheetOpen] = useState(false);

  const areaRef = useCallback((el: HTMLElement | null) => {
    if (!el) return;
    // 宽 0 = 没有布局（藏着），不是「很窄」。
    const measure = () =>
      setNarrow(el.offsetWidth > 0 && el.offsetWidth < MIN_DOCKED_WIDTH);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  // 变窄：停靠着的留着记录，变宽就回来；只有最大化的那个本来就盖着对话，接着占满一屏。
  const [lastCompact, setLastCompact] = useState(compact);
  if (lastCompact !== compact) {
    setLastCompact(compact);
    if (compact) {
      setScreen(consoleToolWindowLayout.getState().maximized);
      setSheetOpen(false);
    }
  }
  // 变宽：占满一屏的那个停靠回对话旁边。
  useEffect(() => {
    if (compact === false && screen !== null)
      consoleToolWindowLayout.getState().show(screen);
  }, [compact, screen]);

  const reveal = useCallback(
    (id: string) => {
      if (compact) setScreen(id);
      else consoleToolWindowLayout.getState().show(id);
    },
    [compact],
  );
  const closeScreen = useCallback(() => setScreen(null), []);
  const closeSheet = useCallback(() => setSheetOpen(false), []);

  // 各占一格历史，系统返回先收弹层，再收窗口。
  useBackDismiss(screen !== null, closeScreen, compact === true);
  useBackDismiss(sheetOpen, closeSheet, compact === true);
  useDropOrphanLayers();

  const location = useLocation();
  const pending = useRef<(() => void) | null>(null);
  const [waiting, setWaiting] = useState(0);
  const afterScreen = useCallback((run: () => void) => {
    pending.current = run;
    setScreen(null);
    setWaiting((n) => n + 1);
  }, []);
  useEffect(() => {
    if (screen !== null || backDismissLayerOf(location.state) > 0) return;
    const run = pending.current;
    pending.current = null;
    run?.();
  }, [waiting, screen, location]);

  return {
    areaRef,
    compact,
    screen: compact ? screen : null,
    sheetOpen: compact === true && sheetOpen,
    setSheetOpen,
    reveal,
    closeScreen,
    afterScreen,
  };
}

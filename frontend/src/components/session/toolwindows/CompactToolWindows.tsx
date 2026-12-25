import { ToolWindowScreen, ToolWindowSheet } from "@agentre-hub/agentre-ui";
import type { ToolWindowDefinition } from "@agentre-hub/agentre-ui";
import { useLayoutEffect, type RefObject } from "react";

import { useKeyboardViewport } from "@/components/use-keyboard-viewport";

import { APP_WINDOW_PREFIX } from "./layout";
import type { ToolWindowSurface } from "./surface";

/** 窄的会话区里的工具窗：「工具」弹层与占满一屏的窗口。 */
export function CompactToolWindows({
  windows,
  surface: { screen, sheetOpen, setSheetOpen, closeScreen },
  onSelect,
  triggerRef,
}: {
  windows: ToolWindowDefinition[];
  surface: ToolWindowSurface;
  /** 在弹层里选了一个窗口。 */
  onSelect: (id: string) => void;
  /** 页头的「工具」：关掉后焦点回到它。 */
  triggerRef: RefObject<HTMLButtonElement | null>;
}) {
  const window = windows.find((w) => w.id === screen);
  const isApp = (w: ToolWindowDefinition) => w.id.startsWith(APP_WINDOW_PREFIX);
  useScreenAboveKeyboard(window !== undefined);
  return (
    <>
      {window ? (
        <ToolWindowScreen
          window={window}
          onClose={closeScreen}
          onSwitchWindow={() => setSheetOpen(true)}
          triggerRef={triggerRef}
        />
      ) : null}
      <ToolWindowSheet
        open={sheetOpen}
        onOpenChange={setSheetOpen}
        windows={windows.filter((w) => !isApp(w))}
        apps={windows.filter(isApp)}
        onSelect={onSelect}
        triggerRef={triggerRef}
      />
    </>
  );
}

/**
 * iOS 弹键盘时 dvh 不缩、只把可视区往上推，整屏窗口底部（终端的按键条）会被盖住：把它
 * 对齐到键盘以上那一块，与 AppShell 的根同一个做法。
 *
 * TODO: 共享的 ToolWindowScreen 有了 viewport 参数后整个删掉，改传 useKeyboardViewport()。
 */
function useScreenAboveKeyboard(open: boolean) {
  const keyboard = useKeyboardViewport();
  useLayoutEffect(() => {
    if (!open || !keyboard) return;
    const el = document.querySelector<HTMLElement>(
      '[data-slot="tool-window-screen"]',
    );
    if (!el) return;
    el.style.height = `${keyboard.height}px`;
    el.style.top = `${keyboard.top}px`;
    return () => {
      el.style.height = "";
      el.style.top = "";
    };
  }, [open, keyboard]);
}

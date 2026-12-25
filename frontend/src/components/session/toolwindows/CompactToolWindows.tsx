import { ToolWindowScreen, ToolWindowSheet } from "@agentre-hub/agentre-ui";
import type { ToolWindowDefinition } from "@agentre-hub/agentre-ui";
import type { RefObject } from "react";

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
  // iOS 弹键盘时 dvh 不缩，只把可视区往上推：窗口对齐到键盘以上那一块。
  const viewport = useKeyboardViewport();
  return (
    <>
      {window ? (
        <ToolWindowScreen
          window={window}
          onClose={closeScreen}
          onSwitchWindow={() => setSheetOpen(true)}
          triggerRef={triggerRef}
          viewport={viewport}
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

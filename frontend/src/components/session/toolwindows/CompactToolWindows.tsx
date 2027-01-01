import { ToolWindowScreen, ToolWindowSheet } from "@agentre-hub/agentre-ui";
import type { ToolWindowDefinition } from "@agentre-hub/agentre-ui";
import { useCallback, useState, type RefObject } from "react";

import { useKeyboardViewport } from "@/components/use-keyboard-viewport";

import { CompactAppPicker, type RenderPicker } from "./app-panels";
import { APP_WINDOW_PREFIX } from "./layout";
import type { ToolWindowSurface } from "./surface";

/** 窄的会话区里的工具窗：「工具」弹层与占满一屏的窗口。 */
export function CompactToolWindows({
  windows,
  surface: { screen, sheetOpen, setSheetOpen, closeScreen },
  onSelect,
  renderAppPicker,
  triggerRef,
}: {
  windows: ToolWindowDefinition[];
  surface: ToolWindowSurface;
  /** 在弹层里选了一个窗口。 */
  onSelect: (id: string) => void;
  /** 见 ConsoleAppPanels；null = 此刻加不了应用。 */
  renderAppPicker: RenderPicker | null;
  /** 页头的「工具」：关掉后焦点回到它。 */
  triggerRef: RefObject<HTMLButtonElement | null>;
}) {
  const [adding, setAdding] = useState(false);
  const stopAdding = useCallback(() => setAdding(false), []);
  const window = windows.find((w) => w.id === screen);
  const isApp = (w: ToolWindowDefinition) => w.id.startsWith(APP_WINDOW_PREFIX);
  // iOS 弹键盘时 dvh 不缩，只把可视区往上推：窗口对齐到键盘以上那一块。
  // 键盘上方的系统工具条也让开，终端的按键行贴着底边。
  const keyboard = useKeyboardViewport();
  const viewport = keyboard && {
    height: keyboard.height - keyboard.covered,
    top: keyboard.top,
  };
  return (
    <>
      {window ? (
        <ToolWindowScreen
          window={window}
          onClose={closeScreen}
          onSwitchWindow={() => setSheetOpen(true)}
          triggerRef={triggerRef}
          titleBarExtra={window.titleExtra}
          viewport={viewport}
        />
      ) : null}
      <ToolWindowSheet
        open={sheetOpen}
        onOpenChange={setSheetOpen}
        windows={windows.filter((w) => !isApp(w))}
        apps={windows.filter(isApp)}
        onSelect={onSelect}
        onAddApp={
          renderAppPicker
            ? () => {
                setSheetOpen(false);
                setAdding(true);
              }
            : undefined
        }
        triggerRef={triggerRef}
      />
      <CompactAppPicker
        open={adding}
        onClose={stopAdding}
        onPick={onSelect}
        renderPicker={renderAppPicker}
      />
    </>
  );
}

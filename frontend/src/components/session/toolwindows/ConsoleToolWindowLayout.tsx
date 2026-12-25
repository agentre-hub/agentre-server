import { ToolWindowLayout } from "@agentre-hub/agentre-ui";
import type {
  ToolWindowDefinition,
  ToolWindowShortcuts,
} from "@agentre-hub/agentre-ui";
import { useLayoutEffect, type ReactNode } from "react";

import { consoleToolWindowLayout } from "./layout";

const isMac = /mac/i.test(navigator.platform);

/**
 * 桌面端那套按键里，浏览器不占用的才绑：焦点在窗口里时 Esc 回到输入框、⇧⌘'（其它系统
 * Ctrl+Shift+'）最大化 / 还原。
 *
 * 不绑的：⇧Esc 隐藏（Chromium 在 Windows / Linux 上开任务管理器）、⌃1–8 与 Alt+数字切换
 * 窗口（切标签页）、⌘J（下载）、⌥⌘B（书签管理器）、⇧⌘\（Safari 标签页总览）。这些都有
 * 图标与菜单可用。
 */
const shortcuts: ToolWindowShortcuts = {
  matchFocused: (event) => {
    const { code, key, metaKey, ctrlKey, altKey, shiftKey } = event;
    if (key === "Escape")
      return metaKey || ctrlKey || altKey || shiftKey ? null : "returnFocus";
    const mod = isMac ? metaKey && !ctrlKey : ctrlKey && !metaKey;
    return code === "Quote" && mod && shiftKey && !altKey ? "maximize" : null;
  },
  toggleLabel: () => "",
  actionLabel: (action) =>
    action === "maximize" ? (isMac ? "⇧⌘'" : "Ctrl+Shift+'") : "",
};

/**
 * 会话页的右侧栏：共享骨架接上控制台的布局存储与快捷键。放不下时只收起图标条与窗口，
 * 对话仍在树里同一个位置，跨过分界时输入框与草稿不重挂。
 */
export function ConsoleToolWindowLayout({
  windows,
  stripEnd,
  projectId,
  docked,
  children,
}: {
  windows: ToolWindowDefinition[];
  /** 图标条末尾的按钮（添加应用）。 */
  stripEnd?: ReactNode;
  /** 见 ConsoleToolWindowSession。 */
  projectId: string | null | undefined;
  /** 会话区放得下停靠的窗口。 */
  docked: boolean;
  children: ReactNode;
}) {
  // 在绘制前换好，免得右侧先闪一下另一边的窗口；还不知道属于哪边时保持原样。
  useLayoutEffect(() => {
    if (projectId === undefined) return;
    consoleToolWindowLayout
      .getState()
      .setScope(projectId === null ? "free" : "project");
  }, [projectId]);

  return (
    <ToolWindowLayout
      store={consoleToolWindowLayout}
      windows={windows}
      stripEnd={stripEnd}
      hidden={!docked}
      shortcuts={shortcuts}
    >
      {children}
    </ToolWindowLayout>
  );
}

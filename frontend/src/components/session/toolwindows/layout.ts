import {
  createToolWindowLayoutStore,
  type SlotId,
} from "@agentre-hub/agentre-ui";

/** 桌面宽度下右侧栏布局存在浏览器本地的键：按浏览器记，不随账号走。 */
export const TOOL_WINDOW_LAYOUT_KEY = "agentre.console.toolWindowLayout";

/**
 * 与桌面端同一套窗口、同一个顺序、同一个默认槽位。排列只看这里；窗口出不出现看
 * useConsoleToolWindows 的清单。
 */
const WINDOW_SLOTS = [
  { id: "outline", slot: "rightTop" },
  { id: "changes", slot: "rightTop" },
  { id: "review", slot: "rightTop" },
  { id: "webPreview", slot: "rightTop" },
  { id: "directory", slot: "rightBottom" },
  { id: "relations", slot: "rightBottom" },
  { id: "sessionInfo", slot: "rightBottom" },
  { id: "terminal", slot: "bottomLeft" },
] as const satisfies readonly { id: string; slot: SlotId }[];

/** 应用面板的窗口 id 以它开头：「工具」弹层把应用另排一组。 */
export const APP_WINDOW_PREFIX = "app:";

export type ConsoleToolWindowId = (typeof WINDOW_SLOTS)[number]["id"];

/** 读 `localStorage` 这个属性本身就可能抛（浏览器禁用了存储）：那时布局只在内存里。 */
function browserStorage(): Storage | null {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

/** 控制台的右侧栏布局。第一次打开时与桌面端一样：有项目的对话上下两格是变更与目录。 */
export const consoleToolWindowLayout = createToolWindowLayoutStore({
  storage: browserStorage(),
  layoutKey: TOOL_WINDOW_LAYOUT_KEY,
  defaults: {
    windows: WINDOW_SLOTS,
    shown: { rightTop: "changes", rightBottom: "directory" },
  },
});

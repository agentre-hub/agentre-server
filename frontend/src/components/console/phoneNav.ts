import { useCallback, useEffect } from "react";
import { useLocation, useNavigate } from "react-router-dom";

import { backDismissLayerOf } from "@/hooks/use-back-dismiss";
import { usePhoneMenu } from "@/lib/phoneMenu";
import {
  DESTINATIONS,
  HOME_PATH,
  MORE_PATH,
  STATS_PATH,
  hasPhoneMenu,
  normalizePath,
} from "./navDestinations";

/**
 * 手机底部菜单的「我在哪、从哪来、怎么换页」（规格 2026-12-23「手机底部菜单」）。
 *
 * 菜单上的页互相替换，不进历史；从首页或「更多」点进去的页压一格，标记留在来处、页头
 * 给返回。来处写在链接的 location.state 里（`phoneOpenedFrom`），刷新后还在；页面自己
 * 换地址参数会冲掉 state，所以同一页期间这里另记一份。
 */
export type PhoneOrigin = typeof HOME_PATH | typeof MORE_PATH;

interface Opened {
  pathname: string;
  from: PhoneOrigin;
  /** 这一页在浏览器历史里的位置；来处就在它前一格。读不到时为 null。 */
  idx: number | null;
}

let opened: Opened | null = null;
/** 各顶层页最后一次的地址参数：切走再切回来，筛选还在。 */
const lastSearch = new Map<string, string>();

/** 从首页或「更多」点进一页时给链接的 `state`。 */
export function phoneOpenedFrom(from: PhoneOrigin): { phoneFrom: PhoneOrigin } {
  return { phoneFrom: from };
}

function originOf(state: unknown): PhoneOrigin | null {
  if (typeof state !== "object" || state === null) return null;
  const from = (state as { phoneFrom?: unknown }).phoneFrom;
  return from === HOME_PATH || from === MORE_PATH ? from : null;
}

/** react-router 在浏览器历史的 state.idx 记着自己的位置。 */
function historyIdx(): number | null {
  const idx = (window.history.state as { idx?: unknown } | null)?.idx;
  return typeof idx === "number" ? idx : null;
}

/** 菜单或「更多」里去某一页的地址，带上那一页上次的筛选。 */
export function phoneHref(to: string): string {
  return to + (lastSearch.get(to) ?? "");
}

export interface PhonePlace {
  path: string;
  /** 从哪一页点进来的；null = 从菜单上直接来，或本来就是首页 / 更多。 */
  origin: PhoneOrigin | null;
  /** 菜单上哪一项被标记（它的地址）。 */
  marked: string;
}

export function usePhonePlace(): PhonePlace {
  const { pathname, state } = useLocation();
  const menu = usePhoneMenu();
  const path = normalizePath(pathname);
  if (path === HOME_PATH || path === MORE_PATH)
    return { path, origin: null, marked: path };
  const from =
    originOf(state) ?? (opened?.pathname === path ? opened.from : null);
  const onMenu = DESTINATIONS.some(
    (d) => d.to === path && menu.includes(d.key),
  );
  // 统计是首页下面的一页；其余没放上底部菜单的都归「更多」。直接打开链接进来的也一样。
  const home = path === STATS_PATH ? HOME_PATH : null;
  const origin = from ?? home ?? (onMenu ? null : MORE_PATH);
  return { path, origin, marked: origin ?? path };
}

/** 外壳挂一份：记住这一页的来处与地址参数。`shown` 是此刻有没有底部菜单。 */
export function usePhonePlaceMemory(shown: boolean): void {
  const { pathname, search, state } = useLocation();
  useEffect(() => {
    const path = normalizePath(pathname);
    const from = originOf(state);
    if (from !== null) {
      // 浮层压的记号带着同一份 state，但不是进来的那一格。
      if (backDismissLayerOf(state) === 0)
        opened = { pathname: path, from, idx: historyIdx() };
    } else if (hasPhoneMenu(path) && opened?.pathname !== path) {
      opened = null;
    }
    // 从首页带着条件点进来的不算这一页自己的筛选。
    const fromHome = opened?.pathname === path && opened.from === HOME_PATH;
    if (shown && !fromHome) lastSearch.set(path, search);
  }, [pathname, search, state, shown]);
}

/**
 * 点底部菜单的一项。当前页本身是菜单上直接来的：原地换掉。是从首页 / 更多压进来的：
 * 先退回来处那一格，再把它换成要去的页——否则每走一趟「更多」历史就长一格。
 */
export function usePhoneMenuNavigate(): (to: string) => void {
  const navigate = useNavigate();
  const { pathname } = useLocation();
  return useCallback(
    (to: string) => {
      const here = opened?.pathname === normalizePath(pathname) ? opened : null;
      const idx = historyIdx();
      const steps = here?.idx != null && idx !== null ? idx - here.idx + 1 : 0;
      opened = null;
      if (!here || steps <= 0 || idx === null || steps > idx) {
        void navigate(to, { replace: true });
        return;
      }
      if (to !== here.from) {
        // 排在 react-router 自己的监听之后：同一次事件里落地再换，来处那一页不会闪出来。
        window.addEventListener(
          "popstate",
          () => void navigate(to, { replace: true }),
          { once: true },
        );
      }
      void navigate(-steps);
    },
    [navigate, pathname],
  );
}

/** 测试用：模块级的记忆不能从上一条用例带进下一条。 */
export function resetPhoneNavMemory(): void {
  opened = null;
  lastSearch.clear();
}

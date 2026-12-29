import { useEffect, type RefObject } from "react";

/**
 * 手机各顶层页的滚动位置：切走再切回来停在原处，再点当前页回到顶部。
 *
 * 滚动区在各页自己的树里（有几页在共享包里），所以由外壳在主区上接滚动事件，按标签与
 * 类名认回同一个滚动区，页面不用各自登记。
 */
interface Kept {
  /** 空串 = 主区自己。 */
  tag: string;
  className: string;
  top: number;
}

const kept = new Map<string, Kept>();
/** 返回后跟这么久：各块陆续取到、高度还在变，够高了也可能再变。 */
const RESTORE_MS = 5_000;

/** `key` 是这一页的地址；null 时不记也不恢复。`restore` 为假 = 这次从头看。 */
export function useKeptScroll(
  mainRef: RefObject<HTMLElement | null>,
  key: string | null,
  restore = true,
): void {
  useEffect(() => {
    const main = mainRef.current;
    if (!main || key === null) return;

    let restoring = false;
    const onScroll = (e: Event) => {
      // 恢复途中的位置不是人停的，不记。
      if (restoring) return;
      const el = e.target;
      // 只认占了大半屏的那一个，页里的小滚动框不算。
      if (!(el instanceof HTMLElement)) return;
      if (el.clientHeight * 2 < main.clientHeight) return;
      kept.set(key, {
        tag: el === main ? "" : el.tagName,
        className: el.className,
        top: el.scrollTop,
      });
    };
    main.addEventListener("scroll", onScroll, { capture: true, passive: true });

    if (!restore) kept.delete(key);
    const want = kept.get(key);
    let stop = () => {};
    if (want && want.top > 0) {
      restoring = true;
      let anchored: HTMLElement | null = null;
      const apply = () => {
        const el =
          want.tag === ""
            ? main
            : [...main.querySelectorAll<HTMLElement>(want.tag)].find(
                (node) => node.className === want.className,
              );
        if (!el) return;
        // 上面的骨架换成内容时浏览器会跟着内容挪位置，恢复期间由这里说了算。
        anchored = el;
        el.style.overflowAnchor = "none";
        // 还没撑到那么高就先停在底，撑开一点跟着下去一点：内容比原来短时也留在附近。
        el.scrollTop = want.top;
      };
      const observer = new MutationObserver(apply);
      const gestures = ["pointerdown", "touchstart", "wheel", "keydown"];
      const timer = setTimeout(() => stop(), RESTORE_MS);
      stop = () => {
        restoring = false;
        observer.disconnect();
        clearTimeout(timer);
        if (anchored) anchored.style.overflowAnchor = "";
        for (const g of gestures) window.removeEventListener(g, stop, true);
      };
      // 人一动手就停，点底部菜单回到顶部也算，所以听整个窗口。
      for (const g of gestures)
        window.addEventListener(g, stop, { passive: true, capture: true });
      observer.observe(main, { childList: true, subtree: true });
      apply();
    }
    return () => {
      main.removeEventListener("scroll", onScroll, { capture: true });
      stop();
    };
    // 只看进来那一刻：之后换地址参数会改变导航类型，不该因此重来。
    // eslint-disable-next-line react-hooks/exhaustive-deps -- 见上
  }, [mainRef, key]);
}

export function scrollToTop(main: HTMLElement | null): void {
  if (!main) return;
  const still = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  for (const el of [main, ...main.querySelectorAll<HTMLElement>("*")]) {
    if (el.scrollTop > 0)
      el.scrollTo({ top: 0, behavior: still ? "auto" : "smooth" });
  }
}

/** 测试用：模块级的记忆不能从上一条用例带进下一条。 */
export function resetKeptScroll(): void {
  kept.clear();
}

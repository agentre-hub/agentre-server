import * as React from "react";
import { useTranslation } from "react-i18next";

type Phase = "idle" | "pulling" | "ready" | "refreshing";

/** 让出这么多就够了，松手会刷新；刷新时列表也停在这里，正好放下转圈。 */
const READY_PX = 56;
/** 再怎么拉也不会超过这么多：越拉越沉。 */
const MAX_PX = 120;
/** 松手后回位的过渡。跟手的时候没有过渡。 */
const SETTLE = "transform 260ms cubic-bezier(0.2, 0.8, 0.2, 1)";
const SETTLE_MS = 260;

/** 手指走的距离折算成列表让出的距离：起步跟手，之后越来越沉，趋近 MAX_PX。 */
const damp = (dy: number) => MAX_PX * (1 - Math.exp(-dy / (MAX_PX * 1.5)));

/**
 * 从按下的地方往外到主区，要跟着往下走的那个滚动区；有哪一层已经往下滚过就不是下拉。
 * 取最外面那个：里层的小滚动区不该单独被拉走。矮的不算，那是横着滑的一条筛选。
 */
function pulledScroller(
  from: EventTarget | null,
  root: HTMLElement,
): HTMLElement | null {
  let scroller: HTMLElement | null = null;
  for (
    let el = from instanceof HTMLElement ? from : null;
    el;
    el = el.parentElement
  ) {
    if (el.scrollTop > 0) return null;
    if (
      /auto|scroll/.test(getComputedStyle(el).overflowY) &&
      el.clientHeight >= root.clientHeight / 2
    )
      scroller = el;
    if (el === root) break;
  }
  return scroller;
}

/**
 * 手机列表页的下拉刷新：列表跟着手指往下走，转圈出现在让出的空当里，松手后停在那里
 * 直到读完。手势听在外壳主区上：各页的滚动区在自己的树里（有几页在共享包里），这样
 * 它们一处都不用改。
 *
 * 用原生监听而不是 React 的 onTouch*：弹层经 portal 挂在别处，React 事件会沿组件树冒
 * 上来，在弹层里往下拉也会被当成拉列表。
 */
export function PullToRefresh({
  targetRef,
  onRefresh,
}: {
  targetRef: React.RefObject<HTMLElement | null>;
  onRefresh: () => Promise<void>;
}) {
  const { t } = useTranslation();
  const [phase, setPhase] = React.useState<Phase>("idle");
  const gapRef = React.useRef<HTMLDivElement>(null);
  const onRefreshRef = React.useRef(onRefresh);
  React.useEffect(() => {
    onRefreshRef.current = onRefresh;
  });

  React.useEffect(() => {
    const root = targetRef.current;
    if (!root) return;
    const calm = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    let start: { x: number; y: number; scroller: HTMLElement } | null = null;
    let moved: HTMLElement | null = null;
    let pull = 0;
    let busy = false;
    let alive = true;
    let clearTimer: ReturnType<typeof setTimeout> | undefined;

    /** 列表与它上面的空当一起动：空当有多高，就露出多少转圈。 */
    const move = (px: number, follow: boolean) => {
      pull = px;
      const transition = follow || calm ? "none" : SETTLE;
      if (moved) {
        moved.style.transition = transition;
        moved.style.transform = px > 0 ? `translateY(${px}px)` : "";
      }
      const gap = gapRef.current;
      if (gap) {
        gap.style.setProperty("--pull", `${px}px`);
        gap.style.setProperty("--progress", `${Math.min(px / READY_PX, 1)}`);
        gap.style.transition = follow || calm ? "none" : "";
      }
    };
    const rest = () => {
      move(0, false);
      if (alive) setPhase("idle");
      const el = moved;
      moved = null;
      clearTimer = setTimeout(() => {
        if (el) el.style.transition = "";
      }, SETTLE_MS);
    };

    const onStart = (event: TouchEvent) => {
      const touch = event.touches[0];
      const scroller =
        !busy && event.touches.length === 1
          ? pulledScroller(event.target, root)
          : null;
      start = scroller
        ? { x: touch.clientX, y: touch.clientY, scroller }
        : null;
    };
    const onMove = (event: TouchEvent) => {
      if (!start) return;
      const touch = event.touches[0];
      const dy = touch.clientY - start.y;
      if (!moved) {
        // 方向在起步那一下就定：往上推或横着划，这一次手势就不再是下拉。
        if (dy <= Math.abs(touch.clientX - start.x)) {
          start = null;
          return;
        }
        clearTimeout(clearTimer);
        moved = start.scroller;
        const gap = gapRef.current;
        if (gap) {
          const top = gap.offsetParent?.getBoundingClientRect().top ?? 0;
          gap.style.top = `${moved.getBoundingClientRect().top - top}px`;
        }
      }
      // 位移由这里给：不拦的话 iOS 自己的回弹会再加一份。
      if (event.cancelable) event.preventDefault();
      move(damp(Math.max(dy, 0)), true);
      setPhase(pull >= READY_PX ? "ready" : "pulling");
    };
    const onEnd = () => {
      if (!start) return;
      start = null;
      if (!moved) return;
      if (pull < READY_PX) {
        rest();
        return;
      }
      busy = true;
      move(READY_PX, false);
      setPhase("refreshing");
      const settle = () => {
        busy = false;
        rest();
      };
      onRefreshRef.current().then(settle, settle);
    };
    const onCancel = () => {
      start = null;
      if (moved && !busy) rest();
    };

    root.addEventListener("touchstart", onStart, { passive: true });
    root.addEventListener("touchmove", onMove, { passive: false });
    root.addEventListener("touchend", onEnd);
    root.addEventListener("touchcancel", onCancel);
    // Android 的 Chrome 自己也有一套下拉（重载整页），两套不能叠着来。
    const html = document.documentElement;
    const before = html.style.overscrollBehaviorY;
    html.style.overscrollBehaviorY = "none";
    return () => {
      alive = false;
      if (moved) {
        moved.style.transition = "";
        moved.style.transform = "";
      }
      root.removeEventListener("touchstart", onStart);
      root.removeEventListener("touchmove", onMove);
      root.removeEventListener("touchend", onEnd);
      root.removeEventListener("touchcancel", onCancel);
      html.style.overscrollBehaviorY = before;
    };
  }, [targetRef]);

  return (
    <>
      <div
        ref={gapRef}
        data-testid="pull-to-refresh"
        data-phase={phase}
        aria-hidden="true"
        className="pointer-events-none absolute inset-x-0 z-10 flex h-(--pull) items-center justify-center overflow-hidden transition-[height] duration-[260ms] ease-out"
      >
        <Spinner phase={phase} />
      </div>
      <span role="status" className="sr-only">
        {phase === "refreshing" ? t("appShell.refreshing") : ""}
      </span>
    </>
  );
}

const RADIUS = 9;
const ROUND = 2 * Math.PI * RADIUS;

/** 拉的时候圆环跟着画满，画满就是可以松手了；刷新时缺一口的圆环转起来。 */
function Spinner({ phase }: { phase: Phase }) {
  const spinning = phase === "refreshing";
  return (
    <svg
      viewBox="0 0 24 24"
      className={
        spinning
          ? "size-6 shrink-0 animate-spin text-primary-text motion-reduce:animate-pulse"
          : "size-6 shrink-0 -rotate-90 text-primary-text opacity-(--progress)"
      }
    >
      <circle
        cx="12"
        cy="12"
        r={RADIUS}
        fill="none"
        stroke="currentColor"
        strokeWidth="2.25"
        strokeLinecap="round"
        strokeDasharray={ROUND}
        style={{
          strokeDashoffset: spinning
            ? ROUND * 0.25
            : `calc(${ROUND} * (1 - var(--progress, 0)))`,
        }}
      />
    </svg>
  );
}

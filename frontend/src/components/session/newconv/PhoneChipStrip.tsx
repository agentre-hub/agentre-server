import { cn, Skeleton } from "@agentre-hub/agentre-ui";
import {
  type ReactNode,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";

/**
 * 手机「新建对话」输入框上方那一行按钮（规格 2026-12-31-new-chat-options）：每颗按内容
 * 定宽，放不下就左右滑；右边还有时边缘淡出。`pending` = 前几颗设置还没读到，先占着位，
 * 读到后后面的按钮不跳。
 */
export function PhoneChipStrip({
  pending,
  settings,
  children,
}: {
  pending: boolean;
  /** 模型、思考力度、权限。 */
  settings: ReactNode;
  /** Agent、项目、设备。 */
  children: ReactNode;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const [more, setMore] = useState(false);
  const measure = useCallback(() => {
    const el = ref.current;
    // 留 1px：缩放下的小数宽度会让「滑到底」差一点点。
    if (el) setMore(el.scrollLeft + el.clientWidth < el.scrollWidth - 1);
  }, []);
  // 按钮的字一变（换了模型、读到了设备）总宽就变，所以每次渲染后都量；值没变不会重渲染。
  useEffect(measure);
  useEffect(() => {
    window.addEventListener("resize", measure);
    return () => window.removeEventListener("resize", measure);
  }, [measure]);

  return (
    <div
      ref={ref}
      data-testid="draft-chips"
      data-more={more || undefined}
      onScroll={measure}
      className={cn(
        "-mx-3 flex items-center gap-2 overflow-x-auto px-3 scrollbar-none",
        more &&
          "[mask-image:linear-gradient(to_right,#000_calc(100%_-_28px),transparent)]",
      )}
    >
      {settings}
      {pending ? (
        <Skeleton
          data-testid="strip-pending"
          aria-hidden="true"
          className="h-11 w-44 shrink-0 rounded-xl"
        />
      ) : null}
      {children}
    </div>
  );
}

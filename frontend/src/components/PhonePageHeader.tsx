/**
 * 手机页头：所有手机页（自己画页头的与外壳顶栏）共用这一份。
 *
 * - 52px，加 `env(safe-area-inset-top)` 往下推；白底（`bg-sheet`）——主屏幕 App 的系统
 *   状态栏是纯白的，页头用外框色就会在两块白之间夹出一条灰；
 * - 两种样子：底部菜单上的一级页没有返回键，标题靠左用大字；从别处点进来的页给 ‹，
 *   标题居中。标题本身是切换器的页（看板）恒为居中，与对话页一样；
 * - 左右按钮 44×44、图标 20px，图标的笔画对齐正文 16px 的左右沿；返回是 ‹
 *   （ChevronLeft），更多是 •••（Ellipsis）；
 * - 副行只在有内容时占位（保存态 idle 时渲染出空，`empty:hidden` 塌掉）。
 *
 * 顶部模糊那条不变量（AppShell 根 `fixed inset-x-0 top-0 h-dvh`）由外壳担。
 */
import { forwardRef, type ComponentProps, type ReactNode } from "react";

import { cn } from "@agentre-hub/agentre-ui";

import { MobileNavButton, useIsMenuPage } from "@/components/console/MobileNav";
import {
  PHONE_HEADER_BUTTON_CLASS,
  PHONE_HEADER_EDGE_CLASS,
} from "@/components/console/phoneHeaderButton";

export const PhoneHeaderButton = forwardRef<
  HTMLButtonElement,
  ComponentProps<"button"> & {
    /** 贴左 / 贴右的那一颗：图标与正文的左右沿对齐（见 PHONE_HEADER_EDGE_CLASS）。 */
    edge?: "start" | "end";
  }
>(function PhoneHeaderButton({ edge, className, type, ...rest }, ref) {
  return (
    <button
      ref={ref}
      type={type ?? "button"}
      className={cn(
        PHONE_HEADER_BUTTON_CLASS,
        edge && PHONE_HEADER_EDGE_CLASS[edge],
        className,
      )}
      {...rest}
    />
  );
});

export function PhonePageHeader({
  testId,
  leading,
  title,
  titleAs = "h1",
  subtitle,
  subtitleTestId,
  trailing,
  centered = false,
  className,
}: {
  testId?: string;
  /** 不给 = 这一页自己的返回键（`MobileNavButton`）；底部菜单上的一级页没有返回键。 */
  leading?: ReactNode;
  title?: ReactNode;
  /** 外壳顶栏用 span（页面正文可能自己有 h1）；标题是控件（看板的项目范围）时用 div。 */
  titleAs?: "h1" | "span" | "div";
  subtitle?: ReactNode;
  subtitleTestId?: string;
  trailing?: ReactNode;
  /** 一级页也用居中的小标题：标题本身是切换器的页（看板的项目范围，同对话页）。 */
  centered?: boolean;
  /** 个别页面需要叠加的类名。 */
  className?: string;
}) {
  const Title = titleAs;
  const menuPage = useIsMenuPage();
  const large = menuPage && leading === undefined && !centered;
  const subtitleNode =
    subtitle != null && subtitle !== false ? (
      <div
        data-testid={subtitleTestId}
        data-slot="phone-page-header-subtitle"
        className={cn(
          "flex max-w-full min-w-0 items-center truncate text-muted-foreground empty:hidden",
          large ? "text-xs" : "text-3xs leading-tight",
        )}
      >
        {subtitle}
      </div>
    ) : null;
  return (
    <header
      data-testid={testId}
      data-slot="phone-page-header"
      data-layout={large ? "large" : "center"}
      className={cn(
        "flex h-[calc(52px_+_env(safe-area-inset-top,0px))] shrink-0 items-center gap-1 bg-sheet px-4 pt-[env(safe-area-inset-top,0px)]",
        className,
      )}
    >
      {large ? (
        <div className="flex min-w-0 flex-1 items-baseline gap-2">
          <Title className="truncate text-2xl leading-tight font-bold text-foreground">
            {title}
          </Title>
          {subtitleNode}
        </div>
      ) : (
        <>
          {/* 左右两格等宽，标题才落在屏幕正中；标题太长时两格先让。 */}
          <div className="flex flex-1 basis-0 items-center">
            {leading === undefined ? <MobileNavButton /> : leading}
          </div>
          <div className="flex min-w-0 flex-col items-center justify-center gap-0.5">
            {title != null && title !== false ? (
              <Title className="max-w-full truncate text-prose leading-tight font-bold text-foreground">
                {title}
              </Title>
            ) : null}
            {subtitleNode}
          </div>
        </>
      )}
      <div
        className={cn(
          "flex items-center justify-end",
          !large && "flex-1 basis-0",
        )}
      >
        {trailing}
      </div>
    </header>
  );
}

/**
 * 手机整页：页头钉在上面不随内容滚，正文自己滚。配 `AppShell flush ownHeader` 用——
 * 非 flush 的主区自带 `px-4 py-5` 与滚动，页头落进去就成了一块内缩的灰框、跟着内容
 * 滚走（设置页第 5 项、设备页的问题）。
 */
export function PhonePage({
  header,
  strip,
  children,
  bodyClassName,
  testId,
}: {
  header: ReactNode;
  /**
   * 页头正下方的一条细带（「网络不稳定」，`IdentityUnstableStrip`），在滚动区外。宿主页
   * 画了它就要给 `AppShell` 传 `ownStrip`，否则壳会再压一条在内容顶上。
   */
  strip?: ReactNode;
  children: ReactNode;
  bodyClassName?: string;
  testId?: string;
}) {
  return (
    <div data-testid={testId} className="flex h-full min-h-0 min-w-0 flex-col">
      {header}
      {strip}
      <div
        data-slot="phone-page-body"
        className={cn(
          "relative min-h-0 min-w-0 flex-1 overflow-y-auto px-4 pt-2 pb-5",
          bodyClassName,
        )}
      >
        {children}
      </div>
    </div>
  );
}

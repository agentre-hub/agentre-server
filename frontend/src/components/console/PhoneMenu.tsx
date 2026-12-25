import { useSyncExternalStore } from "react";
import { useTranslation } from "react-i18next";
import { Link, useLocation } from "react-router-dom";
import { cn } from "@agentre-hub/agentre-ui";

import { backDismissLayerOf } from "@/hooks/use-back-dismiss";
import type { NavCounts } from "@/hooks/use-nav-counts";
import { usePhoneMenu } from "@/lib/phoneMenu";
import {
  DESTINATIONS,
  HOME_ENTRY,
  HOME_PATH,
  MORE_ENTRY,
  type NavEntry,
} from "./navDestinations";
import { NavBadge } from "./NavBadge";
import { phoneHref, usePhoneMenuNavigate, usePhonePlace } from "./phoneNav";

/** 按格数定宽：格少时收窄，五格在 320px 上由 max-w 压到屏内。 */
const WIDTH: Record<number, string> = {
  2: "w-40",
  3: "w-56",
  4: "w-68",
  5: "w-82",
};

function subscribeBody(notify: () => void): () => void {
  const observer = new MutationObserver(notify);
  observer.observe(document.body, {
    attributes: true,
    attributeFilter: ["data-scroll-locked"],
  });
  return () => observer.disconnect();
}

/**
 * 有没有弹层开着。进了历史的那些看记号；共享包自己开的模态框没有记号，看 Radix 给
 * body 打的滚动锁。
 */
function useOverlayOpen(): boolean {
  const layer = backDismissLayerOf(useLocation().state);
  const locked = useSyncExternalStore(subscribeBody, () =>
    document.body.hasAttribute("data-scroll-locked"),
  );
  return layer > 0 || locked;
}

/**
 * 手机底部的悬浮菜单（规格 2026-12-23「手机底部菜单」）：首页与更多固定在两端，中间最多
 * 三个由人自己选。放在外壳里、压在弹层（z-50）之下；内容的让位由外壳的
 * `--phone-menu-clearance` 给。
 */
export function PhoneMenu({
  counts,
  onScrollTop,
}: {
  counts: NavCounts;
  /** 再点当前页：回到顶部。 */
  onScrollTop: () => void;
}) {
  const { t } = useTranslation();
  const place = usePhonePlace();
  const menu = usePhoneMenu();
  const go = usePhoneMenuNavigate();
  if (useOverlayOpen()) return null;

  const items: NavEntry[] = [
    HOME_ENTRY,
    ...menu.map((key) => DESTINATIONS.find((d) => d.key === key)!),
    MORE_ENTRY,
  ];
  const appsLabel = counts.apps
    ? t("appShell.nav.appAccessBadge", { count: counts.apps })
    : null;

  return (
    <div data-slot="phone-menu" className="contents">
      <div
        aria-hidden="true"
        className="pointer-events-none absolute inset-x-0 bottom-0 z-20 h-24 bg-linear-to-t from-sheet from-35% to-transparent"
      />
      <nav
        aria-label={t("appShell.phoneMenu.title")}
        className={cn(
          "absolute inset-x-0 bottom-[calc(0.75rem_+_env(safe-area-inset-bottom,0px))] z-30 mx-auto flex max-w-[calc(100%_-_1rem)] rounded-full px-1.5 py-0.5",
          "bg-popover/82 shadow-md ring-[0.5px] ring-foreground/10 backdrop-blur-lg backdrop-saturate-150",
          WIDTH[items.length],
        )}
      >
        {items.map(({ key, to, labelKey, Icon }) => {
          const marked = place.marked === to;
          const badge =
            key === "home" && place.path !== HOME_PATH
              ? {
                  count: counts.home,
                  label: t("appShell.nav.homeBadge", {
                    count: counts.home ?? 0,
                  }),
                }
              : key === "apps"
                ? { count: counts.apps, label: appsLabel }
                : null;
          return (
            <Link
              key={key}
              data-key={key}
              to={phoneHref(to)}
              aria-current={marked ? "page" : undefined}
              onClick={(e) => {
                if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
                e.preventDefault();
                if (marked && place.origin === null && place.path === to)
                  onScrollTop();
                else go(phoneHref(to));
              }}
              className={cn(
                "flex h-12 min-w-max flex-1 flex-col items-center justify-center gap-0.5 rounded-full px-1 text-2xs whitespace-nowrap outline-none focus-visible:focus-outline-inset",
                // 320px 上五格放最长的三个英文名：字小一档、内边距减半才不溢出。
                "max-[340px]:px-0.5 max-[340px]:text-3xs",
                marked
                  ? "font-semibold text-primary-text"
                  : "text-muted-foreground",
              )}
            >
              <span className="relative">
                <Icon className="size-5" aria-hidden="true" />
                {badge ? (
                  <NavBadge
                    count={badge.count}
                    label={badge.label}
                    className="absolute -top-1.5 left-3 h-4 min-w-4 px-1"
                  />
                ) : null}
                {key === "more" && appsLabel && !menu.includes("apps") ? (
                  <span
                    title={appsLabel}
                    className="absolute -top-0.5 -right-1 size-2 rounded-full bg-status-waiting"
                  >
                    <span className="sr-only">{appsLabel}</span>
                  </span>
                ) : null}
              </span>
              {/* 与左右内边距合起来不小于 44px。 */}
              <span className="min-w-9 text-center max-[340px]:min-w-10">
                {t(labelKey)}
              </span>
            </Link>
          );
        })}
      </nav>
    </div>
  );
}

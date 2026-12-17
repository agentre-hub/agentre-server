import { createContext, useCallback, useContext, type ReactNode } from "react";
import { ChevronLeft, Menu } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link, useLocation, useNavigate, type To } from "react-router-dom";

import {
  Dialog,
  DialogContent,
  DialogTitle,
  cn,
} from "@agentre-hub/agentre-ui";
import { useBackDismiss } from "@/hooks/use-back-dismiss";
import { PHONE_HEADER_BUTTON_CLASS } from "@/components/PhonePageHeader";

/**
 * 手机外壳的导航件（规格 2026-11-05 手机 PWA「外壳与导航」）：左抽屉取代底部 TabBar。
 *
 * 抽屉的开合状态由 AppShell 持有，经这里的 context 递给页头上的 ☰：自己画页头的页
 * （对话列表、对话页）同样用 `MobileNavButton`，不必各自再造一个开关。
 */
const MobileDrawerContext = createContext<{ open: () => void } | null>(null);

export const MobileDrawerProvider = MobileDrawerContext.Provider;

/** 手机顶层页：页头左侧是 ☰。其余（对话、Agent 详情等）是返回。 */
const TOP_LEVEL_PATHS = new Set([
  "/overview",
  "/chat",
  "/issues",
  "/org",
  "/devices",
  "/plugins",
  "/apps",
  "/settings",
  "/account",
]);

/** 管理后台的七页：与控制台顶层页一样给 ☰；再深一层（账号详情）才是返回。 */
const ADMIN_TOP_LEVEL_PATHS = new Set([
  "/admin/overview",
  "/admin/accounts",
  "/admin/devices",
  "/admin/connections",
  "/admin/usage",
  "/admin/settings",
  "/admin/audit",
]);

function isTopLevelPath(pathname: string): boolean {
  const normalized =
    pathname.length > 1 ? pathname.replace(/\/+$/, "") : pathname;
  return (
    TOP_LEVEL_PATHS.has(normalized) || ADMIN_TOP_LEVEL_PATHS.has(normalized)
  );
}

/**
 * `/chat?axis=machine&machine=<设备>` 是从设备详情「查看这台机器的对话」下钻进来的
 * （App.tsx 的 DeviceSessionsRedirect 落成这个地址）：它虽在 /chat 下，却是设备的子页，
 * 页头给 ‹ 回设备（D3、I20）。不带 `machine` 的机器轴是抽屉进来的整页范围，仍是 ☰。
 */
function deviceDrillDownOf(pathname: string, search: string): string | null {
  if (pathname.replace(/\/+$/, "") !== "/chat") return null;
  const params = new URLSearchParams(search);
  if (params.get("axis") !== "machine") return null;
  const id = Number(params.get("machine"));
  return Number.isInteger(id) && id > 0 ? `/devices/${id}` : null;
}

/** 没有可退的历史（直接打开深链、PWA 冷启动）时，返回落到它所属的顶层页。 */
function parentOf(pathname: string): string {
  const parts = pathname.split("/").filter(Boolean);
  // 管理后台的上一层是它所在的列表，不是 /admin（那会再重定向回概览）。
  if (parts[0] === "admin") {
    if (parts.length <= 2) return "/admin/overview";
    return `/${parts.slice(0, 2).join("/")}`;
  }
  return parts[0] ? `/${parts[0]}` : "/";
}

/**
 * 手机页头的「返回」（含逐层页的上一层）：有本站内可退的历史就退一格 —— 与浏览器 /
 * 系统的返回键是同一条路，历史不会越点越长；没有（直接打开深链、PWA 冷启动）时原地
 * 换成 `fallback`，不把人带出本站。
 */
export function useMobileBack(): (fallback: To) => void {
  const navigate = useNavigate();
  return useCallback(
    (fallback: To) => {
      // react-router 在浏览器历史的 state.idx 记着自己的位置；0 表示这一页就是入口。
      const idx = (window.history.state as { idx?: number } | null)?.idx;
      if (typeof idx === "number" && idx > 0) navigate(-1);
      else navigate(fallback, { replace: true });
    },
    [navigate],
  );
}

// 与手机页头其它图标键同一份（PhonePageHeader），贴左那一颗抵掉页头内边距的一半。
const BUTTON_CLASS = cn(PHONE_HEADER_BUTTON_CLASS, "-ml-2");

/** 页头左侧：顶层页 ☰（开抽屉），非顶层页返回。命中区 44px。 */
export function MobileNavButton() {
  const { t } = useTranslation();
  const { pathname, search } = useLocation();
  const back = useMobileBack();
  const drawer = useContext(MobileDrawerContext);
  const drillDownParent = deviceDrillDownOf(pathname, search);

  if (isTopLevelPath(pathname) && drawer && !drillDownParent) {
    return (
      <button
        type="button"
        aria-label={t("appShell.drawer.open")}
        onClick={drawer.open}
        className={BUTTON_CLASS}
      >
        <Menu className="size-5" aria-hidden="true" />
      </button>
    );
  }
  return (
    <button
      type="button"
      aria-label={t("appShell.drawer.back")}
      onClick={() => back(drillDownParent ?? parentOf(pathname))}
      className={BUTTON_CLASS}
    >
      <ChevronLeft className="size-5" aria-hidden="true" />
    </button>
  );
}

export interface MobileDrawerAccount {
  name: string;
  email: string;
}

/**
 * 左抽屉：宽 84%、最宽 320px，从左滑入 220ms ease-out；遮罩可点关。
 * 动画只在 motion-safe 下挂，「减弱动态效果」时直接出现。
 *
 * 用共享包的 Dialog 当底座（焦点陷阱、Escape、遮罩点击都是它的），这里只换定位。
 * 内容由 AppShell 摆（导航项要它手里的角标与设备数），点到任一链接即关：
 * 外层 onClick 接住冒泡上来的链接点击。
 */
export function MobileDrawer({
  open,
  onOpenChange,
  title,
  account,
  children,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  account: ReactNode;
  children: ReactNode;
}) {
  const location = useLocation();
  const navigate = useNavigate();
  // 系统返回先关抽屉（D1）：抽屉开着时历史里有它的一条记号。
  useBackDismiss(open, () => onOpenChange(false));
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        showCloseButton={false}
        aria-describedby={undefined}
        // 打开时焦点落在当前页那一项（D5），而不是 DOM 里最后一个可聚焦的（语言）。
        onOpenAutoFocus={(e) => {
          const current =
            e.currentTarget instanceof HTMLElement
              ? e.currentTarget.querySelector<HTMLElement>(
                  '[aria-current="page"]',
                )
              : null;
          if (!current) return;
          e.preventDefault();
          current.focus();
        }}
        // 抽屉里的链接：跳转改成 replace，换掉抽屉压在历史里的那条记号——从新页返回一
        // 次就回到打开抽屉的那页（抽屉关着），不会先落在一条抽屉的残留上。换掉记号后
        // useBackDismiss 看到路由变了自己会收抽屉；这里不直接关，退记号的 navigate(-1)
        // 会把刚跳的页退回来。点到的就是当前页：拦下跳转，当作普通的关闭。
        onClickCapture={(e) => {
          const link = (e.target as HTMLElement).closest("a");
          if (!link || link.target) return;
          if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
          if (link.origin !== window.location.origin) return;
          e.preventDefault();
          const to = link.pathname + link.search + link.hash;
          if (to === location.pathname + location.search + location.hash) {
            onOpenChange(false);
          } else {
            void navigate(to, { replace: true });
          }
        }}
        className={cn(
          "left-0 top-0 h-dvh w-[84%] max-w-[320px] translate-x-0 translate-y-0 rounded-none rounded-r-xl bg-chrome",
          "flex flex-col gap-3 p-3 pt-[calc(12px_+_env(safe-area-inset-top,0px))] pb-[calc(12px_+_env(safe-area-inset-bottom,0px))]",
          "duration-[220ms] ease-out",
          "motion-safe:data-[state=open]:slide-in-from-left motion-safe:data-[state=closed]:slide-out-to-left",
          "motion-safe:data-[state=open]:slide-in-from-top-0 motion-safe:data-[state=closed]:slide-out-to-top-0",
          "motion-safe:data-[state=open]:zoom-in-100 motion-safe:data-[state=closed]:zoom-out-100",
        )}
      >
        <DialogTitle className="sr-only">{title}</DialogTitle>
        {account}
        {children}
      </DialogContent>
    </Dialog>
  );
}

/** 抽屉里的分组小标题。 */
export function DrawerSectionLabel({ children }: { children: ReactNode }) {
  return (
    <div className="px-2.5 pt-2 text-3xs font-semibold uppercase tracking-wide text-muted-foreground">
      {children}
    </div>
  );
}

/** 抽屉顶部的账号区：头像 + 名字 + 邮箱，整块点进账号页。 */
export function DrawerAccount({ name, email }: MobileDrawerAccount) {
  return (
    <Link
      to="/account"
      className="flex min-h-[52px] items-center gap-3 rounded-md px-2 hover:bg-rail-accent focus-visible:focus-outline outline-none"
    >
      <span className="flex size-9 shrink-0 items-center justify-center rounded-full bg-primary-soft text-sm font-semibold text-primary-text">
        {name.charAt(0)}
      </span>
      <span className="min-w-0 flex-1">
        <span className="block truncate text-aux font-semibold text-foreground">
          {name}
        </span>
        <span className="block truncate text-3xs text-muted-foreground">
          {email}
        </span>
      </span>
    </Link>
  );
}

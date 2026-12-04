import { useCallback, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
  ArrowLeft,
  Cable,
  HardDrive,
  LayoutDashboard,
  Monitor,
  ScrollText,
  Settings as SettingsIcon,
  Users,
} from "lucide-react";

import AppControls from "@/components/AppControls";
import {
  ConsoleNavItem,
  DrawerAccount,
  MobileDrawer,
  MobileDrawerProvider,
  MobileNavButton,
} from "@/components/console";
import { PhonePageHeader } from "@/components/PhonePageHeader";
import { useIsMobile } from "@/components/use-is-mobile";
import { UserMenu } from "@/components/UserMenu";
import { useMe } from "@/hooks/use-me";
import { agentreLogoUrl, cn } from "@agentre-hub/agentre-ui";

/**
 * 管理后台外壳（规格「管理员与入口」）：与控制台同一条「外框 + 内容页」——
 * 桌面 224px 侧栏、52px 顶栏；手机顶栏的 ☰ / ‹ 打开抽屉或回到上一层。
 *
 * 页面 API：每页把自己的标题交给 `title`，标题下钻时手机用 `mobileTitle` 换一个
 * 更短的说法；`right` 是顶栏右侧的动作，`mobileTrailing` 只给手机；整块主区由页面
 * 自己接管时传 `flushMobile`（只影响手机）。导航、账号区与「管理」标记由外壳统一
 * 摆，页面不再各自拼一遍。
 *
 * 侧栏底部的「返回控制台」是普通导航项（去 /overview）；下面的用户菜单沿用控制台
 * 那一份，管理员身份、连接状态与登出都在里面。
 */
export default function AdminShell({
  title,
  right,
  mobileTitle,
  mobileTrailing,
  flushMobile = false,
  children,
}: {
  title: string;
  right?: ReactNode;
  mobileTitle?: ReactNode;
  mobileTrailing?: ReactNode;
  flushMobile?: boolean;
  children?: ReactNode;
}) {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  const { me } = useMe();
  const [drawerOpen, setDrawerOpen] = useState(false);
  const openDrawer = useCallback(() => setDrawerOpen(true), []);

  // 逐项写字面量 key：i18n 的「没有读者」守卫认不出拼出来的导航键。
  const navItems = [
    {
      to: "/admin/overview",
      label: t("adminShell.nav.overview"),
      Icon: LayoutDashboard,
    },
    {
      to: "/admin/accounts",
      label: t("adminShell.nav.accounts"),
      Icon: Users,
    },
    {
      to: "/admin/devices",
      label: t("adminShell.nav.devices"),
      Icon: Monitor,
    },
    {
      to: "/admin/connections",
      label: t("adminShell.nav.connections"),
      Icon: Cable,
    },
    {
      to: "/admin/usage",
      label: t("adminShell.nav.usage"),
      Icon: HardDrive,
    },
    {
      to: "/admin/settings",
      label: t("adminShell.nav.settings"),
      Icon: SettingsIcon,
    },
    {
      to: "/admin/audit",
      label: t("adminShell.nav.audit"),
      Icon: ScrollText,
    },
  ];

  const brand = (
    <div className="flex h-10 min-w-0 items-center gap-2 p-1.5">
      <img
        src={agentreLogoUrl}
        alt=""
        aria-hidden="true"
        className="size-8 shrink-0 object-contain"
        draggable={false}
      />
      <span className="truncate text-prose font-semibold text-foreground">
        {t("authLayout.brand")}
      </span>
      <span
        data-testid="admin-mode-badge"
        className="shrink-0 rounded-md bg-status-waiting-bg px-1.5 py-0.5 text-3xs font-semibold text-status-waiting-text"
      >
        {t("adminShell.brandBadge")}
      </span>
    </div>
  );

  const items = (touch: boolean) => (
    <div className="flex flex-col gap-0.5">
      {navItems.map((item) => (
        <ConsoleNavItem
          key={item.to}
          to={item.to}
          label={item.label}
          Icon={item.Icon}
          touch={touch}
        />
      ))}
    </div>
  );

  const backToConsole = (touch: boolean) => (
    <ConsoleNavItem
      to="/overview"
      label={t("adminShell.backToConsole")}
      Icon={ArrowLeft}
      touch={touch}
    />
  );

  return (
    <MobileDrawerProvider value={{ open: openDrawer }}>
      <div
        data-testid="admin-shell"
        className="group/shell fixed inset-x-0 top-0 flex h-dvh flex-col overflow-hidden bg-chrome md:flex-row"
      >
        {!isMobile && (
          <nav
            aria-label={t("adminShell.drawer.title")}
            className="group/nav relative flex w-[224px] shrink-0 flex-col gap-3 bg-chrome p-3"
          >
            {brand}
            {items(false)}
            <div className="flex-1" />
            {backToConsole(false)}
            {me ? <UserMenu me={me} /> : null}
          </nav>
        )}

        <div className="flex min-h-0 min-w-0 flex-1 flex-col">
          {isMobile ? (
            <PhonePageHeader
              testId="admin-topbar"
              leading={<MobileNavButton />}
              title={mobileTitle ?? title}
              titleAs="span"
              trailing={mobileTrailing ?? right}
            />
          ) : (
            <header
              data-testid="admin-topbar"
              className="flex h-[calc(52px_+_env(safe-area-inset-top,0px))] shrink-0 items-center gap-3 bg-chrome px-4 pt-[env(safe-area-inset-top,0px)]"
            >
              <span className="truncate text-prose font-bold text-foreground">
                {title}
              </span>
              <span className="flex-1" />
              {right}
              <AppControls />
            </header>
          )}

          <div className="flex min-h-0 min-w-0 flex-1">
            <div
              data-testid="app-sheet"
              className={cn(
                "flex min-h-0 min-w-0 flex-1 flex-col",
                isMobile ? "bg-sheet" : "content-sheet",
              )}
            >
              <main
                className={cn(
                  "min-h-0 min-w-0 flex-1",
                  isMobile && flushMobile
                    ? "overflow-hidden"
                    : "overflow-y-auto px-4 pt-5 pb-[max(1.25rem,env(safe-area-inset-bottom,0px))] md:px-8 md:py-6",
                )}
              >
                {children}
              </main>
            </div>
          </div>
        </div>
      </div>

      {isMobile ? (
        <MobileDrawer
          open={drawerOpen}
          onOpenChange={setDrawerOpen}
          title={t("adminShell.drawer.title")}
          account={
            me ? (
              <DrawerAccount name={me.display_name} email={me.email} />
            ) : null
          }
        >
          <div className="px-1.5">{brand}</div>
          {items(true)}
          <div className="flex-1" />
          {backToConsole(true)}
          <AppControls />
        </MobileDrawer>
      ) : null}
    </MobileDrawerProvider>
  );
}

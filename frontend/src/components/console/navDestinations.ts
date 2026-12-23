import {
  Cable,
  CircleDollarSign,
  HardDrive,
  LayoutDashboard,
  Monitor,
  ScrollText,
  Settings as SettingsIcon,
  Users,
  type LucideIcon,
} from "lucide-react";

/**
 * 菜单去得到哪些页，只在这里写一份：AppShell / AdminShell 照它画抽屉与导航，
 * MobileNavButton 照它判断页头左侧该是 ☰ 还是返回。
 *
 * 单独成文件是为了不绕圈：两个外壳都引用 MobileNav，MobileNav 不能再反过来引用外壳。
 */

export const CHAT_PATH = "/chat";

/** 手机抽屉里的两组目的地（规格 2026-11-05「外壳与导航」），顺序即显示顺序。 */
export const DRAWER_MAIN: readonly string[] = [
  CHAT_PATH,
  "/issues",
  "/reviews",
  "/org",
  "/devices",
  "/automations",
  "/plugins",
  "/apps",
];
export const DRAWER_MORE: readonly string[] = ["/overview", "/settings"];

/** 抽屉顶部的账号区去的那一页。 */
export const ACCOUNT_PATH = "/account";

/** 管理后台的导航项，桌面侧栏与手机抽屉同一份。 */
export const ADMIN_NAV: readonly {
  to: string;
  labelKey: string;
  Icon: LucideIcon;
}[] = [
  {
    to: "/admin/overview",
    labelKey: "adminShell.nav.overview",
    Icon: LayoutDashboard,
  },
  { to: "/admin/accounts", labelKey: "adminShell.nav.accounts", Icon: Users },
  { to: "/admin/devices", labelKey: "adminShell.nav.devices", Icon: Monitor },
  {
    to: "/admin/connections",
    labelKey: "adminShell.nav.connections",
    Icon: Cable,
  },
  { to: "/admin/usage", labelKey: "adminShell.nav.usage", Icon: HardDrive },
  {
    to: "/admin/models",
    labelKey: "adminShell.nav.models",
    Icon: CircleDollarSign,
  },
  {
    to: "/admin/settings",
    labelKey: "adminShell.nav.settings",
    Icon: SettingsIcon,
  },
  { to: "/admin/audit", labelKey: "adminShell.nav.audit", Icon: ScrollText },
];

const TOP_LEVEL_PATHS: ReadonlySet<string> = new Set([
  ...DRAWER_MAIN,
  ...DRAWER_MORE,
  ACCOUNT_PATH,
  ...ADMIN_NAV.map((item) => item.to),
]);

/** 手机顶层页：菜单里去得到的每一页。其余（对话、Agent 详情等）页头给返回。 */
export function isTopLevelPath(pathname: string): boolean {
  const normalized =
    pathname.length > 1 ? pathname.replace(/\/+$/, "") : pathname;
  return TOP_LEVEL_PATHS.has(normalized);
}

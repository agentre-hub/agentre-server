import {
  Building2,
  Cable,
  CircleDollarSign,
  Ellipsis,
  GitPullRequestArrow,
  HardDrive,
  House,
  KanbanSquare,
  LayoutDashboard,
  LayoutGrid,
  MessagesSquare,
  Monitor,
  Puzzle,
  ScrollText,
  Settings as SettingsIcon,
  Users,
  Zap,
  type LucideIcon,
} from "lucide-react";

/**
 * 控制台去得到哪些页，只在这里写一份：桌面侧栏、手机底部菜单、「更多」与「编辑菜单」
 * 都照它画，页头左侧要不要返回也照它判断。
 *
 * 单独成文件是为了不绕圈：外壳引用 MobileNav / PhoneMenu，它们不能再反过来引用外壳。
 */

export const HOME_PATH = "/home";
export const MORE_PATH = "/more";
export const MENU_EDIT_PATH = "/more/menu";
/** 完整的活跃统计：首页下面的一页，不是单独的去处（规格 2026-12-29）。 */
export const STATS_PATH = "/home/stats";
/** 「更多」顶上那一块去的页。 */
export const ACCOUNT_PATH = "/account";

export type DestinationKey =
  | "chat"
  | "issues"
  | "reviews"
  | "automations"
  | "devices"
  | "org"
  | "plugins"
  | "apps"
  | "settings";

export interface NavEntry<K extends string = string> {
  key: K;
  to: string;
  labelKey: string;
  Icon: LucideIcon;
}

export interface Destination extends NavEntry<DestinationKey> {
  /** 「更多」里分成几张卡：同号的在一张上。 */
  group: 1 | 2 | 3;
}

/** 首页与更多固定在底部菜单两端；桌面侧栏只有首页。 */
export const HOME_ENTRY: NavEntry<"home"> = {
  key: "home",
  to: HOME_PATH,
  labelKey: "nav.home",
  Icon: House,
};
export const MORE_ENTRY: NavEntry<"more"> = {
  key: "more",
  to: MORE_PATH,
  labelKey: "nav.more",
  Icon: Ellipsis,
};

/** 首页之外的九个去处，顺序即侧栏、「更多」与「编辑菜单」的顺序。 */
export const DESTINATIONS: readonly Destination[] = [
  {
    key: "chat",
    to: "/chat",
    labelKey: "nav.chat",
    Icon: MessagesSquare,
    group: 1,
  },
  {
    key: "issues",
    to: "/issues",
    labelKey: "nav.issues",
    Icon: KanbanSquare,
    group: 1,
  },
  {
    key: "reviews",
    to: "/reviews",
    labelKey: "nav.reviews",
    Icon: GitPullRequestArrow,
    group: 1,
  },
  {
    key: "automations",
    to: "/automations",
    labelKey: "nav.automations",
    Icon: Zap,
    group: 1,
  },
  {
    key: "devices",
    to: "/devices",
    labelKey: "nav.devices",
    Icon: Monitor,
    group: 2,
  },
  { key: "org", to: "/org", labelKey: "nav.org", Icon: Building2, group: 2 },
  {
    key: "plugins",
    to: "/plugins",
    labelKey: "nav.plugins",
    Icon: Puzzle,
    group: 2,
  },
  {
    key: "apps",
    to: "/apps",
    labelKey: "nav.apps",
    Icon: LayoutGrid,
    group: 2,
  },
  {
    key: "settings",
    to: "/settings",
    labelKey: "nav.settings",
    Icon: SettingsIcon,
    group: 3,
  },
];

/** 去掉末尾的斜杠；根地址原样。 */
export function normalizePath(pathname: string): string {
  return pathname.length > 1 ? pathname.replace(/\/+$/, "") : pathname;
}

const PHONE_MENU_PATHS: ReadonlySet<string> = new Set([
  HOME_PATH,
  MORE_PATH,
  MENU_EDIT_PATH,
  ACCOUNT_PATH,
  STATS_PATH,
  ...DESTINATIONS.map((d) => d.to),
]);

/** 手机上带底部菜单的页：首页与它下面的统计、更多、编辑菜单、账号与各去处的顶层。 */
export function hasPhoneMenu(pathname: string): boolean {
  return PHONE_MENU_PATHS.has(normalizePath(pathname));
}

/** 管理后台的导航项，桌面侧栏与它自己的手机抽屉同一份。 */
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

/** 管理后台菜单里去得到的页：手机页头给 ☰，更深的给返回。 */
export function isAdminTopLevel(pathname: string): boolean {
  const path = normalizePath(pathname);
  return ADMIN_NAV.some((item) => item.to === path);
}

/** 手机上能下拉刷新的页：首页、活跃统计与各数据列表；设置、更多、编辑菜单没有要重读的东西。 */
export function isRefreshablePath(pathname: string): boolean {
  const path = normalizePath(pathname);
  return (
    path === HOME_PATH ||
    path === STATS_PATH ||
    DESTINATIONS.some((d) => d.key !== "settings" && d.to === path)
  );
}

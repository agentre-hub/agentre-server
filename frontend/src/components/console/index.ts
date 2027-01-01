/**
 * 共享控制台视觉基础：被多页面重复
 * 消费的最小原语集。页面只能组合这些组件，不得复制其尺寸/状态颜色/字阶/
 * 交互语义。
 *
 * InlineEmpty 是索引栏里的窄栏变体（见其自身注释）。
 * 行级菜单用共享包的 DropdownMenu。
 */
export { ConsoleNavItem } from "./ConsoleNavItem";
export { CardLoadError } from "./CardLoadError";
export { EmptyState } from "./EmptyState";
export { FailureNotice } from "./FailureNotice";
export { InlineEmpty } from "./InlineEmpty";
export { Metric } from "./Metric";
export { NavBadge } from "./NavBadge";
export { PhoneMenu } from "./PhoneMenu";
export { StatusMark, type StatusTone } from "./StatusMark";
export {
  DrawerAccount,
  MobileDrawer,
  MobileDrawerProvider,
  MobileNavButton,
  useMobileBack,
} from "./MobileNav";

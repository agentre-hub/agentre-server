import type { ComponentPropsWithRef } from "react";
import { NavLink } from "react-router-dom";
import type { LucideIcon } from "lucide-react";

import { NavBadge } from "@/components/console/NavBadge";
import {
  cn,
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "@agentre-hub/agentre-ui";

/**
 * 控制台导航项（Pencil 正式组件 ZC7pI NavItem）。
 *
 * 尺寸契约：h-[34px] rounded-md px-2.5、17px 图标、13px 文案。
 * 状态：它坐在外框上，active = 抬起面（raised）+ primary-text；idle = muted +
 * 外框那一档的悬停提亮（rail-accent——外框比任何内容面都暗，悬停是提亮不是压暗）。尾部数据按需出现、全部诚实：badge 只在 >0 时渲染，
 * meta 由调用方在拿到真实数据后才传。不渲染就不会谎报。
 *
 * `collapsed` 是 56px 图标栏那一档（外壳的侧栏可以收起）。收窄改的是**排布**，
 * 不是这一项还剩多少信息：
 *   - 文案退成 sr-only 而不是删掉——图标不是名字，链接的可访问名不能因为
 *     视觉上收窄就没了；
 *   - badge 挪到图标角上：它是这条栏上唯一会变的东西，收窄不该把它变没；
 *   - meta（设备在线/全部）进悬浮说明：一行 mono 数字在 56px 里排不下，
 *     但「丢掉」和「换个地方说」是两回事。
 *
 * 收起后的说明用共享包的 Tooltip、不等待：11 个图标光看认不全，浏览器自带的 title
 * 要停近一秒才出来。展开时文案就在旁边，不再弹一遍。
 */
export function ConsoleNavItem(props: ConsoleNavItemProps) {
  if (!props.collapsed) return <NavItemLink {...props} />;
  const { label, badge, badgeLabel, meta } = props;
  const notes = [badge ? badgeLabel : null, meta].filter(Boolean).join(" ");
  return (
    <TooltipProvider delayDuration={0}>
      <Tooltip>
        <TooltipTrigger asChild>
          <NavItemLink {...props} />
        </TooltipTrigger>
        <TooltipContent side="right" className="px-2.5 py-1.5">
          <span className="font-medium">{label}</span>
          {notes ? (
            <span className="text-muted-foreground"> {notes}</span>
          ) : null}
        </TooltipContent>
      </Tooltip>
    </TooltipProvider>
  );
}

interface ConsoleNavItemProps {
  to: string;
  label: string;
  Icon: LucideIcon;
  /** 等人处理的件数：>0 才渲染琥珀徽标（见 NavBadge）。 */
  badge?: number | null;
  /** 那个数是什么（「N 件事等你」「N 个应用等你授权」）。 */
  badgeLabel?: string | null;
  /** 设备在线/全部等 mono 元信息。 */
  meta?: string | null;
  /** 56px 图标栏形态：只留图标，其余信息各自换个位置。 */
  collapsed?: boolean;
  /** 管理后台手机抽屉里的一档：行高 44px（触屏命中区），其余不变。 */
  touch?: boolean;
}

/**
 * 链接本体。`rest` 接的是 TooltipTrigger 递下来的事件与 aria-describedby。className 在
 * 这里面定：NavLink 的 className 是函数，写在 Trigger 的直接子元素上会被它拼成字符串。
 */
function NavItemLink({
  to,
  label,
  Icon,
  badge,
  badgeLabel,
  meta,
  collapsed = false,
  touch = false,
  ...rest
}: ConsoleNavItemProps &
  Omit<ComponentPropsWithRef<typeof NavLink>, keyof ConsoleNavItemProps>) {
  return (
    <NavLink {...rest} to={to} className={navItemClass(collapsed, touch)}>
      <Icon className="size-[17px] shrink-0" aria-hidden="true" />
      <span
        className={cn(
          "min-w-0 flex-1 truncate text-aux font-medium",
          collapsed && "sr-only",
        )}
      >
        {label}
      </span>
      <NavBadge
        count={badge}
        label={badgeLabel}
        nativeHint={!collapsed}
        className={cn(
          collapsed && "absolute right-0.5 top-0 h-[15px] min-w-[15px] px-1",
        )}
      />
      {meta && !collapsed ? (
        <span className="shrink-0 font-mono text-3xs font-semibold text-muted-foreground">
          {meta}
        </span>
      ) : null}
    </NavLink>
  );
}

function navItemClass(collapsed: boolean, touch: boolean) {
  return ({ isActive }: { isActive: boolean }) =>
    cn(
      "relative flex w-full shrink-0 items-center gap-2.5 rounded-md transition-colors",
      touch ? "h-11" : "h-[34px]",
      collapsed ? "justify-center px-0" : "px-2.5",
      isActive
        ? "bg-raised text-primary-text"
        : "text-muted-foreground hover:bg-rail-accent hover:text-foreground",
    );
}

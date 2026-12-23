import { useCallback, useEffect, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
  Building2,
  ChevronLeft,
  ChevronRight,
  GitPullRequestArrow,
  KanbanSquare,
  LayoutDashboard,
  LayoutGrid,
  MessagesSquare,
  Monitor,
  Puzzle,
  Settings as SettingsIcon,
  WifiOff,
  Zap,
} from "lucide-react";

import AppControls from "@/components/AppControls";
import { ConnectionEscape } from "@/components/ConnectionStatus";
import { ConsoleNavItem } from "@/components/console";
import { PhonePageHeader } from "@/components/PhonePageHeader";
import {
  DrawerAccount,
  DrawerSectionLabel,
  MobileDrawer,
  MobileDrawerProvider,
  MobileNavButton,
} from "@/components/console";
import {
  CHAT_PATH,
  DRAWER_MAIN,
  DRAWER_MORE,
} from "@/components/console/navDestinations";
import { useIsMobile } from "@/components/use-is-mobile";
import { useKeyboardViewport } from "@/components/use-keyboard-viewport";
import UpdateAvailableBar from "@/components/UpdateAvailableBar";
import { UserMenu } from "@/components/UserMenu";
import { useAccountChannel } from "@/hooks/use-account-channel";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { useMe } from "@/hooks/use-me";
import {
  AccountChannelDevicePresence,
  AccountChannelMirrorChanged,
  AccountChannelSyncVersion,
} from "@/lib/accountChannel";
import { fetchPendingAppAccessCount } from "@/lib/appAccess";
import { deviceRoster, runsSessions } from "@/lib/devices";
import { readNavCollapsed, writeNavCollapsed } from "@/lib/navCollapsed";
import { attentionRoster, type AttentionCounts } from "@/lib/attentionCount";
import {
  reviewNeedsMeRoster,
  subscribeReviewLiveWaitingChanges,
} from "@/lib/reviews";
import { agentreLogoUrl, cn } from "@agentre-hub/agentre-ui";

/** /v1/devices 只取算设备 Meta 需要的字段。 */
interface DeviceMeta {
  online: number;
  total: number;
}

interface NavItem {
  to: string;
  labelKey: string;
  Icon: typeof LayoutDashboard;
  /** 设备：/v1/devices 在线/全部，与总览 tile 同一口径（取到才渲染 Meta）。 */
  meta?: DeviceMeta | null;
  /** 手机抽屉里换用的名字（「Agent 与组织」「活跃统计」）；不写就沿用 labelKey。 */
  drawerLabelKey?: string;
  /** 对话：账号里此刻需要你的条数（取到且 > 0 才渲染角标）。 */
  badge?: number | null;
  /** 那个数是怎么来的（「N 条等你处理 · M 条未读」）。 */
  badgeLabel?: string | null;
}

/**
 * 身份核对失败、用着本地身份时的「网络不稳定」细条（规格 2026-11-25 决策 A3，对比稿
 * d1 B 帧 3）：不换页、不挡操作，只说一句屏上是刚才的内容、正在重试。
 *
 * 只此一份：外壳自己摆它，自画页头、页头又高过 52px 的页（手机对话首页）拿 `ownStrip`
 * 接过去，摆进自己的页头下方。
 */
export function IdentityUnstableStrip() {
  const { t } = useTranslation();
  return (
    <div
      role="status"
      data-testid="identity-unstable"
      className="flex shrink-0 items-center gap-2 bg-status-waiting-bg px-4 py-1.5 text-xs text-status-waiting-text"
    >
      <WifiOff className="size-3.5 shrink-0" aria-hidden="true" />
      <span className="min-w-0 truncate">{t("appShell.unstable")}</span>
    </div>
  );
}

/**
 * 账号级控制台的外壳：桌面 224px SideNav（R969Y：Brand / 6 导航项 /
 * 账号区）+ 52px TopBar（title 槽 + right 槽 + AppControls）+ 主区；移动（≤767px）
 * 主导航改为页头 ☰ 打开的左抽屉（规格 2026-11-05），没有底部 TabBar。
 *
 * 侧栏可以收成 56px 的图标栏，选择记在这台机器上（navCollapsed）。收起的是
 * **文字**不是导航：六个目的地一个不少，可访问名、等你处理的角标都还在，
 * 设备的在线/全部换到悬浮说明里（见 ConsoleNavItem 的 collapsed）。整条藏掉是
 * 另一回事——那会让「换个目的地」先要想起有个按钮，而这块屏最常见的动作正是换页。
 *
 * 审计无后端，不进主导航。
 *
 * title / right 可选（向后兼容）：不传时 TopBar 左侧空、右侧仍渲染 AppControls。
 * 导航项尾部数据（设备在线/全部 Meta、账号区）都是锦上添花：
 * 取不到就隐藏对应元素，绝不阻塞整体渲染。
 *
 * 外框 + 内容页（规格 2026-10-15「无边框改版」）：侧栏、顶栏、移动底部 TabBar 都
 * 落在外框色（chrome）上，彼此之间、与工作区之间一条线都不画，只靠色阶分开；工作区
 * 是一张内容页（sheet）——桌面宽度下圆角、右与下和外框留 8px 缝（共享包的
 * content-sheet），手机上铺满宽度、不留缝不圆角。页面的根节点因此不再自己涂底色。
 *
 * 页面布局由这里声明，而不是由页面各自摆：不传 `index` 是「整页内容页」，传了是
 * 「索引列 + 内容页」（对话、组织）——索引列由外壳摆在外框上、内容页左侧，children
 * 是右边那张页（见 `index` 的注释）。
 */
export default function AppShell({
  title,
  right,
  flush,
  ownHeader,
  ownStrip,
  immersive,
  index,
  children,
}: {
  title?: string;
  right?: ReactNode;
  /**
   * 页面自己接管整块主区（对话页与会话详情）：不给内边距，也不让主区滚——
   * 由页面自己分带，把 Composer 钉在底上。别的页照旧由主区滚。
   */
  flush?: boolean;
  /**
   * 页面自己画顶栏（移动端对话索引）。窄屏上 52px 一条塞不下「标题 + 页面动作 +
   * 账号 + 语言/主题」，那一带交给页面自己排；壳这里就不能再画一条，否则两条顶栏
   * 叠着。
   */
  ownHeader?: boolean;
  /**
   * 页面自己摆「网络不稳定」细条（`IdentityUnstableStrip`）：手机上壳不再把它压在
   * 52px 那条下沿。给页头高过 52px（下面还有筛选条）的自画页头页用，否则细条会盖在
   * 页头里的东西上。
   */
  ownStrip?: boolean;
  /**
   * 沉浸形态（移动端会话详情与新对话草稿）：顶栏与移动底部 tab 都不画，整屏只剩页面
   * 自己那一层头部（返回列表就回到带壳的页，两者恢复）。壳的两条都不在了，刘海与
   * 底部横条的安全区于是由主区自己让。桌面侧栏不受影响。
   */
  immersive?: boolean;
  /**
   * 页面布局声明：索引列 + 内容页。
   *
   * 不传 = 整页内容页：children 落在一张内容页上（总览、设备、设置、账户……）。
   * 传了 = 索引列 + 内容页（对话的会话列表、组织的索引列）：外壳把 `index` 摆在
   * **外框上**、内容页左侧（有顶栏时在顶栏之下，与内容页同一行），children 是右边
   * 那张内容页里的详情。索引列不必也不该自己涂底色——它脚下就是外框；宽度由
   * 传进来的那一列自己定（固定宽或 ResizableSidebar）。
   *
   * 只在桌面宽度生效。窄屏没有并排的空间：外壳只摆 children（一张铺满的内容页），
   * 这一屏摆索引还是详情由页面自己决定，`index` 不渲染。
   */
  index?: ReactNode;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  const keyboard = useKeyboardViewport();
  const { me, status: identityStatus } = useMe();
  const [drawerOpen, setDrawerOpen] = useState(false);
  const openDrawer = useCallback(() => setDrawerOpen(true), []);
  const [deviceMeta, setDeviceMeta] = useState<DeviceMeta | null>(null);
  // 需要你的对话条数，按理由分开。null = 还没取到 / 取不到，那时角标整个不画——一个
  // 停在旧值上的数字比没有数字更糟：它会让人以为没有新的东西在等自己。
  const [attention, setAttention] = useState<AttentionCounts | null>(null);
  // 待我处理的审阅条数（null = 还没取到 / 取不到，不画角标）。
  const [reviewNeedsMe, setReviewNeedsMe] = useState<number | null>(null);
  // 等授权的应用个数（null = 还没取到 / 取不到，不画角标）。
  const [appAccess, setAppAccess] = useState<number | null>(null);
  // 收起态从本机偏好起手，而不是每次进来都从展开开始：这是每天要重做一遍的选择。
  const [navCollapsed, setNavCollapsed] = useState(readNavCollapsed);
  const toggleNav = useCallback(() => {
    setNavCollapsed((prev) => {
      writeNavCollapsed(!prev);
      return !prev;
    });
  }, []);

  // 设备数与角标走共享名单（`@/lib/rosterFetch`）：每个页面各挂一份外壳，换页即重新
  // 挂载，10 秒内复用刚取回的那一份；信号到来时 use-account-channel 先作废再喊这里。
  useAliveEffect((alive) => {
    deviceRoster
      .get()
      .then((list) => {
        if (!alive()) return;
        setDeviceMeta(deviceMetaOf(list));
      })
      .catch(() => {});
  }, []);

  // 侧栏那个「在线/全部」此前只在挂载时取一次：一台机器上线之后要整页刷新或者切
  // 一次路由才看得到。只订在线态这一类信号——别人发条消息不该让侧栏重取一遍设备。
  //
  // 离线仍要等兜底轮询：server 那边的在线态是到期即离线的 Redis 键，没有下线信号
  // （见 accountChannel 的 AccountChannelDevicePresence）。
  const reloadDeviceMeta = useCallback(() => {
    deviceRoster
      .get()
      .then((list) => {
        setDeviceMeta(deviceMetaOf(list));
      })
      .catch(() => {});
  }, []);
  useAccountChannel([AccountChannelDevicePresence], reloadDeviceMeta);

  // 「需要你」的条数跟着镜像变。它与上面那条各订各的种类：别人发条消息不该让侧栏
  // 重取一遍设备，一台机器上下线也不该让它重数一遍对话。共用的是同一条 websocket
  // （use-account-channel 的注释），多的只是一份订阅者名单。
  const reloadAttention = useCallback(() => {
    attentionRoster
      .get()
      .then(setAttention)
      .catch(() => {});
  }, []);
  useAliveEffect((alive) => {
    // 本地优先（规格 2026-11-25 决策 A1）：冷启动先画本机存的上一份角标，网络那一份
    // 到了再替换；网络先到就不要存储里的。
    let landed = false;
    void attentionRoster.stored().then((counts) => {
      if (!alive() || landed || !counts) return;
      setAttention(counts);
    });
    attentionRoster
      .get()
      .then((counts) => {
        landed = true;
        if (!alive()) return;
        setAttention(counts);
      })
      .catch(() => {});
  }, []);
  useAccountChannel([AccountChannelMirrorChanged], reloadAttention);

  const reloadReviewNeedsMe = useCallback(() => {
    reviewNeedsMeRoster
      .get()
      .then(setReviewNeedsMe)
      .catch(() => {});
  }, []);
  useAliveEffect((alive) => {
    let landed = false;
    void reviewNeedsMeRoster.stored().then((count) => {
      if (!alive() || landed || typeof count !== "number") return;
      setReviewNeedsMe(count);
    });
    reviewNeedsMeRoster
      .get()
      .then((count) => {
        landed = true;
        if (!alive()) return;
        setReviewNeedsMe(count);
      })
      .catch(() => {});
  }, []);
  // 与这份数的作废信号同一组：镜像会话转入等我回答、设备上下线都会改变它。
  useAccountChannel(
    [
      AccountChannelSyncVersion,
      AccountChannelMirrorChanged,
      AccountChannelDevicePresence,
    ],
    reloadReviewNeedsMe,
  );
  // 只在桌面端的会话没有账号信号：审阅页的实时查询看到它进出等我回答时也重数。
  useEffect(
    () => subscribeReviewLiveWaitingChanges(reloadReviewNeedsMe),
    [reloadReviewNeedsMe],
  );

  const reloadAppAccess = useCallback(() => {
    fetchPendingAppAccessCount()
      .then(setAppAccess)
      .catch(() => {});
  }, []);
  useAliveEffect((alive) => {
    fetchPendingAppAccessCount()
      .then((count) => {
        if (alive()) setAppAccess(count);
      })
      .catch(() => {});
  }, []);
  useAccountChannel([AccountChannelDevicePresence], reloadAppAccess);

  /*
    角标上那一个数字，与拆开说明它的那句话。

    角标画的是**和**：它回答「还有几条要我管」，而「挡在那里等我按」与「跑出了新
    东西我还没看」都属于这个问题。分成两颗并排的角标会让 34px 的一行开始排版，也
    会逼用户在扫一眼导航时做加法。

    但两件事不能就这么糊成一个数：拆开的那句话落在 title 与读屏文字上（NavBadge），
    「3」从此说得出自己是 2 + 1 还是 0 + 3。0 的那一半不进这句话——一句「0 条等你
    处理」是纯噪声。

    counts 为 null（还没取到 / 取不到）时两样都是 null，角标整个不画。
  */
  const badge = attention ? attention.needsAttention + attention.unread : null;
  const badgeLabel = attention
    ? [
        attention.needsAttention > 0
          ? t("appShell.nav.chatBadge.needsAttention", {
              count: attention.needsAttention,
            })
          : null,
        attention.unread > 0
          ? t("appShell.nav.chatBadge.unread", { count: attention.unread })
          : null,
      ]
        .filter(Boolean)
        .join(" · ")
    : null;

  // 第 4 项「组织」（规格 2026-08-18「server 端的组织管理面」）：与桌面端同形的
  // 组织索引 + 详情，外壳仍是这份 224px 带文字 SideNav。审计无后端，不进主导航。
  //
  // 第 5 项是设置。设置刻意不进移动 TabBar：窄屏留给高频目的地，设置从 TopBar 的
  // 用户菜单进入（与 /account 同一条可达路径）。移动 TabBar 由这个数组派生（见
  // 下方 mobileTabs）。
  const reviewBadge = reviewNeedsMe && reviewNeedsMe > 0 ? reviewNeedsMe : null;
  const reviewBadgeLabel = reviewBadge
    ? t("appShell.nav.reviewBadge.needsMe", { count: reviewBadge })
    : null;

  const NAV_ITEMS: NavItem[] = [
    {
      to: "/overview",
      labelKey: "nav.stats",
      Icon: LayoutDashboard,
    },
    {
      to: "/chat",
      labelKey: "nav.chat",
      Icon: MessagesSquare,
      badge,
      badgeLabel,
    },
    // 第 3 项「看板」（规格 2026-08-27「看板：项目维度、筛选与呈现重构」）：与桌面端
    // 同一族共享呈现件画的那块板，账号级任务与标签都住在 sync_objects 里。
    { to: "/issues", labelKey: "nav.issues", Icon: KanbanSquare },
    {
      to: "/reviews",
      labelKey: "nav.reviews",
      Icon: GitPullRequestArrow,
      badge: reviewBadge,
      badgeLabel: reviewBadgeLabel,
    },
    {
      to: "/devices",
      labelKey: "nav.devices",
      Icon: Monitor,
      meta: deviceMeta,
    },
    {
      to: "/org",
      labelKey: "nav.org",
      drawerLabelKey: "nav.orgAgents",
      Icon: Building2,
    },
    // 自动化（规格 2026-12-10-automation）：与桌面端同一份共享页，图标与相对次序
    // 也照桌面端（对话 → 看板 → 组织 → 自动化）。
    { to: "/automations", labelKey: "nav.automations", Icon: Zap },
    { to: "/plugins", labelKey: "nav.plugins", Icon: Puzzle },
    {
      to: "/apps",
      labelKey: "nav.apps",
      Icon: LayoutGrid,
      badge: appAccess,
      badgeLabel: appAccess
        ? t("appShell.nav.appAccessBadge", { count: appAccess })
        : null,
    },
    { to: "/settings", labelKey: "nav.settings", Icon: SettingsIcon },
  ];

  /*
    Brand 带只剩标和字（开关钉去了右边框，见下方 navToggle）。收起时只留标并居中：
    56px 减去 p-2 还有 40px，32px 的标放得下。

    标用共享包的 Agentre 裸 mark，跟桌面端顶栏同一份，不套底板：mark 自带品牌蓝，
    再垫一层实心块会在深色侧栏里变成「盒中盒」，而且那块底色会比选中的导航行还亮，
    把注意力从「我在哪一页」上抢走。同目录的 logo-tile.svg 带底板，是给标签页、Dock
    这些本身没有背景的位置用的。
  */
  const brand = (
    <div
      className={cn(
        "flex h-10 items-center gap-2 p-1.5",
        navCollapsed && "justify-center",
      )}
    >
      <img
        src={agentreLogoUrl}
        alt=""
        aria-hidden="true"
        className="size-8 shrink-0 object-contain"
        draggable={false}
      />
      {!navCollapsed && (
        <div className="flex min-w-0 flex-col leading-tight">
          <span className="text-prose font-semibold text-foreground">
            {t("authLayout.brand")}
          </span>
          <span className="text-3xs text-muted-foreground">
            {t("appShell.productSub")}
          </span>
        </div>
      )}
    </div>
  );

  const toggleLabel = t(
    navCollapsed ? "appShell.nav.expand" : "appShell.nav.collapse",
  );

  /*
    收放开关钉在侧栏右边框上，而不是长在 brand 带里。

    此前它在 brand 带里：展开时贴右端，收起时那一带改成上下排，于是 brand 区从
    40px 变成 72px、整列导航跟着下移——收放两次，眼睛要重新找两次开关。它是这条栏
    上唯一一个会改变自身位置的控件，偏偏又是那个「要能马上找回来」的。

    钉在边框上之后，两态同一个 y（相对侧栏定位，不随内边距变），稳态下侧栏一个像素
    都不给它：平时透明，鼠标进这条栏或键盘聚焦到它时才显形。显形时是一颗填充的小
    胶囊（button-fill，相对脚下的面取色），不画边、不投影：它跨在外框与内容页的
    交界上，一圈描边会在两种底色上各断一截。顶栏那个位置不能用——
    `ownHeader` 的页面自己画顶栏（移动端对话索引），把开关放上去等于让「侧栏能不能
    回来」取决于当前在哪一页。

    不配快捷键：这是一块偶尔来一次的 web 控制台，⌘B 在浏览器里另有主人（书签栏），
    在输入框里是加粗，为一条一天按不了两次的收放去抢它不值。
  */
  const navToggle = (
    <button
      type="button"
      aria-label={toggleLabel}
      title={toggleLabel}
      onClick={toggleNav}
      className={cn(
        "absolute top-5 -right-3 z-10 flex size-6 items-center justify-center rounded-full",
        "bg-button-fill text-muted-foreground hover:bg-button-fill-hover",
        "opacity-0 transition-opacity hover:text-foreground",
        "group-hover/nav:opacity-100 focus-visible:opacity-100",
        "outline-none focus-visible:focus-outline",
      )}
    >
      {navCollapsed ? (
        <ChevronRight className="size-3.5" aria-hidden="true" />
      ) : (
        <ChevronLeft className="size-3.5" aria-hidden="true" />
      )}
    </button>
  );

  const navItems = (
    <div className="flex flex-col gap-0.5">
      {NAV_ITEMS.map((item) => (
        <ConsoleNavItem
          key={item.to}
          to={item.to}
          label={t(item.labelKey)}
          Icon={item.Icon}
          meta={item.meta ? `${item.meta.online}/${item.meta.total}` : null}
          badge={item.badge}
          badgeLabel={item.badgeLabel}
          collapsed={navCollapsed}
        />
      ))}
    </div>
  );

  // 账号数据取不到就整块隐藏，不伪造头像/名字。桌面侧栏与移动 TopBar 共用
  // 同一个下拉菜单触发器（UserMenu）：可键盘打开/关闭，菜单项为账号信息
  // （只读）、账号与安全（去 /account）、登出。
  const account = me ? <UserMenu me={me} compact={navCollapsed} /> : null;

  /*
    手机的左抽屉（规格 2026-11-05「外壳与导航」）：账号区 → 主导航（对话、看板、
    Agent 与组织、设备）→ 更多（活跃统计、设置）→ 底部主题与语言。角标与设备在线/
    总数用的就是桌面侧栏那两份数据（attention / deviceMeta），不另取一遍。
  */
  // 抽屉的「对话」角标只数「需要你」，未读不并进去（规格「外壳与导航」）；侧栏的
  // 角标是两者之和，两处各自说清自己数的是什么。
  const needsYou = attention?.needsAttention ?? null;
  const needsYouLabel =
    attention && attention.needsAttention > 0
      ? t("appShell.nav.chatBadge.needsAttention", {
          count: attention.needsAttention,
        })
      : null;
  const drawerItem = (to: string) => {
    const item = NAV_ITEMS.find((i) => i.to === to)!;
    return (
      <ConsoleNavItem
        key={item.to}
        to={item.to}
        label={t(item.drawerLabelKey ?? item.labelKey)}
        Icon={item.Icon}
        meta={item.meta ? `${item.meta.online}/${item.meta.total}` : null}
        badge={to === CHAT_PATH ? needsYou : item.badge}
        badgeLabel={to === CHAT_PATH ? needsYouLabel : item.badgeLabel}
        touch
      />
    );
  };
  const mobileDrawer = isMobile ? (
    <MobileDrawer
      open={drawerOpen}
      onOpenChange={setDrawerOpen}
      title={t("appShell.drawer.title")}
      account={
        me ? <DrawerAccount name={me.display_name} email={me.email} /> : null
      }
    >
      <div className="flex flex-col gap-0.5">{DRAWER_MAIN.map(drawerItem)}</div>
      <DrawerSectionLabel>{t("appShell.drawer.more")}</DrawerSectionLabel>
      <div className="flex flex-col gap-0.5">{DRAWER_MORE.map(drawerItem)}</div>
      <div className="flex-1" />
      <AppControls />
    </MobileDrawer>
  ) : null;

  /*
    没有顶栏的页（ownHeader）在桌面上把语言 / 主题交给侧栏底部：它们属于外框，
    不能落进内容页的角上。手机上没有侧栏，页面自己的那条页头接住它们。
  */
  const navControls = ownHeader ? (
    <AppControls orientation={navCollapsed ? "vertical" : "horizontal"} />
  ) : null;

  /*
    「网络不稳定」细条（IdentityUnstableStrip）落在页头之下。外壳自己画页头时跟在它
    后面；页面自己画页头（ownHeader / 沉浸形态）时，桌面放在内容列最上面，手机上压在
    页面那条 52px 页头（PhonePageHeader，所有手机页同一高度）的下沿——那条页头在页面
    自己的树里，外壳插不进它后面。压着的那一条不接指针，点按照旧落到下面。页头更高的
    页（ownStrip）自己摆。

    「控制台有新版本 · 重新加载」（决策 B1，对比稿 d8 B）跟它同一个位置、排在它下面；
    压着的时候只有这一条接指针——它有按钮，且可关闭。
  */
  const shellHeader = !ownHeader && !immersive;
  const unstable = identityStatus === "unstable";
  const unstableStrip = <IdentityUnstableStrip />;

  /*
    整页不滚：滚动落在 main 里。根若是 min-h-screen，页面高于视口时整份文档往下
    滚——「把输入框钉在底上」就无从谈起（侧栏、顶栏、会话列表会一起被卷走）。所以
    根是 h-dvh + overflow-hidden，非 flush 的页由 main 自己 overflow-y-auto。

    h-dvh（dynamic viewport height）而不是 h-screen：移动浏览器里 100vh 是**最大**
    视口（地址栏收起来时的高度），页面渲染在地址栏还开着的那一帧，底部 TabBar 就
    被浏览器自己的底栏盖住。100dvh 跟着当前可视高度变，TabBar 始终在可视区内。

    fixed inset-x-0 top-0：iOS 主屏幕 App 顶部有一层系统边缘模糊，WebKit 只在顶边命中
    的元素有一个 fixed/sticky、宽度不小于视口九成的祖先时才把它换成实色（全屏的也算）。
    各页页头形态不一（离顶 16px、没有底色、在滚动区里），由根统一担这个容器，页头就不会
    被糊掉。根本来就不随文档滚动，钉成 fixed 不改变布局。

    软键盘（iOS）：弹键盘时可视区被往上推、布局视口不变，这个根会整个跟着上去、页头出屏。
    键盘弹着时高度与 top 改用可视区那一块（useKeyboardViewport），fixed 与全宽都不变，
    上面那条模糊判定照样成立；data-keyboard 让底部安全区留白收掉（键盘盖住了横条）。
  */
  return (
    <MobileDrawerProvider value={{ open: openDrawer }}>
      <div
        data-testid="app-shell"
        data-keyboard={keyboard ? "open" : undefined}
        style={
          keyboard ? { height: keyboard.height, top: keyboard.top } : undefined
        }
        className="group/shell fixed inset-x-0 top-0 flex h-dvh flex-col overflow-hidden bg-chrome md:flex-row"
      >
        {!isMobile && (
          <nav
            aria-label={t("common.appName")}
            className={cn(
              "group/nav relative flex shrink-0 flex-col gap-3 bg-chrome transition-[width]",
              navCollapsed ? "w-[56px] p-2" : "w-[224px] p-3",
            )}
          >
            {brand}
            {navToggle}
            {navItems}
            {/* 账号区与导航之间不画线：这段留白就是分隔。 */}
            <div className="flex-1" />
            {navControls}
            {/* 断线时的出路挨着账号块：那颗痣就在这里，说的是同一件事的两面
              （见 ConnectionStatus 的 ConnectionEscape）。稳态下它整个不渲染。 */}
            <ConnectionEscape variant={navCollapsed ? "icon" : "bar"} />
            {account}
          </nav>
        )}

        <div className="flex min-h-0 min-w-0 flex-1 flex-col">
          {!ownHeader && !immersive && isMobile && (
            /* 手机顶栏就是统一手机页头的基准（PhonePageHeader）：自己画页头的页与它
               同一份尺寸。断线的出路落在右端：窄屏上一样要有；账号、主题与语言都进了
               抽屉，页头不再有。 */
            <PhonePageHeader
              testId="app-topbar"
              leading={<MobileNavButton />}
              title={title || null}
              titleAs="span"
              trailing={
                <>
                  {right}
                  <ConnectionEscape variant="icon" />
                </>
              }
            />
          )}
          {!ownHeader && !immersive && !isMobile && (
            <header
              data-testid="app-topbar"
              /* 高度按内容 52px 算，多出来的 env(safe-area-inset-top) 只是把整条往下
               推开（box-sizing: border-box，pt 与 +inset 的高度同步）。无刘海设备
               env() 为 0，这条与改动前逐像素相同。 */
              className="flex h-[calc(52px_+_env(safe-area-inset-top,0px))] shrink-0 items-center gap-3 bg-chrome px-4 pt-[env(safe-area-inset-top,0px)]"
            >
              {title ? (
                <span className="truncate text-prose font-bold text-foreground">
                  {title}
                </span>
              ) : null}
              <span className="flex-1" />
              {right}
              <AppControls />
            </header>
          )}
          {(shellHeader || !isMobile) && (
            <>
              {unstable && unstableStrip}
              <UpdateAvailableBar />
            </>
          )}
          {/*
          索引列与内容页同在这一行。没有顶栏的页上沿也得离开外框，这 8px 由这一行的
          pt-2 给，索引列与内容页一起让：对话页左列顶行与右栏顶带（同为 56px）因此仍在
          同一条水平线上，只把内容页往下推会让两条带错开 8px。也不去覆写
          content-sheet 自己的 margin，那要赌两条工具类的先后。
        */}
          <div
            className={cn(
              "flex min-h-0 min-w-0 flex-1",
              !isMobile && ownHeader && "pt-2",
            )}
          >
            {!isMobile && index ? (
              <div data-testid="app-index" className="flex min-h-0 shrink-0">
                {index}
              </div>
            ) : null}
            {/*
            内容页。缝与圆角只在桌面宽度：content-sheet 自带右、下 8px 缝和 12px
            圆角（上沿贴顶栏或上面那 8px 缝、左沿贴侧栏或索引列）。手机上铺满：只取
            内容页的底色。

            content-sheet 带 overflow-hidden 裁圆角，所以滚动放在里面的 main。
          */}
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
                  flush
                    ? "overflow-hidden"
                    : // 底边至少让开 home indicator：手机普通页的最后一行原本压在
                      // 那条横条下面。桌面 env() 为 0，md:py-6 照旧。
                      "overflow-y-auto px-4 pt-5 pb-[max(1.25rem,env(safe-area-inset-bottom,0px))] md:px-8 md:py-6",
                  immersive &&
                    "pt-[env(safe-area-inset-top,0px)] pb-[env(safe-area-inset-bottom,0px)] group-data-[keyboard=open]/shell:pb-0",
                )}
              >
                {children}
              </main>
            </div>
          </div>
        </div>
        {!shellHeader && isMobile && (
          <div className="pointer-events-none absolute inset-x-0 top-[calc(52px_+_env(safe-area-inset-top,0px))] z-20 flex flex-col">
            {unstable && !ownStrip && unstableStrip}
            <UpdateAvailableBar className="pointer-events-auto" />
          </div>
        )}
      </div>
      {mobileDrawer}
    </MobileDrawerProvider>
  );
}

/**
 * 侧栏「设备 在线/全部」与总览同一口径：只数能跑会话的机器。agrctl 的 cli 设备是调用方，
 * 没有在线态，算进去就成了一台永远离线的设备。
 */
function deviceMetaOf(list: { kind: string; online: boolean }[]): {
  online: number;
  total: number;
} {
  const machines = list.filter(runsSessions);
  return {
    online: machines.filter((d) => d.online).length,
    total: machines.length,
  };
}

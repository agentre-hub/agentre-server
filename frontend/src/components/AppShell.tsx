import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useLocation, useNavigationType } from "react-router-dom";
import { ChevronLeft, ChevronRight, WifiOff } from "lucide-react";

import AppControls from "@/components/AppControls";
import { ConnectionEscape } from "@/components/ConnectionStatus";
import { ConsoleNavItem, PhoneMenu } from "@/components/console";
import { PhonePageHeader } from "@/components/PhonePageHeader";
import {
  DESTINATIONS,
  HOME_ENTRY,
  HOME_PATH,
  hasPhoneMenu,
  isRefreshablePath,
  normalizePath,
  type NavEntry,
} from "@/components/console/navDestinations";
import { usePhonePlaceMemory } from "@/components/console/phoneNav";
import { scrollToTop, useKeptScroll } from "@/components/console/phoneScroll";
import { PullToRefresh } from "@/components/console/PullToRefresh";
import { useIsMobile } from "@/components/use-is-mobile";
import { useKeyboardViewport } from "@/components/use-keyboard-viewport";
import UpdateAvailableBar from "@/components/UpdateAvailableBar";
import { UserMenu } from "@/components/UserMenu";
import { useMe } from "@/hooks/use-me";
import { NavCountsProvider, useNavCounts } from "@/hooks/use-nav-counts";
import { pullRefresh } from "@/lib/pullRefresh";
import { readNavCollapsed, writeNavCollapsed } from "@/lib/navCollapsed";
import { agentreLogoUrl, cn } from "@agentre-hub/agentre-ui";

/**
 * 身份核对失败、用着本地身份时的「网络不稳定」细条：
 * 不换页、不挡操作，只说一句屏上是刚才的内容、正在重试。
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

/** 内容页由里面的页面自己画时（`data-own-sheet`）收回壳那张纸的底色、圆角、投影与缝。 */
const OWN_SHEET =
  "has-[[data-own-sheet]]:m-0 has-[[data-own-sheet]]:overflow-visible has-[[data-own-sheet]]:rounded-none has-[[data-own-sheet]]:bg-transparent has-[[data-own-sheet]]:shadow-none";

/**
 * 账号级控制台的外壳：桌面 224px SideNav（R969Y：Brand / 导航项 / 账号区）+ 52px
 * TopBar（title 槽 + right 槽 + AppControls）+ 主区；移动（≤767px）主导航是底部的
 * 悬浮菜单（PhoneMenu）。
 *
 * 侧栏可以收成 56px 的图标栏，选择记在这台机器上（navCollapsed）。收起的是
 * **文字**不是导航：目的地一个不少，可访问名、等你处理的角标都还在，
 * 设备的在线/全部换到悬浮说明里（见 ConsoleNavItem 的 collapsed）。整条藏掉是
 * 另一回事——那会让「换个目的地」先要想起有个按钮，而这块屏最常见的动作正是换页。
 *
 * 审计无后端，不进主导航。
 *
 * title / right 可选：不传时 TopBar 左侧空、右侧仍渲染 AppControls。
 * 导航项尾部数据（设备在线/全部 Meta、账号区）都是锦上添花：
 * 取不到就隐藏对应元素，绝不阻塞整体渲染。
 *
 * 外框 + 内容页：侧栏与顶栏都
 * 落在外框色（chrome）上，彼此之间、与工作区之间一条线都不画，只靠色阶分开；工作区
 * 是一张内容页（sheet）——桌面宽度下圆角、右与下和外框留 8px 缝（共享包的
 * content-sheet），手机上铺满宽度、不留缝不圆角。页面的根节点因此不自己涂底色。
 *
 * 页面布局由这里声明，而不是由页面各自摆：不传 `index` 是「整页内容页」，传了是
 * 「索引列 + 内容页」（对话、组织）——索引列由外壳摆在外框上、内容页左侧，children
 * 是右边那张页（见 `index` 的注释）。
 */
export default function AppShell({
  title,
  parent,
  right,
  flush,
  ownHeader,
  ownStrip,
  immersive,
  phoneMenu = true,
  phoneHeader = true,
  index,
  children,
}: {
  title?: string;
  /** 这一页在哪一页下面：桌面顶栏写成「上一层 › 标题」，上一层可点。手机页头有返回，不写。 */
  parent?: Pick<NavEntry, "to" | "labelKey">;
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
   * 沉浸形态（移动端会话详情与新对话草稿）：顶栏与底部菜单都不画，整屏只剩页面
   * 自己那一层头部（返回列表就回到带壳的页，两者恢复）。壳的两条都不在了，刘海与
   * 底部横条的安全区于是由主区自己让。桌面侧栏不受影响。
   */
  immersive?: boolean;
  /**
   * 手机底部菜单只在各页的顶层出现（按地址认）。同一个地址下又往里走了一步的页（设置的
   * 某一节、插件市场、添加设备……）传 false。
   */
  phoneMenu?: boolean;
  /**
   * 手机上不要页头条（首页：第一行就是「要做什么？」）。安全区、「网络不稳定」与新版本
   * 那两条仍由壳摆；断线的出路由页面自己摆。桌面顶栏不受影响。
   */
  phoneHeader?: boolean;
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
  const { pathname, search } = useLocation();
  const counts = useNavCounts();
  const mainRef = useRef<HTMLElement>(null);
  // 手机上文档自己从来不滚（根钉在视口上），越界滚动就不该由它接：iOS 会让整页回弹，
  // 回弹期间里面的滚动区都滑不动；Android 的 Chrome 会当成下拉重载。
  useEffect(() => {
    if (!isMobile) return;
    const { style } = document.documentElement;
    style.overscrollBehaviorY = "none";
    return () => {
      style.overscrollBehaviorY = "";
    };
  }, [isMobile]);
  const showsPhoneMenu =
    isMobile && !immersive && phoneMenu && hasPhoneMenu(pathname);
  usePhonePlaceMemory(showsPhoneMenu);
  // 桌面宽度只有首页记着位置，且只在返回时恢复；重新点进来从头看。
  const returned = useNavigationType() === "POP";
  const keepsScroll =
    showsPhoneMenu || (!isMobile && normalizePath(pathname) === HOME_PATH);
  useKeptScroll(
    mainRef,
    keepsScroll ? normalizePath(pathname) + search : null,
    showsPhoneMenu || returned,
  );
  // 收起态从本机偏好起手，而不是每次进来都从展开开始：这是每天要重做一遍的选择。
  const [navCollapsed, setNavCollapsed] = useState(readNavCollapsed);
  const toggleNav = useCallback(() => {
    setNavCollapsed((prev) => {
      writeNavCollapsed(!prev);
      return !prev;
    });
  }, []);

  // 「N 件事等你」只挂在首页上，正在首页时不画。
  const navItem = ({ key, to, labelKey, Icon }: NavEntry) => {
    const badge =
      key === "home" && normalizePath(pathname) !== HOME_PATH
        ? { count: counts.home, labelKey: "appShell.nav.homeBadge" }
        : key === "apps"
          ? { count: counts.apps, labelKey: "appShell.nav.appAccessBadge" }
          : null;
    return (
      <ConsoleNavItem
        key={key}
        to={to}
        label={t(labelKey)}
        Icon={Icon}
        meta={
          key === "devices" && counts.devices
            ? `${counts.devices.online}/${counts.devices.total}`
            : null
        }
        badge={badge?.count}
        badgeLabel={
          badge?.count ? t(badge.labelKey, { count: badge.count }) : null
        }
        collapsed={navCollapsed}
      />
    );
  };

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

    在 brand 带里的话：展开时贴右端，收起时那一带要改成上下排，brand 区从
    40px 变成 72px、整列导航跟着下移——收放两次，眼睛要重新找两次开关，而它偏偏是
    那个「要能马上找回来」的控件。

    钉在边框上，两态同一个 y（相对侧栏定位，不随内边距变），稳态下侧栏一个像素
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
      {navItem(HOME_ENTRY)}
      {DESTINATIONS.map(navItem)}
    </div>
  );

  // 账号数据取不到就整块隐藏，不伪造头像/名字。桌面侧栏底部是
  // 下拉菜单触发器（UserMenu）：可键盘打开/关闭，菜单项为账号信息
  // （只读）、账号与安全（去 /account）、登出。
  const account = me ? <UserMenu me={me} compact={navCollapsed} /> : null;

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

    「控制台有新版本 · 重新加载」跟它同一个位置、排在它下面；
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
    视口（地址栏收起来时的高度），页面渲染在地址栏还开着的那一帧，底部菜单就
    被浏览器自己的底栏盖住。100dvh 跟着当前可视高度变，它始终在可视区内。

    fixed inset-x-0 top-0：iOS 主屏幕 App 顶部有一层系统边缘模糊，WebKit 只在顶边命中
    的元素有一个 fixed/sticky、宽度不小于视口九成的祖先时才把它换成实色（全屏的也算）。
    各页页头形态不一（离顶 16px、没有底色、在滚动区里），由根统一担这个容器，页头就不会
    被糊掉。根本来就不随文档滚动，钉成 fixed 不改变布局。

    软键盘（iOS）：弹键盘时可视区被往上推、布局视口不变，这个根会整个跟着上去、页头出屏。
    键盘弹着时高度与 top 改用可视区那一块（useKeyboardViewport），fixed 与全宽都不变，
    上面那条模糊判定照样成立；data-keyboard 让底部安全区留白收掉（键盘盖住了横条）。
    iOS 键盘上方浮着的系统工具条由内容页的底边让开（keyboard.covered）：根不缩，半透明的
    工具条底下才是同一张纸。
  */
  return (
    <NavCountsProvider value={counts}>
      <div
        data-testid="app-shell"
        data-keyboard={keyboard ? "open" : undefined}
        style={
          keyboard ? { height: keyboard.height, top: keyboard.top } : undefined
        }
        className={cn(
          "group/shell fixed inset-x-0 top-0 flex h-dvh flex-col overflow-hidden bg-chrome md:flex-row",
          // 底部菜单占掉的高度，各处滚动区与贴底的条都引这一个数。
          showsPhoneMenu &&
            "[--phone-menu-clearance:calc(6rem_+_env(safe-area-inset-bottom,0px))]",
        )}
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
          {!ownHeader && !immersive && isMobile && !phoneHeader && (
            <div
              aria-hidden="true"
              className="h-[env(safe-area-inset-top,0px)] shrink-0 bg-sheet"
            />
          )}
          {!ownHeader && !immersive && isMobile && phoneHeader && (
            /* 手机顶栏就是统一手机页头的基准（PhonePageHeader）：自己画页头的页与它
               同一份尺寸。断线的出路落在右端：窄屏上一样要有；账号、主题与语言在
               「更多」里，页头没有。 */
            <PhonePageHeader
              testId="app-topbar"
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
              {parent ? (
                <span className="-mr-1.5 flex shrink-0 items-center gap-1.5 text-prose text-muted-foreground">
                  <Link
                    to={parent.to}
                    className="rounded outline-none hover:text-foreground focus-visible:focus-outline"
                  >
                    {t(parent.labelKey)}
                  </Link>
                  <ChevronRight className="size-3.5" aria-hidden="true" />
                </span>
              ) : null}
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

            页里的内容带 data-own-sheet（开着的会话）时壳不画这张纸：对话与它旁边的工具窗
            各是一张，由那一页自己画，壳只让出外框。
          */}
            <div
              data-testid="app-sheet"
              style={
                keyboard?.covered
                  ? { paddingBottom: keyboard.covered }
                  : undefined
              }
              className={cn(
                "flex min-h-0 min-w-0 flex-1 flex-col",
                isMobile ? "bg-sheet" : cn("content-sheet", OWN_SHEET),
              )}
            >
              <main
                ref={mainRef}
                className={cn(
                  "min-h-0 min-w-0 flex-1",
                  flush
                    ? cn(
                        "overflow-hidden",
                        !isMobile && "has-[[data-own-sheet]]:overflow-visible",
                      )
                    : // 底边至少让开 home indicator，否则手机普通页的最后一行压在
                      // 那条横条下面。桌面 env() 为 0，md:py-6 照旧。
                      cn(
                        "overflow-y-auto px-4 pt-5 md:px-8 md:py-6",
                        showsPhoneMenu
                          ? "pb-(--phone-menu-clearance)"
                          : "pb-[max(1.25rem,env(safe-area-inset-bottom,0px))]",
                      ),
                  // 页面自己分带时滚动区在它的树里（有几页在共享包里）：让位给到每个
                  // 纵向滚动区，内容才滚得到底部菜单上方。
                  showsPhoneMenu &&
                    "[&_.overflow-y-auto]:pb-(--phone-menu-clearance)",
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
        {showsPhoneMenu && isRefreshablePath(pathname) ? (
          <PullToRefresh targetRef={mainRef} onRefresh={pullRefresh} />
        ) : null}
        {showsPhoneMenu && !keyboard ? (
          <PhoneMenu
            counts={counts}
            onScrollTop={() => scrollToTop(mainRef.current)}
          />
        ) : null}
      </div>
    </NavCountsProvider>
  );
}

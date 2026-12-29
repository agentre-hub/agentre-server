import {
  KeepAliveProvider,
  TouchProvider,
  useAutoHideScrollbars,
  useTheme,
} from "@agentre-hub/agentre-ui";
import { useEffect } from "react";
import {
  BrowserRouter,
  Routes,
  Route,
  Navigate,
  useLocation,
  useParams,
} from "react-router-dom";
import { Toaster } from "sonner";
import Login from "./pages/Login";
import Account from "./pages/Account";
import Device from "./pages/Device";
import DeviceSuccess from "./pages/DeviceSuccess";
import DeviceDenied from "./pages/DeviceDenied";
import DeviceExpired from "./pages/DeviceExpired";
import Devices from "./pages/Devices";
import EditMenu from "./pages/EditMenu";
import Home from "./pages/Home";
import More from "./pages/More";
import Overview from "./pages/Overview";
import Issues from "./pages/Issues";
import Automations from "./pages/Automations";
import Org from "./pages/Org";
import Plugins from "./pages/Plugins";
import Apps from "./pages/Apps";
import WebAppViewer from "./pages/WebAppViewer";
import Settings from "./pages/Settings";
import PluginOAuthCallback from "./pages/PluginOAuthCallback";
import NotFound from "./pages/NotFound";
import ComingSoon from "./pages/ComingSoon";
import { HOME_PATH, STATS_PATH } from "./components/console/navDestinations";
import { useIsMobile } from "./components/use-is-mobile";
import RequireAuth from "./components/RequireAuth";
import { lazyPage, warmPages } from "./lib/lazyPage";
import { statsViewOf } from "./lib/statsViews";

// 对话页背后是整套转录渲染，切出入口 chunk（见 lazyPage）。导出是给
// app-routes 的接线用例认预热这条线用的，路由本身只用它当 element。
export const ChatPage = lazyPage(() => import("./pages/Chat"));

/** 管理后台整棵子树切成分包：普通用户从不下它（规格「管理员与入口」）。 */
export const AdminPage = lazyPage(() => import("./pages/admin/AdminApp"));

/** 审阅页含 diff 渲染器，同样切成分包避免拖大首屏。 */
export const ReviewsPage = lazyPage(() => import("./pages/Reviews"));

/**
 * 设备下钻的会话列表页并入统一索引（规格 2026-08-17 决策 1）：它与索引渲染的是
 * 同一批会话，差别只是范围，而范围正是「轴」能表达的东西。因此这条旧地址重定向到
 * 机器轴——那台机器就是索引里的一组，落地的形态仍是它上报的全量会话加行尾「保存」。
 *
 * **范围随地址一起过去**：`:deviceId` 落成 `?machine=<设备标识>`，索引因此只列那
 * 一台。入口那句话是「查看这台机器的对话」，丢掉这一段就名不副实——落地看到的是
 * 账号下每一台在线机器。机器轴本身（不带 `?machine=`）仍是每台各一组，两者是
 * 「这一台」与「全部」的关系，不是两套东西。
 */
function DeviceSessionsRedirect() {
  const { deviceId } = useParams<{ deviceId: string }>();
  const params = new URLSearchParams({ axis: "machine" });
  if (deviceId) params.set("machine", deviceId);
  return <Navigate to={`/chat?${params.toString()}`} replace />;
}

/**
 * `/overview` 是旧首页的地址，后来成了统计页：旧标签页、收藏与重新登录都会带着它进来，
 * 一律去首页（规格 2026-12-29）。只有指名某个视图的旧链接去完整统计。index.html 的启动壳
 * 按同一条规则选形状。
 */
function LegacyOverviewRedirect() {
  const { search } = useLocation();
  const view = statsViewOf(new URLSearchParams(search).get("view"));
  return (
    <Navigate
      to={view === "sessions" ? HOME_PATH : `${STATS_PATH}?view=${view}`}
      replace
    />
  );
}

export default function App() {
  const { effectiveTheme } = useTheme();
  const isMobile = useIsMobile();

  // 滚动条的另一半：base.css 把滑块颜色绑到 --sb-thumb 并默认透明，这里在滚动时
  // 改值、停手 900ms 后清掉。只 import 样式不调它，滚动条恒为透明（滚动仍可用）。
  useAutoHideScrollbars();

  // 切出去的对话页趁空闲先取回来：不预热的话，第一次从别的页切到 /chat 要等
  // ~308 KB（gzip）下完才有第一帧，而那一帧空的是整个视口（见 warmPages）。
  useEffect(() => warmPages([ChatPage]), []);

  return (
    // 触屏档（菜单行 44px、按钮按下加深、对话框关闭回焦点）只在手机形态打开，
    // 桌面宽度保持包的默认形态。
    <TouchProvider touch={isMobile}>
      <BrowserRouter>
        {/*
          右侧栏的常驻层（应用面板、网页预览的内嵌页）放在路由之上：换会话、去看板再回来都
          不重新加载。换会话时详情会先回到空白再挂新的一条，放低了就跟着没了。
        */}
        <KeepAliveProvider>
          <Routes>
            {/* 入口落点是首页，手机与桌面相同；PWA 的 start_url 也是 `/`。 */}
            <Route path="/" element={<Navigate to={HOME_PATH} replace />} />
            <Route path="/login" element={<Login />} />
            <Route
              path="/device"
              element={
                <RequireAuth>
                  <Device />
                </RequireAuth>
              }
            />
            <Route
              // 设备号是**可选段**（与 /org 同一条做法）：手机上点一行逐层进入独立详情页
              // （规格 2026-11-05 决策 15），列表与详情是同一个 Devices 实例，返回列表时
              // 不重拉、不闪 loading。桌面宽度仍是原地展开，带设备号的地址回落到列表。
              path="/devices/:deviceId?"
              element={
                <RequireAuth>
                  <Devices />
                </RequireAuth>
              }
            />
            <Route
              path="/devices/:deviceId/sessions"
              element={
                <RequireAuth>
                  <DeviceSessionsRedirect />
                </RequireAuth>
              }
            />
            <Route
              path="/home"
              element={
                <RequireAuth>
                  <Home />
                </RequireAuth>
              }
            />
            <Route path="/overview" element={<LegacyOverviewRedirect />} />
            {/* 手机底部菜单的「更多」与「编辑菜单」；桌面宽度没有这两页，回首页。 */}
            <Route
              path="/more"
              element={
                <RequireAuth>
                  <More />
                </RequireAuth>
              }
            />
            <Route
              path="/more/menu"
              element={
                <RequireAuth>
                  <EditMenu />
                </RequireAuth>
              }
            />
            <Route
              path={STATS_PATH}
              element={
                <RequireAuth>
                  <Overview />
                </RequireAuth>
              }
            />
            <Route
              // 会话只经这一个地址寻址（规格 2026-09-17-chat-session-url）：可选的
              // 会话号决定右栏（移动端是整屏）开着哪一条，同一个 Chat 实例接着用。
              path="/chat/:conversationId?"
              element={
                <RequireAuth>
                  <ChatPage />
                </RequireAuth>
              }
            />
            <Route
              path="/issues"
              element={
                <RequireAuth>
                  <Issues />
                </RequireAuth>
              }
            />
            <Route
              path="/reviews/:id?"
              element={
                <RequireAuth>
                  <ReviewsPage />
                </RequireAuth>
              }
            />
            <Route
              // 自动化（规格 2026-12-10-automation）：与桌面端同一个共享页，网页端只接
              // 数据与平台操作。窄屏的列表 → 详情在这一页内部，地址只有这一条。
              path="/automations"
              element={
                <RequireAuth>
                  <Automations />
                </RequireAuth>
              }
            />
            <Route
              // 选中哪一行写在地址里：移动端下钻靠它让手机的返回键有用，深链接也因此
              // 白拿（与会话地址 /chat/:conversationId 同一条做法）。
              // 两段是**可选段**而不是另开一条 Route —— 分成两条的话，在「没选中」与
              // 「选中了」之间导航会换掉 element，整个页面卸载重挂：useOrgData 重拉一遍，
              // 并且闪一下 loading。一条路由则只是 params 变了。
              path="/org/:kind?/:syncId?"
              element={
                <RequireAuth>
                  <Org />
                </RequireAuth>
              }
            />
            <Route
              // 可选段让列表、市场与指定插件详情共用同一个 Plugins 实例，深链与返回都不卸载重拉。
              path="/plugins/:pluginSyncId?"
              element={
                <RequireAuth>
                  <Plugins />
                </RequireAuth>
              }
            />
            <Route
              // 网页应用的独立隔离查看器（新标签页打开）。
              path="/apps/web/:appId"
              element={
                <RequireAuth>
                  <WebAppViewer />
                </RequireAuth>
              }
            />
            <Route
              // 可选段让应用列表与指定应用详情共用同一个 Apps 实例，深链与返回都不卸载重拉。
              path="/apps/:appId?"
              element={
                <RequireAuth>
                  <Apps />
                </RequireAuth>
              }
            />
            {/* /account 只从左下角用户菜单进（规格「用户菜单与 /account」）：受
            RequireAuth 保护，但刻意不进 AppShell 的四项主导航。 */}
            <Route
              path="/account"
              element={
                <RequireAuth>
                  <Account />
                </RequireAuth>
              }
            />
            <Route
              path="/settings"
              element={
                <RequireAuth>
                  <Settings />
                </RequireAuth>
              }
            />
            {/* 管理员入口在左下角用户菜单；非管理员直接进来由 AdminApp 画 403。 */}
            <Route
              path="/admin/*"
              element={
                <RequireAuth>
                  <AdminPage />
                </RequireAuth>
              }
            />
            <Route path="/device/success" element={<DeviceSuccess />} />
            <Route path="/device/denied" element={<DeviceDenied />} />
            <Route path="/device/expired" element={<DeviceExpired />} />
            {/* 不经 RequireAuth：必须首帧挂载立刻抹掉地址栏里的 code/state，防止重定向到 /login?next=... 泄漏授权码。 */}
            <Route
              path="/oauth/plugin/callback"
              element={<PluginOAuthCallback />}
            />
            <Route path="/terms" element={<ComingSoon page="terms" />} />
            <Route path="/privacy" element={<ComingSoon page="privacy" />} />
            <Route path="/status" element={<ComingSoon page="status" />} />
            <Route path="*" element={<NotFound />} />
          </Routes>
        </KeepAliveProvider>
        {/*
        手机上 toast 落在顶部：贴底时它正好盖住输入框与发送 / 停止键，一挂 5–7 秒。
        `mobileOffset` 让开状态栏那条安全区（sonner 在窄视口下把 top-* 拍成贴顶全宽）。
        桌面照旧右下角。
      */}
        <Toaster
          position={isMobile ? "top-center" : "bottom-right"}
          richColors
          theme={effectiveTheme}
          mobileOffset={{
            top: "calc(8px + env(safe-area-inset-top, 0px))",
          }}
          // sonner 自带的动作键只有 24px 高；手机上「重试」这类出口补到 44px 点按区
          // （规格 F 节）。sonner 的选择器更具体，所以带 !。桌面不变。
          toastOptions={
            isMobile
              ? { classNames: { actionButton: "min-h-11! px-4! text-sm!" } }
              : undefined
          }
        />
      </BrowserRouter>
    </TouchProvider>
  );
}

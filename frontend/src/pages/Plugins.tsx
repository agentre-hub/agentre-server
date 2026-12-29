/**
 * 控制台插件页（含市场）：承载共享 `PluginsView` / `MarketView`。
 *
 * - 路由 `/plugins` 与 `/plugins/:pluginSyncId` 共用同一个页面实例，避免切换插件或市场时卸载重拉；
 * - 深链指向不存在或已卸载的插件时回落到列表态并展示明确提示；
 * - 订阅账号实时通道（`sync_version` / `device_presence`）与 OAuth 回调页广播频道，
 *   完成登录或他端变更后自动刷新设备状态与定义。
 */
import * as React from "react";
import {
  useLocation,
  useNavigate,
  useParams,
  useSearchParams,
} from "react-router-dom";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  Button,
  PluginsView,
  type PluginsPort,
  type PluginsSelection,
} from "@agentre-hub/agentre-ui";

import AppShell from "@/components/AppShell";
import { useMobileBack } from "@/components/console";
import { PhoneHeaderSlot } from "@/components/PhoneHeaderSlot";
import { useIsMobile } from "@/components/use-is-mobile";
import { useAccountChannel } from "@/hooks/use-account-channel";
import { useBackDismiss } from "@/hooks/use-back-dismiss";
import i18n from "@/i18n";
import {
  AccountChannelDevicePresence,
  AccountChannelSyncVersion,
} from "@/lib/accountChannel";
import { appDetailPath } from "@/lib/appRoutes";
import { createConsoleAppsPort } from "@/lib/appsPort";
import { pluginSettingsPath } from "@/lib/pluginRoutes";
import { createConsolePluginsPort } from "@/lib/pluginsPort";
import { isPreviewStalePortError } from "@/lib/pluginsPortServerInstall";
import {
  PLUGIN_OAUTH_CHANNEL_NAME,
  type PluginOAuthCompletionStatus,
} from "@/pages/pluginOAuthPending";

const MARKET_VIEW_PARAM = "view";
const MARKET_VIEW_VALUE = "market";
const MARKET_KIND_PARAM = "kind";

interface OAuthCompletedMessage {
  type: "completed";
  state: string;
  status: PluginOAuthCompletionStatus;
}

function isOAuthCompletedMessage(
  value: unknown,
): value is OAuthCompletedMessage {
  if (typeof value !== "object" || value === null) return false;
  const obj = value as Record<string, unknown>;
  return (
    obj.type === "completed" &&
    typeof obj.state === "string" &&
    (obj.status === "success" ||
      obj.status === "cancelled" ||
      obj.status === "expired" ||
      obj.status === "offline" ||
      obj.status === "failed")
  );
}

export default function Plugins() {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  const location = useLocation();
  const navigate = useNavigate();
  const back = useMobileBack();
  const { pluginSyncId } = useParams<{ pluginSyncId?: string }>();
  const [searchParams] = useSearchParams();
  const [refreshKey, setRefreshKey] = React.useState(0);
  const [dismissedLocationKey, setDismissedLocationKey] = React.useState<
    string | null
  >(null);
  const [knownPluginIds, setKnownPluginIds] =
    React.useState<ReadonlySet<string> | null>(null);

  const notFoundFromRoute =
    typeof location.state === "object" &&
    location.state !== null &&
    "pluginNotFound" in location.state &&
    Boolean((location.state as { pluginNotFound?: unknown }).pluginNotFound);
  const notFoundNotice =
    notFoundFromRoute && dismissedLocationKey !== location.key;

  const requestedSyncId = pluginSyncId?.trim() || null;

  const isMarketSelected =
    !requestedSyncId &&
    searchParams.get(MARKET_VIEW_PARAM) === MARKET_VIEW_VALUE;

  const selected: PluginsSelection = requestedSyncId
    ? requestedSyncId
    : isMarketSelected
      ? "market"
      : null;

  // 市场里开着的条目详情。由这里拿着，手机的系统返回才能先回到市场列表；离开市场就忘掉。
  const [marketItemId, setMarketItemId] = React.useState<string | null>(null);
  if (!isMarketSelected && marketItemId !== null) setMarketItemId(null);
  useBackDismiss(marketItemId !== null, () => setMarketItemId(null));
  // 从条目详情去别的页时换掉它那条历史记号，否则返回会先落在一条空的市场上。
  const replaceMarker = isMobile && marketItemId !== null;

  const appsPort = React.useMemo(() => createConsoleAppsPort(), []);
  React.useEffect(() => () => appsPort.dispose(), [appsPort]);

  const basePort = React.useMemo(
    () =>
      createConsolePluginsPort({
        apps: appsPort,
        getOfficialSourceName: () => i18n.t("plugins.officialSourceName"),
        onOpenApp: (id) => navigate(appDetailPath(id)),
      }),
    [appsPort, navigate],
  );

  // 合并高频后台刷新（如设备在线态抖动）：同时最多 1 个在途 + 1 个排队。
  const refreshInFlightRef = React.useRef(false);
  const refreshQueuedRef = React.useRef(false);
  const unmountedRef = React.useRef(false);

  React.useEffect(() => {
    unmountedRef.current = false;
    return () => {
      unmountedRef.current = true;
      basePort.dispose();
    };
  }, [basePort]);

  const triggerRefresh = React.useCallback(() => {
    if (unmountedRef.current) return;
    if (refreshInFlightRef.current) {
      refreshQueuedRef.current = true;
      return;
    }
    refreshInFlightRef.current = true;
    setRefreshKey((k) => k + 1);
  }, []);

  // 同步记录当前已知插件 syncId 集合（含刚新建或刚从市场安装的条目），供深链失效判定使用。
  const port = React.useMemo<PluginsPort>(
    () => ({
      ...basePort,
      async listPlugins() {
        refreshInFlightRef.current = true;
        try {
          const list = await basePort.listPlugins();
          if (!unmountedRef.current) {
            setKnownPluginIds(new Set(list.map((item) => item.syncId)));
          }
          return list;
        } finally {
          if (!unmountedRef.current && refreshQueuedRef.current) {
            refreshQueuedRef.current = false;
            setRefreshKey((k) => k + 1);
          } else {
            refreshInFlightRef.current = false;
          }
        }
      },
      async addPlugin(input) {
        const created = await basePort.addPlugin(input);
        if (!unmountedRef.current) {
          setKnownPluginIds((prev) => {
            const next = new Set(prev ?? []);
            next.add(created.syncId);
            return next;
          });
        }
        return created;
      },
      async installFromMarket(input) {
        try {
          const res = await basePort.installFromMarket(input);
          if (res.syncId && !unmountedRef.current) {
            const createdId = res.syncId;
            setKnownPluginIds((prev) => {
              const next = new Set(prev ?? []);
              next.add(createdId);
              return next;
            });
          }
          return res;
        } catch (err) {
          if (isPreviewStalePortError(err)) {
            triggerRefresh();
          }
          throw err;
        }
      },
      async updatePlugin(syncId) {
        try {
          const updated = await basePort.updatePlugin(syncId);
          triggerRefresh();
          return updated;
        } catch (err) {
          if (isPreviewStalePortError(err)) {
            triggerRefresh();
          }
          throw err;
        }
      },
    }),
    [basePort, triggerRefresh],
  );

  React.useEffect(() => {
    if (
      requestedSyncId &&
      knownPluginIds !== null &&
      !knownPluginIds.has(requestedSyncId)
    ) {
      navigate("/plugins", { replace: true, state: { pluginNotFound: true } });
    }
  }, [requestedSyncId, knownPluginIds, navigate]);

  const handleSelect = React.useCallback(
    (next: PluginsSelection) => {
      if (next === "market") {
        navigate(`/plugins?${MARKET_VIEW_PARAM}=${MARKET_VIEW_VALUE}`);
        return;
      }
      if (next) {
        navigate(pluginSettingsPath(next), { replace: replaceMarker });
        return;
      }
      // 手机上的返回与系统返回同一条路：退一格，不再压一条列表。
      if (isMobile) back("/plugins");
      else navigate("/plugins");
    },
    [back, isMobile, navigate, replaceMarker],
  );

  // 网页应用随账号同步：失效要排在重读前面，市场才认得出刚装好的那一个。
  const triggerSyncRefresh = React.useCallback(() => {
    appsPort.invalidateWebApps();
    triggerRefresh();
  }, [appsPort, triggerRefresh]);
  useAccountChannel([AccountChannelSyncVersion], triggerSyncRefresh);
  useAccountChannel([AccountChannelDevicePresence], triggerRefresh);

  React.useEffect(() => {
    if (typeof BroadcastChannel === "undefined") return;
    const ch = new BroadcastChannel(PLUGIN_OAUTH_CHANNEL_NAME);
    const onMessage = (event: MessageEvent) => {
      if (!isOAuthCompletedMessage(event.data)) return;
      basePort.applyOAuthCompletion(event.data.state);
      triggerRefresh();
      switch (event.data.status) {
        case "success":
          toast.success(i18n.t("plugins.oauth.success"));
          break;
        case "cancelled":
          toast.info(i18n.t("plugins.oauth.cancelled"));
          break;
        case "expired":
          toast.error(i18n.t("plugins.oauth.expired"));
          break;
        case "offline":
          toast.error(i18n.t("plugins.oauth.offline"));
          break;
        case "failed":
          toast.error(i18n.t("plugins.oauth.failed"));
          break;
      }
    };
    ch.addEventListener("message", onMessage);
    return () => {
      ch.removeEventListener("message", onMessage);
      ch.close();
    };
  }, [basePort, triggerRefresh]);

  const notice = notFoundNotice ? (
    <div
      role="alert"
      className="flex shrink-0 items-center justify-between gap-3 bg-status-waiting-bg px-4 py-2 text-xs text-status-waiting-text"
    >
      <span>{t("plugins.notFoundBanner")}</span>
      <Button
        type="button"
        size="sm"
        variant="ghost"
        className="h-7 shrink-0 text-xs"
        onClick={() => setDismissedLocationKey(location.key)}
      >
        {t("plugins.dismissNotice")}
      </Button>
    </div>
  ) : null;

  return (
    <AppShell
      title={t("nav.plugins")}
      flush
      // 窄屏的页头由共享视图交代内容（名字、返回、操作），经 PhoneHeaderSlot 画。
      ownHeader={isMobile}
      ownStrip={isMobile}
      phoneMenu={selected === null}
    >
      <div className="flex h-full min-h-0 min-w-0 flex-1 flex-col">
        {isMobile ? null : notice}
        <PhoneHeaderSlot testId="plugins-mobile-header" below={notice}>
          <PluginsView
            port={port}
            selected={selected}
            onSelect={handleSelect}
            initialMarketKind={
              searchParams.get(MARKET_KIND_PARAM) === "app" ? "app" : undefined
            }
            selectedMarketItemId={marketItemId}
            onSelectMarketItem={setMarketItemId}
            onOpenApp={(id) =>
              navigate(appDetailPath(id), { replace: replaceMarker })
            }
            refreshKey={refreshKey}
            className="min-h-0 flex-1"
          />
        </PhoneHeaderSlot>
      </div>
    </AppShell>
  );
}

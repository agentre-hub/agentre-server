/**
 * 控制台应用页（`/apps` 与 `/apps/:appId`）：承载共享 `AppsView`、分享窗口与 agent 授权弹窗。
 *
 * - 程序应用在「界面」页签通过既有端口转发链接流程（`APP_OPEN` → `/v1/port-forwards/links`）
 *   在新标签页打开，桌面浏览器在 `await` 前同步打开空白标签页避免弹窗拦截；
 * - 网页应用既在详情内经共享 `SandboxFrame` 直接预览，也支持在新标签页打开独立隔离查看器；
 * - 实时 `APP_LIST` 或设备情况出现待处理的 agent 授权请求时自动弹出 `AgentAccessDialog`；
 * - 订阅账号实时通道（`sync_version` / `device_presence`）并合并高频刷新（最多 1 在途 + 1 排队）。
 */
import * as React from "react";
import { ExternalLink } from "lucide-react";
import { useLocation, useNavigate, useParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  AgentAccessDialog,
  AppsView,
  Button,
  PluginAvatar,
  PluginErrorText,
  Skeleton,
  decodeProgramAppId,
  extractErrorInfo,
  type AppAgentOption,
  type AppView,
  type AppsPort,
  type ResolvePluginErrorInput,
} from "@agentre-hub/agentre-ui";

import AppShell from "@/components/AppShell";
import { useIsMobile } from "@/components/use-is-mobile";
import { useAccountChannel } from "@/hooks/use-account-channel";
import {
  AccountChannelDevicePresence,
  AccountChannelSyncVersion,
} from "@/lib/accountChannel";
import { ApiError } from "@/lib/api";
import { appDetailPath, webAppViewerPath } from "@/lib/appRoutes";
import {
  createConsoleAppsPort,
  type AppsListMeta,
  type ConsoleAppsPort,
} from "@/lib/appsPort";
import { draftStore, NEW_CONVERSATION_DRAFT_KEY } from "@/lib/drafts";

interface ProgramAppLaunchPanelProps {
  app: AppView;
  port: ConsoleAppsPort;
  isMobile: boolean;
}

function ProgramAppLaunchPanel({
  app,
  port,
  isMobile,
}: ProgramAppLaunchPanelProps) {
  const { t } = useTranslation();
  const [opening, setOpening] = React.useState(false);
  const [fallbackUrl, setFallbackUrl] = React.useState<string | null>(null);
  const [domainUnavailable, setDomainUnavailable] = React.useState(false);
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );
  const aliveRef = React.useRef(true);

  React.useEffect(() => {
    aliveRef.current = true;
    return () => {
      aliveRef.current = false;
    };
  }, []);

  const handleOpen = async () => {
    if (opening) return;
    setOpening(true);
    setError(null);
    setDomainUnavailable(false);
    setFallbackUrl(null);

    // 桌面浏览器在 await 之前同步打开空白标签页，避免异步返回后被弹窗拦截。
    let popup: Window | null = null;
    if (!isMobile && typeof window !== "undefined") {
      popup = window.open("", "_blank");
    }

    try {
      const targetUrl = await port.resolveProgramOpenUrl(app.id);
      if (!aliveRef.current) {
        popup?.close();
        return;
      }
      if (popup) {
        try {
          popup.opener = null;
          popup.location.href = targetUrl;
        } catch {
          popup.close();
          setFallbackUrl(targetUrl);
        }
      } else {
        setFallbackUrl(targetUrl);
      }
    } catch (err) {
      popup?.close();
      if (!aliveRef.current) return;
      if (err instanceof ApiError && err.status === 503) {
        setDomainUnavailable(true);
      } else {
        setError(extractErrorInfo(err));
      }
    } finally {
      if (aliveRef.current) setOpening(false);
    }
  };

  return (
    <div className="min-h-0 flex-1 overflow-y-auto">
      <div className="mx-auto flex w-full max-w-[920px] flex-col gap-4 px-4 py-5 sm:px-6">
        <div className="flex flex-col items-center gap-4 rounded-lg bg-field-fill px-5 py-12 text-center">
          <PluginAvatar
            name={app.name}
            seed={app.id}
            icon={app.icon}
            size="lg"
          />
          <div className="flex max-w-md flex-col gap-1.5">
            <h2 className="text-sm font-semibold text-foreground">
              {app.name}
            </h2>
            <p className="text-xs leading-relaxed text-muted-foreground">
              {t("apps.programLaunchNote", {
                device: app.deviceName ?? app.deviceFingerprint ?? "",
              })}
            </p>
          </div>

          <Button
            type="button"
            size="sm"
            disabled={opening || app.deviceOnline === false}
            onClick={() => void handleOpen()}
          >
            <ExternalLink className="size-3.5" aria-hidden="true" />
            {opening ? t("apps.openingNewTab") : t("apps.openInNewTab")}
          </Button>

          {fallbackUrl ? (
            <div className="flex flex-col items-center gap-2 pt-1 text-xs">
              {!isMobile ? (
                <p className="text-muted-foreground">
                  {t("apps.programLaunchPopupBlocked")}
                </p>
              ) : null}
              <Button asChild size="sm" variant="outline">
                <a
                  href={fallbackUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  onClick={() => setFallbackUrl(null)}
                >
                  <ExternalLink className="size-3.5" aria-hidden="true" />
                  {t("apps.programLaunchOpenLink", { name: app.name })}
                </a>
              </Button>
            </div>
          ) : null}

          {domainUnavailable ? (
            <p role="alert" className="max-w-md text-xs text-destructive-text">
              {t("apps.programLaunchDomainUnavailable")}
            </p>
          ) : null}

          {error ? (
            <div role="alert" className="max-w-md text-destructive-text">
              <PluginErrorText
                code={error.code}
                raw={error.raw}
                subject="app"
              />
            </div>
          ) : null}
        </div>
      </div>
    </div>
  );
}

export default function Apps() {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  const location = useLocation();
  const navigate = useNavigate();
  const { appId } = useParams<{ appId?: string }>();

  const [refreshKey, setRefreshKey] = React.useState(0);
  const [dismissedLocationKey, setDismissedLocationKey] = React.useState<
    string | null
  >(null);
  const [appsSnapshot, setAppsSnapshot] = React.useState<{
    apps: readonly AppView[];
    routeKey: string | null;
    pendingDeviceFps: ReadonlySet<string>;
  } | null>(null);
  const [listFailed, setListFailed] = React.useState(false);
  const [agents, setAgents] = React.useState<AppAgentOption[]>([]);
  const [dismissedPendingIds, setDismissedPendingIds] = React.useState<
    ReadonlySet<string>
  >(() => new Set());

  const knownApps = appsSnapshot?.apps ?? null;

  const notFoundFromRoute =
    typeof location.state === "object" &&
    location.state !== null &&
    "appNotFound" in location.state &&
    Boolean((location.state as { appNotFound?: unknown }).appNotFound);
  const notFoundNotice =
    notFoundFromRoute && dismissedLocationKey !== location.key;

  const requestedAppId = appId?.trim() || null;

  // 仅允许在当前详情路由导航之后发起的列表结果判定「找不到」。
  const routeKey = requestedAppId ? `${location.key}:${requestedAppId}` : null;
  const currentRouteKeyRef = React.useRef<string | null>(routeKey);
  React.useLayoutEffect(() => {
    currentRouteKeyRef.current = routeKey;
  }, [routeKey]);

  const resolvedSelectedId = React.useMemo(() => {
    if (!requestedAppId) return null;
    if (!knownApps) return requestedAppId;
    if (knownApps.some((a) => a.id === requestedAppId)) return requestedAppId;
    // 市场安装或外部链接只带本地 rawAppId 时，唯一命中则自动对齐到组合键。
    const rawMatches = knownApps.filter((a) => {
      const dec = decodeProgramAppId(a.id);
      return dec?.rawAppId === requestedAppId;
    });
    if (rawMatches.length === 1) return rawMatches[0].id;
    return requestedAppId;
  }, [requestedAppId, knownApps]);

  const selectedApp = React.useMemo(
    () =>
      resolvedSelectedId && knownApps
        ? (knownApps.find((a) => a.id === resolvedSelectedId) ?? null)
        : null,
    [resolvedSelectedId, knownApps],
  );

  // 合并高频后台刷新（如设备在线态抖动）：同时最多 1 个在途 + 1 个排队。
  const refreshStateRef = React.useRef<"idle" | "scheduled" | "in_flight">(
    "idle",
  );
  const refreshQueuedRef = React.useRef(false);
  const lastListRouteKeyRef = React.useRef<string | null>(routeKey);
  const lateSnapshotRef = React.useRef<{
    apps: AppView[];
    routeKey: string | null;
    pendingDeviceFps: ReadonlySet<string>;
  } | null>(null);
  const unmountedRef = React.useRef(false);

  const triggerRefresh = React.useCallback(() => {
    if (unmountedRef.current) return;
    lateSnapshotRef.current = null;
    if (refreshStateRef.current === "in_flight") {
      refreshQueuedRef.current = true;
      return;
    }
    if (refreshStateRef.current === "scheduled") {
      return;
    }
    refreshStateRef.current = "scheduled";
    setRefreshKey((k) => k + 1);
  }, []);

  const applyLateAppsUpdate = React.useCallback(
    (apps: AppView[], meta: AppsListMeta) => {
      if (unmountedRef.current) return;
      lateSnapshotRef.current = {
        apps,
        routeKey: lastListRouteKeyRef.current,
        pendingDeviceFps: meta.pendingDeviceFps,
      };
      if (refreshStateRef.current === "idle") {
        refreshStateRef.current = "scheduled";
        setRefreshKey((k) => k + 1);
      }
    },
    [],
  );

  const basePort = React.useMemo(
    () =>
      createConsoleAppsPort({
        openMarket: () => navigate("/plugins?view=market&kind=app"),
        createWithAgent: () => navigate("/chat?compose=1"),
        openSession: (conversationId) =>
          navigate(`/chat/${encodeURIComponent(conversationId)}`),
        fillComposerFromApp: ({ appName, text }) => {
          void (async () => {
            const existing = await draftStore.get(NEW_CONVERSATION_DRAFT_KEY);
            const nextText = existing?.text
              ? `${existing.text}\n${text}`
              : text;
            await draftStore.put(NEW_CONVERSATION_DRAFT_KEY, {
              text: nextText,
              images: existing?.images ?? [],
              ...(appName.trim() ? { source: appName.trim() } : {}),
            });
            toast.info(t("apps.webViewer.composerFilled", { name: appName }));
            navigate("/chat?compose=1");
          })();
        },
        openExternalUrl: (url) => {
          window.open(url, "_blank", "noopener,noreferrer");
        },
      }),
    [navigate, t],
  );

  const triggerSyncRefresh = React.useCallback(() => {
    basePort.invalidateWebApps();
    triggerRefresh();
  }, [basePort, triggerRefresh]);

  React.useEffect(() => {
    unmountedRef.current = false;
    basePort.setOnLateAppsUpdate(applyLateAppsUpdate);
    return () => {
      unmountedRef.current = true;
      basePort.setOnLateAppsUpdate(null);
      basePort.dispose();
    };
  }, [applyLateAppsUpdate, basePort]);

  const syncDismissedPending = React.useCallback((list: readonly AppView[]) => {
    // 当之前被忽略的 pending 请求已解除后，从忽略集移除以便下次新请求再次弹出。
    const activePending = new Set(
      list.filter((a) => a.agentAccess?.pending).map((a) => a.id),
    );
    setDismissedPendingIds((prev) => {
      let changed = false;
      const next = new Set<string>();
      for (const id of prev) {
        if (activePending.has(id)) next.add(id);
        else changed = true;
      }
      return changed ? next : prev;
    });
  }, []);

  const port = React.useMemo<AppsPort>(
    () => ({
      ...basePort,
      async listApps() {
        const late = lateSnapshotRef.current;
        if (late !== null) {
          lateSnapshotRef.current = null;
          refreshStateRef.current = "idle";
          if (!unmountedRef.current) {
            setListFailed(false);
            setAppsSnapshot(late);
            syncDismissedPending(late.apps);
          }
          return late.apps;
        }
        const reqRouteKey = currentRouteKeyRef.current;
        lastListRouteKeyRef.current = reqRouteKey;
        refreshStateRef.current = "in_flight";
        if (!unmountedRef.current) {
          setListFailed(false);
        }
        try {
          const list = await basePort.listApps();
          const meta = basePort.getLastListMeta();
          if (!unmountedRef.current) {
            setAppsSnapshot({
              apps: list,
              routeKey: reqRouteKey,
              pendingDeviceFps: meta.pendingDeviceFps,
            });
            syncDismissedPending(list);
          }
          return list;
        } catch (err) {
          if (!unmountedRef.current) {
            setListFailed(true);
          }
          throw err;
        } finally {
          if (!unmountedRef.current && refreshQueuedRef.current) {
            refreshQueuedRef.current = false;
            refreshStateRef.current = "scheduled";
            setRefreshKey((k) => k + 1);
          } else {
            refreshStateRef.current = "idle";
          }
        }
      },
      async listAgents() {
        const list = await basePort.listAgents();
        if (!unmountedRef.current) {
          setAgents(list);
        }
        return list;
      },
    }),
    [basePort, syncDismissedPending],
  );

  // 只有在「导航之后发起的列表」已经返回，且目标应用所在在线设备已应答（或该设备离线/未知）时，
  // 才允许宣告找不到；此前一律保持加载态。
  const isFreshForNav =
    appsSnapshot !== null && appsSnapshot.routeKey === routeKey;
  const targetDevicePending = React.useMemo(() => {
    if (!requestedAppId || !appsSnapshot) return false;
    const decoded = decodeProgramAppId(requestedAppId);
    if (decoded) {
      return appsSnapshot.pendingDeviceFps.has(decoded.deviceFingerprint);
    }
    return appsSnapshot.pendingDeviceFps.size > 0;
  }, [requestedAppId, appsSnapshot]);

  const canDeclareNotFound =
    Boolean(requestedAppId) &&
    selectedApp === null &&
    isFreshForNav &&
    !targetDevicePending;

  const waitingForTargetApp =
    Boolean(requestedAppId) &&
    selectedApp === null &&
    !listFailed &&
    !canDeclareNotFound;

  // 若页面已挂载并持有旧列表，导航到尚未出现在旧列表中的新应用时，必须主动发起一次导航后的刷新。
  React.useEffect(() => {
    if (!requestedAppId || selectedApp !== null || isFreshForNav) return;
    if (appsSnapshot !== null) {
      triggerRefresh();
    }
  }, [
    requestedAppId,
    selectedApp,
    isFreshForNav,
    appsSnapshot,
    triggerRefresh,
  ]);

  // 深链指向不存在的应用时回落到列表态并展示明确提示。
  React.useEffect(() => {
    if (!canDeclareNotFound) return;
    navigate("/apps", { replace: true, state: { appNotFound: true } });
  }, [canDeclareNotFound, navigate]);

  const handleSelect = React.useCallback(
    (next: string | null) => {
      if (next) {
        navigate(appDetailPath(next));
        return;
      }
      navigate("/apps");
    },
    [navigate],
  );

  // 仅 sync_version（及重连/兜底轮询）重拉网页应用完整 HTML；设备在线态变化只刷新设备/facts/APP_LIST。
  useAccountChannel([AccountChannelSyncVersion], triggerSyncRefresh);
  useAccountChannel([AccountChannelDevicePresence], triggerRefresh);

  // APP_LIST 或设备情况报告了待处理的 agent 授权请求时，自动弹出 AgentAccessDialog。
  const pendingAccessApp = React.useMemo(() => {
    if (!knownApps) return null;
    return (
      knownApps.find(
        (a) =>
          a.kind === "program" &&
          a.deviceOnline !== false &&
          Boolean(a.agentAccess?.pending) &&
          !a.agentAccess?.deviceUnauthenticated &&
          !dismissedPendingIds.has(a.id),
      ) ?? null
    );
  }, [knownApps, dismissedPendingIds]);

  const webNewTabAction =
    selectedApp?.kind === "web" ? (
      <Button asChild size="sm" variant="outline" className="h-8 text-xs">
        <a
          href={webAppViewerPath(selectedApp.id)}
          target="_blank"
          rel="noopener noreferrer"
        >
          <ExternalLink className="size-3.5" aria-hidden="true" />
          {t("apps.openInNewTab")}
        </a>
      </Button>
    ) : null;

  return (
    <AppShell
      title={t("nav.apps")}
      right={!isMobile ? webNewTabAction : undefined}
      flush
      // 窄屏进入应用详情时，共享视图自带返回栏，外壳不再叠加顶栏。
      ownHeader={isMobile && resolvedSelectedId !== null}
    >
      <div className="flex h-full min-h-0 min-w-0 flex-1 flex-col">
        {notFoundNotice ? (
          <div
            role="alert"
            className="flex shrink-0 items-center justify-between gap-3 bg-status-waiting-bg px-4 py-2 text-xs text-status-waiting-text"
          >
            <span>{t("apps.notFoundBanner")}</span>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              className="h-7 shrink-0 text-xs"
              onClick={() => setDismissedLocationKey(location.key)}
            >
              {t("apps.dismissNotice")}
            </Button>
          </div>
        ) : null}

        {isMobile && webNewTabAction ? (
          <div className="flex shrink-0 justify-end bg-sheet px-4 pt-2">
            {webNewTabAction}
          </div>
        ) : null}

        {waitingForTargetApp ? (
          <div
            aria-busy="true"
            className="mx-auto flex w-full max-w-[920px] flex-1 flex-col gap-4 px-4 py-6 sm:px-6"
          >
            <div className="flex items-center gap-3">
              <Skeleton className="size-8 rounded-lg" />
              <div className="flex flex-col gap-1.5">
                <Skeleton className="h-4 w-36" />
                <Skeleton className="h-3 w-24" />
              </div>
            </div>
            <Skeleton className="h-48 w-full rounded-lg" />
          </div>
        ) : null}

        <AppsView
          port={port}
          selected={resolvedSelectedId}
          onSelect={handleSelect}
          refreshKey={refreshKey}
          renderApp={(app) => (
            <ProgramAppLaunchPanel
              key={app.id}
              app={app}
              port={basePort}
              isMobile={isMobile}
            />
          )}
          className={waitingForTargetApp ? "hidden" : "min-h-0 flex-1"}
        />

        {pendingAccessApp ? (
          <AgentAccessDialog
            open
            onOpenChange={(open) => {
              if (!open) {
                setDismissedPendingIds((prev) => {
                  const next = new Set(prev);
                  next.add(pendingAccessApp.id);
                  return next;
                });
              }
            }}
            appId={pendingAccessApp.id}
            appName={pendingAccessApp.name}
            agents={agents}
            initialAgentSyncIds={pendingAccessApp.agentAccess?.agentSyncIds}
            onAnswer={async (input) => {
              await basePort.answerAgentAccess(pendingAccessApp.id, input);
              setDismissedPendingIds((prev) => {
                const next = new Set(prev);
                next.add(pendingAccessApp.id);
                return next;
              });
              triggerRefresh();
            }}
          />
        ) : null}
      </div>
    </AppShell>
  );
}

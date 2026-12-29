/**
 * 控制台应用页的宿主端口适配器（实现 `@agentre-hub/agentre-ui` 的 `AppsPort`）。
 *
 * - 程序应用：合并 `/v1/devices/facts`（离线设备也保留）与在线设备的实时 `APP_LIST`，
 *   所有控制、设置、密钥、日志、授权与打开映射均经中继发给对应在线设备；
 * - 网页应用：从 `/v1/workspace/web-apps` 读取账号同步的 `kind=web_app`，删除走写通道；
 * - 应用分享：走合并后的 `/v1/app-shares*` 接口；程序应用开启分享必须先调 `APP_OPEN`
 *   拿到真实 `mapping_id`（绝不自造），网页应用用 `sha256Hex(html)` 对比 `content_sha256`
 *   判定「分享副本已落后于当前应用」（与桌面端 `shareToView` 同口径）；
 * - 故意不提供 `registerDirectoryApp` / `pickDirectory`，让共享视图自动隐藏「登记本地目录」。
 */
import {
  APP_PANEL_PERMISSIONS,
  appOriginFromDevice,
  decodeProgramAppId,
  encodeProgramAppId,
  type AppAgentOption,
  type AppControlAction,
  type AppPanelView,
  type AppRuntimeState,
  type AppShareExpiry,
  type AppShareUpdateInput,
  type AppShareView,
  type AppUpdateInput,
  type AppStartedSessionView,
  type AppView,
  type AppsPort,
  type PluginConfigFieldSpec,
  type PluginConfigFieldType,
  type PluginDeviceOption,
  type PluginErrorCode,
} from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";
import type { MessageShape } from "@bufbuild/protobuf";

import { api, ApiError } from "@/lib/api";
import { deviceFactsRoster } from "@/lib/appAccess";
import {
  deviceDisplayName,
  deviceRoster,
  runsSessions,
  type DeviceItem,
} from "@/lib/devices";
import { APP_SHARE_CODES } from "@/lib/errorCodes";
import {
  ERR_CODE_RPC_METHOD_NOT_FOUND,
  PluginPortError,
  toPluginPortError,
  type KnownPluginErrorCode,
} from "@/lib/pluginRpcErrors";
import { allocatePortForwardLink } from "@/lib/portForward";
import { RelayError } from "@/lib/relayClient";
import { withRelayClient } from "@/lib/relayClientPool";
import { machineTarget } from "@/lib/relayTarget";
import { isRemovedAppEcho, markAppRemoved } from "@/lib/removedApps";
import { sha256Hex } from "@/lib/sha256";

const APP_LIST_TIMEOUT_MS = 15_000;
/** 手上什么都没有时，最多等在线设备这么久。 */
const APP_LIST_BUDGET_MS = 3_000;
/** 手上已有可画的时，只等在线设备这么久：够快的赶得上这一屏，不会先画一遍旧状态。 */
const APP_LIST_GRACE_MS = 250;
const APP_CONTROL_TIMEOUT_MS = 60_000;
const APP_OPEN_TIMEOUT_MS = 30_000;
const APP_LOG_TIMEOUT_MS = 30_000;
const LIVE_OVERLAY_TTL_MS = 15_000;
const APP_SESSION_STATES = [
  "running",
  "waiting",
  "done",
  "failed",
  "stopped",
] as const satisfies readonly AppStartedSessionView["state"][];

interface WireDeviceAppAgentAccess {
  enabled: boolean;
  agent_sync_ids?: string[];
  pending?: boolean;
}

interface WireAppPanel {
  default_slot: string;
  follow: boolean;
  permissions?: string[];
}

interface WireDeviceApp {
  id: string;
  name: string;
  description?: string;
  icon?: string;
  version?: string;
  kind?: string;
  state?: string;
  reason?: string;
  source?: string;
  autostart?: boolean;
  uses_agents?: boolean;
  visitor_aware?: boolean;
  agent_access?: WireDeviceAppAgentAccess | null;
  entry?: string;
  panel?: WireAppPanel;
  shareable?: boolean;
  live?: LiveAppConfig;
}

/** 仅实时 App RPC 应答携带；设备情况不含配置，离线设备因此没有可改的配置项。 */
interface LiveAppConfig {
  configFields: PluginConfigFieldSpec[];
  config: Record<string, string>;
  secretsSet: string[];
  missingConfig: string[];
}

export interface WireDeviceFactsEntry {
  device_id: number;
  fingerprint: string;
  name: string;
  kind: string;
  reported: boolean;
  reported_at: number;
  report?: {
    apps?: WireDeviceApp[];
  } | null;
}

interface WireWebAppPayload {
  name: string;
  icon?: string;
  html: string;
  origin_conversation_id?: string;
  /** 没写就是默认面板、可以分享。 */
  panel?: WireAppPanel;
  shareable?: boolean;
}

export interface WorkspaceWebAppRow {
  sync_id: string;
  version: number;
  updated_at: number;
  payload: WireWebAppPayload;
}

interface WireAppShare {
  id: number;
  kind: string;
  ref: string;
  device_fingerprint?: string;
  mapping_id?: number;
  prefix: string;
  url: string;
  status: string;
  has_password: boolean;
  expires_at: number;
  open_count: number;
  visitor_aware?: boolean;
  uses_agents?: boolean;
  agent_ack?: boolean;
  title?: string;
  content_sha256?: string;
  created_at?: number;
  updated_at?: number;
}

interface WireAgentItem {
  sync_id: string;
  name: string;
  avatar_color?: string;
  avatar_icon?: string;
}

type ProtoDeviceApp = MessageShape<
  (typeof rpcMethods.appList)["response"]
>["apps"][number];

export interface AppsListMeta {
  /** 本次 listApps 返回时，尚未对 APP_LIST 作出应答的在线设备指纹集合。 */
  pendingDeviceFps: ReadonlySet<string>;
}

export interface ConsoleAppsPort extends AppsPort {
  /** 一台设备此刻的程序应用，由它亲口答；联系不上时抛 `device_offline`。 */
  listAppsOn(deviceFingerprint: string): Promise<AppView[]>;
  /** 解析程序应用的端口转发打开地址（APP_OPEN → /v1/port-forwards/links → 拼入口路径）。 */
  resolveProgramOpenUrl(id: string): Promise<string>;
  /** 标记账号同步的网页应用缓存失效，下次 listApps 时重新拉取。 */
  invalidateWebApps(): void;
  /** 最近一次 listApps（含慢设备补刷）的设备应答元数据。 */
  getLastListMeta(): AppsListMeta;
  /** 设置慢设备晚到应答的回调（便于 React 在 effect 中挂载与卸载）。 */
  setOnLateAppsUpdate(
    cb: ((apps: AppView[], meta: AppsListMeta) => void) | null,
  ): void;
  dispose(): void;
}

export interface CreateConsoleAppsPortOptions {
  openMarket?: () => void;
  createWithAgent?: () => void;
  openSession?: (conversationId: string) => void;
  fillComposerFromApp?: (input: {
    appId: string;
    appName: string;
    text: string;
  }) => void;
  openExternalUrl?: (url: string) => void;
  /** 慢设备的 APP_LIST 在 3 秒预算后晚到且仍属最新请求时，交付合并后的最新列表。 */
  onLateAppsUpdate?: (apps: AppView[], meta: AppsListMeta) => void;
}

type AppReasonCanonical =
  | "app_device_offline"
  | "crash_loop"
  | "needs_config"
  | "start_timeout"
  | "missing_runtime"
  | "invalid_manifest"
  | "app_failed";

/**
 * 将桌面端 `ReasonCodeForApp` 推导出的稳定原因码映射到当前共享包 `PluginErrorCode`。
 * 共享包扩充错误码后，只需在此单表更新对应条目。
 */
const APP_REASON_TO_PLUGIN_ERROR_CODE: Record<
  AppReasonCanonical,
  KnownPluginErrorCode
> = {
  app_device_offline: "device_offline",
  crash_loop: "crash_loop",
  needs_config: "needs_config",
  start_timeout: "app_start_timeout",
  missing_runtime: "missing_runtime",
  invalid_manifest: "manifest_invalid",
  app_failed: "app_failed",
};

/**
 * 与桌面端 `internal/service/app_svc/errors.go` 的 `ReasonCodeForApp` 同口径：
 * 根据程序应用运行状态、设备端 apphost 原因串与在线态推导出稳定 `reasonCode` 及崩溃停止标志。
 */
export function reasonCodeForApp(
  state: AppRuntimeState,
  reason: string | undefined,
  online: boolean,
): { reasonCode?: PluginErrorCode; crashLoopStopped: boolean } {
  if (!online) {
    return {
      reasonCode: APP_REASON_TO_PLUGIN_ERROR_CODE.app_device_offline,
      crashLoopStopped: false,
    };
  }
  const r = (reason ?? "").trim();
  const lower = r.toLowerCase();

  switch (r) {
    case "gave_up":
    case "crash_loop":
      return {
        reasonCode: APP_REASON_TO_PLUGIN_ERROR_CODE.crash_loop,
        crashLoopStopped: true,
      };
    case "needs_config":
      return {
        reasonCode: APP_REASON_TO_PLUGIN_ERROR_CODE.needs_config,
        crashLoopStopped: false,
      };
    case "start_timeout":
      return {
        reasonCode: APP_REASON_TO_PLUGIN_ERROR_CODE.start_timeout,
        crashLoopStopped: false,
      };
    case "command_not_found":
      return {
        reasonCode: APP_REASON_TO_PLUGIN_ERROR_CODE.missing_runtime,
        crashLoopStopped: false,
      };
    case "invalid_manifest":
      return {
        reasonCode: APP_REASON_TO_PLUGIN_ERROR_CODE.invalid_manifest,
        crashLoopStopped: false,
      };
  }

  if (state === "failed") {
    if (lower.includes("gave_up") || lower.includes("crash_loop")) {
      return {
        reasonCode: APP_REASON_TO_PLUGIN_ERROR_CODE.crash_loop,
        crashLoopStopped: true,
      };
    }
    if (lower.includes("invalid_manifest")) {
      return {
        reasonCode: APP_REASON_TO_PLUGIN_ERROR_CODE.invalid_manifest,
        crashLoopStopped: false,
      };
    }
    if (
      lower.includes("command_not_found") ||
      lower.includes("command not found") ||
      lower.includes("executable file not found")
    ) {
      return {
        reasonCode: APP_REASON_TO_PLUGIN_ERROR_CODE.missing_runtime,
        crashLoopStopped: false,
      };
    }
    if (lower.includes("timeout")) {
      return {
        reasonCode: APP_REASON_TO_PLUGIN_ERROR_CODE.start_timeout,
        crashLoopStopped: false,
      };
    }
    if (lower.includes("missing") || lower.includes("config")) {
      return {
        reasonCode: APP_REASON_TO_PLUGIN_ERROR_CODE.needs_config,
        crashLoopStopped: false,
      };
    }
    return {
      reasonCode: APP_REASON_TO_PLUGIN_ERROR_CODE.app_failed,
      crashLoopStopped: false,
    };
  }

  return { reasonCode: undefined, crashLoopStopped: false };
}

function normalizeAppState(state?: string): AppRuntimeState {
  switch ((state ?? "").trim().toLowerCase()) {
    case "running":
      return "running";
    case "starting":
      return "starting";
    case "failed":
      return "failed";
    default:
      return "stopped";
  }
}

function shareExpiryToServer(expiry?: AppShareExpiry): string {
  switch (expiry) {
    case "1d":
    case "7d":
    case "30d":
      return expiry;
    default:
      return "forever";
  }
}

function shareExpiryFromServer(
  expiresAt: number,
  nowMs: number,
): AppShareExpiry {
  if (!expiresAt || expiresAt <= 0) return "never";
  const remMs = expiresAt - nowMs;
  const dayMs = 24 * 60 * 60 * 1000;
  if (remMs <= 2 * dayMs) return "1d";
  if (remMs <= 14 * dayMs) return "7d";
  return "30d";
}

/**
 * 与桌面端 `internal/service/app_svc/share.go` 的 `shareToView` 保持同一口径：
 * 开启中的网页应用分享携带非空 `content_sha256` 且与当前网页 HTML 的 SHA-256 不一致时，
 * 标记 `contentOutdated = true`；程序分享、关闭中的分享或摘要为空时恒为 `false`。
 */
export function shareToView(
  sh: WireAppShare | null | undefined,
  webHTML: string,
  nowMs: number = Date.now(),
): AppShareView {
  if (!sh) {
    return {
      enabled: false,
      hasPassword: false,
      expiry: "never",
      openCount: 0,
    };
  }
  const enabled = sh.status === "on";
  const serverHash = (sh.content_sha256 ?? "").trim().toLowerCase();
  let contentOutdated = false;
  if (enabled && sh.kind === "web" && serverHash !== "") {
    contentOutdated = serverHash !== sha256Hex(webHTML);
  }
  return {
    enabled,
    url: sh.url || undefined,
    hasPassword: Boolean(sh.has_password),
    expiry: shareExpiryFromServer(sh.expires_at, nowMs),
    expiresAt: sh.expires_at > 0 ? sh.expires_at : undefined,
    openCount: sh.open_count ?? 0,
    contentOutdated,
    // 服务端返回空 url 仅发生在应用域名被清空时，提示用户域名未配置。
    ...(!sh.url ? { unavailableReason: "domain_not_configured" as const } : {}),
  };
}

function domainUnavailableShareView(): AppShareView {
  return {
    enabled: false,
    hasPassword: false,
    expiry: "never",
    openCount: 0,
    unavailableReason: "domain_not_configured",
  };
}

function hasUnsafePathChar(path: string): boolean {
  for (let i = 0; i < path.length; i += 1) {
    const code = path.charCodeAt(i);
    if (code < 0x20 || code === 0x7f || code === 0x5c) return true;
  }
  return false;
}

/** 将端口转发根地址与 `APP_OPEN` 返回的入口路径拼为可导航地址，防止双斜杠或越出主机。 */
export function joinAppOpenUrl(baseUrl: string, entryPath?: string): string {
  const cleanPath = (entryPath ?? "").trim();
  if (!cleanPath || cleanPath === "/") return baseUrl;
  // 控制字符与反斜杠在 WHATWG URL 解析中可能被折叠或转成斜杠，与协议相对路径一起拒绝。
  if (hasUnsafePathChar(cleanPath)) return baseUrl;
  try {
    const base = new URL(baseUrl);
    const normalized = cleanPath.startsWith("/") ? cleanPath : `/${cleanPath}`;
    if (normalized.startsWith("//")) return baseUrl;
    const resolved = new URL(normalized, base.origin);
    if (resolved.origin !== base.origin) return baseUrl;
    return resolved.toString();
  } catch {
    return baseUrl;
  }
}

function shareKey(kind: string, ref: string, fp = ""): string {
  return kind === "web" ? `web::${ref}` : `program::${fp}::${ref}`;
}

const PANEL_SLOTS: readonly AppPanelView["defaultSlot"][] = [
  "rightTop",
  "rightBottom",
  "bottomLeft",
  "bottomRight",
];

/** 认不得的位置按默认位置放，认不得的浏览器权限不放行。 */
function panelToView(panel?: WireAppPanel): AppPanelView {
  const permissions = APP_PANEL_PERMISSIONS.filter((p) =>
    panel?.permissions?.includes(p),
  );
  return {
    defaultSlot:
      PANEL_SLOTS.find((slot) => slot === panel?.default_slot) ?? "rightTop",
    follow: panel?.follow ?? true,
    permissions: permissions.length > 0 ? permissions : undefined,
  };
}

function protoAppToWire(p: ProtoDeviceApp): WireDeviceApp {
  return {
    id: p.id,
    name: p.name,
    description: p.description || undefined,
    icon: p.icon || undefined,
    version: p.version || undefined,
    kind: p.kind || "program",
    state: p.state || "stopped",
    reason: p.reason || undefined,
    source: p.source || undefined,
    autostart: p.autostart,
    uses_agents: p.usesAgents,
    visitor_aware: p.visitorAware,
    agent_access: p.agentAccess
      ? {
          enabled: p.agentAccess.enabled,
          agent_sync_ids: [...p.agentAccess.agentSyncIds],
          pending: p.agentAccess.pending,
        }
      : undefined,
    entry: p.entry || undefined,
    panel: p.panel
      ? {
          default_slot: p.panel.defaultSlot,
          follow: p.panel.follow,
          permissions: [...p.panel.permissions],
        }
      : undefined,
    shareable: p.shareable,
    live: {
      configFields: (p.configFields ?? []).map((f) => ({
        key: f.key,
        title: f.title,
        description: f.description || undefined,
        type: f.type as PluginConfigFieldType,
        options: f.options.length > 0 ? [...f.options] : undefined,
        secret: f.secret,
        required: f.required,
        default: f.defaultValue || undefined,
      })),
      config: { ...p.config },
      secretsSet: [...(p.secretsSet ?? [])],
      missingConfig: [...(p.missingConfig ?? [])],
    },
  };
}

function buildProgramAppView(
  raw: WireDeviceApp,
  device: {
    fingerprint: string;
    name: string;
    online: boolean;
    needsUpgrade?: boolean;
  },
  share?: WireAppShare,
): AppView {
  const state = normalizeAppState(raw.state);
  const reason = raw.reason?.trim() || undefined;
  const { reasonCode, crashLoopStopped } = reasonCodeForApp(
    state,
    reason,
    device.online,
  );
  return {
    id: encodeProgramAppId(device.fingerprint, raw.id),
    name: raw.name || raw.id,
    description: raw.description || undefined,
    icon: raw.icon || undefined,
    version: raw.version || undefined,
    kind: "program",
    state,
    reason,
    reasonCode,
    crashLoopStopped: crashLoopStopped || undefined,
    deviceFingerprint: device.fingerprint,
    deviceName: device.name,
    deviceOnline: device.online,
    deviceNeedsUpgrade: device.needsUpgrade || undefined,
    source: appOriginFromDevice(raw.source),
    ...raw.live,
    autostart: raw.autostart,
    entry: raw.entry || undefined,
    usesAgents: Boolean(raw.uses_agents),
    visitorAware: Boolean(raw.visitor_aware),
    panel: panelToView(raw.panel),
    shareable: Boolean(raw.shareable),
    agentAccess: raw.agent_access
      ? {
          enabled: Boolean(raw.agent_access.enabled),
          agentSyncIds: [...(raw.agent_access.agent_sync_ids ?? [])],
          pending: Boolean(raw.agent_access.pending),
        }
      : raw.uses_agents
        ? { enabled: false, agentSyncIds: [], pending: false }
        : undefined,
    share: share ? shareToView(share, "") : undefined,
  };
}

function buildWebAppView(
  row: WorkspaceWebAppRow,
  share?: WireAppShare,
): AppView {
  const html = row.payload.html ?? "";
  return {
    id: row.sync_id,
    name: row.payload.name || row.sync_id,
    icon: row.payload.icon || undefined,
    kind: "web",
    state: "running",
    source: {
      type: row.payload.origin_conversation_id ? "agent" : "market",
      originConversationId: row.payload.origin_conversation_id || undefined,
    },
    html,
    panel: panelToView(row.payload.panel),
    shareable: row.payload.shareable ?? true,
    share: share ? shareToView(share, html) : undefined,
    updatedAt: row.updated_at || undefined,
  };
}

export function fetchWorkspaceWebApps(): Promise<WorkspaceWebAppRow[]> {
  return api<{ web_apps?: WorkspaceWebAppRow[] }>(
    "/v1/workspace/web-apps",
  ).then((res) => res.web_apps ?? []);
}

export function createConsoleAppsPort(
  options: CreateConsoleAppsPortOptions = {},
): ConsoleAppsPort {
  let onLateAppsUpdate: ((apps: AppView[], meta: AppsListMeta) => void) | null =
    options.onLateAppsUpdate ?? null;
  let lastListMeta: AppsListMeta = { pendingDeviceFps: new Set() };
  let listSeq = 0;
  let webAppsInvalidationSeq = 1;
  let loadedWebAppsSeq = 0;
  let webRowsCache: WorkspaceWebAppRow[] | null = null;
  let devicesCache: DeviceItem[] = [];
  const appsById = new Map<string, AppView>();
  const webHtmlById = new Map<string, string>();
  const sharesByKey = new Map<string, WireAppShare>();
  const liveAppOverlay = new Map<string, { at: number; app: WireDeviceApp }>();
  /** 每台设备上一次亲口答的 APP_LIST：这一次它还没应答时，比更旧的上报可信。 */
  const lastLiveByFp = new Map<
    string,
    { startedAt: number; apps: WireDeviceApp[] }
  >();
  const needsUpgradeFingerprints = new Set<string>();
  const activeBudgetTimers = new Set<ReturnType<typeof setTimeout>>();

  async function loadDevices(): Promise<DeviceItem[]> {
    const list = await deviceRoster.get();
    devicesCache = list;
    return list;
  }

  function findDevice(fp: string): DeviceItem | undefined {
    return devicesCache.find((d) => d.fingerprint === fp && d.status === 1);
  }

  async function requireOnlineDevice(fp: string): Promise<DeviceItem> {
    let dev = findDevice(fp);
    if (!dev || !dev.online) {
      await loadDevices();
      dev = findDevice(fp);
    }
    if (!dev || !dev.online) {
      throw new PluginPortError("device_offline");
    }
    return dev;
  }

  function resolveTarget(id: string):
    | { kind: "web"; syncId: string; app?: AppView }
    | {
        kind: "program";
        deviceFingerprint: string;
        rawAppId: string;
        app?: AppView;
      } {
    const cached = appsById.get(id);
    if (cached?.kind === "web") {
      return { kind: "web", syncId: cached.id, app: cached };
    }
    const decoded = decodeProgramAppId(id);
    if (decoded) {
      return {
        kind: "program",
        deviceFingerprint: decoded.deviceFingerprint,
        rawAppId: decoded.rawAppId,
        app: cached,
      };
    }
    if (cached?.kind === "program" && cached.deviceFingerprint) {
      return {
        kind: "program",
        deviceFingerprint: cached.deviceFingerprint,
        rawAppId: cached.id,
        app: cached,
      };
    }
    return { kind: "web", syncId: id, app: cached };
  }

  function updateProgramCache(fp: string, protoApp: ProtoDeviceApp): AppView {
    const wire = protoAppToWire(protoApp);
    const id = encodeProgramAppId(fp, wire.id);
    liveAppOverlay.set(id, { at: Date.now(), app: wire });
    const dev = findDevice(fp);
    const prev = appsById.get(id);
    const sh = sharesByKey.get(shareKey("program", wire.id, fp));
    const view = buildProgramAppView(
      wire,
      {
        fingerprint: fp,
        name: dev ? deviceDisplayName(dev) : (prev?.deviceName ?? fp),
        online: dev ? dev.online : true,
        needsUpgrade: needsUpgradeFingerprints.has(fp),
      },
      sh,
    );
    appsById.set(id, view);
    return view;
  }

  async function fetchShareByRef(
    kind: "web" | "program",
    ref: string,
    fp: string,
  ): Promise<WireAppShare | null> {
    const params = new URLSearchParams({ kind, ref });
    if (kind === "program" && fp) {
      params.set("device_fingerprint", fp);
    }
    try {
      const res = await api<{ share: WireAppShare }>(
        `/v1/app-shares/by-ref?${params.toString()}`,
      );
      if (res.share) {
        sharesByKey.set(shareKey(kind, ref, fp), res.share);
      }
      return res.share ?? null;
    } catch (err) {
      if (
        err instanceof ApiError &&
        (err.code === APP_SHARE_CODES.AppShareNotFound || err.status === 404)
      ) {
        sharesByKey.delete(shareKey(kind, ref, fp));
        return null;
      }
      throw err;
    }
  }

  function assembleApps(params: {
    deviceByFp: Map<string, DeviceItem>;
    factsDevices: WireDeviceFactsEntry[];
    webRows: WorkspaceWebAppRow[];
    effectiveShares: Map<string, WireAppShare>;
    liveByFp: Map<string, { startedAt: number; apps: WireDeviceApp[] }>;
    upgradeFps: Set<string>;
    isLatest: boolean;
  }): AppView[] {
    const {
      deviceByFp,
      factsDevices,
      webRows,
      effectiveShares,
      liveByFp,
      upgradeFps,
      isLatest,
    } = params;
    const now = Date.now();
    const views: AppView[] = [];
    const seenProgramIds = new Set<string>();

    const pushProgram = (
      raw: WireDeviceApp,
      dev: {
        fingerprint: string;
        name: string;
        online: boolean;
        needsUpgrade?: boolean;
      },
      sourceTimestamp: number,
      askedAt: number | null,
    ) => {
      if (raw.kind === "web") return;
      const compositeId = encodeProgramAppId(dev.fingerprint, raw.id);
      if (isRemovedAppEcho(compositeId, askedAt)) return;
      if (seenProgramIds.has(compositeId)) return;
      seenProgramIds.add(compositeId);

      // 实时覆盖只压过早于它的旧数据（较早的 facts 或较早发起的 APP_LIST），
      // 绝不遮蔽之后新读到的真实状态（如启动 3 秒后崩溃）。
      const overlay = liveAppOverlay.get(compositeId);
      let effectiveRaw = raw;
      if (overlay) {
        if (now - overlay.at >= LIVE_OVERLAY_TTL_MS) {
          liveAppOverlay.delete(compositeId);
        } else if (sourceTimestamp < overlay.at) {
          effectiveRaw = overlay.app;
        } else {
          liveAppOverlay.delete(compositeId);
        }
      }
      const sh = effectiveShares.get(
        shareKey("program", effectiveRaw.id, dev.fingerprint),
      );
      views.push(buildProgramAppView(effectiveRaw, dev, sh));
    };

    // 先收在线设备成功返回的实时 APP_LIST（含空列表），再对未拿到实时应答的设备回落 facts。
    for (const [fp, live] of liveByFp.entries()) {
      const dev = deviceByFp.get(fp);
      if (!dev) continue;
      for (const item of live.apps) {
        pushProgram(
          item,
          {
            fingerprint: fp,
            name: deviceDisplayName(dev),
            online: dev.online,
            needsUpgrade: false,
          },
          live.startedAt,
          live.startedAt,
        );
      }
    }

    for (const entry of factsDevices) {
      const dev = deviceByFp.get(entry.fingerprint);
      if (!dev) continue;
      // 在线设备成功应答 APP_LIST（无论是否为空）即以此为准；仅在失败、超时、不支持或离线时回落 facts。
      if (liveByFp.has(entry.fingerprint)) continue;
      for (const item of entry.report?.apps ?? []) {
        pushProgram(
          item,
          {
            fingerprint: dev.fingerprint,
            name: deviceDisplayName(dev),
            online: dev.online,
            needsUpgrade: upgradeFps.has(dev.fingerprint),
          },
          entry.reported_at ?? 0,
          null,
        );
      }
    }

    for (const row of webRows) {
      const sh = effectiveShares.get(shareKey("web", row.sync_id));
      views.push(buildWebAppView(row, sh));
    }

    views.sort((a, b) => {
      const na = a.name.toLowerCase();
      const nb = b.name.toLowerCase();
      if (na !== nb) return na.localeCompare(nb);
      return a.id.localeCompare(b.id);
    });

    if (isLatest) {
      appsById.clear();
      webHtmlById.clear();
      needsUpgradeFingerprints.clear();
      for (const fp of upgradeFps) needsUpgradeFingerprints.add(fp);
      for (const v of views) {
        appsById.set(v.id, v);
        if (v.kind === "web") webHtmlById.set(v.id, v.html ?? "");
      }
    }

    return views;
  }

  const port: ConsoleAppsPort = {
    async listApps(): Promise<AppView[]> {
      const seq = ++listSeq;
      const wantWebSeq = webAppsInvalidationSeq;
      const shouldFetchWebApps =
        webRowsCache === null || loadedWebAppsSeq < wantWebSeq;

      const sharesPromise = api<{ shares?: WireAppShare[] }>("/v1/app-shares")
        .then((res) => ({ ok: true as const, shares: res.shares ?? [] }))
        .catch(() => ({ ok: false as const, shares: [] as WireAppShare[] }));

      const [devices, factsDevices, fetchedWebRows, sharesOutcome] =
        await Promise.all([
          loadDevices(),
          deviceFactsRoster.fresh(),
          shouldFetchWebApps ? fetchWorkspaceWebApps() : Promise.resolve(null),
          sharesPromise,
        ]);

      if (fetchedWebRows !== null && wantWebSeq >= loadedWebAppsSeq) {
        webRowsCache = fetchedWebRows;
        loadedWebAppsSeq = wantWebSeq;
      }
      const webRows = fetchedWebRows ?? webRowsCache ?? [];

      // /v1/app-shares 失败时保留本页上次已知分享态；从未成功拉取过时保持为空（share=undefined），
      // 绝不静默把已分享应用刷成「未分享」。
      let effectiveShares: Map<string, WireAppShare>;
      if (sharesOutcome.ok) {
        effectiveShares = new Map<string, WireAppShare>();
        for (const sh of sharesOutcome.shares) {
          effectiveShares.set(
            shareKey(sh.kind, sh.ref, sh.device_fingerprint ?? ""),
            sh,
          );
        }
        if (seq === listSeq) {
          sharesByKey.clear();
          for (const [k, v] of effectiveShares) sharesByKey.set(k, v);
        }
      } else {
        effectiveShares = new Map(sharesByKey);
      }

      const executionDevices = devices.filter(
        (d) => d.status === 1 && runsSessions(d),
      );
      const deviceByFp = new Map(
        executionDevices.map((d) => [d.fingerprint, d]),
      );

      // 对在线设备并行发起 APP_LIST，保持 15 秒 RPC 超时避免误触发 relayClient 断连计数；
      // 但列表渲染不陪慢设备等到底：手上一有可画的就交出去，未回的设备先用它上次的应答或
      // facts（取较新的），晚到应答在仍为最新请求时补刷该设备行；什么都没有时继续等到预算
      // 用完，不谎报「没有应用」。
      const liveByFp = new Map<
        string,
        { startedAt: number; apps: WireDeviceApp[] }
      >();
      const upgradeFps = new Set<string>();
      const onlineDevices = executionDevices.filter((d) => d.online);
      const pendingFps = new Set(onlineDevices.map((d) => d.fingerprint));
      let delivered = false;
      let graceElapsed = false;
      let deliver = () => {};

      // 这一次还没应答的设备：上次亲口答的若比 facts 新就先用它；失败或不支持的仍回落 facts。
      const answersInHand = () => {
        const merged = new Map(liveByFp);
        for (const fp of pendingFps) {
          const last = lastLiveByFp.get(fp);
          const reportedAt =
            factsDevices.find((d) => d.fingerprint === fp)?.reported_at ?? 0;
          if (last && last.startedAt >= reportedAt) merged.set(fp, last);
        }
        return merged;
      };
      const assemble = (isLatest: boolean) =>
        assembleApps({
          deviceByFp,
          factsDevices,
          webRows,
          effectiveShares,
          liveByFp: answersInHand(),
          upgradeFps,
          isLatest,
        });
      const deliverIfPaintable = () => {
        if (graceElapsed && assemble(false).length > 0) deliver();
      };

      const onDeviceAnswered = () => {
        if (!delivered) {
          deliverIfPaintable();
          return;
        }
        if (seq !== listSeq) return;
        const meta: AppsListMeta = { pendingDeviceFps: new Set(pendingFps) };
        lastListMeta = meta;
        if (!onLateAppsUpdate) return;
        const updated = assembleApps({
          deviceByFp,
          factsDevices,
          webRows: webRowsCache ?? webRows,
          effectiveShares:
            sharesByKey.size > 0 ? new Map(sharesByKey) : effectiveShares,
          liveByFp: answersInHand(),
          upgradeFps,
          isLatest: true,
        });
        onLateAppsUpdate(updated, meta);
      };

      const appListPromises = onlineDevices.map(async (dev) => {
        const startedAt = Date.now();
        try {
          const res = await withRelayClient(
            machineTarget(dev.fingerprint),
            (c) =>
              c.request(
                rpcMethods.appList,
                {},
                { timeoutMs: APP_LIST_TIMEOUT_MS },
              ),
          );
          const list = (res.apps ?? []).map(protoAppToWire);
          const answer = { startedAt, apps: list };
          liveByFp.set(dev.fingerprint, answer);
          const last = lastLiveByFp.get(dev.fingerprint);
          if (!last || last.startedAt <= startedAt) {
            lastLiveByFp.set(dev.fingerprint, answer);
          }
        } catch (err) {
          if (
            err instanceof RelayError &&
            err.code === ERR_CODE_RPC_METHOD_NOT_FOUND
          ) {
            upgradeFps.add(dev.fingerprint);
          }
        } finally {
          pendingFps.delete(dev.fingerprint);
          onDeviceAnswered();
        }
      });

      if (appListPromises.length > 0) {
        const timers: ReturnType<typeof setTimeout>[] = [];
        const after = (ms: number, fn: () => void) => {
          const timer = setTimeout(fn, ms);
          timers.push(timer);
          activeBudgetTimers.add(timer);
        };
        const enough = new Promise<void>((resolve) => {
          deliver = () => {
            delivered = true;
            resolve();
          };
          after(APP_LIST_BUDGET_MS, deliver);
          after(APP_LIST_GRACE_MS, () => {
            graceElapsed = true;
            deliverIfPaintable();
          });
        });
        await Promise.race([Promise.all(appListPromises), enough]);
        for (const timer of timers) {
          clearTimeout(timer);
          activeBudgetTimers.delete(timer);
        }
      }

      if (seq === listSeq) {
        lastListMeta = { pendingDeviceFps: new Set(pendingFps) };
      }

      // 过期响应守卫：较晚发起的 listApps 已开始时，不覆盖更新后的缓存。
      return assemble(seq === listSeq);
    },

    async listAppsOn(deviceFingerprint: string): Promise<AppView[]> {
      const dev = await requireOnlineDevice(deviceFingerprint);
      try {
        const res = await withRelayClient(
          machineTarget(deviceFingerprint),
          (c) =>
            c.request(
              rpcMethods.appList,
              {},
              { timeoutMs: APP_LIST_TIMEOUT_MS },
            ),
        );
        return (res.apps ?? []).map((app) =>
          buildProgramAppView(protoAppToWire(app), {
            fingerprint: deviceFingerprint,
            name: deviceDisplayName(dev),
            online: true,
          }),
        );
      } catch (err) {
        throw toPluginPortError(err, "app");
      }
    },

    async getApp(id: string): Promise<AppView | null> {
      const list = await port.listApps();
      return list.find((a) => a.id === id) ?? null;
    },

    async listDevices(): Promise<PluginDeviceOption[]> {
      const devices = await loadDevices();
      return devices
        .filter((d) => d.status === 1 && runsSessions(d))
        .map((d) => ({
          fingerprint: d.fingerprint,
          name: deviceDisplayName(d),
          kind: d.kind,
          online: d.online,
          needsUpgrade: needsUpgradeFingerprints.has(d.fingerprint),
        }));
    },

    async listAgents(): Promise<AppAgentOption[]> {
      const res = await api<{ agents?: WireAgentItem[] }>(
        "/v1/workspace/agents",
      );
      return (res.agents ?? []).map((a) => ({
        syncId: a.sync_id,
        name: a.name,
        avatarColor: a.avatar_color || undefined,
        iconKey: a.avatar_icon || undefined,
      }));
    },

    async controlApp(id: string, action: AppControlAction): Promise<AppView> {
      const target = resolveTarget(id);
      if (target.kind !== "program") {
        throw new PluginPortError("app_unsupported_kind");
      }
      await requireOnlineDevice(target.deviceFingerprint);
      try {
        const res = await withRelayClient(
          machineTarget(target.deviceFingerprint),
          (c) =>
            c.request(
              rpcMethods.appControl,
              { appId: target.rawAppId, action },
              { timeoutMs: APP_CONTROL_TIMEOUT_MS },
            ),
        );
        if (res.app) {
          return updateProgramCache(target.deviceFingerprint, res.app);
        }
        const refreshed = await port.getApp!(id);
        if (refreshed) return refreshed;
        throw new PluginPortError("app_not_found");
      } catch (err) {
        throw toPluginPortError(err, "app");
      }
    },

    async deleteApp(id: string): Promise<void> {
      const target = resolveTarget(id);
      if (target.kind === "web") {
        try {
          await api("/v1/workspace/web-apps/delete", {
            method: "POST",
            body: JSON.stringify({ sync_id: target.syncId }),
          });
          appsById.delete(target.syncId);
          webHtmlById.delete(target.syncId);
          sharesByKey.delete(shareKey("web", target.syncId));
          if (webRowsCache) {
            webRowsCache = webRowsCache.filter(
              (r) => r.sync_id !== target.syncId,
            );
          }
          webAppsInvalidationSeq += 1;
          return;
        } catch (err) {
          throw toPluginPortError(err, "app");
        }
      }

      await requireOnlineDevice(target.deviceFingerprint);
      try {
        await withRelayClient(machineTarget(target.deviceFingerprint), (c) =>
          c.request(
            rpcMethods.appControl,
            { appId: target.rawAppId, action: "delete" },
            { timeoutMs: APP_CONTROL_TIMEOUT_MS },
          ),
        );
      } catch (err) {
        throw toPluginPortError(err, "app");
      }
      markAppRemoved(
        encodeProgramAppId(target.deviceFingerprint, target.rawAppId),
      );
      appsById.delete(id);
      liveAppOverlay.delete(id);
      const last = lastLiveByFp.get(target.deviceFingerprint);
      if (last) last.apps = last.apps.filter((a) => a.id !== target.rawAppId);

      // 删除程序应用后尽力清理服务端分享记录，不阻断删除成功反馈。
      try {
        const existing = await fetchShareByRef(
          "program",
          target.rawAppId,
          target.deviceFingerprint,
        );
        if (existing && existing.id > 0) {
          await api(`/v1/app-shares/${existing.id}`, { method: "DELETE" });
          sharesByKey.delete(
            shareKey("program", target.rawAppId, target.deviceFingerprint),
          );
        }
      } catch {
        // 忽略分享清理异常，避免覆盖已成功的删除。
      }
    },

    async updateApp(id: string, patch: AppUpdateInput): Promise<AppView> {
      const target = resolveTarget(id);
      if (target.kind !== "program") {
        throw new PluginPortError("app_unsupported_kind");
      }
      await requireOnlineDevice(target.deviceFingerprint);
      const req: {
        appId: string;
        autostart?: boolean;
        config?: Record<string, string>;
        configSet?: boolean;
        access?: { enabled: boolean; agentSyncIds: string[] };
      } = { appId: target.rawAppId };
      if (patch.autostart !== undefined) {
        req.autostart = patch.autostart;
      }
      if (patch.config !== undefined) {
        req.config = patch.config;
        req.configSet = true;
      }
      if (patch.agentAccess !== undefined) {
        req.access = {
          enabled: patch.agentAccess.enabled,
          agentSyncIds: patch.agentAccess.agentSyncIds,
        };
      }
      try {
        const res = await withRelayClient(
          machineTarget(target.deviceFingerprint),
          (c) =>
            c.request(rpcMethods.appUpdate, req, {
              timeoutMs: APP_CONTROL_TIMEOUT_MS,
            }),
        );
        if (res.app) {
          return updateProgramCache(target.deviceFingerprint, res.app);
        }
        const refreshed = await port.getApp!(id);
        if (refreshed) return refreshed;
        throw new PluginPortError("app_not_found");
      } catch (err) {
        throw toPluginPortError(err, "app");
      }
    },

    async setAppSecrets(
      id: string,
      input: { secrets: Record<string, string> },
    ): Promise<void> {
      const target = resolveTarget(id);
      if (target.kind !== "program") {
        throw new PluginPortError("app_unsupported_kind");
      }
      await requireOnlineDevice(target.deviceFingerprint);
      try {
        await withRelayClient(machineTarget(target.deviceFingerprint), (c) =>
          c.request(
            rpcMethods.pluginSetSecrets,
            {
              subject: { kind: "app", id: target.rawAppId },
              values: input.secrets,
              remove: [],
            },
            { timeoutMs: APP_CONTROL_TIMEOUT_MS },
          ),
        );
      } catch (err) {
        throw toPluginPortError(err, "app");
      }
    },

    async getAppLog(id: string): Promise<string> {
      const target = resolveTarget(id);
      if (target.kind !== "program") return "";
      await requireOnlineDevice(target.deviceFingerprint);
      try {
        const res = await withRelayClient(
          machineTarget(target.deviceFingerprint),
          (c) =>
            c.request(
              rpcMethods.appLog,
              { appId: target.rawAppId },
              { timeoutMs: APP_LOG_TIMEOUT_MS },
            ),
        );
        return res.text ?? "";
      } catch (err) {
        throw toPluginPortError(err, "app");
      }
    },

    async listAppSessions(id: string): Promise<AppStartedSessionView[]> {
      const target = resolveTarget(id);
      if (target.kind !== "program") return [];
      await requireOnlineDevice(target.deviceFingerprint);
      try {
        const res = await withRelayClient(
          machineTarget(target.deviceFingerprint),
          (c) =>
            c.request(
              rpcMethods.appSessions,
              { appId: target.rawAppId },
              { timeoutMs: APP_LOG_TIMEOUT_MS },
            ),
        );
        return (res.sessions ?? []).map((item) => {
          const state = APP_SESSION_STATES.find((s) => s === item.state);
          const startedAt = Number(item.createdAt ?? 0);
          return {
            conversationId: item.conversationId,
            title: item.title,
            ...(item.agentSyncId ? { agentSyncId: item.agentSyncId } : {}),
            ...(item.agentName ? { agentName: item.agentName } : {}),
            ...(state ? { state } : {}),
            ...(startedAt > 0 ? { updatedAt: startedAt } : {}),
          };
        });
      } catch (err) {
        throw toPluginPortError(err, "app");
      }
    },

    async answerAgentAccess(
      id: string,
      input: { allow: boolean; agentSyncIds: string[] },
    ): Promise<AppView> {
      const target = resolveTarget(id);
      if (target.kind !== "program") {
        throw new PluginPortError("app_unsupported_kind");
      }
      await requireOnlineDevice(target.deviceFingerprint);
      try {
        const res = await withRelayClient(
          machineTarget(target.deviceFingerprint),
          (c) =>
            c.request(
              rpcMethods.appAgentAnswer,
              {
                appId: target.rawAppId,
                allow: input.allow,
                agentSyncIds: input.allow ? input.agentSyncIds : [],
              },
              { timeoutMs: APP_CONTROL_TIMEOUT_MS },
            ),
        );
        if (res.app) {
          return updateProgramCache(target.deviceFingerprint, res.app);
        }
        const refreshed = await port.getApp!(id);
        if (refreshed) return refreshed;
        throw new PluginPortError("app_not_found");
      } catch (err) {
        throw toPluginPortError(err, "app");
      }
    },

    async resolveProgramOpenUrl(id: string): Promise<string> {
      const target = resolveTarget(id);
      if (target.kind !== "program") {
        throw new PluginPortError("app_unsupported_kind");
      }
      const device = await requireOnlineDevice(target.deviceFingerprint);
      let openRes: { mappingId: bigint; localPort: number; path: string };
      try {
        openRes = await withRelayClient(
          machineTarget(target.deviceFingerprint),
          (c) =>
            c.request(
              rpcMethods.appOpen,
              { appId: target.rawAppId },
              { timeoutMs: APP_OPEN_TIMEOUT_MS },
            ),
        );
      } catch (err) {
        throw toPluginPortError(err, "app");
      }
      const mappingId = Number(openRes.mappingId);
      if (!Number.isFinite(mappingId) || mappingId <= 0) {
        throw new PluginPortError("app_failed");
      }
      const link = await allocatePortForwardLink(device.id, String(mappingId));
      return joinAppOpenUrl(link.url, openRes.path);
    },

    async getAppShare(id: string): Promise<AppShareView> {
      const target = resolveTarget(id);
      const kind = target.kind;
      const ref = kind === "web" ? target.syncId : target.rawAppId;
      const fp = kind === "program" ? target.deviceFingerprint : "";
      const webHTML =
        kind === "web" ? (webHtmlById.get(target.syncId) ?? "") : "";
      try {
        const sh = await fetchShareByRef(kind, ref, fp);
        return shareToView(sh, webHTML);
      } catch (err) {
        if (
          err instanceof ApiError &&
          err.code === APP_SHARE_CODES.AppShareDomainNotConfigured
        ) {
          return domainUnavailableShareView();
        }
        throw toPluginPortError(err, "share");
      }
    },

    async updateAppShare(
      id: string,
      input: AppShareUpdateInput,
    ): Promise<AppShareView> {
      const target = resolveTarget(id);
      const kind = target.kind;
      const ref = kind === "web" ? target.syncId : target.rawAppId;
      const fp = kind === "program" ? target.deviceFingerprint : "";
      const app = target.app ?? (await port.getApp!(id)) ?? undefined;
      const title = app?.name ?? ref;
      const webHTML =
        kind === "web"
          ? (app?.html ?? webHtmlById.get(target.syncId) ?? "")
          : "";
      const visitorAware = Boolean(app?.visitorAware);
      const usesAgents = Boolean(app?.usesAgents || app?.agentAccess?.enabled);

      if (
        input.enabled &&
        kind === "program" &&
        !visitorAware &&
        usesAgents &&
        !input.visitorRiskAcknowledged
      ) {
        throw new PluginPortError(
          "share_agent_ack_required",
          "visitor risk acknowledgement required",
        );
      }

      // 程序应用开启分享前必须经 APP_OPEN 拿到设备真实端口转发映射 ID，绝不自造。
      let mappingId = 0;
      if (input.enabled && kind === "program") {
        await requireOnlineDevice(fp);
        try {
          const openRes = await withRelayClient(machineTarget(fp), (c) =>
            c.request(
              rpcMethods.appOpen,
              { appId: ref },
              { timeoutMs: APP_OPEN_TIMEOUT_MS },
            ),
          );
          mappingId = Number(openRes.mappingId);
        } catch (err) {
          throw toPluginPortError(err, "app");
        }
        if (!Number.isFinite(mappingId) || mappingId <= 0) {
          throw new PluginPortError("app_failed");
        }
      }

      let existing: WireAppShare | null;
      try {
        existing = await fetchShareByRef(kind, ref, fp);
      } catch (err) {
        if (
          err instanceof ApiError &&
          err.code === APP_SHARE_CODES.AppShareDomainNotConfigured
        ) {
          return domainUnavailableShareView();
        }
        throw toPluginPortError(err, "share");
      }

      try {
        let updated: WireAppShare;
        if (!existing) {
          if (!input.enabled) {
            return shareToView(null, webHTML);
          }
          const res = await api<{ share: WireAppShare }>("/v1/app-shares", {
            method: "POST",
            body: JSON.stringify({
              kind,
              ref,
              device_fingerprint: fp,
              mapping_id: mappingId,
              title,
              password: input.password ?? "",
              expiry: shareExpiryToServer(input.expiry),
              visitor_aware: visitorAware,
              uses_agents: usesAgents,
              agent_ack: Boolean(input.visitorRiskAcknowledged),
              html: kind === "web" ? webHTML : "",
            }),
          });
          updated = res.share;
        } else {
          const body: Record<string, unknown> = {
            status: input.enabled ? "on" : "off",
            title,
            visitor_aware: visitorAware,
            uses_agents: usesAgents,
          };
          if (input.password !== undefined) {
            body.password = input.password;
          }
          if (input.expiry) {
            const nowMs = Date.now();
            const isOn = existing.status === "on";
            const isExpired =
              existing.expires_at > 0 && existing.expires_at <= nowMs;
            const derived = shareExpiryFromServer(existing.expires_at, nowMs);
            if (!isOn || isExpired || input.expiry !== derived) {
              body.expiry = shareExpiryToServer(input.expiry);
            }
          }
          if (input.enabled && kind === "program") {
            body.mapping_id = mappingId;
            body.agent_ack = Boolean(input.visitorRiskAcknowledged);
          }
          if (input.enabled && kind === "web") {
            body.html = webHTML;
          }
          const res = await api<{ share: WireAppShare }>(
            `/v1/app-shares/${existing.id}`,
            {
              method: "PATCH",
              body: JSON.stringify(body),
            },
          );
          updated = res.share;
        }
        sharesByKey.set(shareKey(kind, ref, fp), updated);
        return shareToView(updated, webHTML);
      } catch (err) {
        if (
          err instanceof ApiError &&
          err.code === APP_SHARE_CODES.AppShareDomainNotConfigured
        ) {
          return domainUnavailableShareView();
        }
        throw toPluginPortError(err, "share");
      }
    },

    async rotateAppShare(id: string): Promise<AppShareView> {
      const target = resolveTarget(id);
      const kind = target.kind;
      const ref = kind === "web" ? target.syncId : target.rawAppId;
      const fp = kind === "program" ? target.deviceFingerprint : "";
      const webHTML =
        kind === "web" ? (webHtmlById.get(target.syncId) ?? "") : "";
      try {
        const existing = await fetchShareByRef(kind, ref, fp);
        if (!existing) throw new PluginPortError("share_not_found");
        const res = await api<{ share: WireAppShare }>(
          `/v1/app-shares/${existing.id}`,
          {
            method: "PATCH",
            body: JSON.stringify({ rotate_prefix: true }),
          },
        );
        sharesByKey.set(shareKey(kind, ref, fp), res.share);
        return shareToView(res.share, webHTML);
      } catch (err) {
        if (
          err instanceof ApiError &&
          err.code === APP_SHARE_CODES.AppShareDomainNotConfigured
        ) {
          return domainUnavailableShareView();
        }
        throw toPluginPortError(err, "share");
      }
    },

    async refreshWebAppShare(id: string): Promise<AppShareView> {
      const target = resolveTarget(id);
      if (target.kind !== "web") {
        throw new PluginPortError("app_unsupported_kind");
      }
      let webHTML = webHtmlById.get(target.syncId);
      if (webHTML === undefined) {
        const rows = await fetchWorkspaceWebApps();
        const found = rows.find((r) => r.sync_id === target.syncId);
        webHTML = found?.payload.html ?? "";
        webHtmlById.set(target.syncId, webHTML);
      }
      try {
        const existing = await fetchShareByRef("web", target.syncId, "");
        if (!existing) throw new PluginPortError("share_not_found");
        const res = await api<{ share: WireAppShare }>(
          `/v1/app-shares/${existing.id}/content`,
          {
            method: "PUT",
            body: JSON.stringify({ html: webHTML }),
          },
        );
        sharesByKey.set(shareKey("web", target.syncId), res.share);
        return shareToView(res.share, webHTML);
      } catch (err) {
        throw toPluginPortError(err, "share");
      }
    },

    openMarket: options.openMarket,
    createWithAgent: options.createWithAgent,
    openSession: options.openSession,
    fillComposerFromApp: options.fillComposerFromApp,
    openExternalUrl: options.openExternalUrl,

    invalidateWebApps(): void {
      webAppsInvalidationSeq += 1;
    },

    getLastListMeta(): AppsListMeta {
      return lastListMeta;
    },

    setOnLateAppsUpdate(
      cb: ((apps: AppView[], meta: AppsListMeta) => void) | null,
    ): void {
      onLateAppsUpdate = cb;
    },

    dispose(): void {
      onLateAppsUpdate = null;
      lastListMeta = { pendingDeviceFps: new Set() };
      for (const timer of activeBudgetTimers) {
        clearTimeout(timer);
      }
      activeBudgetTimers.clear();
      liveAppOverlay.clear();
      appsById.clear();
      webHtmlById.clear();
      sharesByKey.clear();
      webRowsCache = null;
      lastLiveByFp.clear();
      loadedWebAppsSeq = 0;
      webAppsInvalidationSeq = 1;
    },
  };

  return port;
}

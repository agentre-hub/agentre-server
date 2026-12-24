/**
 * 控制台插件页与市场视图的宿主端口适配器（实现 `@agentre-hub/agentre-ui` 的 `PluginsPort`）。
 *
 * - 插件与自定义来源定义走账号工作区 API（`/v1/workspace/plugins*`、`/v1/workspace/plugin-sources*`）；
 * - 各设备状态合并服务端设备情况（`/v1/devices/facts`）与操作后的实时回包，只展示账号已同步插件，
 *   绝不暴露其他设备的「仅此设备」插件；
 * - 密钥、OAuth、重试、日志、绑定、自定义目录与应用安装经中继发往对应在线设备，按操作形态
 *   显式传入 `timeoutMs`，避免耗时操作触发默认 30 秒超时并导致连接误判死亡；
 * - 故意不提供 `pickDirectory`，让共享添加弹窗自动隐藏「本地目录」来源。
 */
import {
  encodeProgramAppId,
  type AddPluginInput,
  type MarketCatalogItemView,
  type MarketCatalogResult,
  type MarketSourceView,
  type PluginAgentOption,
  type PluginBindStartResult,
  type PluginBindStatusResult,
  type PluginCallbackCapability,
  type PluginConfigFieldSpec,
  type PluginConfigFieldType,
  type PluginDeviceOption,
  type PluginDeviceStateView,
  type PluginDeviceStatus,
  type PluginErrorCode,
  type PluginEventKind,
  type PluginInspectPreview,
  type PluginInstallMarketInput,
  type PluginLinkView,
  type PluginManifestView,
  type PluginOAuthStartResult,
  type PluginOriginView,
  type PluginPatchInput,
  type PluginPlacementMode,
  type PluginPlacementView,
  type PluginServerSummary,
  type PluginSourceType,
  type PluginToolMode,
  type PluginToolView,
  type PluginUpdateAvailableView,
  type PluginUpdateDiffChange,
  type PluginView,
  type PluginsPort,
} from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";
import { toast } from "sonner";

import i18n from "@/i18n";
import { api, ApiError } from "@/lib/api";
import {
  deviceDisplayName,
  deviceRoster,
  machineLabelLookup,
  runsSessions,
  type DeviceItem,
} from "@/lib/devices";
import { PLUGIN_CODES } from "@/lib/errorCodes";
import {
  ERR_CODE_PLUGIN_NOT_FOUND,
  PluginPortError,
  toPluginPortError,
} from "@/lib/pluginRpcErrors";
import {
  ClaimConflictError,
  PreviewStaleError,
  computeLocalClaimConflicts,
  conflictsCoveredByReplace,
  createServerPluginInstallClient,
  extractManifestUIFiles,
  isMissingRootManifestError,
  isPreviewStaleError,
  isSourceRefusedOrUnavailableError,
  isUIOnlyManifest,
  mapPluginUIServerError,
  previewHasUnshownCapabilities,
  updatePreviewHasUnshownChanges,
  wireClaimConflictsToView,
  wireManifestUIToView,
  wirePluginChangesToDiff,
  type WirePluginClaimConflict,
  type WirePluginManifestUI,
  type WireServerPreview,
  type WireServerSourceRef,
} from "@/lib/pluginsPortServerInstall";
import { RelayError } from "@/lib/relayClient";
import { withRelayClient } from "@/lib/relayClientPool";
import { machineTarget } from "@/lib/relayTarget";
import {
  PLUGIN_OAUTH_CALLBACK_PATH,
  registerPendingPluginOAuthResponder,
  savePendingPluginOAuth,
} from "@/pages/pluginOAuthPending";

export const OFFICIAL_SOURCE_SYNC_ID = "__official__";
export const OFFICIAL_SOURCE_URL = "https://github.com/agentre-hub/extensions";

/** 设备侧可能较耗时的操作显式放宽超时，避免误触中继默认 30 秒超时导致断连。 */
export const PLUGIN_RETRY_TIMEOUT_MS = 120_000;
export const PLUGIN_CATALOG_TIMEOUT_MS = 120_000;
export const PLUGIN_OAUTH_START_TIMEOUT_MS = 90_000;
export const PLUGIN_APP_INSTALL_TIMEOUT_MS = 600_000;
export const PLUGIN_DEVICE_ACTION_TIMEOUT_MS = 60_000;

/** 新建插件后等待设备异步拉取快照再下发密钥的总重试预算与短暂停顿序列。 */
const SECRET_PROPAGATION_BUDGET_MS = 15_000;
const SECRET_PROPAGATION_DELAYS_MS = [500, 1000, 1500, 2000];

/** 与桌面端 `backendSupportsPlugins` 对齐：支持 MCP 注入的后端列表（含 Antigravity ACP）。 */
const SUPPORTED_PLUGIN_RUNTIMES = new Set([
  "",
  "claudecode",
  "codex",
  "piagent",
  "acp",
  "antigravity",
]);

interface WirePluginConfigHeader {
  name: string;
  prefix?: string;
}

interface WirePluginConfigItem {
  key: string;
  title?: string;
  description?: string;
  type?: string;
  options?: string[];
  secret?: boolean;
  required?: boolean;
  default?: string;
  header?: WirePluginConfigHeader;
}

interface WirePluginManifestServer {
  name: string;
  type: "stdio" | "http";
  command?: string;
  args?: string[];
  url?: string;
  env_keys?: string[];
  header_keys?: string[];
}

interface WirePluginManifest {
  display_name?: string;
  icon?: string;
  publisher?: string;
  categories?: string[];
  placement?: string;
  servers?: WirePluginManifestServer[];
  config?: WirePluginConfigItem[];
  events?: string[];
  event_body?: boolean;
  callbacks?: string[];
  domains?: string[];
  permissions?: string[];
  skills?: string[];
  oauth?: boolean;
  homepage?: string;
  bot_handle?: string;
  ui?: WirePluginManifestUI;
}

interface WirePluginSourceRef {
  type: string;
  url?: string;
  ref?: string;
  commit?: string;
  path?: string;
  archive?: string;
  sha256?: string;
  source_sync_id?: string;
}

interface WirePluginLink {
  events?: Record<string, boolean>;
  include_body?: boolean;
  can: {
    reply: boolean;
    approve: boolean;
    create: boolean;
  };
  create_agent_sync_ids?: string[];
  default_agent_sync_id?: string;
  people?: Array<{
    external_id: string;
    name: string;
    bound_at: number;
  }>;
}

interface WirePluginPayload {
  key: string;
  name: string;
  version?: string;
  description?: string;
  icon?: string;
  enabled: boolean;
  source: WirePluginSourceRef;
  manifest: WirePluginManifest;
  config?: Record<string, string>;
  placement: {
    mode: string;
    device_fingerprint?: string;
  };
  tool_modes?: Record<string, string>;
  agent_sync_ids?: string[];
  auto_grant?: boolean;
  excluded_agent_sync_ids?: string[];
  link?: WirePluginLink;
}

interface WorkspacePluginRow {
  sync_id: string;
  version: number;
  updated_at: number;
  payload: WirePluginPayload;
}

interface WorkspacePluginSourceRow {
  sync_id: string;
  version: number;
  updated_at: number;
  payload: {
    name: string;
    url: string;
    ref?: string;
  };
}

interface DeviceFactPluginTool {
  name: string;
  title?: string;
  description?: string;
  read_only?: boolean;
  hidden?: boolean;
}

interface DeviceFactPlugin {
  sync_id: string;
  key: string;
  version?: string;
  state: string;
  reason?: string;
  missing_config?: string[];
  secrets_set?: string[];
  account?: string;
  tools?: DeviceFactPluginTool[];
}

interface DeviceFactsEntry {
  device_id: number;
  fingerprint: string;
  name: string;
  kind: string;
  reported: boolean;
  reported_at?: number;
  report?: {
    collected_at?: number;
    plugins?: DeviceFactPlugin[];
  } | null;
}

interface DeviceFactsSnapshot {
  reportedAt: number;
  plugins: Map<string, DeviceFactPlugin>;
}

interface LiveDeviceOverlayEntry {
  at: number;
  state: Partial<DeviceFactPlugin>;
  /** 仅来自 setSecrets（响应只带已设置的键名）时，合并阶段按最新 secrets_set 移除已满足的缺项。 */
  secretsOnly?: boolean;
}

interface RawCatalogEntry {
  id: string;
  kind?: string;
  name?: string;
  display_name?: string;
  description?: string;
  version?: string;
  publisher?: string;
  homepage?: string;
  categories?: string[];
  icon?: string;
  path?: string;
  archive?: string;
  sha256?: string;
  manifest?: WirePluginManifest;
  app_kind?: string;
  run?: string[];
  config?: WirePluginConfigItem[];
  uses_agents?: boolean;
}

interface RawCatalogDoc {
  commit?: string;
  fetched_at?: number;
  plugins?: RawCatalogEntry[];
  apps?: RawCatalogEntry[];
}

interface OfficialCatalogResponse {
  catalog?: RawCatalogDoc;
  fetchedAt?: number;
  error?: string;
}

interface SourceCatalogResponse {
  catalog?: RawCatalogDoc;
  fetchedAt?: number;
  error?: string;
}

interface OrgAgentRow {
  sync_id: string;
  name: string;
  avatar_color?: string;
  avatar_icon?: string;
  effective_engine?: {
    sync_id?: string;
    name?: string;
    runtime?: string;
  };
}

interface CachedSourceCatalog {
  doc: RawCatalogDoc;
  fetchedAt: number;
  url: string;
}

interface SourceStatus {
  fetchedAt?: number;
  stale?: boolean;
  error?: string;
  errorCode?: string;
}

interface CachedInspectEntry {
  url: string;
  ref: string;
  path: string;
  commit: string;
  entry: RawCatalogEntry;
  manifest: WirePluginManifest;
}

interface NormalizedGitPlugin {
  key: string;
  name: string;
  version: string;
  description?: string;
  icon?: string;
  publisher?: string;
  manifest: WirePluginManifest;
  source: WirePluginSourceRef;
  conflicts?: WirePluginClaimConflict[];
}

/** 等用户同意替换的预览；对话框此后显示的东西变了（basis 不同）就要重新预览。 */
interface PendingPreview {
  basis: string;
  preview: WireServerPreview<WirePluginManifest>;
}

interface PreviewedUpdateOverride extends PreviewedCatalogOverride {
  /** 预检时那一行的同步版本；行变过（例如别的设备已更新）就不再适用。 */
  rowVersion: number;
}

interface PreviewedCatalogOverride {
  /** 预检时目录里的那一条（catalogBasis）；目录发布了别的版本就不再适用。 */
  basis: string;
  version: string;
  commit?: string;
  manifest: WirePluginManifest;
  changes?: PluginUpdateDiffChange[];
  conflicts?: ReturnType<typeof wireClaimConflictsToView>;
}

export interface ConsolePluginsPortOptions {
  /** 官方来源显示名称（支持随语言切换）。 */
  getOfficialSourceName?: () => string;
  onOpenApp?: (appId: string) => void;
  openExternalUrl?: (url: string) => void;
}

export interface ConsolePluginsPort extends PluginsPort {
  /** 释放挂起的 OAuth BroadcastChannel 应答监听。 */
  dispose(): void;
  /** 回调页完成后清理对应 state 的应答监听并让设备实时覆层失效。 */
  applyOAuthCompletion(state: string): void;
}

function isSafeHttpUrl(raw?: string): boolean {
  if (!raw) return false;
  try {
    const u = new URL(raw);
    return u.protocol === "http:" || u.protocol === "https:";
  } catch {
    return false;
  }
}

function normalizeUrlForCompare(raw?: string): string {
  return (raw ?? "")
    .trim()
    .replace(/\.git$/i, "")
    .replace(/\/+$/, "")
    .toLowerCase();
}

function normalizeSubPath(raw?: string): string {
  return (raw ?? "").trim().replace(/^\/+|\/+$/g, "");
}

/**
 * 判断市场目录条目是否属于已安装插件的同一来源：
 * - 插件记录了 source_sync_id 时，只认同一个 source_sync_id；
 * - 否则按规范化仓库地址 + 子目录路径匹配。
 */
function isSamePluginSource(
  row: WorkspacePluginRow,
  sourceSyncId: string,
  sourceUrl: string,
  entryPath?: string,
): boolean {
  const src = row.payload.source;
  if (src.type !== "git" && src.type !== "index") return false;
  if (src.source_sync_id) {
    if (src.source_sync_id !== sourceSyncId) return false;
    if (src.path && entryPath) {
      return normalizeSubPath(src.path) === normalizeSubPath(entryPath);
    }
    return true;
  }
  const rowUrl = normalizeUrlForCompare(src.url);
  const candUrl = normalizeUrlForCompare(sourceUrl);
  if (!rowUrl || rowUrl !== candUrl) return false;
  return normalizeSubPath(src.path) === normalizeSubPath(entryPath);
}

/** 从设备上报的原始错误串中提取缺失的运行时命令名（对齐桌面端 extractMissingCommand）。 */
function extractMissingCommand(reason: string): string | undefined {
  const lower = reason.toLowerCase();
  for (const prefix of ["missing runtime:", "command not found:"]) {
    const idx = lower.indexOf(prefix);
    if (idx >= 0) {
      const rest = reason.slice(idx + prefix.length).trim();
      const first = rest.split(/\s+/)[0]?.replace(/^["']|["']$/g, "");
      if (first) return first;
    }
  }
  const execIdx = reason.indexOf('exec: "');
  if (execIdx >= 0) {
    const rest = reason.slice(execIdx + 'exec: "'.length);
    const end = rest.indexOf('"');
    if (end > 0) return rest.slice(0, end);
  }
  return undefined;
}

/**
 * 将设备上报的状态与诊断原文映射为共享包 `PluginErrorText` 识别的稳定 reasonCode 与 missingCommand
 * （对齐桌面端 `ReasonCodeForStatus`，输出共享包 `PluginErrorCode` / `"starting"`）。
 */
function mapDeviceStatusReason(
  state: PluginDeviceStatus,
  reason: string | undefined,
  online: boolean,
): { reasonCode?: string; missingCommand?: string } {
  if (!online) return { reasonCode: "device_offline" };
  const r = (reason ?? "").trim();
  const lower = r.toLowerCase();

  switch (state) {
    case "ready":
      return {};
    case "needs_config":
      return { reasonCode: "needs_config" };
    case "needs_login":
      if (lower.includes("expired") || lower.includes("timeout")) {
        return { reasonCode: "oauth_timeout" };
      }
      if (lower.includes("denied") || lower.includes("cancel")) {
        return { reasonCode: "oauth_denied" };
      }
      return { reasonCode: "needs_login" };
    case "missing_runtime":
      return {
        reasonCode: "missing_runtime",
        missingCommand: extractMissingCommand(r),
      };
    case "stopped":
      if (lower === "starting") return { reasonCode: "starting" };
      return {};
    case "failed": {
      if (
        lower.includes("missing runtime") ||
        lower.includes("executable file not found") ||
        lower.includes("command not found") ||
        lower.includes("enoent")
      ) {
        return {
          reasonCode: "missing_runtime",
          missingCommand: extractMissingCommand(r),
        };
      }
      if (
        lower.includes("gave_up") ||
        lower.includes("gave up") ||
        lower.includes("crash") ||
        lower.includes("4 times")
      ) {
        return { reasonCode: "crash_loop" };
      }
      if (
        lower.includes("path traversal") ||
        lower.includes("escapes root") ||
        lower.includes("escapes repository") ||
        lower.includes("outside plugin") ||
        lower.includes("unsafe entry")
      ) {
        return { reasonCode: "path_traversal" };
      }
      if (lower.includes("checksum") || lower.includes("sha256")) {
        return { reasonCode: "checksum_mismatch" };
      }
      if (lower.includes("manifest") || lower.includes("plugin.json")) {
        return { reasonCode: "manifest_invalid" };
      }
      if (lower.includes("oauth")) {
        if (lower.includes("expired") || lower.includes("timeout")) {
          return { reasonCode: "oauth_timeout" };
        }
        if (lower.includes("denied") || lower.includes("cancel")) {
          return { reasonCode: "oauth_denied" };
        }
        return { reasonCode: "needs_login" };
      }
      if (
        lower.includes("unavailable") ||
        lower.includes("not connected") ||
        lower.includes("server closed") ||
        lower.includes("connection refused") ||
        lower.includes("econnrefused") ||
        lower.includes("timed out") ||
        lower.includes("timeout") ||
        lower.includes("dial tcp") ||
        lower.includes("fetch failed")
      ) {
        return { reasonCode: "connect_failed" };
      }
      return { reasonCode: "plugin_failed" };
    }
    default:
      return {};
  }
}

function mergeMapDiff<T>(
  base: Record<string, T> | undefined,
  patched: Record<string, T>,
  latest: Record<string, T> | undefined,
): Record<string, T> {
  const b = base ?? {};
  const merged: Record<string, T> = { ...(latest ?? {}) };
  for (const key of Object.keys(patched)) {
    if (patched[key] !== b[key]) {
      merged[key] = patched[key];
    }
  }
  for (const key of Object.keys(b)) {
    if (!(key in patched)) {
      delete merged[key];
    }
  }
  return merged;
}

function mergeListDiff(
  base: readonly string[] | undefined,
  patched: readonly string[],
  latest: readonly string[] | undefined,
): string[] {
  const baseSet = new Set(base ?? []);
  const patchedSet = new Set(patched);
  const removed = new Set<string>();
  for (const id of baseSet) {
    if (!patchedSet.has(id)) removed.add(id);
  }
  const added = patched.filter((id) => !baseSet.has(id));
  const out = (latest ?? []).filter((id) => !removed.has(id));
  const outSet = new Set(out);
  for (const id of added) {
    if (!outSet.has(id)) {
      out.push(id);
      outSet.add(id);
    }
  }
  return out;
}

function mergeLinkDiff(
  base: PluginLinkView | undefined,
  patched: PluginLinkView,
  latest: PluginLinkView | undefined,
): PluginLinkView {
  const target: PluginLinkView = latest
    ? {
        events: { ...latest.events },
        includeBody: latest.includeBody,
        can: { ...latest.can },
        createAgentSyncIds: [...latest.createAgentSyncIds],
        defaultAgentSyncId: latest.defaultAgentSyncId,
        people: [...latest.people],
      }
    : {
        events: {},
        includeBody: false,
        can: { reply: false, approve: false, create: false },
        createAgentSyncIds: [],
        people: [],
      };

  target.events = mergeMapDiff(
    base?.events as Record<string, boolean> | undefined,
    patched.events as Record<string, boolean>,
    target.events as Record<string, boolean>,
  );
  if (patched.includeBody !== base?.includeBody) {
    target.includeBody = patched.includeBody;
  }
  if (patched.can.reply !== base?.can.reply) {
    target.can.reply = patched.can.reply;
  }
  if (patched.can.approve !== base?.can.approve) {
    target.can.approve = patched.can.approve;
  }
  if (patched.can.create !== base?.can.create) {
    target.can.create = patched.can.create;
  }
  target.createAgentSyncIds = mergeListDiff(
    base?.createAgentSyncIds,
    patched.createAgentSyncIds,
    target.createAgentSyncIds,
  );
  if (patched.defaultAgentSyncId !== base?.defaultAgentSyncId) {
    target.defaultAgentSyncId = patched.defaultAgentSyncId;
  }
  if (base?.people) {
    const patchedPeopleIds = new Set(patched.people.map((p) => p.externalId));
    const removedIds = new Set(
      base.people
        .map((p) => p.externalId)
        .filter((id) => !patchedPeopleIds.has(id)),
    );
    if (removedIds.size > 0) {
      target.people = target.people.filter(
        (p) => !removedIds.has(p.externalId),
      );
    }
  }
  return target;
}

function sleepMs(ms: number): Promise<void> {
  return new Promise((resolve) => {
    setTimeout(resolve, ms);
  });
}

function isOfficialUrl(url?: string): boolean {
  return (
    normalizeUrlForCompare(url) === normalizeUrlForCompare(OFFICIAL_SOURCE_URL)
  );
}

function slugifyPluginKey(name: string): string {
  const base = name
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "");
  return base.slice(0, 48).replace(/-+$/g, "");
}

function headerSecretConfigKey(headerName: string): string {
  const norm = headerName
    .trim()
    .toUpperCase()
    .replace(/[^A-Z0-9]+/g, "_")
    .replace(/^_+|_+$/g, "");
  return `HEADER_${norm || "VALUE"}`;
}

function splitCommandLine(cmd: string): string[] {
  const parts: string[] = [];
  let cur = "";
  let quote: "'" | '"' | null = null;
  let escape = false;
  for (const ch of cmd.trim()) {
    if (escape) {
      cur += ch;
      escape = false;
      continue;
    }
    if (ch === "\\" && quote !== "'") {
      escape = true;
      continue;
    }
    if (quote) {
      if (ch === quote) quote = null;
      else cur += ch;
      continue;
    }
    if (ch === "'" || ch === '"') {
      quote = ch;
      continue;
    }
    if (/\s/.test(ch)) {
      if (cur.length > 0) {
        parts.push(cur);
        cur = "";
      }
      continue;
    }
    cur += ch;
  }
  if (cur.length > 0) parts.push(cur);
  return parts;
}

function summarizeServers(
  servers?: WirePluginManifestServer[],
): string | undefined {
  if (!servers || servers.length === 0) return undefined;
  const parts = servers
    .map((s) => {
      if (s.type === "http" && s.url) return s.url;
      if (s.type === "stdio" && s.command) {
        return [s.command, ...(s.args ?? [])].join(" ").trim();
      }
      return s.name;
    })
    .filter(Boolean);
  return parts.length > 0 ? parts.join(" · ") : undefined;
}

function hasStdioServer(servers?: WirePluginManifestServer[]): boolean {
  return Boolean(servers?.some((s) => s.type === "stdio"));
}

function manifestRequiresDevice(manifest: WirePluginManifest): boolean {
  return (
    manifest.placement === "device" ||
    Boolean(manifest.events && manifest.events.length > 0) ||
    Boolean(manifest.callbacks && manifest.callbacks.length > 0)
  );
}

function defaultLinkForManifest(
  manifest: WirePluginManifest,
): WirePluginLink | undefined {
  const hasEvents = Boolean(manifest.events && manifest.events.length > 0);
  const hasCallbacks = Boolean(
    manifest.callbacks && manifest.callbacks.length > 0,
  );
  if (!hasEvents && !hasCallbacks) return undefined;
  const events: Record<string, boolean> = {};
  for (const ev of manifest.events ?? []) {
    events[ev] = true;
  }
  const cbSet = new Set(manifest.callbacks ?? []);
  return {
    events,
    include_body: Boolean(manifest.event_body),
    can: {
      reply: cbSet.has("reply"),
      approve: cbSet.has("approve"),
      create: false,
    },
    create_agent_sync_ids: [],
    people: [],
  };
}

function toConfigFieldType(raw?: string): PluginConfigFieldType {
  switch (raw) {
    case "number":
    case "boolean":
    case "select":
      return raw;
    default:
      return "string";
  }
}

function toPluginEventKinds(raw?: string[]): PluginEventKind[] | undefined {
  if (!raw || raw.length === 0) return undefined;
  const valid = new Set<PluginEventKind>([
    "turn.ended",
    "session.waiting",
    "session.failed",
    "app.stopped",
  ]);
  const out = raw.filter((v): v is PluginEventKind =>
    valid.has(v as PluginEventKind),
  );
  return out.length > 0 ? out : undefined;
}

function toCallbackCapabilities(
  raw?: string[],
): PluginCallbackCapability[] | undefined {
  if (!raw || raw.length === 0) return undefined;
  const valid = new Set<PluginCallbackCapability>([
    "reply",
    "approve",
    "create",
  ]);
  const out = raw.filter((v): v is PluginCallbackCapability =>
    valid.has(v as PluginCallbackCapability),
  );
  return out.length > 0 ? out : undefined;
}

function toDeviceStatus(raw?: string): PluginDeviceStatus {
  switch (raw) {
    case "ready":
    case "needs_config":
    case "needs_login":
    case "missing_runtime":
    case "failed":
    case "stopped":
    case "offline":
      return raw;
    default:
      return "stopped";
  }
}

function toSourceType(raw?: string): PluginSourceType {
  switch (raw) {
    case "remote":
    case "command":
    case "git":
    case "index":
      return raw;
    default:
      return "git";
  }
}

function wireManifestToView(m?: WirePluginManifest): PluginManifestView {
  if (!m) return {};
  const servers: PluginServerSummary[] | undefined = m.servers?.map((s) => ({
    name: s.name,
    type: s.type,
    command: s.command,
    args: s.args,
    url: s.url,
  }));
  const config: PluginConfigFieldSpec[] | undefined = m.config?.map((c) => ({
    key: c.key,
    title: c.title || c.key,
    description: c.description,
    type: toConfigFieldType(c.type),
    options: c.options,
    secret: c.secret,
    required: c.required,
    default: c.default,
    header: c.header
      ? { name: c.header.name, prefix: c.header.prefix }
      : undefined,
  }));
  const placement: PluginPlacementMode | undefined =
    m.placement === "device" || m.placement === "session"
      ? m.placement
      : undefined;
  return {
    displayName: m.display_name,
    icon: m.icon,
    publisher: m.publisher,
    categories: m.categories,
    placement,
    permissions: m.permissions,
    domains: m.domains,
    config,
    events: toPluginEventKinds(m.events),
    eventBody: m.event_body,
    callbacks: toCallbackCapabilities(m.callbacks),
    servers,
    skills: m.skills?.length ? [...m.skills] : undefined,
    oauth: m.oauth,
    homepage: m.homepage,
    botHandle: m.bot_handle,
    ui: wireManifestUIToView(m.ui),
  };
}

function wireLinkToView(link?: WirePluginLink): PluginLinkView | undefined {
  if (!link) return undefined;
  const events: Partial<Record<PluginEventKind, boolean>> = {};
  for (const [k, v] of Object.entries(link.events ?? {})) {
    if (
      k === "turn.ended" ||
      k === "session.waiting" ||
      k === "session.failed" ||
      k === "app.stopped"
    ) {
      events[k] = Boolean(v);
    }
  }
  return {
    events,
    includeBody: Boolean(link.include_body),
    can: {
      reply: Boolean(link.can?.reply),
      approve: Boolean(link.can?.approve),
      create: Boolean(link.can?.create),
    },
    createAgentSyncIds: link.create_agent_sync_ids ?? [],
    defaultAgentSyncId: link.default_agent_sync_id || undefined,
    people: (link.people ?? []).map((p) => ({
      externalId: p.external_id,
      name: p.name,
      boundAt: p.bound_at,
    })),
  };
}

function viewLinkToWire(link: PluginLinkView): WirePluginLink {
  const events: Record<string, boolean> = {};
  for (const [k, v] of Object.entries(link.events ?? {})) {
    if (v !== undefined) events[k] = Boolean(v);
  }
  return {
    events,
    include_body: link.includeBody,
    can: {
      reply: link.can.reply,
      approve: link.can.approve,
      create: link.can.create,
    },
    create_agent_sync_ids: link.createAgentSyncIds,
    default_agent_sync_id: link.defaultAgentSyncId || undefined,
  };
}

function diffManifests(
  oldM: WirePluginManifest | undefined,
  newM: WirePluginManifest | undefined,
): PluginUpdateDiffChange[] {
  const changes: PluginUpdateDiffChange[] = [];
  const diffSet = (
    kind: PluginUpdateDiffChange["kind"],
    prev: string[] = [],
    next: string[] = [],
  ) => {
    const prevSet = new Set(prev);
    const nextSet = new Set(next);
    for (const item of next) {
      if (!prevSet.has(item)) {
        changes.push({ kind, action: "added", label: item });
      }
    }
    for (const item of prev) {
      if (!nextSet.has(item)) {
        changes.push({ kind, action: "removed", label: item });
      }
    }
  };
  diffSet("permission", oldM?.permissions, newM?.permissions);
  diffSet("domain", oldM?.domains, newM?.domains);
  diffSet("callback", oldM?.callbacks, newM?.callbacks);

  const oldCmds = (oldM?.servers ?? [])
    .filter((s) => s.type === "stdio" && s.command)
    .map((s) => [s.command, ...(s.args ?? [])].join(" ").trim());
  const newCmds = (newM?.servers ?? [])
    .filter((s) => s.type === "stdio" && s.command)
    .map((s) => [s.command, ...(s.args ?? [])].join(" ").trim());
  diffSet("command", oldCmds, newCmds);

  const oldUrls = (oldM?.servers ?? [])
    .filter((s) => s.type === "http" && s.url)
    .map((s) => s.url as string);
  const newUrls = (newM?.servers ?? [])
    .filter((s) => s.type === "http" && s.url)
    .map((s) => s.url as string);
  diffSet("url", oldUrls, newUrls);

  const oldClaims = (oldM?.ui?.claims ?? []).map(
    (c) => `${c.placement}:${c.name}`,
  );
  const newClaims = (newM?.ui?.claims ?? []).map(
    (c) => `${c.placement}:${c.name}`,
  );
  diffSet("claim", oldClaims, newClaims);
  diffSet("action", oldM?.ui?.actions, newM?.ui?.actions);
  diffSet("domain", oldM?.ui?.domains, newM?.ui?.domains);

  return changes;
}

/** 目录里一条插件此刻是哪个版本。 */
function catalogBasis(entry?: RawCatalogEntry, commit?: string): string {
  return JSON.stringify([
    commit ?? "",
    entry?.version ?? "",
    entry?.archive ?? "",
    entry?.sha256 ?? "",
  ]);
}

function computeUpdateAvailable(
  row: WorkspacePluginRow,
  entry: RawCatalogEntry | undefined,
  commit?: string,
  installedRows?: Iterable<WorkspacePluginRow>,
  override?: PreviewedUpdateOverride,
): PluginUpdateAvailableView | undefined {
  if (
    override &&
    override.rowVersion === row.version &&
    override.basis === catalogBasis(entry, commit)
  ) {
    const nextVersion = override.version || row.payload.version || "";
    const conflicts =
      override.conflicts ??
      (row.payload.enabled && installedRows
        ? computeLocalClaimConflicts(
            override.manifest.ui,
            installedRows,
            row.sync_id,
          )
        : undefined);
    return {
      version: nextVersion,
      commit: override.commit || undefined,
      changes:
        override.changes ??
        diffManifests(row.payload.manifest, override.manifest),
      conflicts,
    };
  }
  if (!entry) return undefined;
  const nextVersion = (entry.version ?? "").trim();
  const nextCommit = (commit ?? "").trim();
  const versionChanged =
    nextVersion !== "" && nextVersion !== (row.payload.version ?? "").trim();
  const commitChanged =
    row.payload.source.type === "git" &&
    nextCommit !== "" &&
    row.payload.source.commit !== undefined &&
    row.payload.source.commit !== "" &&
    nextCommit !== row.payload.source.commit;
  const shaChanged =
    row.payload.source.type === "index" &&
    Boolean(entry.sha256) &&
    Boolean(row.payload.source.sha256) &&
    entry.sha256?.toLowerCase() !== row.payload.source.sha256?.toLowerCase();

  if (!versionChanged && !commitChanged && !shaChanged) return undefined;
  const conflicts =
    row.payload.enabled && installedRows
      ? computeLocalClaimConflicts(
          entry.manifest?.ui,
          installedRows,
          row.sync_id,
        )
      : undefined;
  return {
    version: nextVersion || row.payload.version || "",
    commit: nextCommit || undefined,
    changes: diffManifests(row.payload.manifest, entry.manifest),
    conflicts,
  };
}

function decodeCatalogJson(raw: unknown): RawCatalogDoc | null {
  let text = "";
  if (ArrayBuffer.isView(raw)) {
    if (raw.byteLength === 0) return null;
    text = new TextDecoder().decode(
      new Uint8Array(raw.buffer, raw.byteOffset, raw.byteLength),
    );
  } else if (typeof raw === "string") {
    text = raw;
  }
  if (!text.trim()) return null;
  try {
    const parsed: unknown = JSON.parse(text);
    if (typeof parsed !== "object" || parsed === null) return null;
    return parsed as RawCatalogDoc;
  } catch {
    return null;
  }
}

function mapOfficialErrorCode(error?: string): string | undefined {
  switch (error) {
    case "fetch_failed":
    case "not_configured":
      return "catalog_fetch_failed";
    case "invalid_index":
      return "manifest_invalid";
    default:
      return error ? "catalog_fetch_failed" : undefined;
  }
}

function customSourceCatalogPath(syncId: string, refresh: boolean): string {
  const base = `/v1/market/sources/${encodeURIComponent(syncId)}`;
  return refresh ? `${base}?refresh=1` : base;
}

function isServerUnreachableMarketError(error?: string): boolean {
  return error === "unreachable" || error === "refused";
}

function mapCustomSourceServerError(error?: string): {
  code: PluginErrorCode;
  message?: string;
} {
  switch (error) {
    case "invalid_index":
      return {
        code: "manifest_invalid",
        message: i18n.t("apps.market.sourceInvalidIndex"),
      };
    case "too_large":
      return {
        code: "payload_too_large",
        message: i18n.t("apps.market.sourceTooLarge"),
      };
    default:
      return { code: "catalog_fetch_failed" };
  }
}

function normalizeTools(
  tools?: DeviceFactPluginTool[],
): PluginToolView[] | undefined {
  if (!tools) return undefined;
  return tools.map((t) => ({
    name: t.name,
    title: t.title || undefined,
    description: t.description || undefined,
    readOnly: t.read_only ? true : undefined,
    hidden: t.hidden ? true : undefined,
  }));
}

function mapProtoDevicePluginState(proto: {
  syncId?: string;
  key?: string;
  version?: string;
  state?: string;
  reason?: string;
  missingConfig?: string[];
  secretsSet?: string[];
  account?: string;
  tools?: Array<{
    name?: string;
    title?: string;
    description?: string;
    readOnly?: boolean;
    hidden?: boolean;
  }>;
}): DeviceFactPlugin {
  return {
    sync_id: proto.syncId ?? "",
    key: proto.key ?? "",
    version: proto.version || undefined,
    state: proto.state || "stopped",
    reason: proto.reason || undefined,
    missing_config: proto.missingConfig?.length
      ? [...proto.missingConfig]
      : undefined,
    secrets_set: proto.secretsSet?.length ? [...proto.secretsSet] : undefined,
    account: proto.account || undefined,
    tools: proto.tools?.map((t) => ({
      name: t.name ?? "",
      title: t.title || undefined,
      description: t.description || undefined,
      read_only: Boolean(t.readOnly),
      hidden: Boolean(t.hidden),
    })),
  };
}

function buildSecretsOverlay(
  secretsSet: readonly string[],
): LiveDeviceOverlayEntry {
  return {
    at: Date.now(),
    state: { secrets_set: [...secretsSet] },
    secretsOnly: true,
  };
}

/**
 * 构造控制台专用的 `PluginsPort` 实例。
 */
export function createConsolePluginsPort(
  options: ConsolePluginsPortOptions = {},
): ConsolePluginsPort {
  const versionsBySyncId = new Map<string, number>();
  const pluginsBySyncId = new Map<string, WorkspacePluginRow>();
  /** key = `${fingerprint}:${syncId}`；保存 RPC 返回的即时设备状态覆层，直到下一次刷新。 */
  const liveDeviceOverlay = new Map<string, LiveDeviceOverlayEntry>();
  const catalogCacheBySource = new Map<string, CachedSourceCatalog>();
  const sourceStatusBySyncId = new Map<string, SourceStatus>();
  const catalogEntryByItemId = new Map<
    string,
    {
      entry: RawCatalogEntry;
      commit?: string;
      source: MarketSourceView;
      basis: string;
    }
  >();
  let lastInspectCache: CachedInspectEntry | null = null;
  let lastServerGitPreview: {
    url: string;
    ref: string;
    path: string;
    preview: WireServerPreview<WirePluginManifest>;
  } | null = null;
  const marketPreviewCache = new Map<string, PendingPreview>();
  const updatePreviewCache = new Map<string, PendingPreview>();
  /** 市场安装或更新预检发现实际能力超出目录展示时，暂存真实清单供刷新后展示与二次确认。 */
  const marketOverrideByKey = new Map<string, PreviewedCatalogOverride>();
  const updateOverrideBySyncId = new Map<string, PreviewedUpdateOverride>();
  const serverInstall = createServerPluginInstallClient();
  const oauthResponders = new Map<string, () => void>();
  let pluginRowsSeq = 0;
  let appliedPluginRowsSeq = 0;
  let factsSeq = 0;
  let appliedFactsSeq = 0;
  let lastKnownFacts: Map<string, DeviceFactsSnapshot> | null = null;

  const officialSourceName = () =>
    options.getOfficialSourceName?.() || "Official";

  const fetchExecutionDevices = async (): Promise<DeviceItem[]> => {
    const all = await deviceRoster.get();
    return all.filter(runsSessions);
  };

  const requireOnlineDevice = async (
    fingerprint: string,
  ): Promise<DeviceItem> => {
    const devices = await fetchExecutionDevices();
    const target = devices.find((d) => d.fingerprint === fingerprint);
    if (!target || !target.online) {
      throw new PluginPortError("device_offline");
    }
    if (target.protocol_mismatch) {
      throw new PluginPortError("device_needs_upgrade");
    }
    return target;
  };

  const pickOnlineDevice = async (): Promise<DeviceItem | null> => {
    const devices = await fetchExecutionDevices();
    return devices.find((d) => d.online && !d.protocol_mismatch) ?? null;
  };

  const fetchPluginRows = async (): Promise<WorkspacePluginRow[]> => {
    const seq = ++pluginRowsSeq;
    const res = await api<{ plugins?: WorkspacePluginRow[] }>(
      "/v1/workspace/plugins",
    );
    const rows = res.plugins ?? [];
    // 乱序到达的旧响应不得覆盖较新的版本与定义快照。
    if (seq < appliedPluginRowsSeq) {
      return Array.from(pluginsBySyncId.values());
    }
    appliedPluginRowsSeq = seq;
    versionsBySyncId.clear();
    pluginsBySyncId.clear();
    for (const row of rows) {
      versionsBySyncId.set(row.sync_id, row.version);
      pluginsBySyncId.set(row.sync_id, row);
    }
    return rows;
  };

  const fetchCustomSources = async (): Promise<WorkspacePluginSourceRow[]> => {
    const res = await api<{ sources?: WorkspacePluginSourceRow[] }>(
      "/v1/workspace/plugin-sources",
    );
    return res.sources ?? [];
  };

  const fetchDeviceFactsMap = async (): Promise<
    Map<string, DeviceFactsSnapshot>
  > => {
    const seq = ++factsSeq;
    try {
      const res = await api<{ devices?: DeviceFactsEntry[] }>(
        "/v1/devices/facts",
      );
      if (seq < appliedFactsSeq && lastKnownFacts !== null) {
        return lastKnownFacts;
      }
      const map = new Map<string, DeviceFactsSnapshot>();
      for (const dev of res.devices ?? []) {
        const byPlugin = new Map<string, DeviceFactPlugin>();
        for (const plug of dev.report?.plugins ?? []) {
          if (plug.sync_id) byPlugin.set(plug.sync_id, plug);
        }
        const reportedAt = Math.max(
          dev.reported_at ?? 0,
          dev.report?.collected_at ?? 0,
        );
        map.set(dev.fingerprint, { reportedAt, plugins: byPlugin });
      }
      appliedFactsSeq = seq;
      lastKnownFacts = map;
      return map;
    } catch (err) {
      // 保留本页会话内最近一次成功获取的设备状态；若从未成功则诚实报错，绝不伪造 stopped。
      if (lastKnownFacts !== null) {
        return lastKnownFacts;
      }
      throw err;
    }
  };

  const buildDeviceOptions = (devices: DeviceItem[]): PluginDeviceOption[] => {
    const labels = machineLabelLookup(devices);
    return devices.map((d) => {
      const label = labels.byFingerprint(d.fingerprint);
      const disambiguator = [label?.kind, label?.fingerprint]
        .filter(Boolean)
        .join(" · ");
      const baseName = label?.name ?? deviceDisplayName(d);
      const displayName = disambiguator
        ? `${baseName} (${disambiguator})`
        : baseName;
      return {
        fingerprint: d.fingerprint,
        name: displayName,
        kind: d.kind,
        online: d.online,
        needsUpgrade: d.protocol_mismatch || undefined,
      };
    });
  };

  const findCachedEntryForPlugin = (
    row: WorkspacePluginRow,
  ): { entry: RawCatalogEntry; commit?: string } | undefined => {
    const src = row.payload.source;
    if (src.type !== "git" && src.type !== "index") return undefined;
    if (src.source_sync_id) {
      const cached = catalogCacheBySource.get(src.source_sync_id);
      if (!cached) return undefined;
      const match = cached.doc.plugins?.find(
        (e) =>
          e.id === row.payload.key &&
          isSamePluginSource(row, src.source_sync_id!, cached.url, e.path),
      );
      return match ? { entry: match, commit: cached.doc.commit } : undefined;
    }
    for (const [sourceSyncId, cached] of catalogCacheBySource.entries()) {
      const match = cached.doc.plugins?.find(
        (e) =>
          e.id === row.payload.key &&
          isSamePluginSource(row, sourceSyncId, cached.url, e.path),
      );
      if (match) return { entry: match, commit: cached.doc.commit };
    }
    return undefined;
  };

  const toPluginView = (
    row: WorkspacePluginRow,
    deviceOptions: PluginDeviceOption[],
    factsByDevice: Map<string, DeviceFactsSnapshot>,
    sourceNameBySyncId: Map<string, string>,
  ): PluginView => {
    const p = row.payload;
    const isOfficial =
      p.source.source_sync_id === OFFICIAL_SOURCE_SYNC_ID ||
      isOfficialUrl(p.source.url);
    const sourceName = p.source.source_sync_id
      ? (sourceNameBySyncId.get(p.source.source_sync_id) ??
        (isOfficial ? officialSourceName() : undefined))
      : isOfficial
        ? officialSourceName()
        : undefined;

    const deviceStates: PluginDeviceStateView[] = deviceOptions.map((dev) => {
      const snapshot = factsByDevice.get(dev.fingerprint);
      const reported = snapshot?.plugins.get(row.sync_id);
      const overlayKey = `${dev.fingerprint}:${row.sync_id}`;
      let overlay = liveDeviceOverlay.get(overlayKey);
      // 覆层只压过早于它读到的旧事实；一旦服务端上报时刻不早于覆层写入时刻，释放覆层回到设备真相。
      if (overlay && snapshot && snapshot.reportedAt >= overlay.at) {
        liveDeviceOverlay.delete(overlayKey);
        overlay = undefined;
      }
      let merged: Partial<DeviceFactPlugin>;
      if (overlay?.secretsOnly) {
        const secretsSet = overlay.state.secrets_set ?? [];
        const secretSetLookup = new Set(secretsSet);
        const remainingMissing = (reported?.missing_config ?? []).filter(
          (key) => !secretSetLookup.has(key),
        );
        if (
          reported?.state === "needs_config" &&
          remainingMissing.length === 0
        ) {
          merged = {
            ...reported,
            state: "stopped",
            reason: "starting",
            missing_config: undefined,
            secrets_set: secretsSet,
          };
        } else if (reported?.state === "needs_config") {
          merged = {
            ...reported,
            missing_config: remainingMissing,
            secrets_set: secretsSet,
          };
        } else {
          merged = {
            ...reported,
            secrets_set: secretsSet,
          };
        }
      } else {
        merged = {
          ...reported,
          ...overlay?.state,
        };
      }
      if (!dev.online) {
        return {
          fingerprint: dev.fingerprint,
          name: dev.name,
          kind: dev.kind,
          online: false,
          state: "offline",
          secretsSet: merged.secrets_set,
          account: merged.account,
          version: merged.version,
          tools: normalizeTools(merged.tools),
        };
      }
      if (dev.needsUpgrade) {
        return {
          fingerprint: dev.fingerprint,
          name: dev.name,
          kind: dev.kind,
          online: true,
          state: "failed",
          reasonCode: "device_needs_upgrade",
          needsUpgrade: true,
        };
      }
      const status = toDeviceStatus(merged.state);
      const { reasonCode, missingCommand } = mapDeviceStatusReason(
        status,
        merged.reason,
        true,
      );
      return {
        fingerprint: dev.fingerprint,
        name: dev.name,
        kind: dev.kind,
        online: true,
        state: status,
        reason: merged.reason || undefined,
        reasonCode,
        missingCommand,
        missingConfig: merged.missing_config,
        secretsSet: merged.secrets_set,
        account: merged.account || undefined,
        version: merged.version || undefined,
        tools: normalizeTools(merged.tools),
      };
    });

    const toolModes: Record<string, PluginToolMode> = {};
    for (const [tool, mode] of Object.entries(p.tool_modes ?? {})) {
      if (mode === "allow" || mode === "ask" || mode === "off") {
        toolModes[tool] = mode;
      }
    }

    const cachedUpdateSource = findCachedEntryForPlugin(row);
    const updateAvailable = computeUpdateAvailable(
      row,
      cachedUpdateSource?.entry,
      cachedUpdateSource?.commit,
      pluginsBySyncId.values(),
      updateOverrideBySyncId.get(row.sync_id),
    );

    const origin: PluginOriginView = {
      type: toSourceType(p.source.type),
      url: p.source.url,
      ref: p.source.ref,
      commit: p.source.commit,
      path: p.source.path,
      archive: p.source.archive,
      sha256: p.source.sha256,
      sourceSyncId: p.source.source_sync_id,
      sourceName,
      localOnly: false,
      official: isOfficial,
    };

    const uiOnly = isUIOnlyManifest(p.manifest, p.link);

    return {
      syncId: row.sync_id,
      key: p.key,
      name: p.name,
      version: p.version || "0.0.0",
      description: p.description,
      icon: p.icon,
      enabled: p.enabled,
      localOnly: false,
      source: origin,
      manifest: wireManifestToView(p.manifest),
      config: { ...(p.config ?? {}) },
      placement: {
        mode: p.placement.mode === "device" ? "device" : "session",
        deviceFingerprint: p.placement.device_fingerprint || undefined,
      },
      toolModes,
      agentSyncIds: p.agent_sync_ids ?? [],
      autoGrant: Boolean(p.auto_grant),
      excludedAgentSyncIds: p.excluded_agent_sync_ids ?? [],
      link: wireLinkToView(p.link),
      devices: uiOnly ? [] : deviceStates,
      updateAvailable,
      updatedAt: row.updated_at || undefined,
    };
  };

  const fetchCatalogViaOnlineDevice = async (
    url: string,
    ref: string,
    refresh: boolean,
  ): Promise<{ doc: RawCatalogDoc; fetchedAt: number }> => {
    const dev = await pickOnlineDevice();
    if (!dev) {
      throw new PluginPortError("no_online_device");
    }
    try {
      const res = await withRelayClient(machineTarget(dev.fingerprint), (c) =>
        c.request(
          rpcMethods.pluginCatalog,
          { url, ref, refresh },
          { timeoutMs: PLUGIN_CATALOG_TIMEOUT_MS },
        ),
      );
      const doc = decodeCatalogJson(res.catalogJson);
      const fetchedAt = Number(res.fetchedAt || 0) || Date.now();
      if (!doc) {
        throw new PluginPortError(
          "catalog_fetch_failed",
          res.error || undefined,
        );
      }
      return { doc, fetchedAt };
    } catch (err) {
      throw toPluginPortError(err);
    }
  };

  const fetchCustomSourceCatalog = async (
    syncId: string,
    url: string,
    ref: string,
    refresh: boolean,
  ): Promise<{ doc: RawCatalogDoc; fetchedAt: number }> => {
    let res: SourceCatalogResponse;
    try {
      res = await api<SourceCatalogResponse>(
        customSourceCatalogPath(syncId, refresh),
      );
    } catch (err) {
      // 调用我们自己的 server 失败（网络、5xx 等）按普通错误处理，不回落到设备。
      throw toPluginPortError(err);
    }
    if (res.catalog && !res.error) {
      return {
        doc: res.catalog,
        fetchedAt: res.fetchedAt || res.catalog.fetched_at || Date.now(),
      };
    }
    if (isServerUnreachableMarketError(res.error)) {
      const dev = await pickOnlineDevice();
      if (!dev) {
        throw new PluginPortError(
          "catalog_fetch_failed",
          i18n.t("apps.market.sourceUnreachableOffline"),
        );
      }
      return fetchCatalogViaOnlineDevice(url, ref, refresh);
    }
    const mapped = mapCustomSourceServerError(res.error);
    throw new PluginPortError(mapped.code, mapped.message);
  };

  const buildMarketItemsFromDoc = (
    source: MarketSourceView,
    doc: RawCatalogDoc,
    installedByKey: Map<string, WorkspacePluginRow>,
  ): MarketCatalogItemView[] => {
    const items: MarketCatalogItemView[] = [];
    const pushSection = (
      kind: "plugin" | "app",
      entries: RawCatalogEntry[] | undefined,
    ) => {
      for (const entry of entries ?? []) {
        const id = `${source.syncId}:${kind}:${entry.id}`;
        const installed =
          kind === "plugin" ? installedByKey.get(entry.id) : undefined;
        const basis = catalogBasis(entry, doc.commit);
        const previewed =
          kind === "plugin" && !installed
            ? marketOverrideByKey.get(`${source.syncId}:${entry.id}`)
            : undefined;
        const marketOverride =
          previewed?.basis === basis ? previewed : undefined;
        const effectiveEntry: RawCatalogEntry = marketOverride
          ? {
              ...entry,
              version: marketOverride.version || entry.version,
              manifest: marketOverride.manifest,
            }
          : entry;
        const effectiveCommit = marketOverride?.commit ?? doc.commit;
        const name =
          effectiveEntry.display_name ||
          effectiveEntry.name ||
          effectiveEntry.id;
        const manifest = effectiveEntry.manifest;
        const srcType: PluginSourceType = effectiveEntry.archive
          ? "index"
          : "git";
        const isProgramApp =
          kind === "app" && effectiveEntry.app_kind !== "web";
        const needsConfigList = (
          manifest?.config ??
          effectiveEntry.config ??
          []
        )
          .filter((c) => c.required)
          .map((c) => c.title || c.key);

        const updateAvailable =
          installed &&
          isSamePluginSource(
            installed,
            source.syncId,
            source.url,
            effectiveEntry.path,
          )
            ? computeUpdateAvailable(
                installed,
                effectiveEntry,
                effectiveCommit,
                installedByKey.values(),
                updateOverrideBySyncId.get(installed.sync_id),
              )
            : undefined;
        const uiView = wireManifestUIToView(manifest?.ui);
        const conflicts =
          marketOverride?.conflicts ??
          (kind === "plugin" && !installed && manifest?.ui
            ? computeLocalClaimConflicts(manifest.ui, installedByKey.values())
            : undefined);

        catalogEntryByItemId.set(id, {
          entry: effectiveEntry,
          commit: effectiveCommit,
          source,
          basis,
        });

        items.push({
          id,
          kind,
          key: effectiveEntry.id,
          name,
          version: effectiveEntry.version || "",
          description: effectiveEntry.description || "",
          icon: effectiveEntry.icon || manifest?.icon,
          publisher: effectiveEntry.publisher || manifest?.publisher,
          categories: effectiveEntry.categories ?? manifest?.categories ?? [],
          sourceSyncId: source.syncId,
          sourceName: source.name,
          official: Boolean(source.official),
          homepage: effectiveEntry.homepage || manifest?.homepage,
          runsSummary: isProgramApp
            ? effectiveEntry.run?.join(" ")
            : summarizeServers(manifest?.servers),
          runsSubprocess: isProgramApp || hasStdioServer(manifest?.servers),
          usesAgents: Boolean(effectiveEntry.uses_agents),
          needsConfigSummary:
            needsConfigList.length > 0 ? needsConfigList.join(", ") : undefined,
          permissions: manifest?.permissions ?? [],
          domains: manifest?.domains,
          callbacks: toCallbackCapabilities(manifest?.callbacks),
          events: toPluginEventKinds(manifest?.events),
          placementRequired:
            manifest && manifestRequiresDevice(manifest) ? "device" : undefined,
          appKind:
            effectiveEntry.app_kind === "web" ||
            effectiveEntry.app_kind === "program"
              ? effectiveEntry.app_kind
              : kind === "app"
                ? "program"
                : undefined,
          installedSyncId: installed?.sync_id,
          installedVersion: installed?.payload.version,
          updateAvailable,
          ui: uiView,
          conflicts,
          sourceSpec: {
            type: srcType,
            url: source.url,
            ref: source.ref,
            commit: effectiveCommit || undefined,
            path: effectiveEntry.path,
            archive: effectiveEntry.archive,
            sha256: effectiveEntry.sha256,
            sourceSyncId: source.syncId,
            sourceName: source.name,
            official: Boolean(source.official),
          },
        });
      }
    };
    pushSection("plugin", doc.plugins);
    pushSection("app", doc.apps);
    return items;
  };

  const resolveGitEntry = async (
    url: string,
    ref: string,
    subPath: string,
    refresh: boolean,
  ): Promise<CachedInspectEntry> => {
    const trimmedUrl = url.trim();
    const trimmedRef = ref.trim();
    const trimmedPath = subPath.trim().replace(/^\/+|\/+$/g, "");
    const { doc } = await fetchCatalogViaOnlineDevice(
      trimmedUrl,
      trimmedRef,
      refresh,
    );
    const plugins = doc.plugins ?? [];
    let matched: RawCatalogEntry | undefined;
    if (trimmedPath) {
      matched = plugins.find(
        (e) => normalizeSubPath(e.path) === trimmedPath || e.id === trimmedPath,
      );
    } else if (plugins.length === 1) {
      matched = plugins[0];
    } else if (plugins.length > 1) {
      const rootEntry = plugins.find((e) => normalizeSubPath(e.path) === "");
      if (rootEntry) {
        matched = rootEntry;
      } else {
        const dirs = plugins
          .map((e) => normalizeSubPath(e.path) || e.id)
          .filter(Boolean);
        throw new PluginPortError(
          "manifest_invalid",
          i18n.t("plugins.gitSubdirRequired", { paths: dirs.join(", ") }),
        );
      }
    }
    if (!matched) {
      throw new PluginPortError("manifest_invalid");
    }
    const manifest: WirePluginManifest = matched.manifest ?? {
      display_name: matched.display_name || matched.name || matched.id,
    };
    const resolved: CachedInspectEntry = {
      url: trimmedUrl,
      ref: trimmedRef,
      path: matched.path || trimmedPath,
      commit: doc.commit ?? "",
      entry: matched,
      manifest,
    };
    lastInspectCache = resolved;
    return resolved;
  };

  const normalizeServerPreview = (
    preview: WireServerPreview<WirePluginManifest>,
    fallbackUrl: string,
  ): NormalizedGitPlugin => ({
    key: preview.key,
    name: preview.manifest.display_name || preview.name || preview.key,
    version: preview.version || "0.0.0",
    description: preview.description,
    icon: preview.icon || preview.manifest.icon,
    publisher: preview.manifest.publisher,
    manifest: preview.manifest,
    source: {
      ...preview.source,
      url: preview.source.url || fallbackUrl,
    },
    conflicts: preview.conflicts,
  });

  const normalizeDeviceGitEntry = (
    resolved: CachedInspectEntry,
  ): NormalizedGitPlugin => ({
    key: resolved.entry.id,
    name:
      resolved.manifest.display_name ||
      resolved.entry.display_name ||
      resolved.entry.name ||
      resolved.entry.id,
    version: resolved.entry.version || "0.0.0",
    description: resolved.entry.description,
    icon: resolved.entry.icon || resolved.manifest.icon,
    publisher: resolved.manifest.publisher || resolved.entry.publisher,
    manifest: resolved.manifest,
    source: {
      type: "git",
      url: resolved.url,
      ref: resolved.ref || undefined,
      commit: resolved.commit || undefined,
      path: resolved.path || undefined,
    },
  });

  const buildInspectPreviewView = (
    norm: NormalizedGitPlugin,
  ): PluginInspectPreview => {
    const manifest = norm.manifest;
    const needsConfig = (manifest.config ?? [])
      .filter((c) => c.required)
      .map((c) => c.title || c.key);
    const official = isOfficialUrl(norm.source.url);
    return {
      key: norm.key,
      name: norm.name,
      version: norm.version,
      commit: norm.source.commit || undefined,
      description: norm.description,
      publisher: norm.publisher,
      official,
      runsSummary: summarizeServers(manifest.servers),
      runsSubprocess: hasStdioServer(manifest.servers),
      needsConfig,
      permissions: manifest.permissions ?? [],
      domains: manifest.domains,
      callbacks: toCallbackCapabilities(manifest.callbacks),
      events: toPluginEventKinds(manifest.events),
      placementRequired: manifestRequiresDevice(manifest)
        ? "device"
        : undefined,
      ui: wireManifestUIToView(manifest.ui),
      conflicts: wireClaimConflictsToView(norm.conflicts),
      source: {
        type: toSourceType(norm.source.type),
        url: norm.source.url,
        ref: norm.source.ref || undefined,
        commit: norm.source.commit || undefined,
        path: norm.source.path || undefined,
        archive: norm.source.archive || undefined,
        sha256: norm.source.sha256 || undefined,
        official,
      },
    };
  };

  const resolveGitWorkspacePayload = async (
    norm: NormalizedGitPlugin,
    inputPlacement?: PluginPlacementView,
  ): Promise<WirePluginPayload> => {
    const requiresDevice = manifestRequiresDevice(norm.manifest);
    let placement: { mode: string; device_fingerprint?: string } = {
      mode: "session",
    };
    if (inputPlacement?.mode === "device" && inputPlacement.deviceFingerprint) {
      placement = {
        mode: "device",
        device_fingerprint: inputPlacement.deviceFingerprint,
      };
    } else if (requiresDevice) {
      const online = await pickOnlineDevice();
      if (!online) throw new PluginPortError("no_online_device");
      placement = {
        mode: "device",
        device_fingerprint: online.fingerprint,
      };
    }
    return {
      key: norm.key,
      name: norm.name,
      version: norm.version,
      description: norm.description,
      icon: norm.icon,
      enabled: true,
      source: norm.source,
      manifest: norm.manifest,
      config: {},
      placement,
      tool_modes: {},
      agent_sync_ids: [],
      link: defaultLinkForManifest(norm.manifest),
    };
  };

  const loadAllPlugins = async (): Promise<PluginView[]> => {
    const [rows, execDevices, factsByDevice, sources] = await Promise.all([
      fetchPluginRows(),
      fetchExecutionDevices(),
      fetchDeviceFactsMap(),
      fetchCustomSources().catch(() => [] as WorkspacePluginSourceRow[]),
    ]);
    const deviceOptions = buildDeviceOptions(execDevices);
    const sourceNameBySyncId = new Map<string, string>([
      [OFFICIAL_SOURCE_SYNC_ID, officialSourceName()],
    ]);
    for (const src of sources) {
      sourceNameBySyncId.set(src.sync_id, src.payload.name);
    }
    return rows.map((row) =>
      toPluginView(row, deviceOptions, factsByDevice, sourceNameBySyncId),
    );
  };

  const port: ConsolePluginsPort = {
    async listPlugins(): Promise<PluginView[]> {
      try {
        return await loadAllPlugins();
      } catch (err) {
        throw toPluginPortError(err);
      }
    },

    async getPlugin(syncId: string): Promise<PluginView | null> {
      const list = await port.listPlugins();
      return list.find((p) => p.syncId === syncId) ?? null;
    },

    async listDevices(): Promise<PluginDeviceOption[]> {
      try {
        const devices = await fetchExecutionDevices();
        return buildDeviceOptions(devices);
      } catch (err) {
        throw toPluginPortError(err);
      }
    },

    async listAgents(): Promise<PluginAgentOption[]> {
      try {
        const res = await api<{ agents?: OrgAgentRow[] }>("/v1/workspace/org");
        return (res.agents ?? []).map((a) => {
          const runtime = (a.effective_engine?.runtime ?? "").trim();
          return {
            syncId: a.sync_id,
            name: a.name,
            avatarColor: a.avatar_color || undefined,
            iconKey: a.avatar_icon || undefined,
            backendSupported: SUPPORTED_PLUGIN_RUNTIMES.has(runtime),
            backendName: a.effective_engine?.name || runtime || undefined,
          };
        });
      } catch (err) {
        throw toPluginPortError(err);
      }
    },

    async inspectPluginSource(
      input: Extract<AddPluginInput, { type: "git" | "directory" }>,
    ): Promise<PluginInspectPreview> {
      if (input.type === "directory") {
        throw new PluginPortError("executor_only");
      }
      const trimmedUrl = input.url.trim();
      const trimmedRef = (input.ref ?? "").trim();
      const trimmedPath = normalizeSubPath(input.path);

      const previewOnServer = async (
        subPath: string,
      ): Promise<PluginInspectPreview> => {
        const previewSource: WireServerSourceRef = {
          type: "git",
          url: trimmedUrl,
          ...(trimmedRef ? { ref: trimmedRef } : {}),
          ...(subPath ? { path: subPath } : {}),
        };
        const preview = await serverInstall.preview<WirePluginManifest>({
          source: previewSource,
        });
        lastServerGitPreview = {
          url: trimmedUrl,
          ref: trimmedRef,
          path: subPath,
          preview,
        };
        lastInspectCache = null;
        return buildInspectPreviewView(
          normalizeServerPreview(preview, trimmedUrl),
        );
      };

      try {
        return await previewOnServer(trimmedPath);
      } catch (serverErr) {
        // 根目录没有 plugin.json 且未填子目录：借在线设备探测子目录（唯一则回服务端重预检，多个则列出子目录；无设备则提示填写子目录）。
        if (trimmedPath === "" && isMissingRootManifestError(serverErr)) {
          lastServerGitPreview = null;
          let doc: RawCatalogDoc;
          try {
            ({ doc } = await fetchCatalogViaOnlineDevice(
              trimmedUrl,
              trimmedRef,
              true,
            ));
          } catch (deviceErr) {
            if (
              deviceErr instanceof PluginPortError &&
              deviceErr.code === "no_online_device"
            ) {
              throw new PluginPortError(
                "manifest_invalid",
                i18n.t("plugins.gitSubdirUnspecified"),
              );
            }
            throw deviceErr;
          }
          const plugins = doc.plugins ?? [];
          if (plugins.length === 1) {
            const soloPath = normalizeSubPath(plugins[0].path);
            if (soloPath) {
              try {
                return await previewOnServer(soloPath);
              } catch (retryErr) {
                throw mapPluginUIServerError(retryErr);
              }
            }
          }
          if (plugins.length > 1) {
            const dirs = plugins
              .map((e) => normalizeSubPath(e.path) || e.id)
              .filter(Boolean);
            throw new PluginPortError(
              "manifest_invalid",
              i18n.t("plugins.gitSubdirRequired", { paths: dirs.join(", ") }),
            );
          }
          throw mapPluginUIServerError(serverErr);
        }

        if (!isSourceRefusedOrUnavailableError(serverErr)) {
          throw mapPluginUIServerError(serverErr);
        }
        // 服务端拒绝或取不到来源时：尝试回落到在线设备；若查出带界面，仍按服务端原因报错并提示桌面端改用本地目录。
        lastServerGitPreview = null;
        let resolved: CachedInspectEntry;
        try {
          resolved = await resolveGitEntry(
            trimmedUrl,
            trimmedRef,
            trimmedPath,
            true,
          );
        } catch (deviceErr) {
          if (
            deviceErr instanceof PluginPortError &&
            deviceErr.code === "no_online_device"
          ) {
            throw mapPluginUIServerError(serverErr);
          }
          throw deviceErr;
        }
        if (resolved.manifest.ui) {
          lastInspectCache = null;
          throw mapPluginUIServerError(serverErr);
        }
        return buildInspectPreviewView(normalizeDeviceGitEntry(resolved));
      }
    },

    async addPlugin(input: AddPluginInput): Promise<PluginView> {
      if (input.type === "directory") {
        throw new PluginPortError("executor_only");
      }

      let payload: WirePluginPayload;
      const secretValues: Record<string, string> = {};

      if (input.type === "remote") {
        const name = input.name.trim();
        const url = input.url.trim();
        const key = slugifyPluginKey(name);
        if (!key || !isSafeHttpUrl(url)) {
          throw new PluginPortError("manifest_invalid");
        }
        const headerNames = Object.keys(input.headers ?? {})
          .map((k) => k.trim())
          .filter(Boolean)
          .sort();
        const configItems: WirePluginConfigItem[] = [];
        for (const hName of headerNames) {
          const cfgKey = headerSecretConfigKey(hName);
          configItems.push({
            key: cfgKey,
            title: hName,
            type: "string",
            secret: true,
            required: true,
            header: { name: hName },
          });
          const val = input.headers?.[hName];
          if (val) secretValues[cfgKey] = val;
        }
        payload = {
          key,
          name,
          version: "0.0.0",
          enabled: true,
          source: { type: "remote", url },
          manifest: {
            display_name: name,
            servers: [
              {
                name: "default",
                type: "http",
                url,
                header_keys: headerNames,
              },
            ],
            config: configItems,
          },
          config: {},
          placement: { mode: "session" },
          tool_modes: {},
          agent_sync_ids: [],
        };
      } else if (input.type === "command") {
        const name = input.name.trim();
        const parts = splitCommandLine(input.command);
        const key = slugifyPluginKey(name);
        if (!key || parts.length === 0) {
          throw new PluginPortError("manifest_invalid");
        }
        const envKeys = Object.keys(input.env ?? {})
          .map((k) => k.trim())
          .filter(Boolean)
          .sort();
        const configItems: WirePluginConfigItem[] = [];
        for (const envKey of envKeys) {
          configItems.push({
            key: envKey,
            title: envKey,
            type: "string",
            secret: true,
            required: true,
          });
          const val = input.env?.[envKey];
          if (val) secretValues[envKey] = val;
        }
        payload = {
          key,
          name,
          version: "0.0.0",
          enabled: true,
          source: { type: "command" },
          manifest: {
            display_name: name,
            permissions: ["subprocess"],
            servers: [
              {
                name: "default",
                type: "stdio",
                command: parts[0],
                args: parts.slice(1),
                env_keys: envKeys,
              },
            ],
            config: configItems,
          },
          config: {},
          placement: { mode: "session" },
          tool_modes: {},
          agent_sync_ids: [],
        };
      } else {
        // git 来源：若服务端预检已命中且带界面，直接经 /v1/plugins/install 发送确认过的钉死来源与文件哈希。
        const trimmedUrl = input.url.trim();
        const trimmedRef = (input.ref ?? "").trim();
        const trimmedPath = normalizeSubPath(input.path);
        const serverPreviewMatch =
          lastServerGitPreview &&
          lastServerGitPreview.url === trimmedUrl &&
          lastServerGitPreview.ref === trimmedRef &&
          (trimmedPath === "" || lastServerGitPreview.path === trimmedPath)
            ? lastServerGitPreview.preview
            : null;

        if (serverPreviewMatch?.manifest.ui) {
          const requiresDevice = manifestRequiresDevice(
            serverPreviewMatch.manifest,
          );
          const chosenFp = input.placement?.deviceFingerprint?.trim() ?? "";
          if (requiresDevice && !chosenFp) {
            throw new PluginPortError("device_placement_required");
          }
          const placement =
            input.placement?.mode === "device" && chosenFp
              ? { mode: "device", device_fingerprint: chosenFp }
              : undefined;
          const dedupKey = `git:${serverPreviewMatch.key}:${serverPreviewMatch.source.commit ?? ""}`;
          try {
            const res = await serverInstall.install(dedupKey, {
              key: serverPreviewMatch.key,
              source: serverPreviewMatch.source,
              files: extractManifestUIFiles(serverPreviewMatch.manifest.ui),
              ...(placement ? { placement } : {}),
              ...(input.replaceSyncIds?.length
                ? { replace_sync_ids: input.replaceSyncIds }
                : {}),
            });
            lastServerGitPreview = null;
            if (!res.sync_id) {
              throw new PluginPortError("plugin_not_found");
            }
            const found = await port.getPlugin(res.sync_id);
            if (found) return found;
            throw new PluginPortError("plugin_not_found");
          } catch (err) {
            if (err instanceof ClaimConflictError) {
              throw err;
            }
            if (isPreviewStaleError(err)) {
              lastServerGitPreview = null;
            }
            throw mapPluginUIServerError(err);
          }
        }

        let normalizedNonUI: NormalizedGitPlugin;
        if (serverPreviewMatch) {
          normalizedNonUI = normalizeServerPreview(
            serverPreviewMatch,
            trimmedUrl,
          );
          lastServerGitPreview = null;
        } else {
          // 复用刚经设备预检到的 commit + manifest，或现查一台在线设备的 PLUGIN_CATALOG。
          const resolved =
            lastInspectCache &&
            lastInspectCache.url === trimmedUrl &&
            lastInspectCache.ref === trimmedRef &&
            (trimmedPath === "" || lastInspectCache.path === trimmedPath)
              ? lastInspectCache
              : await resolveGitEntry(
                  trimmedUrl,
                  trimmedRef,
                  trimmedPath,
                  false,
                );
          normalizedNonUI = normalizeDeviceGitEntry(resolved);
        }
        payload = await resolveGitWorkspacePayload(
          normalizedNonUI,
          input.placement,
        );
      }

      let created: { sync_id: string; version: number };
      try {
        created = await api<{ sync_id: string; version: number }>(
          "/v1/workspace/plugins",
          {
            method: "POST",
            body: JSON.stringify({ payload }),
          },
        );
      } catch (err) {
        throw toPluginPortError(err);
      }

      // 手动添加的请求头 / 环境变量按密钥分发到全部在线设备，绝不写入同步定义。
      // 新建插件后各设备异步拉取账号快照，可能短暂返回 -32090（尚未同步到该插件），
      // 对每台设备按短间隔退避重试约 15 秒；仍未接住的设备点名提示，绝不记录或落盘密钥值。
      if (Object.keys(secretValues).length > 0) {
        const devices = await fetchExecutionDevices().catch(() => []);
        const onlineDevices = devices.filter(
          (d) => d.online && !d.protocol_mismatch,
        );
        const deviceOptions = buildDeviceOptions(onlineDevices);
        const nameByFp = new Map(
          deviceOptions.map((d) => [d.fingerprint, d.name]),
        );

        const failedDeviceNames: string[] = [];
        await Promise.all(
          onlineDevices.map(async (dev) => {
            const fp = dev.fingerprint;
            const startedAt = Date.now();
            let attempt = 0;
            while (true) {
              try {
                const res = await withRelayClient(machineTarget(fp), (c) =>
                  c.request(
                    rpcMethods.pluginSetSecrets,
                    {
                      subject: { kind: "plugin", id: created.sync_id },
                      values: secretValues,
                      remove: [],
                    },
                    { timeoutMs: PLUGIN_DEVICE_ACTION_TIMEOUT_MS },
                  ),
                );
                liveDeviceOverlay.set(
                  `${fp}:${created.sync_id}`,
                  buildSecretsOverlay(res.secretsSet),
                );
                return;
              } catch (err) {
                const isNotFound =
                  err instanceof RelayError &&
                  err.code === ERR_CODE_PLUGIN_NOT_FOUND;
                const elapsed = Date.now() - startedAt;
                const remaining = SECRET_PROPAGATION_BUDGET_MS - elapsed;
                if (!isNotFound || remaining <= 0) {
                  failedDeviceNames.push(
                    nameByFp.get(fp) ?? deviceDisplayName(dev),
                  );
                  return;
                }
                const delay =
                  SECRET_PROPAGATION_DELAYS_MS[
                    Math.min(attempt, SECRET_PROPAGATION_DELAYS_MS.length - 1)
                  ];
                attempt++;
                await sleepMs(Math.min(delay, remaining));
              }
            }
          }),
        );

        if (failedDeviceNames.length > 0) {
          toast.warning(
            i18n.t("plugins.secretsPartialFailed", {
              devices: failedDeviceNames.join(", "),
            }),
          );
        }
      }

      const found = await port.getPlugin(created.sync_id);
      if (found) return found;
      throw new PluginPortError("plugin_not_found");
    },

    async installFromMarket(
      input: PluginInstallMarketInput,
    ): Promise<{ syncId?: string; appId?: string }> {
      const { item, deviceFingerprint } = input;
      if (item.kind === "app") {
        const isWebApp = item.appKind === "web";
        let fp = deviceFingerprint?.trim() ?? "";
        if (isWebApp) {
          // 网页应用由桌面端写入并随账号同步到达；agentred 拒绝 kind=web，只允许在线桌面端。
          const devices = await deviceRoster.get();
          const onlineDesktops = devices.filter(
            (d) => d.status === 1 && d.online && d.kind === "desktop",
          );
          if (fp) {
            const matched = onlineDesktops.find((d) => d.fingerprint === fp);
            if (!matched) {
              throw new PluginPortError(
                "no_online_device",
                i18n.t("apps.market.desktopRequired"),
              );
            }
          } else {
            const chosen = onlineDesktops[0];
            if (!chosen) {
              throw new PluginPortError(
                "no_online_device",
                i18n.t("apps.market.desktopRequired"),
              );
            }
            fp = chosen.fingerprint;
          }
        } else {
          if (!fp) throw new PluginPortError("no_online_device");
          await requireOnlineDevice(fp);
        }
        try {
          const res = await withRelayClient(machineTarget(fp), (c) =>
            c.request(
              rpcMethods.appInstall,
              {
                source: {
                  type: item.sourceSpec.archive ? "index" : "git",
                  url: item.sourceSpec.url ?? "",
                  ref: item.sourceSpec.ref ?? "",
                  commit: item.sourceSpec.commit ?? "",
                  path: item.sourceSpec.path ?? "",
                  archive: item.sourceSpec.archive ?? "",
                  sha256: item.sourceSpec.sha256 ?? "",
                },
                config: {},
                secrets: {},
              },
              { timeoutMs: PLUGIN_APP_INSTALL_TIMEOUT_MS },
            ),
          );
          const rawAppId = res.app?.id || item.key;
          return {
            appId: isWebApp ? rawAppId : encodeProgramAppId(fp, rawAppId),
          };
        } catch (err) {
          throw toPluginPortError(err, "app");
        }
      }

      const cached = catalogEntryByItemId.get(item.id);
      let entry = cached?.entry;
      let commit = item.sourceSpec.commit || cached?.commit || "";
      let manifest = entry?.manifest;

      // 带界面的市场插件走服务端 /v1/plugins/preview + /v1/plugins/install，不依赖在线设备。
      if (item.ui || manifest?.ui) {
        const chosenFp = deviceFingerprint?.trim() ?? "";
        const itemRequiresDevice =
          item.placementRequired === "device" ||
          Boolean(item.events && item.events.length > 0) ||
          Boolean(item.callbacks && item.callbacks.length > 0) ||
          Boolean(manifest && manifestRequiresDevice(manifest));
        if (itemRequiresDevice && !chosenFp) {
          throw new PluginPortError("device_placement_required");
        }

        const previewSource: WireServerSourceRef = {
          type: item.sourceSpec.archive ? "index" : "git",
          url: item.sourceSpec.url || OFFICIAL_SOURCE_URL,
          ...(item.sourceSpec.ref ? { ref: item.sourceSpec.ref } : {}),
          ...(commit ? { commit } : {}),
          ...(entry?.path || item.sourceSpec.path
            ? { path: entry?.path || item.sourceSpec.path }
            : {}),
          ...(entry?.archive || item.sourceSpec.archive
            ? { archive: entry?.archive || item.sourceSpec.archive }
            : {}),
          ...(entry?.sha256 || item.sourceSpec.sha256
            ? { sha256: entry?.sha256 || item.sourceSpec.sha256 }
            : {}),
          ...(item.sourceSyncId ? { source_sync_id: item.sourceSyncId } : {}),
        };

        const previewBasis = JSON.stringify(previewSource);
        const pending = marketPreviewCache.get(item.id);
        let preview =
          pending?.basis === previewBasis ? pending.preview : undefined;
        if (!preview) {
          try {
            preview = await serverInstall.preview<WirePluginManifest>({
              key: item.key,
              source: previewSource,
            });
          } catch (err) {
            throw mapPluginUIServerError(err);
          }
        }

        if (manifestRequiresDevice(preview.manifest) && !chosenFp) {
          throw new PluginPortError("device_placement_required");
        }

        // 核对用户确认弹窗看到的能力是否覆盖了服务端预检到的真实清单；多出未展示的能力时拒绝安装并更新缓存，要求重新确认。
        const shownCapabilities = {
          permissions: item.permissions,
          domains: item.domains,
          callbacks: item.callbacks,
          events: item.events,
          servers: manifest?.servers,
          ui: item.ui ?? manifest?.ui,
        };
        if (
          previewHasUnshownCapabilities(shownCapabilities, preview.manifest)
        ) {
          marketOverrideByKey.set(`${item.sourceSyncId}:${item.key}`, {
            basis: cached?.basis ?? "",
            version: preview.version,
            commit: preview.source.commit,
            manifest: preview.manifest,
            conflicts: wireClaimConflictsToView(preview.conflicts),
          });
          marketPreviewCache.delete(item.id);
          throw new PreviewStaleError();
        }

        if (
          !conflictsCoveredByReplace(preview.conflicts, input.replaceSyncIds)
        ) {
          marketPreviewCache.set(item.id, {
            basis: previewBasis,
            preview,
          });
          throw new ClaimConflictError(
            wireClaimConflictsToView(preview.conflicts) ?? [],
          );
        }

        const placement = chosenFp
          ? { mode: "device", device_fingerprint: chosenFp }
          : undefined;
        try {
          const res = await serverInstall.install(`market:${item.id}`, {
            key: preview.key,
            source: preview.source,
            files: extractManifestUIFiles(preview.manifest.ui),
            ...(placement ? { placement } : {}),
            ...(input.replaceSyncIds?.length
              ? { replace_sync_ids: input.replaceSyncIds }
              : {}),
          });
          marketPreviewCache.delete(item.id);
          marketOverrideByKey.delete(`${item.sourceSyncId}:${item.key}`);
          await fetchPluginRows().catch(() => {});
          return { syncId: res.sync_id };
        } catch (err) {
          if (err instanceof ClaimConflictError) {
            marketPreviewCache.set(item.id, {
              basis: previewBasis,
              preview,
            });
            throw err;
          }
          if (isPreviewStaleError(err)) {
            marketPreviewCache.delete(item.id);
          }
          throw mapPluginUIServerError(err);
        }
      }

      const isGitSource =
        item.sourceSpec.type === "git" || !item.sourceSpec.archive;
      // 控制台安装 git / index 插件时定义须携带 commit + manifest；自定义来源先经 server
      // 读取、仅在 server 无法触达时回落到在线设备，官方来源回落到在线设备的 PLUGIN_CATALOG。
      if (!manifest || (isGitSource && !commit)) {
        const srcUrl = item.sourceSpec.url || OFFICIAL_SOURCE_URL;
        const srcRef = item.sourceSpec.ref || "";
        const sourceSyncId = item.sourceSpec.sourceSyncId;
        const { doc } =
          sourceSyncId && sourceSyncId !== OFFICIAL_SOURCE_SYNC_ID
            ? await fetchCustomSourceCatalog(
                sourceSyncId,
                srcUrl,
                srcRef,
                false,
              )
            : await fetchCatalogViaOnlineDevice(srcUrl, srcRef, false);
        const matched = doc.plugins?.find(
          (e) =>
            e.id === item.key ||
            (item.sourceSpec.path && e.path === item.sourceSpec.path),
        );
        if (matched) {
          entry = matched;
          manifest = matched.manifest ?? manifest;
        }
        if (doc.commit) {
          commit = doc.commit;
        }
      }

      const finalManifest: WirePluginManifest = manifest ?? {
        display_name: item.name,
        publisher: item.publisher,
        categories: item.categories,
        permissions: item.permissions,
        domains: item.domains,
        callbacks: item.callbacks,
        events: item.events,
        homepage: item.homepage,
      };

      const requiresDevice =
        item.placementRequired === "device" ||
        manifestRequiresDevice(finalManifest);
      let placement: { mode: string; device_fingerprint?: string } = {
        mode: "session",
      };
      if (requiresDevice || deviceFingerprint) {
        const fp = deviceFingerprint?.trim();
        if (!fp) throw new PluginPortError("no_online_device");
        placement = { mode: "device", device_fingerprint: fp };
      }

      const payload: WirePluginPayload = {
        key: item.key,
        name: item.name,
        version: entry?.version || item.version || "0.0.0",
        description: entry?.description || item.description,
        icon: entry?.icon || item.icon,
        enabled: true,
        source: {
          type: item.sourceSpec.archive ? "index" : "git",
          url: item.sourceSpec.url || OFFICIAL_SOURCE_URL,
          ref: item.sourceSpec.ref || undefined,
          commit: commit || undefined,
          path: entry?.path || item.sourceSpec.path || undefined,
          archive: entry?.archive || item.sourceSpec.archive || undefined,
          sha256: entry?.sha256 || item.sourceSpec.sha256 || undefined,
          source_sync_id: item.sourceSyncId || undefined,
        },
        manifest: finalManifest,
        config: {},
        placement,
        tool_modes: {},
        agent_sync_ids: [],
        link: defaultLinkForManifest(finalManifest),
      };

      try {
        const created = await api<{ sync_id: string; version: number }>(
          "/v1/workspace/plugins",
          {
            method: "POST",
            body: JSON.stringify({ payload }),
          },
        );
        return { syncId: created.sync_id };
      } catch (err) {
        throw toPluginPortError(err);
      }
    },

    async updatePlugin(
      syncId: string,
      options?: { replaceSyncIds?: string[] },
    ): Promise<PluginView> {
      if (!pluginsBySyncId.has(syncId)) {
        await fetchPluginRows();
      }
      const row = pluginsBySyncId.get(syncId);
      if (!row) throw new PluginPortError("plugin_not_found");

      const cachedEntry = findCachedEntryForPlugin(row);

      const runServerUpdate = async (
        sourceOverride?: WireServerSourceRef,
      ): Promise<PluginView> => {
        const basis = catalogBasis(cachedEntry?.entry, cachedEntry?.commit);
        const previewBasis = `${row.version}:${basis}`;
        const pending = updatePreviewCache.get(syncId);
        let preview =
          pending?.basis === previewBasis ? pending.preview : undefined;
        if (!preview) {
          const baseSrc = sourceOverride ?? row.payload.source;
          const nextEntry = cachedEntry?.entry;
          const previewSource: WireServerSourceRef =
            baseSrc.type === "index"
              ? {
                  type: "index",
                  url: baseSrc.url || OFFICIAL_SOURCE_URL,
                  ...(nextEntry?.archive || baseSrc.archive
                    ? { archive: nextEntry?.archive || baseSrc.archive }
                    : {}),
                  ...(nextEntry?.sha256 || baseSrc.sha256
                    ? { sha256: nextEntry?.sha256 || baseSrc.sha256 }
                    : {}),
                  ...(baseSrc.source_sync_id
                    ? { source_sync_id: baseSrc.source_sync_id }
                    : {}),
                }
              : {
                  type: "git",
                  url: baseSrc.url || OFFICIAL_SOURCE_URL,
                  ...(baseSrc.ref ? { ref: baseSrc.ref } : {}),
                  ...(nextEntry?.path || baseSrc.path
                    ? { path: nextEntry?.path || baseSrc.path }
                    : {}),
                  ...(baseSrc.source_sync_id
                    ? { source_sync_id: baseSrc.source_sync_id }
                    : {}),
                };
          try {
            preview = await serverInstall.preview<WirePluginManifest>({
              sync_id: syncId,
              key: row.payload.key,
              source: previewSource,
            });
          } catch (err) {
            throw mapPluginUIServerError(err);
          }
        }

        const shownUpdate = computeUpdateAvailable(
          row,
          cachedEntry?.entry,
          cachedEntry?.commit,
          pluginsBySyncId.values(),
          updateOverrideBySyncId.get(syncId),
        );
        if (
          updatePreviewHasUnshownChanges(shownUpdate?.changes, preview.changes)
        ) {
          updateOverrideBySyncId.set(syncId, {
            basis,
            rowVersion: row.version,
            version: preview.version,
            commit: preview.source.commit,
            manifest: preview.manifest,
            changes: wirePluginChangesToDiff(preview.changes),
            conflicts: wireClaimConflictsToView(preview.conflicts),
          });
          updatePreviewCache.delete(syncId);
          throw new PreviewStaleError();
        }

        if (
          !conflictsCoveredByReplace(preview.conflicts, options?.replaceSyncIds)
        ) {
          updatePreviewCache.set(syncId, { basis: previewBasis, preview });
          throw new ClaimConflictError(
            wireClaimConflictsToView(preview.conflicts) ?? [],
          );
        }

        try {
          await serverInstall.install(`update:${syncId}`, {
            sync_id: syncId,
            key: preview.key,
            source: preview.source,
            files: extractManifestUIFiles(preview.manifest.ui),
            ...(options?.replaceSyncIds?.length
              ? { replace_sync_ids: options.replaceSyncIds }
              : {}),
          });
          updatePreviewCache.delete(syncId);
          updateOverrideBySyncId.delete(syncId);
        } catch (err) {
          if (err instanceof ClaimConflictError) {
            updatePreviewCache.set(syncId, { basis: previewBasis, preview });
            throw err;
          }
          if (isPreviewStaleError(err)) {
            updatePreviewCache.delete(syncId);
          }
          throw mapPluginUIServerError(err);
        }

        const updated = await port.getPlugin(syncId);
        if (updated) return updated;
        throw new PluginPortError("plugin_not_found");
      };

      if (row.payload.manifest.ui || cachedEntry?.entry.manifest?.ui) {
        return runServerUpdate();
      }

      const srcUrl = row.payload.source.url || OFFICIAL_SOURCE_URL;
      const srcRef = row.payload.source.ref || "";
      const { doc } = await fetchCatalogViaOnlineDevice(srcUrl, srcRef, true);
      const matched = doc.plugins?.find((e) => e.id === row.payload.key);
      if (!matched) {
        throw new PluginPortError("manifest_invalid");
      }
      if (matched.manifest?.ui) {
        return runServerUpdate({
          ...row.payload.source,
          archive: matched.archive || row.payload.source.archive,
          sha256: matched.sha256 || row.payload.source.sha256,
          path: matched.path || row.payload.source.path,
        });
      }
      const nextManifest = matched.manifest ?? row.payload.manifest;
      // 仅保留新清单仍声明的非密钥配置项，避免未声明键被同步守卫拒绝。
      const allowedNonSecret = new Set(
        (nextManifest.config ?? []).filter((c) => !c.secret).map((c) => c.key),
      );
      const buildUpdateBody = (currentRow: WorkspacePluginRow) => {
        const nextConfig: Record<string, string> = {};
        for (const [k, v] of Object.entries(currentRow.payload.config ?? {})) {
          if (allowedNonSecret.has(k)) nextConfig[k] = v;
        }
        const nextSource: WirePluginSourceRef = {
          ...currentRow.payload.source,
          commit: doc.commit || currentRow.payload.source.commit,
          archive: matched.archive || currentRow.payload.source.archive,
          sha256: matched.sha256 || currentRow.payload.source.sha256,
          path: matched.path || currentRow.payload.source.path,
        };
        return {
          sync_id: syncId,
          expected_version: versionsBySyncId.get(syncId),
          name:
            nextManifest.display_name ||
            matched.display_name ||
            matched.name ||
            currentRow.payload.name,
          version: matched.version || currentRow.payload.version,
          description: matched.description ?? currentRow.payload.description,
          icon: matched.icon || nextManifest.icon || currentRow.payload.icon,
          source: nextSource,
          manifest: nextManifest,
          config: nextConfig,
        };
      };

      const sendUpdate = (body: Record<string, unknown>) =>
        api<{ sync_id: string; version: number }>(
          "/v1/workspace/plugins/update",
          {
            method: "POST",
            body: JSON.stringify(body),
          },
        );

      try {
        await sendUpdate(buildUpdateBody(row));
      } catch (err) {
        if (
          err instanceof ApiError &&
          err.code === PLUGIN_CODES.PluginVersionConflict
        ) {
          await fetchPluginRows();
          const latestRow = pluginsBySyncId.get(syncId);
          if (!latestRow) {
            const msg = i18n.t("plugins.versionConflict");
            toast.error(msg);
            throw new PluginPortError("plugin_not_found", msg, { cause: err });
          }
          try {
            await sendUpdate(buildUpdateBody(latestRow));
          } catch (retryErr) {
            if (
              retryErr instanceof ApiError &&
              retryErr.code === PLUGIN_CODES.PluginVersionConflict
            ) {
              const msg = i18n.t("plugins.versionConflict");
              toast.error(msg);
              throw new PluginPortError("plugin_failed", msg, {
                cause: retryErr,
              });
            }
            throw toPluginPortError(retryErr);
          }
        } else {
          throw toPluginPortError(err);
        }
      }

      const updated = await port.getPlugin(syncId);
      if (updated) return updated;
      throw new PluginPortError("plugin_not_found");
    },

    async uninstallPlugin(syncId: string): Promise<void> {
      try {
        await api("/v1/workspace/plugins/delete", {
          method: "POST",
          body: JSON.stringify({ sync_id: syncId }),
        });
        versionsBySyncId.delete(syncId);
        pluginsBySyncId.delete(syncId);
      } catch (err) {
        throw toPluginPortError(err);
      }
    },

    async patchPlugin(
      syncId: string,
      patch: PluginPatchInput,
    ): Promise<PluginView> {
      if (!pluginsBySyncId.has(syncId)) {
        await fetchPluginRows().catch(() => {});
      }
      const baseRow = pluginsBySyncId.get(syncId);

      // 启用带界面的插件必须经 /v1/plugins/enable（/v1/workspace/plugins/update 会回 400）。
      const enableViaServer =
        patch.enabled === true && Boolean(baseRow?.payload.manifest.ui);
      if (enableViaServer) {
        try {
          const enableRes = await serverInstall.enable({
            sync_id: syncId,
            ...(patch.replaceSyncIds?.length
              ? { replace_sync_ids: patch.replaceSyncIds }
              : {}),
          });
          if (enableRes.version !== undefined && enableRes.version > 0) {
            versionsBySyncId.set(syncId, enableRes.version);
          }
        } catch (err) {
          throw mapPluginUIServerError(err);
        }
      }

      const hasWorkspaceFields =
        (!enableViaServer && patch.enabled !== undefined) ||
        patch.placement !== undefined ||
        patch.config !== undefined ||
        patch.toolModes !== undefined ||
        patch.agentSyncIds !== undefined ||
        patch.autoGrant !== undefined ||
        patch.excludedAgentSyncIds !== undefined ||
        patch.link !== undefined;

      if (!hasWorkspaceFields) {
        const updated = await port.getPlugin(syncId);
        if (updated) return updated;
        throw new PluginPortError("plugin_not_found");
      }

      const buildBody = (
        expectedVersion: number | undefined,
        mergedFromLatest?: WorkspacePluginRow,
      ): Record<string, unknown> => {
        const body: Record<string, unknown> = {
          sync_id: syncId,
        };
        if (expectedVersion !== undefined) {
          body.expected_version = expectedVersion;
        }
        if (!enableViaServer && patch.enabled !== undefined) {
          body.enabled = patch.enabled;
        }
        if (patch.placement !== undefined) {
          body.placement = {
            mode: patch.placement.mode,
            device_fingerprint: patch.placement.deviceFingerprint ?? "",
          };
        }
        if (patch.config !== undefined) {
          body.config = mergedFromLatest
            ? mergeMapDiff(
                baseRow?.payload.config,
                patch.config,
                mergedFromLatest.payload.config,
              )
            : patch.config;
        }
        if (patch.toolModes !== undefined) {
          body.tool_modes = mergedFromLatest
            ? mergeMapDiff(
                baseRow?.payload.tool_modes,
                patch.toolModes,
                mergedFromLatest.payload.tool_modes,
              )
            : patch.toolModes;
        }
        if (patch.agentSyncIds !== undefined) {
          body.agent_sync_ids = mergedFromLatest
            ? mergeListDiff(
                baseRow?.payload.agent_sync_ids,
                patch.agentSyncIds,
                mergedFromLatest.payload.agent_sync_ids,
              )
            : patch.agentSyncIds;
        }
        if (patch.autoGrant !== undefined) {
          body.auto_grant = patch.autoGrant;
        }
        if (patch.excludedAgentSyncIds !== undefined) {
          body.excluded_agent_sync_ids = mergedFromLatest
            ? mergeListDiff(
                baseRow?.payload.excluded_agent_sync_ids,
                patch.excludedAgentSyncIds,
                mergedFromLatest.payload.excluded_agent_sync_ids,
              )
            : patch.excludedAgentSyncIds;
        }
        if (patch.link !== undefined) {
          const finalLink = mergedFromLatest
            ? mergeLinkDiff(
                wireLinkToView(baseRow?.payload.link),
                patch.link,
                wireLinkToView(mergedFromLatest.payload.link),
              )
            : patch.link;
          body.link = viewLinkToWire(finalLink);
        }
        return body;
      };

      const sendPatch = (body: Record<string, unknown>) =>
        api("/v1/workspace/plugins/update", {
          method: "POST",
          body: JSON.stringify(body),
        });

      try {
        await sendPatch(buildBody(versionsBySyncId.get(syncId)));
      } catch (err) {
        if (
          err instanceof ApiError &&
          err.code === PLUGIN_CODES.PluginVersionConflict
        ) {
          // 版本冲突时重新拉取最新行，仅把用户改动的键/项叠到最新版本上重试一次，绝不丢弃并发写入方的键。
          await fetchPluginRows();
          const latestRow = pluginsBySyncId.get(syncId);
          if (!latestRow) {
            const msg = i18n.t("plugins.versionConflict");
            toast.error(msg);
            throw new PluginPortError("plugin_not_found", msg, { cause: err });
          }
          try {
            await sendPatch(buildBody(versionsBySyncId.get(syncId), latestRow));
          } catch (retryErr) {
            if (
              retryErr instanceof ApiError &&
              retryErr.code === PLUGIN_CODES.PluginVersionConflict
            ) {
              const msg = i18n.t("plugins.versionConflict");
              toast.error(msg);
              throw new PluginPortError("plugin_failed", msg, {
                cause: retryErr,
              });
            }
            throw toPluginPortError(retryErr);
          }
        } else {
          throw toPluginPortError(err);
        }
      }
      const updated = await port.getPlugin(syncId);
      if (updated) return updated;
      throw new PluginPortError("plugin_not_found");
    },

    async setSecrets(
      syncId: string,
      input: { secrets: Record<string, string>; deviceFingerprints: string[] },
    ): Promise<void> {
      if (input.deviceFingerprints.length === 0) return;
      for (const fp of input.deviceFingerprints) {
        await requireOnlineDevice(fp);
      }
      try {
        await Promise.all(
          input.deviceFingerprints.map(async (fp) => {
            const res = await withRelayClient(machineTarget(fp), (c) =>
              c.request(
                rpcMethods.pluginSetSecrets,
                {
                  subject: { kind: "plugin", id: syncId },
                  values: input.secrets,
                  remove: [],
                },
                { timeoutMs: PLUGIN_DEVICE_ACTION_TIMEOUT_MS },
              ),
            );
            liveDeviceOverlay.set(
              `${fp}:${syncId}`,
              buildSecretsOverlay(res.secretsSet),
            );
          }),
        );
      } catch (err) {
        throw toPluginPortError(err);
      }
    },

    async startOAuth(
      syncId: string,
      deviceFingerprint: string,
    ): Promise<PluginOAuthStartResult> {
      // 在任何 await 之前同步打开空白标签页（保留用户点击手势，避免被浏览器拦截），
      // 立即清空 opener 防止反向 tabnabbing；拿到授权 URL 后再跳转，失败则关闭。
      let popup: Window | null = null;
      if (!options.openExternalUrl && typeof window !== "undefined") {
        popup = window.open("", "_blank");
        if (popup) {
          try {
            popup.opener = null;
          } catch {
            // 某些浏览器环境 opener 只读时忽略
          }
        }
      }
      const closePopup = () => {
        if (popup && !popup.closed) {
          popup.close();
        }
      };

      try {
        await requireOnlineDevice(deviceFingerprint);
        const redirectUri = `${window.location.origin}${PLUGIN_OAUTH_CALLBACK_PATH}`;
        const res = await withRelayClient(
          machineTarget(deviceFingerprint),
          (c) =>
            c.request(
              rpcMethods.pluginOAuthStart,
              { pluginSyncId: syncId, redirectUri },
              { timeoutMs: PLUGIN_OAUTH_START_TIMEOUT_MS },
            ),
        );
        const state = res.state ?? "";
        const authorizeUrl = res.authorizeUrl ?? "";
        const expiresAt = Number(res.expiresAt || 0) || undefined;
        if (state) {
          const pending = {
            fingerprint: deviceFingerprint,
            pluginSyncId: syncId,
            expiresAt,
          };
          savePendingPluginOAuth(state, pending);
          oauthResponders.get(state)?.();
          oauthResponders.set(
            state,
            registerPendingPluginOAuthResponder(state, pending),
          );
        }
        if (authorizeUrl && isSafeHttpUrl(authorizeUrl)) {
          if (options.openExternalUrl) {
            options.openExternalUrl(authorizeUrl);
          } else if (popup && !popup.closed) {
            if (typeof popup.location?.replace === "function") {
              popup.location.replace(authorizeUrl);
            } else {
              popup.location.href = authorizeUrl;
            }
          } else {
            // 浏览器拦截了弹窗时通过带操作按钮的 toast 让用户在新的点击手势里打开授权页。
            toast.info(i18n.t("plugins.oauth.popupBlocked"), {
              action: {
                label: i18n.t("plugins.oauth.openSignIn"),
                onClick: () => {
                  window.open(authorizeUrl, "_blank", "noopener,noreferrer");
                },
              },
            });
          }
        } else {
          closePopup();
        }
        return {
          authorizeUrl: authorizeUrl || undefined,
          state: state || undefined,
          expiresAt,
        };
      } catch (err) {
        closePopup();
        throw toPluginPortError(err);
      }
    },

    async logoutOAuth(
      syncId: string,
      deviceFingerprint: string,
    ): Promise<void> {
      await requireOnlineDevice(deviceFingerprint);
      try {
        await withRelayClient(machineTarget(deviceFingerprint), (c) =>
          c.request(
            rpcMethods.pluginSetSecrets,
            {
              subject: { kind: "plugin", id: syncId },
              values: {},
              remove: ["_oauth"],
            },
            { timeoutMs: PLUGIN_DEVICE_ACTION_TIMEOUT_MS },
          ),
        );
        liveDeviceOverlay.delete(`${deviceFingerprint}:${syncId}`);
      } catch (err) {
        throw toPluginPortError(err);
      }
    },

    async retryDevice(
      syncId: string,
      deviceFingerprint: string,
    ): Promise<void> {
      await requireOnlineDevice(deviceFingerprint);
      try {
        const res = await withRelayClient(
          machineTarget(deviceFingerprint),
          (c) =>
            c.request(
              rpcMethods.pluginRetry,
              { pluginSyncId: syncId },
              { timeoutMs: PLUGIN_RETRY_TIMEOUT_MS },
            ),
        );
        if (res.plugin) {
          liveDeviceOverlay.set(`${deviceFingerprint}:${syncId}`, {
            at: Date.now(),
            state: mapProtoDevicePluginState(res.plugin),
          });
        }
      } catch (err) {
        throw toPluginPortError(err);
      }
    },

    async getDeviceLog(
      syncId: string,
      deviceFingerprint: string,
    ): Promise<string> {
      await requireOnlineDevice(deviceFingerprint);
      try {
        const res = await withRelayClient(
          machineTarget(deviceFingerprint),
          (c) =>
            c.request(
              rpcMethods.pluginLog,
              { pluginSyncId: syncId },
              { timeoutMs: PLUGIN_DEVICE_ACTION_TIMEOUT_MS },
            ),
        );
        return res.text ?? "";
      } catch (err) {
        throw toPluginPortError(err);
      }
    },

    async startBind(syncId: string): Promise<PluginBindStartResult> {
      if (!pluginsBySyncId.has(syncId)) {
        await fetchPluginRows();
      }
      const row = pluginsBySyncId.get(syncId);
      const fp = row?.payload.placement.device_fingerprint?.trim();
      if (!fp) throw new PluginPortError("device_offline");
      await requireOnlineDevice(fp);
      try {
        const res = await withRelayClient(machineTarget(fp), (c) =>
          c.request(
            rpcMethods.pluginBindStart,
            { pluginSyncId: syncId },
            { timeoutMs: PLUGIN_DEVICE_ACTION_TIMEOUT_MS },
          ),
        );
        return {
          code: res.code ?? "",
          expiresAt: Number(res.expiresAt || 0),
          botHandle: row?.payload.manifest.bot_handle,
        };
      } catch (err) {
        throw toPluginPortError(err);
      }
    },

    async pollBindStatus(
      syncId: string,
      code: string,
      opts?: { confirm?: boolean; cancel?: boolean },
    ): Promise<PluginBindStatusResult> {
      if (!pluginsBySyncId.has(syncId)) {
        await fetchPluginRows();
      }
      const row = pluginsBySyncId.get(syncId);
      const fp = row?.payload.placement.device_fingerprint?.trim();
      if (!fp) throw new PluginPortError("device_offline");
      await requireOnlineDevice(fp);
      try {
        const res = await withRelayClient(machineTarget(fp), (c) =>
          c.request(
            rpcMethods.pluginBindStatus,
            {
              pluginSyncId: syncId,
              code,
              confirm: Boolean(opts?.confirm),
              cancel: Boolean(opts?.cancel),
            },
            { timeoutMs: PLUGIN_DEVICE_ACTION_TIMEOUT_MS },
          ),
        );
        const st = res.state;
        const state =
          st === "claimed" || st === "confirmed" || st === "expired"
            ? st
            : "waiting";
        return {
          state,
          externalId: res.externalId || undefined,
          name: res.name || undefined,
        };
      } catch (err) {
        throw toPluginPortError(err);
      }
    },

    async unbindPerson(syncId: string, externalId: string): Promise<void> {
      const sendUnbind = () =>
        api("/v1/workspace/plugins/update", {
          method: "POST",
          body: JSON.stringify({
            sync_id: syncId,
            expected_version: versionsBySyncId.get(syncId),
            remove_person_external_id: externalId,
          }),
        });
      try {
        await sendUnbind();
      } catch (err) {
        if (
          err instanceof ApiError &&
          err.code === PLUGIN_CODES.PluginVersionConflict
        ) {
          await fetchPluginRows();
          try {
            await sendUnbind();
          } catch (retryErr) {
            if (
              retryErr instanceof ApiError &&
              retryErr.code === PLUGIN_CODES.PluginVersionConflict
            ) {
              const msg = i18n.t("plugins.versionConflict");
              toast.error(msg);
              throw new PluginPortError("plugin_failed", msg, {
                cause: retryErr,
              });
            }
            throw toPluginPortError(retryErr);
          }
        } else {
          throw toPluginPortError(err);
        }
      }
    },

    async listSources(): Promise<MarketSourceView[]> {
      const customRows = await fetchCustomSources();
      const officialStatus = sourceStatusBySyncId.get(OFFICIAL_SOURCE_SYNC_ID);
      const out: MarketSourceView[] = [
        {
          syncId: OFFICIAL_SOURCE_SYNC_ID,
          name: officialSourceName(),
          url: OFFICIAL_SOURCE_URL,
          official: true,
          fetchedAt: officialStatus?.fetchedAt,
          stale: officialStatus?.stale,
          error: officialStatus?.error,
          errorCode: officialStatus?.errorCode,
        },
      ];
      for (const row of customRows) {
        const st = sourceStatusBySyncId.get(row.sync_id);
        out.push({
          syncId: row.sync_id,
          name: row.payload.name,
          url: row.payload.url,
          ref: row.payload.ref || undefined,
          official: false,
          fetchedAt: st?.fetchedAt,
          stale: st?.stale,
          error: st?.error,
          errorCode: st?.errorCode,
        });
      }
      return out;
    },

    async addSource(input: {
      name?: string;
      url: string;
      ref?: string;
    }): Promise<MarketSourceView> {
      try {
        const res = await api<{ sync_id: string; version: number }>(
          "/v1/workspace/plugin-sources",
          {
            method: "POST",
            body: JSON.stringify({
              name: input.name?.trim() || "",
              url: input.url.trim(),
              ref: input.ref?.trim() || "",
            }),
          },
        );
        const sources = await port.listSources();
        const found = sources.find((s) => s.syncId === res.sync_id);
        if (found) return found;
        return {
          syncId: res.sync_id,
          name: input.name?.trim() || input.url.trim(),
          url: input.url.trim(),
          ref: input.ref?.trim() || undefined,
          official: false,
        };
      } catch (err) {
        throw toPluginPortError(err);
      }
    },

    async removeSource(syncId: string): Promise<void> {
      if (syncId === OFFICIAL_SOURCE_SYNC_ID) {
        throw new PluginPortError("official_source_protected");
      }
      try {
        await api("/v1/workspace/plugin-sources/delete", {
          method: "POST",
          body: JSON.stringify({ sync_id: syncId }),
        });
        catalogCacheBySource.delete(syncId);
        sourceStatusBySyncId.delete(syncId);
      } catch (err) {
        throw toPluginPortError(err);
      }
    },

    async getCatalog(opts?: {
      refresh?: boolean;
    }): Promise<MarketCatalogResult> {
      const refresh = Boolean(opts?.refresh);
      const [pluginRows, customSources] = await Promise.all([
        fetchPluginRows().catch(() => [] as WorkspacePluginRow[]),
        fetchCustomSources().catch(() => [] as WorkspacePluginSourceRow[]),
      ]);

      const installedByKey = new Map<string, WorkspacePluginRow>();
      for (const row of pluginRows) {
        installedByKey.set(row.payload.key, row);
      }

      // 仅当至少一个自定义来源需要回落到在线设备时才查询一次在线设备并复用结果。
      let onlineDevicePromise: Promise<DeviceItem | null> | null = null;
      const getOnlineDevice = () => {
        if (!onlineDevicePromise) {
          onlineDevicePromise = pickOnlineDevice().catch(() => null);
        }
        return onlineDevicePromise;
      };

      interface SourceFetchOutcome {
        items: MarketCatalogItemView[];
        fetchedAt: number;
        stale: boolean;
        errorCode?: string;
        error?: string;
      }

      // 1. 官方目录：由 server 定时拉取并缓存。
      const loadOfficial = async (): Promise<SourceFetchOutcome> => {
        const officialSource: MarketSourceView = {
          syncId: OFFICIAL_SOURCE_SYNC_ID,
          name: officialSourceName(),
          url: OFFICIAL_SOURCE_URL,
          official: true,
        };
        try {
          const res = await api<OfficialCatalogResponse>("/v1/market/official");
          const fetchedAt = res.fetchedAt || res.catalog?.fetched_at || 0;
          const errCode = mapOfficialErrorCode(res.error);
          if (res.catalog) {
            catalogCacheBySource.set(OFFICIAL_SOURCE_SYNC_ID, {
              doc: res.catalog,
              fetchedAt,
              url: OFFICIAL_SOURCE_URL,
            });
            sourceStatusBySyncId.set(OFFICIAL_SOURCE_SYNC_ID, {
              fetchedAt,
              stale: Boolean(errCode),
              errorCode: errCode,
            });
            return {
              items: buildMarketItemsFromDoc(
                officialSource,
                res.catalog,
                installedByKey,
              ),
              fetchedAt,
              stale: Boolean(errCode),
              errorCode: errCode,
            };
          }
          const prev = catalogCacheBySource.get(OFFICIAL_SOURCE_SYNC_ID);
          const code = errCode ?? "catalog_fetch_failed";
          sourceStatusBySyncId.set(OFFICIAL_SOURCE_SYNC_ID, {
            fetchedAt: prev?.fetchedAt,
            stale: Boolean(prev),
            errorCode: code,
          });
          return {
            items: prev
              ? buildMarketItemsFromDoc(
                  officialSource,
                  prev.doc,
                  installedByKey,
                )
              : [],
            fetchedAt: 0,
            stale: Boolean(prev),
            errorCode: code,
          };
        } catch (err) {
          const mapped = toPluginPortError(err);
          const prev = catalogCacheBySource.get(OFFICIAL_SOURCE_SYNC_ID);
          sourceStatusBySyncId.set(OFFICIAL_SOURCE_SYNC_ID, {
            fetchedAt: prev?.fetchedAt,
            stale: Boolean(prev),
            errorCode: mapped.code,
            error: mapped.message,
          });
          return {
            items: prev
              ? buildMarketItemsFromDoc(
                  officialSource,
                  prev.doc,
                  installedByKey,
                )
              : [],
            fetchedAt: 0,
            stale: Boolean(prev),
            errorCode: mapped.code,
            error: mapped.message,
          };
        }
      };

      // 2. 自定义来源：先由 server 按 sync_id 读取，仅在 server 无法触达时回落到在线设备。
      const loadCustomSource = async (
        src: WorkspacePluginSourceRow,
      ): Promise<SourceFetchOutcome> => {
        const srcView: MarketSourceView = {
          syncId: src.sync_id,
          name: src.payload.name,
          url: src.payload.url,
          ref: src.payload.ref || undefined,
          official: false,
        };
        const staleFallback = (
          errorCode: string,
          error?: string,
        ): SourceFetchOutcome => {
          const prev = catalogCacheBySource.get(src.sync_id);
          sourceStatusBySyncId.set(src.sync_id, {
            fetchedAt: prev?.fetchedAt,
            stale: Boolean(prev),
            error,
            errorCode,
          });
          return {
            items: prev
              ? buildMarketItemsFromDoc(srcView, prev.doc, installedByKey)
              : [],
            fetchedAt: 0,
            stale: Boolean(prev),
            errorCode,
            error,
          };
        };

        let serverRes: SourceCatalogResponse;
        try {
          serverRes = await api<SourceCatalogResponse>(
            customSourceCatalogPath(src.sync_id, refresh),
          );
        } catch (err) {
          // 调用我们自己的 server 失败（网络、5xx 等）按普通错误处理，不回落到设备。
          const mapped = toPluginPortError(err);
          return staleFallback(mapped.code, mapped.message);
        }

        if (serverRes.catalog && !serverRes.error) {
          const fetchedAt =
            serverRes.fetchedAt || serverRes.catalog.fetched_at || Date.now();
          catalogCacheBySource.set(src.sync_id, {
            doc: serverRes.catalog,
            fetchedAt,
            url: src.payload.url,
          });
          sourceStatusBySyncId.set(src.sync_id, {
            fetchedAt,
            stale: false,
          });
          return {
            items: buildMarketItemsFromDoc(
              srcView,
              serverRes.catalog,
              installedByKey,
            ),
            fetchedAt,
            stale: false,
          };
        }

        if (!isServerUnreachableMarketError(serverRes.error)) {
          const mapped = mapCustomSourceServerError(serverRes.error);
          return staleFallback(mapped.code, mapped.message);
        }

        const onlineDevice = await getOnlineDevice();
        if (!onlineDevice) {
          return staleFallback(
            "catalog_fetch_failed",
            i18n.t("apps.market.sourceUnreachableOffline"),
          );
        }

        try {
          const res = await withRelayClient(
            machineTarget(onlineDevice.fingerprint),
            (c) =>
              c.request(
                rpcMethods.pluginCatalog,
                {
                  url: src.payload.url,
                  ref: src.payload.ref ?? "",
                  refresh,
                },
                { timeoutMs: PLUGIN_CATALOG_TIMEOUT_MS },
              ),
          );
          const doc = decodeCatalogJson(res.catalogJson);
          const fetchedAt = Number(res.fetchedAt || 0) || Date.now();
          if (doc) {
            catalogCacheBySource.set(src.sync_id, {
              doc,
              fetchedAt,
              url: src.payload.url,
            });
            const hasErr = Boolean(res.error);
            sourceStatusBySyncId.set(src.sync_id, {
              fetchedAt,
              stale: hasErr,
              error: res.error || undefined,
              errorCode: hasErr ? "catalog_fetch_failed" : undefined,
            });
            return {
              items: buildMarketItemsFromDoc(srcView, doc, installedByKey),
              fetchedAt,
              stale: hasErr,
              errorCode: hasErr ? "catalog_fetch_failed" : undefined,
              error: hasErr ? res.error : undefined,
            };
          }
          return staleFallback("catalog_fetch_failed", res.error || undefined);
        } catch (err) {
          const mapped = toPluginPortError(err);
          return staleFallback(mapped.code, mapped.message);
        }
      };

      const outcomes = await Promise.all([
        loadOfficial(),
        ...customSources.map((src) => loadCustomSource(src)),
      ]);

      const items: MarketCatalogItemView[] = [];
      let latestFetchedAt = 0;
      let anyStale = false;
      let firstErrorCode: string | undefined;
      let firstErrorRaw: string | undefined;
      for (const out of outcomes) {
        items.push(...out.items);
        if (out.fetchedAt > latestFetchedAt) latestFetchedAt = out.fetchedAt;
        if (out.stale) anyStale = true;
        if (!firstErrorCode && out.errorCode) {
          firstErrorCode = out.errorCode;
          firstErrorRaw = out.error;
        }
      }

      return {
        items,
        fetchedAt: latestFetchedAt || undefined,
        stale: anyStale || undefined,
        errorCode: firstErrorCode,
        error: firstErrorRaw,
        offlineOnly:
          items.length === 0 && firstErrorCode === "no_online_device"
            ? true
            : undefined,
      };
    },

    openApp: options.onOpenApp,
    openExternalUrl: options.openExternalUrl,

    dispose(): void {
      for (const stop of oauthResponders.values()) stop();
      oauthResponders.clear();
    },

    applyOAuthCompletion(state: string): void {
      const stop = oauthResponders.get(state);
      if (stop) {
        stop();
        oauthResponders.delete(state);
      }
      liveDeviceOverlay.clear();
    },
  };

  return port;
}

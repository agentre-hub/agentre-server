/**
 * 控制台带界面插件的服务端预览、安装、更新与启用通道（`/v1/plugins/*`）。
 *
 * - 经 `api()` 发出请求并传入长于服务端 2 分钟上限的单次超时，保留 401 登出、CSRF 与信封解析；
 * - 对并发重复触发的安装 / 更新 / 启用请求按操作键合并为同一在途 Promise，防止按钮双击重发；
 * - 业务码 31603–31609 一律按码转成稳定本地化原因，绝不透出服务端原始 `msg`；
 * - 接管冲突通过 HTTP 200 返回 `conflicts`，在此转换为带 `code: "claim_conflict"` 的错误交给共享弹窗确认。
 */
import {
  AGENTRE_UI_NAMESPACE,
  formatPluginErrorText,
  type PluginClaimConflictView,
  type PluginManifestUIView,
  type PluginUIClaimView,
  type PluginUpdateDiffChange,
} from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";
import { api, ApiError } from "@/lib/api";
import { PLUGIN_UI_CODES, type PluginUICode } from "@/lib/errorCodes";
import {
  PluginPortError,
  toPluginPortError,
  type KnownPluginErrorCode,
} from "@/lib/pluginRpcErrors";

/** 与 `pkg/syncwire.PluginUIAPIVersion` 对齐。 */
export const PLUGIN_UI_API_VERSION = 1;

/** 服务端下载与解压时限为 2 分钟；客户端取 3 分钟避免提前中止。 */
export const PLUGIN_UI_SERVER_TIMEOUT_MS = 180_000;

export const PATH_PLUGIN_PREVIEW = "/v1/plugins/preview";
export const PATH_PLUGIN_INSTALL = "/v1/plugins/install";
export const PATH_PLUGIN_ENABLE = "/v1/plugins/enable";

export interface WirePluginUIFile {
  path: string;
  sha256: string;
  size: number;
}

export interface WirePluginUIClaim {
  placement: string;
  name: string;
}

export interface WirePluginManifestUI {
  api: number;
  entry: WirePluginUIFile;
  assets?: WirePluginUIFile[];
  claims?: WirePluginUIClaim[];
  actions?: string[];
  domains?: string[];
  unsupported_placements?: string[];
}

export interface WirePluginClaimConflict {
  sync_id: string;
  name: string;
  claims: WirePluginUIClaim[];
}

export interface WirePluginChange {
  kind: string;
  target?: string;
  old?: string;
  new?: string;
}

export interface WireServerSourceRef {
  type: string;
  url?: string;
  ref?: string;
  commit?: string;
  path?: string;
  archive?: string;
  sha256?: string;
  source_sync_id?: string;
}

export interface WireServerPreviewRequest {
  sync_id?: string;
  key?: string;
  source: WireServerSourceRef;
}

export interface WireServerPreview<TManifest = Record<string, unknown>> {
  key: string;
  name: string;
  version: string;
  description?: string;
  icon?: string;
  source: WireServerSourceRef;
  manifest: TManifest & { ui?: WirePluginManifestUI };
  changes?: WirePluginChange[];
  conflicts?: WirePluginClaimConflict[];
}

export interface WireServerInstallRequest {
  sync_id?: string;
  key: string;
  source: WireServerSourceRef;
  files?: WirePluginUIFile[];
  placement?: {
    mode: string;
    device_fingerprint?: string;
  };
  disabled?: boolean;
  replace_sync_ids?: string[];
}

export interface WireServerInstallResult<TPayload = unknown> {
  sync_id?: string;
  version?: number;
  payload?: TPayload;
  conflicts?: WirePluginClaimConflict[];
}

export interface WireServerEnableRequest {
  sync_id: string;
  replace_sync_ids?: string[];
}

export interface WireServerEnableResult {
  version?: number;
  conflicts?: WirePluginClaimConflict[];
}

/** 带有 `conflicts` 载荷的接管冲突错误，供共享包 `extractClaimConflicts` 识别。 */
export class ClaimConflictError extends PluginPortError {
  readonly conflicts: PluginClaimConflictView[];

  constructor(conflicts: PluginClaimConflictView[]) {
    super(
      "claim_conflict",
      formatPluginErrorText(
        "claim_conflict",
        i18n.getFixedT(null, AGENTRE_UI_NAMESPACE),
      ),
    );
    this.name = "ClaimConflictError";
    this.conflicts = conflicts;
  }
}

/** 预览后内容已变化（31608 或目录展示与实际预检能力不符），要求页面刷新后重新确认。 */
export class PreviewStaleError extends PluginPortError {
  readonly previewStale = true;

  constructor(options?: ErrorOptions) {
    super(
      "update_confirm_required",
      i18n.t("plugins.serverInstall.previewStale"),
      options,
    );
    this.name = "PreviewStaleError";
  }
}

export function isPreviewStalePortError(err: unknown): boolean {
  return err instanceof PreviewStaleError;
}

export interface PluginUIErrorMapping {
  readonly code: KnownPluginErrorCode;
  readonly localize: () => string;
}

function formatSharedUIError(code: KnownPluginErrorCode): string {
  return formatPluginErrorText(
    code,
    i18n.getFixedT(null, AGENTRE_UI_NAMESPACE),
  );
}

/**
 * 31603–31609 全部业务码的一对一本地化映射表。
 * 绝不透出服务端原始 `msg`；已有准确共享文案的复用共享包，其余使用控制台双语文案。
 */
export const PLUGIN_UI_ERROR_MAP: Readonly<
  Record<PluginUICode, PluginUIErrorMapping>
> = {
  [PLUGIN_UI_CODES.PluginSourceRefused]: {
    code: "source_invalid",
    localize: () => i18n.t("plugins.serverInstall.sourceRefused"),
  },
  [PLUGIN_UI_CODES.PluginSourceUnavailable]: {
    code: "download_failed",
    localize: () => i18n.t("plugins.serverInstall.sourceUnavailable"),
  },
  [PLUGIN_UI_CODES.PluginSourceTooLarge]: {
    code: "payload_too_large",
    localize: () => i18n.t("plugins.serverInstall.sourceTooLarge"),
  },
  [PLUGIN_UI_CODES.PluginChecksumMismatch]: {
    code: "checksum_mismatch",
    localize: () => formatSharedUIError("checksum_mismatch"),
  },
  [PLUGIN_UI_CODES.PluginManifestInvalid]: {
    code: "manifest_invalid",
    localize: () => formatSharedUIError("manifest_invalid"),
  },
  [PLUGIN_UI_CODES.PluginPreviewStale]: {
    code: "update_confirm_required",
    localize: () => i18n.t("plugins.serverInstall.previewStale"),
  },
  [PLUGIN_UI_CODES.PluginStorageFull]: {
    code: "payload_too_large",
    localize: () => i18n.t("plugins.serverInstall.storageFull"),
  },
};

export function isSourceRefusedOrUnavailableError(err: unknown): boolean {
  return (
    err instanceof ApiError &&
    (err.code === PLUGIN_UI_CODES.PluginSourceRefused ||
      err.code === PLUGIN_UI_CODES.PluginSourceUnavailable)
  );
}

export function isPreviewStaleError(err: unknown): boolean {
  return (
    err instanceof ApiError && err.code === PLUGIN_UI_CODES.PluginPreviewStale
  );
}

/** 判断 31607 是否因为仓库根目录缺少 `plugin.json`（清单存在但非法时返回 false）。 */
export function isMissingRootManifestError(err: unknown): boolean {
  if (!(err instanceof ApiError)) return false;
  if (err.code !== PLUGIN_UI_CODES.PluginManifestInvalid) return false;
  if (!err.data || typeof err.data !== "object") return false;
  const problem = err.data as Record<string, unknown>;
  return (
    problem.path === "plugin.json" &&
    (!problem.field || problem.field === "") &&
    problem.detail === "file does not exist"
  );
}

export function mapPluginUIServerError(err: unknown): PluginPortError {
  if (err instanceof ClaimConflictError) return err;
  if (err instanceof PreviewStaleError) return err;
  if (err instanceof PluginPortError) return err;
  if (err instanceof ApiError) {
    if (err.code === PLUGIN_UI_CODES.PluginPreviewStale) {
      return new PreviewStaleError({ cause: err });
    }
    const entry = PLUGIN_UI_ERROR_MAP[err.code as PluginUICode];
    if (entry) {
      return new PluginPortError(entry.code, entry.localize(), { cause: err });
    }
  }
  return toPluginPortError(err);
}

export function wireManifestUIToView(
  ui?: WirePluginManifestUI,
): PluginManifestUIView | undefined {
  if (!ui) return undefined;
  return {
    api: ui.api,
    supported: ui.api <= PLUGIN_UI_API_VERSION,
    claims: ui.claims?.length
      ? ui.claims.map((c) => ({ placement: c.placement, name: c.name }))
      : undefined,
    actions: ui.actions?.length ? [...ui.actions] : undefined,
    domains: ui.domains?.length ? [...ui.domains] : undefined,
    unsupportedPlacements: ui.unsupported_placements?.length
      ? [...ui.unsupported_placements]
      : undefined,
  };
}

export function wireClaimConflictsToView(
  conflicts?: readonly WirePluginClaimConflict[],
): PluginClaimConflictView[] | undefined {
  if (!conflicts?.length) return undefined;
  return conflicts.map((c) => ({
    syncId: c.sync_id,
    name: c.name,
    claims: (c.claims ?? []).map((cl) => ({
      placement: cl.placement,
      name: cl.name,
    })),
  }));
}

export function extractManifestUIFiles(
  ui?: WirePluginManifestUI,
): WirePluginUIFile[] {
  if (!ui) return [];
  return [
    { path: ui.entry.path, sha256: ui.entry.sha256, size: ui.entry.size },
    ...(ui.assets ?? []).map((a) => ({
      path: a.path,
      sha256: a.sha256,
      size: a.size,
    })),
  ];
}

export function isUIOnlyManifest(
  manifest?: {
    ui?: unknown;
    servers?: unknown[];
    skills?: unknown[];
    events?: unknown[];
    callbacks?: unknown[];
  },
  link?: unknown,
): boolean {
  if (!manifest?.ui) return false;
  return (
    !(manifest.servers && manifest.servers.length > 0) &&
    !(manifest.skills && manifest.skills.length > 0) &&
    !(manifest.events && manifest.events.length > 0) &&
    !(manifest.callbacks && manifest.callbacks.length > 0) &&
    !link
  );
}

/** 界面接口版本高于当前支持的插件不运行，也就不占用任何内容。 */
function runnableClaims(ui: WirePluginManifestUI | undefined) {
  return ui && ui.api <= PLUGIN_UI_API_VERSION ? (ui.claims ?? []) : [];
}

/** 根据已同步的启用中插件，在市场目录 / 更新列表阶段预计算接管冲突。 */
export function computeLocalClaimConflicts(
  targetUI: WirePluginManifestUI | undefined,
  installedRows: Iterable<{
    sync_id: string;
    payload: {
      name: string;
      enabled: boolean;
      manifest?: { ui?: WirePluginManifestUI };
    };
  }>,
  selfSyncId?: string,
): PluginClaimConflictView[] | undefined {
  const targetClaims = runnableClaims(targetUI);
  if (targetClaims.length === 0) return undefined;
  const targetKeys = new Set(
    targetClaims.map((c) => `${c.placement}:${c.name.toLowerCase()}`),
  );
  const out: PluginClaimConflictView[] = [];
  for (const row of installedRows) {
    if (selfSyncId && row.sync_id === selfSyncId) continue;
    if (!row.payload.enabled) continue;
    const otherClaims = runnableClaims(row.payload.manifest?.ui);
    const overlapping: PluginUIClaimView[] = [];
    for (const c of otherClaims) {
      if (targetKeys.has(`${c.placement}:${c.name.toLowerCase()}`)) {
        overlapping.push({ placement: c.placement, name: c.name });
      }
    }
    if (overlapping.length > 0) {
      out.push({
        syncId: row.sync_id,
        name: row.payload.name,
        claims: overlapping,
      });
    }
  }
  return out.length > 0 ? out : undefined;
}

export function wirePluginChangesToDiff(
  changes?: readonly WirePluginChange[],
): PluginUpdateDiffChange[] {
  if (!changes?.length) return [];
  const out: PluginUpdateDiffChange[] = [];
  for (const ch of changes) {
    switch (ch.kind) {
      case "permission_added":
        out.push({
          kind: "permission",
          action: "added",
          label: ch.target ?? "",
        });
        break;
      case "server_changed":
        // 与桌面端 plugin_svc 的 convertDiffChanges 相同：看得出是地址还是命令、从什么改成什么。
        out.push({
          kind: /^https?:\/\//.test(ch.new ?? "") ? "url" : "command",
          action: ch.old ? "changed" : "added",
          label: ch.target ?? "",
          detail: ch.old ? `${ch.old} -> ${ch.new ?? ""}` : ch.new || undefined,
        });
        break;
      case "domain_added":
      case "ui_domain_added":
        out.push({ kind: "domain", action: "added", label: ch.target ?? "" });
        break;
      case "callback_added":
        out.push({ kind: "callback", action: "added", label: ch.target ?? "" });
        break;
      case "claim_added":
        out.push({ kind: "claim", action: "added", label: ch.target ?? "" });
        break;
      case "action_added":
        out.push({ kind: "action", action: "added", label: ch.target ?? "" });
        break;
      default:
        out.push({
          kind: "permission",
          action: "added",
          label: ch.target ?? ch.kind,
        });
        break;
    }
  }
  return out;
}

export interface CapabilitySummary {
  permissions?: readonly string[];
  domains?: readonly string[];
  callbacks?: readonly string[];
  events?: readonly string[];
  servers?: ReadonlyArray<{
    type: string;
    command?: string;
    args?: readonly string[];
    url?: string;
  }>;
  ui?: {
    claims?: ReadonlyArray<{ placement: string; name: string }>;
    actions?: readonly string[];
    domains?: readonly string[];
  };
}

function serverSignature(s: {
  type: string;
  command?: string;
  args?: readonly string[];
  url?: string;
}): string {
  if (s.type === "http") return `http:${(s.url ?? "").trim()}`;
  return `stdio:${[s.command ?? "", ...(s.args ?? [])].join(" ").trim()}`;
}

function hasExtraInSet(
  shown: readonly string[] | undefined,
  actual: readonly string[] | undefined,
  normalize: (v: string) => string = (v) => v,
): boolean {
  if (!actual || actual.length === 0) return false;
  const shownSet = new Set((shown ?? []).map(normalize));
  return actual.some((item) => !shownSet.has(normalize(item)));
}

/**
 * 核对服务端预检到的真实能力是否超出了市场确认弹窗向用户展示的范围；
 * 能力变少允许直接安装，多出任何未展示的接管、动作、域名、权限、回调、事件或服务均拒绝。
 */
export function previewHasUnshownCapabilities(
  shown: CapabilitySummary,
  actual: CapabilitySummary,
): boolean {
  if (hasExtraInSet(shown.permissions, actual.permissions)) return true;
  if (hasExtraInSet(shown.domains, actual.domains, (v) => v.toLowerCase())) {
    return true;
  }
  if (hasExtraInSet(shown.callbacks, actual.callbacks)) return true;
  if (hasExtraInSet(shown.events, actual.events)) return true;
  if (
    hasExtraInSet(
      shown.servers?.map(serverSignature),
      actual.servers?.map(serverSignature),
    )
  ) {
    return true;
  }
  if (
    hasExtraInSet(
      shown.ui?.claims?.map((c) => `${c.placement}:${c.name.toLowerCase()}`),
      actual.ui?.claims?.map((c) => `${c.placement}:${c.name.toLowerCase()}`),
    )
  ) {
    return true;
  }
  if (hasExtraInSet(shown.ui?.actions, actual.ui?.actions)) return true;
  if (
    hasExtraInSet(shown.ui?.domains, actual.ui?.domains, (v) => v.toLowerCase())
  ) {
    return true;
  }
  return false;
}

function diffChangeKey(ch: PluginUpdateDiffChange): string {
  return `${ch.kind}:${ch.action}:${ch.label.toLowerCase()}:${(ch.detail ?? "").toLowerCase()}`;
}

/** 核对更新预检返回的能力增量是否都已在更新确认弹窗里向用户展示过。 */
export function updatePreviewHasUnshownChanges(
  shownChanges: readonly PluginUpdateDiffChange[] | undefined,
  previewChanges: readonly WirePluginChange[] | undefined,
): boolean {
  if (!previewChanges || previewChanges.length === 0) return false;
  const actual = wirePluginChangesToDiff(previewChanges);
  const shownSet = new Set((shownChanges ?? []).map(diffChangeKey));
  return actual.some((ch) => !shownSet.has(diffChangeKey(ch)));
}

export function conflictsCoveredByReplace(
  conflicts: readonly WirePluginClaimConflict[] | undefined,
  replaceSyncIds: readonly string[] | undefined,
): boolean {
  if (!conflicts || conflicts.length === 0) return true;
  if (!replaceSyncIds || replaceSyncIds.length === 0) return false;
  const set = new Set(replaceSyncIds);
  return conflicts.every((c) => set.has(c.sync_id));
}

export interface ServerPluginInstallClient {
  preview<TManifest = Record<string, unknown>>(
    req: WireServerPreviewRequest,
  ): Promise<WireServerPreview<TManifest>>;
  install<TPayload = unknown>(
    dedupKey: string,
    req: WireServerInstallRequest,
  ): Promise<WireServerInstallResult<TPayload>>;
  enable(req: WireServerEnableRequest): Promise<WireServerEnableResult>;
}

/**
 * 封装 `/v1/plugins/preview|install|enable` 调用与并发去重，确保同一安装 / 更新 / 启用
 * 在途期间再次点击不会发出第二次服务端请求。
 */
export function createServerPluginInstallClient(): ServerPluginInstallClient {
  const inFlight = new Map<string, Promise<unknown>>();

  const dedup = <T>(key: string, run: () => Promise<T>): Promise<T> => {
    const existing = inFlight.get(key);
    if (existing) return existing as Promise<T>;
    const promise = run().finally(() => {
      inFlight.delete(key);
    });
    inFlight.set(key, promise);
    return promise;
  };

  return {
    async preview<TManifest = Record<string, unknown>>(
      req: WireServerPreviewRequest,
    ): Promise<WireServerPreview<TManifest>> {
      return api<WireServerPreview<TManifest>>(PATH_PLUGIN_PREVIEW, {
        method: "POST",
        body: JSON.stringify(req),
        timeoutMs: PLUGIN_UI_SERVER_TIMEOUT_MS,
      });
    },

    async install<TPayload = unknown>(
      dedupKey: string,
      req: WireServerInstallRequest,
    ): Promise<WireServerInstallResult<TPayload>> {
      return dedup(`install:${dedupKey}`, async () => {
        const res = await api<WireServerInstallResult<TPayload>>(
          PATH_PLUGIN_INSTALL,
          {
            method: "POST",
            body: JSON.stringify(req),
            timeoutMs: PLUGIN_UI_SERVER_TIMEOUT_MS,
          },
        );
        if (res.conflicts && res.conflicts.length > 0) {
          throw new ClaimConflictError(
            wireClaimConflictsToView(res.conflicts) ?? [],
          );
        }
        return res;
      });
    },

    async enable(
      req: WireServerEnableRequest,
    ): Promise<WireServerEnableResult> {
      return dedup(`enable:${req.sync_id}`, async () => {
        const res = await api<WireServerEnableResult>(PATH_PLUGIN_ENABLE, {
          method: "POST",
          body: JSON.stringify(req),
          timeoutMs: PLUGIN_UI_SERVER_TIMEOUT_MS,
        });
        if (res.conflicts && res.conflicts.length > 0) {
          throw new ClaimConflictError(
            wireClaimConflictsToView(res.conflicts) ?? [],
          );
        }
        return res;
      });
    },
  };
}

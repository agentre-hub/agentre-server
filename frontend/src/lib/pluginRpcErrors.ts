/**
 * 设备侧插件 / 应用 RPC 业务错误码（与设备端 internal/pkg/pluginrpc/errors.go 对齐）及统一映射。
 *
 * 会话内插件页面、OAuth 回调页、插件页与应用页适配器共用这一份平铺映射表，
 * 避免错误码与分类散落成多套抄本，也避免任何已知错误码落到 `"unknown"`。
 */
import {
  AGENTRE_UI_NAMESPACE,
  formatPluginErrorText,
  type PluginErrorCode,
} from "@agentre-hub/agentre-ui";
import {
  ErrCodeAccountServerUnreachable,
  ErrCodeInvalidParams,
  ErrCodeScopeDenied,
} from "@agentre-hub/agentre-wire";

import i18n from "@/i18n";
import { ApiError, ApiTimeoutError, ApiUnavailableError } from "@/lib/api";
import { isRelayRequestTimeout } from "@/lib/dispatch";
import { APP_SHARE_CODES, FAILURE_CODES, PLUGIN_CODES } from "@/lib/errorCodes";
import { RelayError } from "@/lib/relayClient";

export const ERR_CODE_PLUGIN_NOT_FOUND = -32090;
export const ERR_CODE_PLUGIN_UNAVAILABLE = -32091;
export const ERR_CODE_PLUGIN_DISABLED = -32092;
export const ERR_CODE_PLUGIN_TOOL_NOT_FOUND = -32093;
export const ERR_CODE_PLUGIN_OAUTH_FAILED = -32094;
export const ERR_CODE_PLUGIN_BIND_INVALID = -32095;
export const ERR_CODE_PLUGIN_BIND_EXPIRED = -32096;
export const ERR_CODE_PLUGIN_WRONG_DEVICE = -32097;
export const ERR_CODE_PLUGIN_AGENT_NOT_GRANTED = -32098;
export const ERR_CODE_PLUGIN_TOOL_OFF = -32099;

export const ERR_CODE_APP_NOT_FOUND = -32100;
export const ERR_CODE_APP_NOT_RUNNING = -32101;
export const ERR_CODE_APP_ALREADY_EXISTS = -32102;
export const ERR_CODE_APP_INVALID_MANIFEST = -32103;
export const ERR_CODE_APP_START_FAILED = -32104;
export const ERR_CODE_APP_MISSING_CONFIG = -32105;
export const ERR_CODE_APP_MISSING_RUNTIME = -32106;

/** JSON-RPC 2.0 Method not found（旧版设备尚未实现插件 / 应用方法）。 */
export const ERR_CODE_RPC_METHOD_NOT_FOUND = -32601;

export type KnownPluginErrorCode = Exclude<PluginErrorCode, "unknown">;
export type PluginPortErrorSubject = "plugin" | "app" | "share";

/** 设备 RPC 数字错误码 → 共享包 `PluginErrorCode` 平铺表。 */
export const RPC_CODE_TO_PLUGIN_ERROR_CODE: Readonly<
  Record<number, KnownPluginErrorCode>
> = {
  [ERR_CODE_PLUGIN_NOT_FOUND]: "plugin_not_found",
  [ERR_CODE_PLUGIN_UNAVAILABLE]: "plugin_unavailable",
  [ERR_CODE_PLUGIN_DISABLED]: "plugin_disabled",
  [ERR_CODE_PLUGIN_TOOL_NOT_FOUND]: "tool_not_found",
  [ERR_CODE_PLUGIN_OAUTH_FAILED]: "oauth_denied",
  [ERR_CODE_PLUGIN_BIND_INVALID]: "bind_invalid",
  [ERR_CODE_PLUGIN_BIND_EXPIRED]: "bind_expired",
  [ERR_CODE_PLUGIN_WRONG_DEVICE]: "wrong_device",
  [ERR_CODE_PLUGIN_AGENT_NOT_GRANTED]: "agent_not_granted",
  [ERR_CODE_PLUGIN_TOOL_OFF]: "tool_off",

  [ERR_CODE_APP_NOT_FOUND]: "app_not_found",
  [ERR_CODE_APP_NOT_RUNNING]: "app_not_running",
  [ERR_CODE_APP_ALREADY_EXISTS]: "app_already_exists",
  [ERR_CODE_APP_INVALID_MANIFEST]: "manifest_invalid",
  [ERR_CODE_APP_START_FAILED]: "app_start_failed",
  [ERR_CODE_APP_MISSING_CONFIG]: "needs_config",
  [ERR_CODE_APP_MISSING_RUNTIME]: "missing_runtime",

  [ErrCodeInvalidParams]: "invalid_params",
  [ErrCodeScopeDenied]: "executor_only",
  [ERR_CODE_RPC_METHOD_NOT_FOUND]: "device_needs_upgrade",
};

/**
 * 设备 RPC details.reason → 共享包 `PluginErrorCode` 平铺表
 * （与桌面端 `plugin-page-errors.ts` 的 `PLUGIN_REASON_MAP` 保持一致）。
 */
export const RPC_REASON_TO_PLUGIN_ERROR_CODE: Readonly<
  Record<string, KnownPluginErrorCode>
> = {
  // internal/service/plugin_svc/errors.go
  plugin_key_exists: "duplicate_key",
  plugin_update_confirm_required: "update_confirm_required",
  official_source_protected: "official_source_protected",
  device_placement_required: "device_placement_required",
  plugin_page_call_mismatch: "page_call_mismatch",
  plugin_starting: "plugin_starting",
  plugin_stopped: "plugin_stopped",
  plugin_needs_config: "needs_config",
  plugin_needs_login: "needs_login",
  plugin_missing_runtime: "missing_runtime",
  plugin_device_offline: "device_offline",
  plugin_download_failed: "download_failed",
  plugin_failed: "plugin_failed",
  catalog_fetch_failed: "catalog_fetch_failed",
  catalog_invalid_source: "catalog_invalid_source",
  checksum_mismatch: "checksum_mismatch",
  app_install_unsupported: "app_install_unsupported",

  // internal/pkg/pluginrpc/errors.go
  invalid_params: "invalid_params",
  unknown_enum: "invalid_params",
  secret_too_large: "secret_too_large",
  secret_not_declared: "secret_not_declared",
  secret_in_config: "secret_in_config",
  payload_too_large: "payload_too_large",
  html_too_large: "html_too_large",
  executor_only: "executor_only",
  plugin_not_found: "plugin_not_found",
  plugin_unavailable: "plugin_unavailable",
  plugin_disabled: "plugin_disabled",
  plugin_tool_not_found: "tool_not_found",
  plugin_oauth_failed: "oauth_denied",
  plugin_bind_invalid: "bind_invalid",
  plugin_bind_expired: "bind_expired",
  plugin_wrong_device: "wrong_device",
  plugin_agent_not_granted: "agent_not_granted",
  plugin_tool_off: "tool_off",
  app_not_found: "app_not_found",
  app_not_running: "app_not_running",
  app_already_exists: "app_already_exists",
  app_invalid_manifest: "manifest_invalid",
  app_start_failed: "app_start_failed",
  app_missing_config: "needs_config",
  app_missing_runtime: "missing_runtime",

  // OAuth / 绑定细化原因
  state_expired: "oauth_timeout",
  invalid_state: "oauth_timeout",
  unknown_state: "oauth_timeout",
  oauth_timeout: "oauth_timeout",
  access_denied: "oauth_denied",
  denied: "oauth_denied",
  cancelled: "oauth_denied",
  canceled: "oauth_denied",
  oauth_denied: "oauth_denied",
  too_many_attempts: "bind_too_many_attempts",
  bind_too_many_attempts: "bind_too_many_attempts",
};

/** 服务端 HTTP 业务码 → 共享包 `PluginErrorCode` 平铺表。 */
export const API_ERROR_CODE_TO_PLUGIN_ERROR_CODE: Readonly<
  Record<number, KnownPluginErrorCode>
> = {
  [APP_SHARE_CODES.AppShareDomainNotConfigured]: "share_domain_not_configured",
  [APP_SHARE_CODES.AppShareNotFound]: "share_not_found",
  [APP_SHARE_CODES.AppShareAgentAckRequired]: "share_agent_ack_required",
  [APP_SHARE_CODES.AppSharePasswordTooShort]: "share_password_too_short",
  [APP_SHARE_CODES.AppSharePasswordTooLong]: "share_password_too_long",
  [APP_SHARE_CODES.AppShareContentTooLarge]: "share_content_too_large",
  [APP_SHARE_CODES.AppShareContentRequired]: "share_content_required",
  [APP_SHARE_CODES.AppShareInvalidExpiry]: "share_invalid_expiry",

  [PLUGIN_CODES.PluginKeyExists]: "duplicate_key",
  [PLUGIN_CODES.PluginVersionConflict]: "plugin_failed",
  [PLUGIN_CODES.PluginSourceExists]: "duplicate_key",

  [FAILURE_CODES.RelayDaemonOffline]: "device_offline",
  [FAILURE_CODES.RelayDaemonNotFound]: "device_offline",
};

function fallbackCodeForSubject(
  subject: PluginPortErrorSubject,
): KnownPluginErrorCode {
  if (subject === "share") return "share_failed";
  if (subject === "app") return "app_failed";
  return "plugin_failed";
}

function refineRelayErrorCode(
  rpcCode: number,
  reason: string,
  message: string,
  baseCode: KnownPluginErrorCode,
): KnownPluginErrorCode {
  const lower = `${reason} ${message}`.toLowerCase();
  if (
    rpcCode === ERR_CODE_PLUGIN_OAUTH_FAILED &&
    (reason === "expired" || reason === "timeout")
  ) {
    return "oauth_timeout";
  }
  if (baseCode === "bind_invalid") {
    if (lower.includes("too many") || lower.includes("attempts")) {
      return "bind_too_many_attempts";
    }
  }
  if (baseCode === "manifest_invalid") {
    if (
      lower.includes("path traversal") ||
      lower.includes("symlink") ||
      lower.includes("unsafe") ||
      lower.includes("outside plugin")
    ) {
      return "path_traversal";
    }
    if (lower.includes("checksum") || lower.includes("sha256")) {
      return "checksum_mismatch";
    }
  }
  if (baseCode === "app_start_failed") {
    if (
      lower.includes("crash") ||
      lower.includes("4 times") ||
      lower.includes("gave_up") ||
      lower.includes("gave up")
    ) {
      return "crash_loop";
    }
    if (lower.includes("timeout")) {
      return "app_start_timeout";
    }
  }
  return baseCode;
}

/** 带有共享包 `PluginErrorCode` 的结构化错误，供 `PluginErrorText` 统一翻译。 */
export class PluginPortError extends Error {
  readonly code: PluginErrorCode;

  constructor(code: PluginErrorCode, message?: string, options?: ErrorOptions) {
    super(message ?? code, options);
    this.name = "PluginPortError";
    this.code = code;
  }
}

/** 从 RPC error details（JSON bytes `{"reason":"…"}`）中提取机器可读 reason。 */
export function readRpcErrorReason(raw: unknown): string | null {
  let text: string | null = null;
  if (ArrayBuffer.isView(raw)) {
    text = new TextDecoder().decode(
      new Uint8Array(raw.buffer, raw.byteOffset, raw.byteLength),
    );
  } else if (typeof raw === "string") {
    text = raw;
  } else if (typeof raw === "object" && raw !== null && "reason" in raw) {
    const val = (raw as { reason?: unknown }).reason;
    return typeof val === "string" ? val : null;
  }
  if (!text) return null;
  try {
    const parsed: unknown = JSON.parse(text);
    if (
      typeof parsed === "object" &&
      parsed !== null &&
      "reason" in parsed &&
      typeof (parsed as { reason?: unknown }).reason === "string"
    ) {
      return (parsed as { reason: string }).reason;
    }
  } catch {
    return null;
  }
  return null;
}

/** 判断中继错误是否属于对端离线或未连接（超时不算离线）。 */
export function isRelayOfflineError(error: unknown): boolean {
  if (error instanceof ApiError) {
    return (
      error.code === FAILURE_CODES.RelayDaemonOffline ||
      error.code === FAILURE_CODES.RelayDaemonNotFound
    );
  }
  if (error instanceof ApiUnavailableError) return true;
  if (!(error instanceof RelayError)) return false;
  if (error.timedOut) return false;
  return (
    error.notSent ||
    error.code === -1 ||
    error.code === ErrCodeAccountServerUnreachable
  );
}

/**
 * 把中继 / API 错误映射成共享包 `PluginErrorText` 识别的 `PluginPortError`。
 */
export function toPluginPortError(
  error: unknown,
  subject: PluginPortErrorSubject = "plugin",
): PluginPortError {
  if (error instanceof PluginPortError) return error;

  const fallback = fallbackCodeForSubject(subject);

  if (error instanceof ApiError) {
    if (error.code === FAILURE_CODES.Unauthorized) {
      return new PluginPortError(
        subject === "share" ? "share_not_logged_in" : "needs_login",
        error.message,
        { cause: error },
      );
    }
    const mapped = API_ERROR_CODE_TO_PLUGIN_ERROR_CODE[error.code] ?? fallback;
    return new PluginPortError(mapped, error.message, { cause: error });
  }

  if (error instanceof ApiTimeoutError) {
    return new PluginPortError("connect_failed", error.message, {
      cause: error,
    });
  }
  if (error instanceof ApiUnavailableError) {
    return new PluginPortError("device_offline", error.message, {
      cause: error,
    });
  }

  if (isRelayRequestTimeout(error)) {
    return new PluginPortError(
      "connect_failed",
      error instanceof Error ? error.message : undefined,
      { cause: error },
    );
  }
  if (isRelayOfflineError(error)) {
    return new PluginPortError(
      "device_offline",
      error instanceof Error ? error.message : undefined,
      { cause: error },
    );
  }

  if (error instanceof RelayError) {
    const reason = readRpcErrorReason(error.raw)?.trim().toLowerCase() ?? "";
    const baseCode =
      (reason ? RPC_REASON_TO_PLUGIN_ERROR_CODE[reason] : undefined) ??
      RPC_CODE_TO_PLUGIN_ERROR_CODE[error.code] ??
      fallback;
    const code = refineRelayErrorCode(
      error.code,
      reason,
      error.message,
      baseCode,
    );
    return new PluginPortError(code, error.message, { cause: error });
  }

  if (error instanceof Error) {
    return new PluginPortError(fallback, error.message, { cause: error });
  }
  return new PluginPortError(fallback);
}

/**
 * 把会话内插件页面调用失败折成本地化文案，绝不透出对端原始错误串或内部 ID。
 * 中继请求超时使用控制台专属 `session.pluginPage.timedOut`（共享包无工具调用超时码，
 * 且超时不能误报为离线）；其余错误码统一走共享包 `formatPluginErrorText`。
 */
export function formatPluginPageError(error: unknown): string {
  if (isRelayRequestTimeout(error)) {
    return i18n.t("session.pluginPage.timedOut");
  }
  const code = toPluginPortError(error, "plugin").code;
  return formatPluginErrorText(
    code,
    i18n.getFixedT(null, AGENTRE_UI_NAMESPACE),
    { subject: "plugin" },
  );
}

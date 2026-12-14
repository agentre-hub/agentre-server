/**
 * 设备侧插件 RPC 业务错误码（与设备端 internal/pkg/pluginrpc/errors.go 对齐）及统一映射。
 *
 * 会话内插件页面、OAuth 回调页与插件页适配器共用这一份映射，避免错误码与分类散落成多套抄本。
 */
import type { PluginErrorCode } from "@agentre-hub/agentre-ui";
import { ErrCodeAccountServerUnreachable } from "@agentre-hub/agentre-wire";

import { ApiError, ApiTimeoutError, ApiUnavailableError } from "@/lib/api";
import { isRelayRequestTimeout } from "@/lib/dispatch";
import { FAILURE_CODES, PLUGIN_CODES } from "@/lib/errorCodes";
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
 * 把插件页面调用失败折成面向用户的会话本地化文案键，绝不透出对端原始错误串或内部 ID。
 */
export function pluginPageErrorKey(error: unknown): string {
  if (isRelayRequestTimeout(error)) return "session.pluginPage.timedOut";
  if (isRelayOfflineError(error)) return "session.pluginPage.offline";
  if (error instanceof RelayError) {
    switch (error.code) {
      case ERR_CODE_PLUGIN_NOT_FOUND:
        return "session.pluginPage.notFound";
      case ERR_CODE_PLUGIN_UNAVAILABLE:
        return "session.pluginPage.unavailable";
      case ERR_CODE_PLUGIN_DISABLED:
        return "session.pluginPage.disabled";
      case ERR_CODE_PLUGIN_TOOL_NOT_FOUND:
        return "session.pluginPage.toolNotFound";
      case ERR_CODE_PLUGIN_WRONG_DEVICE:
        return "session.pluginPage.wrongDevice";
      case ERR_CODE_PLUGIN_AGENT_NOT_GRANTED:
        return "session.pluginPage.notGranted";
      case ERR_CODE_PLUGIN_TOOL_OFF:
        return "session.pluginPage.toolOff";
      default:
        return "session.pluginPage.failed";
    }
  }
  return "session.pluginPage.failed";
}

/**
 * 把中继 / API 错误映射成共享包 `PluginErrorText` 识别的 `PluginPortError`。
 */
export function toPluginPortError(error: unknown): PluginPortError {
  if (error instanceof PluginPortError) return error;

  if (error instanceof ApiError) {
    switch (error.code) {
      case PLUGIN_CODES.PluginKeyExists:
        return new PluginPortError("duplicate_key", error.message, {
          cause: error,
        });
      case FAILURE_CODES.RelayDaemonOffline:
      case FAILURE_CODES.RelayDaemonNotFound:
        return new PluginPortError("device_offline", error.message, {
          cause: error,
        });
      default:
        return new PluginPortError("unknown", error.message, { cause: error });
    }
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
    const msg = error.message;
    switch (error.code) {
      case ERR_CODE_PLUGIN_OAUTH_FAILED: {
        if (
          reason === "expired" ||
          reason === "state_expired" ||
          reason === "timeout" ||
          reason === "oauth_timeout"
        ) {
          return new PluginPortError("oauth_timeout", msg, { cause: error });
        }
        if (
          reason === "access_denied" ||
          reason === "denied" ||
          reason === "oauth_denied" ||
          reason === "cancelled"
        ) {
          return new PluginPortError("oauth_denied", msg, { cause: error });
        }
        return new PluginPortError("needs_login", msg, { cause: error });
      }
      case ERR_CODE_PLUGIN_BIND_EXPIRED:
        return new PluginPortError("bind_expired", msg, { cause: error });
      case ERR_CODE_PLUGIN_BIND_INVALID: {
        if (
          reason === "too_many_attempts" ||
          reason === "bind_too_many_attempts"
        ) {
          return new PluginPortError("bind_too_many_attempts", msg, {
            cause: error,
          });
        }
        return new PluginPortError("bind_expired", msg, { cause: error });
      }
      case ERR_CODE_PLUGIN_UNAVAILABLE:
        return new PluginPortError("connect_failed", msg, { cause: error });
      case ERR_CODE_APP_ALREADY_EXISTS:
        return new PluginPortError("duplicate_key", msg, { cause: error });
      case ERR_CODE_APP_INVALID_MANIFEST: {
        const lower = `${reason} ${msg}`.toLowerCase();
        if (
          lower.includes("path traversal") ||
          lower.includes("symlink") ||
          lower.includes("unsafe")
        ) {
          return new PluginPortError("path_traversal", msg, { cause: error });
        }
        if (lower.includes("checksum") || lower.includes("sha256")) {
          return new PluginPortError("checksum_mismatch", msg, {
            cause: error,
          });
        }
        return new PluginPortError("manifest_invalid", msg, { cause: error });
      }
      case ERR_CODE_APP_MISSING_CONFIG:
        return new PluginPortError("needs_config", msg, { cause: error });
      case ERR_CODE_APP_MISSING_RUNTIME:
        return new PluginPortError("missing_runtime", msg, { cause: error });
      case ERR_CODE_APP_START_FAILED: {
        const lower = `${reason} ${msg}`.toLowerCase();
        if (lower.includes("crash") || lower.includes("4 times")) {
          return new PluginPortError("crash_loop", msg, { cause: error });
        }
        return new PluginPortError("unknown", msg, { cause: error });
      }
      case ERR_CODE_RPC_METHOD_NOT_FOUND:
        return new PluginPortError("device_needs_upgrade", msg, {
          cause: error,
        });
      case ERR_CODE_APP_NOT_FOUND:
      case ERR_CODE_APP_NOT_RUNNING:
      case ERR_CODE_PLUGIN_NOT_FOUND:
      case ERR_CODE_PLUGIN_DISABLED:
      case ERR_CODE_PLUGIN_TOOL_NOT_FOUND:
      case ERR_CODE_PLUGIN_WRONG_DEVICE:
      case ERR_CODE_PLUGIN_AGENT_NOT_GRANTED:
      case ERR_CODE_PLUGIN_TOOL_OFF:
        return new PluginPortError("unknown", msg, { cause: error });
      default:
        return new PluginPortError("unknown", msg, { cause: error });
    }
  }

  if (error instanceof Error) {
    return new PluginPortError("unknown", error.message, { cause: error });
  }
  return new PluginPortError("unknown");
}

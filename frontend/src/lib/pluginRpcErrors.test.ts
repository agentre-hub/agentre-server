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
import { beforeEach, describe, expect, it } from "vitest";

import i18n from "@/i18n";
import { ApiError, ApiTimeoutError, ApiUnavailableError } from "@/lib/api";
import { APP_SHARE_CODES, FAILURE_CODES, PLUGIN_CODES } from "@/lib/errorCodes";
import { RelayError, relayRequestTimeoutError } from "@/lib/relayClient";
import {
  ERR_CODE_APP_ALREADY_EXISTS,
  ERR_CODE_APP_INVALID_MANIFEST,
  ERR_CODE_APP_MISSING_CONFIG,
  ERR_CODE_APP_MISSING_RUNTIME,
  ERR_CODE_APP_NOT_FOUND,
  ERR_CODE_APP_NOT_RUNNING,
  ERR_CODE_APP_START_FAILED,
  ERR_CODE_PLUGIN_AGENT_NOT_GRANTED,
  ERR_CODE_PLUGIN_BIND_EXPIRED,
  ERR_CODE_PLUGIN_BIND_INVALID,
  ERR_CODE_PLUGIN_DISABLED,
  ERR_CODE_PLUGIN_NOT_FOUND,
  ERR_CODE_PLUGIN_OAUTH_FAILED,
  ERR_CODE_PLUGIN_TOOL_NOT_FOUND,
  ERR_CODE_PLUGIN_TOOL_OFF,
  ERR_CODE_PLUGIN_UNAVAILABLE,
  ERR_CODE_PLUGIN_WRONG_DEVICE,
  ERR_CODE_RPC_METHOD_NOT_FOUND,
  PluginPortError,
  formatPluginPageError,
  isRelayOfflineError,
  readRpcErrorReason,
  toPluginPortError,
} from "@/lib/pluginRpcErrors";

function reasonBytes(reason: string): Uint8Array {
  return new TextEncoder().encode(JSON.stringify({ reason }));
}

describe("pluginRpcErrors", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("zh-CN");
  });

  it("exports all 10 plugin and 7 app RPC error codes matching pluginrpc/errors.go", () => {
    expect(ERR_CODE_PLUGIN_NOT_FOUND).toBe(-32090);
    expect(ERR_CODE_PLUGIN_UNAVAILABLE).toBe(-32091);
    expect(ERR_CODE_PLUGIN_DISABLED).toBe(-32092);
    expect(ERR_CODE_PLUGIN_TOOL_NOT_FOUND).toBe(-32093);
    expect(ERR_CODE_PLUGIN_OAUTH_FAILED).toBe(-32094);
    expect(ERR_CODE_PLUGIN_BIND_INVALID).toBe(-32095);
    expect(ERR_CODE_PLUGIN_BIND_EXPIRED).toBe(-32096);
    expect(ERR_CODE_PLUGIN_WRONG_DEVICE).toBe(-32097);
    expect(ERR_CODE_PLUGIN_AGENT_NOT_GRANTED).toBe(-32098);
    expect(ERR_CODE_PLUGIN_TOOL_OFF).toBe(-32099);

    expect(ERR_CODE_APP_NOT_FOUND).toBe(-32100);
    expect(ERR_CODE_APP_NOT_RUNNING).toBe(-32101);
    expect(ERR_CODE_APP_ALREADY_EXISTS).toBe(-32102);
    expect(ERR_CODE_APP_INVALID_MANIFEST).toBe(-32103);
    expect(ERR_CODE_APP_START_FAILED).toBe(-32104);
    expect(ERR_CODE_APP_MISSING_CONFIG).toBe(-32105);
    expect(ERR_CODE_APP_MISSING_RUNTIME).toBe(-32106);
  });

  it("extracts structured reason from Uint8Array, string, or object details", () => {
    expect(readRpcErrorReason(reasonBytes("state_expired"))).toBe(
      "state_expired",
    );
    expect(readRpcErrorReason('{"reason":"too_many_attempts"}')).toBe(
      "too_many_attempts",
    );
    expect(readRpcErrorReason({ reason: "oauth_denied" })).toBe("oauth_denied");
    expect(readRpcErrorReason("not-json")).toBeNull();
  });

  it.each<[number, PluginErrorCode]>([
    [ERR_CODE_PLUGIN_NOT_FOUND, "plugin_not_found"],
    [ERR_CODE_PLUGIN_UNAVAILABLE, "plugin_unavailable"],
    [ERR_CODE_PLUGIN_DISABLED, "plugin_disabled"],
    [ERR_CODE_PLUGIN_TOOL_NOT_FOUND, "tool_not_found"],
    [ERR_CODE_PLUGIN_OAUTH_FAILED, "oauth_denied"],
    [ERR_CODE_PLUGIN_BIND_INVALID, "bind_invalid"],
    [ERR_CODE_PLUGIN_BIND_EXPIRED, "bind_expired"],
    [ERR_CODE_PLUGIN_WRONG_DEVICE, "wrong_device"],
    [ERR_CODE_PLUGIN_AGENT_NOT_GRANTED, "agent_not_granted"],
    [ERR_CODE_PLUGIN_TOOL_OFF, "tool_off"],
    [ERR_CODE_APP_NOT_FOUND, "app_not_found"],
    [ERR_CODE_APP_NOT_RUNNING, "app_not_running"],
    [ERR_CODE_APP_ALREADY_EXISTS, "app_already_exists"],
    [ERR_CODE_APP_INVALID_MANIFEST, "manifest_invalid"],
    [ERR_CODE_APP_START_FAILED, "app_start_failed"],
    [ERR_CODE_APP_MISSING_CONFIG, "needs_config"],
    [ERR_CODE_APP_MISSING_RUNTIME, "missing_runtime"],
    [ErrCodeInvalidParams, "invalid_params"],
    [ErrCodeScopeDenied, "executor_only"],
    [ERR_CODE_RPC_METHOD_NOT_FOUND, "device_needs_upgrade"],
  ])(
    "maps RPC code %i directly to shared PluginErrorCode %s (never unknown)",
    (rpcCode, expected) => {
      const mapped = toPluginPortError(new RelayError(rpcCode, "raw message"));
      expect(mapped.code).toBe(expected);
      expect(mapped.code).not.toBe("unknown");
    },
  );

  it.each<[number, string, PluginErrorCode]>([
    // pluginrpc/errors.go shared CodeInvalidParams (-32602) refined by reason
    [ErrCodeInvalidParams, "invalid_params", "invalid_params"],
    [ErrCodeInvalidParams, "unknown_enum", "invalid_params"],
    [ErrCodeInvalidParams, "secret_too_large", "secret_too_large"],
    [ErrCodeInvalidParams, "secret_not_declared", "secret_not_declared"],
    [ErrCodeInvalidParams, "secret_in_config", "secret_in_config"],
    [ErrCodeInvalidParams, "payload_too_large", "payload_too_large"],
    [ErrCodeInvalidParams, "html_too_large", "html_too_large"],
    [ErrCodeScopeDenied, "executor_only", "executor_only"],

    // OAuth & bind refinements
    [ERR_CODE_PLUGIN_OAUTH_FAILED, "expired", "oauth_timeout"],
    [ERR_CODE_PLUGIN_OAUTH_FAILED, "state_expired", "oauth_timeout"],
    [ERR_CODE_PLUGIN_OAUTH_FAILED, "timeout", "oauth_timeout"],
    [ERR_CODE_PLUGIN_OAUTH_FAILED, "oauth_timeout", "oauth_timeout"],
    [ERR_CODE_PLUGIN_OAUTH_FAILED, "access_denied", "oauth_denied"],
    [ERR_CODE_PLUGIN_OAUTH_FAILED, "denied", "oauth_denied"],
    [ERR_CODE_PLUGIN_OAUTH_FAILED, "cancelled", "oauth_denied"],
    [
      ERR_CODE_PLUGIN_BIND_INVALID,
      "too_many_attempts",
      "bind_too_many_attempts",
    ],
    [
      ERR_CODE_PLUGIN_BIND_INVALID,
      "bind_too_many_attempts",
      "bind_too_many_attempts",
    ],

    // plugin_svc/errors.go reasons (aligned with desktop PLUGIN_REASON_MAP)
    [-32000, "plugin_key_exists", "duplicate_key"],
    [-32000, "plugin_update_confirm_required", "update_confirm_required"],
    [-32000, "official_source_protected", "official_source_protected"],
    [-32000, "device_placement_required", "device_placement_required"],
    [-32000, "plugin_page_call_mismatch", "page_call_mismatch"],
    [-32000, "plugin_starting", "plugin_starting"],
    [-32000, "plugin_stopped", "plugin_stopped"],
    [-32000, "plugin_needs_config", "needs_config"],
    [-32000, "plugin_needs_login", "needs_login"],
    [-32000, "plugin_missing_runtime", "missing_runtime"],
    [-32000, "plugin_device_offline", "device_offline"],
    [-32000, "plugin_download_failed", "download_failed"],
    [-32000, "plugin_failed", "plugin_failed"],
    [-32000, "catalog_fetch_failed", "catalog_fetch_failed"],
    [-32000, "catalog_invalid_source", "catalog_invalid_source"],
    [-32000, "checksum_mismatch", "checksum_mismatch"],
    [-32000, "app_install_unsupported", "app_install_unsupported"],
  ])(
    "refines RPC code %i with reason %s to %s",
    (rpcCode, reason, expected) => {
      const err = new RelayError(rpcCode, "raw", reasonBytes(reason));
      expect(toPluginPortError(err).code).toBe(expected);
    },
  );

  it("refines manifest and app start failure messages", () => {
    expect(
      toPluginPortError(
        new RelayError(
          ERR_CODE_APP_INVALID_MANIFEST,
          "sha256 checksum mismatch",
        ),
      ).code,
    ).toBe("checksum_mismatch");
    expect(
      toPluginPortError(
        new RelayError(
          ERR_CODE_APP_INVALID_MANIFEST,
          "path traversal outside archive",
        ),
      ).code,
    ).toBe("path_traversal");
    expect(
      toPluginPortError(
        new RelayError(ERR_CODE_APP_START_FAILED, "exited 4 times crash loop"),
      ).code,
    ).toBe("crash_loop");
    expect(
      toPluginPortError(
        new RelayError(ERR_CODE_APP_START_FAILED, "start timeout"),
      ).code,
    ).toBe("app_start_timeout");
  });

  it("maps unmapped RPC errors and unknown errors by subject (plugin / app / share)", () => {
    const unmappedRpc = new RelayError(-32603, "internal error");
    expect(toPluginPortError(unmappedRpc).code).toBe("plugin_failed");
    expect(toPluginPortError(unmappedRpc, "plugin").code).toBe("plugin_failed");
    expect(toPluginPortError(unmappedRpc, "app").code).toBe("app_failed");
    expect(toPluginPortError(unmappedRpc, "share").code).toBe("share_failed");

    const plainErr = new Error("boom");
    expect(toPluginPortError(plainErr, "plugin").code).toBe("plugin_failed");
    expect(toPluginPortError(plainErr, "app").code).toBe("app_failed");
    expect(toPluginPortError(plainErr, "share").code).toBe("share_failed");
  });

  it.each<[number, "plugin" | "app" | "share", PluginErrorCode]>([
    // APP_SHARE_CODES
    [
      APP_SHARE_CODES.AppShareDomainNotConfigured,
      "share",
      "share_domain_not_configured",
    ],
    [APP_SHARE_CODES.AppShareNotFound, "share", "share_not_found"],
    [
      APP_SHARE_CODES.AppShareAgentAckRequired,
      "share",
      "share_agent_ack_required",
    ],
    [
      APP_SHARE_CODES.AppSharePasswordTooShort,
      "share",
      "share_password_too_short",
    ],
    [
      APP_SHARE_CODES.AppSharePasswordTooLong,
      "share",
      "share_password_too_long",
    ],
    [
      APP_SHARE_CODES.AppShareContentTooLarge,
      "share",
      "share_content_too_large",
    ],
    [
      APP_SHARE_CODES.AppShareContentRequired,
      "share",
      "share_content_required",
    ],
    [APP_SHARE_CODES.AppShareInvalidExpiry, "share", "share_invalid_expiry"],

    // PLUGIN_CODES
    [PLUGIN_CODES.PluginKeyExists, "plugin", "duplicate_key"],
    [PLUGIN_CODES.PluginVersionConflict, "plugin", "plugin_failed"],
    [PLUGIN_CODES.PluginSourceExists, "plugin", "duplicate_key"],

    // FAILURE_CODES
    [FAILURE_CODES.RelayDaemonOffline, "plugin", "device_offline"],
    [FAILURE_CODES.RelayDaemonNotFound, "app", "device_offline"],
    [FAILURE_CODES.Unauthorized, "share", "share_not_logged_in"],
    [FAILURE_CODES.Unauthorized, "plugin", "needs_login"],

    // Unmapped ApiError codes fall back by subject
    [99999, "share", "share_failed"],
    [99999, "app", "app_failed"],
    [99999, "plugin", "plugin_failed"],
  ])(
    "maps ApiError code %i (subject=%s) to %s",
    (apiCode, subject, expected) => {
      const mapped = toPluginPortError(
        new ApiError(apiCode, "server msg", 400),
        subject,
      );
      expect(mapped.code).toBe(expected);
    },
  );

  it("maps transport errors and preserves existing PluginPortError instances", () => {
    expect(toPluginPortError(new ApiTimeoutError("/v1/test", 1000)).code).toBe(
      "connect_failed",
    );
    expect(
      toPluginPortError(new ApiUnavailableError("/v1/test", 502, "<html>"))
        .code,
    ).toBe("device_offline");
    expect(isRelayOfflineError(new RelayError(-1, "disconnected"))).toBe(true);
    expect(isRelayOfflineError(relayRequestTimeoutError())).toBe(false);

    const existing = new PluginPortError("no_online_device", "no device");
    expect(toPluginPortError(existing)).toBe(existing);
  });

  it("formats conversation plugin page errors with shared formatPluginErrorText and keeps timeout distinct from offline", () => {
    const uiT = i18n.getFixedT(null, AGENTRE_UI_NAMESPACE);

    // 超时使用控制台专属文案，绝不误报为离线。
    const timeoutText = formatPluginPageError(relayRequestTimeoutError());
    expect(timeoutText).toBe(i18n.t("session.pluginPage.timedOut"));
    expect(timeoutText).not.toContain("离线");

    // 其余错误码统一走共享包 formatPluginErrorText，不再维护第二份文案。
    const cases: Array<[unknown, PluginErrorCode]> = [
      [
        new RelayError(ErrCodeAccountServerUnreachable, "unreachable"),
        "device_offline",
      ],
      [
        new RelayError(ERR_CODE_PLUGIN_NOT_FOUND, "missing"),
        "plugin_not_found",
      ],
      [
        new RelayError(ERR_CODE_PLUGIN_UNAVAILABLE, "unavailable"),
        "plugin_unavailable",
      ],
      [new RelayError(ERR_CODE_PLUGIN_DISABLED, "disabled"), "plugin_disabled"],
      [
        new RelayError(ERR_CODE_PLUGIN_TOOL_NOT_FOUND, "no tool"),
        "tool_not_found",
      ],
      [
        new RelayError(ERR_CODE_PLUGIN_WRONG_DEVICE, "wrong device"),
        "wrong_device",
      ],
      [
        new RelayError(ERR_CODE_PLUGIN_AGENT_NOT_GRANTED, "not granted"),
        "agent_not_granted",
      ],
      [new RelayError(ERR_CODE_PLUGIN_TOOL_OFF, "off"), "tool_off"],
      [new RelayError(-32603, "internal"), "plugin_failed"],
    ];

    for (const [err, code] of cases) {
      expect(formatPluginPageError(err)).toBe(
        formatPluginErrorText(code, uiT, { subject: "plugin" }),
      );
    }
  });
});

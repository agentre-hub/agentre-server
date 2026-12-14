import { describe, expect, it } from "vitest";
import { ErrCodeAccountServerUnreachable } from "@agentre-hub/agentre-wire";

import { ApiError, ApiTimeoutError, ApiUnavailableError } from "@/lib/api";
import { FAILURE_CODES, PLUGIN_CODES } from "@/lib/errorCodes";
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
  PluginPortError,
  isRelayOfflineError,
  pluginPageErrorKey,
  readRpcErrorReason,
  toPluginPortError,
} from "@/lib/pluginRpcErrors";

describe("pluginRpcErrors", () => {
  it("exports all 10 plugin RPC error codes matching pluginrpc/errors.go (-32090..-32099)", () => {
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
  });

  it("extracts structured reason from Uint8Array, string, or object details", () => {
    const bytes = new TextEncoder().encode('{"reason":"state_expired"}');
    expect(readRpcErrorReason(bytes)).toBe("state_expired");
    expect(readRpcErrorReason('{"reason":"too_many_attempts"}')).toBe(
      "too_many_attempts",
    );
    expect(readRpcErrorReason({ reason: "oauth_denied" })).toBe("oauth_denied");
    expect(readRpcErrorReason("not-json")).toBeNull();
  });

  it("maps plugin page RPC errors to session i18n keys", () => {
    expect(pluginPageErrorKey(relayRequestTimeoutError())).toBe(
      "session.pluginPage.timedOut",
    );
    expect(
      pluginPageErrorKey(
        new RelayError(ErrCodeAccountServerUnreachable, "unreachable"),
      ),
    ).toBe("session.pluginPage.offline");
    expect(
      pluginPageErrorKey(new RelayError(ERR_CODE_PLUGIN_NOT_FOUND, "missing")),
    ).toBe("session.pluginPage.notFound");
    expect(
      pluginPageErrorKey(
        new RelayError(ERR_CODE_PLUGIN_UNAVAILABLE, "unavailable"),
      ),
    ).toBe("session.pluginPage.unavailable");
    expect(
      pluginPageErrorKey(new RelayError(ERR_CODE_PLUGIN_DISABLED, "disabled")),
    ).toBe("session.pluginPage.disabled");
    expect(
      pluginPageErrorKey(
        new RelayError(ERR_CODE_PLUGIN_TOOL_NOT_FOUND, "no tool"),
      ),
    ).toBe("session.pluginPage.toolNotFound");
    expect(
      pluginPageErrorKey(
        new RelayError(ERR_CODE_PLUGIN_WRONG_DEVICE, "wrong device"),
      ),
    ).toBe("session.pluginPage.wrongDevice");
    expect(
      pluginPageErrorKey(
        new RelayError(ERR_CODE_PLUGIN_AGENT_NOT_GRANTED, "not granted"),
      ),
    ).toBe("session.pluginPage.notGranted");
    expect(
      pluginPageErrorKey(new RelayError(ERR_CODE_PLUGIN_TOOL_OFF, "off")),
    ).toBe("session.pluginPage.toolOff");
  });

  it("maps API and Relay errors to PluginPortError codes for shared PluginErrorText", () => {
    expect(
      toPluginPortError(
        new ApiError(PLUGIN_CODES.PluginKeyExists, "duplicate", 409),
      ).code,
    ).toBe("duplicate_key");

    expect(
      toPluginPortError(
        new ApiError(FAILURE_CODES.RelayDaemonOffline, "offline", 503),
      ).code,
    ).toBe("device_offline");

    expect(toPluginPortError(new ApiTimeoutError("/v1/test", 1000)).code).toBe(
      "connect_failed",
    );
    expect(
      toPluginPortError(new ApiUnavailableError("/v1/test", 502, "<html>"))
        .code,
    ).toBe("device_offline");

    expect(
      toPluginPortError(new RelayError(ERR_CODE_PLUGIN_BIND_EXPIRED, "expired"))
        .code,
    ).toBe("bind_expired");

    const tooMany = new RelayError(
      ERR_CODE_PLUGIN_BIND_INVALID,
      "too many attempts",
      new TextEncoder().encode('{"reason":"too_many_attempts"}'),
    );
    expect(toPluginPortError(tooMany).code).toBe("bind_too_many_attempts");

    const oauthDenied = new RelayError(
      ERR_CODE_PLUGIN_OAUTH_FAILED,
      "access denied",
      new TextEncoder().encode('{"reason":"access_denied"}'),
    );
    expect(toPluginPortError(oauthDenied).code).toBe("oauth_denied");

    const oauthExpired = new RelayError(
      ERR_CODE_PLUGIN_OAUTH_FAILED,
      "timed out",
      new TextEncoder().encode('{"reason":"expired"}'),
    );
    expect(toPluginPortError(oauthExpired).code).toBe("oauth_timeout");

    expect(isRelayOfflineError(new RelayError(-1, "disconnected"))).toBe(true);
    expect(isRelayOfflineError(relayRequestTimeoutError())).toBe(false);

    const existing = new PluginPortError("no_online_device", "no device");
    expect(toPluginPortError(existing)).toBe(existing);
  });

  it("exports and maps app RPC error codes (-32100..-32106)", () => {
    expect(ERR_CODE_APP_NOT_FOUND).toBe(-32100);
    expect(ERR_CODE_APP_NOT_RUNNING).toBe(-32101);
    expect(ERR_CODE_APP_ALREADY_EXISTS).toBe(-32102);
    expect(ERR_CODE_APP_INVALID_MANIFEST).toBe(-32103);
    expect(ERR_CODE_APP_START_FAILED).toBe(-32104);
    expect(ERR_CODE_APP_MISSING_CONFIG).toBe(-32105);
    expect(ERR_CODE_APP_MISSING_RUNTIME).toBe(-32106);

    expect(
      toPluginPortError(new RelayError(ERR_CODE_APP_ALREADY_EXISTS, "exists"))
        .code,
    ).toBe("duplicate_key");
    expect(
      toPluginPortError(
        new RelayError(ERR_CODE_APP_INVALID_MANIFEST, "bad manifest"),
      ).code,
    ).toBe("manifest_invalid");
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
        new RelayError(ERR_CODE_APP_MISSING_CONFIG, "missing config"),
      ).code,
    ).toBe("needs_config");
    expect(
      toPluginPortError(
        new RelayError(ERR_CODE_APP_MISSING_RUNTIME, "node not found"),
      ).code,
    ).toBe("missing_runtime");
    expect(
      toPluginPortError(
        new RelayError(ERR_CODE_APP_START_FAILED, "exited 4 times crash loop"),
      ).code,
    ).toBe("crash_loop");
    expect(
      toPluginPortError(new RelayError(-32601, "method not found")).code,
    ).toBe("device_needs_upgrade");
  });
});

import {
  AGENTRE_UI_NAMESPACE,
  SurfaceCallSendError,
  formatPluginErrorText,
  surfaceCallErrorKind,
  type PluginErrorCode,
  type SurfaceCallErrorKind,
} from "@agentre-hub/agentre-ui";
import {
  PluginCallError,
  type PluginCallCode,
} from "@agentre-hub/agentre-wire";
import { beforeEach, describe, expect, expectTypeOf, it } from "vitest";

import i18n from "@/i18n";
import {
  decodePluginCallResultJson,
  formatPluginPageCallError,
  surfaceCallErrors,
  toSurfaceCallSendError,
} from "@/lib/pluginCallErrors";
import {
  ERR_CODE_APP_MISSING_CONFIG,
  ERR_CODE_PLUGIN_AGENT_NOT_GRANTED,
} from "@/lib/pluginRpcErrors";
import { RelayError } from "@/lib/relayClient";

describe("pluginCallErrors", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("zh-CN");
  });

  it("every non-result wire code is a page error kind of the same name", () => {
    expectTypeOf<
      Exclude<PluginCallCode, "result">
    >().toExtend<SurfaceCallErrorKind>();
    expect(surfaceCallErrorKind("device_offline")).toBe("device_offline");
  });

  it("localizes ends in the current language", async () => {
    const zh = surfaceCallErrors.end("device_offline").error.message;
    await i18n.changeLanguage("en");
    const en = surfaceCallErrors.end("device_offline").error.message;
    expect(zh).not.toBe(en);
    expect(zh).not.toContain("surface.");
    expect(en).not.toContain("surface.");
  });

  it("wraps send errors without raw peer text", () => {
    const wrapped = toSurfaceCallSendError(
      new PluginCallError(
        "call_message_too_large",
        "secret internal peer://10.0.0.1 detail",
      ),
    );
    expect(wrapped).toBeInstanceOf(SurfaceCallSendError);
    expect(wrapped.reason).toBe("call_message_too_large");
    expect(wrapped.message).toBe(
      surfaceCallErrors.text("call_message_too_large"),
    );

    const unknown = toSurfaceCallSendError(new Error("raw http://127.0.0.1"));
    expect(unknown.reason).toBe("call_failed");
    expect(unknown.message).not.toContain("127.0.0.1");
  });

  it("names the plugin-side cause of a page call only when the call code is generic", () => {
    const uiT = i18n.getFixedT(null, AGENTRE_UI_NAMESPACE);
    const details = (reason: string) =>
      new TextEncoder().encode(JSON.stringify({ reason }));
    const generic: Array<[RelayError, PluginErrorCode]> = [
      [
        new RelayError(ERR_CODE_PLUGIN_AGENT_NOT_GRANTED, "peer raw", null),
        "agent_not_granted",
      ],
      [
        new RelayError(
          -32113,
          "peer raw",
          details("plugin_page_call_mismatch"),
        ),
        "page_call_mismatch",
      ],
      [
        new RelayError(ERR_CODE_APP_MISSING_CONFIG, "peer raw", null),
        "needs_config",
      ],
      [
        new RelayError(-32114, "peer raw", details("plugin_starting")),
        "plugin_starting",
      ],
    ];
    for (const [cause, code] of generic) {
      const text = formatPluginPageCallError({ reason: "plugin_error", cause });
      expect(text).toBe(
        formatPluginErrorText(code, uiT, { subject: "plugin" }),
      );
      expect(text).not.toContain("peer raw");
    }

    // 断线时工具可能已经执行，不能被说成离线。
    expect(
      formatPluginPageCallError({
        reason: "outcome_unknown",
        cause: new RelayError(-1, "relay: 连接已断开", null),
      }),
    ).toBe(surfaceCallErrors.text("outcome_unknown"));
    expect(formatPluginPageCallError({ reason: "plugin_error" })).toBe(
      surfaceCallErrors.text("plugin_error"),
    );
  });

  it("decodes UTF-8 JSON result bytes, returns undefined on empty, and preserves non-JSON text", () => {
    expect(decodePluginCallResultJson(undefined)).toBeUndefined();
    expect(decodePluginCallResultJson(new Uint8Array())).toBeUndefined();
    expect(
      decodePluginCallResultJson(
        new TextEncoder().encode(JSON.stringify({ ok: true, count: 2 })),
      ),
    ).toEqual({ ok: true, count: 2 });
    expect(
      decodePluginCallResultJson(new TextEncoder().encode("plain text")),
    ).toBe("plain text");
  });
});

/**
 * 控制台插件调用的错误：执行端的结果码与说明归共享包归类，这里只解析本端拿到的错误对象。
 * 页面与界面都看不到对端原文，里面可能有内部地址。
 */

import {
  AGENTRE_UI_NAMESPACE,
  SurfaceCallSendError,
  createSurfaceCallErrors,
  formatPluginErrorText,
} from "@agentre-hub/agentre-ui";
import { PluginCallError, type PluginCallEnd } from "@agentre-hub/agentre-wire";

import i18n from "@/i18n";
import { toPluginPortError } from "@/lib/pluginRpcErrors";

const sharedText = (key: string) =>
  i18n.getFixedT(null, AGENTRE_UI_NAMESPACE)(key);

export const surfaceCallErrors = createSurfaceCallErrors(sharedText);

/** 把发送阶段抛出的错误折成页面认识的发送失败。 */
export function toSurfaceCallSendError(error: unknown): SurfaceCallSendError {
  if (error instanceof SurfaceCallSendError) return error;
  return surfaceCallErrors.sendError(
    error instanceof PluginCallError ? error.code : null,
    { cause: error },
  );
}

/**
 * 插件自带页面的调用失败说明。结果码只说得出「插件出错」时，按设备回的插件错误码说清原因
 * （没有授权给这个成员、还没配置、正在启动等）；其余结果码本身已经更准确。
 */
export function formatPluginPageCallError(
  end: Pick<PluginCallEnd, "reason" | "cause">,
): string {
  if (end.reason === "plugin_error" && end.cause !== undefined) {
    return formatPluginErrorText(
      toPluginPortError(end.cause, "plugin").code,
      i18n.getFixedT(null, AGENTRE_UI_NAMESPACE),
      { subject: "plugin" },
    );
  }
  return surfaceCallErrors.end(end.reason).error.message;
}

/** 解码插件调用回包的 UTF-8 JSON 字节；空字节回 undefined，非 JSON 原样保留文本。 */
export function decodePluginCallResultJson(raw: unknown): unknown {
  if (raw === undefined || raw === null) return undefined;
  if (ArrayBuffer.isView(raw)) {
    if (raw.byteLength === 0) return undefined;
    const text = new TextDecoder().decode(
      new Uint8Array(raw.buffer, raw.byteOffset, raw.byteLength),
    );
    const trimmed = text.trim();
    if (!trimmed) return undefined;
    try {
      return JSON.parse(trimmed) as unknown;
    } catch {
      return text;
    }
  }
  return raw;
}

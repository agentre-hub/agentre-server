import { useCallback, useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import {
  AlertCircle,
  Check,
  CircleSlash,
  Loader2,
  TimerOff,
  WifiOff,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import {
  ErrCodeAccountServerUnreachable,
  rpcMethods,
} from "@agentre-hub/agentre-wire";

import { Button, buttonVariants } from "@agentre-hub/agentre-ui";
import AuthLayout from "@/components/AuthLayout";
import PageTitle from "@/components/PageTitle";
import { ApiError, ApiTimeoutError, ApiUnavailableError } from "@/lib/api";
import { FAILURE_CODES } from "@/lib/errorCodes";
import { RelayError } from "@/lib/relayClient";
import { withRelayClient } from "@/lib/relayClientPool";
import { machineTarget } from "@/lib/relayTarget";
import {
  notifyPluginOAuthCompleted,
  PLUGIN_OAUTH_CALLBACK_PATH,
  resolvePendingPluginOAuth,
  type PendingPluginOAuth,
  type PluginOAuthCompletionStatus,
} from "@/pages/pluginOAuthPending";

/** 设备侧插件 RPC 业务错误码（与设备端插件宿主约定）。 */
const ERR_CODE_PLUGIN_NOT_FOUND = -32090;
const ERR_CODE_PLUGIN_UNAVAILABLE = -32091;
const ERR_CODE_PLUGIN_OAUTH_FAILED = -32094;

interface CallbackParams {
  code: string;
  state: string;
  error: string;
}

type FailureReason =
  "oauthFailed" | "pluginNotFound" | "pluginUnavailable" | "unknown";

type TerminalViewState =
  | { kind: "success" }
  | { kind: "cancelled" }
  | { kind: "expired" }
  | { kind: "offline" }
  | { kind: "failed"; reason: FailureReason };

type CallbackViewState = { kind: "working" } | TerminalViewState;

const FAILURE_BODY_KEY: Record<FailureReason, string> = {
  oauthFailed: "pluginOAuth.failed.oauthFailed",
  pluginNotFound: "pluginOAuth.failed.pluginNotFound",
  pluginUnavailable: "pluginOAuth.failed.pluginUnavailable",
  unknown: "pluginOAuth.failed.body",
};

/**
 * 读取回调参数并立即用 history.replaceState 从地址栏抹掉 query 与 hash，
 * 避免授权码留在浏览器历史记录或地址栏里。
 */
function readAndStripCallbackParams(): CallbackParams {
  const params = new URLSearchParams(window.location.search);
  const parsed: CallbackParams = {
    code: params.get("code") ?? "",
    state: params.get("state") ?? "",
    error: params.get("error") ?? "",
  };
  if (window.location.search || window.location.hash) {
    window.history.replaceState(
      window.history.state,
      "",
      window.location.pathname || PLUGIN_OAUTH_CALLBACK_PATH,
    );
  }
  return parsed;
}

/** 仅由脚本打开的标签页/弹窗才能响应 window.close()，其余场景只提供返回控制台。 */
function canCloseWindow(): boolean {
  return Boolean(window.opener) || window.history.length === 1;
}

function isCancelledOAuthError(errorCode: string): boolean {
  return errorCode.trim().toLowerCase() === "access_denied";
}

/** 从 RPC error details（JSON bytes `{"reason":"…"}`）里提取结构化 reason。 */
function readRpcErrorReason(raw: unknown): string | null {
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

/**
 * 按结构化错误码分类失败，绝不匹配英文子串，也不把对端或第三方原始文本摆到界面上。
 */
function classifyRelayError(err: unknown): TerminalViewState {
  if (err instanceof ApiError) {
    if (
      err.code === FAILURE_CODES.RelayDaemonOffline ||
      err.code === FAILURE_CODES.RelayDaemonNotFound
    ) {
      return { kind: "offline" };
    }
    return { kind: "failed", reason: "unknown" };
  }
  if (err instanceof ApiUnavailableError || err instanceof ApiTimeoutError) {
    return { kind: "offline" };
  }
  if (!(err instanceof RelayError)) {
    return { kind: "failed", reason: "unknown" };
  }

  if (
    err.notSent ||
    err.code === -1 ||
    err.code === ErrCodeAccountServerUnreachable
  ) {
    return { kind: "offline" };
  }

  switch (err.code) {
    case ERR_CODE_PLUGIN_OAUTH_FAILED: {
      const reason = readRpcErrorReason(err.raw)?.trim().toLowerCase();
      if (
        reason === "expired" ||
        reason === "state_expired" ||
        reason === "invalid_state" ||
        reason === "unknown_state"
      ) {
        return { kind: "expired" };
      }
      if (
        reason === "access_denied" ||
        reason === "cancelled" ||
        reason === "canceled"
      ) {
        return { kind: "cancelled" };
      }
      return { kind: "failed", reason: "oauthFailed" };
    }
    case ERR_CODE_PLUGIN_NOT_FOUND:
      return { kind: "failed", reason: "pluginNotFound" };
    case ERR_CODE_PLUGIN_UNAVAILABLE:
      return { kind: "failed", reason: "pluginUnavailable" };
    default:
      return { kind: "failed", reason: "unknown" };
  }
}

/**
 * 插件 OAuth 回调页（/oauth/plugin/callback）：
 * 授权码只由浏览器经中继直接转给目标设备，server 不记录、不保存任何 OAuth 参数。
 */
export default function PluginOAuthCallback() {
  const { t } = useTranslation();
  const [params] = useState<CallbackParams>(() => readAndStripCallbackParams());
  const [closable] = useState<boolean>(() => canCloseWindow());
  const [view, setView] = useState<CallbackViewState>({ kind: "working" });
  const startedRef = useRef(false);
  const aliveRef = useRef(false);
  const pendingRef = useRef<PendingPluginOAuth | null>(null);

  const finish = useCallback(
    (next: TerminalViewState) => {
      if (!aliveRef.current) return;
      setView(next);
      const status: PluginOAuthCompletionStatus = next.kind;
      notifyPluginOAuthCompleted(params.state, status);
    },
    [params.state],
  );

  const sendCodeToDevice = useCallback(
    async (pending: PendingPluginOAuth) => {
      if (pending.expiresAt && Date.now() > pending.expiresAt) {
        finish({ kind: "expired" });
        return;
      }
      if (aliveRef.current) {
        setView({ kind: "working" });
      }
      try {
        await withRelayClient(machineTarget(pending.fingerprint), (client) =>
          client.request(rpcMethods.pluginOAuthFinish, {
            pluginSyncId: pending.pluginSyncId,
            state: params.state,
            code: params.code,
            error: "",
          }),
        );
        finish({ kind: "success" });
      } catch (err) {
        finish(classifyRelayError(err));
      }
    },
    [finish, params.code, params.state],
  );

  useEffect(() => {
    aliveRef.current = true;
    if (!startedRef.current) {
      startedRef.current = true;

      const run = async () => {
        const { code, state, error } = params;
        if (!state || (!code && !error)) {
          finish({ kind: "expired" });
          return;
        }

        const pending = await resolvePendingPluginOAuth(state);
        if (!pending || (pending.expiresAt && Date.now() > pending.expiresAt)) {
          finish({ kind: "expired" });
          return;
        }
        pendingRef.current = pending;

        if (error) {
          try {
            await withRelayClient(
              machineTarget(pending.fingerprint),
              (client) =>
                client.request(rpcMethods.pluginOAuthFinish, {
                  pluginSyncId: pending.pluginSyncId,
                  state,
                  code: "",
                  error,
                }),
            );
          } catch {
            // 取消或拒绝时转发给设备是尽力通知，页面按授权结果展示。
          }
          if (isCancelledOAuthError(error)) {
            finish({ kind: "cancelled" });
          } else {
            finish({ kind: "failed", reason: "oauthFailed" });
          }
          return;
        }

        await sendCodeToDevice(pending);
      };

      void run();
    }

    return () => {
      aliveRef.current = false;
    };
  }, [finish, params, sendCodeToDevice]);

  const handleClose = () => {
    window.close();
  };

  const handleRetry = () => {
    const pending = pendingRef.current;
    if (!pending) {
      finish({ kind: "expired" });
      return;
    }
    void sendCodeToDevice(pending);
  };

  const showRetry = view.kind === "offline";
  const exitVariant = showRetry ? "outline" : "default";

  return (
    <AuthLayout>
      <div className="flex w-full max-w-[28rem] flex-col items-center gap-6 rounded-2xl bg-sheet p-6 text-center shadow-overlay sm:p-10">
        {view.kind === "working" && (
          <>
            <div className="flex size-[60px] items-center justify-center rounded-full bg-code-surface">
              <Loader2
                className="size-6 animate-spin text-muted-foreground"
                aria-hidden="true"
              />
            </div>
            <div className="space-y-2">
              <PageTitle>{t("pluginOAuth.working.title")}</PageTitle>
              <p className="text-sm text-muted-foreground">
                {t("pluginOAuth.working.body")}
              </p>
            </div>
          </>
        )}

        {view.kind === "success" && (
          <>
            <div className="flex size-[60px] items-center justify-center rounded-full bg-status-running-bg">
              <Check
                className="size-6 text-status-running"
                aria-hidden="true"
              />
            </div>
            <div className="space-y-2">
              <PageTitle>{t("pluginOAuth.success.title")}</PageTitle>
              <p className="text-sm text-muted-foreground">
                {t("pluginOAuth.success.body")}
              </p>
            </div>
          </>
        )}

        {view.kind === "cancelled" && (
          <>
            <div className="flex size-[60px] items-center justify-center rounded-full bg-code-surface">
              <CircleSlash
                className="size-6 text-muted-foreground"
                aria-hidden="true"
              />
            </div>
            <div className="space-y-2">
              <PageTitle>{t("pluginOAuth.cancelled.title")}</PageTitle>
              <p className="text-sm text-muted-foreground">
                {t("pluginOAuth.cancelled.body")}
              </p>
            </div>
          </>
        )}

        {view.kind === "expired" && (
          <>
            <div className="flex size-[60px] items-center justify-center rounded-full bg-status-waiting-bg">
              <TimerOff
                className="size-6 text-status-waiting"
                aria-hidden="true"
              />
            </div>
            <div className="space-y-2">
              <PageTitle>{t("pluginOAuth.expired.title")}</PageTitle>
              <p className="text-sm text-muted-foreground">
                {t("pluginOAuth.expired.body")}
              </p>
            </div>
          </>
        )}

        {view.kind === "offline" && (
          <>
            <div className="flex size-[60px] items-center justify-center rounded-full bg-status-waiting-bg">
              <WifiOff
                className="size-6 text-status-waiting"
                aria-hidden="true"
              />
            </div>
            <div className="space-y-2">
              <PageTitle>{t("pluginOAuth.offline.title")}</PageTitle>
              <p className="text-sm text-muted-foreground">
                {t("pluginOAuth.offline.body")}
              </p>
            </div>
          </>
        )}

        {view.kind === "failed" && (
          <>
            <div className="flex size-[60px] items-center justify-center rounded-full bg-status-waiting-bg">
              <AlertCircle
                className="size-6 text-status-waiting"
                aria-hidden="true"
              />
            </div>
            <div className="space-y-2">
              <PageTitle>{t("pluginOAuth.failed.title")}</PageTitle>
              <p className="text-sm text-muted-foreground">
                {t(FAILURE_BODY_KEY[view.reason])}
              </p>
            </div>
          </>
        )}

        {view.kind !== "working" && (
          <div className="flex w-full flex-col gap-3">
            {showRetry && (
              <Button
                type="button"
                variant="default"
                className="w-full"
                onClick={handleRetry}
              >
                {t("pluginOAuth.retry")}
              </Button>
            )}
            {closable ? (
              <Button
                type="button"
                variant={exitVariant}
                className="w-full"
                onClick={handleClose}
              >
                {t("pluginOAuth.close")}
              </Button>
            ) : (
              <Link
                to="/overview"
                className={buttonVariants({
                  variant: exitVariant,
                  className: "w-full",
                })}
              >
                {t("pluginOAuth.backToConsole")}
              </Link>
            )}
          </div>
        )}
      </div>
    </AuthLayout>
  );
}

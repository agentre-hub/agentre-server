import {
  ErrCodePeerExecutionUnavailable,
  PLUGIN_CALL_REFUSED_RPC_CODE,
  rpcMethods,
  type RpcNotificationBody,
} from "@agentre-hub/agentre-wire";
import { renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useSessionDecisionPorts } from "@/components/session/useSessionDecisionPorts";
import { surfaceCallErrors } from "@/lib/pluginCallErrors";
import { RelayError, type RelayClient } from "@/lib/relayClient";
import i18n from "@/i18n";

/**
 * 转录里的审批卡（`tool_approval`：org、ctl…）按下去，要打到那条会话所在机器的
 * `toolApproval.answer` 上（spec 2026-09-22 决策 13）：一条通用方法，按
 * conversation_id + request_id 指代那张卡。
 */
describe("useSessionDecisionPorts 的审批卡作答", () => {
  function setup(request: ReturnType<typeof vi.fn>) {
    const clientRef = { current: { request } as unknown as RelayClient };
    const originRef = { current: "fp-desktop" as string | undefined };
    return renderHook(() =>
      useSessionDecisionPorts({ sid: "conv-7", clientRef, originRef }),
    );
  }

  it("给定会话里一张待批的审批卡，当批准，则以会话 id、requestId 与 allow 调 toolApproval.answer", async () => {
    const request = vi.fn().mockResolvedValue({});
    const { result } = setup(request);

    await result.current.transcriptPorts.answerToolApproval({
      sessionId: 7,
      requestId: "ctl-1",
      allow: true,
    });

    const call = request.mock.calls.find(
      ([method]) => method === rpcMethods.toolApprovalAnswer,
    );
    expect(call?.[1]).toEqual({
      conversationId: "conv-7",
      requestId: "ctl-1",
      allow: true,
    });
  });

  it("给定那张卡已不再挂起，当作答，则中继的错误冒泡给卡片", async () => {
    const request = vi.fn(async (method: unknown) => {
      if (method === rpcMethods.toolApprovalAnswer) {
        throw new Error("no pending tool approval ctl-1");
      }
      return {};
    });
    const { result } = setup(request);

    await expect(
      result.current.transcriptPorts.answerToolApproval({
        sessionId: 7,
        requestId: "ctl-1",
        allow: false,
      }),
    ).rejects.toThrow("no pending tool approval");
  });

  it.each([
    [true, "once"],
    [true, "session"],
    [true, "always"],
    [false, "deny"],
  ] as const)(
    "给定四选审批卡，当选择 allow=%s decision=%s，则把 decision 带到 toolApproval.answer",
    async (allow, decision) => {
      const request = vi.fn().mockResolvedValue({});
      const { result } = setup(request);

      await result.current.transcriptPorts.answerToolApproval({
        sessionId: 7,
        requestId: "plg-req-1",
        allow,
        decision,
      });

      const call = request.mock.calls.find(
        ([method]) => method === rpcMethods.toolApprovalAnswer,
      );
      expect(call?.[1]).toEqual({
        conversationId: "conv-7",
        requestId: "plg-req-1",
        allow,
        decision,
      });
    },
  );
});

describe("useSessionDecisionPorts 的插件页面调用与卡片端口", () => {
  beforeEach(async () => {
    localStorage.clear();
    await i18n.changeLanguage("zh-CN");
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  function createFakePageClient(request: ReturnType<typeof vi.fn>) {
    const notificationListeners = new Set<
      (notification: RpcNotificationBody) => void
    >();
    const disconnectListeners = new Set<() => void>();
    const notify = vi.fn();
    const client = {
      state: "connected" as const,
      request,
      notify,
      onNotification(listener: (notification: RpcNotificationBody) => void) {
        notificationListeners.add(listener);
        return () => notificationListeners.delete(listener);
      },
      onDisconnect(listener: () => void) {
        disconnectListeners.add(listener);
        return () => disconnectListeners.delete(listener);
      },
    } as unknown as RelayClient;
    return {
      client,
      notify,
      emitNotification(n: RpcNotificationBody) {
        for (const l of [...notificationListeners]) l(n);
      },
      emitDisconnect() {
        for (const l of [...disconnectListeners]) l();
      },
    };
  }

  const openOkResponse = {
    heldOpen: false,
    maxMessageBytes: BigInt(256 << 10),
    windowBytes: BigInt(1 << 20),
    windowMessages: BigInt(16),
    connectionWindowBytes: BigInt(4 << 20),
    connectionWindowMessages: BigInt(64),
  };

  it("callPluginPage 经 openPluginCall（origin=page）发往会话所在设备并解码 UTF-8 JSON 结果，且无执行超时", async () => {
    vi.useFakeTimers();
    let capturedCallId = "";
    const request = vi.fn(
      async (method: unknown, params: unknown, _options?: unknown) => {
        if (method === rpcMethods.pluginCallOpen) {
          capturedCallId = (params as { callId: string }).callId;
          return openOkResponse;
        }
        return {};
      },
    );
    const fake = createFakePageClient(request);
    const clientRef = { current: fake.client as RelayClient | null };
    const originRef = { current: undefined as string | undefined };
    const { result } = renderHook(() =>
      useSessionDecisionPorts({ sid: "conv-9", clientRef, originRef }),
    );

    const pending = result.current.transcriptPorts.callPluginPage!({
      sessionId: 1,
      pluginSyncId: "plg-db",
      callId: "call-1",
      tool: "run_query",
      arguments: { sql: "SELECT 1" },
    });

    const call = request.mock.calls.find(
      ([method]) => method === rpcMethods.pluginCallOpen,
    );
    expect(call).toBeDefined();
    expect(call?.[1]).toMatchObject({
      conversationId: "conv-9",
      pluginSyncId: "plg-db",
      tool: "run_query",
      origin: { case: "page", value: { callId: "call-1" } },
    });
    expect(
      JSON.parse(
        new TextDecoder().decode(
          (call?.[1] as { argumentsJson: Uint8Array }).argumentsJson,
        ),
      ),
    ).toEqual({ sql: "SELECT 1" });
    // 审批没有时限：必须以 timeoutMs: null 关闭客户端超时。
    expect(
      (call?.[2] as { timeoutMs?: number | null } | undefined)?.timeoutMs,
    ).toBeNull();

    // 推进很长时间模拟等待人工审批，调用不得自行超时。
    await vi.advanceTimersByTimeAsync(2 * 60 * 60 * 1000);
    fake.emitNotification({
      case: "pluginCallEndNotification",
      callId: capturedCallId,
      reason: "result",
      message: "",
      resultJson: new TextEncoder().encode(
        JSON.stringify({ content: [{ type: "text", text: "rows=3" }] }),
      ),
      isError: false,
      messages: 0,
    });

    await expect(pending).resolves.toEqual({
      resultJson: { content: [{ type: "text", text: "rows=3" }] },
      isError: false,
    });
  });

  it("callPluginPage 离线或收到拒绝码时抛出本地化文案，不泄露原始对端串或内部 ID", async () => {
    const offlineRef = { current: null as RelayClient | null };
    const originRef = { current: undefined as string | undefined };
    const { result: offlineHook } = renderHook(() =>
      useSessionDecisionPorts({
        sid: "conv-offline",
        clientRef: offlineRef,
        originRef,
      }),
    );

    await expect(
      offlineHook.current.transcriptPorts.callPluginPage!({
        sessionId: 1,
        pluginSyncId: "plg-secret-id",
        callId: "c-1",
        tool: "query",
        arguments: {},
      }),
    ).rejects.toThrow(surfaceCallErrors.text("device_offline"));

    const request = vi
      .fn()
      .mockRejectedValueOnce(
        new RelayError(
          PLUGIN_CALL_REFUSED_RPC_CODE,
          "raw peer: plugin plg-secret-id disabled",
          new TextEncoder().encode(JSON.stringify({ reason: "disabled" })),
        ),
      )
      .mockRejectedValueOnce(
        new RelayError(
          ErrCodePeerExecutionUnavailable,
          "peer unreachable fp-secret",
          null,
        ),
      )
      .mockRejectedValueOnce(
        new RelayError(
          PLUGIN_CALL_REFUSED_RPC_CODE,
          "raw peer: page_refused secret-token",
          new TextEncoder().encode(JSON.stringify({ reason: "page_refused" })),
        ),
      );
    const fake = createFakePageClient(request);
    const clientRef = { current: fake.client as RelayClient | null };
    const { result } = renderHook(() =>
      useSessionDecisionPorts({ sid: "conv-9", clientRef, originRef }),
    );

    await expect(
      result.current.transcriptPorts.callPluginPage!({
        sessionId: 1,
        pluginSyncId: "plg-secret-id",
        callId: "c-1",
        tool: "query",
        arguments: {},
      }),
    ).rejects.toSatisfy((err: unknown) => {
      const msg = err instanceof Error ? err.message : String(err);
      return (
        msg === surfaceCallErrors.text("disabled") &&
        !msg.includes("raw peer") &&
        !msg.includes("plg-secret-id")
      );
    });

    await expect(
      result.current.transcriptPorts.callPluginPage!({
        sessionId: 1,
        pluginSyncId: "plg-secret-id",
        callId: "c-2",
        tool: "query",
        arguments: {},
      }),
    ).rejects.toSatisfy((err: unknown) => {
      const msg = err instanceof Error ? err.message : String(err);
      return (
        msg === surfaceCallErrors.text("device_offline") &&
        !msg.includes("fp-secret")
      );
    });

    await expect(
      result.current.transcriptPorts.callPluginPage!({
        sessionId: 1,
        pluginSyncId: "plg-secret-id",
        callId: "c-3",
        tool: "query",
        arguments: {},
      }),
    ).rejects.toSatisfy((err: unknown) => {
      const msg = err instanceof Error ? err.message : String(err);
      return (
        msg === surfaceCallErrors.text("page_refused") &&
        !msg.includes("secret-token")
      );
    });
  });

  it("callPluginPage 在途切换会话时以 ui_closed 结束并忽略过期响应", async () => {
    let capturedCallId = "";
    const request = vi.fn(async (method: unknown, params: unknown) => {
      if (method === rpcMethods.pluginCallOpen) {
        capturedCallId = (params as { callId: string }).callId;
        return openOkResponse;
      }
      return {};
    });
    const fake = createFakePageClient(request);
    const clientRef = { current: fake.client as RelayClient | null };
    const originRef = { current: undefined as string | undefined };
    const { result, rerender } = renderHook(
      ({ sid }) => useSessionDecisionPorts({ sid, clientRef, originRef }),
      { initialProps: { sid: "conv-old" } },
    );

    const pending = result.current.transcriptPorts.callPluginPage!({
      sessionId: 1,
      pluginSyncId: "plg-db",
      callId: "call-1",
      tool: "query",
      arguments: {},
    });
    await Promise.resolve();

    rerender({ sid: "conv-new" });

    // 切走会话后晚到的结果必须被忽略
    fake.emitNotification({
      case: "pluginCallEndNotification",
      callId: capturedCallId,
      reason: "result",
      message: "",
      resultJson: new TextEncoder().encode(JSON.stringify({ stale: true })),
      isError: false,
      messages: 0,
    });

    await expect(pending).rejects.toThrow(surfaceCallErrors.text("ui_closed"));
  });

  it("按会话隔离读写界面插件草稿，并透传 surfaces / fillComposer / openPluginSettings", async () => {
    const request = vi.fn().mockResolvedValue({});
    const clientRef = { current: { request } as unknown as RelayClient };
    const originRef = { current: undefined as string | undefined };
    const fillComposerRef = { current: vi.fn() };
    const openPluginSettingsRef = { current: vi.fn() };

    const { result } = renderHook(() =>
      useSessionDecisionPorts({
        sid: "conv-surfaces",
        clientRef,
        originRef,
        fillComposerRef,
        openPluginSettingsRef,
      }),
    );

    expect(result.current.transcriptPorts.surfaces).toBeDefined();
    const id = {
      message: 2,
      surface: "tag:demo-box",
      index: 0,
      digest: "d",
    };
    result.current.transcriptPorts.surfaceDrafts!.save(1, id, { tb: 16 });
    expect(result.current.transcriptPorts.surfaceDrafts!.load(1, id)).toEqual({
      tb: 16,
    });

    result.current.transcriptPorts.fillComposer!({
      text: "hello",
      source: "DB",
    });
    expect(fillComposerRef.current).toHaveBeenCalledWith({
      text: "hello",
      source: "DB",
    });

    result.current.transcriptPorts.openPluginSettings!("plg-1");
    expect(openPluginSettingsRef.current).toHaveBeenCalledWith("plg-1");
  });
});

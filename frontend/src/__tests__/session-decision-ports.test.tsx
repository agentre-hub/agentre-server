import {
  ErrCodeAccountServerUnreachable,
  rpcMethods,
} from "@agentre-hub/agentre-wire";
import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { useSessionDecisionPorts } from "@/components/session/useSessionDecisionPorts";
import {
  RelayError,
  relayRequestTimeoutError,
  type RelayClient,
} from "@/lib/relayClient";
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

  it("callPluginPage 发 PLUGIN_PAGE_CALL 到会话所在设备并解码 UTF-8 JSON 结果", async () => {
    const request = vi.fn().mockResolvedValue({
      resultJson: new TextEncoder().encode(
        JSON.stringify({ content: [{ type: "text", text: "rows=3" }] }),
      ),
      isError: false,
    });
    const clientRef = { current: { request } as unknown as RelayClient };
    const originRef = { current: undefined as string | undefined };
    const { result } = renderHook(() =>
      useSessionDecisionPorts({ sid: "conv-9", clientRef, originRef }),
    );

    const out = await result.current.transcriptPorts.callPluginPage!({
      sessionId: 1,
      pluginSyncId: "plg-db",
      callId: "call-1",
      tool: "run_query",
      arguments: { sql: "SELECT 1" },
    });

    const call = request.mock.calls.find(
      ([method]) => method === rpcMethods.pluginPageCall,
    );
    expect(call).toBeDefined();
    expect(call?.[1]).toMatchObject({
      conversationId: "conv-9",
      pluginSyncId: "plg-db",
      callId: "call-1",
      tool: "run_query",
    });
    expect(
      JSON.parse(
        new TextDecoder().decode(
          (call?.[1] as { argumentsJson: Uint8Array }).argumentsJson,
        ),
      ),
    ).toEqual({ sql: "SELECT 1" });
    // 工具要等人审批，审批没有时限：不能用普通请求的等应答上限，且必须落在定时器
    // 能表示的范围内（超过 2^31-1 毫秒会立刻触发）。
    const timeoutMs = (call?.[2] as { timeoutMs?: number } | undefined)
      ?.timeoutMs;
    expect(timeoutMs).toBeGreaterThanOrEqual(60 * 60 * 1000);
    expect(timeoutMs).toBeLessThan(2 ** 31);
    expect(out).toEqual({
      resultJson: { content: [{ type: "text", text: "rows=3" }] },
      isError: false,
    });
  });

  it("callPluginPage 离线或收到插件错误码时抛出本地化文案，不泄露原始对端串或内部 ID", async () => {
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
    ).rejects.toThrow(/离线/);

    const request = vi
      .fn()
      .mockRejectedValueOnce(
        new RelayError(-32092, "raw peer: plugin plg-secret-id disabled", null),
      )
      .mockRejectedValueOnce(
        new RelayError(
          ErrCodeAccountServerUnreachable,
          "peer unreachable fp-secret",
          null,
        ),
      )
      .mockRejectedValueOnce(relayRequestTimeoutError());
    const clientRef = { current: { request } as unknown as RelayClient };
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
        msg.includes("已停用") &&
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
      return msg.includes("离线") && !msg.includes("fp-secret");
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
      return msg.includes("超时") && !msg.includes("离线");
    });
  });

  it("callPluginPage 在途切换会话时忽略过期响应", async () => {
    let settle!: (val: unknown) => void;
    const request = vi.fn(
      () =>
        new Promise((resolve) => {
          settle = resolve;
        }),
    );
    const clientRef = { current: { request } as unknown as RelayClient };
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

    rerender({ sid: "conv-new" });
    settle({
      resultJson: new TextEncoder().encode(JSON.stringify({ stale: true })),
      isError: false,
    });

    await expect(pending).rejects.toThrow(/失败/);
  });

  it("按会话隔离读写卡片草稿，并按 ref 透传 sendCardAnswer / fillComposer / openPluginSettings", async () => {
    const request = vi.fn().mockResolvedValue({});
    const clientRef = { current: { request } as unknown as RelayClient };
    const originRef = { current: undefined as string | undefined };
    const sendCardAnswerRef = {
      current: vi.fn().mockResolvedValue(undefined),
    };
    const fillComposerRef = { current: vi.fn() };
    const openPluginSettingsRef = { current: vi.fn() };

    const { result } = renderHook(() =>
      useSessionDecisionPorts({
        sid: "conv-cards",
        clientRef,
        originRef,
        sendCardAnswerRef,
        fillComposerRef,
        openPluginSettingsRef,
      }),
    );

    result.current.transcriptPorts.saveCardDraft!("card-draft:1:2:d:0", {
      tb: 16,
    });
    expect(
      result.current.transcriptPorts.loadCardDraft!("card-draft:1:2:d:0"),
    ).toEqual({ tb: 16 });

    await result.current.transcriptPorts.sendCardAnswer!({
      digest: "d",
      index: 0,
      action: "submit",
      values: { tb: 16 },
      text: "16 TB",
    });
    expect(sendCardAnswerRef.current).toHaveBeenCalledTimes(1);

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

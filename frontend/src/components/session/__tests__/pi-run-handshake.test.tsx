/**
 * agentred 上 Pi 会话的后续发送走 register → prepare → start 三步握手：
 *   - 同一轮三步在 permissionMode 里带同一个 generation owner token，第三步带上
 *     prepare 返回的 providerSessionId；
 *   - 桌面端自管的 Pi 与 agentred 上的非 Pi（如 claudecode）保持单次普通 run；
 *   - prepare 返回空 providerSessionId 时报错、不进入 start、并清理已注册的一代；
 *   - register 自身失败时不发 runtime.abort，避免误杀已在跑的一轮；
 *   - 大消息发送时，start 步带 timeoutMs 与 onUpload，register/prepare 步只放宽
 *     timeoutMs（进度条不重复走三遍）。
 */
import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  ErrCodeSessionRunning,
  rpcMethods,
  type SessionSummary,
} from "@agentre-hub/agentre-wire";

import {
  useSessionSend,
  useTurnActivity,
} from "@/components/session/useSessionSend";
import { useSteerQueue } from "@/components/session/useSteerQueue";
import { RelayError } from "@/lib/relayClient";

const relayTicket = {
  peerFingerprint: "fp-web",
  clientName: "Browser",
  accessToken: "t",
  expiresAt: Date.now() + 120_000,
};

const client = { request: vi.fn(), catchUp: vi.fn(async () => {}) };

function makeSummary(backendType: string): SessionSummary {
  return {
    conversationId: "conv-pi-1",
    title: "Pi 会话",
    agentSyncId: "ag-pi",
    cwd: "/srv/pi-proj",
    backendType,
    lifecycleState: "idle",
  } as unknown as SessionSummary;
}

function useSendFor(opts: {
  targetDeviceKind?: string;
  backendType: string;
  origin?: string;
  permissionMode?: string;
}) {
  const turn = useTurnActivity("conv-pi-1");
  const steerQueue = useSteerQueue();
  const send = useSessionSend({
    did: 40,
    sid: "conv-pi-1",
    originProp: opts.origin,
    status: "connected",
    summary: makeSummary(opts.backendType),
    relayTicket: relayTicket as never,
    clientRef: { current: client as never },
    originRef: { current: opts.origin },
    turn,
    effectiveTarget: { providerKey: "", modelKey: "" },
    effectivePermissionMode: opts.permissionMode ?? "default",
    targetDeviceKind: opts.targetDeviceKind,
    setPinnedAgentredUnavailable: () => {},
    steerQueue,
  });
  return { turn, send };
}

function runCalls() {
  return client.request.mock.calls.filter(
    ([method]) => method === rpcMethods.runtimeRun,
  );
}

beforeEach(() => {
  client.request.mockReset();
});

describe("useSessionSend 的 agentred Pi 三步握手", () => {
  it("agentred 上的 Pi 后续发送走 register → prepare → start，共用同一代 owner 与 prepare 返回的 providerSessionId", async () => {
    let step = 0;
    client.request.mockImplementation(
      async (method: unknown, params?: unknown) => {
        if (method !== rpcMethods.runtimeRun) return {};
        step += 1;
        const conversationId = (params as { conversationId: string })
          .conversationId;
        return step === 1
          ? { conversationId }
          : { conversationId, providerSessionId: "pi-session-42" };
      },
    );

    const { result } = renderHook(() =>
      useSendFor({
        targetDeviceKind: "agentred",
        backendType: "piagent",
        origin: "fp-origin",
        permissionMode: "",
      }),
    );

    await act(async () => {
      await result.current.send.sendMessage({ text: "继续帮我查日志" });
    });

    const runs = runCalls();
    expect(runs).toHaveLength(3);
    const params = runs.map(([, p]) => p as Record<string, unknown>);
    const owner = params[0].permissionMode;
    expect(owner).toEqual(expect.any(String));
    expect(owner).not.toBe("");
    expect(params[1].permissionMode).toBe(owner);
    expect(params[2].permissionMode).toBe(owner);
    expect(params[0].providerSessionId).toBeUndefined();
    expect(params[1].providerSessionId).toBeUndefined();
    expect(params[2].providerSessionId).toBe("pi-session-42");
    expect(params[2].userText).toBe("继续帮我查日志");
    expect(params[2].peerFingerprint).toBe("fp-origin");
    expect(result.current.send.failedSends).toEqual([]);
  });

  it("桌面端托管的 Pi 保持单次普通 runtime.run", async () => {
    client.request.mockResolvedValue({ conversationId: "conv-pi-1" });

    const { result } = renderHook(() =>
      useSendFor({
        targetDeviceKind: "desktop",
        backendType: "piagent",
        permissionMode: "default",
      }),
    );

    await act(async () => {
      await result.current.send.sendMessage({ text: "桌面端跑这一轮" });
    });

    const runs = runCalls();
    expect(runs).toHaveLength(1);
    const params = runs[0][1] as Record<string, unknown>;
    expect(params.permissionMode).toBe("default");
    expect(params.providerSessionId).toBeUndefined();
    expect(result.current.send.failedSends).toEqual([]);
  });

  it("agentred 上的 claudecode 保持单次普通 runtime.run", async () => {
    client.request.mockResolvedValue({ conversationId: "conv-pi-1" });

    const { result } = renderHook(() =>
      useSendFor({
        targetDeviceKind: "agentred",
        backendType: "claudecode",
        permissionMode: "acceptEdits",
      }),
    );

    await act(async () => {
      await result.current.send.sendMessage({ text: "普通 claude 轮次" });
    });

    const runs = runCalls();
    expect(runs).toHaveLength(1);
    const params = runs[0][1] as Record<string, unknown>;
    expect(params.permissionMode).toBe("acceptEdits");
    expect(params.providerSessionId).toBeUndefined();
    expect(result.current.send.failedSends).toEqual([]);
  });

  it("prepare 返回空 providerSessionId 时报错、不进入 start、并 abort 已注册的一代", async () => {
    let step = 0;
    client.request.mockImplementation(
      async (method: unknown, params?: unknown) => {
        if (method === rpcMethods.runtimeAbort) return {};
        if (method !== rpcMethods.runtimeRun) return {};
        step += 1;
        const conversationId = (params as { conversationId: string })
          .conversationId;
        return step === 1
          ? { conversationId }
          : { conversationId, providerSessionId: "   " };
      },
    );

    const { result } = renderHook(() =>
      useSendFor({
        targetDeviceKind: "agentred",
        backendType: "piagent",
        origin: "fp-origin",
      }),
    );

    await act(async () => {
      await result.current.send.sendMessage({ text: "准备返回空 id" });
    });

    expect(runCalls()).toHaveLength(2);
    expect(client.request).toHaveBeenCalledWith(rpcMethods.runtimeAbort, {
      conversationId: "conv-pi-1",
      peerFingerprint: "fp-origin",
    });
    expect(result.current.send.failedSends).toHaveLength(1);
    expect(result.current.send.failedSends[0]).toMatchObject({
      text: "准备返回空 id",
      kind: "rejected",
    });
    expect(result.current.send.failedSends[0].detail).toBeUndefined();
  });

  it("register 自身被拒（如会话运行中）时不发 runtime.abort", async () => {
    client.request.mockRejectedValue(
      new RelayError(ErrCodeSessionRunning, "session already running"),
    );

    const { result } = renderHook(() =>
      useSendFor({
        targetDeviceKind: "agentred",
        backendType: "piagent",
      }),
    );

    await act(async () => {
      await result.current.send.sendMessage({ text: "撞上运行中" });
    });

    expect(runCalls()).toHaveLength(1);
    expect(
      client.request.mock.calls.some(
        ([method]) => method === rpcMethods.runtimeAbort,
      ),
    ).toBe(false);
    expect(result.current.send.failedSends[0]).toMatchObject({
      text: "撞上运行中",
      kind: "sessionRunning",
    });
  });

  it("大消息在 agentred Pi 握手里：start 步带 timeoutMs 与 onUpload，register/prepare 步只放宽 timeoutMs", async () => {
    let step = 0;
    client.request.mockImplementation(
      async (method: unknown, params?: unknown) => {
        if (method !== rpcMethods.runtimeRun) return {};
        step += 1;
        const conversationId = (params as { conversationId: string })
          .conversationId;
        return step === 1
          ? { conversationId }
          : { conversationId, providerSessionId: "pi-big-1" };
      },
    );

    const { result } = renderHook(() =>
      useSendFor({
        targetDeviceKind: "agentred",
        backendType: "piagent",
      }),
    );

    // 超过 UploadProgressMinBytes（128 KiB）
    const bigText = "a".repeat(140 * 1024);
    await act(async () => {
      await result.current.send.sendMessage({ text: bigText });
    });

    const runs = runCalls();
    expect(runs).toHaveLength(3);
    const opts = runs.map(([, , o]) => o as Record<string, unknown>);
    expect(opts[0]).toEqual({ timeoutMs: expect.any(Number) });
    expect(opts[1]).toEqual({ timeoutMs: expect.any(Number) });
    expect(opts[2]).toEqual({
      timeoutMs: expect.any(Number),
      onUpload: expect.any(Function),
    });
  });
});

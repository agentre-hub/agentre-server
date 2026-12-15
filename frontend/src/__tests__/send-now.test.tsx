/**
 * `sendNow` 是「整理成审阅」等一次性动作用的立即发送：发不出去就如实回 `{ok:false}`，
 * 由调用方就地提示 —— 不能落成一颗用户没写过的失败气泡。
 */
import { act, renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import type { SessionSummary } from "@agentre-hub/agentre-wire";

import "@/i18n";
import {
  useSessionSend,
  useTurnActivity,
} from "@/components/session/useSessionSend";
import { useSteerQueue } from "@/components/session/useSteerQueue";

const summary = {
  conversationId: "A",
  title: "重构登录页",
  agentSyncId: "ag-1",
  cwd: "/home/agent/proj",
  backendType: "claudecode",
  lifecycleState: "idle",
} as unknown as SessionSummary;

const client = { request: vi.fn(), catchUp: vi.fn(async () => {}) };

function useSendWithoutTicket() {
  const turn = useTurnActivity("A");
  const steerQueue = useSteerQueue();
  return useSessionSend({
    did: 1,
    sid: "A",
    originProp: undefined,
    status: "connected",
    summary,
    relayTicket: null,
    clientRef: { current: client as never },
    originRef: { current: undefined },
    turn,
    effectiveTarget: { providerKey: "", modelKey: "" },
    effectivePermissionMode: "default",
    setPinnedAgentredUnavailable: () => {},
    steerQueue,
  });
}

describe("sendNow", () => {
  it("Given 连上了但中继票据还没到, When sendNow, Then 回 ok:false 且不留失败气泡", async () => {
    const { result } = renderHook(() => useSendWithoutTicket());
    let outcome: { ok: boolean } | undefined;
    await act(async () => {
      outcome = await result.current.sendNow("请把这次改动整理成审阅");
    });
    expect(outcome).toEqual({ ok: false });
    expect(result.current.failedSends).toEqual([]);
    expect(client.request).not.toHaveBeenCalled();
  });
});

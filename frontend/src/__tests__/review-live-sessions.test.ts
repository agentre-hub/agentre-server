/**
 * 网页端审阅实时会话查表（fetchLiveSessionsMap）的 step / ask 补充、文案格式化与降级行为。
 */
import { create } from "@bufbuild/protobuf";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  NotifyEvent,
  NotifyRunResultDone,
  rpcMethods,
} from "@agentre-hub/agentre-wire";

import { ApiError } from "@/lib/api";
import { machineTarget } from "@/lib/relayTarget";
import {
  boundOneLine,
  fetchLiveSessionsMap,
  formatToolActivityText,
  resetLiveSessionsCache,
} from "@/lib/reviews";
import { makeDevice, makeMirrorRow } from "./review-fixtures";

const apiMock = vi.fn();
vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: (...args: unknown[]) => apiMock(...args) };
});

const withRelayClientMock = vi.fn();
vi.mock("@/lib/relayClientPool", () => ({
  withRelayClient: (...args: unknown[]) => withRelayClientMock(...args),
  acquireRelayClient: vi.fn(),
  relayClientPool: { subscribeSignals: () => () => {} },
}));

function utf8Json(obj: Record<string, unknown>): Uint8Array {
  return new TextEncoder().encode(JSON.stringify(obj));
}

describe("审阅活动行工具文案格式化（与桌面端 review.go 同口径）", () => {
  it("description 优先于 command，其余键按既定顺序取值", () => {
    expect(
      formatToolActivityText("Bash", {
        command: "go test ./...",
        description: "跑单测",
      }),
    ).toBe("Bash: 跑单测");
    expect(
      formatToolActivityText("Bash", {
        command: "  go test   ./... \n  -race ",
      }),
    ).toBe("Bash: go test ./... -race");
    expect(
      formatToolActivityText("Edit", {
        file_path: "src/lib/reviews.ts",
        path: "other.ts",
      }),
    ).toBe("Edit: src/lib/reviews.ts");
    expect(formatToolActivityText("Read", undefined)).toBe("Read");
  });

  it("多行与多余空白折叠成单行，超过 120 字符按码点截断并补省略号", () => {
    expect(boundOneLine("  第一行\n\t第二行   第三行  ")).toBe(
      "第一行 第二行 第三行",
    );
    const longText = "a".repeat(150);
    const cut = boundOneLine(longText);
    expect(Array.from(cut).length).toBe(120);
    expect(cut.endsWith("…")).toBe(true);
    expect(cut).toBe(`${"a".repeat(119)}…`);
  });
});

describe("fetchLiveSessionsMap: running step 与 waiting ask", () => {
  beforeEach(() => {
    resetLiveSessionsCache();
    apiMock.mockReset();
    withRelayClientMock.mockReset();
  });

  it("waiting 会话从真实 Protobuf sessionPendingWaiters 取出提问（或 header）与「工具名: 摘要」，同机器复用通道", async () => {
    const relayTargets: string[] = [];
    const relayRequest = vi.fn(
      async (method: unknown, params: { conversationId?: string }) => {
        if (method !== rpcMethods.sessionPendingWaiters) return {};
        if (params.conversationId === "conv-ask") {
          return create(rpcMethods.sessionPendingWaiters.response, {
            askUserQuestions: [
              {
                requestId: "ask-1",
                questions: [
                  {
                    id: "q1",
                    header: "合并方式",
                    question: "是否直接\n合并到   main？",
                  },
                ],
              },
            ],
            toolPermissions: [],
          });
        }
        if (params.conversationId === "conv-header") {
          return create(rpcMethods.sessionPendingWaiters.response, {
            askUserQuestions: [
              {
                requestId: "ask-2",
                questions: [
                  {
                    id: "q2",
                    header: "确认发布策略",
                    question: "   ",
                  },
                ],
              },
            ],
            toolPermissions: [],
          });
        }
        if (params.conversationId === "conv-perm") {
          return create(rpcMethods.sessionPendingWaiters.response, {
            askUserQuestions: [],
            toolPermissions: [
              {
                requestId: "perm-1",
                toolName: "Bash",
                input: utf8Json({
                  description: "运行回归测试",
                  command: "pnpm test",
                }),
              },
            ],
          });
        }
        return create(rpcMethods.sessionPendingWaiters.response, {});
      },
    );
    withRelayClientMock.mockImplementation(async (target: string, fn) => {
      relayTargets.push(target);
      return fn({ request: relayRequest });
    });

    apiMock.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return { devices: [makeDevice()] };
      if (path === "/v1/agent-sessions/lookup") {
        return {
          items: [
            makeMirrorRow({
              conversation_id: "conv-ask",
              device_fingerprint: "fp-mac",
              peer_fingerprint: "fp-mac",
              lifecycle_state: "running",
              waiting_for_input: true,
            }),
            makeMirrorRow({
              conversation_id: "conv-header",
              device_fingerprint: "fp-mac",
              peer_fingerprint: "fp-mac",
              lifecycle_state: "running",
              waiting_for_input: true,
            }),
            makeMirrorRow({
              conversation_id: "conv-perm",
              device_fingerprint: "fp-mac",
              peer_fingerprint: "fp-mac",
              lifecycle_state: "running",
              waiting_for_input: true,
            }),
          ],
        };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const live = await fetchLiveSessionsMap([
      "conv-ask",
      "conv-header",
      "conv-perm",
    ]);
    expect(live["conv-ask"].state).toBe("waiting");
    expect(live["conv-ask"].ask).toBe("是否直接 合并到 main？");
    expect(live["conv-ask"].step).toBeUndefined();
    expect(live["conv-header"].state).toBe("waiting");
    expect(live["conv-header"].ask).toBe("确认发布策略");
    expect(live["conv-perm"].state).toBe("waiting");
    expect(live["conv-perm"].ask).toBe("Bash: 运行回归测试");
    expect(live["conv-perm"].step).toBeUndefined();
    // 同一台机器上的多条 waiting 会话只开一次 withRelayClient
    expect(relayTargets).toEqual([machineTarget("fp-mac")]);
  });

  it("running 会话从镜像尾部转录取当前轮最近一次工具调用（含入参摘要与截断），不越过上一轮边界", async () => {
    const longCmd = `git diff --stat ${"x".repeat(140)}`;
    apiMock.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return { devices: [makeDevice()] };
      if (path === "/v1/agent-sessions/lookup") {
        return {
          items: [
            makeMirrorRow({
              conversation_id: "conv-run",
              lifecycle_state: "running",
              waiting_for_input: false,
            }),
            makeMirrorRow({
              conversation_id: "conv-long",
              lifecycle_state: "running",
              waiting_for_input: false,
            }),
            makeMirrorRow({
              conversation_id: "conv-new-turn",
              lifecycle_state: "running",
              waiting_for_input: false,
            }),
          ],
        };
      }
      if (path.startsWith("/v1/agent-sessions/transcript?")) {
        const conv = new URL(`http://x${path}`).searchParams.get(
          "conversation_id",
        );
        if (conv === "conv-run") {
          return {
            cursor: 4,
            has_more: false,
            frames: [
              {
                seq: 1,
                method: NotifyEvent,
                createtime: 1700000000001,
                params: {
                  conversationId: "conv-run",
                  event: { kind: "user_message", text: "修一下" },
                },
              },
              {
                seq: 2,
                method: NotifyEvent,
                createtime: 1700000000002,
                params: {
                  conversationId: "conv-run",
                  event: {
                    kind: "tool_use_start",
                    id: "t1",
                    name: "Read",
                    input: { file_path: "a.ts" },
                  },
                },
              },
              {
                seq: 3,
                method: NotifyEvent,
                createtime: 1700000000003,
                params: {
                  conversationId: "conv-run",
                  event: {
                    kind: "tool_use_start",
                    id: "t2",
                    name: "Edit",
                    input: { file_path: "src/lib/reviews.ts" },
                  },
                },
              },
            ],
          };
        }
        if (conv === "conv-long") {
          return {
            cursor: 1,
            has_more: false,
            frames: [
              {
                seq: 1,
                method: NotifyEvent,
                createtime: 1700000000001,
                params: {
                  conversationId: "conv-long",
                  event: {
                    kind: "tool_use_start",
                    id: "t3",
                    name: "Bash",
                    input: { command: `  ${longCmd}\n--end ` },
                  },
                },
              },
            ],
          };
        }
        if (conv === "conv-new-turn") {
          return {
            cursor: 3,
            has_more: false,
            frames: [
              {
                seq: 1,
                method: NotifyEvent,
                createtime: 1700000000001,
                params: {
                  conversationId: "conv-new-turn",
                  event: {
                    kind: "tool_use_start",
                    id: "t0",
                    name: "Bash",
                    input: { command: "ls" },
                  },
                },
              },
              {
                seq: 2,
                method: NotifyRunResultDone,
                createtime: 1700000000002,
                params: { conversationId: "conv-new-turn" },
              },
              {
                seq: 3,
                method: NotifyEvent,
                createtime: 1700000000003,
                params: {
                  conversationId: "conv-new-turn",
                  event: { kind: "text_delta", text: "思考中" },
                },
              },
            ],
          };
        }
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const live = await fetchLiveSessionsMap([
      "conv-run",
      "conv-long",
      "conv-new-turn",
    ]);
    expect(live["conv-run"].state).toBe("running");
    expect(live["conv-run"].step).toBe("Edit: src/lib/reviews.ts");
    expect(live["conv-run"].ask).toBeUndefined();
    expect(live["conv-long"].state).toBe("running");
    expect(live["conv-long"].step).toBeDefined();
    expect(Array.from(live["conv-long"].step!).length).toBe(120);
    expect(live["conv-long"].step!.startsWith("Bash: git diff --stat ")).toBe(
      true,
    );
    expect(live["conv-long"].step!.endsWith("…")).toBe(true);
    expect(live["conv-new-turn"].state).toBe("running");
    expect(live["conv-new-turn"].step).toBeUndefined();
    expect(withRelayClientMock).not.toHaveBeenCalled();
  });

  it("idle 与 unknown 会话不填 step/ask，且不发额外中继或转录请求", async () => {
    const apiPaths: string[] = [];
    apiMock.mockImplementation(async (path: string) => {
      apiPaths.push(path);
      if (path === "/v1/devices") {
        return {
          devices: [
            makeDevice({ fingerprint: "fp-mac", online: true }),
            makeDevice({ fingerprint: "fp-off", online: false }),
          ],
        };
      }
      if (path === "/v1/agent-sessions/lookup") {
        return {
          items: [
            makeMirrorRow({
              conversation_id: "conv-idle",
              device_fingerprint: "fp-mac",
              lifecycle_state: "idle",
              waiting_for_input: false,
            }),
            makeMirrorRow({
              conversation_id: "conv-off",
              device_fingerprint: "fp-off",
              lifecycle_state: "running",
              waiting_for_input: true,
            }),
          ],
        };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const live = await fetchLiveSessionsMap([
      "conv-idle",
      "conv-off",
      "conv-missing",
    ]);
    expect(live["conv-idle"].state).toBe("idle");
    expect(live["conv-idle"].step).toBeUndefined();
    expect(live["conv-idle"].ask).toBeUndefined();
    expect(live["conv-off"].state).toBe("unknown");
    expect(live["conv-off"].step).toBeUndefined();
    expect(live["conv-off"].ask).toBeUndefined();
    expect(live["conv-missing"].state).toBe("unknown");
    expect(withRelayClientMock).not.toHaveBeenCalled();
    expect(
      apiPaths.filter((p) => p.startsWith("/v1/agent-sessions/transcript")),
    ).toEqual([]);
  });

  it("中继或转录尾部读取失败时降级为空文案，不破坏实时状态", async () => {
    withRelayClientMock.mockRejectedValue(new Error("relay unreachable"));
    apiMock.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return { devices: [makeDevice()] };
      if (path === "/v1/agent-sessions/lookup") {
        return {
          items: [
            makeMirrorRow({
              conversation_id: "conv-wait-err",
              lifecycle_state: "running",
              waiting_for_input: true,
            }),
            makeMirrorRow({
              conversation_id: "conv-run-err",
              lifecycle_state: "running",
              waiting_for_input: false,
            }),
          ],
        };
      }
      if (path.startsWith("/v1/agent-sessions/transcript?")) {
        throw new ApiError(500, "transcript boom", 500);
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const live = await fetchLiveSessionsMap(["conv-wait-err", "conv-run-err"]);
    expect(live["conv-wait-err"].state).toBe("waiting");
    expect(live["conv-wait-err"].ask).toBeUndefined();
    expect(live["conv-run-err"].state).toBe("running");
    expect(live["conv-run-err"].step).toBeUndefined();
  });
});

describe("fetchLiveSessionsMap: 未镜像到账号的桌面端会话经中继回退", () => {
  beforeEach(() => {
    resetLiveSessionsCache();
    apiMock.mockReset();
    withRelayClientMock.mockReset();
  });

  it("桌面端 running 返回 step、waiting 返回 ask，同机器会话合并为一次中继与 sessionList 批量查询", async () => {
    const relayTargets: string[] = [];
    const listBatches: string[][] = [];
    const relayRequest = vi.fn(
      async (
        method: unknown,
        params: { conversationIds?: string[]; conversationId?: string },
      ) => {
        if (method === rpcMethods.sessionList) {
          listBatches.push(params.conversationIds ?? []);
          return create(rpcMethods.sessionList.response, {
            sessions: [
              {
                conversationId: "conv-desk-run",
                peerFingerprint: "fp-mac",
                lifecycleState: "running",
                waitingForInput: false,
                latestSeq: 0n,
                lastMessageAt: 1700000011000n,
              },
              {
                conversationId: "conv-desk-wait",
                peerFingerprint: "fp-mac",
                lifecycleState: "running",
                waitingForInput: true,
                latestSeq: 0n,
                lastMessageAt: 1700000022000n,
              },
            ],
          });
        }
        if (method === rpcMethods.sessionAttach) {
          return create(rpcMethods.sessionAttach.response, {
            conversationId: params.conversationId ?? "",
            lifecycleState: "running",
            latestSeq: 2n,
          });
        }
        if (method === rpcMethods.sessionPull) {
          return create(rpcMethods.sessionPull.response, {
            cursor: 2n,
            hasMore: false,
            notifications: [
              {
                seq: 1n,
                createtime: 1700000010000n,
                payload: {
                  payload: {
                    case: "runtimeEvent",
                    value: {
                      conversationId: "conv-desk-run",
                      event: {
                        case: "userMessage",
                        value: { text: "请修改" },
                      },
                    },
                  },
                },
              },
              {
                seq: 2n,
                createtime: 1700000011000n,
                payload: {
                  payload: {
                    case: "runtimeEvent",
                    value: {
                      conversationId: "conv-desk-run",
                      event: {
                        case: "toolCall",
                        value: {
                          id: "tc-1",
                          name: "Bash",
                          input: utf8Json({ command: "sleep 25" }),
                        },
                      },
                    },
                  },
                },
              },
            ],
          });
        }
        if (method === rpcMethods.sessionPendingWaiters) {
          return create(rpcMethods.sessionPendingWaiters.response, {
            askUserQuestions: [
              {
                requestId: "ask-desk-1",
                questions: [
                  {
                    id: "q1",
                    header: "File name",
                    question: "创建 a.txt 还是 b.txt？",
                  },
                ],
              },
            ],
            toolPermissions: [],
          });
        }
        throw new Error(`unexpected rpc method`);
      },
    );
    const attachMock = vi.fn(async (conversationId: string) => ({
      conversationId,
      backendType: "claudecode",
      lifecycleState: "running",
      latestSeq: 2,
    }));
    withRelayClientMock.mockImplementation(async (target: string, fn) => {
      relayTargets.push(target);
      return fn({ request: relayRequest, attach: attachMock });
    });

    apiMock.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return {
          devices: [makeDevice({ fingerprint: "fp-mac", online: true })],
        };
      }
      if (path === "/v1/agent-sessions/lookup") {
        return { items: [] };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const deviceByConv = new Map([
      ["conv-desk-run", "fp-mac"],
      ["conv-desk-wait", "fp-mac"],
    ]);
    const live = await fetchLiveSessionsMap(
      ["conv-desk-run", "conv-desk-wait"],
      deviceByConv,
    );

    expect(relayTargets).toEqual([machineTarget("fp-mac")]);
    expect(listBatches).toEqual([["conv-desk-run", "conv-desk-wait"]]);
    expect(live["conv-desk-run"]).toMatchObject({
      state: "running",
      since: 1700000011000,
      step: "Bash: sleep 25",
      sessionId: "conv-desk-run",
    });
    expect(live["conv-desk-wait"]).toMatchObject({
      state: "waiting",
      since: 1700000022000,
      ask: "创建 a.txt 还是 b.txt？",
      sessionId: "conv-desk-wait",
    });
    expect(attachMock).toHaveBeenCalledTimes(1);
    expect(attachMock).toHaveBeenCalledWith("conv-desk-run", "fp-mac");
  });

  it("连续两次查同一条桌面端 running 会话复用幂等 client.attach，只发一次 sessionAttach、每次 sessionPull", async () => {
    let rawAttachCalls = 0;
    let pullCalls = 0;
    const attachedCache = new Map<
      string,
      {
        conversationId: string;
        backendType: string;
        lifecycleState: string;
        latestSeq: number;
      }
    >();
    const relayRequest = vi.fn(async (method: unknown) => {
      if (method === rpcMethods.sessionList) {
        return create(rpcMethods.sessionList.response, {
          sessions: [
            {
              conversationId: "conv-desk-run",
              peerFingerprint: "fp-mac",
              lifecycleState: "running",
              waitingForInput: false,
              latestSeq: 0n,
              lastMessageAt: 1700000011000n,
            },
          ],
        });
      }
      if (method === rpcMethods.sessionAttach) {
        rawAttachCalls += 1;
        return create(rpcMethods.sessionAttach.response, {
          conversationId: "conv-desk-run",
          lifecycleState: "running",
          latestSeq: 2n,
        });
      }
      if (method === rpcMethods.sessionPull) {
        pullCalls += 1;
        const cmd = pullCalls === 1 ? "sleep 25" : "git status";
        return create(rpcMethods.sessionPull.response, {
          cursor: BigInt(pullCalls + 1),
          hasMore: false,
          notifications: [
            {
              seq: BigInt(pullCalls + 1),
              createtime: 1700000011000n,
              payload: {
                payload: {
                  case: "runtimeEvent",
                  value: {
                    conversationId: "conv-desk-run",
                    event: {
                      case: "toolCall",
                      value: {
                        id: `tc-${pullCalls}`,
                        name: "Bash",
                        input: utf8Json({ command: cmd }),
                      },
                    },
                  },
                },
              },
            },
          ],
        });
      }
      throw new Error(`unexpected rpc method`);
    });
    const pooledClient = {
      request: relayRequest,
      attach: vi.fn(
        async (conversationId: string, peerFingerprint?: string) => {
          const key = `${peerFingerprint ?? ""}:${conversationId}`;
          const cached = attachedCache.get(key);
          if (cached) return cached;
          rawAttachCalls += 1;
          const res = {
            conversationId,
            backendType: "claudecode",
            lifecycleState: "running",
            latestSeq: 2,
          };
          attachedCache.set(key, res);
          return res;
        },
      ),
    };
    withRelayClientMock.mockImplementation(async (_target: string, fn) =>
      fn(pooledClient),
    );
    apiMock.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return {
          devices: [makeDevice({ fingerprint: "fp-mac", online: true })],
        };
      }
      if (path === "/v1/agent-sessions/lookup") return { items: [] };
      throw new Error(`unexpected api: ${path}`);
    });

    const deviceByConv = new Map([["conv-desk-run", "fp-mac"]]);
    const first = await fetchLiveSessionsMap(["conv-desk-run"], deviceByConv);
    const second = await fetchLiveSessionsMap(["conv-desk-run"], deviceByConv);

    expect(first["conv-desk-run"].step).toBe("Bash: sleep 25");
    expect(second["conv-desk-run"].step).toBe("Bash: git status");
    expect(pooledClient.attach).toHaveBeenCalledTimes(2);
    expect(rawAttachCalls).toBe(1);
    expect(pullCalls).toBe(2);
  });

  it("设备离线时返回 unknown 且不发起中继请求", async () => {
    apiMock.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return {
          devices: [makeDevice({ fingerprint: "fp-off", online: false })],
        };
      }
      if (path === "/v1/agent-sessions/lookup") return { items: [] };
      throw new Error(`unexpected api: ${path}`);
    });

    const live = await fetchLiveSessionsMap(
      ["conv-desk-off"],
      new Map([["conv-desk-off", "fp-off"]]),
    );
    expect(live["conv-desk-off"].state).toBe("unknown");
    expect(withRelayClientMock).not.toHaveBeenCalled();
  });

  it("中继失败时降级为 unknown 且不抛出异常", async () => {
    withRelayClientMock.mockRejectedValue(new Error("relay down"));
    apiMock.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return {
          devices: [makeDevice({ fingerprint: "fp-mac", online: true })],
        };
      }
      if (path === "/v1/agent-sessions/lookup") return { items: [] };
      throw new Error(`unexpected api: ${path}`);
    });

    const live = await fetchLiveSessionsMap(
      ["conv-desk-fail"],
      new Map([["conv-desk-fail", "fp-mac"]]),
    );
    expect(live["conv-desk-fail"].state).toBe("unknown");
    expect(withRelayClientMock).toHaveBeenCalledTimes(1);
  });

  it("镜像已回答的会话不走中继 sessionList 查询", async () => {
    apiMock.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return {
          devices: [makeDevice({ fingerprint: "fp-mac", online: true })],
        };
      }
      if (path === "/v1/agent-sessions/lookup") {
        return {
          items: [
            makeMirrorRow({
              conversation_id: "conv-mirrored",
              device_fingerprint: "fp-mac",
              lifecycle_state: "idle",
              waiting_for_input: false,
            }),
          ],
        };
      }
      throw new Error(`unexpected api: ${path}`);
    });

    const live = await fetchLiveSessionsMap(
      ["conv-mirrored"],
      new Map([["conv-mirrored", "fp-mac"]]),
    );
    expect(live["conv-mirrored"].state).toBe("idle");
    expect(withRelayClientMock).not.toHaveBeenCalled();
  });
});

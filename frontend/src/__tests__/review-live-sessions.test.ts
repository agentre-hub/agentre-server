/**
 * 网页端审阅实时会话查表（fetchLiveSessionsMap）的 step / ask 补充、文案格式化与降级行为。
 */
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  EventDone,
  EventToolUseStart,
  NotifyEvent,
  NotifyRunResultDone,
  rpcMethods,
  type EventFrame,
  type RunResultDoneFrame,
} from "@agentre-hub/agentre-wire";

import { ApiError } from "@/lib/api";
import type { RelayListener } from "@/lib/relayClientPool";
import { machineTarget } from "@/lib/relayTarget";
import {
  boundOneLine,
  fetchLiveSessionsMap,
  formatToolActivityText,
  resetLiveSessionsCache,
  retainRelayStepSubscriptions,
  retainSessionViewCursor,
  subscribeReviewLiveWaitingChanges,
} from "@/lib/reviews";
import { makeDevice, makeMirrorRow } from "./review-fixtures";

const apiMock = vi.fn();
vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: (...args: unknown[]) => apiMock(...args) };
});

const withRelayClientMock = vi.fn();
const acquireRelayClientMock = vi.fn();
vi.mock("@/lib/relayClientPool", () => ({
  withRelayClient: (...args: unknown[]) => withRelayClientMock(...args),
  acquireRelayClient: (...args: unknown[]) => acquireRelayClientMock(...args),
  relayClientPool: { subscribeSignals: () => () => {} },
}));

function utf8Json(obj: Record<string, unknown>): Uint8Array {
  return new TextEncoder().encode(JSON.stringify(obj));
}

/** 一页 sessionPull 帧里单条持久帧的 init 形状。 */
type PullNotificationInit = NonNullable<
  MessageInitShape<typeof rpcMethods.sessionPull.response>["notifications"]
>[number];

/** 与 reviews.ts 的 RELAY_STEP_TAIL_LIMIT 同值：首次轮询只回溯尾部这么多帧。 */
const STEP_TAIL_LIMIT = 200;

function toolCallNotification(
  seq: number,
  conversationId: string,
  name: string,
  input: Record<string, unknown>,
): PullNotificationInit {
  return {
    seq: BigInt(seq),
    createtime: BigInt(1700000000000 + seq),
    payload: {
      payload: {
        case: "runtimeEvent",
        value: {
          conversationId,
          event: {
            case: "toolCall",
            value: { id: `tc-${seq}`, name, input: utf8Json(input) },
          },
        },
      },
    },
  };
}

function textNotification(
  seq: number,
  conversationId: string,
): PullNotificationInit {
  return {
    seq: BigInt(seq),
    createtime: BigInt(1700000000000 + seq),
    payload: {
      payload: {
        case: "runtimeEvent",
        value: {
          conversationId,
          event: { case: "textDelta", value: { text: `帧 ${seq}` } },
        },
      },
    },
  };
}

function runResultDoneNotification(
  seq: number,
  conversationId: string,
): PullNotificationInit {
  return {
    seq: BigInt(seq),
    createtime: BigInt(1700000000000 + seq),
    payload: { payload: { case: "runResultDone", value: { conversationId } } },
  };
}

/**
 * 假转录：按 cursor（开区间，seq 大于 cursor）切片，模拟桌面端 sessionPull 的游标语义。
 * 这样「每次都用同一个旧游标拉」会真的拿回同一段旧窗口，而不是凭空冒出新的帧。
 */
function pullFromTranscript(frames: readonly PullNotificationInit[]) {
  return async (params: { cursor?: bigint; limit?: number }) => {
    const cursor = Number(params.cursor ?? 0n);
    const limit = params.limit ?? STEP_TAIL_LIMIT;
    const remaining = frames.filter((f) => Number(f.seq) > cursor);
    const page = remaining.slice(0, limit);
    const last = page.length > 0 ? Number(page[page.length - 1].seq) : cursor;
    return create(rpcMethods.sessionPull.response, {
      cursor: BigInt(last),
      hasMore: remaining.length > page.length,
      notifications: page,
    });
  };
}

/** 造一段「满页」的旧窗口：工具调用之后一直只有正文，轮询重读这一段就会一直停在旧步骤。 */
function denseWindow(
  conversationId: string,
  fromSeq: number,
  toolSeq: number,
  command: string,
): PullNotificationInit[] {
  const out: PullNotificationInit[] = [];
  for (let seq = fromSeq; seq < fromSeq + STEP_TAIL_LIMIT; seq += 1) {
    out.push(
      seq === toolSeq
        ? toolCallNotification(seq, conversationId, "Bash", { command })
        : textNotification(seq, conversationId),
    );
  }
  return out;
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
    acquireRelayClientMock.mockReset();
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

  /**
   * 单条桌面端未镜像 running 会话的中继桩：sessionList 的 latestSeq 恒为 0，attach 交出接管时的
   * 最新 seq（客户端幂等缓存，之后不再增长），sessionPull 交给 pull。
   */
  function wireDeskRunning(
    conversationId: string,
    attachedLatestSeq: number,
    pull: (params: { cursor?: bigint; limit?: number }) => Promise<unknown>,
    pullCalls: Array<{ cursor: number; limit: number }>,
  ): Map<string, string> {
    withRelayClientMock.mockImplementation(async (_target: string, fn) =>
      fn({
        request: async (
          method: unknown,
          params: { cursor?: bigint; limit?: number },
        ) => {
          if (method === rpcMethods.sessionList) {
            return create(rpcMethods.sessionList.response, {
              sessions: [
                {
                  conversationId,
                  peerFingerprint: "fp-mac",
                  lifecycleState: "running",
                  waitingForInput: false,
                  latestSeq: 0n,
                  lastMessageAt: 1700000011000n,
                },
              ],
            });
          }
          if (method === rpcMethods.sessionPull) {
            pullCalls.push({
              cursor: Number(params.cursor ?? 0n),
              limit: params.limit ?? 0,
            });
            return pull(params);
          }
          throw new Error("unexpected rpc method");
        },
        attach: async (conv: string) => ({
          conversationId: conv,
          backendType: "claudecode",
          lifecycleState: "running",
          latestSeq: attachedLatestSeq,
        }),
      }),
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
    return new Map([[conversationId, "fp-mac"]]);
  }

  it("首次只回溯尾部一页，会话又跑过很多帧后接着已拉到的游标往前拉，报告最新的工具步骤", async () => {
    const conv = "conv-desk-tail";
    const frames = denseWindow(conv, 301, 310, "sleep 25");
    const pullCalls: Array<{ cursor: number; limit: number }> = [];
    const deviceByConv = wireDeskRunning(
      conv,
      500,
      pullFromTranscript(frames),
      pullCalls,
    );

    const first = await fetchLiveSessionsMap([conv], deviceByConv);
    expect(first[conv].step).toBe("Bash: sleep 25");
    expect(pullCalls).toEqual([
      { cursor: 500 - STEP_TAIL_LIMIT, limit: STEP_TAIL_LIMIT },
    ]);

    // 会话接着跑了 50 帧，其中一帧是新的工具调用；attach 的 latestSeq 仍停在首次接管时的值。
    for (let seq = 501; seq <= 540; seq += 1) {
      frames.push(
        seq === 540
          ? toolCallNotification(seq, conv, "Bash", { command: "git status" })
          : textNotification(seq, conv),
      );
    }
    const second = await fetchLiveSessionsMap([conv], deviceByConv);
    expect(second[conv].step).toBe("Bash: git status");
    expect(pullCalls).toEqual([
      { cursor: 500 - STEP_TAIL_LIMIT, limit: STEP_TAIL_LIMIT },
      { cursor: 500, limit: STEP_TAIL_LIMIT },
    ]);
  });

  it("hasMore 时接着往后补拉，一次轮询最多五页，取到最新的工具步骤", async () => {
    const conv = "conv-desk-pages";
    const frames: PullNotificationInit[] = [];
    for (let page = 1; page <= 10; page += 1) {
      for (let i = 0; i < STEP_TAIL_LIMIT; i += 1) {
        const seq = (page - 1) * STEP_TAIL_LIMIT + 1 + i;
        frames.push(
          i === 0
            ? toolCallNotification(seq, conv, "Bash", {
                command: `page-${page}`,
              })
            : textNotification(seq, conv),
        );
      }
    }
    const pullCalls: Array<{ cursor: number; limit: number }> = [];
    const deviceByConv = wireDeskRunning(
      conv,
      0,
      pullFromTranscript(frames),
      pullCalls,
    );

    const live = await fetchLiveSessionsMap([conv], deviceByConv);
    expect(live[conv].step).toBe("Bash: page-5");
    expect(pullCalls).toEqual([
      { cursor: 0, limit: STEP_TAIL_LIMIT },
      { cursor: 200, limit: STEP_TAIL_LIMIT },
      { cursor: 400, limit: STEP_TAIL_LIMIT },
      { cursor: 600, limit: STEP_TAIL_LIMIT },
      { cursor: 800, limit: STEP_TAIL_LIMIT },
    ]);
  });

  it("新帧里出现轮次边界时清掉上一轮的步骤", async () => {
    const conv = "conv-desk-boundary";
    const frames = denseWindow(conv, 301, 310, "sleep 25");
    const pullCalls: Array<{ cursor: number; limit: number }> = [];
    const deviceByConv = wireDeskRunning(
      conv,
      500,
      pullFromTranscript(frames),
      pullCalls,
    );

    const first = await fetchLiveSessionsMap([conv], deviceByConv);
    expect(first[conv].step).toBe("Bash: sleep 25");

    // 这一轮结束了，新的一轮还没有工具调用。
    frames.push(runResultDoneNotification(501, conv));
    for (let seq = 502; seq <= 520; seq += 1) {
      frames.push(textNotification(seq, conv));
    }
    const second = await fetchLiveSessionsMap([conv], deviceByConv);
    expect(second[conv].state).toBe("running");
    expect(second[conv].step).toBeUndefined();
  });

  it("会话先转 idle 后再开新一轮且新轮未发工具调用（或跳过大量帧越过边界），不残留上一轮步骤", async () => {
    const conv = "conv-desk-idle-then-turn2";
    const frames = denseWindow(conv, 1, 5, "old-turn-cmd");
    let lifecycle = "running";
    let latestSeq = 200;

    apiMock.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return {
          devices: [makeDevice({ fingerprint: "fp-mac", online: true })],
        };
      }
      if (path === "/v1/agent-sessions/lookup") return { items: [] };
      throw new Error(`unexpected api: ${path}`);
    });
    withRelayClientMock.mockImplementation(
      async (
        _target: unknown,
        fn: (client: {
          request: (method: unknown, params: unknown) => Promise<unknown>;
          attach: () => Promise<{ latestSeq: number }>;
        }) => Promise<unknown>,
      ) =>
        fn({
          attach: async () => ({ latestSeq }),
          request: async (method: unknown, params: unknown) => {
            if (method === rpcMethods.sessionList) {
              return create(rpcMethods.sessionList.response, {
                sessions: [
                  {
                    conversationId: conv,
                    peerFingerprint: "fp-mac",
                    lifecycleState: lifecycle,
                    waitingForInput: false,
                    latestSeq: BigInt(latestSeq),
                    lastMessageAt: BigInt(1_700_000_000_000),
                  },
                ],
              });
            }
            if (method === rpcMethods.sessionPull) {
              return pullFromTranscript(frames)(
                params as { cursor?: bigint; limit?: number },
              );
            }
            throw new Error(`unexpected method: ${String(method)}`);
          },
        }),
    );

    const deviceByConv = new Map([[conv, "fp-mac"]]);
    const first = await fetchLiveSessionsMap([conv], deviceByConv);
    expect(first[conv].step).toBe("Bash: old-turn-cmd");

    // 上一轮结束转 idle：下次轮询不再拉帧。
    lifecycle = "idle";
    frames.push(runResultDoneNotification(201, conv));
    latestSeq = 201;
    const idleRes = await fetchLiveSessionsMap([conv], deviceByConv);
    expect(idleRes[conv].state).toBe("idle");

    // 新一轮开始后短时间内吐出超过一页正文帧（没有工具调用），拉取窗口跳过了 seq 201 的边界。
    lifecycle = "running";
    for (let seq = 202; seq <= 520; seq += 1) {
      frames.push(textNotification(seq, conv));
    }
    latestSeq = 520;
    const turn2 = await fetchLiveSessionsMap([conv], deviceByConv);
    expect(turn2[conv].state).toBe("running");
    expect(turn2[conv].step).toBeUndefined();
  });

  it("新的一页里没有工具调用时，保留同一轮的步骤", async () => {
    const conv = "conv-desk-keep";
    const frames = denseWindow(conv, 301, 310, "sleep 25");
    const pullCalls: Array<{ cursor: number; limit: number }> = [];
    const deviceByConv = wireDeskRunning(
      conv,
      500,
      pullFromTranscript(frames),
      pullCalls,
    );

    const first = await fetchLiveSessionsMap([conv], deviceByConv);
    expect(first[conv].step).toBe("Bash: sleep 25");

    // 同一个轮次里继续吐正文，没有新的工具调用。
    for (let seq = 501; seq <= 520; seq += 1) {
      frames.push(textNotification(seq, conv));
    }
    const second = await fetchLiveSessionsMap([conv], deviceByConv);
    expect(second[conv].step).toBe("Bash: sleep 25");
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

  it("桌面端 sessionPull 按 attach 高水位封顶时，回答提问后同轮新工具调用通过实时推送更新步骤，并在 idle 时释放监听租约", async () => {
    const conv = "conv-desk-same-turn";
    let deskState: "running" | "waiting" | "idle" = "running";
    const history: PullNotificationInit[] = [
      {
        seq: 1n,
        createtime: 1700000000001n,
        payload: {
          payload: {
            case: "runtimeEvent",
            value: {
              conversationId: conv,
              event: { case: "userMessage", value: { text: "开始修改" } },
            },
          },
        },
      },
      toolCallNotification(2, conv, "Bash", {
        description: "Wait 18 seconds",
        command: "sleep 18",
      }),
    ];

    // 真实桌面端 peerstream 语义：
    // 1. attach 冻结高水位 H，之后 sessionPull 只交回 seq <= H 的帧；
    // 2. pull 追平 H 后，> H 的帧只经通道实时推送（NotifyEvent / NotifyRunResultDone）；
    // 3. RelayClient.applyDedup 按客户端游标连续去重：seq > clientCursor + 1 当跳号丢掉。
    let attachedHighWater: number | null = null;
    let peerPullCursor = 0;
    let clientCursor = 0;
    const activeListeners = new Set<RelayListener>();
    const releaseSpies: Array<ReturnType<typeof vi.fn>> = [];

    const client = {
      request: async (
        method: unknown,
        params: { cursor?: bigint; limit?: number },
      ) => {
        if (method === rpcMethods.sessionList) {
          return create(rpcMethods.sessionList.response, {
            sessions: [
              {
                conversationId: conv,
                peerFingerprint: "fp-mac",
                lifecycleState: deskState === "idle" ? "idle" : "running",
                waitingForInput: deskState === "waiting",
                latestSeq: 0n,
                lastMessageAt: 1700000011000n,
              },
            ],
          });
        }
        if (method === rpcMethods.sessionPull) {
          const cursor = Number(params.cursor ?? 0n);
          const limit = params.limit ?? STEP_TAIL_LIMIT;
          const cap = attachedHighWater ?? 0;
          const remaining = history.filter(
            (f) => Number(f.seq) > cursor && Number(f.seq) <= cap,
          );
          const page = remaining.slice(0, limit);
          const last =
            page.length > 0 ? Number(page[page.length - 1].seq) : cursor;
          if (last > peerPullCursor) peerPullCursor = last;
          return create(rpcMethods.sessionPull.response, {
            cursor: BigInt(last),
            hasMore: remaining.length > page.length,
            notifications: page,
          });
        }
        if (method === rpcMethods.sessionPendingWaiters) {
          return create(rpcMethods.sessionPendingWaiters.response, {
            askUserQuestions: [
              {
                requestId: "ask-r4",
                questions: [
                  { id: "q1", header: "水果", question: "Pick R4 fruit" },
                ],
              },
            ],
            toolPermissions: [],
          });
        }
        throw new Error("unexpected rpc method");
      },
      attach: async (conversationId: string) => {
        if (attachedHighWater === null) {
          attachedHighWater = history.reduce(
            (max, f) => Math.max(max, Number(f.seq)),
            0,
          );
        }
        return {
          conversationId,
          backendType: "claudecode",
          lifecycleState: "running",
          latestSeq: attachedHighWater,
        };
      },
      getCursor: () => clientCursor,
      setCursor: (_conversationId: string, seq: number) => {
        clientCursor = seq;
      },
    };

    const pushLiveEvent = (seq: number, event: Record<string, unknown>) => {
      // 模拟桌面端 peerFlushLoop：仅在 pull 追上高水位后推送 > H 的帧
      if (attachedHighWater === null || peerPullCursor < attachedHighWater) {
        return;
      }
      // 模拟 RelayClient.applyDedup：连续才交付，跳号则丢弃（且高水位封顶补不回）
      if (seq <= clientCursor || seq > clientCursor + 1) return;
      clientCursor = seq;
      const frame: EventFrame = { conversationId: conv, seq, event };
      for (const listener of [...activeListeners]) {
        listener.onEvent?.(frame);
      }
    };

    const pushLiveRunResultDone = (seq: number) => {
      if (attachedHighWater === null || peerPullCursor < attachedHighWater) {
        return;
      }
      if (seq <= clientCursor || seq > clientCursor + 1) return;
      clientCursor = seq;
      const frame = {
        conversationId: conv,
        seq,
      } as RunResultDoneFrame;
      for (const listener of [...activeListeners]) {
        listener.onRunResultDone?.(frame);
      }
    };

    withRelayClientMock.mockImplementation(async (_target: string, fn) =>
      fn(client),
    );
    acquireRelayClientMock.mockImplementation(
      async (_target: string, listener?: RelayListener) => {
        if (listener) activeListeners.add(listener);
        const release = vi.fn(() => {
          if (listener) activeListeners.delete(listener);
        });
        releaseSpies.push(release);
        return {
          client,
          ticket: { peerFingerprint: "fp-web" },
          release,
        };
      },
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

    const deviceByConv = new Map([[conv, "fp-mac"]]);
    const releaseSub = retainRelayStepSubscriptions([conv]);
    try {
      // 1. 首次查态：拉到高水位 2，看到第一个工具调用
      const step1 = await fetchLiveSessionsMap([conv], deviceByConv);
      expect(step1[conv]).toMatchObject({
        state: "running",
        step: "Bash: Wait 18 seconds",
      });

      // 2. 桌面端发提问进入 waiting（seq=3 > highWater=2，仅实时推送）
      deskState = "waiting";
      pushLiveEvent(3, {
        kind: "ask_user_question",
        question: "Pick R4 fruit",
      });
      const waiting = await fetchLiveSessionsMap([conv], deviceByConv);
      expect(waiting[conv]).toMatchObject({
        state: "waiting",
        ask: "Pick R4 fruit",
      });

      // 3. 回答提问后同轮继续跑新的工具调用（seq=4 tool_result, seq=5 Bash 新步骤）
      deskState = "running";
      pushLiveEvent(4, { kind: "tool_result", toolCallId: "ask-r4" });
      pushLiveEvent(5, {
        kind: EventToolUseStart,
        id: "tc-step2",
        name: "Bash",
        input: {
          description: "Print marker and sleep",
          command: "echo r4-step2 && sleep 12",
        },
      });
      const step2 = await fetchLiveSessionsMap([conv], deviceByConv);
      expect(step2[conv]).toMatchObject({
        state: "running",
        step: "Bash: Print marker and sleep",
      });

      // 4. 本轮结束转回 idle：清掉步骤并释放通道监听租约
      pushLiveEvent(6, { kind: EventDone });
      pushLiveRunResultDone(7);
      deskState = "idle";
      const settled = await fetchLiveSessionsMap([conv], deviceByConv);
      expect(settled[conv].state).toBe("idle");
      expect(settled[conv].step).toBeUndefined();
      expect(releaseSpies.length).toBeGreaterThan(0);
      expect(releaseSpies.every((r) => r.mock.calls.length === 1)).toBe(true);
      expect(activeListeners.size).toBe(0);
    } finally {
      releaseSub();
    }
  });

  it("在 waiting 态打开页面后回答提问，首次 attach 落在新步骤之前也能通过实时推送更新同轮步骤", async () => {
    const conv = "conv-desk-open-at-waiting";
    let deskState: "running" | "waiting" | "idle" = "waiting";
    const history: PullNotificationInit[] = [
      toolCallNotification(2, conv, "Bash", {
        description: "Wait 18 seconds",
        command: "sleep 18",
      }),
      textNotification(3, conv),
    ];

    let attachedHighWater: number | null = null;
    let peerPullCursor = 0;
    let clientCursor = 0;
    const activeListeners = new Set<RelayListener>();

    const client = {
      request: async (
        method: unknown,
        params: { cursor?: bigint; limit?: number },
      ) => {
        if (method === rpcMethods.sessionList) {
          return create(rpcMethods.sessionList.response, {
            sessions: [
              {
                conversationId: conv,
                peerFingerprint: "fp-mac",
                lifecycleState: deskState === "idle" ? "idle" : "running",
                waitingForInput: deskState === "waiting",
                latestSeq: 0n,
                lastMessageAt: 1700000011000n,
              },
            ],
          });
        }
        if (method === rpcMethods.sessionPull) {
          const cursor = Number(params.cursor ?? 0n);
          const cap = attachedHighWater ?? 0;
          const remaining = history.filter(
            (f) => Number(f.seq) > cursor && Number(f.seq) <= cap,
          );
          const last =
            remaining.length > 0
              ? Number(remaining[remaining.length - 1].seq)
              : cursor;
          if (last > peerPullCursor) peerPullCursor = last;
          return create(rpcMethods.sessionPull.response, {
            cursor: BigInt(last),
            hasMore: false,
            notifications: remaining,
          });
        }
        if (method === rpcMethods.sessionPendingWaiters) {
          return create(rpcMethods.sessionPendingWaiters.response, {
            askUserQuestions: [
              {
                requestId: "ask-r4",
                questions: [
                  { id: "q1", header: "水果", question: "Pick R4 fruit" },
                ],
              },
            ],
            toolPermissions: [],
          });
        }
        throw new Error("unexpected rpc method");
      },
      attach: async (conversationId: string) => {
        if (attachedHighWater === null) {
          attachedHighWater = 3;
        }
        return {
          conversationId,
          backendType: "claudecode",
          lifecycleState: "running",
          latestSeq: attachedHighWater,
        };
      },
      getCursor: () => clientCursor,
      setCursor: (_conversationId: string, seq: number) => {
        clientCursor = seq;
      },
    };

    withRelayClientMock.mockImplementation(async (_target: string, fn) =>
      fn(client),
    );
    acquireRelayClientMock.mockImplementation(
      async (_target: string, listener?: RelayListener) => {
        if (listener) activeListeners.add(listener);
        return {
          client,
          ticket: { peerFingerprint: "fp-web" },
          release: () => {
            if (listener) activeListeners.delete(listener);
          },
        };
      },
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

    const deviceByConv = new Map([[conv, "fp-mac"]]);
    const releaseSub = retainRelayStepSubscriptions([conv]);
    try {
      // 1. 首次查态在 waiting（尚未 attach）
      const initial = await fetchLiveSessionsMap([conv], deviceByConv);
      expect(initial[conv]).toMatchObject({
        state: "waiting",
        ask: "Pick R4 fruit",
      });

      // 2. 回答后刚切回 running，新步骤尚未产出；此时首次 attach 冻结高水位 3，看到旧步骤
      deskState = "running";
      const rightAfterAnswer = await fetchLiveSessionsMap([conv], deviceByConv);
      expect(rightAfterAnswer[conv]).toMatchObject({
        state: "running",
        step: "Bash: Wait 18 seconds",
      });

      // 3. 1 秒后同轮产出新工具调用（seq=4 > highWater=3），仅经实时推送到达
      if (
        attachedHighWater !== null &&
        peerPullCursor >= attachedHighWater &&
        clientCursor === 3
      ) {
        clientCursor = 4;
        const frame: EventFrame = {
          conversationId: conv,
          seq: 4,
          event: {
            kind: EventToolUseStart,
            id: "tc-step2",
            name: "Bash",
            input: {
              description: "Print marker and sleep",
              command: "echo r4-step2 && sleep 12",
            },
          },
        };
        for (const listener of [...activeListeners]) {
          listener.onEvent?.(frame);
        }
      }

      const afterStep2 = await fetchLiveSessionsMap([conv], deviceByConv);
      expect(afterStep2[conv]).toMatchObject({
        state: "running",
        step: "Bash: Print marker and sleep",
      });
    } finally {
      releaseSub();
    }
  });

  it("会话详情页正在接管或补齐同一共享 RelayClient 时，不越权推进共享游标；释放后再正常推进", async () => {
    const conv = "conv-shared-cursor-guard";
    const history: PullNotificationInit[] = [
      toolCallNotification(1, conv, "Read", { file_path: "a.go" }),
      toolCallNotification(2, conv, "Edit", { file_path: "a.go" }),
    ];

    let catchingUp = true;
    const setCursorSpy = vi.fn();
    let clientCursor = 0;
    const client = {
      request: async (
        method: unknown,
        params: { cursor?: bigint; limit?: number },
      ) => {
        if (method === rpcMethods.sessionList) {
          return create(rpcMethods.sessionList.response, {
            sessions: [
              {
                conversationId: conv,
                peerFingerprint: "fp-mac",
                lifecycleState: "running",
                waitingForInput: false,
                latestSeq: 0n,
                lastMessageAt: 1700000011000n,
              },
            ],
          });
        }
        if (method === rpcMethods.sessionPull) {
          const cursor = Number(params.cursor ?? 0n);
          const page = history.filter((f) => Number(f.seq) > cursor);
          const last =
            page.length > 0 ? Number(page[page.length - 1].seq) : cursor;
          return create(rpcMethods.sessionPull.response, {
            cursor: BigInt(last),
            hasMore: false,
            notifications: page,
          });
        }
        throw new Error("unexpected rpc method");
      },
      attach: async (conversationId: string) => ({
        conversationId,
        backendType: "claudecode",
        lifecycleState: "running",
        latestSeq: 2,
      }),
      getCursor: () => clientCursor,
      setCursor: (_conversationId: string, seq: number) => {
        setCursorSpy(seq);
        clientCursor = seq;
      },
      isCatchingUp: () => catchingUp,
    };

    withRelayClientMock.mockImplementation(async (_target: string, fn) =>
      fn(client),
    );
    acquireRelayClientMock.mockImplementation(async () => ({
      client,
      ticket: { peerFingerprint: "fp-web" },
      release: vi.fn(),
    }));
    apiMock.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return {
          devices: [makeDevice({ fingerprint: "fp-mac", online: true })],
        };
      }
      if (path === "/v1/agent-sessions/lookup") return { items: [] };
      throw new Error(`unexpected api: ${path}`);
    });

    const deviceByConv = new Map([[conv, "fp-mac"]]);

    // 1. 共享 RelayClient 正处于 catchUp 中：不推进 clientCursor，也不旁路 pull 打断补齐
    const whileCatching = await fetchLiveSessionsMap([conv], deviceByConv);
    expect(whileCatching[conv].state).toBe("running");
    expect(setCursorSpy).not.toHaveBeenCalled();

    // 2. 会话详情页挂载期间（已追平高水位后）：允许补拉步骤，但仍不越权改写共享游标
    catchingUp = false;
    clientCursor = 2;
    const releaseView = retainSessionViewCursor(conv);
    try {
      const whileViewMounted = await fetchLiveSessionsMap([conv], deviceByConv);
      expect(whileViewMounted[conv].step).toBe("Edit: a.go");
      expect(setCursorSpy).not.toHaveBeenCalled();
    } finally {
      releaseView();
    }

    // 3. 会话详情页卸载且不在 catchUp：允许推进到前沿以接收 > highWater 的实时帧
    clientCursor = 0;
    await fetchLiveSessionsMap([conv], deviceByConv);
    expect(setCursorSpy).toHaveBeenCalledWith(2);
  });

  it("桌面端 sessionPull 追平高水位并先于 RPC 应答推送 seq=H+1 时，实时帧不被当跳号丢弃", async () => {
    const conv = "conv-pull-race-live";
    const history: PullNotificationInit[] = [
      toolCallNotification(1, conv, "Read", { file_path: "a.go" }),
      toolCallNotification(2, conv, "Bash", { command: "sleep 5" }),
    ];

    let clientCursor = 0;
    const activeListeners = new Set<RelayListener>();
    const client = {
      request: async (
        method: unknown,
        params: { cursor?: bigint; limit?: number },
      ) => {
        if (method === rpcMethods.sessionList) {
          return create(rpcMethods.sessionList.response, {
            sessions: [
              {
                conversationId: conv,
                peerFingerprint: "fp-mac",
                lifecycleState: "running",
                waitingForInput: false,
                latestSeq: 0n,
                lastMessageAt: 1700000011000n,
              },
            ],
          });
        }
        if (method === rpcMethods.sessionPull) {
          const cursor = Number(params.cursor ?? 0n);
          const page = history.filter((f) => Number(f.seq) > cursor);
          const last =
            page.length > 0 ? Number(page[page.length - 1].seq) : cursor;
          // 模拟桌面端 PullPeerSession：先唤醒 flush worker 推送 seq=3，再交回 pull 应答
          if (last >= 2 && clientCursor === 2) {
            clientCursor = 3;
            const liveFrame: EventFrame = {
              conversationId: conv,
              seq: 3,
              event: {
                kind: EventToolUseStart,
                id: "tc-3",
                name: "Bash",
                input: { command: "go test ./pkg/wire" },
              },
            };
            for (const listener of [...activeListeners]) {
              listener.onEvent?.(liveFrame);
            }
          }
          return create(rpcMethods.sessionPull.response, {
            cursor: BigInt(last),
            hasMore: false,
            notifications: page,
          });
        }
        throw new Error("unexpected rpc method");
      },
      attach: async (conversationId: string) => ({
        conversationId,
        backendType: "claudecode",
        lifecycleState: "running",
        latestSeq: 2,
      }),
      getCursor: () => clientCursor,
      setCursor: (_conversationId: string, seq: number) => {
        clientCursor = seq;
      },
      isCatchingUp: () => false,
    };

    withRelayClientMock.mockImplementation(async (_target: string, fn) =>
      fn(client),
    );
    acquireRelayClientMock.mockImplementation(
      async (_target: string, listener?: RelayListener) => {
        if (listener) activeListeners.add(listener);
        return {
          client,
          ticket: { peerFingerprint: "fp-web" },
          release: vi.fn(() => {
            if (listener) activeListeners.delete(listener);
          }),
        };
      },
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

    const releaseSub = retainRelayStepSubscriptions([conv]);
    try {
      const live = await fetchLiveSessionsMap(
        [conv],
        new Map([[conv, "fp-mac"]]),
      );
      expect(live[conv]).toMatchObject({
        state: "running",
        step: "Bash: go test ./pkg/wire",
      });
    } finally {
      releaseSub();
    }
  });

  it("一次性查表（无活跃订阅）看到桌面端 running / waiting 时不常驻持有通道租约", async () => {
    const conv = "conv-oneshot-no-lease";
    const activeListeners = new Set<RelayListener>();
    const client = {
      request: async (method: unknown) => {
        if (method === rpcMethods.sessionList) {
          return create(rpcMethods.sessionList.response, {
            sessions: [
              {
                conversationId: conv,
                peerFingerprint: "fp-mac",
                lifecycleState: "running",
                waitingForInput: false,
                latestSeq: 0n,
                lastMessageAt: 1700000011000n,
              },
            ],
          });
        }
        if (method === rpcMethods.sessionPull) {
          return create(rpcMethods.sessionPull.response, {
            cursor: 1n,
            hasMore: false,
            notifications: [
              toolCallNotification(1, conv, "Bash", { command: "echo hi" }),
            ],
          });
        }
        throw new Error("unexpected rpc method");
      },
      attach: async (conversationId: string) => ({
        conversationId,
        backendType: "claudecode",
        lifecycleState: "running",
        latestSeq: 1,
      }),
      getCursor: () => 0,
      setCursor: () => {},
      isCatchingUp: () => false,
    };

    withRelayClientMock.mockImplementation(async (_target: string, fn) =>
      fn(client),
    );
    acquireRelayClientMock.mockImplementation(
      async (_target: string, listener?: RelayListener) => {
        if (listener) activeListeners.add(listener);
        return {
          client,
          ticket: { peerFingerprint: "fp-web" },
          release: vi.fn(() => {
            if (listener) activeListeners.delete(listener);
          }),
        };
      },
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

    const live = await fetchLiveSessionsMap(
      [conv],
      new Map([[conv, "fp-mac"]]),
    );
    expect(live[conv]).toMatchObject({
      state: "running",
      step: "Bash: echo hi",
    });
    expect(activeListeners.size).toBe(0);
    expect(acquireRelayClientMock).not.toHaveBeenCalled();
  });

  it("共享 RelayClient 正处于 catchUp 或会话详情页尚未追平高水位时，不发 sessionPull 提前冲出 > highWater 实时帧", async () => {
    const conv = "conv-no-premature-pull";
    const history: PullNotificationInit[] = [
      toolCallNotification(1, conv, "Read", { file_path: "a.go" }),
      toolCallNotification(2, conv, "Edit", { file_path: "b.go" }),
    ];

    let catchingUp = true;
    let clientCursor = 0;
    let pullCalls = 0;
    let attachCalls = 0;
    let droppedLiveFrames = 0;
    const client = {
      request: async (
        method: unknown,
        params: { cursor?: bigint; limit?: number },
      ) => {
        if (method === rpcMethods.sessionList) {
          return create(rpcMethods.sessionList.response, {
            sessions: [
              {
                conversationId: conv,
                peerFingerprint: "fp-mac",
                lifecycleState: "running",
                waitingForInput: false,
                latestSeq: 0n,
                lastMessageAt: 1700000011000n,
              },
            ],
          });
        }
        if (method === rpcMethods.sessionPull) {
          pullCalls += 1;
          const cursor = Number(params.cursor ?? 0n);
          const page = history.filter((f) => Number(f.seq) > cursor);
          const last =
            page.length > 0 ? Number(page[page.length - 1].seq) : cursor;
          // 模拟桌面端 PullPeerSession：游标追上高水位 2 后立刻推 seq=3，若 clientCursor<2 则被当跳号永久丢弃
          if (last >= 2 && clientCursor < 2) {
            droppedLiveFrames += 1;
          }
          return create(rpcMethods.sessionPull.response, {
            cursor: BigInt(last),
            hasMore: false,
            notifications: page,
          });
        }
        throw new Error("unexpected rpc method");
      },
      attach: async (conversationId: string) => {
        attachCalls += 1;
        return {
          conversationId,
          backendType: "claudecode",
          lifecycleState: "running",
          latestSeq: 2,
        };
      },
      getCursor: () => clientCursor,
      setCursor: (_conversationId: string, seq: number) => {
        clientCursor = seq;
      },
      isCatchingUp: () => catchingUp,
    };

    withRelayClientMock.mockImplementation(async (_target: string, fn) =>
      fn(client),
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

    const deviceByConv = new Map([[conv, "fp-mac"]]);

    // 1. catchUp 进行中：不得发 attach / sessionPull，避免提前唤醒桌面 flush worker 丢弃 seq=3
    await fetchLiveSessionsMap([conv], deviceByConv);
    expect(pullCalls).toBe(0);
    expect(attachCalls).toBe(0);
    expect(droppedLiveFrames).toBe(0);

    // 2. 会话详情页已挂载但尚未追平高水位（clientCursor=0）：同样不得发 attach / sessionPull
    catchingUp = false;
    const releaseView = retainSessionViewCursor(conv);
    try {
      await fetchLiveSessionsMap([conv], deviceByConv);
      expect(pullCalls).toBe(0);
      expect(attachCalls).toBe(0);
      expect(droppedLiveFrames).toBe(0);

      // 3. 会话详情页已追平高水位（clientCursor=2）：此时可安全补拉步骤且不回退游标
      clientCursor = 2;
      const caught = await fetchLiveSessionsMap([conv], deviceByConv);
      expect(pullCalls).toBe(1);
      expect(droppedLiveFrames).toBe(0);
      expect(caught[conv].step).toBe("Edit: b.go");
    } finally {
      releaseView();
    }
  });

  it("共享通道回放旧序号帧（seq <= relayStepCursor）时不得覆盖或清空已推进的新轮步骤", async () => {
    const conv = "conv-replay-ignore-stale";
    let clientCursor = 2;
    const activeListeners = new Set<RelayListener>();
    const client = {
      request: async (method: unknown) => {
        if (method === rpcMethods.sessionList) {
          return create(rpcMethods.sessionList.response, {
            sessions: [
              {
                conversationId: conv,
                peerFingerprint: "fp-mac",
                lifecycleState: "running",
                waitingForInput: false,
                latestSeq: 0n,
                lastMessageAt: 1700000011000n,
              },
            ],
          });
        }
        if (method === rpcMethods.sessionPull) {
          return create(rpcMethods.sessionPull.response, {
            cursor: 2n,
            hasMore: false,
            notifications: [
              toolCallNotification(2, conv, "Read", { file_path: "old.go" }),
            ],
          });
        }
        throw new Error("unexpected rpc method");
      },
      attach: async (conversationId: string) => ({
        conversationId,
        backendType: "claudecode",
        lifecycleState: "running",
        latestSeq: 2,
      }),
      getCursor: () => clientCursor,
      setCursor: (_conversationId: string, seq: number) => {
        clientCursor = seq;
      },
      isCatchingUp: () => false,
    };

    withRelayClientMock.mockImplementation(async (_target: string, fn) =>
      fn(client),
    );
    acquireRelayClientMock.mockImplementation(
      async (_target: string, listener?: RelayListener) => {
        if (listener) activeListeners.add(listener);
        return {
          client,
          ticket: { peerFingerprint: "fp-web" },
          release: vi.fn(() => {
            if (listener) activeListeners.delete(listener);
          }),
        };
      },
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

    const deviceByConv = new Map([[conv, "fp-mac"]]);
    const releaseSub = retainRelayStepSubscriptions([conv]);
    try {
      await fetchLiveSessionsMap([conv], deviceByConv);

      // 推进到第 2 轮（seq=5 user_message，seq=6 新工具步骤）
      for (const listener of [...activeListeners]) {
        listener.onEvent?.({
          conversationId: conv,
          seq: 5,
          event: { kind: "user_message", text: "继续修" },
        });
        listener.onEvent?.({
          conversationId: conv,
          seq: 6,
          event: {
            kind: EventToolUseStart,
            id: "tc-6",
            name: "Bash",
            input: { command: "go test ./turn2" },
          },
        });
      }

      // 模拟会话详情页重对齐游标后回放第 1 轮历史帧（seq=2 旧工具、seq=3 done、seq=4 runResultDone）
      for (const listener of [...activeListeners]) {
        listener.onEvent?.({
          conversationId: conv,
          seq: 2,
          event: {
            kind: EventToolUseStart,
            id: "tc-2",
            name: "Read",
            input: { file_path: "old.go" },
          },
        });
        listener.onEvent?.({
          conversationId: conv,
          seq: 3,
          event: { kind: EventDone },
        });
        listener.onRunResultDone?.({
          conversationId: conv,
          seq: 4,
        } as RunResultDoneFrame);
      }

      const live = await fetchLiveSessionsMap([conv], deviceByConv);
      expect(live[conv]).toMatchObject({
        state: "running",
        step: "Bash: go test ./turn2",
      });
    } finally {
      releaseSub();
    }
  });

  it("sessionPull 翻页遇到 autonomousTurnStarted / autonomousTurnEvent / autonomousTurnDone 时正确切轮与提取步骤", async () => {
    const conv = "conv-auto-turn-pull";
    let includeAutoDone = false;
    const client = {
      request: async (
        method: unknown,
        params: { cursor?: bigint; limit?: number },
      ) => {
        if (method === rpcMethods.sessionList) {
          return create(rpcMethods.sessionList.response, {
            sessions: [
              {
                conversationId: conv,
                peerFingerprint: "fp-mac",
                lifecycleState: "running",
                waitingForInput: false,
                latestSeq: 0n,
                lastMessageAt: 1700000011000n,
              },
            ],
          });
        }
        if (method === rpcMethods.sessionPull) {
          const all: PullNotificationInit[] = [
            toolCallNotification(1, conv, "Bash", { command: "old-turn" }),
            {
              seq: 2n,
              createtime: 1700000000002n,
              payload: {
                payload: {
                  case: "autonomousTurnStarted",
                  value: { conversationId: conv, trigger: "cron" },
                },
              },
            },
            {
              seq: 3n,
              createtime: 1700000000003n,
              payload: {
                payload: {
                  case: "autonomousTurnEvent",
                  value: {
                    conversationId: conv,
                    event: {
                      case: "toolCall",
                      value: {
                        id: "tc-auto",
                        name: "Bash",
                        input: new TextEncoder().encode(
                          JSON.stringify({ command: "auto-step" }),
                        ),
                      },
                    },
                  },
                },
              },
            },
            ...(includeAutoDone
              ? [
                  {
                    seq: 4n,
                    createtime: 1700000000004n,
                    payload: {
                      payload: {
                        case: "autonomousTurnDone" as const,
                        value: { conversationId: conv },
                      },
                    },
                  },
                ]
              : []),
          ];
          const cursor = Number(params.cursor ?? 0n);
          const page = all.filter((f) => Number(f.seq) > cursor);
          const last =
            page.length > 0 ? Number(page[page.length - 1].seq) : cursor;
          return create(rpcMethods.sessionPull.response, {
            cursor: BigInt(last),
            hasMore: false,
            notifications: page,
          });
        }
        throw new Error("unexpected rpc method");
      },
      attach: async (conversationId: string) => ({
        conversationId,
        backendType: "claudecode",
        lifecycleState: "running",
        latestSeq: includeAutoDone ? 4 : 3,
      }),
      getCursor: () => 0,
      setCursor: () => {},
      isCatchingUp: () => false,
    };

    withRelayClientMock.mockImplementation(async (_target: string, fn) =>
      fn(client),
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

    const deviceByConv = new Map([[conv, "fp-mac"]]);
    const runningAuto = await fetchLiveSessionsMap([conv], deviceByConv);
    expect(runningAuto[conv].step).toBe("Bash: auto-step");

    includeAutoDone = true;
    const afterAutoDone = await fetchLiveSessionsMap([conv], deviceByConv);
    expect(afterAutoDone[conv].step).toBeUndefined();
  });
});

// 侧栏「审阅」角标按「等我回答」计数；只在桌面端的会话没有账号信号，外壳只能靠这里报信。
describe("subscribeReviewLiveWaitingChanges: 会话进出等我回答时通知", () => {
  let state: "idle" | "running" | "waiting" = "idle";
  beforeEach(() => {
    resetLiveSessionsCache();
    apiMock.mockReset();
    withRelayClientMock.mockReset();
    withRelayClientMock.mockRejectedValue(new Error("relay unreachable"));
    state = "idle";
    apiMock.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") {
        return { devices: [makeDevice({ fingerprint: "fp-mac" })] };
      }
      if (path === "/v1/agent-sessions/lookup") {
        return {
          items: [
            makeMirrorRow({
              conversation_id: "conv-a",
              lifecycle_state: state === "idle" ? "idle" : "running",
              waiting_for_input: state === "waiting",
            }),
          ],
        };
      }
      throw new Error(`unexpected api: ${path}`);
    });
  });

  it("首次看到与状态没变时不通知；转入等我回答、离开等我回答各通知一次", async () => {
    const cb = vi.fn();
    const off = subscribeReviewLiveWaitingChanges(cb);

    await fetchLiveSessionsMap(["conv-a"]);
    await fetchLiveSessionsMap(["conv-a"]);
    state = "running";
    await fetchLiveSessionsMap(["conv-a"]);
    expect(cb).not.toHaveBeenCalled();

    state = "waiting";
    await fetchLiveSessionsMap(["conv-a"]);
    expect(cb).toHaveBeenCalledTimes(1);
    await fetchLiveSessionsMap(["conv-a"]);
    expect(cb).toHaveBeenCalledTimes(1);

    state = "running";
    await fetchLiveSessionsMap(["conv-a"]);
    expect(cb).toHaveBeenCalledTimes(2);

    off();
    state = "waiting";
    await fetchLiveSessionsMap(["conv-a"]);
    expect(cb).toHaveBeenCalledTimes(2);
  });
});

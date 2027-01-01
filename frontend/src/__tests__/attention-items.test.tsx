/**
 * 待处理卡片的数据。
 *
 * 中继应答一律先过一遍真实的 Protobuf 编解码再交出去：那才是 RelayClient.request 在
 * 生产上给的形状（camelCase 消息、工具入参是 JSON 字节）。
 */
import {
  act,
  cleanup,
  fireEvent,
  render,
  renderHook,
  screen,
} from "@testing-library/react";
import {
  create,
  fromBinary,
  toBinary,
  type MessageInitShape,
} from "@bufbuild/protobuf";
import { IDBFactory, IDBKeyRange } from "fake-indexeddb";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { AttentionQueue, type AttentionItem } from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";

import { useAttentionItems } from "@/hooks/use-attention-items";
import i18n from "@/i18n";
import * as accountChannel from "@/lib/accountChannel";
import { api } from "@/lib/api";
import { accountStore, bindAccount } from "@/lib/localStore";
import { RelayError, relayRequestTimeoutError } from "@/lib/relayClient";
import { resetLiveSessionsCache, reviewNeedsMeRoster } from "@/lib/reviews";
import { invalidateRosters } from "@/lib/rosterFetch";
import { makeReviewItem, makeReviewList } from "./review-fixtures";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn(() => ({ stop: () => {} })) };
});
const identity = vi.hoisted(() => ({ user: 1 }));
vi.mock("@/hooks/use-me", () => ({
  useMe: () => ({ me: { user_id: identity.user }, status: "ready" }),
}));
const relay = vi.hoisted(() => ({
  acquire: (() => {}) as (...args: unknown[]) => unknown,
}));
vi.mock("@/lib/relayClientPool", () => ({
  acquireRelayClient: (...args: unknown[]) => relay.acquire(...args),
  withRelayClient: async () => {
    throw new Error("unused");
  },
  relayClientPool: { subscribeSignals: () => () => {} },
}));

const mockedApi = vi.mocked(api);
const g = globalThis as Record<string, unknown>;

// ── 服务端 ──────────────────────────────────────────────────────────────────

const conv = (n: number) =>
  `00000000-0000-4000-8000-${String(n).padStart(12, "0")}`;

function session(n: number, extra: Record<string, unknown> = {}) {
  return {
    conversation_id: conv(n),
    peer_fingerprint: "fp-browser",
    device_fingerprint: "fp-a",
    title: `对话 ${n}`,
    agent_sync_id: "ag-1",
    project_sync_id: "p-1",
    lifecycle_state: "running",
    waiting_for_input: true,
    last_message_at: 1_000_000 - n,
    ...extra,
  };
}
type Session = ReturnType<typeof session>;

const device = (fp: string, online = true, name = fp) => ({
  id: fp.charCodeAt(3),
  name,
  display_name: "",
  kind: "agentred",
  fingerprint: fp,
  online,
});

const world = {
  sessions: [] as Session[],
  devices: [device("fp-a")],
  reviews: [] as ReturnType<typeof makeReviewItem>[],
  fail: new Set<string>(),
  /** 给了就由用例决定这条路径什么时候应答。 */
  hold: new Map<string, (answer: () => unknown) => Promise<unknown>>(),
};

function answer(path: string): unknown {
  const [route, query] = path.split("?");
  if (world.fail.has(route)) throw new Error("取不到 " + route);
  switch (route) {
    case "/v1/agent-sessions": {
      const params = new URLSearchParams(query);
      const rows = world.sessions
        .filter(
          (s) =>
            params.get("filter") !== "running" ||
            s.lifecycle_state === "running",
        )
        .sort((a, b) => b.last_message_at - a.last_message_at);
      const from = Number(params.get("cursor") || 0);
      const to = from + Number(params.get("limit"));
      return {
        items: rows.slice(from, to),
        cursor: String(to),
        has_more: to < rows.length,
        total: rows.length,
      };
    }
    case "/v1/agent-sessions/attention-count":
      return {
        needs_attention: world.sessions.filter((s) => s.waiting_for_input)
          .length,
        needs_attention_online: world.sessions.filter(
          (s) => s.waiting_for_input,
        ).length,
        unread: 0,
      };
    case "/v1/agent-sessions/lookup": {
      return { items: world.sessions };
    }
    case "/v1/devices":
      return { devices: world.devices };
    case "/v1/workspace/agents":
      return {
        agents: [
          {
            sync_id: "ag-1",
            name: "后端",
            avatar_color: "agent-3",
            avatar_icon: "bot",
          },
        ],
      };
    case "/v1/workspace/projects":
      return { projects: [{ sync_id: "p-1", name: "官网" }] };
    case "/v1/reviews":
      return makeReviewList(world.reviews);
    default:
      throw new Error("unexpected: " + path);
  }
}

function serve() {
  mockedApi.mockImplementation((async (path: string) => {
    const held = world.hold.get(path.split("?")[0]);
    return held ? held(() => answer(path)) : answer(path);
  }) as never);
}

/** 扣住一条路径，交回「放行最早那一次」。 */
function holdPath(route: string) {
  const queue: (() => void)[] = [];
  world.hold.set(
    route,
    (reply) =>
      new Promise((resolve, reject) => {
        queue.push(() => {
          try {
            resolve(reply());
          } catch (err) {
            reject(err);
          }
        });
      }),
  );
  return {
    waiting: () => queue.length,
    release: () => queue.shift()?.(),
    open: () => {
      world.hold.delete(route);
      queue.splice(0).forEach((go) => go());
    },
  };
}

const callsTo = (route: string) =>
  mockedApi.mock.calls.filter(([p]) => String(p).split("?")[0] === route)
    .length;

// ── 设备 ────────────────────────────────────────────────────────────────────

type WaitersInit = MessageInitShape<
  typeof rpcMethods.sessionPendingWaiters.response
>;
const bytes = (v: unknown) => new TextEncoder().encode(JSON.stringify(v));
const permission = (requestId: string, command = "make test"): WaitersInit => ({
  toolPermissions: [{ requestId, toolName: "Bash", input: bytes({ command }) }],
});
const question = (requestId: string): WaitersInit => ({
  askUserQuestions: [
    {
      requestId,
      questions: [
        {
          id: "q1",
          question: "用哪个库？",
          header: "存储",
          options: [{ label: "MySQL", description: "现有" }, { label: "PG" }],
        },
      ],
    },
  ],
});
function throughWire(init: WaitersInit) {
  const schema = rpcMethods.sessionPendingWaiters.response;
  return fromBinary(schema, toBinary(schema, create(schema, init)));
}

interface Call {
  fp: string;
  method: string;
  params: Record<string, unknown>;
}
const machine = {
  waiters: new Map<string, WaitersInit>(),
  calls: [] as Call[],
  /** 当前还没还的租约数，按机器。 */
  leases: new Map<string, number>(),
  acquired: [] as string[],
  /** 这些机器连不上 / 连上之后不应答 / 读待决时报错。 */
  unreachable: new Set<string>(),
  silent: new Set<string>(),
  readError: new Set<string>(),
  submit: async (): Promise<unknown> => ({ alreadyHandled: false }),
  read: null as null | ((conversationId: string) => Promise<WaitersInit>),
};

const reads = (fp?: string) =>
  machine.calls.filter(
    (c) =>
      c.method === rpcMethods.sessionPendingWaiters.name &&
      (!fp || c.fp === fp),
  );
const submits = () =>
  machine.calls.filter(
    (c) => c.method !== rpcMethods.sessionPendingWaiters.name,
  );

function serveMachines() {
  relay.acquire = async (target: unknown) => {
    const fp = String(target).replace(/^machine:/, "");
    expect(String(target)).toMatch(/^machine:/);
    machine.acquired.push(fp);
    machine.leases.set(fp, (machine.leases.get(fp) ?? 0) + 1);
    let released = false;
    return {
      client: {
        state: machine.unreachable.has(fp) ? "reconnecting" : "connected",
        reopen: async () => {},
        request: async (
          method: { name: string },
          params: Record<string, unknown>,
        ) => {
          machine.calls.push({ fp, method: method.name, params });
          if (method.name !== rpcMethods.sessionPendingWaiters.name)
            return machine.submit();
          if (machine.silent.has(fp)) return new Promise(() => {});
          if (machine.readError.has(fp)) throw new RelayError(-32603, "坏了");
          const id = String(params.conversationId);
          return throughWire(
            machine.read
              ? await machine.read(id)
              : (machine.waiters.get(id) ?? {}),
          );
        },
      },
      release: () => {
        if (released) return;
        released = true;
        machine.leases.set(fp, machine.leases.get(fp)! - 1);
      },
    };
  };
}

// ── 公共 ────────────────────────────────────────────────────────────────────

function setVisibility(state: "visible" | "hidden") {
  Object.defineProperty(document, "visibilityState", {
    configurable: true,
    get: () => state,
  });
}

/** 走完 `ms` 之内能走完的一切。 */
const settle = (ms = 300) =>
  act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });

function signal(...types: (string | null)[]) {
  const opts = vi
    .mocked(accountChannel.startAccountChannel)
    .mock.calls.at(-1)![0];
  act(() => {
    for (const type of types) opts.onRefresh(type);
  });
}
const MIRROR = accountChannel.AccountChannelMirrorChanged;

function mount(active = true) {
  return renderHook((props: { active: boolean }) => useAttentionItems(props), {
    initialProps: { active },
  });
}
const kinds = (items: AttentionItem[]) => items.map((i) => i.detail.kind);
const allow = (requestId: string) => ({
  requestId,
  allow: true,
  alwaysAllowSession: false,
});

beforeEach(async () => {
  vi.useFakeTimers();
  await i18n.changeLanguage("zh-CN");
  world.sessions = [];
  world.devices = [device("fp-a")];
  world.reviews = [];
  world.fail.clear();
  world.hold.clear();
  machine.waiters.clear();
  machine.calls = [];
  machine.leases.clear();
  machine.acquired = [];
  machine.unreachable.clear();
  machine.silent.clear();
  machine.readError.clear();
  machine.submit = async () => ({ alreadyHandled: false });
  machine.read = null;
  identity.user = 1;
  mockedApi.mockReset();
  vi.mocked(accountChannel.startAccountChannel).mockClear();
  resetLiveSessionsCache();
  setVisibility("visible");
  serve();
  serveMachines();
});
afterEach(() => {
  cleanup();
  bindAccount(null);
  vi.useRealTimers();
  delete g.indexedDB;
  delete g.IDBKeyRange;
  delete (document as unknown as Record<string, unknown>).visibilityState;
});

// ── 用例 ────────────────────────────────────────────────────────────────────

describe("列出哪些", () => {
  it("等我的对话与等我的审阅按最近活动排，带上 Agent / 项目 / 设备；离线的在最后且不计数", async () => {
    world.devices = [device("fp-a", true, "小主机"), device("fp-b", false)];
    world.sessions = [
      session(1, { last_message_at: 300 }),
      session(2, { last_message_at: 100 }),
      session(3, { last_message_at: 999, device_fingerprint: "fp-b" }),
      session(4, { last_message_at: 900, waiting_for_input: false }),
    ];
    world.reviews = [
      makeReviewItem({
        sync_id: "r/1",
        title: "登录页",
        needs_me: true,
        round: 2,
        unresolved_count: 3,
        updatetime: 200,
        origin_agent_sync_id: "ag-1",
        project_sync_id: "p-1",
        origin_device_fingerprint: "fp-a",
      }),
      makeReviewItem({ sync_id: "r2", needs_me: false, status: "merged" }),
    ];
    machine.waiters.set(conv(1), permission("tp-1"));
    machine.waiters.set(conv(2), question("aq-1"));

    const { result } = mount();
    expect(result.current).toMatchObject({ status: "loading", count: null });
    await settle();

    const { items } = result.current;
    expect(items.map((i) => i.title)).toEqual([
      "对话 1",
      "登录页",
      "对话 2",
      "对话 3",
    ]);
    expect(items[0]).toMatchObject({
      agent: { name: "后端", color: "agent-3", iconKey: "bot" },
      projectName: "官网",
      deviceName: "小主机",
      since: 300,
      detail: {
        kind: "permission",
        requestId: "tp-1",
        toolName: "Bash",
        toolInput: { command: "make test" },
      },
    });
    expect(items[1]).toMatchObject({
      agent: { name: "后端" },
      detail: { kind: "review", round: 2, unresolved: 3 },
    });
    expect(items[2].detail).toEqual({
      kind: "question",
      requestId: "aq-1",
      questions: [
        {
          id: "q1",
          question: "用哪个库？",
          header: "存储",
          options: [{ label: "MySQL", description: "现有" }, { label: "PG" }],
        },
      ],
    });
    expect(items[3].detail).toEqual({ kind: "offline" });
    expect(result.current).toMatchObject({
      count: 3,
      hasMore: false,
      status: "ready",
      readOnly: false,
      conversationsError: null,
      reviewsError: null,
    });
    expect(result.current.addressOf(items[0])).toBe(`/chat/${conv(1)}`);
    expect(result.current.addressOf(items[1])).toBe("/reviews/r%2F1");
  });

  it("审阅的口径与「首页」上的数同一条：关联会话在等我回答的也算", async () => {
    world.sessions = [session(1)];
    world.reviews = [
      makeReviewItem({
        sync_id: "r1",
        needs_me: false,
        status: "changes",
        origin_conversation: conv(1),
        reviewers: [],
      }),
    ];
    const { result } = mount();
    await settle();

    expect(kinds(result.current.items)).toContain("review");
    invalidateRosters(null);
    expect(await reviewNeedsMeRoster.get()).toBe(1);
  });

  it("最多列 20 件，件数照实；没列出来的不去读", async () => {
    world.sessions = Array.from({ length: 23 }, (_, i) => session(i + 1));
    const { result } = mount();
    await settle();

    expect(result.current.items).toHaveLength(20);
    expect(result.current).toMatchObject({ hasMore: true, count: 23 });
    expect(new Set(reads().map((c) => c.params.conversationId)).size).toBe(20);
  });

  it("在等我的排在很后面、或不在「运行中」里，也找得到", async () => {
    world.sessions = [
      ...Array.from({ length: 210 }, (_, i) =>
        session(i + 1, { waiting_for_input: false }),
      ),
      session(500),
      session(501, { lifecycle_state: "idle" }),
    ];
    const { result } = mount();
    await settle();

    expect(result.current.items.map((i) => i.title)).toEqual([
      "对话 500",
      "对话 501",
    ]);
    expect(result.current.count).toBe(2);
  });

  it("工具入参不是对象时照样给人看，不当成空的", async () => {
    world.sessions = [session(1)];
    machine.waiters.set(conv(1), {
      toolPermissions: [
        { requestId: "tp-1", toolName: "X", input: bytes("rm -rf /") },
      ],
    });
    const { result } = mount();
    await settle();
    expect(result.current.items[0].detail).toMatchObject({
      toolInput: { input: "rm -rf /" },
    });
  });
});

describe("向设备读取", () => {
  it("一台设备一条租约，点名发起端；离线的不连；读完归还", async () => {
    world.devices = [device("fp-a"), device("fp-b", false)];
    world.sessions = [
      session(1),
      session(2),
      session(3, { device_fingerprint: "fp-b" }),
    ];
    mount();
    await settle();

    expect(machine.acquired).toEqual(["fp-a"]);
    expect(reads().map((c) => c.params)).toEqual([
      { conversationId: conv(1), peerFingerprint: "fp-browser" },
      { conversationId: conv(2), peerFingerprint: "fp-browser" },
    ]);
    expect(machine.leases.get("fp-a")).toBe(0);
  });

  it("一台连不上、一台不应答、一台报错：各自写没取到，不影响别的；重试后恢复", async () => {
    const fps = ["fp-a", "fp-b", "fp-c", "fp-d"];
    world.devices = fps.map((fp) => device(fp));
    world.sessions = fps.map((fp, i) =>
      session(i + 1, { device_fingerprint: fp }),
    );
    fps.forEach((_, i) =>
      machine.waiters.set(conv(i + 1), permission(`tp-${i + 1}`)),
    );
    machine.unreachable.add("fp-b");
    machine.silent.add("fp-c");
    machine.readError.add("fp-d");

    const { result } = mount();
    await settle();
    expect(kinds(result.current.items)).toEqual([
      "permission",
      "loading",
      "loading",
      "failed",
    ]);
    await settle(15_000);
    expect(kinds(result.current.items)).toEqual([
      "permission",
      "failed",
      "failed",
      "failed",
    ]);
    // 没取到内容的仍然在等人：照算。
    expect(result.current).toMatchObject({ status: "ready", count: 4 });
    expect(Object.fromEntries(machine.leases)).toEqual({
      "fp-a": 0,
      "fp-b": 0,
      "fp-c": 0,
      "fp-d": 0,
    });

    expect([...machine.acquired].sort()).toEqual(fps);

    machine.silent.clear();
    const before = reads("fp-a").length;
    act(() => result.current.onRetry(result.current.items[2]));
    await settle();
    expect(kinds(result.current.items)[2]).toBe("permission");
    expect(reads("fp-a")).toHaveLength(before);
  });

  it("读不到应答时不报给连接：慢设备不该让整条账号连接被判死", async () => {
    // 连接按「请求等满上限」的次数判死；这里到点是自己放弃，不走那条上限。
    world.sessions = [session(1)];
    const options: unknown[] = [];
    const acquire = relay.acquire;
    relay.acquire = async (...args: unknown[]) => {
      const lease = (await acquire(...args)) as {
        client: { request: (...a: unknown[]) => unknown };
      };
      const request = lease.client.request;
      lease.client.request = (...a: unknown[]) => {
        options.push(a[2]);
        return request(...a);
      };
      return lease;
    };
    machine.silent.add("fp-a");
    mount();
    await settle(15_000);
    const opts = options[0] as { signal: AbortSignal; timeoutMs?: number };
    expect(opts.signal.aborted).toBe(true);
    expect(opts.timeoutMs).toBeUndefined();
  });

  it("同时读的设备数有上限，后面的排队读完", async () => {
    const fps = Array.from({ length: 9 }, (_, i) => `fp-${i}`);
    world.devices = fps.map((fp) => device(fp));
    world.sessions = fps.map((fp, i) =>
      session(i + 1, { device_fingerprint: fp }),
    );
    let peak = 0;
    machine.read = async () => {
      peak = Math.max(
        peak,
        [...machine.leases.values()].reduce((a, b) => a + b, 0),
      );
      await new Promise((r) => setTimeout(r, 50));
      return permission("tp");
    };
    const { result } = mount();
    await settle(1_000);
    expect(peak).toBe(4);
    expect(new Set(kinds(result.current.items))).toEqual(
      new Set(["permission"]),
    );
  });

  it("回到前台时连接还在重拨：等它连上再问，不当场写没取到；被设备拒绝则立刻说", async () => {
    world.devices = [device("fp-a"), device("fp-b")];
    world.sessions = [session(1), session(2, { device_fingerprint: "fp-b" })];
    machine.waiters.set(conv(1), permission("tp-1"));
    machine.unreachable.add("fp-a").add("fp-b");
    const acquire = relay.acquire;
    const listening = new Map<
      string,
      {
        client: { state: string };
        listener: { onStateChange(): void; onHandshakeRejected(): void };
      }
    >();
    relay.acquire = async (...args: unknown[]) => {
      const lease = (await acquire(...args)) as { client: { state: string } };
      listening.set(String(args[0]).slice("machine:".length), {
        client: lease.client,
        listener: args[1] as never,
      });
      return lease;
    };
    const { result } = mount();
    await settle(3_000);
    expect(kinds(result.current.items)).toEqual(["loading", "loading"]);
    expect(reads()).toHaveLength(0);

    const a = listening.get("fp-a")!;
    a.client.state = "connected";
    a.listener.onStateChange();
    listening.get("fp-b")!.listener.onHandshakeRejected();
    await settle();
    expect(kinds(result.current.items)).toEqual(["permission", "failed"]);
  });

  it("读到了但清单里没有它：只能在对话里处理", async () => {
    world.sessions = [session(1)];
    const { result } = mount();
    await settle();
    expect(kinds(result.current.items)).toEqual(["inConversation"]);
    expect(result.current.count).toBe(1);
  });

  it("刷新时没读到：留着上次那一次请求，不换成「没取到」", async () => {
    world.sessions = [session(1)];
    machine.waiters.set(conv(1), permission("tp-1"));
    const { result } = mount();
    await settle();
    machine.readError.add("fp-a");
    signal(MIRROR);
    await settle();
    expect(reads()).toHaveLength(2);
    expect(kinds(result.current.items)).toEqual(["permission"]);
  });
});

describe("提交", () => {
  async function ready(init = permission("tp-1")) {
    world.sessions = [session(1), session(2)];
    machine.waiters.set(conv(1), init);
    machine.waiters.set(conv(2), permission("tp-2"));
    const hook = mount();
    await settle();
    machine.calls = [];
    return hook;
  }
  type Hook = Awaited<ReturnType<typeof ready>>;
  async function press(hook: Hook, requestId = "tp-1") {
    const item = hook.result.current.items[0];
    let outcome: unknown;
    await act(async () => {
      hook.result.current
        .onAnswerPermission(item, allow(requestId))
        .then((v) => (outcome = v))
        .catch((e: unknown) => (outcome = e));
      await vi.advanceTimersByTimeAsync(0);
    });
    return () => outcome;
  }

  it("允许：先确认还在等，再提交一次；成功后当场撤下，件数减一", async () => {
    const hook = await ready();
    machine.submit = async () => {
      machine.waiters.delete(conv(1));
      return { alreadyHandled: false };
    };
    const outcome = await press(hook);

    expect(outcome()).toBe("done");
    expect(machine.calls[0].method).toBe(rpcMethods.sessionPendingWaiters.name);
    expect(submits()).toEqual([
      {
        fp: "fp-a",
        method: rpcMethods.runtimeSubmitToolPermission.name,
        params: {
          conversationId: conv(1),
          peerFingerprint: "fp-browser",
          requestId: "tp-1",
          allow: true,
          alwaysAllowSession: false,
        },
      },
    ]);
    expect(hook.result.current.items.map((i) => i.title)).toEqual(["对话 2"]);
    expect(hook.result.current.count).toBe(1);
  });

  it("回答提问：答案按线上形状提交", async () => {
    const hook = await ready(question("aq-1"));
    await act(async () => {
      await hook.result.current.onAnswerQuestion(hook.result.current.items[0], {
        requestId: "aq-1",
        answers: [{ questionIndex: 0, labels: ["PG"] }],
      });
    });
    expect(submits()[0]).toMatchObject({
      method: rpcMethods.runtimeSubmitAnswer.name,
      params: {
        conversationId: conv(1),
        requestId: "aq-1",
        answers: [{ questionIndex: 0, labels: ["PG"], otherText: "" }],
        skipped: false,
      },
    });
  });

  it("已在别处处理：不提交，回 gone 并撤下", async () => {
    const hook = await ready();
    machine.waiters.delete(conv(1));
    const outcome = await press(hook);
    expect(outcome()).toBe("gone");
    expect(submits()).toHaveLength(0);
    expect(hook.result.current.items.map((i) => i.title)).toEqual(["对话 2"]);
  });

  it("设备说这一条已经处理过了：回 gone", async () => {
    const hook = await ready();
    machine.submit = async () => ({ alreadyHandled: true });
    expect((await press(hook))()).toBe("gone");
  });

  it("没能确认还在不在等：照样提交", async () => {
    const hook = await ready();
    machine.readError.add("fp-a");
    expect((await press(hook))()).toBe("done");
    expect(submits()).toHaveLength(1);
  });

  it("超时抛出共享包认得的超时错误，不自动重发；重读还在等就留着那一次请求", async () => {
    const hook = await ready();
    machine.submit = async () => {
      throw relayRequestTimeoutError();
    };
    const outcome = await press(hook);
    expect((outcome() as Error).name).toMatch(/timeout/i);
    act(() => hook.result.current.onRetry(hook.result.current.items[0]));
    await settle(5_000);
    expect(submits()).toHaveLength(1);
    expect(hook.result.current.items[0].detail).toMatchObject({
      requestId: "tp-1",
    });
  });

  it("超时但其实已经生效：重读发现没了就撤下，不说成「在对话里处理」", async () => {
    const hook = await ready();
    machine.submit = async () => {
      machine.waiters.delete(conv(1));
      throw relayRequestTimeoutError();
    };
    await press(hook);
    act(() => hook.result.current.onRetry(hook.result.current.items[0]));
    await settle();
    expect(hook.result.current.items.map((i) => i.title)).toEqual(["对话 2"]);
  });

  it("设备连不上：什么都没发出去，不能说成超时", async () => {
    const hook = await ready();
    machine.unreachable.add("fp-a");
    const outcome = await press(hook);
    await settle(15_000);
    const err = outcome() as RelayError;
    expect(err).toBeInstanceOf(RelayError);
    expect(err.notSent).toBe(true);
    expect(`${err.name} ${err.message}`).not.toMatch(/time/i);
    expect(submits()).toHaveLength(0);
    expect(hook.result.current.items).toHaveLength(2);
  });

  it("刚处理完：服务端那一行还没变、重读是空的，不把它又摆出来", async () => {
    const hook = await ready();
    machine.submit = async () => {
      machine.waiters.delete(conv(1));
      return {};
    };
    await press(hook);
    await settle();
    signal(MIRROR);
    await settle();
    expect(reads().length).toBeGreaterThan(2);
    expect(hook.result.current.items.map((i) => i.title)).toEqual(["对话 2"]);

    // 那一行在处理之后变了、仍在等：这回真是只能在对话里处理。
    world.sessions[0] = session(1, { last_message_at: 2_000_000 });
    signal(MIRROR);
    await settle();
    expect(hook.result.current.items[0]).toMatchObject({
      title: "对话 1",
      detail: { kind: "inConversation" },
    });
  });

  it("刚处理完又来了新的一次请求：按新的摆出来", async () => {
    const hook = await ready();
    machine.submit = async () => {
      machine.waiters.set(conv(1), permission("tp-9"));
      return {};
    };
    await press(hook);
    await settle();
    expect(hook.result.current.items[0].detail).toMatchObject({
      requestId: "tp-9",
    });
  });

  it("设备慢一拍、清单里还带着刚答掉的那一次：不再摆出来", async () => {
    const hook = await ready();
    await press(hook);
    await settle();
    expect(hook.result.current.items.map((i) => i.title)).toEqual(["对话 2"]);
  });

  it("离开这一条对话的等待之后再次等待，不受上一次处理影响", async () => {
    const hook = await ready();
    machine.submit = async () => {
      machine.waiters.delete(conv(1));
      return {};
    };
    await press(hook);
    world.sessions[0] = session(1, { waiting_for_input: false });
    signal(MIRROR);
    await settle();
    world.sessions[0] = session(1);
    signal(MIRROR);
    await settle();
    expect(kinds(hook.result.current.items)[0]).toBe("inConversation");
  });

  it("处理之前就发出去的列表晚到：不当成处理之后的变化", async () => {
    const hook = await ready();
    const held = holdPath("/v1/agent-sessions");
    world.sessions[0] = session(1, { last_message_at: 2_000_000 });
    signal(MIRROR);
    await settle();
    expect(held.waiting()).toBeGreaterThan(0);
    machine.submit = async () => {
      machine.waiters.delete(conv(1));
      return {};
    };
    await press(hook);
    held.open();
    await settle();
    expect(hook.result.current.items.map((i) => i.title)).toEqual(["对话 2"]);
  });

  it("接进共用卡片：处理完留在原位写「已允许」，超时写「没收到确认」", async () => {
    world.sessions = [session(1)];
    machine.waiters.set(conv(1), permission("tp-1"));
    machine.submit = async () => {
      throw relayRequestTimeoutError();
    };
    function Host() {
      const a = useAttentionItems({ active: true });
      return (
        <AttentionQueue
          items={a.items}
          onOpen={() => {}}
          onAnswerPermission={a.onAnswerPermission}
          onAnswerQuestion={a.onAnswerQuestion}
          onRetry={a.onRetry}
          readOnly={a.readOnly}
        />
      );
    }
    render(<Host />);
    await settle();
    fireEvent.click(screen.getByRole("button", { name: "允许" }));
    await settle();
    expect(screen.getByRole("alert").textContent).toContain("没收到确认");

    machine.submit = async () => {
      machine.waiters.delete(conv(1));
      return {};
    };
    fireEvent.click(screen.getByRole("button", { name: "允许" }));
    await settle();
    signal(MIRROR);
    await settle(1_000);
    expect(screen.getByText("已允许")).toBeTruthy();
    expect(screen.queryByText("需要在对话里处理")).toBeNull();
  });
});

describe("什么时候读", () => {
  it("没用到或页面在后台时不读；回到前台才读", async () => {
    world.sessions = [session(1)];
    const hook = mount(false);
    await settle();
    signal(MIRROR);
    await settle();
    expect(mockedApi).not.toHaveBeenCalled();

    setVisibility("hidden");
    hook.rerender({ active: true });
    await settle();
    expect(mockedApi).not.toHaveBeenCalled();
    expect(machine.acquired).toEqual([]);

    setVisibility("visible");
    act(() => void document.dispatchEvent(new Event("visibilitychange")));
    await settle();
    expect(hook.result.current.items).toHaveLength(1);

    setVisibility("hidden");
    act(() => void document.dispatchEvent(new Event("visibilitychange")));
    const before = machine.calls.length;
    signal(MIRROR);
    await settle(60_000);
    expect(machine.calls).toHaveLength(before);
  });

  it("卸载后停止：在读的还掉租约，晚到的列表不再去连设备", async () => {
    world.sessions = [session(1)];
    machine.silent.add("fp-a");
    const first = mount();
    await settle();
    expect(machine.leases.get("fp-a")).toBe(1);
    first.unmount();
    await settle(0);
    expect(machine.leases.get("fp-a")).toBe(0);

    invalidateRosters(null);
    const held = holdPath("/v1/agent-sessions");
    machine.acquired = [];
    const second = mount();
    await settle();
    second.unmount();
    held.open();
    await settle();
    expect(machine.acquired).toEqual([]);
  });

  it("换了账号：上一个账号的内容当场没了，晚到的也不算", async () => {
    world.sessions = [session(1)];
    const hook = mount();
    await settle();
    expect(hook.result.current.items).toHaveLength(1);

    const held = holdPath("/v1/agent-sessions");
    signal(null);
    await settle();
    expect(held.waiting()).toBeGreaterThan(0);
    identity.user = 2;
    invalidateRosters(null);
    hook.rerender({ active: true });
    expect(hook.result.current).toMatchObject({
      items: [],
      count: null,
      status: "loading",
    });
    await settle();
    // 第一次放行的是上一个账号那次。
    held.release();
    await settle();
    expect(hook.result.current.items).toEqual([]);
    world.sessions = [session(7)];
    held.open();
    await settle();
    expect(hook.result.current.items.map((i) => i.title)).toEqual(["对话 7"]);
  });

  it("一阵信号只重读一次", async () => {
    world.sessions = [session(1)];
    const hook = mount();
    await settle();
    mockedApi.mockClear();
    machine.calls = [];
    machine.waiters.set(conv(1), permission("tp-1"));
    signal(
      MIRROR,
      accountChannel.AccountChannelDevicePresence,
      MIRROR,
      accountChannel.AccountChannelSyncVersion,
      null,
    );
    await settle();
    expect(callsTo("/v1/agent-sessions")).toBe(1);
    expect(callsTo("/v1/reviews")).toBe(1);
    expect(reads()).toHaveLength(1);
    expect(kinds(hook.result.current.items)).toEqual(["permission"]);
  });

  it("设备上线后去读它，离线后改写成离线", async () => {
    world.devices = [device("fp-a", false)];
    world.sessions = [session(1)];
    machine.waiters.set(conv(1), permission("tp-1"));
    const hook = mount();
    await settle();
    expect(hook.result.current.count).toBe(0);
    world.devices = [device("fp-a")];
    signal(accountChannel.AccountChannelDevicePresence);
    await settle();
    expect(kinds(hook.result.current.items)).toEqual(["permission"]);
    world.devices = [device("fp-a", false)];
    signal(accountChannel.AccountChannelDevicePresence);
    await settle();
    expect(kinds(hook.result.current.items)).toEqual(["offline"]);
    expect(hook.result.current.count).toBe(0);
  });
});

describe("取不到与上次的内容", () => {
  it("对话取不到：审阅照常，说得出原因，件数不写；重试后恢复", async () => {
    world.sessions = [session(1)];
    world.reviews = [makeReviewItem({ needs_me: true })];
    world.fail.add("/v1/agent-sessions");
    const { result } = mount();
    await settle();
    expect(result.current).toMatchObject({ status: "partial", count: null });
    expect(result.current.conversationsError).toBeInstanceOf(Error);
    expect(result.current.reviewsError).toBeNull();
    expect(kinds(result.current.items)).toEqual(["review"]);

    world.fail.clear();
    act(() => result.current.reload());
    await settle();
    expect(result.current).toMatchObject({
      status: "ready",
      count: 2,
      conversationsError: null,
    });
  });

  it("设备名单取不到：不知道谁在线，不说成没有事", async () => {
    world.sessions = [session(1)];
    world.fail.add("/v1/devices");
    const { result } = mount();
    await settle();
    expect(result.current).toMatchObject({ status: "partial", count: null });
    expect(result.current.conversationsError).toBeInstanceOf(Error);
  });

  it("审阅取不到：对话照常；都取不到才是 failed", async () => {
    world.sessions = [session(1)];
    world.fail.add("/v1/reviews");
    const { result } = mount();
    await settle();
    expect(result.current).toMatchObject({ status: "partial", count: null });
    expect(result.current.items).toHaveLength(1);

    world.fail.add("/v1/agent-sessions");
    act(() => result.current.reload());
    await settle();
    expect(result.current).toMatchObject({ status: "failed", count: null });
  });

  it("名字取不到：事情照样列出来", async () => {
    world.sessions = [session(1)];
    world.fail.add("/v1/workspace/agents").add("/v1/workspace/projects");
    const { result } = mount();
    await settle();
    expect(result.current).toMatchObject({ status: "ready", count: 1 });
    expect(result.current.items[0].projectName).toBeUndefined();
  });

  it("先铺上次的内容，只读；取到最新的之后才能操作", async () => {
    g.indexedDB = new IDBFactory();
    g.IDBKeyRange = IDBKeyRange;
    vi.useRealTimers();
    bindAccount(1);
    world.sessions = [session(1)];
    world.reviews = [makeReviewItem({ needs_me: true, title: "登录页" })];
    machine.waiters.set(conv(1), permission("tp-1"));
    const first = mount();
    await vi.waitFor(async () => {
      expect(first.result.current.status).toBe("ready");
      expect((await accountStore.list("attention-details")).length).toBe(1);
    });
    first.unmount();
    invalidateRosters(null);

    const sessions = holdPath("/v1/agent-sessions");
    const reviews = holdPath("/v1/reviews");
    const { result } = mount();
    expect(result.current.status).toBe("loading");
    await vi.waitFor(() => expect(result.current.status).toBe("stale"));
    await vi.waitFor(() => expect(result.current.items).toHaveLength(2));
    expect(result.current).toMatchObject({ readOnly: true, count: null });
    expect(
      result.current.items.find((i) => i.title === "对话 1"),
    ).toMatchObject({
      agent: { name: "后端" },
      detail: { kind: "permission", requestId: "tp-1" },
    });

    world.sessions = [];
    await act(async () => {
      sessions.open();
      reviews.open();
    });
    await vi.waitFor(() => expect(result.current.status).toBe("ready"));
    expect(result.current).toMatchObject({ readOnly: false, count: 1 });
  });

  it("有上次的内容但一直取不到：仍只读，不写件数", async () => {
    g.indexedDB = new IDBFactory();
    g.IDBKeyRange = IDBKeyRange;
    vi.useRealTimers();
    bindAccount(1);
    world.sessions = [session(1)];
    const first = mount();
    await vi.waitFor(() => expect(first.result.current.status).toBe("ready"));
    await new Promise((r) => setTimeout(r, 50));
    first.unmount();
    invalidateRosters(null);
    world.fail.add("/v1/agent-sessions").add("/v1/reviews").add("/v1/devices");
    const { result } = mount();
    await vi.waitFor(() => expect(result.current.status).toBe("failed"));
    await vi.waitFor(() => expect(result.current.items).toHaveLength(1));
    expect(result.current).toMatchObject({ readOnly: true, count: null });
  });
});

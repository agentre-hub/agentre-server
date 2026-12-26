import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ErrCodeMethodNotFound, rpcMethods } from "@agentre-hub/agentre-wire";

import { ApiError } from "@/lib/api";
import {
  AccountChannelDevicePresence,
  AccountChannelMirrorChanged,
} from "@/lib/accountChannel";
import { resetMessageQueues } from "@/lib/messageQueueStore";
import { RelayError } from "@/lib/relayClient";
import type { RelayListener } from "@/lib/relayClientPool";
import { createWebReviewPorts, resetSentDeliveryKeys } from "@/lib/reviewPorts";
import {
  closeReview,
  reviewNeedsMeRoster,
  reviewsNeedingMeRoster,
} from "@/lib/reviews";
import {
  makeGitRepo,
  makeHostedHeads,
  makeHostedMerge,
  makeHostedRange,
  makeReviewDetail,
  makeReviewItem,
  makeReviewList,
  pbCancelSteer,
  pbGitFileAt,
  pbGitHeads,
  pbGitMerge,
  pbGitRange,
  pbSteer,
  relayClientWithQueue,
  SHA_ATT_1,
  SHA_ATT_2,
  SHA_ATT_3,
} from "./review-fixtures";

const apiMock = vi.fn();
vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return {
    ...actual,
    api: (...args: unknown[]) => apiMock(...args),
  };
});

const withRelayClientMock = vi.fn();
const acquireRelayClientMock = vi.fn();
const signalListeners = new Set<(signalType: string | null) => void>();

vi.mock("@/lib/relayClientPool", () => ({
  withRelayClient: (...args: unknown[]) => withRelayClientMock(...args),
  acquireRelayClient: (...args: unknown[]) => acquireRelayClientMock(...args),
  relayClientPool: {
    subscribeSignals: () => () => {},
  },
}));

vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return {
    ...actual,
    startAccountChannel: (opts: {
      onRefresh: (signalType: string | null) => void;
      signalTypes?: readonly string[];
    }) => {
      const fn = (sig: string | null) => {
        if (
          sig === null ||
          !opts.signalTypes ||
          opts.signalTypes.includes(sig)
        ) {
          opts.onRefresh(sig);
        }
      };
      signalListeners.add(fn);
      return {
        stop: () => {
          signalListeners.delete(fn);
        },
      };
    },
  };
});

const fetchDispatchPlanMock = vi.fn();
const dispatchNewConversationMock = vi.fn();
vi.mock("@/lib/dispatch", () => ({
  fetchDispatchPlan: (...args: unknown[]) => fetchDispatchPlanMock(...args),
  dispatchNewConversation: (...args: unknown[]) =>
    dispatchNewConversationMock(...args),
}));

const ensureRelayTicketMock = vi.fn();
vi.mock("@/lib/relayTicket", () => ({
  ensureRelayTicket: (...args: unknown[]) => ensureRelayTicketMock(...args),
  browserDisplayName: () => "Test Browser",
}));

const BASE_DEVICES = [
  {
    id: 1,
    name: "Mac",
    display_name: "开发机",
    kind: "desktop",
    platform: "darwin",
    version: "1.0.0",
    fingerprint: "fp-mac",
    last_seen_at: 1700000000000,
    status: 1,
    online: true,
    is_this_device: false,
    protocol_mismatch: false,
    daemon_commit: "abc",
    daemon_build_known: true,
  },
];

function installApi(override?: (path: string, init?: RequestInit) => unknown) {
  apiMock.mockImplementation(async (path: string, init?: RequestInit) => {
    if (override) {
      const out = await override(path, init);
      if (out !== undefined) return out;
    }
    if (path === "/v1/workspace/projects") {
      return {
        projects: [
          {
            sync_id: "proj-sync-1",
            name: "Agentre",
            icon: "Folder",
            color: "#3b82f6",
            parent_sync_id: "",
            sort_order: 0,
            configured: true,
            members: [],
            default_device_fingerprint: "fp-mac",
          },
        ],
      };
    }
    if (path === "/v1/workspace/agents") {
      return {
        agents: [
          { sync_id: "agent-coder", name: "Coder", avatar_color: "#2563eb" },
          { sync_id: "agent-rev", name: "Reviewer", avatar_color: "#16a34a" },
        ],
      };
    }
    if (path === "/v1/devices") return { devices: BASE_DEVICES };
    if (path === "/v1/git/repos") return { items: [] };
    if (path === "/v1/workspace/issues") return { issues: [], labels: [] };
    if (path === "/v1/reviews" || path.startsWith("/v1/reviews?")) {
      return makeReviewList();
    }
    if (path === "/v1/reviews/rev-sync-1") return makeReviewDetail();
    throw new Error(`unexpected api: ${init?.method ?? "GET"} ${path}`);
  });
}

describe("reviewPorts 真实契约回归测试（items 1-15）", () => {
  beforeEach(() => {
    resetMessageQueues();
    vi.clearAllMocks();
    sessionStorage.clear();
    signalListeners.clear();
    resetSentDeliveryKeys();
    ensureRelayTicketMock.mockResolvedValue({ peerFingerprint: "fp-web" });
    acquireRelayClientMock.mockResolvedValue({
      client: { request: vi.fn() },
      ticket: { peerFingerprint: "fp-web" },
      release: vi.fn(),
    });
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("1. 附件标识：线程锚点与清单依据解析为 12 位 id，建线程时还原为 64 位 sha256", async () => {
    let createdThreadBody: Record<string, unknown> | null = null;
    installApi((path, init) => {
      if (
        path === "/v1/reviews/rev-sync-1/threads" &&
        init?.method === "POST"
      ) {
        createdThreadBody = JSON.parse(String(init.body));
        return { sync_id: "th-new", version: 2 };
      }
      return undefined;
    });

    const ports = createWebReviewPorts();
    const detail = await ports.get("rev-sync-1");

    // 线程锚点使用 12 位 id（匹配 DeliverableAttachment.id）
    const docThread = detail.threads.find((t) => t.id === "th-doc-1");
    expect(docThread?.anchor).toMatchObject({
      kind: "attachmentLine",
      attachmentId: SHA_ATT_1.slice(0, 12),
      name: "design.md",
    });
    const imgThread = detail.threads.find((t) => t.id === "th-img-1");
    expect(imgThread?.anchor).toMatchObject({
      kind: "imagePin",
      attachmentId: SHA_ATT_2.slice(0, 12),
      name: "shot.png",
    });

    // 清单依据 attachment 的 ref 是文件名 → 需解析为对应附件 12 位 id
    expect(detail.checklist?.[0].evidence?.[0]).toEqual({
      kind: "attachment",
      attachmentId: SHA_ATT_1.slice(0, 12),
      label: "设计文档",
    });

    // 开线程传 12 位 id → 还原为完整 64 位 sha256 发给服务端
    await ports.addThread("rev-sync-1", {
      anchor: {
        kind: "attachmentLine",
        attachmentId: SHA_ATT_1.slice(0, 12),
        name: "design.md",
        startLine: 2,
        endLine: 4,
      },
      body: "这里写得不够清楚",
    });
    expect(createdThreadBody).toMatchObject({
      attachment_sha256: SHA_ATT_1,
    });
  });

  it("2. withdraw 按真实 RuntimeCancelSteerResponse {removed: string[]} 判定成功与否", async () => {
    const deleted: string[] = [];
    installApi((path, init) => {
      if (path === "/v1/reviews/rev-sync-1") {
        return makeReviewDetail({
          plain_comments: [
            {
              sync_id: "c-q1",
              review_sync_id: "rev-sync-1",
              actor_kind: "user",
              body: "等一下",
              delivered_conversation: "conv-origin-1",
              delivered_queue_id: "q-42",
              createtime: 1700000015000,
            },
          ],
        });
      }
      if (
        path === "/v1/reviews/rev-sync-1/comments/c-q1" &&
        init?.method === "DELETE"
      ) {
        deleted.push(path);
        return { sync_id: "c-q1", version: 9 };
      }
      return undefined;
    });

    // removed 不含 q-42 → 拒绝且不 DELETE
    withRelayClientMock.mockImplementationOnce(async (_target, fn) =>
      fn(relayClientWithQueue(["q-42"], () => pbCancelSteer({ removed: [] }))),
    );
    const ports = createWebReviewPorts();
    await expect(ports.withdraw("rev-sync-1", "c-q1")).rejects.toThrow();
    expect(deleted).toEqual([]);

    // removed 含 q-42 → DELETE 并返回正文
    withRelayClientMock.mockImplementationOnce(async (_target, fn) =>
      fn(
        relayClientWithQueue(["q-42"], () =>
          pbCancelSteer({ removed: ["q-42"] }),
        ),
      ),
    );
    const res = await ports.withdraw("rev-sync-1", "c-q1");
    expect(deleted).toEqual(["/v1/reviews/rev-sync-1/comments/c-q1"]);
    expect(res).toEqual({ body: "等一下" });
  });

  it("3 & 4. 合并前置检查（CanMerge）与合并提交文案（review.MergeMessage）", async () => {
    let capturedMergeReq: Record<string, unknown> | null = null;
    installApi((path, init) => {
      if (path === "/v1/reviews/rev-unapproved") {
        return makeReviewDetail({
          review: makeReviewItem({
            sync_id: "rev-unapproved",
            status: "pending",
            approved_head: "",
          }),
        });
      }
      if (path === "/v1/reviews/rev-moved") {
        return makeReviewDetail({
          review: makeReviewItem({
            sync_id: "rev-moved",
            status: "approved",
            approved_head: "aaaaaaa1111111",
          }),
        });
      }
      if (path === "/v1/reviews/rev-sync-1/merged" && init?.method === "POST") {
        return { sync_id: "rev-sync-1", version: 20 };
      }
      return undefined;
    });

    const relayReq = vi.fn(
      async (method: unknown, params: Record<string, unknown>) => {
        if (method === rpcMethods.workspaceFsGitHeads) {
          return pbGitHeads({
            heads: [
              { name: "main", sha: "base2222222222", current: false },
              { name: "feat/review", sha: "aaaaaaa1111111", current: true },
            ],
            defaultBase: "main",
          });
        }
        if (method === rpcMethods.workspaceFsGitRange) {
          return pbGitRange({
            mergeBase: "fork0000000000",
            head: "aaaaaaa1111111",
            baseSha: "base2222222222",
            commits: [
              { sha: "aaaaaaa1111111", subject: "feat: first" },
              { sha: "aaaaaaa0000000", subject: "fix: second" },
            ],
          });
        }
        if (method === rpcMethods.workspaceFsGitMerge) {
          capturedMergeReq = params;
          return pbGitMerge({ mergedSha: "merged88888888", pushed: false });
        }
        return {};
      },
    );
    withRelayClientMock.mockImplementation(async (_target, fn) =>
      fn({ request: relayReq }),
    );

    const ports = createWebReviewPorts();

    // 未通过 → 直接拒绝 notApproved，绝不调用 workspaceFsGitMerge
    const r1 = await ports.merge("rev-unapproved", "squash");
    expect(r1).toEqual({ ok: false, reason: "notApproved" });
    expect(
      relayReq.mock.calls.some(([m]) => m === rpcMethods.workspaceFsGitMerge),
    ).toBe(false);

    // 源分支已前进 → 拒绝 sourceMoved，绝不调用 workspaceFsGitMerge
    relayReq.mockImplementationOnce(async () =>
      pbGitHeads({
        heads: [{ name: "feat/review", sha: "newerhead99999", current: true }],
        defaultBase: "main",
      }),
    );
    const r2 = await ports.merge("rev-moved", "squash");
    expect(r2).toEqual({ ok: false, reason: "sourceMoved" });
    expect(
      relayReq.mock.calls.some(([m]) => m === rpcMethods.workspaceFsGitMerge),
    ).toBe(false);

    // 正常合并（merge 方式）：标题 =「合并审阅：」+ 审阅标题，正文 = commits subject 按行拼
    const r3 = await ports.merge("rev-sync-1", "merge");
    expect(r3).toEqual({ ok: true });
    expect(capturedMergeReq).toMatchObject({
      title: "合并审阅：实现分支审阅",
      body: "feat: first\nfix: second",
    });
  });

  it("4b. 机器宿主版本过旧时合并被拒写明需要升级（hostOutdated），离线仍是 hostUnavailable", async () => {
    installApi();
    const ports = createWebReviewPorts();

    // 取源分支头时对方不认识方法 → 版本过旧
    withRelayClientMock.mockRejectedValueOnce(
      new RelayError(ErrCodeMethodNotFound, "method not found", null),
    );
    const r1 = await ports.merge("rev-sync-1", "squash");
    expect(r1).toMatchObject({ ok: false, reason: "hostOutdated" });

    // 头提交能取到、合并方法不存在 → 同样是版本过旧
    const relayReq = vi.fn(async (method: unknown) => {
      if (method === rpcMethods.workspaceFsGitHeads) {
        return pbGitHeads({
          heads: [
            { name: "main", sha: "base2222222222", current: false },
            { name: "feat/review", sha: "aaaaaaa1111111", current: true },
          ],
          defaultBase: "main",
        });
      }
      if (method === rpcMethods.workspaceFsGitRange) {
        return pbGitRange({
          mergeBase: "fork0000000000",
          head: "aaaaaaa1111111",
          baseSha: "base2222222222",
          commits: [{ sha: "aaaaaaa1111111", subject: "feat: first" }],
        });
      }
      throw new RelayError(ErrCodeMethodNotFound, "method not found", null);
    });
    withRelayClientMock.mockImplementation(async (_target, fn) =>
      fn({ request: relayReq }),
    );
    const r2 = await ports.merge("rev-sync-1", "squash");
    expect(r2).toMatchObject({ ok: false, reason: "hostOutdated" });

    // 对方离线 → 宿主不可用
    withRelayClientMock.mockRejectedValueOnce(
      new RelayError(-1, "peer offline", null),
    );
    const r3 = await ports.merge("rev-sync-1", "squash");
    expect(r3).toMatchObject({ ok: false, reason: "hostUnavailable" });
  });

  it("5. 无陈旧 detailCache：并发共享一次在飞 GET，落定后下次重新拉取新轮次", async () => {
    let getCount = 0;
    let currentRound = 1;
    installApi((path) => {
      if (path === "/v1/reviews/rev-sync-1") {
        getCount += 1;
        return makeReviewDetail({
          review: makeReviewItem({ round: currentRound }),
        });
      }
      return undefined;
    });
    withRelayClientMock.mockImplementation(async (_target, fn) =>
      fn({
        request: async () =>
          pbGitRange({
            mergeBase: "fork0000000000",
            head: "aaaaaaa1111111",
            baseSha: "base2222222222",
            files: [],
          }),
      }),
    );

    const ports = createWebReviewPorts();
    // 并发调用 get + files + deliverables 只发一次 GET /v1/reviews/rev-sync-1
    await Promise.all([
      ports.get("rev-sync-1"),
      ports.files("rev-sync-1", { kind: "all" }),
      ports.deliverables!("rev-sync-1", { kind: "all" }),
    ]);
    expect(getCount).toBe(1);

    // 落定后再调 get，必须重新请求拿到新轮次
    currentRound = 2;
    const next = await ports.get("rev-sync-1");
    expect(getCount).toBe(2);
    expect(next.round).toBe(2);
  });

  it("6. 成功中继应答里的 errorCode/detail 必须抛错；无宿主时 create 带代码抛错不发 POST", async () => {
    let postReviewCalled = false;
    installApi((path, init) => {
      if (path === "/v1/reviews" && init?.method === "POST") {
        postReviewCalled = true;
        return { sync_id: "rev-x", version: 1 };
      }
      if (path === "/v1/workspace/projects/proj-sync-1/machines") {
        return { machines: [] };
      }
      return undefined;
    });

    const ports = createWebReviewPorts();

    // GitFileAt 带 errorCode → 抛错（不返回空文件）
    withRelayClientMock.mockImplementationOnce(async (_target, fn) =>
      fn({
        request: async () =>
          pbGitFileAt({
            exists: false,
            errorCode: "ref_not_found",
            detail: "commit missing",
          }),
      }),
    );
    await expect(
      ports.fileAt!("rev-sync-1", "deadbeef", "a.ts"),
    ).rejects.toThrow("commit missing");

    // ready 时 GitHeads 带 errorCode → 抛错
    withRelayClientMock.mockImplementationOnce(async (_target, fn) =>
      fn({
        request: async () =>
          pbGitHeads({ errorCode: "not_a_repo", detail: "not a git repo" }),
      }),
    );
    await expect(ports.ready("rev-sync-1")).rejects.toThrow("not a git repo");

    // create 带代码但无宿主 → 抛错且不发 POST /v1/reviews
    await expect(
      ports.create({
        projectId: "proj-sync-1",
        code: { source: "feat/x", base: "main" },
        title: "t",
        description: "",
        reviewer: { kind: "me" },
      }),
    ).rejects.toThrow();
    expect(postReviewCalled).toBe(false);
  });

  it("7 & 8. manifest removed→deleted 且增量过滤 unchanged；range=all 使用最新轮次的 base_sha", async () => {
    let rangeBaseUsed = "";
    installApi();
    withRelayClientMock.mockImplementationOnce(async (_target, fn) =>
      fn({
        request: async (_m: unknown, params: { base: string }) => {
          rangeBaseUsed = params.base;
          return pbGitRange({
            mergeBase: "fork000",
            head: "aaaaaaa1111111",
            baseSha: "base2222222222",
            files: [],
          });
        },
      }),
    );

    // 拦截 fetch 读取文本附件
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValue(new Response("hello", { status: 200 }));

    const ports = createWebReviewPorts();

    // 7. 全部视图：removed → deleted
    const allDeliv = await ports.deliverables!("rev-sync-1", { kind: "all" });
    const removedItem = allDeliv.items.find((i) => i.name === "shot.png");
    expect(removedItem?.status).toBe("deleted");
    // 交付说明没有自己的附件：附件只作为各自的卡片出现，不在说明里再列一遍。
    expect(allDeliv.items.length).toBeGreaterThan(0);
    expect(allDeliv.noteAttachments).toEqual([]);
    expect(
      (await ports.get("rev-sync-1")).descriptionAttachments,
    ).toBeUndefined();

    // 7. 增量视图：过滤 unchanged
    const incDeliv = await ports.deliverables!("rev-sync-1", {
      kind: "incremental",
    });
    expect(incDeliv.items.some((i) => i.status === "unchanged")).toBe(false);
    expect(incDeliv.items.map((i) => i.name)).toEqual([
      "shot.png",
      "report.txt",
    ]);

    // 8. range=all 使用最新轮次 base_sha（base2222222222），而非分支名 main
    await ports.files("rev-sync-1", { kind: "all" });
    expect(rangeBaseUsed).toBe("base2222222222");

    fetchSpy.mockRestore();
  });

  it("9 & 10. 未知合并拒绝码抛错；/merged 失败重试一次；/upstream 失败不跳过投递也不变失败", async () => {
    let mergedCalls = 0;
    const deliveredTexts: string[] = [];
    installApi((path, init) => {
      if (path === "/v1/reviews/rev-hosted") {
        return makeReviewDetail({
          review: makeReviewItem({
            sync_id: "rev-hosted",
            host_kind: "server",
          }),
        });
      }
      if (path === "/v1/git/repos/proj-sync-1/heads") {
        return makeHostedHeads();
      }
      if (path.startsWith("/v1/git/repos/proj-sync-1/range")) {
        return makeHostedRange();
      }
      if (
        path === "/v1/git/repos/proj-sync-1/merge" &&
        init?.method === "POST"
      ) {
        return makeHostedMerge({
          upstream: { state: "ok" },
        });
      }
      if (path === "/v1/reviews/rev-hosted/merged" && init?.method === "POST") {
        mergedCalls += 1;
        return {
          sync_id: "rev-hosted",
          version: 70,
          deliveries: [
            {
              role: "origin",
              conversation: "conv-origin-1",
              text: "已合并",
            },
          ],
        };
      }
      if (
        path === "/v1/reviews/rev-hosted/upstream" &&
        init?.method === "POST"
      ) {
        throw new ApiError(500, "upstream record boom", 500);
      }
      return undefined;
    });

    withRelayClientMock.mockImplementation(async (_target, fn) =>
      fn({
        request: async (m: unknown, params: { userText?: string }) => {
          if (m === rpcMethods.runtimeRun && params.userText) {
            deliveredTexts.push(params.userText);
          }
          return {};
        },
      }),
    );

    const ports = createWebReviewPorts();

    // 10b. /upstream 失败不能跳过 deliverAll，也不能把 merge 变成失败
    const okRes = await ports.merge("rev-hosted", "squash");
    expect(okRes.ok).toBe(true);
    expect(deliveredTexts).toEqual(["已合并"]);
    expect(mergedCalls).toBe(1);

    // 9. 未知 errorCode 抛 Error（带 detail），不伪装为 hostUnavailable
    apiMock.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/reviews/rev-hosted") {
        return makeReviewDetail({
          review: makeReviewItem({
            sync_id: "rev-hosted",
            host_kind: "server",
          }),
        });
      }
      if (path === "/v1/git/repos/proj-sync-1/heads") return makeHostedHeads();
      if (path.startsWith("/v1/git/repos/proj-sync-1/range")) {
        return makeHostedRange();
      }
      if (
        path === "/v1/git/repos/proj-sync-1/merge" &&
        init?.method === "POST"
      ) {
        throw new ApiError(500, "git failed", 500, {
          code: "weird_internal_error",
          detail: "unexpected git failure",
        });
      }
      return { items: [] };
    });
    await expect(ports.merge("rev-hosted", "squash")).rejects.toThrow(
      "unexpected git failure",
    );

    // 10a. /merged 失败后自动用同一 merged_sha 重试一次；仍失败则抛明确提示
    let retryMergedCount = 0;
    apiMock.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/reviews/rev-hosted") {
        return makeReviewDetail({
          review: makeReviewItem({
            sync_id: "rev-hosted",
            host_kind: "server",
          }),
        });
      }
      if (path === "/v1/git/repos/proj-sync-1/heads") return makeHostedHeads();
      if (path.startsWith("/v1/git/repos/proj-sync-1/range")) {
        return makeHostedRange();
      }
      if (
        path === "/v1/git/repos/proj-sync-1/merge" &&
        init?.method === "POST"
      ) {
        return makeHostedMerge({ upstream: { state: "none" } });
      }
      if (path === "/v1/reviews/rev-hosted/merged" && init?.method === "POST") {
        retryMergedCount += 1;
        throw new Error("network down");
      }
      return { items: [] };
    });
    await expect(ports.merge("rev-hosted", "squash")).rejects.toThrow(
      /merged|已合并/i,
    );
    expect(retryMergedCount).toBe(2);
  });

  it("11. 投递失败时都先 emit：setReviewer 人已加上，用投递结果说明；resumeWork 抛错", async () => {
    installApi((path, init) => {
      if (
        path === "/v1/reviews/rev-sync-1/reviewers/agent-rev" &&
        init?.method === "PUT"
      ) {
        return {
          sync_id: "rev-sync-1",
          version: 80,
          deliveries: [
            {
              role: "reviewer",
              conversation: "conv-rev-1",
              text: "请审阅",
            },
          ],
        };
      }
      if (path === "/v1/reviews/rev-sync-1/resume" && init?.method === "POST") {
        return {
          sync_id: "rev-sync-1",
          version: 81,
          deliveries: [
            {
              role: "reviewer",
              conversation: "conv-rev-1",
              text: "继续审阅",
            },
          ],
        };
      }
      return undefined;
    });

    withRelayClientMock.mockRejectedValue(
      new RelayError(-1, "peer offline", null),
    );

    const ports = createWebReviewPorts();
    const emitted = vi.fn();
    const unsub = ports.subscribe(emitted);

    await expect(
      ports.setReviewer("rev-sync-1", "agent-rev", true),
    ).resolves.toMatchObject({
      delivery: { state: "failed", error: "peer offline" },
    });
    expect(emitted).toHaveBeenCalledTimes(1);

    await expect(ports.resumeWork("rev-sync-1", "agent-rev")).rejects.toThrow(
      "peer offline",
    );
    expect(emitted).toHaveBeenCalledTimes(2);
    unsub();
  });

  it("11b. 移开审阅者后停止它正在审的会话，并把移开带来的「审阅已通过」消息发给来源会话；被拒绝时不停会话", async () => {
    let removeRefused = false;
    installApi((path, init) => {
      if (
        path === "/v1/reviews/rev-sync-1/reviewers/agent-rev" &&
        init?.method === "DELETE"
      ) {
        if (removeRefused) {
          throw new ApiError(409, "has verdict", 409);
        }
        return {
          sync_id: "rev-sync-1",
          version: 90,
          deliveries: [
            {
              role: "origin",
              conversation: "conv-origin-1",
              device_fingerprint: "fp-mac",
              text: "审阅已通过",
            },
          ],
        };
      }
      return undefined;
    });
    const calls: { method: unknown; params: Record<string, unknown> }[] = [];
    withRelayClientMock.mockImplementation(async (_target, fn) =>
      fn({
        request: async (method: unknown, params: Record<string, unknown>) => {
          calls.push({ method, params });
          return {};
        },
      }),
    );

    const ports = createWebReviewPorts();
    await ports.setReviewer("rev-sync-1", "agent-rev", false);

    expect(calls.filter((c) => c.method === rpcMethods.runtimeAbort)).toEqual([
      {
        method: rpcMethods.runtimeAbort,
        params: { conversationId: "conv-rev-1" },
      },
    ]);
    expect(
      calls
        .filter((c) => c.method === rpcMethods.runtimeRun)
        .map((c) => c.params.userText),
    ).toEqual(["审阅已通过"]);

    calls.length = 0;
    removeRefused = true;
    await expect(
      ports.setReviewer("rev-sync-1", "agent-rev", false),
    ).rejects.toThrow();
    expect(calls).toEqual([]);
  });

  it("11c. 停止被移开审阅者的会话不挡住「审阅已通过」的投递；移开前读详情失败也不影响移开本身", async () => {
    let detailFails = false;
    let deleted = 0;
    installApi((path, init) => {
      if (
        path === "/v1/reviews/rev-sync-1" &&
        (!init?.method || init.method === "GET") &&
        detailFails
      ) {
        throw new ApiError(503, "unavailable", 503);
      }
      if (
        path === "/v1/reviews/rev-sync-1/reviewers/agent-rev" &&
        init?.method === "DELETE"
      ) {
        deleted++;
        return {
          sync_id: "rev-sync-1",
          version: 91,
          deliveries: [
            {
              role: "origin",
              conversation: "conv-origin-1",
              device_fingerprint: "fp-mac",
              text: "审阅已通过",
            },
          ],
        };
      }
      return undefined;
    });
    const sent: string[] = [];
    withRelayClientMock.mockImplementation(async (_target, fn) =>
      fn({
        request: (method: unknown, params: Record<string, unknown>) => {
          // 被移开审阅者所在的机器不回应：停止请求一直挂着。
          if (method === rpcMethods.runtimeAbort) return new Promise(() => {});
          if (method === rpcMethods.runtimeRun)
            sent.push(String(params.userText));
          return Promise.resolve({});
        },
      }),
    );

    const ports = createWebReviewPorts();
    await ports.setReviewer("rev-sync-1", "agent-rev", false);
    expect(sent).toEqual(["审阅已通过"]);

    detailFails = true;
    await expect(
      ports.setReviewer("rev-sync-1", "agent-rev", false),
    ).resolves.toMatchObject({ delivery: { state: "sent" } });
    expect(deleted).toBe(2);
  });

  it("12 & 13. subscribeLive 仅投影变化时回调；排队中的 queuedIds 跟随执行端的队列（别处撤回即移除）", async () => {
    let waiting = false;
    let capturedListener: RelayListener | undefined;
    const leaseRelease = vi.fn();
    acquireRelayClientMock.mockImplementation(
      async (_target: string, listener: RelayListener) => {
        capturedListener = listener;
        return {
          client: { request: vi.fn() },
          ticket: { peerFingerprint: "fp-web" },
          release: leaseRelease,
        };
      },
    );

    installApi((path, init) => {
      if (path === "/v1/agent-sessions/lookup" && init?.method === "POST") {
        return {
          items: [
            {
              conversation_id: "conv-origin-1",
              device_fingerprint: "fp-mac",
              lifecycle_state: "running",
              waiting_for_input: waiting,
              last_message_at: 1700000001000,
            },
          ],
        };
      }
      if (
        path === "/v1/reviews/rev-sync-1/comments" &&
        init?.method === "POST"
      ) {
        return {
          sync_id: "c-q2",
          version: 90,
          deliveries: [
            {
              role: "origin",
              conversation: "conv-origin-1",
              text: "补一条",
              comment_id: "c-q2",
            },
          ],
        };
      }
      if (
        path === "/v1/reviews/rev-sync-1/comments/c-q2" &&
        init?.method === "PATCH"
      ) {
        return { sync_id: "c-q2", version: 91 };
      }
      return undefined;
    });

    withRelayClientMock.mockImplementation(async (_target, fn) =>
      fn({
        request: async (method: unknown) => {
          if (method === rpcMethods.runtimeRun) {
            throw new RelayError(-32603, "busy", null);
          }
          if (method === rpcMethods.runtimeSteer) {
            return pbSteer({
              queuedId: "q-live-1",
              cancellable: true,
              queueRevision: 2n,
            });
          }
          return {};
        },
      }),
    );

    const ports = createWebReviewPorts();

    // 13. 发送后排队，liveSessions 包含 q-live-1
    await ports.comment("rev-sync-1", { body: "补一条" });
    const live1 = await ports.liveSessions!(["conv-origin-1"]);
    expect(live1["conv-origin-1"].queuedIds).toEqual(["q-live-1"]);

    // 别的设备撤回了它：执行端推来的队列里不再有，审阅页随之更新，租约释放
    capturedListener?.onMessageQueue?.({
      conversationId: "conv-origin-1",
      snapshot: {
        hostRunId: "run-1",
        revision: 3,
        queued: [],
        undelivered: [],
      },
    });
    const live2 = await ports.liveSessions!(["conv-origin-1"]);
    expect(live2["conv-origin-1"].queuedIds).toEqual([]);
    expect(leaseRelease).toHaveBeenCalled();

    // 12. subscribeLive 仅在状态投影变化时触发（running → waiting）
    expect(ports.subscribeLive).toBeTypeOf("function");
    const onLiveChange = vi.fn();
    const unsubLive = ports.subscribeLive!(["conv-origin-1"], onLiveChange);
    // 先等初始基线建立
    await new Promise((r) => setTimeout(r, 10));

    // 状态没变：发信号不回调
    for (const fn of signalListeners) fn(AccountChannelMirrorChanged);
    await new Promise((r) => setTimeout(r, 10));
    expect(onLiveChange).not.toHaveBeenCalled();

    // 状态变为 waiting：发信号触发回调
    waiting = true;
    for (const fn of signalListeners) fn(AccountChannelDevicePresence);
    await new Promise((r) => setTimeout(r, 10));
    expect(onLiveChange).toHaveBeenCalledTimes(1);

    unsubLive();
  });

  it("14. 侧栏角标计数计入 agent 等待我回答的审阅（needsMe + deriveWork）", async () => {
    installApi((path, init) => {
      if (path === "/v1/reviews" || path.startsWith("/v1/reviews?")) {
        return makeReviewList([
          makeReviewItem({
            sync_id: "rev-waiting",
            status: "changes",
            needs_me: false,
            origin_conversation: "conv-origin-1",
            origin_agent_sync_id: "agent-coder",
          }),
        ]);
      }
      if (path === "/v1/agent-sessions/lookup" && init?.method === "POST") {
        return {
          items: [
            {
              conversation_id: "conv-origin-1",
              device_fingerprint: "fp-mac",
              lifecycle_state: "running",
              waiting_for_input: true,
              last_message_at: 1700000001000,
            },
          ],
        };
      }
      return undefined;
    });

    const count = await reviewNeedsMeRoster.get();
    expect(count).toBe(1);
  });

  it("14b. 处理完一份审阅后，首页的列表与导航上的数一起变，不留在上一份", async () => {
    let needsMe = true;
    installApi((path, init) => {
      if (path === "/v1/reviews") {
        return makeReviewList([
          makeReviewItem({
            sync_id: "rev-1",
            needs_me: needsMe,
            origin_conversation: "",
            reviewers: [],
          }),
        ]);
      }
      if (path === "/v1/reviews/rev-1/close" && init?.method === "POST") {
        needsMe = false;
        return {};
      }
      return undefined;
    });
    expect(await reviewsNeedingMeRoster.get()).toHaveLength(1);
    expect(await reviewNeedsMeRoster.get()).toBe(1);

    await closeReview("rev-1");
    expect(await reviewNeedsMeRoster.get()).toBe(0);
    expect(await reviewsNeedingMeRoster.get()).toEqual([]);
  });

  it("15. upstream.lastSync.at 取最新 upstream 动态时间；看板里找不到的任务不伪造 stage=todo", async () => {
    installApi((path) => {
      if (path === "/v1/git/repos") {
        return { items: [makeGitRepo()] };
      }
      if (path === "/v1/reviews/rev-sync-1") {
        return makeReviewDetail({
          review: makeReviewItem({
            host_kind: "server",
            upstream_state: "ok",
            updatetime: 1700000099000,
            issue_sync_id: "missing-issue-id",
          }),
          activities: [
            {
              sync_id: "act-up-1",
              review_sync_id: "rev-sync-1",
              kind: "upstream",
              actor_kind: "user",
              at: 1700000050000,
              round: 2,
              ok: true,
            },
          ],
        });
      }
      return undefined;
    });

    const ports = createWebReviewPorts();
    const detail = await ports.get("rev-sync-1");
    expect(detail.upstream?.lastSync?.at).toBe(1700000050000);
    expect(detail.task).toBeUndefined();
  });

  it("batch-1. liveSessions 走单次 POST /v1/agent-sessions/lookup，多 subscribeLive 共享并集请求，失败保留上次状态", async () => {
    let lookupCalls = 0;
    let failLookup = false;
    let lastLookupIds: string[] = [];
    installApi((path, init) => {
      if (path === "/v1/agent-sessions/lookup" && init?.method === "POST") {
        lookupCalls += 1;
        if (failLookup) throw new ApiError(500, "lookup boom", 500);
        const body = JSON.parse(String(init.body)) as {
          conversation_ids: string[];
        };
        lastLookupIds = body.conversation_ids;
        return {
          items: body.conversation_ids.map((id) => ({
            conversation_id: id,
            device_fingerprint: "fp-mac",
            lifecycle_state: "running",
            waiting_for_input: false,
            last_message_at: 1700000001000,
          })),
        };
      }
      return undefined;
    });

    const ports = createWebReviewPorts();
    const map1 = await ports.liveSessions!(["conv-a", "conv-b"]);
    expect(lookupCalls).toBe(1);
    expect(new Set(lastLookupIds)).toEqual(new Set(["conv-a", "conv-b"]));
    expect(map1["conv-a"].state).toBe("running");

    // 失败时保留上次已知状态，不退化成 unknown
    failLookup = true;
    const mapAfterFail = await ports.liveSessions!(["conv-a", "conv-b"]);
    expect(mapAfterFail["conv-a"].state).toBe("running");
    failLookup = false;

    // 多个 subscribeLive 订阅者收到信号时，对并集只发一次 lookup
    const cb1 = vi.fn();
    const cb2 = vi.fn();
    const u1 = ports.subscribeLive!(["conv-a"], cb1);
    const u2 = ports.subscribeLive!(["conv-b"], cb2);
    await new Promise((r) => setTimeout(r, 15));
    lookupCalls = 0;

    for (const fn of signalListeners) fn(AccountChannelMirrorChanged);
    await new Promise((r) => setTimeout(r, 15));
    expect(lookupCalls).toBe(1);
    expect(new Set(lastLookupIds)).toEqual(new Set(["conv-a", "conv-b"]));

    u1();
    u2();
  });

  it("batch-2. emit() 在通知监听者前清掉 inFlightDetail，避免写后刷新拿到写前在飞 GET", async () => {
    let getSeq = 0;
    let resolveFirstGet!: (v: unknown) => void;
    installApi((path, init) => {
      if (path === "/v1/reviews/rev-sync-1") {
        getSeq += 1;
        if (getSeq === 1) {
          return new Promise((r) => {
            resolveFirstGet = r;
          });
        }
        return makeReviewDetail({
          review: makeReviewItem({ round: 3 }),
        });
      }
      if (path === "/v1/reviews/rev-sync-1/close" && init?.method === "POST") {
        return { sync_id: "rev-sync-1", version: 99 };
      }
      return undefined;
    });

    const ports = createWebReviewPorts();
    let refreshedRound = 0;
    const unsub = ports.subscribe(() => {
      void ports.get("rev-sync-1").then((d) => {
        refreshedRound = d.round;
      });
    });

    // 启动第一次在飞 GET（尚挂起）
    const firstPromise = ports.get("rev-sync-1");
    expect(getSeq).toBe(1);

    // 写操作触发 emit() → 监听者立刻发起的新 GET 必须是第 2 次请求（round 3）
    await ports.setClosed("rev-sync-1", true);
    await new Promise((r) => setTimeout(r, 10));
    expect(getSeq).toBe(2);
    expect(refreshedRound).toBe(3);

    resolveFirstGet(makeReviewDetail({ review: makeReviewItem({ round: 1 }) }));
    await firstPromise;
    unsub();
  });

  it("batch-3. incremental diff 检测两轮分叉点变化设置 baseUpdated，探测失败不影响主 diff", async () => {
    installApi();
    withRelayClientMock.mockImplementation(async (_target, fn) =>
      fn({
        request: async (
          _m: unknown,
          params: { base: string; head: string; direct: boolean },
        ) => {
          if (params.direct) {
            return pbGitRange({
              mergeBase: params.base,
              head: params.head,
              files: [{ path: "a.ts", status: "M", added: 1, deleted: 0 }],
            });
          }
          // 两轮各自与基线的 merge_base 不同 → baseUpdated = true
          return pbGitRange({
            mergeBase: params.base === "base0001111111" ? "fork-r1" : "fork-r2",
            head: params.head,
          });
        },
      }),
    );

    const ports = createWebReviewPorts();
    const res = await ports.files("rev-sync-1", { kind: "incremental" });
    expect(res.ok).toBe(true);
    if (res.ok) {
      expect(res.baseUpdated).toBe(true);
    }

    // 额外分叉点比较失败时，主 diff 仍返回 ok: true 且 baseUpdated: false
    const ports2 = createWebReviewPorts();
    withRelayClientMock.mockImplementation(async (_target, fn) =>
      fn({
        request: async (
          _m: unknown,
          params: { base: string; head: string; direct: boolean },
        ) => {
          if (params.direct) {
            return pbGitRange({
              mergeBase: params.base,
              head: params.head,
              files: [{ path: "a.ts", status: "M", added: 1, deleted: 0 }],
            });
          }
          throw new RelayError(-1, "fork check failed", null);
        },
      }),
    );
    const res2 = await ports2.files("rev-sync-1", { kind: "incremental" });
    expect(res2.ok).toBe(true);
    if (res2.ok) {
      expect(res2.baseUpdated).toBe(false);
    }
  });

  it("batch-4. 交付物按共享 classifyDeliverableKind 归类且超过 1 MiB 不拉取正文", async () => {
    const bigSize = 1024 * 1024 + 10;
    installApi((path) => {
      if (path === "/v1/reviews/rev-sync-1") {
        return makeReviewDetail({
          rounds: [
            {
              round: 1,
              at: 1700000001000,
              actor_kind: "agent",
              note: "note",
              attachments: [],
              manifest_diff: [
                {
                  attachment: {
                    id: SHA_ATT_1.slice(0, 12),
                    sha256: SHA_ATT_1,
                    name: "main.go",
                    mime: "application/octet-stream",
                    size: 100,
                    uploaded: true,
                  },
                  change: "added",
                },
                {
                  attachment: {
                    id: SHA_ATT_3.slice(0, 12),
                    sha256: SHA_ATT_3,
                    name: "huge.log",
                    mime: "text/plain",
                    size: bigSize,
                    uploaded: true,
                  },
                  change: "added",
                },
              ],
              checklist: [],
            },
          ],
        });
      }
      return undefined;
    });

    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValue(new Response("package main", { status: 200 }));

    const ports = createWebReviewPorts();
    const deliv = await ports.deliverables!("rev-sync-1", { kind: "all" });
    const goItem = deliv.items.find((i) => i.name === "main.go");
    const logItem = deliv.items.find((i) => i.name === "huge.log");

    expect(goItem?.kind).toBe("text");
    expect(goItem?.modified).toBe("package main");
    expect(logItem?.kind).toBe("text");
    expect(logItem?.modified).toBeUndefined();
    // 只读了 main.go，没拉超过 1 MiB 的 huge.log
    expect(fetchSpy).toHaveBeenCalledTimes(1);

    fetchSpy.mockRestore();
  });

  it("agent 只回复了评论（审阅行的字段都没变）时，同步信号也要触发刷新；数据没变时不触发", async () => {
    let revision = "10.2";
    installApi((path) =>
      path === "/v1/reviews"
        ? makeReviewList([makeReviewItem()], revision)
        : undefined,
    );
    const ports = createWebReviewPorts();
    await ports.list();
    const cb = vi.fn();
    const off = ports.subscribe(cb);

    const signal = async () => {
      const before = apiMock.mock.calls.length;
      for (const fn of [...signalListeners]) fn("sync_version");
      await vi.waitFor(() =>
        expect(apiMock.mock.calls.length).toBeGreaterThan(before),
      );
      await new Promise((r) => setTimeout(r, 0));
    };
    await signal();
    expect(cb).not.toHaveBeenCalled();

    revision = "15.3";
    await signal();
    expect(cb).toHaveBeenCalledTimes(1);
    off();
  });
});

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  ErrCodeMethodNotFound,
  ErrCodeSessionRunning,
  EventToolUseStart,
  rpcMethods,
  type EventFrame,
} from "@agentre-hub/agentre-wire";

import i18n from "@/i18n";
import { ApiError } from "@/lib/api";
import { clearAllLocalDrafts } from "@/lib/localDrafts";
import { RelayError } from "@/lib/relayClient";
import type { RelayListener } from "@/lib/relayClientPool";
import { conversationTarget, machineTarget } from "@/lib/relayTarget";
import { createReadonlyHostingPort } from "@/lib/gitHosting";
import { resetMessageQueues } from "@/lib/messageQueueStore";
import { createWebReviewPorts, resetSentDeliveryKeys } from "@/lib/reviewPorts";
import {
  resetLiveSessionsCache,
  subscribeReviewLiveWaitingChanges,
  toMinimalWorkSummary,
} from "@/lib/reviews";
import {
  makeMirrorRow,
  pbCancelSteer,
  relayClientWithQueue,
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
vi.mock("@/lib/relayClientPool", () => ({
  withRelayClient: (...args: unknown[]) => withRelayClientMock(...args),
  acquireRelayClient: (...args: unknown[]) => acquireRelayClientMock(...args),
  relayClientPool: {
    subscribeSignals: () => () => {},
  },
}));

const fetchDispatchPlanMock = vi.fn();
const dispatchNewConversationMock = vi.fn();
vi.mock("@/lib/dispatch", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/dispatch")>()),
  fetchDispatchPlan: (...args: unknown[]) => fetchDispatchPlanMock(...args),
  dispatchNewConversation: (...args: unknown[]) =>
    dispatchNewConversationMock(...args),
}));

const ensureRelayTicketMock = vi.fn();
vi.mock("@/lib/relayTicket", () => ({
  ensureRelayTicket: (...args: unknown[]) => ensureRelayTicketMock(...args),
  browserDisplayName: () => "Test Browser",
}));

const SAMPLE_REVIEW_ITEM = {
  sync_id: "rev-1",
  short_id: "rev1",
  project_sync_id: "proj-1",
  title: "实现审阅模块",
  source_branch: "feat/review",
  base_branch: "main",
  has_code: true,
  origin_kind: "agent",
  origin_agent_sync_id: "agent-1",
  origin_conversation: "conv-origin-1",
  origin_title: "写审阅",
  origin_device_fingerprint: "fp-mac",
  reviewers: [
    { kind: "user" },
    {
      kind: "agent",
      agent_sync_id: "agent-2",
      conversation: "conv-rev-2",
      device_fingerprint: "fp-mac",
      verdict: "",
      verdict_round: 0,
    },
  ],
  human_verdict: "",
  human_verdict_round: 0,
  host_kind: "machine",
  host_device_fingerprint: "fp-mac",
  host_path: "/Users/dev/repo",
  issue_sync_id: "issue-1",
  status: "pending",
  round: 1,
  head_sha: "aaaaaaa1111111",
  approved_head: "",
  merged_sha: "",
  merge_method: "",
  upstream_state: "",
  upstream_error: "",
  createtime: 1700000000000,
  updatetime: 1700000005000,
  needs_me: true,
  unresolved_count: 2,
  draft_count: 0,
  unseen_count: 1,
  attachment_count: 1,
  checklist_count: 2,
};

const SAMPLE_DETAIL_RESP = {
  review: SAMPLE_REVIEW_ITEM,
  rounds: [
    {
      round: 1,
      at: 1700000000000,
      actor_kind: "agent",
      actor_agent_sync_id: "agent-1",
      note: "第一轮交付说明",
      attachments: [
        {
          id: "att1",
          sha256: "a".repeat(64),
          name: "report.md",
          mime: "text/markdown",
          size: 120,
          uploaded: true,
        },
      ],
      manifest_diff: [
        {
          attachment: {
            id: "att1",
            sha256: "a".repeat(64),
            name: "report.md",
            mime: "text/markdown",
            size: 120,
            uploaded: true,
          },
          change: "added",
        },
      ],
      checklist: [],
      head_sha: "aaaaaaa1111111",
      base_sha: "bbbbbbb2222222",
      commits: [{ sha: "aaaaaaa1111111", subject: "feat: review" }],
    },
  ],
  checklist: [],
  activities: [
    {
      sync_id: "act-1",
      review_sync_id: "rev-1",
      kind: "created",
      actor_kind: "agent",
      actor_agent_sync_id: "agent-1",
      at: 1700000000000,
      round: 1,
    },
  ],
  plain_comments: [],
  threads: [],
};

const SAMPLE_PROJECTS = [
  {
    sync_id: "proj-1",
    name: "Agentre",
    icon: "Folder",
    color: "#3b82f6",
    parent_sync_id: "",
    sort_order: 0,
    configured: true,
    members: [],
    default_device_fingerprint: "fp-mac",
  },
];

const SAMPLE_AGENTS = [
  {
    sync_id: "agent-1",
    name: "Coder",
    avatar_color: "#2563eb",
    avatar_icon: "Bot",
  },
  {
    sync_id: "agent-2",
    name: "Reviewer",
    avatar_color: "#16a34a",
    avatar_icon: "Shield",
  },
];

const SAMPLE_DEVICES = [
  {
    id: 1,
    name: "MacBook-Pro",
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

function installBaseApi(
  override?: (path: string, init?: RequestInit) => unknown,
) {
  apiMock.mockImplementation(async (path: string, init?: RequestInit) => {
    if (override) {
      const out = await override(path, init);
      if (out !== undefined) return out;
    }
    if (path === "/v1/workspace/projects") return { projects: SAMPLE_PROJECTS };
    if (path === "/v1/workspace/agents") return { agents: SAMPLE_AGENTS };
    if (path === "/v1/devices") return { devices: SAMPLE_DEVICES };
    if (path === "/v1/git/repos") return { items: [] };
    if (path === "/v1/workspace/issues") return { issues: [], labels: [] };
    if (path === "/v1/reviews") {
      return {
        items: [SAMPLE_REVIEW_ITEM],
        status_counts: { pending: 1 },
        needs_me_count: 1,
        open_count: 1,
      };
    }
    if (path === "/v1/reviews/rev-1") return SAMPLE_DETAIL_RESP;
    throw new Error(`unexpected api call: ${init?.method ?? "GET"} ${path}`);
  });
}

describe("createWebReviewPorts", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    acquireRelayClientMock.mockResolvedValue({
      client: { request: vi.fn() },
      ticket: { peerFingerprint: "fp-web" },
      release: vi.fn(),
    });
    sessionStorage.clear();
    resetSentDeliveryKeys();
    resetMessageQueues();
    resetLiveSessionsCache();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("映射视图：不带本地编号，非空 origin_conversation 强制显示为 session，upstream 使用 parseUpstreamReason", async () => {
    installBaseApi((path) => {
      if (path === "/v1/git/repos") {
        return {
          items: [
            {
              project_sync_id: "proj-1",
              url: "https://git.example.com/proj-1.git",
              upstream_url: "https://github.com/org/repo.git",
              upstream_token_set: true,
              default_branch: "main",
              size_bytes: 1024,
              quota_bytes: 1024 * 1024,
              last_sync_at: 1700000009000,
              last_sync_ok: false,
              last_sync_error: "auth_failed: bad token",
              empty: false,
              enabled: true,
            },
          ],
        };
      }
      if (path === "/v1/reviews/rev-1") {
        return {
          ...SAMPLE_DETAIL_RESP,
          review: {
            ...SAMPLE_REVIEW_ITEM,
            host_kind: "server",
            upstream_state: "failed",
            upstream_error: "auth_failed: bad token",
          },
        };
      }
      return undefined;
    });

    const ports = createWebReviewPorts();
    const detail = await ports.get("rev-1");

    expect(detail.number).toBeUndefined();
    expect(detail.origin.kind).toBe("session");
    if (detail.origin.kind === "session") {
      expect(detail.origin.sessionId).toBe("conv-origin-1");
      expect(detail.origin.conversation).toBe("conv-origin-1");
      expect(detail.origin.device).toBe("1");
    }
    const list = await ports.list();
    expect(list[0].origin.kind).toBe("session");
    if (list[0].origin.kind === "session") {
      expect(list[0].origin.device).toBe("1");
    }
    expect(detail.host).toEqual({ kind: "server", online: true });
    expect(detail.upstream).toEqual({
      url: "https://github.com/org/repo.git",
      lastSync: {
        ok: false,
        at: 1700000005000,
        code: "authFailed",
        reason: "bad token",
      },
    });
  });

  it("来源会话 origin 按设备指纹解析设备 id；机器宿主缺来源指纹时回退宿主设备，托管或无宿主省略 device", async () => {
    installBaseApi((path) => {
      if (path === "/v1/reviews/rev-unknown-fp") {
        return {
          ...SAMPLE_DETAIL_RESP,
          review: {
            ...SAMPLE_REVIEW_ITEM,
            sync_id: "rev-unknown-fp",
            origin_device_fingerprint: "fp-unknown",
          },
        };
      }
      if (path === "/v1/reviews/rev-legacy-machine") {
        const { origin_device_fingerprint: _fingerprint, ...rest } =
          SAMPLE_REVIEW_ITEM;
        return {
          ...SAMPLE_DETAIL_RESP,
          review: {
            ...rest,
            sync_id: "rev-legacy-machine",
            host_kind: "machine",
            host_device_fingerprint: "fp-mac",
          },
        };
      }
      if (path === "/v1/reviews/rev-hosted-no-fp") {
        const { origin_device_fingerprint: _fingerprint, ...rest } =
          SAMPLE_REVIEW_ITEM;
        return {
          ...SAMPLE_DETAIL_RESP,
          review: {
            ...rest,
            sync_id: "rev-hosted-no-fp",
            host_kind: "server",
            host_device_fingerprint: "fp-mac",
          },
        };
      }
      if (path === "/v1/reviews/rev-no-host-no-fp") {
        const {
          origin_device_fingerprint: _fingerprint,
          host_kind: _hostKind,
          host_device_fingerprint: _hostFp,
          ...rest
        } = SAMPLE_REVIEW_ITEM;
        return {
          ...SAMPLE_DETAIL_RESP,
          review: { ...rest, sync_id: "rev-no-host-no-fp", has_code: false },
        };
      }
      return undefined;
    });

    const ports = createWebReviewPorts();
    const unknown = await ports.get("rev-unknown-fp");
    expect(unknown.origin.kind).toBe("session");
    if (unknown.origin.kind === "session") {
      expect("device" in unknown.origin).toBe(false);
    }
    const legacyMachine = await ports.get("rev-legacy-machine");
    expect(legacyMachine.origin.kind).toBe("session");
    if (legacyMachine.origin.kind === "session") {
      expect(legacyMachine.origin.device).toBe("1");
    }
    const hostedNoFp = await ports.get("rev-hosted-no-fp");
    expect(hostedNoFp.origin.kind).toBe("session");
    if (hostedNoFp.origin.kind === "session") {
      expect("device" in hostedNoFp.origin).toBe(false);
    }
    const noHostNoFp = await ports.get("rev-no-host-no-fp");
    expect(noHostNoFp.origin.kind).toBe("session");
    if (noHostNoFp.origin.kind === "session") {
      expect("device" in noHostNoFp.origin).toBe(false);
    }
  });

  it("toMinimalWorkSummary 有设备名单时给来源会话补上设备 id（含机器宿主回退），没有时省略", () => {
    const devices = new Map([["fp-mac", { id: 7 }]]);
    const withDevice = toMinimalWorkSummary(SAMPLE_REVIEW_ITEM, devices);
    expect(withDevice.origin.kind).toBe("session");
    if (withDevice.origin.kind === "session") {
      expect(withDevice.origin.device).toBe("7");
    }
    const { origin_device_fingerprint: _fp, ...legacyMachineItem } =
      SAMPLE_REVIEW_ITEM;
    const legacySummary = toMinimalWorkSummary(legacyMachineItem, devices);
    expect(legacySummary.origin.kind).toBe("session");
    if (legacySummary.origin.kind === "session") {
      expect(legacySummary.origin.device).toBe("7");
    }
    const hostedSummary = toMinimalWorkSummary(
      { ...legacyMachineItem, host_kind: "server" },
      devices,
    );
    expect(hostedSummary.origin.kind).toBe("session");
    if (hostedSummary.origin.kind === "session") {
      expect("device" in hostedSummary.origin).toBe(false);
    }
    const without = toMinimalWorkSummary(SAMPLE_REVIEW_ITEM);
    expect(without.origin.kind).toBe("session");
    if (without.origin.kind === "session") {
      expect("device" in without.origin).toBe(false);
    }
  });

  it("宿主分流与错误分类：托管走 HTTP，机器走中继，区分 offline / outdated / hosting / missing", async () => {
    installBaseApi((path) => {
      if (path.startsWith("/v1/git/repos/proj-1/range")) {
        return {
          merge_base: "bbbbbbb2222222",
          head: "aaaaaaa1111111",
          base_sha: "bbbbbbb2222222",
          files: [
            {
              path: "src/app.ts",
              status: "M",
              added: 10,
              deleted: 2,
              binary: false,
            },
          ],
          commits: [],
          truncated: false,
        };
      }
      if (path === "/v1/reviews/rev-hosted") {
        return {
          ...SAMPLE_DETAIL_RESP,
          review: {
            ...SAMPLE_REVIEW_ITEM,
            sync_id: "rev-hosted",
            host_kind: "server",
          },
        };
      }
      return undefined;
    });

    const ports = createWebReviewPorts();

    // 1. 托管审阅走 /v1/git/repos/:project/range
    const hostedFiles = await ports.files("rev-hosted", { kind: "all" });
    expect(hostedFiles.ok).toBe(true);
    if (hostedFiles.ok) {
      expect(hostedFiles.files[0].path).toBe("src/app.ts");
      expect(hostedFiles.files[0].status).toBe("modified");
    }
    expect(withRelayClientMock).not.toHaveBeenCalled();

    // 2. 机器宿主：方法不存在 → outdated
    withRelayClientMock.mockImplementationOnce(async (_target, fn) =>
      fn({
        request: async () => {
          throw new RelayError(ErrCodeMethodNotFound, "method not found", null);
        },
      }),
    );
    const outdated = await ports.files("rev-1", { kind: "all" });
    expect(outdated.ok).toBe(false);
    if (!outdated.ok) {
      expect(outdated.reason).toBe("outdated");
    }

    // 3. 机器宿主：断连 → offline
    withRelayClientMock.mockRejectedValueOnce(
      new RelayError(-1, "relay disconnected", null),
    );
    const offline = await ports.files("rev-1", { kind: "all" });
    expect(offline.ok).toBe(false);
    if (!offline.ok) {
      expect(offline.reason).toBe("offline");
    }

    // 4. 机器宿主：仓库不存在 → missing
    withRelayClientMock.mockImplementationOnce(async (_target, fn) =>
      fn({
        request: async () => ({
          errorCode: "not_a_repo",
          detail: "not a git repository",
        }),
      }),
    );
    const missing = await ports.files("rev-1", { kind: "all" });
    expect(missing.ok).toBe(false);
    if (!missing.ok) {
      expect(missing.reason).toBe("missing");
    }
  });

  it("投递：单收件人排队时回写 delivered_conversation + delivered_queue_id；多收件人不回写；页面刷新后不重发", async () => {
    const patchCalls: { path: string; body: unknown }[] = [];
    installBaseApi((path, init) => {
      if (path === "/v1/reviews/rev-1/comments" && init?.method === "POST") {
        const body = JSON.parse(String(init.body));
        if (body.body === "single") {
          return {
            sync_id: "c-1",
            version: 11,
            deliveries: [
              {
                role: "origin",
                conversation: "conv-origin-1",
                device_fingerprint: "fp-mac",
                agent_sync_id: "agent-1",
                project_sync_id: "proj-1",
                text: "请改一下",
                comment_id: "c-1",
              },
            ],
          };
        }
        return {
          sync_id: "c-2",
          version: 12,
          deliveries: [
            {
              role: "origin",
              conversation: "conv-origin-1",
              device_fingerprint: "fp-mac",
              agent_sync_id: "agent-1",
              project_sync_id: "proj-1",
              text: "请两位看",
              comment_id: "c-2",
            },
            {
              role: "reviewer",
              conversation: "conv-rev-2",
              device_fingerprint: "fp-mac",
              agent_sync_id: "agent-2",
              project_sync_id: "proj-1",
              text: "请两位看",
              comment_id: "c-2",
            },
          ],
        };
      }
      if (
        path.startsWith("/v1/reviews/rev-1/comments/") &&
        init?.method === "PATCH"
      ) {
        patchCalls.push({ path, body: JSON.parse(String(init.body)) });
        return { sync_id: "c-1", version: 13 };
      }
      return undefined;
    });

    // runtimeRun 报正忙，回落 runtimeSteer 排队
    const relayReq = vi.fn(async (method: unknown) => {
      if (method === rpcMethods.runtimeRun) {
        throw new RelayError(-32603, "turn in flight", null);
      }
      if (method === rpcMethods.runtimeSteer) {
        return { queuedId: "q-99", cancellable: true };
      }
      return {};
    });
    withRelayClientMock.mockImplementation(async (_target, fn) =>
      fn({ request: relayReq }),
    );

    const ports = createWebReviewPorts();

    // 单收件人排队：必须 PATCH 记录 delivered_conversation + delivered_queue_id
    const res1 = await ports.comment("rev-1", { body: "single" });
    expect(res1?.delivery?.state).toBe("queued");
    expect(patchCalls).toEqual([
      {
        path: "/v1/reviews/rev-1/comments/c-1",
        body: {
          delivered_conversation: "conv-origin-1",
          delivered_queue_id: "q-99",
        },
      },
    ]);

    // 多收件人排队：禁止 PATCH 记录队列信息（否则撤回只撤一条）
    patchCalls.length = 0;
    const res2 = await ports.comment("rev-1", { body: "multi" });
    expect(res2?.delivery?.state).toBe("queued");
    expect(patchCalls).toEqual([]);

    // 模拟刷新（新建 ports 实例）后收到同 version 的 delivery 不重复发送
    relayReq.mockClear();
    const portsAfterReload = createWebReviewPorts();
    await portsAfterReload.comment("rev-1", { body: "single" });
    expect(relayReq).not.toHaveBeenCalled();
  });

  it("只写了行评论也能点「评论」：连同没提交的行评论一起发出，正文可以为空", async () => {
    const bodies: Record<string, unknown>[] = [];
    installBaseApi((path, init) => {
      if (path === "/v1/reviews/rev-1/comments" && init?.method === "POST") {
        bodies.push(JSON.parse(String(init.body)));
        return { sync_id: "c-1", version: 3, deliveries: [] };
      }
      return undefined;
    });
    const ports = createWebReviewPorts();
    expect(ports.commentPublishesDrafts).toBe(true);

    await ports.comment("rev-1", { body: "", publishDrafts: true });
    await ports.comment("rev-1", { body: "普通评论" });

    expect(bodies[0]).toMatchObject({ body: "", publish_drafts: true });
    expect(bodies[1]).not.toHaveProperty("publish_drafts");
  });

  it("失败按本站的分类说明原因，原文留给详情", () => {
    const failure = createWebReviewPorts().describeFailure?.(
      new TypeError("Failed to fetch"),
      "回复没发出去",
    );
    expect(failure?.message).toContain("回复没发出去");
    expect(failure?.message).not.toContain("Failed to fetch");
    expect(failure?.detail).toContain("Failed to fetch");
  });

  it("没发出去的内容存在本机，登出时一起清掉", () => {
    const ports = createWebReviewPorts();
    ports.saveInputDraft?.("review:rev-1:submit", { body: "写了一半" });
    expect(
      createWebReviewPorts().loadInputDraft?.("review:rev-1:submit"),
    ).toEqual({ body: "写了一半" });

    clearAllLocalDrafts();
    expect(ports.loadInputDraft?.("review:rev-1:submit")).toBeUndefined();
  });

  it("全部认可：跳过本轮已移除的条目，按生效标记判断（与桌面端一致）", async () => {
    const marked: string[] = [];
    installBaseApi((path, init) => {
      if (path === "/v1/reviews/rev-1") {
        return {
          ...SAMPLE_DETAIL_RESP,
          checklist: [
            { item: { id: "1-1", title: "新完成", state: "done" } },
            {
              item: { id: "1-2", title: "上一轮有、本轮已移除", state: "done" },
              change: "removed",
            },
            {
              item: { id: "1-3", title: "已发布认可被草稿清除", state: "done" },
              published_mark: "approved",
              draft_mark: "",
              effective_mark: "",
            },
            {
              item: { id: "1-4", title: "已认可", state: "done" },
              published_mark: "approved",
              effective_mark: "approved",
            },
          ],
        };
      }
      if (
        path.startsWith("/v1/reviews/rev-1/marks/") &&
        init?.method === "PUT"
      ) {
        if (path.endsWith("/1-2")) throw new Error("item not in latest round");
        marked.push(decodeURIComponent(path.split("/").pop() ?? ""));
        return { sync_id: "rev-1", version: 30 };
      }
      return undefined;
    });

    await createWebReviewPorts().approveAllChecklist!("rev-1");
    expect(marked).toEqual(["1-1", "1-3"]);
  });

  it("投递：agentred 以 -32016（会话运行中）拒绝 runtimeRun 时同样回落 runtimeSteer 排队", async () => {
    installBaseApi((path, init) => {
      if (path === "/v1/reviews/rev-1/comments" && init?.method === "POST") {
        return {
          sync_id: "c-1",
          version: 21,
          deliveries: [
            {
              role: "origin",
              conversation: "conv-origin-1",
              device_fingerprint: "fp-box",
              agent_sync_id: "agent-1",
              project_sync_id: "proj-1",
              text: "请改一下",
              comment_id: "c-1",
            },
          ],
        };
      }
      if (
        path.startsWith("/v1/reviews/rev-1/comments/") &&
        init?.method === "PATCH"
      ) {
        return { sync_id: "c-1", version: 22 };
      }
      return undefined;
    });
    const relayReq = vi.fn(async (method: unknown) => {
      if (method === rpcMethods.runtimeRun) {
        throw new RelayError(ErrCodeSessionRunning, "session running", null);
      }
      if (method === rpcMethods.runtimeSteer) {
        return { queuedId: "q-7", cancellable: true };
      }
      return {};
    });
    withRelayClientMock.mockImplementation(async (_target, fn) =>
      fn({ request: relayReq }),
    );

    const res = await createWebReviewPorts().comment("rev-1", {
      body: "busy box",
    });
    expect(res?.delivery?.state).toBe("queued");
    expect(relayReq).toHaveBeenCalledWith(
      rpcMethods.runtimeSteer,
      expect.objectContaining({
        conversationId: "conv-origin-1",
        sourceDeviceName: "Test Browser",
      }),
    );
  });

  it("投递新会话：调用 dispatchNewSession 并 PATCH 关联会话；投递失败保留写操作且不静默重试", async () => {
    const patches: unknown[] = [];
    installBaseApi((path, init) => {
      if (path === "/v1/reviews/rev-1/submit" && init?.method === "POST") {
        return {
          sync_id: "rev-1",
          version: 21,
          deliveries: [
            {
              role: "origin",
              conversation: "",
              agent_sync_id: "agent-1",
              project_sync_id: "proj-1",
              text: "请按意见修改",
            },
          ],
        };
      }
      if (path === "/v1/reviews/rev-1" && init?.method === "PATCH") {
        patches.push(JSON.parse(String(init.body)));
        return { sync_id: "rev-1", version: 22 };
      }
      return undefined;
    });

    fetchDispatchPlanMock.mockResolvedValueOnce({
      chosen: { device_fingerprint: "fp-mac", device_name: "开发机" },
    });
    ensureRelayTicketMock.mockResolvedValueOnce({ peerFingerprint: "fp-web" });
    dispatchNewConversationMock.mockResolvedValueOnce({
      conversationId: "conv-new-1",
      deviceFingerprint: "fp-mac",
      title: "请按意见修改",
    });

    const ports = createWebReviewPorts();
    const ok = await ports.submit("rev-1", {
      verdict: "changes",
      summary: "改一下",
      fixAgentId: "agent-1",
      viewedRound: 1,
    });
    expect(ok?.delivery?.state).toBe("sent");
    expect(patches).toEqual([
      {
        role: "origin",
        agent_sync_id: "agent-1",
        conversation: "conv-new-1",
        device_fingerprint: "fp-mac",
        origin_title: "请按意见修改",
      },
    ]);

    // 失败时不重试，返回 failed
    resetSentDeliveryKeys();
    resetMessageQueues();
    sessionStorage.clear();
    fetchDispatchPlanMock.mockRejectedValueOnce(new Error("no online device"));
    const failed = await ports.submit("rev-1", {
      verdict: "changes",
      summary: "再改一下",
      fixAgentId: "agent-1",
      viewedRound: 1,
    });
    expect(failed?.delivery?.state).toBe("failed");
    expect(fetchDispatchPlanMock).toHaveBeenCalledTimes(2);
  });

  it("合并收敛：机器宿主 /merged 失败后自动重试并收敛；托管合并调 /merge + /merged + /upstream", async () => {
    let mergedAttempts = 0;
    const upstreamBodies: unknown[] = [];
    installBaseApi((path, init) => {
      if (path === "/v1/reviews/rev-1") {
        return {
          ...SAMPLE_DETAIL_RESP,
          review: {
            ...SAMPLE_REVIEW_ITEM,
            status: "approved",
            approved_head: "aaaaaaa1111111",
          },
        };
      }
      if (path === "/v1/reviews/rev-1/merged" && init?.method === "POST") {
        mergedAttempts += 1;
        if (mergedAttempts === 1) {
          throw new ApiError(500, "temporary db error", 500);
        }
        return { sync_id: "rev-1", version: 30 };
      }
      if (path === "/v1/reviews/rev-hosted") {
        return {
          ...SAMPLE_DETAIL_RESP,
          review: {
            ...SAMPLE_REVIEW_ITEM,
            sync_id: "rev-hosted",
            host_kind: "server",
            status: "approved",
            approved_head: "aaaaaaa1111111",
          },
        };
      }
      if (path === "/v1/git/repos/proj-1/heads") {
        return {
          heads: [
            { name: "main", sha: "bbbbbbb2222222", current: false },
            { name: "feat/review", sha: "aaaaaaa1111111", current: true },
          ],
          default_base: "main",
        };
      }
      if (path.startsWith("/v1/git/repos/proj-1/range")) {
        return {
          merge_base: "bbbbbbb2222222",
          head: "aaaaaaa1111111",
          base_sha: "bbbbbbb2222222",
          files: [],
          commits: [{ sha: "aaaaaaa1111111", subject: "feat: review" }],
          truncated: false,
        };
      }
      if (path === "/v1/git/repos/proj-1/merge" && init?.method === "POST") {
        return {
          merged_sha: "ccccccc3333333",
          pushed: false,
          upstream: {
            state: "failed",
            code: "diverged",
            detail: "non-fast-forward",
          },
        };
      }
      if (path === "/v1/reviews/rev-hosted/merged" && init?.method === "POST") {
        return { sync_id: "rev-hosted", version: 31 };
      }
      if (
        path === "/v1/reviews/rev-hosted/upstream" &&
        init?.method === "POST"
      ) {
        upstreamBodies.push(JSON.parse(String(init.body)));
        return { sync_id: "rev-hosted", version: 32 };
      }
      return undefined;
    });

    withRelayClientMock.mockImplementation(async (_target, fn) =>
      fn({
        request: async (method: unknown) => {
          if (method === rpcMethods.workspaceFsGitHeads) {
            return {
              heads: [
                { name: "main", sha: "bbbbbbb2222222", current: false },
                { name: "feat/review", sha: "aaaaaaa1111111", current: true },
              ],
              defaultBase: "main",
            };
          }
          if (method === rpcMethods.workspaceFsGitRange) {
            return {
              mergeBase: "bbbbbbb2222222",
              head: "aaaaaaa1111111",
              baseSha: "bbbbbbb2222222",
              files: [],
              commits: [{ sha: "aaaaaaa1111111", subject: "feat: review" }],
            };
          }
          if (method === rpcMethods.workspaceFsGitMerge) {
            return { mergedSha: "ddddddd4444444", pushed: false };
          }
          return {};
        },
      }),
    );

    const ports = createWebReviewPorts();
    // 第一次 /merged 失败后内部自动重试一次收敛成功
    const retryRes = await ports.merge("rev-1", "squash");
    expect(retryRes).toEqual({ ok: true });
    expect(mergedAttempts).toBe(2);

    // 托管合并
    const hostedRes = await ports.merge("rev-hosted", "merge");
    expect(hostedRes).toEqual({
      ok: true,
      upstream: { ok: false, code: "diverged", reason: "non-fast-forward" },
    });
    expect(upstreamBodies).toEqual([
      { ok: false, reason: "diverged: non-fast-forward" },
    ]);
  });

  it("ready：向宿主取最新分支头与提交，base_sha 传基线分支当前头而非 merge_base", async () => {
    let readyBody: unknown = null;
    installBaseApi((path, init) => {
      if (path === "/v1/reviews/rev-1/ready" && init?.method === "POST") {
        readyBody = JSON.parse(String(init.body));
        return { sync_id: "rev-1", version: 40 };
      }
      return undefined;
    });

    withRelayClientMock.mockImplementation(async (_target, fn) =>
      fn({
        request: async (method: unknown) => {
          if (method === rpcMethods.workspaceFsGitHeads) {
            return {
              heads: [
                { name: "main", sha: "basehead9999999", current: false },
                { name: "feat/review", sha: "newhead8888888", current: true },
              ],
              defaultBase: "main",
            };
          }
          if (method === rpcMethods.workspaceFsGitRange) {
            return {
              mergeBase: "forkpoint1111111",
              head: "newhead8888888",
              baseSha: "basehead9999999",
              files: [],
              commits: [{ sha: "newhead8888888", subject: "fix: review" }],
            };
          }
          return {};
        },
      }),
    );

    const ports = createWebReviewPorts();
    await ports.ready("rev-1");

    expect(readyBody).toEqual({
      head_sha: "newhead8888888",
      base_sha: "basehead9999999",
      commits: [{ sha: "newhead8888888", subject: "fix: review" }],
    });
  });

  it("liveSessions：机器离线返回 unknown，在线映射 running / waiting / idle", async () => {
    installBaseApi((path, init) => {
      if (path === "/v1/devices") {
        return {
          devices: [
            SAMPLE_DEVICES[0],
            { ...SAMPLE_DEVICES[0], fingerprint: "fp-off", online: false },
          ],
        };
      }
      if (path === "/v1/agent-sessions/lookup" && init?.method === "POST") {
        return {
          items: [
            {
              conversation_id: "conv-run",
              device_fingerprint: "fp-mac",
              lifecycle_state: "running",
              waiting_for_input: false,
              last_message_at: 1700000001000,
            },
            {
              conversation_id: "conv-off",
              device_fingerprint: "fp-off",
              lifecycle_state: "running",
              waiting_for_input: false,
              last_message_at: 1700000001000,
            },
          ],
        };
      }
      return undefined;
    });

    const ports = createWebReviewPorts();
    const map = await ports.liveSessions!(["conv-run", "conv-off"]);
    expect(map["conv-run"].state).toBe("running");
    expect(map["conv-off"].state).toBe("unknown");
  });

  it("项目托管只读端口：readonly=true 且正确映射启用与停用态", async () => {
    installBaseApi((path) => {
      if (path === "/v1/git/repos") {
        return {
          items: [
            {
              project_sync_id: "proj-1",
              url: "https://git.example.com/proj-1.git",
              upstream_url: "https://github.com/org/repo.git",
              upstream_token_set: true,
              default_branch: "main",
              size_bytes: 2048,
              quota_bytes: 5000,
              last_sync_at: 1700000001000,
              last_sync_ok: true,
              last_sync_error: "",
              empty: false,
              enabled: true,
            },
          ],
        };
      }
      return undefined;
    });

    const hosting = createReadonlyHostingPort();
    expect(hosting.readonly).toBe(true);
    const enabled = await hosting.load("proj-1");
    expect(enabled.state).toBe("enabled");
    if (enabled.state === "enabled") {
      expect(enabled.repoUrl).toBe("https://git.example.com/proj-1.git");
      expect(enabled.tokenSet).toBe(true);
      expect(enabled.usage).toEqual({ bytes: 2048, quotaBytes: 5000 });
    }

    const disabled = await hosting.load("proj-other");
    expect(disabled).toEqual({ state: "disabled", repoUrl: "" });
  });

  it("撤回：取消排队成功后删除评论；已被取走时拒绝且不删除", async () => {
    const deleted: string[] = [];
    installBaseApi((path, init) => {
      if (path === "/v1/reviews/rev-1") {
        return {
          ...SAMPLE_DETAIL_RESP,
          plain_comments: [
            {
              sync_id: "c-queued",
              review_sync_id: "rev-1",
              actor_kind: "user",
              body: "先别改了",
              delivered_conversation: "conv-origin-1",
              delivered_queue_id: "q-1",
              createtime: 1700000002000,
            },
          ],
        };
      }
      if (
        path === "/v1/reviews/rev-1/comments/c-queued" &&
        init?.method === "DELETE"
      ) {
        deleted.push(path);
        return { sync_id: "c-queued", version: 50 };
      }
      return undefined;
    });

    // 1. 已被取走 → 报错且不 DELETE
    withRelayClientMock.mockImplementationOnce(async (_target, fn) =>
      fn(relayClientWithQueue(["q-1"], () => pbCancelSteer({ removed: [] }))),
    );
    const ports = createWebReviewPorts();
    await expect(ports.withdraw("rev-1", "c-queued")).rejects.toThrow();
    expect(deleted).toEqual([]);

    // 2. 成功取消排队 → DELETE 并返回原文
    withRelayClientMock.mockImplementationOnce(async (_target, fn) =>
      fn(
        relayClientWithQueue(["q-1"], () =>
          pbCancelSteer({ removed: ["q-1"] }),
        ),
      ),
    );
    const restored = await ports.withdraw("rev-1", "c-queued");
    expect(deleted).toEqual(["/v1/reviews/rev-1/comments/c-queued"]);
    expect(restored).toEqual({ body: "先别改了" });
  });

  it("别的界面排进去的评论：队列还列着它就显示「排队中」，送达后随之更新", async () => {
    installBaseApi((path) => {
      if (path === "/v1/reviews/rev-1") {
        return {
          ...SAMPLE_DETAIL_RESP,
          plain_comments: [
            {
              sync_id: "c-queued",
              review_sync_id: "rev-1",
              actor_kind: "user",
              body: "在桌面端写的",
              delivered_conversation: "conv-origin-1",
              delivered_queue_id: "q-other",
              createtime: 1700000002000,
            },
          ],
        };
      }
      if (path === "/v1/agent-sessions/lookup") {
        return {
          items: [
            makeMirrorRow({
              conversation_id: "conv-origin-1",
              lifecycle_state: "running",
            }),
          ],
        };
      }
      return undefined;
    });
    let listener: RelayListener = {};
    acquireRelayClientMock.mockImplementation(
      async (_target: string, l?: RelayListener) => {
        if (l?.onMessageQueue) listener = l;
        return {
          client: {
            state: "connected",
            request: async () => ({ sessions: [] }),
            attach: async () => ({ latestSeq: 0 }),
          },
          ticket: { peerFingerprint: "fp-web" },
          release: vi.fn(),
        };
      },
    );
    const push = (revision: number, ...queued: string[]) =>
      listener.onMessageQueue?.({
        conversationId: "conv-origin-1",
        snapshot: {
          hostRunId: "run-1",
          revision,
          queued: queued.map((id) => ({
            id,
            text: id,
            imageCount: 0,
            source: {},
            mode: "insert",
            state: "waiting_step",
            cancellable: true,
            canSendNow: true,
            canSwitchMode: true,
            nowKeepsCommands: true,
            imagesBlockInsert: false,
          })),
          undelivered: [],
        },
      });

    const ports = createWebReviewPorts();
    await ports.get("rev-1");
    const changed = vi.fn();
    const unsubscribe = ports.subscribeLive!(["conv-origin-1"], changed);
    const queuedIds = async () =>
      (await ports.liveSessions!(["conv-origin-1"]))["conv-origin-1"].queuedIds;
    expect(await queuedIds()).toEqual([]);

    push(1, "q-other");
    await vi.waitFor(() => expect(changed).toHaveBeenCalledTimes(1));
    expect(await queuedIds()).toEqual(["q-other"]);

    push(2);
    await vi.waitFor(() => expect(changed).toHaveBeenCalledTimes(2));
    expect(await queuedIds()).toEqual([]);
    unsubscribe();
  });

  it("diff 缓存：同一提交范围不重复经中继拉取 diff", async () => {
    installBaseApi();
    const rangeCalls = vi.fn(async () => ({
      mergeBase: "bbbbbbb2222222",
      head: "aaaaaaa1111111",
      files: [{ path: "a.ts", status: "M", added: 1, deleted: 0 }],
    }));
    withRelayClientMock.mockImplementation(async (_target, fn) =>
      fn({ request: rangeCalls }),
    );

    const ports = createWebReviewPorts();
    const first = await ports.files("rev-1", { kind: "all" });
    const second = await ports.files("rev-1", { kind: "all" });
    expect(first.ok).toBe(true);
    expect(second.ok).toBe(true);
    expect(rangeCalls).toHaveBeenCalledTimes(1);
  });

  it("附件评论带上文件名与被评论的原文：服务端按 path 校验，缺了会被拒", async () => {
    const created: Record<string, unknown>[] = [];
    installBaseApi((path, init) => {
      if (path === "/v1/reviews/rev-1/threads" && init?.method === "POST") {
        created.push(JSON.parse(String(init.body)) as Record<string, unknown>);
        return { thread_sync_id: "th-new", comment_sync_id: "c-new" };
      }
      return undefined;
    });
    const ports = createWebReviewPorts();
    const attachmentId = "att1";
    await ports.addThread("rev-1", {
      anchor: {
        kind: "attachmentLine",
        attachmentId,
        name: "report.md",
        startLine: 2,
        endLine: 3,
      },
      body: "补上单位",
      snippet: "延迟 120\n错误 3",
    });
    await ports.addThread("rev-1", {
      anchor: {
        kind: "imagePin",
        attachmentId,
        name: "shot.png",
        x: 10,
        y: 20,
        pin: 1,
      },
      body: "对比度不够",
    });
    await ports.addThread("rev-1", {
      anchor: { kind: "attachmentFile", attachmentId, name: "bundle.zip" },
      body: "少了说明",
    });

    expect(created).toEqual([
      expect.objectContaining({
        anchor: "file_line",
        path: "report.md",
        attachment_sha256: "a".repeat(64),
        snippet: "延迟 120\n错误 3",
      }),
      expect.objectContaining({
        anchor: "image",
        path: "shot.png",
        attachment_sha256: "a".repeat(64),
      }),
      expect.objectContaining({ anchor: "file", path: "bundle.zip" }),
    ]);
  });

  it("附件跨轮：按文件名归属，同内容不串名；标点按文件连续编号；旧版本能按标识取回", async () => {
    const V1 = "a".repeat(64);
    const V2 = "b".repeat(64);
    const raw = (sha256: string, name: string) => ({
      id: sha256.slice(0, 12),
      sha256,
      name,
      mime: "image/png",
      size: 10,
      uploaded: true,
    });
    const pin = (
      sync_id: string,
      round: number,
      sha: string,
      path: string,
    ) => ({
      sync_id,
      review_sync_id: "rev-1",
      round,
      anchor: "image",
      path,
      attachment_sha256: sha,
      x: 1,
      y: 1,
      resolved: false,
      draft: false,
      createtime: round,
      updatetime: round,
      comments: [],
    });
    installBaseApi((path) =>
      path === "/v1/reviews/rev-1"
        ? {
            ...SAMPLE_DETAIL_RESP,
            review: { ...SAMPLE_REVIEW_ITEM, round: 2 },
            rounds: [
              {
                ...SAMPLE_DETAIL_RESP.rounds[0],
                attachments: [raw(V1, "a.png"), raw(V1, "b.png")],
                manifest_diff: [],
              },
              {
                ...SAMPLE_DETAIL_RESP.rounds[0],
                round: 2,
                attachments: [raw(V2, "a.png"), raw(V1, "b.png")],
                manifest_diff: [
                  {
                    attachment: raw(V2, "a.png"),
                    prev: raw(V1, "a.png"),
                    change: "modified",
                  },
                  {
                    attachment: raw(V1, "b.png"),
                    prev: raw(V1, "b.png"),
                    change: "unchanged",
                  },
                ],
              },
            ],
            threads: [
              pin("t1", 1, V1, "a.png"),
              pin("t2", 1, V1, "b.png"),
              pin("t3", 2, V2, "a.png"),
            ],
          }
        : undefined,
    );
    const ports = createWebReviewPorts();
    const detail = await ports.get("rev-1");
    expect(
      detail.threads.map((t) =>
        t.anchor.kind === "imagePin" ? [t.anchor.name, t.anchor.pin] : null,
      ),
    ).toEqual([
      ["a.png", 1],
      ["b.png", 1],
      ["a.png", 2],
    ]);

    const deliverables = await ports.deliverables!("rev-1", { kind: "all" });
    expect(deliverables.items.map((it) => [it.name, it.prevId])).toEqual([
      ["a.png", V1.slice(0, 12)],
      ["b.png", V1.slice(0, 12)],
    ]);

    // 共享组件拿锚点里的标识取旧版本，那是 12 位短 id；服务端只认完整哈希。
    const short = V1.slice(0, 12);
    const url = await ports.attachmentUrl!({
      id: short,
      sha256: short,
      name: "a.png",
      size: 0,
      mime: "image/png",
    });
    expect(url).toContain(V1);
  });

  it("投递、撤回与停止/继续按 device_fingerprint 走 machineTarget，缺失时回落 conversationTarget", async () => {
    const relayTargets: string[] = [];
    const patchCalls: { path: string; body: unknown }[] = [];
    let detailOverride: Record<string, unknown> = {
      ...SAMPLE_DETAIL_RESP,
      review: {
        ...SAMPLE_REVIEW_ITEM,
        origin_conversation: "conv-unsaved-5",
        origin_device_fingerprint: "fp-desktop-1",
      },
      plain_comments: [
        {
          sync_id: "c-queued",
          review_sync_id: "rev-1",
          actor_kind: "user",
          body: "排队评论",
          delivered_conversation: "conv-unsaved-5",
          delivered_queue_id: "q-55",
          createtime: 1700000000000,
        },
      ],
    };

    installBaseApi((path, init) => {
      if (path === "/v1/reviews/rev-1") return detailOverride;
      if (path === "/v1/reviews/rev-1/submit" && init?.method === "POST") {
        return {
          sync_id: "rev-1",
          version: 41,
          deliveries: [
            {
              role: "origin",
              conversation: "conv-unsaved-5",
              device_fingerprint: "fp-desktop-1",
              agent_sync_id: "agent-1",
              project_sync_id: "proj-1",
              text: "请修改设计文档",
            },
          ],
        };
      }
      if (path === "/v1/reviews/rev-1/comments" && init?.method === "POST") {
        const body = JSON.parse(String(init.body));
        if (body.body === "saved-fallback") {
          return {
            sync_id: "c-saved",
            version: 42,
            deliveries: [
              {
                role: "origin",
                conversation: "conv-saved-9",
                agent_sync_id: "agent-1",
                project_sync_id: "proj-1",
                text: "已保存会话评论",
                comment_id: "c-saved",
              },
            ],
          };
        }
        return {
          sync_id: "c-queued",
          version: 43,
          deliveries: [
            {
              role: "origin",
              conversation: "conv-unsaved-5",
              device_fingerprint: "fp-desktop-1",
              agent_sync_id: "agent-1",
              project_sync_id: "proj-1",
              text: "忙时排队回复",
              comment_id: "c-queued",
            },
          ],
        };
      }
      if (
        path === "/v1/reviews/rev-1/comments/c-queued" &&
        init?.method === "PATCH"
      ) {
        patchCalls.push({ path, body: JSON.parse(String(init.body)) });
        return { sync_id: "c-queued", version: 44 };
      }
      if (
        path === "/v1/reviews/rev-1/comments/c-queued" &&
        init?.method === "DELETE"
      ) {
        return { sync_id: "c-queued", version: 45 };
      }
      if (path === "/v1/reviews/rev-1/resume" && init?.method === "POST") {
        return {
          sync_id: "rev-1",
          version: 46,
          deliveries: [
            {
              role: "origin",
              conversation: "conv-unsaved-5",
              device_fingerprint: "fp-desktop-1",
              agent_sync_id: "agent-1",
              project_sync_id: "proj-1",
              text: "请继续",
            },
          ],
        };
      }
      return undefined;
    });

    let busyNext = false;
    const relayReq = vi.fn(async (method: unknown) => {
      if (method === rpcMethods.runtimeRun && busyNext) {
        throw new RelayError(ErrCodeSessionRunning, "running", null);
      }
      if (method === rpcMethods.runtimeSteer) {
        return { queuedId: "q-55", cancellable: true };
      }
      if (method === rpcMethods.runtimeCancelSteer) {
        return pbCancelSteer({ removed: ["q-55"] });
      }
      return {};
    });
    withRelayClientMock.mockImplementation(async (target: string, fn) => {
      relayTargets.push(target);
      return fn(
        relayClientWithQueue(["q-55", "q-legacy"], (method) =>
          relayReq(method),
        ),
      );
    });

    const ports = createWebReviewPorts();

    // 1. 「需修改」带 device_fingerprint：走 machineTarget
    const submitRes = await ports.submit("rev-1", {
      verdict: "changes",
      summary: "请修改",
      viewedRound: 1,
    });
    expect(submitRes?.delivery?.state).toBe("sent");
    expect(relayTargets).toEqual([machineTarget("fp-desktop-1")]);

    // 2. 评论不带 device_fingerprint（已保存会话）：回落 conversationTarget
    relayTargets.length = 0;
    const savedRes = await ports.comment("rev-1", { body: "saved-fallback" });
    expect(savedRes?.delivery?.state).toBe("sent");
    expect(relayTargets).toEqual([conversationTarget("conv-saved-9")]);

    // 3. 忙时回复走 machineTarget 排队并 PATCH 回写 delivered_conversation + delivered_queue_id
    relayTargets.length = 0;
    busyNext = true;
    const replyRes = await ports.reply("rev-1", "th-1", { body: "busy-reply" });
    expect(replyRes?.delivery?.state).toBe("queued");
    expect(relayTargets).toEqual([machineTarget("fp-desktop-1")]);
    expect(patchCalls).toEqual([
      {
        path: "/v1/reviews/rev-1/comments/c-queued",
        body: {
          delivered_conversation: "conv-unsaved-5",
          delivered_queue_id: "q-55",
        },
      },
    ]);

    // 4. 撤回、停止与继续均按同一 machineTarget 寻址
    relayTargets.length = 0;
    busyNext = false;
    await ports.withdraw("rev-1", "c-queued");
    await ports.stopWork("rev-1", "agent-1");
    await ports.resumeWork("rev-1", "agent-1");
    expect(relayTargets).toEqual([
      machineTarget("fp-desktop-1"),
      machineTarget("fp-desktop-1"),
      machineTarget("fp-desktop-1"),
    ]);

    // 5. 无 origin_device_fingerprint 且非机器宿主时撤回与停止回落 conversationTarget
    relayTargets.length = 0;
    detailOverride = {
      ...SAMPLE_DETAIL_RESP,
      review: {
        ...SAMPLE_REVIEW_ITEM,
        host_kind: "server",
        host_device_fingerprint: "",
        origin_conversation: "conv-saved-9",
        origin_device_fingerprint: "",
      },
      plain_comments: [
        {
          sync_id: "c-queued",
          review_sync_id: "rev-1",
          actor_kind: "user",
          body: "排队评论",
          delivered_conversation: "conv-saved-9",
          delivered_queue_id: "q-55",
          createtime: 1700000000000,
        },
      ],
    };
    await ports.withdraw("rev-1", "c-queued");
    await ports.stopWork("rev-1", "agent-1");
    expect(relayTargets).toEqual([
      conversationTarget("conv-saved-9"),
      conversationTarget("conv-saved-9"),
    ]);

    // 6. 既不是审阅者也不是发起者的 agent 找不到会话：与桌面端一样报错，不能静默当成已停止。
    relayTargets.length = 0;
    await expect(ports.stopWork("rev-1", "agent-unknown")).rejects.toThrow(
      i18n.t("reviews.work.conversationNotFound"),
    );
    expect(relayTargets).toEqual([]);
  });

  it("旧审阅缺失 origin_device_fingerprint 但 host_kind=machine 时，提交需修改/撤回/停止回退到 host_device_fingerprint 投递", async () => {
    const relayTargets: string[] = [];
    const oldReview = {
      ...SAMPLE_REVIEW_ITEM,
      host_kind: "machine",
      host_device_fingerprint: "fp-mac",
      origin_conversation: "conv-origin-legacy",
      origin_device_fingerprint: "",
    };
    installBaseApi((path, init) => {
      if (path === "/v1/reviews/rev-1") {
        return {
          ...SAMPLE_DETAIL_RESP,
          review: oldReview,
          plain_comments: [
            {
              sync_id: "c-legacy-q",
              review_sync_id: "rev-1",
              actor_kind: "user",
              body: "排队评论",
              delivered_conversation: "conv-origin-legacy",
              delivered_queue_id: "q-legacy",
              createtime: 1700000000000,
            },
          ],
        };
      }
      if (path === "/v1/reviews/rev-1/submit" && init?.method === "POST") {
        return {
          sync_id: "rev-1",
          version: 71,
          deliveries: [
            {
              role: "origin",
              conversation: "conv-origin-legacy",
              device_fingerprint: "",
              agent_sync_id: "agent-1",
              project_sync_id: "proj-1",
              text: "请按意见修改",
            },
          ],
        };
      }
      if (
        path === "/v1/reviews/rev-1/comments/c-legacy-q" &&
        init?.method === "DELETE"
      ) {
        return { sync_id: "c-legacy-q", version: 72 };
      }
      return undefined;
    });

    const relayReq = vi.fn(async (method: unknown) => {
      if (method === rpcMethods.runtimeCancelSteer) {
        return pbCancelSteer({ removed: ["q-legacy"] });
      }
      return {};
    });
    withRelayClientMock.mockImplementation(async (target: string, fn) => {
      relayTargets.push(target);
      return fn(
        relayClientWithQueue(["q-55", "q-legacy"], (method) =>
          relayReq(method),
        ),
      );
    });

    const ports = createWebReviewPorts();
    await ports.get("rev-1");

    const submitRes = await ports.submit("rev-1", {
      verdict: "changes",
      summary: "请修改",
      viewedRound: 1,
    });
    expect(submitRes?.delivery?.state).toBe("sent");
    await ports.withdraw("rev-1", "c-legacy-q");
    await ports.stopWork("rev-1", "agent-1");

    expect(relayTargets).toEqual([
      machineTarget("fp-mac"),
      machineTarget("fp-mac"),
      machineTarget("fp-mac"),
    ]);
  });

  it("ports.get 记住来源会话设备后，ports.liveSessions 对未镜像的桌面端会话经中继取回 waiting 状态", async () => {
    const relayTargets: string[] = [];
    installBaseApi((path) => {
      if (path === "/v1/agent-sessions/lookup") return { items: [] };
      return undefined;
    });

    const relayReq = vi.fn(async (method: unknown) => {
      if (method === rpcMethods.sessionList) {
        return {
          sessions: [
            {
              conversationId: "conv-origin-1",
              peerFingerprint: "fp-mac",
              lifecycleState: "running",
              waitingForInput: true,
              latestSeq: 0n,
              lastMessageAt: 1700000050000n,
            },
          ],
        };
      }
      if (method === rpcMethods.sessionPendingWaiters) {
        return {
          askUserQuestions: [
            {
              requestId: "ask-1",
              questions: [
                {
                  id: "q1",
                  header: "文件名",
                  question: "选 a.txt 还是 b.txt？",
                },
              ],
            },
          ],
          toolPermissions: [],
        };
      }
      return {};
    });
    withRelayClientMock.mockImplementation(async (target: string, fn) => {
      relayTargets.push(target);
      return fn({ request: relayReq });
    });

    const ports = createWebReviewPorts();
    await ports.get("rev-1");
    const live = await ports.liveSessions!(["conv-origin-1"]);

    expect(relayTargets).toEqual([machineTarget("fp-mac")]);
    expect(live["conv-origin-1"]).toMatchObject({
      state: "waiting",
      ask: "选 a.txt 还是 b.txt？",
    });
  });

  it("桌面端未镜像会话从 idle 提交需修改后恢复轻轮询，持续更新步骤、等我回答与侧栏角标通知", async () => {
    vi.useFakeTimers();
    try {
      let deskState: "idle" | "running" | "waiting" = "idle";
      let deskStep: string | null = null;
      let deskAsk = "";

      installBaseApi((path, init) => {
        if (path === "/v1/agent-sessions/lookup") return { items: [] };
        if (path === "/v1/reviews/rev-1/submit" && init?.method === "POST") {
          return {
            sync_id: "rev-1",
            version: 88,
            deliveries: [
              {
                role: "origin",
                conversation: "conv-origin-1",
                device_fingerprint: "fp-mac",
                agent_sync_id: "agent-1",
                project_sync_id: "proj-1",
                text: "请按意见修改",
              },
            ],
          };
        }
        return undefined;
      });

      const relayReq = vi.fn(async (method: unknown) => {
        if (method === rpcMethods.runtimeRun) {
          deskState = "running";
          deskStep = null;
          return {};
        }
        if (method === rpcMethods.sessionList) {
          return {
            sessions: [
              {
                conversationId: "conv-origin-1",
                peerFingerprint: "fp-mac",
                lifecycleState: deskState === "idle" ? "idle" : "running",
                waitingForInput: deskState === "waiting",
                latestSeq: 0n,
                lastMessageAt: 1700000090000n,
              },
            ],
          };
        }
        if (method === rpcMethods.sessionPull) {
          if (!deskStep) {
            return { cursor: 1n, hasMore: false, notifications: [] };
          }
          return {
            cursor: 2n,
            hasMore: false,
            notifications: [
              {
                seq: 2n,
                createtime: 1700000091000n,
                payload: {
                  payload: {
                    case: "runtimeEvent",
                    value: {
                      conversationId: "conv-origin-1",
                      event: {
                        case: "toolCall",
                        value: {
                          id: "tc-r2",
                          name: "Bash",
                          input: new TextEncoder().encode(
                            JSON.stringify({ command: deskStep }),
                          ),
                        },
                      },
                    },
                  },
                },
              },
            ],
          };
        }
        if (method === rpcMethods.sessionPendingWaiters) {
          return {
            askUserQuestions: deskAsk
              ? [
                  {
                    requestId: "ask-r2",
                    questions: [
                      { id: "q1", header: "确认", question: deskAsk },
                    ],
                  },
                ]
              : [],
            toolPermissions: [],
          };
        }
        return {};
      });
      withRelayClientMock.mockImplementation(async (_target: string, fn) =>
        fn({
          request: relayReq,
          attach: async (conv: string) => ({
            conversationId: conv,
            backendType: "claudecode",
            lifecycleState: "running",
            latestSeq: deskStep ? 2 : 1,
          }),
        }),
      );

      const ports = createWebReviewPorts();
      await ports.get("rev-1");

      const onLiveChange = vi.fn();
      const onWaitingChange = vi.fn();
      const unsubLive = ports.subscribeLive!(["conv-origin-1"], onLiveChange);
      const offWaiting = subscribeReviewLiveWaitingChanges(onWaitingChange);

      try {
        // 1. 初始在 idle 态，基线落定且不开启活跃轮询
        await vi.advanceTimersByTimeAsync(0);
        expect(onLiveChange).not.toHaveBeenCalled();

        // 2. 在已打开的页面上提交「需修改」，模拟详情页随后经 liveSessions 看到 running（尚无 step）
        await ports.submit("rev-1", {
          verdict: "changes",
          summary: "请修改",
          viewedRound: 1,
        });
        const afterSubmit = await ports.liveSessions!(["conv-origin-1"]);
        expect(afterSubmit["conv-origin-1"].state).toBe("running");

        // 3. 桌面端开始跑工具调用；必须靠恢复的轻轮询感知到步骤更新
        const changesBeforeStep = onLiveChange.mock.calls.length;
        deskStep = "sleep 12 && echo r4b-live";
        await vi.advanceTimersByTimeAsync(3000);
        expect(onLiveChange.mock.calls.length).toBeGreaterThan(
          changesBeforeStep,
        );
        const liveStep = await ports.liveSessions!(["conv-origin-1"]);
        expect(liveStep["conv-origin-1"].step).toBe(
          "Bash: sleep 12 && echo r4b-live",
        );

        // 4. 桌面端转入 waiting 提问；轻轮询应更新问题文案并通知侧栏角标重数
        const changesBeforeWait = onLiveChange.mock.calls.length;
        deskState = "waiting";
        deskAsk = "R4 live badge ok?";
        await vi.advanceTimersByTimeAsync(3000);
        expect(onLiveChange.mock.calls.length).toBeGreaterThan(
          changesBeforeWait,
        );
        expect(onWaitingChange).toHaveBeenCalledTimes(1);
        const liveWait = await ports.liveSessions!(["conv-origin-1"]);
        expect(liveWait["conv-origin-1"]).toMatchObject({
          state: "waiting",
          ask: "R4 live badge ok?",
        });
      } finally {
        unsubLive();
        offWaiting();
      }
    } finally {
      vi.useRealTimers();
    }
  });

  it("桌面端未镜像会话在 idle 后经 liveSessions 查到变为 running，恢复轻轮询并在进入 waiting 时回调", async () => {
    vi.useFakeTimers();
    try {
      let deskState: "idle" | "running" | "waiting" = "idle";
      installBaseApi((path) => {
        if (path === "/v1/agent-sessions/lookup") return { items: [] };
        return undefined;
      });
      withRelayClientMock.mockImplementation(async (_target: string, fn) =>
        fn({
          request: async (method: unknown) => {
            if (method === rpcMethods.sessionList) {
              return {
                sessions: [
                  {
                    conversationId: "conv-origin-1",
                    peerFingerprint: "fp-mac",
                    lifecycleState: deskState === "idle" ? "idle" : "running",
                    waitingForInput: deskState === "waiting",
                    latestSeq: 0n,
                    lastMessageAt: 1700000095000n,
                  },
                ],
              };
            }
            if (method === rpcMethods.sessionPull) {
              return { cursor: 0n, hasMore: false, notifications: [] };
            }
            if (method === rpcMethods.sessionPendingWaiters) {
              return {
                askUserQuestions: [
                  {
                    requestId: "ask-lookup",
                    questions: [
                      { id: "q1", header: "确认", question: "继续执行吗？" },
                    ],
                  },
                ],
                toolPermissions: [],
              };
            }
            return {};
          },
          attach: async (conv: string) => ({
            conversationId: conv,
            backendType: "claudecode",
            lifecycleState: "running",
            latestSeq: 0,
          }),
        }),
      );

      const ports = createWebReviewPorts();
      await ports.get("rev-1");

      const onLiveChange = vi.fn();
      const onWaitingChange = vi.fn();
      const unsubLive = ports.subscribeLive!(["conv-origin-1"], onLiveChange);
      const offWaiting = subscribeReviewLiveWaitingChanges(onWaitingChange);

      try {
        await vi.advanceTimersByTimeAsync(0);
        expect(onLiveChange).not.toHaveBeenCalled();

        // 外部触发了一次 liveSessions 查表，发现会话进入 running
        deskState = "running";
        const runningMap = await ports.liveSessions!(["conv-origin-1"]);
        expect(runningMap["conv-origin-1"].state).toBe("running");

        // 随后桌面端进入 waiting；恢复后的轻轮询必须感知到并回调
        deskState = "waiting";
        await vi.advanceTimersByTimeAsync(3000);
        expect(onLiveChange).toHaveBeenCalled();
        expect(onWaitingChange).toHaveBeenCalledTimes(1);
      } finally {
        unsubLive();
        offWaiting();
      }
    } finally {
      vi.useRealTimers();
    }
  });

  it("第一轮结束后在空闲宽限内提交需修改，runtimeRun 立即推送的第二轮工具调用不丢失且退订时释放监听租约", async () => {
    vi.useFakeTimers();
    try {
      let deskState: "running" | "idle" = "running";
      let attachedHighWater: number | null = null;
      let peerPullCursor = 0;
      let clientCursor = 0;
      const activeListeners = new Set<RelayListener>();
      const releaseSpies: Array<ReturnType<typeof vi.fn>> = [];

      installBaseApi((path, init) => {
        if (path === "/v1/agent-sessions/lookup") return { items: [] };
        if (
          path === "/v1/reviews/rev-1/submit" &&
          (init?.method ?? "GET") === "POST"
        ) {
          return {
            sync_id: "rev-1",
            version: 6,
            deliveries: [
              {
                role: "origin",
                conversation: "conv-origin-1",
                device_fingerprint: "fp-mac",
                text: "请按第 2 轮意见继续修改",
              },
            ],
          };
        }
        return undefined;
      });

      const client = {
        request: async (
          method: unknown,
          params?: { cursor?: bigint; limit?: number },
        ) => {
          if (method === rpcMethods.sessionList) {
            return {
              sessions: [
                {
                  conversationId: "conv-origin-1",
                  peerFingerprint: "fp-mac",
                  lifecycleState: deskState,
                  waitingForInput: false,
                  latestSeq: 0n,
                  lastMessageAt: 1700000099000n,
                },
              ],
            };
          }
          if (method === rpcMethods.sessionPull) {
            const cursor = Number(params?.cursor ?? 0n);
            const cap = attachedHighWater ?? 0;
            // 桌面端 PullPeerSession 仅交回 <= highWater 的帧
            const notifications =
              cursor < 2 && cap >= 2
                ? [
                    {
                      seq: 2n,
                      createtime: 1700000090000n,
                      payload: {
                        payload: {
                          case: "runtimeEvent",
                          value: {
                            conversationId: "conv-origin-1",
                            event: {
                              case: "toolCall",
                              value: {
                                id: "tc-r1",
                                name: "Bash",
                                input: new TextEncoder().encode(
                                  JSON.stringify({ command: "echo turn1" }),
                                ),
                              },
                            },
                          },
                        },
                      },
                    },
                  ]
                : [];
            const last = notifications.length > 0 ? 2 : cursor;
            if (last > peerPullCursor) peerPullCursor = last;
            return { cursor: BigInt(last), hasMore: false, notifications };
          }
          if (method === rpcMethods.runtimeRun) {
            // 第二轮开始后，仍在空闲宽限内的已 attach 通道立即推送 > highWater 的第二轮工具调用
            deskState = "running";
            if (
              attachedHighWater !== null &&
              peerPullCursor >= attachedHighWater
            ) {
              clientCursor = 4;
              const frame: EventFrame = {
                conversationId: "conv-origin-1",
                seq: 4,
                event: {
                  kind: EventToolUseStart,
                  id: "tc-r2",
                  name: "Bash",
                  input: { command: "go test ./turn2" },
                },
              };
              for (const listener of [...activeListeners]) {
                listener.onEvent?.(frame);
              }
            }
            return {};
          }
          return {};
        },
        attach: async (conv: string) => {
          if (attachedHighWater === null) attachedHighWater = 2;
          return {
            conversationId: conv,
            backendType: "claudecode",
            lifecycleState: deskState,
            latestSeq: attachedHighWater,
          };
        },
        getCursor: () => clientCursor,
        setCursor: (_conv: string, seq: number) => {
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

      const ports = createWebReviewPorts();
      await ports.get("rev-1");

      const onLiveChange = vi.fn();
      const unsubLive = ports.subscribeLive!(["conv-origin-1"], onLiveChange);

      try {
        // 1. 第一轮运行中：attach 冻结高水位 2，看到第一轮步骤
        await vi.advanceTimersByTimeAsync(0);
        const turn1 = await ports.liveSessions!(["conv-origin-1"]);
        expect(turn1["conv-origin-1"]).toMatchObject({
          state: "running",
          step: "Bash: echo turn1",
        });

        // 2. 第一轮结束转 idle：释放本轮监听，但通道尚在 30s 空闲宽限内
        deskState = "idle";
        await vi.advanceTimersByTimeAsync(3000);
        const idle = await ports.liveSessions!(["conv-origin-1"]);
        expect(idle["conv-origin-1"].state).toBe("idle");
        expect(releaseSpies[0]).toHaveBeenCalledTimes(1);

        // 3. 在空闲宽限内提交「需修改」：runtimeRun 期间推送的第二轮步骤必须被捕获
        await ports.submit("rev-1", {
          verdict: "changes",
          summary: "再改一下",
          viewedRound: 1,
        });
        await vi.advanceTimersByTimeAsync(0);
        const turn2 = await ports.liveSessions!(["conv-origin-1"]);
        expect(turn2["conv-origin-1"]).toMatchObject({
          state: "running",
          step: "Bash: go test ./turn2",
        });
      } finally {
        // 4. 离开审阅页退订时，即便会话仍在 running，也要释放监听租约
        unsubLive();
      }
      expect(activeListeners.size).toBe(0);
      expect(releaseSpies.every((spy) => spy.mock.calls.length === 1)).toBe(
        true,
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it("subscribeLive 查表在飞期间退订，查表落定后不得残留通道监听租约", async () => {
    let resolveList!: () => void;
    const listGate = new Promise<void>((r) => {
      resolveList = r;
    });
    const activeListeners = new Set<RelayListener>();

    installBaseApi((path) => {
      if (path === "/v1/agent-sessions/lookup") return { items: [] };
      return undefined;
    });
    const client = {
      request: async (method: unknown) => {
        if (method === rpcMethods.sessionList) {
          await listGate;
          return {
            sessions: [
              {
                conversationId: "conv-origin-1",
                peerFingerprint: "fp-mac",
                lifecycleState: "running",
                waitingForInput: false,
                latestSeq: 0n,
                lastMessageAt: 1700000099000n,
              },
            ],
          };
        }
        if (method === rpcMethods.sessionPull) {
          return { cursor: 0n, hasMore: false, notifications: [] };
        }
        return {};
      },
      attach: async (conv: string) => ({
        conversationId: conv,
        backendType: "claudecode",
        lifecycleState: "running",
        latestSeq: 0,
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

    const ports = createWebReviewPorts();
    await ports.get("rev-1");

    const unsub = ports.subscribeLive!(["conv-origin-1"], vi.fn());
    // 让 subscribeLive 发出的查表走到 sessionList 挂起
    await Promise.resolve();
    await Promise.resolve();
    // 在查表尚未返回时离开页面退订
    unsub();
    // 放行在飞的 sessionList
    resolveList();
    await new Promise((r) => setTimeout(r, 0));

    expect(activeListeners.size).toBe(0);
  });

  it("两个 createWebReviewPorts 实例各自订阅不同会话时，一侧退订不得释放另一侧仍在用的通道监听租约", async () => {
    const activeListeners = new Set<RelayListener>();
    let clientCursor1 = 1;

    installBaseApi((path) => {
      if (path === "/v1/agent-sessions/lookup") return { items: [] };
      return undefined;
    });
    const client = {
      request: async (
        method: unknown,
        params?: { conversationIds?: string[]; conversationId?: string },
      ) => {
        if (method === rpcMethods.sessionList) {
          return {
            sessions: (params?.conversationIds ?? []).map((id) => ({
              conversationId: id,
              peerFingerprint: "fp-mac",
              lifecycleState: "running",
              waitingForInput: false,
              latestSeq: 0n,
              lastMessageAt: 1700000099000n,
            })),
          };
        }
        if (method === rpcMethods.sessionPull) {
          return { cursor: 1n, hasMore: false, notifications: [] };
        }
        return {};
      },
      attach: async (conv: string) => ({
        conversationId: conv,
        backendType: "claudecode",
        lifecycleState: "running",
        latestSeq: 1,
      }),
      getCursor: () => clientCursor1,
      setCursor: (_conv: string, seq: number) => {
        clientCursor1 = seq;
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

    const portsA = createWebReviewPorts();
    const portsB = createWebReviewPorts();
    await portsA.get("rev-1");
    await portsB.get("rev-1");

    const unsubA = portsA.subscribeLive!(["conv-origin-1"], vi.fn());
    const unsubB = portsB.subscribeLive!(["conv-origin-2"], vi.fn());
    try {
      await portsA.liveSessions!(["conv-origin-1"]);
      expect(activeListeners.size).toBe(1);

      // 实例 B 退订，不得清掉实例 A 对 conv-origin-1 的实时监听租约
      unsubB();
      expect(activeListeners.size).toBe(1);

      for (const listener of [...activeListeners]) {
        listener.onEvent?.({
          conversationId: "conv-origin-1",
          seq: 2,
          event: {
            kind: EventToolUseStart,
            id: "tc-a2",
            name: "Bash",
            input: { command: "echo still-watched" },
          },
        });
      }
      const liveA = await portsA.liveSessions!(["conv-origin-1"]);
      expect(liveA["conv-origin-1"].step).toBe("Bash: echo still-watched");
    } finally {
      unsubA();
    }
    expect(activeListeners.size).toBe(0);
  });
});

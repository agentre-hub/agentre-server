/**
 * 真实后端 HTTP 响应（对齐 internal/api/review/review.go 与 internal/api/git/git.go 的 json tag）
 * 与生成 Protobuf 响应类型（@agentre-hub/agentre-wire）的测试夹具。
 */
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { rpcMethods } from "@agentre-hub/agentre-wire";

import type {
  GitHeadsResponse,
  GitMergeResponse,
  GitRangeResponse,
  GitRepoItem,
} from "@/lib/gitHosting";
import type {
  ReviewDetailResponseDTO,
  ReviewItemDTO,
  ReviewListResponseDTO,
} from "@/lib/reviews";

export const SHA_ATT_1 = "1".repeat(64);
export const SHA_ATT_2 = "2".repeat(64);
export const SHA_ATT_3 = "3".repeat(64);

export function makeReviewItem(
  overrides: Partial<ReviewItemDTO> = {},
): ReviewItemDTO {
  return {
    sync_id: "rev-sync-1",
    short_id: "rev1",
    project_sync_id: "proj-sync-1",
    title: "实现分支审阅",
    source_branch: "feat/review",
    base_branch: "main",
    has_code: true,
    origin_kind: "agent",
    origin_agent_sync_id: "agent-coder",
    origin_conversation: "conv-origin-1",
    origin_title: "写分支审阅",
    origin_device_fingerprint: "fp-mac",
    reviewers: [
      { kind: "user" },
      {
        kind: "agent",
        agent_sync_id: "agent-rev",
        conversation: "conv-rev-1",
        device_fingerprint: "fp-mac",
        verdict: "",
        verdict_round: 0,
      },
    ],
    human_verdict: "",
    human_verdict_round: 0,
    host_kind: "machine",
    host_device_fingerprint: "fp-mac",
    host_path: "/Users/dev/agentre",
    issue_sync_id: "issue-sync-1",
    status: "approved",
    round: 2,
    head_sha: "aaaaaaa1111111",
    approved_head: "aaaaaaa1111111",
    merged_sha: "",
    merge_method: "",
    upstream_state: "",
    upstream_error: "",
    createtime: 1700000000000,
    updatetime: 1700000099000,
    needs_me: false,
    unresolved_count: 1,
    draft_count: 0,
    unseen_count: 0,
    attachment_count: 2,
    checklist_count: 1,
    ...overrides,
  };
}

export function makeReviewDetail(
  overrides: Partial<ReviewDetailResponseDTO> = {},
): ReviewDetailResponseDTO {
  const review = overrides.review ?? makeReviewItem();
  return {
    review,
    rounds: [
      {
        round: 1,
        at: 1700000001000,
        actor_kind: "agent",
        actor_agent_sync_id: "agent-coder",
        note: "第一轮交付说明",
        attachments: [
          {
            id: SHA_ATT_1.slice(0, 12),
            sha256: SHA_ATT_1,
            name: "design.md",
            mime: "text/markdown",
            size: 100,
            uploaded: true,
          },
          {
            id: SHA_ATT_2.slice(0, 12),
            sha256: SHA_ATT_2,
            name: "shot.png",
            mime: "image/png",
            size: 512,
            width: 800,
            height: 600,
            uploaded: true,
          },
        ],
        manifest_diff: [
          {
            attachment: {
              id: SHA_ATT_1.slice(0, 12),
              sha256: SHA_ATT_1,
              name: "design.md",
              mime: "text/markdown",
              size: 100,
              uploaded: true,
            },
            change: "added",
          },
        ],
        checklist: [],
        head_sha: "00000001111111",
        base_sha: "base0001111111",
        commits: [{ sha: "00000001111111", subject: "init commit" }],
      },
      {
        round: 2,
        at: 1700000010000,
        actor_kind: "agent",
        actor_agent_sync_id: "agent-coder",
        note: "第二轮交付说明",
        attachments: [
          {
            id: SHA_ATT_1.slice(0, 12),
            sha256: SHA_ATT_1,
            name: "design.md",
            mime: "text/markdown",
            size: 100,
            uploaded: true,
          },
          {
            id: SHA_ATT_3.slice(0, 12),
            sha256: SHA_ATT_3,
            name: "report.txt",
            mime: "text/plain",
            size: 50,
            uploaded: true,
          },
        ],
        manifest_diff: [
          {
            attachment: {
              id: SHA_ATT_1.slice(0, 12),
              sha256: SHA_ATT_1,
              name: "design.md",
              mime: "text/markdown",
              size: 100,
              uploaded: true,
            },
            change: "unchanged",
          },
          {
            attachment: {
              id: SHA_ATT_2.slice(0, 12),
              sha256: SHA_ATT_2,
              name: "shot.png",
              mime: "image/png",
              size: 512,
              width: 800,
              height: 600,
              uploaded: true,
            },
            change: "removed",
          },
          {
            attachment: {
              id: SHA_ATT_3.slice(0, 12),
              sha256: SHA_ATT_3,
              name: "report.txt",
              mime: "text/plain",
              size: 50,
              uploaded: true,
            },
            change: "added",
          },
        ],
        checklist: [
          {
            id: "chk-1",
            title: "附上设计文档",
            state: "done",
            evidence: [
              { kind: "attachment", ref: "design.md", label: "设计文档" },
            ],
          },
        ],
        head_sha: "aaaaaaa1111111",
        base_sha: "base2222222222",
        commits: [{ sha: "aaaaaaa1111111", subject: "feat: review" }],
      },
    ],
    checklist: [
      {
        item: {
          id: "chk-1",
          title: "附上设计文档",
          state: "done",
          evidence: [
            { kind: "attachment", ref: "design.md", label: "设计文档" },
          ],
        },
        change: "added",
      },
    ],
    activities: [
      {
        sync_id: "act-1",
        review_sync_id: review.sync_id,
        kind: "created",
        actor_kind: "agent",
        actor_agent_sync_id: "agent-coder",
        at: 1700000001000,
        round: 1,
      },
    ],
    plain_comments: [],
    threads: [
      {
        sync_id: "th-doc-1",
        review_sync_id: review.sync_id,
        round: 2,
        anchor: "file_line",
        attachment_sha256: SHA_ATT_1,
        side: "source",
        start_line: 3,
        end_line: 5,
        resolved: false,
        draft: false,
        createtime: 1700000012000,
        updatetime: 1700000012000,
        comments: [],
      },
      {
        sync_id: "th-img-1",
        review_sync_id: review.sync_id,
        round: 1,
        anchor: "image",
        attachment_sha256: SHA_ATT_2,
        x: 42.5,
        y: 60.0,
        resolved: false,
        draft: false,
        createtime: 1700000013000,
        updatetime: 1700000013000,
        comments: [],
      },
    ],
    ...overrides,
  };
}

export function makeReviewList(
  items: ReviewItemDTO[] = [makeReviewItem()],
  revision = "1.1",
): ReviewListResponseDTO {
  return {
    revision,
    items,
    status_counts: { approved: items.length },
    needs_me_count: items.filter((r) => r.needs_me).length,
    open_count: items.length,
  };
}

export function makeGitRepo(overrides: Partial<GitRepoItem> = {}): GitRepoItem {
  return {
    project_sync_id: "proj-sync-1",
    url: "https://git.example.com/proj-sync-1.git",
    upstream_url: "https://github.com/org/repo.git",
    upstream_token_set: true,
    default_branch: "main",
    size_bytes: 4096,
    quota_bytes: 1024 * 1024,
    last_sync_at: 1700000020000,
    last_sync_ok: true,
    last_sync_error: "",
    empty: false,
    enabled: true,
    ...overrides,
  };
}

export function makeHostedHeads(
  overrides: Partial<GitHeadsResponse> = {},
): GitHeadsResponse {
  return {
    heads: [
      { name: "main", sha: "base2222222222", current: false },
      { name: "feat/review", sha: "aaaaaaa1111111", current: true },
    ],
    default_base: "main",
    ...overrides,
  };
}

export function makeHostedRange(
  overrides: Partial<GitRangeResponse> = {},
): GitRangeResponse {
  return {
    merge_base: "fork0000000000",
    head: "aaaaaaa1111111",
    base_sha: "base2222222222",
    files: [
      {
        path: "src/main.ts",
        status: "M",
        added: 5,
        deleted: 1,
        binary: false,
        old_size: 100,
        new_size: 120,
      },
    ],
    commits: [
      {
        sha: "aaaaaaa1111111",
        subject: "feat: add review",
        author: "Coder",
        at: 1700000010000,
      },
      {
        sha: "aaaaaaa0000000",
        subject: "test: cover review",
        author: "Coder",
        at: 1700000009000,
      },
    ],
    truncated: false,
    ...overrides,
  };
}

export function makeHostedMerge(
  overrides: Partial<GitMergeResponse> = {},
): GitMergeResponse {
  return {
    merged_sha: "merged99999999",
    pushed: true,
    upstream: { state: "ok" },
    ...overrides,
  };
}

// ── 生成 Protobuf 响应工厂（与真实 wire_pb.ts 逐字段对齐） ─────────────────

export function pbCancelSteer(
  init: MessageInitShape<typeof rpcMethods.runtimeCancelSteer.response>,
) {
  return create(rpcMethods.runtimeCancelSteer.response, init);
}

export function pbSteer(
  init: MessageInitShape<typeof rpcMethods.runtimeSteer.response>,
) {
  return create(rpcMethods.runtimeSteer.response, init);
}

export function pbGitHeads(
  init: MessageInitShape<typeof rpcMethods.workspaceFsGitHeads.response>,
) {
  return create(rpcMethods.workspaceFsGitHeads.response, init);
}

export function pbGitRange(
  init: MessageInitShape<typeof rpcMethods.workspaceFsGitRange.response>,
) {
  return create(rpcMethods.workspaceFsGitRange.response, init);
}

export function pbGitFileAt(
  init: MessageInitShape<typeof rpcMethods.workspaceFsGitFileAt.response>,
) {
  return create(rpcMethods.workspaceFsGitFileAt.response, init);
}

export function pbGitMerge(
  init: MessageInitShape<typeof rpcMethods.workspaceFsGitMerge.response>,
) {
  return create(rpcMethods.workspaceFsGitMerge.response, init);
}

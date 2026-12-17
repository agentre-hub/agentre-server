/**
 * 托管 git 仓库的 HTTP 客户端与只读项目托管端口（契约 C5）。
 *
 * 网页端不提供托管仓库的启用 / 改上游 / 删除，只读展示状态与地址（项目设置），以及
 * 在托管审阅里读取分支、diff、文件内容与触发服务端合并 / 推回上游。
 */
import type {
  ProjectHostingPort,
  ProjectHostingView,
} from "@agentre-hub/agentre-ui";

import { api, ApiError } from "@/lib/api";

export interface GitRepoItem {
  project_sync_id: string;
  url: string;
  upstream_url: string;
  upstream_token_set: boolean;
  default_branch: string;
  size_bytes: number;
  quota_bytes: number;
  last_sync_at: number;
  last_sync_ok: boolean;
  last_sync_error: string;
  last_sync_error_code?: string;
  upstream_state?: string;
  empty: boolean;
  enabled: boolean;
}

export interface GitHeadItem {
  name: string;
  sha: string;
  current: boolean;
}

export interface GitHeadsResponse {
  heads: GitHeadItem[];
  default_base: string;
  origin_heads?: string[];
}

export interface GitFileChangeItem {
  path: string;
  old_path?: string;
  status: string;
  added: number;
  deleted: number;
  binary: boolean;
  old_size: number;
  new_size: number;
}

export interface GitCommitItem {
  sha: string;
  subject: string;
  author: string;
  at: number;
}

export interface GitRangeResponse {
  merge_base: string;
  head: string;
  base_sha: string;
  files: GitFileChangeItem[];
  commits: GitCommitItem[];
  truncated: boolean;
}

export interface GitFileResponse {
  /** Go []byte 在 JSON 里编码为 base64 字符串。 */
  content: string;
  exists: boolean;
  too_large: boolean;
}

export interface GitUpstreamPushStatus {
  state: string;
  code?: string;
  detail?: string;
}

export interface GitMergeRequest {
  review: string;
  base: string;
  source: string;
  expected_source: string;
  method: "squash" | "merge";
  title: string;
  body: string;
}

export interface GitMergeResponse {
  merged_sha: string;
  pushed: boolean;
  upstream: GitUpstreamPushStatus;
}

export interface GitPushUpstreamResponse {
  upstream: GitUpstreamPushStatus;
}

export interface GitErrorData {
  code: string;
  detail?: string;
  files?: string[];
}

export function extractGitErrorData(err: unknown): GitErrorData | null {
  if (!(err instanceof ApiError)) return null;
  const d = err.data;
  if (!d || typeof d !== "object") return null;
  const rec = d as Record<string, unknown>;
  if (typeof rec.code !== "string" || !rec.code) return null;
  return {
    code: rec.code,
    detail: typeof rec.detail === "string" ? rec.detail : undefined,
    files: Array.isArray(rec.files)
      ? rec.files.filter((x): x is string => typeof x === "string")
      : undefined,
  };
}

export async function fetchGitRepos(): Promise<GitRepoItem[]> {
  const res = await api<{ items?: GitRepoItem[] }>("/v1/git/repos");
  return res.items ?? [];
}

export function fetchHostedGitHeads(
  projectSyncId: string,
): Promise<GitHeadsResponse> {
  return api<GitHeadsResponse>(
    `/v1/git/repos/${encodeURIComponent(projectSyncId)}/heads`,
  );
}

export function fetchHostedGitRange(
  projectSyncId: string,
  base: string,
  head: string,
  direct: boolean,
): Promise<GitRangeResponse> {
  const qs = new URLSearchParams({ base, head });
  if (direct) qs.set("direct", "true");
  return api<GitRangeResponse>(
    `/v1/git/repos/${encodeURIComponent(projectSyncId)}/range?${qs.toString()}`,
  );
}

export function fetchHostedGitFile(
  projectSyncId: string,
  commit: string,
  path: string,
): Promise<GitFileResponse> {
  const qs = new URLSearchParams({ commit, path });
  return api<GitFileResponse>(
    `/v1/git/repos/${encodeURIComponent(projectSyncId)}/file?${qs.toString()}`,
  );
}

export function mergeHostedGit(
  projectSyncId: string,
  req: GitMergeRequest,
): Promise<GitMergeResponse> {
  return api<GitMergeResponse>(
    `/v1/git/repos/${encodeURIComponent(projectSyncId)}/merge`,
    {
      method: "POST",
      body: JSON.stringify(req),
    },
  );
}

export function pushHostedGitUpstream(
  projectSyncId: string,
  base?: string,
): Promise<GitPushUpstreamResponse> {
  return api<GitPushUpstreamResponse>(
    `/v1/git/repos/${encodeURIComponent(projectSyncId)}/push-upstream`,
    {
      method: "POST",
      body: JSON.stringify(base ? { base } : {}),
    },
  );
}

/**
 * 控制台项目设置里的「Agentre 托管」只读端口：只展示状态与仓库地址，不提供编辑。
 */
export function createReadonlyHostingPort(): ProjectHostingPort {
  return {
    readonly: true,
    async load(projectId: string): Promise<ProjectHostingView> {
      const repos = await fetchGitRepos();
      const repo = repos.find((r) => r.project_sync_id === projectId);
      if (!repo || !repo.enabled) {
        return { state: "disabled", repoUrl: repo?.url ?? "" };
      }
      return {
        state: "enabled",
        repoUrl: repo.url,
        upstreamUrl: repo.upstream_url,
        tokenSet: repo.upstream_token_set,
        ...(repo.last_sync_at > 0
          ? {
              lastSync: {
                at: repo.last_sync_at,
                ok: repo.last_sync_ok,
                ...(repo.last_sync_error
                  ? { reason: repo.last_sync_error }
                  : {}),
              },
            }
          : {}),
        usage: {
          bytes: repo.size_bytes,
          quotaBytes: repo.quota_bytes,
        },
      };
    },
  };
}

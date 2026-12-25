/**
 * 控制台侧的 `WorkspacePort` 实现：经中继调用会话所在设备的 `workspaceFs.*` RPC，
 * 供共享包里的「变更」「目录」面板使用。
 *
 * 与 `filePreviewPorts.ts` 同一条通路：只看会话实况目录 `cwd`，不切换多工作根。
 * 错误归类只分两档：设备离线 / 请求超时 / 中继断开 → `"offline"`；其余一律 `"error"`，
 * 且不透出机器返回的英文原文（由共享面板用本地化兜底文案显示）。
 */
import {
  createWorkspaceError,
  type WorkspaceFailure,
  type WorkspaceGitChangesResult,
  type WorkspaceGitState,
  type WorkspaceListDirResult,
  type WorkspacePort,
  type WorkspaceSearchFilesResult,
} from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";

import { RelayError, type RelayCaller } from "@/lib/relayClient";

export interface WorkspacePortDeps {
  client: RelayCaller | null;
  /** 会话在设备上的实况工作目录；空串表示此刻拿不到目录。 */
  cwd: string;
  /** 设备在线状态；false 时不发请求直接归为离线。 */
  deviceOnline?: boolean | null;
}

function classifyWorkspaceError(err: unknown): Error & WorkspaceFailure {
  if (
    err instanceof RelayError &&
    (err.code === -1 || err.timedOut || err.notSent)
  ) {
    return createWorkspaceError("offline");
  }
  return createWorkspaceError("error");
}

function requireReady(
  deps: WorkspacePortDeps,
  rootArg: string,
): {
  client: RelayCaller;
  root: string;
} {
  if (!deps.client || deps.deviceOnline === false) {
    throw createWorkspaceError("offline");
  }
  const root = rootArg || deps.cwd;
  if (!root) {
    throw createWorkspaceError("error");
  }
  return { client: deps.client, root };
}

export function createWorkspacePort(deps: WorkspacePortDeps): WorkspacePort {
  return {
    async listDir({
      root,
      relPath,
      showIgnored,
    }): Promise<WorkspaceListDirResult> {
      const { client, root: effectiveRoot } = requireReady(deps, root);
      const raw = await client
        .request(rpcMethods.workspaceFsListDir, {
          root: effectiveRoot,
          relPath,
          includeIgnored: showIgnored,
        })
        .catch((err: unknown) => {
          throw classifyWorkspaceError(err);
        });
      return {
        path: raw?.path ?? "",
        entries: Array.isArray(raw?.entries)
          ? raw.entries.map((entry) => ({
              name: entry.name,
              isDir: entry.isDir === true,
              size: Number(entry.size ?? 0),
              gitIgnored: entry.gitIgnored === true,
            }))
          : [],
        truncated: raw?.truncated === true,
      };
    },

    async searchFiles({
      root,
      query,
      showIgnored,
    }): Promise<WorkspaceSearchFilesResult> {
      const { client, root: effectiveRoot } = requireReady(deps, root);
      const raw = await client
        .request(rpcMethods.workspaceFsSearchFiles, {
          root: effectiveRoot,
          query,
          includeIgnored: showIgnored,
        })
        .catch((err: unknown) => {
          throw classifyWorkspaceError(err);
        });
      return {
        hits: Array.isArray(raw?.hits)
          ? raw.hits.map((hit) => ({
              path: hit.path,
              isDir: hit.isDir === true,
            }))
          : [],
        truncated: raw?.truncated === true,
      };
    },

    async gitChanges({ root }): Promise<WorkspaceGitChangesResult> {
      const { client, root: effectiveRoot } = requireReady(deps, root);
      const raw = await client
        .request(rpcMethods.workspaceFsGitChanges, {
          root: effectiveRoot,
          scope: "uncommitted",
          baseRef: "",
        })
        .catch((err: unknown) => {
          throw classifyWorkspaceError(err);
        });
      return {
        notARepo: raw?.notARepo === true,
        truncated: raw?.truncated === true,
        changes: Array.isArray(raw?.changes)
          ? raw.changes.map((c) => ({
              path: c.path,
              ...(c.oldPath ? { oldPath: c.oldPath } : {}),
              status: c.status,
              added: c.added,
              deleted: c.deleted,
              binary: c.binary === true,
            }))
          : [],
      };
    },

    async gitState({ root }): Promise<WorkspaceGitState> {
      const { client, root: effectiveRoot } = requireReady(deps, root);
      const raw = await client
        .request(rpcMethods.workspaceFsGitState, {
          root: effectiveRoot,
        })
        .catch((err: unknown) => {
          throw classifyWorkspaceError(err);
        });
      return {
        notARepo: raw?.notARepo === true,
        branch: raw?.branch ?? "",
        worktree: raw?.worktree ?? "",
        dirty: raw?.dirty ?? 0,
        ahead: raw?.ahead ?? 0,
        behind: raw?.behind ?? 0,
        hasUpstream: raw?.hasUpstream === true,
        commonDir: raw?.commonDir ?? "",
      };
    },
  };
}

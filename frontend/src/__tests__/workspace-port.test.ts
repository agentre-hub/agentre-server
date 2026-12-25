import { describe, expect, it, vi } from "vitest";
import {
  ErrCodeWorkspaceFSNoCwd,
  ErrCodeWorkspaceFSNotFound,
  ErrCodeWorkspaceFSPathRefused,
  rpcMethods,
} from "@agentre-hub/agentre-wire";
import {
  workspaceFailureKind,
  workspaceFailureUserMessage,
} from "@agentre-hub/agentre-ui";

import {
  disconnected,
  RelayError,
  relayRequestTimeoutError,
} from "@/lib/relayClient";
import { createWorkspacePort } from "@/lib/workspacePort";

describe("createWorkspacePort", () => {
  it("listDir 经中继调用 workspaceFsListDir 并映射条目与截断标记", async () => {
    const request = vi.fn().mockResolvedValue({
      path: "/srv/work/src",
      entries: [
        {
          name: "components",
          isDir: true,
          size: 0n,
          modTime: 100n,
          gitIgnored: false,
        },
        {
          name: "index.ts",
          isDir: false,
          size: 42n,
          modTime: 200n,
          gitIgnored: true,
        },
      ],
      truncated: true,
    });
    const port = createWorkspacePort({
      client: { request } as never,
      cwd: "/srv/work",
      deviceOnline: true,
    });

    const result = await port.listDir({
      root: "",
      relPath: "src",
      showIgnored: true,
    });

    expect(request).toHaveBeenCalledWith(rpcMethods.workspaceFsListDir, {
      root: "/srv/work",
      relPath: "src",
      includeIgnored: true,
    });
    expect(result).toEqual({
      path: "/srv/work/src",
      entries: [
        { name: "components", isDir: true, size: 0, gitIgnored: false },
        { name: "index.ts", isDir: false, size: 42, gitIgnored: true },
      ],
      truncated: true,
    });
  });

  it("searchFiles 经中继调用 workspaceFsSearchFiles 并映射命中列表", async () => {
    const request = vi.fn().mockResolvedValue({
      hits: [
        { path: "src/app.tsx", isDir: false },
        { path: "src/app", isDir: true },
      ],
      truncated: false,
    });
    const port = createWorkspacePort({
      client: { request } as never,
      cwd: "/srv/work",
      deviceOnline: true,
    });

    const result = await port.searchFiles({
      root: "",
      query: "app",
      showIgnored: false,
    });

    expect(request).toHaveBeenCalledWith(rpcMethods.workspaceFsSearchFiles, {
      root: "/srv/work",
      query: "app",
      includeIgnored: false,
    });
    expect(result).toEqual({
      hits: [
        { path: "src/app.tsx", isDir: false },
        { path: "src/app", isDir: true },
      ],
      truncated: false,
    });
  });

  it("gitChanges 经中继调用 workspaceFsGitChanges（scope=uncommitted）并映射变更列表", async () => {
    const request = vi.fn().mockResolvedValue({
      notARepo: false,
      truncated: false,
      changes: [
        {
          path: "src/a.ts",
          oldPath: "",
          status: "modified",
          added: 3,
          deleted: 1,
          binary: false,
        },
        {
          path: "src/new.ts",
          oldPath: "src/old.ts",
          status: "renamed",
          added: 0,
          deleted: 0,
          binary: false,
        },
      ],
    });
    const port = createWorkspacePort({
      client: { request } as never,
      cwd: "/srv/work",
      deviceOnline: true,
    });

    const result = await port.gitChanges({ root: "" });

    expect(request).toHaveBeenCalledWith(rpcMethods.workspaceFsGitChanges, {
      root: "/srv/work",
      scope: "uncommitted",
      baseRef: "",
    });
    expect(result).toEqual({
      notARepo: false,
      truncated: false,
      changes: [
        {
          path: "src/a.ts",
          status: "modified",
          added: 3,
          deleted: 1,
          binary: false,
        },
        {
          path: "src/new.ts",
          oldPath: "src/old.ts",
          status: "renamed",
          added: 0,
          deleted: 0,
          binary: false,
        },
      ],
    });
  });

  it("gitState 经中继调用 workspaceFsGitState 并映射仓库状态", async () => {
    const request = vi.fn().mockResolvedValue({
      notARepo: false,
      branch: "feat/app-panels",
      worktree: "app-panels",
      dirty: 2,
      ahead: 1,
      behind: 0,
      hasUpstream: true,
      commonDir: "/srv/work/.git",
    });
    const port = createWorkspacePort({
      client: { request } as never,
      cwd: "/srv/work",
      deviceOnline: true,
    });

    const result = await port.gitState({ root: "" });

    expect(request).toHaveBeenCalledWith(rpcMethods.workspaceFsGitState, {
      root: "/srv/work",
    });
    expect(result).toEqual({
      notARepo: false,
      branch: "feat/app-panels",
      worktree: "app-panels",
      dirty: 2,
      ahead: 1,
      behind: 0,
      hasUpstream: true,
      commonDir: "/srv/work/.git",
    });
  });
});

describe("createWorkspacePort 错误归类", () => {
  it("没有 client 时全部方法归为 offline 且不发请求", async () => {
    const port = createWorkspacePort({
      client: null,
      cwd: "/srv/work",
      deviceOnline: true,
    });

    for (const call of [
      () => port.listDir({ root: "", relPath: "", showIgnored: false }),
      () => port.searchFiles({ root: "", query: "a", showIgnored: false }),
      () => port.gitChanges({ root: "" }),
      () => port.gitState({ root: "" }),
    ]) {
      const err = await call().catch((e) => e);
      expect(workspaceFailureKind(err)).toBe("offline");
      expect(workspaceFailureUserMessage(err)).toBeUndefined();
    }
  });

  it("deviceOnline 为 false 时归为 offline 且不发请求", async () => {
    const request = vi.fn();
    const port = createWorkspacePort({
      client: { request } as never,
      cwd: "/srv/work",
      deviceOnline: false,
    });

    const err = await port.gitChanges({ root: "" }).catch((e) => e);
    expect(workspaceFailureKind(err)).toBe("offline");
    expect(workspaceFailureUserMessage(err)).toBeUndefined();
    expect(request).not.toHaveBeenCalled();
  });

  it("中继断开（code=-1）与请求超时（timedOut）归为 offline", async () => {
    for (const rawErr of [
      disconnected(),
      new RelayError(-1, "relay: 连接已断开", null),
      relayRequestTimeoutError(),
    ]) {
      const port = createWorkspacePort({
        client: { request: vi.fn().mockRejectedValue(rawErr) } as never,
        cwd: "/srv/work",
        deviceOnline: true,
      });

      const err = await port
        .listDir({ root: "", relPath: "", showIgnored: false })
        .catch((e) => e);
      expect(workspaceFailureKind(err)).toBe("offline");
      expect(workspaceFailureUserMessage(err)).toBeUndefined();
    }
  });

  it("机器返回的英文错误归为 error 且不透出原文 userMessage", async () => {
    for (const rawErr of [
      new RelayError(
        ErrCodeWorkspaceFSPathRefused,
        "workspacefs: path refused",
        null,
      ),
      new RelayError(
        ErrCodeWorkspaceFSNotFound,
        "workspacefs: not found",
        null,
      ),
      new RelayError(ErrCodeWorkspaceFSNoCwd, "workspacefs: no cwd", null),
      new Error("unexpected raw english error from daemon"),
    ]) {
      const port = createWorkspacePort({
        client: { request: vi.fn().mockRejectedValue(rawErr) } as never,
        cwd: "/srv/work",
        deviceOnline: true,
      });

      const err = await port.gitChanges({ root: "" }).catch((e) => e);
      expect(workspaceFailureKind(err)).toBe("error");
      expect(workspaceFailureUserMessage(err)).toBeUndefined();
    }
  });

  it("在线但 cwd 为空时不往线上发空 root，归为 error", async () => {
    const request = vi.fn();
    const port = createWorkspacePort({
      client: { request } as never,
      cwd: "",
      deviceOnline: true,
    });

    const err = await port
      .listDir({ root: "", relPath: "", showIgnored: false })
      .catch((e) => e);
    expect(workspaceFailureKind(err)).toBe("error");
    expect(workspaceFailureUserMessage(err)).toBeUndefined();
    expect(request).not.toHaveBeenCalled();
  });
});

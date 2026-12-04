/**
 * 输入框里那份 Skill 补全（`useSessionSkillCommands`）。
 *
 * 它要拼齐三样事实，来路各不相同，这正是它存在的理由：
 *   · **问哪台机器** —— 这条会话跑在哪（会话的目标设备指纹）；
 *   · **带哪份授权** —— 成员的技能授权存在组织架构库里（engine.skill_grants_json，
 *     按授权时的运行时认），那台机器上没有；
 *   · **在哪个目录** —— 项目级 skill 只在这一轮的 cwd 下才解析得出来。
 *
 * 拼不齐就一条都不问：发一次注定答错的调用，代价是菜单里出现一批叫不动的名字。
 */
import { renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "@/lib/api";
import { fetchSkillCommands } from "@/lib/skillCatalog";

import { useSessionSkillCommands } from "@/hooks/use-session-skill-commands";

vi.mock("@/lib/api", () => ({ api: vi.fn() }));
// 只替中继那一次调用：`parseSkillAuthorizations` 是同模块里的纯函数，整块 mock
// 掉会让它变成 undefined，于是授权解析静默失败成空授权——正是本用例要钉的那格。
vi.mock("@/lib/skillCatalog", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/skillCatalog")>()),
  fetchSkillCommands: vi.fn(),
}));

const mockedApi = vi.mocked(api);
const mockedFetch = vi.mocked(fetchSkillCommands);

/** 一份组织读端点的应答：一个 agent，授权是对 claudecode 做的。 */
const ORG = {
  agents: [
    {
      sync_id: "agent-1",
      engine: {
        exec_constraint: { mode: "any" },
        skill_grants_runtime: "claudecode",
        skill_grants_json: '[{"id":"superpowers@official","enabled":true}]',
      },
    },
  ],
};

beforeEach(() => {
  mockedApi.mockReset();
  mockedFetch.mockReset();
  mockedApi.mockResolvedValue(ORG as never);
  mockedFetch.mockResolvedValue({ commands: [], discovery: "ok" });
});

describe("useSessionSkillCommands", () => {
  it("把成员对这种运行时的授权与这一轮的 cwd 一起报给会话所在的机器", async () => {
    mockedFetch.mockResolvedValue({
      commands: [{ name: "cago", description: "cago 框架" }],
      discovery: "ok",
    });

    const { result } = renderHook(() =>
      useSessionSkillCommands({
        agentSyncId: "agent-1",
        backendType: "claudecode",
        fingerprint: "fp-here",
        cwd: "/srv/project",
      }),
    );

    await waitFor(() =>
      expect(result.current).toEqual([
        { name: "cago", description: "cago 框架" },
      ]),
    );
    expect(mockedFetch).toHaveBeenCalledWith({
      fingerprint: "fp-here",
      backendType: "claudecode",
      cwd: "/srv/project",
      authorized: [{ id: "superpowers@official", enabled: true }],
    });
  });

  it("授权是对另一种运行时做的时按空授权问 —— 机器仍答得出它自己的 skill", async () => {
    mockedFetch.mockResolvedValue({
      commands: [{ name: "init" }],
      discovery: "ok",
    });

    const { result } = renderHook(() =>
      useSessionSkillCommands({
        agentSyncId: "agent-1",
        backendType: "codex",
        fingerprint: "fp-here",
        cwd: "",
      }),
    );

    await waitFor(() => expect(result.current).toHaveLength(1));
    expect(mockedFetch).toHaveBeenCalledWith(
      expect.objectContaining({ backendType: "codex", authorized: [] }),
    );
  });

  it("没有指纹或没有 backend 时一次都不问", async () => {
    const { result, rerender } = renderHook(
      (props: { fingerprint: string; backendType: string }) =>
        useSessionSkillCommands({
          agentSyncId: "agent-1",
          cwd: "",
          ...props,
        }),
      { initialProps: { fingerprint: "", backendType: "claudecode" } },
    );

    expect(result.current).toEqual([]);
    rerender({ fingerprint: "fp-here", backendType: "" });
    await Promise.resolve();
    expect(result.current).toEqual([]);
    expect(mockedFetch).not.toHaveBeenCalled();
  });

  it("这台机器答不出时给空清单 —— 输入框照常能用，只是没有补全", async () => {
    mockedFetch.mockRejectedValue(new Error("拨不通"));

    const { result } = renderHook(() =>
      useSessionSkillCommands({
        agentSyncId: "agent-1",
        backendType: "claudecode",
        fingerprint: "fp-here",
        cwd: "",
      }),
    );

    await waitFor(() => expect(mockedFetch).toHaveBeenCalled());
    expect(result.current).toEqual([]);
  });

  it("组织读端点失败也不阻断：按空授权照问一次", async () => {
    mockedApi.mockRejectedValue(new Error("401"));
    mockedFetch.mockResolvedValue({
      commands: [{ name: "init" }],
      discovery: "ok",
    });

    const { result } = renderHook(() =>
      useSessionSkillCommands({
        agentSyncId: "agent-1",
        backendType: "claudecode",
        fingerprint: "fp-here",
        cwd: "",
      }),
    );

    await waitFor(() => expect(result.current).toHaveLength(1));
    expect(mockedFetch).toHaveBeenCalledWith(
      expect.objectContaining({ authorized: [] }),
    );
  });
});

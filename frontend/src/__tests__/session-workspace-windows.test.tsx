import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";
import { useCallback, useLayoutEffect, useState } from "react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useConsoleToolWindows } from "@/components/session/toolwindows";
import { ConsoleToolWindowLayout } from "@/components/session/toolwindows/ConsoleToolWindowLayout";
import {
  consoleToolWindowLayout,
  TOOL_WINDOW_LAYOUT_KEY,
} from "@/components/session/toolwindows/layout";
import { makeConsoleSession } from "@/components/session/toolwindows/__tests__/console-session";
import type { ConsoleToolWindowSession } from "@/components/session/toolwindows/session";
import i18n from "@/i18n";
import type { RelayClient } from "@/lib/relayClient";
import { makeDevice } from "./review-fixtures";

vi.mock("@/lib/reviewPorts", () => ({
  createWebReviewPorts: () => ({
    listForConversation: vi.fn().mockResolvedValue([]),
    subscribe: () => () => {},
  }),
}));

function Harness({
  session,
  onWindows,
}: {
  session: ConsoleToolWindowSession;
  onWindows?: (
    windows: ReturnType<typeof useConsoleToolWindows>["windows"],
  ) => void;
}) {
  const { windows } = useConsoleToolWindows(session);
  // 只看真正画出来的那些渲染。
  useLayoutEffect(() => {
    onWindows?.(windows);
  });
  return (
    <ThemeProvider>
      <ConsoleToolWindowLayout
        windows={windows}
        projectId={session.projectId}
        docked={true}
      >
        <div>transcript</div>
      </ConsoleToolWindowLayout>
    </ThemeProvider>
  );
}

function renderHarness(
  session: ConsoleToolWindowSession,
  onWindows?: (
    windows: ReturnType<typeof useConsoleToolWindows>["windows"],
  ) => void,
) {
  return render(
    <MemoryRouter>
      <Harness session={session} onWindows={onWindows} />
    </MemoryRouter>,
  );
}

describe("控制台变更与目录窗口", () => {
  beforeEach(async () => {
    window.localStorage.removeItem(TOOL_WINDOW_LAYOUT_KEY);
    consoleToolWindowLayout.rehydrate();
    await i18n.changeLanguage("zh-CN");
  });

  afterEach(() => {
    vi.clearAllMocks();
  });

  it("「变更」没打开也有计数，打开不再多取一次；「目录」显示后才取数", async () => {
    const request = vi.fn().mockImplementation(async (method) => {
      if (method === rpcMethods.workspaceFsGitChanges) {
        return {
          notARepo: false,
          truncated: false,
          changes: [
            { path: "src/a.ts", status: "modified", added: 2, deleted: 1 },
            { path: "src/b.ts", status: "untracked", added: 5, deleted: 0 },
          ],
        };
      }
      if (method === rpcMethods.workspaceFsListDir) {
        return {
          path: "/srv/work",
          entries: [{ name: "README.md", isDir: false, size: 10n }],
          truncated: false,
        };
      }
      if (method === rpcMethods.workspaceFsGitState) {
        return { notARepo: false, branch: "main", dirty: 2 };
      }
      return {};
    });

    // 先把 changes 与 directory 都藏起来
    consoleToolWindowLayout.getState().setScope("project");
    consoleToolWindowLayout.getState().hide("changes");
    consoleToolWindowLayout.getState().hide("directory");

    let latestWindows: ReturnType<typeof useConsoleToolWindows>["windows"] = [];
    const session = makeConsoleSession({
      client: { request } as unknown as RelayClient,
    });
    renderHarness(session, (ws) => {
      latestWindows = ws;
    });

    const count = () => latestWindows.find((w) => w.id === "changes")?.count;
    await waitFor(() => expect(count()).toBe(2));
    expect(request.mock.calls.map(([method]) => method)).toEqual([
      rpcMethods.workspaceFsGitChanges,
    ]);

    // 切显示变更与目录
    act(() => {
      consoleToolWindowLayout.getState().show("changes");
      consoleToolWindowLayout.getState().show("directory");
    });

    await waitFor(() => {
      expect(screen.getByText("a.ts")).toBeTruthy();
      expect(screen.getByText("README.md")).toBeTruthy();
    });

    expect(count()).toBe(2);
    expect(
      request.mock.calls.filter(
        ([method]) => method === rpcMethods.workspaceFsGitChanges,
      ),
    ).toHaveLength(1);
    expect(screen.getByText("main")).toBeTruthy();
  });

  it("点击变更或目录里的文件调用 session.openFile，不传桌面端系统打开能力", async () => {
    const request = vi.fn().mockImplementation(async (method) => {
      if (method === rpcMethods.workspaceFsGitChanges) {
        return {
          notARepo: false,
          changes: [{ path: "src/a.ts", status: "modified" }],
        };
      }
      if (method === rpcMethods.workspaceFsListDir) {
        return {
          path: "/srv/work",
          entries: [{ name: "README.md", isDir: false, size: 10n }],
          truncated: false,
        };
      }
      if (method === rpcMethods.workspaceFsGitState) {
        return { notARepo: false, branch: "main", dirty: 1 };
      }
      return {};
    });

    const openFile = vi.fn(() => true);
    renderHarness(
      makeConsoleSession({
        client: { request } as unknown as RelayClient,
        openFile,
      }),
    );

    await waitFor(() => {
      expect(screen.getByText("a.ts")).toBeTruthy();
      expect(screen.getByText("README.md")).toBeTruthy();
    });

    fireEvent.click(screen.getByText("a.ts"));
    expect(openFile).toHaveBeenCalledWith("src/a.ts");

    fireEvent.click(screen.getByText("README.md"));
    expect(openFile).toHaveBeenCalledWith("README.md");

    // 右键菜单里不应出现桌面端专属能力
    fireEvent.contextMenu(screen.getByText("README.md"));
    expect(
      screen.queryByText(/在访达中显示|在资源管理器中显示|Reveal/),
    ).toBeNull();
    expect(
      screen.queryByText(/使用系统默认应用打开|Open externally/),
    ).toBeNull();
  });

  it("一轮结束：显示着的都刷新；藏起来的「目录」不刷新，「变更」刷新计数", async () => {
    let callCount = 0;
    const request = vi.fn().mockImplementation(async (method) => {
      if (method === rpcMethods.workspaceFsGitChanges) {
        callCount += 1;
        return {
          notARepo: false,
          changes:
            callCount === 1
              ? [{ path: "first.ts", status: "modified" }]
              : [
                  { path: "first.ts", status: "modified" },
                  { path: "second.ts", status: "added" },
                ],
        };
      }
      if (method === rpcMethods.workspaceFsListDir) {
        return { path: "/srv/work", entries: [], truncated: false };
      }
      if (method === rpcMethods.workspaceFsGitState) {
        return { notARepo: false, branch: "main", dirty: 0 };
      }
      return {};
    });

    const client = { request } as unknown as RelayClient;
    const { rerender } = renderHarness(
      makeConsoleSession({ client, turnEpoch: 0 }),
    );

    await waitFor(() => {
      expect(screen.getByText("first.ts")).toBeTruthy();
    });

    rerender(
      <MemoryRouter>
        <Harness session={makeConsoleSession({ client, turnEpoch: 1 })} />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText("second.ts")).toBeTruthy();
    });

    // 隐藏后再变 turnEpoch
    act(() => {
      consoleToolWindowLayout.getState().hide("changes");
      consoleToolWindowLayout.getState().hide("directory");
    });
    request.mockClear();

    rerender(
      <MemoryRouter>
        <Harness session={makeConsoleSession({ client, turnEpoch: 2 })} />
      </MemoryRouter>,
    );
    await waitFor(() => expect(request).toHaveBeenCalled());
    await act(async () => {});
    expect(request.mock.calls.map(([method]) => method)).toEqual([
      rpcMethods.workspaceFsGitChanges,
    ]);
  });

  it("设备离线（即使 cwd 为空）显示离线与重试；设备重新上线后自动恢复", async () => {
    const request = vi.fn().mockImplementation(async (method) => {
      if (method === rpcMethods.workspaceFsGitChanges) {
        return {
          notARepo: false,
          changes: [{ path: "recovered.ts", status: "modified" }],
        };
      }
      if (method === rpcMethods.workspaceFsListDir) {
        return {
          path: "/srv/work",
          entries: [{ name: "recovered-dir.txt", isDir: false, size: 1n }],
          truncated: false,
        };
      }
      if (method === rpcMethods.workspaceFsGitState) {
        return { notARepo: false, branch: "main", dirty: 1 };
      }
      return {};
    });

    const { rerender } = renderHarness(
      makeConsoleSession({
        device: makeDevice({ fingerprint: "fp-1", online: false }),
        deviceOnline: false,
        client: null,
        cwd: "",
      }),
    );

    await waitFor(() => {
      expect(screen.getAllByRole("button", { name: "重试" }).length).toBe(2);
    });
    expect(request).not.toHaveBeenCalled();

    // 设备重新上线且拿到实况 cwd -> 自动恢复
    rerender(
      <MemoryRouter>
        <Harness
          session={makeConsoleSession({
            device: makeDevice({ fingerprint: "fp-1", online: true }),
            deviceOnline: true,
            client: { request } as unknown as RelayClient,
            cwd: "/srv/work",
          })}
        />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText("recovered.ts")).toBeTruthy();
      expect(screen.getByText("recovered-dir.txt")).toBeTruthy();
    });
  });

  it("在线但拿不到 cwd 时给出空状态，不发请求且不一直加载", async () => {
    const request = vi.fn();
    renderHarness(
      makeConsoleSession({
        deviceOnline: true,
        client: { request } as unknown as RelayClient,
        cwd: "",
      }),
    );

    await waitFor(() => {
      expect(screen.queryByRole("status")).toBeNull();
    });
    expect(request).not.toHaveBeenCalled();
  });

  it("切换会话后旧响应不会覆盖新会话状态", async () => {
    let resolveOldChanges!: (value: unknown) => void;
    const oldClient = {
      request: vi.fn().mockImplementation((method) => {
        if (method === rpcMethods.workspaceFsGitChanges) {
          return new Promise((resolve) => {
            resolveOldChanges = resolve;
          });
        }
        return Promise.resolve({
          path: "/srv/old",
          entries: [],
          truncated: false,
          notARepo: true,
        });
      }),
    } as unknown as RelayClient;

    const newClient = {
      request: vi.fn().mockImplementation(async (method) => {
        if (method === rpcMethods.workspaceFsGitChanges) {
          return {
            notARepo: false,
            changes: [{ path: "new-session.ts", status: "modified" }],
          };
        }
        if (method === rpcMethods.workspaceFsListDir) {
          return {
            path: "/srv/new",
            entries: [{ name: "new-file.txt", isDir: false, size: 1n }],
            truncated: false,
          };
        }
        return { notARepo: false, branch: "new-branch", dirty: 1 };
      }),
    } as unknown as RelayClient;

    const { rerender } = renderHarness(
      makeConsoleSession({
        conversation: "019378a0-0000-7000-8000-000000000001",
        client: oldClient,
        cwd: "/srv/old",
      }),
    );

    // 切到新会话
    rerender(
      <MemoryRouter>
        <Harness
          session={makeConsoleSession({
            conversation: "019378a0-0000-7000-8000-000000000002",
            client: newClient,
            cwd: "/srv/new",
          })}
        />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText("new-session.ts")).toBeTruthy();
    });

    // 旧会话的迟到响应落定，不能覆盖新会话
    await act(async () => {
      resolveOldChanges({
        notARepo: false,
        changes: [{ path: "stale-old-session.ts", status: "modified" }],
      });
      await Promise.resolve();
    });

    expect(screen.getByText("new-session.ts")).toBeTruthy();
    expect(screen.queryByText("stale-old-session.ts")).toBeNull();
  });

  it("显示、重试之前先重问会话目录：目录没变只取一次数，变了取新目录", async () => {
    const roots: string[] = [];
    let missing = false;
    const request = vi.fn().mockImplementation(async (method, body) => {
      if (method === rpcMethods.workspaceFsGitChanges) {
        roots.push(body.root);
        if (missing) throw new Error("no such directory");
        return {
          notARepo: false,
          changes: [{ path: "src/a.ts", status: "modified" }],
        };
      }
      return { path: "", entries: [], truncated: false, notARepo: true };
    });
    let cwd = "/srv/work";
    const refreshCwd = vi.fn();
    const client = { request } as unknown as RelayClient;
    function Page() {
      const [known, setKnown] = useState(cwd);
      refreshCwd.mockImplementation(async () => {
        setKnown(cwd);
        return cwd;
      });
      return (
        <Harness
          session={makeConsoleSession({ client, cwd: known, refreshCwd })}
        />
      );
    }
    render(
      <MemoryRouter>
        <Page />
      </MemoryRouter>,
    );
    await screen.findByText("a.ts");
    expect(roots).toEqual(["/srv/work"]);
    expect(refreshCwd).toHaveBeenCalled();

    // 桌面端把项目挪了地方：会话页还拿着旧目录，再打开窗口就读新的。
    const toggle = (action: "show" | "hide") =>
      act(() => consoleToolWindowLayout.getState()[action]("changes"));
    toggle("hide");
    cwd = "/srv/moved";
    missing = true;
    toggle("show");
    const changes = () =>
      document.querySelector<HTMLElement>('[data-tool-window="changes"]')!;
    const retry = await waitFor(() =>
      within(changes()).getByRole("button", { name: "重试" }),
    );
    expect(roots.at(-1)).toBe("/srv/moved");

    cwd = "/srv/again";
    missing = false;
    fireEvent.click(retry);
    await screen.findByText("a.ts");
    expect([...new Set(roots)]).toEqual([
      "/srv/work",
      "/srv/moved",
      "/srv/again",
    ]);
  });

  it("目录还是空的：窗口显示出来就问一次设备，藏着不问", async () => {
    const refreshCwd = vi.fn(async () => "");
    consoleToolWindowLayout.getState().hide("changes");
    consoleToolWindowLayout.getState().hide("directory");
    renderHarness(
      makeConsoleSession({
        client: { request: vi.fn() } as unknown as RelayClient,
        cwd: "",
        refreshCwd,
      }),
    );
    expect(refreshCwd).not.toHaveBeenCalled();
    for (const id of ["changes", "directory"]) {
      act(() => consoleToolWindowLayout.getState().show(id));
      expect(refreshCwd).toHaveBeenCalledTimes(1);
      act(() => consoleToolWindowLayout.getState().hide(id));
      refreshCwd.mockClear();
    }
  });

  it("还没准备好时「变更」不请求、没有计数；设备状态晚到不重取", async () => {
    const request = vi.fn().mockResolvedValue({
      notARepo: false,
      changes: [{ path: "src/a.ts", status: "modified" }],
    });
    const connected = { request } as unknown as RelayClient;
    consoleToolWindowLayout.getState().hide("changes");
    consoleToolWindowLayout.getState().hide("directory");
    let count: number | null | undefined;
    const refreshCwd = vi.fn(async () => "/srv/work");
    const page = (over: Partial<ConsoleToolWindowSession>) => (
      <MemoryRouter>
        <Harness
          session={makeConsoleSession({ refreshCwd, ...over })}
          onWindows={(windows) => {
            count = windows.find((w) => w.id === "changes")?.count;
          }}
        />
      </MemoryRouter>
    );
    const { rerender } = render(
      page({ client: null, cwd: "", device: null, deviceOnline: null }),
    );
    for (const over of [
      { client: null, cwd: "/srv/work" },
      { client: connected, cwd: "" },
      { client: connected, cwd: "/srv/work", deviceOnline: false },
    ]) {
      rerender(page(over));
      await act(async () => {});
      expect(count).toBeUndefined();
    }
    expect(request).not.toHaveBeenCalled();
    expect(refreshCwd).not.toHaveBeenCalled();

    // 中继先连上，设备清单后到。
    const online = { client: connected, cwd: "/srv/work" };
    rerender(page({ ...online, device: null, deviceOnline: null }));
    await waitFor(() => expect(count).toBe(1));
    rerender(page(online));
    await act(async () => {});
    expect(count).toBe(1);
    expect(request).toHaveBeenCalledTimes(1);
  });

  it("换会话：上一条的计数一次都不出现在下一条上", async () => {
    let answer: (changes: unknown[]) => void = () => {};
    const client = {
      request: vi.fn(
        () =>
          new Promise((resolve) => {
            answer = (changes) => resolve({ notARepo: false, changes });
          }),
      ),
    } as unknown as RelayClient;
    consoleToolWindowLayout.getState().hide("changes");
    consoleToolWindowLayout.getState().hide("directory");
    const seen: [string, number | null | undefined][] = [];
    const refreshCwd = async () => "/srv/work";
    const page = (conversation: string) => (
      <MemoryRouter>
        <Harness
          session={makeConsoleSession({ client, conversation, refreshCwd })}
          onWindows={(windows) =>
            seen.push([
              conversation,
              windows.find((w) => w.id === "changes")?.count,
            ])
          }
        />
      </MemoryRouter>
    );
    // 两条会话在同一台机器的同一个目录里：中继与目录都不变。
    const { rerender } = render(page("a"));
    await act(async () => {});
    await act(async () => answer([{ path: "x.ts", status: "modified" }]));
    expect(seen.at(-1)).toEqual(["a", 1]);

    const late = answer;
    rerender(page("b"));
    await act(async () => {});
    await act(async () => late([{ path: "x.ts" }, { path: "y.ts" }]));
    expect(seen.filter(([id]) => id === "b").map(([, n]) => n)).not.toContain(
      1,
    );
    await act(async () =>
      answer([{ path: "1" }, { path: "2" }, { path: "3" }]),
    );
    expect(seen.at(-1)).toEqual(["b", 3]);
  });

  it("目录没了（清掉本机路径、目录已删除）：回到空状态，不再读旧目录", async () => {
    const request = vi.fn().mockResolvedValue({
      path: "",
      entries: [{ name: "README.md", isDir: false, size: 1n }],
      changes: [{ path: "src/a.ts", status: "modified" }],
    });
    const client = { request } as unknown as RelayClient;
    let current = "/srv/work";
    function Page() {
      const [cwd, setCwd] = useState(current);
      const [turnEpoch, setTurnEpoch] = useState(0);
      const refreshCwd = useCallback(async () => {
        setCwd(current);
        return current;
      }, []);
      return (
        <>
          <button onClick={() => setTurnEpoch((n) => n + 1)}>reload</button>
          <Harness
            session={makeConsoleSession({ client, cwd, refreshCwd, turnEpoch })}
          />
        </>
      );
    }
    render(
      <MemoryRouter>
        <Page />
      </MemoryRouter>,
    );
    await screen.findByText("a.ts");
    await screen.findByText("README.md");

    current = "";
    request.mockClear();
    fireEvent.click(screen.getByText("reload"));
    await waitFor(() => {
      expect(screen.queryByText("a.ts")).toBeNull();
      expect(screen.queryByText("README.md")).toBeNull();
    });
    expect(screen.getAllByText("这个会话没有工作目录")).toHaveLength(2);
    expect(screen.queryByRole("button", { name: "重试" })).toBeNull();
    expect(request).not.toHaveBeenCalled();
  });
});

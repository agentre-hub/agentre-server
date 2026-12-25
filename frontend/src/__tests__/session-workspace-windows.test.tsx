import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useConsoleToolWindows } from "@/components/session/toolwindows";
import { ConsoleToolWindowLayout } from "@/components/session/toolwindows/ConsoleToolWindowLayout";
import {
  consoleToolWindowLayout,
  TOOL_WINDOW_LAYOUT_KEY,
} from "@/components/session/toolwindows/layout";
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

function makeSession(
  overrides: Partial<ConsoleToolWindowSession> = {},
): ConsoleToolWindowSession {
  return {
    conversation: "019378a0-0000-7000-8000-000000000001",
    hasProject: true,
    savedToAccount: true,
    messages: [],
    events: [],
    earlier: {
      source: "mirror",
      history: 0,
      hasBefore: false,
      loading: false,
      capped: false,
      failed: false,
      failures: 0,
      oldestSeq: 1,
    },
    loadEarlier: vi.fn(),
    scrollRef: { current: null },
    scrollToMessage: vi.fn(),
    jumpToBottom: vi.fn(),
    info: {
      agent: null,
      modelLabel: "",
      reasoningEffort: "",
      permissionMode: "",
      contextWindow: 0,
      cliSessionId: "",
    },
    arrange: {
      context: {
        conversationId: "019378a0-0000-7000-8000-000000000001",
      } as never,
      agentName: undefined,
      sendNow: vi.fn(),
    },
    device: makeDevice({ fingerprint: "fp-1", online: true }),
    deviceOnline: true,
    client: null,
    cwd: "/srv/work",
    openFile: vi.fn(() => true),
    turnEpoch: 0,
    ...overrides,
  };
}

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
  onWindows?.(windows);
  return (
    <ThemeProvider>
      <ConsoleToolWindowLayout
        windows={windows}
        hasProject={session.hasProject}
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

  it("窗口不可见时不发请求；显示后才取数，且变更计数与桌面端口径一致", async () => {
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
    const session = makeSession({
      client: { request } as unknown as RelayClient,
    });
    renderHarness(session, (ws) => {
      latestWindows = ws;
    });

    // 不可见时不请求
    await act(async () => {
      await Promise.resolve();
    });
    expect(request).not.toHaveBeenCalled();

    // 切显示变更与目录
    act(() => {
      consoleToolWindowLayout.getState().show("changes");
      consoleToolWindowLayout.getState().show("directory");
    });

    await waitFor(() => {
      expect(screen.getByText("a.ts")).toBeTruthy();
      expect(screen.getByText("README.md")).toBeTruthy();
    });

    const changesWin = latestWindows.find((w) => w.id === "changes");
    expect(changesWin?.count).toBe(2);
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
      makeSession({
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

  it("turnEpoch 变化时刷新可见窗口；窗口隐藏时不刷新", async () => {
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
    const { rerender } = renderHarness(makeSession({ client, turnEpoch: 0 }));

    await waitFor(() => {
      expect(screen.getByText("first.ts")).toBeTruthy();
    });

    rerender(
      <MemoryRouter>
        <Harness session={makeSession({ client, turnEpoch: 1 })} />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText("second.ts")).toBeTruthy();
    });

    // 隐藏后再变 turnEpoch，不应再请求
    act(() => {
      consoleToolWindowLayout.getState().hide("changes");
      consoleToolWindowLayout.getState().hide("directory");
    });
    const callsBeforeHide = request.mock.calls.length;

    rerender(
      <MemoryRouter>
        <Harness session={makeSession({ client, turnEpoch: 2 })} />
      </MemoryRouter>,
    );
    await act(async () => {
      await Promise.resolve();
    });
    expect(request.mock.calls.length).toBe(callsBeforeHide);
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
      makeSession({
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
          session={makeSession({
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
      makeSession({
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
      makeSession({
        conversation: "019378a0-0000-7000-8000-000000000001",
        client: oldClient,
        cwd: "/srv/old",
      }),
    );

    // 切到新会话
    rerender(
      <MemoryRouter>
        <Harness
          session={makeSession({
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
});

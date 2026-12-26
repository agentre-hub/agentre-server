import { beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "@/lib/api";
import { createRelationsPort } from "@/lib/relationsPort";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

const mockedApi = vi.mocked(api);
const CONV = "019378a0-0000-7000-8000-000000000001";

function setup() {
  const navigate = vi.fn();
  return { navigate, port: createRelationsPort(CONV, navigate, "未命名对话") };
}

function posted() {
  return mockedApi.mock.calls.map(([path, init]) => [
    path,
    init?.method,
    JSON.parse(String(init?.body)),
  ]);
}

beforeEach(() => {
  mockedApi.mockReset();
});

describe("控制台的 RelationsPort", () => {
  it("列出这条会话关联的任务；任务没有编号，不拿同步标识冒充", async () => {
    mockedApi.mockResolvedValue({
      issues: [
        {
          sync_id: "i1",
          title: "修导出",
          stage: "doing",
          other_session_count: 2,
        },
      ],
    });
    const tasks = await setup().port.listTasks();
    expect(mockedApi).toHaveBeenCalledWith(
      `/v1/workspace/session-issues?conversation_id=${CONV}`,
    );
    expect(tasks).toEqual([
      { id: "i1", title: "修导出", stage: "doing", otherSessionCount: 2 },
    ]);
  });

  it("候选任务带着关键词去问，关键词里的符号原样送到", async () => {
    mockedApi.mockResolvedValue({
      issues: [{ sync_id: "i1", title: "A&B", stage: "todo", linked: true }],
    });
    const found = await setup().port.searchTasks("a&b #1");
    const url = new URL(mockedApi.mock.calls[0][0], "http://x");
    expect(url.pathname).toBe("/v1/workspace/session-issues/candidates");
    expect(Object.fromEntries(url.searchParams)).toEqual({
      conversation_id: CONV,
      keyword: "a&b #1",
    });
    expect(found).toEqual([
      { id: "i1", title: "A&B", stage: "todo", linked: true },
    ]);
  });

  it("关联、新建、取消关联各走一条写", async () => {
    mockedApi.mockResolvedValue({ sync_id: "x", version: 1 });
    const { port } = setup();
    await port.linkTask("i1");
    await port.createLinkedTask("");
    await port.unlinkTask("i1");
    expect(posted()).toEqual([
      [
        "/v1/workspace/session-issues",
        "POST",
        { conversation_id: CONV, issue_sync_id: "i1" },
      ],
      [
        "/v1/workspace/session-issues/create",
        "POST",
        { conversation_id: CONV, title: "" },
      ],
      [
        "/v1/workspace/session-issues/delete",
        "POST",
        { conversation_id: CONV, issue_sync_id: "i1" },
      ],
    ]);
  });

  it("取数与写入失败时抛出，由面板说「加载失败」", async () => {
    mockedApi.mockRejectedValue(new Error("boom"));
    const { port } = setup();
    await expect(port.listTasks()).rejects.toThrow();
    await expect(port.linkTask("i1")).rejects.toThrow();
  });

  it("点任务去看板并打开它，点会话去那条会话", () => {
    const { port, navigate } = setup();
    port.openTask("i 1");
    port.openSession(CONV);
    expect(navigate.mock.calls).toEqual([
      ["/issues?task=i%201"],
      [`/chat/${CONV}`],
    ]);
  });

  const relations = {
    dispatched_by: [
      {
        sync_id: "d-1",
        conversation_id: "c-boss",
        title: "排期",
        agent_name: "Eva",
        method: "agent_call",
        status: "running",
        started_at: 1000,
        duration_ms: 10,
      },
      {
        sync_id: "d-2",
        method: "agrctl_send",
        status: "completed",
        started_at: 2000,
        duration_ms: 10,
      },
    ],
    dispatched: [
      {
        sync_id: "d-3",
        conversation_id: "c-child",
        method: "agrctl_send",
        status: "completed",
        started_at: 1000,
        duration_ms: 3000,
      },
      {
        sync_id: "d-4",
        method: "agrctl_send",
        status: "failed",
        started_at: 1000,
        duration_ms: 5,
      },
    ],
    sharing: [
      {
        conversation_id: "c-same",
        title: "同目录",
        agent_name: "Eva",
        status: "waiting",
      },
    ],
  };

  it("派发记录：标题是对方会话的；对方没保存时不带标识与标题，保存了但没标题时说未命名", async () => {
    mockedApi.mockResolvedValue(relations);
    const { port } = setup();
    expect(await port.listDispatchedBy()).toEqual([
      {
        dispatchId: "d-1",
        sessionId: "c-boss",
        title: "排期",
        agentName: "Eva",
        method: "agent_call",
        status: "running",
        durationMs: 10,
        createdAt: 1000,
        savedToAccount: true,
      },
      {
        dispatchId: "d-2",
        title: "",
        method: "agrctl_send",
        status: "completed",
        durationMs: 10,
        createdAt: 2000,
        savedToAccount: false,
      },
    ]);
    expect(await port.listDispatched()).toEqual([
      {
        dispatchId: "d-3",
        sessionId: "c-child",
        title: "未命名对话",
        method: "agrctl_send",
        status: "completed",
        durationMs: 3000,
        createdAt: 1000,
        savedToAccount: true,
      },
      {
        dispatchId: "d-4",
        title: "",
        method: "agrctl_send",
        status: "failed",
        durationMs: 5,
        createdAt: 1000,
        savedToAccount: false,
      },
    ]);
  });

  it("同一份代码只有会话清单；不声明「改了相同文件」", async () => {
    mockedApi.mockResolvedValue(relations);
    const { port } = setup();
    expect(await port.listSharing()).toEqual([
      {
        sessionId: "c-same",
        title: "同目录",
        agentName: "Eva",
        status: "waiting",
      },
    ]);
    expect(port.supportsFileOverlap).toBeUndefined();
  });

  it("同一刻要的三组并成一次请求；之后再要就重新问，不复用在途的旧答案", async () => {
    let answer: (v: unknown) => void = () => {};
    mockedApi.mockImplementation(
      () => new Promise((resolve) => (answer = resolve)),
    );
    const { port } = setup();
    const first = [
      port.listDispatchedBy(),
      port.listDispatched(),
      port.listSharing(),
    ];
    await Promise.resolve();
    expect(mockedApi.mock.calls.map(([path]) => path)).toEqual([
      `/v1/workspace/session-relations?conversation_id=${CONV}`,
    ]);
    const answerFirst = answer;
    const again = port.listSharing();
    await Promise.resolve();
    expect(mockedApi).toHaveBeenCalledTimes(2);
    answerFirst(relations);
    answer({ ...relations, sharing: [] });
    await Promise.all(first);
    expect(await again).toEqual([]);
  });
});

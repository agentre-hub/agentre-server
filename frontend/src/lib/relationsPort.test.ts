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
  return { navigate, port: createRelationsPort(CONV, navigate) };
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

  it("还没有数据的三组是空的，不发请求也不算失败；不声明「改了相同文件」", async () => {
    const { port } = setup();
    await expect(port.listDispatchedBy()).resolves.toEqual([]);
    await expect(port.listDispatched()).resolves.toEqual([]);
    await expect(port.listSharing()).resolves.toEqual([]);
    expect(mockedApi).not.toHaveBeenCalled();
    expect(port.supportsFileOverlap).toBeUndefined();
  });
});

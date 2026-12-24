/**
 * 名单共享取数（规格 2026-11-20 决策 8）。
 *
 * 设备、Agent、项目名单与「需要你」计数：同一时刻多个调用方共用一个在飞请求，结果
 * 在约 10 秒内复用；收到对应的账号信号、`refresh(null)`、写操作或用户的重试时作废。
 *
 * 断言一律数 `api()` 的调用次数：这里要证的就是「同一屏上不再各打各的」。
 */
import { renderHook } from "@testing-library/react";
import { IDBFactory, IDBKeyRange } from "fake-indexeddb";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useAccountChannel } from "@/hooks/use-account-channel";
import * as accountChannel from "@/lib/accountChannel";
import { agentRoster } from "@/lib/agents";
import { api } from "@/lib/api";
import { attentionRoster } from "@/lib/attentionCount";
import { deviceRoster, renameDevice, revokeDevice } from "@/lib/devices";
import { bindAccount } from "@/lib/localStore";
import { createProject, projectRoster } from "@/lib/projects";
import { invalidateRosters, RosterReuseMs } from "@/lib/rosterFetch";
import { updateAgent, updateDepartment } from "@/pages/org/writes";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn(() => ({ stop: () => {} })) };
});

const mockedApi = vi.mocked(api);

function callsTo(path: string): number {
  return mockedApi.mock.calls.filter(([p]) => String(p) === path).length;
}

/** 每条路径一份能区分出「是第几次取」的应答。 */
function serve() {
  let n = 0;
  mockedApi.mockImplementation(async (path: string) => {
    n += 1;
    switch (path) {
      case "/v1/devices":
        return { devices: [{ id: n }] };
      case "/v1/workspace/agents":
        return { agents: [{ sync_id: `a${n}` }] };
      case "/v1/workspace/projects":
        return { projects: [{ sync_id: `p${n}`, name: "p" }] };
      case "/v1/agent-sessions/attention-count":
        return { needs_attention: n, unread: 0 };
      case "/v1/devices/1":
        return { display_name: "x" };
      case "/v1/workspace/org/projects":
      case "/v1/workspace/org/agents/update":
      case "/v1/workspace/org/departments/update":
        return { sync_id: "p", version: 1 };
      case "/v1/oauth/token/revoke":
        return {};
      default:
        throw new Error("unexpected: " + path);
    }
  });
}

beforeEach(() => {
  mockedApi.mockReset();
  serve();
});

afterEach(() => {
  vi.useRealTimers();
});

describe("共用在飞请求", () => {
  it("同一时刻的几个调用方只打一个请求，拿到的是同一份结果", async () => {
    const [a, b, c] = await Promise.all([
      deviceRoster.get(),
      deviceRoster.get(),
      deviceRoster.get(),
    ]);

    expect(callsTo("/v1/devices")).toBe(1);
    expect(b).toBe(a);
    expect(c).toBe(a);
  });

  it("四份名单各是各的请求，互不顶替", async () => {
    await Promise.all([
      deviceRoster.get(),
      agentRoster.get(),
      projectRoster.get(),
      attentionRoster.get(),
    ]);

    expect(callsTo("/v1/devices")).toBe(1);
    expect(callsTo("/v1/workspace/agents")).toBe(1);
    expect(callsTo("/v1/workspace/projects")).toBe(1);
    expect(callsTo("/v1/agent-sessions/attention-count")).toBe(1);
  });
});

describe("短期复用", () => {
  it("取回来之后 10 秒内再问，复用那一份；过了 10 秒重新取", async () => {
    vi.useFakeTimers();
    const first = await deviceRoster.get();

    vi.advanceTimersByTime(RosterReuseMs - 1);
    expect(await deviceRoster.get()).toBe(first);
    expect(callsTo("/v1/devices")).toBe(1);

    vi.advanceTimersByTime(1);
    const second = await deviceRoster.get();
    expect(callsTo("/v1/devices")).toBe(2);
    expect(second).not.toBe(first);
  });

  it("失败不进缓存：下一次调用重新取", async () => {
    mockedApi.mockRejectedValueOnce(new Error("network down"));
    await expect(deviceRoster.get()).rejects.toThrow("network down");

    await expect(deviceRoster.get()).resolves.toEqual([{ id: 1 }]);
    expect(callsTo("/v1/devices")).toBe(2);
  });

  it("在飞时被作废：之后的调用另起一个请求，旧的那次回来也不覆盖新的", async () => {
    let releaseFirst!: (v: unknown) => void;
    mockedApi.mockImplementationOnce(
      () => new Promise((resolve) => (releaseFirst = resolve)),
    );
    const stale = deviceRoster.get();

    deviceRoster.invalidate();
    const fresh = await deviceRoster.get();
    releaseFirst({ devices: [{ id: 99 }] });
    await stale;

    expect(await deviceRoster.get()).toBe(fresh);
    expect(callsTo("/v1/devices")).toBe(2);
  });
});

describe("作废", () => {
  async function warmAll() {
    await Promise.all([
      deviceRoster.get(),
      agentRoster.get(),
      projectRoster.get(),
      attentionRoster.get(),
    ]);
    mockedApi.mockClear();
  }
  async function readAll() {
    await Promise.all([
      deviceRoster.get(),
      agentRoster.get(),
      projectRoster.get(),
      attentionRoster.get(),
    ]);
  }

  it("在线态信号作废设备与「需要你」计数（在线的那一格会变），不碰别的", async () => {
    await warmAll();
    invalidateRosters(accountChannel.AccountChannelDevicePresence);
    await readAll();

    expect(callsTo("/v1/devices")).toBe(1);
    expect(callsTo("/v1/agent-sessions/attention-count")).toBe(1);
    expect(mockedApi).toHaveBeenCalledTimes(2);
  });

  it("同步版本信号作废 Agent 与项目", async () => {
    await warmAll();
    invalidateRosters(accountChannel.AccountChannelSyncVersion);
    await readAll();

    expect(callsTo("/v1/workspace/agents")).toBe(1);
    expect(callsTo("/v1/workspace/projects")).toBe(1);
    expect(mockedApi).toHaveBeenCalledTimes(2);
  });

  it("镜像信号作废「需要你」计数", async () => {
    await warmAll();
    invalidateRosters(accountChannel.AccountChannelMirrorChanged);
    await readAll();

    expect(callsTo("/v1/agent-sessions/attention-count")).toBe(1);
    expect(mockedApi).toHaveBeenCalledTimes(1);
  });

  it("null（建连 / 重连 / 轮询 / 用户重试）作废全部", async () => {
    await warmAll();
    invalidateRosters(null);
    await readAll();

    expect(mockedApi).toHaveBeenCalledTimes(4);
  });

  it("账号通道的信号一到就作废，不等订阅者自己想起来", async () => {
    renderHook(() => useAccountChannel(["unrelated"], () => {}));
    await deviceRoster.get();
    const call = vi
      .mocked(accountChannel.startAccountChannel)
      .mock.calls.at(-1);

    call![0].onRefresh(accountChannel.AccountChannelDevicePresence);
    await deviceRoster.get();
    call![0].onRefresh(null);
    await deviceRoster.get();

    expect(callsTo("/v1/devices")).toBe(3);
  });

  it("改设备备注名之后设备名单作废", async () => {
    await deviceRoster.get();
    await renameDevice(1, "x");
    await deviceRoster.get();

    expect(callsTo("/v1/devices")).toBe(2);
  });

  it("撤销设备之后设备名单作废", async () => {
    await deviceRoster.get();
    await revokeDevice(1);
    await deviceRoster.get();

    expect(callsTo("/v1/devices")).toBe(2);
    expect(mockedApi).toHaveBeenCalledWith("/v1/oauth/token/revoke", {
      method: "POST",
      body: JSON.stringify({ device_id: 1 }),
    });
  });

  // Agent 名单带着部门名（对话页按它分组），所以组织面的每一个写都让它过期。
  it("组织面写操作之后 Agent 名单作废——失败也作废", async () => {
    await agentRoster.get();
    await updateAgent("a1", { name: "n" });
    await agentRoster.get();
    expect(callsTo("/v1/workspace/agents")).toBe(2);

    await updateDepartment("d1", { name: "n" });
    await agentRoster.get();
    expect(callsTo("/v1/workspace/agents")).toBe(3);

    mockedApi.mockRejectedValueOnce(new Error("timeout"));
    await expect(updateAgent("a1", { name: "n" })).rejects.toThrow("timeout");
    await agentRoster.get();
    expect(callsTo("/v1/workspace/agents")).toBe(4);
  });

  it("项目写操作之后项目树作废——失败也作废，服务端可能已经写进去了", async () => {
    await projectRoster.get();
    await createProject({ name: "n" });
    await projectRoster.get();
    expect(callsTo("/v1/workspace/projects")).toBe(2);

    mockedApi.mockRejectedValueOnce(new Error("timeout"));
    await expect(createProject({ name: "n" })).rejects.toThrow("timeout");
    await projectRoster.get();
    expect(callsTo("/v1/workspace/projects")).toBe(3);
  });
});

/**
 * 本地优先（规格 2026-11-25 决策 A1、A5、A6）：每份名单最近一次成功的结果落进按账号
 * 隔离的本机存储，冷启动时对话页先拿它铺上来。`get()` 的语义不变——它从不交出存储里
 * 的旧数据，外壳、详情、目标设备那几处照旧只认网络。
 */
describe("落进本机存储", () => {
  const g = globalThis as Record<string, unknown>;

  beforeEach(() => {
    g.indexedDB = new IDBFactory();
    g.IDBKeyRange = IDBKeyRange;
    bindAccount(1);
  });

  afterEach(() => {
    bindAccount(null);
    delete g.indexedDB;
    delete g.IDBKeyRange;
  });

  it("成功取回的名单落进存储，stored() 读回最近那一份；get() 不读存储", async () => {
    expect(await deviceRoster.stored()).toBeUndefined();

    const devices = await deviceRoster.get();
    const agents = await agentRoster.get();
    const projects = await projectRoster.get();
    const counts = await attentionRoster.get();

    expect(await deviceRoster.stored()).toEqual(devices);
    expect(await agentRoster.stored()).toEqual(agents);
    expect(await projectRoster.stored()).toEqual(projects);
    expect(await attentionRoster.stored()).toEqual(counts);

    // 作废之后 get 一定发新请求，不会拿存储里那份顶上。
    invalidateRosters(null);
    await deviceRoster.get();
    expect(callsTo("/v1/devices")).toBe(2);
  });

  it("失败不落、不覆盖上一份", async () => {
    const first = await deviceRoster.get();
    invalidateRosters(null);
    mockedApi.mockRejectedValueOnce(new Error("network down"));
    await expect(deviceRoster.get()).rejects.toThrow("network down");

    expect(await deviceRoster.stored()).toEqual(first);
  });

  it("按账号隔离：换了账号读不到上一个账号的名单", async () => {
    await deviceRoster.get();
    bindAccount(2);
    expect(await deviceRoster.stored()).toBeUndefined();
  });

  it("存储不可用：stored() 给 undefined，get() 照常联网", async () => {
    delete g.indexedDB;
    expect(await deviceRoster.get()).toEqual([{ id: 1 }]);
    expect(await deviceRoster.stored()).toBeUndefined();
  });
});

import { beforeEach, describe, expect, it, vi } from "vitest";
import { rpcMethods } from "@agentre-hub/agentre-wire";

const relayMocks = vi.hoisted(() => ({
  request: vi.fn(),
  connect: vi.fn(),
  close: vi.fn(),
  ctor: vi.fn(),
}));

vi.mock("@/lib/relayClient", async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>();
  return {
    ...actual,
    RelayClient: class {
      constructor(opts: unknown) {
        relayMocks.ctor(opts);
      }
      connect = relayMocks.connect;
      close = relayMocks.close;
      request = relayMocks.request;
    },
  };
});

vi.mock("@/lib/relayTicket", () => ({
  ensureRelayTicket: vi.fn(async () => ({
    accessToken: "tok",
    expiresAt: Date.now() + 120_000,
    peerFingerprint: "browser-1",
  })),
}));

import i18n from "@/i18n";
import { ApiError } from "@/lib/api";
import { RelayError } from "@/lib/relayClient";

import { createProjectFsPort } from "@/lib/projectFsPort";
import { relayClientPool } from "@/lib/relayClientPool";

/**
 * 本站这一侧的 `ProjectFsPort`（规格 2026-08-22 D 段）。
 *
 * 共用的那份选择器已经在包里测过了；这里只测**接缝**——中继那条通路翻成 port 时
 * 有没有翻对。包的测试全绿证明不了这一层接对了。
 */
describe("本站的 ProjectFsPort", () => {
  beforeEach(() => {
    // 同上：池化之后连接会跨用例存活，逐条收掉才有干净的起点。
    relayClientPool.closeAll();
    vi.clearAllMocks();
    relayMocks.connect.mockResolvedValue(undefined);
  });

  it("`.git` 是「当前目录是仓库」的判据，不进可选列表", async () => {
    relayMocks.request.mockResolvedValue({
      path: "/srv/work/atlas",
      entries: [
        { name: ".git", isDir: true, size: 0, mtime: 0 },
        { name: "cmd", isDir: true, size: 0, mtime: 0 },
      ],
    });
    const port = createProjectFsPort();
    const outcome = await port.listDir("fp-1", "/srv/work/atlas");
    expect(outcome.ok).toBe(true);
    if (!outcome.ok) return;
    expect(outcome.result.isGitRepo).toBe(true);
    expect(outcome.result.entries.map((e) => e.name)).toEqual(["cmd"]);
    port.dispose();
  });

  it("文件留在清单里 —— 包会画成可见不可选，那是「这个目录是不是我要的」的上下文", async () => {
    relayMocks.request.mockResolvedValue({
      path: "/srv",
      entries: [
        { name: "notes.md", isDir: false, size: 1, mtime: 0 },
        { name: "shared", isDir: true, symlink: true, size: 0, mtime: 0 },
      ],
      truncated: true,
    });
    const port = createProjectFsPort();
    const outcome = await port.listDir("fp-1", "/srv");
    expect(outcome.ok).toBe(true);
    if (!outcome.ok) return;
    expect(outcome.result.entries).toEqual([
      { name: "notes.md", isDir: false, symlink: undefined },
      { name: "shared", isDir: true, symlink: true },
    ]);
    expect(outcome.result.truncated).toBe(true);
    port.dispose();
  });

  it("按**错误码**分类，不按文案 —— 文案是那台机器的 Go 文本，改一个字判断就散了", async () => {
    const cases: [number, string][] = [
      [-32031, "denied"],
      [-32032, "notFound"],
      [-32033, "notDir"],
      [-32030, "refused"],
      [-32035, "invalidName"],
    ];
    for (const [code, kind] of cases) {
      relayMocks.request.mockRejectedValueOnce(
        new RelayError(code, "go text", null),
      );
      const port = createProjectFsPort();
      const outcome = await port.listDir("fp-1", "/x");
      expect(outcome.ok).toBe(false);
      if (outcome.ok) return;
      expect(outcome.failure.kind).toBe(kind);
      port.dispose();
    }
  });

  it("mkdir 重名交 exists，参数原样递过去", async () => {
    relayMocks.request.mockRejectedValue(
      new RelayError(-32034, "exists", null),
    );
    const port = createProjectFsPort();
    const outcome = await port.mkdir("fp-1", "/srv/work", "edge");
    expect(relayMocks.request).toHaveBeenCalledWith(rpcMethods.remoteFsMkdir, {
      parent: "/srv/work",
      name: "edge",
    });
    expect(outcome.ok).toBe(false);
    if (outcome.ok) return;
    expect(outcome.failure.kind).toBe("exists");
    port.dispose();
  });

  it("同一台机器只连一次 —— 每次 listDir 都新建一条中继是浪费也是抖动", async () => {
    relayMocks.request.mockResolvedValue({ path: "/a", entries: [] });
    const port = createProjectFsPort();
    await port.listDir("fp-1", "/a");
    await port.listDir("fp-1", "/b");
    expect(relayMocks.ctor).toHaveBeenCalledTimes(1);
    port.dispose();
  });

  it("换一台机器就另起一条，dispose 时全部还回池子", async () => {
    relayMocks.request.mockResolvedValue({ path: "/a", entries: [] });
    const port = createProjectFsPort();
    await port.listDir("fp-1", "/a");
    await port.listDir("fp-2", "/a");
    expect(relayMocks.ctor).toHaveBeenCalledTimes(2);
    port.dispose();
    // dispose 是**还回去**，不是关掉：这两条连接归 relayClientPool，详情页可能正
    // 靠着其中一条收事件。真正关掉由池子的空闲宽限决定（见 relay-client-pool 用例）。
    expect(relayMocks.close).not.toHaveBeenCalled();
    // 还回去之后没人再用，池子收掉它们 —— 这里直接问池子要这个保证。
    relayClientPool.closeAll();
    expect(relayMocks.close).toHaveBeenCalledTimes(2);
  });

  it("连不上时交 disconnected，而不是一个说不清的 TypeError", async () => {
    relayMocks.connect.mockRejectedValue(new Error("ws refused"));
    const port = createProjectFsPort();
    const outcome = await port.listDir("fp-1", "/a");
    expect(outcome.ok).toBe(false);
    if (outcome.ok) return;
    expect(outcome.failure.kind).toBe("disconnected");
    port.dispose();
  });

  it("dispose 之后这份 port 还能再用 —— StrictMode 会先卸载一次再装回来", async () => {
    relayMocks.request.mockResolvedValue({ path: "/a", entries: [] });
    const port = createProjectFsPort();
    await port.listDir("fp-1", "/a");
    // React 18 的 StrictMode 在开发下把 effect 跑两遍：mount → cleanup → mount。
    // 中间那次 cleanup 会调 dispose，而 useMemo 交出来的还是**同一个** port。
    // 把 disposed 记成一个不可逆的闸，等于 `make dev` 下目录选择器永远说「连接断了」。
    port.dispose();
    const outcome = await port.listDir("fp-1", "/a");
    expect(outcome.ok).toBe(true);
    port.dispose();
  });

  it("上一次连挂了，下一次还能再试 —— 不把那台机器永久钉在失败上", async () => {
    relayMocks.connect.mockRejectedValueOnce(new Error("ws refused"));
    relayMocks.request.mockResolvedValue({ path: "/a", entries: [] });
    const port = createProjectFsPort();
    expect((await port.listDir("fp-1", "/a")).ok).toBe(false);
    expect((await port.listDir("fp-1", "/a")).ok).toBe(true);
    port.dispose();
  });
});

const restMocks = vi.hoisted(() => ({
  updateProject: vi.fn(),
  addProjectMember: vi.fn(),
  removeProjectMember: vi.fn(),
  fetchProjectMachines: vi.fn(),
  setProjectLocation: vi.fn(),
  deleteProjectLocation: vi.fn(),
  createProject: vi.fn(),
  deleteProject: vi.fn(),
  setLocalPathOnMachine: vi.fn(),
  clearLocalPathOnMachine: vi.fn(),
  fetchDevices: vi.fn(),
}));

vi.mock("@/lib/projects", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  updateProject: restMocks.updateProject,
  addProjectMember: restMocks.addProjectMember,
  removeProjectMember: restMocks.removeProjectMember,
  fetchProjectMachines: restMocks.fetchProjectMachines,
  setProjectLocation: restMocks.setProjectLocation,
  deleteProjectLocation: restMocks.deleteProjectLocation,
  createProject: restMocks.createProject,
  deleteProject: restMocks.deleteProject,
}));

vi.mock("@/lib/devices", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  fetchDevices: restMocks.fetchDevices,
}));

vi.mock("@/lib/projectLocalPath", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  setLocalPathOnMachine: restMocks.setLocalPathOnMachine,
  clearLocalPathOnMachine: restMocks.clearLocalPathOnMachine,
}));

const {
  createProjectSettingsPorts,
  createProjectCreatePorts,
  createProjectDeletePorts,
  createDeviceProjectPathPort,
  fetchDeviceHeldPaths,
} = await import("@/lib/projectPorts");

/**
 * REST 那一侧的接缝（规格 2026-08-22 B 段）。三个弹窗本身住在包里；这里问的是
 * 「写往哪去」有没有分对 —— 那正是本站与桌面端形状最不同的一处。
 */
describe("本站的项目 ports", () => {
  beforeEach(() => vi.clearAllMocks());

  it("改字段：包递的驼峰 parentId 翻成 wire 上的 parent_sync_id", async () => {
    restMocks.updateProject.mockResolvedValue({});
    const ports = createProjectSettingsPorts(createProjectFsPort());
    await ports.updateFields("p1", { name: "Atlas", parentId: "p9" });
    expect(restMocks.updateProject).toHaveBeenCalledWith("p1", {
      name: "Atlas",
      parent_sync_id: "p9",
    });
  });

  it("改字段失败：未知业务码不透出服务端中文 msg，落到前端兜底句，分类交 unknown", async () => {
    restMocks.updateProject.mockRejectedValue(
      new ApiError(1001, "同级下已经有一个叫 Atlas 的项目", 400),
    );
    const ports = createProjectSettingsPorts(createProjectFsPort());
    const outcome = await ports.updateFields("p1", { name: "Atlas" });
    expect(outcome.ok).toBe(false);
    if (outcome.ok) return;
    expect(outcome.failure.kind).toBe("unknown");
    expect(outcome.failure.message).toBe(
      i18n.t("common.projectError.fallback"),
    );
    expect(outcome.failure.message).not.toContain("Atlas");
  });

  it("改字段失败：已知码（未登录 30004）说 i18n 文案而不是服务端 msg", async () => {
    restMocks.updateProject.mockRejectedValue(
      new ApiError(30004, "会话已失效", 401),
    );
    const ports = createProjectSettingsPorts(createProjectFsPort());
    const outcome = await ports.updateFields("p1", { name: "Atlas" });
    if (outcome.ok) throw new Error("expected failure");
    expect(outcome.failure.message).toBe(i18n.t("common.apiError.signedOut"));
  });

  it("机器清单：agentred 与桌面端各自的可写性由这里说出来", async () => {
    restMocks.fetchProjectMachines.mockResolvedValue([
      {
        deviceId: 1,
        deviceName: "build-01",
        kind: "agentred",
        fingerprint: "fp-a",
        online: false,
        configured: true,
        path: "/srv/a",
        locationSyncId: "loc-1",
      },
      {
        deviceId: 2,
        deviceName: "office-imac",
        kind: "desktop",
        fingerprint: "fp-d",
        online: false,
        configured: true,
        path: "",
        locationSyncId: "",
      },
    ]);
    const ports = createProjectSettingsPorts(createProjectFsPort());
    const machines = await ports.listMachines("p1");

    // agentred 的路径是账号级同步对象，服务端直写 —— 离线也配得了。
    expect(machines[0]).toMatchObject({
      id: "fp-a",
      kind: "agentred",
      writeNeedsOnline: false,
      removable: true,
    });
    // 桌面端的只住在它自己的上报组，要经中继喊它自己写 —— 它必须在线。
    expect(machines[1]).toMatchObject({
      id: "fp-d",
      kind: "desktop",
      writeNeedsOnline: true,
      removable: true,
    });
    // web 宿主没有「本机」那一行。
    expect(machines.some((m) => m.isSelf)).toBe(false);
    // 本站的行 id 就是指纹；「添加路径」直落到某台设备（focusDevice）对的是 fingerprint。
    expect(machines.map((m) => m.fingerprint)).toEqual(["fp-a", "fp-d"]);
  });

  it("写路径：agentred 走服务端直写，桌面端经中继喊它自己写", async () => {
    restMocks.setProjectLocation.mockResolvedValue({});
    restMocks.setLocalPathOnMachine.mockResolvedValue({});
    const ports = createProjectSettingsPorts(createProjectFsPort());
    const farm = {
      id: "fp-a",
      name: "build-01",
      kind: "agentred" as const,
      online: true,
      path: "",
      removable: false,
    };
    const peer = { ...farm, id: "fp-d", kind: "desktop" as const };

    await ports.setMachinePath("p1", farm, "/srv/a");
    expect(restMocks.setProjectLocation).toHaveBeenCalledWith(
      "p1",
      "fp-a",
      "/srv/a",
    );

    await ports.setMachinePath("p1", peer, "/home/w/a");
    expect(restMocks.setLocalPathOnMachine).toHaveBeenCalledWith(
      "fp-d",
      "p1",
      "/home/w/a",
    );
  });

  it("中继写失败按错误码分四类，不折成一句", async () => {
    restMocks.setLocalPathOnMachine.mockRejectedValue(
      new RelayError(-32052, "no such dir", null),
    );
    const ports = createProjectSettingsPorts(createProjectFsPort());
    const outcome = await ports.setMachinePath(
      "p1",
      {
        id: "fp-d",
        name: "d",
        kind: "desktop",
        online: true,
        path: "",
        removable: false,
      },
      "/nope",
    );
    expect(outcome.ok).toBe(false);
    if (outcome.ok) return;
    expect(outcome.failure.kind).toBe("pathNotFound");
  });

  it("移除路径：agentred 删的是那条同步对象，桌面端喊它自己清", async () => {
    restMocks.deleteProjectLocation.mockResolvedValue({});
    restMocks.clearLocalPathOnMachine.mockResolvedValue({});
    restMocks.fetchProjectMachines.mockResolvedValue([
      {
        deviceId: 1,
        deviceName: "a",
        kind: "agentred",
        fingerprint: "fp-a",
        online: true,
        configured: true,
        path: "/srv/a",
        locationSyncId: "loc-1",
      },
    ]);
    const ports = createProjectSettingsPorts(createProjectFsPort());
    // 那条同步对象的 id 是 wire 细节，不进包的 view —— adapter 从自己刚读回来的
    // 那份清单里查，弹窗里能按到移除就一定先读过清单。
    await ports.listMachines("p1");
    await ports.clearMachinePath("p1", {
      id: "fp-a",
      name: "a",
      kind: "agentred",
      online: true,
      path: "/srv/a",
      removable: true,
    });
    expect(restMocks.deleteProjectLocation).toHaveBeenCalledWith("loc-1");

    await ports.clearMachinePath("p1", {
      id: "fp-d",
      name: "d",
      kind: "desktop",
      online: true,
      path: "",
      removable: true,
    });
    expect(restMocks.clearLocalPathOnMachine).toHaveBeenCalledWith(
      "fp-d",
      "p1",
    );
  });

  // 项目默认设备（规格 2026-11-25「项目」）：「设为默认」写在项目上，「取消」写空串；
  // 默认那台在清单上带标记。
  it("默认设备：清单带标记，设为默认 / 取消写在项目的 default_device_fingerprint 上", async () => {
    restMocks.updateProject.mockResolvedValue({});
    restMocks.fetchProjectMachines.mockResolvedValue([
      {
        deviceId: 1,
        deviceName: "a",
        kind: "agentred",
        fingerprint: "fp-a",
        online: true,
        configured: true,
        path: "/srv/a",
        locationSyncId: "loc-1",
        isDefault: true,
      },
      {
        deviceId: 2,
        deviceName: "b",
        kind: "agentred",
        fingerprint: "fp-b",
        online: true,
        configured: true,
        path: "/srv/b",
        locationSyncId: "loc-2",
        isDefault: false,
      },
    ]);
    const ports = createProjectSettingsPorts(createProjectFsPort());
    const machines = await ports.listMachines("p1");
    expect(machines.map((m) => m.isDefault)).toEqual([true, false]);

    await ports.setDefaultMachine!("p1", machines[1]);
    expect(restMocks.updateProject).toHaveBeenLastCalledWith("p1", {
      default_device_fingerprint: "fp-b",
    });
    await ports.setDefaultMachine!("p1", null);
    expect(restMocks.updateProject).toHaveBeenLastCalledWith("p1", {
      default_device_fingerprint: "",
    });
  });

  // 默认设备只能是有路径的设备：移除默认那台的路径时一并清掉默认（共享 port 的约定由宿主
  // 兑现）。别的机器的路径移除不碰默认。
  it("移除默认设备的路径时一并清掉默认，移除别的机器不动它", async () => {
    restMocks.updateProject.mockResolvedValue({});
    restMocks.deleteProjectLocation.mockResolvedValue({});
    restMocks.fetchProjectMachines.mockResolvedValue([
      {
        deviceId: 1,
        deviceName: "a",
        kind: "agentred",
        fingerprint: "fp-a",
        online: true,
        configured: true,
        path: "/srv/a",
        locationSyncId: "loc-1",
        isDefault: true,
      },
      {
        deviceId: 2,
        deviceName: "b",
        kind: "agentred",
        fingerprint: "fp-b",
        online: true,
        configured: true,
        path: "/srv/b",
        locationSyncId: "loc-2",
        isDefault: false,
      },
    ]);
    const ports = createProjectSettingsPorts(createProjectFsPort());
    const machines = await ports.listMachines("p1");

    await ports.clearMachinePath("p1", machines[1]);
    expect(restMocks.updateProject).not.toHaveBeenCalled();

    const outcome = await ports.clearMachinePath("p1", machines[0]);
    expect(outcome.ok).toBe(true);
    expect(restMocks.deleteProjectLocation).toHaveBeenLastCalledWith("loc-1");
    expect(restMocks.updateProject).toHaveBeenCalledWith("p1", {
      default_device_fingerprint: "",
    });
  });

  describe("设备页改某个项目的路径（与项目设置同一份数据）", () => {
    it("Given an agentred or a desktop row, When a path is typed, Then it is written the same way project settings write it", async () => {
      restMocks.setProjectLocation.mockResolvedValue({});
      restMocks.setLocalPathOnMachine.mockResolvedValue({});

      await createDeviceProjectPathPort({
        fingerprint: "fp-a",
        kind: "agentred",
      }).set("p1", "/srv/a");
      expect(restMocks.setProjectLocation).toHaveBeenCalledWith(
        "p1",
        "fp-a",
        "/srv/a",
      );

      await createDeviceProjectPathPort({
        fingerprint: "fp-d",
        kind: "desktop",
      }).set("p1", "/home/w/a");
      expect(restMocks.setLocalPathOnMachine).toHaveBeenCalledWith(
        "fp-d",
        "p1",
        "/home/w/a",
      );
    });

    it("Given the project default agentred, When its path is cleared, Then the location is deleted and the default cleared too", async () => {
      restMocks.updateProject.mockResolvedValue({});
      restMocks.deleteProjectLocation.mockResolvedValue({});
      restMocks.fetchProjectMachines.mockResolvedValue([
        {
          deviceId: 1,
          deviceName: "a",
          kind: "agentred",
          fingerprint: "fp-a",
          online: true,
          configured: true,
          path: "/srv/a",
          locationSyncId: "loc-1",
          isDefault: true,
        },
      ]);

      await createDeviceProjectPathPort({
        fingerprint: "fp-a",
        kind: "agentred",
      }).set("p1", "");
      expect(restMocks.fetchProjectMachines).toHaveBeenCalledWith("p1");
      expect(restMocks.deleteProjectLocation).toHaveBeenCalledWith("loc-1");
      expect(restMocks.updateProject).toHaveBeenCalledWith("p1", {
        default_device_fingerprint: "",
      });
    });

    it("Given held rows and the account's projects, When the port is built, Then both reach the shared detail and a write tells the page to reload", async () => {
      restMocks.setProjectLocation.mockResolvedValue({});
      const onWritten = vi.fn();
      const rows = [{ project_sync_id: "p1", path: "/srv/a" }];
      const projects = [
        { syncId: "p1", name: "Atlas" },
        { syncId: "p2", name: "Borealis" },
      ];
      const port = createDeviceProjectPathPort(
        { fingerprint: "fp-a", kind: "agentred" },
        { rows, projects, onWritten },
      );
      expect(port.rows).toEqual(rows);
      expect(port.projects).toEqual(projects);

      await port.set("p2", "/srv/b");
      expect(restMocks.setProjectLocation).toHaveBeenCalledWith(
        "p2",
        "fp-a",
        "/srv/b",
      );
      expect(onWritten).toHaveBeenCalledWith("p2");
    });

    it("Given an agentred, When its held paths are read, Then each configured project's path on that device is returned and projects without one are skipped", async () => {
      restMocks.fetchProjectMachines.mockImplementation(async (pid: string) =>
        pid === "p1"
          ? [
              {
                deviceId: 1,
                deviceName: "a",
                kind: "agentred",
                fingerprint: "fp-a",
                online: true,
                configured: true,
                path: "/srv/a",
                locationSyncId: "loc-1",
              },
              {
                deviceId: 2,
                deviceName: "b",
                kind: "agentred",
                fingerprint: "fp-b",
                online: true,
                configured: true,
                path: "/srv/other",
                locationSyncId: "loc-2",
              },
            ]
          : pid === "p2"
            ? [
                {
                  deviceId: 1,
                  deviceName: "a",
                  kind: "agentred",
                  fingerprint: "fp-a",
                  online: true,
                  configured: false,
                  path: "",
                  locationSyncId: "",
                },
              ]
            : Promise.reject(new Error("boom")),
      );

      expect(await fetchDeviceHeldPaths("fp-a", ["p1", "p2", "p3"])).toEqual([
        { project_sync_id: "p1", path: "/srv/a" },
      ]);
    });

    it("Given the write fails, When saving, Then the promise rejects so the row shows its failure", async () => {
      restMocks.setProjectLocation.mockRejectedValue(new Error("boom"));
      await expect(
        createDeviceProjectPathPort({
          fingerprint: "fp-a",
          kind: "agentred",
        }).set("p1", "/srv/a"),
      ).rejects.toBeInstanceOf(Error);
    });
  });

  it("拿不到那条同步对象的 id 就当场说不知道，不拿空串去打端点", async () => {
    const ports = createProjectSettingsPorts(createProjectFsPort());
    // 没先读过清单 —— 空串打过去只会换回一个 404，用户读到的是「这次改动没生效」，
    // 而真实原因是这一层没接上。
    const outcome = await ports.clearMachinePath("p1", {
      id: "fp-a",
      name: "a",
      kind: "agentred",
      online: true,
      path: "/srv/a",
      removable: true,
    });
    expect(outcome.ok).toBe(false);
    expect(restMocks.deleteProjectLocation).not.toHaveBeenCalled();
  });

  it("新建：只送真的填了的键", async () => {
    restMocks.createProject.mockResolvedValue({ sync_id: "p9" });
    const ports = createProjectCreatePorts(createProjectFsPort());
    // 这一端没有本机，所以挑本机目录与 git 探测两个 port 都不挂。
    expect(ports.pickLocalDirectory).toBeUndefined();
    expect(ports.probeGitRepo).toBeUndefined();

    const outcome = await ports.create({ name: "Atlas", parentId: "p1" });
    expect(restMocks.createProject).toHaveBeenCalledWith({
      name: "Atlas",
      parent_sync_id: "p1",
    });
    expect(outcome).toEqual({ ok: true, id: "p9" });
  });

  /**
   * 新建时就把路径配上（web 这一端才有：桌面端有它自己的「本机上的路径」那一格）。
   *
   * 路径进不了建项目那次请求 —— 它按「项目 × 机器」另存一处，服务端 org.go 写死了
   * 「这里没有 path，也不会有」。所以这里问的是同一件事的另一半：**第二次写往哪去**。
   */
  describe("新建时就配路径", () => {
    function device(over: Record<string, unknown>) {
      return {
        id: 1,
        name: "build-box",
        kind: "agentred",
        platform: "linux",
        version: "0.1",
        fingerprint: "fp-1",
        last_seen_at: 0,
        status: 1,
        online: true,
        is_this_device: false,
        protocol_mismatch: false,
        daemon_commit: "",
        daemon_build_known: false,
        ...over,
      };
    }

    it("机器清单取的是账号下的设备，翻成包认识的那几格（含类型与指纹，名字用账号名）", async () => {
      restMocks.fetchDevices.mockResolvedValue([
        device({ display_name: "build-box-renamed" }),
        device({
          id: 2,
          name: "laptop",
          kind: "desktop",
          fingerprint: "fp-2",
          online: false,
        }),
      ]);
      const ports = createProjectCreatePorts(createProjectFsPort());
      expect(ports.machines).toBeDefined();
      await expect(ports.machines!.list()).resolves.toEqual([
        {
          id: "fp-1",
          name: "build-box-renamed",
          kind: "agentred",
          online: true,
          fingerprint: "fp-1",
        },
        {
          id: "fp-2",
          name: "laptop",
          kind: "desktop",
          online: false,
          fingerprint: "fp-2",
        },
      ]);
    });

    it("agrctl 的 cli 设备不是机器：不进配路径的机器清单", async () => {
      restMocks.fetchDevices.mockResolvedValue([
        device({}),
        device({
          id: 3,
          name: "mac.local",
          kind: "cli",
          fingerprint: "fp-cli",
          online: false,
        }),
      ]);
      const ports = createProjectCreatePorts(createProjectFsPort());
      await expect(ports.machines!.list()).resolves.toEqual([
        {
          id: "fp-1",
          name: "build-box",
          kind: "agentred",
          online: true,
          fingerprint: "fp-1",
        },
      ]);
    });

    it("写往哪去只由那台机器是哪一类决定：agentred 走 REST（离线也配得了）", async () => {
      restMocks.setProjectLocation.mockResolvedValue({});
      const ports = createProjectCreatePorts(createProjectFsPort());
      const outcome = await ports.machines!.setPath(
        "p9",
        { id: "fp-1", name: "build-box", kind: "agentred", online: false },
        "/srv/atlas",
      );
      expect(restMocks.setProjectLocation).toHaveBeenCalledWith(
        "p9",
        "fp-1",
        "/srv/atlas",
      );
      expect(restMocks.setLocalPathOnMachine).not.toHaveBeenCalled();
      expect(outcome).toEqual({ ok: true });
    });

    it("桌面端那一类要经中继喊它自己写 —— 服务端写一行下次上报就被冲掉", async () => {
      restMocks.setLocalPathOnMachine.mockResolvedValue({});
      const ports = createProjectCreatePorts(createProjectFsPort());
      await ports.machines!.setPath(
        "p9",
        { id: "fp-2", name: "laptop", kind: "desktop", online: true },
        "/Users/w/atlas",
      );
      expect(restMocks.setLocalPathOnMachine).toHaveBeenCalledWith(
        "fp-2",
        "p9",
        "/Users/w/atlas",
      );
      expect(restMocks.setProjectLocation).not.toHaveBeenCalled();
    });

    it("中继写失败按错误码分类，不把那台机器的 Go 原文透出去", async () => {
      // -1 是 RelayClient 自己造的那一类（连接未就绪 / 已关闭 / 断线）。
      restMocks.setLocalPathOnMachine.mockRejectedValue(
        new RelayError(-1, "relay: peer offline", null),
      );
      const ports = createProjectCreatePorts(createProjectFsPort());
      const outcome = await ports.machines!.setPath(
        "p9",
        { id: "fp-2", name: "laptop", kind: "desktop", online: true },
        "/Users/w/atlas",
      );
      expect(outcome.ok).toBe(false);
      if (outcome.ok) return;
      expect(outcome.failure.kind).toBe("disconnected");
    });

    it("设备清单读不上来时回空 —— 包据此整格不出现，而不是留一个点开是空的入口", async () => {
      restMocks.fetchDevices.mockRejectedValue(new ApiError(500, "boom", 500));
      const ports = createProjectCreatePorts(createProjectFsPort());
      await expect(ports.machines!.list()).resolves.toEqual([]);
    });
  });

  it("删除：失败时不透出服务端 msg，落到兜底句", async () => {
    restMocks.deleteProject.mockRejectedValue(
      new ApiError(1002, "还有活跃会话", 409),
    );
    const outcome = await createProjectDeletePorts().deleteProject("p1");
    expect(outcome.ok).toBe(false);
    if (outcome.ok) return;
    expect(outcome.failure.message).toBe(
      i18n.t("common.projectError.fallback"),
    );
  });
});

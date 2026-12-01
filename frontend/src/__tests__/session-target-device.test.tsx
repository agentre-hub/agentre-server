import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  useReconnectProbe,
  useSessionTargetDevice,
} from "@/components/session/useSessionTargetDevice";
import { api, ApiError } from "@/lib/api";
import { deviceRoster, type DeviceItem } from "@/lib/devices";
import { invalidateRosters } from "@/lib/rosterFetch";

// mock 在 api 这一层而不是 fetchDevices：初次取数走共享名单（deviceRoster），它在
// devices.ts 里直接调本模块的 fetchDevices，换掉导出够不着它。
vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

const mockedApi = vi.mocked(api);

/** 设备名单那一条端点的替身：交进来的是名单，线上包一层 `{ devices }`。 */
const mocked = {
  mockReset: () => mockedApi.mockReset(),
  mockResolvedValue: (list: DeviceItem[]) =>
    mockedApi.mockResolvedValue({ devices: list }),
  mockResolvedValueOnce: (list: DeviceItem[]) =>
    mockedApi.mockResolvedValueOnce({ devices: list }),
  mockRejectedValue: (e: unknown) => mockedApi.mockRejectedValue(e),
  mockRejectedValueOnce: (e: unknown) => mockedApi.mockRejectedValueOnce(e),
  get mock() {
    return mockedApi.mock;
  },
};

function machine(over: Partial<DeviceItem> = {}): DeviceItem {
  return {
    id: 7,
    name: "nuc-01",
    display_name: "",
    kind: "agentred",
    platform: "linux",
    version: "0.4.0",
    fingerprint: "sha256:aaaa",
    last_seen_at: 0,
    status: 1,
    online: true,
    is_this_device: false,
    protocol_mismatch: false,
    daemon_commit: "a1b2c3d",
    daemon_build_known: true,
    ...over,
  };
}

const CID = "01a0ae6a-4e9e-7d68-92ee-0ec6937b6db8";

/** 两个 hook 在组件里是前后脚跑的，测试也照那个顺序装起来。 */
function useTarget(
  did: number | null,
  relayState: string,
  conversationId = CID,
  hasTarget = true,
) {
  const target = useSessionTargetDevice(did, conversationId);
  useReconnectProbe(target.probe, did, relayState, hasTarget);
  return target;
}

describe("useSessionTargetDevice", () => {
  beforeEach(() => {
    mocked.mockReset();
  });

  it("认出目标那一台，并带出它的在线态", async () => {
    mocked.mockResolvedValue([machine(), machine({ id: 8, online: false })]);

    const { result } = renderHook(() => useTarget(7, "connected"));

    await waitFor(() => expect(result.current.device?.id).toBe(7));
    expect(result.current.machineOnline).toBe(true);
    expect(result.current.deviceError).toBeNull();
  });

  // 名单里没有这一台：如实报错，而不是把 device 留成 null 让页面无限转圈。
  it("名单里没有目标设备时报错", async () => {
    mocked.mockResolvedValue([machine({ id: 8 })]);

    const { result } = renderHook(() => useTarget(7, "connected"));

    await waitFor(() => expect(result.current.deviceError).toBeTruthy());
    expect(result.current.device).toBeNull();
  });

  // 上一次取数失败（网络抖动）留下的错误必须清掉：不清的话，嵌入右栏从那次失败起
  // 永久卡在错误态——之后切到哪台机器、取数多成功都只显示旧错误，只能整页刷新救回。
  it("换设备后一次成功的取数会清掉上一次的错误", async () => {
    mocked.mockRejectedValueOnce(new Error("flaky"));
    mocked.mockResolvedValue([machine({ id: 8 })]);

    const { result, rerender } = renderHook(
      ({ did }: { did: number }) => useTarget(did, "connected"),
      { initialProps: { did: 7 } },
    );
    await waitFor(() => expect(result.current.deviceError).toBeTruthy());

    rerender({ did: 8 });

    await waitFor(() => expect(result.current.device?.id).toBe(8));
    expect(result.current.deviceError).toBeNull();
  });

  // 规格 2026-11-25 K3：名单读失败之后网络回来了，不该一直挂着横幅等用户点「重试」。
  it("名单读失败后网络恢复：自动重读一次，成功即清掉错误", async () => {
    mocked.mockRejectedValueOnce(new Error("offline"));
    mocked.mockResolvedValue([machine()]);

    const { result } = renderHook(() => useTarget(7, "connected"));
    await waitFor(() => expect(result.current.deviceError).toBeTruthy());

    act(() => {
      window.dispatchEvent(new Event("online"));
    });

    await waitFor(() => expect(result.current.device?.id).toBe(7));
    expect(result.current.deviceError).toBeNull();
    expect(mocked.mock.calls.length).toBe(2);
  });

  it("名单没失败：网络恢复不多取一次", async () => {
    mocked.mockResolvedValue([machine()]);

    const { result } = renderHook(() => useTarget(7, "connected"));
    await waitFor(() => expect(result.current.device?.id).toBe(7));

    act(() => {
      window.dispatchEvent(new Event("online"));
    });

    expect(mocked.mock.calls.length).toBe(1);
  });

  // 断线原因只探一次（R11）：reconnecting 期间会反复渲染，每次都探一遍等于把一条
  // 已经连不上的链路再压上一串请求。
  it("reconnecting 期间只探一次原因", async () => {
    mocked.mockResolvedValue([machine({ online: false })]);

    const { result, rerender } = renderHook(
      ({ state }: { state: string }) => useTarget(7, state),
      { initialProps: { state: "reconnecting" } },
    );

    await waitFor(() => expect(mocked.mock.calls.length).toBe(2)); // 取设备 + 探测
    rerender({ state: "reconnecting" });
    rerender({ state: "reconnecting" });
    expect(mocked.mock.calls.length).toBe(2);
    expect(result.current.machineOnline).toBe(false);
  });

  // 规格 2026-11-20 决策 8：同一屏上外壳与对话页也在要设备名单，目标设备不再单独
  // 打一遍；但断线探因要的是**这一刻**的在线态，不吃复用。
  it("初次取数与同屏的其他调用方共用一个请求，断线探因另取新的", async () => {
    mocked.mockResolvedValue([machine()]);

    const { result, rerender } = renderHook(
      ({ state }: { state: string }) => ({
        a: useTarget(7, state),
        b: useSessionTargetDevice(7, CID),
      }),
      { initialProps: { state: "connected" } },
    );
    await waitFor(() => expect(result.current.a.device?.id).toBe(7));
    await waitFor(() => expect(result.current.b.device?.id).toBe(7));
    expect(mocked.mock.calls.length).toBe(1);

    rerender({ state: "reconnecting" });
    await waitFor(() => expect(mocked.mock.calls.length).toBe(2));
  });

  it("名单被作废之后换台机器会取新的", async () => {
    mocked.mockResolvedValue([machine(), machine({ id: 8 })]);
    const { result, rerender } = renderHook(
      ({ did }: { did: number }) => useSessionTargetDevice(did, CID),
      { initialProps: { did: 7 } },
    );
    await waitFor(() => expect(result.current.device?.id).toBe(7));

    act(() => invalidateRosters(null));
    rerender({ did: 8 });

    await waitFor(() => expect(result.current.device?.id).toBe(8));
    expect(mocked.mock.calls.length).toBe(2);
  });

  // 复用的名单里没有目标那一台，不能直接判「找不到」：它可能是 10 秒内刚配对的。
  // 先取一份新的再下结论，否则旧名单就把新事实藏住了。
  it("复用的名单里没有目标时先取新的再下结论", async () => {
    mocked.mockResolvedValueOnce([machine()]);
    mocked.mockResolvedValueOnce([machine(), machine({ id: 8 })]);
    const { result, rerender } = renderHook(
      ({ did }: { did: number }) => useSessionTargetDevice(did, CID),
      { initialProps: { did: 7 } },
    );
    await waitFor(() => expect(result.current.device?.id).toBe(7));

    rerender({ did: 8 });

    await waitFor(() => expect(result.current.device?.id).toBe(8));
    expect(result.current.deviceError).toBeNull();
    expect(mocked.mock.calls.length).toBe(2);
  });

  // 探测撞上 401：会话已经失效，页面据此提示重新登录，而不是继续说「机器离线」。
  it("探测拿到 401 时判定会话失效", async () => {
    mocked.mockResolvedValueOnce([machine()]);
    mocked.mockRejectedValue(new ApiError(0, "unauthorized", 401));

    const { result } = renderHook(() => useTarget(7, "reconnecting"));

    await waitFor(() => expect(result.current.meValid).toBe(false));
  });
});

/**
 * 已移除的设备（spec 2026-11-30「会话所在设备已移除」）：GET /v1/devices 只有在用设备，
 * 所以「名单里没有这一台」既可能是刚配对、也可能是刚移除。判据顺序是
 * 1) 作废旧名单再读一次（新配对不能被 10 秒的缓存藏住）；
 * 2) 仍没有时读这一条对话的镜像行，按 removed_device / 是否曾经显示过来区分；
 * 3) 都不是才是「device not found」错误。
 */
describe("useSessionTargetDevice：设备已移除", () => {
  type Row = {
    conversation_id: string;
    device_fingerprint: string;
    removed_device?: { name: string };
  };

  /** 按调用次序给设备名单；row 是镜像行（undefined = 账号里没有这一行）。 */
  function stubApi(opts: {
    lists: DeviceItem[][];
    row?: Row;
    rowError?: unknown;
    conversationId?: string;
    onRowRead?: () => void;
  }) {
    let listCall = 0;
    const paths: string[] = [];
    mockedApi.mockImplementation(async (path: string) => {
      paths.push(path);
      if (path === "/v1/devices") {
        const list =
          opts.lists[Math.min(listCall, opts.lists.length - 1)] ?? [];
        listCall += 1;
        return { devices: list };
      }
      if (path.startsWith("/v1/agent-sessions?conversation_id=")) {
        opts.onRowRead?.();
        if (opts.rowError) throw opts.rowError;
        return {
          total: opts.row ? 1 : 0,
          items: opts.row ? [opts.row] : [],
        };
      }
      throw new Error("unexpected api call: " + path);
    });
    return {
      paths,
      get listCalls() {
        return listCall;
      },
    };
  }

  it("镜像行说已移除：交回它最后的名称与指纹，不报错也不留在线态", async () => {
    stubApi({
      lists: [[machine({ id: 8 })]],
      row: {
        conversation_id: CID,
        device_fingerprint: "fp-gone",
        removed_device: { name: "build-box" },
      },
    });

    const { result } = renderHook(() => useTarget(7, "connected"));

    await waitFor(() =>
      expect(result.current.removed).toEqual({
        fingerprint: "fp-gone",
        name: "build-box",
      }),
    );
    expect(result.current.device).toBeNull();
    expect(result.current.machineOnline).toBeNull();
    expect(result.current.deviceError).toBeNull();
  });

  it("账号里没有这一行，但这一屏显示过这台设备：按移除处理，名字用它最后的显示名", async () => {
    const shown = machine({
      display_name: "办公室的 Mac",
      fingerprint: "sha256:aaaa",
    });
    stubApi({ lists: [[shown], [machine({ id: 8 })]] });

    const { result, rerender } = renderHook(
      ({ state }: { state: string }) => useTarget(7, state),
      { initialProps: { state: "connected" } },
    );
    await waitFor(() => expect(result.current.device?.id).toBe(7));

    rerender({ state: "reconnecting" });

    await waitFor(() =>
      expect(result.current.removed).toEqual({
        fingerprint: "sha256:aaaa",
        name: "办公室的 Mac",
      }),
    );
    expect(result.current.device).toBeNull();
    expect(result.current.machineOnline).toBeNull();
    expect(result.current.deviceError).toBeNull();
  });

  it("镜像行在、却没有 removed_device：两次读对不上，仍是 device not found 错误", async () => {
    stubApi({
      lists: [[machine({ id: 8 })]],
      row: { conversation_id: CID, device_fingerprint: "fp-gone" },
    });

    const { result } = renderHook(() => useTarget(7, "connected"));

    await waitFor(() => expect(result.current.deviceError).toBeTruthy());
    expect(result.current.removed).toBeNull();
  });

  it("读镜像行失败：报错，不把失败说成已移除", async () => {
    stubApi({
      lists: [[machine({ id: 8 })]],
      rowError: new Error("boom"),
    });

    const { result } = renderHook(() => useTarget(7, "connected"));

    await waitFor(() => expect(result.current.deviceError).toBeTruthy());
    expect(result.current.removed).toBeNull();
  });

  it("旧名单里没有、新名单里有：直接认出设备，不去读镜像行（刚配对的不能算移除）", async () => {
    const api = stubApi({ lists: [[machine({ id: 8 })], [machine()]] });
    const onRowRead = vi.fn();
    // 让镜像行这条路一旦被走就看得见（本用例不该走）。
    const base = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, ...rest) => {
      if (path.startsWith("/v1/agent-sessions?conversation_id=")) onRowRead();
      return base(path, ...rest);
    });

    const { result } = renderHook(() => useTarget(7, "connected"));

    await waitFor(() => expect(result.current.device?.id).toBe(7));
    expect(result.current.removed).toBeNull();
    expect(onRowRead).not.toHaveBeenCalled();
    expect(api.listCalls).toBe(2);
  });

  it("reconnecting 是一次新的断线：名单里没有这台就按镜像行判移除", async () => {
    const api = stubApi({
      lists: [[machine()], [machine({ id: 8 })]],
      row: {
        conversation_id: CID,
        device_fingerprint: "fp-gone",
        removed_device: { name: "build-box" },
      },
    });
    const { result, rerender } = renderHook(
      ({ state }: { state: string }) => useTarget(7, state),
      { initialProps: { state: "connected" } },
    );
    await waitFor(() => expect(result.current.device?.id).toBe(7));

    rerender({ state: "reconnecting" });

    await waitFor(() => expect(result.current.removed?.name).toBe("build-box"));
    // 初次取数 + 这一次断线（探因那份名单同时用于移除判定，不另发一条）。
    expect(api.listCalls).toBe(2);
  });

  it("已设过目标后 disconnected 也是断线；第二次断线仍要再查，且不重复取名单", async () => {
    const api = stubApi({
      lists: [
        [machine()],
        [machine({ id: 8 })],
        [machine({ id: 8 }), machine({ id: 9 })],
      ],
      row: {
        conversation_id: CID,
        device_fingerprint: "fp-gone",
        removed_device: { name: "build-box" },
      },
    });
    const { result, rerender } = renderHook(
      ({ state }: { state: string }) => useTarget(7, state),
      { initialProps: { state: "connected" } },
    );
    await waitFor(() => expect(result.current.device?.id).toBe(7));

    rerender({ state: "disconnected" });
    await waitFor(() => expect(result.current.removed?.name).toBe("build-box"));
    const afterFirst = api.listCalls;

    rerender({ state: "connected" });
    rerender({ state: "disconnected" });
    await waitFor(() => expect(api.listCalls).toBe(afterFirst + 1));
  });

  it("还没有目标时的 disconnected 不算断线，不查镜像行", async () => {
    const api = stubApi({ lists: [[machine()]] });
    const { result, rerender } = renderHook(
      ({ has }: { has: boolean }) => useTarget(7, "disconnected", CID, has),
      { initialProps: { has: false } },
    );
    await waitFor(() => expect(result.current.device?.id).toBe(7));
    expect(api.listCalls).toBe(1);

    rerender({ has: true });
    await waitFor(() => expect(api.listCalls).toBe(2));
    expect(result.current.removed).toBeNull();
  });

  it("只是离线：设备仍在名单里，不判移除", async () => {
    stubApi({ lists: [[machine({ online: false })]] });
    const { result, rerender } = renderHook(
      ({ state }: { state: string }) => useTarget(7, state),
      { initialProps: { state: "connected" } },
    );
    await waitFor(() => expect(result.current.device?.id).toBe(7));

    rerender({ state: "reconnecting" });
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(result.current.removed).toBeNull();
    expect(result.current.machineOnline).toBe(false);
  });

  it("设备重新配对：账号信号后再查一次，找回来就清掉移除状态", async () => {
    const api = stubApi({
      lists: [[machine({ id: 8 })], [machine({ id: 8 })], [machine()]],
      row: {
        conversation_id: CID,
        device_fingerprint: "fp-gone",
        removed_device: { name: "build-box" },
      },
    });
    const { result } = renderHook(() => useTarget(7, "connected"));
    await waitFor(() => expect(result.current.removed?.name).toBe("build-box"));

    // 信号分发之前共享名单已经作废（use-account-channel）。
    deviceRoster.invalidate();
    act(() => result.current.refresh());

    await waitFor(() => expect(result.current.device?.id).toBe(7));
    expect(result.current.removed).toBeNull();
    // 初次取数 / 新名单 / 信号那一次：没有多出来的轮询。
    expect(api.listCalls).toBeLessThanOrEqual(3);
  });

  // 机器先离线、页面停在 reconnecting；之后它被移除，服务端改口「目标不存在」，
  // 通道落到 disconnected。这是服务端给的新答案，不能当成同一次断线略过。
  it("先离线后移除：从 reconnecting 落到 disconnected 时再查一次", async () => {
    const api = stubApi({
      lists: [[machine()], [machine({ online: false })], [machine({ id: 8 })]],
      row: {
        conversation_id: CID,
        device_fingerprint: "sha256:aaaa",
        removed_device: { name: "build-box" },
      },
    });
    const { result, rerender } = renderHook(
      ({ state }: { state: string }) => useTarget(7, state),
      { initialProps: { state: "connected" } },
    );
    await waitFor(() => expect(result.current.device?.id).toBe(7));
    rerender({ state: "reconnecting" });
    await waitFor(() => expect(result.current.machineOnline).toBe(false));
    expect(result.current.removed).toBeNull();

    rerender({ state: "disconnected" });

    await waitFor(() => expect(result.current.removed?.name).toBe("build-box"));
    expect(result.current.machineOnline).toBeNull();
    expect(api.listCalls).toBe(3);
  });

  it("同一台设备上换对话：设备和在线态原样留着，不重取名单", async () => {
    const api = stubApi({ lists: [[machine()]] });
    const { result, rerender } = renderHook(
      ({ id }: { id: string }) => useTarget(7, "connected", id),
      { initialProps: { id: CID } },
    );
    await waitFor(() => expect(result.current.device?.id).toBe(7));
    // 复用期已过：重取的话就会真的多发一个请求。
    deviceRoster.invalidate();

    rerender({ id: "other-conversation" });
    expect(result.current.device?.id).toBe(7);
    expect(result.current.machineOnline).toBe(true);
    await act(async () => {});
    expect(api.listCalls).toBe(1);
  });

  it("已移除时换到同一台设备的另一条对话：一直是已移除，名字换成新那一行的", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return { devices: [machine({ id: 8 })] };
      const id = new URL(path, "http://x").searchParams.get("conversation_id")!;
      return {
        items: [
          {
            conversation_id: id,
            device_fingerprint: "sha256:aaaa",
            removed_device: { name: id === CID ? "build-box" : "renamed" },
          },
        ],
      };
    });
    const { result, rerender } = renderHook(
      ({ id }: { id: string }) => useTarget(7, "connected", id),
      { initialProps: { id: CID } },
    );
    await waitFor(() => expect(result.current.removed?.name).toBe("build-box"));

    rerender({ id: "other-conversation" });
    expect(result.current.removed).not.toBeNull();
    await waitFor(() => expect(result.current.removed?.name).toBe("renamed"));
  });

  it("设备找回来之后再换对话：不再读镜像行，也不报「找不到」", async () => {
    const api = stubApi({
      lists: [[machine({ id: 8 })], [machine({ id: 8 })], [machine()]],
      row: {
        conversation_id: CID,
        device_fingerprint: "sha256:aaaa",
        removed_device: { name: "build-box" },
      },
    });
    const { result, rerender } = renderHook(
      ({ id }: { id: string }) => useTarget(7, "connected", id),
      { initialProps: { id: CID } },
    );
    await waitFor(() => expect(result.current.removed).not.toBeNull());
    deviceRoster.invalidate();
    act(() => result.current.refresh());
    await waitFor(() => expect(result.current.device?.id).toBe(7));
    const before = api.paths.length;

    rerender({ id: "other-conversation" });
    await act(async () => {});
    expect(api.paths).toHaveLength(before);
    expect(result.current.device?.id).toBe(7);
    expect(result.current.deviceError).toBeNull();
  });

  it("第二次断线只查移除：设备还在就不改在线态", async () => {
    const api = stubApi({
      lists: [[machine()], [machine()], [machine({ online: false })]],
    });
    const { result, rerender } = renderHook(
      ({ state }: { state: string }) => useTarget(7, state),
      { initialProps: { state: "connected" } },
    );
    await waitFor(() => expect(result.current.device?.id).toBe(7));
    rerender({ state: "reconnecting" });
    await waitFor(() => expect(api.listCalls).toBe(2));
    rerender({ state: "connected" });
    rerender({ state: "reconnecting" });
    await waitFor(() => expect(api.listCalls).toBe(3));
    await act(async () => {});
    expect(result.current.machineOnline).toBe(true);
  });

  // 配对成功先发一次信号（那时设备还没连上），连上之后再发一次。
  it("重新配对后先读到离线，连上的那次信号再把它改成在线", async () => {
    stubApi({
      lists: [
        [machine({ id: 8 })],
        [machine({ id: 8 })],
        [machine({ online: false })],
        [machine()],
      ],
      row: {
        conversation_id: CID,
        device_fingerprint: "sha256:aaaa",
        removed_device: { name: "build-box" },
      },
    });
    const { result } = renderHook(() => useTarget(7, "connected"));
    await waitFor(() => expect(result.current.removed).not.toBeNull());

    deviceRoster.invalidate();
    act(() => result.current.refresh());
    await waitFor(() => expect(result.current.machineOnline).toBe(false));

    deviceRoster.invalidate();
    act(() => result.current.refresh());
    await waitFor(() => expect(result.current.machineOnline).toBe(true));
  });

  it("信号后的那次读失败：保持原样，不报错", async () => {
    stubApi({ lists: [[machine({ online: false })]] });
    const { result } = renderHook(() => useTarget(7, "connected"));
    await waitFor(() => expect(result.current.machineOnline).toBe(false));

    mockedApi.mockRejectedValue(new Error("flaky"));
    deviceRoster.invalidate();
    act(() => result.current.refresh());
    await act(async () => {});
    expect(result.current.device?.id).toBe(7);
    expect(result.current.machineOnline).toBe(false);
    expect(result.current.deviceError).toBeNull();
  });

  it("旧对话的结果晚到：不盖掉新对话的结论", async () => {
    let resolveOld!: (v: unknown) => void;
    const removedRow = (id: string, name: string) => ({
      items: [
        {
          conversation_id: id,
          device_fingerprint: "sha256:aaaa",
          removed_device: { name },
        },
      ],
    });
    const asked: string[] = [];
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return { devices: [machine({ id: 8 })] };
      const id = new URL(path, "http://x").searchParams.get("conversation_id")!;
      asked.push(id);
      return id === CID
        ? new Promise((resolve) => {
            resolveOld = resolve;
          })
        : removedRow(id, "new name");
    });
    const { result, rerender } = renderHook(
      ({ id }: { id: string }) => useTarget(7, "connected", id),
      { initialProps: { id: CID } },
    );
    await waitFor(() => expect(asked).toEqual([CID]));

    rerender({ id: "other-conversation" });
    await waitFor(() => expect(result.current.removed?.name).toBe("new name"));

    await act(async () => resolveOld(removedRow(CID, "old name")));
    expect(result.current.removed?.name).toBe("new name");
  });

  it("换到另一台设备：同一次渲染里就不再是已移除", async () => {
    stubApi({
      lists: [[machine({ id: 8 })]],
      row: {
        conversation_id: CID,
        device_fingerprint: "sha256:aaaa",
        removed_device: { name: "build-box" },
      },
    });
    const { result, rerender } = renderHook(
      ({ did }: { did: number }) => useTarget(did, "connected"),
      { initialProps: { did: 7 } },
    );
    await waitFor(() => expect(result.current.removed).not.toBeNull());

    rerender({ did: 8 });
    expect(result.current.removed).toBeNull();
    await waitFor(() => expect(result.current.device?.id).toBe(8));
    expect(result.current.removed).toBeNull();
  });

  it("镜像行读失败之后重试：读到了就按它判", async () => {
    stubApi({ lists: [[machine({ id: 8 })]], rowError: new Error("boom") });
    const { result } = renderHook(() => useTarget(7, "connected"));
    await waitFor(() => expect(result.current.deviceError).toBeTruthy());

    stubApi({
      lists: [[machine({ id: 8 })]],
      row: {
        conversation_id: CID,
        device_fingerprint: "sha256:aaaa",
        removed_device: { name: "build-box" },
      },
    });
    act(() => result.current.retryDevice());
    await waitFor(() => expect(result.current.removed?.name).toBe("build-box"));
    expect(result.current.deviceError).toBeNull();
  });

  it("没有设备 id：不取名单，断线也不查", async () => {
    const api = stubApi({ lists: [[machine()]] });
    const { rerender } = renderHook(
      ({ state }: { state: string }) => useTarget(null, state),
      { initialProps: { state: "connected" } },
    );
    rerender({ state: "disconnected" });
    await act(async () => {});
    expect(api.paths).toEqual([]);
  });

  it("断线后探测到 401：第二次断线也一样判定会话失效", async () => {
    mocked.mockResolvedValue([machine()]);
    const { result, rerender } = renderHook(
      ({ state }: { state: string }) => useTarget(7, state),
      { initialProps: { state: "reconnecting" } },
    );
    await waitFor(() => expect(result.current.device?.id).toBe(7));
    rerender({ state: "connected" });
    mocked.mockRejectedValue(new ApiError(0, "unauthorized", 401));
    rerender({ state: "disconnected" });
    await waitFor(() => expect(result.current.meValid).toBe(false));
  });
});

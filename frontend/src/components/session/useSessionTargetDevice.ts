import {
  useCallback,
  useRef,
  useState,
  type Dispatch,
  type SetStateAction,
} from "react";

import { AccountChannelDevicePresence } from "@agentre-hub/agentre-wire";

import {
  readMirrorRow,
  removedDeviceOf,
  type RemovedDevice,
} from "@/components/session/sessionMirror";
import { useAccountChannel } from "@/hooks/use-account-channel";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { useRetryOnRecovery } from "@/hooks/use-retry-on-recovery";
import { ApiError } from "@/lib/api";
import {
  deviceDisplayName,
  deviceRoster,
  fetchDevices,
  type DeviceItem,
} from "@/lib/devices";

/**
 * 「这条会话跑在哪台机器上、它此刻还够不够得着」这一片状态。
 *
 * 从 SessionDetailView 里搬出来的：那个组件两千多行，取数与渲染缠在一起，而这五
 * 个值（device / deviceError / machineOnline / meValid / removed）只由本文件写，
 * 组件其余部分一律只读——是那个文件里边界最干净的一片。
 *
 * 搬出来的收益是这些边界条件终于测得动：抖动后错误要清掉、断线原因只探一次、
 * 探测撞上 401 要判会话失效、设备移除后按账号信号回来。它们此前只能靠把整个详情
 * 页渲染出来间接碰到。
 *
 * 拆成两个 hook 是被调用顺序逼的，不是风格：中继连的是 device.fingerprint，
 * 所以 useRelayChannel 必须排在取设备之后；而断线原因探测要看它吐出来的
 * relayState，只能再排在中继之后。中间那一层归组件，两头归这里。
 */
export interface SessionTargetDevice {
  device: DeviceItem | null;
  deviceError: unknown;
  /** 那台机器此刻在不在线；还没问出来时是 null（「不知道」，不是「离线」）。 */
  machineOnline: boolean | null;
  /** 浏览器这边的登录会话还有效吗。探测撞上 401 时转 false。 */
  meValid: boolean;
  /** 承载设备已从账号移除：有值时设备与在线态都交回 null，也不是错误。 */
  removed: RemovedDevice | null;
  /** 名单读失败后的「重试」：作废共享名单、重新取一遍（成功即清掉 deviceError）。 */
  retryDevice: () => void;
  /** 交给 useReconnectProbe 的把手，调用方只管原样传过去。 */
  probe: ProbeHandle;
  /**
   * 账号说设备清单变了（有设备上线、刚配对或被移除）：静默再读一次名单，读不到就
   * 保持原样。共享名单在信号分发之前已经作废，这里不再作废一遍。
   */
  refresh: () => void;
}

export interface ProbeHandle {
  setMachineOnline: Dispatch<SetStateAction<boolean | null>>;
  setMeValid: Dispatch<SetStateAction<boolean>>;
  /** 刚取的名单里没有这台设备：去读这条对话的镜像行，判它是不是被移除了。 */
  confirmMissing: () => void;
}

export function useSessionTargetDevice(
  did: number | null,
  conversationId: string,
): SessionTargetDevice {
  const [device, setDevice] = useState<DeviceItem | null>(null);
  const [deviceError, setDeviceError] = useState<unknown>(null);
  const [machineOnline, setMachineOnline] = useState<boolean | null>(null);
  const [meValid, setMeValid] = useState(true);
  const [removed, setRemoved] = useState<RemovedDevice | null>(null);
  // 最新的名单里没有这台设备：每确认一次加一，0 = 没有这回事。移除是设备的事实，跟着
  // did 走；它最后的名称要看这条对话的镜像行，由下面那只 effect 去读。
  const [missing, setMissing] = useState(0);
  // 账号的设备信号每来一次加一。
  const [signals, setSignals] = useState(0);
  // 「重试」改的是它：effect 只在回调里写状态，重取靠它换依赖。
  const [round, setRound] = useState(0);
  const retryDevice = useCallback(() => {
    deviceRoster.invalidate();
    setRound((r) => r + 1);
  }, []);

  /*
    换目标机器时先把这一片**清空**，不要等新的取回来再覆盖。

    下面那只 effect 排在渲染之后，中间隔着整整一个往返：不清的话，那一段里屏幕上
    挂的是**上一台**的在线状态、名字与移除状态，全部记在新目标账上。上一台离线时
    新目标先被扣一顶红色的「机器离线」（横幅里还写着上一台的名字）；反过来（上一台
    在线、新的其实离线）更糟——那一段输入框是可用的，敲进去的话发不出去。

    只换对话不清：这几格说的都是设备，同一台设备上换一条对话，没有哪一格过期。

    `machineOnline` 的 null 是「还没问出来」，不是「离线」：`deriveSessionViewStatus`
    早就为它留好了「连接中」那一档，清空即接上那一档。

    `meValid` 不在此列：它是**账号**级的事实，不随目标机器变。
  */
  const [lastDid, setLastDid] = useState(did);
  if (lastDid !== did) {
    setLastDid(did);
    setDevice(null);
    setDeviceError(null);
    setMachineOnline(null);
    setRemoved(null);
    setMissing(0);
    setSignals(0);
  }

  /** 按一份新名单落状态：有这台就用它，没有就去判是不是被移除了。 */
  const applyList = (list: DeviceItem[]) => {
    const found = list.find((d) => d.id === did);
    if (!found) {
      setMissing((n) => n + 1);
      return;
    }
    setDevice(found);
    setMachineOnline(found.online);
    // 上一次取数失败（网络抖动）留下的错误必须清掉：不清的话，嵌入右栏
    // 从那次失败起永久卡在错误态——之后切到哪台机器、取数多成功都只显示
    // 旧错误，只能整页刷新救回。
    setDeviceError(null);
    setRemoved(null);
    setMissing(0);
  };

  // 取设备。换设备时同时重新允许一次 reconnecting 原因探测（R11）——旧设备的探测
  // 结论不属于新设备。
  //
  // 走共享名单：外壳与对话页同一屏上也在要它，没有理由再单独打一遍（规格 2026-11-20
  // 决策 8）。下面的断线探因不走——它要的是这一刻的在线态。
  //
  // 复用来的名单里没有这一台时不当场判「找不到」：它可能是这 10 秒里刚配对的。
  // 作废再取一份新的，用新的下结论——旧名单不能把新事实藏住。
  useAliveEffect(
    (alive) => {
      if (did === null) return;
      deviceRoster
        .get()
        .then((list) => {
          if (list.some((d) => d.id === did)) return list;
          deviceRoster.invalidate();
          return deviceRoster.get();
        })
        .then((list) => {
          if (alive()) applyList(list);
        })
        .catch((e: unknown) => {
          if (alive()) setDeviceError(e);
        });
    },
    [did, round],
  );

  useAliveEffect(
    (alive) => {
      if (signals === 0 || did === null) return;
      deviceRoster
        .get()
        .then((list) => {
          if (alive()) applyList(list);
        })
        // 静默重读没读到：不是新事实，保持屏幕上已有的东西。
        .catch(() => {});
    },
    [signals, did],
  );

  /*
    最新的名单里没有这台设备，再按这条对话的镜像行下结论：
      - 行上写着 removed_device：已移除；
      - 账号里没有这一行（没保存过），而这一屏显示过这台设备：也是已移除，用它最后的名字；
      - 其余是两次读对不上，报「找不到」，可以重试。
    读失败照样报错，不把它说成已移除。换对话时重读（名字取自新那一行），读到之前
    沿用手上的结论：设备是同一台，移除的事实没有变。
  */
  useAliveEffect(
    (alive) => {
      if (missing === 0) return;
      readMirrorRow(conversationId)
        .then((row) => {
          if (!alive()) return;
          const gone = row
            ? removedDeviceOf(row)
            : device
              ? {
                  fingerprint: device.fingerprint,
                  name: deviceDisplayName(device),
                }
              : undefined;
          setRemoved(gone ?? null);
          setDeviceError(gone ? null : new Error("device not found"));
        })
        .catch((e: unknown) => {
          if (alive()) setDeviceError(e);
        });
    },
    [missing, conversationId],
  );

  const refresh = useCallback(() => setSignals((n) => n + 1), []);
  const confirmMissing = useCallback(() => setMissing((n) => n + 1), []);

  // 网络恢复 / 回前台 / 通道重连时，读失败的名单自己再取一次（规格 2026-11-25 K3）：
  // 此前横幅一直挂到用户点「重试」或整页刷新。
  useRetryOnRecovery(deviceError, retryDevice);

  return {
    retryDevice,
    // 已移除时没有设备、没有在线态，也不是一个错误。
    device: removed ? null : device,
    deviceError: removed ? null : deviceError,
    machineOnline: removed ? null : machineOnline,
    meValid,
    removed,
    refresh,
    probe: { setMachineOnline, setMeValid, confirmMissing },
  };
}

/**
 * 断线时取一次此刻的名单，问两件事。
 *
 *  - **这台机器在不在线**（R11）：首次进入 reconnecting（= 连接失败）时探测，每台机器
 *    只探一次。「探过了」记的是**探的哪一台**而不是一个布尔：换设备时旧设备的探测
 *    结论不属于新设备，得重新允许一次。记设备号就不必再从外面把标志位拨回去。
 *  - **它还在不在账号里**：每次落到 reconnecting 或 disconnected 都查。先离线、后移除
 *    的机器正是从 reconnecting 落到 disconnected 的——那是服务端改口「目标不存在」，
 *    不是同一次断线。
 *
 * `hasTarget` 为假时不查：通道还没开，那时的 disconnected 是「还没开始连」；已移除的
 * 那一屏也没有目标。
 *
 * 带 alive 守卫：断线期间切换目标设备或卸载时，旧设备那次还在路上的结果不得覆盖成
 * 旧目标（或卸载后）的结论。
 */
export function useReconnectProbe(
  probe: ProbeHandle,
  did: number | null,
  relayState: string,
  hasTarget: boolean,
): void {
  const probedFor = useRef<number | null>(null);
  useAliveEffect(
    (alive) => {
      if (did === null || !hasTarget) return;
      if (relayState !== "reconnecting" && relayState !== "disconnected")
        return;
      const probeOnline =
        relayState === "reconnecting" && probedFor.current !== did;
      if (probeOnline) probedFor.current = did;
      fetchDevices()
        .then((list) => {
          if (!alive()) return;
          const found = list.find((d) => d.id === did);
          if (probeOnline) probe.setMachineOnline(found?.online ?? null);
          if (!found) probe.confirmMissing();
        })
        .catch((e: unknown) => {
          if (!alive()) return;
          if (e instanceof ApiError && e.status === 401)
            probe.setMeValid(false);
        });
    },
    // probe 不进依赖：它每次渲染都是新对象，进去会让 effect 每帧重跑，而它装的
    // 那几个函数本来就是稳定的。
    [relayState, did, hasTarget],
  );
}

/**
 * 账号设备信号的接收器：设备上线、重新配对或被移除时服务端发 AccountChannelDevicePresence。
 * 做成组件是为了按需挂上——只有「已移除」或「离线」在等设备回来时才订阅。
 */
export function DevicePresenceWatcher({ onSignal }: { onSignal: () => void }) {
  useAccountChannel([AccountChannelDevicePresence], onSignal);
  return null;
}

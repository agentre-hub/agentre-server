import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
} from "react";

import { useAccountChannel } from "@/hooks/use-account-channel";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import {
  AccountChannelDevicePresence,
  AccountChannelMirrorChanged,
  AccountChannelSyncVersion,
} from "@/lib/accountChannel";
import { fetchPendingAppAccessCount } from "@/lib/appAccess";
import { attentionRoster } from "@/lib/attentionCount";
import { deviceRoster, runsSessions } from "@/lib/devices";
import {
  reviewNeedsMeRoster,
  subscribeReviewLiveWaitingChanges,
} from "@/lib/reviews";
import type { Roster } from "@/lib/rosterFetch";

/** 导航上要显示的数；null = 还没取到或取不到，那时什么都不画。 */
export interface NavCounts {
  /** 「N 件事等你」：在线设备上等我的对话 + 等我处理的审阅，缺任何一半都是 null。 */
  home: number | null;
  /** 等我处理的审阅。 */
  reviews: number | null;
  /** 等授权的应用。 */
  apps: number | null;
  /** 能跑会话的设备：在线 / 全部。 */
  devices: { online: number; total: number } | null;
}

const EMPTY: NavCounts = {
  home: null,
  reviews: null,
  apps: null,
  devices: null,
};

const NavCountsContext = createContext<NavCounts>(EMPTY);
/** 外壳取一份，页面（「更多」）从这里读，不再各取一遍。 */
export const NavCountsProvider = NavCountsContext.Provider;
export function useShellNavCounts(): NavCounts {
  return useContext(NavCountsContext);
}

/**
 * 一份共享名单此刻的数。冷启动先铺本机存的上一份（规格 2026-11-25 决策 A1）；这一次
 * 取不到就收回 null，不停在旧数字上。只认最后发出的那一次。
 */
function useRosterCount<T>(
  roster: Roster<T>,
  signals: readonly string[],
): [T | null, () => void] {
  const [value, setValue] = useState<T | null>(null);
  const seq = useRef(0);
  const settled = useRef(false);
  const reload = useCallback(() => {
    const mine = ++seq.current;
    const land = (next: T | null) => {
      if (mine !== seq.current) return;
      settled.current = true;
      setValue(next);
    };
    roster.get().then(land, () => land(null));
  }, [roster]);
  useAliveEffect(
    (alive) => {
      void roster.stored().then((stored) => {
        if (alive() && !settled.current && stored !== undefined)
          setValue(stored);
      });
      reload();
    },
    [roster, reload],
  );
  useAccountChannel(signals, reload);
  return [value, reload];
}

/** 外壳用的那一份取数：侧栏、手机底部菜单与「更多」共用。 */
export function useNavCounts(): NavCounts {
  // 设备上线会让「等我处理且在线」的条数变，所以两类信号都认。
  const [attention] = useRosterCount(attentionRoster, [
    AccountChannelMirrorChanged,
    AccountChannelDevicePresence,
  ]);
  // 与这份数的作废信号同一组：镜像会话转入等我回答、设备上下线都会改变它。
  const [reviews, reloadReviews] = useRosterCount(reviewNeedsMeRoster, [
    AccountChannelSyncVersion,
    AccountChannelMirrorChanged,
    AccountChannelDevicePresence,
  ]);
  // 只在桌面端的会话没有账号信号：审阅页的实时查询看到它进出等我回答时也重数。
  useEffect(
    () => subscribeReviewLiveWaitingChanges(reloadReviews),
    [reloadReviews],
  );

  // 只订在线态这一类信号——别人发条消息不该让侧栏重取一遍设备。离线的那一声要晚
  // 半分钟左右：server 那边的在线态是到期即离线的 Redis 键，到期了才说。
  const [devices, setDevices] = useState<NavCounts["devices"]>(null);
  const [apps, setApps] = useState<number | null>(null);
  const reloadDevicesAndApps = useCallback(() => {
    deviceRoster
      .get()
      .then((list) => setDevices(deviceMetaOf(list)))
      .catch(() => {});
    fetchPendingAppAccessCount()
      .then(setApps)
      .catch(() => {});
  }, []);
  useEffect(() => reloadDevicesAndApps(), [reloadDevicesAndApps]);
  useAccountChannel([AccountChannelDevicePresence], reloadDevicesAndApps);

  return {
    home:
      attention !== null && reviews !== null
        ? attention.needsAttentionOnline + reviews
        : null,
    reviews,
    apps,
    devices,
  };
}

/**
 * 与总览同一口径：只数能跑会话的机器。agrctl 的 cli 设备是调用方，没有在线态，算进去
 * 就成了一台永远离线的设备。
 */
function deviceMetaOf(list: { kind: string; online: boolean }[]): {
  online: number;
  total: number;
} {
  const machines = list.filter(runsSessions);
  return {
    online: machines.filter((d) => d.online).length,
    total: machines.length,
  };
}

import { useCallback, useState } from "react";

import { useAliveEffect } from "@/hooks/use-alive-effect";
import {
  deviceDisplayName,
  deviceRoster,
  type DeviceItem,
} from "@/lib/devices";

/** 按指纹查账号里一台设备的名字；名单没到或没有这台时是 undefined。 */
export function useDeviceNames(): (fingerprint: string) => string | undefined {
  const [devices, setDevices] = useState<DeviceItem[]>([]);
  useAliveEffect((alive) => {
    deviceRoster.get().then(
      (list) => {
        if (alive()) setDevices(list);
      },
      // 查不到名字时照指纹显示。
      () => {},
    );
  }, []);
  return useCallback(
    (fingerprint) => {
      const device = devices.find((d) => d.fingerprint === fingerprint);
      return device && deviceDisplayName(device);
    },
    [devices],
  );
}

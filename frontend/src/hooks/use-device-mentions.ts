import { useState } from "react";

import type { DeviceLabelParts } from "@agentre-hub/agentre-ui";

import { useAliveEffect } from "@/hooks/use-alive-effect";
import {
  deviceDisplayName,
  fetchDevices,
  machineLabelLookup,
  runsSessions,
  type DeviceItem,
} from "@/lib/devices";

/** 交给共享包 `buildMentionSources` 第三个入参的形状。 */
export interface DeviceMentionItem {
  fp: string;
  name: string;
  online: boolean;
  displayParts?: DeviceLabelParts;
}

/**
 * 账号下的机器投影成 `@` 菜单要的清单。
 *
 * 指纹是设备提及在正文里的唯一身份（共享包的 `MentionRef.fp`）—— 消息会被别的
 * 机器读到，那时候只有指纹还指得回同一台。没有指纹的行因此整条不列：与其发一个
 * `fp=""` 的空壳，不如它不在菜单里。
 *
 * 这一端没有「本机」那一档：浏览器不是一台机器（桌面端才有，见那边的
 * `buildDeviceMentionItems`）。agrctl 的 cli 设备也不列：它是调用方而不是机器，
 * 没有在线态可画。
 */
export function toDeviceMentionItems(
  devices: DeviceItem[],
): DeviceMentionItem[] {
  // 菜单里的名字是账号名，插进正文的也用它，后缀只出现在菜单行上。
  const labels = machineLabelLookup(devices);
  return devices
    .filter((d) => d.fingerprint && runsSessions(d))
    .map((d) => ({
      fp: d.fingerprint,
      name: deviceDisplayName(d),
      online: d.online,
      displayParts: labels.partsOf(d),
    }));
}

/**
 * `@` 菜单里那份设备清单（服务端这一侧）。
 *
 * 取一次就够：菜单里的在线态是一枚装饰点，提及是上下文引用而不是派发决定
 * （设备页仍然是实时的）。拉失败就是空清单 —— 设备那一组不出现，`@` 的其余部分
 * 照常。
 */
export function useDeviceMentions(): DeviceMentionItem[] {
  const [devices, setDevices] = useState<DeviceMentionItem[]>([]);

  useAliveEffect((alive) => {
    fetchDevices()
      .then((list) => {
        if (alive()) setDevices(toDeviceMentionItems(list));
      })
      .catch(() => {});
  }, []);

  return devices;
}

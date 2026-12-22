import { AccountChannelDevicePresence } from "@/lib/accountChannel";
import { api } from "@/lib/api";
import { deviceRoster, runsSessions } from "@/lib/devices";
import { createRoster } from "@/lib/rosterFetch";
import type { WireDeviceFactsEntry } from "@/lib/appsPort";

/**
 * 各设备上报的情况。应用页与外壳的角标同屏都要，共用一次请求；上报有变化时 server 发的
 * 就是设备在线态那一类信号。
 */
export const deviceFactsRoster = createRoster(
  async () =>
    (await api<{ devices?: WireDeviceFactsEntry[] }>("/v1/devices/facts"))
      .devices ?? [],
  [AccountChannelDevicePresence],
);

/**
 * 有几个应用在等用户答复「能不能用 Agent」，给导航「应用」的角标用。
 *
 * 只看设备上报的情况，不去逐台问设备：外壳在每一页上都有，而设备在请求出现与消失时
 * 都会立刻上报。离线设备上的不算——那边答不了，应用页也不列它。
 */
export async function fetchPendingAppAccessCount(): Promise<number> {
  const [devices, facts] = await Promise.all([
    deviceRoster.get(),
    deviceFactsRoster.get(),
  ]);
  const online = new Set(
    devices
      .filter((d) => d.status === 1 && d.online && runsSessions(d))
      .map((d) => d.fingerprint),
  );
  return facts
    .filter((entry) => online.has(entry.fingerprint))
    .flatMap((entry) => entry.report?.apps ?? [])
    .filter((app) => app.agent_access?.pending).length;
}

// 控制台的设备页数据源（规格 2026-11-25「设备页」）：账号设备顺序与标签（device_pref，
// 经同步到达各桌面端）、各设备最后一次上报的情况、仅此设备的 CLI 路径覆盖。控制台没有
// 「这台电脑」，也没有本机优先开关：列表顺序即账号顺序。
import type {
  DeviceFactsReportDTO,
  DeviceKind,
  DeviceListItemView,
} from "@agentre-hub/agentre-ui";

import { rpcMethods } from "@agentre-hub/agentre-wire";

import { api } from "@/lib/api";
import { deviceDisplayName, type DeviceItem } from "@/lib/devices";
import { withRelayClient } from "@/lib/relayClientPool";
import { machineTarget } from "@/lib/relayTarget";

/** GET /v1/engine/device-prefs 的一台：只有存活的桌面端与 agentred，按账号顺序。 */
export interface DevicePref {
  device_id: number;
  fingerprint: string;
  name: string;
  kind: string;
  labels: string[] | null;
}

/** GET /v1/devices/facts 的一台（syncwire.DeviceFactsList 的一项）。 */
export interface DeviceFactsItem {
  device_id: number;
  fingerprint: string;
  name: string;
  kind: string;
  reported: boolean;
  /** server 收到这份上报的时刻（Unix 毫秒）；没上报过为 0。 */
  reported_at: number;
  report?: DeviceFactsReportDTO | null;
}

export async function fetchDevicePrefs(): Promise<DevicePref[]> {
  const res = await api<{ devices?: DevicePref[] }>("/v1/engine/device-prefs");
  return res.devices ?? [];
}

/** 整份顺序（指纹，按新顺序）；没列出的设备由服务端按原相对顺序排在末尾。 */
export async function saveDeviceOrder(fingerprints: string[]): Promise<void> {
  await api("/v1/engine/device-prefs/order", {
    method: "PUT",
    body: JSON.stringify({ fingerprints }),
  });
}

/** 整体替换一台设备的标签；[] 清空。 */
export async function saveDeviceLabels(
  fingerprint: string,
  labels: string[],
): Promise<void> {
  await api("/v1/engine/device-prefs/labels", {
    method: "PUT",
    body: JSON.stringify({ fingerprint, labels }),
  });
}

/** 设这台设备上这种运行时的 CLI 路径；空串 = 回到自动探测。 */
export async function setDeviceCLIPath(
  fingerprint: string,
  runtime: string,
  path: string,
): Promise<void> {
  await api("/v1/engine/device-cli-paths", {
    method: "PUT",
    body: JSON.stringify({ runtime, fingerprint, cli_path: path }),
  });
}

export async function fetchDeviceFacts(): Promise<DeviceFactsItem[]> {
  const res = await api<{ devices?: DeviceFactsItem[] }>("/v1/devices/facts");
  return res.devices ?? [];
}

/**
 * 让那台设备立即重探（device.facts{refresh}，经中继按机器寻址；agentred 与桌面端都答它）。
 * 登录了账号的那台在答话之前已把新情况报给 server，调用方随后重读 /v1/devices/facts 即可。
 * 拨不通或对面报错都抛，设备行据此就地说「刷新失败」。
 */
export async function refreshDeviceFactsOnMachine(
  fingerprint: string,
): Promise<void> {
  await withRelayClient(machineTarget(fingerprint), (client) =>
    client.request(rpcMethods.deviceFacts, { refresh: true }),
  );
}

/**
 * 设备页的行：账号设备顺序（prefs）决定成员与次序，在线态、名字、版本与系统取设备清单，
 * 情况取最后一份上报。设备清单里已经没有的那台（刚被撤销）不画。
 */
export function dispatchDeviceViews(
  prefs: readonly DevicePref[],
  devices: readonly DeviceItem[],
  facts: readonly DeviceFactsItem[],
): DeviceListItemView[] {
  const byFingerprint = new Map(devices.map((d) => [d.fingerprint, d]));
  const factsByFingerprint = new Map(facts.map((f) => [f.fingerprint, f]));
  const views: DeviceListItemView[] = [];
  for (const pref of prefs) {
    const device = byFingerprint.get(pref.fingerprint);
    if (!device) continue;
    const reported = factsByFingerprint.get(pref.fingerprint);
    views.push({
      fingerprint: pref.fingerprint,
      name: deviceDisplayName(device) || pref.name,
      kind: (pref.kind === "desktop" ? "desktop" : "agentred") as DeviceKind,
      isSelf: false,
      online: device.online,
      lastSeenAt: device.last_seen_at,
      labels: pref.labels ?? [],
      version: device.version || undefined,
      platform: device.platform || undefined,
      facts: reported?.reported ? (reported.report ?? null) : null,
      reportedAt: reported?.reported ? reported.reported_at : 0,
    });
  }
  return views;
}

import { AccountChannelDevicePresence } from "@agentre-hub/agentre-wire";
import { deviceLabels } from "@agentre-hub/agentre-ui";

import { api } from "@/lib/api";
import { createRoster } from "@/lib/rosterFetch";

/**
 * GET /v1/devices 的响应契约。
 *
 * 这是 internal/api/device.ListDevicesItem 在前端这一侧的唯一一份声明。各页各写一份的话，
 * 少写的字段不会报错，只会在那个页面上安静地缺一段。device-item-contract.test.ts
 * 逐字段盯着它与 Go 那份对齐，也盯着不许有第二份。
 *
 * 字段全是必填：后端结构体里没有 omitempty，一条设备行永远带齐这十四个键。
 */
export interface DeviceItem {
  id: number;
  /** 设备 claim 时自报的名字（通常是主机名）。它归设备所有，每次重新配对会被覆盖。 */
  name: string;
  /**
   * 用户给这台设备起的**账号级**备注名，空串 = 没起过。
   *
   * 同一台电脑上的几个 checkout 在账号里就是几行同名设备；这一格是唯一分得清谁是谁
   * 的东西，而且它是账号级的——控制台、桌面端、任何一端看到的都是同一个名字。
   * 显示用 deviceDisplayName()，不要直接读这一格。
   */
  display_name: string;
  kind: string;
  platform: string;
  version: string;
  fingerprint: string;
  last_seen_at: number;
  status: number;
  online: boolean;
  is_this_device: boolean;
  /** 替这台 cli 设备签发凭据的桌面端；0 或缺席 = 它是自己登录的。 */
  parent_device_id?: number;
  /**
   * 上一次镜像握手是不是被那台机器判定协议版本不合而拒绝（server 按 (账号, 机器)
   * 记的共享状态）。设备卡据此出「版本不一致」的强提示，而不是一句泛泛的连不上。
   */
  protocol_mismatch: boolean;
  /**
   * 那台机器最近一次镜像握手自报的短 commit。空串 = 非发布构建（开发构建）——
   * 只有 `daemon_build_known` 为真时这层含义才成立。
   */
  daemon_commit: string;
  /**
   * server 到底知不知道那台机器跑的是哪个构建（至少成功握过一次手）。为假时
   * `daemon_commit` 的空串表示「不知道」而不是「开发构建」，卡上因此不下任何判断。
   */
  daemon_build_known: boolean;
}

/**
 * 这台设备能不能跑会话（agentred / desktop）。对话页的机器轴、空态出口都按它认
 * 「机器」，判据只此一份，加一种能跑会话的 kind 时只改这里。
 */
export function runsSessions(d: { kind: string }): boolean {
  return d.kind === "agentred" || d.kind === "desktop";
}

/**
 * 取账号下的设备清单。
 *
 * 这是前端唯一直接打 `/v1/devices` 的地方。
 *
 * 它本身每次都打一个新请求：写完之后要读回实情的地方（设备页改名、撤销之后）、
 * 断线探因（useReconnectProbe）要的就是这一刻的名单。同一屏上好几处只是「要一份
 * 名单」的，走下面的 `deviceRoster`。
 */
export async function fetchDevices(): Promise<DeviceItem[]> {
  const res = await api<{ devices?: DeviceItem[] }>("/v1/devices");
  return res.devices ?? [];
}

/**
 * 共享的那一份设备名单（`@/lib/rosterFetch`）：外壳、对话页与目标设备 hook 同一屏上
 * 共用一个在飞请求、10 秒内复用。设备上下线的信号作废它。
 */
export const deviceRoster = createRoster(
  fetchDevices,
  [AccountChannelDevicePresence],
  "roster-devices",
);

/**
 * 这一行到底叫什么：用户设过备注名就用它，没设就回落到设备自报名。
 *
 * 回落规则在服务端也写了一遍（device_entity.EffectiveName），两边是同一条：服务端拿它
 * 答改名端点「这一改之后生效的显示名」，前端拿它渲染。之所以不由服务端直接合成一格
 * 发过来，是因为改名对话框要同时拿到两者——自报名当占位符、备注名当输入框的当前值，
 * 合成之后就再也分不出「没设过」和「设成了和主机名一样」。
 */
export function deviceDisplayName(d: {
  name: string;
  display_name?: string;
}): string {
  return d.display_name?.trim() || d.name;
}

/**
 * 整份设备名单算出的标签。
 *
 * 名称一律是账号名（备注名优先），后缀由**整份**名单决定。所以调用方要在收窄
 * （范围、搜索、只看在线的）之前算好：收窄之后重算，同名设备的后缀就没了。
 */
export function deviceLabelLookup(devices: readonly DeviceItem[]) {
  const partsOf = deviceLabels(devices, (d) => ({
    name: deviceDisplayName(d),
    kind: d.kind,
    fingerprint: d.fingerprint,
  }));
  const byId = (id: number) => {
    const device = devices.find((d) => d.id === id);
    return device ? partsOf(device) : undefined;
  };
  const byFingerprint = (fingerprint: string) => {
    const device = devices.find((d) => d.fingerprint === fingerprint);
    return device ? partsOf(device) : undefined;
  };
  return { partsOf, byId, byFingerprint };
}

/**
 * 把桌面端代签的 cli 设备归到那台桌面端名下：它与桌面端同名，单独成行就像是多出了一台
 * 电脑。名单里找不到所属桌面端的照常单独列出，否则就没有地方撤销它了。
 */
export function groupCliChildren(devices: readonly DeviceItem[]) {
  const desktops = new Set(
    devices.filter((d) => d.kind === "desktop").map((d) => d.id),
  );
  const isChild = (d: DeviceItem) =>
    d.kind === "cli" && desktops.has(d.parent_device_id ?? 0);
  return {
    roots: devices.filter((d) => !isChild(d)),
    isChild,
    childrenOf: (id: number) =>
      devices.filter((d) => isChild(d) && d.parent_device_id === id),
  };
}

/**
 * 能跑会话的那些机器的标签，从整份设备名单算。
 *
 * 只列机器的地方都用它：网页和 agrctl 的登录不在那些清单里，与它们同名不算同名。
 * 设备页把它们也列出来，用的是 `deviceLabelLookup`。
 */
export function machineLabelLookup(devices: readonly DeviceItem[]) {
  return deviceLabelLookup(devices.filter(runsSessions));
}

/**
 * 设/改/清一台设备的账号级备注名，交回这一改之后**生效**的显示名。
 *
 * 空串（或只有空白）= 清空，生效的显示名回落到设备自报名。
 */
export async function renameDevice(
  id: number,
  displayName: string,
): Promise<string> {
  try {
    const res = await api<{ display_name: string }>(`/v1/devices/${id}`, {
      method: "PATCH",
      body: JSON.stringify({ display_name: displayName }),
    });
    return res.display_name;
  } finally {
    // 失败也作废：请求可能已经写进去了，只是应答没回来。
    deviceRoster.invalidate();
  }
}

/**
 * 撤销一台设备的授权。设备名单随之作废（与改名同一条规矩）：外壳的设备数与对话页
 * 的组头不能在这之后 10 秒内还把它算进去。
 */
export async function revokeDevice(id: number): Promise<void> {
  try {
    await api(`/v1/oauth/token/revoke`, {
      method: "POST",
      body: JSON.stringify({ device_id: id }),
    });
  } finally {
    // 失败也作废：请求可能已经写进去了，只是应答没回来。
    deviceRoster.invalidate();
  }
}

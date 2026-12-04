import { adminGet, adminSend } from "@/lib/adminApi";

export type DeviceKind = "desktop" | "agentred";
export type DeviceStatus = "online" | "offline";

export interface DeviceOwner {
  id: number;
  name: string;
  email: string;
}

export interface DeviceItem {
  id: number;
  /** 生效的显示名（备注名 → 自报名 → 指纹缩写），与账号详情同一回落。 */
  name: string;
  kind: DeviceKind;
  platform: string;
  version: string;
  owner: DeviceOwner;
  online: boolean;
  last_seen_at: number;
  created_at: number;
}

export interface DeviceVersionCount {
  kind: DeviceKind;
  version: string;
  count: number;
}

export interface LatestRelease {
  /** 未开启版本检查或取不到最新发布时为 false：页面不标旧版本。 */
  known: boolean;
  version: string;
}

export interface DevicesResponse {
  items: DeviceItem[];
  total: number;
  versions: DeviceVersionCount[];
  latest: LatestRelease;
}

export interface DevicesQuery {
  q: string;
  kind: DeviceKind | null;
  status: DeviceStatus | null;
  version: string;
  page: number;
  pageSize: number;
}

/**
 * 设备清单（task 24）。`version` 是精确的版本号；从版本分布里选中一条时，页面同时
 * 带上它所属的 kind（版本分布按类型分开）。
 */
export function fetchDevices(query: DevicesQuery): Promise<DevicesResponse> {
  return adminGet<DevicesResponse>("/devices", {
    q: query.q || undefined,
    kind: query.kind ?? undefined,
    status: query.status ?? undefined,
    version: query.version || undefined,
    page: query.page,
    page_size: query.pageSize,
  });
}

/** 撤销一台设备：效果与所有者在自己控制台里撤销相同。 */
export function revokeDevice(id: number): Promise<{ revoked: boolean }> {
  return adminSend<{ revoked: boolean }>("POST", `/devices/${id}/revoke`);
}

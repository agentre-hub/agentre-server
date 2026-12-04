import { adminGet } from "@/lib/adminApi";

/** 概览的三块取数与最近的管理操作；路径与响应形状同 /v1/admin/overview/*、/v1/admin/audit。 */

export interface OverviewStats {
  accounts: { total: number; new_7d: number };
  devices: { online: number; total: number };
  forwards: number;
  banned: number;
}

export interface DeviceVersionCount {
  kind: string;
  version: string;
  count: number;
}

export interface LatestRelease {
  /** 未开启版本检查或取不到最新发布时为 false：页面不标旧版本。 */
  known: boolean;
  version: string;
}

export interface OverviewVersions {
  release_check: boolean;
  latest: LatestRelease;
  groups: DeviceVersionCount[];
}

export interface OverviewKeyStatus {
  configured: boolean;
  source: string;
  file: string;
}

export interface OverviewService {
  version: string;
  release_check: boolean;
  latest: LatestRelease;
  db: string;
  redis: string;
  public_url: string;
  key: OverviewKeyStatus;
  old_keys: number;
  github: boolean;
}

export interface RecentAction {
  id: number;
  created_at: number;
  actor: { id: number; name: string; email: string };
  action: string;
  object: { type: string; id: string; name: string };
  detail: unknown;
}

export interface RecentActionsResponse {
  items: RecentAction[];
  total: number;
}

export function fetchOverviewStats(): Promise<OverviewStats> {
  return adminGet<OverviewStats>("/overview/stats");
}

export function fetchOverviewVersions(): Promise<OverviewVersions> {
  return adminGet<OverviewVersions>("/overview/versions");
}

export function fetchOverviewService(): Promise<OverviewService> {
  return adminGet<OverviewService>("/overview/service");
}

/** 最近 5 条管理操作：审计日志的第一页，参数固定。 */
export function fetchRecentActions(): Promise<RecentActionsResponse> {
  return adminGet<RecentActionsResponse>("/audit", {
    page: 1,
    page_size: 5,
  });
}

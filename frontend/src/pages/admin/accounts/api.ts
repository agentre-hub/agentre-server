import { adminGet, adminSend } from "@/lib/adminApi";

/** 账号清单（task 17）的响应契约：页面自己的类型留在这里，不放进共享取数层。 */
export interface AccountLastOnline {
  online: boolean;
  /** 在线时为 null：在线期间 last_seen_at 不刷新。 */
  at: number | null;
}

export type AccountStatus = "active" | "banned";

export interface AccountItem {
  id: number;
  name: string;
  email: string;
  avatar_url: string;
  status: AccountStatus;
  is_admin: boolean;
  self: boolean;
  device_count: number;
  storage_bytes: number;
  last_online: AccountLastOnline;
  created_at: number;
}

export interface AccountsResponse {
  items: AccountItem[];
  total: number;
}

/** 详情头部的身份事实：与清单同一组字段，没有清单的计数与存储。 */
export interface AccountProfile {
  id: number;
  name: string;
  email: string;
  avatar_url: string;
  status: AccountStatus;
  is_admin: boolean;
  self: boolean;
  created_at: number;
}

export interface AccountDevice {
  id: number;
  /** 生效的显示名（备注名 → 自报名 → 指纹缩写），与设备页同一回落。 */
  name: string;
  kind: string;
  version: string;
  online: boolean;
  last_seen_at: number;
}

/** 网页登录只带 sid 的摘要，浏览器原文与来源 IP 供管理员识别。 */
export interface AccountSession {
  handle: string;
  user_agent: string;
  ip: string;
  created_at: number;
  last_active_at: number;
  current: boolean;
}

export interface AccountToken {
  id: number;
  name: string;
  created_at: number;
  /** 0 = 从未使用。 */
  last_used_at: number;
  /** 0 = 不过期。 */
  expires_at: number;
}

/** 账号占用的数据量：只有数字，没有正文、标题与供应商名称。 */
export interface AccountData {
  sync_bytes: number;
  saved_sessions: number;
  saved_session_bytes: number;
  providers: number;
}

export interface AccountDetailResponse {
  account: AccountProfile;
  admin_count: number;
  github_login: string;
  passkey_count: number;
  devices: AccountDevice[];
  sessions: AccountSession[];
  tokens: AccountToken[];
  data: AccountData;
}

export interface AccountsQuery {
  q: string;
  status: "active" | "banned" | null;
  role: "admin" | null;
  page: number;
  pageSize: number;
}

/** 一页账号；空筛选交给 adminGet 丢掉，不拼成 `q=`。 */
export function fetchAccounts(query: AccountsQuery): Promise<AccountsResponse> {
  return adminGet<AccountsResponse>("/accounts", {
    q: query.q || undefined,
    status: query.status ?? undefined,
    role: query.role ?? undefined,
    page: query.page,
    page_size: query.pageSize,
  });
}

/** 一个账号的只读详情（task 34）。 */
export function fetchAccountDetail(id: number): Promise<AccountDetailResponse> {
  return adminGet<AccountDetailResponse>(`/accounts/${id}`);
}

/** 封禁 / 解封之后的账号状态。 */
export interface AccountStatusResponse {
  status: AccountStatus;
}

/** 实际结束的网页登录条数（对自己的账号只算别的登录）。 */
export interface SignOutAllResponse {
  ended_sessions: number;
}

/** 封禁（task 35）：原因只进审计，省略就不带请求体。 */
export function banAccount(
  id: number,
  reason: string,
): Promise<AccountStatusResponse> {
  const trimmed = reason.trim();
  return adminSend<AccountStatusResponse>(
    "POST",
    `/accounts/${id}/ban`,
    trimmed ? { reason: trimmed } : undefined,
  );
}

/** 解封（task 35）：只恢复登录能力，设备仍需在设备上重新登录。 */
export function unbanAccount(id: number): Promise<AccountStatusResponse> {
  return adminSend<AccountStatusResponse>("POST", `/accounts/${id}/unban`);
}

/** 退出所有登录（task 35）：自己的账号由服务端保留当前这条会话。 */
export function signOutAllAccount(id: number): Promise<SignOutAllResponse> {
  return adminSend<SignOutAllResponse>("POST", `/accounts/${id}/sign-out-all`);
}

/** 授予/撤销管理员之后的角色（task 36）。 */
export interface AccountRoleResponse {
  is_admin: boolean;
}

/** 设为管理员（task 36）：已封禁的账号会被服务端拒绝。 */
export function grantAdminAccount(id: number): Promise<AccountRoleResponse> {
  return adminSend<AccountRoleResponse>("POST", `/accounts/${id}/grant-admin`);
}

/** 取消管理员（task 36）：最后一位管理员会被服务端拒绝。 */
export function revokeAdminAccount(id: number): Promise<AccountRoleResponse> {
  return adminSend<AccountRoleResponse>("POST", `/accounts/${id}/revoke-admin`);
}

/** 撤销一台设备（task 37）：效果与账号所有者在自己的控制台里撤销相同。 */
export function revokeAccountDevice(id: number): Promise<{ revoked: boolean }> {
  return adminSend<{ revoked: boolean }>("POST", `/devices/${id}/revoke`);
}

/** 结束一条网页登录（task 37）：管理员自己正在用的那条服务端会拒绝。 */
export function endAccountSession(
  accountId: number,
  handle: string,
): Promise<{ ended: boolean }> {
  return adminSend<{ ended: boolean }>(
    "POST",
    `/accounts/${accountId}/sessions/${encodeURIComponent(handle)}/end`,
  );
}

/** 撤销一个个人令牌（task 37）：已发给脚本的那份立即失去访问权限。 */
export function revokeAccountToken(id: number): Promise<{ revoked: boolean }> {
  return adminSend<{ revoked: boolean }>("POST", `/tokens/${id}/revoke`);
}

/** 删除成功后的答复：永久删除，没有回滚。 */
export interface DeleteAccountResponse {
  deleted: boolean;
}

/**
 * 永久删除一个账号（task 36）：确认邮箱放在正文里，服务端再比一次
 * （不区分大小写、裁掉两侧空白）。
 */
export function deleteAccount(
  id: number,
  confirmEmail: string,
): Promise<DeleteAccountResponse> {
  return adminSend<DeleteAccountResponse>("DELETE", `/accounts/${id}`, {
    confirm_email: confirmEmail,
  });
}

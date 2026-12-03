import { adminGet, adminSend } from "@/lib/adminApi";

/** 链接所属账号的三格身份事实（与后台其他清单同一形状）。 */
export interface ConnectionAccount {
  id: number;
  name: string;
  email: string;
}

/** 一条端口转发链接：只有前缀、账号、设备与创建时间，没有端口和到期。 */
export interface PortForwardItem {
  id: number;
  prefix: string;
  account: ConnectionAccount;
  device: { id: number; name: string };
  created_at: number;
}

export interface PortForwardsResponse {
  /** 转发域未设置时为假，`base_domain` 是空串：整页显示「端口转发未开启」。 */
  enabled: boolean;
  base_domain: string;
  items: PortForwardItem[];
  total: number;
}

/** 一枚个人令牌：密钥摘要与范围不在契约里。 */
export interface PersonalTokenItem {
  id: number;
  name: string;
  account: ConnectionAccount;
  created_at: number;
  /** 0 表示从未使用。 */
  last_used_at: number;
  /** 0 表示不过期。 */
  expires_at: number;
}

export interface TokensResponse {
  items: PersonalTokenItem[];
  total: number;
}

/** 端口转发页签的一页链接（服务端分页）。 */
export function fetchPortForwards(
  page: number,
  pageSize: number,
): Promise<PortForwardsResponse> {
  return adminGet<PortForwardsResponse>("/port-forwards", {
    page,
    page_size: pageSize,
  });
}

/** 关闭一条链接：已打开的转发页随之失效。 */
export function closePortForward(id: number): Promise<{ closed: boolean }> {
  return adminSend<{ closed: boolean }>("DELETE", `/port-forwards/${id}`);
}

/** 个人令牌页签的一页令牌（服务端分页）。 */
export function fetchTokens(
  page: number,
  pageSize: number,
): Promise<TokensResponse> {
  return adminGet<TokensResponse>("/tokens", {
    page,
    page_size: pageSize,
  });
}

/** 吊销一枚令牌：正在用它的客户端立刻失去访问权限。 */
export function revokeToken(id: number): Promise<{ revoked: boolean }> {
  return adminSend<{ revoked: boolean }>("POST", `/tokens/${id}/revoke`);
}

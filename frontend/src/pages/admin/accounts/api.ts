import { adminGet } from "@/lib/adminApi";

/** 账号清单（task 17）的响应契约：页面自己的类型留在这里，不放进共享取数层。 */
export interface AccountLastOnline {
  online: boolean;
  /** 在线时为 null：在线期间 last_seen_at 不刷新。 */
  at: number | null;
}

export interface AccountItem {
  id: number;
  name: string;
  email: string;
  avatar_url: string;
  status: "active" | "banned";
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

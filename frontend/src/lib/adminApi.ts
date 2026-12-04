import { api } from "@/lib/api";

type QueryValue =
  string | number | boolean | null | undefined | readonly (string | number)[];

/**
 * `/v1/admin/*` 的通用取数：只在 `lib/api.ts` 上拼地址与查询串。
 *
 * 页面自己的响应类型与路径留在各自的页面目录里；这里不认识任何具体接口，免得
 * 每一页的字段一改就要动这个共享文件。
 */
export function adminGet<T>(
  path: string,
  params?: Record<string, QueryValue>,
): Promise<T> {
  const query = new URLSearchParams();
  for (const [key, value] of Object.entries(params ?? {})) {
    if (value === null || value === undefined || value === "") continue;
    if (Array.isArray(value)) {
      for (const item of value) query.append(key, String(item));
      continue;
    }
    query.append(key, String(value));
  }
  const suffix = query.toString();
  return api<T>(`/v1/admin${path}${suffix ? `?${suffix}` : ""}`);
}

/** 写操作（POST / PUT / DELETE）：`body` 省略时不带请求体。 */
export function adminSend<T>(
  method: "POST" | "PUT" | "PATCH" | "DELETE",
  path: string,
  body?: unknown,
): Promise<T> {
  return api<T>(`/v1/admin${path}`, {
    method,
    body: body === undefined ? undefined : JSON.stringify(body),
  });
}

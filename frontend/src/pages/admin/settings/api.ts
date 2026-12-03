import { ApiError, ApiUnavailableError } from "@/lib/api";

import type { Section, SettingsValues } from "./schema";

/** 一个字段没通过服务端校验：字段名与原因码原样来自 400 的 data.errors。 */
export interface SettingsFieldError {
  field: string;
  code: string;
}

/** 400 的 data.errors 读得到、普通的 api() 读不到（它只抛 code/msg），所以保存单独走一条。 */
export class SettingsValidationError extends Error {
  constructor(readonly errors: SettingsFieldError[]) {
    super("settings validation failed");
    this.name = "SettingsValidationError";
  }
}

/**
 * 保存一个分节。成功返回该分节保存后的值；校验失败抛 `SettingsValidationError`，
 * 其余失败与 `api()` 一样抛 `ApiError` / `ApiUnavailableError`（或 fetch 自己的错误）。
 */
export async function saveSettingsSection(
  section: Section,
  values: SettingsValues[Section],
): Promise<SettingsValues[Section]> {
  const path = "/v1/admin/settings";
  const headers = new Headers({
    Accept: "application/json",
    "Content-Type": "application/json",
  });
  const csrf = sessionStorage.getItem("csrf");
  if (csrf) headers.set("X-CSRF-Token", csrf);

  const response = await fetch(path, {
    method: "PUT",
    headers,
    credentials: "include",
    body: JSON.stringify({ section, values }),
  });

  let envelope: { code: number; msg: string; data: unknown };
  try {
    envelope = (await response.json()) as typeof envelope;
  } catch (cause) {
    throw new ApiUnavailableError(
      path,
      response.status,
      cause instanceof Error ? cause.message : String(cause),
    );
  }

  if (response.ok && envelope.code === 0) {
    return (envelope.data as { values: SettingsValues[Section] }).values;
  }

  if (response.status === 400) {
    const errors = (envelope.data as { errors?: SettingsFieldError[] } | null)
      ?.errors;
    if (errors && errors.length > 0) {
      throw new SettingsValidationError(errors);
    }
  }

  throw new ApiError(envelope.code, envelope.msg, response.status);
}

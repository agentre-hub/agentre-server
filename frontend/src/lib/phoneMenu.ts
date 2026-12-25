/**
 * 手机底部菜单中间放哪几页的本机偏好（规格 2026-12-23「手机底部菜单」）。
 *
 * 与侧栏收起（navCollapsed.ts）同一条做法：存在这台手机的浏览器里，读写都吞掉
 * localStorage 的异常。写不进去时改动留在内存里，这一次打开仍然生效。
 */
import { useMemo, useSyncExternalStore } from "react";

import {
  DESTINATIONS,
  type DestinationKey,
} from "@/components/console/navDestinations";

export const PHONE_MENU_KEY = "agentre.console.phoneMenu";
/** 首页与更多之外最多放几个。 */
export const PHONE_MENU_MAX = 3;
export const PHONE_MENU_DEFAULT: readonly DestinationKey[] = [
  "chat",
  "issues",
  "devices",
];

const KNOWN: ReadonlySet<unknown> = new Set(DESTINATIONS.map((d) => d.key));
const listeners = new Set<() => void>();
/** 没能写进 localStorage 的那一份；写成功就不需要它。 */
let unsaved: string | null = null;

function readRaw(): string | null {
  if (unsaved !== null) return unsaved;
  try {
    return localStorage.getItem(PHONE_MENU_KEY);
  } catch {
    return null;
  }
}

/** 无效与重复的项跳过；整个读不出（不是列表）时用默认。空列表是有效的选择。 */
function parse(raw: string | null): readonly DestinationKey[] {
  if (raw === null) return PHONE_MENU_DEFAULT;
  let value: unknown;
  try {
    value = JSON.parse(raw);
  } catch {
    return PHONE_MENU_DEFAULT;
  }
  if (!Array.isArray(value)) return PHONE_MENU_DEFAULT;
  const keys = value.filter((k): k is DestinationKey => KNOWN.has(k));
  return [...new Set(keys)].slice(0, PHONE_MENU_MAX);
}

export function writePhoneMenu(keys: readonly DestinationKey[]): void {
  const raw = JSON.stringify(keys);
  try {
    localStorage.setItem(PHONE_MENU_KEY, raw);
    unsaved = null;
  } catch {
    unsaved = raw;
  }
  for (const notify of [...listeners]) notify();
}

function subscribe(notify: () => void): () => void {
  listeners.add(notify);
  // 另一个标签页改的由 storage 事件送来（key 为 null 是整个清空）。
  const onStorage = (e: StorageEvent) => {
    if (e.key === null || e.key === PHONE_MENU_KEY) notify();
  };
  window.addEventListener("storage", onStorage);
  return () => {
    listeners.delete(notify);
    window.removeEventListener("storage", onStorage);
  };
}

/** 此刻的选择；任何一处改了，挂着的每一处都跟着变。 */
export function usePhoneMenu(): readonly DestinationKey[] {
  const raw = useSyncExternalStore(subscribe, readRaw);
  return useMemo(() => parse(raw), [raw]);
}

import { formatIntlRelativeTime } from "@agentre-hub/agentre-ui";

const BYTE_UNITS = ["B", "KB", "MB", "GB", "TB", "PB"];

/** 存储大小按 1024 进制；0 与负数都落到诚实的 `0 B`。 */
export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const exponent = Math.min(
    BYTE_UNITS.length - 1,
    Math.floor(Math.log(bytes) / Math.log(1024)),
  );
  const value = bytes / 1024 ** exponent;
  const digits = exponent === 0 || value >= 100 ? 0 : 1;
  return `${value.toFixed(digits)} ${BYTE_UNITS[exponent]}`;
}

/** 相对时间沿用共享包那一份（与设备、会话同一套阶梯）。 */
export function formatRelativeTime(
  ms: number,
  locale: string,
  now: number = Date.now(),
): string {
  return formatIntlRelativeTime(ms, locale, now);
}

/** 绝对日期：跨年也要看得出是哪一年。 */
export function formatDate(ms: number, locale: string): string {
  return new Intl.DateTimeFormat(locale, {
    year: "numeric",
    month: "short",
    day: "numeric",
  }).format(ms);
}

/** 绝对时刻：日期 + 时分，用于注册时间、创建时间这类需要精确到分钟的格子。 */
export function formatDateTime(ms: number, locale: string): string {
  return new Intl.DateTimeFormat(locale, {
    year: "numeric",
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  }).format(ms);
}

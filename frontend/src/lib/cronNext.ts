/**
 * 5 段（分 时 日 月 周）cron 在某个时区里的下一次触发时刻。
 *
 * 真正排班的是执行设备上的 robfig/cron，这里只为显示「下次」，规则照它抄：
 * - 日与周都写了限制时，满足其一就触发；有一边是 `*`（`*` 带大于 1 的步长时不算）才要求都满足；
 * - `N/步长` 是从 N 到最大值；周只认 0–6，区间不能倒着写；
 * - 夏令时跳过去的钟点不触发，重复的那一小时触发两次。
 *
 * 认不出的表达式、时区，以及五年内都不会到点的，一律给 0（不显示），不猜。
 */

interface CronField {
  values: ReadonlySet<number>;
  star: boolean;
}

const MONTHS = "jan feb mar apr may jun jul aug sep oct nov dec".split(" ");
const WEEKDAYS = "sun mon tue wed thu fri sat".split(" ");

const MINUTE = 60_000;
const DAY = 86_400_000;
const SEARCH_YEARS = 5;

function parseField(
  field: string,
  min: number,
  max: number,
  names: readonly string[] = [],
): CronField | null {
  const values = new Set<number>();
  let star = false;
  const valueOf = (token: string): number => {
    const named = names.indexOf(token.toLowerCase());
    if (named >= 0) return named + min;
    return /^\d+$/.test(token) ? Number(token) : NaN;
  };
  for (const part of field.split(",")) {
    const match = /^([^/-]+)(?:-([^/-]+))?(?:\/(\d+))?$/.exec(part);
    if (!match) return null;
    const [, from, to, stepText] = match;
    const step = stepText === undefined ? 1 : Number(stepText);
    const wildcard = from === "*" || from === "?";
    if (wildcard && to !== undefined) return null;
    const start = wildcard ? min : valueOf(from);
    const end =
      wildcard || (to === undefined && stepText !== undefined)
        ? max
        : valueOf(to ?? from);
    if (!(start >= min && end <= max && start <= end && step > 0)) return null;
    if (wildcard && step === 1) star = true;
    for (let v = start; v <= end; v += step) values.add(v);
  }
  return { values, star };
}

const formatters = new Map<string, Intl.DateTimeFormat>();

/** 某一刻在该时区墙上的钟，按 UTC 编码成毫秒（只为比较与加减）；时区认不出时抛 RangeError。 */
function wallClock(at: number, timezone: string): number {
  let format = formatters.get(timezone);
  if (!format) {
    format = new Intl.DateTimeFormat("en-US", {
      timeZone: timezone,
      hourCycle: "h23",
      year: "numeric",
      month: "numeric",
      day: "numeric",
      hour: "numeric",
      minute: "numeric",
    });
    formatters.set(timezone, format);
  }
  const part: Record<string, number> = {};
  for (const { type, value } of format.formatToParts(at)) {
    part[type] = Number(value);
  }
  return Date.UTC(part.year, part.month - 1, part.day, part.hour, part.minute);
}

/** 按执行端的规则解析 5 段表达式；不成立时为 null。 */
export function parseCron(expr: string) {
  const fields = expr.trim().split(/\s+/);
  if (fields.length !== 5) return null;
  const minutes = parseField(fields[0], 0, 59);
  const hours = parseField(fields[1], 0, 23);
  const dom = parseField(fields[2], 1, 31);
  const months = parseField(fields[3], 1, 12, MONTHS);
  const dow = parseField(fields[4], 0, 6, WEEKDAYS);
  if (!minutes || !hours || !dom || !months || !dow) return null;
  return { minutes, hours, dom, months, dow };
}

/** 严格晚于 `now` 的下一次；没有或算不出时为 0。 */
export function nextCronRun(
  expr: string,
  timezone: string,
  now: number,
): number {
  const cron = parseCron(expr);
  if (!cron) return 0;
  const { minutes, hours, dom, months, dow } = cron;

  const thisMinute = Math.floor(now / MINUTE) * MINUTE;
  let today: number;
  try {
    today = Math.floor(wallClock(thisMinute, timezone) / DAY) * DAY;
  } catch {
    return 0;
  }
  const offsetAt = (at: number) => wallClock(at, timezone) - at;
  const dayMatches = (day: Date): boolean => {
    if (!months.values.has(day.getUTCMonth() + 1)) return false;
    const byDate = dom.values.has(day.getUTCDate());
    const byWeekday = dow.values.has(day.getUTCDay());
    return dom.star || dow.star ? byDate && byWeekday : byDate || byWeekday;
  };

  const lastYear = new Date(today).getUTCFullYear() + SEARCH_YEARS;
  for (
    let day = today;
    new Date(day).getUTCFullYear() <= lastYear;
    day += DAY
  ) {
    if (!dayMatches(new Date(day))) continue;
    // 当天前后若换过夏令时，同一个墙上钟点可能对应零个或两个时刻：两种时差都试，再核对。
    const offsets = new Set([offsetAt(day - DAY), offsetAt(day + 2 * DAY)]);
    let next = Infinity;
    for (const hour of hours.values) {
      for (const minute of minutes.values) {
        const wall = day + (hour * 60 + minute) * MINUTE;
        for (const offset of offsets) {
          const at = wall - offset;
          if (at <= now || at >= next) continue;
          if (offsets.size > 1 && wallClock(at, timezone) !== wall) continue;
          next = at;
        }
      }
    }
    if (next !== Infinity) return next;
  }
  return 0;
}

import {
  DeviceLabel,
  Skeleton,
  StatusMark,
  cn,
  formatMoney,
  formatUsage,
  type UsageDay,
  type UsageOverview,
} from "@agentre-hub/agentre-ui";
import { Clock } from "lucide-react";
import { useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";

import { useLiveRoster, type LiveRoster } from "@/hooks/use-live-roster";
import {
  AccountChannelSyncVersion,
  AccountChannelUsageUpdated,
} from "@/lib/accountChannel";
import { machineLabelLookup, type DeviceItem } from "@/lib/devices";
import {
  automationsToday,
  homeAutomationsRoster,
  monthBillRoster,
  usageWeekRoster,
} from "@/lib/homeSources";
import type { MirroredSession } from "@/pages/chat/chatRows";
import { attentionReasonOf } from "@/lib/attentionAdapter";

import { HomeFailure, HomeLink, HomeSection } from "./HomeSection";

const MAX_ROWS = 5;
const SKELETON_WIDTHS = ["w-1/2", "w-2/5"];

function CardRow({
  mark,
  name,
  note,
  muted,
}: {
  mark: ReactNode;
  name: ReactNode;
  note: string;
  muted?: boolean;
}) {
  return (
    <li className="flex h-9 min-w-0 items-center gap-2.5 px-2 text-sm">
      {mark}
      <span
        className={cn(
          "min-w-0 flex-1 truncate",
          muted && "text-muted-foreground",
        )}
      >
        {name}
      </span>
      <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
        {note}
      </span>
    </li>
  );
}

function RowsSkeleton() {
  return (
    <div aria-hidden="true">
      {SKELETON_WIDTHS.map((width) => (
        <div key={width} className="flex h-9 items-center px-2">
          <Skeleton className={cn("h-3.5", width)} />
        </div>
      ))}
    </div>
  );
}

/** 这台设备上有几条对话在跑，与「进行中」同一条判据。 */
function runningByDevice(
  sessions: readonly MirroredSession[] | null,
): Map<string, number> {
  const counts = new Map<string, number>();
  for (const s of sessions ?? []) {
    const reason = attentionReasonOf({
      lifecycleState: s.lifecycle_state ?? "",
      waitingForInput: s.waiting_for_input,
      bgRunning: s.bg_running,
      updatedAt: s.last_message_at,
      lastReadAt: s.last_read_at,
    });
    if (reason !== "running" && reason !== "bg_running") continue;
    const fp = s.device_fingerprint;
    counts.set(fp, (counts.get(fp) ?? 0) + 1);
  }
  return counts;
}

export function DevicesBlock({
  source,
  machines,
  sessions,
}: {
  source: LiveRoster<DeviceItem[]>;
  machines: DeviceItem[];
  sessions: readonly MirroredSession[] | null;
}) {
  const { t } = useTranslation();
  const running = useMemo(() => runningByDevice(sessions), [sessions]);
  const labels = useMemo(() => machineLabelLookup(machines), [machines]);
  const online = machines.filter((d) => d.online);
  const rows = [...online, ...machines.filter((d) => !d.online)].slice(
    0,
    MAX_ROWS,
  );
  const note = (d: DeviceItem) => {
    if (!d.online) return t("home.device.offline");
    const count = running.get(d.fingerprint) ?? 0;
    return count > 0
      ? t("home.device.running", { count })
      : t("home.device.online");
  };
  return (
    <HomeSection
      card
      title={t("nav.devices")}
      count={machines.length > 0 ? `${online.length}/${machines.length}` : null}
      link={
        <HomeLink to="/devices" label={t("home.device.all")}>
          {t("home.all")}
        </HomeLink>
      }
    >
      {source.error !== null ? (
        <HomeFailure
          error={source.error}
          what={t("home.device.failedWhat")}
          onRetry={source.reload}
          className="px-2"
        />
      ) : source.value === null ? (
        <RowsSkeleton />
      ) : null}
      <ul>
        {rows.map((d) => (
          <CardRow
            key={d.fingerprint}
            mark={
              <span
                aria-hidden="true"
                className={cn(
                  "size-2 shrink-0 rounded-full",
                  d.online ? "bg-status-running" : "bg-status-idle",
                )}
              />
            }
            name={<DeviceLabel parts={labels.partsOf(d)} />}
            note={note(d)}
            muted={!d.online}
          />
        ))}
      </ul>
    </HomeSection>
  );
}

const SYNC = [AccountChannelSyncVersion];

/** 今天跑过的与今天还要跑的；没有时不画。 */
export function AutomationsBlock({ now }: { now: number }) {
  const { t, i18n } = useTranslation();
  // 运行记录没有账号信号，靠每分钟再读一次。
  const source = useLiveRoster(homeAutomationsRoster, SYNC, { poll: true });
  const rows = useMemo(
    () => automationsToday(source.value ?? [], now, MAX_ROWS),
    [source.value, now],
  );
  const clock = useMemo(
    () =>
      new Intl.DateTimeFormat(i18n.language, {
        hour: "2-digit",
        minute: "2-digit",
        hourCycle: "h23",
      }),
    [i18n.language],
  );
  if (rows.length === 0 && source.value !== null && source.error === null)
    return null;
  return (
    <HomeSection
      card
      title={t("home.automation.title")}
      link={
        <HomeLink to="/automations" label={t("home.automation.all")}>
          {t("home.all")}
        </HomeLink>
      }
    >
      {source.error !== null ? (
        <HomeFailure
          error={source.error}
          what={t("home.automation.failedWhat")}
          onRetry={source.reload}
          className="px-2"
        />
      ) : source.value === null ? (
        <RowsSkeleton />
      ) : null}
      <ul>
        {rows.map((row) => (
          <CardRow
            key={row.key}
            mark={
              row.mark === "next" ? (
                <Clock
                  role="img"
                  aria-label={t("home.automation.next")}
                  className="size-3.5 shrink-0 text-muted-foreground"
                />
              ) : (
                <StatusMark state={row.mark} className="shrink-0" />
              )
            }
            name={row.name}
            note={clock.format(row.at)}
          />
        ))}
      </ul>
    </HomeSection>
  );
}

const USAGE = [AccountChannelUsageUpdated];
const BILL = [AccountChannelUsageUpdated, AccountChannelSyncVersion];
const DAY_MS = 86_400_000;

const totalOf = (day: UsageDay | undefined): number =>
  day
    ? [day.main, day.subagent].reduce(
        (sum, x) => sum + x.input + x.output + x.cacheRead + x.cacheWrite,
        0,
      )
    : 0;

/** 到今天为止的七天，没用过的那天是 0。日子由服务端按它的时区分好，这里只按 UTC 数。 */
function lastSevenDays({ today, days }: UsageOverview) {
  const byDay = new Map(days.map((d) => [d.day, d]));
  const end = Date.parse(`${today}T00:00:00Z`);
  return Array.from({ length: 7 }, (_, i) => {
    const at = end - (6 - i) * DAY_MS;
    const day = new Date(at).toISOString().slice(0, 10);
    return { day, at, total: totalOf(byDay.get(day)) };
  });
}

/** 今天的 Token、近七天与本月费用；没开活跃统计时给去开启的入口。 */
export function UsageBlock() {
  const { t } = useTranslation();
  const week = useLiveRoster(usageWeekRoster, USAGE, { poll: true });
  const bill = useLiveRoster(monthBillRoster, BILL, { poll: true });
  const overview =
    week.value && !("notEnabled" in week.value) ? week.value : null;
  const cost = bill.value && !("notEnabled" in bill.value) ? bill.value : null;

  const failed = [week, bill].filter((s) => s.error !== null);
  return (
    <HomeSection
      card
      title={t("home.usage.title")}
      link={<HomeLink to="/overview">{t("nav.stats")}</HomeLink>}
    >
      {week.value && !overview ? (
        <UsageOff />
      ) : (
        <div className="flex flex-col gap-3 p-2">
          {failed.length > 0 ? (
            <HomeFailure
              error={failed[0].error}
              what={t("home.usage.failedWhat")}
              onRetry={() => failed.forEach((s) => s.reload())}
              className="py-0"
            />
          ) : null}
          {overview ? (
            <UsageWeek
              overview={overview}
              month={cost ? formatMoney(cost.total) : null}
            />
          ) : week.error === null ? (
            <Skeleton aria-hidden="true" className="h-24 rounded-lg" />
          ) : null}
        </div>
      )}
    </HomeSection>
  );
}

function UsageOff() {
  const { t } = useTranslation();
  return (
    <div className="flex min-h-9 items-center gap-2.5 pl-2 text-sm md:pr-2">
      <span className="min-w-0 flex-1 truncate text-muted-foreground">
        {t("home.usage.notEnabled")}
      </span>
      <HomeLink
        to="/settings?section=privacy"
        className="font-medium text-primary-text hover:text-primary-text hover:underline"
      >
        {t("home.usage.enable")}
      </HomeLink>
    </div>
  );
}

/** 单系列小柱图：今天那根用主色；悬停看那一天。各天的数读屏整句报。 */
function UsageWeek({
  overview,
  month,
}: {
  overview: UsageOverview;
  month: string | null;
}) {
  const { t, i18n } = useTranslation();
  const days = useMemo(() => lastSevenDays(overview), [overview]);
  const last = days.length - 1;
  const [hovered, setHovered] = useState<number | null>(null);
  const at = hovered ?? last;
  const max = Math.max(1, ...days.map((d) => d.total));
  const weekday = useMemo(
    () =>
      new Intl.DateTimeFormat(i18n.language, {
        weekday: "short",
        timeZone: "UTC",
      }),
    [i18n.language],
  );
  const nameOf = (i: number) =>
    i === last ? t("home.usage.today") : weekday.format(days[i].at);
  return (
    <>
      <div className="flex min-w-0 flex-wrap items-baseline justify-between gap-x-3">
        <span className="min-w-0">
          <span className="text-lg font-semibold tabular-nums">
            {formatUsage(days[at].total)}
          </span>
          <span className="ml-1.5 text-xs text-muted-foreground">
            {t("home.usage.dayTokens", { day: nameOf(at) })}
          </span>
        </span>
        {month !== null ? (
          <span className="text-xs text-muted-foreground">
            {t("home.usage.month")}{" "}
            <span className="font-medium text-foreground tabular-nums">
              {month}
            </span>
          </span>
        ) : null}
      </div>
      <div
        role="img"
        aria-label={`${t("home.usage.week")}: ${days
          .map((d, i) => `${nameOf(i)} ${formatUsage(d.total)}`)
          .join(", ")}`}
        className="flex h-14 items-end gap-1"
        onMouseLeave={() => setHovered(null)}
      >
        {days.map((d, i) => (
          <span
            key={d.day}
            data-testid="usage-week-bar"
            className="flex h-full min-w-0 flex-1 items-end"
            onMouseEnter={() => setHovered(i)}
          >
            <span
              className={cn(
                "min-h-0.5 w-full rounded-t-sm",
                i === at ? "bg-primary" : "bg-heat-2",
              )}
              style={{ height: `${Math.round((d.total / max) * 100)}%` }}
            />
          </span>
        ))}
      </div>
      <div
        aria-hidden="true"
        className="-mt-1.5 flex justify-between text-2xs text-muted-foreground"
      >
        <span>{nameOf(0)}</span>
        <span>{nameOf(last)}</span>
      </div>
    </>
  );
}

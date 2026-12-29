import {
  Heatmap,
  HeatmapLegend,
  Skeleton,
  cn,
  formatMoney,
  formatUsage,
  useHeatmapWeeks,
  type UsageDay,
  type UsageOverview,
} from "@agentre-hub/agentre-ui";
import { useMemo, useState, type ReactNode } from "react";
import { Trans, useTranslation } from "react-i18next";
import { Link } from "react-router-dom";

import { STATS_PATH } from "@/components/console/navDestinations";
import { useAccountChannel } from "@/hooks/use-account-channel";
import { useLiveRoster, type LiveRoster } from "@/hooks/use-live-roster";
import {
  AccountChannelMirrorChanged,
  AccountChannelSyncVersion,
  AccountChannelUsageUpdated,
} from "@/lib/accountChannel";
import {
  activityWeekRoster,
  monthBillRoster,
  usageWeekRoster,
} from "@/lib/homeSources";
import type { StatsOverview } from "@/lib/stats";

import { FROM_HOME, HomeFailure, HomeLink, HomeSection } from "./HomeSection";

/** 开关住在设置的隐私页签里。 */
const ENABLE_PATH = "/settings?section=privacy";
const MIRROR = [AccountChannelMirrorChanged];
const USAGE = [AccountChannelUsageUpdated];
const BILL = [AccountChannelUsageUpdated, AccountChannelSyncVersion];
const DAY_MS = 86_400_000;
const SEPARATOR = " · ";

/**
 * 首页最后一块「活跃统计」（规格 2026-12-29）：桌面占一整行，左边热力图、右边近七天用量；
 * 手机只有热力图与一行数字。热力图与用量各取各的，一半取不到不影响另一半。
 */
export function ActivityBlock({ phone }: { phone: boolean }) {
  const { t } = useTranslation();
  const activity = useLiveRoster(activityWeekRoster, USAGE, { poll: true });
  // 开启时数的是各机器上报的，会话镜像变了它不动；有轮次在跑时这个信号每三秒一次，跟着取
  // 就是一直白取。没开启时数的是存过的对话，才跟着变。
  useAccountChannel(MIRROR, () => {
    if (activity.value?.scope !== "full") activity.reload();
  });
  const week = useLiveRoster(usageWeekRoster, USAGE, { poll: true });
  const bill = useLiveRoster(monthBillRoster, BILL, { poll: true });
  const stats = activity.value;
  const usage: Usage = {
    off: week.value !== null && "notEnabled" in week.value,
    overview: week.value && !("notEnabled" in week.value) ? week.value : null,
    month:
      bill.value && !("notEnabled" in bill.value) ? (
        formatMoney(bill.value.total)
      ) : bill.value === null && bill.error === null ? (
        <Skeleton className="inline-block h-3 w-12 align-middle" />
      ) : null,
    pending: week.value === null && week.error === null,
  };
  const activityFailure = (
    <Failure sources={[activity]} what={t("home.activity.failedWhat")} />
  );
  // 没开启时本来就没有账单，它取不到不必说。
  const usageFailure = (
    <Failure
      sources={usage.off ? [week] : [week, bill]}
      what={t("home.usage.failedWhat")}
    />
  );

  const Body = phone ? PhoneBody : DesktopBody;
  return (
    <HomeSection
      card
      title={t("nav.stats")}
      link={
        <HomeLink to={STATS_PATH} label={t("home.activity.detailsLabel")}>
          {t("home.activity.details")}
        </HomeLink>
      }
    >
      {usage.off && stats?.summary.conversations_total === 0 ? (
        <OffRow />
      ) : (
        <Body
          stats={stats}
          activityFailed={activity.error !== null}
          activityFailure={activityFailure}
          usage={usage}
          usageFailure={usageFailure}
        />
      )}
    </HomeSection>
  );
}

interface Usage {
  /** 没有开启活跃统计：没有 Token 与费用可看。 */
  off: boolean;
  overview: UsageOverview | null;
  /** 本月费用；还没取到是骨架，取不到或没有时是 null。 */
  month: ReactNode;
  pending: boolean;
}

interface BodyProps {
  stats: StatsOverview | null;
  activityFailed: boolean;
  activityFailure: ReactNode;
  usage: Usage;
  usageFailure: ReactNode;
}

/** 几处取数一起说：没取到的那几处一起重试；都取到了什么都不画。 */
function Failure({
  sources,
  what,
}: {
  sources: LiveRoster<unknown>[];
  what: string;
}) {
  const failed = sources.filter((s) => s.error !== null);
  if (failed.length === 0) return null;
  return (
    <HomeFailure
      error={failed[0].error}
      what={what}
      onRetry={() => failed.forEach((s) => s.reload())}
      className="py-0"
    />
  );
}

function DesktopBody({
  stats,
  activityFailed,
  activityFailure,
  usage,
  usageFailure,
}: BodyProps) {
  const { t } = useTranslation();
  return (
    <div className="flex min-w-0 flex-col gap-5 p-2 lg:flex-row lg:gap-8">
      <div className="flex min-w-0 flex-1 flex-col gap-2.5">
        {activityFailure}
        {stats || !activityFailed ? (
          <ActivityHeatmap stats={stats}>
            <div className="flex min-w-0 flex-wrap items-center justify-between gap-x-4 gap-y-1">
              {stats ? (
                <span className="text-xs text-muted-foreground tabular-nums">
                  <Figure
                    i18nKey="home.activity.week"
                    count={stats.summary.conversations}
                  />
                  {SEPARATOR}
                  <Figure
                    i18nKey="home.activity.streak"
                    count={stats.summary.streak_days}
                  />
                </span>
              ) : (
                <Skeleton aria-hidden="true" className="h-4 w-48" />
              )}
              <HeatmapLegend />
            </div>
          </ActivityHeatmap>
        ) : null}
      </div>
      <div className="flex min-w-0 shrink-0 flex-col gap-3 lg:w-[220px]">
        {usageFailure}
        {usage.off ? (
          <div className="flex flex-col items-start gap-1.5 text-xs text-muted-foreground">
            <span>{t("home.activity.savedOnly")}</span>
            <EnableLink>{t("home.usage.enable")}</EnableLink>
          </div>
        ) : usage.overview ? (
          <UsageWeek overview={usage.overview} month={usage.month} />
        ) : usage.pending ? (
          // 与 UsageWeek 同高：左右改为上下时，取到后卡片不长高。
          <Skeleton aria-hidden="true" className="h-[118px] rounded-lg" />
        ) : null}
      </div>
    </div>
  );
}

function PhoneBody({
  stats,
  activityFailed,
  activityFailure,
  usage,
  usageFailure,
}: BodyProps) {
  const { t } = useTranslation();
  return (
    <div className="flex min-w-0 flex-col gap-1 p-2 pb-0">
      {activityFailure}
      {stats || !activityFailed ? (
        // 手指点不准这么小的格子，看某一天在详情里。读屏与键盘走标题旁的「详情」。
        <Link
          to={STATS_PATH}
          state={FROM_HOME}
          tabIndex={-1}
          aria-hidden="true"
        >
          <div inert>
            <ActivityHeatmap stats={stats} />
          </div>
        </Link>
      ) : null}
      {usageFailure}
      <div className="flex min-h-9 min-w-0 flex-wrap items-center justify-between gap-x-3 text-xs text-muted-foreground tabular-nums">
        {stats ? (
          <Figure
            i18nKey="home.activity.streakShort"
            count={stats.summary.streak_days}
          />
        ) : !activityFailed ? (
          <Skeleton aria-hidden="true" className="h-4 w-16" />
        ) : null}
        {usage.off ? (
          <EnableLink>{t("home.activity.enableUsage")}</EnableLink>
        ) : usage.overview ? (
          <span>
            <Trans
              i18nKey="home.activity.todayTokens"
              values={{ tokens: formatUsage(todayTotal(usage.overview)) }}
              components={{ b: <Strong /> }}
            />
            {usage.month !== null ? (
              <>
                {SEPARATOR}
                {/* 最窄的屏上不画「本月」，读屏仍然读得到。 */}
                <span className="max-[359px]:sr-only">
                  {t("home.usage.month")}{" "}
                </span>
                <Strong>{usage.month}</Strong>
              </>
            ) : null}
          </span>
        ) : usage.pending ? (
          <Skeleton aria-hidden="true" className="h-4 w-32" />
        ) : null}
      </div>
    </div>
  );
}

function Strong({ children }: { children?: ReactNode }) {
  return <span className="font-medium text-foreground">{children}</span>;
}

/** 一句话里的那个数加重：语序与单复数归文案管。 */
function Figure({ i18nKey, count }: { i18nKey: string; count: number }) {
  return (
    <span>
      <Trans i18nKey={i18nKey} count={count} components={{ b: <Strong /> }} />
    </span>
  );
}

/** 画几周由量到的宽度定；`children` 与网格同宽，图例因此对齐最后一列。 */
function ActivityHeatmap({
  stats,
  children,
}: {
  stats: StatsOverview | null;
  children?: ReactNode;
}) {
  const { t } = useTranslation();
  // 首页上不用触屏那一档的大格子：手机上也只看走势。
  const { ref, weeks } = useHeatmapWeeks(false);
  return (
    <div ref={ref} className="min-w-0">
      <div className="flex w-fit max-w-full flex-col gap-2.5">
        <Heatmap
          touch={false}
          label={t("nav.stats")}
          to={stats?.heatmap.to ?? new Date().toISOString().slice(0, 10)}
          weeks={weeks}
          days={stats?.heatmap.days}
          formatCount={(count) =>
            count > 0
              ? t("overview.stats.heatmap.readout.count", { count })
              : t("overview.stats.heatmap.readout.empty")
          }
        />
        {children}
      </div>
    </div>
  );
}

function EnableLink({ children }: { children: ReactNode }) {
  return (
    <HomeLink
      to={ENABLE_PATH}
      className="font-medium text-primary-text hover:text-primary-text hover:underline max-md:px-0"
    >
      {children}
    </HomeLink>
  );
}

function OffRow() {
  const { t } = useTranslation();
  return (
    <div className="flex min-h-9 items-center gap-2.5 px-2 text-sm">
      <span className="min-w-0 flex-1 truncate text-muted-foreground">
        {t("home.usage.notEnabled")}
      </span>
      <EnableLink>{t("home.usage.enable")}</EnableLink>
    </div>
  );
}

const totalOf = (day: UsageDay | undefined): number =>
  day
    ? [day.main, day.subagent].reduce(
        (sum, x) => sum + x.input + x.output + x.cacheRead + x.cacheWrite,
        0,
      )
    : 0;

const todayTotal = ({ today, days }: UsageOverview): number =>
  totalOf(days.find((d) => d.day === today));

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

/** 单系列小柱图：今天那根用主色；悬停看那一天。各天的数读屏整句报。 */
function UsageWeek({
  overview,
  month,
}: {
  overview: UsageOverview;
  month: ReactNode;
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

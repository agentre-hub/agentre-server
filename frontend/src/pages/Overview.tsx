import { useCallback, useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  BarChart3,
  Bot,
  CalendarDays,
  ChevronRight,
  Flame,
  FolderTree,
  MessagesSquare,
  Monitor,
} from "lucide-react";

import {
  CardLoadError,
  EmptyState,
  Metric,
  MobileNavButton,
} from "@/components/console";
import {
  Button,
  Heatmap,
  HeatmapLegend,
  HEATMAP_DESKTOP_WEEKS,
  SegmentedControl,
  SegmentedControlItem,
  Skeleton,
  cn,
  orgRuntimeLabel,
  tokenToCssColor,
  useHeatmapWeeks,
  useUiTranslation,
} from "@agentre-hub/agentre-ui";
import AppShell, { IdentityUnstableStrip } from "@/components/AppShell";
import { HOME_ENTRY } from "@/components/console/navDestinations";
import { PhonePage, PhonePageHeader } from "@/components/PhonePageHeader";
import { useUsageViews } from "@/components/stats/usageViews";
import { useIsMobile } from "@/components/use-is-mobile";
import { useAccountChannel } from "@/hooks/use-account-channel";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { useMe } from "@/hooks/use-me";
import {
  AccountChannelDevicePresence,
  AccountChannelMirrorChanged,
  AccountChannelSyncVersion,
} from "@/lib/accountChannel";
import { fetchAgents } from "@/lib/agents";
import {
  deviceDisplayName,
  fetchDevices,
  runsSessions,
  type DeviceItem,
} from "@/lib/devices";
import { useEngineCatalog } from "@/lib/engineCatalog";
import { useKeptState } from "@/lib/keptState";
import { fetchProjects, type ProjectNode } from "@/lib/projects";
import {
  fetchStatsOverview,
  STATS_RANGES,
  type StatsOverview,
  type StatsRange,
} from "@/lib/stats";
import {
  STATS_VIEWS,
  statsViewOf,
  type StatsView as View,
} from "@/lib/statsViews";

/** 设置页的隐私页签：热力卡头与 scope 说明条都指到这里。 */
const PRIVACY_SETTINGS_PATH = "/settings?section=privacy";

/**
 * `/v1/workspace/agents` 的一行：成员生效的引擎配置（成员 › 部门链 › 账号默认）与派发规则
 * （不带项目）判下来此刻有没有设备能跑它。R19：path / cli_path / env_json 在这一层就没有对应
 * 字段，所以即使响应里混进来也无处渲染。
 */
interface AgentItem {
  sync_id: string;
  name: string;
  avatar_color?: string;
  department_name?: string;
  engine: { sync_id: string; name: string; runtime: string };
  engine_follows: boolean;
  runnable: boolean;
}

// ── 内容顶部的视图切换 ──────────────────────────────────────────────────
function ViewSwitch({
  value,
  onChange,
  touch,
}: {
  value: View;
  onChange: (next: View) => void;
  touch: boolean;
}) {
  const { t } = useTranslation();
  const { t: uiT } = useUiTranslation();
  const labels: Record<View, string> = {
    sessions: t("overview.view.sessions"),
    tokens: uiT("usage.view.tokens"),
    bill: uiT("usage.view.bill"),
    prices: uiT("usage.view.prices"),
  };
  return (
    <SegmentedControl
      aria-label={t("overview.view.label")}
      value={value}
      onValueChange={(next) => onChange(next as View)}
    >
      {STATS_VIEWS.map((view) => (
        <SegmentedControlItem
          key={view}
          value={view}
          className={touch ? "min-h-11" : undefined}
        >
          {labels[view]}
        </SegmentedControlItem>
      ))}
    </SegmentedControl>
  );
}

/** 还没有登记任何设备：各个要靠机器上报的视图都先说这一句。 */
function RegisterDeviceFirst() {
  const { t } = useTranslation();
  return (
    <div
      data-testid="stats-new-account"
      className="flex min-w-0 flex-wrap items-center gap-3 rounded-lg bg-status-waiting-bg px-3.5 py-2.5"
    >
      <Monitor
        aria-hidden="true"
        className="size-[15px] shrink-0 text-status-waiting"
      />
      <span className="min-w-0 text-xs text-status-waiting-text">
        {t("overview.stats.newAccount.text")}
      </span>
      <span className="flex-1" />
      <Button asChild size="xs">
        <Link to="/devices">{t("overview.stats.newAccount.action")}</Link>
      </Button>
    </div>
  );
}

// ── 顶栏右侧的范围分段控件 ───────────────────────────────────────────────
// 只管统计区：热力图始终是一年，不跟着变（口径说明板「范围控件」）。
function RangeSwitch({
  value,
  onChange,
  touch = false,
}: {
  value: StatsRange;
  onChange: (next: StatsRange) => void;
  /** 手机：每一段都是 44px 的点按区（任务 30 / F21）；桌面不撑高。 */
  touch?: boolean;
}) {
  const { t } = useTranslation();
  return (
    <SegmentedControl
      aria-label={t("overview.stats.range.label")}
      value={value}
      onValueChange={(next) => onChange(next as StatsRange)}
    >
      {STATS_RANGES.map((range) => (
        <SegmentedControlItem
          key={range}
          value={range}
          className={touch ? "min-h-11" : undefined}
        >
          {t(`overview.stats.range.${range}`)}
        </SegmentedControlItem>
      ))}
    </SegmentedControl>
  );
}

/**
 * 手机上「对话」「设备在线」两格是去对应页面的入口；桌面与另两格原样不动。
 * Metric 在 components/console 里不能改，所以链接包在外面。
 */
function TileLink({
  to,
  children,
}: {
  to: string | null;
  children: React.ReactNode;
}) {
  if (to === null) return <>{children}</>;
  return (
    <Link
      to={to}
      className="relative block min-w-0 rounded-md focus-visible:focus-outline"
    >
      {children}
      <ChevronRight
        data-tile-chevron
        aria-hidden="true"
        className="absolute top-3 right-3 size-4 text-muted-foreground"
      />
    </Link>
  );
}

// ── 卡壳 ────────────────────────────────────────────────────────────────
function StatsCard({
  title,
  meta,
  action,
  testId,
  busy,
  children,
  className,
}: {
  title: string;
  meta?: string | null;
  action?: React.ReactNode;
  testId?: string;
  /** 这张卡的内容还在路上。骨架自己是 aria-hidden 的，只能由这里说。 */
  busy?: boolean;
  children: React.ReactNode;
  className?: string;
}) {
  return (
    <section
      data-testid={testId}
      aria-busy={busy || undefined}
      className={cn(
        "flex min-w-0 flex-col rounded-lg bg-field-fill",
        className,
      )}
    >
      <div className="flex min-w-0 flex-wrap items-center gap-2 px-4 pt-4">
        <h2 className="text-sm font-bold text-foreground">{title}</h2>
        {meta ? (
          <span className="text-xs text-muted-foreground">{meta}</span>
        ) : null}
        <span className="flex-1" />
        {action}
      </div>
      <div className="min-w-0 px-4 pt-3 pb-4">{children}</div>
    </section>
  );
}

/** 一根占比条。宽度是这一行相对最大值的比例，永远至少留一点可见宽度。 */
function Bar({
  ratio,
  className,
  style,
}: {
  ratio: number;
  className?: string;
  style?: React.CSSProperties;
}) {
  const width = Math.max(2, Math.min(100, Math.round(ratio * 100)));
  return (
    <span className="block h-1.5 w-full overflow-hidden rounded-full bg-muted">
      <span
        className={cn("block h-full rounded-full", className)}
        style={{ width: `${width}%`, ...style }}
      />
    </span>
  );
}

/** 项目 / 模型的条按名次取色，最活跃的那档最深。 */
const RANK_HEAT = ["bg-heat-4", "bg-heat-3", "bg-heat-2", "bg-heat-1"];
function rankHeat(index: number): string {
  return RANK_HEAT[Math.min(index, RANK_HEAT.length - 1)];
}

/** 后端占比条的分段色。「未上报」那一段固定用 status-idle，不占调色板。 */
const BACKEND_TONES = [
  "bg-agent-5",
  "bg-agent-3",
  "bg-agent-9",
  "bg-agent-11",
  "bg-agent-16",
];

// ── 骨架 ────────────────────────────────────────────────────────────────
function TileSkeletons() {
  return (
    <>
      {[0, 1, 2, 3].map((i) => (
        <div
          key={i}
          data-testid="tile-skeleton"
          aria-hidden="true"
          className="flex min-w-0 flex-col gap-2.5 rounded-md bg-field-fill px-3.5 py-3"
        >
          <Skeleton className="h-[11px] w-16" />
          <Skeleton className="h-6 w-12" />
          <Skeleton className="h-2 w-24" />
        </div>
      ))}
    </>
  );
}

function CardSkeleton({ rows }: { rows: number }) {
  return (
    <div aria-hidden="true" className="flex flex-col gap-3.5">
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="flex flex-col gap-1.5">
          <Skeleton className="h-[11px] w-24" />
          <Skeleton className="h-1.5 w-full rounded-full" />
        </div>
      ))}
    </div>
  );
}

export default function Overview() {
  const { t, i18n } = useTranslation();
  const isMobile = useIsMobile();
  const { status: identityStatus } = useMe();

  const [searchParams, setSearchParams] = useSearchParams();
  const view = statsViewOf(searchParams.get("view"));
  const showView = (next: View) => {
    if (next === view) return;
    setSearchParams(next === "sessions" ? {} : { view: next });
  };
  const usageViews = useUsageViews(view === "sessions" ? null : view);

  const [range, setRange] = useKeptState<StatsRange>(
    isMobile ? "overview.range" : null,
    () => "30d",
  );
  /** 手动重试用的一次性游标：改它即让取数 effect 重跑一轮。 */
  const [reloadKey, setReloadKey] = useState(0);

  const [stats, setStats] = useState<StatsOverview | null>(null);
  const [statsError, setStatsError] = useState<unknown>(null);
  /**
   * 这一轮的答复回来了没有，以及屏幕上那组数字是哪个范围的。
   *
   * 不另立一个 `loading` 标志：那种写法要在 effect 体里 setState（本仓禁），而且
   * 「置真」漏一次就永远转不完。改成拿答复自带的轮次与当前这一轮比——换范围、按
   * 重试，key 当场对不上，界面自动回到「在取」。
   *
   * `loadedRange` 只在成功时落。标签跟着它走而不是跟着 `range` 走，否则点下「7 天」
   * 到新数字回来之间，四个格子会写着「近 7 天」却摆着 30 天的数——一组可读且错误
   * 的数字，比闪一下骨架坏得多。
   */
  const requestKey = `${range}|${reloadKey}`;
  const [settledKey, setSettledKey] = useState<string | null>(null);
  const [loadedRange, setLoadedRange] = useState<StatsRange | null>(null);
  const fetching = settledKey !== requestKey;

  // 三份辅助数据都是锦上添花：取不到就保持空，对应的那一段不画，不阻塞整页。
  const [devices, setDevices] = useState<DeviceItem[] | null>(null);
  const [agents, setAgents] = useState<AgentItem[] | null>(null);
  const [projects, setProjects] = useState<ProjectNode[] | null>(null);
  // 模型分布记的是会话钉的模型 key（服务生成的引用键）；人认得的模型 id 从供应商目录里
  // 查。目录取不到就保持空，那一行退回写 key。
  const { providers } = useEngineCatalog();

  useAliveEffect(
    (alive) => {
      const key = `${range}|${reloadKey}`;
      fetchStatsOverview(range)
        .then((got) => {
          if (!alive()) return;
          setStats(got);
          setStatsError(null);
          setLoadedRange(range);
          setSettledKey(key);
        })
        .catch((e: unknown) => {
          if (!alive()) return;
          // 一律存真值：reject(undefined) 是存在的，原样存进去会让页面永远停在骨架上。
          setStatsError(e ?? new Error("stats load failed"));
          setSettledKey(key);
        });
    },
    [range, reloadKey],
  );

  const loadWorkspace = useCallback(() => {
    fetchAgents<AgentItem>()
      .then(setAgents)
      .catch(() => {});
    fetchProjects()
      .then(setProjects)
      .catch(() => {});
  }, []);

  const loadDevices = useCallback(() => {
    fetchDevices()
      .then(setDevices)
      .catch(() => {});
  }, []);

  useAliveEffect(() => {
    loadDevices();
    loadWorkspace();
  }, [loadDevices, loadWorkspace]);

  // 各订各的那一类：一条对话存进账号不该让 Agent 名单也重取一遍。
  useAccountChannel([AccountChannelDevicePresence], loadDevices);
  useAccountChannel([AccountChannelSyncVersion], loadWorkspace);
  useAccountChannel([AccountChannelMirrorChanged], () =>
    setReloadKey((k) => k + 1),
  );

  const firstOffline = useMemo(
    () => (devices ?? []).filter(runsSessions).find((d) => !d.online),
    [devices],
  );
  const agentsBySync = useMemo(
    () => new Map((agents ?? []).map((a) => [a.sync_id, a])),
    [agents],
  );
  const projectsBySync = useMemo(
    () => new Map((projects ?? []).map((p) => [p.syncId, p])),
    [projects],
  );
  const modelLabel = useCallback(
    (providerKey: string, modelKey: string) => {
      const model = providers
        .find((p) => p.provider_key === providerKey)
        ?.models.find((m) => m.model_key === modelKey);
      // 目录里找不到（模型已删 / 目录取不到）就写 key：宁可一串引用键，也不写空。
      return model?.model_id || model?.name || modelKey;
    },
    [providers],
  );

  const rangeLabel = t(`overview.stats.range.${loadedRange ?? range}`);
  /**
   * 画几列由**左列实测的宽度**说了算，不是由视口断点说了算：侧栏收起、右边那栏
   * 在不在、容器的 max-w 封顶都会改这个宽度，而它们都不体现在视口宽上。
   */
  const { ref: heatmapRef, weeks: heatmapWeeks } = useHeatmapWeeks();
  const heatDays = stats?.heatmap.days;
  /** 某一天的读数。手机是图下方那一行（「12 个对话」/「没有对话」），桌面是悬停浮层。 */
  const heatReading = (count: number) => {
    if (!isMobile) return t("overview.stats.unit.conversations", { count });
    return count > 0
      ? t("overview.stats.heatmap.readout.count", { count })
      : t("overview.stats.heatmap.readout.empty");
  };

  const monthRange = useMemo(() => {
    if (!stats) return "";
    const fmt = new Intl.DateTimeFormat(i18n.resolvedLanguage ?? "en", {
      year: "numeric",
      month: "long",
      timeZone: "UTC",
    });
    const at = (day: string) => fmt.format(new Date(`${day}T00:00:00Z`));
    return `${at(stats.heatmap.from)} — ${at(stats.heatmap.to)}`;
  }, [stats, i18n.resolvedLanguage]);

  const summary = stats?.summary;
  /** 这个账号还什么都没发生过：0 设备 0 对话。 */
  const freshAccount =
    summary !== undefined &&
    summary.conversations_total === 0 &&
    summary.devices_total === 0;
  /** 一条历史都没有：连续活跃 / 活跃天此时给不出有意义的 0。 */
  const noHistory = summary !== undefined && summary.conversations_total === 0;

  const sessions = (
    <>
      {/* 范围收窄时页顶一条说明覆盖全页，不逐卡重复。 */}
      {stats?.scope === "saved" ? (
        <div
          data-testid="stats-scope-notice"
          className="flex min-w-0 flex-wrap items-center gap-2 rounded-lg bg-primary-soft px-3.5 py-2.5"
        >
          <BarChart3
            aria-hidden="true"
            className="size-[15px] shrink-0 text-primary-text"
          />
          <span className="min-w-0 text-xs text-primary-text">
            {t("overview.stats.scopeNotice.text")}
          </span>
          <span className="flex-1" />
          <Link
            to={PRIVACY_SETTINGS_PATH}
            className="text-xs font-medium text-primary-text hover:underline"
          >
            {t("overview.stats.scopeNotice.action")}
          </Link>
        </div>
      ) : null}

      {freshAccount ? <RegisterDeviceFirst /> : null}

      {statsError !== null ? (
        <>
          <CardLoadError
            error={statsError}
            what={t("overview.stats.error.loadFailedWhat")}
            // 按下去要有反应：第二次也失败的话界面一个像素都不会变，
            // 用户无从判断自己是不是点空了，只会连点。
            retryDisabled={fetching}
            retryLabel={t("overview.stats.error.retry")}
            onRetry={() => setReloadKey((k) => k + 1)}
          />
          {/* 统计取不到就说取不到，绝不退回一张全是 0 的摘要——那是一句用户
                无法证伪的假话。同时说清什么**不**受影响，并给一条走得通的路。 */}
          <div className="rounded-lg bg-field-fill">
            <EmptyState
              testId="stats-error"
              icon={BarChart3}
              tone="warn"
              title={t("overview.stats.error.title")}
              body={t("overview.stats.error.body")}
              action={
                <Link
                  to="/chat"
                  className="text-xs font-medium text-primary-text hover:underline"
                >
                  {t("overview.stats.error.action")}
                </Link>
              }
            />
          </div>
        </>
      ) : (
        <>
          {/* 摘要四格 */}
          <div
            data-testid="overview-tiles"
            aria-busy={fetching || undefined}
            className="grid grid-cols-2 gap-3 md:grid-cols-4"
          >
            {summary === undefined ? (
              <TileSkeletons />
            ) : (
              <>
                <TileLink to={isMobile ? "/chat" : null}>
                  <Metric
                    testId="tile-conversations"
                    label={t("overview.stats.tiles.conversations")}
                    value={String(summary.conversations)}
                    unit={rangeLabel}
                    sub={
                      freshAccount
                        ? t("overview.stats.tiles.conversationsNone")
                        : t("overview.stats.tiles.conversationsTotal", {
                            count: summary.conversations_total,
                          })
                    }
                    icon={MessagesSquare}
                  />
                </TileLink>
                <Metric
                  testId="tile-streak"
                  label={t("overview.stats.tiles.streak")}
                  value={noHistory ? "—" : String(summary.streak_days)}
                  unit={
                    noHistory ? undefined : t("overview.stats.tiles.streakUnit")
                  }
                  sub={
                    noHistory
                      ? stats?.activity_stats_enabled
                        ? null
                        : t("overview.stats.tiles.enableToSee")
                      : t("overview.stats.tiles.streakLongest", {
                          count: summary.longest_streak_days,
                        })
                  }
                  icon={Flame}
                />
                <Metric
                  testId="tile-active-days"
                  label={t("overview.stats.tiles.activeDays")}
                  value={noHistory ? "—" : String(summary.active_days)}
                  unit={
                    noHistory || summary.window_days <= 0
                      ? undefined
                      : t("overview.stats.tiles.activeDaysUnit", {
                          count: summary.window_days,
                        })
                  }
                  sub={
                    noHistory
                      ? stats?.activity_stats_enabled
                        ? null
                        : t("overview.stats.tiles.enableToSee")
                      : summary.window_days > 0
                        ? t("overview.stats.tiles.activeDaysShare", {
                            percent: Math.round(
                              (summary.active_days / summary.window_days) * 100,
                            ),
                          })
                        : null
                  }
                  icon={CalendarDays}
                />
                <TileLink to={isMobile ? "/devices" : null}>
                  <Metric
                    testId="tile-online"
                    label={t("overview.stats.tiles.online")}
                    value={String(summary.devices_online)}
                    unit={`/ ${summary.devices_total}`}
                    sub={
                      firstOffline
                        ? t("overview.stats.tiles.onlineOffline", {
                            device: deviceDisplayName(firstOffline),
                          })
                        : summary.devices_total === 0
                          ? t("overview.stats.tiles.onlineNone")
                          : null
                    }
                    icon={Monitor}
                  />
                </TileLink>
              </>
            )}
          </div>

          {/* 全宽活跃热力 */}
          <StatsCard
            testId="heatmap-card"
            title={t("overview.stats.heatmap.title")}
            action={
              <span className="flex min-w-0 items-center gap-3">
                {/* 放不下一整年时，标签必须说的是**画出来的**那一段：写一整年的
                      月份区间而只画了 42 周，就是给一组数字贴了个错标签。 */}
                <span className="text-xs text-muted-foreground">
                  {heatmapWeeks >= HEATMAP_DESKTOP_WEEKS
                    ? monthRange
                    : t("overview.stats.heatmap.weeksShown", {
                        weeks: heatmapWeeks,
                      })}
                </span>
                {/* scope 为 saved 时不再给这条链接：页顶那条说明条上已经有一条
                      「开启完整活跃统计 →」指向同一处，一屏两条同去处的链接只是
                      让人多读一遍。 */}
                {stats?.scope === "saved" ? null : (
                  <Link
                    to={PRIVACY_SETTINGS_PATH}
                    className="text-xs font-medium text-primary-text hover:underline"
                  >
                    {t("overview.stats.heatmap.settings")}
                  </Link>
                )}
              </span>
            }
          >
            <div className="flex min-w-0 flex-col gap-4 lg:flex-row">
              {/* `lg:flex-1` 是给测量用的：不占满剩下的宽，这一列会缩到内容宽，
                    量出来的就不是「还能放多少」而是「已经放了多少」，列数会一路
                    往下棘轮。列方向上不能用 flex-1（那管的是高度）。 */}
              <div
                ref={heatmapRef}
                className="flex min-w-0 flex-col gap-2.5 lg:flex-1"
              >
                {/* 取数前后是同一张网格，只是没有颜色——845px 的网格不该在取到数
                      那一刻凭空出现，把整页往下顶一大截。 */}
                <Heatmap
                  label={t("overview.stats.heatmap.title")}
                  to={stats?.heatmap.to ?? todayUTC()}
                  weeks={heatmapWeeks}
                  days={heatDays}
                  formatCount={heatReading}
                />
                <HeatmapLegend />
                {isMobile ? (
                  <p className="text-2xs text-muted-foreground">
                    {t("overview.stats.heatmap.mobileHint")}
                  </p>
                ) : null}
                {stats !== null && stats.heatmap.days.length === 0 ? (
                  <p className="text-2xs text-muted-foreground">
                    {t("overview.stats.heatmap.greyNote")}
                  </p>
                ) : null}
                {/* 统计的日子按服务端机器的时区切，不是按浏览器的。不写出来的话，一个在
                      另一个时区的用户只会觉得自己的「今天」错了一格。时区名服务端没给
                      就只说「服务器时区」，不替它编一个。 */}
                {stats !== null ? (
                  <p
                    data-testid="heatmap-timezone"
                    className="text-2xs text-muted-foreground"
                  >
                    {stats.time_zone
                      ? t("overview.stats.heatmap.timeZone", {
                          zone: timeZoneDisplayName(
                            stats.time_zone,
                            i18n.language,
                          ),
                        })
                      : t("overview.stats.heatmap.timeZoneUnknown")}
                  </p>
                ) : null}
              </div>
              <div className="flex shrink-0 flex-col gap-4 lg:w-[240px] lg:pl-5">
                {stats?.heatmap.busiest_day &&
                stats.heatmap.busiest_day.count > 0 ? (
                  <Highlight
                    testId="heat-highlight-busiest"
                    label={t("overview.stats.heatmap.busiest")}
                    value={t("overview.stats.unit.conversations", {
                      count: stats.heatmap.busiest_day.count,
                    })}
                    sub={stats.heatmap.busiest_day.day}
                  />
                ) : null}
                {stats?.heatmap.avg_per_active_day ? (
                  <Highlight
                    testId="heat-highlight-avg"
                    label={t("overview.stats.heatmap.avg")}
                    value={t("overview.stats.unit.conversations", {
                      count: stats.heatmap.avg_per_active_day,
                    })}
                    sub={t("overview.stats.heatmap.avgSub")}
                  />
                ) : null}
              </div>
            </div>
          </StatsCard>

          {/* 底部：Agent 排行（左，占满）+ 右列 300 宽 */}
          <div
            data-testid="overview-cols"
            className="flex flex-col gap-4 lg:flex-row"
          >
            <StatsCard
              testId="card-agents"
              busy={fetching}
              className="min-w-0 flex-1"
              title={t("overview.stats.agents.title")}
              meta={rangeLabel}
              action={
                <Link
                  to="/org"
                  className="text-xs font-medium text-primary-text hover:underline"
                >
                  {t("overview.stats.agents.all")}
                </Link>
              }
            >
              {stats === null ? (
                <CardSkeleton rows={5} />
              ) : stats.agents.length === 0 ? (
                <EmptyState
                  testId="empty-agents"
                  icon={Bot}
                  title={t("overview.stats.agents.empty")}
                />
              ) : (
                <ol className="flex flex-col gap-3">
                  {stats.agents.map((row, index) => (
                    <AgentRankRow
                      key={row.sync_id || index}
                      row={row}
                      agent={agentsBySync.get(row.sync_id)}
                      rosterLoaded={agents !== null}
                      max={stats.agents[0]?.count ?? row.count}
                    />
                  ))}
                </ol>
              )}
            </StatsCard>

            <aside
              data-testid="overview-aside"
              className="flex w-full shrink-0 flex-col gap-4 lg:w-[300px]"
            >
              <StatsCard
                testId="card-backends"
                busy={fetching}
                title={t("overview.stats.backends.title")}
                meta={rangeLabel}
              >
                {stats === null ? (
                  <CardSkeleton rows={4} />
                ) : stats.backends.length === 0 && stats.models.length === 0 ? (
                  <EmptyState
                    testId="empty-backends"
                    icon={BarChart3}
                    title={t("overview.stats.backends.empty")}
                  />
                ) : (
                  <BackendsBody
                    backends={stats.backends}
                    models={stats.models}
                    modelLabel={modelLabel}
                  />
                )}
              </StatsCard>

              <StatsCard
                testId="card-projects"
                busy={fetching}
                title={t("overview.stats.projects.title")}
                meta={rangeLabel}
              >
                {stats === null ? (
                  <CardSkeleton rows={4} />
                ) : stats.projects.length === 0 ? (
                  <EmptyState
                    testId="empty-projects"
                    icon={FolderTree}
                    title={t("overview.stats.projects.empty")}
                  />
                ) : (
                  <ProjectsBody
                    rows={stats.projects}
                    nameOf={(syncId) => projectsBySync.get(syncId)?.name}
                    rosterLoaded={projects !== null}
                  />
                )}
              </StatsCard>
            </aside>
          </div>
        </>
      )}
    </>
  );

  const rangeControl =
    view === "sessions" ? (
      <RangeSwitch value={range} onChange={setRange} touch={isMobile} />
    ) : (
      usageViews.control
    );
  /** 「先登记一台设备」：单价不靠机器上报，不说。会话视图用它自己的摘要判。 */
  const noDevice = devices !== null && !devices.some(runsSessions);

  const content = (
    <div className="mx-auto w-full max-w-[1200px] space-y-4">
      {/* 手机上视图切换与时间控件各占一行。 */}
      <div>
        <ViewSwitch value={view} onChange={showView} touch={isMobile} />
      </div>
      {isMobile && rangeControl ? (
        // 没开启统计 / 没有数据时控件自己不画，这一行不该留下空档。
        <div className="empty:hidden">{rangeControl}</div>
      ) : null}
      {view === "sessions" ? (
        sessions
      ) : (
        <>
          {noDevice && view !== "prices" ? <RegisterDeviceFirst /> : null}
          <div role="tabpanel">{usageViews.body}</div>
        </>
      )}
    </div>
  );

  return (
    <AppShell
      ownHeader={isMobile}
      // 手机页头自己画，「网络不稳定」细条由 PhonePage 的 strip 槽摆在页头正下方。
      ownStrip={isMobile}
      title={t("nav.stats")}
      parent={HOME_ENTRY}
      // 窄屏顶栏摆不下时间控件（390 宽放不下「标题 + 三档范围」），它下沉到内容顶部。
      right={isMobile ? undefined : rangeControl}
      flush={isMobile}
    >
      {isMobile ? (
        <PhonePage
          strip={
            identityStatus === "unstable" ? <IdentityUnstableStrip /> : null
          }
          header={
            <PhonePageHeader
              testId="overview-mobile-header"
              leading={<MobileNavButton />}
              title={t("nav.stats")}
            />
          }
        >
          {content}
        </PhonePage>
      ) : (
        content
      )}
    </AppShell>
  );
}

/** 今天（UTC）的 `YYYY-MM-DD`：还没取到数时用它把骨架网格的右端钉住。 */
/**
 * 时区标识（`Asia/Shanghai`）的人话名字（「中国标准时间」/ "China Standard Time"），
 * 规格 J5「按北京时间统计」类的说法。Intl 认不得或叫不出名字时原样交回标识——
 * 宁可露一个标识，也不替它编一个名字。
 */
function timeZoneDisplayName(zone: string, locale: string): string {
  try {
    const part = new Intl.DateTimeFormat(locale, {
      timeZone: zone,
      timeZoneName: "long",
    })
      .formatToParts(new Date())
      .find((p) => p.type === "timeZoneName");
    return part?.value || zone;
  } catch {
    return zone;
  }
}

function todayUTC(): string {
  return new Date().toISOString().slice(0, 10);
}

function Highlight({
  label,
  value,
  sub,
  testId,
}: {
  label: string;
  value: string;
  sub: string;
  testId: string;
}) {
  return (
    <div data-testid={testId} className="flex min-w-0 flex-col gap-0.5">
      <span className="text-2xs text-muted-foreground">{label}</span>
      <span className="text-prose leading-none font-bold text-foreground">
        {value}
      </span>
      <span className="truncate text-2xs text-muted-foreground">{sub}</span>
    </div>
  );
}

/**
 * Agent 使用排行的一行。
 *
 * 「用哪份引擎配置」只在此刻真有设备能跑它时才画：一个跑不起来的落点标记，
 * 比不画更糟——它看上去像在保证下一条对话跑得起来。
 */
function AgentRankRow({
  row,
  agent,
  rosterLoaded,
  max,
}: {
  row: { sync_id: string; count: number };
  agent?: AgentItem;
  /** Agent 名单取回来了：此时名单里没有它才是「已删除」；没取回来不下结论。 */
  rosterLoaded: boolean;
  max: number;
}) {
  const { t } = useTranslation();
  const { t: uiT } = useUiTranslation();
  // 只在此刻真有设备能跑它时写它用哪份引擎配置：一个跑不起来的落点比不画更糟。
  const landing =
    agent?.runnable && agent.engine?.sync_id
      ? [
          agent.engine.name,
          agent.engine.runtime
            ? orgRuntimeLabel(agent.engine.runtime, uiT)
            : null,
        ]
          .filter(Boolean)
          .join(" · ")
      : "";
  // 名单给的是调色板的名字；早先存过色值的照旧认。neutral 是选得到的灰，不是没设颜色。
  // 都不是就用主色。
  const raw = agent?.avatar_color;
  const color =
    raw === "neutral"
      ? "var(--muted-foreground)"
      : (tokenToCssColor(raw) ?? (raw?.startsWith("#") ? raw : null));

  return (
    <li
      data-testid="agent-rank-row"
      data-sync-id={row.sync_id}
      className="flex min-w-0 flex-col gap-1.5"
    >
      <div className="flex min-w-0 flex-wrap items-center gap-2">
        <span
          aria-hidden="true"
          className={cn(
            "size-2 shrink-0 rounded-full",
            color ? undefined : "bg-primary",
          )}
          style={color ? { backgroundColor: color } : undefined}
        />
        <span className="min-w-0 truncate text-sm font-medium text-foreground">
          {agent?.name ??
            (rosterLoaded ? t("overview.stats.agents.deleted") : row.sync_id)}
        </span>
        {agent?.department_name ? (
          <span className="shrink-0 rounded-md bg-muted px-1.5 py-0.5 text-2xs text-muted-foreground">
            {agent.department_name}
          </span>
        ) : null}
        <span className="flex-1" />
        {landing ? (
          <span
            data-testid="agent-rank-target"
            className="flex shrink-0 items-center gap-1.5 rounded-md bg-secondary px-2 py-0.5"
          >
            <span
              aria-hidden="true"
              className="size-[5px] rounded-full bg-status-running"
            />
            <span className="text-2xs text-muted-foreground">{landing}</span>
          </span>
        ) : null}
        <span className="shrink-0 text-xs font-semibold text-foreground">
          {row.count}
        </span>
      </div>
      <Bar
        ratio={max > 0 ? row.count / max : 0}
        className={color ? undefined : "bg-primary"}
        style={color ? { backgroundColor: color } : undefined}
      />
    </li>
  );
}

/**
 * 后端与模型。
 *
 * 两个「空」是两件不同的事，绝不能并成一行：
 *   - `backend_type` 为空 = 那条对话没上报后端（未上报）；
 *   - `provider_key` 与 `model_key` 皆空 = 跟随 Agent 绑定，是一档真实配置。
 */
function BackendsBody({
  backends,
  models,
  modelLabel,
}: {
  backends: { backend_type: string; count: number }[];
  models: { provider_key: string; model_key: string; count: number }[];
  /** 把 (provider_key, model_key) 写成人认得的模型 id。 */
  modelLabel: (providerKey: string, modelKey: string) => string;
}) {
  const { t } = useTranslation();
  const { t: uiT } = useUiTranslation();
  const total = backends.reduce((sum, b) => sum + b.count, 0);
  const toneOf = (backend: string, index: number) =>
    backend === ""
      ? "bg-status-idle"
      : BACKEND_TONES[index % BACKEND_TONES.length];
  const modelMax = models.reduce((m, r) => Math.max(m, r.count), 0);

  return (
    <div className="flex min-w-0 flex-col gap-3">
      {total > 0 ? (
        <span className="flex h-2.5 w-full overflow-hidden rounded-full bg-muted">
          {backends.map((b, i) => (
            <span
              key={b.backend_type || "unreported"}
              aria-hidden="true"
              className={cn("block h-full", toneOf(b.backend_type, i))}
              style={{ width: `${(b.count / total) * 100}%` }}
            />
          ))}
        </span>
      ) : null}
      <ul className="flex min-w-0 flex-col gap-1.5">
        {backends.map((b, i) => (
          <li
            key={b.backend_type || "unreported"}
            className="flex min-w-0 items-center gap-2"
          >
            <span
              aria-hidden="true"
              className={cn(
                "size-2 shrink-0 rounded-sm",
                toneOf(b.backend_type, i),
              )}
            />
            <span className="min-w-0 truncate text-xs text-foreground">
              {b.backend_type
                ? orgRuntimeLabel(b.backend_type, uiT)
                : t("overview.stats.backends.unreported")}
            </span>
            <span className="flex-1" />
            <span className="shrink-0 text-2xs text-muted-foreground">
              {t("overview.stats.unit.conversations", { count: b.count })}
            </span>
            {total > 0 ? (
              <span className="w-9 shrink-0 text-right text-xs text-foreground">
                {`${Math.round((b.count / total) * 100)}%`}
              </span>
            ) : null}
          </li>
        ))}
      </ul>
      {models.length > 0 ? (
        <>
          <span className="text-2xs text-muted-foreground">
            {t("overview.stats.backends.models")}
          </span>
          <ul className="flex min-w-0 flex-col gap-2">
            {models.map((m, i) => (
              <li
                key={
                  m.model_key
                    ? `${m.provider_key}/${m.model_key}`
                    : `follow-${i}`
                }
                className="flex min-w-0 items-center gap-2"
              >
                {m.model_key ? (
                  <span className="min-w-0 truncate font-mono text-2xs text-code-foreground">
                    {modelLabel(m.provider_key, m.model_key)}
                  </span>
                ) : (
                  // 「跟随 Agent 绑定」是翻译过的正文，不能上等宽——包里只自托管了
                  // 拉丁子集，中文会掉到下一档字体，一行两种字形。
                  <span className="min-w-0 truncate text-2xs text-muted-foreground">
                    {t("overview.stats.backends.followsAgent")}
                  </span>
                )}
                <span className="flex-1" />
                <span className="w-[90px] shrink-0">
                  <Bar
                    ratio={modelMax > 0 ? m.count / modelMax : 0}
                    className="bg-heat-3"
                  />
                </span>
                <span className="w-6 shrink-0 text-right text-xs text-foreground">
                  {m.count}
                </span>
              </li>
            ))}
          </ul>
        </>
      ) : null}
    </div>
  );
}

/** 项目分布。空 `sync_id` = 未归属项目（cwd 两个方向都不出服务端，R19）。 */
function ProjectsBody({
  rows,
  nameOf,
  rosterLoaded,
}: {
  rows: { sync_id: string; count: number }[];
  nameOf: (syncId: string) => string | undefined;
  /** 项目树取回来了：此时树里没有它才是「已删除」；没取回来不下结论。 */
  rosterLoaded: boolean;
}) {
  const { t } = useTranslation();
  const max = rows.reduce((m, r) => Math.max(m, r.count), 0);
  return (
    <ul className="flex min-w-0 flex-col gap-2.5">
      {rows.map((row, index) => (
        <li
          key={row.sync_id || "unassigned"}
          className="flex min-w-0 flex-col gap-1.5"
        >
          <div className="flex min-w-0 items-center gap-2">
            <span
              className={cn(
                "min-w-0 truncate text-xs",
                row.sync_id ? "text-foreground" : "text-muted-foreground",
              )}
            >
              {row.sync_id
                ? (nameOf(row.sync_id) ??
                  (rosterLoaded
                    ? t("overview.stats.projects.deleted")
                    : row.sync_id))
                : t("overview.stats.projects.unassigned")}
            </span>
            <span className="flex-1" />
            <span className="shrink-0 text-2xs text-muted-foreground">
              {t("overview.stats.unit.conversations", { count: row.count })}
            </span>
          </div>
          <Bar
            ratio={max > 0 ? row.count / max : 0}
            className={rankHeat(index)}
          />
        </li>
      ))}
    </ul>
  );
}

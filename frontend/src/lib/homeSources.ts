/**
 * 首页「今天的自动化」与「活跃统计」的数据（规格 2026-12-23、2026-12-29）。
 */
import {
  AccountChannelMirrorChanged,
  AccountChannelSyncVersion,
  AccountChannelUsageUpdated,
} from "@agentre-hub/agentre-wire";

import {
  fetchAutomationLastRuns,
  fetchAutomations,
  isRunInFlight,
} from "@/lib/automations";
import { nextCronRun } from "@/lib/cronNext";
import { createRoster } from "@/lib/rosterFetch";
import { fetchStatsOverview } from "@/lib/stats";
import { billPort, usagePort } from "@/lib/usagePorts";

export interface HomeAutomation {
  id: string;
  name: string;
  /** 会不会按计划再跑；停用的、没有计划的是 null。 */
  schedule: { cron: string; timezone: string } | null;
  lastRun: { status: string; at: number } | null;
}

/** 只留首页要的几格：定义里的提示词、脚本与环境变量不落本机存储。 */
export const homeAutomationsRoster = createRoster(
  async (): Promise<HomeAutomation[]> => {
    const [items, runs] = await Promise.all([
      fetchAutomations(),
      fetchAutomationLastRuns(),
    ]);
    const lastRun = new Map(runs.map((r) => [r.automation_sync_id, r]));
    return items.map((item) => {
      const run = lastRun.get(item.sync_id);
      return {
        id: item.sync_id,
        name: item.name,
        schedule:
          item.enabled && item.schedule_enabled
            ? {
                cron: item.schedule_cron ?? "",
                timezone: item.schedule_timezone ?? "",
              }
            : null,
        lastRun: run ? { status: run.status, at: run.fired_at } : null,
      };
    });
  },
  [AccountChannelSyncVersion],
  "roster-home-automations",
);

export type AutomationMark =
  "queued" | "running" | "done" | "failed" | "stopped" | "skipped";

const FAILED = new Set([
  "failed",
  "script_failed",
  "dispatch_failed",
  "expired",
]);

function markOf(status: string): AutomationMark {
  if (FAILED.has(status)) return "failed";
  if (status === "queued") return "queued";
  if (isRunInFlight(status)) return "running";
  return status === "stopped" || status === "skipped" ? status : "done";
}

export interface AutomationToday {
  key: string;
  name: string;
  at: number;
  /** `next` = 今天还要跑。 */
  mark: AutomationMark | "next";
}

/**
 * 今天跑过的与今天还要跑的。太多时留下离此刻最近的几个，按时间从晚到早排。
 * 每条自动化只看它最近一次：账号里没有「今天全部运行」这样一份数据。
 */
export function automationsToday(
  automations: readonly HomeAutomation[],
  now: number,
  limit: number,
): AutomationToday[] {
  const from = new Date(now).setHours(0, 0, 0, 0);
  const to = new Date(from).setDate(new Date(from).getDate() + 1);
  return automations
    .flatMap(({ id, name, schedule, lastRun }) => {
      const rows: AutomationToday[] = [];
      if (lastRun && lastRun.at >= from && lastRun.at < to)
        rows.push({
          key: `${id}:run`,
          name,
          at: lastRun.at,
          mark: markOf(lastRun.status),
        });
      const next = schedule
        ? nextCronRun(schedule.cron, schedule.timezone, now)
        : 0;
      if (next > 0 && next < to)
        rows.push({ key: `${id}:next`, name, at: next, mark: "next" });
      return rows;
    })
    .sort((a, b) => Math.abs(a.at - now) - Math.abs(b.at - now))
    .slice(0, limit)
    .sort((a, b) => b.at - a.at);
}

/** 一年的热力图、近七天的对话数与连续天数。 */
export const activityWeekRoster = createRoster(
  () => fetchStatsOverview("7d"),
  [AccountChannelMirrorChanged, AccountChannelUsageUpdated],
);

export const usageWeekRoster = createRoster(
  () => usagePort.loadOverview("7d"),
  [AccountChannelUsageUpdated],
);

/** 单价改了，费用也跟着变。 */
export const monthBillRoster = createRoster(
  () => billPort.loadBill(null),
  [AccountChannelUsageUpdated, AccountChannelSyncVersion],
);

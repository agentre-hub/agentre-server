import { useTranslation } from "react-i18next";
import {
  Database,
  GitBranch,
  HardDrive,
  MessageSquareText,
} from "lucide-react";

import {
  Skeleton,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
  cn,
} from "@agentre-hub/agentre-ui";

import {
  AccountCell,
  formatBytes,
  formatDateTime,
  useAdminQuery,
} from "@/components/admin";
import { CardLoadError, EmptyState, Metric } from "@/components/console";
import { useIsMobile } from "@/components/use-is-mobile";
import { adminGet } from "@/lib/adminApi";

import AdminShell from "./AdminShell";

interface UsageTopItem {
  account: { id: number; name: string; email: string };
  sync_bytes: number;
  saved_sessions: number;
  saved_session_bytes: number;
  git_bytes: number;
  total_bytes: number;
}

interface UsageResponse {
  computed_at: number;
  sync_bytes: number;
  saved_sessions: number;
  saved_session_bytes: number;
  git_bytes: number;
  total_bytes: number;
  top: UsageTopItem[];
}

function fetchUsage(): Promise<UsageResponse> {
  return adminGet<UsageResponse>("/usage");
}

/** 表头与正文的字阶（与账号、设备、连接同一套密度）。 */
const TH = "h-9 px-3 text-xs font-medium text-muted-foreground";
const TD = "px-3 py-2.5 text-xs text-foreground";

/** 统计项把数字与单位分开摆：`18.4 GB` → `18.4` + `GB`。 */
function splitBytes(bytes: number): { value: string; unit: string } {
  const [value, unit] = formatBytes(bytes).split(" ");
  return { value, unit };
}

function formatClock(ms: number, locale: string): string {
  return new Intl.DateTimeFormat(locale, {
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(ms);
}

function UsageSkeleton() {
  return (
    <div className="flex flex-col gap-4" aria-hidden="true">
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
        {[0, 1, 2, 3].map((tile) => (
          <Skeleton key={tile} className="h-[74px] rounded-md" />
        ))}
      </div>
      <div className="flex flex-col gap-1 rounded-lg bg-field-fill p-3">
        {Array.from({ length: 5 }, (_, row) => (
          <div key={row} className="flex items-center gap-4 px-2 py-2.5">
            <Skeleton className="size-7 shrink-0 rounded-full" />
            <Skeleton className="h-3 w-48 shrink-0" />
            <Skeleton className="h-3 flex-1" />
            <Skeleton className="h-3 w-20 shrink-0" />
          </div>
        ))}
      </div>
    </div>
  );
}

/** 合计格的比例条：以第一名（最大）为满格。 */
function TotalBar({ total, max }: { total: number; max: number }) {
  const width = max > 0 ? Math.round((total / max) * 100) : 0;
  return (
    <span
      aria-hidden="true"
      className="block h-1.5 w-28 overflow-hidden rounded-full bg-muted"
    >
      <span
        className="block h-full rounded-full bg-heat-3"
        style={{ width: `${width}%` }}
      />
    </span>
  );
}

/**
 * 用量（规格「用量」）：服务端只有「此刻」的总量（按需计算、最多缓存 10 分钟），
 * 没有历史，所以只有四格合计（同步数据、保存的对话、Git 仓库、合计）、统计时间与
 * 「占用最多的账号」；排行按返回顺序摆。
 */
export default function Usage() {
  const { t, i18n } = useTranslation();
  const isMobile = useIsMobile();
  const { data, error, loading, reload } = useAdminQuery<UsageResponse>(
    fetchUsage,
    [],
  );

  const top = data?.top ?? [];
  const max = top[0]?.total_bytes ?? 0;

  /** 一行「保存的对话」的条数（规格「用量」：保存的对话是条数与大小）。 */
  const savedCount = (item: UsageTopItem) =>
    t("adminUsage.top.savedCount", {
      count: item.saved_sessions,
      value: new Intl.NumberFormat(i18n.language).format(item.saved_sessions),
    });

  function renderTiles(usage: UsageResponse) {
    const sync = splitBytes(usage.sync_bytes);
    const saved = splitBytes(usage.saved_session_bytes);
    const git = splitBytes(usage.git_bytes);
    const total = splitBytes(usage.total_bytes);
    return (
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Metric
          testId="usage-tile-sync"
          icon={Database}
          label={t("adminUsage.tiles.sync")}
          value={sync.value}
          unit={sync.unit}
        />
        <Metric
          testId="usage-tile-saved"
          icon={MessageSquareText}
          label={t("adminUsage.tiles.saved")}
          value={saved.value}
          unit={saved.unit}
          sub={t("adminUsage.tiles.savedCount", {
            value: new Intl.NumberFormat(i18n.language).format(
              usage.saved_sessions,
            ),
          })}
        />
        <Metric
          testId="usage-tile-git"
          icon={GitBranch}
          label={t("adminUsage.tiles.git")}
          value={git.value}
          unit={git.unit}
        />
        <Metric
          testId="usage-tile-total"
          icon={HardDrive}
          label={t("adminUsage.tiles.total")}
          value={total.value}
          unit={total.unit}
        />
      </div>
    );
  }

  function renderTable() {
    return (
      <Table data-testid="usage-top-table">
        <TableHeader>
          <TableRow>
            <TableHead className={TH}>{t("adminUsage.top.account")}</TableHead>
            <TableHead className={cn(TH, "text-right")}>
              {t("adminUsage.top.sync")}
            </TableHead>
            <TableHead className={cn(TH, "text-right")}>
              {t("adminUsage.top.saved")}
            </TableHead>
            <TableHead className={cn(TH, "text-right")}>
              {t("adminUsage.top.git")}
            </TableHead>
            <TableHead className={cn(TH, "w-[30%] text-right")}>
              {t("adminUsage.top.total")}
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {top.map((item) => (
            <TableRow
              key={item.account.id}
              data-testid={`usage-row-${item.account.id}`}
            >
              <TableCell className={cn(TD, "max-w-[300px]")}>
                <AccountCell
                  name={item.account.name}
                  email={item.account.email}
                  to={`/admin/accounts/${item.account.id}`}
                />
              </TableCell>
              <TableCell className={cn(TD, "text-right tabular-nums")}>
                {formatBytes(item.sync_bytes)}
              </TableCell>
              <TableCell className={cn(TD, "text-right tabular-nums")}>
                {formatBytes(item.saved_session_bytes)}
                <span className="ml-1.5 text-2xs text-muted-foreground">
                  {savedCount(item)}
                </span>
              </TableCell>
              <TableCell className={cn(TD, "text-right tabular-nums")}>
                {formatBytes(item.git_bytes)}
              </TableCell>
              <TableCell className={TD}>
                <span className="flex items-center justify-end gap-3">
                  <TotalBar total={item.total_bytes} max={max} />
                  <span className="w-16 text-right font-semibold tabular-nums">
                    {formatBytes(item.total_bytes)}
                  </span>
                </span>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    );
  }

  function renderMobileList() {
    return (
      <ul
        data-testid="usage-mobile-list"
        className="flex flex-col gap-0.5 overflow-hidden rounded-lg"
      >
        {top.map((item) => (
          <li
            key={item.account.id}
            data-testid={`usage-mobile-row-${item.account.id}`}
            className="flex flex-col gap-1.5 bg-sheet px-3.5 py-2.5"
          >
            <div className="flex min-w-0 items-center gap-3">
              <div className="min-w-0 flex-1">
                <AccountCell
                  name={item.account.name}
                  email={item.account.email}
                  to={`/admin/accounts/${item.account.id}`}
                />
              </div>
              <span className="shrink-0 text-xs font-semibold tabular-nums text-foreground">
                {formatBytes(item.total_bytes)}
              </span>
            </div>
            <div className="flex flex-wrap gap-x-3 gap-y-0.5 text-2xs text-muted-foreground">
              <span>
                {t("adminUsage.top.sync")}{" "}
                <span className="tabular-nums text-foreground">
                  {formatBytes(item.sync_bytes)}
                </span>
              </span>
              <span>
                {t("adminUsage.top.saved")}{" "}
                <span className="tabular-nums text-foreground">
                  {formatBytes(item.saved_session_bytes)}
                </span>{" "}
                <span className="tabular-nums">{savedCount(item)}</span>
              </span>
              <span>
                {t("adminUsage.top.git")}{" "}
                <span className="tabular-nums text-foreground">
                  {formatBytes(item.git_bytes)}
                </span>
              </span>
            </div>
          </li>
        ))}
      </ul>
    );
  }

  return (
    <AdminShell title={t("adminUsage.title")}>
      <div
        aria-busy={loading || undefined}
        className="mx-auto flex w-full max-w-[1200px] flex-col gap-4"
      >
        {error ? (
          <CardLoadError
            error={error}
            what={t("adminUsage.loadFailed")}
            onRetry={reload}
            retryDisabled={loading}
          />
        ) : null}

        {!data && !error ? <UsageSkeleton /> : null}

        {data && !error ? (
          <>
            {renderTiles(data)}
            <p
              data-testid="usage-computed-at"
              title={formatDateTime(data.computed_at, i18n.language)}
              className="-mt-2 text-2xs text-muted-foreground"
            >
              {t("adminUsage.computedAt", {
                time: formatClock(data.computed_at, i18n.language),
              })}
            </p>
            <section className="flex min-w-0 flex-col gap-2 rounded-lg bg-field-fill p-3 md:px-4">
              <h2 className="px-1 pt-1 text-aux font-semibold text-foreground">
                {t("adminUsage.top.title")}
              </h2>
              {top.length === 0 ? (
                <EmptyState
                  icon={HardDrive}
                  testId="usage-empty"
                  title={t("adminUsage.empty.title")}
                  body={t("adminUsage.empty.body")}
                />
              ) : isMobile ? (
                renderMobileList()
              ) : (
                renderTable()
              )}
            </section>
          </>
        ) : null}
      </div>
    </AdminShell>
  );
}

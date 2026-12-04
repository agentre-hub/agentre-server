import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import {
  ArrowRightLeft,
  Ban,
  HardDriveDownload,
  Monitor,
  Users,
} from "lucide-react";

import {
  Button,
  Skeleton,
  cn,
  copyTextWithToast,
} from "@agentre-hub/agentre-ui";

import { formatDateTime, useAdminQuery } from "@/components/admin";
import { CardLoadError, Metric, StatusMark } from "@/components/console";
import { compareVersions } from "@/lib/agentredVersion";

import AdminShell from "./AdminShell";
import {
  fetchOverviewService,
  fetchOverviewStats,
  fetchOverviewVersions,
  fetchRecentActions,
  type DeviceVersionCount,
  type LatestRelease,
  type OverviewKeyStatus,
  type OverviewService,
  type OverviewStats,
  type OverviewVersions,
  type RecentAction,
  type RecentActionsResponse,
} from "./overview/api";

/** 两段文案之间的分隔符；只在行内出现，不单独作为一句文案。 */
const SEP = " · ";

function TileSkeleton() {
  return (
    <div
      aria-hidden="true"
      className="flex min-w-0 flex-col gap-2.5 rounded-md bg-field-fill px-3.5 py-3"
    >
      <Skeleton className="h-[11px] w-16" />
      <Skeleton className="h-6 w-12" />
      <Skeleton className="h-2 w-24" />
    </div>
  );
}

function TileSkeletons() {
  return (
    <>
      {[0, 1, 2, 3].map((index) => (
        <TileSkeleton key={index} />
      ))}
    </>
  );
}

function RowsSkeleton({ rows }: { rows: number }) {
  return (
    <div aria-hidden="true" className="flex flex-col gap-3.5">
      {Array.from({ length: rows }, (_, index) => (
        <div key={index} className="flex flex-col gap-1.5">
          <Skeleton className="h-[11px] w-24" />
          <Skeleton className="h-1.5 w-full rounded-full" />
        </div>
      ))}
    </div>
  );
}

function Panel({
  title,
  action,
  busy,
  testId,
  children,
}: {
  title: string;
  action?: ReactNode;
  busy?: boolean;
  testId: string;
  children: ReactNode;
}) {
  return (
    <section
      data-testid={testId}
      aria-busy={busy || undefined}
      className="flex min-w-0 flex-col rounded-lg bg-field-fill"
    >
      <div className="flex min-w-0 flex-wrap items-center gap-2 px-4 pt-4">
        <h2 className="text-sm font-bold text-foreground">{title}</h2>
        <span className="flex-1" />
        {action}
      </div>
      <div className="min-w-0 px-4 pt-3 pb-4">{children}</div>
    </section>
  );
}

function OutdatedTag() {
  const { t } = useTranslation();
  return (
    <span className="shrink-0 rounded-md bg-status-waiting-bg px-1.5 py-0.5 text-3xs font-medium text-status-waiting-text">
      {t("adminOverview.outdated")}
    </span>
  );
}

/**
 * 设置变更的对象名是设置分节 id（如 `network`）：显示设置页语言模块里的分节名，与
 * 审计页用同一套键，解不出来就原样显示 id。分节优先取详情里存下的那个。
 */
function sectionName(item: RecentAction): string {
  const detail = item.detail;
  if (detail && typeof detail === "object" && !Array.isArray(detail)) {
    const section = (detail as Record<string, unknown>).section;
    if (typeof section === "string" && section !== "") return section;
  }
  return item.object.name;
}

function VersionGroup({
  kind,
  rows,
  latest,
}: {
  kind: "desktop" | "agentred";
  rows: DeviceVersionCount[];
  latest: LatestRelease;
}) {
  const { t } = useTranslation();
  const max = Math.max(1, ...rows.map((row) => row.count));
  const known = latest.known && latest.version !== "";

  return (
    <div
      data-testid={`version-group-${kind}`}
      className="flex min-w-0 flex-col gap-2"
    >
      <div className="flex items-baseline gap-2">
        <span className="text-xs font-semibold text-foreground">
          {t(`adminDevices.kind.${kind}`)}
        </span>
        {known ? (
          <span className="text-2xs text-muted-foreground">
            {t("adminOverview.versions.latest", { version: latest.version })}
          </span>
        ) : null}
      </div>
      {rows.length === 0 ? (
        <p
          data-testid={`version-empty-${kind}`}
          className="text-xs text-muted-foreground"
        >
          {t("adminOverview.versions.noDevices")}
        </p>
      ) : (
        <ul className="flex flex-col gap-1.5">
          {rows.map((row) => {
            const order = known
              ? compareVersions(row.version, latest.version)
              : null;
            const outdated = order !== null && order < 0;
            return (
              <li
                key={row.version}
                data-testid={`version-${kind}-${row.version}`}
                className="flex min-w-0 items-center gap-2"
              >
                <span className="w-12 shrink-0 font-mono text-xs text-foreground">
                  {row.version}
                </span>
                <span className="w-14 shrink-0">
                  {outdated ? <OutdatedTag /> : null}
                </span>
                <span className="block h-1.5 min-w-0 flex-1 overflow-hidden rounded-full bg-muted">
                  <span
                    className={cn(
                      "block h-full rounded-full",
                      outdated ? "bg-status-waiting" : "bg-heat-3",
                    )}
                    style={{
                      width: `${Math.max(
                        3,
                        Math.round((row.count / max) * 100),
                      )}%`,
                    }}
                  />
                </span>
                <span className="w-14 shrink-0 text-right text-xs text-foreground">
                  {t("adminOverview.versions.devices", { count: row.count })}
                </span>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}

function ServiceRow({
  label,
  sub,
  children,
}: {
  label: string;
  sub?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div className="flex flex-col gap-1 py-0.5">
      <div className="flex min-h-8 items-center gap-3">
        <dt className="flex-1 text-xs text-muted-foreground">{label}</dt>
        <dd className="flex min-w-0 items-center gap-2 text-xs text-foreground">
          {children}
        </dd>
      </div>
      {sub}
    </div>
  );
}

function KeyStatus({
  status,
  onCopyPath,
}: {
  status: OverviewKeyStatus;
  onCopyPath: (path: string) => void;
}) {
  const { t } = useTranslation();
  return (
    <>
      <p className="text-right text-2xs text-muted-foreground">
        {t(
          status.source === "config"
            ? "adminOverview.service.keySourceConfig"
            : "adminOverview.service.keySourceFile",
        )}
      </p>
      {status.source === "file" ? (
        <div
          data-testid="overview-key-backup"
          className="flex flex-wrap items-center gap-x-2 gap-y-1 rounded-md bg-status-waiting-bg px-2.5 py-1.5 text-2xs text-status-waiting-text"
        >
          <HardDriveDownload className="size-3.5 shrink-0" aria-hidden="true" />
          <span className="min-w-0">
            {t("adminOverview.service.keyBackup")}{" "}
            <span className="font-mono">{status.file}</span>
          </span>
          <span className="flex-1" />
          <Button
            variant="link"
            size="xs"
            className="h-auto p-0 text-2xs"
            onClick={() => onCopyPath(status.file)}
          >
            {t("adminOverview.service.copyPath")}
          </Button>
        </div>
      ) : null}
    </>
  );
}

function VersionCard({
  data,
  error,
  loading,
  onRetry,
}: {
  data: OverviewVersions | null;
  error: unknown;
  loading: boolean;
  onRetry: () => void;
}) {
  const { t } = useTranslation();
  const desktop = data?.groups.filter((row) => row.kind === "desktop") ?? [];
  const agentred = data?.groups.filter((row) => row.kind === "agentred") ?? [];

  return (
    <Panel
      title={t("adminOverview.versions.title")}
      busy={loading}
      testId="overview-versions"
    >
      {error ? (
        <CardLoadError
          error={error}
          what={t("adminOverview.loadFailed.versions")}
          onRetry={onRetry}
          retryDisabled={loading}
        />
      ) : !data ? (
        <RowsSkeleton rows={4} />
      ) : (
        <div className="grid gap-5 md:grid-cols-2">
          <VersionGroup kind="desktop" rows={desktop} latest={data.latest} />
          <VersionGroup kind="agentred" rows={agentred} latest={data.latest} />
        </div>
      )}
    </Panel>
  );
}

function ServiceCard({
  data,
  error,
  loading,
  onRetry,
  onCopyPath,
}: {
  data: OverviewService | null;
  error: unknown;
  loading: boolean;
  onRetry: () => void;
  onCopyPath: (path: string) => void;
}) {
  const { t } = useTranslation();
  const latestKnown =
    data !== null &&
    data.release_check &&
    data.latest.known &&
    data.latest.version !== "";
  const serverOrder =
    data !== null && latestKnown
      ? compareVersions(data.version, data.latest.version)
      : null;
  const serverOutdated = serverOrder !== null && serverOrder < 0;

  return (
    <Panel
      title={t("adminOverview.service.title")}
      busy={loading}
      testId="overview-service"
    >
      {error ? (
        <CardLoadError
          error={error}
          what={t("adminOverview.loadFailed.service")}
          onRetry={onRetry}
          retryDisabled={loading}
        />
      ) : !data ? (
        <RowsSkeleton rows={3} />
      ) : (
        <dl className="flex flex-col gap-0.5">
          <ServiceRow label={t("adminOverview.service.server")}>
            <span className="font-mono">{data.version}</span>
            {serverOutdated ? <OutdatedTag /> : null}
          </ServiceRow>
          <ServiceRow label={t("adminOverview.service.latest")}>
            {latestKnown ? (
              <span className="font-mono">{data.latest.version}</span>
            ) : (
              <span className="text-muted-foreground">
                {t("adminOverview.service.notChecked")}
              </span>
            )}
          </ServiceRow>
          <ServiceRow label={t("adminOverview.service.publicUrl")}>
            <span className="truncate font-mono text-2xs">
              {data.public_url}
            </span>
          </ServiceRow>
          <ServiceRow label={t("adminOverview.service.database")}>
            <StatusMark
              tone={data.db === "ok" ? "running" : "error"}
              label={t(
                data.db === "ok"
                  ? "adminOverview.service.ok"
                  : "adminOverview.service.down",
              )}
            />
          </ServiceRow>
          <ServiceRow label={t("adminOverview.service.redis")}>
            <StatusMark
              tone={data.redis === "ok" ? "running" : "error"}
              label={t(
                data.redis === "ok"
                  ? "adminOverview.service.ok"
                  : "adminOverview.service.down",
              )}
            />
          </ServiceRow>
          <ServiceRow
            label={t("adminOverview.service.keyEncryption")}
            sub={
              data.key.configured ? (
                <KeyStatus status={data.key} onCopyPath={onCopyPath} />
              ) : null
            }
          >
            <StatusMark
              tone={data.key.configured ? "running" : "waiting"}
              label={t(
                data.key.configured
                  ? "adminOverview.service.configured"
                  : "adminOverview.service.notConfigured",
              )}
            />
          </ServiceRow>
          {data.old_keys > 0 ? (
            <ServiceRow label={t("adminOverview.service.oldKeys")}>
              <span className="text-muted-foreground">
                {t("adminOverview.service.oldKeysValue", {
                  count: data.old_keys,
                })}
              </span>
            </ServiceRow>
          ) : null}
          <ServiceRow label={t("adminOverview.service.github")}>
            <StatusMark
              tone={data.github ? "running" : "waiting"}
              label={t(
                data.github
                  ? "adminOverview.service.configured"
                  : "adminOverview.service.notConfigured",
              )}
            />
          </ServiceRow>
        </dl>
      )}
    </Panel>
  );
}

function RecentCard({
  data,
  error,
  loading,
  onRetry,
}: {
  data: RecentActionsResponse | null;
  error: unknown;
  loading: boolean;
  onRetry: () => void;
}) {
  const { t, i18n } = useTranslation();
  return (
    <Panel
      title={t("adminOverview.recent.title")}
      busy={loading}
      testId="overview-recent"
      action={
        <Link
          to="/admin/audit"
          className="rounded-sm text-xs font-medium text-primary-text outline-none hover:underline focus-visible:focus-outline"
        >
          {t("adminOverview.recent.viewAll")}
        </Link>
      }
    >
      {error ? (
        <CardLoadError
          error={error}
          what={t("adminOverview.loadFailed.recent")}
          onRetry={onRetry}
          retryDisabled={loading}
        />
      ) : !data ? (
        <RowsSkeleton rows={3} />
      ) : (
        <ul className="flex flex-col gap-0.5">
          {data.items.map((item) => (
            <li
              key={item.id}
              className="grid grid-cols-[110px_120px_minmax(0,1fr)] items-center gap-3 py-1.5 text-xs max-md:grid-cols-[minmax(0,1fr)_auto]"
            >
              <span className="text-muted-foreground max-md:order-2">
                {formatDateTime(item.created_at, i18n.language)}
              </span>
              <span className="truncate text-foreground max-md:hidden">
                {item.actor.name}
              </span>
              <span className="min-w-0 truncate text-foreground">
                {t(`adminAudit.actions.${item.action}`, {
                  defaultValue: item.action,
                })}
                <span className="text-muted-foreground">{SEP}</span>
                <span className="text-muted-foreground">
                  {item.action === "update_settings"
                    ? t(`adminSettings.sections.${sectionName(item)}`, {
                        defaultValue: sectionName(item),
                      })
                    : item.object.name}
                </span>
              </span>
            </li>
          ))}
        </ul>
      )}
    </Panel>
  );
}

function StatsTiles({
  data,
  error,
  loading,
  onRetry,
}: {
  data: OverviewStats | null;
  error: unknown;
  loading: boolean;
  onRetry: () => void;
}) {
  const { t } = useTranslation();
  return (
    <section
      data-testid="overview-stats"
      aria-busy={loading || undefined}
      className="min-w-0"
    >
      {error ? (
        <CardLoadError
          error={error}
          what={t("adminOverview.loadFailed.stats")}
          onRetry={onRetry}
          retryDisabled={loading}
        />
      ) : !data ? (
        <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
          <TileSkeletons />
        </div>
      ) : (
        <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
          <Metric
            testId="tile-accounts"
            icon={Users}
            label={t("adminOverview.tiles.accounts")}
            value={data.accounts.total}
            sub={t("adminOverview.tiles.accountsSub", {
              count: data.accounts.new_7d,
            })}
          />
          <Metric
            testId="tile-devices"
            icon={Monitor}
            label={t("adminOverview.tiles.devices")}
            value={data.devices.online}
            unit={`/ ${data.devices.total}`}
          />
          <Metric
            testId="tile-forwards"
            icon={ArrowRightLeft}
            label={t("adminOverview.tiles.forwards")}
            value={data.forwards}
          />
          <Metric
            testId="tile-banned"
            icon={Ban}
            label={t("adminOverview.tiles.banned")}
            value={data.banned}
          />
        </div>
      )}
    </section>
  );
}

export default function Overview() {
  const { t } = useTranslation();
  const stats = useAdminQuery(fetchOverviewStats, []);
  const versions = useAdminQuery(fetchOverviewVersions, []);
  const service = useAdminQuery(fetchOverviewService, []);
  const recent = useAdminQuery(fetchRecentActions, []);

  const copyPath = (path: string) => {
    void copyTextWithToast(path, {
      successTitle: t("adminOverview.service.pathCopied"),
    });
  };

  return (
    <AdminShell title={t("adminOverview.title")}>
      <div className="mx-auto w-full max-w-[1200px] space-y-4">
        <StatsTiles
          data={stats.data}
          error={stats.error}
          loading={stats.loading}
          onRetry={stats.reload}
        />

        <div className="grid items-start gap-4 lg:grid-cols-[minmax(0,1fr)_340px]">
          <div className="flex min-w-0 flex-col gap-4">
            <VersionCard
              data={versions.data}
              error={versions.error}
              loading={versions.loading}
              onRetry={versions.reload}
            />
            <RecentCard
              data={recent.data}
              error={recent.error}
              loading={recent.loading}
              onRetry={recent.reload}
            />
          </div>
          <ServiceCard
            data={service.data}
            error={service.error}
            loading={service.loading}
            onRetry={service.reload}
            onCopyPath={copyPath}
          />
        </div>
      </div>
    </AdminShell>
  );
}

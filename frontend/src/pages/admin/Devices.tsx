import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";
import {
  AlertCircle,
  Laptop,
  MoreVertical,
  SearchX,
  Server,
} from "lucide-react";
import { toast } from "sonner";

import {
  Alert,
  AlertDescription,
  Button,
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
  SearchInput,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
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
  Pagination,
  formatDate,
  formatDateTime,
  formatRelativeTime,
  useAdminQuery,
} from "@/components/admin";
import { CardLoadError, InlineEmpty, StatusMark } from "@/components/console";
import { useIsMobile } from "@/components/use-is-mobile";
import { ApiError } from "@/lib/api";
import { compareVersions } from "@/lib/agentredVersion";

import AdminShell from "./AdminShell";
import {
  fetchDevices,
  revokeDevice,
  type DeviceItem,
  type DeviceKind,
  type DeviceStatus,
  type DevicesResponse,
} from "./devices/api";

const PAGE_SIZE = 20;
const SEARCH_DEBOUNCE_MS = 250;
const ALL = "all";

/** 表头与正文的字阶（与账号、审计页同一套密度）。 */
const TH = "h-9 px-3 text-xs font-medium text-muted-foreground";
const TD = "px-3 py-2.5 text-xs text-foreground";

const KIND_LABELS: Record<DeviceKind, string> = {
  desktop: "adminDevices.kind.desktop",
  agentred: "adminDevices.kind.agentred",
};

function readKind(raw: string | null): DeviceKind | null {
  return raw === "desktop" || raw === "agentred" ? raw : null;
}

function readStatus(raw: string | null): DeviceStatus | null {
  return raw === "online" || raw === "offline" ? raw : null;
}

function readPage(raw: string | null): number {
  const page = Number(raw);
  return Number.isInteger(page) && page > 0 ? page : 1;
}

/** 版本分布按类型分开：选中一条时同时确定版本与它所属的类型。 */
function versionOptionValue(entry: { kind: DeviceKind; version: string }) {
  return `${entry.kind}@${entry.version}`;
}

function splitVersionOption(value: string): {
  kind: DeviceKind;
  version: string;
} | null {
  const at = value.indexOf("@");
  if (at <= 0) return null;
  const kind = readKind(value.slice(0, at));
  const version = value.slice(at + 1);
  return kind && version ? { kind, version } : null;
}

/** 旧版本只对可比较的发布版本成立：dev / nightly 与最新版未知都不标。 */
function isOutdated(device: DeviceItem, data: DevicesResponse): boolean {
  if (!data.latest.known) return false;
  const order = compareVersions(device.version, data.latest.version);
  return order !== null && order < 0;
}

function KindChip({ kind }: { kind: DeviceKind }) {
  const { t } = useTranslation();
  return (
    <span className="rounded-md bg-button-fill px-1.5 py-0.5 font-mono text-3xs font-medium text-muted-foreground">
      {t(KIND_LABELS[kind])}
    </span>
  );
}

function OutdatedTag() {
  const { t } = useTranslation();
  return (
    <span className="shrink-0 rounded-md bg-status-waiting-bg px-1.5 py-0.5 text-3xs font-medium text-status-waiting-text">
      {t("adminDevices.outdated")}
    </span>
  );
}

function DeviceIcon({ kind }: { kind: DeviceKind }) {
  const Icon = kind === "agentred" ? Server : Laptop;
  return (
    <Icon
      aria-hidden="true"
      className="size-4 shrink-0 text-decorative-foreground"
    />
  );
}

function LastSeen({ device }: { device: DeviceItem }) {
  const { t, i18n } = useTranslation();
  if (device.online) {
    return <span className="text-foreground">{t("adminDevices.now")}</span>;
  }
  return (
    <span
      title={formatDateTime(device.last_seen_at, i18n.language)}
      className="text-muted-foreground"
    >
      {formatRelativeTime(device.last_seen_at, i18n.language)}
    </span>
  );
}

function RowMenu({
  device,
  onRevoke,
}: {
  device: DeviceItem;
  onRevoke: (device: DeviceItem) => void;
}) {
  const { t } = useTranslation();
  return (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger asChild>
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={t("adminDevices.rowActions", { name: device.name })}
          data-testid={`device-menu-${device.id}`}
        >
          <MoreVertical className="size-4" aria-hidden="true" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="min-w-[160px]">
        <DropdownMenuItem
          variant="destructive"
          onSelect={() => onRevoke(device)}
          data-testid="device-revoke"
        >
          {t("adminDevices.revoke")}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function DevicesSkeleton() {
  return (
    <div
      aria-hidden="true"
      data-testid="devices-skeleton"
      className="flex flex-col gap-1"
    >
      {Array.from({ length: 8 }, (_, row) => (
        <div key={row} className="flex items-center gap-4 px-2 py-2.5">
          <Skeleton className="size-7 shrink-0 rounded-md" />
          <Skeleton className="h-3 w-36 shrink-0" />
          <Skeleton className="h-3 w-16 shrink-0" />
          <Skeleton className="h-3 w-20 shrink-0" />
          <Skeleton className="h-3 w-32 shrink-0" />
          <Skeleton className="h-3 w-16 shrink-0" />
          <Skeleton className="h-3 flex-1" />
          <Skeleton className="h-3 w-24 shrink-0" />
        </div>
      ))}
    </div>
  );
}

/**
 * 全站设备（规格「设备」）：筛选与页号都在地址栏，服务端分页；旧版本只在服务端
 * 知道最新发布、且这台设备的版本可比较并更旧时标注。撤销走确认框，成功后重新取
 * 这一页（设备可能已经从列表里消失）。
 */
export default function Devices() {
  const { t, i18n } = useTranslation();
  const isMobile = useIsMobile();
  const [params, setParams] = useSearchParams();
  const q = params.get("q") ?? "";
  const kind = readKind(params.get("kind"));
  const status = readStatus(params.get("status"));
  const version = params.get("version") ?? "";
  const page = readPage(params.get("page"));

  const setFilters = useCallback(
    (next: Record<string, string | null>) => {
      setParams(
        (prev) => {
          const merged = new URLSearchParams(prev);
          for (const [key, value] of Object.entries(next)) {
            if (value) merged.set(key, value);
            else merged.delete(key);
          }
          // 筛选变化回第一页；只有翻页本身才带着 page 来。
          if (!("page" in next)) merged.delete("page");
          return merged;
        },
        { replace: true },
      );
    },
    [setParams],
  );

  // 地址栏里的搜索词立刻更新；取数用的那一个等打字停下。
  const [settledSearch, setSettledSearch] = useState(q);
  useEffect(() => {
    const timer = setTimeout(() => setSettledSearch(q), SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [q]);

  const fetcher = useCallback(
    () =>
      fetchDevices({
        q: settledSearch,
        kind,
        status,
        version,
        page,
        pageSize: PAGE_SIZE,
      }),
    [settledSearch, kind, status, version, page],
  );
  const { data, error, loading, reload } = useAdminQuery<DevicesResponse>(
    fetcher,
    [fetcher],
  );

  const [revoke, setRevoke] = useState<DeviceItem | null>(null);
  const [revoking, setRevoking] = useState(false);
  const [revokeError, setRevokeError] = useState<string | null>(null);

  const openRevoke = useCallback((device: DeviceItem) => {
    setRevokeError(null);
    setRevoke(device);
  }, []);

  const closeRevoke = useCallback(() => {
    if (revoking) return;
    setRevoke(null);
    setRevokeError(null);
  }, [revoking]);

  const submitRevoke = async () => {
    if (!revoke) return;
    setRevoking(true);
    setRevokeError(null);
    try {
      await revokeDevice(revoke.id);
      toast.success(t("adminDevices.revoked", { name: revoke.name }));
      setRevoke(null);
      reload();
    } catch {
      setRevokeError(t("adminDevices.revokeFailed"));
    } finally {
      setRevoking(false);
    }
  };

  // 设备清单唯一的 400 是在线态筛选过宽：保留筛选栏，只提示收窄范围。
  const capError = error instanceof ApiError && error.status === 400;
  const items = data?.items ?? [];
  const versionValue = kind && version ? `${kind}@${version}` : ALL;

  const pager =
    data && items.length > 0 && !capError ? (
      <Pagination
        page={page}
        pageSize={PAGE_SIZE}
        total={data.total}
        onPage={(next) => setFilters({ page: next > 1 ? String(next) : null })}
      />
    ) : null;

  function renderTable() {
    return (
      <Table data-testid="admin-devices-table">
        <TableHeader>
          <TableRow>
            <TableHead className={TH}>
              {t("adminDevices.columns.device")}
            </TableHead>
            <TableHead className={TH}>
              {t("adminDevices.columns.kind")}
            </TableHead>
            <TableHead className={TH}>
              {t("adminDevices.columns.version")}
            </TableHead>
            <TableHead className={TH}>
              {t("adminDevices.columns.owner")}
            </TableHead>
            <TableHead className={TH}>
              {t("adminDevices.columns.status")}
            </TableHead>
            <TableHead className={TH}>
              {t("adminDevices.columns.lastSeen")}
            </TableHead>
            <TableHead className={TH}>
              {t("adminDevices.columns.created")}
            </TableHead>
            <TableHead className={cn(TH, "w-10")} />
          </TableRow>
        </TableHeader>
        <TableBody>
          {items.map((device) => (
            <TableRow key={device.id} data-testid={`device-row-${device.id}`}>
              <TableCell className={cn(TD, "max-w-[260px]")}>
                <span className="flex min-w-0 items-center gap-2.5">
                  <DeviceIcon kind={device.kind} />
                  <span className="flex min-w-0 flex-col">
                    <span className="truncate text-aux font-semibold text-foreground">
                      {device.name}
                    </span>
                    <span className="truncate text-2xs text-muted-foreground">
                      {device.platform}
                    </span>
                  </span>
                </span>
              </TableCell>
              <TableCell className={TD}>
                <KindChip kind={device.kind} />
              </TableCell>
              <TableCell className={TD}>
                <span className="flex items-center gap-2">
                  <span className="font-mono">{device.version}</span>
                  {data && isOutdated(device, data) ? <OutdatedTag /> : null}
                </span>
              </TableCell>
              <TableCell className={cn(TD, "max-w-[220px]")}>
                <AccountCell
                  name={device.owner.name}
                  email={device.owner.email}
                  to={`/admin/accounts/${device.owner.id}`}
                />
              </TableCell>
              <TableCell className={TD}>
                <StatusMark
                  tone={device.online ? "running" : "idle"}
                  label={t(
                    device.online
                      ? "adminDevices.status.online"
                      : "adminDevices.status.offline",
                  )}
                />
              </TableCell>
              <TableCell className={TD}>
                <LastSeen device={device} />
              </TableCell>
              <TableCell className={cn(TD, "text-muted-foreground")}>
                {formatDate(device.created_at, i18n.language)}
              </TableCell>
              <TableCell className="w-10 px-1 py-1 text-right">
                <RowMenu device={device} onRevoke={openRevoke} />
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
        data-testid="devices-mobile-list"
        className="flex flex-col gap-0.5 overflow-hidden rounded-lg"
      >
        {items.map((device) => (
          <li
            key={device.id}
            data-testid={`device-mobile-row-${device.id}`}
            className="flex min-h-[60px] items-start gap-3 bg-field-fill px-3.5 py-2.5"
          >
            <span className="mt-0.5 shrink-0">
              <DeviceIcon kind={device.kind} />
            </span>
            <div className="flex min-w-0 flex-1 flex-col gap-1">
              <div className="flex min-w-0 items-center gap-2">
                <span className="truncate text-aux font-semibold text-foreground">
                  {device.name}
                </span>
                <KindChip kind={device.kind} />
                <span className="flex-1" />
                <RowMenu device={device} onRevoke={openRevoke} />
              </div>
              <span className="truncate text-2xs text-muted-foreground">
                {device.platform}
              </span>
              <div className="flex flex-wrap items-center gap-2 text-2xs">
                <span className="font-mono text-foreground">
                  {device.version}
                </span>
                {data && isOutdated(device, data) ? <OutdatedTag /> : null}
                <StatusMark
                  tone={device.online ? "running" : "idle"}
                  label={t(
                    device.online
                      ? "adminDevices.status.online"
                      : "adminDevices.status.offline",
                  )}
                />
                <LastSeen device={device} />
              </div>
              <div className="min-w-0">
                <AccountCell
                  name={device.owner.name}
                  email={device.owner.email}
                  to={`/admin/accounts/${device.owner.id}`}
                />
              </div>
            </div>
          </li>
        ))}
      </ul>
    );
  }

  return (
    <AdminShell title={t("adminDevices.title")}>
      <div className="mx-auto flex w-full max-w-[1200px] flex-col gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <SearchInput
            value={q}
            onChange={(next) => setFilters({ q: next || null })}
            size="md"
            aria-label={t("adminDevices.search")}
            placeholder={t("adminDevices.search")}
            className="w-full md:w-72"
          />
          <div className="flex w-full gap-2 md:w-auto">
            <Select
              value={kind ?? ALL}
              onValueChange={(next) =>
                setFilters({
                  kind: next === ALL ? null : next,
                  // 版本分布按类型分开：换类型就清掉旧版本筛选。
                  version: null,
                })
              }
            >
              <SelectTrigger
                className="flex-1 md:w-36 md:flex-none"
                aria-label={t("adminDevices.filters.kind")}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={ALL}>
                  {t("adminDevices.filters.kindAll")}
                </SelectItem>
                <SelectItem value="desktop">
                  {t("adminDevices.kind.desktop")}
                </SelectItem>
                <SelectItem value="agentred">
                  {t("adminDevices.kind.agentred")}
                </SelectItem>
              </SelectContent>
            </Select>

            <Select
              value={status ?? ALL}
              onValueChange={(next) =>
                setFilters({ status: next === ALL ? null : next })
              }
            >
              <SelectTrigger
                className="flex-1 md:w-36 md:flex-none"
                aria-label={t("adminDevices.filters.status")}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={ALL}>
                  {t("adminDevices.filters.statusAll")}
                </SelectItem>
                <SelectItem value="online">
                  {t("adminDevices.status.online")}
                </SelectItem>
                <SelectItem value="offline">
                  {t("adminDevices.status.offline")}
                </SelectItem>
              </SelectContent>
            </Select>

            <Select
              value={versionValue}
              onValueChange={(next) => {
                if (next === ALL) {
                  setFilters({ version: null });
                  return;
                }
                const selected = splitVersionOption(next);
                if (selected) setFilters(selected);
              }}
            >
              <SelectTrigger
                className="flex-1 md:w-44 md:flex-none"
                aria-label={t("adminDevices.filters.version")}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={ALL}>
                  {t("adminDevices.filters.versionAll")}
                </SelectItem>
                {(data?.versions ?? []).map((entry) => (
                  <SelectItem
                    key={versionOptionValue(entry)}
                    value={versionOptionValue(entry)}
                  >
                    {t(KIND_LABELS[entry.kind])} {entry.version}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
        </div>

        {capError ? (
          <Alert variant="destructive" data-testid="devices-too-wide">
            <AlertCircle aria-hidden="true" />
            <AlertDescription>
              {t("adminDevices.filterTooWide")}
            </AlertDescription>
          </Alert>
        ) : error ? (
          <CardLoadError
            error={error}
            what={t("adminDevices.loadFailed")}
            onRetry={reload}
            retryDisabled={loading}
          />
        ) : null}

        <div aria-busy={loading || undefined}>
          {!data && !error ? <DevicesSkeleton /> : null}

          {data && items.length === 0 && !capError ? (
            <InlineEmpty
              icon={SearchX}
              testId="devices-empty"
              className="m-0"
              title={t("adminDevices.empty.title")}
              action={
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() =>
                    setParams(new URLSearchParams(), { replace: true })
                  }
                >
                  {t("adminDevices.empty.clear")}
                </Button>
              }
            />
          ) : null}

          {items.length > 0 && !capError
            ? isMobile
              ? renderMobileList()
              : renderTable()
            : null}
        </div>

        {pager}

        <DialogShell
          open={revoke !== null}
          onOpenChange={(next) => (next ? undefined : closeRevoke())}
          size="sm"
          danger
          busy={revoking}
        >
          <DialogShellHeader
            title={
              revoke ? t("adminDevices.revokeTitle", { name: revoke.name }) : ""
            }
            danger
            onClose={closeRevoke}
            busy={revoking}
          />
          <DialogShellBody>
            <p className="text-aux leading-relaxed text-muted-foreground">
              {t("adminDevices.revokeBody", {
                owner: revoke?.owner.email ?? "",
              })}
            </p>
          </DialogShellBody>
          <DialogShellFooter error={revokeError}>
            <Button variant="outline" disabled={revoking} onClick={closeRevoke}>
              {t("common.cancel")}
            </Button>
            <DialogShellSubmit
              variant="destructive"
              busy={revoking}
              onClick={submitRevoke}
              data-testid="device-revoke-confirm"
            >
              {t("adminDevices.revokeConfirm")}
            </DialogShellSubmit>
          </DialogShellFooter>
        </DialogShell>
      </div>
    </AdminShell>
  );
}

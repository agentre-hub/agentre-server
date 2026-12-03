import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { ChevronRight, SearchX } from "lucide-react";

import {
  Button,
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
  formatBytes,
  formatDate,
  formatDateTime,
  formatRelativeTime,
  useAdminQuery,
} from "@/components/admin";
import { CardLoadError, InlineEmpty, StatusMark } from "@/components/console";
import { useIsMobile } from "@/components/use-is-mobile";

import {
  fetchAccounts,
  type AccountLastOnline,
  type AccountsResponse,
} from "./api";

const PAGE_SIZE = 20;
const SEARCH_DEBOUNCE_MS = 250;
const ALL = "all";

/** 表头与正文的字阶（与审计页同一套密度）。 */
const TH = "h-9 px-3 text-xs font-medium text-muted-foreground";
const TD = "px-3 py-2.5 text-xs text-foreground";

type StatusFilter = "active" | "banned" | null;
type RoleFilter = "admin" | null;

function readStatus(raw: string | null): StatusFilter {
  return raw === "active" || raw === "banned" ? raw : null;
}

function readRole(raw: string | null): RoleFilter {
  return raw === "admin" ? "admin" : null;
}

function readPage(raw: string | null): number {
  const page = Number(raw);
  return Number.isInteger(page) && page > 0 ? page : 1;
}

/** 「设备最后在线」（规格决策 16）：在线、相对时间、没有设备三种说法。 */
function LastOnline({ value }: { value: AccountLastOnline }) {
  const { t, i18n } = useTranslation();
  if (value.online) {
    return (
      <span className="inline-flex items-center gap-1.5 text-foreground">
        <span
          aria-hidden="true"
          className="size-1.5 shrink-0 rounded-full bg-status-running"
        />
        {t("adminAccounts.online")}
      </span>
    );
  }
  if (value.at === null) {
    return (
      <span className="text-muted-foreground">
        {t("adminAccounts.noDevice")}
      </span>
    );
  }
  return (
    <span
      title={formatDateTime(value.at, i18n.language)}
      className="text-muted-foreground"
    >
      {formatRelativeTime(value.at, i18n.language)}
    </span>
  );
}

function StatusCell({ status }: { status: "active" | "banned" }) {
  const { t } = useTranslation();
  return (
    <StatusMark
      tone={status === "banned" ? "error" : "running"}
      label={t(
        status === "banned"
          ? "adminAccounts.status.banned"
          : "adminAccounts.status.active",
      )}
    />
  );
}

function RoleCell({ admin }: { admin: boolean }) {
  const { t } = useTranslation();
  if (!admin) return null;
  return (
    <span className="rounded-md bg-primary-soft px-1.5 py-0.5 text-2xs font-semibold text-primary-text">
      {t("adminAccounts.role.admin")}
    </span>
  );
}

function AccountsSkeleton() {
  return (
    <div
      aria-hidden="true"
      data-testid="accounts-skeleton"
      className="flex flex-col gap-1"
    >
      {Array.from({ length: 8 }, (_, row) => (
        <div key={row} className="flex items-center gap-4 px-2 py-2.5">
          <Skeleton className="size-7 shrink-0 rounded-full" />
          <Skeleton className="h-3 w-36 shrink-0" />
          <Skeleton className="h-3 w-16 shrink-0" />
          <Skeleton className="h-3 w-20 shrink-0" />
          <Skeleton className="h-3 w-12 shrink-0" />
          <Skeleton className="h-3 flex-1" />
          <Skeleton className="h-3 w-24 shrink-0" />
        </div>
      ))}
    </div>
  );
}

/** 账号列表：筛选与页号都在地址栏，分页、空态、失败与窄宽度收列都由这里管。 */
export default function AccountsList({
  selectedId,
}: {
  /** 详情打开的那一个（桌面右侧面板）；此刻只用于高亮与收起次要列。 */
  selectedId: number | null;
}) {
  const { t, i18n } = useTranslation();
  const isMobile = useIsMobile();
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const q = params.get("q") ?? "";
  const status = readStatus(params.get("status"));
  const role = readRole(params.get("role"));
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
      fetchAccounts({
        q: settledSearch,
        status,
        role,
        page,
        pageSize: PAGE_SIZE,
      }),
    [settledSearch, status, role, page],
  );
  const { data, error, loading, reload } = useAdminQuery<AccountsResponse>(
    fetcher,
    [fetcher],
  );

  const search = params.toString() ? `?${params.toString()}` : "";
  const openAccount = useCallback(
    (id: number) => navigate(`/admin/accounts/${id}${search}`),
    [navigate, search],
  );

  const compact = selectedId !== null || isMobile;
  const items = data?.items ?? [];

  const pager =
    data && items.length > 0 ? (
      <Pagination
        page={page}
        pageSize={PAGE_SIZE}
        total={data.total}
        onPage={(next) => setFilters({ page: next > 1 ? String(next) : null })}
      />
    ) : null;

  function renderTable() {
    return (
      <Table data-testid="admin-accounts-table">
        <TableHeader>
          <TableRow>
            <TableHead className={TH}>
              {t("adminAccounts.columns.account")}
            </TableHead>
            <TableHead className={TH}>
              {t("adminAccounts.columns.status")}
            </TableHead>
            <TableHead className={TH}>
              {t("adminAccounts.columns.role")}
            </TableHead>
            <TableHead className={cn(TH, "text-right")}>
              {t("adminAccounts.columns.devices")}
            </TableHead>
            {compact ? null : (
              <TableHead className={cn(TH, "text-right")}>
                {t("adminAccounts.columns.storage")}
              </TableHead>
            )}
            <TableHead className={TH}>
              {t("adminAccounts.columns.lastOnline")}
            </TableHead>
            {compact ? null : (
              <TableHead className={TH}>
                {t("adminAccounts.columns.created")}
              </TableHead>
            )}
          </TableRow>
        </TableHeader>
        <TableBody>
          {items.map((a) => {
            const selected = a.id === selectedId;
            return (
              <TableRow
                key={a.id}
                data-testid={`account-row-${a.id}`}
                data-state={selected ? "selected" : undefined}
                tabIndex={0}
                className="cursor-pointer outline-none focus-visible:focus-outline"
                onClick={() => openAccount(a.id)}
                onKeyDown={(event) => {
                  if (event.key !== "Enter") return;
                  event.preventDefault();
                  openAccount(a.id);
                }}
              >
                <TableCell
                  className={cn(
                    TD,
                    compact ? "max-w-[260px]" : "max-w-[320px]",
                  )}
                >
                  <AccountCell
                    name={a.name}
                    email={a.email}
                    avatarUrl={a.avatar_url}
                    self={a.self}
                  />
                </TableCell>
                <TableCell className={TD}>
                  <StatusCell status={a.status} />
                </TableCell>
                <TableCell className={TD}>
                  <RoleCell admin={a.is_admin} />
                </TableCell>
                <TableCell className={cn(TD, "text-right tabular-nums")}>
                  {a.device_count}
                </TableCell>
                {compact ? null : (
                  <TableCell className={cn(TD, "text-right tabular-nums")}>
                    {formatBytes(a.storage_bytes)}
                  </TableCell>
                )}
                <TableCell className={cn(TD, "text-muted-foreground")}>
                  <LastOnline value={a.last_online} />
                </TableCell>
                {compact ? null : (
                  <TableCell className={cn(TD, "text-muted-foreground")}>
                    {formatDate(a.created_at, i18n.language)}
                  </TableCell>
                )}
              </TableRow>
            );
          })}
        </TableBody>
      </Table>
    );
  }

  function renderMobileList() {
    return (
      <ul
        data-testid="accounts-mobile-list"
        className="flex flex-col gap-0.5 overflow-hidden rounded-lg"
      >
        {items.map((a) => (
          <li key={a.id}>
            <Link
              to={`/admin/accounts/${a.id}${search}`}
              data-testid={`account-mobile-row-${a.id}`}
              className="flex min-h-[60px] items-center gap-3 bg-field-fill px-3.5 py-2.5 outline-none hover:bg-field-fill-hover focus-visible:focus-outline-inset"
            >
              <span className="flex min-w-0 flex-1">
                <AccountCell
                  name={a.name}
                  email={a.email}
                  avatarUrl={a.avatar_url}
                  self={a.self}
                />
              </span>
              <span className="flex shrink-0 flex-col items-end gap-1">
                <StatusCell status={a.status} />
                <span className="text-2xs text-muted-foreground">
                  <LastOnline value={a.last_online} />
                </span>
              </span>
              <ChevronRight
                aria-hidden="true"
                className="size-4 shrink-0 text-muted-foreground"
              />
            </Link>
          </li>
        ))}
      </ul>
    );
  }

  return (
    <div className="mx-auto flex w-full max-w-[1200px] flex-col gap-3">
      <div className="flex flex-wrap items-center gap-2">
        <SearchInput
          value={q}
          onChange={(next) => setFilters({ q: next || null })}
          size="md"
          aria-label={t("adminAccounts.search")}
          placeholder={t("adminAccounts.search")}
          className="w-full md:w-72"
        />
        <div className="flex w-full gap-2 md:w-auto">
          <Select
            value={status ?? ALL}
            onValueChange={(next) =>
              setFilters({ status: next === ALL ? null : next })
            }
          >
            <SelectTrigger
              className="flex-1 md:w-36 md:flex-none"
              aria-label={t("adminAccounts.filters.status")}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={ALL}>
                {t("adminAccounts.filters.statusAll")}
              </SelectItem>
              <SelectItem value="active">
                {t("adminAccounts.status.active")}
              </SelectItem>
              <SelectItem value="banned">
                {t("adminAccounts.status.banned")}
              </SelectItem>
            </SelectContent>
          </Select>

          <Select
            value={role ?? ALL}
            onValueChange={(next) =>
              setFilters({ role: next === ALL ? null : next })
            }
          >
            <SelectTrigger
              className="flex-1 md:w-36 md:flex-none"
              aria-label={t("adminAccounts.filters.role")}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={ALL}>
                {t("adminAccounts.filters.roleAll")}
              </SelectItem>
              <SelectItem value="admin">
                {t("adminAccounts.role.admin")}
              </SelectItem>
            </SelectContent>
          </Select>
        </div>
      </div>

      {error ? (
        <CardLoadError
          error={error}
          what={t("adminAccounts.loadFailed")}
          onRetry={reload}
          retryDisabled={loading}
        />
      ) : null}

      <div aria-busy={loading || undefined}>
        {!data && !error ? <AccountsSkeleton /> : null}

        {data && items.length === 0 ? (
          <InlineEmpty
            icon={SearchX}
            testId="accounts-empty"
            className="m-0"
            title={t("adminAccounts.empty.title")}
            action={
              <Button
                variant="outline"
                size="sm"
                onClick={() =>
                  setParams(new URLSearchParams(), { replace: true })
                }
              >
                {t("adminAccounts.empty.clear")}
              </Button>
            }
          />
        ) : null}

        {items.length > 0
          ? isMobile
            ? renderMobileList()
            : renderTable()
          : null}
      </div>

      {pager}
    </div>
  );
}

import { Fragment, useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";
import {
  ArrowRight,
  ChevronDown,
  ChevronRight,
  ScrollText,
} from "lucide-react";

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
  formatDateTime,
  useAdminQuery,
} from "@/components/admin";
import { CardLoadError, EmptyState } from "@/components/console";
import { useIsMobile } from "@/components/use-is-mobile";
import { adminGet } from "@/lib/adminApi";

import AdminShell from "./AdminShell";
import {
  ModelDetailRows,
  readModelDetail,
  type ModelDetail,
} from "./auditModel";
import { auditObjectLabel } from "./auditObject";

/**
 * 审计日志（规格「审计日志」）：服务端筛选 + 分页，按时间倒序；带详情的行可以展开
 * 看「改前 → 改后」或封禁原因。
 *
 * 筛选条件放在地址栏（`?actor=&action=&range=&q=&page=`），刷新与后退都能回到同一份
 * 列表；任何筛选变化都把位置退回第一页——停在第 4 页看新条件多半是一条空列表。
 * 对象搜索立即写进地址栏，但只有打字停下之后才重取，不为每个字符问一次服务端。
 *
 * 详情里的设置项名称与分节属于设置页的语言模块（`adminSettings`）：本页只拿字段名
 * 与分节名去解，解不出来就原样显示字段名，不在这里另抄一份标签。
 */

const PAGE_SIZE = 20;
const SEARCH_DEBOUNCE_MS = 250;
const DAY_MS = 86_400_000;
const ALL = "all";
/** 封禁详情里原因那个字段的名字（不是语言包键）。 */
const REASON_FIELD = "reason";

const RANGES = ["7", "30", "90", "all"] as const;
type RangeKey = (typeof RANGES)[number];
// 与评审原型一致：默认只看近 30 天，更早的记录靠切范围。
const DEFAULT_RANGE: RangeKey = "30";
const RANGE_LABELS: Record<RangeKey, string> = {
  "7": "adminAudit.filter.rangeValues.7",
  "30": "adminAudit.filter.rangeValues.30",
  "90": "adminAudit.filter.rangeValues.90",
  all: "adminAudit.filter.rangeValues.all",
};

const ACTIONS = [
  "ban",
  "unban",
  "delete_account",
  "grant_admin",
  "revoke_admin",
  "sign_out_all",
  "revoke_device",
  "end_session",
  "revoke_token",
  "close_forward",
  "update_settings",
  "add_model",
  "reprice_model",
  "correct_model_price",
  "change_model_context",
  "restore_model",
  "delete_model",
] as const;
type AuditAction = (typeof ACTIONS)[number];
const ACTION_LABELS: Record<AuditAction, string> = {
  ban: "adminAudit.actions.ban",
  unban: "adminAudit.actions.unban",
  delete_account: "adminAudit.actions.delete_account",
  grant_admin: "adminAudit.actions.grant_admin",
  revoke_admin: "adminAudit.actions.revoke_admin",
  sign_out_all: "adminAudit.actions.sign_out_all",
  revoke_device: "adminAudit.actions.revoke_device",
  end_session: "adminAudit.actions.end_session",
  revoke_token: "adminAudit.actions.revoke_token",
  close_forward: "adminAudit.actions.close_forward",
  update_settings: "adminAudit.actions.update_settings",
  add_model: "adminAudit.actions.add_model",
  reprice_model: "adminAudit.actions.reprice_model",
  correct_model_price: "adminAudit.actions.correct_model_price",
  change_model_context: "adminAudit.actions.change_model_context",
  restore_model: "adminAudit.actions.restore_model",
  delete_model: "adminAudit.actions.delete_model",
};

/** 手机上时间与操作者之间的连接符：代码拼的，不是译文的一部分。 */
const META_SEP = " · ";

/** 破坏性操作：封禁、删除账号与删除模型用 destructive 字色，其余保持正常字色。 */
const DESTRUCTIVE = new Set<string>(["ban", "delete_account", "delete_model"]);

interface AuditActorRef {
  id: number;
  name: string;
  email: string;
}

interface AuditObject {
  type: string;
  id: string;
  name: string;
}

interface AuditEntry {
  id: number;
  created_at: number;
  actor: AuditActorRef;
  action: string;
  object: AuditObject;
  ip: string;
  detail: unknown;
}

interface AuditResponse {
  items: AuditEntry[];
  total: number;
  actors: { id: number; name: string }[];
}

interface SettingsChange {
  field: string;
  before: unknown;
  after: unknown;
}

interface AuditDetail {
  reason: string | undefined;
  changes: SettingsChange[];
  /** 模型资料的改动；别的操作没有。 */
  model: ModelDetail | undefined;
}

const EMPTY_DETAIL: AuditDetail = {
  reason: undefined,
  changes: [],
  model: undefined,
};

/** 详情是服务端原样存下的 JSON：能认多少认多少，不认识的形状当作没有。 */
function readDetail(raw: unknown): AuditDetail {
  if (!raw || typeof raw !== "object" || Array.isArray(raw))
    return EMPTY_DETAIL;
  const record = raw as Record<string, unknown>;
  const changes: SettingsChange[] = Array.isArray(record.changes)
    ? record.changes.flatMap((change) => {
        if (!change || typeof change !== "object") return [];
        const item = change as Record<string, unknown>;
        if (typeof item.field !== "string") return [];
        return [{ field: item.field, before: item.before, after: item.after }];
      })
    : [];
  return {
    reason: typeof record.reason === "string" ? record.reason : undefined,
    changes,
    model: readModelDetail(record),
  };
}

function hasDetail(detail: AuditDetail): boolean {
  return (
    detail.changes.length > 0 ||
    detail.reason !== undefined ||
    detail.model !== undefined
  );
}

/** 时长类字段（秒）：名字以 `_ttl` 结尾，或者就是轮询间隔。 */
function isDurationField(field: string): boolean {
  return field.endsWith("_ttl") || field.endsWith("poll_interval");
}

type Unit = NonNullable<Intl.NumberFormatOptions["unit"]>;

/** 秒数按界面语言换成读得懂的单位：整天说天，整小时说小时，再退到分钟、秒。 */
function formatSeconds(seconds: number, locale: string): string {
  const steps: [number, Unit][] = [
    [86_400, "day"],
    [3_600, "hour"],
    [60, "minute"],
  ];
  const fmt = (value: number, unit: Unit) =>
    new Intl.NumberFormat(locale, {
      style: "unit",
      unit,
      unitDisplay: "long",
    }).format(value);
  for (const [size, unit] of steps) {
    if (seconds >= size && seconds % size === 0)
      return fmt(seconds / size, unit);
  }
  return fmt(seconds, "second");
}

/** 详情里的一个值：时长换单位，布尔值说开/关，列表并列，空值说「空」。 */
function useValueText() {
  const { t, i18n } = useTranslation();
  return useCallback(
    (field: string, value: unknown) => {
      const empty = t("adminAudit.detail.empty");
      if (value === null || value === undefined) return empty;
      if (typeof value === "boolean") {
        return t(value ? "adminAudit.detail.on" : "adminAudit.detail.off");
      }
      if (typeof value === "number") {
        return isDurationField(field)
          ? formatSeconds(value, i18n.language)
          : String(value);
      }
      if (Array.isArray(value)) {
        const parts = value
          .map((item) => (typeof item === "string" ? item : String(item)))
          .filter((item) => item !== "");
        return parts.length > 0
          ? parts.join(t("adminAudit.detail.listSeparator"))
          : empty;
      }
      const text = String(value);
      return text === "" ? empty : text;
    },
    [t, i18n.language],
  );
}

/** 展开后的那一格：设置项逐条「改前 → 改后」，封禁是原因原文；手机上再加一行 IP。 */
function DetailBody({ detail, ip }: { detail: AuditDetail; ip?: string }) {
  const { t } = useTranslation();
  const valueText = useValueText();
  return (
    <dl className="grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)] gap-x-4 gap-y-1.5 text-xs md:grid-cols-[minmax(0,180px)_minmax(0,1fr)] md:gap-x-6">
      {detail.model ? (
        <ModelDetailRows detail={detail.model} />
      ) : detail.changes.length > 0 ? (
        detail.changes.map((change, index) => (
          <Fragment key={`${change.field}-${index}`}>
            <dt className="text-muted-foreground">
              {t(`adminSettings.fields.${change.field}`, {
                defaultValue: change.field,
              })}
            </dt>
            <dd className="flex min-w-0 flex-wrap items-center gap-2">
              <span className="font-mono text-muted-foreground line-through">
                {valueText(change.field, change.before)}
              </span>
              <ArrowRight
                className="size-3 shrink-0 text-decorative-foreground"
                aria-hidden="true"
              />
              <span className="sr-only">{t("adminAudit.detail.changeTo")}</span>
              <span className="font-mono text-foreground">
                {valueText(change.field, change.after)}
              </span>
            </dd>
          </Fragment>
        ))
      ) : detail.reason !== undefined ? (
        <>
          <dt className="text-muted-foreground">
            {t("adminAudit.detail.reason")}
          </dt>
          <dd className="break-words whitespace-pre-wrap text-foreground">
            {valueText(REASON_FIELD, detail.reason)}
          </dd>
        </>
      ) : null}
      {ip ? (
        <>
          <dt className="text-muted-foreground">
            {t("adminAudit.columns.ip")}
          </dt>
          <dd className="font-mono text-2xs text-muted-foreground">{ip}</dd>
        </>
      ) : null}
    </dl>
  );
}

/** 操作名：破坏性的用 destructive 字色；认不出的（服务端先上线了新动作）原样显示。 */
function ActionLabel({ action }: { action: string }) {
  const { t } = useTranslation();
  const labelKey = (ACTION_LABELS as Record<string, string>)[action];
  return (
    <span
      className={cn(
        "font-medium",
        DESTRUCTIVE.has(action) ? "text-destructive-text" : "text-foreground",
      )}
    >
      {labelKey ? t(labelKey) : action}
    </span>
  );
}

/** 表头单元格与普通单元格的字阶（表头 12px muted，正文 12px）。 */
const TH = "h-9 px-3 text-xs font-medium text-muted-foreground";
const TD = "px-3 py-2.5 text-xs text-foreground";

/** 首屏骨架：按真实行的形状摆（展开钮 + 时间 + 操作者 + 操作 + 对象 + IP；手机是两行）。 */
function AuditSkeleton({ mobile }: { mobile: boolean }) {
  if (mobile) {
    return (
      <div aria-hidden="true" className="flex flex-col gap-0.5">
        {Array.from({ length: 8 }, (_, row) => (
          <div
            key={row}
            className="flex min-h-[60px] flex-col justify-center gap-2 bg-field-fill px-3.5"
          >
            <Skeleton className="h-3 w-40" />
            <Skeleton className="h-3 w-56" />
          </div>
        ))}
      </div>
    );
  }
  return (
    <div aria-hidden="true" className="flex flex-col gap-1">
      {Array.from({ length: 8 }, (_, row) => (
        <div key={row} className="flex items-center gap-4 px-2 py-2.5">
          <Skeleton className="size-6 shrink-0 rounded-md" />
          <Skeleton className="h-3 w-28 shrink-0" />
          <Skeleton className="h-3 w-36 shrink-0" />
          <Skeleton className="h-3 w-20 shrink-0" />
          <Skeleton className="h-3 flex-1" />
          <Skeleton className="h-3 w-24 shrink-0" />
        </div>
      ))}
    </div>
  );
}

function AuditRow({
  item,
  open,
  onToggle,
}: {
  item: AuditEntry;
  open: boolean;
  onToggle: (id: number) => void;
}) {
  const { t, i18n } = useTranslation();
  const detail = readDetail(item.detail);
  const expandable = hasDetail(detail);
  const object = auditObjectLabel(t, item);

  return (
    <>
      <TableRow data-testid={`audit-row-${item.id}`}>
        <TableCell className="w-9 px-2">
          {expandable ? (
            <Button
              variant="ghost"
              size="icon-sm"
              aria-expanded={open}
              aria-label={t(
                open
                  ? "adminAudit.detail.collapse"
                  : "adminAudit.detail.expand",
              )}
              data-testid={`audit-expand-${item.id}`}
              onClick={() => onToggle(item.id)}
            >
              {open ? (
                <ChevronDown aria-hidden="true" />
              ) : (
                <ChevronRight aria-hidden="true" />
              )}
            </Button>
          ) : null}
        </TableCell>
        <TableCell className={cn(TD, "text-muted-foreground")}>
          {formatDateTime(item.created_at, i18n.language)}
        </TableCell>
        <TableCell className={TD}>
          <AccountCell name={item.actor.name} email={item.actor.email} />
        </TableCell>
        <TableCell className={TD}>
          <ActionLabel action={item.action} />
        </TableCell>
        <TableCell className={TD}>{object}</TableCell>
        <TableCell
          className={cn(TD, "font-mono text-2xs text-muted-foreground")}
        >
          {item.ip}
        </TableCell>
      </TableRow>
      {open && expandable ? (
        <TableRow
          data-testid={`audit-detail-${item.id}`}
          className="hover:bg-transparent"
        >
          <TableCell colSpan={6} className="px-3 pt-0 pb-3 whitespace-normal">
            <div className="ml-8 rounded-md bg-field-fill px-4 py-3">
              <DetailBody detail={detail} />
            </div>
          </TableCell>
        </TableRow>
      ) : null}
    </>
  );
}

/**
 * 手机上的一条：做了什么 · 对谁，下面是时间 · 操作者。有详情的整行可点、就地展开，IP 也
 * 放进去；没有详情的就是一行字，不画箭头。
 */
function AuditCard({
  item,
  open,
  onToggle,
}: {
  item: AuditEntry;
  open: boolean;
  onToggle: (id: number) => void;
}) {
  const { t, i18n } = useTranslation();
  const detail = readDetail(item.detail);
  const expandable = hasDetail(detail);
  const summary = (
    <>
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="flex min-w-0 items-baseline gap-2 text-aux">
          <span className="shrink-0">
            <ActionLabel action={item.action} />
          </span>
          <span className="min-w-0 truncate text-foreground">
            {auditObjectLabel(t, item)}
          </span>
        </span>
        <span className="truncate text-2xs text-muted-foreground">
          {[formatDateTime(item.created_at, i18n.language), item.actor.name]
            .filter(Boolean)
            .join(META_SEP)}
        </span>
      </span>
      {expandable ? (
        <ChevronDown
          className={cn(
            "size-4 shrink-0 text-muted-foreground transition-transform",
            open && "rotate-180",
          )}
          aria-hidden="true"
        />
      ) : null}
    </>
  );
  const row = "flex min-h-11 w-full items-center gap-3 px-3.5 py-2.5 text-left";
  return (
    <li data-testid={`audit-row-${item.id}`} className="bg-field-fill">
      {expandable ? (
        <button
          type="button"
          aria-expanded={open}
          onClick={() => onToggle(item.id)}
          className={cn(row, "outline-none focus-visible:focus-outline-inset")}
        >
          {summary}
        </button>
      ) : (
        <div className={row}>{summary}</div>
      )}
      {open && expandable ? (
        <div className="px-3.5 pb-3">
          <DetailBody detail={detail} ip={item.ip} />
        </div>
      ) : null}
    </li>
  );
}

function readRange(raw: string | null): RangeKey {
  return RANGES.includes(raw as RangeKey) ? (raw as RangeKey) : DEFAULT_RANGE;
}

function readPage(raw: string | null): number {
  const page = Number(raw);
  return Number.isInteger(page) && page > 0 ? page : 1;
}

export default function Audit() {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  const [params, setParams] = useSearchParams();

  const actor = params.get("actor") ?? "";
  const action = params.get("action") ?? "";
  const range = readRange(params.get("range"));
  const q = params.get("q") ?? "";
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

  // 地址栏里的搜索词是立刻更新的（可刷新、可后退），取数用的那一个等打字停下。
  const [settledSearch, setSettledSearch] = useState(q);
  useEffect(() => {
    const timer = setTimeout(() => setSettledSearch(q), SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [q]);

  const fetcher = useCallback(
    () =>
      adminGet<AuditResponse>("/audit", {
        actor_id: actor || undefined,
        action: action || undefined,
        since_ms:
          range === ALL ? undefined : Date.now() - Number(range) * DAY_MS,
        q: settledSearch || undefined,
        page,
        page_size: PAGE_SIZE,
      }),
    [actor, action, range, settledSearch, page],
  );
  const { data, error, loading, reload } = useAdminQuery(fetcher, [fetcher]);

  const [expanded, setExpanded] = useState<ReadonlySet<number>>(
    () => new Set(),
  );
  const toggle = useCallback((id: number) => {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  const items = data?.items ?? [];

  return (
    <AdminShell title={t("adminAudit.title")}>
      <div className="mx-auto flex w-full max-w-[1200px] flex-col gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <Select
            value={actor || ALL}
            onValueChange={(next) =>
              setFilters({ actor: next === ALL ? null : next })
            }
          >
            <SelectTrigger
              className="w-40"
              aria-label={t("adminAudit.filter.actor")}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={ALL}>
                {t("adminAudit.filter.actorAll")}
              </SelectItem>
              {(data?.actors ?? []).map((option) => (
                <SelectItem key={option.id} value={String(option.id)}>
                  {option.name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>

          <Select
            value={action || ALL}
            onValueChange={(next) =>
              setFilters({ action: next === ALL ? null : next })
            }
          >
            <SelectTrigger
              className="w-40"
              aria-label={t("adminAudit.filter.action")}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={ALL}>
                {t("adminAudit.filter.actionAll")}
              </SelectItem>
              {ACTIONS.map((option) => (
                <SelectItem key={option} value={option}>
                  {t(ACTION_LABELS[option])}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>

          <Select
            value={range}
            onValueChange={(next) =>
              setFilters({ range: next === DEFAULT_RANGE ? null : next })
            }
          >
            <SelectTrigger
              className="w-36"
              aria-label={t("adminAudit.filter.range")}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {RANGES.map((option) => (
                <SelectItem key={option} value={option}>
                  {t(RANGE_LABELS[option])}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>

          <SearchInput
            value={q}
            onChange={(next) => setFilters({ q: next || null })}
            size="md"
            aria-label={t("adminAudit.filter.search")}
            placeholder={t("adminAudit.filter.search")}
            className="w-full sm:w-64"
          />
        </div>

        {error ? (
          <CardLoadError
            error={error}
            what={t("adminAudit.loadFailed")}
            onRetry={reload}
            retryDisabled={loading}
          />
        ) : null}

        <div aria-busy={loading || undefined}>
          {!data && !error ? <AuditSkeleton mobile={isMobile} /> : null}

          {data && items.length === 0 ? (
            <EmptyState
              icon={ScrollText}
              title={t("adminAudit.empty.title")}
              body={t("adminAudit.empty.body")}
              testId="admin-audit-empty"
            />
          ) : null}

          {items.length > 0 && isMobile ? (
            <ul
              data-testid="admin-audit-mobile-list"
              className="flex flex-col gap-0.5 overflow-hidden rounded-lg"
            >
              {items.map((item) => (
                <AuditCard
                  key={item.id}
                  item={item}
                  open={expanded.has(item.id)}
                  onToggle={toggle}
                />
              ))}
            </ul>
          ) : null}

          {items.length > 0 && !isMobile ? (
            <Table data-testid="admin-audit-table">
              <TableHeader>
                <TableRow>
                  <TableHead className={cn(TH, "w-9 px-2")} />
                  <TableHead className={TH}>
                    {t("adminAudit.columns.time")}
                  </TableHead>
                  <TableHead className={TH}>
                    {t("adminAudit.columns.actor")}
                  </TableHead>
                  <TableHead className={TH}>
                    {t("adminAudit.columns.action")}
                  </TableHead>
                  <TableHead className={TH}>
                    {t("adminAudit.columns.object")}
                  </TableHead>
                  <TableHead className={TH}>
                    {t("adminAudit.columns.ip")}
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {items.map((item) => (
                  <AuditRow
                    key={item.id}
                    item={item}
                    open={expanded.has(item.id)}
                    onToggle={toggle}
                  />
                ))}
              </TableBody>
            </Table>
          ) : null}
        </div>

        {data && data.total > 0 ? (
          <Pagination
            page={page}
            pageSize={PAGE_SIZE}
            total={data.total}
            onPage={(next) =>
              setFilters({ page: next > 1 ? String(next) : null })
            }
          />
        ) : null}
      </div>
    </AdminShell>
  );
}

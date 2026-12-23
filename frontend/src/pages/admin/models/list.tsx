/**
 * 模型与系列的列表：桌面是表格，展开的价格记录与各列对齐；手机每项一块。
 * 次序与每条记录的状态照服务端给的。
 */
import { useTranslation } from "react-i18next";
import { ChevronDown, ChevronRight } from "lucide-react";

import {
  Button,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
  cn,
} from "@agentre-hub/agentre-ui";

import {
  CELL_LABELS,
  PRICE_CELLS,
  type ModelItem,
  type ModelPrice,
} from "./api";
import { EMPTY_CELL, contextText, priceText } from "./format";

export interface ModelActions {
  reprice: (entry: ModelItem) => void;
  correct: (entry: ModelItem, record: ModelPrice) => void;
  deletePrice: (entry: ModelItem, record: ModelPrice) => void;
  changeContext: (entry: ModelItem) => void;
  restore: (entry: ModelItem) => void;
  remove: (entry: ModelItem) => void;
}

export interface ModelListProps {
  models: ModelItem[];
  open: ReadonlySet<string>;
  onToggle: (name: string) => void;
  actions: ModelActions;
}

const TH = "h-9 px-2 text-xs font-medium text-muted-foreground";
const NUM = "px-2 py-2.5 text-right text-xs tabular-nums";

function currentPrice(entry: ModelItem) {
  return entry.prices.find((p) => p.state === "current");
}

function adjusted(entry: ModelItem) {
  return !entry.has_builtin || entry.price_adjusted || entry.context_adjusted;
}

function Tag({
  tone = "muted",
  children,
}: {
  tone?: "muted" | "brand";
  children: React.ReactNode;
}) {
  return (
    <span
      className={cn(
        "shrink-0 rounded-sm px-1.5 py-0.5 text-2xs",
        tone === "brand"
          ? "bg-primary-soft text-primary-text"
          : "bg-button-fill text-muted-foreground",
      )}
    >
      {children}
    </span>
  );
}

function EntryTags({ entry }: { entry: ModelItem }) {
  const { t } = useTranslation();
  return (
    <>
      {entry.series ? <Tag>{t("adminModels.seriesTag")}</Tag> : null}
      {adjusted(entry) ? (
        <Tag tone="brand">{t("adminModels.adjusted")}</Tag>
      ) : (
        <Tag>{t("adminModels.builtin")}</Tag>
      )}
    </>
  );
}

const STATE_LABELS: Record<ModelPrice["state"], string> = {
  pending: "adminModels.state.pending",
  current: "adminModels.state.current",
  past: "adminModels.state.past",
};

function StateTag({ state }: { state: ModelPrice["state"] }) {
  const { t } = useTranslation();
  return (
    <Tag tone={state === "pending" ? "brand" : "muted"}>
      {t(STATE_LABELS[state])}
    </Tag>
  );
}

function Source({ record }: { record: ModelPrice }) {
  const { t } = useTranslation();
  return (
    <>
      <a
        href={record.source_url}
        target="_blank"
        rel="noreferrer"
        title={record.source_url}
        className="max-w-[14rem] min-w-0 truncate rounded-sm text-primary-text outline-none hover:underline focus-visible:focus-outline"
      >
        {record.source_url.replace(/^https?:\/\//, "")}
      </a>
      <span className="shrink-0 text-muted-foreground">
        {t("adminModels.checkedOn", { date: record.checked_on })}
      </span>
    </>
  );
}

function RecordActions({
  entry,
  record,
  actions,
  touch,
}: {
  entry: ModelItem;
  record: ModelPrice;
  actions: ModelActions;
  touch?: boolean;
}) {
  const { t } = useTranslation();
  const size = touch ? "h-11" : undefined;
  return (
    <>
      <Button
        variant="ghost"
        size="sm"
        className={size}
        aria-label={t("adminModels.correctRecord", {
          date: record.effective_from,
        })}
        onClick={() => actions.correct(entry, record)}
      >
        {t("adminModels.correct")}
      </Button>
      {record.state === "pending" ? (
        <Button
          variant="ghost"
          size="sm"
          className={cn("text-destructive-text", size)}
          aria-label={t("adminModels.deleteRecord", {
            date: record.effective_from,
          })}
          onClick={() => actions.deletePrice(entry, record)}
        >
          {t("adminModels.delete")}
        </Button>
      ) : null}
    </>
  );
}

function EntryActions({
  entry,
  actions,
  touch,
}: {
  entry: ModelItem;
  actions: ModelActions;
  touch?: boolean;
}) {
  const { t } = useTranslation();
  const size = touch ? "h-11" : undefined;
  const restorable =
    entry.has_builtin && (entry.price_adjusted || entry.context_adjusted);
  return (
    <div className="flex flex-wrap items-center gap-2">
      <Button
        variant="secondary"
        size="sm"
        className={size}
        onClick={() => actions.changeContext(entry)}
      >
        {t("adminModels.changeContext")}
      </Button>
      {restorable ? (
        <Button
          variant="secondary"
          size="sm"
          className={size}
          onClick={() => actions.restore(entry)}
        >
          {t("adminModels.restore")}
        </Button>
      ) : null}
      {entry.has_builtin ? null : (
        <Button
          variant="secondary"
          size="sm"
          className={cn("text-destructive-text", size)}
          onClick={() => actions.remove(entry)}
        >
          {t("adminModels.delete")}
        </Button>
      )}
    </div>
  );
}

function useExpandLabel() {
  const { t } = useTranslation();
  return (name: string, open: boolean) =>
    t(open ? "adminModels.collapse" : "adminModels.expand", { name });
}

export function ModelTable({
  models,
  open,
  onToggle,
  actions,
}: ModelListProps) {
  const { t } = useTranslation();
  const expandLabel = useExpandLabel();
  return (
    <Table data-testid="admin-models-table">
      <TableHeader>
        <TableRow>
          <TableHead className={TH}>{t("adminModels.entry")}</TableHead>
          <TableHead className={cn(TH, "text-right")}>
            {t("adminModels.contextLength")}
          </TableHead>
          {PRICE_CELLS.map((cell) => (
            <TableHead key={cell} className={cn(TH, "text-right")}>
              {t(CELL_LABELS[cell])}
            </TableHead>
          ))}
          <TableHead className={cn(TH, "text-right")}>
            {t("adminModels.effectiveDate")}
          </TableHead>
          <TableHead className={TH} />
        </TableRow>
      </TableHeader>
      {models.map((entry) => {
        const expanded = open.has(entry.name);
        const price = currentPrice(entry);
        const Chevron = expanded ? ChevronDown : ChevronRight;
        return [
          <TableBody key={entry.name}>
            <TableRow data-testid={`model-row-${entry.name}`}>
              <TableCell className="px-1 py-2 whitespace-normal">
                <span className="flex min-w-0 items-center gap-1.5">
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-expanded={expanded}
                    aria-label={expandLabel(entry.name, expanded)}
                    onClick={() => onToggle(entry.name)}
                  >
                    <Chevron aria-hidden="true" />
                  </Button>
                  <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
                    <span className="font-mono text-aux break-all">
                      {entry.name}
                    </span>
                    <span className="text-xs text-muted-foreground">
                      {entry.vendor}
                    </span>
                    <EntryTags entry={entry} />
                  </span>
                </span>
              </TableCell>
              <TableCell className={NUM}>
                {entry.context ? contextText(entry.context.length) : EMPTY_CELL}
              </TableCell>
              {PRICE_CELLS.map((cell) => (
                <TableCell key={cell} className={NUM}>
                  {priceText(price?.[cell])}
                </TableCell>
              ))}
              <TableCell className={NUM}>
                {price?.effective_from ?? EMPTY_CELL}
              </TableCell>
              <TableCell className="px-2 py-2 text-right">
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => actions.reprice(entry)}
                >
                  {t("adminModels.reprice")}
                </Button>
              </TableCell>
            </TableRow>
          </TableBody>,
          expanded ? (
            <TableBody
              key={`${entry.name}:records`}
              data-testid={`model-detail-${entry.name}`}
            >
              {entry.prices.map((record) => (
                <TableRow
                  key={record.effective_from}
                  className="text-muted-foreground"
                >
                  <TableCell colSpan={2} className="py-1.5 pr-2 pl-10">
                    <span className="flex min-w-0 items-center gap-2 text-xs">
                      <StateTag state={record.state} />
                      <Source record={record} />
                    </span>
                  </TableCell>
                  {PRICE_CELLS.map((cell) => (
                    <TableCell key={cell} className={NUM}>
                      {priceText(record[cell])}
                    </TableCell>
                  ))}
                  <TableCell className={NUM}>{record.effective_from}</TableCell>
                  <TableCell className="px-2 py-1 text-right">
                    <RecordActions
                      entry={entry}
                      record={record}
                      actions={actions}
                    />
                  </TableCell>
                </TableRow>
              ))}
              <TableRow className="hover:bg-transparent">
                <TableCell colSpan={9} className="pt-1 pb-3 pl-10">
                  <EntryActions entry={entry} actions={actions} />
                </TableCell>
              </TableRow>
            </TableBody>
          ) : null,
        ];
      })}
    </Table>
  );
}

function CellGrid({ price }: { price: ModelPrice | undefined }) {
  const { t } = useTranslation();
  return (
    <dl className="grid grid-cols-3 gap-x-3 gap-y-2">
      {PRICE_CELLS.map((cell) => (
        <div key={cell} className="min-w-0">
          <dt className="text-2xs text-muted-foreground">
            {t(CELL_LABELS[cell])}
          </dt>
          <dd className="text-xs tabular-nums">{priceText(price?.[cell])}</dd>
        </div>
      ))}
    </dl>
  );
}

export function ModelCards({
  models,
  open,
  onToggle,
  actions,
}: ModelListProps) {
  const { t } = useTranslation();
  const expandLabel = useExpandLabel();
  return (
    <ul className="flex flex-col gap-0.5 overflow-hidden rounded-lg">
      {models.map((entry) => {
        const expanded = open.has(entry.name);
        const price = currentPrice(entry);
        const Chevron = expanded ? ChevronDown : ChevronRight;
        return (
          <li
            key={entry.name}
            data-testid={`model-row-${entry.name}`}
            className="flex flex-col gap-2 bg-field-fill px-3 py-3"
          >
            <div className="flex items-start gap-2">
              <button
                type="button"
                aria-expanded={expanded}
                aria-label={expandLabel(entry.name, expanded)}
                onClick={() => onToggle(entry.name)}
                className="flex min-h-11 min-w-0 flex-1 items-center gap-1.5 rounded-sm text-left outline-none focus-visible:focus-outline"
              >
                <Chevron
                  aria-hidden="true"
                  className="size-4 shrink-0 text-muted-foreground"
                />
                <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
                  <span className="font-mono text-aux break-all">
                    {entry.name}
                  </span>
                  <EntryTags entry={entry} />
                </span>
              </button>
              <Button
                variant="secondary"
                className="h-11"
                onClick={() => actions.reprice(entry)}
              >
                {t("adminModels.reprice")}
              </Button>
            </div>
            <p className="flex flex-wrap gap-x-3 gap-y-0.5 text-xs">
              <span className="flex gap-1">
                <span className="text-muted-foreground">
                  {t("adminModels.contextLength")}
                </span>
                <span className="tabular-nums">
                  {entry.context
                    ? contextText(entry.context.length)
                    : EMPTY_CELL}
                </span>
              </span>
              <span className="text-muted-foreground">{entry.vendor}</span>
            </p>
            <CellGrid price={price} />
            <p className="flex gap-1 text-2xs text-muted-foreground">
              <span>{t("adminModels.effectiveDate")}</span>
              <span className="tabular-nums">
                {price?.effective_from ?? EMPTY_CELL}
              </span>
            </p>
            {expanded ? (
              <div
                data-testid={`model-detail-${entry.name}`}
                className="flex flex-col gap-2 pt-1"
              >
                {entry.prices.map((record) => (
                  <div
                    key={record.effective_from}
                    className="flex flex-col gap-2 rounded-md bg-field-fill p-2.5"
                  >
                    <p className="flex items-center gap-2 text-xs">
                      <StateTag state={record.state} />
                      <span className="tabular-nums">
                        {record.effective_from}
                      </span>
                    </p>
                    <p className="flex min-w-0 flex-wrap items-center gap-x-2 text-xs">
                      <Source record={record} />
                    </p>
                    <CellGrid price={record} />
                    <div className="flex justify-end gap-2">
                      <RecordActions
                        entry={entry}
                        record={record}
                        actions={actions}
                        touch
                      />
                    </div>
                  </div>
                ))}
                <EntryActions entry={entry} actions={actions} touch />
              </div>
            ) : null}
          </li>
        );
      })}
    </ul>
  );
}

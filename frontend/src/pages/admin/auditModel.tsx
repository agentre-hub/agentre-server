/**
 * 审计里一条模型资料改动的详情（`model_catalog_svc` 写下的 JSON）：名称、厂商、
 * 上下文长度与每条价格的改前 → 改后，连同生效日期与来源。
 */
import { Fragment } from "react";
import { useTranslation } from "react-i18next";
import { ArrowRight } from "lucide-react";

import { CELL_LABELS, PRICE_CELLS, type PriceValues } from "./models/api";
import { contextText } from "./models/format";

interface Sides<T> {
  before: T | null;
  after: T | null;
}
type Price = PriceValues & { effective_from: string; source_url: string };
type Context = { length: number; source_url: string };

export interface ModelDetail {
  name: string;
  vendor: string | undefined;
  context: Sides<Context> | undefined;
  prices: Sides<Price>[];
}

const isObject = (value: unknown): value is Record<string, unknown> =>
  !!value && typeof value === "object" && !Array.isArray(value);

/** 不是模型资料的详情（没有名称）返回 undefined。 */
export function readModelDetail(
  record: Record<string, unknown>,
): ModelDetail | undefined {
  if (typeof record.name !== "string") return undefined;
  return {
    name: record.name,
    vendor: typeof record.vendor === "string" ? record.vendor : undefined,
    context: isObject(record.context)
      ? (record.context as unknown as Sides<Context>)
      : undefined,
    prices: Array.isArray(record.prices)
      ? (record.prices.filter(isObject) as unknown as Sides<Price>[])
      : [],
  };
}

/** 一行「字段：改前 → 改后」。 */
function Line({
  label,
  before,
  after,
}: {
  label: string;
  before: string;
  after: string;
}) {
  const { t } = useTranslation();
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-2">
      <span className="text-muted-foreground">{label}</span>
      <span className="font-mono break-all text-muted-foreground">
        {before}
      </span>
      <ArrowRight
        className="size-3 shrink-0 text-decorative-foreground"
        aria-hidden="true"
      />
      <span className="sr-only">{t("adminAudit.detail.changeTo")}</span>
      <span className="font-mono break-all text-foreground">{after}</span>
    </div>
  );
}

export function ModelDetailRows({ detail }: { detail: ModelDetail }) {
  const { t } = useTranslation();
  const empty = t("adminAudit.detail.empty");
  const asInput = t("adminAudit.detail.model.asInput");
  const { context } = detail;
  const length = (side: Context | null) =>
    side ? contextText(side.length) : empty;
  const text = (side: Price | null, key: "effective_from" | "source_url") =>
    side?.[key] || empty;

  return (
    <>
      <dt className="text-muted-foreground">
        {t("adminAudit.detail.model.name")}
      </dt>
      <dd className="min-w-0 font-mono break-all">{detail.name}</dd>
      {detail.vendor ? (
        <>
          <dt className="text-muted-foreground">
            {t("adminAudit.detail.model.vendor")}
          </dt>
          <dd className="min-w-0 break-words">{detail.vendor}</dd>
        </>
      ) : null}
      {context ? (
        <>
          <dt className="text-muted-foreground">
            {t("adminModels.contextLength")}
          </dt>
          <dd className="flex min-w-0 flex-col gap-0.5">
            <Line
              label={t("adminModels.contextLength")}
              before={length(context.before)}
              after={length(context.after)}
            />
            <Line
              label={t("adminAudit.detail.model.source")}
              before={context.before?.source_url || empty}
              after={context.after?.source_url || empty}
            />
          </dd>
        </>
      ) : null}
      {detail.prices.map((price, index) => (
        <Fragment key={index}>
          <dt className="text-muted-foreground">
            {t("adminAudit.detail.model.price")}
          </dt>
          <dd className="flex min-w-0 flex-col gap-0.5">
            <Line
              label={t("adminAudit.detail.model.effectiveDate")}
              before={text(price.before, "effective_from")}
              after={text(price.after, "effective_from")}
            />
            {PRICE_CELLS.map((cell) => {
              const value = (side: Price | null) =>
                side ? String(side[cell] ?? asInput) : empty;
              return (
                <Line
                  key={cell}
                  label={t(CELL_LABELS[cell])}
                  before={value(price.before)}
                  after={value(price.after)}
                />
              );
            })}
            <Line
              label={t("adminAudit.detail.model.source")}
              before={text(price.before, "source_url")}
              after={text(price.after, "source_url")}
            />
          </dd>
        </Fragment>
      ))}
    </>
  );
}

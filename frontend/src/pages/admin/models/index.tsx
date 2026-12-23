import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";
import { Plus, SearchX } from "lucide-react";
import { toast } from "sonner";

import { Button, SearchInput, Skeleton } from "@agentre-hub/agentre-ui";

import { useAdminQuery } from "@/components/admin";
import { CardLoadError, EmptyState } from "@/components/console";
import { useIsMobile } from "@/components/use-is-mobile";

import AdminShell from "../AdminShell";
import {
  fetchModels,
  type ModelItem,
  type ModelMatch,
  type ModelPrice,
} from "./api";
import {
  AddDialog,
  ContextDialog,
  PriceDialog,
  RemovalDialog,
  type Removal,
} from "./dialogs";
import { contextText } from "./format";
import { ModelCards, ModelTable, type ModelActions } from "./list";

const SEARCH_DEBOUNCE_MS = 250;

type Editing =
  | { kind: "add" }
  | { kind: "price"; entry: ModelItem; record?: ModelPrice }
  | { kind: "context"; entry: ModelItem }
  | Removal;

/** 搜的是一个完整模型名时，价格与上下文长度各取自哪一行（由服务端算好）。 */
function MatchNote({ model, match }: { model: string; match: ModelMatch }) {
  const { t } = useTranslation();
  const { price, context } = match;
  return (
    <div
      data-testid="model-match"
      className="flex flex-col gap-1 rounded-lg bg-primary-soft px-3.5 py-2.5 text-xs text-primary-text"
    >
      <span className="font-mono font-semibold break-all">{model}</span>
      <span className="break-words">
        {price
          ? t(
              price.series
                ? "adminModels.match.priceSeries"
                : "adminModels.match.price",
              { entry: price.entry, date: price.effective_from },
            )
          : t("adminModels.match.priceNone")}
      </span>
      <span className="break-words">
        {context
          ? t(
              !context.entry
                ? "adminModels.match.contextMarker"
                : context.series
                  ? "adminModels.match.contextSeries"
                  : "adminModels.match.context",
              { entry: context.entry, length: contextText(context.length) },
            )
          : t("adminModels.match.contextNone")}
      </span>
    </div>
  );
}

function ListSkeleton() {
  return (
    <div aria-hidden="true" className="flex flex-col gap-1">
      {Array.from({ length: 8 }, (_, row) => (
        <div key={row} className="flex items-center gap-4 px-2 py-2.5">
          <Skeleton className="h-3 w-44 shrink-0" />
          <Skeleton className="h-3 flex-1" />
          <Skeleton className="h-3 w-20 shrink-0" />
        </div>
      ))}
    </div>
  );
}

/**
 * 管理后台 · 模型（规格 2026-12-22-token-usage「管理后台 · 模型」）：官方价与上下文
 * 长度。匹配、价格选取与「会不会改旧账」都问服务端，页面不自己算。
 */
export default function Models() {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  const [params, setParams] = useSearchParams();
  const q = params.get("q") ?? "";

  const [settled, setSettled] = useState(q);
  useEffect(() => {
    const timer = setTimeout(() => setSettled(q), SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [q]);

  const fetcher = useCallback(
    () =>
      fetchModels(settled.trim()).then((response) => ({
        ...response,
        query: settled.trim(),
      })),
    [settled],
  );
  const { data, error, loading, reload } = useAdminQuery(fetcher, [fetcher]);

  const [open, setOpen] = useState<ReadonlySet<string>>(() => new Set());
  const toggle = useCallback((name: string) => {
    setOpen((prev) => {
      const next = new Set(prev);
      if (next.has(name)) next.delete(name);
      else next.add(name);
      return next;
    });
  }, []);

  const [editing, setEditing] = useState<Editing | null>(null);
  const close = useCallback(() => setEditing(null), []);
  const saved = useCallback(() => {
    toast.success(t("adminModels.saved"));
    setEditing(null);
    reload();
  }, [t, reload]);
  const refresh = useCallback(() => {
    setEditing(null);
    reload();
  }, [reload]);
  const dialog = { onClose: close, onSaved: saved, onRefresh: refresh };

  const actions: ModelActions = {
    reprice: (entry) => setEditing({ kind: "price", entry }),
    correct: (entry, record) => setEditing({ kind: "price", entry, record }),
    deletePrice: (entry, record) =>
      setEditing({
        kind: "deletePrice",
        entry,
        date: record.effective_from,
      }),
    changeContext: (entry) => setEditing({ kind: "context", entry }),
    restore: (entry) => setEditing({ kind: "restore", entry }),
    remove: (entry) => setEditing({ kind: "delete", entry }),
  };

  // 添加要用到 server 时区的今天，列表到手之前不给按。
  const add = (
    <Button
      size={isMobile ? "default" : "sm"}
      className={isMobile ? "h-11 shrink-0" : undefined}
      disabled={!data}
      onClick={() => setEditing({ kind: "add" })}
    >
      <Plus aria-hidden="true" />
      {t("adminModels.add")}
    </Button>
  );

  const list = data ? { models: data.models, open, onToggle: toggle } : null;

  return (
    <AdminShell
      title={t("adminModels.title")}
      right={isMobile ? undefined : add}
    >
      <div className="mx-auto flex w-full max-w-[1200px] flex-col gap-3">
        <div data-testid="models-toolbar" className="flex items-center gap-2">
          <SearchInput
            value={q}
            onChange={(next) =>
              setParams(next ? { q: next } : {}, { replace: true })
            }
            size="md"
            aria-label={t("adminModels.search")}
            placeholder={t("adminModels.search")}
            className={isMobile ? "h-11 flex-1" : "w-80"}
          />
          {isMobile ? (
            add
          ) : (
            <span className="ml-auto text-xs text-muted-foreground">
              {t("adminModels.unit")}
            </span>
          )}
        </div>
        {isMobile ? (
          <p className="text-xs text-muted-foreground">
            {t("adminModels.unit")}
          </p>
        ) : null}

        {error ? (
          <CardLoadError
            error={error}
            what={t("adminModels.loadFailed")}
            onRetry={reload}
            retryDisabled={loading}
          />
        ) : null}

        <div aria-busy={loading || undefined} className="flex flex-col gap-3">
          {!data && !error ? <ListSkeleton /> : null}
          {data?.match ? (
            <MatchNote model={data.query} match={data.match} />
          ) : null}
          {data && data.models.length === 0 ? (
            <EmptyState
              icon={SearchX}
              title={t("adminModels.empty.title")}
              body={t("adminModels.empty.body")}
              testId="admin-models-empty"
            />
          ) : null}
          {list && list.models.length > 0 ? (
            isMobile ? (
              <ModelCards {...list} actions={actions} />
            ) : (
              <ModelTable {...list} actions={actions} />
            )
          ) : null}
        </div>
      </div>

      {editing?.kind === "add" && data ? (
        <AddDialog today={data.today} {...dialog} />
      ) : null}
      {editing?.kind === "price" && data ? (
        <PriceDialog
          entry={editing.entry}
          record={editing.record}
          today={data.today}
          {...dialog}
        />
      ) : null}
      {editing?.kind === "context" ? (
        <ContextDialog entry={editing.entry} {...dialog} />
      ) : null}
      {editing?.kind === "restore" ||
      editing?.kind === "delete" ||
      editing?.kind === "deletePrice" ? (
        <RemovalDialog removal={editing} {...dialog} />
      ) : null}
    </AdminShell>
  );
}

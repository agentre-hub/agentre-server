/**
 * 「模型」页的弹窗：添加、调价 / 更正、改上下文长度，以及删除类操作与会改旧账时的确认。
 * 预演、确认、保存与各类拒绝的走法在 `useChange`。
 */
import { useEffect, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";

import {
  Button,
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
} from "@agentre-hub/agentre-ui";

import { useAliveEffect } from "@/hooks/use-alive-effect";
import { describeFailure } from "@/lib/describeFailure";
import { ApiError } from "@/lib/api";

import {
  fetchNamePreview,
  CELL_LABELS,
  PRICE_CELLS,
  type ChangeResult,
  type ModelItem,
  type ModelPrice,
  type NamePreview,
  type SeriesMember,
} from "./api";
import { TextField, useProblemText } from "./fields";
import { contextText } from "./format";
import {
  EMPTY_CELLS,
  REQUIRED_CELLS,
  cellTexts,
  checkCells,
  checkContextLength,
  checkDate,
  checkSource,
  hasAnyCell,
  type PriceTexts,
  type Problems,
} from "./form";
import { target, useChange, type ChangeFailure } from "./useChange";

const PREVIEW_DELAY_MS = 250;

interface DialogProps {
  onClose: () => void;
  /** 保存成功：关窗并重取列表。 */
  onSaved: () => void;
  /** 别人先改过：关窗并重取列表。 */
  onRefresh: () => void;
}

/** 脚部：拒绝原因占一整行（冲突带「刷新」，同一天已有价格带「更正」），按钮在下。 */
function Footer({
  failure,
  onRefresh,
  onCorrect,
  children,
}: {
  failure: ChangeFailure | null;
  onRefresh: () => void;
  onCorrect?: () => void;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  let message: string | null = null;
  let action: ReactNode = null;
  if (failure?.kind === "conflict") {
    message = t("adminModels.conflict");
    action = (
      <Button type="button" variant="secondary" size="sm" onClick={onRefresh}>
        {t("adminModels.refresh")}
      </Button>
    );
  } else if (failure?.kind === "priceExists" && onCorrect) {
    message = t("adminModels.priceExists");
    action = (
      <Button type="button" variant="secondary" size="sm" onClick={onCorrect}>
        {t("adminModels.correct")}
      </Button>
    );
  } else if (failure?.kind === "other") {
    message = describeFailure(failure.error, {
      t,
      what: t("adminModels.saveFailed"),
    }).message;
  }
  return (
    <DialogShellFooter stack>
      {message ? (
        <div className="flex flex-wrap items-center gap-2">
          <p
            role="alert"
            className="min-w-0 flex-1 text-xs leading-relaxed text-destructive-text"
          >
            {message}
          </p>
          {action}
        </div>
      ) : null}
      <div className="flex justify-end gap-2 max-sm:[&>button]:h-11 max-sm:[&>button]:flex-1">
        {children}
      </div>
    </DialogShellFooter>
  );
}

/** 保存前的确认：后果一句话，会改旧账时再加从哪天起；删除一项另列受影响的模型。 */
function ConfirmDialog({
  title,
  body,
  preview,
  confirmLabel,
  danger,
  busy,
  failure,
  onConfirm,
  onCancel,
  onRefresh,
}: {
  title: string;
  body?: string;
  /** 预演还没回来时是 null。 */
  preview: ChangeResult | null;
  confirmLabel: string;
  danger?: boolean;
  busy: boolean;
  failure: ChangeFailure | null;
  onConfirm: () => void;
  onCancel: () => void;
  onRefresh: () => void;
}) {
  const { t } = useTranslation();
  const problemText = useProblemText();
  const affected = preview?.affected_models ?? [];
  // 确认框里没有可标红的格，服务端指到某一项时原因写在正文。
  const refused =
    failure?.kind === "fields" ? Object.entries(failure.fields)[0] : undefined;
  return (
    <DialogShell
      open
      onOpenChange={(open) => (open ? undefined : onCancel())}
      size="sm"
      danger={danger}
      busy={busy}
    >
      <DialogShellHeader
        title={title}
        danger={danger}
        onClose={onCancel}
        busy={busy}
      />
      <DialogShellBody>
        {refused ? (
          <p role="alert" className="text-aux text-destructive-text">
            {problemText(...refused)}
          </p>
        ) : null}
        {preview ? (
          <div
            data-testid="model-confirm"
            className="flex flex-col gap-3 text-aux leading-relaxed text-muted-foreground"
          >
            {body ? <p className="break-words">{body}</p> : null}
            {preview.recalculate_from ? (
              <div className="flex flex-col gap-1 font-medium text-foreground">
                <p>
                  {t("adminModels.confirm.bills", {
                    date: preview.recalculate_from,
                  })}
                </p>
                {preview.recalculates_earlier ? (
                  <p>{t("adminModels.confirm.billsEarlier")}</p>
                ) : null}
              </div>
            ) : null}
            {affected.length > 0 ? (
              <div className="flex flex-col gap-1.5">
                <p>{t("adminModels.confirm.affected")}</p>
                <ul className="flex flex-col gap-1.5 rounded-md bg-field-fill p-3 text-xs">
                  {affected.map((model) => (
                    <li key={model.name} className="flex flex-col">
                      <span className="font-mono break-all text-foreground">
                        {model.name}
                      </span>
                      {model.price_changes ? (
                        <span>
                          {model.price_entry
                            ? t("adminModels.confirm.priceFrom", {
                                entry: model.price_entry,
                              })
                            : t("adminModels.confirm.priceNone")}
                        </span>
                      ) : null}
                      {model.context_changes ? (
                        <span>
                          {model.context_entry
                            ? t("adminModels.confirm.contextFrom", {
                                entry: model.context_entry,
                              })
                            : t("adminModels.confirm.contextNone")}
                        </span>
                      ) : null}
                    </li>
                  ))}
                </ul>
              </div>
            ) : null}
          </div>
        ) : null}
      </DialogShellBody>
      <Footer failure={failure} onRefresh={onRefresh}>
        <Button variant="outline" disabled={busy} onClick={onCancel}>
          {t("common.cancel")}
        </Button>
        <DialogShellSubmit
          variant={danger ? "destructive" : "default"}
          busy={busy}
          disabled={!preview || failure?.kind === "conflict"}
          onClick={onConfirm}
          data-testid="model-confirm-submit"
        >
          {confirmLabel}
        </DialogShellSubmit>
      </Footer>
    </DialogShell>
  );
}

export type Removal =
  | { kind: "restore"; entry: ModelItem }
  | { kind: "delete"; entry: ModelItem }
  | { kind: "deletePrice"; entry: ModelItem; date: string };

/** 恢复内置、删除一项、删除一条待生效的价格：先预演，再确认。 */
export function RemovalDialog({
  removal,
  onClose,
  onSaved,
  onRefresh,
}: DialogProps & { removal: Removal }) {
  const { t } = useTranslation();
  const change = useChange(onSaved);
  const { review } = change;
  const { kind, entry } = removal;
  const date = removal.kind === "deletePrice" ? removal.date : "";

  useAliveEffect(() => {
    void review(
      kind === "deletePrice"
        ? {
            path: "/delete-price",
            body: { ...target(entry), price_date: date },
          }
        : {
            path: kind === "delete" ? "/delete" : "/restore",
            body: target(entry),
          },
      true,
    );
  }, []);

  const copy = {
    restore: {
      title: t("adminModels.restore"),
      body: t("adminModels.confirm.restoreBody", { name: entry.name }),
      label: t("adminModels.restore"),
    },
    delete: {
      title: t("adminModels.confirm.deleteTitle"),
      body: t("adminModels.confirm.deleteBody", { name: entry.name }),
      label: t("adminModels.delete"),
    },
    deletePrice: {
      title: t("adminModels.confirm.deletePriceTitle"),
      body: t("adminModels.confirm.deletePriceBody", {
        name: entry.name,
        date,
      }),
      label: t("adminModels.delete"),
    },
  }[kind];

  return (
    <ConfirmDialog
      title={copy.title}
      body={copy.body}
      confirmLabel={copy.label}
      preview={change.pending?.preview ?? null}
      danger
      busy={change.busy}
      failure={change.failure}
      onConfirm={change.confirm}
      onCancel={onClose}
      onRefresh={onRefresh}
    />
  );
}

/**
 * 表单弹窗共用的那一份状态：本地能判的问题边填边说，「必填」等按过保存才说；
 * 服务端指到某一格的说法在那一格改动后作废。
 */
function useFieldErrors(
  problems: Problems,
  failure: ChangeFailure | null,
  setFailure: (failure: ChangeFailure | null) => void,
) {
  const [submitted, setSubmitted] = useState(false);
  const problemText = useProblemText();
  const server = failure?.kind === "fields" ? failure.fields : {};
  const codes: Problems = { ...server };
  for (const [field, code] of Object.entries(problems)) {
    // 「什么都没填」与「必填」一样，按过保存才算错。
    if (submitted || (code !== "required" && field !== "form"))
      codes[field] = code;
  }
  return {
    error: (field: string) => {
      const code = codes[field];
      return code ? problemText(field, code) : undefined;
    },
    blocked: Object.keys(codes).length > 0,
    /** 改了哪一项，后端对它的说法就作废。 */
    edited: () => setFailure(null),
    /** 按下保存：本地没问题才往下走。 */
    submit: () => {
      setSubmitted(true);
      return Object.keys(problems).length === 0;
    },
  };
}

function PriceInputs({
  texts,
  error,
  onChange,
}: {
  texts: PriceTexts;
  error: (field: string) => string | undefined;
  onChange: (texts: PriceTexts) => void;
}) {
  const { t } = useTranslation();
  return (
    <>
      {PRICE_CELLS.map((cell) => (
        <TextField
          key={cell}
          className="sm:col-span-2"
          label={t(CELL_LABELS[cell])}
          inputMode="decimal"
          value={texts[cell]}
          placeholder={
            REQUIRED_CELLS.has(cell) ? undefined : t("adminModels.sameAsInput")
          }
          error={error(cell)}
          onChange={(value) => onChange({ ...texts, [cell]: value })}
        />
      ))}
    </>
  );
}

/** 表单的格子：手机两列，≥640px 按六份分（名称与厂商各三份，单价各两份）。 */
const GRID = "grid grid-cols-2 gap-x-3 gap-y-3.5 sm:grid-cols-6";
const WIDE = "col-span-2 sm:col-span-6";
const HALF = "col-span-2 sm:col-span-3";

/** 停下输入后问服务端：这个名称有没有被占、系列覆盖到谁。只认对当前名称的回答。 */
function useNamePreview(name: string) {
  const [answer, setAnswer] = useState<{
    name: string;
    preview: NamePreview | null;
    code?: string;
  } | null>(null);
  useEffect(() => {
    if (!name) return;
    let current = true;
    const timer = setTimeout(async () => {
      let next: { preview: NamePreview | null; code?: string };
      try {
        next = { preview: await fetchNamePreview(name) };
      } catch (error) {
        // 名称不合法时应答指明原因；问不出来不挡保存，保存时还会再查一遍。
        const data =
          error instanceof ApiError
            ? (error.data as { errors?: { code: string }[] } | undefined)
            : undefined;
        next = { preview: null, code: data?.errors?.[0]?.code };
      }
      if (current) setAnswer({ name, ...next });
    }, PREVIEW_DELAY_MS);
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [name]);
  return answer?.name === name ? answer : null;
}

function useMemberNote() {
  const { t } = useTranslation();
  return (m: SeriesMember): string => {
    if (m.own_price && m.own_context) return t("adminModels.series.ownBoth");
    if (m.uses_price && m.uses_context) return t("adminModels.series.usesBoth");
    const price = m.own_price
      ? t("adminModels.series.priceOwn")
      : m.uses_price
        ? t("adminModels.series.priceUses")
        : t("adminModels.series.priceOther");
    const context = m.own_context
      ? t("adminModels.series.contextOwn")
      : m.uses_context
        ? t("adminModels.series.contextUses")
        : t("adminModels.series.contextOther");
    return t("adminModels.series.join", { price, context });
  };
}

function SeriesPreviewList({ preview }: { preview: NamePreview }) {
  const { t } = useTranslation();
  const note = useMemberNote();
  return (
    <div
      data-testid="series-preview"
      className={`${WIDE} flex max-h-40 flex-col gap-1 overflow-y-auto rounded-md bg-field-fill px-3 py-2 text-xs`}
    >
      <p className="font-medium">{t("adminModels.series.covers")}</p>
      {preview.models.length === 0 ? (
        <p className="text-muted-foreground">{t("adminModels.series.none")}</p>
      ) : (
        <ul className="flex flex-col gap-1">
          {preview.models.map((member) => (
            <li key={member.name} className="flex flex-wrap gap-x-2">
              <span className="font-mono break-all">{member.name}</span>
              <span className="text-muted-foreground">{note(member)}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

export function AddDialog({
  today,
  onClose,
  onSaved,
  onRefresh,
}: DialogProps & { today: string }) {
  const { t } = useTranslation();
  const change = useChange(onSaved);
  const [name, setName] = useState("");
  const [vendor, setVendor] = useState("");
  const [length, setLength] = useState("");
  const [texts, setTexts] = useState(EMPTY_CELLS);
  const [date, setDate] = useState(today);
  const [source, setSource] = useState("");
  const answer = useNamePreview(name.trim());

  const problems: Problems = {};
  if (!name.trim()) problems.name = "required";
  if (!vendor.trim()) problems.vendor = "required";
  const contextLength = checkContextLength(length, problems);
  const priced = hasAnyCell(texts);
  // 一格都没填就是不设单价，不追究哪格必填。
  const values = checkCells(texts, priced ? problems : {});
  if (priced) checkDate(date, problems);
  if (!priced && !length.trim()) problems.form = "price_or_context_required";
  const url =
    priced || length.trim() ? checkSource(source, problems) : source.trim();

  const fields = useFieldErrors(problems, change.failure, change.setFailure);
  const edit =
    <T,>(set: (value: T) => void) =>
    (value: T) => {
      fields.edited();
      set(value);
    };

  const problemText = useProblemText();
  const taken =
    change.failure?.kind === "nameTaken"
      ? change.failure.name
      : answer?.preview?.existing;
  // 服务端对这个名称的拒绝（不合法 / 已存在）。
  const refusedName = answer?.code
    ? problemText("name", answer.code)
    : taken
      ? t("adminModels.problem.exists", { name: taken })
      : undefined;

  const formError = fields.error("form");

  if (change.pending) {
    return (
      <ConfirmDialog
        title={t("adminModels.confirm.addTitle")}
        confirmLabel={t("adminModels.confirm.save")}
        preview={change.pending.preview}
        busy={change.busy}
        failure={change.failure}
        onConfirm={change.confirm}
        onCancel={change.cancel}
        onRefresh={onRefresh}
      />
    );
  }

  const submit = () => {
    if (!fields.submit()) return;
    void change.review({
      path: "",
      body: {
        name: name.trim(),
        vendor: vendor.trim(),
        context_length: contextLength,
        ...values,
        effective_from: priced ? date : "",
        source_url: url,
      },
    });
  };

  return (
    <DialogShell
      open
      onOpenChange={(open) => (open ? undefined : onClose())}
      busy={change.busy}
      onSubmit={(event) => {
        event.preventDefault();
        submit();
      }}
    >
      <DialogShellHeader
        title={t("adminModels.addTitle")}
        subtitle={t("adminModels.unit")}
        onClose={onClose}
        busy={change.busy}
      />
      <DialogShellBody>
        <div className={GRID}>
          <TextField
            className={HALF}
            inputClassName="font-mono"
            label={t("adminModels.name")}
            value={name}
            error={refusedName ?? fields.error("name")}
            onChange={edit(setName)}
          />
          <TextField
            className={HALF}
            label={t("adminModels.vendor")}
            value={vendor}
            error={fields.error("vendor")}
            onChange={edit(setVendor)}
          />
          <p className={`${WIDE} -mt-2 text-2xs text-muted-foreground`}>
            {t("adminModels.nameHint")}
          </p>
          {answer?.preview?.series ? (
            <SeriesPreviewList preview={answer.preview} />
          ) : null}
          <TextField
            className={WIDE}
            label={t("adminModels.contextLength")}
            inputMode="numeric"
            value={length}
            error={fields.error("context_length")}
            onChange={edit(setLength)}
          />
          <PriceInputs
            texts={texts}
            error={fields.error}
            onChange={edit(setTexts)}
          />
          <TextField
            className="sm:col-span-2"
            label={t("adminModels.effectiveDate")}
            type="date"
            value={date}
            error={fields.error("effective_from")}
            onChange={edit(setDate)}
          />
          <TextField
            className={WIDE}
            label={t("adminModels.sourceUrl")}
            type="url"
            value={source}
            error={fields.error("source_url")}
            onChange={edit(setSource)}
          />
          {formError ? (
            <p role="alert" className={`${WIDE} text-xs text-destructive-text`}>
              {formError}
            </p>
          ) : null}
        </div>
      </DialogShellBody>
      <Footer failure={change.failure} onRefresh={onRefresh}>
        <Button type="button" variant="outline" onClick={onClose}>
          {t("common.cancel")}
        </Button>
        <DialogShellSubmit
          type="submit"
          busy={change.busy}
          disabled={
            fields.blocked ||
            Boolean(refusedName) ||
            change.failure?.kind === "conflict"
          }
        >
          {t("adminModels.save")}
        </DialogShellSubmit>
      </Footer>
    </DialogShell>
  );
}

/** 调价（`record` 为空）与更正（改 `record` 这一条）。 */
export function PriceDialog({
  entry,
  record,
  today,
  onClose,
  onSaved,
  onRefresh,
}: DialogProps & { entry: ModelItem; record?: ModelPrice; today: string }) {
  const { t } = useTranslation();
  const change = useChange(onSaved);
  // 正在更正哪一天的那条；null = 调价。调价撞上同一天时会就地转成更正。
  const [correcting, setCorrecting] = useState(record?.effective_from ?? null);
  const [texts, setTexts] = useState(() =>
    record ? cellTexts(record) : EMPTY_CELLS,
  );
  const [date, setDate] = useState(record?.effective_from ?? today);
  const [source, setSource] = useState(record?.source_url ?? "");

  const problems: Problems = {};
  const values = checkCells(texts, problems);
  checkDate(date, problems, correcting === null ? today : undefined);
  const url = checkSource(source, problems);
  const fields = useFieldErrors(problems, change.failure, change.setFailure);
  const edit =
    <T,>(set: (value: T) => void) =>
    (value: T) => {
      fields.edited();
      set(value);
    };

  const title = t(
    correcting === null
      ? "adminModels.repriceTitle"
      : "adminModels.correctTitle",
  );

  if (change.pending) {
    return (
      <ConfirmDialog
        title={title}
        confirmLabel={t("adminModels.confirm.save")}
        preview={change.pending.preview}
        busy={change.busy}
        failure={change.failure}
        onConfirm={change.confirm}
        onCancel={change.cancel}
        onRefresh={onRefresh}
      />
    );
  }

  const submit = () => {
    if (!fields.submit()) return;
    const body = {
      ...target(entry),
      ...values,
      effective_from: date,
      source_url: url,
    };
    void change.review(
      correcting === null
        ? { path: "/reprice", body }
        : { path: "/correct", body: { ...body, price_date: correcting } },
    );
  };

  const duplicate = change.failure?.kind === "priceExists";

  return (
    <DialogShell
      open
      onOpenChange={(open) => (open ? undefined : onClose())}
      busy={change.busy}
      onSubmit={(event) => {
        event.preventDefault();
        submit();
      }}
    >
      <DialogShellHeader
        title={title}
        subtitle={`${entry.name} · ${t("adminModels.unit")}`}
        onClose={onClose}
        busy={change.busy}
      />
      <DialogShellBody>
        <div className={GRID}>
          <PriceInputs
            texts={texts}
            error={fields.error}
            onChange={edit(setTexts)}
          />
          <TextField
            className="sm:col-span-2"
            label={t("adminModels.effectiveDate")}
            type="date"
            value={date}
            min={correcting === null ? today : undefined}
            error={fields.error("effective_from")}
            onChange={edit(setDate)}
          />
          <TextField
            className={WIDE}
            label={t("adminModels.sourceUrl")}
            type="url"
            value={source}
            error={fields.error("source_url")}
            onChange={edit(setSource)}
          />
        </div>
      </DialogShellBody>
      <Footer
        failure={change.failure}
        onRefresh={onRefresh}
        onCorrect={() => {
          if (change.failure?.kind !== "priceExists") return;
          setCorrecting(change.failure.date);
          change.setFailure(null);
        }}
      >
        <Button type="button" variant="outline" onClick={onClose}>
          {t("common.cancel")}
        </Button>
        <DialogShellSubmit
          type="submit"
          busy={change.busy}
          disabled={
            fields.blocked || duplicate || change.failure?.kind === "conflict"
          }
        >
          {t("adminModels.save")}
        </DialogShellSubmit>
      </Footer>
    </DialogShell>
  );
}

export function ContextDialog({
  entry,
  onClose,
  onSaved,
  onRefresh,
}: DialogProps & { entry: ModelItem }) {
  const { t } = useTranslation();
  const change = useChange(onSaved);
  const [length, setLength] = useState(
    entry.context ? contextText(entry.context.length) : "",
  );
  const [source, setSource] = useState(entry.context?.source_url ?? "");

  const problems: Problems = {};
  const contextLength = checkContextLength(length, problems);
  const url = contextLength === null ? "" : checkSource(source, problems);
  const fields = useFieldErrors(problems, change.failure, change.setFailure);
  const edit =
    <T,>(set: (value: T) => void) =>
    (value: T) => {
      fields.edited();
      set(value);
    };

  return (
    <DialogShell
      open
      onOpenChange={(open) => (open ? undefined : onClose())}
      busy={change.busy}
      size="sm"
      onSubmit={(event) => {
        event.preventDefault();
        if (!fields.submit()) return;
        void change.save({
          path: "/context",
          body: {
            ...target(entry),
            context_length: contextLength,
            source_url: url,
          },
        });
      }}
    >
      <DialogShellHeader
        title={t("adminModels.changeContext")}
        subtitle={entry.name}
        onClose={onClose}
        busy={change.busy}
      />
      <DialogShellBody>
        <div className="flex flex-col gap-3.5">
          <p className="text-aux leading-relaxed text-muted-foreground">
            {t("adminModels.contextEffect")}
          </p>
          <TextField
            label={t("adminModels.contextLength")}
            inputMode="numeric"
            value={length}
            error={fields.error("context_length")}
            onChange={edit(setLength)}
          >
            <p className="text-2xs text-muted-foreground">
              {t("adminModels.contextEmpty")}
            </p>
          </TextField>
          <TextField
            label={t("adminModels.sourceUrl")}
            type="url"
            value={source}
            error={fields.error("source_url")}
            onChange={edit(setSource)}
          />
        </div>
      </DialogShellBody>
      <Footer failure={change.failure} onRefresh={onRefresh}>
        <Button type="button" variant="outline" onClick={onClose}>
          {t("common.cancel")}
        </Button>
        <DialogShellSubmit
          type="submit"
          busy={change.busy}
          disabled={fields.blocked || change.failure?.kind === "conflict"}
        >
          {t("adminModels.save")}
        </DialogShellSubmit>
      </Footer>
    </DialogShell>
  );
}

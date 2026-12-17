import { useCallback, useEffect, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";

import {
  Alert,
  AlertDescription,
  Button,
  SegmentedControl,
  SegmentedControlItem,
  Skeleton,
  cn,
} from "@agentre-hub/agentre-ui";

import { useAdminQuery } from "@/components/admin";
import { CardLoadError, FailureNotice } from "@/components/console";
import { useIsMobile } from "@/components/use-is-mobile";
import { adminGet } from "@/lib/adminApi";
import { describeFailure } from "@/lib/describeFailure";

import AdminShell from "../AdminShell";
import { SettingsValidationError, saveSettingsSection } from "./api";
import {
  DurationField,
  NumberField,
  TagListField,
  TextField,
  ToggleField,
} from "./fields";
import {
  FIELD_LABEL_KEYS,
  FIELD_META,
  RENDERED_FIELDS,
  SECTIONS,
  SECTION_FIELDS,
  SECTION_LABEL_KEYS,
  UNIT_LABEL_KEYS,
  draftFieldValue,
  draftValueFromApi,
  formatFieldValue,
  isFieldDirty,
  sectionValues,
  serverFieldError,
  tagError,
  toDraft,
  validateSection,
  type DurationInput,
  type FieldKey,
  type Section,
  type SettingsDraft,
  type SettingsResponse,
  type SettingsValues,
} from "./schema";

/** 设置（规格「设置」）：分节导航 + 每节的当前值；有改动才出现底部保存条。 */
export default function Settings() {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  const [params, setParams] = useSearchParams();
  const rawSection = params.get("section");
  const section: Section = (SECTIONS as readonly string[]).includes(
    rawSection ?? "",
  )
    ? (rawSection as Section)
    : "registration";

  const fetcher = useCallback(
    () => adminGet<SettingsResponse>("/settings"),
    [],
  );
  const { data, error, loading, reload } = useAdminQuery(fetcher, [fetcher]);

  const [saved, setSaved] = useState<SettingsValues | null>(null);
  const [defaults, setDefaults] = useState<SettingsValues | null>(null);
  const [draft, setDraft] = useState<SettingsDraft | null>(null);
  const [serverErrors, setServerErrors] = useState<Record<string, string>>({});
  const [saveError, setSaveError] = useState<unknown>(null);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!data) return;
    // 状态更新推到 effect 之后：`react-hooks/set-state-in-effect` 禁止在 effect 体里
    // 裸调 setState，而这里本来就要把一次取数结果摊成几份本地状态。
    void Promise.resolve().then(() => {
      setSaved(data.values);
      setDefaults(data.defaults);
      setDraft(toDraft(data.values));
      setServerErrors({});
      setSaveError(null);
    });
  }, [data]);

  const setField = (field: FieldKey, value: unknown) => {
    setDraft((prev) =>
      prev
        ? ({
            ...prev,
            [section]: {
              ...(prev[section] as Record<string, unknown>),
              [field]: value,
            },
          } as SettingsDraft)
        : prev,
    );
    setServerErrors((prev) => {
      if (!(field in prev)) return prev;
      const next = { ...prev };
      delete next[field];
      return next;
    });
    setSaveError(null);
  };

  const resetField = (field: FieldKey) => {
    if (!defaults) return;
    const value = (defaults[section] as Record<string, unknown>)[field];
    setField(field, draftValueFromApi(field, value));
  };

  const cancel = () => {
    if (!saved) return;
    const baseline = toDraft(saved);
    setDraft((prev) =>
      prev
        ? ({
            ...prev,
            [section]: baseline[section],
          } as SettingsDraft)
        : prev,
    );
    setServerErrors({});
    setSaveError(null);
  };

  const save = async () => {
    if (!draft || !saved) return;
    const payload = sectionValues(section, draft);
    setSaving(true);
    setSaveError(null);
    setServerErrors({});
    try {
      const values = await saveSettingsSection(section, payload);
      const nextSaved = { ...saved, [section]: values } as SettingsValues;
      const nextDraft = toDraft(nextSaved);
      setSaved(nextSaved);
      setDraft((prev) =>
        prev
          ? ({
              ...prev,
              [section]: nextDraft[section],
            } as SettingsDraft)
          : prev,
      );
    } catch (cause) {
      if (cause instanceof SettingsValidationError) {
        const next: Record<string, string> = {};
        for (const fieldError of cause.errors) {
          if (
            Object.prototype.hasOwnProperty.call(
              FIELD_LABEL_KEYS,
              fieldError.field,
            )
          ) {
            const field = fieldError.field as FieldKey;
            next[field] = serverFieldError(field, fieldError.code, t);
          }
        }
        setServerErrors(next);
        if (Object.keys(next).length === 0) setSaveError(cause);
      } else {
        setSaveError(cause);
      }
    } finally {
      setSaving(false);
    }
  };

  if (error)
    return (
      <AdminShell title={t("adminSettings.title")}>
        <div className="mx-auto w-full max-w-[880px]">
          <CardLoadError
            error={error}
            what={t("adminSettings.loadFailedWhat")}
            onRetry={reload}
            retryDisabled={loading}
          />
        </div>
      </AdminShell>
    );

  const clientErrors = draft ? validateSection(section, draft, t) : {};
  const errors: Record<string, string> = {
    ...serverErrors,
    ...clientErrors,
  };
  const dirtyFields =
    draft && saved
      ? SECTION_FIELDS[section].filter((field) =>
          isFieldDirty(section, field, draft, saved),
        )
      : [];
  const invalidCount = dirtyFields.filter((field) => errors[field]).length;

  // 可信代理下面那行是这次请求的实际来源（不是设置），帮管理员判断该填什么。
  const requestNote: ReactNode = data
    ? data.request.xff.trim() === ""
      ? t("adminSettings.requestSeenNoXff", { remote: data.request.remote })
      : t("adminSettings.requestSeen", {
          remote: data.request.remote,
          xff: data.request.xff,
        })
    : undefined;

  // 控件下方的一行事实：空值的含义或这次请求的来源。
  const fieldNote = (field: FieldKey, value: unknown): ReactNode => {
    if (field === "trusted_proxies") return requestNote;
    if (field === "port_forward_domain" && String(value).trim() === "") {
      return t("adminSettings.portForwardDomainHint");
    }
    if (field === "release_base_url" && String(value).trim() === "") {
      return t("adminSettings.releaseBaseUrlHint");
    }
    if (field === "git_quota_bytes") return t("adminSettings.gitQuotaHint");
    return undefined;
  };

  const fieldProps = (field: FieldKey) => {
    const defaultValue = defaults
      ? (defaults[section] as Record<string, unknown>)[field]
      : undefined;
    return {
      id: `setting-${field}`,
      label: t(FIELD_LABEL_KEYS[field]),
      defaultText: formatFieldValue(field, defaultValue, t),
      dirty:
        draft && defaults
          ? isFieldDirty(section, field, draft, defaults)
          : false,
      onReset: () => resetField(field),
      error: errors[field] ?? null,
      testId: `setting-${field}`,
    };
  };

  const renderField = (field: FieldKey): ReactNode => {
    if (!draft) return null;
    const meta = FIELD_META[field];
    const value = draftFieldValue(draft, section, field);
    const common = fieldProps(field);
    switch (meta.kind) {
      case "toggle":
        return (
          <ToggleField
            key={field}
            {...common}
            value={value as boolean}
            onChange={(next) => setField(field, next)}
          />
        );
      case "duration":
        return (
          <DurationField
            key={field}
            {...common}
            value={value as DurationInput}
            units={meta.units}
            onChange={(next) => setField(field, next)}
          />
        );
      case "number":
      case "bytes":
        return (
          <NumberField
            key={field}
            {...common}
            value={value as string}
            unit={t(UNIT_LABEL_KEYS[meta.unit])}
            onChange={(next) => setField(field, next)}
          />
        );
      case "tags":
        return (
          <TagListField
            key={field}
            {...common}
            value={value as string[]}
            validate={(tag) => tagError(field, tag, t)}
            placeholder={t(
              field === "allowed_email_domains"
                ? "adminSettings.values.anyDomain"
                : "adminSettings.values.none",
            )}
            note={fieldNote(field, value)}
            onChange={(next) => setField(field, next)}
          />
        );
      case "text":
        return (
          <TextField
            key={field}
            {...common}
            value={value as string}
            onChange={(next) => setField(field, next)}
            note={fieldNote(field, value)}
          />
        );
    }
  };

  return (
    <AdminShell title={t("adminSettings.title")}>
      <div className="mx-auto flex min-h-full w-full max-w-[880px] flex-col gap-4">
        <SegmentedControl
          aria-label={t("adminSettings.title")}
          value={section}
          onValueChange={(next) =>
            setParams({ section: next }, { replace: true })
          }
          className={cn("self-start", isMobile && "flex-wrap")}
        >
          {SECTIONS.map((item) => {
            const count =
              draft && saved
                ? SECTION_FIELDS[item].filter((field) =>
                    isFieldDirty(item, field, draft, saved),
                  ).length
                : 0;
            return (
              <SegmentedControlItem key={item} value={item}>
                {t(SECTION_LABEL_KEYS[item])}
                {count > 0 ? (
                  <span
                    data-testid={`section-dirty-${item}`}
                    aria-hidden="true"
                    className="size-1.5 rounded-full bg-status-waiting"
                  />
                ) : null}
              </SegmentedControlItem>
            );
          })}
        </SegmentedControl>

        {saveError ? (
          <Alert variant="destructive">
            <AlertDescription className="flex min-w-0 flex-wrap items-center gap-3">
              <FailureNotice
                failure={describeFailure(saveError, {
                  t,
                  what: t("adminSettings.saveFailedWhat"),
                })}
                onRetry={() => void save()}
                retryDisabled={saving}
              />
            </AlertDescription>
          </Alert>
        ) : null}

        <section
          role="tabpanel"
          aria-label={t(SECTION_LABEL_KEYS[section])}
          aria-busy={!draft || undefined}
          className="flex flex-col gap-0.5 overflow-hidden rounded-lg"
        >
          {!draft
            ? [0, 1, 2, 3].map((index) => (
                <Skeleton key={index} className="h-14 rounded-none" />
              ))
            : RENDERED_FIELDS[section].map(renderField)}
        </section>

        <div className="flex-1" />
        {dirtyFields.length > 0 ? (
          <div
            data-testid="settings-savebar"
            className="sticky bottom-0 z-10 flex flex-wrap items-center gap-3 rounded-lg bg-popover px-4 py-3 text-popover-foreground shadow-overlay"
          >
            <span className="text-sm font-medium">
              {t("adminSettings.saveBar.dirty", { count: dirtyFields.length })}
            </span>
            {invalidCount > 0 ? (
              <span role="alert" className="text-xs text-destructive-text">
                {t("adminSettings.saveBar.invalid", { count: invalidCount })}
              </span>
            ) : null}
            <span className="flex-1" />
            <Button variant="outline" onClick={cancel} disabled={saving}>
              {t("adminSettings.saveBar.cancel")}
            </Button>
            <Button
              onClick={() => void save()}
              disabled={invalidCount > 0 || saving}
            >
              {t("adminSettings.saveBar.save")}
            </Button>
          </div>
        ) : null}
      </div>
    </AdminShell>
  );
}

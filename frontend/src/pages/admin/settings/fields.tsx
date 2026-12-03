/**
 * 设置页的控件：一行 = 标签 + 控件 +（与缺省值不同时）「默认 X / 恢复默认」+ 就地错误。
 *
 * 时长一律「数字 + 单位」，计数一律「数字 + 固定单位」；限流与网络两个分节下一版
 * 直接复用这里的件，不再各写一份行布局。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";

import {
  Button,
  Input,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Switch,
} from "@agentre-hub/agentre-ui";

import { TagInput } from "@/components/admin";

import {
  UNIT_LABEL_KEYS,
  type DurationInput,
  type DurationUnit,
} from "./schema";

export function FieldRow({
  id,
  label,
  defaultText,
  dirty,
  onReset,
  error,
  note,
  testId,
  children,
}: {
  id?: string;
  label: string;
  defaultText: string;
  dirty: boolean;
  onReset: () => void;
  error?: string | null;
  note?: ReactNode;
  testId?: string;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  return (
    <div
      data-testid={testId}
      className="flex flex-col gap-2 bg-field-fill px-4 py-3 md:flex-row md:items-start md:gap-6"
    >
      <div className="flex min-w-0 flex-1 flex-col gap-0.5 md:pt-2">
        <label htmlFor={id} className="text-sm font-medium text-foreground">
          {label}
        </label>
        {dirty ? (
          <span className="flex flex-wrap items-center gap-x-2 text-2xs text-muted-foreground">
            {t("adminSettings.defaultIs", { value: defaultText })}
            <Button
              variant="link"
              size="xs"
              className="h-auto p-0 text-2xs"
              onClick={onReset}
            >
              {t("adminSettings.reset")}
            </Button>
          </span>
        ) : null}
      </div>
      <div className="flex min-w-0 flex-col gap-1 md:items-end">
        <div className="flex flex-wrap items-center gap-2">{children}</div>
        {error ? (
          <p role="alert" className="text-xs text-destructive-text">
            {error}
          </p>
        ) : null}
        {note ? (
          <p className="text-2xs text-muted-foreground md:text-right">{note}</p>
        ) : null}
      </div>
    </div>
  );
}

interface BaseFieldProps {
  id: string;
  label: string;
  defaultText: string;
  dirty: boolean;
  onReset: () => void;
  error?: string | null;
  testId: string;
}

export function ToggleField({
  id,
  label,
  value,
  defaultText,
  dirty,
  onReset,
  onChange,
  error,
  testId,
}: BaseFieldProps & {
  value: boolean;
  onChange: (value: boolean) => void;
}) {
  return (
    <FieldRow
      id={id}
      label={label}
      defaultText={defaultText}
      dirty={dirty}
      onReset={onReset}
      error={error}
      testId={testId}
    >
      <Switch id={id} checked={value} onCheckedChange={onChange} />
    </FieldRow>
  );
}

export function DurationField({
  id,
  label,
  value,
  units,
  defaultText,
  dirty,
  onReset,
  onChange,
  error,
  testId,
}: BaseFieldProps & {
  value: DurationInput;
  units: readonly DurationUnit[];
  onChange: (value: DurationInput) => void;
}) {
  const { t } = useTranslation();
  return (
    <FieldRow
      id={id}
      label={label}
      defaultText={defaultText}
      dirty={dirty}
      onReset={onReset}
      error={error}
      testId={testId}
    >
      <Input
        id={id}
        inputMode="numeric"
        value={value.value}
        aria-invalid={error ? true : undefined}
        onChange={(event) => onChange({ ...value, value: event.target.value })}
        className="w-20 text-right tabular-nums"
      />
      <Select
        value={value.unit}
        onValueChange={(unit) =>
          onChange({ ...value, unit: unit as DurationUnit })
        }
      >
        <SelectTrigger className="w-28" aria-label={label}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {units.map((unit) => (
            <SelectItem key={unit} value={unit}>
              {t(UNIT_LABEL_KEYS[unit])}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </FieldRow>
  );
}

export function NumberField({
  id,
  label,
  value,
  unit,
  defaultText,
  dirty,
  onReset,
  onChange,
  error,
  testId,
}: BaseFieldProps & {
  value: string;
  unit: string;
  onChange: (value: string) => void;
}) {
  return (
    <FieldRow
      id={id}
      label={label}
      defaultText={defaultText}
      dirty={dirty}
      onReset={onReset}
      error={error}
      testId={testId}
    >
      <Input
        id={id}
        inputMode="numeric"
        value={value}
        aria-invalid={error ? true : undefined}
        onChange={(event) => onChange(event.target.value)}
        className="w-20 text-right tabular-nums"
      />
      <span className="w-28 text-xs text-muted-foreground">{unit}</span>
    </FieldRow>
  );
}

export function TagListField({
  id,
  label,
  value,
  defaultText,
  dirty,
  onReset,
  onChange,
  error,
  testId,
  validate,
  placeholder,
  note,
}: BaseFieldProps & {
  value: string[];
  onChange: (value: string[]) => void;
  validate: (value: string) => string | null;
  placeholder: string;
  note?: ReactNode;
}) {
  const { t } = useTranslation();
  return (
    <FieldRow
      id={id}
      label={label}
      defaultText={defaultText}
      dirty={dirty}
      onReset={onReset}
      error={error}
      note={note}
      testId={testId}
    >
      <div className="w-full md:w-80">
        <TagInput
          id={id}
          value={value}
          onChange={onChange}
          validate={validate}
          ariaLabel={t("adminSettings.tags.add", { field: label })}
          placeholder={placeholder}
        />
      </div>
    </FieldRow>
  );
}

export function TextField({
  id,
  label,
  value,
  defaultText,
  dirty,
  onReset,
  onChange,
  error,
  testId,
  note,
  placeholder,
}: BaseFieldProps & {
  value: string;
  onChange: (value: string) => void;
  note?: ReactNode;
  placeholder?: string;
}) {
  return (
    <FieldRow
      id={id}
      label={label}
      defaultText={defaultText}
      dirty={dirty}
      onReset={onReset}
      error={error}
      note={note}
      testId={testId}
    >
      <Input
        id={id}
        value={value}
        aria-invalid={error ? true : undefined}
        onChange={(event) => onChange(event.target.value)}
        placeholder={placeholder}
        className="w-full font-mono text-xs md:w-80"
      />
    </FieldRow>
  );
}

import { useId, type ComponentProps, type ReactNode } from "react";
import { useTranslation } from "react-i18next";

import { FieldError, Input, Label, cn } from "@agentre-hub/agentre-ui";

/** 原因码 → 框下那句话。认不出的只说不能用，不显示原因码。 */
export function useProblemText() {
  const { t } = useTranslation();
  return (field: string, code: string): string => {
    if (code === "out_of_range") {
      return t(
        field === "context_length"
          ? "adminModels.problem.contextRange"
          : "adminModels.problem.priceRange",
      );
    }
    const keys: Record<string, string> = {
      required: "adminModels.problem.required",
      not_finite: "adminModels.problem.notANumber",
      too_many_decimals: "adminModels.problem.tooManyDecimals",
      not_integer: "adminModels.problem.contextRange",
      no_wildcard: "adminModels.problem.noWildcard",
      too_broad: "adminModels.problem.tooBroad",
      never_matches: "adminModels.problem.neverMatches",
      too_long: "adminModels.problem.tooLong",
      invalid_url: "adminModels.problem.invalidUrl",
      invalid_date: "adminModels.problem.invalidDate",
      before_today: "adminModels.problem.beforeToday",
      duplicate_date: "adminModels.problem.duplicateDate",
      price_or_context_required: "adminModels.problem.nothingToStore",
      already_effective: "adminModels.problem.alreadyEffective",
    };
    return t(keys[code] ?? "adminModels.problem.other");
  };
}

/** 一个带标签与就地错误的输入框。 */
export function TextField({
  label,
  error,
  className,
  inputClassName,
  children,
  ...props
}: Omit<ComponentProps<typeof Input>, "onChange" | "className"> & {
  label: string;
  error?: string;
  className?: string;
  inputClassName?: string;
  onChange: (value: string) => void;
  /** 输入框下、错误上的说明。 */
  children?: ReactNode;
}) {
  const id = useId();
  const { onChange, ...input } = props;
  return (
    <div className={cn("flex min-w-0 flex-col gap-1.5", className)}>
      <Label htmlFor={id} className="text-xs text-muted-foreground">
        {label}
      </Label>
      <Input
        id={id}
        className={inputClassName}
        aria-invalid={error ? true : undefined}
        aria-describedby={error ? `${id}-error` : undefined}
        onChange={(e) => onChange(e.target.value)}
        {...input}
      />
      {children}
      {error ? (
        <FieldError id={`${id}-error`} className="text-xs">
          {error}
        </FieldError>
      ) : null}
    </div>
  );
}

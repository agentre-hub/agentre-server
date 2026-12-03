import { useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { X } from "lucide-react";

import { Button, Input, cn } from "@agentre-hub/agentre-ui";

/**
 * 标签输入（邮箱域名、可信代理）：Enter 或逗号添加，退格删掉最后一枚。
 *
 * `validate` 返回一句已经翻译好的原因就不收这一项，原因就地显示；通过返回 null。
 * 重复项（忽略大小写）直接并掉，避免「同一个域名写两遍」这类只会在保存后才咬人的错。
 */
export function TagInput({
  value,
  onChange,
  validate,
  ariaLabel,
  placeholder,
  id,
}: {
  value: string[];
  onChange: (next: string[]) => void;
  validate?: (tag: string) => string | null;
  ariaLabel: string;
  placeholder?: string;
  id?: string;
}) {
  const { t } = useTranslation();
  const generatedId = useId();
  const inputId = id ?? generatedId;
  const errorId = `${inputId}-error`;
  const [draft, setDraft] = useState("");
  const [error, setError] = useState<string | null>(null);
  const inputRef = useRef<HTMLInputElement>(null);

  const add = (raw: string) => {
    const tag = raw.trim();
    if (!tag) return;
    const reason = validate?.(tag) ?? null;
    if (reason) {
      setError(reason);
      return;
    }
    if (value.some((item) => item.toLowerCase() === tag.toLowerCase())) {
      setDraft("");
      setError(null);
      return;
    }
    onChange([...value, tag]);
    setDraft("");
    setError(null);
  };

  const remove = (index: number) => {
    onChange(value.filter((_, i) => i !== index));
    setError(null);
  };

  return (
    <div className="flex min-w-0 flex-col gap-1">
      <div
        className={cn(
          "flex min-h-9 min-w-0 flex-wrap items-center gap-1.5 rounded-md bg-field-fill px-2 py-1.5",
          "focus-within:focus-outline",
        )}
        onClick={() => inputRef.current?.focus()}
      >
        {value.map((tag, index) => (
          <span
            key={tag}
            className="inline-flex min-w-0 items-center gap-1 rounded-md bg-button-fill px-1.5 py-0.5 text-2xs text-foreground"
          >
            <span className="truncate">{tag}</span>
            <Button
              variant="ghost"
              size="icon-xs"
              className="size-4 shrink-0 text-muted-foreground hover:text-foreground"
              aria-label={t("adminShell.tagInput.remove", { value: tag })}
              onClick={(event) => {
                event.stopPropagation();
                remove(index);
              }}
            >
              <X className="size-3" aria-hidden="true" />
            </Button>
          </span>
        ))}
        <Input
          ref={inputRef}
          id={inputId}
          variant="inline"
          value={draft}
          aria-label={ariaLabel}
          aria-invalid={error ? true : undefined}
          aria-describedby={error ? errorId : undefined}
          placeholder={placeholder}
          className="h-6 min-w-[8rem] flex-1 px-1 py-0 text-xs"
          onChange={(event) => {
            setDraft(event.target.value);
            if (error) setError(null);
          }}
          onKeyDown={(event) => {
            if (event.key === "Enter" || event.key === ",") {
              event.preventDefault();
              add(draft);
              return;
            }
            if (event.key === "Backspace" && draft === "" && value.length > 0) {
              event.preventDefault();
              remove(value.length - 1);
            }
          }}
        />
      </div>
      {error ? (
        <p id={errorId} role="alert" className="text-2xs text-destructive-text">
          {error}
        </p>
      ) : null}
    </div>
  );
}

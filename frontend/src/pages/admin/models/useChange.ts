import { useCallback, useState } from "react";

import { ApiError } from "@/lib/api";
import { ADMIN_CODES } from "@/lib/errorCodes";

import {
  sendChange,
  type Change,
  type ChangeResult,
  type ModelItem,
} from "./api";

export type ChangeFailure =
  | { kind: "fields"; fields: Record<string, string> }
  | { kind: "nameTaken"; name: string }
  | { kind: "priceExists"; date: string }
  | { kind: "conflict" }
  | { kind: "other"; error: unknown };

function readFailure(error: unknown): ChangeFailure {
  if (error instanceof ApiError) {
    const data = (error.data ?? {}) as {
      errors?: { field: string; code: string }[];
      name?: string;
      effective_from?: string;
    };
    switch (error.code) {
      case ADMIN_CODES.AdminModelInvalid:
        return {
          kind: "fields",
          fields: Object.fromEntries(
            (data.errors ?? []).map((e) => [e.field, e.code]),
          ),
        };
      case ADMIN_CODES.AdminModelExists:
        return { kind: "nameTaken", name: data.name ?? "" };
      case ADMIN_CODES.AdminModelPriceExists:
        return { kind: "priceExists", date: data.effective_from ?? "" };
      case ADMIN_CODES.AdminModelConflict:
        return { kind: "conflict" };
    }
  }
  return { kind: "other", error };
}

/** 打开表单时那一项的名称与并发凭据，每个改动都要带上。 */
export function target(entry: ModelItem) {
  return { name: entry.name, version: entry.version };
}

/**
 * 一次改动的过程：先预演，问出会不会改旧账；需要确认的停在 `pending`，其余直接保存。
 */
export function useChange(onSaved: () => void) {
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<ChangeFailure | null>(null);
  const [pending, setPending] = useState<{
    change: Change;
    preview: ChangeResult;
  } | null>(null);

  const attempt = useCallback(async (work: () => Promise<void>) => {
    setBusy(true);
    setFailure(null);
    try {
      await work();
    } catch (error) {
      const next = readFailure(error);
      setFailure(next);
      // 冲突与传输失败留在确认框里说；指到表单的拒绝要回表单去改。
      if (next.kind !== "conflict" && next.kind !== "other") setPending(null);
    } finally {
      setBusy(false);
    }
  }, []);

  const save = useCallback(
    (change: Change) =>
      attempt(async () => {
        await sendChange(change, false);
        onSaved();
      }),
    [attempt, onSaved],
  );

  /** `always`：不论改不改旧账都要确认（删除、恢复内置）。 */
  const review = useCallback(
    (change: Change, always = false) =>
      attempt(async () => {
        const preview = await sendChange(change, true);
        if (always || preview.recalculate_from) {
          setPending({ change, preview });
          return;
        }
        await sendChange(change, false);
        onSaved();
      }),
    [attempt, onSaved],
  );

  const confirm = useCallback(() => {
    if (pending) void save(pending.change);
  }, [pending, save]);

  const cancel = useCallback(() => {
    setPending(null);
    setFailure(null);
  }, []);

  return { busy, failure, pending, save, review, confirm, cancel, setFailure };
}

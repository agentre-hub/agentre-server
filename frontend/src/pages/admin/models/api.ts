/** `/v1/admin/models*` 的请求与应答（契约在 internal/api/admin/models.go）。 */
import { adminGet, adminSend } from "@/lib/adminApi";

export const PRICE_CELLS = [
  "input",
  "output",
  "cache_read",
  "cache_write_5m",
  "cache_write_1h",
] as const;
export type PriceCell = (typeof PRICE_CELLS)[number];

export const CELL_LABELS: Record<PriceCell, string> = {
  input: "adminModels.cells.input",
  output: "adminModels.cells.output",
  cache_read: "adminModels.cells.cache_read",
  cache_write_5m: "adminModels.cells.cache_write_5m",
  cache_write_1h: "adminModels.cells.cache_write_1h",
};

export type PriceValues = Record<PriceCell, number | null>;

export interface ModelPrice extends PriceValues {
  effective_from: string;
  state: "pending" | "current" | "past";
  source_url: string;
  checked_on: string;
}

export interface ModelItem {
  name: string;
  series: boolean;
  vendor: string;
  has_builtin: boolean;
  price_adjusted: boolean;
  context_adjusted: boolean;
  context: { length: number; source_url: string; checked_on: string } | null;
  prices: ModelPrice[];
  version: string;
}

export interface ModelMatch {
  price: { entry: string; series: boolean; effective_from: string } | null;
  context: { entry: string; series: boolean; length: number } | null;
}

export interface ModelsResponse {
  today: string;
  models: ModelItem[];
  match: ModelMatch | null;
}

export interface SeriesMember {
  name: string;
  vendor: string;
  own_price: boolean;
  own_context: boolean;
  uses_price: boolean;
  uses_context: boolean;
}

export interface NamePreview {
  name: string;
  series: boolean;
  existing: string;
  models: SeriesMember[];
}

export interface AffectedModel {
  name: string;
  price_changes: boolean;
  price_entry: string;
  context_changes: boolean;
  context_entry: string;
}

export interface ChangeResult {
  recalculate_from: string;
  /** 早于那一天、没有其他生效价格的用量也会变。 */
  recalculates_earlier: boolean;
  affected_models: AffectedModel[];
}

/** 写接口的路径后缀；空串是添加。 */
export type ChangePath =
  | ""
  | "/reprice"
  | "/correct"
  | "/delete-price"
  | "/context"
  | "/restore"
  | "/delete";

export interface Change {
  path: ChangePath;
  body: Record<string, unknown>;
}

export function fetchModels(q: string) {
  return adminGet<ModelsResponse>("/models", { q: q || undefined });
}

export function fetchNamePreview(name: string) {
  return adminGet<NamePreview>("/models/name-preview", { name });
}

/** `dryRun` 只做校验与推算，不写库。 */
export function sendChange({ path, body }: Change, dryRun: boolean) {
  return adminSend<ChangeResult>("POST", `/models${path}`, {
    ...body,
    dry_run: dryRun,
  });
}

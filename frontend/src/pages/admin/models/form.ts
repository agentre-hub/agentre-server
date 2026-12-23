/**
 * 表单里的文字 → 请求里的值。只做边填边需要知道的检查，名称与系列写法一律问服务端；
 * 能不能保存由服务端的同一套规则最后说了算。
 */
import { PRICE_CELLS, type PriceCell, type PriceValues } from "./api";

/** 原因码与服务端 `data.errors[].code` 同一套。 */
export type Problem =
  | "required"
  | "not_finite"
  | "out_of_range"
  | "too_many_decimals"
  | "not_integer"
  | "invalid_url"
  | "invalid_date"
  | "before_today"
  | "price_or_context_required";

export type PriceTexts = Record<PriceCell, string>;
export type Problems = Partial<Record<string, string>>;

export const EMPTY_CELLS: PriceTexts = {
  input: "",
  output: "",
  cache_read: "",
  cache_write_5m: "",
  cache_write_1h: "",
};

export const REQUIRED_CELLS: ReadonlySet<PriceCell> = new Set([
  "input",
  "output",
]);

const PLAIN_NUMBER = /^[+-]?(\d+\.?\d*|\.\d+)$/;

export function cellTexts(price: PriceValues): PriceTexts {
  const text = { ...EMPTY_CELLS };
  for (const cell of PRICE_CELLS) text[cell] = String(price[cell] ?? "");
  return text;
}

export function hasAnyCell(texts: PriceTexts): boolean {
  return PRICE_CELLS.some((cell) => texts[cell].trim() !== "");
}

function checkCell(cell: PriceCell, raw: string) {
  const text = raw.trim();
  if (text === "") {
    return {
      value: null,
      problem: REQUIRED_CELLS.has(cell) ? "required" : undefined,
    } as const;
  }
  const value = Number(text);
  let problem: Problem | undefined;
  if (!PLAIN_NUMBER.test(text)) problem = "not_finite";
  else if (value < 0 || value > 10_000) problem = "out_of_range";
  else if ((text.split(".")[1] ?? "").replace(/0+$/, "").length > 6)
    problem = "too_many_decimals";
  return { value: problem ? null : value, problem };
}

export function checkCells(texts: PriceTexts, problems: Problems): PriceValues {
  const values = {} as PriceValues;
  for (const cell of PRICE_CELLS) {
    const { value, problem } = checkCell(cell, texts[cell]);
    values[cell] = value;
    if (problem) problems[cell] = problem;
  }
  return values;
}

/** 空串 = 不知道（null）。千分位与空格照收。 */
export function checkContextLength(
  raw: string,
  problems: Problems,
): number | null {
  const text = raw.replace(/[,\s]/g, "");
  if (text === "") return null;
  const value = Number(text);
  let problem: Problem | undefined;
  if (!PLAIN_NUMBER.test(text)) problem = "not_finite";
  else if (value < 1_000 || value > 100_000_000) problem = "out_of_range";
  else if (!Number.isInteger(value)) problem = "not_integer";
  if (problem) problems.context_length = problem;
  return value;
}

export function checkSource(raw: string, problems: Problems): string {
  const text = raw.trim();
  if (text === "") {
    problems.source_url = "required";
    return text;
  }
  try {
    const url = new URL(text);
    if (url.protocol !== "http:" && url.protocol !== "https:") throw url;
  } catch {
    problems.source_url = "invalid_url";
  }
  return text;
}

/** `notBefore` 给了就不许早于它（调价不能早于今天）。 */
export function checkDate(
  day: string,
  problems: Problems,
  notBefore?: string,
): void {
  if (day === "") problems.effective_from = "required";
  else if (notBefore && day < notBefore)
    problems.effective_from = "before_today";
}

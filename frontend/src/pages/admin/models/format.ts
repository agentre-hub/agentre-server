/** 上下文长度按整数分节写；不知道写「–」。 */
export const EMPTY_CELL = "–";

export function contextText(length: number): string {
  return length.toLocaleString("en-US");
}

/** 单价照原样写（美元 / 百万 token，最多 6 位小数）；没填写「–」。 */
export function priceText(value: number | null | undefined): string {
  return value == null ? EMPTY_CELL : String(value);
}

/** 完整统计的四个视图；`sessions` 是默认，不写进地址。 */
export const STATS_VIEWS = ["sessions", "tokens", "bill", "prices"] as const;
export type StatsView = (typeof STATS_VIEWS)[number];

/** 地址里的 `view`；没写或认不得的都是会话视图。 */
export function statsViewOf(value: string | null): StatsView {
  return STATS_VIEWS.find((view) => view === value) ?? "sessions";
}

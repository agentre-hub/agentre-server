import type { EarlierState } from "@/components/session/useTranscriptScrollback";

/** 从对话的开头起全都载入了。数轮次、合计用量只有这时才准。 */
export function historyComplete(earlier: EarlierState): boolean {
  return earlier.source !== "none" && !earlier.hasBefore;
}

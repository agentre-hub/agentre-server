import type {
  SendSurfaceReplyInput,
  SurfaceRepliesPort,
  TranscriptPorts,
} from "@agentre-hub/agentre-ui";
import { useMemo, type RefObject } from "react";

export interface SurfaceReplyPortsParams {
  /** 此刻不能发送的真实原因（已本地化）；能发送时不给。 */
  unavailableReason?: string;
  sendRef: RefObject<(input: SendSurfaceReplyInput) => Promise<void>>;
  /** 还排着队、没有进入对话的回话。 */
  queued: NonNullable<SurfaceRepliesPort["queued"]>;
}

/**
 * 给转录端口装上「界面插件发消息」。能不能发取决于中继连接，而端口的其余部分在连接之前就有，
 * 所以单独叠在 `base` 上。只在 `base` 或原因变化时换新对象：转录每一行都按它做 memo。
 */
export function useSurfaceReplyPorts(
  base: TranscriptPorts,
  { unavailableReason, sendRef, queued }: SurfaceReplyPortsParams,
): TranscriptPorts {
  return useMemo(
    () => ({
      ...base,
      surfaceReplies: {
        unavailableReason,
        async send(input) {
          if (unavailableReason) throw new Error(unavailableReason);
          await sendRef.current(input);
        },
        queued,
      },
    }),
    [base, queued, sendRef, unavailableReason],
  );
}

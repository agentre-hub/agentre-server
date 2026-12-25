import type {
  SendSurfaceReplyInput,
  SurfaceRepliesPort,
  TranscriptPorts,
} from "@agentre-hub/agentre-ui";
import { useMemo, type RefObject } from "react";

import { isComposeReadonly } from "@/components/session/SessionComposerBand";
import type { SessionViewStatus } from "@/lib/sessionView";

export interface SurfaceReplyPortsParams {
  /** 此刻不能发送的真实原因（已本地化）；能发送时不给。 */
  unavailableReason?: string;
  /** 输入框换成只读条的那几档里，插件自带页面不能调工具，也不能填输入框。 */
  status: SessionViewStatus;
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
  { unavailableReason, status, sendRef, queued }: SurfaceReplyPortsParams,
): TranscriptPorts {
  const composeReadonly = isComposeReadonly(status);
  return useMemo(
    () => ({
      ...base,
      ...(composeReadonly
        ? { callPluginPage: undefined, fillComposer: undefined }
        : null),
      surfaceReplies: {
        unavailableReason,
        async send(input) {
          if (unavailableReason) throw new Error(unavailableReason);
          await sendRef.current(input);
        },
        queued,
      },
    }),
    [base, composeReadonly, queued, sendRef, unavailableReason],
  );
}

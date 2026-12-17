import { useMemo, type ReactNode } from "react";
import { useNavigate } from "react-router-dom";

import {
  ReviewViewerContext,
  TranscriptPortsProvider,
  type ReviewNav,
  type ReviewOrigin,
  type TranscriptPorts,
} from "@agentre-hub/agentre-ui";

import { sessionAddress } from "@/lib/sessionAddress";
import { createServerTranscriptPorts } from "@/lib/transcriptPorts";

const REVIEW_VIEWER = { localIsViewer: false };

function readOnly(): never {
  throw new Error("Review markdown rendered read-only");
}

const REVIEW_TRANSCRIPT_PORTS: TranscriptPorts = createServerTranscriptPorts({
  submitToolPermission: readOnly,
  submitAnswer: readOnly,
  submitToolApproval: readOnly,
});

/**
 * 控制台里画共享审阅组件要的那两层环境，审阅页与对话侧边共用：
 * - `localIsViewer: false`：桌面机器显示设备名而不是「本机」；
 * - 审阅里的 Markdown 经转录端口渲染，它在这里只读。
 */
export function ReviewHost({ children }: { children: ReactNode }) {
  return (
    <ReviewViewerContext.Provider value={REVIEW_VIEWER}>
      <TranscriptPortsProvider ports={REVIEW_TRANSCRIPT_PORTS}>
        {children}
      </TranscriptPortsProvider>
    </ReviewViewerContext.Provider>
  );
}

/** 一份审阅在审阅模块里的地址。给了 `file` 就落在「文件」页签的那个文件上。 */
export function reviewAddress(reviewId: string, file?: string): string {
  const base = `/reviews/${encodeURIComponent(reviewId)}`;
  return file ? `${base}?tab=files&file=${encodeURIComponent(file)}` : base;
}

export function useReviewNav(): ReviewNav {
  const navigate = useNavigate();
  return useMemo(
    () => ({
      toList: () => navigate("/reviews"),
      toDetail: (reviewId) => navigate(reviewAddress(reviewId)),
      openSession: (sessionId: string, origin?: ReviewOrigin) => {
        // 来源会话带着承载机器的设备 id 时走会话地址的寻址参数；已保存 / 镜像会话没有它时保持普通地址。
        const raw = origin?.kind === "session" ? origin.device : undefined;
        const device = raw && /^\d+$/.test(raw) ? Number(raw) : undefined;
        navigate(
          sessionAddress(
            sessionId,
            device !== undefined && device > 0 ? { device } : {},
          ),
        );
      },
      openTask: (taskId) =>
        navigate(`/issues?task=${encodeURIComponent(taskId)}`),
    }),
    [navigate],
  );
}

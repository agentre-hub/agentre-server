/**
 * 那台机器此刻在等的请求 → 共享包的 canonical 块。
 *
 * 转录里的审批卡与提问卡由共享包的 `reduceFrames` 从**事件流**归约出来，包的
 * `CanonicalToolRouter` 据此渲染；待决策面板的数据来自**一次 RPC**
 * （`runtime.session.pendingWaiters`，解码在 `waitingRequests.ts`）。这个模块把后者
 * 搬成同一形态，两条来源汇进同一批组件。
 *
 * **两份清单仍然不合并**（见 `SessionDetailView` 里 `panelWaiters` 的说明）：
 * 事件流画得出的那些由转录承担，waiters 只补它画不出的。这里消掉的是画法，
 * 不是来源。
 */
import type { TranscriptBlock } from "@agentre-hub/agentre-ui";

import type { WaitingRequest } from "@/lib/waitingRequests";

/**
 * 一张待决卡。`requestId` 单独拎出来是给宿主做 key 与预检用的 —— 从块里再挖一次
 * 要穿两层可选字段，而调用方本来就需要它。
 */
export interface WaiterBlock {
  requestId: string;
  block: TranscriptBlock;
}

/**
 * 没有请求号的一律跳过：没有它就无从提交，包的卡片自己也会 `return null`。
 * 与其渲染一张点不动的卡，不如不出。
 */
export function waiterBlocks(
  requests: readonly WaitingRequest[],
): WaiterBlock[] {
  return requests
    .filter((r) => r.requestId)
    .map((r) => ({ requestId: r.requestId, block: toBlock(r) }));
}

// type 与归约器给事件流那条一致：卡片的路由只看 canonical，但保持同名让两条来源
// 在 devtools 里也认得出是同一种东西。
function toBlock(r: WaitingRequest): TranscriptBlock {
  if (r.kind === "permission") {
    const toolPermission = {
      requestId: r.requestId,
      toolName: r.toolName,
      toolInput: r.toolInput,
    };
    return {
      type: "tool_permission_request",
      toolPermission,
      canonical: { kind: "tool.permission", toolPermission },
    };
  }
  const ask = { requestId: r.requestId, questions: [...r.questions] };
  return {
    type: "ask_user_question",
    askUserQuestion: ask,
    canonical: { kind: "user.ask", userAsk: ask },
  };
}

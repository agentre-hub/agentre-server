/**
 * 待决策提交的公共部分：对话页（`useSessionDecisionPorts`）与待处理卡片
 * （`attentionFeed`）往设备上发的是同两个请求。
 */
import { isRelayRequestTimeout } from "@/lib/dispatch";

/** 请求里指代一条对话的那两格。省略发起端 = 「调用方自己的对端」，不是「不知道」。 */
export function decisionTarget(
  conversationId: string,
  peerFingerprint?: string,
): { conversationId: string; peerFingerprint?: string } {
  return {
    conversationId,
    ...(peerFingerprint ? { peerFingerprint } : {}),
  };
}

/** 共享包的答案 → 线上的答案。 */
export function wireAnswers(
  answers:
    | readonly { questionIndex: number; labels: string[]; otherText?: string }[]
    | undefined,
): { questionIndex: number; labels: string[]; otherText: string }[] {
  return (answers ?? []).map((a) => ({
    questionIndex: a.questionIndex,
    labels: a.labels,
    otherText: a.otherText ?? "",
  }));
}

/**
 * 把中继的「等应答超时」改写成共享包认得的超时错误（名字带 Timeout）：包据此写
 * 「没收到确认，可能已经生效」，而不是「没成功」。别的失败原样冒泡。
 */
export async function withTimeoutName<T>(call: () => Promise<T>): Promise<T> {
  try {
    return await call();
  } catch (error) {
    if (isRelayRequestTimeout(error)) {
      const timeout = new Error(error.message, { cause: error });
      timeout.name = "RequestTimeoutError";
      throw timeout;
    }
    throw error;
  }
}

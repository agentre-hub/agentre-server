import { CircleAlert, Copy, RotateCw, TriangleAlert, X } from "lucide-react";
import { useTranslation } from "react-i18next";

import {
  Button,
  ChatMessage,
  copyTextWithToast,
  type ChatImageAttachment,
} from "@agentre-hub/agentre-ui";

import SendAttachments from "@/components/session/SendAttachments";
import { useIsMobile } from "@/components/use-is-mobile";
import type { SendFailureKind } from "@/lib/sessionView";
import { syncVersionMismatchText } from "@/lib/syncVersionMismatch";
import type { SyncVersions } from "@/lib/syncVersionMismatch";

/**
 * 一条没发出去的消息（规格 2026-08-21 决策 7）。
 *
 * 它取代的是输入框下沿那行 11px 小红字。三处不同：
 *
 *  1. **用户写的字留在屏幕上**，复制得走。此前 `AIChatInput` 在提交时就把输入
 *     清空了（`composerText()` 断言的就是这件事），而文案却说「草稿已保留」——
 *     那句话是假的。
 *  2. **按分类给不同的主动作。** `classifySendFailure` 早就分出了 transport 与
 *     rejected，而 `sessionView.ts` 的注释写明 transport **不能**直接重发：请求
 *     可能已经送达，重发会多出一条消息。此前两类共用一句「…请重试」。
 *  3. 它站在转录流里，跟别的消息同一个位置——那条消息本来就属于那里。
 *
 * 「同一个位置」这一条现在是**真的**了：外壳换成共享包的 `ChatMessage
 * variant="user"`，与转录里一条真用户消息同一个组件——同样的「我」头像、同样的
 * 行首对齐。此前它虽然站在流里，却是一枚右对齐气泡（`max-w-[84%] self-end`），
 * 而包的转录里一条消息都不贴右；「没发出去的那句」与「发出去了的那句」因此在同
 * 一列里长得不是一个东西。换的只有外壳，下面三类的分工一个字没动。
 *
 * `executionUnavailable` 不走这里：它已经有自己的横幅（B 档），再来一个气泡就是
 * 同一件事说两遍。
 */
export interface FailedSend {
  id: string;
  text: string;
  /**
   * `executionUnavailable` 由横幅承接，不进这里。
   *
   * `notSent` 不来自 `classifySendFailure`：它是**一次请求都没发出去**——重连期间
   * 排着队、而连接最后彻底断了（决策 6）。与 `transport` 分开是要紧的：那一类
   * 「可能已经送达」，这一类明确没有，所以重发是干净的。
   *
   * `imageWhileRunning` 同样不来自 `classifySendFailure`,同样是「一次请求都没发
   * 出去」——但**原因不是连接**:这一轮还在跑,而插话（`runtime.steer`）的参数里
   * 只有 `text`,图带不动。它此前混在 `transport` 里,于是气泡说「连接断了,可能
   * 已经送达,再发一次可能变成两条」,三件事全是假的。
   *
   * `sessionRunning` 是 agentred 明说的「会话运行中」（-32016）：这条会话上已经有一轮
   * 在跑，而它拒绝再开一轮、回落的插话也没被收下。同样是「一次请求都没落地」，重发是
   * 干净的 —— 等那一轮跑完。文案在 `console.sendFailure.sessionRunning`。
   *
   * `engineProfileUnavailable` 是 agentred 明说的「这台设备上没有这个会话的引擎配置」
   * （-32017）：拒在任何动作之前，什么都没发出去。文案在 `console.sendFailure`。
   *
   * `syncVersionMismatch` 是 -32009：agentred 与 server 的同步契约版本不一致，
   * 同样在送出之前就拒了。两端版本随失败一起存进发件箱。
   */
  kind:
    | Exclude<SendFailureKind, "executionUnavailable">
    | "notSent"
    | "imageWhileRunning"
    | "sessionRunning"
    | "engineProfileUnavailable"
    | "syncVersionMismatch";
  /** -32009 的两端版本；读不出来就没有。 */
  syncVersions?: SyncVersions;
  /** 对端自己的说明（仅 rejected 有），它已按自己的语言本地化过。 */
  detail?: string;
  /**
   * 这条消息带着的图。
   *
   * 与 `text` 同等要紧:输入框在提交那一刻已经被 `ChatComposer` 清空,这里不留着
   * 的话它就真的没了,而那颗「重发」会发出一条**和用户写的不一样**的消息。
   */
  images?: ChatImageAttachment[];
  /**
   * 这条消息交给中继的那一刻（Unix 毫秒，本机钟）。只有 `transport` 带它：转录里出现
   * 内容一致、时间不早于它的用户消息时，这条「可能已送达」就收起（规格 2026-11-25
   * K4，见 deliveredFailureIds）。没有这一格的（旧记录）一直留着。
   */
  handedOffAt?: number;
}

/**
 * agentred 用专属码说清原因的那两类，文案是控制台自己的口径；别的在 session 模块，按 kind
 * 拼键名。这里写全键名，不拼：「无人引用」守卫要在源码里找得到它们。
 */
const CODED_COPY: Partial<
  Record<FailedSend["kind"], { title: string; body: string }>
> = {
  sessionRunning: {
    title: "console.sendFailure.sessionRunning.titleUnknown",
    body: "console.sendFailure.sessionRunning.body",
  },
  engineProfileUnavailable: {
    title: "console.sendFailure.engineProfileUnavailable.titleUnknown",
    body: "console.sendFailure.engineProfileUnavailable.body",
  },
};

export default function SendFailureBubble({
  failure,
  machineName,
  busy,
  onRetry,
  onDiscard,
  align,
}: {
  failure: FailedSend;
  machineName?: string;
  busy?: boolean;
  /**
   * 与发送中那一条同一个对齐（规格 2026-11-25 H8：手机 `end`）。发送失败时它就站在
   * 发送中那一条原来的位置上，不该跳到另一侧。不传 = 起始侧。
   */
  align?: "start" | "end";
  onRetry: () => void;
  onDiscard: () => void;
}) {
  const { t } = useTranslation();
  // 手机上点按区 44px（规格 2026-11-25 硬约束）；桌面照旧。
  const touchTarget = useIsMobile() ? "min-h-11" : undefined;

  /**
   * 把这条没发出去的文本交给剪贴板。
   *
   * 走共享包的 `copyTextWithToast` 而不是自己摸 `navigator.clipboard`：本站是
   * http 部署的常客，那里 Clipboard API 整个对象都不存在，直接摸（哪怕带可选链）
   * 的结果是**一声不吭地什么都没发生**——按钮看着按下去了，粘贴出来是空的。
   * 包里那层有 `execCommand` 兜底，复制得成。
   *
   * 回执只能是 toast：这条气泡站在转录流里，会随着新消息滚出视野，没有地方留
   * 一个就地的「已复制」（设备指引那处的按钮一直在屏上，所以那边用得起内联态）。
   */
  async function copyText() {
    await copyTextWithToast(failure.text, {
      successTitle: t("session.sendFailure.copied"),
      errorTitle: t("session.sendFailure.copyFailed"),
    });
  }

  // 只有 transport 那一类要先看一眼：另外几类都没走到对端，重发是干净的。
  const transport = failure.kind === "transport";
  // 「没走到对端」的那几类:说的是一件还能重来的事,不用惊叹号那副样子。
  const coded = CODED_COPY[failure.kind];
  // -32009 的正文要带两端版本，不是固定的一条 body。
  const syncMismatch = failure.kind === "syncVersionMismatch";
  const neverLeft =
    coded !== undefined ||
    syncMismatch ||
    failure.kind === "notSent" ||
    failure.kind === "imageWhileRunning";
  const Icon = transport || neverLeft ? CircleAlert : TriangleAlert;

  const title = neverLeft
    ? t(coded?.title ?? `session.sendFailure.${failure.kind}.titleUnknown`)
    : machineName
      ? t(`session.sendFailure.${failure.kind}.title`, { machine: machineName })
      : t(`session.sendFailure.${failure.kind}.titleUnknown`);

  return (
    <ChatMessage
      variant="user"
      align={align}
      // author / avatar 在 user 档上不被使用（包自己画中性的「我」），类型上必填。
      author=""
      avatar={null}
      // 没发出去，也就没有「什么时候发的」。不编一个时刻。
      time=""
      role="alert"
      data-testid="send-failure"
      data-failure-kind={failure.kind}
      // 外层**不吃** padding/border：它们会把整行（含头像）一起往右推，「我」那
      // 一列就与相邻的真消息错开一格 —— 而这一轮要的正是同一列。记号落在正文
      // 那一列里（见下面的包裹层）。
      className="py-0.5"
      meta={
        <div className="flex flex-wrap gap-1.5">
          {/* transport 的主动作是「检查后重发」而不是「重发」：先补一次转录，
              确认那条到底有没有落地。默认动作不该是一个可能发出两条的操作。 */}
          <Button
            size="xs"
            variant={transport ? "outline" : "default"}
            className={touchTarget}
            data-testid="send-failure-retry"
            disabled={busy}
            onClick={onRetry}
          >
            <RotateCw aria-hidden="true" className="size-3" />
            {t(
              transport
                ? "session.sendFailure.recheck"
                : "session.sendFailure.resend",
            )}
          </Button>
          <Button
            size="xs"
            variant="ghost"
            className={touchTarget}
            data-testid="send-failure-copy"
            onClick={() => void copyText()}
          >
            <Copy aria-hidden="true" className="size-3" />
            {t("session.sendFailure.copy")}
          </Button>
          <Button
            size="xs"
            variant="ghost"
            className={touchTarget}
            data-testid="send-failure-discard"
            onClick={onDiscard}
          >
            <X aria-hidden="true" className="size-3" />
            {t("session.sendFailure.discard")}
          </Button>
        </div>
      }
    >
      {/* 红底只占正文这一列，不把头像一起圈进去；红底自己就够说「没发出去」，
          不再围一圈红边（规格 2026-10-15「无边框改版」）。 */}
      <div className="rounded-lg bg-destructive-soft px-3 py-2">
        <p className="mb-1 flex items-center gap-1.5 text-2xs font-semibold text-destructive-text">
          <Icon aria-hidden="true" className="size-3 shrink-0" />
          {title}
        </p>
        <SendAttachments images={failure.images} />
        {/* 用户自己写的那段字。动态内容，不进 t(...)。 */}
        <p className="whitespace-pre-wrap break-words text-foreground">
          {failure.text}
        </p>
        <p className="mt-1.5 text-2xs leading-relaxed text-muted-foreground">
          {transport ? (
            t("session.sendFailure.transport.body")
          ) : syncMismatch ? (
            syncVersionMismatchText(failure.syncVersions ?? null)
          ) : neverLeft ? (
            t(coded?.body ?? `session.sendFailure.${failure.kind}.body`)
          ) : failure.detail ? (
            // 「它说：」标出这是**那台机器的原话**，不是本站的判断。对端已经按它
            // 自己的语言本地化过，原样转述，不替换成我们编的故事。
            <>
              {t("session.sendFailure.rejected.said")}
              <span className="text-foreground">{failure.detail}</span>
            </>
          ) : (
            t("session.sendFailure.rejected.body")
          )}
        </p>
      </div>
    </ChatMessage>
  );
}

import { type ReactNode, type RefObject } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { CircleAlert, Lock, Square } from "lucide-react";

import {
  Button,
  isPendingToolPermission,
  QueuedMessagesBar,
  Spinner,
  ToolPermissionDock,
  TranscriptPortsProvider,
  type ChatComposerHandle,
  type ChatComposerSubmit,
  type QueuedItem,
  type SteerDeliveryMode,
  type TranscriptBlock,
  type TranscriptMessage,
  type TranscriptPorts,
} from "@agentre-hub/agentre-ui";

import { computeContextUsage, formatRelativeTime } from "@/lib/sessionView";
import { useIsMobile } from "@/components/use-is-mobile";
import { usePutBackUndelivered } from "@/components/session/useSteerQueue";
import { TranscriptSessionId } from "@/components/session/transcriptFrame";
import { useSessionComposerModule } from "@/components/session/useSessionComposerModule";

import type { PermissionModeMeta } from "@/lib/backendCapabilities";
import type { SessionViewStatus } from "@/lib/sessionView";

/*
  输入框单独切一个 chunk。它背后是 TipTap（8 个 @tiptap/* 包），量下来给产物加了
  663 kB 原始 / **252 kB gzip** —— 而登录、总览、设备、组织这些页一次都用不到它。
  这份产物要 //go:embed 进 Go 二进制，每 KB 都进镜像。切出去之后入口回到
  455 kB gzip，那 251 kB 只在真的打开一条对话时才取。

  **不用 React.lazy + Suspense**，理由是硬的：Suspense 揭示内容走的是 Offscreen 的
  `reappearLayoutEffects` / `reconnectPassiveEffects` 路径，会把子树的 effect 重跑
  一遍，而共享包的 `AIChatInput` 在那条路径上拿到的是已经销毁的 editor —— 实测崩在
  「The editor view is not available」与「Cannot read properties of null (reading
  'commands')」，整棵 React 树被卸掉、页面白屏。StrictMode 下这条路径必走，所以
  `make dev` 一点开对话就是白屏。直接 import() 到 state 里再渲染就没有「揭示」这一步。

  代价是打开一条对话时输入框比其余部分晚一步出现，所以未到位时摆一个**等高**的
  占位条：不占位的话那一带会先塌下去再弹回来。
*/
/**
 * 输入框那一带换成**只读条**的三档（规格 2026-08-21 决策 4 / 5）。
 *
 * 判据是「等下去也不会变」：机器不在、App 没开、设备已移除。摆一个永远灰着的
 * 输入框是在暗示「也许待会儿能用」，而这三档里前两档要等的是那台机器、第三档
 * 要等重新配对。
 *
 * `lost` 与 `pinnedAgentredUnavailable` **不**在其中：前者按一下「重新连接」就
 * 可能恢复，后者是这条会话暂时写不进去，输入框停用着就够了。
 *
 * 原因只在横幅里说一遍——此前这里还有一段 `composeUnavailable` 长文案，与横幅
 * 讲同一件事却换了套措辞，读者会当成两个问题（决策 5）。手机上离线那一档不挂横幅
 * （规格 2026-11-05 决策 8），说的地方就只剩这条只读带和页头的状态字。
 *
 * 详情视图也读它：只读条占着这一位时审批不停靠（见 pickDockedPermission）。
 */
export function isComposeReadonly(status: SessionViewStatus): boolean {
  return (
    status === "machineOffline" ||
    status === "desktopAppNotRunning" ||
    status === "deviceRevoked"
  );
}

/** 停靠到输入框位置的那一条待决工具权限请求，以及它所在的助手消息。 */
export interface DockedPermission {
  toolBlock: TranscriptBlock;
  messageId: number;
}

/**
 * 手机上要停靠的那条审批（规格 2026-11-05「底部停靠区 · 等你审批」）：转录里最早
 * 一条还没决定的工具权限请求。提问与计划审批不算（`isPendingToolPermission`），
 * 它们留在转录里作答。没有就是 null，停靠区回到输入框。
 *
 * `skip` 里的那几条不停靠：本地先画出来、问过之后那台机器已经不在等的审批（规格
 * 2026-11-25 d9「不再等则收起」）。
 */
export function pickDockedPermission(
  messages: readonly TranscriptMessage[],
  skip?: ReadonlySet<string>,
): DockedPermission | null {
  for (const message of messages) {
    for (const block of message.blocks) {
      if (
        isPendingToolPermission(block) &&
        !skip?.has(dockedRequestId(block))
      ) {
        return { toolBlock: block, messageId: message.id };
      }
    }
  }
  return null;
}

/**
 * 一条工具权限块的请求号（`isPendingToolPermission` 认的同一格：canonical 的
 * `tool.permission` 载荷）。共享包没有导出它的读取器，这里只读这一格。
 */
export function dockedRequestId(block: TranscriptBlock): string {
  const canonical = (
    block as {
      canonical?: { kind?: string; toolPermission?: { requestId?: string } };
    }
  ).canonical;
  return canonical?.kind === "tool.permission"
    ? (canonical.toolPermission?.requestId ?? "")
    : "";
}

export interface SessionComposerBandProps {
  did: number;
  sid: string;
  status: SessionViewStatus;
  /** 贴底与否决定这一带的上边界（规格 2026-08-23 决策 6）。 */
  atBottom: boolean;
  machineName: string | undefined;
  /** 那台机器最后在线的时刻（Unix 毫秒）；只读带上写「最后在线 …」。取不到就不写。 */
  machineLastSeenMs?: number;
  backendType: string | undefined;
  /**
   * 「问哪台机器要 Skill 补全」的三样事实，原样透传给输入框（见 SessionComposer 的
   * `useSessionSkillCommands`）。它们不在这一带用，只是这一带是唯一的必经之路。
   */
  agentSyncId: string | undefined;
  targetFingerprint: string | undefined;
  cwd: string | undefined;
  /** @ 菜单要提及的 Agent 清单（账号级）。 */
  agents: { name: string; avatar_color?: string }[];
  /** 上下文用量按它与窗口算；「这条会话启动过没有」也读它的条数。 */
  messages: TranscriptMessage[];
  contextWindow: number;
  sending: boolean;
  onSubmit: (text: string, images?: ChatComposerSubmit["images"]) => void;
  /** 这一轮在跑：提交位让给停止键（见 SessionComposer 的同名三格）。 */
  running: boolean;
  /** 不给 = 这个后端明确停不了，提交位不摆停止键。 */
  onStop?: () => void;
  stopping: boolean;
  permissionMode: string;
  permissionModeMeta: PermissionModeMeta | null | undefined;
  permissionError: string | null;
  onPermissionModeChange: (value: string) => void;
  /** 模型控件由详情视图拼好交进来：改模型要写两台机器，那是它的事。 */
  modelControl: ReactNode;
  /** 思考力度控件同理（同样是两台机器都要写）；后端不支持时详情视图给 null。 */
  reasoningEffortControl: ReactNode;
  /** 当前生效模型标为不支持图片时的展示名；挂图时由输入框就地提示。 */
  textOnlyModelName?: string;
  /** 这一轮里排着的那几条插话；空队列时那一条自己不渲染。 */
  queued: QueuedItem[];
  /** 没有送到、等用户处置的那几条。 */
  undelivered: QueuedItem[];
  /** 此刻发出的消息默认怎么送达（见 useSessionDelivery）；发送键的提示据此写。 */
  runningDelivery?: "insert" | "after_turn";
  onCancelQueued: (id: string) => void;
  /** 把这一条撤回到输入框：从执行端领回来的文字与图片接在草稿后面。 */
  onWithdrawQueued: (id: string) => void;
  /** 改送达方式；`now` 即「立即」。 */
  onChangeQueuedMode: (id: string, mode: SteerDeliveryMode) => void;
  onClearQueued: () => void;
  onRestoreUndelivered: () => void;
  onDiscardUndelivered: () => void;
  /** 手机：自动领回这几条没送到的；没领成为 false。 */
  onPutBackUndelivered: (ids: string[]) => Promise<boolean>;
  /** 把整条草稿放回输入框的句柄（「恢复为草稿」用它）。 */
  composerHandleRef?: RefObject<ChatComposerHandle | null>;
  /**
   * 手机上停靠在输入框位置的审批（见 pickDockedPermission）。给了就画停靠审批、
   * 不画输入框；转录那一侧同时收到 dockDecisions，不再画同一张卡。桌面不给。
   */
  dockedPermission?: DockedPermission | null;
  /** 停靠审批提交时走的端口，与转录里那张卡同一组。 */
  decisionPorts?: TranscriptPorts;
  /**
   * 停靠的那条审批是本地先画出来的，还没问到那台机器是不是还在等（规格 2026-11-25
   * d9）：三键置灰、键上方写「正在确认是否还在等你」。不给 = 原样。
   */
  dockConfirming?: boolean;
  /**
   * 这条对话连上过、此刻在换连接（取票期间「连接中」，规格 E3）：输入框照常可用，
   * 发送走排队。不给 = 原样（只有已连接 / 重连中可用）。
   */
  connectionReplacing?: boolean;
}

/**
 * 「正在确认」那一行排在「允许」之上。停靠条是共享包的组件，它只留了一个槽（停止，
 * 排在最下面），所以这一行从那个槽进去，再用 flex 的 order 挪到按钮前面：按钮、按钮
 * 那一排与错误行排到后面，标题与工具入参留在前面。只在确认期间套用。
 */
const DOCK_CONFIRMING_ORDER =
  "[&>button]:order-2 [&>.grid]:order-2 [&>p]:order-2";

/**
 * 钉住的那一带：输入框，或者三档「等下去也不会变」时的只读条；手机上还可能是
 * 停靠在这一位的审批。
 *
 * 「要不要换成只读条、只读条上写哪一句、上下文用量是多少」都归它 —— 除了这一带
 * 没有第二个读者。
 */
export default function SessionComposerBand({
  did,
  sid,
  status,
  atBottom,
  machineName,
  machineLastSeenMs,
  backendType,
  agentSyncId,
  targetFingerprint,
  cwd,
  agents,
  messages,
  contextWindow,
  sending,
  onSubmit,
  running,
  onStop,
  stopping,
  permissionMode,
  permissionModeMeta,
  permissionError,
  onPermissionModeChange,
  modelControl,
  reasoningEffortControl,
  textOnlyModelName,
  queued,
  undelivered,
  runningDelivery,
  onCancelQueued,
  onWithdrawQueued,
  onChangeQueuedMode,
  onClearQueued,
  onRestoreUndelivered,
  onDiscardUndelivered,
  onPutBackUndelivered,
  composerHandleRef,
  dockedPermission,
  decisionPorts,
  dockConfirming = false,
  connectionReplacing = false,
}: SessionComposerBandProps) {
  const { t, i18n } = useTranslation();
  const composerModule = useSessionComposerModule();
  // 手机：输入框走触屏档，只读条带「查看设备」的出口（规格 2026-11-05 决策 8 / 9）。
  const isMobile = useIsMobile();

  const composeReadonly = isComposeReadonly(status);
  // 输入框此刻真在树上（只读带 / 审批停靠 / 模块未载入都不算）：放回要等它。
  const composerMounted =
    !composeReadonly &&
    !(dockedPermission && decisionPorts) &&
    !!composerModule;
  const putBack = usePutBackUndelivered({
    sid,
    auto: isMobile,
    connected: status === "connected",
    composerMounted,
    undelivered,
    putBack: onPutBackUndelivered,
    composerHandleRef,
  });

  /** 只读条上那一句短的：说「等谁」，不复述横幅里的后果。 */
  const readonlyNote =
    status === "deviceRevoked"
      ? t("session.compose.readonly")
      : machineName
        ? t("session.compose.waitingFor", { machine: machineName })
        : t("session.compose.waitingForUnknown");

  /**
   * @ 菜单里可提及的 Agent。共享包的提及模型按数字 `refId` 标识，而本站的 Agent
   * 身份是账号级同步标识（字符串），因此用清单里的**位置**当 refId —— 它只需要在
   * 这一次渲染里稳定且唯一，序列化出去的 `<agent id="N">名字</agent>` 靠 label
   * 表意（桌面端 chat_svc 也是这么读的）。
   */
  const mentionAgents = agents.map((a, i) => ({
    id: i + 1,
    name: a.name,
    avatarColor: a.avatar_color,
  }));

  /**
   * 上下文用量。窗口由详情视图解好交进来（事件流的
   * context_window_updated / usage，答不出时按模型查引擎目录，见 sessionModel），
   * 用量取最后一条报得出 totalInputTokens 的助手消息。
   */
  const contextUsage = computeContextUsage(messages, contextWindow);

  /**
   * 桌面上钉住的一带只有 Composer。审批**不**在这里再来一条：对话流里已经有审批卡了
   * （interactiveRequestIds 已经把两处去重），底下再摆一条是同一件事说两遍。
   *
   * 手机上反过来（规格 2026-11-05 决策 7）：审批停靠在输入框的位置、转录里不再画，
   * 仍然只说一遍——换的是说在哪儿。
   */
  /*
    这一带**始终在**（账号登出那一屏除外——它只剩重新登录）。此前它在
    `showTranscript` 为假时整个是 `null`：连接中根本没有输入框，连上的那一刻
    它凭空长出一块 ~86px 把版面顶开（决策 2）。
  */
  if (status === "loggedOut") return null;

  return (
    /* 边界跟随贴底（规格 2026-08-23 决策 6）：贴底时读作一整片，未贴底时一段
         向上渐隐把末行压掉一半，说「下面还有」。

         不画分隔线、不自涂底色（规格 2026-10-15「无边框改版」）：输入带与转录同在
         一张内容页上，「内容被截断了」由渐隐独自说；渐隐因此从内容页的底色淡出。 */
    <div
      data-testid="session-composer-band"
      data-scrolled={atBottom ? "false" : "true"}
      // 底部 12px 并进安全区：手机沉浸页的壳已在主区底部让出 home indicator 那条，
      // 再叠一份 pb-3 输入框就浮在离底 46px 处。没有安全区（桌面、无刘海）时 env()
      // 为 0，仍是 12px。键盘弹着时壳收掉了那条安全区（data-keyboard），这里回到 12px，
      // 输入框离键盘上沿 12px。
      className="relative shrink-0 px-5 pt-2 pb-[max(0px,calc(0.75rem_-_env(safe-area-inset-bottom,0px)))] group-data-[keyboard=open]/shell:pb-3"
    >
      {atBottom ? null : (
        <div
          data-testid="session-composer-band-fade"
          aria-hidden="true"
          className="pointer-events-none absolute inset-x-0 -top-3.5 h-3.5 bg-gradient-to-t from-sheet to-transparent"
        />
      )}
      <div className="mx-auto w-full max-w-measure">
        {composeReadonly ? (
          <p
            data-testid="session-compose-readonly"
            className="flex items-center gap-2 rounded-lg bg-field-fill px-3 py-2.5 text-xs text-muted-foreground"
          >
            {status === "deviceRevoked" ? (
              <Lock aria-hidden="true" className="size-3.5 shrink-0" />
            ) : (
              <CircleAlert aria-hidden="true" className="size-3.5 shrink-0" />
            )}
            {/* 最后在线只在这一处说（规格 H5）：页头只写「离线」，手机上顶部横幅撤了。
                桌面宽度横幅还在、由它说「最后在线」，这一带保持原样（桌面布局不变）。 */}
            {isMobile ? (
              <span className="flex min-w-0 flex-col">
                <span>{readonlyNote}</span>
                {machineLastSeenMs && status !== "deviceRevoked" ? (
                  <time
                    data-testid="session-compose-last-seen"
                    dateTime={new Date(machineLastSeenMs).toISOString()}
                    title={new Date(machineLastSeenMs).toLocaleString()}
                  >
                    {t("session.banner.lastSeen", {
                      time: formatRelativeTime(
                        machineLastSeenMs,
                        i18n.language,
                      ),
                    })}
                  </time>
                ) : null}
              </span>
            ) : (
              readonlyNote
            )}
            {/* 手机上停在这一带的出口：去看那台机器（已移除那一档设备页也看不到它，不摆）。 */}
            {isMobile && status !== "deviceRevoked" ? (
              <Link
                to={`/devices/${did}`}
                className="-my-2.5 ml-auto inline-flex min-h-11 shrink-0 items-center font-medium text-primary-text hover:underline"
              >
                {t("session.banner.viewDevice")}
              </Link>
            ) : null}
          </p>
        ) : dockedPermission && decisionPorts ? (
          <TranscriptPortsProvider ports={decisionPorts}>
            {/*
              确认期间整条停靠条禁用：共享包的停靠条没有「另一种原因的禁用」入参（它的
              connecting 会写「正在连接」，说的不是这件事），fieldset 的 disabled 让里面
              每一颗按钮都按 :disabled 置灰、点不动。contents 不占一层盒子。
            */}
            <fieldset disabled={dockConfirming} className="contents">
              <ToolPermissionDock
                toolBlock={dockedPermission.toolBlock}
                messageId={dockedPermission.messageId}
                sessionId={TranscriptSessionId}
                cwd={cwd}
                className={dockConfirming ? DOCK_CONFIRMING_ORDER : undefined}
                // 连接没就绪：三键禁用、点下的那颗单独转圈、失败写原因 + 重试、超时说
                // 「没收到确认」（共享包的宿主级反馈，传了就打开）。确认期间由 dockConfirming
                // 那一行说话，不再叠一行「正在连接」。
                connecting={!dockConfirming && status !== "connected"}
                // 「■ 停止」与输入框提交位那颗同一份停止中状态（useTurnStop）。
                stop={
                  <>
                    {dockConfirming ? (
                      <div
                        role="status"
                        data-testid="tool-permission-dock-confirming"
                        className="order-1 flex items-center gap-2 text-aux text-muted-foreground"
                      >
                        <Spinner className="size-3.5" />
                        {t("session.decision.confirmingWaiting")}
                      </div>
                    ) : null}
                    {running && onStop ? (
                      <Button
                        variant="ghost"
                        size="sm"
                        className="min-h-11 self-start text-muted-foreground"
                        disabled={stopping}
                        onClick={onStop}
                      >
                        <Square aria-hidden="true" className="size-3.5" />
                        {t("session.abort")}
                      </Button>
                    ) : null}
                  </>
                }
              />
            </fieldset>
          </TranscriptPortsProvider>
        ) : composerModule ? (
          <composerModule.default
            // 草稿属于**这一条**会话：换一条就该是空的。右栏是同实例换 props
            // （不整块重挂），所以由这个 key 把输入框自己重挂一次。
            key={`${did}:${sid}`}
            backendType={backendType}
            agentSyncId={agentSyncId}
            targetFingerprint={targetFingerprint}
            cwd={cwd}
            composerHandleRef={composerHandleRef}
            agents={mentionAgents}
            /*
                重连期间**不禁用**（决策 6）：重连通常几秒就回来，禁用换来的只是
                让人干等着。这时按发送会排一条看得见的队，连上自动发出。
              */
            disabled={
              status !== "connected" &&
              status !== "reconnecting" &&
              !connectionReplacing
            }
            // 在途单独说，不折进 disabled：包据此把提交键转成 spinner，输入框保持
            // 可用，用户还能接着敲下一句。
            sending={sending}
            onSubmit={(text, images) => onSubmit(text, images)}
            running={running}
            runningDelivery={runningDelivery}
            onStop={onStop}
            stopping={stopping}
            contextUsage={contextUsage}
            permissionMode={permissionMode}
            permissionModeMeta={permissionModeMeta}
            permissionRuntimeKey={backendType}
            // 有消息就说明这条会话已经启动过：bypass 锁死判定的另一半。
            permissionHasActiveSession={messages.length > 0}
            permissionError={permissionError}
            onPermissionModeChange={onPermissionModeChange}
            modelControl={modelControl}
            reasoningEffortControl={reasoningEffortControl}
            textOnlyModelName={textOnlyModelName}
            touch={isMobile}
            onAppendEdited={putBack.onAppendEdited}
            /*
              排进这一轮的那几条摆在输入框**上方**、卡片里（与桌面端同位同样式）。
              此前这里是一句解释文案「已排进当前这一轮……」：连发三条也还是那一句，
              排了几条、排了什么、能不能撤回一概看不见（规格 2026-09-08）。
            */
            queueSlot={
              <QueuedMessagesBar
                queued={queued}
                onCancel={onCancelQueued}
                onWithdraw={onWithdrawQueued}
                onModeChange={onChangeQueuedMode}
                onSendNow={(id) => onChangeQueuedMode(id, "now")}
                onClearAll={onClearQueued}
                // 手机：没送到的自动放回输入框，只留一行说明；桌面照旧是横幅。
                dropped={putBack.needsAction}
                onRestoreDropped={onRestoreUndelivered}
                onDiscardDropped={onDiscardUndelivered}
                inputMode={isMobile ? "touch" : undefined}
                undeliveredNotice={putBack.notice}
              />
            }
          />
        ) : (
          <div
            aria-hidden="true"
            className="h-[86px] rounded-lg bg-field-fill"
          />
        )}
      </div>
    </div>
  );
}

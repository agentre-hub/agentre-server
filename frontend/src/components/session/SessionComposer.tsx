/**
 * 详情页钉在底上的那一带：输入框 + 单行底栏。
 *
 * 输入框是共享包的 `AIChatInput`（TipTap），与桌面端**同一个组件** —— 此前这里是
 * 一个裸 `<textarea>`：没有 @ 提及、没有 / 命令，也没有任何关于「按什么键发出去」
 * 的提示。形状与桌面端 `chat.tsx` 的 `ChatComposer` 同构：提示在框里，底栏一行摆
 * 快捷键提示与右侧的发送。
 *
 * **这一端接得上什么、接不上什么**是有依据的，不照抄桌面端那张表：
 *   @ 引用       接得上 —— Agent 提及序列化成 `<agent id="N">名字</agent>` 写进正文，
 *                「正文里是对的」（桌面端 chat_svc 的原话），模型读得懂。
 *                **设备**同样摆得上：`/v1/devices` 给得出指纹，而设备提及在正文里
 *                只存指纹（`<device fp="…">机器名</device>`）—— 那条消息被别的机器
 *                读到时，只有指纹还指得回同一台。这一端没有「本机」那一档：浏览器
 *                不是一台机器。
 *                **项目**提及不摆：它的 XML 带 `path` 属性，而服务端响应里一条路径
 *                都没有（R19），摆上去就是个空 path 的假引用。
 *   / 触发命令    接得上 —— 清单在共享包里（`useSlashCommands`），与桌面端同一份。
 *   $ 调用 Skill  **现在接得上**了 —— 此前这里写着「要列 skill 目录，那是桌面端的
 *                Wails 绑定」，那是当时的事实：wire 上没有对应方法。`skills.commands`
 *                补上之后，浏览器与桌面端问的是同一台机器、同一个方法（见
 *                `useSessionSkillCommands`）。前缀按 backend 分 —— codex 是 `$`，
 *                claudecode / Pi 是 `/`，与它们的内置命令同一个键。
 *   ! 执行终端命令 接不上 —— wire 上没有任何 PTY / 本地执行方法。而 `AIChatInput`
 *                缺 `onCommandSubmit` 时会把 `!foo` **静默吞掉**，所以回调照接，
 *                只是拿来挡一下、如实说一句（见下面的 localCommandsEnabled）。
 *
 * 占位文案不在这里拼：`AIChatInput` 自己按上面这几样接上没有推（省略 `placeholder`
 * 时生效）——Skill 接上之后，`/` 那一句会自动变成「/ 触发命令和 Skill」。原先两端各按 backendType 查一张表，而 backendType 与「宿主接没接那些
 * 能力」无关，照抄就是许诺做不到的事。
 *
 * 审批**不**在这一带：对话流里已经有审批卡了，底下再摆一条是同一件事说两遍。
 */
import {
  buildMentionSources,
  ChatComposer,
  ContextMeter,
  PermissionModePill,
  useSlashCommands,
  type AIChatInputHandle,
  type ChatComposerHandle,
  type ChatImageAttachment,
} from "@agentre-hub/agentre-ui";
import {
  useCallback,
  useImperativeHandle,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react";
import { useTranslation } from "react-i18next";

import { useKeyboardViewport } from "@/components/use-keyboard-viewport";
import { useDeviceMentions } from "@/hooks/use-device-mentions";
import { useSessionSkillCommands } from "@/hooks/use-session-skill-commands";
import type { PermissionModeMeta } from "@/lib/backendCapabilities";
import { useComposerDraft, useDraftKey, type Draft } from "@/lib/drafts";

/**
 * 「把输入框里此刻的内容交出去」，与按发送键是同一件事（走同一个 form 提交）。
 * 宿主在别处摆的「重试」用它：重交的是用户眼前这一句（含改过的字、只贴了图），
 * 而不是宿主手上留的旧副本。
 */
export interface ComposerSubmitHandle {
  submit: () => void;
  /** 把焦点放进输入框。 */
  focus: () => void;
}

/** @ 菜单里可提及的 Agent。项目那一维不给，理由见文件头。 */
export interface ComposerAgent {
  id: number;
  name: string;
  avatarColor?: string;
}

export default function SessionComposer({
  backendType,
  agentSyncId,
  targetFingerprint,
  cwd,
  agents,
  disabled,
  disabledReason,
  sendBlocked,
  sending,
  onSubmit,
  running,
  runningDelivery,
  onStop,
  stopping,
  contextUsage,
  feedback,
  queueSlot,
  permissionMode,
  permissionModeMeta,
  permissionRuntimeKey,
  permissionHasActiveSession,
  permissionError,
  onPermissionModeChange,
  modelControl,
  reasoningEffortControl,
  textOnlyModelName,
  composerHandleRef,
  submitHandleRef,
  touch = false,
  onAppendEdited,
  draftKey: draftKeyProp,
  onDraftChange,
  autoFocusOnMount,
  leadingSlot,
  trailingSlot,
}: {
  backendType?: string;
  /**
   * 这条会话的 Agent 同步标识、目标机器指纹与这一轮的工作目录 —— Skill 补全要问的
   * 那三样事实（见 `useSessionSkillCommands` 的说明：三样来路各不相同）。
   */
  agentSyncId?: string;
  targetFingerprint?: string;
  cwd?: string;
  agents: ComposerAgent[];
  disabled: boolean;
  /** 发不出去时的如实说明（离线 / 设备已移除 / 两端版本不一致）。 */
  disabledReason?: string | null;
  /** 现在不能发、但照常可写（新建对话还没定下 Agent 或设备）。 */
  sendBlocked?: boolean;
  /**
   * 发送 RPC 在途。包据此把提交键转成 spinner。
   *
   * 它与 `disabled` 是两件事：按下之后到回声落地之前，用户那句话在转录里还不存在，
   * 三点也没点亮——把在途折进 `disabled` 的话，输入框整块变灰而屏幕上一个字都没有
   * 他刚说的话，这段窗口里界面看起来像卡住了。
   */
  sending?: boolean;
  onSubmit: (text: string, images?: ChatImageAttachment[]) => void;
  /**
   * 这一轮在跑。与 `onStop` 同时给出时包把提交位让给停止键（草稿为空只有它，有草稿
   * 时与发送并排），焦点在空输入框里按 Esc 也停。草稿页没有在跑的一轮，不给。
   */
  running?: boolean;
  /** 在跑时发出的消息默认怎么送达：插入当前轮（省略时）或完成后发送。 */
  runningDelivery?: "insert" | "after_turn";
  /** 把这一轮停下来；不给 = 不摆停止键（后端明确停不了）。 */
  onStop?: () => void;
  /** 已经点了停止、这一轮还没结束：停止键转 spinner 并禁用（宿主 useTurnStop 持有）。 */
  stopping?: boolean;
  /**
   * 上下文用量。给不出（runtime 还没探到窗口）时整块不摆 —— 不拿一个编出来的
   * 分母画进度条。
   */
  contextUsage?: { used: number; max: number };
  /** 发送结果的反馈（草稿页那条「起不起得来」的说明）。 */
  feedback?: ReactNode;
  /**
   * 输入框上方、卡片内的插槽：这一轮里排着的那几条插话（`QueuedMessagesBar`）。
   *
   * 队列整块由宿主递进来，与 `modelControl` 同一个道理——它要的东西（对端句柄、
   * 撤回 RPC、轮末残留的去处）全在宿主手上。
   */
  queueSlot?: ReactNode;
  /** 当前生效的权限档位。 */
  permissionMode?: string;
  /**
   * 执行端报出来的档位元数据。
   *   - `undefined` = 还没问到（连着但应答没回来），控件不摆；
   *   - `null` = **问不出**（机器答不上来），写一句说明为什么这里空着；
   *   - `allowedModes` 为空 = 这个后端没有权限门，控件同样不摆，且**不说话**。
   *
   * 三态在解码那一侧仍必须分开（拿空清单冒充「问不出」是句用户无法证伪的假话），
   * 但摆到界面上只剩两种处置：只有「本该有档却问不出」是异常，值得占一行说明；
   * 「这个后端就是没有权限门」是稳定答案，底栏空着本身已经把话说完了——桌面端
   * 也是这么办的，没有档可切就不摆那颗 pill。
   */
  permissionModeMeta?: PermissionModeMeta | null;
  /** 这条会话的 runtime key（claudecode 的 bypass 锁死规则要用）。 */
  permissionRuntimeKey?: string;
  /** 会话是否已经启动过（bypass 锁死判定的另一半）。 */
  permissionHasActiveSession?: boolean;
  /** 上一次切换失败的说明；null = 没有错误。 */
  permissionError?: string | null;
  onPermissionModeChange?: (value: string) => void;
  /**
   * 模型选择器整块由宿主递进来，而不是拆成七八个 prop 传进这里。
   *
   * 它要的东西（目录、解析出的四态、写入与回滚、两台机器的写入结果）全在宿主手上；
   * 把它们逐个搬过这道边界，只会让这个组件多知道一堆它不参与的事。`feedback` 与
   * `queueSlot` 那两格早就是这么办的。
   */
  modelControl?: ReactNode;
  /**
   * 思考力度控件整块同样由宿主递进来（理由同 modelControl）。它排在**右侧**、紧邻
   * 提交键（规格 2026-09-01 决策 9）：底栏左边是「怎么跑」，右边是「这一轮花多少」，
   * 思考力度属于后者。后端不支持时宿主根本不递，这一格连同它的空档一起消失。
   */
  reasoningEffortControl?: ReactNode;
  /** 当前生效模型标为不支持图片时的展示名；挂图时由输入框就地提示，从不拦发送。 */
  textOnlyModelName?: string;
  /**
   * 想把**整条草稿**（那句话 + 贴的图）放回输入框时给。
   *
   * `ChatComposerHandle` 与编辑器那只 `AIChatInputHandle` 不是一件事说两遍：
   * 后者是富文本编辑器的句柄，只认文本 —— 附件不住在编辑器里，而住在包的
   * `ChatComposer` 自己的 state 里。发送失败要把用户刚写的东西原样还回去时，
   * 只有这一只够得着图（`restoreDraft(text, images)`）。
   */
  composerHandleRef?: RefObject<ChatComposerHandle | null>;
  /** 想在输入框之外触发一次「按发送」时给（见 ComposerSubmitHandle）。 */
  submitHandleRef?: RefObject<ComposerSubmitHandle | null>;
  /**
   * 触屏档（手机）：回车只换行、只有按钮发送，空时是胶囊（共享包 `inputMode="touch"`）。
   * 软键盘的回车键因此标成「换行」—— 标成「发送」就是按下去做不到的事。
   * 不给 = 桌面档，与以前一致。
   */
  touch?: boolean;
  /** 最近一次 `appendDraft` 放进去的字被改动过（见包的 `onAppendEdited`）。 */
  onAppendEdited?: () => void;
  /**
   * 这个输入框的草稿存在哪（见 `useComposerDraft`）：随输入保存、回来恢复、发出或清空
   * 即清除。不给时取外面 `DraftKeyContext` 给的；都没有 = 不保留草稿。
   */
  draftKey?: string;
  /** 草稿每次变化也报给宿主（新建对话页据此收起下方的内容）。 */
  onDraftChange?: (draft: Draft) => void;
  /** 挂上就把焦点放进输入框。 */
  autoFocusOnMount?: boolean;
  /** 整格替换底栏左侧（权限与模型那两颗）/ 右侧（计量与力度）。新建对话页用。 */
  leadingSlot?: ReactNode;
  trailingSlot?: ReactNode;
}) {
  const { t } = useTranslation();
  // 手机键盘升起时可视区只剩一小块：输入框最高约 1/3，剩下的留给转录与发送键
  // （规格 H4）。键盘没弹（或桌面）时不传，沿用包的默认上限。
  const keyboard = useKeyboardViewport();
  const maxHeight =
    touch && keyboard ? Math.floor(keyboard.height / 3) : undefined;
  const contextDraftKey = useDraftKey();
  const draftKey = draftKeyProp ?? contextDraftKey;
  // 草稿要够得着输入框的句柄，而宿主那只是可选的：自己持有一只，再把它同步给宿主。
  const ownHandleRef = useRef<ChatComposerHandle | null>(null);
  const setHandle = useCallback(
    (handle: ChatComposerHandle | null) => {
      ownHandleRef.current = handle;
      if (composerHandleRef) composerHandleRef.current = handle;
    },
    [composerHandleRef],
  );
  const reportDraft = useComposerDraft({
    draftKey,
    handleRef: ownHandleRef,
    onDraftChange,
  });
  // 发送按钮走输入框自己的 submit：只有它知道富文本里的提及要序列化成什么。
  const ownRef = useRef<AIChatInputHandle>(null);
  const inputRef = ownRef;
  // 发送键是 form 的 submit 按钮，包的 form 提交同时认「只有图」与富文本两条路；
  // 编辑器句柄的 submit 只认文本，所以这里提交的是 form 本身。
  const rootRef = useRef<HTMLDivElement>(null);
  useImperativeHandle(
    submitHandleRef,
    () => ({
      submit: () => rootRef.current?.querySelector("form")?.requestSubmit(),
      focus: () => ownRef.current?.focus(),
    }),
    [],
  );
  /** 刚刚有一行以 `!` 开头被挡下来了（见 onCommandSubmit）。 */
  const [localCommandRejected, setLocalCommandRejected] = useState(false);

  // 清单、前缀、按 backend 过滤都归共享包；这一端只负责「问哪台机器要 Skill 目录」。
  // `/new` 那一条不在这里：它是桌面端的开标签页动作，浏览器没有标签页这回事。
  const skills = useSessionSkillCommands({
    agentSyncId,
    backendType,
    fingerprint: targetFingerprint,
    cwd,
  });
  const slashCommands = useSlashCommands({ backendType, skills });

  const devices = useDeviceMentions();
  const mentionSources = useMemo(
    () => buildMentionSources(agents, [], devices),
    [agents, devices],
  );

  /** 上下文计量器：给不出窗口时整块不摆（不拿一个编出来的分母画进度条）。 */
  const contextMeter =
    contextUsage && contextUsage.max > 0 ? (
      <ContextMeter {...contextUsage} dataTestId="composer-context-meter" />
    ) : null;

  return (
    <div ref={rootRef} data-testid="session-detail-composer-form">
      <div data-testid="session-detail-composer">
        <ChatComposer
          ref={setHandle}
          onDraftChange={reportDraft}
          inputHandleRef={inputRef}
          topSlot={queueSlot}
          disabled={disabled}
          sendBlocked={sendBlocked}
          autoFocusOnMount={autoFocusOnMount}
          sending={sending}
          running={running}
          runningDelivery={runningDelivery}
          onStop={onStop}
          stopping={stopping}
          backendType={backendType}
          supportsImageInput
          textOnlyModelName={textOnlyModelName}
          sendButtonTestId="session-detail-send"
          inputMode={touch ? "touch" : undefined}
          maxHeight={maxHeight}
          onAppendEdited={onAppendEdited}
          enterKeyHint={touch ? "enter" : undefined}
          slashCommands={slashCommands}
          mentionSources={mentionSources}
          // 两个都给才启用 / 菜单（包的既定条件）。literal_text 由包自己填回编辑器，
          // 宿主这里没有 rpc 类命令要处理。
          onSlashSelect={() => {}}
          // 这一端没有 PTY 方法，`!` 真按下去执行不了 —— 说给包听，它据此在占位
          // 文案里不提这一段（否则「接了 onCommandSubmit」会被当成「! 能用」）。
          localCommandsEnabled={false}
          // 接这个回调**不是**为了执行本地命令，而是为了不让它静默吃字：包在缺
          // 这个回调时会把 `!` 开头的内容 clearContent 掉、既不发也不说 ——
          // 于是「!!! 这条很重要」这种普通消息会凭空消失。这里如实说一句，
          // 并把文本还回去。
          onCommandSubmit={(command) => {
            setLocalCommandRejected(true);
            // 包是在这个回调**返回之后**才 clearContent 的，所以要等它清完再填回去。
            setTimeout(() => inputRef.current?.loadDraft(`!${command}`), 0);
          }}
          onSubmit={(message) => {
            setLocalCommandRejected(false);
            onSubmit(message.text, message.images);
          }}
          // 发不出去时，快捷键提示这一格改说原因：再教一次「按 Enter 发送」
          // 是句废话，用户此刻需要的是「为什么发不出去」。
          shortcutsHint={
            disabled && disabledReason ? (
              <p
                id="session-compose-unavailable"
                data-testid="session-compose-unavailable"
                className="min-w-0 flex-1 truncate text-2xs text-muted-foreground"
              >
                {disabledReason}
              </p>
            ) : undefined
          }
          // 设置项跟在提示后，计量器贴着发送键 —— 与桌面端同一顺序。
          //
          // 这一整格此前是 `shrink-0`：在窄屏（390/360）下，权限控件满宽 + 模型
          // chip 满宽文案（如「跟随 Agent 绑定 · CLI 自身登录态」，231px）从不给
          // composer-bar 的挤压算法让路，把发送键顶出输入框可视区（规格
          // 2026-09-21 决策 7 / 问题 2）。改成 `min-w-0` 让这一整格能收缩，
          // 挤压落到内部——权限控件自己用 `shrink-0` 钉住不参与，模型 chip
          // （`SessionModelControl` 已带 `min-w-0`）先收缩并截断。`shrink-[999]` 管
          // 顺序：flex 按「shrink × 基准宽」分摊缺口，外层与右侧计量器（共享包里的
          // `min-w-0` 让位者）都是 1 时计量器会跟着按比例被裁；系数拉开后缺口先落在
          // 这一格，计量器只在 chip 收无可收时才让位。
          leadingControls={
            leadingSlot ?? (
              <div
                data-testid="composer-leading-controls"
                className="flex min-w-0 shrink-[999] items-center gap-1"
              >
                {permissionModeMeta !== undefined && onPermissionModeChange ? (
                  permissionModeMeta === null ? (
                    <span
                      data-testid="composer-permission-slot"
                      className="shrink-0 text-2xs text-muted-foreground"
                    >
                      {t("session.composerControls.permissionUnavailable")}
                    </span>
                  ) : permissionModeMeta.allowedModes.length === 0 ? null : (
                    // 共享包的 PermissionModePill 按钮自己没有 shrink-0（不像旁边的
                    // 思考力度控件），得由宿主这层钉住：一旦外层能收缩，权限控件
                    // 若不设防就会被挤压算法一起吃掉，与「权限控件永不收缩」相悖。
                    <span
                      data-testid="composer-permission-slot"
                      className="shrink-0"
                    >
                      <PermissionModePill
                        mode={permissionMode || permissionModeMeta.defaultMode}
                        modes={permissionModeMeta.order}
                        onSelect={onPermissionModeChange}
                        errorMessage={permissionError}
                        runtimeKey={permissionRuntimeKey}
                        hasActiveSession={permissionHasActiveSession}
                      />
                    </span>
                  )
                ) : null}
                {modelControl}
              </div>
            )
          }
          trailingControls={
            trailingSlot ??
            (contextMeter || reasoningEffortControl ? (
              <>
                {contextMeter}
                {reasoningEffortControl}
              </>
            ) : null)
          }
        />
      </div>
      {localCommandRejected && (
        <p
          role="status"
          data-testid="composer-local-command-unsupported"
          className="px-3.5 py-1.5 text-xs text-muted-foreground"
        >
          {t("composer.localCommandUnsupported")}
        </p>
      )}
      {feedback}
    </div>
  );
}

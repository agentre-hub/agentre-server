import {
  applyLiveTranscriptRows,
  buildSettledTranscriptRows,
  buildSourceByMessageId,
  estimateRowSizeWithSpacing,
  indicatorHostMessageId,
  transcriptRowPadClass,
  MESSAGE_AVATAR_CLASS,
  TranscriptPortsProvider,
  TranscriptRenderContext,
  TranscriptRowView,
  TranscriptUIStateProvider,
  type LiveTurnInput,
  type ParsedReviewMessage,
  type TranscriptMessage,
  type TranscriptRow,
  type RetryNotice,
  type TranscriptPorts,
  type TranscriptRenderContextValue,
  cn,
} from "@agentre-hub/agentre-ui";
import { useVirtualizer } from "@tanstack/react-virtual";
import {
  useImperativeHandle,
  useMemo,
  useRef,
  useState,
  type Ref,
} from "react";
import { useTranslation } from "react-i18next";
import { useIsMobile } from "@/components/use-is-mobile";

import type { LiveTurnTiming } from "@/components/session/liveTurnTiming";
import { createServerTranscriptPorts } from "@/lib/transcriptPorts";

export interface TranscriptHandle {
  /** 把已载入的这条消息滚到视口上沿；没有它时什么都不做。 */
  scrollToMessage: (messageId: number) => void;
}

/**
 * R8 转录渲染。**整条路径与桌面端同源**：消息经 `buildSettledTranscriptRows`
 * 排成行、`TranscriptRowView` 渲染，与桌面端是同一批组件、同一个函数。
 *
 * 输入是包的 `TranscriptMessage[]`，由共享包 `@agentre-hub/agentre-ui` 的
 * `reduceFrames()` 从 wire 事件帧归约而来 —— 桌面端喂进来的是 Go 侧 chat_svc
 * 落库后的块，两边形状对上了，组件就通用。
 *
 * 这里因此**没有**本站自己的渲染分支。此前有一整套：本站先归约成一个自造的扁平
 * `TranscriptItem`，再把包认不出的形态「切段交还本站」自己画（raw JSON 卡、决策
 * 条、孤儿工具结果、轮次分隔线）。那些块不在包的对话列里（包 720px、本站 768px），
 * 而且每切一段就重开一条消息 —— 一轮助手被劈成好几条，各自长出一个头像抬头。
 * 归约目标换成包的 DTO 之后，这两件事一起没了，不是分别修好的。
 *
 * 中转事件流是「到一条画一条」，没有桌面端那种「已落库 / 未落库」的分界，所以
 * `liveBlocks` 恒为空值 —— 它表达的正是那条分界。
 *
 * `liveRetry` **不**在此列，此前跟着它一起写死成 null 是搭错了车：重试提示从来不
 * 落块（桌面端的原话是「只 emit 不落 block」），它是末行那张卡，与「块归谁」无关。
 * 归约由共享包的 `reduceSessionState` 做，寿命规则两个宿主同一份；这一层只决定
 * **挂哪一行**与**此刻还信不信这一轮在跑** —— 两件事都由 `liveMessageId` 一并答了。
 *
 * 但 `liveTail` 是接的：包只在 liveTail 那一段上标 `streaming`，而只有标了
 * `streaming` 的文本才走 `StreamingMarkdown`（增量切分 + 分段 memo）。不接，
 * 每来一个 token 就要把整段 markdown 连同 highlight.js 的语言探测重跑一遍。
 * 尾巴由下面那个 useMemo 从仍在生长的那条消息上摘下来，再由叠加原样接回去。
 *
 * 但**指示器**是另一回事。三点说的是「对端还在生成」，与正文是不是一帧一帧长出来
 * 无关：一轮跑起来到第一帧回来之间可以隔很久，少了它用户对着一段不动的转录分不清
 * 是在跑还是发丢了。所以 `showIndicator` / `reconnecting` 由宿主给（见下面两个
 * prop），`compacting` 仍恒为 false —— 中转流里的 `runtime_status` 帧本站还没归约
 * （包的 `reduceFrames`），编一个出来等于对用户撒谎。
 */
export default function Transcript({
  conversationId,
  messages,
  sessionId,
  localFingerprint,
  ports = READ_ONLY_PORTS,
  agentName,
  agentAvatar,
  agentPending = false,
  fallbackModel = "",
  liveTurnTiming = null,
  liveRetry = null,
  streaming = false,
  pendingAssistant = false,
  reconnecting = false,
  cwd,
  backendType,
  readOnly = false,
  dockDecisions = false,
  getScrollElement,
  sendingRow,
  onOpenReviewMessage,
  ref,
}: {
  ref?: Ref<TranscriptHandle>;
  /** 对话唯一标识：按对话挂载 TranscriptUIStateProvider，切会话时关闭界面插件并不混状态。 */
  conversationId?: string;
  messages: TranscriptMessage[];
  sessionId: number;
  /**
   * 卡片按下去会发生什么。缺省是一组**如实抛错**的桩：转录本身是只读的，
   * 能点的卡才需要动作，而「忘了接线」必须当场炸出来而不是点了没反应。
   */
  ports?: TranscriptPorts;
  /**
   * 这台浏览器在中继上的标识。用来判断一条用户消息是不是**别的**设备发的 ——
   * 只有别的设备发的才标来源（「From iPhone」）。给不出时保守不标。
   */
  localFingerprint?: string;
  /**
   * 这条会话所属 Agent 的名字与头像节点。由宿主给：包不认识任何一端的身份模型，
   * 而「哪个 Agent」这件事住在 SessionSummary 的 agentSyncId 上、要另取一次
   * 清单才解得开——那是详情页的活，不是转录的。
   *
   * 解不出来时（老会话没有 agentSyncId、或清单取不到）退回中性的抬头与方块，
   * 不猜名字。
   */
  agentName?: string;
  agentAvatar?: React.ReactNode;
  /**
   * 这条对话**已知**有 Agent，但名字还没解开（账号的 Agent 清单还在路上）。
   *
   * 为 true 时不退回中性抬头：退回去的那个名字注定要被换掉，用户看到的是抬头和
   * 头像闪一下（「助手」→ 真名）。此时改摆一枚不写字的占位方块 —— 位置照留（不
   * 抖版），但一个字都不说，等解开了一次到位地填进去。
   *
   * 名字**解不出来**是另一回事（老会话没有 agentSyncId、或清单取不到）：那不是
   * 空窗而是终局，照旧退回中性抬头。
   */
  agentPending?: boolean;
  /**
   * 这条对话此刻钉的模型名，用在还没收到终态帧的那一轮上。
   *
   * 消息自己的 `model` 只有 `runtime.runResultDone` 这一条来路（wire 上的 usage 帧
   * 没有这个字段），而那一帧要等一轮跑完才来。不给这个回退，流式期间模型那一格
   * 是空的，等 done 到了再「跳」出一个名字 —— 而底栏那颗 pill 从头到尾都在显示它。
   * 与桌面端 `chat.tsx` 交给行渲染器的是同一样东西。
   */
  fallbackModel?: string;
  /**
   * 还在跑的这一轮的计时（宿主从帧流上攒的，见 `useLiveTurnTiming`）。
   *
   * 给了它，包里那条 meta 才会开表：耗时自己走、首帧没回来时说「已经等了多久」、
   * tok/s 现算。不给（历史转录、以及接进来时对端已经在跑的那种轮次）就只画终态帧
   * 上的那几个数 —— 那正是此前的样子：一轮跑完才出数。
   *
   * 只是计时那一半。token 列从消息自己身上取（`usage` 帧逐跳喂进来的那一列），
   * 正在长的正文取 `liveTail`：两样这里都有，不必让宿主再送一遍。
   */
  liveTurnTiming?: LiveTurnTiming | null;
  /**
   * 上游正在等下一次尝试。由宿主用共享包的 `reduceSessionState` 从同一份事件帧
   * 算出来（该不该熄灭是那边的规则，不是这里的）。
   *
   * 摆在哪、什么时候不摆，归这里：跟 `liveTurn` 同一行，也跟它一样受 `streaming`
   * 管。宿主已经不认为这一轮在跑时不画 —— 与 `compacting` 恒为 false 同一条规矩，
   * 摆一张转着圈的「正在重试」是在替远端撒谎。
   */
  liveRetry?: RetryNotice | null;
  /**
   * 这条会话此刻有没有一轮在跑。为 true 时最后一条助手消息末尾出三点。
   *
   * 缺省 false：「只读转录」是一个合法形态（共享包 `live-state` 的注释点名说了
   * 这件事），历史会话不该无缘无故永远转着三个点。
   */
  streaming?: boolean;
  /** 新一轮尚未收到首帧时，把指示器放进独立的 assistant 占位消息。 */
  pendingAssistant?: boolean;
  /**
   * 中继通道断了、正在重连。与 `streaming` 一起为 true 时，三点换成断连形态。
   *
   * 顺序是共享包定的契约：通道断了就先说通道 —— 此刻「还在不在生成」根本观察
   * 不到，继续转三个点是在替远端撒谎。
   */
  reconnecting?: boolean;
  /**
   * 取转录所在的那条滚动带。行虚拟化拿它当滚动容器与视口。
   *
   * 是取值函数而不是元素本身：宿主把元素放进 state 会在挂载时多打一次渲染，
   * 而右栏正在切换时那一次会把刚挂上的详情掀掉（见 SessionDetailView 那侧的注释）。
   *
   * 取不到时整列渲染 —— 见下面 `windowed` 那段。
   */
  /**
   * 这条会话此刻在那台机器上的工作目录，取自中继上的**实况**摘要。
   *
   * 转录里的文件路径靠它判「在不在 cwd 内」，判得出来才出预览入口。给不出时
   * （那台机器离线、摘要还没到）链接维持死文本 —— 那正是包里既有的那条口径：
   * 会话没有 cwd 就不出入口，而不是出一个点了没反应的入口。
   */
  cwd?: string;
  /** 会话的后端类型：登录过期的失败卡凭它给出登录命令。控制台没有重新生成 RPC，故不传 onRetryTurn / onRerun。 */
  backendType?: string;
  /** 会话处于只读态（机器离线 / 应用未运行 / 设备已移除）：卡片按钮禁用并说明原因，插件页面保持可看但不可调用工具。 */
  readOnly?: boolean;
  /**
   * 待决的工具权限请求由宿主停靠在输入框的位置（手机，见 SessionComposerBand），
   * 转录这一处就不再画那张卡。只在手机宽度生效；提问与计划审批不受影响。
   */
  dockDecisions?: boolean;
  getScrollElement?: () => HTMLElement | null;
  /**
   * 自己刚发出去、回声还没到的那一条（弱网规格 2026-11-20 决策 12）。
   *
   * 它是 `messages` 里的一条普通用户消息，所以行模型、三点的宿主判据与虚拟器的
   * 测量都照旧 —— 三点因此挂在它**之后**，回声一到正式那条落在同一格。只有画法
   * 归宿主：那一格的首行换成 `node`（发送中的气泡自己带着字与图），同一条消息的
   * 其余行不再画，免得同一句话出两遍。不传 = 一切照旧。
   */
  sendingRow?: { messageId: number; node: React.ReactNode };
  /** 点击转录中的紧凑审阅消息卡片时回调宿主打开侧边审阅并定位目标。 */
  onOpenReviewMessage?: (target: ParsedReviewMessage) => void;
}) {
  const { t } = useTranslation();
  const isMobile = useIsMobile();

  const fallbackName = t("session.transcript.assistant");
  const renderCtx = useMemo<TranscriptRenderContextValue>(
    () => ({
      // 空串是包认得的「这一行不写抬头」（transcript-row-view 的 author ?? ""）。
      agentName: agentName ?? (agentPending ? "" : fallbackName),
      agentAvatar: agentAvatar ?? (
        <span
          aria-hidden="true"
          className={cn(
            MESSAGE_AVATAR_CLASS,
            "inline-flex shrink-0 items-center justify-center bg-muted font-semibold text-muted-foreground",
          )}
        >
          {agentPending ? "" : fallbackName.charAt(0)}
        </span>
      ),
      sessionId,
      cwd,
      backendType,
      onOpenReviewMessage,
      ...(readOnly ? { readOnly: true } : null),
      // 手机：统计行一行紧凑档、用户消息排到右侧、卡上不画键帽（触屏没有键盘
      // 可按）；审批停靠时转录不再画待决的那张卡（桌面不传 = 与以前一致）。
      ...(isMobile
        ? ({
            metaDensity: "compact",
            userMessageAlign: "end",
            hideShortcutHints: true,
            decisionPlacement: dockDecisions ? "docked" : "inline",
          } as const)
        : null),
    }),
    [
      isMobile,
      dockDecisions,
      sessionId,
      cwd,
      backendType,
      onOpenReviewMessage,
      readOnly,
      fallbackName,
      agentName,
      agentAvatar,
      agentPending,
    ],
  );

  const displayMessages = useMemo(() => {
    const last = messages.at(-1);
    if (!streaming || !pendingAssistant) return messages;
    const nextId =
      messages.reduce((max, message) => Math.max(max, message.id), 0) + 1;
    return [
      ...messages,
      {
        id: nextId,
        sessionId,
        role: "assistant",
        blocks: [],
        model: "",
        promptTokens: 0,
        completionTokens: 0,
        cachedTokens: 0,
        cacheCreationTokens: 0,
        reasoningTokens: 0,
        totalInputTokens: 0,
        durationMs: 0,
        errorText: "",
        seq: last?.seq ?? 0,
        createtime: last?.createtime ?? 0,
      },
    ];
  }, [messages, pendingAssistant, sessionId, streaming]);

  /**
   * 三点的宿主。规则归共享包所有 —— 桌面端 `chat.tsx` 挂的是同一条，此前两端各写
   * 一份，而本站这份已经漂开过：它「从后往前找最后一条助手消息」，会越过中间的
   * 用户消息挂到**上一轮**的回复上。判据见包里 `generating-indicator.ts`。
   *
   * 喂进去的是 `displayMessages` 而不是 `messages`：末条是用户消息时该出现的是
   * 新一轮的占位（`pendingAssistant`），而占位只在前者里。
   */
  const lastAssistantId = useMemo(
    () => indicatorHostMessageId(displayMessages),
    [displayMessages],
  );

  /**
   * 行缓存。包里 `TranscriptRowView` 是 `React.memo`，它成立的前提写在
   * `transcript-rows.d.ts` 的 `cache` 字段上：「persisted 消息的 blocks 引用稳定 →
   * 缓存命中返回同一 row 对象数组 → 行组件 React.memo 恒命中」。
   *
   * 不传它，每次重渲染都是全部行现场重建，memo 一次也命中不了；每渲染新建一个
   * 也一样。引用稳定那一半由 `createTranscriptProjector` 负责（没被这一批帧改到
   * 的消息保持同一个引用），两半缺一不可。
   */
  // 用 useState 的惰性初始化而不是 useRef:ref 不该在 render 期读(react-hooks 的
  // no-access-ref-during-render),而 useState 的初值只跑一次、跨渲染稳定,正合适。
  const [rowCache] = useState(
    () => new WeakMap<TranscriptMessage, TranscriptRow[]>(),
  );

  // 从前这张表是在下面的 useMemo 里现建的，于是每次渲染都是新引用，settled 的
  // memo 等于没设。
  const sourceByMessageId = useMemo(
    () => buildSourceByMessageId(messages, localFingerprint),
    [messages, localFingerprint],
  );

  /**
   * 仍在生长的那条助手消息，以及从它身上摘下来的尾巴文本。
   *
   * 包里的分流在 `transcript-row-view` 上：`item.streaming ? <StreamingMarkdown/>
   * : <MessageBody/>`，而 `streaming` 只由 `liveTail` 那一段标出来
   * （`transcript-rows` 的 `appendText(liveTail, true)`）。不把尾巴单独交出去，
   * 这条路径就永远走不到 —— 每来一个 token 都要把整段 markdown 连同 highlight.js
   * 的语言探测重跑一遍，开销 O(n²)。`StreamingMarkdown` 把它切成「已定稿的若干段
   * + 还在长的尾巴」，各段各自 memo，单 chunk 的开销因此降到 O(Δ)。
   *
   * 摘的是**末尾那个 text 块**，再由叠加原样接回去（包的 appendText 会并回同一段
   * 文本项），所以画面上一个字不多也不少。轮次结束后 `streaming` 转假，这条消息
   * 走回普通的整段渲染 —— 包的注释也说了，切分的近似会在那一刻自愈。
   */
  const liveMessageId = streaming ? lastAssistantId : null;
  const { settledMessages, liveByMessageId } = useMemo(() => {
    const target =
      liveMessageId == null
        ? undefined
        : displayMessages.find((message) => message.id === liveMessageId);
    const tail = target?.blocks.at(-1);
    if (!target || tail?.type !== "text" || !tail.text) {
      return { settledMessages: displayMessages, liveByMessageId: EMPTY_LIVE };
    }
    return {
      settledMessages: displayMessages.map((message) =>
        message === target
          ? { ...message, blocks: message.blocks.slice(0, -1) }
          : message,
      ),
      liveByMessageId: new Map([[target.id, { liveTail: tail.text }]]),
    };
  }, [displayMessages, liveMessageId]);

  /**
   * 交给包的那份「这一轮此刻是什么样」。
   *
   * 计时由宿主攒（帧流是它的），token 列与正在长的正文从这条消息自己身上取 ——
   * 前者是 `usage` 帧逐跳喂进来的那一列，后者就是上面摘下来的尾巴，两样这里都有，
   * 不必让宿主再送一遍。
   *
   * `model` 刻意留空：一轮跑完之前 wire 上根本没有这个字段，包会自己退到行渲染器的
   * `fallbackModel`（桌面端交出去的也是空串，同一条路）。
   */
  const liveTurn = useMemo<LiveTurnInput | null>(() => {
    if (!liveTurnTiming || liveMessageId == null) return null;
    const target = displayMessages.find(
      (message) => message.id === liveMessageId,
    );
    if (!target) return null;
    return {
      ...liveTurnTiming,
      promptTokens: target.promptTokens,
      completionTokens: target.completionTokens,
      cachedTokens: target.cachedTokens,
      cacheCreationTokens: target.cacheCreationTokens,
      reasoningTokens: target.reasoningTokens,
      model: "",
      liveText: liveByMessageId.get(liveMessageId)?.liveTail ?? "",
    };
  }, [displayMessages, liveByMessageId, liveMessageId, liveTurnTiming]);

  const settled = useMemo(
    () =>
      buildSettledTranscriptRows({
        displayMessages: settledMessages,
        // 自主续轮是桌面端才有的形态（后台任务完成后 CLI 自己接着跑），
        // 中转流里不存在。
        autonomousIds: EMPTY_IDS,
        sourceByMessageId,
        cache: rowCache,
      }),
    [settledMessages, sourceByMessageId, rowCache],
  );

  const rows = useMemo(
    () =>
      applyLiveTranscriptRows(settled, {
        displayMessages: settledMessages,
        autonomousIds: EMPTY_IDS,
        liveByMessageId,
        sourceByMessageId,
        cache: rowCache,
      }).rows,
    [settled, settledMessages, liveByMessageId, sourceByMessageId, rowCache],
  );

  // 行的位置从列表自己的顶边算起，而滚动带里列表上面还有东西（状态横幅、「加载更早的」）：
  // 跳到某一条时要把这一段加回去，不然会停在它上面一截。只在跳转那一刻量。
  const listRef = useRef<HTMLDivElement>(null);
  const [listTop, setListTop] = useState(0);

  /**
   * 行虚拟化。一条长对话有上千行，此前全部常驻 DOM —— 内存与每次强制同步布局
   * （详情页的钉底 effect 每帧要读一次 scrollHeight）都按行数线性增长。
   *
   * 两条与滚动相关的配置都不是可选项：
   *
   * - `anchorTo: "end"` + `scrollEndThreshold`：流式贴底交给虚拟器自己的测量回路。
   *   详情页那条「pin 时 scrollTop = scrollHeight」的 effect 读的是**复测之前**的
   *   getTotalSize，虚拟化之后它会永远慢一帧（最新输出被压到折叠线以下）。阈值取
   *   与详情页 AT_BOTTOM_SLACK 同一个数，两边对「在不在底部」的判断才一致。
   * 往回翻加载更早的内容时，新插进来的行先按估算高度占位、随后才被实测，落在视口
   * 上方的那些行一改高就会把用户正在看的那一行推走。这件事**不用自己接**：
   * virtual-core 的缺省判据已经分了两档 —— 首次测量补偿所有顶边在视口之上的行
   * （正是前插这一档），复测则只补偿**整行都在视口之上**的，且反向滚动时不补。
   * 覆写成「一律补偿」反而会让流式增长时视口被一路往下拽（上游 #1218）。
   *
   * `getItemKey` 取行的 key 而不是下标：前插之后同一行的下标全变了，按下标缓存
   * 测量结果会让每一行都拿到别人的高度。
   */
  // 豁免理由:虚拟器的测量回调本来就是可变的(measureElement / getVirtualItems
  // 每次测量之后都换),React Compiler 把它 memo 掉会交出过期的行窗口。
  // 桌面端 chat.tsx 在同一处挂的是同一条豁免。
  //
  // eslint-disable-next-line react-hooks/incompatible-library
  const virtualizer = useVirtualizer({
    count: rows.length,
    estimateSize: (index) => estimateRowSizeWithSpacing(rows, index),
    getItemKey: (index) => rows[index]?.key ?? index,
    getScrollElement: () => getScrollElement?.() ?? null,
    overscan: TRANSCRIPT_OVERSCAN,
    anchorTo: "end",
    scrollEndThreshold: AT_BOTTOM_SLACK_PX,
    scrollPaddingStart: -listTop,
  });

  /**
   * 量不出视口高度时整列渲染。
   *
   * 这与详情页「够不够一屏」那条 effect 是同一条原则：量不出高度是**「不知道」而
   * 不是「视口为零」**——判成后者会一行都画不出来（容器此刻是折叠的、还没布局、
   * 或者根本在 jsdom 里）。渲染的是同一段 JSX，区别只在「取哪些下标、要不要绝对
   * 定位」。
   *
   * 量的是 `offsetHeight` 而不是 `clientHeight`：virtual-core 的 observeElementRect
   * 读的就是它。两处量不同的属性时，会出现「这里判定开窗、虚拟器却算出零个可见行」
   * ——转录整个变空。
   */
  const windowed = (getScrollElement?.()?.offsetHeight ?? 0) > 0;
  const placements = windowed
    ? virtualizer
        .getVirtualItems()
        .map((item) => ({ index: item.index, offset: item.start }))
    : rows.map((_, index) => ({ index, offset: null as number | null }));

  useImperativeHandle(
    ref,
    () => ({
      scrollToMessage: (messageId) => {
        const index = rows.findIndex((row) => row.messageId === messageId);
        if (index === -1) return;
        const el = getScrollElement?.();
        const list = listRef.current;
        if (windowed && el && list) {
          const top =
            list.getBoundingClientRect().top -
            el.getBoundingClientRect().top +
            el.scrollTop -
            JUMP_GAP_PX;
          setListTop(top);
          virtualizer.setOptions({
            ...virtualizer.options,
            scrollPaddingStart: -top,
          });
          // 目标多半还没挂上 DOM：位置由虚拟器给，落定后它按实测行高再校一次。
          virtualizer.scrollToIndex(index, { align: "start" });
          return;
        }
        el?.querySelector(`[data-message-id="${messageId}"]`)?.scrollIntoView({
          block: "start",
        });
      },
    }),
    [rows, windowed, virtualizer, getScrollElement],
  );

  // 判空看的是 `displayMessages` 而不是 `messages`：一条刚开的对话在第一帧回来
  // 之前 `messages` 就是空的，而此刻正是最该出三点的时候。看 `messages` 的话
  // 占位消息根本走不到渲染，用户发完第一句面对的是「还没说过话」。
  if (displayMessages.length === 0) {
    return (
      <p className="py-8 text-center text-sm text-muted-foreground">
        {t("session.transcript.empty")}
      </p>
    );
  }

  return (
    // 三个 Provider 是包内组件的前置：端口（宿主能力）、转录局部 UI 态
    // （折叠/展开，按 uiStateKey 存活过重渲染）、会话级静态渲染依赖。
    <TranscriptPortsProvider ports={ports}>
      <TranscriptUIStateProvider key={conversationId ?? sessionId}>
        <TranscriptRenderContext.Provider value={renderCtx}>
          <div
            ref={listRef}
            data-testid="session-detail-transcript"
            data-transcript-spacer={windowed ? "" : undefined}
            style={
              windowed
                ? { height: virtualizer.getTotalSize(), position: "relative" }
                : undefined
            }
          >
            {placements.map(({ index, offset }) => {
              const row = rows[index];
              return (
                <div
                  key={row.key}
                  // 虚拟器的 measureElement 靠 data-index 认行（virtual-core 的
                  // indexAttribute 缺省就是它）。
                  data-index={index}
                  ref={windowed ? virtualizer.measureElement : undefined}
                  data-row-pad=""
                  // 「回到底部」药丸靠它定位视口下沿那条消息，据此数出「下面还有
                  // N 轮」（共享包的 computeBottomVisibleMessageId）。桌面端的行外层
                  // 挂的是同一个属性。
                  data-message-id={row.messageId}
                  // 间距必须打在**被测量的这一层**上：estimateRowSizeWithSpacing
                  // 算的就是「内容高度 + 这个 padding」，分开两层会让估算与实测
                  // 各差一个间距。
                  className={transcriptRowPadClass(rows, index)}
                  style={
                    offset == null
                      ? undefined
                      : {
                          position: "absolute",
                          top: 0,
                          left: 0,
                          width: "100%",
                          transform: `translateY(${offset}px)`,
                        }
                  }
                >
                  {sendingRow && row.messageId === sendingRow.messageId ? (
                    row.isFirstOfMessage ? (
                      sendingRow.node
                    ) : null
                  ) : (
                    <TranscriptRowView
                      row={row}
                      // 只有 live 消息的**末行**承载还在长的尾巴;其余行一律收敛到
                      // 稳定空值,让 TranscriptRowView 的 memo 浅比较恒命中。
                      liveTail={liveTailOf(liveByMessageId, row)}
                      liveBlocks={undefined}
                      // 与 liveTurn 同一个判据：只有正在跑的那条消息的**末行**承载
                      // 它，其余行收敛到稳定空值让 memo 浅比较恒命中。
                      liveRetry={
                        row.isLastOfMessage && row.messageId === liveMessageId
                          ? liveRetry
                          : null
                      }
                      // 同上：只有正在跑的那条消息的**末行**画 meta，其余行收敛到
                      // 稳定空值。
                      liveTurn={
                        row.isLastOfMessage && row.messageId === liveMessageId
                          ? liveTurn
                          : null
                      }
                      // 「这一轮此刻在不在跑」如实交给包（共享包 0db63218 起的入参）。
                      // 包原本从 `liveBlocks !== undefined || liveTail 非空` 反推运行态,
                      // 那说的是「宿主有没有喂还没落库的内容」—— 桌面端恰好恒真,本站
                      // 没有这条分界（liveBlocks 恒 undefined）、活动块当末行时正文又
                      // 不在流,两个条件同时为假,于是活动块在这一端永远不自动展开。
                      // 这一格给的是**轮次级**事实,「是不是这一轮的末行」仍归行模型。
                      turnRunning={row.messageId === liveMessageId}
                      showIndicator={
                        row.isLastOfMessage &&
                        streaming &&
                        row.messageId === lastAssistantId
                      }
                      compacting={false}
                      reconnecting={reconnecting}
                      fallbackModel={fallbackModel}
                    />
                  )}
                </div>
              );
            })}
          </div>
        </TranscriptRenderContext.Provider>
      </TranscriptUIStateProvider>
    </TranscriptPortsProvider>
  );
}

/** 视口上下各多挂几行，滚动时不至于滚到空白再补。 */
const TRANSCRIPT_OVERSCAN = 6;

/**
 * 「算在底部」的容差，取与 SessionDetailView 的 AT_BOTTOM_SLACK 同一个数：
 * 虚拟器的贴底判断与详情页的 pin 判断必须说同一件事，否则会出现「药丸说不在底部、
 * 内容却被钉着往下走」这种自相矛盾的形态。
 */
const AT_BOTTOM_SLACK_PX = 24;

/** 跳到某一条时它与视口上沿之间留的缝：让开上沿那 18px 渐隐。 */
const JUMP_GAP_PX = 18;

const EMPTY_IDS: ReadonlySet<number> = new Set<number>();

function liveTailOf(
  liveByMessageId: ReadonlyMap<number, { liveTail: string }>,
  row: { messageId: number; isLastOfMessage: boolean },
): string {
  if (!row.isLastOfMessage) return "";
  return liveByMessageId.get(row.messageId)?.liveTail ?? "";
}

/**
 * 「没有任何流在跑」的稳定空表。每次渲染新建一个空 Map 会让下游的 memo 全部
 * 失效——而绝大多数时间正是没有流在跑的时候。
 */
const EMPTY_LIVE: ReadonlyMap<number, { liveTail: string }> = new Map();

/**
 * 没接动作时的缺省端口。模块级常量而不是每次渲染新建 —— 换一个新对象会让
 * TranscriptPortsProvider 下游的 memo 每次都失效。
 */
const READ_ONLY_PORTS: TranscriptPorts = createServerTranscriptPorts({
  submitToolPermission: () => {
    throw new Error("Transcript rendered read-only: no submit action wired");
  },
  submitAnswer: () => {
    throw new Error("Transcript rendered read-only: no submit action wired");
  },
  submitToolApproval: () => {
    throw new Error("Transcript rendered read-only: no submit action wired");
  },
});

import { rpcMethods } from "@agentre-hub/agentre-wire";
import {
  EventAskUserQuestionAnswered,
  EventImage,
  EventSteerConsumed,
  EventContextWindowUpdated,
  EventToolPermissionResolved,
  EventUsageRecorded,
  EventUserMessage,
  SessionLifecycleInterrupted,
  SessionLifecycleRunning,
  type SessionSummary,
} from "@agentre-hub/agentre-wire";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";

import {
  AgentAvatar,
  cn,
  DecisionCardEnvProvider,
  MESSAGE_AVATAR_CLASS,
  createTranscriptProjector,
  expectedSteerMode,
  noteDelivered,
  noteInterrupted,
  noteTurnEnded,
  indicatorHostMessageId,
  normalizePermissionMode,
  opensAssistantMessage,
  recordRecentTarget,
  reduceSessionState,
  removedMachineLabel,
  resolveProviderPillState,
  resolveTextOnlyModelName,
  type ChatComposerHandle,
  type FillComposerInput,
  type ModelTarget,
  type PreviewAnchor,
  type ReasoningEffortValue,
  type SendSurfaceReplyInput,
} from "@agentre-hub/agentre-ui";

import AppShell, { IdentityUnstableStrip } from "@/components/AppShell";
import {
  RetryCountdownStrip,
  UNREACHABLE_AFTER_MS,
  useDelayedFlag,
} from "@/components/session/SessionConnectionIndicator";
import { useMe } from "@/hooks/use-me";
import { FailureNotice } from "@/components/console";
import { useIsMobile } from "@/components/use-is-mobile";
import SessionDetailHeader from "@/components/session/SessionDetailHeader";
import SessionComposerBand, {
  dockedRequestId,
  isComposeReadonly,
  pickDockedPermission,
} from "@/components/session/SessionComposerBand";
import SessionFilePreviewColumn from "@/components/session/SessionFilePreviewColumn";
import SessionScrollBody from "@/components/session/SessionScrollBody";
import { useConsoleToolWindows } from "@/components/session/toolwindows";
import { CompactToolWindows } from "@/components/session/toolwindows/CompactToolWindows";
import { useSummaryQuery } from "@/components/session/toolwindows/summary-query";
import { ConsoleToolWindowLayout } from "@/components/session/toolwindows/ConsoleToolWindowLayout";
import type { TranscriptHandle } from "@/components/session/Transcript";
import {
  useFilePreviewLayer,
  useFilePreviewTabs,
} from "@/components/session/useFilePreviewTabs";
import SessionModelControl from "@/components/session/SessionModelControl";
import SessionReasoningEffortControl from "@/components/session/SessionReasoningEffortControl";
import { turnDoneFrames } from "@/components/session/turnDone";
import {
  DevicePresenceWatcher,
  useReconnectProbe,
  useSessionTargetDevice,
} from "@/components/session/useSessionTargetDevice";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { useRelayChannel } from "@/hooks/use-relay";
import {
  messageQueueStore,
  queuedSurfaceReplies,
} from "@/lib/messageQueueStore";
import { useRetryOnRecovery } from "@/hooks/use-retry-on-recovery";
import { useDeviceNames } from "@/hooks/use-device-names";
import { deviceDisplayName } from "@/lib/devices";
import {
  TranscriptSessionId,
  appendFrames,
  pendingUserMessage,
  toTranscriptFrame,
  type SessionEventFrame,
} from "@/components/session/transcriptFrame";
import { nextPreviewTail } from "@/components/session/previewTail";
import {
  lastUsedModelId,
  modelChoiceChangedSinceLastUse,
  resolveContextWindow,
  sessionContextReport,
} from "@/components/session/sessionModel";
import { conversationTarget, machineTarget } from "@/lib/relayTarget";
import {
  transcriptCache,
  type CachedTranscript,
  type CachedTranscriptAgent,
} from "@/lib/transcriptCache";
import { api, ApiError } from "@/lib/api";
import { describeFailure } from "@/lib/describeFailure";
import { disconnected } from "@/lib/relayClient";
import {
  decodeAbortSupport,
  decodePermissionModeMeta,
  decodeReasoningEffortSupport,
  type PermissionModeMeta,
} from "@/lib/backendCapabilities";
import {
  ContextWindowRefreshMs,
  useContextWindows,
  useEngineCatalog,
} from "@/lib/engineCatalog";
import { agentRoster } from "@/lib/agents";
import { projectRoster, type ProjectNode } from "@/lib/projects";
import {
  deriveSessionViewStatus,
  sessionTitle,
  type SessionViewStatus,
} from "@/lib/sessionView";
import {
  loadMirrorTail,
  mirrorRowToSummary,
  fetchMirrorRow,
  type MirrorSessionItem,
  type RemovedDevice,
  writeCLIModelToOrigin,
  writeModelTargetToOrigin,
  writeReasoningEffortToOrigin,
} from "@/components/session/sessionMirror";
import {
  useSessionCLIModel,
  type SessionCLIModelValue,
} from "@/components/session/useSessionCLIModel";
import { useLiveTurnTiming } from "@/components/session/useLiveTurnTiming";
import { useSessionDecisionPorts } from "@/components/session/useSessionDecisionPorts";
import { pluginSettingsPath } from "@/lib/pluginRoutes";
import { stopReachable, useTurnStop } from "@/components/session/useTurnStop";
import {
  useSessionSend,
  useTurnActivity,
} from "@/components/session/useSessionSend";
import { useSessionDelivery } from "@/components/session/useSessionDelivery";
import {
  consumedSteerRefs,
  deliveredIds,
  queuedTurnRefs,
  receiveQueueSnapshot,
  useSteerQueue,
  useSteerQueueSync,
} from "@/components/session/useSteerQueue";
import { useSteerQueueActions } from "@/components/session/useSteerQueueActions";
import { useSurfaceReplyPorts } from "@/components/session/useSurfaceReplyPorts";
import {
  RELAY_TAIL_FRAMES,
  useTranscriptScrollback,
} from "@/components/session/useTranscriptScrollback";

/** GET /v1/workspace/agents 里头部要的四列：身份、名字、调色板色、图标键。 */
interface WorkspaceAgent {
  sync_id: string;
  name: string;
  avatar_color?: string;
  /** 图标或预设的持久化 key（`avatar_icon` 原样）；解 key 那一步在共享包里。 */
  avatar_icon?: string;
  /** 成员生效的引擎配置（成员 › 部门链 › 账号默认）；一份都没有时 sync_id 为空串。 */
  engine?: { sync_id: string; runtime: string };
  /**
   * 成员这一层之后实际跑的模型 / 力度（成员覆盖 > 引擎配置，覆盖的固定模型失效时已回落）。
   * 老服务端没有这两个键：缺席时退回引擎配置自身的值。
   */
  effective_model?: {
    provider_key?: string;
    model_key?: string;
    cli_model?: string;
  };
  effective_reasoning_effort?: string;
}

/** 转录变了之后停手这么久才存回本机：实时帧一批批到，不是每帧都写一次 IndexedDB。 */
const LOCAL_SAVE_DEBOUNCE_MS = 500;

const NO_IDS: readonly string[] = [];

/** 一页帧里出现过的工具审批请求号（本机那一页停在哪几张审批卡上，见 localPage）。 */
function permissionRequestIds(frames: readonly SessionEventFrame[]): string[] {
  const ids: string[] = [];
  for (const f of frames) {
    const event = f.event as { kind?: string; requestId?: string } | undefined;
    if (event?.kind === "tool_permission_request" && event.requestId) {
      ids.push(event.requestId);
    }
  }
  return ids;
}

/**
 * 会话详情视图的导航形态（任务 5 重构边界）：
 *   - "page"：整屏形态（移动端 `/chat/:conversationId`）。包 AppShell（TopBar 标题 +
 *     SideNav），带返回行（返回列表 + 机器名与在线状态）。
 *   - "embedded"：桌面 Chat 右栏嵌入形态。不包 AppShell、无返回行；只渲染真实详情
 *     （标题/状态/转录/审批/Composer），由外层容器给尺寸。保存 / 删除两端都不在这里——它们的入口在索引的行上（决策 5 / 11）。
 */
export type SessionDetailViewForm = "page" | "embedded";

export interface SessionDetailViewProps {
  /** 目标设备（agentred）在账号下的 id；null = 已移除，没有可连的设备。 */
  deviceId: number | null;
  /** 这条对话的身份，全局唯一（决策 1）。URL、索引行与镜像都拿它寻址。 */
  conversationId: string;
  /**
   * 这条对话的**发起端**指纹。它不再是身份的一半，但仍是请求参数：wire 的
   * `ResolveSessionPeer` 省略它就是「调用方自己的对端」。索引行直接知道它
   * （/v1/agent-sessions 的 peer_fingerprint），传进来就省掉一次认领。
   */
  peerFingerprint?: string;
  form?: SessionDetailViewForm;
  /** 整屏形态返回行回到哪（宿主的会话列表地址，带着进来时的范围）。 */
  backTo?: string;
  /**
   * 打开这条对话时就该摆在模型控件旁边的一句话。
   *
   * 唯一来路是「刚刚从草稿页把它发起出来，用户选了模型，但那台机器没能把这个
   * 选择记下来」：第一轮确实按所选模型跑了，后续轮次会回到跟随 Agent 绑定 ——
   * 不说的话，这一屏会对着一条其实没钉住的对话显示「跟随 Agent 绑定」，而用户
   * 明明选过。用户改一次模型就被顶掉，它说的本来就是发起那一刻的事。
   */
  initialModelNote?: string | null;
  /**
   * 「力度没能钉住」那一句（与 initialModelNote 同一条来路：草稿页刚把这条对话派发
   * 出来，而那台机器没能把所选档位记下来）。
   */
  initialEffortNote?: string | null;
  /**
   * 摘要两条来路都还没落地时先摆的标题。
   *
   * 唯一的作用是**填掉冷启动那一段空窗**：`session.list`（中继票 + WS + attach）
   * 与账号镜像那一行（一次 HTTP）都要往返，期间头部只能退回 `#<会话号>` —— 一串
   * 十六位数字，用户认不出那是哪条对话，而这正是「消息发出去之后画面在闪」的那
   * 一段。宿主手上本来就有这个名字：左栏点行时是那一行的标题，草稿派发时是
   * `deriveTitle(第一句话)`，两者都不必再问一次。
   *
   * 只是**兜底**，不是覆盖：任一条来路落地后一律以它为准（见 displayTitle），
   * 所以这里给的是不是最新的并不要紧。给不出时照旧退回 `#<会话号>`。
   */
  initialTitle?: string;
  /**
   * 账号镜像里的**那一行**，由宿主直接递下来。
   *
   * 左栏点一行进右栏时，这一行就是索引取回来的那一行——标题、Agent 身份、发起端
   * 指纹、模型目标都在上面，正是本页认领那一趟要问回来的东西。递下来就省掉那次
   * `/v1/agent-sessions?session_id=`，而且头部不必等一个 HTTP 往返才认得出这是哪
   * 条对话。
   *
   * 给不出时（移动端从 URL 下钻、分享链接进来）照旧自己认，不猜。它与
   * `initialTitle` 的区别是**整行**与**一个名字**：给了整行就连替补摘要一起有了，
   * `initialTitle` 只填得了标题那一格。
   */
  initialRow?: MirrorSessionItem;
  /** 承载设备已从账号移除（只有按地址认出这一行时由 ResolvedSessionDetail 给）。 */
  removedDevice?: RemovedDevice;
  /**
   * 这条对话的第一轮是**什么时候派发出去的**（`Date.now()`）。
   *
   * 唯一来路与 `initialModelNote` 同一条：草稿页刚把它发起出来。那一轮是这个浏览器
   * 几百毫秒前开的，可本页装载时 attach 只看得到「对端已经在跑」——而「接进来时
   * 已经在跑」本页一律不计时（那种轮次什么时候开的它不知道）。交出这个时刻，第一轮
   * 的耗时才不必等它跑完才出数。
   *
   * 过期的一律不作数（见 `useLiveTurnTiming` 的窗口）：导航 state 会跟着历史记录
   * 一直留着，十分钟后刷新页面它还在手上。
   */
  initialTurnStartedAt?: number;
  /**
   * 刚从草稿页发出去的**那一句**（`DispatchedSession.userText`）。
   *
   * 与 `initialTitle` 同一条来路、同一件事，只是它填的是转录那一带而不是头部：
   * 草稿页在派发在飞时已经把这句话与三点画出来了，而本视图从**空事件表**起手 ——
   * 转录的两条来路（账号镜像的一次 HTTP、中继的票 + WS + attach + 补齐）都要往返，
   * 期间那一带只剩一片骨架，用户刚说完话就眼看着自己的话消失、界面重搭一遍。
   *
   * 只是**接力**：转录一有内容（哪一条来路先到都算）它就整条让位，也从不进
   * `events` —— 那一份是对端说过的话，混进去会让下一次按 seq 拼接对不上号。
   */
  initialUserText?: string;
  /**
   * 这条对话属于哪个 Agent —— **宿主已经知道的那一份**（草稿页刚挑的那个）。
   *
   * 与 `initialTitle` / `initialUserText` 同一条路子：那一屏手里现成的东西，没有理由
   * 让用户在这里再等一圈网络。名字要两条链式的异步才解得开（先由镜像行 / `session.list`
   * 认出 agentSyncId，再拿它去账号清单换名字与头像），期间抬头一个字都说不出。
   *
   * 只是**种子**，不改判定：身份一落地就以实况为准（见下面 `agent` 那处的取舍）。
   * 给不出时（点左栏一行、从 URL 直接进来）照旧自己解，不猜。
   */
  initialAgent?: {
    sync_id: string;
    name: string;
    avatar_color?: string;
    avatar_icon?: string;
  };
  /**
   * 标记已读成功后通知拥有索引的宿主：**标在哪个身份上**，以及服务端记下的时刻。
   *
   * 递这两样而不是只喊一声：服务端专门把时刻回了出来（MarkSessionReadResponse
   * 「供客户端就地覆盖那一行」），宿主拿它改自己手里那一行就够了，不必为了一个
   * 已经知道的值再重取一遍整页索引。
   *
   * 交回的是这条对话的身份（`conversation_id`）：宿主手里那一行的键就是它，
   * 不必再凑一个。
   */
  onMarkedRead?: (conversationId: string, lastReadAt: number) => void;
  /**
   * 手机整屏：页头 ⋯「对话信息」弹层里的「删除」（规格 2026-11-05：长按菜单的每一项
   * 在别处都有看得见的入口，删除的那一处是对话页 ⋯）。确认层与删除本身归宿主（与
   * 列表行同一个）；不给就不摆。桌面页头不读它。
   */
  onDelete?: () => void;
}

/**
 * 可复用真实会话详情视图：attach + 按 seq 游标补齐（origin 原样带回 R4/R6）、
 * 实时事件、待审批/提问决策（R10）、发新消息（R9）、七类不可达状态（R11）都在这
 * 一份实现里，路由页与桌面右栏共用，不回退。
 *
 * 详情头部对齐正式画板（X9Mjl/uqEha 的 DetailHeader）：标题 + 状态标记 + 机器 meta。
 * 画板中无协议支持的「分享链接」、文件改动面板、自动挂起倒计时、权限模式、会话轮次、
 * 快速提示词一律不渲染（规格「任务必要性 + 真实能力」双重判定）。
 *
 * 「more」那颗按钮曾经也在这份不渲染的名单上，同一条理由：点开全是灰项不如不摆。
 * 现在它摆了 —— 因为菜单里终于有了一条不需要任何协议支持的真项目（复制会话号，
 * 见 SessionDetailHeader）。名单上其余几样仍然成立，判据没有松动。
 */
export default function SessionDetailView({
  deviceId,
  conversationId,
  peerFingerprint,
  form = "page",
  backTo,
  initialModelNote,
  initialEffortNote,
  initialTitle,
  initialTurnStartedAt,
  initialUserText,
  initialAgent,
  initialRow,
  removedDevice,
  onMarkedRead,
  onDelete,
}: SessionDetailViewProps) {
  // 没有设备时只剩占位：它只参与按目标重置和拼输入框的 key，不拿去寻址。
  const did = deviceId ?? 0;
  const sid = conversationId;
  const originProp = peerFingerprint?.trim() || undefined;
  const { t } = useTranslation();
  const navigate = useNavigate();
  const isPage = form === "page";
  // 移动端的整屏形态走沉浸：壳的顶栏与底部 tab 都不画，头部合成一层（决策 3）。
  const isMobile = useIsMobile();
  const immersive = isPage && isMobile;

  /** 这条会话所属 Agent 的名字与调色板色，按 summary.agentSyncId 解。 */
  const [agents, setAgents] = useState<WorkspaceAgent[]>([]);
  /**
   * Agent 清单问过了没有（成功或失败都算）。与「清单是不是空的」不是一回事：
   * 解不出名字在这两种情形下要说的话不同 —— 还没问到是空窗（等一下就有），
   * 问过了还解不出是终局（老会话没有 agentSyncId）。转录抬头据此决定要不要
   * 先摆中性名（见 agentPending）。
   */
  const [agentsSettled, setAgentsSettled] = useState(false);
  /**
   * 账号的项目树。头部要拿这条对话钉的 projectSyncId 换一个名字与调色板色 ——
   * 与 Agent 名同一种取法：解不出就不摆那一维，不拿标识本身顶上。
   */
  const [projects, setProjects] = useState<ProjectNode[]>([]);
  /**
   * 两份名单各自最近一次读失败的原值（成功即清）。只给恢复信号看：网络回来、回前台、
   * 通道重连时失败的那份自己再取一次（规格 2026-11-25 K3），名字随之补上。
   */
  const [agentsError, setAgentsError] = useState<unknown>(null);
  const [projectsError, setProjectsError] = useState<unknown>(null);
  /** 重取靠它换依赖：effect 只在回调里写状态。 */
  const [rosterRound, setRosterRound] = useState({ agents: 0, projects: 0 });
  const { profiles: engineProfiles, catalog: pickerCatalog } = useEngineCatalog(
    { refreshMs: ContextWindowRefreshMs },
  );
  const [permissionMode, setPermissionMode] = useState("");
  /**
   * 执行端报的权限档位元数据。三态见 SessionComposer 的 permissionModeMeta：
   * undefined = 还没问到 / null = 问不出 / 有值 = 那台机器的实话。
   */
  const [permissionModeMeta, setPermissionModeMeta] = useState<
    PermissionModeMeta | null | undefined
  >(undefined);
  /** 上一次切档失败的说明。 */
  const [permissionError, setPermissionError] = useState<string | null>(null);
  /**
   * 用户这一次选的 ModelTarget；null = 还没选过，按落库那一份显示。
   * 写入成功前就乐观反映，失败时回滚（见 changeModelTarget）。
   */
  const [modelTarget, setModelTarget] = useState<ModelTarget | null>(null);
  /** 上一次改模型失败 / 只写成一台的说明。 */
  const [modelTargetNote, setModelTargetNote] = useState<string | null>(
    initialModelNote ?? null,
  );
  /**
   * 这个后端支不支持会话级思考力度（执行端自报的能力位，规格 2026-09-01 决策 6）。
   * 为假时整颗控件不渲染 —— 不置灰、也不解释一个用户改不了的事实。
   */
  const [supportsReasoningEffort, setSupportsReasoningEffort] = useState(false);
  /**
   * 这个后端停不停得下一轮（同一份能力应答，规格 2026-11-06 A2 决策）。三态：
   * 只有 `false`（执行端明确报告停不了）才收起两处停止键；`null` = 还没问到 / 问不到，
   * 维持一直以来的样子——照旧摆着。
   */
  const [abortSupport, setAbortSupport] = useState<boolean | null>(null);
  /** 用户这一次选的力度；null = 还没选过，按落库那一份显示。 */
  const [reasoningEffort, setReasoningEffort] = useState<string | null>(null);
  /** 只写成一台 / 派发时没钉住的说明——摆在控件旁边，不是错误。 */
  const [reasoningEffortNote, setReasoningEffortNote] = useState<string | null>(
    initialEffortNote ?? null,
  );
  /**
   * 两台都没写成时的原因。这才是控件自己的失败，交给共享 Picker 的
   * `errorText`，让它出现在弹层底部的错误行里（spec「失败与恢复」），
   * 不进旁边那条如实说明的 sibling note。
   */
  const [reasoningEffortError, setReasoningEffortError] = useState<
    string | null
  >(null);
  const [summary, setSummary] = useState<SessionSummary | null>(null);
  /**
   * 装载那一遍的执行端清单答过没有、答的是什么（弱网决策 10）。
   *
   * 清单与镜像转录并行去问，两边谁先回来都行；游标对齐、attach 与补齐要两边都答过
   * 才跑（见 attach effect）。所以清单的答复要先存下来等镜像，而不是在同一趟异步
   * 里接着往下走。
   *
   * 记着是在**哪一个客户端**上问的：通道在 ready 之前换了客户端，上一个客户端答的
   * 那一份不算数（origin 与游标都是那条连接上的账）。连接一断就作废（见中继 hook
   * 之后那一段渲染期重置）——与从前一样，重连回来从清单起整趟再走一遍。
   *
   * `summary` 不能顶这一格：清单里没有这一条时 summary 如实是 null，而「还没答」
   * 与「答了但没有」对发送是两回事——前者排队等它，后者是「还没发出去」（决策 11）。
   */
  const [listed, setListed] = useState<
    | {
        client: import("@/lib/relayClient").RelayClient;
        ok: true;
        summary: SessionSummary | null;
        /** 重连后重问的才有：发问那一刻的 `turnsStartedRef`。 */
        turnsStarted?: number;
      }
    | { client: import("@/lib/relayClient").RelayClient; ok: false }
    | null
  >(null);
  /**
   * 账号镜像那一行派生出来的摘要 —— 头部的**替补**来路。
   *
   * 与 summary 分开存，不合成一个：中继的摘要是执行端此刻的实况，镜像那一行是账号
   * 里记下的上一次。合成一个的话，两条 effect 谁后落地谁说了算，机器在线时头部会
   * 被一份旧快照盖回去。分开之后先后次序不再要紧 —— 渲染时永远实况优先（identity）。
   */
  const [mirrorSummary, setMirrorSummary] = useState<SessionSummary | null>(
    null,
  );
  const [events, setEvents] = useState<SessionEventFrame[]>([]);
  /**
   * 预览尾巴：这一刻还没定稿、只用于逐 token 呈现的那几帧（协议 0.2.0 的预览帧）。
   *
   * 它与 `events` 分开存，因为两者的寿命不同：`events` 是转录本身、只增不减；尾巴在
   * 每个持久帧到达时清空。规则与理由都在 previewTail.ts。
   */
  const [previewTail, setPreviewTail] = useState<SessionEventFrame[]>([]);
  /**
   * 预览帧里那条 `context_window_updated`：agentred 只把它当预览扇出（不入转录、
   * 不补齐），而它是这一轮「在跑什么模型、有没有实测窗口」最早的来路。随这一轮的
   * 终态帧作废，之后由持久帧说话。
   */
  const [liveContext, setLiveContext] = useState<SessionEventFrame | null>(
    null,
  );
  // 桌面端仍在场时写失败：表示该会话钉住的 agentred 当前不可用（历史可读、新写入停用）。
  const [pinnedAgentredUnavailable, setPinnedAgentredUnavailable] =
    useState(false);
  const [ready, setReady] = useState(false);
  /**
   * server 镜像里的历史读到哪一步：settled = 这个目标问过了（成功或失败都算），
   * loaded = 真读到了。两者分开，是因为「问过但账号里没有」与「还没问」在界面上
   * 是两回事：前者要如实说读不到，后者还在路上。
   */
  const [history, setHistory] = useState({ settled: false, loaded: false });
  /**
   * 本机存着的那一页（规格 2026-11-25 决策 A1 对话部分）画出来了没有、新的到了没有。
   *
   * 最近打开的 30 条对话各存一页（`transcriptCache`）：点进来先画它，镜像那一页到了
   * 再按 seq 合并（见镜像那只 effect）。`fresh` = 镜像那一页已经到了；在那之前
   * （以及中继补齐落定之前）手机页头说「同步中」（A5）。
   *
   * `permissionIds` 是这一页里那几条工具审批：本地停在待审批卡上时，那台机器是不是
   * 还在等要问过才知道，问到之前停靠条置灰（d9）。
   *
   * 按 sid 记：右栏换对话是同实例换 props，上一条的这一格不能漏到下一条上。
   */
  const [localPage, setLocalPage] = useState<{
    sid: string;
    fresh: boolean;
    agent?: CachedTranscriptAgent;
    permissionIds: readonly string[];
  } | null>(null);
  /**
   * 镜像首屏那一页的边界：存回本机时从哪一格起算、往前还有没有。null = 这一趟没从
   * 镜像读到内容（未保存的对话、读失败），不存 —— 超出 30 条与不在账号里的对话照旧。
   */
  const [savePage, setSavePage] = useState<{
    sid: string;
    oldestSeq: number;
    hasBefore: boolean;
    lastSeq: number;
    /**
     * 存回本机最多几帧：首屏那一页投影出来的帧数（一页多大由服务端的预算定，这里
     * 不另设常数）。实时帧把它撑大时从最老那头裁（transcriptCache 的 latestPage）。
     */
    pageSize: number;
  } | null>(null);
  /** 从这台机器补齐失败（此前是 catch {} 静默吞掉的）。 */
  const [catchUpFailed, setCatchUpFailed] = useState(false);
  /**
   * 已经看着几轮落定了。0 = 装载之后还没有过轮次边界。
   *
   * 「摘要重取」与「已读补记」两件事都挂在它上面：它们的触发时机是同一个（一轮跑
   * 完），而两件事的收尾都要有 alive() 守着——异步应答不能落到已经换掉的目标上。
   * 所以它是一个由回调点火、由 effect 消费的计数，而不是在回调里直接 await
   * （回调里没有地方拿 alive()）。
   */
  const [turnEpoch, setTurnEpoch] = useState(0);

  const clientRef = useRef<import("@/lib/relayClient").RelayClient | null>(
    null,
  );
  /**
   * 别的对端发起的会话（R4：清单列的是这台机器上的**全部**会话）在 daemon 上的键是
   * (发起端指纹, 会话 id)。清单在 summary.peerFingerprint 上交出这个 origin，此后
   * 每一次 attach / pull / 控制请求与 runtime.run 都要原样带回 —— 省略即
   * 「调用方自己的对端」，操作的会是本浏览器名下那条同号空会话。
   */
  const originRef = useRef<string | undefined>(undefined);
  /** 输入框的整条草稿句柄：排队消息撤回、恢复时往里放。 */
  const composerHandleRef = useRef<ChatComposerHandle | null>(null);
  /**
   * 已经为哪一条对话记过「读到这里」了。键就是 `conversation_id`（决策 1）。
   * 同一条重渲染不再记一次；换一条才再记。
   */
  const markedReadRef = useRef<string | null>(null);
  /**
   * server 镜像的历史应用到的最后一个 seq。中继客户端可能晚于历史才出现（换 ticket
   * 是异步的），所以预置游标要落在 attach 之前那一刻，而不是历史刚读完的那一刻。
   */
  const mirrorSeqRef = useRef(0);
  /**
   * 从本机那一页画出来的帧（按对象认）。镜像那一页到了之后它们让位：同号的换成镜像
   * 那一份，没号的也撤掉（本机那一份无从判断是不是同一条）。
   */
  const localFramesRef = useRef<WeakSet<SessionEventFrame>>(new WeakSet());
  /** 账号镜像里的那一行（宿主递下来的或自己认回来的），存回本机时一起存。 */
  const mirrorRowRef = useRef<MirrorSessionItem | undefined>(undefined);
  /**
   * 这条会话是在**哪一个**中继客户端上 attach + 补齐过的。
   *
   * 「接上了」属于一条通道，不属于这一屏：daemon 只给 attach 过这条会话的那条连接
   * 扇出实时帧（订阅按连接记）。而通道目标在 ready 之后还会换 —— 草稿页刚交接过来
   * 时账号里还没有这一行，按机器寻址；那一行落地后改按对话寻址，`useRelayChannel`
   * 还掉机器那条、借来一条新的。只认 `ready` 的话新通道上从没 attach 过，这一屏从此
   * 收不到实时帧，直到刷新。所以客户端一换，就在新客户端上再接一次（见 attach effect）。
   */
  const attachedClientRef = useRef<
    import("@/lib/relayClient").RelayClient | null
  >(null);
  /**
   * 转录的提交后快照：换通道重接时要知道这一屏已经画到了哪个 seq（只在那一刻读，
   * 不进任何依赖）。
   */
  const eventsRef = useRef<SessionEventFrame[]>([]);
  /**
   * 转录的滚动、钉底、前插补偿与「更早的」续读整片归 useTranscriptScrollback；
   * 本组件只读它交出来的那几样，不碰 pinRef / 前插补偿那些内部账。
   */
  const scrollback = useTranscriptScrollback({
    did,
    sid,
    originProp,
    events,
    setEvents,
    clientRef,
    originRef,
  });
  /**
   * 待决清单与那两条提交路径（面板 / 转录里的卡）整片归 useSessionDecisionPorts。
   */
  // 解出来单放一格：`ref={scrollback.scrollRef}` 这种成员表达式过不了
  // react-hooks/refs —— 规则看不出成员访问取到的是 ref 对象本身还是它的值。
  const { scrollRef } = scrollback;
  /**
   * 转录里点开的文件预览（规格 2026-09-08）。标签状态住在宿主，取数经中继。
   *
   * `previewFileRef` 让端口对象不必随 cwd / 连接状态重建：能不能预览是**点下去
   * 那一刻**的事实，由 ref 后面这个函数当场回答。答 false 时包不会开面板。
   */
  const preview = useFilePreviewTabs();
  // 移动端预览是整屏一层、占一条 history（决策 2、4）；桌面照旧是 420 右栏。
  const previewLayer = useFilePreviewLayer({
    enabled: isMobile,
    activePath: preview.activePath,
  });
  const previewCwdRef = useRef("");
  const previewFileRef = useRef<
    (path: string, anchor?: PreviewAnchor) => boolean
  >(() => false);
  /**
   * 两个 ref 在**提交之后**同步，不在渲染期写（react-hooks/refs：渲染期读写 ref
   * 会让 React 的一致性假设失效）。这对语义没有损失：链接点下去那一刻已经过了
   * 提交，读到的就是当下这一版 cwd。
   */
  useEffect(() => {
    previewCwdRef.current = summary?.cwd ?? "";
    previewFileRef.current = (path: string, anchor?: PreviewAnchor) => {
      // 没有实况 cwd 就没有工作根可读 —— 答 false，包据此不出入口。
      if (!previewCwdRef.current) return false;
      // 定位目标（链接里写的 `:311-330`）跟着一起进标签：这一层不解释它，面板
      // 拿到之后才去滚编辑器。
      preview.open(path, anchor);
      previewLayer.show();
      return true;
    };
  });

  /** 这条对话排队中与未发送的消息：中继回调往里写，见 useSteerQueue。 */
  const messageQueue = useMemo(() => messageQueueStore(sid), [sid]);

  const sendSurfaceReplyRef = useRef<
    (input: SendSurfaceReplyInput) => Promise<void>
  >(async () => {
    throw new Error(t("session.status.connecting"));
  });
  const fillComposerRef = useRef<(input: FillComposerInput) => void>(() => {});
  const openPluginSettingsRef = useRef<(pluginSyncId: string) => void>(
    () => {},
  );

  const decisions = useSessionDecisionPorts({
    sid,
    clientRef,
    originRef,
    previewFileRef,
    fillComposerRef,
    openPluginSettingsRef,
  });

  /**
   * 轮次状态（转录的三点、占位）整片归 useTurnActivity。
   * 它排在中继之前：onRunResultDone / onAutonomousTurnStarted 与 attach 都要写它。
   */
  const turn = useTurnActivity(sid);
  /**
   * 这一轮跑到第几秒。共享包那条 meta 靠它才开表 —— 耗时 / 首字 / tok/s 在 wire 上
   * 只出现在终态帧（见 turnDone），不自己数的话，跑的那几十秒里那一格是死的。
   *
   * 排在中继之前的理由与上面那只一样：实时回调要往里写。
   */
  const liveTurn = useLiveTurnTiming(initialTurnStartedAt);
  // 已装载的目标会话标识：桌面 Chat 右栏点行 A 再点行 B 时是同实例换 props（无
  // key 强制重挂），会话级状态必须随 (did, sid) 变化重置，否则右栏残留上一条会话的
  // 标题/转录/决策，发消息也落在上一条的 origin 上。用 React 官方的「prop 变化时
  // 重置 state」渲染期调整模式（不能在 effect 里裸调 setState —— lint 禁止）。
  // 设备/账号级状态（machineOnline / meValid）不在此列，由各自 effect 随
  // did 刷新。originRef 由 attach effect 每次重新推导，不需要在这里清；镜像历史
  // 的进度（history / mirrorSeqRef）随目标一起重来，否则 B 会接着 A 的游标读。
  const [lastTarget, setLastTarget] = useState({ did, sid, originProp });
  if (
    lastTarget.did !== did ||
    lastTarget.sid !== sid ||
    lastTarget.originProp !== originProp
  ) {
    setLastTarget({ did, sid, originProp });
    setHistory({ settled: false, loaded: false });
    setLocalPage(null);
    setSavePage(null);
    setSummary(null);
    setListed(null);
    setMirrorSummary(null);
    setEvents([]);
    setPreviewTail([]);
    setLiveContext(null);
    decisions.reset();
    // 换目标就是换了一批文件：上一条开着的预览标签不能漏到下一条里。它跟着这
    // 一族一起清，而不是自己再开一格按 sid 判定的状态 —— 会话标识是各端本地自
    // 增的（见 relayClient 的游标注释），(did=A, sid=42) 与 (did=B, sid=42) 是
    // 两条不同机器上的对话；只看 sid 的话切过去时标签留着、cwd 却已清空，右栏
    // 当场拿一个空 root 去读，等 B 的摘要落地又把 A 的 relPath 读成 B 的文件。
    preview.reset();
    turn.reset();
    liveTurn.reset();
    setPinnedAgentredUnavailable(false);
    // 力度那三格同属会话级：不清的话，B 的控件会摆着 A 刚选的那一档，而能力位
    // 要等新摘要落地才重问（此刻摆的是上一条会话那个后端的答案）。
    setReasoningEffort(null);
    setReasoningEffortNote(null);
    setReasoningEffortError(null);
    setSupportsReasoningEffort(false);
    // 能力位要等新摘要落地才重问：此刻手上的是上一条会话那个后端的答案。
    setAbortSupport(null);
    setReady(false);
    scrollback.reset();
    setCatchUpFailed(false);
    // 不清的话，切过去那一瞬 effect 会带着上一条对话攒下的序号立刻跑一遍。
    setTurnEpoch(0);
  }

  // 目标机器与它的可达性（device / deviceError / machineOnline / meValid / removed）
  // 整片归 useSessionTargetDevice；本组件只读它们。
  const target = useSessionTargetDevice(deviceId, sid);
  const { device, deviceError, machineOnline, meValid, retryDevice } = target;

  // 已移除有两处来路：按地址打开时没有设备 id，由 ResolvedSessionDetail 从镜像行带下来；
  // 有设备 id 的由上面那只 hook 现场判出来。
  const removed = deviceId === null ? (removedDevice ?? null) : target.removed;
  const removedLabel = removed
    ? removedMachineLabel(removed.name, removed.fingerprint)
    : null;
  const machineName =
    removedLabel?.text ?? (device ? deviceDisplayName(device) : undefined);

  /**
   * 这条通道声明的目标（决策 11 的入口分流）。
   *
   * 账号里**有**这条对话（宿主递下来那一行，或本页自己认出来的那一行）时按对话寻址
   * ——服务端查名单解析出承载它的机器，这一页全程不需要知道那是哪一台。账号里没有
   * （机器轴上那些还没保存的对话是大多数，服务端解析不出它们）时按机器寻址，而那时
   * 机器正是用户刚点进来的这一台，本来就在上下文里。
   *
   * 认领落定之前**不开通道**：分流一旦选错就是一条通道级错误，而账号那一行本页无论
   * 如何都要问一次，等它一个往返比猜一次再改口干净。
   *
   * 但「认领落定」说的是**这条对话在不在账号里**有了答案，不是「转录读回来了」。
   * 这两件事此前共用 `history.settled` 一格，而它要等 `/v1/agent-sessions/transcript`
   * 整趟回来才翻真 —— 账号那一行早在这之前就到手了（宿主直接递下来的话渲染期就有）。
   * 于是每切一条对话都白等一趟 HTTP 才开始连，而 `deriveSessionViewStatus` 把「目标
   * 还没定下来」读作 connecting，头部整段摆着一枚转圈的芯片和一条扫过底边的进度条，
   * 说着一件此刻根本没在发生的事（联调机上实测 120ms）。所以答得出的时候就走：
   * 账号里有这一行是**肯定**的答案，不会再被那一趟转录改口。
   *
   * 排序因此翻了过来 —— 只有「按机器寻址」那一支还等 `history.settled`：它是**否定**
   * 的答案（账号里没有这一行），而否定要等那一趟真的问完才成立。
   *
   * 补齐的先后不受影响：attach 那只 effect 自己也守着 `history.settled`（镜像那一段
   * 不走客户端的游标去重，必须先落地）。这里提前的只是**把通道开出来**。
   */
  const savedInAccount = initialRow !== undefined || mirrorSummary !== null;
  // 已移除就没有中继目标：连过去只会被服务端以「目标不存在」关掉。设备回来后
  // removed 清空，下面那条正常规则原样接回。
  const relayTarget = removed
    ? null
    : savedInAccount
      ? conversationTarget(sid)
      : !history.settled
        ? null
        : device?.online
          ? machineTarget(device.fingerprint)
          : null;

  /**
   * 这条会话来了一帧 —— **两级帧共有**的那一半。
   *
   * 协议 0.2.0 把同一段正文发两次:逐 token 的预览帧在前,块定稿之后才是那份带 seq
   * 的持久帧(见 `previewTail.ts`)。两级的分工只在「进不进转录的定稿部分」;下面这
   * 两件事对两级是同一件事,因此只写一遍:
   *
   *   - **计时吃这一帧**。首字什么时候到、工具在跑的那几段不算生成,都只有帧说得清;
   *     首字更是只有逐 token 那一路说得准 —— 块边界那一路量出来的是整块**写完**的
   *     时刻。
   *   - **撤掉助手占位**。判据是「助手真的开口了」,不是「又来帧了」:一轮的第一帧是
   *     daemon 把用户自己那句话回声回来,拿它撤占位等于对端还没说话就把三点熄了,而
   *     这一轮再没有别的东西能重新点亮它。
   *
   * 后者此前只接在持久那一路上,而助手开口的第一帧**几乎总是预览帧** —— 一段两千多
   * 字的思考,从第一个 token 到那一块定稿隔着十几秒。这十几秒里屏幕上是**两条**助手
   * 消息:上面那条正逐字长出思考,下面那条空占位转着三点、还挂着这一轮的耗时。用户
   * 看到的就是「一次回复分成了两个气泡,而上面那个好像还在写」。
   *
   * 转录本来就把两级喂进同一个投影器(`framesForProjection`),这里只是让判据接到
   * 同一份输入上,而不是各认各的一路。
   */
  const noteFrameArrived = (frame: SessionEventFrame) => {
    liveTurn.noteFrame((frame.event as { kind?: string } | undefined)?.kind);
    if (opensAssistantMessage(frame, TranscriptSessionId))
      turn.setPendingAssistant(false);
  };

  /**
   * 排着的那几条此刻已经进转录了。可能先于应答与队列快照到。
   *
   * 预览与持久两路都要认:agentred 的「取走了」**只走预览帧**(fanout 一律
   * Preview: true,持久那一份落成转录里的一行 user_message,不再是 steer_consumed)。
   */
  const noteDeliveredFrame = (f: { event?: unknown }) => {
    const kind = (f.event as { kind?: string } | undefined)?.kind;
    if (kind !== EventSteerConsumed) return;
    const ids = deliveredIds(consumedSteerRefs(f.event));
    messageQueue.update((s) => noteDelivered(s, ids));
  };

  const {
    client,
    relayState,
    relayTicket,
    relayTicketError,
    handshakeRejection,
    nextRetryAt,
    reconnect,
  } = useRelayChannel(relayTarget, {
    onEvent: (f, at) => {
      const kind = (f.event as { kind?: string } | undefined)?.kind;
      if (f.conversationId === sid) {
        const frame = toTranscriptFrame(f, at);
        // 经 appendFrames 而不是裸追加：这一趟的游标要与镜像末尾对齐（见下面 attach
        // 那一段），压回去之后补齐会把已经实时收到的那几帧再送一遍。
        setEvents((prev) => appendFrames(prev, [frame]));
        // 这一段正文定稿了：尾巴里攒着的预览此刻已经被它覆盖，留着就是渲染两遍。
        setPreviewTail((prev) => nextPreviewTail(prev, false));
        // 记账帧说出的模型比开轮时那条预览新（轮中自动换了模型）。
        const booked = f.event as { model?: string; subagent?: boolean };
        if (kind === EventUsageRecorded && !booked.subagent && booked.model)
          setLiveContext(
            (prev) =>
              prev && {
                ...prev,
                event: {
                  ...(prev.event as object),
                  model: booked.model,
                } as never,
              },
          );
        /*
            回声 = 一轮开起来了。`user_message` 是 daemon 在「开新一轮」事件流开头
            注入的发起方标记(R18),不是转录里随便一条用户消息。

            这一屏未必是发送方:同一个账号的两个窗口(或桌面与手机)都上过这条会话
            时,daemon 把这一轮的事件**扇给两边**,而「有一轮跑起来了」此前只有发送
            方自己知道 —— `turnActive` 转真的另外两条路都不成立:起始通知只在**自主
            续轮**时发(daemon 的 forwardAutonomousTurn),别人一次普通的 runtime.run
            什么都不发;attach 那一刻的清单快照说的是打开这一屏的那一瞬。于是旁观的
            那个窗口从按下发送到回复到齐全程一动不动,回复就那么突然冒出来。

            **只认实时帧**(ready 之后):补齐会把历史里的每一轮都回放一遍,拿回放去
            点亮等于刚打开一条闲置会话就闪一下 Running。ready 之前那一段自有归宿 ——
            attach 收尾处按清单快照 markTurnActive,它本来就排在补齐之后。

            不开表(`liveTurn.beginTurn`):这一轮的起点这一屏观察不到 —— 回放来的回声
            与实时的长得一样,而从半路起的表会给出一个偏小、却看着与真的一样的数
            (与「接进来时对端已经在跑」同一档,见 useLiveTurnTiming)。三点不依赖它。
          */
        // 只贴图的那条没有 user_message，由它的第一张图起头。带注记的例外：它写在一轮收尾
        // 时，不开启新的一轮。
        const opens = f.event as { startsMessage?: boolean; note?: string };
        const isUserMessage =
          kind === EventUserMessage ||
          (kind === EventImage && !!opens.startsMessage);
        if (isUserMessage && !opens.note && ready) {
          turn.markTurnActive(true);
          turn.setPendingAssistant(true);
        }
        noteFrameArrived(frame);
      }
      if (f.conversationId === sid) noteDeliveredFrame(f);
      // 审批/提问事件到达时刷新待决策:DecisionPanel 的数据源是 pendingWaiters,
      // 不是事件流 —— 不主动重拉,审批卡就永远不出现(fake runtime 阻塞在审批上,
      // run 不会结束,onRunResultDone 那一条刷新路径到不了;R10)。
      if (kind === "tool_permission_request" || kind === "ask_user_question") {
        decisions.requestWaitersRefresh();
      }
      if (
        kind === EventToolPermissionResolved ||
        kind === EventAskUserQuestionAnswered
      ) {
        const { requestId } = f.event as { requestId?: string };
        if (requestId) decisions.settleWaiter(requestId);
      }
    },
    /**
     * 预览帧：逐 token 呈现的那一路（协议 0.2.0）。
     *
     * 它不进 `events` —— 转录与游标的唯一来源是持久帧。它只进尾巴，随下一个持久帧
     * 一起消失。计时也吃它：首字到底什么时候到，只有逐 token 这一路说得清；块边界
     * 那一路量出来的「首字」是整块写完的时刻。轮末的权威数字仍由终态帧覆盖。
     */
    onPreviewEvent: (f, at) => {
      if (f.conversationId !== sid) return;
      noteDeliveredFrame(f);
      const frame = toTranscriptFrame(f, at);
      setPreviewTail((prev) => nextPreviewTail(prev, true, frame));
      const report = f.event as {
        kind?: string;
        model?: string;
        tokens?: number;
      };
      if (
        report?.kind === EventContextWindowUpdated &&
        (report.model || report.tokens)
      )
        setLiveContext(frame);
      noteFrameArrived(frame);
    },
    onRunResultDone: (frame) => {
      // 与 onEvent / onPreviewEvent 同一道闸：只认**这条会话**的终态。右栏是同实例
      // 换 props，旧会话迟到的通知照样会派到这里；不挡的话，它的 error / done 会被
      // 合成进新会话的转录（合成时用的正是当前的 sid），在 B 的对话里长出一张属于
      // A 的错误卡，或把 A 的 meta 盖到 B 头上。
      //
      // 只在通知**明说了别的会话**时挡：wire 上终态帧的 conversation_id 恒有值，
      // 而已知会话就是这一条 —— 空值只可能来自不完整的上游/测试替身，按原样收下
      // 而不是凭一个缺字段把它当成别人的。
      if (frame.conversationId && frame.conversationId !== sid) return;
      turnOver();
      // 同一份终态派生出的多帧带着**来源通知的 seq**（见 turnDone），所以整批一起
      // 交给 appendFrames：第一次见到这个 seq 时整批留下，重放时整批丢掉。合成帧
      // 自己带号，镜像与实时共用 appendFrames 这一道闸门与同一本 seq 账。
      setEvents((prev) => appendFrames(prev, turnDoneFrames(sid, frame)));
      setLiveContext(null);
      // 还排着的那几条由执行端接着送，或列进它的「未发送」；浏览器自己不开新的一轮，否则同一条
      // 会送两次。
      messageQueue.update((s) =>
        noteTurnEnded(frame.stopErrMsg ? noteInterrupted(s) : s),
      );
      decisions.requestWaitersRefresh();
      // 这一轮落定了 → 摘要重取 + 已读补记（见下面那只 effect 的说明）。
      //
      // 只认**实时**的那一遍（ready 之后）：补齐会把历史里的每一个终态帧都从这里
      // 回放一遍，跟着走就是打开一条 40 轮的对话时连发 40 次 POST，而那 40 轮
      // 用户一轮都没有「刚看着它跑完」。
      if (ready) setTurnEpoch((n) => n + 1);
    },
    onBackgroundWork: ({ conversationId, work }) => {
      if (conversationId !== sid) return;
      setSummary((s) => (s ? { ...s, backgroundWork: work } : s));
    },
    onMessageQueue: ({ conversationId, snapshot }) => {
      if (conversationId === sid) receiveQueueSnapshot(sid, snapshot);
    },
    onAutonomousTurnStarted: (frame) => {
      // 引擎为排队消息自开的一轮：它回答的那几条此刻进了转录，没有单独的 steer_consumed。
      const ids = deliveredIds(queuedTurnRefs(frame));
      messageQueue.update((s) => noteDelivered(s, ids));
      turn.markTurnActive(true);
      turn.setPendingAssistant(true);
      // 这一轮不是由 runtime.run 开起来的,起点就是此刻 —— 与自己发送开轮同一档。
      liveTurn.beginTurn(Date.now());
      decisions.requestWaitersRefresh();
    },
    onTurnStarted: () => {
      // 客户端要的那一轮开始了(wire 2026-09-02 新增)。此前这一路一个信号都没有:
      // **别的端**在这条会话上发消息时,这一屏只看得到轮次结束,整轮里头部都是
      // 灰的、「停止」也摆不出来。
      //
      // daemon 把它扇给这条会话的**全部**订阅者,发起方自己也在里面,而补齐还会
      // 把历史里的这一帧重放一遍。已经知道在跑就什么都不做:重开表会把自己发送
      // 那一刻起的计时抹掉(回声隔着一个往返才回来),重设占位则会在助手已经开口
      // 之后又点亮一次三点。
      if (turn.turnActiveRef.current) return;
      turn.markTurnActive(true);
      turn.setPendingAssistant(true);
      liveTurn.beginTurn(Date.now());
      decisions.requestWaitersRefresh();
    },
  });

  const updateCwd = useCallback(
    (cwd: string) =>
      setSummary((s) => (s && s.cwd !== cwd ? { ...s, cwd } : s)),
    [],
  );
  const { askSummary, refreshCwd, askOrigin } = useSummaryQuery({
    sid,
    client: relayState === "connected" ? client : null,
    epoch: turnEpoch,
    turnsStartedRef: turn.turnsStartedRef,
    cwd: summary?.cwd ?? "",
    onCwd: updateCwd,
  });

  // 断线原因探测排在中继之后：它看的正是中继吐出来的 relayState。
  useReconnectProbe(target.probe, deviceId, relayState, relayTarget !== null);

  // 清单的答复属于**那一条**连接：断了就作废，重连回来装载那一遍从清单起整趟重走
  // （与从前清单、attach、补齐写在同一趟里时一样）。渲染期重置，理由同上面换目标
  // 那一段：effect 里禁 setState。
  if (listed !== null && relayState !== "connected") setListed(null);

  // 流式尾巴也只属于那一条连接：断线时没定稿的那半截不留着——重连后新增量接在它后面，
  // 中间缺的那一段永远补不上（W28）。定稿的转录由补齐照常接回。
  if (previewTail.length > 0 && relayState !== "connected") setPreviewTail([]);

  /*
    读不到清单（session.list 超时 / 报错）之后的退避重问（W16）。此前失败的那一格会一直
    挂到 socket 下一次断开，而连接本身好好的——页面于是永远停在「读不到这条对话」。
    2s 起、翻倍、30s 封顶；成功后计数归零。timer 回调里才写 state，effect 体内不写。
  */
  const listFailuresRef = useRef(0);
  useEffect(() => {
    if (listed?.ok !== false) return;
    const delay = Math.min(2_000 * 2 ** (listFailuresRef.current - 1), 30_000);
    const id = setTimeout(() => setListed(null), delay);
    return () => clearTimeout(id);
  }, [listed]);

  useEffect(() => {
    clientRef.current = client;
  }, [client]);

  useEffect(() => {
    eventsRef.current = events;
  }, [events]);

  // Agent 清单（头部要「是哪个 Agent 在跑」）。锦上添花：取不到就退回状态文字，
  // 不阻塞详情渲染，也不伪造名字。与对话页同一屏，走共享名单（`@/lib/rosterFetch`），
  // 项目树同理。
  useAliveEffect(
    (alive) => {
      agentRoster
        .get<WorkspaceAgent>()
        .then((got) => {
          if (!alive()) return;
          setAgents(got);
          setAgentsError(null);
        })
        .catch((e: unknown) => {
          if (alive()) setAgentsError(e);
        })
        // 取不到也算问过：转录抬头不能为了一次失败永远吊着不写名字。
        .finally(() => alive() && setAgentsSettled(true));
    },
    [rosterRound.agents],
  );

  // 项目树（头部要「这条对话在动哪个项目」）。同样是锦上添花：取不到就少一维，
  // 不阻塞详情渲染。这里不设 settled 那一格 —— 项目名解不开时整段不摆，没有
  // 「先摆个中性的、等一下换掉」这种中间态要区分。
  useAliveEffect(
    (alive) => {
      projectRoster
        .get()
        .then((got) => {
          if (!alive()) return;
          setProjects(got);
          setProjectsError(null);
        })
        .catch((e: unknown) => {
          if (alive()) setProjectsError(e);
        });
    },
    [rosterRound.projects],
  );
  // 失败不进共享名单的缓存（`@/lib/rosterFetch`），重跑一遍 get 就是一次新请求。
  useRetryOnRecovery(agentsError, () =>
    setRosterRound((r) => ({ ...r, agents: r.agents + 1 })),
  );
  useRetryOnRecovery(projectsError, () =>
    setRosterRound((r) => ({ ...r, projects: r.projects + 1 })),
  );

  /**
   * 问执行端「这个后端支持哪几档权限模式」。
   *
   * 不按 backendType 在这一侧猜：runtime 自己报的才是实话，加新后端时这里一行都
   * 不用改。问不到时落到 null 而不是空清单——空清单在契约里是「这个后端没有权限
   * 门」这句肯定的话，两者在界面上是两句不同的措辞。
   *
   * 只在连上之后问一次（按会话与后端类型），断线重连时会随 client 变化重来。
   */
  useAliveEffect(
    (alive) => {
      const backendType = summary?.backendType;
      if (!client || relayState !== "connected" || !backendType) return;
      void client
        .request(rpcMethods.runtimeCapabilities, { backendType })
        .then((raw) => {
          if (!alive()) return;
          setPermissionModeMeta(decodePermissionModeMeta(raw));
          // 力度那一格在同一份应答的 capabilities 上（见 reasoningEffortSupport）。
          setSupportsReasoningEffort(decodeReasoningEffortSupport(raw));
          setAbortSupport(decodeAbortSupport(raw));
        })
        .catch(() => {
          // 报错与解不动是同一件事：这台机器此刻答不出档位。
          if (!alive()) return;
          setPermissionModeMeta(null);
          setSupportsReasoningEffort(false);
          // 问不到不等于停不了：停止键照旧摆着。
          setAbortSupport(null);
        });
    },
    [client, relayState, summary?.backendType],
  );

  /**
   * 历史从 server 镜像取 —— 机器在不在线都跑，这正是本轮的目的（规格「机器离线时
   * 只读」）。
   *
   * 从前这里还要**认发起端**：镜像的身份键是 (发起端指纹, 那一端的会话号)，而 URL
   * 上只有会话号，于是要逐级退让地猜。`conversation_id` 全局唯一之后这一整段没有
   * 了——URL、索引行与镜像三处是同一个值，转录按它直取。
   */
  useAliveEffect(
    (alive) => {
      if (history.settled) return;
      mirrorSeqRef.current = 0;
      localFramesRef.current = new WeakSet();
      mirrorRowRef.current = undefined;
      /*
        本机那一页与镜像**并行**去读（A1）：本机的几毫秒就到，先画；镜像那一页到了
        以它为准。镜像先到（或已经到了）就不再画本机那一页 —— 拿旧的盖新的。
      */
      let fresh = false;
      let restored: CachedTranscript | undefined;
      const restore = (entry: CachedTranscript) => {
        restored = entry;
        localFramesRef.current = new WeakSet(entry.events);
        // 已经进来的实时帧（池子里的客户端还在消费这条会话）接在后面，同号的让位。
        setEvents((prev) => [
          ...entry.events,
          ...prev.filter((f) => f.seq === undefined || f.seq > entry.lastSeq),
        ]);
        if (entry.row) {
          const row = entry.row;
          setMirrorSummary((s) => s ?? mirrorRowToSummary(row));
        }
        // 有内容可画了；「问过了」仍等镜像（attach 与补齐守着 settled）。
        setHistory((h) => ({ ...h, loaded: true }));
        setLocalPage({
          sid,
          fresh: false,
          agent: entry.agent,
          permissionIds: permissionRequestIds(entry.events),
        });
        scrollback.noteMirrorHistory(entry.oldestSeq, entry.hasBefore);
      };
      const local = transcriptCache.get(sid).then((entry) => {
        if (entry && alive() && !fresh) restore(entry);
        return entry;
      });
      void (async () => {
        try {
          // 那一行要整个拿到手（不只是指纹）：标题与 Agent 身份在它上面，机器离线时
          // 中继给不出摘要，头部只认得动这一行。
          //
          // 宿主给得出就不再去问：左栏点一行进右栏时，这一行**就是**索引取回来的那
          // 一行，回头再向服务端要一遍是一条纯重复的请求，而且头部要等它往返回来才
          // 认得出这是哪条对话。从 URL 直接进来（移动端下钻、分享链接）没有这一行，
          // 那时照旧自己认。
          const row = initialRow ?? (await fetchMirrorRow(sid));
          if (!alive()) return;
          // 认领落空（端点抖动 / 账号里还没有这一行）不挡住读转录：那两件事现在
          // 各走各的，头部只是少一份替补摘要。
          if (row) {
            mirrorRowRef.current = row;
            setMirrorSummary(mirrorRowToSummary(row));
          }
          const tail = await loadMirrorTail(sid, 0);
          if (!alive()) return;
          fresh = true;
          mirrorSeqRef.current = tail.lastSeq;
          /*
            账号里已经没有这一份了（别处删掉）：本机那一页撤掉、缓存丢掉，之后与从没
            存过一样。镜像如实回 0 帧时不分「删掉了」与「从没保存」，两者本来都不该
            留着一页旧内容。
          */
          const gone = tail.frameCount === 0;
          if (gone) {
            void transcriptCache.forget(sid);
            if (restored) {
              setLocalPage(null);
              if (!row) setMirrorSummary(null);
              scrollback.reset();
            }
          } else if (restored) {
            setLocalPage((p) =>
              p && p.sid === sid ? { ...p, fresh: true } : p,
            );
          }
          const localFrames = localFramesRef.current;
          // 历史落在最前面：这一段还没有经过中继客户端的游标去重，实时那一段由预置
          // 游标接在它后面（见下面的 attach effect）。
          //
          // 但「后面」不能靠假设——手上已经有的帧要按 seq **就地让位**给这一段：
          // 桌面右栏切走再切回是同实例换 props，渲染期重置把 events 清空、
          // history.settled 打回 false，可**中继客户端没换也没 detach**（同一台机器
          // 就是同一个 client，这条会话仍在它的关注名单上）。于是一条正在输出的对话，
          // 实时帧会在这一趟 HTTP 还没回来时就落进刚清空的列表里，而镜像这一段覆盖的
          // 正是同一截 seq——原样前插就是同一句话说两遍。预置游标只管得住往后的帧，
          // 管不住已经进来的。
          //
          // 判据用 lastSeq（这一页最新那条**原始行**的 seq，与预置给中继的游标同一个
          // 数）而不是逐帧比对：服务端会把连续的 delta 合成一条，合出来那条的 seq 是
          // 该段最后一帧的，逐帧比对会漏掉被合掉的那些。没有 seq 的帧（轮次结束标记）
          // 留着——它不占游标，也无从判断归属哪一段。
          //
          // 本机那一页同理按 seq 让位，只是没号的也撤掉（本机那份无从判断是不是同一条）；
          // 比镜像新的那几帧（看着它时实时到的、镜像落库慢一拍）留着 —— 补齐从镜像末尾
          // 接，它们会被再送一遍，由 appendFrames 按 seq 挡掉。
          setEvents((prev) => [
            ...tail.events,
            ...prev.filter((f) =>
              localFrames.has(f)
                ? !gone && f.seq !== undefined && f.seq > tail.lastSeq
                : f.seq === undefined || f.seq > tail.lastSeq,
            ),
          ]);
          // loaded 说的是「账号里**有**这一份」，不是「问过了」。镜像如实回 0 帧时
          // （未保存的对话，机器轴上的大多数）它必须是假：当成读到了，页面就会摆一条
          // 空转录说「还没有消息」——那是在说这条对话是空的，而事实是还没读到。
          setHistory({ settled: true, loaded: tail.frameCount > 0 });
          if (tail.frameCount > 0) {
            scrollback.noteMirrorHistory(tail.oldestSeq, tail.hasBefore);
            setSavePage({
              sid,
              oldestSeq: tail.oldestSeq,
              hasBefore: tail.hasBefore,
              lastSeq: tail.lastSeq,
              pageSize: tail.events.length,
            });
          }
        } catch {
          // 账号里读不到这条对话的历史（端点失败 / 没有这一行）：如实收场，机器在线
          // 时中继照样能把转录补齐，离线时界面会说读不到，而不是假装是空对话。
          if (!alive()) return;
          // 本机那一页可能比这次失败晚到（离线时请求当场就败）：等它答完再收场。
          await local;
          if (!alive()) return;
          // 画着本机那一页时，补齐从它的末尾接上：起点 0 会退回「只补最后 400 帧」，
          // 在本机那一页与那一段之间留一个洞。
          if (restored) mirrorSeqRef.current = restored.lastSeq;
          setHistory({ settled: true, loaded: restored !== undefined });
        }
      })();
    },
    [history.settled, initialRow, sid],
  );

  /**
   * 装载那一遍只用得上 `markTurnActive`，而它是 `useCallback([])` 出来的定值。
   *
   * 取这一只、而不是整只 `turn`，与下面 `refreshWaiters` 同一个理由，只是代价更大：
   * `useTurnActivity()` 每次渲染都返回**新对象**，把它列进依赖，装载 effect 就每渲染
   * 重挂一次。而这只 effect 自己会 `setSummary` —— 真实的 session.list 每次都解出新
   * 摘要对象（`sessionListFromProtobuf` 按调用生成），于是必然重渲染、必然重挂，
   * 上一轮的 `alive()` 随之为假，末尾的 `setReady(true)` 一次都执行不到：attach 与
   * 补齐在中继上无限重跑，转录永远停在「正在从这台机器读取这条对话…」。
   */
  const { markTurnActive, turnActiveRef, turnsStartedRef, ownRunPending } =
    turn;
  // 同上：装载那一遍只用得上这一只，它同样是稳定的。
  const { noteAttachedTurn } = liveTurn;

  /**
   * 把「这个账号读到这条对话为止」记到服务端，并把服务端盖回来的时刻交给宿主
   * （索引那一行的未读徽标在它手上）。
   *
   * 身份就是 conversation_id 一个值（决策 1）——从前这里要按「索引行给的 → 机器
   * 报的 → 镜像认出来的 → 这台机器」四格去凑发起端指纹，凑错就把已读记在一条账号
   * 里不存在的对话上。时刻由服务端就地取，客户端的钟不可信。
   *
   * 记不上不影响读这条对话：它只让「未读」那一档多留一条，比拿一次失败去打断阅读
   * 要好。所以这里既不重试也不报错面。
   *
   * 两个调用方（装载那一遍、每一轮落定）都在这里过一趟，而不是各写一遍 POST：
   * 「已读记在哪个身份上、失败怎么办」只有这一处说法。
   */
  const markRead = useCallback(
    (conversationId: string) => {
      void api<{ last_read_at: number }>("/v1/agent-sessions/read", {
        method: "POST",
        body: JSON.stringify({ conversation_id: conversationId }),
      })
        .then((res) => onMarkedRead?.(conversationId, res.last_read_at))
        .catch(() => {});
    },
    [onMarkedRead],
  );

  /**
   * 打开即已读，**与中继无关**。
   *
   * 这一发从前埋在下面那只 attach effect 里：门是 `relayState === "connected"`，而且
   * 还排在一次 `session.list` 往返**后面**。两道门都是那台机器的事，而已读只是 server
   * 上的一次写（身份是 conversation_id，时刻由服务端就地取）——机器离线时转录照样从
   * 账号镜像读得到，已读却记不上：那条对话读完了仍一直亮着未读，刷新还在，侧栏那颗
   * 角标里也一直垫着它。机器在线但这一次 `session.list` 失败（超时、会话已不在它那儿）
   * 时同样漏记。
   *
   * 所以只跟着 `sid` 走：这一屏认得出是哪条对话，就够记这一笔了。同一条只记第一次
   * （`markedReadRef`），此后每一轮落定时再补一次，见下面那只轮次边界的 effect。
   */
  useEffect(() => {
    if (!sid || markedReadRef.current === sid) return;
    markedReadRef.current = sid;
    markRead(sid);
  }, [sid, markRead]);

  /**
   * ready 之后通道换了客户端（典型是草稿交接：机器寻址 → 账号那一行落地后按对话寻址）：
   * 在新客户端上把这条会话再接一次，并把换道那段空窗里的帧补回来。
   *
   * 只做「接上 + 补洞」两件事，不碰 ready 与装载那一遍定下的东西：转录不清、骨架不闪，
   * 清单快照、`markTurnActive`、计时都不重来 —— 那些此后由实时帧维护，而空窗里漏掉的
   * 帧经补齐回放时 ready 已经为真，正好按实时帧处理（轮次边界、审批卡的待决刷新）。
   *
   * 游标对齐到**这一屏已经画到的 seq**，而不是旧客户端的游标：旧客户端还回池子之后
   * 在空闲宽限里照样消费这条会话的帧、游标照样往前走，可那几帧这一屏一条都没收到。
   * 新客户端若是池子里现成的那一个，它的游标同样可能跑在前面。所以起点只认屏幕上的
   * 事实：低了只是重复（`appendFrames` 按 seq 挡掉），高了就是洞。
   */
  const reattachOnNewClient = useCallback(
    async (
      c: import("@/lib/relayClient").RelayClient,
      alive: () => boolean,
    ) => {
      const origin = originRef.current;
      let shown = 0;
      for (const f of eventsRef.current) {
        if (f.seq !== undefined && f.seq > shown) shown = f.seq;
      }
      if (c.getCursor(sid, origin) !== shown) c.setCursor(sid, shown, origin);
      try {
        let latestSeq = 0;
        try {
          latestSeq = (await c.attach(sid, origin)).latestSeq;
        } catch {
          // 与装载那一遍同一条纪律：接不回不等于读不到，补齐照走。
        }
        // 高水位复位，规则同装载那一遍（会话被删掉重排之后高水位比游标低）。
        if (latestSeq > 0 && latestSeq < c.getCursor(sid, origin)) {
          c.setCursor(sid, latestSeq, origin);
        }
        await c.catchUp(sid, origin);
        if (alive()) attachedClientRef.current = c;
      } catch {
        // 新通道上补不齐：实时帧接不回来了，要出声。没记成已接，下一次连接状态变化
        // 时 effect 会再试一遍。
        if (alive()) setCatchUpFailed(true);
      }
    },
    [sid],
  );

  /**
   * 已连接 → 取会话摘要（装载那一遍的第一步）。
   *
   * 与镜像转录**并行**（弱网决策 10）：两者没有数据依赖，从前排在 `history.settled`
   * 之后只是写成了先后，弱网下就是白等一整趟 HTTP 才开始问机器。镜像那边只决定补齐
   * 从哪儿接，这一份先回来就先存着（`listed`），attach effect 等两边都答过再走。
   *
   * 摘要先落地还有一层用处：输入框在握手完成时就能用，清单没回来之前的那一次发送排
   * 着队（决策 11），等的就是这里的 `setSummary`。
   */
  useAliveEffect(
    (alive) => {
      // 不再挡 `ready`：重连之后清单的答复已作废（上面渲染期那一行），摘要要重问一次，
      // 否则头部与在跑与否停在断线前那一刻（规格 E4「重连后重问清单」）。
      if (!client || relayState !== "connected") return;
      if (listed?.client === client) return;
      const turnsStarted = ready ? turnsStartedRef.current : undefined;
      void (async () => {
        try {
          const s = await askSummary();
          if (!alive()) return;
          setSummary(s);
          // 上一次问失败而挂着的提示，这一次答上来就收起。
          if (listFailuresRef.current > 0) setCatchUpFailed(false);
          listFailuresRef.current = 0;
          setListed({ client, ok: true, summary: s, turnsStarted });
        } catch {
          // 清单都问不到：读不到这台机器上的这一条，与补齐失败同一种呈现（要出声）。
          // 退避重问（见上），重连之后 `listed` 作废，整趟重走。已经装载完（ready）的
          // 页面只是刷新摘要失败，转录好好的，不为它出声。
          if (!alive()) return;
          listFailuresRef.current += 1;
          setListed({ client, ok: false });
          if (!ready) setCatchUpFailed(true);
        }
      })();
    },
    [client, relayState, ready, listed, sid, turnsStartedRef, askSummary],
  );

  /*
    同一个客户端上重连：补齐由 RelayClient.reconnect 对 watched 会话做，它失败了只是
    吞掉（relayClient 的 catch），页面于是不知道——断线期间漏掉的终止帧补不回来，
    「在跑」与三个点就永远挂着（W18）。这里在每次「重新连上」时自己再问一遍：正在飞的
    那一串会被复用，失败则出声，成功则收起上次的失败提示。换了客户端的那条路
    （reattachOnNewClient）自己已经会出声。
  */
  const wasConnectedRef = useRef(false);
  const turnOverRef = useRef<() => void>(() => {});
  useAliveEffect(
    (alive) => {
      const was = wasConnectedRef.current;
      wasConnectedRef.current = relayState === "connected";
      if (was || relayState !== "connected" || !ready || !client) return;
      if (attachedClientRef.current !== client) return;
      client
        .catchUp(sid, originRef.current)
        .then(() => {
          if (alive()) setCatchUpFailed(false);
        })
        .catch(() => {
          if (alive()) setCatchUpFailed(true);
        });
    },
    [relayState, ready, client, sid],
  );

  /*
    断线期间那一轮没了、又没有终态帧可补：执行端重启时它的子进程随进程一起没了，对端不会替它补一帧。
    只有重连后重问的清单说得出「没在跑」。补齐先走完——正常跑完的那一轮由它自己的终态帧收尾；发问之后
    又看到开了一轮的，这份答案不算数，再问一次。
  */
  useAliveEffect(
    (alive) => {
      if (!client || listed?.client !== client || !listed.ok) return;
      const { summary: answer, turnsStarted } = listed;
      if (
        turnsStarted === undefined ||
        ownRunPending ||
        answer?.lifecycleState === SessionLifecycleRunning ||
        attachedClientRef.current !== client ||
        !turnActiveRef.current
      )
        return;
      client
        .catchUp(sid, originRef.current)
        .then(() => {
          if (!alive()) return;
          if (turnsStartedRef.current !== turnsStarted) setListed(null);
          else turnOverRef.current();
        })
        .catch(() => {
          // 没补齐：上面那一只已经出声，下一次重连再问。
        });
    },
    [client, listed, sid, turnActiveRef, turnsStartedRef, ownRunPending],
  );

  // 清单 + 镜像都答过 → attach（显式接管）→ 按 seq 游标补齐转录（R6）。
  useAliveEffect(
    (alive) => {
      // 镜像历史先落地：它不走客户端的游标去重，补齐若抢在前面，同一段转录会被两条
      // 路各交付一遍。
      if (!client || relayState !== "connected" || !history.settled) {
        return;
      }
      if (ready) {
        // 已经在这个客户端上接过了：重连时的补齐由 RelayClient.reconnect 对 watched
        // 会话负责（同一个客户端对象），这里不再重复跑。
        if (attachedClientRef.current === client) return;
        void reattachOnNewClient(client, alive);
        return;
      }
      // 清单还没在这个客户端上答过（或答的是失败，那一头已经出过声）：origin 与
      // 高水位都还不知道，等它。
      if (listed?.client !== client || !listed.ok) return;
      const s = listed.summary;
      (async () => {
        try {
          // origin 在 attach 之前就得学到（下一行就要用它）。
          const origin = s?.peerFingerprint?.trim() || undefined;
          originRef.current = origin;
          // 补齐从镜像那一段的末尾接上：server 已经交出来的不再向执行端要一遍，而真
          // 跳了号的那一段仍由客户端回执行端补洞（applyDedup）。
          //
          // 三处游标调用都要带上 origin：中继客户端按 (发起端指纹, 会话 id) 记游标
          // （会话标识各端本地自增，一台机器上同号的两条对话是常态）。少带一半就是
          // 往「调用方自己的对端」那一格里预置，而 attach / catchUp 读的是这条对话
          // 自己那一格——等于没预置，server 已经有的那一段会再从执行端拉一遍。
          //
          // 对齐而不是抬高。游标是**客户端**的账，而客户端是池子里共用的那一个
          // （空闲宽限 30s，切走再切回借到的正是它）：离开期间没有任何监听者，它
          // 照样在消费这条会话的帧、游标一路往前走。切回来时右栏那次重置只清得掉
          // `events`，历史从镜像重读，而镜像落库慢一拍——游标于是停在镜像末尾**前面**
          // 的位置，「镜像末尾 → 游标」那一段谁都不再交付：补齐只拉游标之后的。
          // 屏幕上就是几条消息凭空少了，只有刷新页面（新客户端游标从 0 起）才回来。
          //
          // 所以这一趟画的转录起点是哪儿，游标就该在哪儿：高了是洞，低了是重复，
          // 而重复由 `appendFrames` 按 seq 挡掉，洞没有任何东西补得上。
          //
          // 起点 0 与「游标未知」是两回事，不能拿真值把它跳过：镜像 0 帧（刚新建、
          // 落库慢一拍，草稿页那 0.6 秒就是这一档）而共享客户端早已把 seq 1..4 消费完
          // 时，游标停在 4、屏幕上一条都没有 —— 补齐只拉游标之后，首屏缺回复，刷新
          // （新客户端游标从 0 起）才回来。0 是个合法的起点，对齐照做。
          if (client.getCursor(sid, origin) !== mirrorSeqRef.current) {
            client.setCursor(sid, mirrorSeqRef.current, origin);
          }
          // attach（接回实时流）与补齐（读历史）是两件事，**接不回不等于读不到**。
          //
          // daemon 对 interrupted 的会话一律回 ErrNoActiveTurn（那一轮的子进程随上一个
          // daemon 进程消亡了），而它同一处也写明「历史仍可 Pull」。agentred 每次重启
          // 都会把非终态会话标成 interrupted，存量因此会整批沉淀到这一档——把 attach 的
          // 失败当成整条读不到，这些对话就再也打不开，而机器在线、历史也确实在那里。
          //
          // 形状照搬同仓库的 mirror_svc.catchUp：interrupted 不去问，问了失败也只是
          // 少一次实时接管，高水位退回清单快照那一份，补齐照走。
          let latestSeq = s?.latestSeq ?? 0;
          if (s?.lifecycleState !== SessionLifecycleInterrupted) {
            try {
              latestSeq = (await client.attach(sid, origin)).latestSeq;
            } catch {
              // 清单与接入之间它刚被中断，或这条会话已经不在这台机器上。真正断掉的
              // 连接会让紧接着的 catchUp 一并失败，那时才是「读不到」。
            }
          }
          // 会话标识是各端本地自增、会被复用的：那条会话在执行端被删掉重排之后，它的
          // 帧高水位比镜像里这一段低。游标停在高水位上面的话，此后每一条实时帧都
          // 「不大于游标」被当成重复丢光——会话没有报错、也没有跳号地冻住。attach 交回
          // 来的 latestSeq 就是执行端此刻的高水位，据它复位（桌面端 reconnect.go 的
          // dropCursorAboveHighWater 同一条规则）。
          if (latestSeq > 0 && latestSeq < client.getCursor(sid, origin)) {
            client.setCursor(sid, latestSeq, origin);
          }
          // 账号里没有这一份（未保存的对话，机器轴上的大多数）：内容只有中继给得出，
          // 而从游标 0 补齐就是把整份转录拉回来。按对端交回的高水位反推起点，
          // 只补最后那一段；更早的等用户往上滚时再要（pullBefore）。
          //
          // 这里只能用**帧数**当刻度：对端的 pull 只有 cursor + limit，没有服务端那套
          // 预算（轮次 / 字节）。所以「够不够一屏」全靠下面那条顶补兜着。
          const relayTail =
            mirrorSeqRef.current === 0 &&
            latestSeq > RELAY_TAIL_FRAMES &&
            client.getCursor(sid, origin) === 0;
          if (relayTail) {
            client.setCursor(sid, latestSeq - RELAY_TAIL_FRAMES, origin);
          }
          await client.catchUp(sid, origin);
          if (alive() && mirrorSeqRef.current === 0) {
            // 这一段的最老一条就是游标的下一格；更早的还在对端那里。
            const from = relayTail ? latestSeq - RELAY_TAIL_FRAMES : 0;
            scrollback.noteRelayHistory(from + 1, from > 0);
          }
          if (alive()) {
            // 选路标志的起点是清单快照，但必须落在**补齐之后**：补齐会把历史里的
            // runResultDone 也经 onRunResultDone 回放一遍，落在前面会被上一轮的终态
            // 清成 false。（镜像那一段不参与这件事：回放教不了「此刻在不在跑」，
            // 它只往转录里补一条轮次结束的标记。）
            const running = s?.lifecycleState === SessionLifecycleRunning;
            // 清单快照那一档：说得出「此刻在不在跑」，说不出「刚有动静」——
            // 左栏因此只点亮、不改这一行的时间与位置（见 seedLiveTurn）。
            markTurnActive(running, true);
            // 计时同理排在补齐之后:草稿页刚派发过来的那一条要在这里开表,落在前面
            // 会被回放的终态帧收掉。
            noteAttachedTurn(running);
            attachedClientRef.current = client;
            setReady(true);
            // 待决策刷新交给下面的「connected && ready」effect，避免重复拉取。
          }
        } catch {
          // 补齐失败不打断重连（重连后会自动再走一遍 attach + catchUp），但**要出声**：
          // 此前这里是空的 catch，页面就停在一条空转录上，用户读到的是「这条对话没说过
          // 话」，而事实是没读到。
          if (alive()) setCatchUpFailed(true);
        }
      })();
      // ready 之后同一个客户端上不再重复跑，换了客户端才重接（见上面那一支）；
      // ready / did / sid 也必须是依赖：切换会话时上面的渲染期重置把 ready 置 false，
      // 这里要重新 attach 到新会话；只按 [client, relayState] 的话重置后不会重跑。
      // device?.fingerprint 是「打开即已读」在认不出发起端时的兜底身份。
    },
    [
      client,
      relayState,
      ready,
      history.settled,
      listed,
      did,
      sid,
      device?.fingerprint,
      originProp,
      initialRow,
      markTurnActive,
      noteAttachedTurn,
      reattachOnNewClient,
    ],
  );

  /**
   * 一轮落定之后：把摘要重取一遍，并把已读推到这一轮之后。
   *
   * **摘要**从前只在 attach 那一刻取一次、此后永不刷新，头部于是只有「在不在跑」
   * 这一维是活的，其余各维停在打开那一瞬。而 agentred 每次重启都会把非终态会话整批
   * 标成 interrupted，于是一条打开时是中断态的对话，你在它上面跑完一轮之后头部又退
   * 回红点的「已中断」，而账号镜像那一行早就是 idle 了 —— 同一条对话在左栏与头部同
   * 时摆出两种颜色，而两边说的都是自己那份事实。
   *
   * **已读**同理只在装载那一遍记过一次，而「未读」的判据是
   * `last_message_at > last_read_at`：你正盯着它跑完的这一轮把活动时刻推到了那次已读
   * 之后，左栏那一行于是当着你的面重新亮起「未读」。桌面端同一处的做法是 lastMessageAt
   * 每推进一次就补记一次（`chat-panel` 的 mark-read effect），这一端缺的就是这一档。
   *
   * 跟着轮次边界走而不是开一条定时轮询：这几维真变的时刻就是它 —— 生命周期落定、
   * 待决清单结算、标题在首轮之后才有。
   *
   * 重取不到就留着上一份：一次失败的往返不该把头部打回「还不知道这是哪条对话」。
   */
  useAliveEffect(
    (alive) => {
      if (turnEpoch === 0 || !client || relayState !== "connected") return;
      markRead(sid);
      void (async () => {
        try {
          const fresh = await askSummary();
          if (!fresh || !alive()) return;
          setSummary(fresh);
        } catch {
          // 见上：留着上一份。
        }
      })();
    },
    [turnEpoch, client, relayState, sid, markRead, askSummary],
  );

  // 断线重连后刷新待决策：补齐只负责转录事件，pendingWaiters 需要重新拉一次（R10）。
  // 取的是这一只函数而不是整只 decisions：后者每次渲染都是新对象，列进依赖会让这个
  // effect 每渲染跑一遍，待决清单被反复重拉。
  const { refreshWaiters } = decisions;
  useEffect(() => {
    if (relayState === "connected" && ready) void refreshWaiters();
  }, [relayState, ready, refreshWaiters]);

  /**
   * 有待决的审批 / 提问挡在那里 —— 头部状态那一维的**实时**来路。
   *
   * 与摘要上那面 `waitingForInput` 旗是**同一个**事实，不是另一份判定：daemon 的
   * `waitingForInput` 就写作 `len(pendingWaiters) > 0`（`session_catchup.go`，而且
   * 明说了它永不落库、每次现算）。差别只在新鲜度 —— 这一份跟着待决清单走，事件一到
   * 就重拉，而摘要那一份是上一次往返时的答案。
   */
  const decisionPending = decisions.waiters.length > 0;

  const status = deriveSessionViewStatus({
    relayState,
    meValid:
      meValid &&
      !(
        relayTicketError instanceof ApiError && relayTicketError.status === 401
      ),
    machineOnline,
    targetKind: device?.kind,
    // 认领落定之前 relayTarget 是 null，中继手上没有目标、状态停在「没连」。换对话
    // 时这一段会重来一遍，而 machineOnline 属于设备轴不跟着重置（切的是同一台机器
    // 上的另一条对话时它一直是 true）—— 不把这件事说出来，那一帧就会被读成
    // 「连过又放弃了」，每切一次对话都先闪一条红色的「已经不再自动重试」。
    relayTargetResolved: relayTarget !== null,
    // 对端按协议版本拒了握手：中继那一侧已经不再重试，所以这一屏不能再按 relayState
    // 说话——否则就是拿「连接断了 + 重新连接」去讲一件重拨一万次也不会变的事。
    protocolMismatch: handshakeRejection !== null,
    pinnedAgentredUnavailable,
    // 设备已从账号移除：与「机器离线」是两回事。离线是等它回来；移除之后历史仍读，
    // 上下文留在那台设备上，重新配对后还能继续。分类在 deriveSessionViewStatus 里，
    // 这里只把事实喂进去。
    deviceRevoked: removed !== null,
  });

  /*
    换连接（规格 E3「换连接取票期间状态即为「连接中」，此时发送走排队」）：这条对话连上
    过之后又落回「连接中」——池子判死连接换 socket、页面「立即重试」——取票这一段里
    输入框照常可用、发送走与重连同一条排队路，连上只发一次。从没连上过的首拨不算：
    那时排进去的是一个不知道会不会到的承诺（决策 6 只对重连排队）。
    「连上过」按 (did, sid) 记，换对话从头算（渲染期调整，不在 effect 里 setState）。
  */
  const [connectedOnce, setConnectedOnce] = useState({
    did,
    sid,
    connected: status === "connected",
  });
  if (connectedOnce.did !== did || connectedOnce.sid !== sid) {
    setConnectedOnce({ did, sid, connected: status === "connected" });
  } else if (status === "connected" && !connectedOnce.connected) {
    setConnectedOnce({ did, sid, connected: true });
  }
  const replacingConnection =
    status === "connecting" &&
    connectedOnce.did === did &&
    connectedOnce.sid === sid &&
    connectedOnce.connected;
  /** 发送这一侧读的档位：换连接期间按重连处理（排队）。 */
  const sendStatus: SessionViewStatus = replacingConnection
    ? "reconnecting"
    : status;

  /*
    「正在连接 / 重连」满约 20 秒仍没连上：页头改口「连不上 · 立即重试」，页头下写
    「下次自动重试 N 秒后」（E1）。只在这两档里成立——机器离线、401、版本不符各有各的
    话；连上或换了档立刻撤掉，下一段重新计时。
  */
  const unreachable = useDelayedFlag(
    status === "connecting" || status === "reconnecting",
    UNREACHABLE_AFTER_MS,
  );
  const { status: identityStatus } = useMe();

  // 增量投影:只归约新到的那几帧,并且只给被改到的那条消息换新身份。
  //
  // 整段重算会让每个 token 都换掉**全部**消息对象,而共享包的行缓存正是以
  // TranscriptMessage 为键的 WeakMap——那等于每帧全表 miss,整段行组件跟着重渲染。
  // projector 按会话建一次;换会话时 sid 变,自然换一个新的。
  const projector = useMemo(
    () => createTranscriptProjector(TranscriptSessionId),
    // 换对话时重新建一个：投影器是增量累积的，接着上一条的状态往下投就是两条对话
    // 的转录拼在一起。身份那一格恒为常量（见 transcriptFrame），因此这条依赖对
    // 工厂本身是多余的——留着它才是这个 memo 的意义。
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [sid],
  );
  /**
   * 喂给投影器的帧序列：定稿的转录 + 还没定稿的预览尾巴。
   *
   * 尾巴清空时数组会**变短**，投影器据此退回整段重算（见共享包 project 的 extended
   * 判据）—— 正是要的：那一批预览帧不该留在增量状态里。逐 token 期间数组只增长，
   * 仍走增量，所以每个 token 不会引发全表重算。
   */
  const framesForProjection = useMemo(
    () => (previewTail.length === 0 ? events : [...events, ...previewTail]),
    [events, previewTail],
  );
  const projected = useMemo(
    () => projector.project(framesForProjection),
    [projector, framesForProjection],
  );
  /**
   * 屏幕上那一份转录：一帧都还没有、而宿主交了草稿页刚发出去的那句话时，先摆它。
   *
   * 让位的判据是「投影出来的转录有内容了」而不是「哪条来路落地了」：镜像与中继
   * 各有各的往返，谁先到都算，而这一句本来就在两者之中 —— 再摆一次就是同一句话
   * 说两遍。
   */
  const messages = useMemo(
    () =>
      projected.length === 0 && initialUserText
        ? [pendingUserMessage(initialUserText, TranscriptSessionId)]
        : projected,
    [projected, initialUserText],
  );
  /**
   * attach 把这条会话的实况接回来了 —— 交接那一段到此为止。
   *
   * 「实况」不等于「读到了内容」：清单快照、补齐、以及据此定下的 `turnActive` 全在
   * 那条 effect 的末尾一起落地（见上面 markTurnActive 那处）。在它之前，这一屏关于
   * 这条会话唯一确定的事就是宿主刚交接过来的那两样。
   *
   * 失败也算落定：补齐失败时 `ready` 永远不为真，只认它的话交接那一段会一直挂着，
   * 而那时页面已经在说读不到了。
   */
  const attachSettled = ready || catchUpFailed;
  /**
   * 宿主交接过来的那句话，在 attach 落定之前一直算数。
   *
   * 与 `seeded` 的差别正是这个 bug：`seeded` 说的是「此刻画的是不是那条接力消息」，
   * 它在第一帧落地那一刻就到期 —— 而第一帧（daemon 把用户那句话回声回来）恒早于
   * 补齐结束。拿它当「转录有东西可摆」的判据，回声一到整段转录就被换成读取骨架，
   * 一拍之后 `ready` 到了再换回来。
   */
  const handedOverText = initialUserText != null && !attachSettled;
  /**
   * 这一轮在不在跑。
   *
   * 两条来路各管一段时间，说的不是同一件事：
   *
   *   - `turn.turnActive` —— attach 把实况接回来**之后**的权威判据（起点是清单快照
   *     的 `lifecycleState`，此后每个轮次边界往里写）。补齐会回放历史里的终态帧，
   *     所以它刻意排在补齐之后（见上面 markTurnActive 那处）—— 也就是说，在 attach
   *     落定之前它答不出这一格。
   *   - `handedOverTurn` —— 在那之前唯一说得出话的：这一轮正是这个浏览器几百毫秒前
   *     亲手派发的（草稿页交出 `turnStartedAt` 的那一刻），这件事没有比此刻更确定
   *     的时候。
   *
   * 交接那一段**必须**由后者一路兜到 attach 落定为止。此前这里兜底的是 `seeded`，
   * 而它是个**渲染**判据（「投影出来的转录还是空的」）：第一帧一落地它就到期，而
   * 第一帧恒早于补齐结束 —— daemon 把用户那句话回声回来是这一轮的第一帧，补齐还在
   * 往返。中间那段空窗谁都不认账，于是三点、头上那颗点与「停止」一起熄掉再亮：
   * 用户看到的就是「AI 生成中」闪了一下。
   *
   * 落定认 `ready || catchUpFailed` 而不只是 `ready`：补齐失败时 `ready` 永远不为真，
   * 只认它的话这一格会一直亮着，而那时页面已经在说读不到了。
   *
   * 不校验交接时刻的新鲜度（计时那一只要校验，见 useLiveTurnTiming 的
   * SEEDED_START_MAX_AGE_MS）：那一只画的是**一个数**，拿过期时刻开表会画出
   * 「已经跑了十分钟」；这一格只是个布尔、只活到 attach 落定为止，判错的代价是几百
   * 毫秒的一颗点，紧接着就被实况纠正。渲染期也读不了 `Date.now()`。
   */
  const handedOverTurn = initialTurnStartedAt != null && !attachSettled;
  const running = turn.turnActive || handedOverTurn;

  /**
   * 「停止」：头部那颗与输入框提交位那颗共用一份停止中状态，从按下去挂到这一轮结束。
   * 执行端明确报告停不了时两处都不摆（不给 onStop）。
   */
  const turnStop = useTurnStop({ clientRef, originRef, sid, running });

  /** 这一轮没了：终态帧说的，或重连后的清单说的。 */
  const turnOver = () => {
    turn.markTurnActive(false);
    // 停止中跟着这一轮的终态放下，不等 running 翻转（补齐里终态与下一轮开始可能
    // 并进同一次渲染，见 useTurnStop 的 turnEnded）。
    turnStop.turnEnded();
    // 收表:终态帧自带的那几个数是 agentred 就着自己扇出的事件流量的,比浏览器
    // 这边隔着一条中继数出来的准,接下来画的是它们。
    liveTurn.endTurn();
    turn.setPendingAssistant(false);
  };
  useEffect(() => {
    turnOverRef.current = turnOver;
  });
  const onStop =
    abortSupport === false
      ? undefined
      : () => {
          // 要在请求发出之前记：停止之后没送到的不能自己开启新的一轮。
          messageQueue.update(noteInterrupted);
          void turnStop.stop();
        };

  /**
   * 要不要为这一轮摆一枚空的助手占位（三点挂在它上面）。
   *
   * 两个判据是**或**的关系，各自补另一个够不着的那一半：
   *
   *   - `turn.pendingAssistant` —— 本轮刚由**这个浏览器**开起来（发送 / 自主续轮），
   *     而转录末条还是上一轮那条已经说完的助手消息。只看转录的话三点会挂回那条上，
   *     等于说「上面那段还在写」。这一半只有开轮的那一刻知道。
   *
   *   - 转录里**根本没有能挂三点的宿主**（`indicatorHostMessageId` 返回 null =
   *     末条是用户消息）。轮次不是这个浏览器开起来的时候只有这一半算数：从草稿页
   *     交接过来的那一条（DraftSession 自己派发了 run，右栏换成详情时这一轮已经在
   *     跑）、以及轮次中途刷新页面 —— 两种情形下 attach 只把 `turnActive` 按
   *     session.list 的 lifecycleState 接回来，占位没有任何东西会去设。少了这一半，
   *     用户对着自己刚发的那句话干等到助手开口为止（联调机上实测 88 秒）。
   *
   * 助手一开口两半同时落下：`opensAssistantMessage` 撤掉前者，后者的宿主变成那条
   * 助手消息。转录只在 `streaming` 也为真时才用它（见 Transcript 的 displayMessages）。
   */
  const pendingAssistant =
    turn.pendingAssistant || indicatorHostMessageId(messages) === null;

  // 会话级状态（上下文窗口 / 权限模式 / 上游重试）不进转录正文，单独归约一遍。
  // 落点不止底栏：前两样归 Composer，retry 归转录末行那张卡。
  const sessionRuntime = useMemo(() => reduceSessionState(events), [events]);

  /**
   * 头部认这条对话用的摘要：中继的实况优先，没有时退到账号镜像那一行。
   *
   * 此前头部只认 summary，而它只有 session.list 一条来路 —— 机器一离线就永远是
   * null，于是标题退成 `#<会话号>`、Agent 名与头像一并消失，转录明明就在下面。
   * 账号镜像那一行本来就带着标题与 Agent 身份，不该丢在半路上。
   *
   * 只有「这条对话是谁」这一类用它。**控制**（停止那一轮）与**发送**照旧只认
   * summary：那两件事要的是执行端此刻的实况，一份离线快照回答不了。
   */
  const identity = summary ?? mirrorSummary;
  const sessionAgent = agents.find(
    (item) => item.sync_id === identity?.agentSyncId,
  );
  const engineProfileSyncID = sessionAgent?.engine?.sync_id;
  const engineProfile = engineProfileSyncID
    ? engineProfiles.find((profile) => profile.sync_id === engineProfileSyncID)
    : undefined;
  /**
   * 「跟随 Agent」实际跟的值（规格 2026-12-10 决策 3）：成员覆盖 > 引擎配置，与新会话草稿、
   * agentred 这一轮同一口径。这里的引擎配置就是成员生效的那份（控制台看不到会话钉在另一份
   * 配置上的情形：会话摘要里没有引擎钉，行为与以前相同）；服务端没带生效值时退回配置自身。
   */
  const memberModel = sessionAgent?.effective_model;
  const boundProviderKey = memberModel
    ? (memberModel.provider_key ?? "")
    : engineProfile?.provider_key;
  const boundModelKey = memberModel
    ? (memberModel.model_key ?? "")
    : engineProfile?.model_key;
  const boundCLIModel = memberModel ? (memberModel.cli_model ?? "") : undefined;
  /**
   * 起手值的归一化用共享包那一份（与草稿页、与桌面端 usePermissionMode 同一个
   * 实现）：用户这次选的 → 执行端报过的当前档 → 账号侧那一档的预设 → 执行端报的
   * 默认档，且账号侧那一档必须在这台机器报的集合里才算数。
   *
   * 那道集合校验不是装饰：`engineProfile` 是 Agent **此刻生效**的那份引擎配置，
   * 而这条对话跑在它当初钉住的那份上，两者的运行时可以不同（claudecode 四档
   * / codex 两档）。不校验的话，一条 codex 对话会顶着一颗 claudecode 才有的
   * Bypass，而这一档每一轮都随 runtime.run 过线（useSessionSend），执行端
   * ApplyRequested 会拿 ChatPermissionModeInvalid 把这一轮直接顶回来。
   */
  const rawPermissionMode = permissionMode || sessionRuntime.permissionMode;
  const effectivePermissionMode = permissionModeMeta
    ? normalizePermissionMode(
        rawPermissionMode,
        permissionModeMeta.allowedModes,
        permissionModeMeta.defaultMode,
        engineProfile?.config?.defaultPermissionMode,
      )
    : rawPermissionMode;

  /**
   * 切档：先乐观反映，再设到执行端；失败回滚到上一次成功的那一档并如实说明。
   *
   * 不做「看起来成功了」的乐观留存 —— 用户会以为下一轮用的是新档位。形状与桌面端
   * usePermissionMode 一致。落库与下发的语义全在执行端那一侧，这里不重写。
   */
  function changePermissionMode(next: string) {
    const previous = effectivePermissionMode;
    if (next === previous) return;
    setPermissionMode(next);
    setPermissionError(null);
    const c = clientRef.current;
    if (!c) return;
    void c
      .request(rpcMethods.runtimeSetPermissionMode, {
        conversationId: sid,
        ...(originRef.current ? { peerFingerprint: originRef.current } : {}),
        mode: next,
      })
      .catch((e: unknown) => {
        setPermissionMode(previous);
        setPermissionError(
          t("session.composerControls.permissionSetFailed", {
            reason: e instanceof Error ? e.message : String(e),
          }),
        );
      });
  }
  /**
   * 这条对话钉的 ModelTarget。三态与设备侧 chat_sessions 的两列逐字同义：
   * 两者皆空 = **跟随 Agent 绑定**、provider 非空 + model 空 = 该供应商当前默认、
   * 两者都非空 = 固定模型。
   *
   * 此前这里在用户没选时**静默回落**到 engineProfile 的 provider/model，界面上与
   * 「用户显式选了那个模型」完全一样——「继承」根本表达不出来。现在不回落：空就是
   * 空，而空是一个用户可以主动选回去的显式项。
   *
   * 两台机器都报了值且不一致时以**发起端**为准：identity 就是「实况优先、否则镜像」，
   * 而镜像那一行的身份键本来就是 (账号, 发起端指纹, 会话 id)。
   */
  const persistedTarget = {
    providerKey: identity?.providerKey ?? "",
    modelKey: identity?.modelKey ?? "",
  };
  const effectiveTarget = modelTarget ?? persistedTarget;

  const { delivery, load: loadDelivery } = useSessionDelivery({
    sid,
    client: relayState === "connected" ? client : null,
    backendType: summary?.backendType,
    turnActive: turn.turnActive,
  });
  /** 没写来源设备的排队消息，是在执行端那台机器上发的。 */
  const host = useMemo(
    () =>
      device
        ? { fingerprint: device.fingerprint, name: deviceDisplayName(device) }
        : undefined,
    [device],
  );
  const { queued, undelivered } = useSteerQueue(sid, {
    // 同一账号的所有浏览器在协议里是同一个身份。
    localFingerprint: relayTicket?.peerFingerprint,
    host,
    resolveDeviceName: useDeviceNames(),
  });
  const queueLive = ready && relayState === "connected";
  useSteerQueueSync({
    sid,
    client,
    live: queueLive,
    hostedByAgentred: device?.kind === "agentred",
    originRef,
    frames: events,
  });
  const queueActions = useSteerQueueActions({
    sid,
    clientRef,
    originRef,
    live: queueLive,
  });

  /** 这条会话上一次真的用过的模型（见 sessionModel）。一轮都没跑完时是空串。 */
  const lastUsedModel = lastUsedModelId(messages);

  /**
   * 模型 pill 的 CLI 自带模型段（规格 2026-10-26）。列表问的是**承载这条会话的
   * 机器**；写入走 persistCLIModel 的两处写；与供应商目标互斥——这边选成了就把本地
   * 的供应商目标清回跟随（承载机那边已经一并清了）。
   *
   * 落库那一份整条以承载机实况为准，承载机不在线时才退到账号镜像：实况里空着就是
   * 「跟随 Agent 绑定」，不能再逐格退到可能还没跟上的镜像。
   */
  const persistedCLIModel = summary ?? mirrorSummary;
  const cli = useSessionCLIModel({
    profile: engineProfile,
    boundCLIModel,
    backendType: identity?.backendType ?? "",
    carrierFp: device?.fingerprint,
    carrierOnline: machineOnline !== false,
    persisted: {
      mode: persistedCLIModel?.cliModelMode,
      value: persistedCLIModel?.cliModel,
    },
    conversationId: sid,
    providerPinned: effectiveTarget.providerKey !== "",
    actualModelId: lastUsedModel,
    actualModelSuperseded: modelChoiceChangedSinceLastUse(messages),
    turnActive: turn.turnActive,
    persist: (next) => persistCLIModel(next),
    carrier: device,
    clientRef,
    originRef,
    onChosen: () => {
      if (effectiveTarget.providerKey !== "")
        setModelTarget({ providerKey: "", modelKey: "" });
    },
  });

  /**
   * 发送那一族（选路、`/compact` 的分叉、重连排队、没发出去的字）整片归
   * useSessionSend。它排在这里而不是上面：run 的参数要 `effectiveTarget` 与
   * `effectivePermissionMode`，排队与回落要 `status`，三样都在上面才算得出来。
   */
  const send = useSessionSend({
    did,
    sid,
    originProp,
    status: sendStatus,
    summary,
    // 装载那一遍还在等这个客户端上的清单（ready 之后摘要由轮次边界刷新，不再等）。
    summaryPending: !ready && listed?.client !== client,
    relayTicket,
    clientRef,
    originRef,
    turn,
    effectiveTarget,
    cliModel: effectiveTarget.providerKey ? undefined : cli.choice,
    effectivePermissionMode,
    targetDeviceKind: device?.kind,
    setPinnedAgentredUnavailable,
    delivery,
    loadDelivery,
    // 自己开的这一轮，起点就是此刻 —— 那条 meta 的耗时从这里开始走。
    onOwnTurnStarted: () => liveTurn.beginTurn(Date.now()),
    // 「发送中」那一条的回声判据从这一刻的 seq 算起。只在发送那一刻读（提交后快照）。
    //
    // 清单的高水位一并算进去：清单先回来就能发送（弱网决策 10），那时镜像那一段可能
    // 还在路上、转录是空的。它后到时里面的旧用户消息 seq 都不超过清单那一刻执行端的
    // 高水位，不能被当成这一条的回声；这一条的回声只会在那之后。
    transcriptSeq: () => {
      let shown = summary?.latestSeq ?? 0;
      for (const f of eventsRef.current) {
        if (f.seq !== undefined && f.seq > shown) shown = f.seq;
      }
      return shown;
    },
    composerHandleRef,
    // 「可能已送达」的那几条据它收起（K4）。
    transcript: messages,
  });

  // 界面插件此刻能否发送：复用输入框与状态横幅的同一套真实原因，不另写第二套文案。
  const surfaceReplyReady =
    sendStatus === "connected" && Boolean(client && summary && relayTicket);
  const surfaceReplyUnavailableReason = (() => {
    switch (sendStatus) {
      case "deviceRevoked":
        return t("session.compose.readonly");
      case "machineOffline":
        return machineName
          ? t("session.compose.waitingFor", { machine: machineName })
          : t("session.compose.waitingForUnknown");
      case "desktopAppNotRunning":
        return machineName
          ? t("session.banner.desktopAppNotRunning.title", {
              machine: machineName,
            })
          : t("session.banner.desktopAppNotRunning.titleUnknown");
      case "pinnedAgentredUnavailable":
        return t("session.banner.pinnedAgentredUnavailable.title");
      case "protocolMismatch":
        return t("session.banner.protocolMismatch.title");
      case "loggedOut":
        return t("session.banner.loggedOut.title");
      case "lost":
        return t("session.banner.lost.title");
      case "connecting":
        return t("session.status.connecting");
      case "reconnecting":
        return t("session.status.reconnecting");
      case "connected":
        return surfaceReplyReady ? undefined : t("session.status.connecting");
    }
  })();

  const queuedReplies = useMemo(() => queuedSurfaceReplies(sid), [sid]);
  const transcriptPorts = useSurfaceReplyPorts(decisions.transcriptPorts, {
    unavailableReason: surfaceReplyUnavailableReason,
    status,
    sendRef: sendSurfaceReplyRef,
    queued: queuedReplies,
  });

  // 在提交之后同步三个转录交互端口的 ref：端口对象本身不随渲染抖动，不打掉下游 memo。
  useEffect(() => {
    sendSurfaceReplyRef.current = async (input) => {
      scrollback.pinToBottom();
      await send.sendSurfaceReply(input);
    };
    fillComposerRef.current = (input) => {
      composerHandleRef.current?.insertText(
        input.text,
        input.source ? { source: input.source } : undefined,
      );
    };
    openPluginSettingsRef.current = (pluginSyncId) => {
      navigate(pluginSettingsPath(pluginSyncId));
    };
  });

  /**
   * 「发送中」那一条此刻还该不该摆（弱网决策 12）。
   *
   * 让位的判据是**回声**：发送那一刻之后到的一帧 `user_message`（持久与预览两路都
   * 认，见 `framesForProjection`）—— 它就是这一条的正式版本，再摆一次就是同一句话
   * 说两遍。只贴图不打字的那一条没有 `user_message`，回声是它的附件帧（共享包
   * frames.ts 的 openUserMessage），一并认。预览帧不带 seq，它们本来就只活在这一轮
   * 里，按「之后到的」算。
   *
   * 另一个出口是这一轮已经不在跑、请求也不在飞：回声没来而这一轮已经结束（或被
   * 撤回），继续说「发送中」就是在替远端撒谎。
   */
  const sendingShown = useMemo(() => {
    const pending = send.sendingMessage;
    if (!pending || !(send.sending || running)) return false;
    return !framesForProjection.some((f) => {
      const kind = (f.event as { kind?: string } | undefined)?.kind;
      return (
        (kind === EventUserMessage || kind === EventImage) &&
        (f.seq === undefined || f.seq > pending.afterSeq)
      );
    });
  }, [send.sendingMessage, send.sending, running, framesForProjection]);
  /**
   * 交给转录那一份：投影出来的 + 「发送中」那一条接在末尾。
   *
   * 编号取末尾的下一个：投影器给消息的编号就是它在转录里的次序，回声落地后正式那
   * 条拿到的正是这一个 —— 行 key 不变，虚拟器的测量接得上，位置不跳。
   */
  const transcriptMessages = useMemo(() => {
    const pending = send.sendingMessage;
    if (!pending || !sendingShown) return messages;
    const nextId = messages.reduce((max, m) => Math.max(max, m.id), 0) + 1;
    return [
      ...messages,
      {
        ...pendingUserMessage(
          pending.text,
          TranscriptSessionId,
          pending.images,
          pending.acknowledged ? pending.surfaceReplies : undefined,
        ),
        id: nextId,
        seq: messages.at(-1)?.seq ?? 0,
      },
    ];
  }, [messages, send.sendingMessage, sendingShown]);
  /**
   * 停止键只在这一轮被对端接下之后给（发出即见那一段里「在跑」是提前亮的，那时
   * 还没有一轮可停）。头部与输入框提交位两处同一个判据。
   */
  const offeredStop = send.awaitingRun ? undefined : onStop;

  /**
   * 双写一条会话级设置：承载者（此刻这条连接）+ 发起端（另一台时另借一条）。
   *
   * 为什么**两台都写**：同一条对话可以在桌面端与 agentred 上各有一份，而承载连接的
   * 那台未必是发起它的那台。只写承载者，用户在发起端打开会看到另一个值；只写发起端，
   * 承载者下一轮解析不到它。
   *
   * 只写成一台**仍算成功**——那一次选择确实生效了，下一轮就用它——但要如实说出另一台
   * 没跟上。两台都没写成才回滚控件并说明原因。模型目标与思考力度只有方法名、载荷与
   * 提示文案不同，因此收成这一份。
   */
  function writeSessionSetting({
    writeCarrier,
    writeOrigin,
    rollback,
    onFailure,
    onSuccess,
  }: {
    writeCarrier: (
      client: import("@/lib/relayClient").RelayClient,
      peerFingerprint: string | null,
    ) => Promise<unknown>;
    writeOrigin: ((origin: string) => Promise<void>) | null;
    rollback: () => void;
    onFailure: (reason: string) => void;
    onSuccess: (partial: boolean) => void;
  }): void {
    const c = clientRef.current;
    if (!c) return;
    const origin = originRef.current;
    // 承载者：就是此刻这条连接。带上 origin 让它解出是哪条会话。
    const writes: Promise<unknown>[] = [writeCarrier(c, origin ?? null)];
    // 发起端是另一台时再拨一条过去。够不着（离线等）就落在下面的「只成一台」。
    if (writeOrigin && origin && origin !== device?.fingerprint) {
      writes.push(writeOrigin(origin));
    }
    void Promise.allSettled(writes).then((results) => {
      const ok = results.filter((r) => r.status === "fulfilled").length;
      if (ok === 0) {
        rollback();
        const reason = results.find((r) => r.status === "rejected")?.reason;
        onFailure(reason instanceof Error ? reason.message : String(reason));
        return;
      }
      onSuccess(ok < results.length);
    });
  }

  /** 改这条对话钉的模型（双写见 writeSessionSetting）。 */
  function changeModelTarget(next: ModelTarget) {
    const previous = effectiveTarget;
    setModelTarget(next);
    setModelTargetNote(null);

    const params = {
      conversationId: sid,
      providerKey: next.providerKey,
      modelKey: next.modelKey,
    };
    writeSessionSetting({
      writeCarrier: (c, peer) =>
        c.request(rpcMethods.setModelTarget, {
          ...params,
          ...(peer ? { peerFingerprint: peer } : {}),
        }),
      writeOrigin: (origin) => writeModelTargetToOrigin(origin, params),
      rollback: () => setModelTarget(previous),
      onFailure: (reason) =>
        setModelTargetNote(
          t("session.composerControls.modelSetFailed", { reason }),
        ),
      onSuccess: (partial) => {
        // 至少写成了一台，这次选择就生效了 —— 与「只成一台仍算成功」同一判据。本站
        // 选择器不分执行位置（空串）。
        recordRecentTarget("chat", "", next);
        // 两套选择互斥：承载机在 setModelTarget 里已经清掉了 CLI 那一格，本地跟上。
        cli.clear();
        setModelTargetNote(
          partial ? t("session.composerControls.modelPartiallySynced") : null,
        );
      },
    });
  }

  /**
   * 选模型 pill 上的一项。「跟随 Agent 绑定」在 CLI 段已有选择时是**回到跟随**那一次
   * CLI 写入（与桌面端 use-provider-pill 同一条）；其余照旧是供应商目标。
   */
  function changeModel(next: ModelTarget) {
    if (!next.providerKey && !effectiveTarget.providerKey && cli.choice.mode) {
      void cli.choose(undefined);
      return;
    }
    changeModelTarget(next);
  }

  /**
   * 写这条会话的 CLI 自带模型选择：承载机 + 发起端两处写（见 writeSessionSetting）。
   * 两处都没写成时抛出原因，由 useSessionCLIModel 显示在弹层底部、选择不变；选择
   * 本来就是写成之后才落，所以这里没有要回滚的东西。
   */
  function persistCLIModel(next: SessionCLIModelValue): Promise<void> {
    if (!clientRef.current) return Promise.reject(disconnected());
    const params = { conversationId: sid, mode: next.mode, value: next.value };
    setModelTargetNote(null);
    return new Promise((resolve, reject) => {
      writeSessionSetting({
        writeCarrier: (c, peer) =>
          c.request(rpcMethods.setSessionCLIModel, {
            ...params,
            ...(peer ? { peerFingerprint: peer } : {}),
          }),
        writeOrigin: (origin) => writeCLIModelToOrigin(origin, params),
        rollback: () => {},
        onFailure: (reason) => reject(new Error(reason)),
        onSuccess: (partial) => {
          setModelTargetNote(
            partial ? t("session.composerControls.modelPartiallySynced") : null,
          );
          resolve();
        },
      });
    });
  }

  /**
   * 会话行上钉的力度（空串 = 跟随引擎配置）。来路与模型目标那两格同一条：执行端
   * 的会话摘要，那正是本页刚才双写过去的那一格。
   *
   * 它**不是**「有效档位」：有效档位由控件自己合成（会话值优先、否则引擎配置那一档），
   * 宿主这里不合成第二次。写入与回滚认的都是这一格 —— 会话行为空而引擎配置配的是 high
   * 时，用户显式选 high 是一次真实写入，不是空操作。
   */
  const sessionReasoningEffort =
    reasoningEffort ?? identity?.reasoningEffort ?? "";
  /** 引擎配置的那一档，会话行为空时由控件用它兜底显示（空 = 引擎配置也没配）。 */
  const profileReasoningEffort =
    sessionAgent?.effective_reasoning_effort ??
    engineProfile?.reasoning_effort ??
    "";

  /** 改这条会话的思考力度（双写见 writeSessionSetting）。 */
  function changeReasoningEffort(next: ReasoningEffortValue) {
    const previous = sessionReasoningEffort;
    setReasoningEffort(next);
    setReasoningEffortNote(null);
    setReasoningEffortError(null);

    const params = { conversationId: sid, reasoningEffort: next };
    writeSessionSetting({
      writeCarrier: (c, peer) =>
        c.request(rpcMethods.setSessionReasoningEffort, {
          ...params,
          ...(peer ? { peerFingerprint: peer } : {}),
        }),
      writeOrigin: (origin) => writeReasoningEffortToOrigin(origin, params),
      rollback: () => setReasoningEffort(previous),
      onFailure: (reason) =>
        setReasoningEffortError(
          t("session.composerControls.effortSetFailed", { reason }),
        ),
      onSuccess: (partial) =>
        setReasoningEffortNote(
          partial ? t("session.composerControls.effortPartiallySynced") : null,
        ),
    });
  }

  /**
   * 一轮还没跑完时，meta 栏的模型退到这一个。
   *
   * 消息自己的 `model` 只有终态帧一条来路（wire 上的 usage 帧没有这个字段），
   * 而那一帧要等一轮跑完才来。两级兜底，都是这条会话的事实，不是猜的：
   *
   *   1. **底栏那颗 pill 此刻解析到的模型 ID** —— 它就是下一轮（也就是正跑着这一
   *      轮）配置上会用的那个，与桌面端 `chat-panel` 交给转录的
   *      `providerPill.resolvedModelId` 同一格。四态推导仍归共享包的
   *      `resolveProviderPillState`（pill 自己也调它），这里只取它算出来的那一格；
   *      失效（invalid）时跳过：那时 pill 显示的就不是一个能用的模型。
   *   2. **这条会话上一次真的用过的模型** —— 模型走「跟随 Agent 绑定」时第 1 级
   *      解不出具体模型 id（`boundModelKey` 缺席就是空串），而控制台这条路上它经常
   *      是空的，于是轮次跑着时 meta 上只有 token 与耗时、没有模型名，要等落定才
   *      冒出来。已经发生过的事实比什么都不写诚实得多。
   *
   * 两级都答不出仍是空串，不编一个出来。取模型 ID 而不是 pill 上的展示名：终态帧
   * 带来的是运行时上报的模型 ID，写展示名的话终态帧一到就跳字。
   */
  const modelPill = resolveProviderPillState({
    boundProviderKey,
    boundModelKey,
    catalog: pickerCatalog,
    target: effectiveTarget,
  });
  // 输入框挂图提示认的生效目标：会话覆盖优先，否则跟随 Agent（成员覆盖 > 引擎配置）。
  const textOnlyModelName = identity
    ? resolveTextOnlyModelName(
        pickerCatalog,
        effectiveTarget.providerKey
          ? effectiveTarget
          : { providerKey: boundProviderKey, modelKey: boundModelKey },
      )
    : undefined;
  const pinnedModel = modelPill.mode === "invalid" ? "" : modelPill.modelId;
  const fallbackModel = pinnedModel || lastUsedModel;
  /**
   * 底栏那条上下文进度条的分母。
   *
   * 取值顺序与规则写在 `sessionModel` 里：实测 → 供应商模型里填的 → 模型资料
   * （server 查）→ 不显示。
   */
  const contextReport = sessionContextReport(
    liveContext ? [...events, liveContext] : events,
    identity?.backendType === "claudecode",
  );
  const runningModel = contextReport.model || lastUsedModel;
  const catalogWindows = useContextWindows(
    [runningModel, pinnedModel].filter(
      (name) =>
        name &&
        !pickerCatalog.some((p) => p.models.some((m) => m.modelId === name)),
    ),
    ContextWindowRefreshMs,
  );
  const contextWindow = resolveContextWindow({
    runtimeWindow: contextReport.window,
    catalog: pickerCatalog,
    providerKey: effectiveTarget.providerKey || boundProviderKey,
    lastUsedModelId: runningModel,
    pinnedModelId: pinnedModel,
    catalogWindows,
  });

  const reasoningEffortControl = supportsReasoningEffort ? (
    <SessionReasoningEffortControl
      value={sessionReasoningEffort}
      backendValue={profileReasoningEffort}
      onChange={changeReasoningEffort}
      note={reasoningEffortNote}
      errorText={reasoningEffortError}
    />
  ) : null;

  /**
   * 底栏那颗模型 pill。**这条对话是谁还没解开时不摆**（`identity` 为 null）：
   * 它认的是 identity 上的 providerKey / modelKey，而「两格皆空」在这套三态里是一个
   * 有名字的态（跟随 Agent 绑定，脸上那枚 👤）—— 空窗里两格当然是空的，摆出去就是
   * 拿「还不知道」冒充一次配置事实，等真钉的模型到了再换掉。
   *
   * 与头部的项目那一格同一条规矩（解不出就不摆这一维）。少的那一段里也没什么可做：
   * 发送本来就要 `summary` 才走得动，而那一刻 identity 必然已经非空。还顺带堵掉一处
   * 不只是好看不好看的事 —— 那一段里改模型写失败要回滚，回滚的落点正是这份假的
   * 「跟随绑定」。
   */
  const modelControl = identity ? (
    <SessionModelControl
      backendType={summary?.backendType ?? ""}
      catalog={pickerCatalog}
      boundProviderKey={boundProviderKey}
      boundModelKey={boundModelKey}
      target={effectiveTarget}
      onChange={changeModel}
      note={modelTargetNote}
      cliModels={cli.cliModels}
      cliPillState={effectiveTarget.providerKey ? undefined : cli.pillState}
      cliBound={{
        resolutionLabel: cli.boundResolutionLabel,
        modelId: cli.boundModelId,
      }}
      deviceLabel={machineName}
    />
  ) : null;

  /**
   * 这条对话叫什么。派生走 lib/sessionView 的 sessionTitle —— 索引与总览都走那一处，
   * 详情页不另立一套：没有标题的会话叫「未命名对话」，这里此前却写死 `#<会话号>`，
   * 同一条对话于是在列表里叫一个名字、点进去叫另一个。
   *
   * 摘要两条来路都还没落地时先用宿主给的那个名字（`initialTitle`：左栏那一行的
   * 标题、或草稿刚派发出去的第一句）—— 那一刻标题还没到，这个名字是现成的、也是对的。
   * 宿主也给不出时才退回 `#<身份前 8 位>`：那一刻确实什么都还不知道，一个诚实的短号好过编一个名字。
   * 只摆前 8 位——整串 uuid 是 36 个字符，摆进标题里既认不出也放不下。
   */
  const displayTitle = identity
    ? sessionTitle(identity, t)
    : (initialTitle?.trim() ?? "") || `#${sid.slice(0, 8)}`;

  /**
   * 这条对话的 Agent。**实况优先、宿主那份种子垫底**（与 `identity` 同一条规矩）。
   *
   * 种子只在这条对话还没自己说出它属于谁、或说出来的正是同一个时才算数：身份落地
   * 后若指向另一个 Agent（或明说没有），那是实况，种子让位 —— 它是为了填掉空窗，
   * 不是为了盖住答案。
   */
  const resolvedAgent = identity?.agentSyncId
    ? (agents.find((a) => a.sync_id === identity.agentSyncId) ?? null)
    : null;
  // 宿主没给种子时，本机那一页存着的 Agent 顶上（A1：名字也存在本机）。
  const agentSeed =
    initialAgent ?? (localPage?.sid === sid ? localPage.agent : undefined);
  const seededAgent =
    agentSeed &&
    (!identity?.agentSyncId || identity.agentSyncId === agentSeed.sync_id)
      ? agentSeed
      : null;
  const agent = resolvedAgent ?? seededAgent;

  /**
   * 存回本机（A1）：最近一页 —— 首屏那一页的帧数，实时到的帧把最老的挤出去（见
   * savePage.pageSize）。更早的（往上翻读回来的）不存。停手 LOCAL_SAVE_DEBOUNCE_MS 才写；离开时（换对话、
   * 卸载）把还没写的那一次补上。
   *
   * 每次打开第一次写走 `open`（记打开时刻、按最近打开淘汰到 30 条），之后走 `update`。
   */
  const localAgentRef = useRef<CachedTranscriptAgent | undefined>(undefined);
  useEffect(() => {
    localAgentRef.current = agent
      ? {
          sync_id: agent.sync_id,
          name: agent.name,
          avatar_color: agent.avatar_color,
          avatar_icon: agent.avatar_icon,
        }
      : undefined;
  });
  const openedLocalRef = useRef<string | null>(null);
  const pendingSaveRef = useRef<(() => void) | null>(null);
  useEffect(() => {
    if (!savePage || savePage.sid !== sid) return;
    const page = savePage;
    const save = () => {
      const frames = events.filter(
        (f) => f.seq === undefined || f.seq >= page.oldestSeq,
      );
      let lastSeq = page.lastSeq;
      for (const f of frames) {
        if (f.seq !== undefined && f.seq > lastSeq) lastSeq = f.seq;
      }
      const entry = {
        events: frames,
        lastSeq,
        oldestSeq: page.oldestSeq,
        hasBefore: page.hasBefore,
        row: mirrorRowRef.current,
        agent: localAgentRef.current,
      };
      if (openedLocalRef.current === page.sid) {
        void transcriptCache.update(page.sid, entry, page.pageSize);
      } else {
        openedLocalRef.current = page.sid;
        void transcriptCache.open(page.sid, entry, undefined, page.pageSize);
      }
    };
    pendingSaveRef.current = save;
    const timer = setTimeout(() => {
      if (pendingSaveRef.current === save) pendingSaveRef.current = null;
      save();
    }, LOCAL_SAVE_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [savePage, sid, events]);
  useEffect(
    () => () => {
      const save = pendingSaveRef.current;
      pendingSaveRef.current = null;
      save?.();
      openedLocalRef.current = null;
    },
    [sid],
  );

  /**
   * 页头「同步中」（A5）：画的是本机那一页，镜像那一页还没到、中继也还没补齐。
   * 两者任一到了就是新的。
   */
  const syncing = localPage?.sid === sid && !localPage.fresh && !ready;

  /**
   * 这条对话归哪个项目。
   *
   * 两条来路各答各的，所以不是简单地跟着 identity 走：中继摘要上那一格是**发起端
   * 自己报的**（桌面端开的对话有，agentred 开的多半没有），镜像那一行上的是**服务端
   * 按 cwd 与项目树就地判定的**（决策 12）。实况优先、空了退到镜像 —— 两边都空才是
   * 「这条对话不属于任何项目」。
   *
   * 解不出名字（项目树还没落地、或那个项目已不在账号里）时不摆这一维：拿 sync id
   * 顶上去只会在头部留一串谁也认不出的标识。
   */
  const projectSyncId =
    identity?.projectSyncId || mirrorSummary?.projectSyncId || "";
  const project = projectSyncId
    ? (projects.find((p) => p.syncId === projectSyncId) ?? null)
    : null;

  /**
   * 名字还在路上。转录只要有消息就先铺出来，不等这个名字（内容比抬头重要），所以
   * 这段空窗真实存在 —— 期间摆中性抬头就会闪一下再换成真名。
   *
   * 两条异步各自到齐才解得开，因此空窗有两半：
   *
   *   - **已知**这条对话有 Agent（agentSyncId 在手），只是账号的 Agent 清单还没落地。
   *   - 这条对话**是谁**还没解开（`identity` 为 null）：账号镜像那一行还没认领回来、
   *     中继的 `session.list` 也还没回来。此刻 `agentSyncId` 取不出，不是因为这条
   *     对话没有 Agent，而是因为什么都还不知道 —— 把这两件事当成一件，交接那一拍
   *     （草稿页递过来 `initialUserText`，就地铺出用户那句话与三点）抬头
   *     就顶着「Assistant」和一枚「A」方块，等身份解开再换成真名与真头像。
   *
   * 问过之后仍解不出不算空窗，那是终局，照旧退回中性抬头：老会话的镜像行上根本没有
   * agentSyncId（identity 在手而那一格是空的），或清单落地后那个 Agent 已不在账号里。
   */
  const agentPending = identity
    ? Boolean(identity.agentSyncId) && !agentsSettled
    : true;

  /**
   * 转录每条消息头上的那枚头像，走共享包的 AgentAvatar（与桌面端 chat.tsx 同一枚
   * 记号）。解不出 Agent 时不摆（不画一个没有身份的方块），转录本来就按有没有头像
   * 排版。尺寸套包的 MESSAGE_AVATAR_CLASS 与行排版对齐。头部那一枚是 meta 行里的
   * 14px 小头像，由 SessionDetailHeader 按同一个 `agent` 自己画。
   *
   * 此前这里是就地手搓的一枚方块，缺的正是包里那条兜底：**没设过颜色**的 Agent
   * （同步载荷里根本没有 avatar_color，桌面端不逼用户选色）拿不到 backgroundColor，
   * 方块透明、白字落在深色底上 —— 看着就是一枚黑方块，而同一个 Agent 在左栏索引
   * 里是蓝的（那边一直走 AgentAvatar，缺色退回 agent-1）。
   */
  const rowAvatar = agent ? (
    <AgentAvatar
      name={agent.name}
      // 首字母原样取（不大写）：中文名没有大小写，拉丁名这里也与桌面端一致。
      initials={agent.name.charAt(0)}
      color={agent.avatar_color}
      iconKey={agent.avatar_icon}
      size="md"
      className={MESSAGE_AVATAR_CLASS}
    />
  ) : null;

  // 模型、力度、权限与输入框旁那几颗控件同一份状态。
  const modelFace = effectiveTarget.providerKey
    ? modelPill
    : (cli.pillState ?? modelPill);
  const modelLabel = !identity
    ? ""
    : (modelFace.mode !== "invalid" && modelFace.modelLabel) || fallbackModel;
  const reasoningEffortLabel = supportsReasoningEffort
    ? sessionReasoningEffort || profileReasoningEffort
    : "";
  const cliSessionId = summary?.providerSessionId ?? "";
  const toolWindowInfo = useMemo(
    () => ({
      agent,
      modelLabel,
      reasoningEffort: reasoningEffortLabel,
      permissionMode: effectivePermissionMode,
      contextWindow,
      cliSessionId,
    }),
    [
      agent,
      modelLabel,
      reasoningEffortLabel,
      effectivePermissionMode,
      contextWindow,
      cliSessionId,
    ],
  );
  const transcriptRef = useRef<TranscriptHandle | null>(null);
  const { scrollAway } = scrollback;
  const scrollToMessage = useCallback(
    (messageId: number) =>
      scrollAway(() => transcriptRef.current?.scrollToMessage(messageId)),
    [scrollAway],
  );
  // 账号那一行没到时，「没有项目」可能只是还不知道。
  const projectId =
    projectSyncId ||
    initialRow?.project_sync_id ||
    (initialRow || history.settled ? null : undefined);
  const openFile = useCallback(
    (path: string, anchor?: PreviewAnchor) =>
      previewFileRef.current(path, anchor),
    [],
  );
  /** 右侧栏：窗口清单与各窗口的内容都在 toolwindows/，这里只交出事实。 */
  const toolWindows = useConsoleToolWindows({
    conversation: sid,
    projectId,
    savedToAccount: savedInAccount,
    messages: transcriptMessages,
    events,
    earlier: scrollback.earlier,
    loadEarlier: scrollback.retryEarlier,
    scrollRef,
    scrollToMessage,
    jumpToBottom: scrollback.jumpToBottom,
    info: toolWindowInfo,
    arrange: {
      context: {
        removed: Boolean(removed),
        ready: sendStatus === "connected" && summary !== null,
        backendType: identity?.backendType,
        sandbox: engineProfile?.config?.sandbox,
      },
      agentName: sessionAgent?.name,
      sendNow: send.sendNow,
    },
    device,
    deviceOnline: machineOnline,
    client: relayState === "connected" ? client : null,
    cwd: summary?.cwd ?? "",
    refreshCwd,
    askOrigin,
    openFile,
    turnEpoch,
  });
  const { surface } = toolWindows;
  const { areaRef, compact } = surface;
  const toolsButtonRef = useRef<HTMLButtonElement | null>(null);

  /*
    三带：头部 / 转录 / Composer。

    此前是一整块滚动区，头部、转录、审批、Composer 依次排下来共用一个
    `overflow-y-auto`——转录一长，Composer 就跟着被卷出屏幕（量下来页面高 2145px、
    视口 900px，输入框在折线以下 1245px）。要回复得先滚到底，而转录还在往下长，
    等于永远追不上。现在头部与 Composer 各自 shrink-0 钉住，只有中间那一带滚。
  */
  const header = (
    <SessionDetailHeader
      isPage={isPage}
      immersive={immersive}
      backTo={backTo}
      sid={sid}
      identity={identity}
      agent={agent}
      agentPending={agentPending}
      project={
        project && {
          name: project.name,
          color: project.color,
          icon: project.icon,
        }
      }
      displayTitle={displayTitle}
      machineName={machineName}
      machineRemoved={removedLabel}
      machineOnline={machineOnline}
      status={status}
      // 「这一轮在不在跑」认 `running`（见上面它那处：attach 落定之后是 `turnActive`，
      // 之前是宿主交接过来的那一轮）。`summary` 答不出这一格 —— 它只在装载与每一轮
      // **落定**时各取一份，轮次进行中它说的是上一次落定时的事。
      running={running}
      decisionPending={decisionPending}
      onStop={offeredStop}
      stopping={turnStop.stopping}
      model={fallbackModel}
      onDelete={onDelete}
      syncing={syncing}
      unreachable={unreachable}
      onRetry={reconnect}
      toolsButton={
        compact
          ? {
              ref: toolsButtonRef,
              open: surface.sheetOpen,
              alert: toolWindows.windows.some((w) => w.alert === true),
              onOpen: () => surface.setSheetOpen(true),
            }
          : undefined
      }
    />
  );

  /**
   * 手机上停靠到输入框位置的那条审批（规格 2026-11-05 决策 7）。转录与停靠区读的是
   * 同一个结果：一处画了，另一处就不画。只读条占着那一位时（机器离线等）不停靠，
   * 待决照旧留在转录里看得见。
   */
  const dockable = isMobile && !isComposeReadonly(status);
  /**
   * 本机那一页里的审批要问过那台机器才算数（d9）：问到之前停靠条置灰（`dockConfirming`），
   * 问到它还在等才可点，不在等了就收起 —— 输入框回来，转录里也不再画那张卡（它已经
   * 不是一件等你的事）。问不到（离线、中继没连上）就一直置灰。
   *
   * 清单里有没带请求号的待决时认不出是哪一条，按「还在等」放行，提交时由那台机器裁决。
   */
  const localPermissionIds =
    localPage?.sid === sid ? localPage.permissionIds : NO_IDS;
  const waitingIds = new Set(
    decisions.waiters
      .filter((w) => w.kind === "permission")
      .map((w) => w.requestId),
  );
  const notWaiting =
    decisions.waitersConfirmed && !waitingIds.has("")
      ? new Set(localPermissionIds.filter((id) => !waitingIds.has(id)))
      : undefined;
  const firstPending = dockable ? pickDockedPermission(messages) : null;
  const dockedPermission = dockable
    ? pickDockedPermission(messages, notWaiting)
    : null;
  const dockConfirming =
    dockedPermission !== null &&
    !decisions.waitersConfirmed &&
    localPermissionIds.includes(dockedRequestId(dockedPermission.toolBlock));

  /** 滚的只有这一带。转录、状态横幅与审批卡都在里面，头部与 Composer 都不在。 */
  const scrollBody = (
    <SessionScrollBody
      conversationId={sid}
      cwd={summary?.cwd}
      backendType={summary?.backendType}
      scrollRef={scrollRef}
      contentRef={scrollback.contentRef}
      onScroll={scrollback.onScroll}
      onUserScroll={scrollback.noteUserScroll}
      onTouchStart={scrollback.onTouchStart}
      getScrollElement={scrollback.getScrollElement}
      atBottom={scrollback.atBottom}
      bottomVisibleId={scrollback.bottomVisibleId}
      jumpToBottom={scrollback.jumpToBottom}
      earlier={scrollback.earlier}
      onLoadEarlier={scrollback.retryEarlier}
      status={status}
      machineName={machineName}
      machineLastSeenMs={device?.last_seen_at}
      removedDevice={removed ?? undefined}
      protocolMismatchDetail={handshakeRejection ?? undefined}
      onReconnect={reconnect}
      relayState={relayState}
      history={history}
      handedOver={handedOverText}
      ready={ready}
      catchUpFailed={catchUpFailed}
      messages={transcriptMessages}
      sendingMessageId={
        sendingShown ? transcriptMessages.at(-1)?.id : undefined
      }
      localFingerprint={relayTicket?.peerFingerprint}
      agentName={agent?.name}
      agentAvatar={rowAvatar}
      agentPending={agentPending}
      fallbackModel={fallbackModel}
      liveTurnTiming={liveTurn.timing}
      liveRetry={sessionRuntime.retry}
      streaming={running}
      pendingAssistant={pendingAssistant}
      decisions={{ ...decisions, transcriptPorts }}
      send={send}
      // 收起的那张也不回到转录里（见 dockConfirming 那处）：按「第一条待决」判，而不是
      // 按此刻停靠的那条。
      dockDecisions={firstPending !== null}
      onOpenReviewMessage={toolWindows.openReviewMessage}
      transcriptRef={transcriptRef}
    />
  );

  const composerBand = (
    <SessionComposerBand
      did={did}
      sid={sid}
      status={status}
      connectionReplacing={replacingConnection}
      // Skill 补全要问的三样事实。`identity` 而不是 `summary`：镜像先于实时清单
      // 落地，输入框不必等那一趟往返才拿得到补全。
      agentSyncId={identity?.agentSyncId}
      targetFingerprint={device?.fingerprint}
      cwd={identity?.cwd}
      atBottom={scrollback.atBottom}
      machineName={machineName}
      machineLastSeenMs={device?.last_seen_at}
      backendType={summary?.backendType}
      agents={agents}
      messages={messages}
      contextWindow={contextWindow}
      sending={send.sending}
      // 自己按下的发送把视口带回底部：他要看的东西（排队气泡、这条消息本身、
      // 助手的三个点）全落在最底下。往回翻着看时不被**对端**拽走那条规矩不受
      // 影响 —— 那一条防的是别人说话，这一下是他自己说话。
      onSubmit={(text, images) => {
        scrollback.pinToBottom();
        void send.sendMessage({ text, images });
      }}
      running={running}
      // 连不上时停止请求发不出去：头部那颗禁用，这一颗（共享输入框没有禁用档）不摆。
      onStop={stopReachable(status) ? offeredStop : undefined}
      stopping={turnStop.stopping}
      permissionMode={effectivePermissionMode}
      permissionModeMeta={permissionModeMeta}
      permissionError={permissionError}
      onPermissionModeChange={changePermissionMode}
      modelControl={modelControl}
      reasoningEffortControl={reasoningEffortControl}
      textOnlyModelName={textOnlyModelName}
      queued={queued}
      undelivered={undelivered}
      runningDelivery={expectedSteerMode(delivery, { text: "" })}
      onCancelQueued={queueActions.remove}
      onWithdrawQueued={queueActions.withdraw}
      onChangeQueuedMode={queueActions.changeMode}
      onClearQueued={queueActions.clear}
      onRestoreUndelivered={queueActions.restore}
      onDiscardUndelivered={queueActions.discard}
      onPutBackUndelivered={queueActions.putBack}
      composerHandleRef={composerHandleRef}
      dockedPermission={dockedPermission}
      dockConfirming={dockConfirming}
      decisionPorts={decisions.transcriptPorts}
    />
  );

  const bands = (
    // data-own-sheet：桌面宽度下壳不画那张内容页（见 AppShell 的 app-sheet），由对话自己
    // 画——工具窗与图标条在它旁边，落在外框上。
    <div
      ref={areaRef}
      data-testid="session-detail-view"
      data-own-sheet=""
      className="flex h-full min-h-0 flex-col"
    >
      <ConsoleToolWindowLayout
        windows={toolWindows.windows}
        stripEnd={toolWindows.apps.addButton}
        projectId={projectId}
        docked={compact === false}
      >
        <div
          className={cn(
            "flex min-h-0 min-w-0 flex-1 flex-col",
            !isMobile && "content-sheet",
          )}
        >
          {header}
          {/*
        等设备回来：已移除的等重新配对，离线的等上线。配对那次信号到的时候设备还没
        连上，读到的是离线，所以离线时也要听，否则这一屏就停在「离线」上。
      */}
          {deviceId !== null && (removed || machineOnline === false) ? (
            <DevicePresenceWatcher onSignal={target.refresh} />
          ) : null}
          {/* 页头下的两条细条：连不上时的重试倒计时；手机沉浸页上壳不替我们摆
          「网络不稳定」（ownStrip），它跟在页头后面而不是压在转录顶上。 */}
          {isPage && immersive && identityStatus === "unstable" ? (
            <IdentityUnstableStrip />
          ) : null}
          {unreachable ? (
            <RetryCountdownStrip nextRetryAt={nextRetryAt} />
          ) : null}
          {/*
        设备名单读失败（规格 G1、W8）：只在头带下加一条横幅，转录与输入区原样留着——
        此前它换掉整页，转录被吞。横幅在滚动区之外，转录上沿的渐隐碰不到它。
      */}
          {deviceError ? (
            <div
              role="alert"
              data-testid="session-roster-failure"
              className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-2 bg-destructive-soft px-5 py-2 text-xs text-destructive-text"
            >
              <FailureNotice
                failure={describeFailure(deviceError, {
                  t,
                  what: t("device.manage.loadError"),
                })}
                onRetry={retryDevice}
              />
            </div>
          ) : null}
          {/*
        分栏切在头带**之下**（设计源 agentre.pen 的 B1）：头带横跨整列，转录与
        输入带一起留在左栏，预览栏定宽 420 贴右。没有当前标签时右栏整个不渲染，
        转录自动回到全宽 —— 不另设一个「收起」状态。
      */}
          <div
            className={cn(
              "flex min-h-0 flex-1 flex-row",
              // 手机不给：老浏览器里容器会成为 fixed 的参照，预览那一层就铺不满屏。
              !isMobile && "relative @container/session-body",
            )}
          >
            <div className="flex min-h-0 min-w-0 flex-1 flex-col">
              {scrollBody}
              {composerBand}
            </div>
            <SessionFilePreviewColumn
              sid={sid}
              cwd={summary?.cwd ?? ""}
              client={client}
              // 已移除时不给设备名：共享面板有名字就画在线点，灰点读出来是「离线」。
              deviceName={removed ? undefined : machineName}
              /*
               * 这枚点目前**只能**取账号侧那条设备记录，而它是慢节奏的。
               *
               * 运行期实测（2026-09-08，把那台机器的 agentred 停掉）：内容区已经写着
               * 「这台机器现在够不着」，这枚点仍然绿着，`machineOnline` 同样 90 秒没翻
               * —— 两个候选来源都不反映「此刻读得到读不到」。唯一当场知道这件事的是
               * 面板自己那次 offline 失败，而那个事实在包内部，宿主拿不到。
               *
               * 真正的修法是让共享面板用它自己的失败态点亮这枚点（跨仓一轮）；在那之前
               * 这里如实保留账号视角，并把偏离记在验证报告里。
               */
              deviceOnline={device?.online}
              tabs={preview.tabs}
              activePath={preview.activePath}
              segment={preview.activeSegment}
              // 轮次一落定就重读：预览的正是 agent 刚改过的那些文件（桌面端接的
              // doneTick 同一条口径）。turnEpoch 只认实时那一遍，补齐不点火。
              refreshToken={turnEpoch}
              revealTarget={preview.activeReveal ?? undefined}
              onActivate={preview.open}
              onPromote={preview.promote}
              onTogglePin={preview.togglePin}
              onSegmentChange={preview.setSegment}
              onClose={preview.close}
              onCloseOthers={preview.closeOthers}
              onCloseAll={preview.closeAll}
              layer={
                isMobile
                  ? { shown: previewLayer.shown, onBack: previewLayer.hide }
                  : undefined
              }
            />
          </div>
        </div>
      </ConsoleToolWindowLayout>
      {compact ? (
        <CompactToolWindows
          windows={toolWindows.windows}
          surface={surface}
          onSelect={toolWindows.selectWindow}
          renderAppPicker={toolWindows.apps.renderPicker}
          triggerRef={toolsButtonRef}
        />
      ) : null}
    </div>
  );

  // 手机：提问卡用触屏档，连接没就绪时提交禁用并说明（审批停靠条的同一件事由输入带
  // 直接传 connecting）。桌面不套，卡片原样。
  const decisionEnv = isMobile ? (
    <DecisionCardEnvProvider touch connecting={status !== "connected"}>
      {bands}
    </DecisionCardEnvProvider>
  ) : (
    bands
  );

  // 路由页形态：壳交出整块主区（flush），三带自己铺满它。
  if (isPage) {
    return (
      <AppShell
        title={displayTitle}
        flush
        immersive={immersive}
        ownStrip={immersive}
      >
        {decisionEnv}
      </AppShell>
    );
  }

  // 嵌入形态（桌面 Chat 右栏）：无壳，垂直填满外层容器。
  return decisionEnv;
}

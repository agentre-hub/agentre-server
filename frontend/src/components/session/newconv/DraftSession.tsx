import {
  AccountChannelDevicePresence,
  AccountChannelSyncVersion,
  rpcMethods,
} from "@agentre-hub/agentre-wire";
import {
  AgentAvatar,
  AgentPickerChip,
  ComposerOptionsButton,
  fallbackPermissionModeMetaUI,
  MESSAGE_AVATAR_CLASS,
  PERMISSION_MODE_META_UI,
  PermissionModePill,
  ProjectPickerChip,
  RecentComboChips,
  recordRecentCombo,
  type ChatComposerHandle,
  type ChatImageAttachment,
  recordRecentTarget,
  type ModelTarget,
  type TranscriptMessage,
  Alert,
  AlertDescription,
  Button,
  SessionHeaderAgentMark,
  SessionHeaderBand,
  cn,
  normalizePermissionMode,
  resolveProviderPillState,
  resolveTextOnlyModelName,
  type SessionHeaderMetaPart,
  NewSessionDeviceChip,
  NewSessionDeviceProblem,
  type NewSessionAlternativeEngine,
  type NewSessionDeviceFix,
  type NewSessionDeviceView,
  type NewSessionPlanState,
  type PickerEngineSection,
  useUiTranslation,
} from "@agentre-hub/agentre-ui";
import { Bot, ChevronLeft } from "lucide-react";
import {
  type ReactNode,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { PHONE_HEADER_EDGE_CLASS } from "@/components/console/phoneHeaderButton";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router-dom";

import { EmptyState, FailureNotice } from "@/components/console";
import type { ComposerSubmitHandle } from "@/components/session/SessionComposer";
import SessionModelControl from "@/components/session/SessionModelControl";
import SessionReasoningEffortControl from "@/components/session/SessionReasoningEffortControl";
import Transcript from "@/components/session/Transcript";
import { pendingUserMessage } from "@/components/session/transcriptFrame";
import { useSessionCLIModel } from "@/components/session/useSessionCLIModel";
import { useSessionComposerModule } from "@/components/session/useSessionComposerModule";
import { useAccountChannel } from "@/hooks/use-account-channel";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { useTriggerBackDismiss } from "@/hooks/use-trigger-back-dismiss";
import { useIsMobile } from "@/components/use-is-mobile";
import { useRelayChannel } from "@/hooks/use-relay";
import { machineTarget } from "@/lib/relayTarget";
import {
  decodePermissionModeMeta,
  decodeReasoningEffortSupport,
  type PermissionModeMeta,
} from "@/lib/backendCapabilities";
import { describeFailure } from "@/lib/describeFailure";
import {
  draftStore,
  isEmptyDraft,
  NEW_CONVERSATION_DRAFT_KEY,
  type Draft,
} from "@/lib/drafts";
import { useEngineCatalog } from "@/lib/engineCatalog";
import {
  deriveTitle,
  DispatchTimeoutError,
  dispatchNewConversation,
  fetchDispatchPlan,
  toNewSessionPlanView,
  type DispatchPlan,
  type DispatchedSession,
} from "@/lib/dispatch";
import { devicePagePath } from "@/lib/deviceFocus";
import { updateProject } from "@/lib/projects";
import { toAgentStatus } from "@/lib/sessionView";
import { ensureRelayTicket } from "@/lib/relayTicket";

import { toPickerAgents, toPickerProjects } from "./pickerOptions";
import { canPickAgent, type NewConvAgent, type NewConvProject } from "./types";
import { useDraftSelection, type DraftEntry } from "./useDraftSelection";

/** 两格皆空 = 跟随 Agent 绑定。模块级常量：稳定的引用，不让 start 回调每次渲染换身份。 */
const EMPTY_MODEL_TARGET: ModelTarget = { providerKey: "", modelKey: "" };

/** 一份名单读到哪了；失败时给重读的入口。 */
export interface RosterStatus {
  state: "ready" | "loading" | "failed";
  onRetry?: () => void;
}

export interface DraftSessionProps {
  /** 账号里全部 Agent：可选的那些，也供输入框的 @ 菜单用。 */
  agents: NewConvAgent[];
  agentsStatus: RosterStatus;
  /** 账号项目树。 */
  projects: NewConvProject[];
  projectsStatus: RosterStatus;
  /** 打开它的入口指定的 Agent 或项目；换一个对象就按它重新选，已写的内容不动。 */
  entry: DraftEntry;
  /** 变一次就把焦点放回输入框（已经在这一页时又点了「+」）。 */
  focusToken?: number;
  /** `inline` = 嵌在别的页里：没有标题与「最近用过」，高度随内容。 */
  variant?: "page" | "inline";
  /**
   * `agent` 是这条对话的 Agent：落地那一屏拿它当种子，不必再问一圈。`stillHere` 为假 =
   * 发出期间人已经离开这一页，别再换掉他眼前的那一页。
   */
  onStarted: (
    result: DispatchedSession,
    agent: NewConvAgent,
    stillHere: boolean,
  ) => void;
  /** 手机页头的返回；不给就不画。 */
  onBack?: () => void;
  /** 打开新建项目，建好后把它交回来选中；缺席 = 列表底部没有这一项。 */
  onNewProject?: (created: (projectSyncId: string) => void) => void;
  /**
   * 无处可跑里「添加路径」：打开这个项目的设置并直落到那台设备的路径框（设备指纹）。
   * 缺席 = 这一处没有项目设置可开。
   */
  onOpenProjectPaths?: (
    projectSyncId: string,
    deviceFingerprint: string,
  ) => void;
  /** 「设为项目默认设备」写成功后通知宿主重取项目树（默认设备在项目上）。 */
  onProjectsChanged?: () => void;
  /** 有没有写了一半的内容（正在发出的也算有）变了。 */
  onEmptyChange?: (empty: boolean) => void;
  /** 输入框下方的内容；写了字就收起、清空再出现。`active` = 此刻摆着。 */
  below?: (active: boolean) => ReactNode;
}

/**
 * 新建对话页（规格 2026-12-23-home-redesign「新建对话页」）：一条还没发第一句的对话。
 *
 * 输入框就是会话详情那一个，Agent、项目、设备与模型都在它里面改，改哪一样都不动已写
 * 的内容。派发前不落任何东西：没有草稿会话、左栏也不多一行——它还不是一条会话。
 */
export function DraftSession({
  agents,
  agentsStatus,
  projects,
  projectsStatus,
  entry,
  focusToken = 0,
  variant = "page",
  onStarted,
  onBack,
  onNewProject,
  onOpenProjectPaths,
  onProjectsChanged,
  onEmptyChange,
  below,
}: DraftSessionProps) {
  const { t } = useTranslation();
  const oneRow = useIsMobile();
  const inline = variant === "inline";
  const nav = useNavigate();
  const pickerAgents = useMemo(() => toPickerAgents(agents, t), [agents, t]);
  const pickerProjects = useMemo(
    () => toPickerProjects(projects, agents),
    [projects, agents],
  );
  const selection = useDraftSelection({
    entry,
    agents: pickerAgents,
    projects: pickerProjects,
    settled: agentsStatus.state === "ready" && projectsStatus.state === "ready",
  });
  const agentSyncId = selection.agentId;
  const projectSyncId = selection.projectId || null;
  /** 选中的那个；还没有能用的 Agent 时是 undefined，此时能写不能发。 */
  const agent = useMemo(
    () => agents.find((a) => a.sync_id === agentSyncId),
    [agents, agentSyncId],
  );
  const [hasDraft, setHasDraft] = useState(false);
  const onDraftChange = useCallback(
    (draft: Draft) => setHasDraft(!isEmptyDraft(draft)),
    [],
  );
  const composerModule = useSessionComposerModule();
  /*
    输入框那一块是晚到的。到的时候人若已经在搜索框里打字，或打开了一个选择层，就不去
    抢焦点（选择层失焦会被关掉）。看和放在同一刻做：编辑器自己的自动聚焦晚一两帧，那
    中间打开的选择层照样会被它关掉。
  */
  const [focusAtOpen] = useState(() => document.activeElement);
  const rootRef = useRef<HTMLDivElement>(null);
  /** 当场聚焦：编辑器自己的聚焦命令晚一帧，会关掉这期间又打开的选择层。 */
  const focusComposer = useCallback(
    () =>
      rootRef.current
        ?.querySelector<HTMLElement>("[contenteditable='true']")
        ?.focus(),
    [],
  );
  useEffect(() => {
    if (!composerModule || focusIsTaken(focusAtOpen)) return;
    focusComposer();
  }, [composerModule, focusAtOpen, focusComposer]);
  /**
   * 输入框整条草稿的句柄（那句话 + 贴的图）。
   *
   * 不是 `AIChatInputHandle`:那只句柄是富文本编辑器的,只认文本,而附件住在包的
   * `ChatComposer` 自己的 state 里 —— 用它还原,派发失败之后字回来了、图没回来。
   */
  const composerRef = useRef<ChatComposerHandle>(null);
  /** 人还在不在这一页：派发要走一个来回，期间可能已经去了别处。 */
  const hereRef = useRef(false);
  useEffect(() => {
    hereRef.current = true;
    return () => {
      hereRef.current = false;
    };
  }, []);
  /** 「重试」= 把输入框里此刻那一句再按一次发送（见 ComposerSubmitHandle）。 */
  const submitRef = useRef<ComposerSubmitHandle>(null);
  /** 刚建好的项目。对话框开着时焦点出不去：等它随这次更新关上，再放回输入框。 */
  const [createdProject, setCreatedProject] = useState("");
  useEffect(() => {
    if (createdProject) focusComposer();
  }, [createdProject, focusComposer]);
  /**
   * 「只影响这一次」手动指定的设备指纹；null = 由派发函数按顺序挑（手动 › 项目默认 ›
   * 账号设备顺序）。手动那台之后跑不了时服务端退回下一级，不用这边清。
   */
  const [manualDevice, setManualDevice] = useState<string | null>(null);
  /** 模型胶囊「引擎配置」一节为本会话换用的那份；null = 成员生效的那份。 */
  const [engineSyncId, setEngineSyncId] = useState<string | null>(null);
  /**
   * 派发在飞时**用户刚交出去的那一条**:那句话,以及贴在上面的图。存的是内容而不是
   * 一个布尔，这一小段屏幕上要摆的正是它（见下面的 `DraftPending`），而输入框在
   * 提交那一刻就已经被 AIChatInput 清空了，不留在这里就真的没了。
   *
   * 图也在这里,不只是文本:只贴图不打字是**发得出去的一条**（提交键在有图时就启用),
   * 而 `starting` 若只存文本,这一档存进去的是空串 —— 落在 `starting ? ...` 上是假,
   * 于是派发在飞时这一屏什么都不换。
   */
  const [starting, setStarting] = useState<{
    text: string;
    images?: ChatImageAttachment[];
  } | null>(null);
  /**
   * 上一次没交出去的那一条：错误本身与当时派去的机器。那句话与图已经还回输入框，
   * 「重试」交的是输入框里此刻的内容（用户可能改过），不另留一份旧副本。
   */
  const [startFailure, setStartFailure] = useState<{
    error: unknown;
    machine: string;
  } | null>(null);

  /**
   * 这份计划是**给哪一组入参算的**。三个入参任意一个变了都要重算：换项目会让某些
   * 机器变成「没配这个项目的路径」，换档会换掉指纹与 cwd。
   *
   * 算好的东西连同它的入参一起存：渲染时对不上就是「还在算」，不必在 effect 里先
   * 清一次 state。这样既不用在 effect 体里 setState，也顺带堵住一种真实的错序——
   * 上一组入参的响应晚于新的一组回来时，它带的 key 已经不是当前这组，覆盖不上。
   */
  /** 手动重试的轮次。并进 planKey：按一次就对不上，界面当场回到「还在算」。 */
  const [planAttempt, setPlanAttempt] = useState(0);
  const planKey = `${agentSyncId}|${projectSyncId ?? ""}|${manualDevice ?? ""}|${engineSyncId ?? ""}|${planAttempt}`;
  const [planState, setPlanState] = useState<{
    key: string;
    /** 这份计划是替哪个 Agent 算的。 */
    agentSyncId?: string;
    plan?: DispatchPlan;
    error?: unknown;
  }>({ key: "" });
  /**
   * 账号里的设备清单（上线、配对、移除）或同步对象（供应商、引擎配置、项目路径）变了：
   * 入参没变，结论可能已经变了，按同一组入参再取一次。不并进 planKey——重取期间手里
   * 那份仍是这一组入参的答案，不把这一带打回「还在算」。
   */
  const [planRefresh, setPlanRefresh] = useState(0);
  useAccountChannel(
    [AccountChannelDevicePresence, AccountChannelSyncVersion],
    () => setPlanRefresh((n) => n + 1),
  );

  useAliveEffect(
    (alive) => {
      if (!agentSyncId) return;
      void (async () => {
        try {
          const next = await fetchDispatchPlan({
            agentSyncId,
            projectSyncId: projectSyncId ?? undefined,
            device: manualDevice ?? undefined,
            engineSyncId: engineSyncId ?? undefined,
          });
          if (alive()) setPlanState({ key: planKey, agentSyncId, plan: next });
        } catch (e: unknown) {
          if (alive()) setPlanState({ key: planKey, error: e });
        }
      })();
    },
    [
      agentSyncId,
      planKey,
      projectSyncId,
      manualDevice,
      engineSyncId,
      planRefresh,
    ],
  );

  const settled = agentSyncId !== "" && planState.key === planKey;
  /**
   * 屏幕上摆的那一份：重算期间**留着上一份**，只把这一带标成 busy。
   *
   * 此前这里是 `settled ? plan : null`，而这一屏底下每一样都挂在它上面 —— 设备
   * 那一行、项目 chip、模型 / 档位 / 力度三颗控件一起卸掉，`useRelayChannel` 的目标
   * 也跟着变 null，连着的那台机器白断一次再连回来。换项目根本不换机器，一次往返里
   * 整个右栏拆了重搭。
   *
   * 上一份仍然是**这个 Agent 在这台机器上**的答案，只是还没算进刚改的那一维；
   * 新的一份一到就整份换掉。换了 Agent 就不是了：另一个 Agent 的设备与引擎不能摆着。
   */
  const plan =
    planState.agentSyncId === agentSyncId ? (planState.plan ?? null) : null;
  const planError = settled ? (planState.error ?? null) : null;

  const chosen = plan?.chosen ?? null;
  /**
   * 敢拿去派发的那一份：只有**这一组入参**算出来的才算数。
   *
   * 与上面那一份分开，正是因为上面那份重算期间是旧的：拿它去派发就是按旧项目、
   * 旧机器开一条对话，而用户刚刚亲手改掉了那一维。
   */
  const readyPlan = settled ? plan : null;
  const engineCatalog = useEngineCatalog();
  const { profiles, catalog } = engineCatalog;

  /**
   * 开局就连上选中那台机器。
   *
   * 权限档位只能问执行端本人——服务端不掌握任何后端的档位集合，本站也不按
   * backendType 猜（那正是详情页上一轮改掉的东西）。顺带把「这台机器其实连不上」
   * 提前到用户打字之前暴露，而不是等他写完一整句再说。
   *
   * 这条连接随后**就是**派发用的那一条：再开一条等于同一台机器上两条会话连接。
   */
  // 按**机器**寻址（决策 11）：这条对话还不存在，服务端解析不出承载它的机器，
  // 而机器正是用户刚在派发计划里选定的那一台。
  const { client, relayState } = useRelayChannel(
    chosen ? machineTarget(chosen.device_fingerprint) : null,
  );

  /**
   * 执行端报的档位元数据。三态与详情页逐字同义：undefined = 还没问到（控件不摆）、
   * null = 问不出（控件不摆，但写一句「这台机器此刻列不出档位」说明为什么空着）、
   * allowedModes 为空 = 这个后端没有权限门（控件不摆，也不说话）。
   */
  const [permissionModeMeta, setPermissionModeMeta] = useState<
    PermissionModeMeta | null | undefined
  >(undefined);
  /** 用户这一次选的档位；空 = 还没选过，按下面的 effectivePermissionMode 显示。 */
  const [permissionMode, setPermissionMode] = useState("");
  /** 用户这一次选的模型目标；null = 没选过 = 跟随 Agent 绑定。 */
  const [modelTarget, setModelTarget] = useState<ModelTarget | null>(null);
  /** 这个后端支不支持会话级思考力度（执行端自报，openclaw 为假 → 整颗不摆）。 */
  const [supportsReasoningEffort, setSupportsReasoningEffort] = useState(false);
  /**
   * 用户这一次选的思考力度；空 = 跟随引擎配置。草稿态还没有会话行，所以它是**纯
   * 瞬态**的：随第一句一并过线（并由派发在 ack 之后补钉），发出前切走就随草稿消失。
   */
  const [reasoningEffort, setReasoningEffort] = useState("");

  /*
    换了 Agent：模型、力度、权限与换用的引擎配置都是对着上一个 Agent 选的，回到新的
    这一个的默认；上一次没发成的说明也不再成立。手动挑的设备留着，仍能用就还用它。
  */
  const [optionsAgent, setOptionsAgent] = useState(agentSyncId);
  if (optionsAgent !== agentSyncId) {
    setOptionsAgent(agentSyncId);
    setEngineSyncId(null);
    setPermissionModeMeta(undefined);
    setPermissionMode("");
    setModelTarget(null);
    setSupportsReasoningEffort(false);
    setReasoningEffort("");
    setStartFailure(null);
  }

  const probeKey = `${agentSyncId}|${chosen?.device_fingerprint ?? ""}|${chosen?.runtime ?? ""}`;
  useAliveEffect(
    (alive) => {
      if (!client || relayState !== "connected" || !chosen?.runtime) return;
      void client
        .request(rpcMethods.runtimeCapabilities, {
          backendType: chosen.runtime,
        })
        .then((raw) => {
          if (!alive()) return;
          setPermissionModeMeta(decodePermissionModeMeta(raw));
          // 力度那一格在同一份应答的 capabilities 上。
          setSupportsReasoningEffort(decodeReasoningEffortSupport(raw));
        })
        // 报错与解不动是同一件事：这台机器此刻答不出档位。
        .catch(() => {
          if (!alive()) return;
          setPermissionModeMeta(null);
          setSupportsReasoningEffort(false);
        });
      // probeKey 覆盖了 Agent 与 chosen 的两个字段：换 Agent / 机器 / 运行时都要重问。
    },
    [client, relayState, chosen?.runtime, probeKey],
  );

  /**
   * 这次派发用的那份引擎配置（换用的那份，否则成员生效的那份）：模型的绑定值与档位的
   * 账号侧预设都在它上面。
   */
  const engineProfile = useMemo(() => {
    const engine = plan?.engine.sync_id;
    if (!engine) return undefined;
    return profiles.find((b) => b.sync_id === engine);
  }, [profiles, plan]);
  const { providers } = engineCatalog;
  const engineProviderName = useMemo(
    () =>
      engineProfile?.provider_key
        ? providers.find((p) => p.provider_key === engineProfile.provider_key)
            ?.name
        : undefined,
    [engineProfile, providers],
  );

  /**
   * 起手值的归一化用共享包那一份：用户这次选的 → 账号侧那一档的预设 → 执行端报的
   * 默认档，且账号侧那一档必须在这台机器报的集合里才算数。
   *
   * 账号侧压在执行端前面，是因为 claudecode 报的 DefaultMode 是 runtime 能力矩阵
   * 里写死的常量（恒为 acceptEdits），不是「这台机器的偏好」；排在它后面等于管理员
   * 在引擎配置上配的档位永远够不着。而这一档会**显式**随第一句过线，执行端
   * CreatePermissionMode 收到非空值就直接采信，连它自己那条 backend 兜底也跳过 ——
   * 于是会话真的按错的档起手，不只是这一屏显示错。
   */
  const effectivePermissionMode = permissionModeMeta
    ? normalizePermissionMode(
        permissionMode,
        permissionModeMeta.allowedModes,
        permissionModeMeta.defaultMode,
        engineProfile?.config?.defaultPermissionMode,
      )
    : permissionMode;

  /**
   * 新会话「跟随 Agent」实际跑的模型与力度（规格 2026-12-10 决策 3/4）：派发计划已按共享规则
   * 叠好成员覆盖（换用别的引擎配置时则是那份配置本身的值）；保持跟随时首轮不把它们当会话
   * 覆盖发出（发空，由 agentred 按快照解析）。计划还没带这些字段时回落到引擎配置自身。
   */
  const boundProviderKey = plan?.effective_model
    ? (plan.effective_model.provider_key ?? "")
    : engineProfile?.provider_key;
  const boundModelKey = plan?.effective_model
    ? (plan.effective_model.model_key ?? "")
    : engineProfile?.model_key;
  const boundCLIModel = plan?.effective_model
    ? (plan.effective_model.cli_model ?? "")
    : (engineProfile?.config?.defaultModel ?? "");
  const profileReasoningEffort =
    plan?.effective_reasoning_effort ?? engineProfile?.reasoning_effort ?? "";

  /** 两格皆空 = 跟随 Agent 绑定。 */
  const effectiveTarget = modelTarget ?? EMPTY_MODEL_TARGET;
  // 新会话输入框挂图提示认的生效目标：草稿覆盖优先，否则跟随 Agent（成员覆盖 > 引擎配置）。
  const textOnlyModelName = resolveTextOnlyModelName(
    engineCatalog.catalog,
    effectiveTarget.providerKey
      ? effectiveTarget
      : { providerKey: boundProviderKey, modelKey: boundModelKey },
  );

  /**
   * 模型 pill 的 CLI 自带模型段（规格 2026-10-26）。草稿没有会话行，所以不传 persist：
   * 选择只存本地，随第一句过线、由派发在 ack 之后补钉。本地状态按「机器 + 引擎配置」归属，
   * 换了设备或引擎配置就重来 —— 上一台机器的目录里挑的值在这一台上没有意义。
   * 与供应商目标互斥：这边选成了就清掉供应商目标，反之亦然（见 changeModelTarget）。
   */
  const cli = useSessionCLIModel({
    profile: engineProfile,
    boundCLIModel,
    backendType: chosen?.runtime ?? "",
    carrierFp: chosen?.device_fingerprint,
    persisted: {},
    conversationId: probeKey,
    providerPinned: effectiveTarget.providerKey !== "",
    onChosen: () => setModelTarget(null),
  });

  // 这条 onChange 只来自两处：挑了供应商目标（与 CLI 选择互斥），或者「跟随 Agent
  // 绑定」那一项（两格皆空 = 回到跟随）。两者都意味着 CLI 段不再有选择。
  function changeModelTarget(next: ModelTarget) {
    setModelTarget(next);
    cli.clear();
  }

  const selectedProject = useMemo(
    () => projects.find((p) => p.sync_id === projectSyncId) ?? null,
    [projects, projectSyncId],
  );
  const projectName = selectedProject?.name ?? null;
  /**
   * 刚在弹层里「设为项目默认设备」的那一台：写成功后宿主重取项目树之前，这一屏先按它
   * 标「项目默认」（项目树那一份回来时两者一致）。
   */
  const [defaultWritten, setDefaultWritten] = useState<{
    project: string;
    fingerprint: string;
  } | null>(null);
  const projectDefault =
    defaultWritten && defaultWritten.project === projectSyncId
      ? defaultWritten.fingerprint
      : (selectedProject?.default_device_fingerprint ?? "");

  /**
   * 无处可跑时找一份**能跑的**引擎配置（按引擎配置列表顺序第一份），点「这次改用」只改
   * 本会话。答案连同它算给的那一组入参一起存：入参一变就作废，不把上一组的建议摆出来。
   */
  const [alternative, setAlternative] = useState<{
    key: string;
    engine: NewSessionAlternativeEngine;
  } | null>(null);
  const blockedEngine =
    readyPlan && !readyPlan.chosen ? readyPlan.engine.sync_id : "";
  useAliveEffect(
    (alive) => {
      if (!blockedEngine) return;
      void (async () => {
        for (const profile of profiles) {
          if (profile.sync_id === blockedEngine) continue;
          try {
            const next = await fetchDispatchPlan({
              agentSyncId,
              projectSyncId: projectSyncId ?? undefined,
              engineSyncId: profile.sync_id,
            });
            if (!alive()) return;
            if (next.chosen) {
              setAlternative({
                key: planKey,
                engine: {
                  id: profile.sync_id,
                  name: profile.name || next.engine.name,
                  runtime: profile.type ?? next.engine.runtime,
                },
              });
              return;
            }
          } catch {
            // 这一份算不出来就看下一份。
          }
        }
      })();
    },
    [agentSyncId, profiles, blockedEngine, planKey, projectSyncId],
  );
  const alternativeEngine =
    alternative && alternative.key === planKey ? alternative.engine : null;

  /** 共享包设备 chip /「没有设备能跑」的入参：派发计划直接翻过去。 */
  const deviceState: NewSessionPlanState = planError
    ? { kind: "failed" }
    : plan
      ? {
          kind: "ready",
          plan: toNewSessionPlanView(plan, {
            providerName: engineProviderName,
          }),
        }
      : { kind: "loading" };

  const setProjectDefault = projectSyncId
    ? (fingerprint: string) => {
        const target = projectSyncId;
        void updateProject(target, { default_device_fingerprint: fingerprint })
          .then(() => {
            setDefaultWritten({ project: target, fingerprint });
            onProjectsChanged?.();
            // 默认设备排在账号设备顺序之前：重算一次，chosen_by 跟着说「项目默认」。
            setManualDevice(null);
            setPlanAttempt((k) => k + 1);
          })
          .catch(() => {
            // 写不上就不改标记：这一屏仍按项目树那一份说话，不装作已经设好了。
          });
      }
    : undefined;

  const fixDevice = (
    device: NewSessionDeviceView,
    fix: NewSessionDeviceFix,
  ) => {
    switch (fix) {
      case "addPath":
        if (projectSyncId)
          onOpenProjectPaths?.(projectSyncId, device.fingerprint);
        return;
      case "login":
      case "install":
        void nav(devicePagePath(device.fingerprint));
        return;
      case "constraint":
        void nav(`/org/agent/${agentSyncId}`);
        return;
    }
  };

  /** 「只影响这一次」：手动挑的那台作为 ?device= 重算（cwd 只在 chosen 上）。 */
  const deviceProps = {
    state: deviceState,
    agentName: agent?.name ?? "",
    projectName: projectName ?? undefined,
    projectDefault,
    onPickDevice: (fingerprint: string) => {
      setManualDevice(fingerprint);
      focusComposer();
    },
    onSetProjectDefault: setProjectDefault,
    onFix: fixDevice,
    alternative: alternativeEngine,
    onUseAlternative: (id: string) => {
      setManualDevice(null);
      setEngineSyncId(id === agent?.engine?.sync_id ? null : id);
      focusComposer();
    },
    onRetry: () => setPlanAttempt((k) => k + 1),
  };

  /**
   * 模型胶囊顶部的「引擎配置」一节（规格 2026-11-25「会话」）：默认是成员生效的那份，可为
   * 本会话换一份；第一轮发出后这一屏就换成会话详情，那里不再给换。
   */
  const engineSection = useMemo<PickerEngineSection | undefined>(() => {
    const selected = plan?.engine.sync_id;
    if (!selected || profiles.length === 0) return undefined;
    const memberDefault = agent?.engine?.sync_id || undefined;
    return {
      options: profiles.map((b) => ({
        id: b.sync_id,
        name: b.name || b.sync_id,
        runtime: b.type ?? "",
        detail:
          (b.provider_key &&
            providers.find((p) => p.provider_key === b.provider_key)?.name) ||
          undefined,
      })),
      selectedId: selected,
      memberDefaultId: memberDefault,
      onSelect: (id) => {
        setManualDevice(null);
        // 选回成员默认的那份 = 不再换用。
        setEngineSyncId(id === memberDefault ? null : id);
      },
    };
  }, [agent?.engine?.sync_id, profiles, plan?.engine.sync_id, providers]);

  const start = useCallback(
    async (message: string, images?: ChatImageAttachment[]) => {
      // 只贴图不打字同样算「说了一句」:提交键在有图时就是启用的,只认文本的话按
      // 下去一声不吭什么都没发生。会话详情那条路早就是这么判的。
      if (!agent || !readyPlan?.chosen || (!message.trim() && !images?.length))
        return;
      setStarting({ text: message, images });
      setStartFailure(null);
      try {
        const ticket = await ensureRelayTicket();
        const out = await dispatchNewConversation({
          plan: readyPlan,
          message,
          // 贴在这一句上的图与它同属用户这一次说的话,走同一次派发 —— 分两次发的话
          // 图会落成另一条用户消息,而它本来是这一句的一部分。
          images,
          sourceClient: ticket,
          // 开局连上的那条就是派发要用的那条。连接还没到位（刚落定计划的一瞬）
          // 就照旧现开一条：这一句不该为了复用而等。
          client:
            relayState === "connected" ? (client ?? undefined) : undefined,
          // 档位只在这个后端**报出了**非空集合时才带：daemon 在 piagent 那一路把
          // 这个字段当远端 generation token 比对，塞一个真档位会让那一轮被判成
          // stale。闸门放在执行端自报的能力上，加新后端时这里一行都不用改。
          permissionMode:
            permissionModeMeta && permissionModeMeta.allowedModes.length > 0
              ? effectivePermissionMode
              : undefined,
          modelTarget: effectiveTarget,
          // 不 enabled（引擎配置绑了供应商 / 运行时不是 CLI）或已经选了供应商目标时不带：
          // 执行端拒收两者并存的 run。
          cliModel:
            cli.enabled && effectiveTarget.providerKey === ""
              ? cli.choice
              : undefined,
          // 空 = 跟随引擎配置，那本来就是不主张：既不带过线也不去钉。闸门与档位
          // 那一行同一条：**执行端报了这项能力**才带。挑完一档又把引擎配置换成
          // openclaw 时，选过的值还留在 state 里，而 openclaw 的会话上不允许有
          // 力度（entity 层的既有校验）。
          reasoningEffort: supportsReasoningEffort ? reasoningEffort : "",
        });
        // 记在派发**成功之后**：开不起来的那次不算「用过」。
        recordRecentCombo({
          agentId: agent.sync_id,
          projectId: projectSyncId ?? "",
        });
        // 挑的模型同一条规则：它此刻才随会话落库。本站选择器不分执行位置（空串）。
        recordRecentTarget("chat", "", effectiveTarget);
        onStarted(out, agent, hereRef.current);
      } catch (e: unknown) {
        // 人已经离开这一页：没有输入框可还，留作草稿，下次打开还在。
        if (!hereRef.current) {
          void keepUnsentDraft({ text: message, images: images ?? [] });
          return;
        }
        setStartFailure({ error: e, machine: readyPlan.chosen.device_name });
        // 提交那一刻输入框已经被清空，而占位是唯一显示这句话的地方——占位一撤，
        // 用户写的整段话就没了。把它还回输入框：字留在屏幕上、改得动、重发只差
        // 一次回车。SendFailureBubble 立的就是这条规矩。
        //
        // 图与字一起还:草稿这一屏没有转录流,输入框是这条消息唯一的容身处,少还
        // 一样就等于把它丢了,而屏幕上不会有任何东西说这件事。
        composerRef.current?.restoreDraft(message, images ?? []);
        setStarting(null);
      }
    },
    [
      agent,
      projectSyncId,
      cli.choice,
      cli.enabled,
      client,
      effectivePermissionMode,
      effectiveTarget,
      onStarted,
      permissionModeMeta,
      readyPlan,
      reasoningEffort,
      relayState,
      supportsReasoningEffort,
    ],
  );

  /**
   * @ 菜单里的 refId 只需在这一次渲染里稳定且唯一，用清单里的位置 ——
   * 与会话详情那边同一套算法（身份是字符串 sync_id，序列化出去靠 label 表意）。
   */
  const mentionAgents = useMemo(
    () =>
      agents.map((a, i) => ({
        id: i + 1,
        name: a.name,
        avatarColor: a.avatar_color,
      })),
    [agents],
  );

  const empty = !hasDraft && starting === null;
  const onEmptyChangeRef = useRef(onEmptyChange);
  useEffect(() => {
    onEmptyChangeRef.current = onEmptyChange;
  });
  useEffect(() => onEmptyChangeRef.current?.(empty), [empty]);

  const seenFocusToken = useRef(focusToken);
  useEffect(() => {
    if (seenFocusToken.current === focusToken) return;
    seenFocusToken.current = focusToken;
    submitRef.current?.focus();
  }, [focusToken]);

  /**
   * 选择按钮与「模型与权限」画进输入框底栏的这两格（桌面宽度）。走 portal 是为了让它们
   * 留在输入框的表单之外：弹层里按回车不会冒泡成提交，输入框也不用跟着重渲染。
   */
  const [chipSlot, setChipSlot] = useState<HTMLElement | null>(null);
  const [optionsSlot, setOptionsSlot] = useState<HTMLElement | null>(null);
  const leadingSlot = useMemo(
    () => (
      <div
        ref={setChipSlot}
        data-testid="composer-leading-controls"
        // 放不下时让名字截断，发送键永远留在框内。
        className="flex min-w-0 shrink-[999] items-center gap-0.5 [&_button]:min-w-0 [&_button]:shrink"
      />
    ),
    [],
  );
  const trailingSlot = useMemo(
    () => <div ref={setOptionsSlot} className="flex shrink-0 items-center" />,
    [],
  );

  const busy = starting !== null;
  // 交出去的那一段什么都改不了，选择按钮不摆。
  // 选完就把焦点放回输入框，接着写；停在按钮上，再按空格会又打开它。
  const chips = busy ? null : (
    <>
      <BackDismissTrigger>
        <AgentPickerChip
          agents={pickerAgents}
          value={agentSyncId}
          memberIds={
            pickerProjects.find((p) => p.id === selection.projectId)?.memberIds
          }
          state={agents.length > 0 ? "ready" : agentsStatus.state}
          onRetry={agentsStatus.onRetry}
          onConfigure={(id) => void nav(`/org/agent/${id}`)}
          onPick={(agentId) => {
            selection.select({ agentId });
            focusComposer();
          }}
          touch={oneRow}
        />
      </BackDismissTrigger>
      <BackDismissTrigger>
        <ProjectPickerChip
          projects={pickerProjects}
          value={selection.projectId}
          state={projects.length > 0 ? "ready" : projectsStatus.state}
          onRetry={projectsStatus.onRetry}
          onCreate={
            onNewProject &&
            (() =>
              onNewProject((projectId) => {
                selection.selectCreated(projectId);
                setCreatedProject(projectId);
              }))
          }
          onPick={(projectId) => {
            selection.select({ projectId });
            focusComposer();
          }}
          touch={oneRow}
        />
      </BackDismissTrigger>
      {agent && (
        <BackDismissTrigger>
          <NewSessionDeviceChip {...deviceProps} touch={oneRow} />
        </BackDismissTrigger>
      )}
    </>
  );

  const modelPill = resolveProviderPillState({
    boundProviderKey,
    boundModelKey,
    catalog,
    target: effectiveTarget,
  });
  const engineOverride = engineSyncId
    ? (engineProfile?.name ?? plan?.engine.name)
    : undefined;
  /** 这台机器上这个 Agent 的默认档：与它不同才算改过。 */
  const defaultPermissionMode = permissionModeMeta
    ? normalizePermissionMode(
        "",
        permissionModeMeta.allowedModes,
        permissionModeMeta.defaultMode,
        engineProfile?.config?.defaultPermissionMode,
      )
    : "";
  /** 「模型与权限」里的几项；没有选中的机器就没有「哪个后端」这一问，整颗不摆。 */
  const options = [];
  if (chosen) {
    options.push({
      id: "model",
      label: t("chat.newPage.optionModel"),
      value: [
        engineOverride,
        (effectiveTarget.providerKey ? undefined : cli.pillState?.modelLabel) ||
          modelPill.modelLabel ||
          modelPill.providerLabel ||
          chosen.runtime,
      ]
        .filter(Boolean)
        .join(" · "),
      changed:
        !!engineSyncId ||
        effectiveTarget.providerKey !== "" ||
        cli.choice.mode !== "",
      control: (
        <SessionModelControl
          backendType={chosen.runtime}
          catalog={catalog}
          engineSection={engineSection}
          boundProviderKey={boundProviderKey}
          boundModelKey={boundModelKey}
          target={effectiveTarget}
          onChange={changeModelTarget}
          cliModels={cli.cliModels}
          cliPillState={effectiveTarget.providerKey ? undefined : cli.pillState}
          cliBound={{
            resolutionLabel: cli.boundResolutionLabel,
            modelId: cli.boundModelId,
          }}
          deviceLabel={chosen.device_name}
        />
      ),
    });
    if (supportsReasoningEffort) {
      options.push({
        id: "reasoning",
        label: t("chat.newPage.optionReasoning"),
        value: reasoningEffort,
        changed: reasoningEffort !== "",
        control: (
          <SessionReasoningEffortControl
            value={reasoningEffort}
            backendValue={profileReasoningEffort}
            onChange={setReasoningEffort}
          />
        ),
      });
    }
    if (permissionModeMeta === null) {
      // 问不出档位：说明为什么这里空着，不冒充「没有权限门」。
      options.push({
        id: "permission",
        label: t("chat.newPage.optionPermission"),
        value: "",
        changed: false,
        control: (
          <span
            data-testid="composer-permission-slot"
            className="text-2xs text-muted-foreground"
          >
            {t("session.composerControls.permissionUnavailable")}
          </span>
        ),
      });
    } else if (permissionModeMeta && permissionModeMeta.allowedModes.length) {
      options.push({
        id: "permission",
        label: t("chat.newPage.optionPermission"),
        value: (
          PERMISSION_MODE_META_UI[effectivePermissionMode] ??
          fallbackPermissionModeMetaUI(effectivePermissionMode)
        ).label,
        changed: effectivePermissionMode !== defaultPermissionMode,
        control: (
          <span data-testid="composer-permission-slot">
            <PermissionModePill
              mode={effectivePermissionMode}
              modes={permissionModeMeta.order}
              onSelect={setPermissionMode}
              runtimeKey={chosen.runtime}
              // 这条对话还没启动过：bypass 锁死规则的另一半在这里恒为假。
              hasActiveSession={false}
            />
          </span>
        ),
      });
    }
  }
  const optionsButton = busy ? null : (
    <BackDismissTrigger>
      <ComposerOptionsButton items={options} touch={oneRow} />
    </BackDismissTrigger>
  );

  const recents = (
    <RecentComboChips
      layout={oneRow ? "rows" : "chips"}
      combos={selection.recents}
      agents={pickerAgents}
      projects={pickerProjects}
      selected={selection}
      onPick={(combo) => {
        selection.select(combo);
        focusComposer();
      }}
    />
  );

  /** 「可能已经开始了」的出路：到列表里按这个 Agent 找那条对话。 */
  const onCheckList = () =>
    void nav(
      `/chat?${new URLSearchParams({ axis: "agent", agent: agentSyncId })}`,
      // 手机上这一页就是历史里的一格：换掉它，返回不会又回到这里。
      { replace: oneRow },
    );

  const noAgents = agents.length === 0 && agentsStatus.state === "ready";
  /*
    交出去之后的标题就是那句话本身：派发送过线的、账号里落库的、落地后详情显示的都是
    deriveTitle 算的这一个值，换成真详情时一个字都不动。只贴图时没有第一句话可派生。
  */
  const startedTitle = starting?.text.trim()
    ? deriveTitle(starting.text)
    : t("chat.newSessionTitle", { name: agent?.name ?? "" });

  let header: ReactNode = null;
  if (oneRow && !inline) {
    header = (
      <div
        data-testid="draft-header"
        // 与落地后的手机对话页头同高（52px）、同色、同一枚 ‹：换成真对话时页头不跳。
        className="flex h-[52px] shrink-0 items-center gap-1 bg-sheet px-5"
      >
        {onBack && (
          <button
            type="button"
            aria-label={t("chat.back")}
            className={cn(
              "flex size-11 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-accent",
              PHONE_HEADER_EDGE_CLASS.start,
            )}
            onClick={onBack}
          >
            <ChevronLeft aria-hidden="true" className="size-5" />
          </button>
        )}
        <h1 className="min-w-0 truncate text-prose font-semibold">
          {starting ? startedTitle : t("chat.draftTitle")}
        </h1>
      </div>
    );
  } else if (starting && !inline) {
    // 与会话详情同一副顶带（共享包的 SessionHeaderBand）：落地时转录不上跳。
    header = (
      <SessionHeaderBand
        testId="draft-header"
        metaTestId="draft-header-meta"
        className="px-5"
        title={startedTitle}
        meta={startedMeta(agent, projectName)}
      />
    );
  }

  return (
    <div
      ref={rootRef}
      data-testid="draft-session"
      // 重算期间摆的还是上一份计划：读屏据此不把它当定论。
      aria-busy={(agentSyncId !== "" && !settled) || undefined}
      // 不自涂底色：与落地后的会话详情同一张纸——壳给的内容页（规格 2026-10-15）。
      className={cn(
        "flex min-h-0 flex-col",
        !inline && "h-full",
        !inline && !oneRow && !starting && "overflow-y-auto",
      )}
    >
      {header}
      {starting && agent ? (
        <DraftPending
          agent={agent}
          text={starting.text}
          images={starting.images}
        />
      ) : inline ? null : oneRow ? (
        <div className="flex min-h-0 flex-1 flex-col justify-end overflow-y-auto px-2 pb-3">
          {!noAgents && recents}
        </div>
      ) : (
        // 离顶的距离是定值、不居中：下方的内容收起或出现时，正在写的输入框不挪。
        <h1 className="shrink-0 px-7 pt-[16vh] pb-5 text-center text-2xl font-semibold">
          {t("chat.newPage.heading")}
        </h1>
      )}

      {/* 输入框恒在这个位置：从写到发出、换 Agent，它都不重挂。 */}
      <div
        className={cn(
          "shrink-0",
          !inline && (oneRow ? "px-3 pb-3" : "px-7"),
          !inline && !oneRow && starting && "px-5 py-3",
        )}
      >
        <div
          className={cn(
            "mx-auto flex w-full flex-col gap-2.5",
            !inline && (starting ? "max-w-measure" : "max-w-2xl"),
          )}
        >
          {noAgents ? (
            <NoAgents touch={oneRow} />
          ) : (
            <>
              {oneRow && !starting ? (
                <div
                  data-testid="draft-chips"
                  className="-mx-3 flex items-center gap-2 overflow-x-auto px-3 scrollbar-none"
                >
                  {chips}
                  {optionsButton}
                </div>
              ) : null}
              {!oneRow && chipSlot ? createPortal(chips, chipSlot) : null}
              {!oneRow && optionsSlot
                ? createPortal(optionsButton, optionsSlot)
                : null}
              {/* 与会话详情**同一个**输入框组件：第一句和第二句是同一件事。backendType
                  来自挑中的那一档：斜杠命令菜单按它过滤。 */}
              {composerModule && (
                <composerModule.default
                  backendType={chosen?.runtime}
                  // Skill 补全按这次挑出来的那台机器问，换一台就重问。
                  agentSyncId={plan?.agent_sync_id}
                  targetFingerprint={chosen?.device_fingerprint}
                  cwd={chosen?.cwd}
                  agents={mentionAgents}
                  composerHandleRef={composerRef}
                  submitHandleRef={submitRef}
                  // 新对话草稿全账号一份：退出、重载都不丢，发出或清空才清除。
                  draftKey={NEW_CONVERSATION_DRAFT_KEY}
                  onDraftChange={onDraftChange}
                  // 手机用触屏档（回车换行、空时胶囊），与对话页同一个输入框形态。
                  touch={oneRow}
                  disabled={busy}
                  sending={busy}
                  // 只认**这一组入参**算出来的计划：没选定、没有设备能跑、还在重算时
                  // 都能写、不能发。
                  sendBlocked={!readyPlan?.chosen}
                  leadingSlot={oneRow ? null : leadingSlot}
                  trailingSlot={oneRow ? null : trailingSlot}
                  textOnlyModelName={textOnlyModelName}
                  onSubmit={(text, images) => void start(text, images)}
                  feedback={
                    startFailure ? (
                      <div
                        role="alert"
                        className="flex flex-wrap items-center gap-2 px-3.5 py-1.5 text-xs text-destructive-text"
                      >
                        {startFailure.error instanceof DispatchTimeoutError ? (
                          // 派发等应答超时：那条对话可能已经在那台机器上开了。不给「重试」
                          // （重发会铸新编号，一条变两条），引导去列表看；字已还回输入框，
                          // 看过之后要重发仍是用户自己按发送。
                          <>
                            <span className="min-w-0">
                              {t("chat.startMaybeStarted")}
                            </span>
                            <span className="flex-1" />
                            <Button
                              size="xs"
                              variant="outline"
                              className={oneRow ? "min-h-11 px-4" : undefined}
                              onClick={onCheckList}
                            >
                              {t("chat.startMaybeStartedAction")}
                            </Button>
                          </>
                        ) : (
                          <FailureNotice
                            failure={describeFailure(startFailure.error, {
                              t,
                              what: t("chat.startFailedWhat", {
                                machine: startFailure.machine,
                              }),
                              machine: startFailure.machine,
                            })}
                            // 计划重算期间这一条还交不出去，按钮先停着。
                            retryDisabled={!readyPlan?.chosen}
                            onRetry={() => submitRef.current?.submit()}
                          />
                        )}
                      </div>
                    ) : undefined
                  }
                />
              )}
              {planError ? (
                // 取不到计划：这条 effect 只在入参变化时重跑，重试是唯一的就地出路。
                <Alert variant="destructive" data-testid="draft-plan-failed">
                  <AlertDescription className="flex min-w-0 flex-wrap items-center gap-3">
                    <FailureNotice
                      failure={describeFailure(planError, {
                        t,
                        what: t("chat.planFailedWhat"),
                      })}
                      onRetry={() => setPlanAttempt((k) => k + 1)}
                    />
                  </AlertDescription>
                </Alert>
              ) : (
                <>
                  <NewSessionDeviceProblem {...deviceProps} touch={oneRow} />
                  {agent && plan && !chosen && plan.devices.length === 0 ? (
                    <MissingStepLink agent={agent} touch={oneRow} />
                  ) : null}
                </>
              )}
              {!inline && !oneRow && !starting ? recents : null}
            </>
          )}
        </div>
      </div>

      {below ? (
        // 收起时只藏不拆：待处理卡片上写了一半的回复、展开的那一件都还在。
        <div hidden={!empty} className="shrink-0 px-7 pt-8 pb-10">
          <div className="mx-auto w-full max-w-2xl">{below(empty)}</div>
        </div>
      ) : null}
    </div>
  );
}

/** 没发出去的那一句放回新对话草稿；这期间又写了别的就不盖掉。 */
async function keepUnsentDraft(draft: Draft): Promise<void> {
  if (await draftStore.get(NEW_CONVERSATION_DRAFT_KEY)) return;
  await draftStore.put(NEW_CONVERSATION_DRAFT_KEY, draft);
}

/** 包住一颗自己管开关的选择按钮：手机上弹层开着时系统返回先关它（D1）。 */
function BackDismissTrigger({ children }: { children: ReactNode }) {
  const [root, setRoot] = useState<HTMLElement | null>(null);
  useTriggerBackDismiss(root, null);
  return (
    <span ref={setRoot} className="contents">
      {children}
    </span>
  );
}

/**
 * 焦点此刻是不是正被人用着。打开这一页的那个菜单（项目组的 ＋）自己还留着焦点，不算。
 */
function focusIsTaken(focusAtOpen: Element | null): boolean {
  const active = document.activeElement;
  if (active?.closest("input, textarea, [contenteditable='true']")) return true;
  return (
    active !== focusAtOpen &&
    !!active?.closest("[role='dialog'], [role='menu'], [role='listbox']")
  );
}

/** 派发计划一台设备都没列出来，就没有逐台的修复：给它缺的那一步的去处。 */
function MissingStepLink({
  agent,
  touch,
}: {
  agent: NewConvAgent;
  touch: boolean;
}) {
  const { t } = useTranslation();
  const { t: tUi } = useUiTranslation();
  const [to, label] = canPickAgent(agent)
    ? ["/devices", t("chat.addDevice")]
    : [`/org/agent/${agent.sync_id}`, tUi("newConversation.agent.configure")];
  return (
    <Button asChild variant="outline" size="xs" touch={touch} className="w-fit">
      <Link to={to}>{label}</Link>
    </Button>
  );
}

/** 账号里一个 Agent 都没有：没有可以交代的对象，给去处而不是一个发不出去的输入框。 */
function NoAgents({ touch }: { touch: boolean }) {
  const { t } = useTranslation();
  return (
    <EmptyState
      icon={Bot}
      testId="draft-no-agents"
      title={t("chat.noAgentsTitle")}
      body={t("chat.noAgentsBody")}
      action={
        <Button
          asChild
          size={touch ? "lg" : "sm"}
          className={touch ? "h-11" : undefined}
        >
          <Link to="/devices">{t("chat.noAgentsAction")}</Link>
        </Button>
      }
    />
  );
}

/** 交出去之后顶带的 meta 行：与详情那条同序（Agent → 项目），状态点已经转绿。 */
function startedMeta(
  agent: NewConvAgent | undefined,
  projectName: string | null,
): SessionHeaderMetaPart[] {
  if (!agent) return [];
  const parts: SessionHeaderMetaPart[] = [
    {
      key: "agent",
      node: (
        <span
          data-testid="draft-header-status"
          className="inline-flex shrink-0 items-center gap-1.5"
        >
          <SessionHeaderAgentMark
            name={agent.name}
            color={agent.avatar_color}
            iconKey={agent.avatar_icon}
            status={toAgentStatus({ lifecycleState: "running" })}
            badgeTestId="draft-header-status-badge"
          />
          {agent.name}
        </span>
      ),
    },
  ];
  if (projectName) {
    parts.push({
      key: "project",
      // 与详情那条同一个断点。
      hideAt: "@max-[420px]/header:hidden",
      shrink: true,
      node: <span className="truncate">{projectName}</span>,
    });
  }
  return parts;
}

/**
 * 草稿这条对话在转录上下文里的号：这条对话还没有号（号由执行端在 `runtime.run`
 * 里定），而包只拿它当渲染上下文的键。编一个假号才是骗人。
 */
const DraftSessionId = 0;

/**
 * 派发在飞的那一段：**这条对话已经开始了**的样子。
 *
 * 与桌面端 `doSend` 同时插入 user + assistant 占位是同一件事，而且落的是同一批
 * 组件 —— 转录用 `Transcript`，三点用它的 `pendingAssistant`。所以派发一成功、
 * 右栏就地换成真会话详情时，用户刚说的那句话与三点是**接着**长下去的，不是从
 * 另一个形态跳过去的。
 *
 * 此前这里是空态原样留着、底下补一行小字「正在开始…」：输入框在提交那一刻已被
 * 清空，屏幕上一个字都没有他刚说的话。
 */
function DraftPending({
  agent,
  text,
  images,
}: {
  agent: NewConvAgent;
  text: string;
  images?: ChatImageAttachment[];
}) {
  // 与右栏换成详情之后摆的那一条**同一个构造**：交接就发生在这两者之间，形不一致
  // 的话用户刚说完话就看见自己的气泡跳一下。图一并摆上：只贴图那一档若不摆，这一
  // 屏就是一个空气泡加三个点，看着像发了个寂寞。
  const messages = useMemo<TranscriptMessage[]>(
    () => [pendingUserMessage(text, DraftSessionId, images)],
    [text, images],
  );
  return (
    <div
      data-testid="draft-pending"
      className="min-h-0 flex-1 overflow-y-auto px-5 py-4"
    >
      <div className="mx-auto w-full max-w-measure">
        <Transcript
          messages={messages}
          sessionId={DraftSessionId}
          agentName={agent.name}
          agentAvatar={
            <AgentAvatar
              name={agent.name}
              color={agent.avatar_color}
              iconKey={agent.avatar_icon}
              className={MESSAGE_AVATAR_CLASS}
            />
          }
          streaming
          pendingAssistant
        />
      </div>
    </div>
  );
}

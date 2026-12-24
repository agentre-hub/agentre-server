import { type SessionSummary } from "@agentre-hub/agentre-wire";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { ScopeTab } from "@agentre-hub/agentre-ui";
import {
  useLocation,
  useNavigate,
  useNavigationType,
  useParams,
  useSearchParams,
} from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Plus } from "lucide-react";

import {
  Button,
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
  ResizableSidebar,
  SessionLifecycle,
  SessionRowSkeleton,
  useUiTranslation,
} from "@agentre-hub/agentre-ui";
import AppShell from "@/components/AppShell";
import DeleteSessionDialog from "@/components/session/DeleteSessionDialog";
import { DraftSession } from "@/components/session/newconv/DraftSession";
import type { DraftEntry } from "@/components/session/newconv/useDraftSelection";
import type {
  NewConvAgent,
  NewConvProject,
} from "@/components/session/newconv/types";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { backDismissLayerOf, useBackDismiss } from "@/hooks/use-back-dismiss";
import { useMe } from "@/hooks/use-me";
import { useRetryOnRecovery } from "@/hooks/use-retry-on-recovery";
import {
  deviceDisplayName,
  deviceRoster,
  runsSessions,
  type DeviceItem,
} from "@/lib/devices";
import type { DispatchedSession } from "@/lib/dispatch";
import { conversationDraftKey, DraftKeyContext } from "@/lib/drafts";
import { useKeptState } from "@/lib/keptState";
import ResolvedSessionDetail, {
  type SessionDetailSeed,
} from "@/components/session/ResolvedSessionDetail";
import { useIsMobile } from "@/components/use-is-mobile";
import {
  useAccountChannel,
  useAccountChannelState,
} from "@/hooks/use-account-channel";
import {
  UNREACHABLE_AFTER_MS,
  useDelayedFlag,
} from "@/components/session/SessionConnectionIndicator";
import {
  AccountChannelDevicePresence,
  AccountChannelSyncVersion,
} from "@/lib/accountChannel";
import { agentRoster } from "@/lib/agents";
import { useLiveTurns } from "@/lib/liveSessions";
import { projectRoster, type ProjectNode as ApiProject } from "@/lib/projects";
import {
  buildGroupTotals,
  buildMachineRows,
  buildView,
  findSelectedKey,
  overlayLiveRow,
  toMachineRow,
  toMachineRows,
  toMirrorRow,
  type MirroredSession,
  type MirrorIndexRow,
} from "@/pages/chat/chatRows";
import {
  ChatIndexPanel,
  ChatSearchField,
  IndexBanners,
  indexSettled,
} from "@/pages/chat/ChatIndexPanel";
import {
  PhoneChatIndex,
  type PhoneSubtitle,
} from "@/pages/chat/PhoneChatIndex";
import { PhoneScopeSheet } from "@/pages/chat/PhoneScopeSheet";
import {
  buildScopeAgentGroups,
  buildScopeMachines,
  buildScopeProjects,
  buildScopeUnassigned,
  machineScopeLabel,
  phoneScopeOf,
  scopeValueOf,
  tallyRows,
} from "@/pages/chat/phoneScopeLists";
import { IdleAttention } from "@/pages/chat/IdleAttention";
import {
  countPhoneRows,
  dataFilterOf,
  narrowPhoneRows,
  type PhoneCounts,
  type PhoneFilter,
} from "@/pages/chat/phoneRows";
import {
  phoneDataAxis,
  phoneScopeKey,
  phoneServerScope,
  readMachineScope,
  readPhoneScope,
  withPhoneScope,
  type PhoneScope,
} from "@/pages/chat/phoneScope";
import { stopRowTurn } from "@/pages/chat/stopRowTurn";
import { useOfflineSince } from "@/pages/chat/useOfflineSince";
import { ProjectDialogs } from "@/pages/chat/ProjectDialogs";
import { useMachineReachability } from "@/pages/chat/useMachineReachability";
import { useProjectManagement } from "@/pages/chat/useProjectManagement";
import { useSessionIndex } from "@/pages/chat/useSessionIndex";
import {
  sessionPathTargetOf,
  type SessionPathTarget,
} from "@/components/session/SessionIndex";
import { INDEX_AXES, type IndexAxis } from "@/lib/sessionAxes";
import {
  chatIndexAddress,
  readDeviceParam,
  sessionAddress,
} from "@/lib/sessionAddress";

/**
 * 「对话」页 = 这一端**唯一**的会话索引（规格 2026-08-17 决策 1），行来自账号镜像
 * （规格 2026-08-18 决策 9）。
 *
 * 范围就是**账号里保存过的对话**：从 web 发起的（发起即保存）与用户显式保存的。
 * 它们的摘要（标题 / 状态 / Agent 与项目归属 / 最后活动时间）住在 server 上，
 * 因此这一页一个请求就列得出来——不再逐台机器经中继实时解析、不再有「关注名单
 * 只有指向」那条链路，首屏也不等中继。项目归属由服务端就地判定（决策 12），
 * 浏览器不再上送 (机器指纹, cwd) 探针，响应里一条路径都没有（R19）。
 *
 * 机器离线只是行上的一个状态（第二行末尾的「离线」，决策 10）：本体在 server 上，
 * 读它跟机器在不在没关系，所以不再有「暂时看不到」那一类灰行。
 *
 * 机器轴**选中一台在线机器**时，索引额外列出那台机器上有、账号里还没保存的对话
 * （决策 11）：那要问机器本身，因此只有这一档才连中继。行尾是「保存」——这是
 * 「发现一条对话并把它收进账号」唯一的去处，也是 `/devices/:id/sessions` 重定向
 * 过来之后要落在的形态。
 */
/** 轴与范围都在 URL 上：设备下钻靠它重定向，链接也因此可分享。 */
function readAxis(raw: string | null): IndexAxis {
  return INDEX_AXES.includes(raw as IndexAxis) ? (raw as IndexAxis) : "project";
}

/**
 * 刚从草稿页派发出去那一刻这一屏知道得比详情早的那几样（规格 2026-09-17-chat-session-url
 * 「Desktop」：这些种子不进地址，刷新后按正常路径重新获取）。
 *
 * 标题、刚说的那句话、挑的 Agent、没钉住的模型 / 力度说明、轮次开始的时刻，以及承载
 * 它的机器——那条对话此刻还不在索引里，不带机器的话右栏要先绕一趟认领才连得上。
 */
interface DraftSeed {
  conversationId: string;
  deviceId: number;
  peerFingerprint?: string;
  title?: string;
  userText?: string;
  agent: NewConvAgent;
  modelNote?: string;
  effortNote?: string;
  turnStartedAt: number;
}

/** 手机上「新对话」整屏页是历史里的一格，由这一格的 state 说它开着、是怎么来的。 */
const COMPOSE_STATE_KEY = "agentreCompose";
/** `pushed` = 站内点进来的，返回就退一格；`direct` = 直接打开的链接，没有来处。 */
type ComposeOrigin = "pushed" | "direct";

function composeState(origin: ComposeOrigin) {
  return { [COMPOSE_STATE_KEY]: origin };
}

function composeOriginOf(state: unknown): ComposeOrigin | null {
  if (typeof state !== "object" || state === null) return null;
  const v = (state as Record<string, unknown>)[COMPOSE_STATE_KEY];
  return v === "pushed" || v === "direct" ? v : null;
}

/** 没有指定 Agent 与项目的入口。 */
const PLAIN_ENTRY: DraftEntry = {};

/**
 * 这个账号**第一次**保存时的说明（规格「隐私与承诺的变更」）。
 *
 * 「保存」这个动作同时是同意的表达：它把整条对话的内容存到 server 上。这件事得
 * 让用户看得懂，而不是藏在一个图标里，所以第一次按下它时先把发生了什么说完整。
 * 判据是「账号里一条都还没保存过」——那正是「还没同意过」这件事在数据上的形态，
 * 不另存一个本地标记（换台电脑、换个浏览器就说不出话了）。
 */
export function FirstSaveDialog({
  open,
  onOpenChange,
  onConfirm,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onConfirm: () => void;
}) {
  const { t } = useTranslation();
  // 手机上是浮层：系统返回先关它、停在原页（D1）。
  useBackDismiss(open, () => onOpenChange(false));
  return (
    <DialogShell open={open} onOpenChange={onOpenChange} size="md">
      <DialogShellHeader
        title={t("sessionIndex.save.title")}
        onClose={() => onOpenChange(false)}
      />
      <DialogShellBody className="space-y-3">
        <p className="text-aux leading-relaxed text-foreground">
          {t("sessionIndex.save.body")}
        </p>
        <ul className="list-disc space-y-1 pl-5 text-[12.5px] text-muted-foreground">
          <li>{t("sessionIndex.save.point1")}</li>
          <li>{t("sessionIndex.save.point2")}</li>
          <li>{t("sessionIndex.save.point3")}</li>
        </ul>
      </DialogShellBody>
      <DialogShellFooter>
        <Button variant="outline" size="sm" onClick={() => onOpenChange(false)}>
          {t("chat.cancel")}
        </Button>
        <DialogShellSubmit
          size="sm"
          data-testid="first-save-confirm"
          onClick={onConfirm}
        >
          {t("sessionIndex.save.confirm")}
        </DialogShellSubmit>
      </DialogShellFooter>
    </DialogShell>
  );
}

export default function Chat() {
  const { t, i18n } = useTranslation();
  // 「随手对话」这个名字归共享包（索引的组头、范围清单用的是同一句）。
  const { t: uiT } = useUiTranslation();
  const nav = useNavigate();
  const isMobile = useIsMobile();
  const [searchParams, setSearchParams] = useSearchParams();
  /**
   * 右栏（移动端是整屏）开着哪一条，真源是**地址**（规格 2026-09-17-chat-session-url
   * 决策 5）：`/chat/:conversationId`，未保存的会话再带 `?device=`。刷新、新标签、
   * 后退前进因此都回到同一条，而不必另记一份组件状态再去和地址对齐。
   */
  const { conversationId: routeConversationId } = useParams<{
    conversationId?: string;
  }>();
  const openConversationId = routeConversationId ?? null;
  const location = useLocation();
  const navigationType = useNavigationType();
  const deviceParam = readDeviceParam(searchParams);
  /**
   * 异步回调里要的是**此刻**的地址，不是回调造出来那一刻的：保存 / 删除的应答回来时
   * 用户可能已经点去了别的会话，拿闭包里那份旧地址会把人拽回去。提交之后同步。
   */
  const locationRef = useRef({
    conversationId: openConversationId,
    search: location.search,
    deviceParam,
    layer: backDismissLayerOf(location.state),
  });
  useEffect(() => {
    locationRef.current = {
      conversationId: openConversationId,
      search: location.search,
      deviceParam,
      layer: backDismissLayerOf(location.state),
    };
  });

  /**
   * 手机上没有轴选择器：地址上那几格读作整页范围（全部 / 一个 Agent / 机器），取数
   * 的轴由范围定（规格 2026-11-05「首页」）。桌面照旧按地址上的轴。
   */
  const phoneScope = useMemo(
    () => readPhoneScope(searchParams),
    [searchParams],
  );
  const axis = isMobile
    ? phoneDataAxis(phoneScope)
    : readAxis(searchParams.get("axis"));
  const machineScope = readMachineScope(searchParams.get("machine"));

  /**
   * 筛选胶囊。手机多一档「需要你」，端点不认它：向端点要的是 `dataFilter`，「需要你」
   * 「进行中」再在本地按状态收窄（见 phoneRows）。桌面只会落在端点认的三档里。
   */
  const [filter, setFilter] = useKeptState<PhoneFilter>(
    // 手机上切到别的页再回来，筛选还在；桌面每次进来从「全部」开始。
    isMobile ? "chat.filter" : null,
    () => "all",
  );
  const dataFilter = dataFilterOf(filter);
  const [devices, setDevices] = useState<DeviceItem[]>([]);
  const [agents, setAgents] = useState<
    (NewConvAgent & { department_name?: string })[]
  >([]);
  /**
   * Agent 清单**问过了**没有。空数组是它的初值，而新建对话页把空清单读作「账号里
   * 一个 Agent 都没有」。问过了没有得自己记一格，清单本身答不了。
   */
  const [agentsSettled, setAgentsSettled] = useState(false);
  /** Agent / 项目名单最近一次读失败的原值（成功即清）。空清单配上它不说「还没有…」（G1）。 */
  const [agentsLoadError, setAgentsLoadError] = useState<unknown>(null);
  const [projectsLoadError, setProjectsLoadError] = useState<unknown>(null);
  const [projects, setProjects] = useState<ApiProject[]>([]);
  /** 项目树**问过了**没有。理由与 `agentsSettled` 同：空清单说不出自己是哪一种空。 */
  const [projectsSettled, setProjectsSettled] = useState(false);
  /**
   * 设备名单有没有一份可信的答案（网络取回过，或从本机存储读回过）。没有时机器数
   * 写「—」而不是 0 / 0（W25）：空数组说不出是「没有机器」还是「还不知道」。
   */
  const [devicesKnown, setDevicesKnown] = useState(false);
  /** 手上的设备名单是本机存储里上次的那一份，网络的还没到（决策 A5：在线点置灰）。 */
  const [devicesFromStore, setDevicesFromStore] = useState(false);
  /** 这一次的名单取数失败了：本地的旧样子不再「同步中」。 */
  const [rostersFailed, setRostersFailed] = useState(false);
  /**
   * 新建对话页（规格 2026-12-23「新建对话」）。桌面宽度没有选中对话时右栏就是它；
   * 手机上它是整屏的一页、历史里的一格，系统返回与页头 ‹ 都回到打开它的地方。
   *
   * 它**不落进会话列表**：还不是一条会话，派发成功之后重取索引才出现那一行。
   */
  const [draftEntry, setDraftEntry] = useState<DraftEntry>(PLAIN_ENTRY);
  const [draftFocus, setDraftFocus] = useState(0);
  const composeParam = searchParams.get("compose") === "1";
  const composeOrigin = composeOriginOf(location.state);
  const phoneCompose =
    isMobile &&
    (composeParam || (openConversationId === null && composeOrigin !== null));
  /**
   * 派发种子留在这一页的内存里、不进历史记录：浏览器刷新会保留 history.state，放在那里
   * 的话刷新之后还拿着派发那一刻的机器去连，绕过按地址认领（规格决策 4）。
   */
  const [draftSeed, setDraftSeed] = useState<DraftSeed | null>(null);
  /**
   * 地址换到另一条会话（点行、后退前进、派发落地）：上一次从分组「+」带来的选择与
   * 别的会话的派发种子都不再作数。
   */
  const [lastOpenId, setLastOpenId] = useState(openConversationId);
  if (lastOpenId !== openConversationId) {
    setLastOpenId(openConversationId);
    if (openConversationId !== null) setDraftEntry(PLAIN_ENTRY);
    if (draftSeed && draftSeed.conversationId !== openConversationId) {
      setDraftSeed(null);
    }
  }
  /**
   * 这一页（pathname + search）是怎么来的、上一页是哪：删除对话后要知道「退一步」是不是
   * 恰好回到列表。只在页换了时前进——浮层的记号（同地址、只换 state）不算一页。
   */
  const trailRef = useRef({
    cur: location,
    prev: null as typeof location | null,
    type: navigationType,
  });
  useEffect(() => {
    const trail = trailRef.current;
    if (
      trail.cur.pathname === location.pathname &&
      trail.cur.search === location.search
    ) {
      return;
    }
    trailRef.current = {
      cur: location,
      prev: trail.cur,
      type: navigationType,
    };
  }, [location, navigationType]);
  /**
   * 离开当前开着的会话，回到不开任何会话的 `/chat`（范围参数留着）。
   *
   * 用 replace：这是系统替用户离开，不是用户想退回去的一格——后退回一条已删除的
   * 会话、或刚被「新对话」接管的那一条都没有意义（规格决策 7）。
   */
  const leaveSession = useCallback(() => {
    const current = locationRef.current;
    if (!current.conversationId) return;
    void nav(chatIndexAddress(current.search), { replace: true });
  }, [nav]);
  /**
   * 打开新建对话页。开着的那条会话一并离开，否则左栏还标着它，看上去像是正往那条
   * 对话里写。桌面宽度已经在这一页时只把焦点放回输入框。
   */
  const openCompose = useCallback(() => {
    if (isMobile) {
      void nav(chatIndexAddress(locationRef.current.search), {
        state: composeState("pushed"),
      });
      return;
    }
    leaveSession();
    setDraftFocus((n) => n + 1);
  }, [isMobile, leaveSession, nav]);
  /** 分组上的「+」：已知的 Agent 或项目带进去。 */
  const openComposeWith = useCallback(
    (entry: DraftEntry) => {
      setDraftEntry(entry);
      openCompose();
    },
    [openCompose],
  );
  /** 删掉一条之后：右栏归这一页管，因此这一步借给索引数据层。 */
  const onSessionDeleted = useCallback(
    (row: MirrorIndexRow) => {
      // 右栏正开着这一条时一并收起：它已经不存在了，留在那里等于让用户对着一份
      // 已经删掉的转录继续读。身份就是 conversation_id，与行的键同一个值。
      if (locationRef.current.conversationId === row.conversationId) {
        // 手机上这条是从同一份列表点进来的（push 的一格）：退回那一格，历史里不留
        // 「列表、列表」两份重复项（D3、I14）。深链打开、或上一格不是这份列表时
        // 仍用 replace。浮层记号压在上面时 -1 只会退掉记号，同样走 replace。
        const trail = trailRef.current;
        const current = locationRef.current;
        if (
          isMobile &&
          current.layer === 0 &&
          trail.type === "PUSH" &&
          trail.prev?.pathname === "/chat" &&
          chatIndexAddress(trail.prev.search) ===
            chatIndexAddress(current.search)
        ) {
          void nav(-1);
        } else {
          leaveSession();
        }
      }
    },
    [isMobile, leaveSession, nav],
  );
  /**
   * 右栏正开着的那条写进了账号：`?device=` 只是未保存会话的寻址兜底，从此由账号那一行
   * 认承载机器，地址原地去掉它（replace，右栏不重挂）。
   */
  const onSessionSaved = useCallback(
    (conversationId: string) => {
      const current = locationRef.current;
      if (
        current.conversationId !== conversationId ||
        current.deviceParam === null
      ) {
        return;
      }
      void nav(sessionAddress(conversationId, {}, current.search), {
        replace: true,
      });
    },
    [nav],
  );
  /**
   * 索引的数据层整族住在 useSessionIndex 里：取数、分页、计数，以及保存 / 删除那两个
   * 乐观动作。轴与筛选是**范围**、因此借给它；删掉之后右栏怎么收由这一页说了算。
   */
  const sessionIndex = useSessionIndex({
    axis,
    devices,
    filter: dataFilter,
    scope: isMobile ? phoneServerScope(phoneScope) : undefined,
    onDeleted: onSessionDeleted,
    onSaved: onSessionSaved,
    overlayLayer: backDismissLayerOf(location.state),
  });
  // 这两个（连同下面 reach 的 forgetResolved）单独拎出来：整个 hook 结果每次渲染都是
  // 新对象，把它整个钉进依赖数组会让下面几个 useCallback 每渲染换一次引用，索引里的
  // 行因此整片重造（见 ChatIndexPanel 的 sessionPath 那一段）。它们本身是 useCallback，稳定。
  const { refetch, fetchGroupPage, markRead, reportUnsavedOnStart } =
    sessionIndex;
  /**
   * 从别处进来的「新建对话」（会话详情的「机器离线」横幅、应用页）。走 URL 而不是
   * 回调：那些地方离这一页隔着好几层。
   *
   * 参数进来就消掉：它说的是「刚才要新建」这件一次性的事，不是页面此刻的范围。手机上
   * 换成历史 state 里的一格，连同它是不是站内点进来的——返回据此知道有没有来处。
   */
  useEffect(() => {
    if (!composeParam) return;
    void nav(chatIndexAddress(searchParams), {
      replace: true,
      state: composeState(navigationType === "PUSH" ? "pushed" : "direct"),
    });
  }, [composeParam, searchParams, nav, navigationType]);
  /**
   * 派发成功：这条对话已经进账号，直接去读它的实时流。
   *
   * 这条新对话从此与左栏里点开的任何一条没有分别，落地形态因此与 `onSelect` 同一
   * 套：push 到它的会话地址。桌面端右栏就地嵌入它的真实详情，左栏那份上下文不动；
   * 移动端单列没有第二栏可落，整屏换成它的详情。
   *
   * `peerFingerprint` 记的是**发起端**——从控制台派发出去的对话发起端是这个浏览器，
   * 承载它的才是那台 agentred，两者不是同一个值（dispatch 那一步的保存也正是这么
   * 分开报的）。它不再参与寻址（身份是 conversation_id），只在点名发起端的那几个
   * wire 请求上用得到。
   */
  const onDraftStarted = useCallback(
    (
      {
        deviceId,
        deviceFingerprint,
        conversationId,
        peerFingerprint,
        title,
        userText,
        modelPinned,
        reasoningEffortPinned,
        savedToAccount,
      }: DispatchedSession,
      /**
       * 这条对话是**哪个 Agent** 的 —— 就是草稿页那一屏用户亲手挑的那个，调用点
       * （新建对话页）手里现成。
       *
       * 递给落地那一屏当种子（`initialAgent`）：详情页自己解这件事要两条链式的异步
       * （先由镜像行 / `session.list` 认出 agentSyncId，再拿它去账号清单换名字与头像），
       * 而刚派发出去的这条账号里还没有那一行——整段空窗里抬头一个字都说不出。与
       * `title` / `userText` 同一条路子：这一屏知道的，不让用户在下一屏重等一圈。
       */
      agent: NewConvAgent,
    ) => {
      // 钉不住不影响这条对话开起来（第一轮就是按所选模型跑的），但后续轮次会回到
      // 跟随 Agent 绑定 —— 详情页必须如实说出来，否则它会显示成「跟随绑定」而
      // 用户明明选过。
      const modelNote = modelPinned
        ? undefined
        : t("session.composerControls.modelNotPinnedOnStart");
      // 力度没钉住是同一件事的另一半：第一轮按所选档位跑了，后续轮次回到引擎配置。
      const effortNote = reasoningEffortPinned
        ? undefined
        : t("session.composerControls.effortNotPinnedOnStart");
      // 这一轮**刚刚**由这一屏派发出去。详情页装载时 attach 只看得到「对端已经在
      // 跑」，而那种轮次它一律不计时（什么时候开的它不知道）——交出去，第一轮的耗时
      // 才不必等它跑完才出数。
      const turnStartedAt = Date.now();
      // 桌面与移动同一步：push 到这条会话的地址；种子留在这一页里（不进地址，也不进
      // 历史记录）。承载机器也在种子里——这条对话此刻还不在索引里，不带的话右栏要先
      // 绕一趟认领。
      setDraftSeed({
        conversationId,
        deviceId,
        peerFingerprint,
        title,
        userText,
        turnStartedAt,
        agent,
        modelNote,
        effortNote,
      });
      void nav(
        sessionAddress(
          conversationId,
          savedToAccount ? {} : { device: deviceId },
          locationRef.current.search,
        ),
        // 手机上新建对话页自己占着历史里的一格，用会话地址把它换掉：一次返回就回到
        // 打开它的地方。
        { replace: isMobile },
      );
      // 左栏还是派发之前那一份，里面没有这条刚写进账号的对话：右栏开着它、左栏
      // 却列不出来，看上去就像它没进账号。重取一次让它落成一行。
      //
      // 但它**真的**没进账号时，重取是取不出来的：那一刻左栏的空白不是「还没取」，
      // 而是一个事实，且与「派发根本没成功」长得一模一样。此前这里只有 refetch，
      // 于是用户面对的就是那个无法证伪的画面。如实说出来，并把重试挂上去。
      if (savedToAccount) {
        refetch();
        return;
      }
      reportUnsavedOnStart({
        conversationId,
        title: title ?? "",
        machineFingerprint: deviceFingerprint,
        peerFingerprint,
      });
    },
    [isMobile, refetch, reportUnsavedOnStart, nav, t],
  );
  /**
   * 右栏「打开即已读」回来了：把左栏那一行就地改掉。
   *
   * 此前这里是 refetch()——为了一个服务端刚刚告诉过我们的时刻，重取一遍当前范围的
   * 索引外加一次完整集合上的未读数探测。这条路每点开一条对话就走一遍。
   * 直接把 markRead 挂上去：它本就是 useCallback 的稳定引用。
   */

  /**
   * 本地优先（规格 2026-11-25 决策 A1、A5）：冷启动时先把本机存储里上次的名单铺上，
   * 不等网络。只给这一页铺：`roster.get()` 仍只交网络上的实情，外壳与详情不受影响。
   * 网络那一份先到了就不要存储里的（landed 记着谁已经到了）；存储不可用、换了账号
   * 时读到 undefined，照旧等网络（A6）。
   */
  const rostersLandedRef = useRef({
    devices: false,
    agents: false,
    projects: false,
  });
  useAliveEffect((alive) => {
    const landed = rostersLandedRef.current;
    void deviceRoster.stored().then((d) => {
      if (!alive() || !d || landed.devices) return;
      setDevices(d);
      setDevicesKnown(true);
      setDevicesFromStore(true);
    });
    void agentRoster
      .stored<NewConvAgent & { department_name?: string }>()
      .then((a) => {
        if (!alive() || !a || landed.agents) return;
        setAgents(a);
        setAgentsSettled(true);
      });
    void projectRoster.stored().then((p) => {
      if (!alive() || !p || landed.projects) return;
      setProjects(p);
      setProjectsSettled(true);
    });
  }, []);
  const applyDevices = useCallback((d: DeviceItem[]) => {
    rostersLandedRef.current.devices = true;
    setDevices(d);
    setDevicesKnown(true);
    setDevicesFromStore(false);
    setRostersFailed(false);
  }, []);

  /**
   * 机器与 Agent 名单只喂组头与行上的另外两维，不随**范围**重取。
   *
   * 这几份名单（含下面的项目树）走共享取数（`@/lib/rosterFetch`）：外壳、详情与目标
   * 设备 hook 同一屏上也在要，共用一个在飞请求、10 秒内复用。信号到来时
   * use-account-channel 先作废再喊这里，所以信号路上直接 get 拿到的就是新的。
   */
  /** 名单重读靠它换依赖（恢复信号，见下面的 useRetryOnRecovery）。 */
  const [rosterRound, setRosterRound] = useState(0);
  useAliveEffect(
    (alive) => {
      Promise.all([
        deviceRoster.get(),
        agentRoster.get<NewConvAgent & { department_name?: string }>(),
      ])
        .then(([d, a]) => {
          if (!alive()) return;
          rostersLandedRef.current.agents = true;
          applyDevices(d);
          setAgents(a);
          setAgentsLoadError(null);
        })
        .catch((e: unknown) => {
          if (!alive()) return;
          setRostersFailed(true);
          setAgentsLoadError(e);
          sessionIndex.setLoadError(e);
        })
        // 取不到也算问过：挑 Agent 那一屏不能为了一次失败永远转下去。
        .finally(() => {
          if (alive()) setAgentsSettled(true);
        });
    },
    [rosterRound],
  );

  useAccountChannel([AccountChannelDevicePresence], () => {
    deviceRoster
      .get()
      .then(applyDevices)
      // 名单取不到时保持原样：组头少一维好过把用户正在看的一列清空。
      .catch(() => {});
  });

  // 项目树单独取：它只喂项目轴的组头，取不到时会话照常列出（都进「未归项目」），
  // 不该把整页拖成一条错误横幅。
  const loadProjects = useCallback(() => {
    projectRoster
      .get()
      .then((p) => {
        rostersLandedRef.current.projects = true;
        setProjects(p);
        setProjectsLoadError(null);
      })
      // 列表照常（都进「未归项目」）；只记下原值，挑项目那一屏据此不说「还没有项目」。
      .catch((e: unknown) => setProjectsLoadError(e))
      // 取不到也算问过：那一屏不能为了一次失败永远转下去。
      .finally(() => setProjectsSettled(true));
  }, []);
  /** 挑 Agent 那一屏的「重试」：只重读 Agent 名单。 */
  const retryAgents = useCallback(() => {
    agentRoster.invalidate();
    agentRoster
      .get<NewConvAgent & { department_name?: string }>()
      .then((a) => {
        rostersLandedRef.current.agents = true;
        setAgents(a);
        setAgentsLoadError(null);
      })
      .catch((e: unknown) => setAgentsLoadError(e));
  }, []);
  useEffect(() => {
    loadProjects();
  }, [loadProjects]);
  // 写完之后（与同步版本推进时）的重取：先作废再取。项目面的 REST 写自己会作废，
  // 但写本机路径那一路走中继、不经过 projects.ts，「写完读回实情」不能指望它。
  const reloadProjects = useCallback(() => {
    projectRoster.invalidate();
    loadProjects();
  }, [loadProjects]);
  /*
    网络恢复 / 回前台 / 通道重连时，读失败的名单自己再读一次（规格 2026-11-25 K3）：
    此前设备与 Agent 名单失败之后只有设备上下线的信号能把它救回来，行上的 Agent 名
    一直缺着。失败不进共享名单的缓存，重跑即新请求；读成了的那份 10 秒内照旧复用。
    原值在 agentsLoadError 上（与 rostersFailed 同一处写），401 据它不重试。
  */
  useRetryOnRecovery(agentsLoadError || rostersFailed, () =>
    setRosterRound((n) => n + 1),
  );
  useRetryOnRecovery(projectsLoadError, reloadProjects);

  // 同步版本推进：行上的 Agent 名与项目轴的组头都来自 sync_objects。放在这里而不是
  // 跟另外两条信号挤在一起，只因为它要用到上面这个 reloadProjects。
  useAccountChannel([AccountChannelSyncVersion], () => {
    agentRoster
      .get<NewConvAgent & { department_name?: string }>()
      .then((a) => {
        rostersLandedRef.current.agents = true;
        setAgents(a);
      })
      .catch(() => {});
    reloadProjects();
  });

  /**
   * 机器可达性整族住在 useMachineReachability 里：中继连接、每台的解析状态、重试，
   * 以及由设备名单派生的那几份表。它与索引在设备名单和搜索词这两份数据上碰头 ——
   * 后者随 session.list 下推给机器，由机器自己筛（否则整份清单过线，绝大多数与搜索无关）。
   */
  const reach = useMachineReachability({
    devices,
    axis,
    machineScope,
    keyword: sessionIndex.debouncedSearch,
    filter: dataFilter,
  });
  // 账号级中继通道连不上满 ~20 秒（与对话页头同一个阈值）：首页副行据此说话，不依赖机器轴。
  const accountChannelState = useAccountChannelState();
  const accountUnreachable = useDelayedFlag(
    accountChannelState !== "connected",
    UNREACHABLE_AFTER_MS,
  );
  const { forgetResolved } = reach;

  /**
   * 「新对话」那一族要的是**线上载荷的形状**（下划线键），项目面读的是这一页的
   * 领域模型（驼峰键）。两边各取一次会取回同一份树，因此在这里转一道而不是再发
   * 一次请求——项目只有一个来源。
   */
  const newConvProjects = useMemo<NewConvProject[]>(
    () =>
      projects.map((p) => ({
        sync_id: p.syncId,
        name: p.name,
        color: p.color,
        icon: p.icon,
        parent_sync_id: p.parentSyncId,
        sort_order: p.sortOrder,
        default_device_fingerprint: p.defaultDeviceFingerprint,
      })),
    [projects],
  );

  /**
   * 项目的增删改整族住在 useProjectManagement 里：它与索引只在项目树、Agent 名单
   * 这两份数据上碰头，因此借走它们，另外借一条「挑定 Agent 之后去哪」。
   */
  const onProjectNewChat = useCallback(
    (agent: NewConvAgent, projectSyncId: string) => {
      openComposeWith({ agentId: agent.sync_id, projectId: projectSyncId });
    },
    [openComposeWith],
  );
  /**
   * Agent 轴的组头上那颗 ＋。索引报回来的是组键，而 Agent 轴的组键就是
   * agentSyncId。
   */
  const onAgentNewSession = useCallback(
    (agentSyncId: string) => openComposeWith({ agentId: agentSyncId }),
    [openComposeWith],
  );
  const projectManagement = useProjectManagement({
    projects,
    agents,
    newConvProjects,
    reloadProjects,
    onNewChat: onProjectNewChat,
  });

  const agentInfos = useMemo(
    () =>
      agents.map((a) => ({
        syncId: a.sync_id,
        name: a.name,
        color: a.avatar_color,
        // 索引的行首 / 第二行 / Agent 组头都画完整身份（规格 2026-11-02 决策 4）：
        // `avatar_icon` 原样递进共享包，预设与图标都在那里解。
        avatarIcon: a.avatar_icon,
      })),
    [agents],
  );

  const setAxis = useCallback(
    (next: IndexAxis) => {
      if (axis === "machine" && next !== "machine") forgetResolved();
      const params = new URLSearchParams(searchParams);
      params.set("axis", next);
      // 换轴就是重新分组，范围跟着丢掉：`?machine=` 是设备下钻带过来的收窄，
      // 自己动手换轴的人要的是完整的那一份。再点一次机器轴因此回到每台一组。
      params.delete("machine");
      setSearchParams(params, { replace: true });
    },
    [axis, searchParams, setSearchParams, forgetResolved],
  );

  /** 手机换整页范围（长按「只看这个 Agent / 这台机器」、空态「按机器看」）。 */
  const setPhoneScope = useCallback(
    (next: PhoneScope) => {
      if (axis === "machine" && next.kind !== "machine") forgetResolved();
      setSearchParams(withPhoneScope(searchParams, next), { replace: true });
    },
    [axis, searchParams, setSearchParams, forgetResolved],
  );

  /**
   * 手机空态的次要出口看账号下有没有在线机器。读外壳已取的 `devices`，不用
   * `reach.onlineMachines`——那一份只在机器轴上有值，别的轴上恒为空。
   */
  const hasOnlineMachine = useMemo(
    () => devices.some((d) => runsSessions(d) && d.online),
    [devices],
  );

  /**
   * 一条会话的地址：继承此刻的索引范围，未保存的行带上它所在的机器。
   *
   * 只随查询串变：索引的行渲染与 openRow 都把它列在依赖里（见 ChatIndexPanel）。
   */
  const sessionPath = useCallback(
    (target: SessionPathTarget) =>
      sessionAddress(
        target.conversationId,
        target.saved === false ? { device: target.deviceId } : {},
        location.search,
      ),
    [location.search],
  );

  // 桌面点行 → push 到这条会话的地址，右栏跟着地址嵌入真实详情视图。
  const onSelect = useCallback(
    (row: MirrorIndexRow) => {
      const target = sessionPathTargetOf(row);
      if (target === undefined) return;
      const address = sessionPath(target);
      // 再点一次正开着的那条不多记一格历史：否则后退要按两下才离得开它。
      const current = locationRef.current;
      if (
        current.conversationId !== null &&
        address ===
          sessionAddress(
            current.conversationId,
            current.deviceParam === null ? {} : { device: current.deviceParam },
            current.search,
          )
      ) {
        return;
      }
      void nav(address);
    },
    [nav, sessionPath],
  );

  /**
   * 这个浏览器亲眼看到的那些轮次（见 `@/lib/liveSessions`）。它叠在**每一条**行上，
   * 因此索引、「查看全部 N」弹层与机器那一档看到的是同一份事实。
   */
  const liveTurns = useLiveTurns();

  /**
   * 行投影的两层薄包装：真正的投影是 chatRows 里的纯函数。
   *
   * 实时覆盖就叠在这里 —— 这两只是**全部**行的必经之路（索引、弹层、机器轴），
   * 叠在更外面的某一处就等于让另外两处继续画旧事实。
   */
  const fromMirrorRow = useCallback(
    (s: MirroredSession) =>
      overlayLiveRow(
        toMirrorRow(s, reach.devicesByFp, t),
        liveTurns.get(s.conversation_id),
      ),
    [reach.devicesByFp, t, liveTurns],
  );
  const fromMachineRow = useCallback(
    (device: DeviceItem, s: SessionSummary, localFingerprint?: string) =>
      overlayLiveRow(
        toMachineRow(device, s, t, localFingerprint, reach.devicesByFp),
        liveTurns.get(s.conversationId),
      ),
    [t, liveTurns, reach.devicesByFp],
  );

  /**
   * 机器轴上每台在线机器**各自的整份**（规格 2026-08-21 决策 1，口径沿用
   * 2026-08-19 决策 11 / 12，只是从「选中的那一台」扩到「每一台」）。
   *
   * null = 不在机器轴上（这一档不成立）。在线的机器以它自己上报的那份为准：镜像里
   * 发起自这台机器、但机器本地已经没有了的那些不在其中——它们不在这个问题的答案
   * 里（其余三个轴上照常在）。离线的机器压根不在这张表里：它答不出，一行都不列。
   */
  const machineRowsByDevice = useMemo<Map<number, MirrorIndexRow[]> | null>(
    () =>
      axis === "machine"
        ? sessionIndex.rangePending
          ? new Map()
          : buildMachineRows({
              onlineMachines: reach.onlineMachines,
              resolved: reach.resolved,
              mirrorRows: sessionIndex.mirrorRows,
              fromMirrorRow,
              fromMachineRow,
              filter: dataFilter,
            })
        : null,
    [
      axis,
      reach.onlineMachines,
      reach.resolved,
      sessionIndex.mirrorRows,
      sessionIndex.rangePending,
      fromMirrorRow,
      fromMachineRow,
      dataFilter,
    ],
  );

  /**
   * 每台机器上匹配当前搜索的总数,由机器自己报(手上那一份只是第一页)。
   *
   * **chips 生效时不给**:那一档是在浏览器里按运行态 / 未读筛的,机器不知道这个
   * 口径,拿它的总数去配筛过的行,组头会写着「查看全部 3500」而下面只有两条。
   */
  const machineTotals = useMemo(() => {
    if (dataFilter !== "all") return {};
    const totals: Record<number, number> = {};
    for (const device of reach.onlineMachines) {
      const machine = reach.resolved[device.fingerprint];
      if (machine) totals[device.id] = machine.total;
    }
    return totals;
  }, [dataFilter, reach.onlineMachines, reach.resolved]);

  /**
   * 组键 → 这一组在当前范围下的真数（决策 6）。服务端按**它自己的**组身份说话
   * （`agent:<id>` / `machine:<指纹>`…），索引按客户端的组键分组，这里是两套词汇
   * 唯一的翻译处。认不出机器的那些行在客户端并成一组，因此它们的数要相加。
   */
  const groupTotals = useMemo(
    () =>
      buildGroupTotals({
        indexGroups: sessionIndex.indexGroups,
        devicesByFp: reach.devicesByFp,
        machineRowsByDevice,
        machineTotals,
      }),
    [
      sessionIndex.indexGroups,
      reach.devicesByFp,
      machineRowsByDevice,
      machineTotals,
    ],
  );

  // 从那一族里取出下面这条路要用的三样。**不整个依赖 `reach`**:它每次渲染都是一个
  // 新对象,把它列进依赖会让 loadGroupPage 每渲染一次就换一个身份 —— 而「查看全部」
  // 弹层的取数 effect 认这个身份,于是它每渲染一次就重取一次第一页,自己把自己叫醒。
  const { onlineMachines, resolved: resolvedMachines, loadMachinePage } = reach;

  /**
   * 翻页时要读的那两份行，同样走 ref —— 与上面那条是同一件事，只是漏了。
   *
   * `sessionIndex.mirrorRows` 是一个 `useMemo`，`machineRowsByDevice` 是另一个，
   * 而索引在**每一条** `mirror_changed` 上重取（一轮对话跑起来时约每秒一条），每次
   * 取数都换成新数组。把它们列进依赖，`loadGroupPage` 就每秒换一次身份，弹层的首页
   * effect 于是每秒重跑一遍第一页，把用户已经翻进来的行扔掉——「查看全部 N」在
   * agent 说话期间根本翻不动。
   *
   * 走 ref 是安全的：这两份只在**点开弹层 / 点「加载更多」之后**才被读到，那时提交
   * 早已结束，ref 里就是最新的一批（与 useSessionIndex 的 mirrorRowsRef 同一个理由）。
   */
  const groupPageRowsRef = useRef({
    mirrorRows: sessionIndex.mirrorRows,
    machineRowsByDevice,
  });
  // 每次打开机器 overflow（cursor=null）都重建这一组游标轨迹；同一次展开里若 daemon
  // 给出 A -> B -> A 这样的环，第三页不能继续当作有效进度。
  const machinePageCursorsRef = useRef(new Map<string, Set<string>>());
  useEffect(() => {
    groupPageRowsRef.current = {
      mirrorRows: sessionIndex.mirrorRows,
      machineRowsByDevice,
    };
  });

  /**
   * 翻某一组的下一页（「查看全部 N」那条路）。范围参数一并带上——弹层里翻的必须
   * 还是同一个搜索与筛选下的那一组，否则数说的是一件事、翻出来的是另一件。
   */
  const loadGroupPage = useCallback(
    async (scope: string, cursor: string | null) => {
      const { mirrorRows, machineRowsByDevice } = groupPageRowsRef.current;
      // 机器那一档问的是机器自己,不该拿这个 scope 去问服务端(它只知道账号里保存
      // 过的那些)。翻页也走那台机器:它才知道自己上面还有什么。
      if (machineRowsByDevice) {
        const machine = onlineMachines.find(
          (d) => scope === `machine:${d.fingerprint}`,
        );
        if (machine) {
          const resolved = resolvedMachines[machine.fingerprint];
          if (cursor === null) {
            // 第一页就是索引手上那一份 —— 弹层一打开就为已经拿到的东西再跑一次
            // 往返,只会让它先空着。
            const firstCursor = resolved?.hasMore ? resolved.cursor : "";
            machinePageCursorsRef.current.set(
              machine.fingerprint,
              new Set(firstCursor ? [firstCursor] : []),
            );
            return {
              rows: machineRowsByDevice.get(machine.id) ?? [],
              cursor: firstCursor || null,
              hasMore: !!resolved?.hasMore,
            };
          }
          const seen =
            machinePageCursorsRef.current.get(machine.fingerprint) ??
            new Set<string>();
          seen.add(cursor);
          machinePageCursorsRef.current.set(machine.fingerprint, seen);
          const page = await loadMachinePage(machine.fingerprint, cursor);
          if (page.hasMore && (!page.cursor || seen.has(page.cursor))) {
            throw new Error("invalid machine session cursor");
          }
          if (page.hasMore) seen.add(page.cursor);
          else machinePageCursorsRef.current.delete(machine.fingerprint);
          return {
            rows: toMachineRows({
              device: machine,
              sessions: page.sessions,
              localFingerprint: resolved?.localFingerprint,
              mirrorRows,
              fromMirrorRow,
              fromMachineRow,
              filter: dataFilter,
            }),
            cursor: page.hasMore ? page.cursor : null,
            hasMore: page.hasMore,
          };
        }
      }
      const page = await fetchGroupPage(scope, cursor);
      return {
        rows: page.items.map(fromMirrorRow),
        cursor: page.cursor,
        hasMore: page.hasMore,
      };
    },
    [
      fetchGroupPage,
      fromMirrorRow,
      fromMachineRow,
      dataFilter,
      onlineMachines,
      resolvedMachines,
      loadMachinePage,
    ],
  );

  const view = useMemo(
    () =>
      buildView({
        machineRowsByDevice,
        mirrorRows: sessionIndex.mirrorRows,
        fromMirrorRow,
        search: sessionIndex.debouncedSearch,
        filter: dataFilter,
      }),
    [
      machineRowsByDevice,
      sessionIndex.mirrorRows,
      fromMirrorRow,
      sessionIndex.debouncedSearch,
      dataFilter,
    ],
  );

  /**
   * 右栏这条会话该连哪台机器：与 ResolvedSessionDetail 同一条「承载者优先」——账号那一行
   * 记着承载机器，`?device=` 只是未保存会话的兜底。机器轴上同一条对话常被发起端与承载
   * 机器各报一行，已保存的地址又不带 `?device=`，不先认承载者的话会按分组先后认到
   * 发起端那一行，右栏连错机器、高亮落错行。
   */
  const preferredDeviceId = useMemo(() => {
    if (openConversationId === null) return null;
    const row = sessionIndex.mirrorRows.find(
      (r) => r.conversation_id === openConversationId,
    );
    const host = row
      ? reach.devicesByFp.get(row.device_fingerprint)
      : undefined;
    return host?.id ?? deviceParam;
  }, [
    openConversationId,
    sessionIndex.mirrorRows,
    reach.devicesByFp,
    deviceParam,
  ]);
  const selectedKey = useMemo(
    () => findSelectedKey(view.rows, openConversationId, preferredDeviceId),
    [openConversationId, preferredDeviceId, view.rows],
  );
  /**
   * 右栏那条会话手上现成的种子：索引里列着它时就是那一行（机器、发起端、账号那一行
   * 都在上面），否则是刚派发出来时这一页记下的机器。都没有才让详情按地址去认。
   *
   * 记住最近一次给过的种子（同一条会话内）：搜索、筛选、换轴会让那一行暂时列不出来，
   * 种子一撤右栏就要回头认领一遍——整个详情卸掉重挂，正在读的转录闪成空白。
   */
  const selectedRow = selectedKey
    ? view.rows.find((r) => r.key === selectedKey)
    : undefined;
  const openSeed =
    draftSeed && draftSeed.conversationId === openConversationId
      ? draftSeed
      : undefined;
  const liveSeed: SessionDetailSeed | undefined =
    openConversationId === null
      ? undefined
      : selectedRow?.deviceId !== undefined
        ? {
            deviceId: selectedRow.deviceId,
            peerFingerprint: selectedRow.fingerprint,
            row: sessionIndex.mirrorRows.find(
              (r) => r.conversation_id === openConversationId,
            ),
          }
        : openSeed
          ? {
              deviceId: openSeed.deviceId,
              peerFingerprint: openSeed.peerFingerprint,
            }
          : undefined;
  const [stickySeed, setStickySeed] = useState<{
    conversationId: string;
    seed: SessionDetailSeed;
  } | null>(null);
  if (
    openConversationId !== null &&
    liveSeed &&
    (stickySeed?.conversationId !== openConversationId ||
      stickySeed.seed.deviceId !== liveSeed.deviceId ||
      stickySeed.seed.peerFingerprint !== liveSeed.peerFingerprint ||
      stickySeed.seed.row !== liveSeed.row)
  ) {
    setStickySeed({ conversationId: openConversationId, seed: liveSeed });
  }
  const detailSeed =
    liveSeed ??
    (stickySeed && stickySeed.conversationId === openConversationId
      ? stickySeed.seed
      : undefined);
  const detailTitle = openSeed?.title ?? selectedRow?.title;

  /** 删除确认要说清楚清的是哪台机器上那一份，以及它是不是一台电脑（决策 16）。 */
  const deleteTargetMachine = useMemo(() => {
    if (!sessionIndex.pendingDelete) return null;
    return (
      reach.devicesByFp.get(sessionIndex.pendingDelete.fingerprint) ?? null
    );
  }, [sessionIndex.pendingDelete, reach.devicesByFp]);

  const newConversationPage = (
    <DraftSession
      agents={agents}
      agentsStatus={{
        state: agentsLoadError ? "failed" : agentsSettled ? "ready" : "loading",
        onRetry: retryAgents,
      }}
      projects={newConvProjects}
      projectsStatus={{
        state: projectsLoadError
          ? "failed"
          : projectsSettled
            ? "ready"
            : "loading",
        onRetry: reloadProjects,
      }}
      entry={draftEntry}
      focusToken={draftFocus}
      onStarted={onDraftStarted}
      onNewProject={projectManagement.createThen}
      onOpenProjectPaths={projectManagement.openSettingsAtDevice}
      // 「设为项目默认设备」写的是项目：重取项目树，组头与项目设置跟着看得到。
      onProjectsChanged={reloadProjects}
      onBack={
        isMobile
          ? () =>
              composeOrigin === "pushed"
                ? void nav(-1)
                : void nav(chatIndexAddress(location.search), { replace: true })
          : undefined
      }
      below={
        isMobile
          ? undefined
          : (active) => (
              <IdleAttention
                active={active}
                agents={agents}
                projects={projects}
                devices={devices}
              />
            )
      }
    />
  );

  // 只有索引及项目、Agent、设备名单都完成后，分组结果才可靠。
  //
  // 换范围在途不再回到骨架（弱网规格 2026-11-20 决策 5）：手上的旧行留着变淡，
  // 由索引自己画（sessionIndex.refreshing）。骨架只留给手上什么都没有的时候——第一次
  // 加载，或者上一范围本来就一行都没有（那时摆旧的空态会把「还在取」说成「没有」）。
  const listSettled =
    indexSettled(sessionIndex) && projectsSettled && agentsSettled;
  const settled =
    listSettled && !(sessionIndex.refreshing && view.rows.length === 0);

  /*
    手机首页（规格 2026-11-05「首页（对话列表）」）：不按轴分组，按 需要你 / 进行中 /
    今天 / 更早 分段，所以要的是这一范围下**平铺的整份**行——机器那一档取每台机器
    交出的整份（不是桌面每台先列几条的那一截）。
  */
  const phoneBaseRows = useMemo(
    () =>
      !isMobile
        ? []
        : machineRowsByDevice
          ? [...machineRowsByDevice.values()].flat()
          : view.rows,
    [isMobile, machineRowsByDevice, view.rows],
  );
  const phoneRows = useMemo(
    () => narrowPhoneRows(phoneBaseRows, filter),
    [phoneBaseRows, filter],
  );
  // 机器那一档：范围刚换、或在线机器还没交出清单时，空列表说明不了「没有对话」。
  const phoneSettled =
    listSettled &&
    !(sessionIndex.refreshing && phoneRows.length === 0) &&
    !(
      axis === "machine" &&
      phoneBaseRows.length === 0 &&
      ((sessionIndex.rangePending && !sessionIndex.loadError) ||
        Object.values(reach.machineStates).some((s) => s === "connecting"))
    );

  /*
    机器那一档：有哪台机器正在重新列出、而手上已有行时，同样留着旧行变淡
    （弱网规格 2026-11-20 决策 5）。手上一行都没有的才走上面的骨架。
  */
  const phoneRefreshing =
    sessionIndex.refreshing ||
    (axis === "machine" &&
      phoneBaseRows.length > 0 &&
      Object.values(reach.machineStates).some((s) => s === "connecting"));

  /*
    胶囊上的数。「需要你」「进行中」在端点那一档是「全部」或「运行中」时就数得出来
    （两档都含全部在跑的行）；选到「未读」时手上只剩未读的行，数不出来，沿用同一范围
    下最后数出来的那一份，免得点一下「未读」另外两枚的数就消失。「未读」在服务端那几
    轴上是端点在完整集合上数的；机器那一档只有手上这一份，同理只在「全部」时数。
  */
  const localCounts = useMemo(
    () => countPhoneRows(phoneBaseRows),
    [phoneBaseRows],
  );
  const countsKey = `${phoneScopeKey(phoneScope)}|${sessionIndex.debouncedSearch}`;
  const [heldCounts, setHeldCounts] = useState<{
    key: string;
    counts: PhoneCounts;
  } | null>(null);
  const held = heldCounts?.key === countsKey ? heldCounts.counts : null;
  // 变淡的旧行是上一范围的，不拿它们数这一范围的数。
  const phoneFresh = phoneSettled && !phoneRefreshing;
  const statusCountsLive = phoneFresh && dataFilter !== "unread";
  const phoneCounts: PhoneCounts = {
    attention: statusCountsLive
      ? localCounts.attention
      : (held?.attention ?? 0),
    running: statusCountsLive ? localCounts.running : (held?.running ?? 0),
    unread:
      axis !== "machine"
        ? sessionIndex.unreadTotal
        : phoneFresh && dataFilter === "all"
          ? localCounts.unread
          : (held?.unread ?? 0),
  };
  if (
    isMobile &&
    (held === null ||
      held.attention !== phoneCounts.attention ||
      held.running !== phoneCounts.running ||
      held.unread !== phoneCounts.unread)
  ) {
    setHeldCounts({ key: countsKey, counts: phoneCounts });
  }

  /**
   * 没有网络时副标题换成「没有网络 · HH:MM 的内容」，不加横幅。摆着的是本机存储里
   * 的旧样子（含完全离线打开）时，时间取那一份的时间。
   */
  const offlineSince = useOfflineSince(sessionIndex.freshAt);
  /**
   * 摆着的是本地的旧样子（列表或设备名单，规格 2026-11-25 决策 A5）：实时标记置灰。
   * 正在核对时才说「同步中」「更新中」——取数失败或没有网络时没有在同步。
   */
  const phoneStale = sessionIndex.stale || devicesFromStore;
  const phoneSyncing =
    phoneStale &&
    !sessionIndex.loadError &&
    !rostersFailed &&
    offlineSince === null;
  /** 取数失败的横幅：没有网络时不挂，副标题已经说了（决策同上）。 */
  const phoneShowsLoadError =
    !!sessionIndex.loadError && phoneRows.length > 0 && offlineSince === null;
  const { status: identityStatus } = useMe();

  /** 长按「停止这一轮」：只给在跑、且承载它的机器在线（停止发得出去）的那几行。 */
  const onlineDeviceIds = useMemo(
    () => new Set(devices.filter((d) => d.online).map((d) => d.id)),
    [devices],
  );
  const stopTurnOf = useCallback(
    (row: MirrorIndexRow) =>
      row.lifecycleState === SessionLifecycle.running &&
      row.deviceId !== undefined &&
      onlineDeviceIds.has(row.deviceId)
        ? () => void stopRowTurn(row)
        : undefined,
    [onlineDeviceIds],
  );
  const filterAgentOf = useCallback(
    (row: MirrorIndexRow) =>
      row.agentSyncId &&
      !(
        phoneScope.kind === "agent" &&
        phoneScope.agentSyncId === row.agentSyncId
      )
        ? () => setPhoneScope({ kind: "agent", agentSyncId: row.agentSyncId })
        : undefined,
    [phoneScope, setPhoneScope],
  );
  const filterMachineOf = useCallback(
    (row: MirrorIndexRow) => {
      const deviceId = row.deviceId;
      if (deviceId === undefined) return undefined;
      if (phoneScope.kind === "machine" && phoneScope.deviceId === deviceId) {
        return undefined;
      }
      return () => setPhoneScope({ kind: "machine", deviceId });
    },
    [phoneScope, setPhoneScope],
  );
  /*
    范围弹层（规格 2026-11-05「首页」）：点标题「范围名 ⌄」升起，落在当前范围所在的那
    一档（全部时从「项目」起）；空态「按机器看」落在「机器」。选中即换整页范围并关掉。
  */
  const [scopeSheet, setScopeSheet] = useState<{
    open: boolean;
    tab: ScopeTab;
  }>({ open: false, tab: "project" });
  const openScopeSheet = useCallback(
    (tab?: ScopeTab) =>
      setScopeSheet({
        open: true,
        tab:
          tab ??
          (phoneScope.kind === "all" || phoneScope.kind === "unassigned"
            ? "project"
            : phoneScope.kind),
      }),
    [phoneScope.kind],
  );
  const closeScopeSheet = useCallback(
    (open: boolean) => setScopeSheet((prev) => ({ ...prev, open })),
    [],
  );
  // 选中：先收弹层（退掉它压在历史里的那条记号），记号退干净之后再换范围——换范围
  // 是 replace，与退记号的 navigate(-1) 同时发出会互相踩：先 replace 则记号被换成
  // 新地址、弹层误以为还开着；先退则新范围被退回去。
  const pendingScope = useRef<Parameters<typeof phoneScopeOf>[0] | null>(null);
  const selectScope = useCallback(
    (value: Parameters<typeof phoneScopeOf>[0]) => {
      pendingScope.current = value;
      setScopeSheet((prev) => ({ ...prev, open: false }));
    },
    [],
  );
  const scopeLayer = backDismissLayerOf(location.state);
  useEffect(() => {
    if (scopeSheet.open || scopeLayer > 0 || !pendingScope.current) return;
    const value = pendingScope.current;
    pendingScope.current = null;
    setPhoneScope(phoneScopeOf(value));
  }, [scopeSheet.open, scopeLayer, setPhoneScope]);

  /*
    每项的数：控制台没有逐项计数的端点，数的是已载入的行。换了范围之后手上只剩那一
    范围的行，别的项会数成 0——所以只在「全部」、筛选为全部且没在搜索时刷新（搜索中
    手上只剩命中行），其余时候沿用最后数出来的那一份（与上面胶囊的 held 同一个做法）；
    一份都还没数过（直接打开某个范围）时是 null，清单不摆数。
  */
  const liveTally = useMemo(() => tallyRows(phoneBaseRows), [phoneBaseRows]);
  const tallyFresh =
    phoneScope.kind === "all" &&
    dataFilter === "all" &&
    sessionIndex.debouncedSearch === "" &&
    phoneFresh;
  const [heldTally, setHeldTally] = useState<typeof liveTally | null>(null);
  if (isMobile && tallyFresh && heldTally !== liveTally) {
    setHeldTally(liveTally);
  }
  const scopeTally = tallyFresh ? liveTally : heldTally;
  const scopeProjects = useMemo(
    () => buildScopeProjects(projects, scopeTally),
    [projects, scopeTally],
  );
  const scopeAgentGroups = useMemo(
    () =>
      buildScopeAgentGroups(agents, scopeTally, t("chat.phone.noDepartment")),
    [agents, scopeTally, t],
  );
  const scopeUnassigned = useMemo(
    () => buildScopeUnassigned(scopeTally),
    [scopeTally],
  );
  const scopeMachines = useMemo(
    () => buildScopeMachines(devices, scopeTally, uiT),
    [devices, scopeTally, uiT],
  );

  const index = (
    <ChatIndexPanel
      sessionIndex={sessionIndex}
      reach={reach}
      axis={axis}
      onAxisChange={setAxis}
      filter={dataFilter}
      onFilterChange={setFilter}
      view={view}
      selectedKey={selectedKey}
      onSelect={isMobile ? undefined : onSelect}
      projects={projects}
      agents={agentInfos}
      groupTotals={groupTotals}
      loadGroupPage={loadGroupPage}
      projectManagement={projectManagement}
      onAgentNewSession={onAgentNewSession}
      rowStatusLabel={isMobile}
      machineRangePending={sessionIndex.rangePending}
      sessionPath={sessionPath}
    />
  );

  /* 真实搜索：判据在服务端（决策 8，只按标题）。两处形态共用一份，只差尺寸。 */
  const renderSearchField = (size: "sm" | "md") => (
    <ChatSearchField
      size={size}
      value={sessionIndex.searchQuery}
      onChange={sessionIndex.setSearchQuery}
    />
  );

  // 在 JSX 之外先算好：i18next/no-literal-string 会把 JSX 里的
  // `renderSearchField("sm")` 当成一段裸文案报出来。
  const searchFieldSm = renderSearchField("sm");

  /*
    桌面的会话列表列。它是索引列：交给壳的 `index` 槽，摆在外框上、内容页左侧
    （规格 2026-10-15「页面布局由外壳声明」）。列自己不涂底色——ResizableSidebar
    默认就落在外框色上；顶行与列表之间也不画线，靠留白分开。窄屏没有并排的空间，
    壳不摆它，这一屏的索引由下面移动那一支自己排。

    320px 是起点不是结论：只列着几条短标题的人希望这一列让位给转录，按项目分组、
    标题写满一行的人在 320px 里读到的全是省略号。谁对取决于这一刻在做什么，所以
    交给拖（共享包的 ResizableSidebar，量程 220–640，记在这台机器上），而不是再挑
    一个所有人都不满意的定值。
  */
  const desktopIndex = isMobile ? undefined : (
    <ResizableSidebar
      persistenceKey="chat"
      ariaLabel={t("chat.listAria")}
      testId="chat-list-col"
    >
      {/* 左列顶行与右栏那条顶带同高（56px）。 */}
      <div
        data-testid="chat-list-head"
        className="flex h-14 shrink-0 items-center gap-1.5 px-2.5"
      >
        {searchFieldSm}
        <Button
          variant="ghost"
          size="icon-sm"
          className="size-[30px]"
          aria-label={t("chat.startNew")}
          title={t("chat.startNew")}
          onClick={openCompose}
        >
          <Plus className="size-4" aria-hidden="true" />
        </Button>
      </div>
      <div
        aria-busy={!settled || undefined}
        className="min-h-0 flex-1 overflow-auto p-2.5"
      >
        {!settled ? <SessionRowSkeleton rows={6} /> : index}
      </div>
    </ResizableSidebar>
  );

  // 移动端单列：地址上开着一条会话时整屏就是它的详情，索引留在后退的那一格里。
  if (isMobile && openConversationId && !phoneCompose) {
    /*
      页头 ⋯ 里的「删除」（规格 2026-11-05：长按菜单的每一项在别处都有看得见的入口，
      删除的那一处是对话页 ⋯）。与列表行同一个确认层、同一个删除；只给账号里存着的
      那一行（未保存的会话没有可删的账号副本，列表行上同样不摆）。删掉之后
      onSessionDeleted 收起详情、回到列表。
    */
    const deletableRow =
      selectedRow && selectedRow.saved !== false ? selectedRow : undefined;
    return (
      <>
        <DraftKeyContext.Provider
          value={conversationDraftKey(openConversationId)}
        >
          <ResolvedSessionDetail
            conversationId={openConversationId}
            deviceParam={deviceParam}
            seed={detailSeed}
            form="page"
            backTo={chatIndexAddress(location.search)}
            initialTitle={detailTitle}
            initialUserText={openSeed?.userText}
            initialAgent={openSeed?.agent}
            initialModelNote={openSeed?.modelNote}
            initialEffortNote={openSeed?.effortNote}
            initialTurnStartedAt={openSeed?.turnStartedAt}
            onMarkedRead={markRead}
            onDelete={
              deletableRow
                ? () => sessionIndex.askDelete(deletableRow)
                : undefined
            }
          />
        </DraftKeyContext.Provider>
        <DeleteSessionDialog
          open={sessionIndex.pendingDelete !== null}
          onOpenChange={(open) => {
            if (!open) sessionIndex.cancelDelete();
          }}
          machineName={
            deleteTargetMachine
              ? deviceDisplayName(deleteTargetMachine)
              : undefined
          }
          machineOnline={deleteTargetMachine?.online}
          machineKind={deleteTargetMachine?.kind}
          pending={sessionIndex.deleting}
          onConfirm={() => void sessionIndex.confirmDelete()}
        />
      </>
    );
  }

  /*
    手机页头：范围名 + 一句状态（规格「首页」页头）。全部范围写在线机器数；选了 Agent
    或机器时写它的在线状态；本次打开后列表载入过、随后断网时换成「没有网络 · HH:MM
    的内容」。
  */
  const sessionMachines = devices.filter(runsSessions);
  const scopedAgent =
    phoneScope.kind === "agent"
      ? agents.find((a) => a.sync_id === phoneScope.agentSyncId)
      : undefined;
  const scopedDevice =
    phoneScope.kind === "machine" && phoneScope.deviceId !== null
      ? devices.find((d) => d.id === phoneScope.deviceId)
      : undefined;
  const phoneTitle =
    phoneScope.kind === "agent"
      ? (scopedAgent?.name ?? t("sessionIndex.group.unnamedAgent"))
      : phoneScope.kind === "machine"
        ? phoneScope.deviceId === null
          ? t("chat.phone.scopeMachines")
          : scopedDevice
            ? machineScopeLabel(devices, scopedDevice.id, uiT)
            : t("chat.noMachine")
        : phoneScope.kind === "project"
          ? (projects.find((p) => p.syncId === phoneScope.projectSyncId)
              ?.name ?? t("chat.phone.scopeAll"))
          : phoneScope.kind === "unassigned"
            ? uiT("sessionIndex.free.name")
            : t("chat.phone.scopeAll");
  const presence = (online: boolean): PhoneSubtitle => ({
    text: t(online ? "chat.phone.online" : "chat.phone.offline"),
    dot: online ? "running" : "idle",
  });
  const onlineMachineCount = sessionMachines.filter((d) => d.online).length;
  // 已去抖的「不可达」（useMachineReachability 里熬过 3 秒才报），所以这里不会随重连抖动闪。
  const relayUnreachable =
    accountUnreachable ||
    Object.values(reach.machineStates).some((state) => state === "unreachable");
  const phoneSubtitle: PhoneSubtitle =
    offlineSince !== null && sessionIndex.loaded
      ? {
          text: t("chat.phone.offlineSince", {
            time: new Date(offlineSince).toLocaleTimeString(i18n.language, {
              hour: "2-digit",
              minute: "2-digit",
              hourCycle: "h23",
            }),
          }),
          dot: "idle",
        }
      : relayUnreachable
        ? {
            // 执行端连不上（E1）：保留机器在线数，只把「连不上」说在前面。
            text: t("chat.phone.relayUnreachable", {
              online: devicesKnown ? onlineMachineCount : "—",
              total: devicesKnown ? sessionMachines.length : "—",
            }),
            dot: "waiting",
          }
        : phoneScope.kind === "agent"
          ? presence(!!scopedAgent?.runnable)
          : scopedDevice
            ? presence(scopedDevice.online)
            : {
                // 名单还没到 / 取不到时数量未知，写「—」而不是 0（W25）。
                text: t(
                  "chat.phone.machinesOnline",
                  devicesKnown
                    ? {
                        online: onlineMachineCount,
                        total: sessionMachines.length,
                      }
                    : { online: "—", total: "—" },
                ),
                dot:
                  devicesKnown && onlineMachineCount > 0 ? "running" : "idle",
              };
  /**
   * 搜索框下「命中几条」。端点那几轴、且没有本地再收窄时，是端点在完整集合上数的；
   * 机器那一档与「需要你 / 进行中」只能数手上这一份。
   */
  const phoneSearchCount =
    axis !== "machine" && (filter === "all" || filter === "unread")
      ? sessionIndex.indexGroups.reduce((n, g) => n + (g.total ?? 0), 0)
      : phoneRows.length;

  return (
    <AppShell
      flush
      ownHeader
      // 手机首页的页头高过 52px（还有筛选条），细条由它摆在自己的页头下方。
      ownStrip={isMobile && !phoneCompose}
      index={desktopIndex}
      // 新建对话页与会话详情同一种沉浸形态：底部菜单也让出来，只剩它自己那层头部。
      immersive={phoneCompose}
    >
      {phoneCompose ? (
        // 安全区已由壳的 immersive 让过，这里不再叠一层。
        <div data-testid="chat-mobile-compose" className="h-full min-h-0">
          {newConversationPage}
        </div>
      ) : isMobile ? (
        <>
          <PhoneChatIndex
            scopeKey={phoneScopeKey(phoneScope)}
            scopeTitle={phoneTitle}
            subtitle={phoneSubtitle}
            onOpenScope={() => openScopeSheet()}
            onCompose={openCompose}
            searchQuery={sessionIndex.searchQuery}
            onSearchChange={sessionIndex.setSearchQuery}
            searchCount={phoneSearchCount}
            settled={phoneSettled}
            refreshing={phoneRefreshing}
            stale={phoneStale}
            syncing={phoneSyncing}
            unstable={identityStatus === "unstable"}
            rows={phoneRows}
            filter={filter}
            onFilterChange={setFilter}
            counts={phoneCounts}
            accountTotal={sessionIndex.accountTotal ?? undefined}
            agents={agentInfos}
            projects={projects}
            hideAgent={phoneScope.kind === "agent"}
            sessionPath={sessionPath}
            stopTurnOf={stopTurnOf}
            filterAgentOf={filterAgentOf}
            filterMachineOf={filterMachineOf}
            onDelete={sessionIndex.askDelete}
            onSave={sessionIndex.onSave}
            hasOnlineMachine={hasOnlineMachine}
            onFindOnMachine={() => openScopeSheet("machine")}
            noDevice={devicesKnown && devices.length === 0}
            hasMore={sessionIndex.hasMore}
            loadingMore={sessionIndex.loadingMore}
            loadMoreFailed={sessionIndex.loadMoreFailed}
            onLoadMore={sessionIndex.loadMore}
            banners={
              phoneShowsLoadError || sessionIndex.saveFailure ? (
                <IndexBanners
                  sessionIndex={sessionIndex}
                  showLoadError={phoneShowsLoadError}
                />
              ) : undefined
            }
            loadFailed={!!sessionIndex.loadError}
            loadError={sessionIndex.loadError ?? undefined}
            onRetry={() => {
              // 与横幅上那颗同一个动作：清掉再重取，成功了错误态不会还挂着。
              sessionIndex.setLoadError(null);
              sessionIndex.refetch();
            }}
          />
          <PhoneScopeSheet
            open={scopeSheet.open}
            onOpenChange={closeScopeSheet}
            tab={scopeSheet.tab}
            onTabChange={(tab) => setScopeSheet((prev) => ({ ...prev, tab }))}
            allCount={sessionIndex.accountTotal ?? undefined}
            selected={scopeValueOf(phoneScope)}
            projects={scopeProjects}
            unassignedProject={scopeUnassigned}
            agentGroups={scopeAgentGroups}
            machines={scopeMachines}
            onSelect={selectScope}
          />
        </>
      ) : (
        /* 桌面（屏 49b）：右侧详情区。左边那列会话列表是索引列，由壳摆在外框上
           （见上面的 desktopIndex）；这里只剩内容页里的详情。壳已经把整块主区交出来
           （flush），因此不再需要负 margin 去抵消它的 padding。 */
        <div data-testid="chat-layout" className="flex h-full min-h-0 flex-row">
          <div
            data-testid="chat-detail"
            className="flex min-w-0 flex-1 flex-col"
          >
            {openConversationId === null ? (
              // 新建对话页不等左列：打开就能写。
              <div className="min-h-0 flex-1">{newConversationPage}</div>
            ) : !sessionIndex.loaded ? (
              /* 左列的骨架已经说了「在取」，这一格留空。 */
              <div aria-busy="true" className="min-h-0 flex-1" />
            ) : (
              /* 地址上开着一条会话：右栏嵌入它的真实详情（embedded 形态：无外壳/
                 面包屑，由外层给尺寸）。先认出承载机器，再交给 SessionDetailView。 */
              <div className="min-h-0 flex-1">
                <DraftKeyContext.Provider
                  value={conversationDraftKey(openConversationId)}
                >
                  <ResolvedSessionDetail
                    conversationId={openConversationId}
                    deviceParam={deviceParam}
                    seed={detailSeed}
                    form="embedded"
                    initialTitle={detailTitle}
                    initialUserText={openSeed?.userText}
                    initialAgent={openSeed?.agent}
                    initialModelNote={openSeed?.modelNote}
                    initialEffortNote={openSeed?.effortNote}
                    initialTurnStartedAt={openSeed?.turnStartedAt}
                    onMarkedRead={markRead}
                  />
                </DraftKeyContext.Provider>
              </div>
            )}
          </div>
        </div>
      )}

      <ProjectDialogs {...projectManagement.dialogs} />

      <FirstSaveDialog
        open={sessionIndex.pendingSave !== null}
        onOpenChange={(open) => {
          if (!open) sessionIndex.cancelSave();
        }}
        onConfirm={sessionIndex.confirmSave}
      />

      <DeleteSessionDialog
        open={sessionIndex.pendingDelete !== null}
        onOpenChange={(open) => {
          if (!open) sessionIndex.cancelDelete();
        }}
        machineName={
          deleteTargetMachine
            ? deviceDisplayName(deleteTargetMachine)
            : undefined
        }
        machineOnline={deleteTargetMachine?.online}
        machineKind={deleteTargetMachine?.kind}
        pending={sessionIndex.deleting}
        onConfirm={() => void sessionIndex.confirmDelete()}
      />

      {reach.resolvers}
    </AppShell>
  );
}

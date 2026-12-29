import type { SessionSummary } from "@agentre-hub/agentre-wire";
import { useId, useState, type ReactNode, type Ref } from "react";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  ArrowLeft,
  ChevronLeft,
  LayoutGrid,
  Monitor,
  MoreHorizontal,
  Square,
} from "lucide-react";
import {
  copyTextWithToast,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  ProjectGlyph,
  SessionHeaderAgentMark,
  SessionHeaderBand,
  StatusDot,
  Button,
  cn,
  useUiTranslation,
  type ProjectGlyphInfo,
  type SessionHeaderMetaPart,
} from "@agentre-hub/agentre-ui";

import AppShell from "@/components/AppShell";
import { useMobileBack } from "@/components/console/MobileNav";
import SessionConnectionIndicator from "@/components/session/SessionConnectionIndicator";
import { stopReachable } from "@/components/session/useTurnStop";
import { PHONE_HEADER_EDGE_CLASS } from "@/components/console/phoneHeaderButton";
import { useIsMobile } from "@/components/use-is-mobile";
import { useBackDismiss } from "@/hooks/use-back-dismiss";
import {
  formatRelativeTime,
  sessionStatusLabel,
  toAgentStatus,
  type SessionViewStatus,
} from "@/lib/sessionView";

export interface SessionDetailHeaderProps {
  /**
   * 整屏形态（移动端 `/chat/:conversationId`）才有返回行。嵌入形态是桌面右栏，左栏
   * 就在旁边，没有可返回的地方。
   */
  isPage: boolean;
  /**
   * 移动端整屏（沉浸形态，规格 2026-09-21-server-mobile-gaps 决策 3）：壳的顶栏与底部
   * tab 都不画，头部合成**一层**——返回 · 一行标题 · 副行「Agent · 项目 · 机器与在线
   * · 时间」· 右端控件。只在 `isPage` 时有意义；桌面的整屏形态仍是返回行 + 身份行。
   */
  immersive?: boolean;
  /** 返回行回到哪：宿主的会话列表地址（带着进来时的范围）。不给就回 `/chat`。 */
  backTo?: string;
  sid: string;
  /**
   * 头部认这条对话用的摘要：中继的实况优先，没有时退到账号镜像那一行。
   * 派生规则在 SessionDetailView 的 `identity` 那里。
   */
  identity: SessionSummary | null;
  /**
   * 解出来的 Agent（名字 + 调色板色 + 图标键），meta 行 Agent 那一段的小头像就画它。
   * 解不出（老会话、或它已不在账号里）时为 null。
   */
  agent: SessionHeaderAgent | null;
  /**
   * 名字还在路上（`agent` 为 null，但两条来路里还有没答话的那一条）。派生规则在
   * SessionDetailView 的 `agentPending`。
   *
   * 与转录那一档同一条处置：为 true 时下面那一格**不**退回状态文字。退回去的那句
   * 话注定要被换掉 —— 同一格文字先说「运行中」、身份一到原地变成 Agent 名，一拍
   * 之内说了两件不同维度的事。位置照留（状态点还在那一维此刻真知道），只是一个字
   * 都不说，等解开了一次到位地填进去。
   */
  agentPending: boolean;
  /**
   * 解出来的项目（名字 + 调色板色）。这条对话不属于任何项目、或名字还解不开时
   * 为 null —— 两种情形这一维都不摆，派生规则在 SessionDetailView 的 `project`。
   */
  project: ProjectGlyphInfo | null;
  displayTitle: string;
  machineName: string | undefined;
  /** 设备已移除时 `removedMachineLabel` 的结果：文本给两处页头，title 给悬停。 */
  machineRemoved?: { text: string; title?: string } | null;
  machineOnline: boolean | null | undefined;
  status: SessionViewStatus;
  /**
   * 这一轮在不在跑，**实时**的那一份（`turnActive`）。
   *
   * 两个读者：状态点/状态文字的「在不在跑」这一维（见下面的 `lifecycleNow`），
   * 以及「停止」——只有在跑的时候才摆得出。
   */
  running: boolean;
  /**
   * 此刻有没有待决的审批 / 提问挡在那里，**实时**的那一份。
   *
   * 与摘要上那面 `waitingForInput` 旗是同一个事实（daemon 的
   * `waitingForInput` 就写作 `len(pendingWaiters) > 0`），只是这一份跟着待决清单
   * 走、事件一到就重拉。派生在 SessionDetailView 的 `decisionPending`。
   */
  decisionPending: boolean;
  /**
   * 把这一轮停下来。状态由宿主 hook `useTurnStop` 持有，与输入框提交位那颗停止键
   * 共用；不给 = 这个后端明确报告停不了（`decodeAbortSupport` 为 false），停止键
   * 不摆。
   */
  onStop?: () => void;
  /** 已经点了停止、这一轮还没结束：停止键禁用（与输入框那颗同一格）。 */
  stopping: boolean;
  /**
   * 这条对话的模型 id（手机「对话信息」弹层里那一行）。宿主已经解好的那一份
   * （`fallbackModel`）；解不出为空串。
   */
  model?: string;
  /** 手机「对话信息」弹层里的删除（见 SessionDetailView 的同名 prop）。桌面不读。 */
  onDelete?: () => void;
  /**
   * 画的是本地存着的那一页，新的还没到（规格 2026-11-25 决策 A5）：手机页头的状态点
   * 置灰、状态字写「同步中」，新的一到就复原。不给 = 原样。桌面不读。
   */
  syncing?: boolean;
  /**
   * 连了约 20 秒仍没连上（规格 E1）：状态改写「连不上」并给「立即重试」（接 `onRetry`）。
   * 不给 = 原样（连接中 / 重连中）。
   */
  unreachable?: boolean;
  onRetry?: () => void;
  /** 「工具」入口：窗口放不下停靠时才给（手机、窄的会话区）；停靠时入口是图标条。 */
  toolsButton?: ToolsButtonProps;
}

/** meta 行小头像要的那三样：与账号 Agent 清单（/v1/workspace/agents）同名同形。 */
export interface SessionHeaderAgent {
  name: string;
  avatar_color?: string;
  /** 图标或预设的持久化 key（`avatar_icon` 原样）；解 key 那一步在共享包里。 */
  avatar_icon?: string;
}

/**
 * 详情头部：返回行（整屏形态）+ 身份行（标题 / mono meta 行，Agent 那一段带小头像）
 * + 连接指示 + 停止。
 *
 * 「这一轮停不停得下来」整片归它：`aborting` 与 `abortTurn` 除了这颗按钮没有第二
 * 个读者。
 */
/** 回到对话列表的那一格。整屏形态的返回行、沉浸形态的头部、以及还没有头部可画的那几态共用。 */
export function SessionBackLink({
  to,
  className,
  phone = false,
}: {
  to?: string;
  className?: string;
  /** 手机页头：与其它手机页同一枚 ‹（2026-11-20 第 14 项）；桌面整屏形态仍是 ←。 */
  phone?: boolean;
}) {
  const { t } = useTranslation();
  const Icon = phone ? ChevronLeft : ArrowLeft;
  const isMobile = useIsMobile();
  const back = useMobileBack();
  const target = to ?? "/chat";
  return (
    <Link
      to={target}
      // 手机上有本站历史就退一格（与系统侧滑返回同一条路），没有才换成列表。照旧
      // 跳链接的话每点一次返回都压一格列表进历史，侧滑返回会把人带回刚离开的对话。
      // 仍是一个 <a>：读屏与长按看到的还是「回到列表」。
      onClick={
        isMobile
          ? (event) => {
              event.preventDefault();
              back(target);
            }
          : undefined
      }
      aria-label={t("session.breadcrumb.back")}
      className={cn(
        "flex size-10 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground",
        className,
      )}
    >
      <Icon className="size-5" aria-hidden="true" />
    </Link>
  );
}

/**
 * meta 行里「机器与在线」那一段。会话详情与新对话草稿共用（草稿选中的那一档必然
 * 可用，即在线）。`truncate` = 移动端一层头部：窄屏只截断机器名、不收起整段，
 * 在线二字钉住；否则整段按内容宽度摆，由容器查询那几档决定收不收。
 */
export function SessionMachineMeta({
  name,
  online,
  removed,
  truncate,
}: {
  name: string;
  online: boolean;
  removed?: { text: string; title?: string } | null;
  truncate: boolean;
}) {
  const { t } = useTranslation();
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1",
        truncate ? "min-w-0 overflow-hidden" : "shrink-0",
      )}
    >
      <Monitor
        aria-hidden="true"
        className={cn("size-3", truncate && "shrink-0")}
      />
      {truncate ? (
        <span className="truncate" title={removed?.title}>
          {name}
        </span>
      ) : (
        <span title={removed?.title}>{name}</span>
      )}
      <span
        className={cn(
          truncate && "shrink-0",
          removed
            ? "text-muted-foreground"
            : online
              ? "text-status-running-text"
              : "text-muted-foreground",
        )}
      >
        {removed
          ? t("session.breadcrumb.removed")
          : online
            ? t("session.breadcrumb.online")
            : t("session.breadcrumb.offline")}
      </span>
    </span>
  );
}

/**
 * 整屏形态里还没有头部可画的那几态（认机器中 / 找不到 / 读不到 / 机器名单取不到）的壳。
 *
 * 移动端这几态同样走沉浸形态（决策 3）：顶栏与底部 tab 都不在，于是返回得自己摆，
 * 否则装成 PWA 的用户会困在一屏「找不到」上。返回那一格与落地后头部里的同高同位，
 * 认出来之后换成真头部时它不跳。桌面照旧是带顶栏的壳。
 */
export function SessionPageStateShell({
  backTo,
  children,
}: {
  backTo?: string;
  children: ReactNode;
}) {
  const isMobile = useIsMobile();
  if (!isMobile) return <AppShell>{children}</AppShell>;
  return (
    <AppShell flush immersive>
      <div className="flex h-full min-h-0 flex-col">
        {/* 与落地后的手机页头同高（52px）同色：认出来之后换成真头部时它不跳。 */}
        <div className="flex h-[52px] shrink-0 items-center bg-sheet px-5">
          <SessionBackLink
            to={backTo}
            className={cn("size-11", PHONE_HEADER_EDGE_CLASS.start)}
            phone
          />
        </div>
        {/* 与非 flush 壳的主区同一副内边距与滚动：这几态原本就排在那里面。 */}
        <div className="flex min-h-0 flex-1 flex-col overflow-y-auto px-4 py-5">
          {children}
        </div>
      </div>
    </AppShell>
  );
}

/**
 * 把会话号交给剪贴板。
 *
 * 交的是**裸号**，不带 `#`：复制出来是要拿去搜 daemon 日志、查 `agent_sessions`、
 * 或者贴给别人的，多一个字符每次都得手动删掉。
 *
 * 回执只能是 toast —— 菜单一选就关，内联的「已复制」没有地方留（设备指引那处
 * 的按钮一直在屏上，所以那边才用得起内联态）。所以走共享包的 `copyTextWithToast`
 * 而不是自己拼一遍：复制不成时它给的说明恰好是本站最常撞上的那一种 ——
 * `http://<局域网 IP>:port` 不是安全上下文，`navigator.clipboard` 整个对象都不
 * 存在，`execCommand` 也兜不住。谎报成功比复制失败更糟：用户会带着一个空剪贴板
 * 去粘贴，而屏幕刚说过复制好了。
 */
async function copySessionId(
  sid: string,
  t: (key: string) => string,
): Promise<void> {
  await copyTextWithToast(String(sid), {
    successTitle: t("session.menu.sessionIdCopied"),
    errorTitle: t("session.menu.copySessionIdFailed"),
  });
}

/** 通道正在（重）连——「连不上」只在这两档里才成立。 */
function connectingNow(status: SessionViewStatus): boolean {
  return status === "connecting" || status === "reconnecting";
}

/** 手机页头状态字落在哪一档（与 toAgentStatus 的点色是两件事：这里只管说哪句话）。 */
function phoneStatusWord(
  t: (key: string, opts?: Record<string, unknown>) => string,
  input: {
    status: SessionViewStatus;
    running: boolean;
    stopping: boolean;
    bgRunning: boolean;
    decisionPending: boolean;
    lifecycleState: string | undefined;
    lastMessageAt: number | undefined;
    language: string;
  },
): string {
  const { status } = input;
  // 通道正在（重）连：此刻其余各维都观察不到，先说通道。
  if (status === "connecting" || status === "reconnecting")
    return t("session.phoneHeader.status.connecting");
  // 设备已从账号移除：只写「已移除」，不提离线（那是等它上线，这一档不是）。
  if (status === "deviceRevoked") return t("session.breadcrumb.removed");
  // 机器离线 / App 没开：页头只写「离线」（规格 H5，对比稿 v10 B）。「N 分钟前」是这条
  // 对话最后一次活动，与机器最后在线的时间不是一回事，并排写出来就是互相打架；
  // 最后在线交给底部只读带说。
  if (status === "machineOffline" || status === "desktopAppNotRunning") {
    return t("session.phoneHeader.status.offlineNoTime");
  }
  if (status === "pinnedAgentredUnavailable") {
    return input.lastMessageAt
      ? t("session.phoneHeader.status.offline", {
          time: formatRelativeTime(input.lastMessageAt, input.language),
        })
      : t("session.phoneHeader.status.offlineNoTime");
  }
  if (input.running && input.stopping)
    return t("session.phoneHeader.status.stopping");
  if (input.decisionPending) return t("session.phoneHeader.status.waiting");
  if (input.bgRunning) return t("session.phoneHeader.status.running");
  if (input.lifecycleState === "failed")
    return t("session.phoneHeader.status.failed");
  if (input.running) return t("session.phoneHeader.status.running");
  if (!input.lifecycleState || input.lifecycleState === "idle")
    return t("session.phoneHeader.status.idle");
  // interrupted 等：沿用共享的生命周期词，不在这里另造。
  return sessionStatusLabel({ lifecycleState: input.lifecycleState }, t);
}

/**
 * 手机页头（规格 2026-11-05 对话页）：一行「返回 · 标题 · ⋯」，标题下副标题
 * 「● 状态 · Agent · 机器」。不放停止（停止留在输入框，两处共用 `useTurnStop`）；
 * 项目、模型、最后活动与复制对话号收进 ⋯ 打开的底部弹层「对话信息」。
 */
function PhoneSessionHeader({
  backTo,
  sid,
  identity,
  agent,
  project,
  displayTitle,
  machineName,
  status,
  running,
  decisionPending,
  stopping,
  model,
  onDelete,
  syncing = false,
  unreachable = false,
  onRetry,
  toolsButton,
}: SessionDetailHeaderProps) {
  const { t, i18n } = useTranslation();
  const { t: uiT } = useUiTranslation();
  const bgRunning = agentsWorking(identity);
  const [infoOpen, setInfoOpen] = useState(false);
  // 系统返回先关对话信息（D1）。
  useBackDismiss(infoOpen, () => setInfoOpen(false));

  const statusKnown = Boolean(
    identity?.lifecycleState || running || bgRunning || decisionPending,
  );
  const agentStatus = toAgentStatus({
    lifecycleState: running ? "running" : (identity?.lifecycleState ?? "idle"),
    waitingForInput: decisionPending,
    bgRunning,
  });
  // 本地那一页上的状态是上一次的事，新的到之前不当真；离线那几档说的是此刻的通道，
  // 照旧说。
  const showSyncing =
    syncing &&
    status !== "machineOffline" &&
    status !== "desktopAppNotRunning" &&
    status !== "pinnedAgentredUnavailable" &&
    status !== "deviceRevoked" &&
    status !== "loggedOut";
  const stuck = unreachable && !!onRetry && connectingNow(status);
  const word = stuck
    ? t("session.status.unreachable")
    : showSyncing
      ? t("session.phoneHeader.status.syncing")
      : phoneStatusWord(t, {
          status,
          running,
          bgRunning,
          stopping,
          decisionPending,
          lifecycleState: identity?.lifecycleState,
          lastMessageAt: identity?.lastMessageAt,
          language: i18n.language,
        });
  const connecting = connectingNow(status);

  // 状态字与 Agent 名在窄屏上截断而不收起：两段都声明可缩（共享包的段默认 shrink-0）。
  const metaParts: SessionHeaderMetaPart[] = [
    {
      key: "status",
      shrink: true,
      node: (
        <span
          role={connecting ? "status" : undefined}
          aria-live={connecting ? "polite" : undefined}
          data-testid="session-detail-status"
          data-syncing={showSyncing || undefined}
          className="inline-flex min-w-0 items-center gap-1.5"
        >
          {statusKnown &&
            (showSyncing ? (
              <span className="inline-flex opacity-50 grayscale">
                <StatusDot status={agentStatus} size="xs" />
              </span>
            ) : (
              <StatusDot status={agentStatus} size="xs" />
            ))}
          <span className="truncate">{word}</span>
          {stuck && (
            // 44px 高的点按区靠负边距伸出副标题行，不撑高 52px 的页头。
            <button
              type="button"
              data-testid="session-detail-retry"
              onClick={onRetry}
              className="-my-3 inline-flex min-h-11 shrink-0 cursor-pointer items-center px-1 font-medium text-primary-text outline-none hover:underline focus-visible:focus-outline"
            >
              {t("session.status.retryNow")}
            </button>
          )}
        </span>
      ),
    },
  ];
  // 名字还在路上或解不出时这一段不画：副标题里状态字已经说了该说的。
  if (agent?.name) {
    metaParts.push({
      key: "agent",
      shrink: true,
      node: <span className="min-w-0 truncate">{agent.name}</span>,
    });
  }
  // 机器名不进副行（2026-11-20）：各段按自身宽度比例一起收缩，最长的机器名留得最多，
  // 状态字与 Agent 名反被截成「空..」「Claude ...」。它在 ••• 的信息面板里。

  // 与列表行长按菜单里的「删除」同一句（共享包的行菜单词）。
  const deleteLabel = uiT("sessionRow.menu.delete");
  const empty = t("session.phoneHeader.info.empty");
  const rows: { key: string; label: string; value: string }[] = [
    {
      key: "project",
      label: t("session.phoneHeader.info.project"),
      value: project?.name ?? empty,
    },
    {
      key: "machine",
      label: t("session.phoneHeader.info.machine"),
      value: machineName ?? empty,
    },
    {
      key: "model",
      label: t("session.phoneHeader.info.model"),
      value: model || empty,
    },
    {
      key: "lastActive",
      label: t("session.phoneHeader.info.lastActive"),
      value: identity?.lastMessageAt
        ? formatRelativeTime(identity.lastMessageAt, i18n.language)
        : empty,
    },
  ];

  return (
    <div
      data-testid="session-detail-header"
      // relative：连接指示器的进度条按头部定位，铺满它的底边。
      // 手机页头统一 52px（2026-11-20 第 14 项）。底色是 --sheet 白：iOS 主屏幕 App 的
      // default 状态栏由系统画成纯白、页面改不了，灰的 sheet-header 夹在白状态栏与白转录
      // 之间就成了一条断开的色带。不画分隔线（无边框规则）：正文滚到页头底下时，
      // 由转录滚动带上沿那段渐隐（transcript-fade-top）把它淡掉。
      className="relative flex h-[52px] shrink-0 flex-col bg-sheet px-5"
    >
      <SessionHeaderBand
        testId="session-detail-identity"
        metaTestId="session-detail-meta"
        className="h-[52px] bg-sheet"
        leading={
          <SessionBackLink
            to={backTo}
            className={cn("size-11", PHONE_HEADER_EDGE_CLASS.start)}
            phone
          />
        }
        title={displayTitle}
        meta={metaParts}
        actions={
          <>
            <SessionConnectionIndicator status={status} barOnly />
            {toolsButton ? <ToolsButton {...toolsButton} touch /> : null}
            <Button
              variant="ghost"
              size="icon-sm"
              className="-mr-4 size-11"
              aria-label={t("session.menu.more")}
              data-testid="session-detail-menu-trigger"
              onClick={() => setInfoOpen(true)}
            >
              <MoreHorizontal aria-hidden="true" className="size-5" />
            </Button>
          </>
        }
      />
      <DialogShell open={infoOpen} onOpenChange={setInfoOpen} size="sm">
        <DialogShellHeader
          title={t("session.phoneHeader.info.title")}
          onClose={() => setInfoOpen(false)}
        />
        <DialogShellBody>
          <dl className="flex flex-col gap-3 text-sm">
            {rows.map((row) => (
              <div
                key={row.key}
                className="flex items-baseline justify-between gap-4"
              >
                <dt className="shrink-0 text-muted-foreground">{row.label}</dt>
                <dd className="min-w-0 truncate text-right text-foreground">
                  {row.value}
                </dd>
              </div>
            ))}
          </dl>
        </DialogShellBody>
        <DialogShellFooter stack>
          <Button
            variant="outline"
            className="h-11 w-full"
            onClick={() => {
              void copySessionId(sid, t);
              setInfoOpen(false);
            }}
          >
            {t("session.menu.copySessionId")}
          </Button>
          {onDelete ? (
            // 与列表行长按菜单里的「删除」同一句、同一个确认层（宿主给的 onDelete）。
            <Button
              variant="outline"
              className="h-11 w-full text-destructive"
              onClick={() => {
                setInfoOpen(false);
                onDelete();
              }}
            >
              {deleteLabel}
            </Button>
          ) : null}
        </DialogShellFooter>
      </DialogShell>
    </div>
  );
}

interface ToolsButtonProps {
  ref: Ref<HTMLButtonElement>;
  /** 弹层开着。 */
  open: boolean;
  /** 有窗口要留意：按钮上带圆点。 */
  alert: boolean;
  onOpen: () => void;
}

function ToolsButton({
  ref,
  open,
  alert,
  onOpen,
  touch = false,
}: ToolsButtonProps & { touch?: boolean }) {
  const { t: uiT } = useUiTranslation();
  const label = uiT("toolWindowSheet.title");
  const alertLabel = uiT("toolWindowSheet.alert");
  const alertId = useId();
  return (
    <Button
      ref={ref}
      variant="ghost"
      size="icon-sm"
      className={cn("relative cursor-pointer", touch && "size-11")}
      aria-label={label}
      aria-haspopup="dialog"
      aria-expanded={open}
      aria-describedby={alert ? alertId : undefined}
      data-testid="session-tools-button"
      onClick={onOpen}
    >
      <LayoutGrid aria-hidden="true" className={touch ? "size-5" : "size-4"} />
      {alert ? (
        <>
          <span
            data-testid="session-tools-alert"
            aria-hidden="true"
            className={cn(
              "absolute size-2 rounded-full bg-status-waiting",
              touch ? "top-2 right-2" : "top-0.5 right-0.5",
            )}
          />
          <span id={alertId} className="sr-only">
            {alertLabel}
          </span>
        </>
      ) : null}
    </Button>
  );
}

/**
 * 主对话那一轮之外还有 AI 在干活（子代理、派出去的任务）。状态同样是「运行中」，但没有轮次
 * 可停，所以不并进 `running`。
 */
function agentsWorking(identity: SessionSummary | null): boolean {
  return (identity?.backgroundWork?.agents ?? 0) > 0;
}

export default function SessionDetailHeader(props: SessionDetailHeaderProps) {
  // 手机整屏（沉浸）形态是另一副页头；桌面与嵌入形态走下面这一副，不变。
  if (props.isPage && props.immersive) return <PhoneSessionHeader {...props} />;
  return <DesktopSessionHeader {...props} />;
}

function DesktopSessionHeader({
  isPage,
  backTo,
  sid,
  identity,
  agent,
  agentPending,
  project,
  displayTitle,
  machineName,
  machineRemoved,
  machineOnline,
  status,
  running,
  decisionPending,
  onStop,
  stopping,
  unreachable = false,
  onRetry,
  toolsButton,
}: SessionDetailHeaderProps) {
  const { t, i18n } = useTranslation();
  const bgRunning = agentsWorking(identity);

  /**
   * 头部认这条对话此刻是什么状态。三个**输入**各有自己的来路，判定与文案仍各自只有
   * 一处（`toAgentStatus` / `sessionStatusLabel`）—— 这里只负责把最新的那三样喂进去。
   *
   * 「在不在跑」认 `running`（`turnActive`）：run/steer 选路与转录的三点认的也是它，
   * 这一屏关于这件事只有那一个答案。快照答不出它 —— 自己发出去的一轮、别的端开起来
   * 的一轮都发生在两次取数之间。
   *
   * 「有没有东西等你按」认 `decisionPending`（实时待决清单），**不**认快照上那面旗，
   * 也不再在跑的时候把这一档让掉。让掉的理由从前是「那面旗在跑的时候必然过期」，
   * 而现在这一维有了自己的实时来路；而且让掉本身是错的：待决挡住的那一轮在 daemon
   * 眼里仍是 running，于是一条卡在审批上的对话，左栏是黄的（共享包
   * `computeAttention` 把「等你按」排在「在跑」之前）、头部却是绿的。
   *
   * 生命周期的其余各维（interrupted / failed / idle）没有实时来路，照旧读快照 ——
   * 但那份快照现在每一轮落定都会重取（见 SessionDetailView 那只轮次边界的 effect），
   * 不再是打开时那一瞬。所以这里把它**原样**交给 `toAgentStatus`，不再自己折一遍：
   * 从前那道「只留 interrupted、其余作 idle」的折叠会把 failed 也读成闲置，而左栏
   * 同一条对话是红的。
   */
  const statusNow = {
    lifecycleState: running ? "running" : (identity?.lifecycleState ?? "idle"),
    waitingForInput: decisionPending,
    bgRunning,
  };

  /** mono meta 行的各段。只有拿得出来的才进来（分隔符由顶带夹在两段之间）。 */
  /** `hideAt` = 窄档先收哪一段（决策 4）。收起的那一段在别处还说得出。 */
  const metaParts: SessionHeaderMetaPart[] = [];
  const machinePart: SessionHeaderMetaPart | null = machineName
    ? {
        key: "machine",
        // 最先收：机器名在返回行与设备页里都还在，这一行不是它唯一的出处。
        hideAt: "@max-[560px]/header:hidden",
        node: (
          <SessionMachineMeta
            name={machineName}
            online={machineOnline !== false}
            removed={machineRemoved}
            truncate={false}
          />
        ),
      }
    : null;
  /** 这一维说得出来才有状态（老会话可能既没有生命周期、也不在跑）。 */
  const statusKnown = Boolean(
    identity?.lifecycleState || running || bgRunning || decisionPending,
  );
  const agentStatus = statusKnown ? toAgentStatus(statusNow) : null;
  if (statusKnown || agent) {
    metaParts.push({
      key: "agent",
      node: (
        <span
          data-testid="session-detail-status"
          className="inline-flex shrink-0 items-center gap-1.5"
        >
          {/* 认得出 Agent：共享包的小头像 + 角上的状态点（与桌面端同一份，空闲不挂点）；
              认不出：只剩那枚状态点。 */}
          {agent ? (
            <SessionHeaderAgentMark
              name={agent.name}
              color={agent.avatar_color}
              iconKey={agent.avatar_icon}
              status={agentStatus}
              badgeTestId="session-detail-status-badge"
            />
          ) : (
            agentStatus && <StatusDot status={agentStatus} size="xs" />
          )}
          {/* 状态不只靠颜色：四个态都有可见文字（session.list.*）。Agent 名**问过之后**
              仍认不出来时（老会话没有 agentSyncId、或它已不在账号里）退回状态文字，
              不填占位名；还没问出来（agentPending）则闭嘴等，见那个 prop 的说明。 */}
          {agent?.name ??
            (agentPending ? "" : sessionStatusLabel(statusNow, t))}
        </span>
      ),
    });
  }
  if (project) {
    metaParts.push({
      key: "project",
      // 机器之后收（决策 4）：项目在左栏索引的行上还说得出（RowSecondaryLine 的
      // project 那一段），断点与桌面端 chat-panel-header 的 topline 取同一个。
      hideAt: "@max-[420px]/header:hidden",
      // 项目名是这一行里唯一截断的长名，只有它可缩（共享包的段默认 shrink-0）。
      shrink: true,
      node: (
        <span className="inline-flex min-w-0 items-center gap-1">
          {/* 项目在索引里只有**一枚**字形（组头 24px、行首 14px、时间轴第二行
              那一半都是它）。头部是第四处，画一枚通用文件夹就会让同一个项目在
              左栏与这里长成两个样子。尺寸取行里那一档，与旁边的 mono 小字齐。 */}
          <span className="inline-flex size-3.5 shrink-0 items-center justify-center">
            <ProjectGlyph
              project={project}
              className="size-full rounded-sm text-[8px]"
            />
          </span>
          <span className="truncate">{project.name}</span>
        </span>
      ),
    });
  }
  if (identity?.lastMessageAt) {
    metaParts.push({
      key: "updated",
      node: (
        <time
          dateTime={new Date(identity.lastMessageAt).toISOString()}
          className="shrink-0"
        >
          {formatRelativeTime(identity.lastMessageAt, i18n.language)}
        </time>
      ),
    });
  }
  if (machinePart) metaParts.push(machinePart);

  return (
    <div
      data-testid="session-detail-header"
      // relative：连接指示器的那条进度条按头部定位，铺满它的底边（决策 2）。
      //
      // 两种形态的外层不同高：整屏形态要在身份行之上再摆一行返回行，所以是
      // 「返回行 + 身份行」两段加一圈内边距；嵌入形态没有返回行，外层就**是**那条
      // 56px 顶带 —— 不带那圈 `py-2.5`，否则把顶带撑高，什么都没多装。
      //
      // 沉浸形态只有那一条 56px 的带（返回收进它的 leading 槽），与嵌入形态同高。
      //
      // 不画底线（规格 2026-10-15「无边框改版」），但顶带自成一层（2026-10-20）：
      // 整个头部区域铺 `bg-sheet-header`，含左右内边距与整屏形态的返回行，靠色阶
      // 与转录分开，不是一条内缩的色带。
      className={cn(
        "relative flex shrink-0 flex-col bg-sheet-header px-5",
        isPage ? "gap-2 py-2.5" : "h-14",
      )}
    >
      {isPage && (
        /* 整屏形态的返回行（屏 22）：返回列表 + 机器名与在线状态。 */
        <nav
          aria-label={t("session.breadcrumb.back")}
          className="flex flex-wrap items-center gap-2 text-sm"
        >
          <SessionBackLink to={backTo} />
          <span
            className="truncate font-semibold text-foreground"
            title={machineRemoved?.title}
          >
            {machineName ?? ""}
          </span>
          <span
            className={
              machineRemoved
                ? "text-muted-foreground"
                : machineOnline === false
                  ? "text-destructive-text"
                  : "text-status-waiting-text"
            }
          >
            {machineRemoved
              ? t("session.breadcrumb.removed")
              : machineOnline === false
                ? t("session.breadcrumb.offline")
                : t("session.breadcrumb.online")}
          </span>
          <span className="flex-1" />
          {/* 这里曾经是「关注 / 取消关注」那个书签开关。它随决策 5 一起作废：
              收进账号现在叫**保存**，入口在索引的机器轴那一档（决策 11），
              而且第一次保存要先说清楚内容会被存到服务器上（决策 2）——一个
              顶栏图标表达不了这件事。 */}
        </nav>
      )}

      {/*
        详情头部，与桌面端 chat-panel 的 toolbar 同形：两行（标题 / mono meta 行，
        Agent 那一段打头一枚小头像）+ 停止。

        此前只有三样：标题、一枚状态胶囊、「机器 · 在线」——打开一条对话看不出是哪个
        Agent 在跑、上一次动是什么时候，也没有办法把跑飞的一轮停下来。

        **项目**那一维在这里（顺序与索引一致：Agent → 项目 → 机器）。它一度不摆，
        理由是「SessionSummary 上没有它」—— 线格式后来补上了 projectSyncId，账号
        镜像那一行也带着服务端就地判定的 project_sync_id，于是不再需要猜：解得出
        名字才摆，解不出就整段省略。
      */}
      {/* 身份行整块是共享包的 `SessionHeaderBand` —— 与桌面端 chat-panel-header
          同一副外壳（规格 2026-08-23 决策 2/3）：56px 写死、标题一行、整块垂直居中，
          标题长短不再改变它；`@container/header` 让 meta 行按**这一带的实际宽度**
          分档降级，而不是靠 flex-wrap 折行把头部撑高（决策 4）。 */}
      <SessionHeaderBand
        testId="session-detail-identity"
        metaTestId="session-detail-meta"
        // 桌面的页面形态标题由 AppShell TopBar 呈现，不在这里重复。
        title={isPage ? undefined : displayTitle}
        meta={metaParts}
        actions={
          <>
            {/* 正在连 / 正在重连（决策 2）：横幅不再承担这两个状态，它们在这里。
                `connected` 与 B / C 档下这一枚不渲染，头部因此不会常驻一块噪音。 */}
            <SessionConnectionIndicator
              status={status}
              unreachable={unreachable}
              onRetry={onRetry}
            />
            {/* 停止：wire 上一直有 runtime.abort，这一端真发得出去。只在这一轮真的
                在跑的时候摆——闲着的时候没有什么可停；后端明确停不了时宿主不给
                onStop，也不摆。点下去之后禁用到这一轮结束（不是请求返回）。 */}
            {running && onStop && (
              <Button
                variant="outline"
                size="sm"
                data-testid="session-detail-stop"
                disabled={stopping || !stopReachable(status)}
                onClick={onStop}
              >
                <Square aria-hidden="true" className="size-3.5" />
                {t("session.abort")}
              </Button>
            )}
            {toolsButton ? <ToolsButton {...toolsButton} /> : null}
            {/* 更多操作。形态跟桌面端 chat-panel-header 同一套：**点击**打开的下拉。
                右键那份在左栏的行上（SessionIndex 的 RowContextMenu），而右栏正读着
                这条对话时没有「哪一行」可点。

                这颗按钮此前不摆，理由写在 SessionDetailView 的抬头：画板里那几样在
                协议上没有对应物，点开全是灰项不如不摆。复制会话号把这条理由破了 ——
                号就在这一屏手里，不需要任何协议支持，而它恰恰是排查时第一件要的
                东西（对 daemon 日志、查 agent_sessions、跟人报问题）。 */}
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  aria-label={t("session.menu.more")}
                  data-testid="session-detail-menu-trigger"
                >
                  <MoreHorizontal aria-hidden="true" className="size-4" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="min-w-[160px]">
                <DropdownMenuItem onSelect={() => void copySessionId(sid, t)}>
                  {t("session.menu.copySessionId")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </>
        }
      />
    </div>
  );
}

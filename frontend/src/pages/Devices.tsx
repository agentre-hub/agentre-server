import {
  rpcMethods,
  sessionCountsFromProtobuf,
} from "@agentre-hub/agentre-wire";
import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type ReactNode,
} from "react";
import { Link, Navigate, useParams, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  ChevronDown,
  ChevronRight,
  ChevronUp,
  Cpu,
  Ellipsis,
  MessageSquare,
  MoreVertical,
  Plus,
} from "lucide-react";
import type { LucideIcon } from "lucide-react";
import {
  Button,
  DeviceLabel,
  DeviceListRow,
  DeviceSortableList,
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
  Input,
  Skeleton,
  SortableDevice,
  cn,
  deviceLabelText,
  moveDeviceOrder,
  useUiTranslation,
  type DeviceDetailPorts,
  type DeviceListItemView,
  type DeviceLabelParts,
  type DeviceLocalPathDTO,
  type DeviceProjectOptionView,
  type DeviceRowDragBinding,
} from "@agentre-hub/agentre-ui";
import { toast } from "sonner";
import { Card } from "@/components/ui/card";
import { CardLoadError, StatusMark } from "@/components/console";
import type { StatusTone } from "@/components/console";
import { AddDeviceGuide } from "@/components/AddDeviceGuide";
import { DevicePortForward } from "@/components/devices/DevicePortForward";
import {
  DeviceUpgradePanel,
  DeviceVersionBadge,
  deviceVersionState,
  deviceVersionText,
} from "@/components/devices/DeviceUpgrade";
import AppShell, { IdentityUnstableStrip } from "@/components/AppShell";
import { ConfirmSheet } from "@/components/console/ConfirmSheet";
import {
  PhoneHeaderButton,
  PhonePage,
  PhonePageHeader,
} from "@/components/PhonePageHeader";
import { useIsMobile } from "@/components/use-is-mobile";
import { useAccountChannel } from "@/hooks/use-account-channel";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { useBackDismiss, useBackDismissOpen } from "@/hooks/use-back-dismiss";
import { useLatestRelease } from "@/hooks/use-latest-release";
import { useMe } from "@/hooks/use-me";
import { useRelayChannel } from "@/hooks/use-relay";
import { machineTarget } from "@/lib/relayTarget";
import {
  AccountChannelDevicePresence,
  AccountChannelSyncVersion,
} from "@/lib/accountChannel";
import { api } from "@/lib/api";
import { DEVICE_KIND_ICONS, deviceKindLabel } from "@/lib/deviceKind";
import {
  deviceDisplayName,
  deviceLabelLookup,
  groupCliChildren,
  fetchDevices,
  renameDevice,
  revokeDevice,
  runsSessions,
  type DeviceItem,
} from "@/lib/devices";
import { formatRelativeTime } from "@/lib/sessionView";
import { deviceCLIPath } from "@/lib/cliModels";
import {
  createDeviceProjectPathPort,
  fetchDeviceHeldPaths,
} from "@/lib/projectPorts";
import { fetchProjects } from "@/lib/projects";
import { focusedDevice } from "@/lib/deviceFocus";
import {
  dispatchDeviceViews,
  fetchDeviceFacts,
  fetchDevicePrefs,
  refreshDeviceFactsOnMachine,
  saveDeviceLabels,
  saveDeviceOrder,
  setDeviceCLIPath,
  type DeviceFactsItem,
  type DevicePref,
} from "@/lib/devicePrefs";

interface RunnableAgentItem {
  sync_id: string;
  name: string;
  /** 这台在能跑它的设备里的位次（派发顺序，1 = 默认落到这台）。 */
  rank: number;
}

interface ProjectItem {
  sync_id: string;
  name: string;
  configured: boolean;
}

interface DeviceDetail {
  device_id: number;
  kind: string;
  runnable_agents?: RunnableAgentItem[];
  projects: ProjectItem[];
}

/**
 * 这台设备在能跑那名成员的设备里排第几（派发顺序，不带项目）：第一台就是不指定设备时
 * 默认落到的那台。
 */
function rankText(
  rank: number,
  t: (key: string, opts?: Record<string, unknown>) => string,
): string {
  return rank === 1
    ? t("device.manage.rankDefault")
    : t("device.manage.rankLabel", { rank });
}

/** relay session.list 解析出的会话计数（含副行要的 running 数）。 */
interface SessionCounts {
  total: number;
  waiting: number;
  running: number;
}

const ACTIVE = 1;
const KIND_AGENTRED = "agentred";
const KIND_DESKTOP = "desktop";
/** agrctl 的账号对端：调用方而不是执行机，没有在线/离线，只有最近使用时间。 */
const KIND_CLI = "cli";

/**
 * 「最后在线」的相对形态。
 *
 * 与全站其余各处（会话索引、状态横幅、总览、组织面详情头）同一套：
 * `formatRelativeTime` + `title` 挂绝对时刻。
 * 绝对时刻不丢，退到 title 上，见 lastActiveTitle。
 */
function formatLastActive(ms: number, locale: string): string {
  if (!ms) return "—";
  return formatRelativeTime(ms, locale);
}

/** 那一行 meta 的 title：相对时刻读得快，绝对时刻仍然要拿得到。 */
function lastActiveTitle(ms: number): string | undefined {
  return ms ? new Date(ms).toLocaleString() : undefined;
}

/** 行首状态点（装饰）：online=运行绿，其余=中性灰。颜色不是状态的唯一表达—— */
function statusDotClass(d: DeviceItem): string {
  if (d.status !== ACTIVE) return "bg-muted-foreground/70";
  return d.online ? "bg-status-running" : "bg-muted-foreground/70";
}

function statusTone(d: DeviceItem): StatusTone {
  if (d.status !== ACTIVE) return "idle";
  return d.online ? "running" : "idle";
}

function statusLabel(
  d: DeviceItem,
  t: (key: string, opts?: Record<string, unknown>) => string,
  locale: string,
): string {
  if (d.status !== ACTIVE) return t("device.manage.statusRevoked");
  if (d.kind === KIND_CLI) {
    return t("device.manage.statusLastUsed", {
      time: formatLastActive(d.last_seen_at, locale),
    });
  }
  return d.online
    ? t("device.manage.statusOnline")
    : d.kind === KIND_DESKTOP
      ? t("device.manage.desktopAppNotRunningShort")
      : t("device.manage.statusOffline");
}

/** 设备是否可撤销：撤销端点只认属于本账号的 ACTIVE 设备；已撤销的没有凭据可撤。 */
function isRevocable(d: DeviceItem): boolean {
  return d.status === ACTIVE;
}

/**
 * 一台目标设备（桌面端或 agentred）的会话计数（总条数 / 等待处理 / 在跑）。
 * server 一条会话都不存（硬不变量），唯一真相源是那台设备的 relay session.list ——
 * 现连现问，展开时才挂载，收起即断开；问不到就返回 null，调用方不得编数字。
 *
 * 「在跑」数是设备卡副行 cardSummary 的 {{m}}；「对话」一节用 total/waiting。
 */
function useSessionCounts(
  fingerprint: string | null,
  active: boolean,
): SessionCounts | null {
  // 设备页问的是「这台机器上有什么」：机器作用域的操作走 machine:。
  const { client, relayState } = useRelayChannel(
    fingerprint ? machineTarget(fingerprint) : null,
  );
  const [counts, setCounts] = useState<SessionCounts | null>(null);

  useAliveEffect(
    (alive) => {
      if (!active || !client || relayState !== "connected") return;
      // 问三个数,而不是把整份清单拉过来自己数:那台机器上可能有几千条对话,为了
      // 卡片上这三个数字把它们全搬过线,设备页展开一下就会卡住。
      client
        .request(rpcMethods.sessionCounts, {})
        .then((raw) => {
          if (!alive()) return;
          setCounts(sessionCountsFromProtobuf(raw));
        })
        .catch(() => {});
    },
    [active, client, relayState],
  );

  return counts;
}

/**
 * 设备行展开的详情：agentred 列「能跑的 Agent」（带档位）、「已配置的项目」与
 * 「对话」一节（下钻入口）；桌面端列项目。
 * 对话一节：两类目标复用同形入口 —— 在线给「查看这台机器 / 这个桌面端的对话」；
 * 不可达时 agentred 保留既有离线措辞，桌面端明确说明 Agentre App 没有运行并提示打开它。
 * 会话计数由外层 useSessionCounts 提供，这里不各自连一次中继。
 *
 * 只渲染真实数据；「只显示是否配置」「Agent 属于账号」这类旁白不进入产品。
 */
/**
 * 设备行的「更多操作」。
 *
 * 宽屏与窄屏两处行布局各要一个，形状完全一样——立在这里而不是把同一段 Radix
 * 组合贴两遍。菜单本身归共享包：视口封顶、内部可滚、贴边翻转、键盘语义都由它给。
 */
function DeviceRowMenu({
  id,
  name,
  onRename,
  onRevoke,
  touch = false,
}: {
  id: number;
  name: string;
  onRename: () => void;
  onRevoke: () => void;
  /** 手机详情页头：与其它手机页头同一枚 •••、44px 键。 */
  touch?: boolean;
}) {
  const { t } = useTranslation();
  // 手机上它是浮层：系统返回先关菜单、停在原页。
  const menu = useBackDismissOpen();
  return (
    <DropdownMenu {...menu}>
      <DropdownMenuTrigger asChild>
        {touch ? (
          <PhoneHeaderButton
            edge="end"
            aria-label={t("console.aria.rowActionsNamed", { name })}
            data-testid={`device-menu-${id}-trigger`}
          >
            <Ellipsis className="size-5" aria-hidden="true" />
          </PhoneHeaderButton>
        ) : (
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t("console.aria.rowActionsNamed", { name })}
            data-testid={`device-menu-${id}-trigger`}
          >
            <MoreVertical className="size-4" aria-hidden="true" />
          </Button>
        )}
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="min-w-[160px]">
        {/*
          改名排在撤销前面：它是这一行上唯一一个日常会用到的动作，而撤销是终局操作。
        */}
        <DropdownMenuItem onSelect={onRename}>
          {t("device.manage.rename")}
        </DropdownMenuItem>
        <DropdownMenuItem variant="destructive" onSelect={onRevoke}>
          {t("device.manage.revokeConfirm")}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/**
 * 设备列表首屏的骨架。
 *
 * 不用一行 `common.loading`。那行字有两个问题：**不占位置**——加载期间动作行、
 * 引导、顶栏计数全都不渲染，数据落地时一次性把内容顶下去；以及它和「这个账号一台
 * 设备都没有」看起来差不多。骨架按真实卡片的构成摆，占的正是最终布局的位置。
 *
 * 骨架自己 `aria-hidden`：正在取这件事由容器上的 `aria-busy` 说。
 */
function DeviceListSkeleton({ rows = 3 }: { rows?: number }) {
  return (
    <div data-testid="device-list-loading" aria-busy="true">
      <div
        data-testid="device-list-skeleton"
        aria-hidden="true"
        className="flex flex-col gap-2.5"
      >
        {Array.from({ length: rows }, (_, i) => (
          <div
            key={i}
            className="flex items-center gap-3 rounded-lg bg-field-fill px-4 py-3.5"
          >
            <Skeleton className="size-9 shrink-0 rounded-md" />
            <span className="flex min-w-0 flex-1 flex-col gap-2">
              <Skeleton className="h-3.5" style={{ width: `${44 - i * 8}%` }} />
              <Skeleton className="h-2.5 w-3/5" />
            </span>
            <Skeleton className="h-5 w-16 shrink-0 rounded-md" />
          </div>
        ))}
      </div>
    </div>
  );
}

/** 展开区正文的骨架：两节，各一条组标题 + 两行内容。 */
function DeviceDetailSkeleton() {
  return (
    <div data-testid="device-detail-loading" aria-busy="true">
      <div
        data-testid="device-detail-skeleton"
        aria-hidden="true"
        className="flex flex-col gap-3"
      >
        {[0, 1].map((section) => (
          <div key={section} className="flex flex-col gap-2">
            <Skeleton className="h-2.5 w-20" />
            <div className="flex flex-wrap gap-2">
              {[0, 1, 2].map((chip) => (
                <Skeleton
                  key={chip}
                  className="h-6 rounded-md"
                  style={{ width: 72 + chip * 24 }}
                />
              ))}
            </div>
          </div>
        ))}
      </div>
    </div>
  );
}

function DeviceExpandDetail({
  state,
  device,
  counts,
  t,
  locale,
  onRetry,
}: {
  state: { loading: boolean; error: unknown; data: DeviceDetail | null };
  device: DeviceItem;
  counts: SessionCounts | null;
  t: (key: string, opts?: Record<string, unknown>) => string;
  /** i18n.language。相对时刻要它，`t` 带不出来。 */
  locale: string;
  /** 详情读失败后重来一次。 */
  onRetry: () => void;
}) {
  if (state.loading) {
    return <DeviceDetailSkeleton />;
  }
  if (state.error) {
    return (
      // 「收起再展开」确实会重试（不缓存失败是刻意的），但那条出路界面上一个字都
      // 没提过，用户只会去刷新整页。
      <CardLoadError
        error={state.error}
        what={t("device.manage.detailLoadFailedWhat")}
        onRetry={onRetry}
      />
    );
  }
  const detail = state.data;
  if (!detail) return null;
  const isAgentred = detail.kind === KIND_AGENTRED;
  const isDesktop = detail.kind === KIND_DESKTOP;

  return (
    <div className="flex flex-col gap-3 pt-3">
      {isAgentred && (
        <div className="flex flex-col gap-1.5">
          <span className="font-mono text-3xs font-medium text-muted-foreground">
            {t("device.manage.runnableAgents")}
          </span>
          {(detail.runnable_agents ?? []).length === 0 ? (
            <span className="text-xs text-muted-foreground">
              {t("device.manage.noRunnableAgents")}
            </span>
          ) : (
            <div className="flex flex-wrap gap-1.5">
              {(detail.runnable_agents ?? []).map((a) => (
                <span
                  key={a.sync_id}
                  className="inline-flex items-center gap-1.5 rounded-md bg-button-fill px-1.5 py-0.5 text-xs text-muted-foreground"
                >
                  {a.name}
                  <span className="font-mono text-[9px] text-muted-foreground">
                    {rankText(a.rank, t)}
                  </span>
                </span>
              ))}
            </div>
          )}
        </div>
      )}
      <div className="flex flex-col gap-1.5">
        <span className="font-mono text-3xs font-medium text-muted-foreground">
          {t("device.manage.projects")}
        </span>
        {detail.projects.length === 0 ? (
          <span className="text-xs text-muted-foreground">
            {t("device.manage.noProjectsReported")}
          </span>
        ) : (
          <div className="flex flex-wrap gap-1.5">
            {detail.projects.map((p) => (
              <span
                key={p.sync_id}
                className={cn(
                  "inline-flex items-center gap-1.5 rounded-md px-1.5 py-0.5 text-xs",
                  p.configured
                    ? "bg-button-fill text-muted-foreground"
                    : "bg-status-waiting-bg text-status-waiting-text",
                )}
              >
                {p.name}
                <span className="font-mono text-[9px]">
                  {p.configured
                    ? t("device.manage.configured")
                    : t("device.manage.notConfigured")}
                </span>
              </span>
            ))}
          </div>
        )}
      </div>
      {(isAgentred || isDesktop) && (
        <div className="flex flex-col gap-1.5 pt-3">
          <span className="font-mono text-3xs font-medium text-muted-foreground">
            {t("device.manage.sessions")}
          </span>
          {device.online ? (
            <>
              {counts && (
                <p className="flex flex-wrap items-center gap-x-2 text-xs text-muted-foreground">
                  <span>
                    {t("device.manage.sessionCount", { count: counts.total })}
                  </span>
                  {counts.waiting > 0 && (
                    <span className="text-status-waiting-text">
                      {t("device.manage.sessionWaiting", {
                        count: counts.waiting,
                      })}
                    </span>
                  )}
                </p>
              )}
              <Link
                to={`/devices/${device.id}/sessions`}
                data-testid={`device-sessions-link-${device.id}`}
                className="inline-flex w-fit items-center text-xs font-medium text-primary-text hover:underline"
              >
                {t(
                  isDesktop
                    ? "device.manage.viewDesktopSessions"
                    : "device.manage.viewSessions",
                )}
              </Link>
            </>
          ) : (
            <p className="text-xs text-destructive-text">
              {t(
                isDesktop
                  ? "device.manage.desktopAppNotRunningDetail"
                  : "device.manage.offlineNotEnterable",
              )}
              {device.last_seen_at > 0
                ? ` ${formatRelativeTime(device.last_seen_at, locale)}`
                : ""}
            </p>
          )}
        </div>
      )}
      {/*
        端口转发：外框归本仓，与「对话」那一节同形
        （同一段留白间距）；标题与行的渲染归共享包。两类设备都答得出
        portForward.*（wire 的 host contract 同时列进 desktop 与 agentred），
        所以入口与「对话」同一条判定。
      */}
      {(isAgentred || isDesktop) && (
        <DevicePortForward
          deviceId={device.id}
          fingerprint={device.fingerprint}
          offline={!device.online}
          offlineDetail={
            device.last_seen_at > 0
              ? formatRelativeTime(device.last_seen_at, locale)
              : undefined
          }
        />
      )}
    </div>
  );
}

/** 设备行图标：从模块级常量取 kind → lucide 图标，装饰且 aria-hidden。 */
function DeviceIcon({
  Icon,
  testId,
  className,
}: {
  Icon: LucideIcon;
  testId?: string;
  className?: string;
}) {
  return <Icon aria-hidden="true" data-testid={testId} className={className} />;
}

/**
 * 桌面宽度下一台设备的行：状态点 + 设备图标 + 名 + 类型 chip +
 * 状态标记 + 副行（Meta · 项目/对话总结）+ 可展开详情 + 行级菜单。手机另是一棵树：
 * 列表行见 MobileDeviceRow，详情见 MobileDeviceDetail。接单开关、并发负载条等无真实
 * 能力的控件不渲染（也不以禁用开关冒充）。撤销在行级更多菜单里。
 */
function DeviceRow({
  d,
  label,
  isExpanded,
  onToggle,
  onRename,
  onRevoke,
  detailState,
  onRetryDetail,
  latest,
  onDevices,
  t,
  uiT,
  locale,
}: {
  d: DeviceItem;
  /** 整页名单算出的标签（同名设备靠它分开）。 */
  label: DeviceLabelParts;
  isExpanded: boolean;
  onToggle: () => void;
  onRename: () => void;
  onRevoke: () => void;
  detailState: { loading: boolean; error: unknown; data: DeviceDetail | null };
  onRetryDetail: () => void;
  /** 服务端缓存的最新发布版本；空串 = 不知道，此时卡上不下任何判断。 */
  latest: string;
  /** 升级轮询取到的新清单：回填给页面，卡上的版本因此跟着变。 */
  onDevices: (devices: DeviceItem[]) => void;
  t: (key: string, opts?: Record<string, unknown>) => string;
  /** 共享包的文案取词（设备标签那几个后缀）。 */
  uiT: (key: string, opts?: Record<string, unknown>) => string;
  /** i18n.language。相对时刻要它，`t` 带不出来。 */
  locale: string;
}) {
  // 只有展开的在线 agentred / 桌面端才去问中继；其余设备 fingerprint 传 null，不连。
  const sessionActive =
    isExpanded &&
    (d.kind === KIND_AGENTRED || d.kind === KIND_DESKTOP) &&
    d.online;
  const counts = useSessionCounts(
    sessionActive ? d.fingerprint : null,
    sessionActive,
  );
  const detail = detailState.data;
  const projectCount = detail ? detail.projects.length : null;
  // 项目数与对话在跑数缺一就不渲染副行 —— 不编数字。
  const subRow =
    projectCount !== null && counts !== null
      ? t("device.manage.cardSummary", {
          projects: projectCount,
          m: counts.running,
        })
      : null;

  // agentred 才有自更新这件事：桌面端的版本由它自己的更新流程管，控制台不插手。
  const isAgentred = d.kind === KIND_AGENTRED;
  const versionState = deviceVersionState(d, latest);

  // 版本位上画的是判定之后的说法：开发构建如实说是开发构建，而不是它自称的那个
  // 不可比的版本号。非 agentred 的行没有这项判定，原样显示自报版本。
  const versionText = isAgentred
    ? deviceVersionText(versionState, t)
    : d.version;
  // 在线的行不说时间。在线徽标来自中继的 Redis 在线登记（30 秒 TTL），而
  // `last_seen_at` 是中继保持连接期间根本不刷新的库字段——两个事实无条件并排拼在
  // 一起，就成了「在线 · linux · 0.1.0 · 1小时前」这种自相矛盾的副行。在线这件事
  // 状态点和徽标已经说完了；「上次活跃」只在它不在线、那个时刻真的是最后一次见到它
  // 的时候才有意义。
  //
  // 修的是呈现而不是刷新策略：让中继每 30 秒回写一次 last_seen_at，等于给每台设备
  // 加一条恒定写入，换来一个此刻没人需要的精确值。
  const lastActive =
    d.online || d.kind === KIND_CLI
      ? ""
      : formatLastActive(d.last_seen_at, locale);
  const meta = [d.platform, versionText, lastActive]
    .filter(Boolean)
    .join(" · ");
  // title 上挂的是同一个时刻的绝对形态，在线时同样不挂——否则悬停一下矛盾照旧。
  const metaTitle = d.online ? undefined : lastActiveTitle(d.last_seen_at);

  const revocable = isRevocable(d);

  return (
    <Card
      className="gap-0 rounded-lg bg-field-fill py-4"
      data-testid={`device-row-${d.id}`}
    >
      {/* 标题行：状态点 + 设备图标 + 名 + 类型 chip + 状态标记 */}
      <div className="flex items-center gap-3 px-5">
        <span
          aria-hidden="true"
          className={cn("size-2 shrink-0 rounded-full", statusDotClass(d))}
        />
        <DeviceIcon
          Icon={DEVICE_KIND_ICONS[d.kind] ?? Cpu}
          testId={`device-icon-${d.id}`}
          className="size-[18px] shrink-0 text-muted-foreground"
        />
        <DeviceLabel
          parts={label}
          className="flex-1 text-prose font-semibold"
          suffixClassName="font-normal text-muted-foreground"
        />
        <span className="rounded-md bg-button-fill px-1.5 py-0.5 font-mono text-3xs font-medium text-muted-foreground">
          {deviceKindLabel(d.kind, t)}
        </span>
        <StatusMark
          tone={statusTone(d)}
          label={statusLabel(d, t, locale)}
          testId={`device-status-${d.id}`}
        />
        {d.kind !== KIND_CLI && (
          <Button
            variant="ghost"
            size="icon-sm"
            data-testid={`device-expand-${d.id}`}
            aria-expanded={isExpanded}
            aria-label={
              isExpanded
                ? t("device.manage.collapse")
                : t("device.manage.expand")
            }
            onClick={onToggle}
          >
            {isExpanded ? <ChevronUp /> : <ChevronDown />}
          </Button>
        )}
        {revocable && (
          <DeviceRowMenu
            id={d.id}
            name={deviceLabelText(label, uiT)}
            onRename={onRename}
            onRevoke={onRevoke}
          />
        )}
      </div>
      {/* 副行：Meta · 项目/对话在跑（有数据才显示） */}
      <div className="flex flex-wrap items-center gap-x-2 px-5 pt-1.5">
        <span
          data-testid="device-meta"
          title={metaTitle}
          className="font-mono text-xs text-muted-foreground"
        >
          {meta}
        </span>
        {isAgentred && (
          <DeviceVersionBadge state={versionState} deviceID={d.id} />
        )}
        {subRow && (
          <span className="text-xs text-muted-foreground">{subRow}</span>
        )}
      </div>
      {isExpanded && (
        <div className="flex flex-col gap-3 px-5 pt-3">
          {isAgentred && (
            <DeviceUpgradePanel
              device={d}
              state={versionState}
              onDevices={onDevices}
            />
          )}
          <DeviceExpandDetail
            state={detailState}
            device={d}
            counts={counts}
            t={t}
            locale={locale}
            onRetry={onRetryDetail}
          />
        </div>
      )}
    </Card>
  );
}

/**
 * 参与派发的一台设备（桌面端或 agentred）：行本身归共享包（DeviceListRow——在线、类型、
 * 名称、标签、版本、系统、运行时摘要，展开是这台设备上报的情况与标签 / CLI 路径两处可编辑
 * 项），本站经插槽补上行菜单、版本徽标、升级、对话与端口转发。顺序即账号设备顺序，拖动柄
 * 与方向键都改它（控制台没有本机优先开关）。
 */
function DispatchDeviceRow({
  d,
  view,
  label,
  isExpanded,
  onToggle,
  onRename,
  onRevoke,
  detailState,
  onRetryDetail,
  latest,
  onDevices,
  ports,
  drag,
  onMoveUp,
  onMoveDown,
  now,
  t,
  uiT,
  locale,
}: {
  d: DeviceItem;
  view: DeviceListItemView;
  /** 整份名单算出的标签。 */
  label: DeviceLabelParts;
  isExpanded: boolean;
  onToggle: () => void;
  onRename: () => void;
  onRevoke: () => void;
  detailState: { loading: boolean; error: unknown; data: DeviceDetail | null };
  onRetryDetail: () => void;
  latest: string;
  onDevices: (devices: DeviceItem[]) => void;
  ports: DeviceDetailPorts;
  drag?: DeviceRowDragBinding;
  onMoveUp?: () => void;
  onMoveDown?: () => void;
  now: number;
  t: (key: string, opts?: Record<string, unknown>) => string;
  uiT: (key: string, opts?: Record<string, unknown>) => string;
  locale: string;
}) {
  const sessionActive = isExpanded && d.online;
  const counts = useSessionCounts(
    sessionActive ? d.fingerprint : null,
    sessionActive,
  );
  const isAgentred = d.kind === KIND_AGENTRED;
  const versionState = deviceVersionState(d, latest);
  // 版本位上画的是判定之后的说法（开发构建如实说是开发构建）；桌面端原样显示自报版本。
  const version = isAgentred ? deviceVersionText(versionState, t) : d.version;
  const detail = detailState.data;
  // 项目数与对话在跑数缺一就不渲染这一段 —— 不编数字。
  const subRow =
    detail && counts
      ? t("device.manage.cardSummary", {
          projects: detail.projects.length,
          m: counts.running,
        })
      : null;
  return (
    <DeviceListRow
      testId={`device-row-${d.id}`}
      device={{ ...view, version: version || undefined }}
      label={label}
      now={now}
      expanded={isExpanded}
      onExpandedChange={onToggle}
      drag={drag}
      onMoveUp={onMoveUp}
      onMoveDown={onMoveDown}
      meta={
        <>
          {isAgentred && (
            <DeviceVersionBadge state={versionState} deviceID={d.id} />
          )}
          {subRow && <span>{subRow}</span>}
        </>
      }
      menu={
        isRevocable(d) ? (
          <DeviceRowMenu
            id={d.id}
            name={deviceLabelText(label, uiT)}
            onRename={onRename}
            onRevoke={onRevoke}
          />
        ) : null
      }
      detail={ports}
      detailExtra={
        <>
          {isAgentred && (
            <DeviceUpgradePanel
              device={d}
              state={versionState}
              onDevices={onDevices}
            />
          )}
          <DeviceExpandDetail
            state={detailState}
            device={d}
            counts={counts}
            t={t}
            locale={locale}
            onRetry={onRetryDetail}
          />
        </>
      }
    />
  );
}

/** 手机行与详情页头上，几段状态文字之间的分隔。排版符号，不是文案。 */
const SEP = " · ";

/** 在线分组的判据：还有凭据、此刻连着。撤销了的与离线的同归「离线」。 */
function isOnline(d: DeviceItem): boolean {
  return d.status === ACTIVE && d.online;
}

/**
 * 手机列表的一行：图标方框 + 名字，下一行把状态
 * 写成字——「在线 · 版本 · 可以升级」/「Agentre 没有运行 · 几小时前」。整行是进入
 * 详情页的链接，不原地展开；改名、解除授权在详情页头的菜单里。
 */
function MobileDeviceRow({
  d,
  label,
  latest,
  t,
  locale,
}: {
  d: DeviceItem;
  /** 整页名单算出的标签。 */
  label: DeviceLabelParts;
  latest: string;
  t: (key: string, opts?: Record<string, unknown>) => string;
  locale: string;
}) {
  const isAgentred = d.kind === KIND_AGENTRED;
  const versionState = deviceVersionState(d, latest);
  const versionText = isAgentred
    ? deviceVersionText(versionState, t)
    : d.version;
  // 在线不说时间、离线不说版本：前者是自相矛盾的旧时刻（见 DeviceRow），后者此刻
  // 没人关心——要紧的是它什么时候还在。
  const tail = (
    d.online || d.kind === KIND_CLI
      ? [versionText]
      : [formatLastActive(d.last_seen_at, locale)]
  )
    .filter(Boolean)
    .map((part) => SEP + part)
    .join("");
  const upgrade =
    isAgentred && versionState.kind === "upgradable"
      ? SEP + t("device.manage.mobile.upgradable")
      : isAgentred && versionState.kind === "protocol-mismatch"
        ? SEP + t("device.upgrade.blockedBadge")
        : "";

  return (
    <Link
      to={`/devices/${d.id}`}
      data-testid={`device-row-${d.id}`}
      className="flex min-h-11 items-center gap-3 rounded-lg bg-field-fill px-4 py-3 outline-none focus-visible:focus-outline"
    >
      <span className="flex size-9 shrink-0 items-center justify-center rounded-md bg-button-fill">
        <DeviceIcon
          Icon={DEVICE_KIND_ICONS[d.kind] ?? Cpu}
          testId={`device-icon-${d.id}`}
          className="size-[18px] text-muted-foreground"
        />
      </span>
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        <DeviceLabel
          parts={label}
          className={cn(
            "text-sm font-medium",
            isOnline(d) ? "text-foreground" : "text-muted-foreground",
          )}
        />
        <span
          data-testid="device-meta"
          title={d.online ? undefined : lastActiveTitle(d.last_seen_at)}
          className="flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground"
        >
          <span className="shrink-0 rounded-md bg-button-fill px-1.5 py-0.5 font-mono text-3xs font-medium">
            {deviceKindLabel(d.kind, t)}
          </span>
          <span className="min-w-0 truncate">
            <span className={cn(isOnline(d) && "text-status-running-text")}>
              {statusLabel(d, t, locale)}
            </span>
            {tail}
            {upgrade && (
              <span
                className={
                  versionState.kind === "protocol-mismatch"
                    ? "text-destructive-text"
                    : "text-status-waiting-text"
                }
              >
                {upgrade}
              </span>
            )}
          </span>
        </span>
      </span>
      <ChevronRight
        aria-hidden="true"
        className="size-4 shrink-0 text-muted-foreground"
      />
    </Link>
  );
}

/** 手机上带组标题的一节：组标题就是这一节的可访问名称。 */
function MobileSection({
  label,
  children,
}: {
  label: string;
  children: ReactNode;
}) {
  const id = useId();
  return (
    <section aria-labelledby={id} className="flex flex-col gap-1.5">
      <h2 id={id} className="text-xs font-medium text-muted-foreground">
        {label}
      </h2>
      <div className="flex flex-col gap-0.5 overflow-hidden rounded-lg">
        {children}
      </div>
    </section>
  );
}

/** 详情页一节里的一行：图标方框可选，主文字 + 副文字。 */
const DETAIL_ROW =
  "flex min-h-11 items-center gap-3 bg-field-fill px-4 py-3 text-sm";

/**
 * 手机设备详情页：点列表一行逐层进入。页头返回 + 名字 + 状态行 + 行菜单；可以升级（或版本不合）
 * 时顶部一行
 * 升级动作；下面分组列出这台机器上的对话、能跑的 Agent、项目；端口转发取不到时是
 * 失败行（`DevicePortForward` 里那条 describeFailure + 复制诊断信息）。
 *
 * 详情自己取、自己持有：整个组件按设备号挂载（key），换一台就是一份新状态。
 */
function MobileDeviceDetail({
  d,
  latest,
  onDevices,
  onRename,
  onRevoke,
  t,
  locale,
}: {
  d: DeviceItem;
  latest: string;
  onDevices: (devices: DeviceItem[]) => void;
  onRename: () => void;
  onRevoke: () => void;
  t: (key: string, opts?: Record<string, unknown>) => string;
  locale: string;
}) {
  const strip = useUnstableStrip();
  const runs = runsSessions(d);
  const isAgentred = d.kind === KIND_AGENTRED;
  const isDesktop = d.kind === KIND_DESKTOP;
  const [state, setState] = useState<{
    loading: boolean;
    error: unknown;
    data: DeviceDetail | null;
  }>({ loading: runs, error: null, data: null });
  // 「重试」改的是它：effect 只在回调里写状态，不在 effect 体里同步 setState。
  const [round, setRound] = useState(0);

  useAliveEffect(
    (alive) => {
      if (!runs) return;
      api<DeviceDetail>(`/v1/workspace/device-detail?device_id=${d.id}`)
        .then((data) => {
          if (alive()) setState({ loading: false, error: null, data });
        })
        .catch((e: unknown) => {
          if (alive())
            setState({
              loading: false,
              error: e ?? new Error("device detail load failed"),
              data: null,
            });
        });
    },
    [d.id, runs, round],
  );

  const counts = useSessionCounts(
    runs && d.online ? d.fingerprint : null,
    runs && d.online,
  );

  const versionState = deviceVersionState(d, latest);
  const versionText = isAgentred
    ? deviceVersionText(versionState, t)
    : d.version;
  const subtitle = [
    statusLabel(d, t, locale),
    versionText,
    d.platform,
    d.online || d.kind === KIND_CLI
      ? ""
      : formatLastActive(d.last_seen_at, locale),
  ]
    .filter(Boolean)
    .join(SEP);
  const lastSeen =
    d.last_seen_at > 0 ? formatRelativeTime(d.last_seen_at, locale) : "";
  const detail = state.data;

  return (
    <PhonePage
      testId="device-detail-mobile"
      strip={strip}
      header={
        <PhonePageHeader
          testId="device-detail-header"
          title={deviceDisplayName(d)}
          subtitle={
            <span
              title={d.online ? undefined : lastActiveTitle(d.last_seen_at)}
              className="truncate"
            >
              {subtitle}
            </span>
          }
          trailing={
            isRevocable(d) ? (
              <DeviceRowMenu
                id={d.id}
                name={deviceDisplayName(d)}
                onRename={onRename}
                onRevoke={onRevoke}
                touch
              />
            ) : null
          }
        />
      }
    >
      <div className="flex flex-col gap-5">
        {/* 有没有这一行、留多久由面板自己定（它握着这次升级的进度）。 */}
        {isAgentred && (
          <DeviceUpgradePanel
            device={d}
            state={versionState}
            onDevices={onDevices}
            compact
          />
        )}

        {runs && (
          <MobileSection label={t("device.manage.sessions")}>
            {d.online ? (
              <Link
                to={`/devices/${d.id}/sessions`}
                data-testid={`device-sessions-link-${d.id}`}
                className={cn(
                  DETAIL_ROW,
                  "outline-none focus-visible:focus-outline-inset",
                )}
              >
                <span className="flex size-9 shrink-0 items-center justify-center rounded-md bg-button-fill">
                  <MessageSquare
                    aria-hidden="true"
                    className="size-4 text-muted-foreground"
                  />
                </span>
                <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2">
                  {counts ? (
                    <>
                      <span>
                        {t("device.manage.sessionCount", {
                          count: counts.total,
                        })}
                      </span>
                      {counts.waiting > 0 && (
                        <span className="text-status-waiting-text">
                          {t("device.manage.sessionWaiting", {
                            count: counts.waiting,
                          })}
                        </span>
                      )}
                    </>
                  ) : (
                    <span>
                      {t(
                        isDesktop
                          ? "device.manage.viewDesktopSessions"
                          : "device.manage.viewSessions",
                      )}
                    </span>
                  )}
                </span>
                <ChevronRight
                  aria-hidden="true"
                  className="size-4 shrink-0 text-muted-foreground"
                />
              </Link>
            ) : (
              <p className={cn(DETAIL_ROW, "text-xs text-muted-foreground")}>
                {t(
                  isDesktop
                    ? "device.manage.desktopAppNotRunningDetail"
                    : "device.manage.offlineNotEnterable",
                )}
                {lastSeen ? ` ${lastSeen}` : ""}
              </p>
            )}
          </MobileSection>
        )}

        {runs && state.loading && <DeviceDetailSkeleton />}
        {runs && !state.loading && state.error !== null && (
          <CardLoadError
            error={state.error}
            what={t("device.manage.detailLoadFailedWhat")}
            onRetry={() => {
              setState({ loading: true, error: null, data: null });
              setRound((n) => n + 1);
            }}
          />
        )}
        {detail && isAgentred && (
          <MobileSection label={t("device.manage.runnableAgents")}>
            {(detail.runnable_agents ?? []).length === 0 ? (
              <p className={cn(DETAIL_ROW, "text-xs text-muted-foreground")}>
                {t("device.manage.noRunnableAgents")}
              </p>
            ) : (
              (detail.runnable_agents ?? []).map((a) => (
                <div key={a.sync_id} className={DETAIL_ROW}>
                  <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                    <span className="truncate text-foreground">{a.name}</span>
                    <span className="text-xs text-muted-foreground">
                      {rankText(a.rank, t)}
                    </span>
                  </span>
                </div>
              ))
            )}
          </MobileSection>
        )}
        {detail && (
          <MobileSection label={t("device.manage.projects")}>
            {detail.projects.length === 0 ? (
              <p className={cn(DETAIL_ROW, "text-xs text-muted-foreground")}>
                {t("device.manage.noProjectsReported")}
              </p>
            ) : (
              detail.projects.map((p) => (
                <div key={p.sync_id} className={DETAIL_ROW}>
                  <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                    <span
                      className={cn(
                        "truncate",
                        p.configured
                          ? "text-foreground"
                          : "text-muted-foreground",
                      )}
                    >
                      {p.name}
                    </span>
                    <span
                      className={cn(
                        "text-xs",
                        p.configured
                          ? "text-muted-foreground"
                          : "text-status-waiting-text",
                      )}
                    >
                      {p.configured
                        ? t("device.manage.configured")
                        : t("device.manage.notConfigured")}
                    </span>
                  </span>
                </div>
              ))
            )}
          </MobileSection>
        )}

        {runs && (
          <DevicePortForward
            deviceId={d.id}
            fingerprint={d.fingerprint}
            offline={!d.online}
            offlineDetail={lastSeen || undefined}
          />
        )}
      </div>
    </PhonePage>
  );
}

/** 手机页头下的「网络不稳定」细条槽（与看板、设置同一份；壳那边配 ownStrip）。 */
function useUnstableStrip() {
  const { status } = useMe();
  return status === "unstable" ? <IdentityUnstableStrip /> : null;
}

export default function Devices() {
  const { t, i18n } = useTranslation();
  // 设备标签的后缀归共享包（agentreUi 命名空间）。
  const { t: uiT } = useUiTranslation();
  const locale = i18n.language;
  const isMobile = useIsMobile();
  // 手机上点一行进入的那台；桌面宽度下不用它。
  const { deviceId } = useParams<{ deviceId?: string }>();
  // 最新发布版本来自服务端自己的只读端点：一页问一次，各行共用同一个
  // 答案 —— 每行各问一次等于把「不知道」这件事问上 N 遍。
  const latest = useLatestRelease();
  const unstableStrip = useUnstableStrip();
  const [devices, setDevices] = useState<DeviceItem[]>([]);
  const [loading, setLoading] = useState(true);
  // 存住失败本身，渲染时才翻译成文案：effect 里不碰 t，就不必把它拉进依赖数组
  // （语言切换不该重新拉一次设备列表）。
  const [loadError, setLoadError] = useState<unknown>(null);
  const [revokeError, setRevokeError] = useState<string | null>(null);
  const [revoking, setRevoking] = useState<DeviceItem | null>(null);
  // 改名对话框：哪一台、输入框里此刻是什么、这一次失败没有。
  const [renaming, setRenaming] = useState<DeviceItem | null>(null);
  const [renameValue, setRenameValue] = useState("");
  const [renameError, setRenameError] = useState<string | null>(null);
  const [renameSubmitting, setRenameSubmitting] = useState(false);
  const renameInputRef = useRef<HTMLInputElement>(null);
  // 两个确认框在手机上都是浮层：系统返回先关它、停在原页。
  useBackDismiss(renaming !== null, () => {
    setRenameError(null);
    setRenaming(null);
  });
  // Radix 打开时把焦点给第一个可聚焦元素（页头的 ✕），autoFocus 抢不过它；
  // 等它落定后再把焦点拿回输入框。
  useEffect(() => {
    if (!renaming) return;
    const id = requestAnimationFrame(() => renameInputRef.current?.focus());
    return () => cancelAnimationFrame(id);
  }, [renaming]);
  /**
   * 整页所有行（含下面那些不参与派发的登录）的标签。按**整份**设备清单算一次：
   * 同名设备靠类型与指纹分开，cli / web 只有指纹那一截。
   */
  const groups = useMemo(() => groupCliChildren(devices), [devices]);
  const deviceLabels = useMemo(() => deviceLabelLookup(groups.roots), [groups]);
  // 归在桌面端名下的 agrctl 不再报一遍主机名：它就列在那台电脑下面。
  const labelOf = (d: DeviceItem): DeviceLabelParts =>
    groups.isChild(d)
      ? {
          name: d.display_name?.trim() || t("device.manage.cliChild"),
          kind: "",
          fingerprint: "",
        }
      : deviceLabels.partsOf(d);
  const revokingLabel = !revoking
    ? ""
    : groups.isChild(revoking)
      ? t("device.manage.cliChildOf", {
          tool: labelOf(revoking).name,
          name: revoking.name,
        })
      : deviceLabelText(labelOf(revoking), uiT);

  /**
   * 撤销确认里那一行事实：种类 · 平台 · 版本 · 最后在线。
   *
   * 拼在 JSX 之外 —— 分隔点是排版符号不是文案，`i18next/no-literal-string` 只放行
   * JSX 之外的字面量，而行首那条 meta 用的也是同一种拼法。
   */
  const revokingFacts = revoking
    ? [
        deviceKindLabel(revoking.kind, t),
        revoking.platform,
        revoking.version,
        formatLastActive(revoking.last_seen_at, locale),
      ]
        .filter(Boolean)
        .join(" · ")
    : "";
  const [submitting, setSubmitting] = useState(false);
  const [expanded, setExpanded] = useState<Set<number>>(new Set());
  // 用户点过「添加设备」；空态另有默认展开的规则，见下面的 guideOpen。
  const [guideRequested, setGuideRequested] = useState(false);
  const [details, setDetails] = useState<
    Record<
      number,
      { loading: boolean; error: unknown; data: DeviceDetail | null }
    >
  >({});

  // 参与派发的设备（桌面端与 agentred）按账号设备顺序列，带标签与最后一份上报。顺序读不到（null）时
  // 退回设备清单的次序、不给排序——行照样能
  // 看能管，只是这一次排不了。
  const [prefs, setPrefs] = useState<DevicePref[] | null>(null);
  const [facts, setFacts] = useState<DeviceFactsItem[]>([]);
  const [profileNames, setProfileNames] = useState<Map<string, string>>(
    () => new Map(),
  );
  // 账号里的项目：「添加项目路径」的候选，也给新加的那一行认名字。
  const [accountProjects, setAccountProjects] = useState<
    DeviceProjectOptionView[]
  >([]);
  // agentred 的项目路径（项目位置同步对象）：它不上报路径，展开时按它配过的项目读回来。
  const [heldPaths, setHeldPaths] = useState<
    Record<number, DeviceLocalPathDTO[]>
  >({});
  const [now, setNow] = useState(() => Date.now());
  const [searchParams] = useSearchParams();
  const focus = focusedDevice(searchParams);
  const focusApplied = useRef(false);

  // 设备偏好与上报情况各一个序号：重叠的几次读（设备上下线、同步版本、写后重读）只认最后
  // 发出的那一次；本页先在界面上改了顺序时也作废还在路上的偏好读，免得旧顺序落回来。
  const prefsSeq = useRef(0);
  const factsSeq = useRef(0);
  function loadDispatch() {
    const prefsAt = ++prefsSeq.current;
    fetchDevicePrefs()
      .then((next) => {
        if (prefsAt === prefsSeq.current) setPrefs(next);
      })
      .catch(() => {
        if (prefsAt === prefsSeq.current) setPrefs(null);
      });
    const factsAt = ++factsSeq.current;
    fetchDeviceFacts()
      .then((next) => {
        if (factsAt === factsSeq.current) setFacts(next);
      })
      .catch(() => {
        if (factsAt === factsSeq.current) setFacts([]);
      });
    api<{ profiles?: { sync_id: string; name: string }[] }>(
      "/v1/engine/profiles",
    )
      .then((res) =>
        setProfileNames(
          new Map((res.profiles ?? []).map((p) => [p.sync_id, p.name])),
        ),
      )
      .catch(() => {});
    fetchProjects()
      .then((projects) =>
        setAccountProjects(
          projects.map((p) => ({ syncId: p.syncId, name: p.name })),
        ),
      )
      .catch(() => {});
  }

  function applyList(list: DeviceItem[]) {
    setDevices(list);
    setLoadError(null);
    setNow(Date.now());
  }

  const [retrying, setRetrying] = useState(false);
  function retryList() {
    setRetrying(true);
    fetchDevices()
      .then(applyList)
      .catch((e: unknown) => {
        setLoadError(e ?? new Error("device list load failed"));
      })
      .finally(() => setRetrying(false));
  }

  // 列表不能只在挂载时取一次：那样一台机器上线要整页刷新或者切走再切回来才看得到。
  // 只订在线态那一类信号——组织架构改了、别人发了条消息，都与这一页无关。
  //
  // 行展开的详情不跟着重取：那是按行缓存的、展开时才拉的东西（见 toggleExpand），
  // 一条在线态信号没有理由把所有展开着的行全重拉一遍。
  //
  // 失败照旧只写进 loadError，不清空已经列出来的行：一次网络抖动不该把用户正在看的
  // 设备抹掉。
  useAccountChannel([AccountChannelDevicePresence], () => {
    fetchDevices()
      .then(applyList)
      .catch((e: unknown) => {
        setLoadError(e ?? new Error("device list load failed"));
      });
    loadDispatch();
  });
  // 设备顺序、标签与引擎配置都是同步对象：别的设备改了，这一页跟着重读（不重取设备清单）。
  useAccountChannel([AccountChannelSyncVersion], loadDispatch);

  function toggleExpand(d: DeviceItem) {
    const collapsing = expanded.has(d.id);
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(d.id)) {
        next.delete(d.id);
        return next;
      }
      next.add(d.id);
      return next;
    });
    if (collapsing) return;
    // 已经取到过就不重复取——展开/收起只是显示态切换。
    //
    // 「取到过」不包含取失败：页面上没有重试按钮，把失败也缓存住等于这一行的详情
    // 在整个页面生命周期里永久坏掉，只能整页刷新。失败后再展开就重试一次。
    const cached = details[d.id];
    if (cached && (cached.loading || !cached.error)) return;
    loadDetail(d);
  }

  const dispatchViews = useMemo(() => {
    const source: DevicePref[] =
      prefs ??
      devices
        .filter(
          (d) =>
            d.status === ACTIVE &&
            (d.kind === KIND_AGENTRED || d.kind === KIND_DESKTOP),
        )
        .map((d) => ({
          device_id: d.id,
          fingerprint: d.fingerprint,
          name: d.name,
          kind: d.kind,
          labels: [],
        }));
    return dispatchDeviceViews(source, devices, facts);
  }, [prefs, devices, facts]);
  const dispatchFingerprints = dispatchViews.map((v) => v.fingerprint);
  // 不参与派发的登录（agrctl、浏览器、已撤销的设备）仍列在下面，只为能看能撤销。
  const otherDevices = groups.roots.filter(
    (d) => !dispatchFingerprints.includes(d.fingerprint),
  );

  /** 把下标 from 那台挪到 to：先在界面上挪，再整份写回；写失败就重读、说一声。 */
  function moveDevice(from: number, to: number) {
    if (!prefs) return;
    const next = moveDeviceOrder(dispatchFingerprints, from, to);
    if (next === dispatchFingerprints) return;
    const byFingerprint = new Map(prefs.map((p) => [p.fingerprint, p]));
    const moved = next.flatMap((fp) => byFingerprint.get(fp) ?? []);
    prefsSeq.current += 1;
    setPrefs([...moved, ...prefs.filter((p) => !next.includes(p.fingerprint))]);
    saveDeviceOrder([...next]).catch(() => {
      toast.error(t("device.manage.reorderFailed"));
      loadDispatch();
    });
  }

  function detailPorts(d: DeviceItem): DeviceDetailPorts {
    const isAgentred = d.kind === KIND_AGENTRED;
    const reachable = isOnline(d);
    return {
      saveLabels: async (labels) => {
        await saveDeviceLabels(d.fingerprint, labels);
        loadDispatch();
      },
      cliPaths: {
        get: (runtime) => deviceCLIPath(d.fingerprint, runtime),
        set: (runtime, path) => setDeviceCLIPath(d.fingerprint, runtime, path),
      },
      engineName: (syncId) => profileNames.get(syncId),
      projectName: (syncId) =>
        details[d.id]?.data?.projects.find((p) => p.sync_id === syncId)?.name ??
        accountProjects.find((p) => p.syncId === syncId)?.name,
      // 与项目设置「机器与路径」同一份数据、同一条写法（agentred 服务端直写，桌面端经中继）。
      // agentred 的路径不靠上报、由这一页读回来；桌面端的写要经中继喊它自己写，所以在线
      // 才给「添加项目路径」。
      projectPaths: createDeviceProjectPathPort(d, {
        rows: isAgentred ? (heldPaths[d.id] ?? []) : undefined,
        projects: isAgentred || reachable ? accountProjects : undefined,
        onWritten: (projectSyncId) =>
          isAgentred ? reloadDeviceProjects(d, projectSyncId) : loadDispatch(),
      }),
      // 「刷新」要那台机器此刻答得了话（agentred 与桌面端都答 device.facts）；答完它已把
      // 新情况报给 server，这里重读一遍上报。
      refresh: reachable
        ? async () => {
            await refreshDeviceFactsOnMachine(d.fingerprint);
            loadDispatch();
          }
        : undefined,
    };
  }

  /** agentred 配过的项目（展开详情里那一份）→ 各自在这台上的路径。 */
  function loadHeldPaths(d: DeviceItem, detail: DeviceDetail, also?: string) {
    const ids = detail.projects
      .filter((p) => p.configured)
      .map((p) => p.sync_id);
    if (also && !ids.includes(also)) ids.push(also);
    void fetchDeviceHeldPaths(d.fingerprint, ids).then((rows) =>
      setHeldPaths((prev) => ({ ...prev, [d.id]: rows })),
    );
  }

  /** 写完一条路径：静默重读详情（不闪骨架）与这台的路径，新加的那个项目也算进去。 */
  function reloadDeviceProjects(d: DeviceItem, projectSyncId: string) {
    api<DeviceDetail>(`/v1/workspace/device-detail?device_id=${d.id}`)
      .then((data) => {
        setDetails((prev) => ({
          ...prev,
          [d.id]: { loading: false, error: null, data },
        }));
        loadHeldPaths(d, data, projectSyncId);
      })
      .catch(() => {});
  }

  function loadDetail(d: DeviceItem) {
    setDetails((prev) => ({
      ...prev,
      [d.id]: { loading: true, error: null, data: null },
    }));
    api<DeviceDetail>(`/v1/workspace/device-detail?device_id=${d.id}`)
      .then((data) => {
        setDetails((prev) => ({
          ...prev,
          [d.id]: { loading: false, error: null, data },
        }));
        if (d.kind === KIND_AGENTRED) loadHeldPaths(d, data);
      })
      .catch((e: unknown) => {
        setDetails((prev) => ({
          ...prev,
          [d.id]: {
            loading: false,
            error: e ?? new Error("device detail load failed"),
            data: null,
          },
        }));
      });
  }

  // 「各设备上」「现在能跑在」等处点进来的那台：设备清单第一次到达时展开它（只做一次）。
  function expandFocused(list: DeviceItem[]) {
    if (focusApplied.current || !focus) return;
    const target = list.find((d) => d.fingerprint === focus);
    if (!target) return;
    focusApplied.current = true;
    setExpanded((prev) => new Set(prev).add(target.id));
    loadDetail(target);
  }

  useAliveEffect((alive) => {
    loadDispatch();
    fetchDevices()
      .then((list) => {
        if (!alive()) return;
        applyList(list);
        expandFocused(list);
      })
      .catch((e: unknown) => {
        if (alive()) setLoadError(e ?? new Error("device list load failed"));
      })
      .finally(() => {
        if (alive()) setLoading(false);
      });
  }, []);

  /**
   * 提交改名。
   *
   * 成功之后重新拉一次清单而不是就地改那一行：备注名是账号级的，这一改在别处也生效，
   * 重取到的那份才是此刻真正的状态。失败时对话框、输入内容都留着——重试不必重打一遍。
   */
  async function onRenameSubmit(e: FormEvent) {
    e.preventDefault();
    if (!renaming) return;
    setRenameSubmitting(true);
    setRenameError(null);
    try {
      await renameDevice(renaming.id, renameValue);
    } catch {
      setRenameError(t("device.manage.renameError"));
      setRenameSubmitting(false);
      return;
    }
    setRenaming(null);
    try {
      applyList(await fetchDevices());
    } catch (err: unknown) {
      setLoadError(err ?? new Error("device list load failed"));
    } finally {
      setRenameSubmitting(false);
    }
  }

  async function onRevoke() {
    if (!revoking) return;
    setSubmitting(true);
    setRevokeError(null);
    try {
      await revokeDevice(revoking.id);
      setRevoking(null);
    } catch {
      // 失败时保留对话上下文并显示真实错误，设备行不动
      setRevokeError(t("device.manage.revokeError"));
      setSubmitting(false);
      return;
    }
    try {
      applyList(await fetchDevices());
    } catch (e: unknown) {
      setLoadError(e ?? new Error("device list load failed"));
    } finally {
      setSubmitting(false);
    }
  }

  // 列表到底有几台，只有「加载完 + 不是那种一台都没取到的失败」时才答得上来。
  // 答不上来就既不展开引导、也不渲染入口，更不能改口说「还没有任何设备」——
  // 上面那条错误提示是此刻唯一诚实的内容。
  const listKnown = !loading && !(loadError !== null && devices.length === 0);
  const noDevices = listKnown && devices.length === 0;
  // 一台都没有时，引导不是「展开态」而是这一页此刻的全部内容：默认展开且不给收起。
  const guideOpen = listKnown && (noDevices || guideRequested);

  /**
   * 列表取数失败：原位一句 + 44px「重试」。说什么经分类、原文不上屏；
   * 重试在途时键停住，第二次也失败时用户才分得清自己没点空。
   */
  const listError =
    loadError !== null ? (
      <CardLoadError
        error={loadError}
        what={t("device.manage.loadFailedWhat")}
        onRetry={retryList}
        retryDisabled={retrying}
      />
    ) : null;

  // 改名与解除授权两个确认框：桌面从行菜单进，手机从详情页头的菜单进。
  const dialogs = (
    <>
      {/*
        改名：账号级备注名。输入框空着就是「用设备自报的那个名字」，自报名因此退到
        占位符上——这样「没设过」和「设成了和主机名一样」始终分得开。
      */}
      <DialogShell
        open={!!renaming}
        onOpenChange={(o) => {
          if (!o && !renameSubmitting) {
            setRenameError(null);
            setRenaming(null);
          }
        }}
        size="sm"
        busy={renameSubmitting}
      >
        <form onSubmit={onRenameSubmit} className="contents">
          <DialogShellHeader
            title={t("device.manage.renameTitleNamed", {
              name: renaming ? deviceDisplayName(renaming) : "",
            })}
            subtitle={t("device.manage.renameHint")}
            busy={renameSubmitting}
            onClose={() => setRenaming(null)}
          />
          <DialogShellBody>
            <Input
              ref={renameInputRef}
              autoFocus
              maxLength={128}
              value={renameValue}
              onChange={(e) => setRenameValue(e.target.value)}
              placeholder={renaming?.name ?? ""}
              disabled={renameSubmitting}
              aria-label={t("device.manage.renameLabel")}
            />
          </DialogShellBody>
          <DialogShellFooter error={renameError}>
            <Button
              type="button"
              variant="outline"
              disabled={renameSubmitting}
              onClick={() => setRenaming(null)}
            >
              {t("device.manage.renameCancel")}
            </Button>
            <DialogShellSubmit type="submit" busy={renameSubmitting}>
              {t("device.manage.renameSave")}
            </DialogShellSubmit>
          </DialogShellFooter>
        </form>
      </DialogShell>

      {/* 撤销确认：由行级菜单进入；失败保留上下文显示真实错误，成功刷新真实状态 */}
      {isMobile ? (
        // 手机：底部确认 sheet，危险键在上、44px 满宽堆叠；返回即取消。
        <ConfirmSheet
          open={!!revoking}
          title={t("device.manage.revokeConfirmTitleNamed", {
            name: revokingLabel,
          })}
          description={t("device.manage.revokeConfirmBody")}
          error={revokeError}
          onCancel={() => {
            if (submitting) return;
            setRevokeError(null);
            setRevoking(null);
          }}
          actions={[
            {
              label: t("device.manage.revokeConfirm"),
              variant: "destructive",
              testId: "revoke-device-confirm",
              disabled: submitting,
              onSelect: () => void onRevoke(),
            },
            {
              label: t("device.manage.revokeCancel"),
              variant: "secondary",
              disabled: submitting,
              onSelect: () => setRevoking(null),
            },
          ]}
        />
      ) : (
        <DialogShell
          open={!!revoking}
          onOpenChange={(o) => {
            if (!o && !submitting) {
              setRevokeError(null);
              setRevoking(null);
            }
          }}
          size="sm"
          danger
          busy={submitting}
        >
          {/*
          标题点名是哪一台：入口是行菜单里的浮层，确认框是模态、盖住整页——
          按下去那一刻用户已经看不见自己点的是哪一行了，而这一页上四台机器
          名字相近是常态。
        */}
          <DialogShellHeader
            title={t("device.manage.revokeConfirmTitleNamed", {
              name: revokingLabel,
            })}
            danger
            busy={submitting}
          />
          <DialogShellBody>
            {revoking && (
              <p
                data-testid="revoke-device-facts"
                className="mb-2 text-xs text-muted-foreground"
              >
                {revokingFacts}
              </p>
            )}
            <p className="text-aux leading-relaxed text-muted-foreground">
              {t("device.manage.revokeConfirmBody")}
            </p>
          </DialogShellBody>
          {/* 整窗级错误落在脚部左侧、与按钮同一行：点了按钮的人视线就在那（规范 4）。 */}
          <DialogShellFooter error={revokeError}>
            <Button
              variant="outline"
              disabled={submitting}
              onClick={() => setRevoking(null)}
            >
              {t("device.manage.revokeCancel")}
            </Button>
            <DialogShellSubmit
              variant="destructive"
              busy={submitting}
              onClick={onRevoke}
            >
              {t("device.manage.revokeConfirm")}
            </DialogShellSubmit>
          </DialogShellFooter>
        </DialogShell>
      )}
    </>
  );

  const openRename = (d: DeviceItem) => {
    setRenameError(null);
    setRenameValue(d.display_name);
    setRenaming(d);
  };
  const openRevoke = (d: DeviceItem) => {
    setRevokeError(null);
    setRevoking(d);
  };

  if (isMobile) {
    return renderMobile();
  }
  // 桌面宽度没有独立详情页（仍是原地展开）：带设备号的地址回落到列表。
  if (deviceId !== undefined) {
    return <Navigate to="/devices" replace />;
  }

  /** 不参与派发的一行。 */
  const plainRow = (d: DeviceItem) => (
    <DeviceRow
      key={d.id}
      d={d}
      label={labelOf(d)}
      isExpanded={expanded.has(d.id)}
      onToggle={() => toggleExpand(d)}
      onRename={() => openRename(d)}
      onRevoke={() => openRevoke(d)}
      detailState={
        details[d.id] ?? {
          loading: true,
          error: null,
          data: null,
        }
      }
      onRetryDetail={() => loadDetail(d)}
      latest={latest}
      onDevices={applyList}
      t={t}
      uiT={uiT}
      locale={locale}
    />
  );

  /** 这台桌面端代签的 agrctl：缩进列在它下面。 */
  const childRows = (id: number) =>
    groups.childrenOf(id).map((child) => (
      <div key={child.id} className="pl-6">
        {plainRow(child)}
      </div>
    ));

  return (
    <AppShell title={t("nav.devices")}>
      <div className="mx-auto flex w-full max-w-[1200px] flex-col gap-5">
        {/* 设备行列表（桌面宽度） */}
        <div className="flex min-w-0 flex-1 flex-col gap-2.5">
          {listError}

          {/* 动作行：整页唯一的添加入口。引导展开时它不渲染——同一件事不给两个按钮。 */}
          {listKnown && !guideOpen && (
            <div className="flex justify-end">
              <Button
                className="w-full md:w-auto"
                data-testid="add-device-open"
                onClick={() => setGuideRequested(true)}
              >
                <Plus />
                {t("device.add.open")}
              </Button>
            </div>
          )}

          {/* 引导展开在列表上方；空态时它就是这一页的全部内容，所以不给收起。 */}
          {guideOpen && (
            <AddDeviceGuide
              onClose={noDevices ? undefined : () => setGuideRequested(false)}
            />
          )}

          {loading ? (
            <DeviceListSkeleton />
          ) : (
            <>
              <DeviceSortableList
                ids={dispatchFingerprints}
                onMove={(fromId, toId) =>
                  moveDevice(
                    dispatchFingerprints.indexOf(fromId),
                    dispatchFingerprints.indexOf(toId),
                  )
                }
              >
                {dispatchViews.map((view, index) => {
                  const d = devices.find(
                    (item) => item.fingerprint === view.fingerprint,
                  );
                  if (!d) return null;
                  const reorderable = prefs !== null;
                  return (
                    <SortableDevice key={d.id} id={view.fingerprint}>
                      {(drag) => (
                        <div
                          data-testid={`device-group-${d.id}`}
                          className="flex flex-col gap-2"
                        >
                          <DispatchDeviceRow
                            d={d}
                            view={view}
                            label={labelOf(d)}
                            isExpanded={expanded.has(d.id)}
                            onToggle={() => toggleExpand(d)}
                            onRename={() => openRename(d)}
                            onRevoke={() => openRevoke(d)}
                            detailState={
                              details[d.id] ?? {
                                loading: true,
                                error: null,
                                data: null,
                              }
                            }
                            onRetryDetail={() => loadDetail(d)}
                            latest={latest}
                            onDevices={applyList}
                            ports={detailPorts(d)}
                            drag={reorderable ? drag : undefined}
                            onMoveUp={
                              reorderable && index > 0
                                ? () => moveDevice(index, index - 1)
                                : undefined
                            }
                            onMoveDown={
                              reorderable && index < dispatchViews.length - 1
                                ? () => moveDevice(index, index + 1)
                                : undefined
                            }
                            now={now}
                            t={t}
                            uiT={uiT}
                            locale={locale}
                          />
                          {childRows(d.id)}
                        </div>
                      )}
                    </SortableDevice>
                  );
                })}
              </DeviceSortableList>
              {otherDevices.map((d) => (
                <div
                  key={d.id}
                  data-testid={`device-group-${d.id}`}
                  className="flex flex-col gap-2"
                >
                  {plainRow(d)}
                  {childRows(d.id)}
                </div>
              ))}
            </>
          )}
        </div>
      </div>

      {dialogs}
    </AppShell>
  );

  /**
   * 手机形态：在线 / 离线分组的列表 → 独立详情页；
   * 「添加设备」是盖住列表的整屏三步。三者都是这一个 Devices 实例（/devices/:deviceId?），
   * 来回切换不重拉列表。
   */
  function renderMobile() {
    if (deviceId !== undefined) {
      const selected = devices.find((d) => String(d.id) === deviceId);
      // 列表已经知道了却没有这一台（撤销后被清掉、地址抄错）：回列表。
      if (listKnown && !selected) {
        return <Navigate to="/devices" replace />;
      }
      return (
        // flush：页头钉在滚动区外、正文自己滚（PhonePage），不落进主区的内边距里。
        <AppShell ownHeader ownStrip flush title={t("nav.devices")}>
          {selected ? (
            <MobileDeviceDetail
              key={selected.id}
              d={selected}
              latest={latest}
              onDevices={applyList}
              onRename={() => openRename(selected)}
              onRevoke={() => openRevoke(selected)}
              t={t}
              locale={locale}
            />
          ) : (
            <PhonePage strip={unstableStrip} header={<PhonePageHeader />}>
              {listError ?? <DeviceDetailSkeleton />}
            </PhonePage>
          )}
          {dialogs}
        </AppShell>
      );
    }

    // 有设备时点 ＋ 打开的整屏三步：盖住列表，✕ 回来。
    if (guideOpen && !noDevices) {
      return (
        // 整屏：页头由指引自己画（✕ · 添加设备），钉在滚动区外；flush 让它不落进主区
        // 内边距（immersive 的上内边距是 0，页头的 -mt-2 会把 ✕ 顶出屏幕）。
        <AppShell
          ownHeader
          flush
          phoneMenu={false}
          title={t("device.add.open")}
        >
          <AddDeviceGuide compact onClose={() => setGuideRequested(false)} />
        </AppShell>
      );
    }

    const mobileRow = (d: DeviceItem) => (
      <MobileDeviceRow
        d={d}
        label={labelOf(d)}
        latest={latest}
        t={t}
        locale={locale}
      />
    );
    const mobileGroup = (d: DeviceItem) => (
      <div
        key={d.id}
        data-testid={`device-group-${d.id}`}
        className="flex flex-col gap-0.5"
      >
        {mobileRow(d)}
        {groups.childrenOf(d.id).map((child) => (
          <div key={child.id} className="pl-4">
            {mobileRow(child)}
          </div>
        ))}
      </div>
    );
    const online = groups.roots.filter(isOnline);
    const offline = groups.roots.filter((d) => !isOnline(d));
    return (
      <AppShell ownHeader ownStrip flush title={t("nav.devices")}>
        <PhonePage
          strip={unstableStrip}
          header={
            <PhonePageHeader
              testId="devices-mobile-header"
              title={t("nav.devices")}
              subtitle={
                listKnown && devices.length > 0
                  ? t("device.manage.mobile.onlineSummary", {
                      online: online.length,
                      total: groups.roots.length,
                    })
                  : null
              }
              trailing={
                listKnown && !noDevices ? (
                  <PhoneHeaderButton
                    edge="end"
                    className="text-primary-text"
                    data-testid="add-device-open"
                    aria-label={t("device.add.open")}
                    onClick={() => setGuideRequested(true)}
                  >
                    <Plus className="size-5" aria-hidden="true" />
                  </PhoneHeaderButton>
                ) : null
              }
            />
          }
          // 三步的贴底按钮自己让开底部菜单，滚动区就不再留。
          bodyClassName={noDevices ? "pb-0!" : undefined}
        >
          <div className="flex min-h-full flex-col gap-4">
            {listError}

            {/* 一台都没有：三步就是这一页，不给 ✕（没有别处可回）。 */}
            {noDevices ? (
              <AddDeviceGuide compact />
            ) : loading ? (
              <DeviceListSkeleton />
            ) : (
              <>
                {online.length > 0 && (
                  <MobileSection label={t("device.manage.statusOnline")}>
                    {online.map(mobileGroup)}
                  </MobileSection>
                )}
                {offline.length > 0 && (
                  <MobileSection label={t("device.manage.statusOffline")}>
                    {offline.map(mobileGroup)}
                  </MobileSection>
                )}
              </>
            )}
          </div>
        </PhonePage>
        {dialogs}
      </AppShell>
    );
  }
}

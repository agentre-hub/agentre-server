import { AttentionQueue, Button, Skeleton, cn } from "@agentre-hub/agentre-ui";
import { LoaderCircle, Monitor } from "lucide-react";
import { useCallback, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router-dom";

import AppShell from "@/components/AppShell";
import { ConnectionEscape } from "@/components/ConnectionStatus";
import type { RosterStatus } from "@/components/session/newconv/DraftSession";
import { HomeComposer } from "@/components/session/newconv/HomeComposer";
import {
  handOverStarted,
  startedConversation,
} from "@/components/session/newconv/startedConversation";
import {
  toNewConvProjects,
  type NewConvAgent,
} from "@/components/session/newconv/types";
import {
  useNewResults,
  useRunningLines,
  useSeenLines,
} from "@/components/session/SessionLine";
import { useIsMobile } from "@/components/use-is-mobile";
import {
  useAttentionItems,
  type AttentionItemsState,
} from "@/hooks/use-attention-items";
import { useLiveRoster, type LiveRoster } from "@/hooks/use-live-roster";
import { useNow } from "@/hooks/use-now";
import {
  useRecentSessions,
  useRunningSessions,
} from "@/hooks/use-recent-sessions";
import {
  AccountChannelDevicePresence,
  AccountChannelSyncVersion,
} from "@/lib/accountChannel";
import { agentRoster } from "@/lib/agents";
import { deviceRoster, runsSessions } from "@/lib/devices";
import type { DispatchedSession } from "@/lib/dispatch";
import { projectRoster } from "@/lib/projects";
import { ProjectDialogs } from "@/pages/chat/ProjectDialogs";
import { useProjectManagement } from "@/pages/chat/useProjectManagement";

import { ActivityBlock } from "./home/ActivityBlock";
import { FROM_HOME, HomeFailure, HomeLink } from "./home/HomeSection";
import { AutomationsBlock, DevicesBlock } from "./home/OverviewBlocks";
import {
  RecentBlock,
  SessionBlock,
  SessionLinesSkeleton,
  sessionBlockShown,
} from "./home/SessionBlock";

const PRESENCE = [AccountChannelDevicePresence];
const SYNC = [AccountChannelSyncVersion];
const NONE: never[] = [];
/** 读到了，或者确知读不到。 */
const settled = (source: LiveRoster<unknown>) =>
  source.value !== null || source.error !== null;

/** 新结果与进行中合计不到这么多条，就补「最近对话」。 */
const FILL_BELOW = 3;
/** 补上之后三块合计最多这么多条；桌面宽度只剩「最近对话」时放得下更多。 */
const FILLED_ROWS = 5;
const RECENT_ALONE_ROWS = 8;

/**
 * 控制台首页（规格 2026-12-23「首页」）：要做什么、待处理、新结果、进行中；桌面再加设备与今天的
 * 自动化。最后总是活跃统计（规格 2026-12-29）。
 */
export default function Home() {
  const { t } = useTranslation();
  const phone = useIsMobile();
  const devices = useLiveRoster(deviceRoster, PRESENCE);
  const machines = useMemo(
    () => (devices.value ?? NONE).filter(runsSessions),
    [devices.value],
  );
  // 本机存的上一份说没有不算数：可能刚在别处连上。
  const noDevice = devices.live && machines.length === 0;
  return (
    <AppShell title={t("nav.home")} phoneHeader={false}>
      {noDevice ? (
        <ConnectDevice />
      ) : (
        <HomeContent phone={phone} devices={devices} machines={machines} />
      )}
    </AppShell>
  );
}

function ConnectDevice() {
  const { t } = useTranslation();
  return (
    <div className="mx-auto flex max-w-sm flex-col items-center gap-3 px-4 pt-16 text-center">
      <Monitor className="size-6 text-muted-foreground" aria-hidden="true" />
      <h1 className="text-lg font-semibold">{t("home.noDevice.title")}</h1>
      <p className="text-sm text-muted-foreground">{t("home.noDevice.body")}</p>
      <Button asChild className="mt-1 max-md:h-11">
        <Link to="/devices" state={FROM_HOME}>
          {t("chat.addDevice")}
        </Link>
      </Button>
      <ConnectionEscape variant="icon" />
    </div>
  );
}

function HomeContent({
  phone,
  devices,
  machines,
}: {
  phone: boolean;
  devices: LiveRoster<Awaited<ReturnType<typeof deviceRoster.get>>>;
  machines: Awaited<ReturnType<typeof deviceRoster.get>>;
}) {
  const { t } = useTranslation();
  const now = useNow();
  const agents = useLiveRoster<NewConvAgent[]>(agentRoster, SYNC);
  const projects = useLiveRoster(projectRoster, SYNC);
  const waiting = useAttentionItems({ active: true });
  const recent = useRecentSessions(true);
  const running = useRunningSessions();

  const names = {
    agents: agents.value ?? NONE,
    projects: projects.value ?? NONE,
    devices: devices.value ?? NONE,
  };
  const results = useNewResults(recent.value, names);
  const inProgress = useRunningLines(running.value?.rows ?? null, names);
  const seen = useSeenLines(recent.value, names);

  // 对话与审阅都有了结果才摆：卡片摊开最先看到的那一件，先到的一半先摆就会摊错。摆出来
  // 之后不再拆：处理完的几条要留在原位。
  const [queueShown, setQueueShown] = useState(false);
  if (!queueShown && waiting.items.length > 0 && waiting.status !== "loading")
    setQueueShown(true);
  /** 确知没有事等我，也没有可列的：标题缩成一行，下面的几块左右铺开。 */
  const quiet =
    !queueShown &&
    waiting.count === 0 &&
    waiting.conversationsError === null &&
    waiting.reviewsError === null;
  const live = results.length + inProgress.length;
  /** 内容少。两边都有了结果才算，免得补上又撤走。 */
  const sparse = settled(recent) && settled(running) && live < FILL_BELOW;
  // 本机存的上一份说没有不算数。
  const fresh =
    quiet && live === 0 && recent.live && recent.value?.length === 0;
  const resultsShown = sessionBlockShown(results, recent);
  const runningShown = sessionBlockShown(inProgress, running);
  const recentAlone = quiet && !phone && !resultsShown && !runningShown;
  const fill = sparse
    ? seen.slice(0, recentAlone ? RECENT_ALONE_ROWS : FILLED_ROWS - live)
    : NONE;
  const blocks = [resultsShown, runningShown, fill.length > 0].filter(
    Boolean,
  ).length;
  // 摆着的是上次的内容、最新的还在路上。取不到的不算，那一块自己会说。
  const updating =
    waiting.status === "stale" ||
    [recent, running].some((s) => s.value && !s.live && s.error === null);

  const sessionBlocks = (
    <>
      <SessionBlock
        name="results"
        title={t("chat.newPage.results")}
        allLabel={t("home.results.all")}
        allTo="/chat"
        failedWhat={t("home.results.failedWhat")}
        lines={results}
        source={recent}
        phone={phone}
        now={now}
      />
      <SessionBlock
        name="running"
        title={t("home.running.title")}
        allLabel={t("home.running.all")}
        allTo="/chat?filter=running"
        failedWhat={t("home.running.failedWhat")}
        lines={inProgress}
        source={running}
        phone={phone}
        now={now}
      />
      <RecentBlock lines={fill} columns={recentAlone} phone={phone} now={now} />
    </>
  );
  const devicesBlock = (
    <DevicesBlock
      source={devices}
      machines={machines}
      sessions={running.value?.rows ?? null}
    />
  );

  return (
    <div className="flex w-full flex-col gap-5 max-md:-mx-2 max-md:-mt-1 max-md:w-auto md:mx-auto md:max-w-[1200px] md:gap-7 md:py-3">
      {/* 输入框恒在这个位置：从「一条对话都没有」变回平常，写了一半的不重挂。 */}
      <div
        className={cn(
          "flex min-w-0 flex-col gap-5",
          fresh &&
            "mx-auto w-full max-w-2xl pt-[14vh] pb-3 md:pt-[9vh] md:pb-5",
        )}
      >
        {fresh ? (
          <h1 className="text-center text-2xl font-semibold">
            {phone ? t("home.fresh") : t("chat.newPage.heading")}
          </h1>
        ) : null}
        <div className="flex min-w-0 items-center gap-2">
          <div className="min-w-0 flex-1">
            <Composer
              agents={agents}
              projects={projects}
              expanded={fresh && !phone}
            />
          </div>
          {phone ? <ConnectionEscape variant="icon" /> : null}
        </div>
      </div>
      {fresh ? null : quiet ? (
        <div className="flex min-w-0 flex-col gap-1 md:gap-4">
          <div className="flex min-w-0 items-center gap-3 px-4 text-sm text-muted-foreground">
            <h1 aria-live="polite">{t("home.waiting.none")}</h1>
            {updating ? <Updating /> : null}
          </div>
          <div
            className={cn(
              "grid min-w-0 grid-cols-[minmax(0,1fr)] gap-1 md:gap-4",
              blocks > 1 && "lg:grid-cols-2 lg:gap-x-5",
            )}
          >
            {sessionBlocks}
          </div>
        </div>
      ) : (
        <div
          className={cn(
            "grid min-w-0 grid-cols-[minmax(0,1fr)] gap-5 md:gap-7",
            blocks > 0 &&
              "lg:grid-cols-[minmax(0,1.15fr)_minmax(0,1fr)] lg:gap-10",
          )}
        >
          <Waiting
            waiting={waiting}
            shown={queueShown}
            updating={updating}
            phone={phone}
            now={now}
          />
          {blocks > 0 ? (
            <div className="flex min-w-0 flex-col gap-1 md:gap-4 md:pt-1">
              {sessionBlocks}
            </div>
          ) : null}
        </div>
      )}
      {phone ? (
        // 手机上平时不放这两块，内容少时才补上。
        quiet && sparse ? (
          <div className="flex min-w-0 flex-col gap-3">
            <AutomationsBlock now={now} />
            {devicesBlock}
          </div>
        ) : null
      ) : (
        <div className="flex min-w-0 flex-col gap-7 lg:flex-row lg:gap-5">
          {devicesBlock}
          <AutomationsBlock now={now} />
        </div>
      )}
      <ActivityBlock phone={phone} />
    </div>
  );
}

function Updating() {
  const { t } = useTranslation();
  return (
    <span className="flex shrink-0 items-center gap-1 text-xs text-muted-foreground">
      <LoaderCircle
        className="size-3 animate-spin motion-reduce:animate-none"
        aria-hidden="true"
      />
      {t("home.updating")}
    </span>
  );
}

const statusOf = (source: LiveRoster<unknown>): RosterStatus => ({
  state: source.value ? "ready" : source.error !== null ? "failed" : "loading",
  onRetry: source.reload,
});

function Composer({
  agents,
  projects,
  expanded,
}: {
  agents: LiveRoster<NewConvAgent[]>;
  projects: LiveRoster<Awaited<ReturnType<typeof projectRoster.get>>>;
  expanded: boolean;
}) {
  const { t } = useTranslation();
  const nav = useNavigate();
  const agentList = agents.value ?? NONE;
  const projectList = projects.value ?? NONE;
  const newConvProjects = useMemo(
    () => toNewConvProjects(projectList),
    [projectList],
  );
  const { reload } = projects;
  // 写本机路径那一路不经过 projects.ts，不会自己作废。
  const reloadProjects = useCallback(() => {
    projectRoster.invalidate();
    reload();
  }, [reload]);
  const management = useProjectManagement({
    projects: projectList,
    agents: agentList,
    reloadProjects,
    // 只有对话列表的组头用得到。
    onNewChat: () => {},
  });
  const onStarted = (
    result: DispatchedSession,
    agent: NewConvAgent,
    stillHere: boolean,
  ) => {
    if (!stillHere) return;
    const started = startedConversation(result, agent, t);
    handOverStarted(started);
    void nav(started.address(), { state: FROM_HOME });
  };
  return (
    <HomeComposer
      expanded={expanded}
      agents={agentList}
      agentsStatus={statusOf(agents)}
      projects={newConvProjects}
      projectsStatus={statusOf(projects)}
      onStarted={onStarted}
      onNewProject={management.createThen}
      onOpenProjectPaths={management.openSettingsAtDevice}
      onProjectsChanged={reloadProjects}
      dialogs={<ProjectDialogs {...management.dialogs} />}
    />
  );
}

/** 标题与待处理卡片。标题就是结论；说不准时不写件数。 */
function Waiting({
  waiting,
  shown,
  updating,
  phone,
  now,
}: {
  waiting: AttentionItemsState;
  /** 卡片摆不摆。 */
  shown: boolean;
  updating: boolean;
  phone: boolean;
  now: number;
}) {
  const { t } = useTranslation();
  const nav = useNavigate();
  const { items, count, status } = waiting;
  const loading = status === "loading" && !shown;

  const failures = [
    [waiting.conversationsError, t("home.waiting.conversationsFailedWhat")],
    [waiting.reviewsError, t("home.waiting.reviewsFailedWhat")],
  ].filter((f): f is [unknown, string] => f[0] !== null);

  return (
    <div className="flex min-w-0 flex-col gap-3 md:gap-4">
      <div className="flex min-w-0 items-baseline gap-3 px-4">
        <h1
          aria-live="polite"
          aria-busy={loading || undefined}
          className="min-w-0 text-2xl font-semibold"
        >
          {loading ? (
            <>
              <span className="sr-only">{t("nav.home")}</span>
              <Skeleton aria-hidden="true" className="h-8 w-40" />
            </>
          ) : count === null ? (
            t("home.waiting.unknown")
          ) : count === 0 ? (
            t("home.waiting.none")
          ) : (
            t("appShell.nav.homeBadge", { count })
          )}
        </h1>
        {updating ? <Updating /> : null}
      </div>
      {loading ? (
        <div data-testid="home-loading">
          <Skeleton aria-hidden="true" className="mb-1 h-32 rounded-xl" />
          <SessionLinesSkeleton />
        </div>
      ) : null}
      {failures.length > 0 ? (
        <div data-testid="home-attention-failed" className="px-4">
          {failures.map(([error, what]) => (
            <HomeFailure
              key={what}
              error={error}
              what={what}
              onRetry={waiting.reload}
            />
          ))}
        </div>
      ) : null}
      {shown ? (
        <AttentionQueue
          items={items}
          readOnly={waiting.readOnly}
          wide={!phone}
          now={now}
          onOpen={(item) =>
            void nav(waiting.addressOf(item), { state: FROM_HOME })
          }
          onAnswerPermission={waiting.onAnswerPermission}
          onAnswerQuestion={waiting.onAnswerQuestion}
          onRetry={waiting.onRetry}
        />
      ) : null}
      {waiting.hasMore && items.length > 0 ? (
        <HomeLink
          to="/chat"
          label={t("home.waiting.all")}
          className="self-start md:px-4"
        >
          {t("home.all")}
        </HomeLink>
      ) : null}
    </div>
  );
}

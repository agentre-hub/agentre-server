/**
 * 控制台的看板（规格 2026-08-27「看板：项目维度、筛选与呈现重构」的「`agentre-server`
 * 端」）：第 3 个导航项，与桌面端**渲染同一族共享呈现件**——板、范围选择器、六条筛选、
 * 卡片菜单、任务表单与标签管理全部来自 `@agentre-hub/agentre-ui`，本站只留取数、
 * 拖拽手势与执行归属那两颗 pill 的宿主实现。
 *
 * 数据通道是任务、标签与两者关联的那八条端点（读一条、写七条），走与组织面 / 项目面
 * 同一条「浏览器直写 sync_objects」的路子；六个筛选条件与项目子树计数都在服务端算，
 * 这一页只负责把它们说出去、把回来的结果摊开。
 *
 * web 与桌面端**唯一**的功能差别在机器那颗 pill：只能从账号里已有的设备中挑一个，
 * 任务的引擎配置与设备两项由本站画（`pages/issues/EnginePill.tsx` / `DevicePill.tsx`）。
 */
import * as React from "react";
import { Plus, Search } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useNavigate, useSearchParams } from "react-router-dom";
import { toast } from "sonner";

import {
  BoardFilterBar,
  Alert,
  AlertDescription,
  Button,
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  EMPTY_BOARD_QUERY,
  IssueBoard,
  LabelManagerPanel,
  ProjectScopePicker,
  initialTaskFormValue,
  type BoardAgentOption,
  type BoardCardProject,
  type BoardQuery,
  type BoardStage,
  type ReviewStatus,
  type ReviewSummary,
  type ScopeProjectNode,
  type TaskFormValue,
} from "@agentre-hub/agentre-ui";

import AppShell, { IdentityUnstableStrip } from "@/components/AppShell";
import { useIsMobile } from "@/components/use-is-mobile";
import { orderProjectTree } from "@/components/session/newconv/projectTree";
import type { NewConvAgent } from "@/components/session/newconv/types";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { useAccountChannel } from "@/hooks/use-account-channel";
import { useBackDismiss } from "@/hooks/use-back-dismiss";
import { useMe } from "@/hooks/use-me";
import { AccountChannelSyncVersion } from "@/lib/accountChannel";
import { fetchAgents } from "@/lib/agents";
import { reviewListRoster, type ReviewItemDTO } from "@/lib/reviews";
import { createSyncIdRegistry, scopeShowsGlyphs } from "@/lib/boardWire";
import { FailureNotice } from "@/components/console";
import {
  PhoneHeaderButton,
  PhonePageHeader,
} from "@/components/PhonePageHeader";
import { describeFailure } from "@/lib/describeFailure";
import { useEngineCatalog } from "@/lib/engineCatalog";
import { useKeptState } from "@/lib/keptState";
import { fetchProjects, type ProjectNode } from "@/lib/projects";

import { TaskFormDialog } from "./issues/TaskFormDialog";
import { useBoard } from "./issues/useBoard";
import { useBoardDrag } from "./issues/useBoardDrag";

/**
 * 看板读失败的提示：分类给的一句话 + 出口 + 「复制诊断信息」。原文只走剪贴板，不上屏
 * （规格 2026-11-05-ux-polish W5）。
 */
function BoardFailure({
  cause,
  onRetry,
  retrying,
}: {
  cause: unknown;
  onRetry: () => void;
  /** 重读在途：按钮停住，第二次也失败时用户才分得清自己没点空。 */
  retrying: boolean;
}) {
  const { t } = useTranslation();
  const failure = describeFailure(cause, {
    t,
    what: t("issues.loadFailedWhat"),
  });
  return (
    <Alert variant="destructive" className="shrink-0 rounded-none px-5 py-2">
      <AlertDescription className="flex min-w-0 flex-wrap items-center gap-3 text-2xs">
        <FailureNotice
          failure={failure}
          onRetry={onRetry}
          retryDisabled={retrying}
        />
      </AlertDescription>
    </Alert>
  );
}

const STAGES: BoardStage[] = ["todo", "doing", "review", "done"];

export default function Issues() {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const { status: identityStatus } = useMe();
  // 代号本只在本页这一次生命周期里有效，所以它必须比任何一次取数活得久：懒初始化
  // 一次，之后每张卡、每个标签、每个项目都从同一本册子里认号。
  //
  // 手机上切到别的页再回来，筛选还在（底部菜单）。筛选里记的是册子上的号，两样一起留。
  const [ids] = useKeptState(
    isMobile ? "issues.ids" : null,
    createSyncIdRegistry,
  );
  const [query, setQuery] = useKeptState<BoardQuery>(
    isMobile ? "issues.query" : null,
    () => EMPTY_BOARD_QUERY,
  );
  const [editing, setEditing] = React.useState<TaskFormValue | null>(null);
  const [labelsOpen, setLabelsOpen] = React.useState(false);
  // 标签管理框在手机上是浮层：系统返回先关它、停在看板（D1）。
  useBackDismiss(labelsOpen, () => setLabelsOpen(false));
  // 筛选 / 范围弹层、卡片 ⋯ 菜单同理：包经受控开合告知开关，宿主登记返回记号（D1）。
  const [filterOpen, setFilterOpen] = React.useState(false);
  /** 手机：搜索与筛选那一行点搜索才出来。 */
  const [filterRowOpen, setFilterRowOpen] = React.useState(false);
  useBackDismiss(filterOpen, () => setFilterOpen(false));
  const [scopeOpen, setScopeOpen] = React.useState(false);
  useBackDismiss(scopeOpen, () => setScopeOpen(false));
  const [cardMenuId, setCardMenuId] = React.useState<number | null>(null);
  useBackDismiss(cardMenuId !== null, () => setCardMenuId(null));

  const [projects, setProjects] = React.useState<ProjectNode[]>([]);
  const [agents, setAgents] = React.useState<NewConvAgent[]>([]);
  const [reviewItems, setReviewItems] = React.useState<ReviewItemDTO[]>([]);
  const {
    catalog,
    profiles: engineProfiles,
    loaded: engineProfilesLoaded,
  } = useEngineCatalog();

  // 账号级材料只在进页时取一次；可见任务卡片的审阅胶囊也在一次请求里一并取回。
  useAliveEffect((alive) => {
    Promise.all([
      fetchProjects(),
      fetchAgents(),
      reviewListRoster.get().catch(() => ({ items: [] as ReviewItemDTO[] })),
    ])
      .then(([projectList, agentList, reviewRes]) => {
        if (!alive()) return;
        setProjects(projectList);
        setAgents(agentList);
        setReviewItems(reviewRes.items ?? []);
      })
      .catch(() => {});
  }, []);

  const reloadReviews = React.useCallback(() => {
    reviewListRoster
      .get()
      .then((res) => setReviewItems(res.items ?? []))
      .catch(() => {});
  }, []);
  useAccountChannel([AccountChannelSyncVersion], reloadReviews);

  // 项目树压成扁平前序 + depth（与「新对话」那一处同一份实现）：共享包的范围选择器
  // 与 `buildScopeRows` 认的就是这个形状。
  const ordered = React.useMemo(
    () =>
      orderProjectTree(
        projects.map((project) => ({
          sync_id: project.syncId,
          name: project.name,
          color: project.color,
          icon: project.icon,
          parent_sync_id: project.parentSyncId,
          sort_order: project.sortOrder,
        })),
      ),
    [projects],
  );

  // 卡片上画不画项目字形的判据是「当前范围里是否不止一个项目」；范围是某个含子项目
  // 的父项目时，子项目那些任务额外挂一枚「↳」把层级说出来。
  const showGlyphs = scopeShowsGlyphs(
    query.scope,
    ordered.map((row) => ({
      id: ids.idOf(row.project.sync_id),
      depth: row.depth,
    })),
  );

  const projectOf = React.useCallback(
    (projectSyncId: string): BoardCardProject | null => {
      if (!showGlyphs) return null;
      const project = ordered.find(
        (row) => row.project.sync_id === projectSyncId,
      )?.project;
      if (!project) return null;
      return {
        name: project.name,
        color: project.color,
        icon: project.icon,
        nested:
          query.scope.kind === "project" &&
          ids.idOf(projectSyncId) !== query.scope.projectId,
      };
    },
    [ids, ordered, query.scope, showGlyphs],
  );

  const reviewsByIssue = React.useMemo(() => {
    const map = new Map<string, ReviewSummary[]>();
    for (const item of reviewItems) {
      if (!item.issue_sync_id) continue;
      const summary: ReviewSummary = {
        id: item.sync_id,
        title: item.title,
        project: { id: item.project_sync_id, name: "", color: "", icon: "" },
        status: (item.status || "pending") as ReviewStatus,
        round: item.round,
        unresolved: item.unresolved_count,
        reviewers: [{ kind: "me" }],
        origin: { kind: "me" },
        updatedAt: item.updatetime,
        needsMe: item.needs_me,
      };
      const bucket = map.get(item.issue_sync_id);
      if (bucket) bucket.push(summary);
      else map.set(item.issue_sync_id, [summary]);
    }
    return map;
  }, [reviewItems]);

  const board = useBoard(query, ids, projectOf, reviewsByIssue);
  const filterRow = filterRowOpen || board.viewModel.filtering;

  // 审阅页点关联任务跳到 /issues?task=<syncId> 时，直接派生出待编辑的任务值（避免在 effect 里同步 setState）。
  const taskParam = searchParams.get("task");
  const linkedTask = React.useMemo(() => {
    if (!taskParam || board.viewModel.loading) return null;
    const taskId = ids.idOf(taskParam);
    return taskId ? board.taskOf(taskId) : null;
  }, [board, ids, taskParam]);
  const activeEditing = editing ?? linkedTask;
  const closeEditing = React.useCallback(() => {
    setEditing(null);
    if (taskParam) {
      const next = new URLSearchParams(searchParams);
      next.delete("task");
      setSearchParams(next, { replace: true });
    }
  }, [searchParams, setSearchParams, taskParam]);

  const scopeProjects = React.useMemo<ScopeProjectNode[]>(
    () =>
      ordered.map((row) => ({
        id: ids.idOf(row.project.sync_id),
        name: row.project.name,
        depth: row.depth,
        color: row.project.color,
        icon: row.project.icon,
        unfinished: board.projectCountOf(row.project.sync_id),
      })),
    [board, ids, ordered],
  );

  const agentOptions = React.useMemo<BoardAgentOption[]>(
    () =>
      agents.map((agent) => ({
        id: ids.idOf(agent.sync_id),
        name: agent.name,
        color: agent.avatar_color,
        // 任务里的 Agent 记号也认预设：`avatar_icon` 原样递下去，解 key 在共享包里。
        avatarIcon: agent.avatar_icon,
      })),
    [agents, ids],
  );

  const bindings = useBoardDrag(
    React.useCallback(
      (id: number, stage: BoardStage, afterId: number) => {
        void board.moveTask(id, stage, afterId);
      },
      [board],
    ),
  );

  const openTask = React.useCallback(
    (taskId: number) => {
      const task = board.taskOf(taskId);
      if (task) setEditing(task);
    },
    [board],
  );

  // 打开新建表单：同时去读那次新建的「提交前」基线（见 useBoard 的 saveTask）。
  const openCreate = (value: TaskFormValue) => {
    board.prepareCreate();
    setEditing(value);
  };

  // 新建超时后的「刷新看看」：认出刚提交的那条就换成编辑它；刷新失败说一声。
  const refreshCreated = React.useCallback(async (): Promise<
    "found" | "notFound" | "failed"
  > => {
    try {
      const found = await board.findSubmitted();
      if (found) setEditing(found);
      return found ? "found" : "notFound";
    } catch (cause) {
      toast.error(
        describeFailure(cause, { t, what: t("issues.loadFailedWhat") }).message,
      );
      return "failed";
    }
  }, [board, t]);

  const columns = board.viewModel.columns;
  const totalTasks = STAGES.reduce(
    (sum, stage) => sum + (columns[stage]?.total ?? 0),
    0,
  );

  return (
    <AppShell
      title={t("issues.title")}
      flush
      ownHeader={isMobile}
      // 手机页头自己画，「网络不稳定」细条由它摆在页头正下方（任务 10 遗留）。
      ownStrip={isMobile}
    >
      <div
        data-testid="issues-page"
        className="flex h-full min-h-0 min-w-0 flex-col"
      >
        {isMobile ? (
          /* 手机页头自己画（ownHeader）：项目范围（标题）· ＋ 新建任务。 */
          <>
            <PhonePageHeader
              testId="issues-mobile-header"
              // 标题是项目切换器，与对话页的范围切换同一个样子。
              centered
              titleAs="div"
              title={
                <ProjectScopePicker
                  sheet
                  open={scopeOpen}
                  onOpenChange={setScopeOpen}
                  scope={query.scope}
                  projects={scopeProjects}
                  unassignedCount={board.unassignedCount}
                  matchedCount={board.matchedCount}
                  onScopeChange={(scope) =>
                    setQuery((current) => ({ ...current, scope }))
                  }
                  className="max-w-full bg-transparent text-prose font-bold hover:bg-transparent"
                />
              }
              trailing={
                <>
                  <PhoneHeaderButton
                    aria-label={t("issues.searchPlaceholder")}
                    aria-expanded={filterRow}
                    onClick={() => setFilterRowOpen((open) => !open)}
                  >
                    <Search className="size-5" aria-hidden="true" />
                  </PhoneHeaderButton>
                  <PhoneHeaderButton
                    edge="end"
                    className="text-primary-text"
                    aria-label={t("issues.actions.newTask")}
                    onClick={() =>
                      openCreate(initialTaskFormValue({ scope: query.scope }))
                    }
                  >
                    <Plus className="size-5" aria-hidden="true" />
                  </PhoneHeaderButton>
                </>
              }
            />
            {identityStatus === "unstable" ? <IdentityUnstableStrip /> : null}
            {/* 搜索与筛选平时收着；有条件在生效时恒显示，不然看不出列表被收窄了。 */}
            {filterRow ? (
              <div className="flex min-h-12 shrink-0 items-center gap-2 px-4 py-1">
                <BoardFilterBar
                  sheet
                  open={filterOpen}
                  onOpenChange={setFilterOpen}
                  query={query}
                  labels={board.labels}
                  projects={scopeProjects}
                  matchedCount={board.matchedCount}
                  searching={board.searching}
                  searchPlaceholder={t("issues.searchPlaceholder")}
                  ports={{ onQueryChange: setQuery }}
                  onManageLabels={() => setLabelsOpen(true)}
                  className="min-w-0 flex-1"
                />
              </div>
            ) : null}
          </>
        ) : (
          <>
            {/* 860px 是规格里那个最小宽度：窄到那里时项目选择器整条换到第二行占满
            宽度，三件东西挤一行会先把它压没。 */}
            <header className="flex min-h-[60px] shrink-0 flex-wrap items-center gap-3 px-5 py-3 min-[861px]:h-[60px] min-[861px]:flex-nowrap min-[861px]:py-0">
              <p className="truncate text-2xs text-muted-foreground">
                {t("issues.summary.counts", {
                  total: totalTasks,
                  doing: columns.doing?.total ?? 0,
                })}
              </p>
              <div className="min-w-0 flex-1 max-[860px]:hidden" />
              <ProjectScopePicker
                scope={query.scope}
                projects={scopeProjects}
                unassignedCount={board.unassignedCount}
                onScopeChange={(scope) =>
                  setQuery((current) => ({ ...current, scope }))
                }
                className="max-[860px]:order-last max-[860px]:w-full max-[860px]:max-w-none"
              />
              <div className="min-w-0 flex-1 max-[860px]:hidden" />
              <Button
                type="button"
                size="sm"
                className="h-[30px] max-[860px]:ml-auto"
                onClick={() =>
                  openCreate(initialTaskFormValue({ scope: query.scope }))
                }
              >
                <Plus data-icon="inline-start" aria-hidden="true" />
                {t("issues.actions.newTask")}
              </Button>
            </header>

            <div className="flex min-h-12 shrink-0 items-center gap-2 overflow-x-auto px-5 py-2">
              <BoardFilterBar
                query={query}
                labels={board.labels}
                projects={scopeProjects}
                matchedCount={
                  board.viewModel.filtering ? board.matchedCount : undefined
                }
                searching={board.searching}
                searchPlaceholder={t("issues.searchPlaceholder")}
                ports={{ onQueryChange: setQuery }}
                onManageLabels={() => setLabelsOpen(true)}
                className="min-w-0 flex-1"
              />
            </div>
          </>
        )}

        {board.error ? (
          <BoardFailure
            cause={board.error.cause}
            onRetry={board.retry}
            retrying={board.searching}
          />
        ) : null}

        {/*
          读失败且手上一张卡都没有：不画看板——它会摆出「还没有任务」，而任务一个没少
          （规格 G1）。已经读到过的内容照旧留着，上面那行失败提示说明它可能是旧的。
        */}
        {board.error && totalTasks === 0 ? null : (
          <IssueBoard
            viewModel={board.viewModel}
            // `#N` 是本页的临时代号、不是稳定编号，控制台不显示（桌面端保留真 id）。
            hideCardNumber
            drag={isMobile ? undefined : bindings}
            layout={isMobile ? "stage" : "columns"}
            openCardMenuId={cardMenuId}
            onCardMenuOpenChange={(id, open) =>
              setCardMenuId((cur) => (open ? id : cur === id ? null : cur))
            }
            ports={{
              onEdit: openTask,
              onDelete: (taskId) => void board.deleteTask(taskId),
              onMove: (taskId, stage) => void board.moveTask(taskId, stage, 0),
              onCreateTask: (stage) =>
                openCreate(initialTaskFormValue({ stage, scope: query.scope })),
              onClearFilters: () => setQuery(EMPTY_BOARD_QUERY),
              onOpenReview: (reviewId) =>
                navigate(`/reviews/${encodeURIComponent(reviewId)}`),
            }}
          />
        )}

        <TaskFormDialog
          value={activeEditing}
          projects={scopeProjects}
          labels={board.labels}
          agentOptions={agentOptions}
          agents={agents}
          engineProfiles={engineProfiles}
          engineProfilesLoaded={engineProfilesLoaded}
          catalog={catalog}
          ids={ids}
          page={isMobile}
          onRefreshCreated={refreshCreated}
          onClose={closeEditing}
          onSave={async (next) => {
            await board.saveTask(next);
            closeEditing();
          }}
          onDelete={async (id) => {
            await board.deleteTask(id);
            closeEditing();
          }}
        />

        <Dialog open={labelsOpen} onOpenChange={setLabelsOpen}>
          <DialogContent className="max-w-[420px]">
            <DialogHeader>
              <DialogTitle>{t("issues.labelsTitle")}</DialogTitle>
            </DialogHeader>
            <LabelManagerPanel
              labels={board.labels}
              onLabelMutate={board.mutateLabel}
              onCreateTimeoutRecheck={board.recheckLabelCreate}
              className="max-h-[60vh]"
            />
          </DialogContent>
        </Dialog>
      </div>
    </AppShell>
  );
}

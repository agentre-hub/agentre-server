import { AgentAvatar, Button, ProjectGlyph, cn } from "@agentre-hub/agentre-ui";
import { ArrowLeft, Bot, ChevronRight, FolderTree } from "lucide-react";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";

/**
 * 组标题与计数之间的分隔符。是排版符号不是文案，因此不进 i18n——写成常量
 * 而不是 JSX 里的字面量，也是为了让 `i18next/no-literal-string` 不用为它开例外
 * （与 SessionIndex 的 DIMENSION_SEPARATOR 同一条理由）。
 */
const COUNT_SEPARATOR = " · ";

import { EmptyState } from "@/components/console";

import {
  AgentPickSkeleton,
  RosterFailureLine,
  type RosterLoadFailure,
} from "./AgentPickList";
import { membersOfProject } from "./projectMembers";
import {
  canPickAgent,
  targetSummary,
  type NewConvAgent,
  type NewConvProject,
} from "./types";

/**
 * 「从项目里挑一个 Agent」：左边项目树，右边这个项目里的 Agent。
 *
 * 桌面够宽，所以设计稿上移动端的两跳（选项目 → 选 Agent）在这里并成一屏：
 * 换项目时右边当场跟着换，不用来回退。
 */
export function ProjectAgentPane({
  projects,
  agents,
  onPick,
  onBack,
  onNewProject,
  stacked = false,
  projectsSettled = true,
  agentsSettled = true,
  projectsFailure,
  agentsFailure,
}: {
  projects: NewConvProject[];
  agents: NewConvAgent[];
  onPick: (agent: NewConvAgent) => void;
  onBack: () => void;
  /**
   * 建一个顶层项目。宿主给才有——不给就只留那句话，而不是摆一颗点了没反应的按钮。
   */
  onNewProject?: () => void;
  /**
   * 那两份清单**已经问回来了**吗。默认 true（不传 = 手上这份就是全部）。
   *
   * 空清单在这一屏上会被说成两句肯定的话（「还没有项目，去建一个」「这个项目里
   * 一个 Agent 都没有」），而它们各自单独取数、初值都是空数组。没问回来之前摆骨架。
   */
  projectsSettled?: boolean;
  agentsSettled?: boolean;
  /** 两份名单各自读失败了（宿主给）：手上为空时原位说原因 + 重试，不说「还没有…」。 */
  projectsFailure?: RosterLoadFailure | null;
  agentsFailure?: RosterLoadFailure | null;
  /**
   * 窄屏：项目树改成顶上一条横向 chip 条。390px 上再摆一列 252px 的树，
   * 右边只剩 138px，两边都用不了。
   */
  stacked?: boolean;
}) {
  const { t } = useTranslation();
  const ordered = useMemo(() => orderProjectTree(projects), [projects]);
  /*
    记的是「用户点过哪一个」，落到哪一个由下面那一行算。

    此前它是 `useState(ordered[0] ?? null)` —— 初值只在挂载那一次算。项目是单独
    取的一路，晚一步到的时候这一格永远停在 null：左边树里项目都列出来了，右半屏
    还挂着「还没有项目，去建一个」，除非用户自己点一下。那不是闪一下，是卡住。

    顺带接住另一头：点过的那个项目在重取后消失了（改名同步 / 被删）时回落到第一个，
    而不是把右半屏留在一个不存在的项目上。
  */
  const [picked, setPicked] = useState<string | null>(null);
  const selected =
    picked && projects.some((p) => p.sync_id === picked)
      ? picked
      : (ordered[0]?.project.sync_id ?? null);

  const members = useMemo(
    () =>
      selected
        ? membersOfProject(selected, projects, agents)
        : { direct: [], inherited: [] },
    [agents, projects, selected],
  );
  const selectedProject = projects.find((p) => p.sync_id === selected) ?? null;

  /** 项目那一路还没回来。空清单此刻说的是「还没取到」，不是「一个都没有」。 */
  const projectsPending = !projectsSettled && ordered.length === 0;
  const membersEmpty =
    members.direct.length === 0 && members.inherited.length === 0;
  /** 项目已经选定、Agent 那一路还没回来：右半边同样不能说「一个都没有」。 */
  const agentsPending =
    selectedProject !== null && !agentsSettled && membersEmpty;

  return (
    <div
      data-testid="project-agent-pane"
      // 不自涂底色：页头、项目列、成员列同在壳给的那张内容页上，靠留白与行的填充分开
      // （规格 2026-10-15「无边框改版」）。
      className="flex h-full min-h-0 flex-col"
    >
      <header className="flex shrink-0 items-center gap-2 px-3 py-3.5">
        <button
          type="button"
          aria-label={t("chat.back")}
          onClick={onBack}
          className="flex size-7 items-center justify-center rounded-md text-muted-foreground hover:bg-accent"
        >
          <ArrowLeft aria-hidden="true" className="size-4" />
        </button>
        <h2 className="text-sm font-semibold text-foreground">
          {t("chat.fromProject")}
        </h2>
      </header>

      <div className={cn("flex min-h-0 flex-1", stacked && "flex-col")}>
        <nav
          data-testid="project-tree"
          aria-label={t("chat.projects")}
          aria-busy={projectsPending || undefined}
          className={
            stacked
              ? "flex shrink-0 gap-1.5 overflow-x-auto px-3 py-2"
              : "flex w-[252px] shrink-0 flex-col gap-0.5 overflow-auto p-2"
          }
        >
          {projectsPending ? (
            <ProjectTreeSkeleton stacked={stacked} />
          ) : ordered.length === 0 && projectsFailure ? (
            <RosterFailureLine
              failure={projectsFailure}
              what={t("chat.projectsLoadFailedWhat")}
              testId="project-tree-failed"
            />
          ) : ordered.length === 0 ? (
            <p className="px-2 py-1.5 text-[11.5px] text-muted-foreground">
              {t("chat.noProjects")}
            </p>
          ) : (
            ordered.map(({ project, depth }) => (
              <button
                key={project.sync_id}
                type="button"
                data-testid={`project-node-${project.sync_id}`}
                aria-current={selected === project.sync_id ? "true" : undefined}
                onClick={() => setPicked(project.sync_id)}
                style={stacked ? undefined : { paddingLeft: 8 + depth * 14 }}
                className={cn(
                  "flex items-center gap-2 rounded-md text-left transition-colors",
                  stacked ? "shrink-0 px-2.5 py-1.5" : "py-1.5 pr-2",
                  selected === project.sync_id
                    ? "bg-sidebar-selected-bg"
                    : stacked
                      ? "bg-field-fill hover:bg-field-fill-hover"
                      : "hover:bg-accent",
                )}
              >
                <ProjectGlyph
                  project={{
                    name: project.name,
                    color: project.color,
                    icon: project.icon,
                  }}
                />
                <span
                  className={cn(
                    "truncate text-[12.5px] font-medium",
                    selected === project.sync_id
                      ? "text-primary-text"
                      : "text-foreground",
                  )}
                >
                  {project.name}
                </span>
              </button>
            ))
          )}
        </nav>

        <div className="flex min-w-0 flex-1 flex-col">
          {selectedProject && (
            <div className="flex shrink-0 items-center gap-2.5 px-5 py-2.5">
              <ProjectGlyph
                project={{
                  name: selectedProject.name,
                  color: selectedProject.color,
                  icon: selectedProject.icon,
                }}
                className="size-6 rounded-md text-2xs"
              />
              <span className="truncate text-sm font-semibold text-foreground">
                {selectedProject.name}
              </span>
            </div>
          )}
          <div
            aria-busy={projectsPending || agentsPending || undefined}
            className="min-h-0 flex-1 overflow-auto px-5 py-4"
          >
            {/* 还没取到：占住位置说「在来」，一句可能是假的话都不说。它排在两条
                空态之前——那两条都是**肯定**的结论，此刻还没有依据下。 */}
            {projectsPending || agentsPending ? (
              <AgentPickSkeleton columns={1} />
            ) : !selectedProject && projectsFailure ? null : selectedProject &&
              membersEmpty &&
              agentsFailure ? (
              <RosterFailureLine
                failure={agentsFailure}
                what={t("chat.agentsLoadFailedWhat")}
                testId="project-members-failed"
              />
            ) : /* 一个项目都还没有：这一半不能谈论「这个项目」——没有那个项目。
                左边已经说了「还没有项目」，这里接着说该去哪儿建，而不是让两句话
                一起把用户送去找一个不存在的项目。 */
            !selectedProject ? (
              <EmptyState
                testId="project-none-yet"
                icon={FolderTree}
                title={t("chat.noProjectsYetTitle")}
                body={t("chat.noProjectsYetHint")}
                // 这一句此前是指路（「左栏的『项目』旁边」）——那颗按钮并不在项目
                // 组头旁边，它在索引控件行的右端，而且只在「项目」轴上出现。指路
                // 会随布局改错，把入口摆在读者手边不会。
                action={
                  onNewProject ? (
                    <Button size="sm" onClick={onNewProject}>
                      {t("project.create.title")}
                    </Button>
                  ) : undefined
                }
              />
            ) : membersEmpty ? (
              <EmptyState
                testId="project-agents-empty"
                icon={Bot}
                title={t("chat.noAgentsInProject")}
                body={t("chat.noAgentsInProjectBody")}
              />
            ) : (
              <div className="flex flex-col gap-4">
                <MemberGroup
                  testId="direct"
                  label={t("chat.directMembers")}
                  agents={members.direct}
                  onPick={onPick}
                />
                <MemberGroup
                  testId="inherited"
                  label={t("chat.inheritedMembers")}
                  agents={members.inherited}
                  onPick={onPick}
                  tag={t("chat.inheritedTag")}
                />
              </div>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

/**
 * 项目树的首屏骨架。摆的是**项目行的形**（色块 + 名字），横向 chip 条那一档跟着
 * 变形——形不对的话行落地时整列（或整条）重排一次。
 */
const PROJECT_SKELETON_ROWS = [0.95, 0.75, 0.55];

function ProjectTreeSkeleton({ stacked }: { stacked: boolean }) {
  return (
    <div
      data-testid="project-tree-skeleton"
      aria-hidden="true"
      className={cn("flex", stacked ? "gap-1.5" : "flex-col gap-0.5")}
    >
      {PROJECT_SKELETON_ROWS.map((opacity, i) => (
        <div
          key={i}
          style={{ opacity }}
          className={cn(
            "flex items-center gap-2",
            stacked
              ? "shrink-0 rounded-md bg-field-fill px-2.5 py-1.5"
              : "py-1.5 pr-2",
          )}
        >
          <span className="size-5 shrink-0 animate-pulse rounded-md bg-secondary motion-reduce:animate-none" />
          <span
            className="block h-3 animate-pulse rounded bg-secondary motion-reduce:animate-none"
            style={{ width: stacked ? 56 : `${68 - i * 12}%` }}
          />
        </div>
      ))}
    </div>
  );
}

function MemberGroup({
  testId,
  label,
  agents,
  onPick,
  tag,
}: {
  testId: string;
  label: string;
  agents: NewConvAgent[];
  onPick: (agent: NewConvAgent) => void;
  tag?: string;
}) {
  const { t } = useTranslation();
  if (agents.length === 0) return null;
  return (
    <section className="flex flex-col gap-2">
      <h3
        data-testid={`project-members-${testId}`}
        className="text-2xs font-semibold text-decorative-foreground"
      >
        {label}
        <span aria-hidden="true">{`${COUNT_SEPARATOR}${agents.length}`}</span>
      </h3>
      <ul className="flex flex-col gap-2">
        {agents.map((agent) => {
          const pickable = canPickAgent(agent);
          return (
            <li key={agent.sync_id}>
              <button
                type="button"
                data-testid={`project-agent-${agent.sync_id}`}
                disabled={!pickable}
                aria-disabled={!pickable}
                onClick={() => onPick(agent)}
                className={cn(
                  "flex w-full items-center gap-2.5 rounded-lg px-3 py-2.5 text-left transition-colors",
                  pickable
                    ? "bg-field-fill hover:bg-field-fill-hover"
                    : "cursor-not-allowed bg-secondary",
                )}
              >
                <AgentAvatar
                  name={agent.name}
                  color={agent.avatar_color}
                  iconKey={agent.avatar_icon}
                  size="sm"
                />
                <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="flex items-center gap-1.5">
                    <span
                      className={cn(
                        "truncate text-aux font-semibold",
                        pickable ? "text-foreground" : "text-muted-foreground",
                      )}
                    >
                      {agent.name}
                    </span>
                    {tag && (
                      <span className="rounded-sm bg-secondary px-1.5 py-0.5 text-3xs font-medium text-decorative-foreground">
                        {tag}
                      </span>
                    )}
                  </span>
                  <span
                    className={cn(
                      "truncate text-2xs",
                      pickable
                        ? "text-muted-foreground"
                        : "text-status-waiting-text",
                    )}
                  >
                    {targetSummary(agent, t)}
                  </span>
                </span>
                {pickable && (
                  <ChevronRight
                    aria-hidden="true"
                    className="size-4 shrink-0 text-decorative-foreground"
                  />
                )}
              </button>
            </li>
          );
        })}
      </ul>
    </section>
  );
}

/**
 * 把项目树压成一列可渲染的行（父在前、子紧随其后、按 sort_order 再按名字）。
 *
 * 父不存在的节点（父被删了 / 还没同步到）按根处理：树里少一层比整棵树少一枝好。
 */
export function orderProjectTree(
  projects: NewConvProject[],
): { project: NewConvProject; depth: number }[] {
  const byId = new Map(projects.map((p) => [p.sync_id, p]));
  const childrenOf = new Map<string, NewConvProject[]>();
  for (const p of projects) {
    const parent =
      p.parent_sync_id && byId.has(p.parent_sync_id) ? p.parent_sync_id : "";
    const list = childrenOf.get(parent) ?? [];
    list.push(p);
    childrenOf.set(parent, list);
  }
  for (const list of childrenOf.values()) {
    list.sort(
      (a, b) =>
        (a.sort_order ?? 0) - (b.sort_order ?? 0) ||
        a.name.localeCompare(b.name),
    );
  }
  const out: { project: NewConvProject; depth: number }[] = [];
  const seen = new Set<string>();
  const walk = (parent: string, depth: number) => {
    for (const p of childrenOf.get(parent) ?? []) {
      // 成环时停在第二次遇见的那一个：列不全好过挂死。
      if (seen.has(p.sync_id)) continue;
      seen.add(p.sync_id);
      out.push({ project: p, depth });
      walk(p.sync_id, depth + 1);
    }
  };
  walk("", 0);
  return out;
}

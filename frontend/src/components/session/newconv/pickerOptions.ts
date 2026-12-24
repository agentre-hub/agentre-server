import type {
  NewConversationAgent,
  NewConversationProject,
} from "@agentre-hub/agentre-ui";

import { membersOfProject } from "./projectMembers";
import { orderProjectTree } from "./projectTree";
import {
  canPickAgent,
  targetSummary,
  type NewConvAgent,
  type NewConvProject,
} from "./types";

/** 账号里的 Agent → 共享选择件的候选；没有引擎配置的不能选，带上原因。 */
export function toPickerAgents(
  agents: readonly NewConvAgent[],
  t: (key: string, opts?: Record<string, unknown>) => string,
): NewConversationAgent[] {
  return agents.map((agent) => {
    const available = canPickAgent(agent);
    return {
      id: agent.sync_id,
      name: agent.name,
      color: agent.avatar_color,
      iconKey: agent.avatar_icon,
      available,
      ...(available ? {} : { reason: targetSummary(agent, t) }),
    };
  });
}

/** 账号的整棵项目树 → 候选，次序与左侧列表相同；成员含从祖先项目继承来的。 */
export function toPickerProjects(
  projects: NewConvProject[],
  agents: NewConvAgent[],
): NewConversationProject[] {
  return orderProjectTree(projects).map(({ project, depth }) => {
    const { direct, inherited } = membersOfProject(
      project.sync_id,
      projects,
      agents,
    );
    return {
      id: project.sync_id,
      name: project.name,
      color: project.color,
      icon: project.icon,
      depth,
      memberIds: [...direct, ...inherited].map((agent) => agent.sync_id),
    };
  });
}

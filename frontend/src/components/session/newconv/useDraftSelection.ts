import {
  loadRecentCombos,
  resolveInitialSelection,
  type NewConversationAgent,
  type NewConversationProject,
  type RecentCombo,
} from "@agentre-hub/agentre-ui";
import { useState } from "react";

/** 打开新建对话页的入口指定了什么。换一个对象 = 重新从入口开始选。 */
export interface DraftEntry {
  agentId?: string;
  projectId?: string;
}

interface Selection {
  /** 空串 = 还没有能用的 Agent。 */
  agentId: string;
  /** 空串 = 无项目。 */
  projectId: string;
}

/**
 * 这一页此刻选着哪个 Agent、哪个项目（规格「新建对话页 › 初始选择」）。
 *
 * 两份名单都读到之后把初始选择定下来，之后名单再变也不挪动眼前的选择；定下的那一个
 * 从账号里没了才重新选。
 */
export function useDraftSelection({
  entry,
  agents,
  projects,
  settled,
}: {
  entry: DraftEntry;
  agents: readonly NewConversationAgent[];
  projects: readonly NewConversationProject[];
  /** 两份名单都读到了。 */
  settled: boolean;
}) {
  const start = () => ({
    entry,
    recents: loadRecentCombos(),
    picked: null as Selection | null,
    created: "",
  });
  const [stored, setState] = useState<{
    entry: DraftEntry;
    recents: RecentCombo[];
    picked: Selection | null;
    /** 刚建好、名单还没重取回来的项目。 */
    created: string;
  }>(start);
  let state = stored;
  if (state.entry !== entry) {
    state = start();
    setState(state);
  }

  const { picked, recents, created } = state;
  const resolve = (from: DraftEntry): Selection =>
    resolveInitialSelection({ entry: from, recents, agents, projects }) ?? {
      agentId: "",
      projectId: from.projectId ?? "",
    };
  let selection: Selection;
  if (!picked) selection = resolve(entry);
  else if (!agents.some((agent) => agent.id === picked.agentId))
    selection = resolve({ projectId: picked.projectId });
  else if (
    settled &&
    picked.projectId !== "" &&
    picked.projectId !== created &&
    !projects.some((project) => project.id === picked.projectId)
  )
    selection = { ...picked, projectId: "" };
  else selection = picked;

  if (settled && !picked && selection.agentId !== "")
    setState({ ...state, picked: selection });

  return {
    ...selection,
    recents,
    select: (next: Partial<Selection>) =>
      setState((prev) => ({
        ...prev,
        picked: { ...selection, ...next },
      })),
    /** 选中刚建好的项目。 */
    selectCreated: (projectId: string) =>
      setState((prev) => ({
        ...prev,
        created: projectId,
        picked: { ...(prev.picked ?? selection), projectId },
      })),
  };
}

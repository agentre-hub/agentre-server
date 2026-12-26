import {
  ChangesPanel,
  useWorkspaceGitChanges,
  type ToolWindowDefinition,
  type WorkspaceGitChanges,
  type WorkspaceRowFileActions,
} from "@agentre-hub/agentre-ui";
import { GitCompareArrows } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import type { ConsoleToolWindowSession } from "./session";
import { useAskMissingCwd, useSessionWorkspace } from "./workspace";

function ChangesContent({
  git,
  sourceKey,
  cwd,
  refreshCwd,
  fileActions,
}: {
  git: WorkspaceGitChanges;
  sourceKey: string;
  cwd: string | undefined;
  refreshCwd: ConsoleToolWindowSession["refreshCwd"];
  fileActions: WorkspaceRowFileActions;
}) {
  useAskMissingCwd(cwd, refreshCwd);
  // 打开窗口不重取改动，但目录可能在别处改过了：问一次，变了自然按新目录取。
  const opened = useRef(Boolean(cwd));
  useEffect(() => {
    if (opened.current) void refreshCwd();
  }, [refreshCwd]);

  return (
    <ChangesPanel
      sourceKey={sourceKey}
      cwd={cwd}
      state={git.state}
      onRetry={git.reload}
      gitAvailable={!git.notARepo}
      fileActions={fileActions}
    />
  );
}

/**
 * 「变更」：经中继列会话目录未提交的改动，设备离线显示离线并可重试。窗口没打开也取，图标条与
 * 「工具」弹层要显示计数；窗口内容用同一份结果。
 */
export function useChangesWindow(
  session: ConsoleToolWindowSession,
): ToolWindowDefinition {
  const { conversation, refreshCwd, turnEpoch } = session;
  const { t } = useTranslation();

  const { offline, cwd, sourceKey, port, fileActions } =
    useSessionWorkspace(session);

  const git = useWorkspaceGitChanges({
    port,
    // 设备清单可能比中继晚到，不能因此重取；真换了设备，port 会跟着换。
    sourceKey: conversation,
    cwd,
    refreshTick: turnEpoch,
  });
  // 换会话的那一次渲染里，git 还是上一条的（它在 effect 里才清掉），不能拿来计数。
  const [entered, setEntered] = useState<{
    conversation: string;
    leftover: WorkspaceGitChanges["state"] | null;
  }>({ conversation, leftover: null });
  if (entered.conversation !== conversation)
    setEntered({ conversation, leftover: git.state });
  const count =
    offline || git.state === entered.leftover
      ? undefined
      : (git.count ?? undefined);

  return useMemo(
    () => ({
      id: "changes",
      label: t("session.toolWindows.changes"),
      icon: GitCompareArrows,
      count,
      content: (
        <ChangesContent
          git={git}
          sourceKey={sourceKey}
          cwd={cwd}
          refreshCwd={refreshCwd}
          fileActions={fileActions}
        />
      ),
    }),
    [t, count, git, sourceKey, cwd, refreshCwd, fileActions],
  );
}

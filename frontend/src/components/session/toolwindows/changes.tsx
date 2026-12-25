import {
  ChangesPanel,
  useWorkspaceGitChanges,
  type ToolWindowDefinition,
  type WorkspacePort,
  type WorkspaceRowFileActions,
} from "@agentre-hub/agentre-ui";
import { GitCompareArrows } from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";

import type { ConsoleToolWindowSession } from "./session";
import { useAskMissingCwd, useSessionWorkspacePort } from "./workspace";

function ChangesContent({
  port,
  sourceKey,
  cwd,
  refreshCwd,
  offline,
  refreshTick,
  fileActions,
  onCountChange,
}: {
  port: WorkspacePort;
  sourceKey: string;
  cwd: string | undefined;
  refreshCwd: ConsoleToolWindowSession["refreshCwd"];
  offline: boolean;
  refreshTick: number;
  fileActions: WorkspaceRowFileActions;
  onCountChange: (key: string, count: number | undefined) => void;
}) {
  useAskMissingCwd(cwd, refreshCwd);
  const git = useWorkspaceGitChanges({
    port,
    sourceKey,
    cwd,
    enabled: true,
    refreshTick,
  });

  const gitAvailable = cwd !== "" && !git.notARepo;
  const nextCount = offline ? undefined : (git.count ?? undefined);

  useEffect(() => {
    onCountChange(sourceKey, nextCount);
  }, [onCountChange, sourceKey, nextCount]);

  return (
    <ChangesPanel
      sourceKey={sourceKey}
      cwd={cwd}
      state={git.state}
      onRetry={git.reload}
      gitAvailable={gitAvailable}
      fileActions={fileActions}
    />
  );
}

/** 「变更」：经中继列会话目录未提交改动，不可见时不请求，设备离线显示离线并可重试。 */
export function useChangesWindow(
  session: ConsoleToolWindowSession,
): ToolWindowDefinition {
  const {
    conversation,
    device,
    deviceOnline,
    client,
    cwd,
    refreshCwd,
    openFile,
    turnEpoch,
  } = session;
  const { t } = useTranslation();

  const offline = deviceOnline === false || !client;
  const effectiveCwd = offline ? undefined : cwd;
  const sourceKey = `${conversation}:${device?.fingerprint ?? ""}`;

  const [countState, setCountState] = useState<{
    key: string;
    count: number | undefined;
  }>({ key: sourceKey, count: undefined });

  const handleCountChange = useCallback(
    (key: string, next: number | undefined) => {
      setCountState((prev) =>
        prev.key === key && prev.count === next ? prev : { key, count: next },
      );
    },
    [],
  );

  const count =
    offline || countState.key !== sourceKey ? undefined : countState.count;

  const port = useSessionWorkspacePort(session);

  const fileActions = useMemo<WorkspaceRowFileActions>(
    () => ({
      onPreview: (path) => {
        openFile(path);
      },
      onPreviewInNewTab: (path) => {
        openFile(path);
      },
    }),
    [openFile],
  );

  return useMemo(
    () => ({
      id: "changes",
      label: t("session.toolWindows.changes"),
      icon: GitCompareArrows,
      count,
      content: (
        <ChangesContent
          port={port}
          sourceKey={sourceKey}
          cwd={effectiveCwd}
          refreshCwd={refreshCwd}
          offline={offline}
          refreshTick={turnEpoch}
          fileActions={fileActions}
          onCountChange={handleCountChange}
        />
      ),
    }),
    [
      t,
      count,
      port,
      sourceKey,
      effectiveCwd,
      refreshCwd,
      offline,
      turnEpoch,
      fileActions,
      handleCountChange,
    ],
  );
}

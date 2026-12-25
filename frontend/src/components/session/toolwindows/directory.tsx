import {
  DirectoryPanel,
  type DirectoryPanelProps,
  type ToolWindowDefinition,
  type WorkspaceRowFileActions,
} from "@agentre-hub/agentre-ui";
import { FolderTree } from "lucide-react";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";

import type { ConsoleToolWindowSession } from "./session";
import { useAskMissingCwd, useSessionWorkspacePort } from "./workspace";

function DirectoryContent({
  refreshCwd,
  ...panel
}: DirectoryPanelProps & Pick<ConsoleToolWindowSession, "refreshCwd">) {
  useAskMissingCwd(panel.cwd, refreshCwd);
  return <DirectoryPanel {...panel} />;
}

/** 「目录」：经中继浏览会话目录，不可见时不请求，设备离线显示离线并可重试。 */
export function useDirectoryWindow(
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
      id: "directory",
      label: t("session.toolWindows.directory"),
      icon: FolderTree,
      content: (
        <DirectoryContent
          port={port}
          sourceKey={sourceKey}
          cwd={effectiveCwd}
          refreshCwd={refreshCwd}
          refreshTick={turnEpoch}
          fileActions={fileActions}
        />
      ),
    }),
    [t, port, sourceKey, effectiveCwd, refreshCwd, turnEpoch, fileActions],
  );
}

import {
  DirectoryPanel,
  type DirectoryPanelProps,
  type ToolWindowDefinition,
} from "@agentre-hub/agentre-ui";
import { FolderTree } from "lucide-react";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";

import type { ConsoleToolWindowSession } from "./session";
import { useAskMissingCwd, useSessionWorkspace } from "./workspace";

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
  const { refreshCwd, turnEpoch } = session;
  const { t } = useTranslation();

  const { cwd, sourceKey, port, fileActions } = useSessionWorkspace(session);

  return useMemo(
    () => ({
      id: "directory",
      label: t("session.toolWindows.directory"),
      icon: FolderTree,
      content: (
        <DirectoryContent
          port={port}
          sourceKey={sourceKey}
          cwd={cwd}
          refreshCwd={refreshCwd}
          refreshTick={turnEpoch}
          fileActions={fileActions}
        />
      ),
    }),
    [t, port, sourceKey, cwd, refreshCwd, turnEpoch, fileActions],
  );
}

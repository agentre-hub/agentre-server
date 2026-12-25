import {
  DirectoryPanel,
  type ToolWindowDefinition,
  type WorkspaceRowFileActions,
} from "@agentre-hub/agentre-ui";
import { FolderTree } from "lucide-react";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";

import { createWorkspacePort } from "@/lib/workspacePort";

import type { ConsoleToolWindowSession } from "./session";

/** 「目录」：经中继浏览会话目录，不可见时不请求，设备离线显示离线并可重试。 */
export function useDirectoryWindow({
  conversation,
  device,
  deviceOnline,
  client,
  cwd,
  openFile,
  turnEpoch,
}: ConsoleToolWindowSession): ToolWindowDefinition {
  const { t } = useTranslation();

  const offline = deviceOnline === false || !client;
  const effectiveCwd = offline ? undefined : cwd;
  const sourceKey = `${conversation}:${device?.fingerprint ?? ""}`;

  const port = useMemo(
    () => createWorkspacePort({ client, cwd, deviceOnline }),
    [client, cwd, deviceOnline],
  );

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
        <DirectoryPanel
          port={port}
          sourceKey={sourceKey}
          cwd={effectiveCwd}
          refreshTick={turnEpoch}
          fileActions={fileActions}
        />
      ),
    }),
    [t, port, sourceKey, effectiveCwd, turnEpoch, fileActions],
  );
}

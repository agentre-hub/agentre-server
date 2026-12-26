import type {
  WorkspacePort,
  WorkspaceRowFileActions,
} from "@agentre-hub/agentre-ui";
import { useEffect, useMemo } from "react";

import { createWorkspacePort } from "@/lib/workspacePort";

import type { ConsoleToolWindowSession } from "./session";

/** 读会话目录的窗口用的那一份：每次取数先确认目录，再按它读。 */
function useSessionWorkspacePort({
  client,
  deviceOnline,
  refreshCwd,
}: ConsoleToolWindowSession): WorkspacePort {
  return useMemo(() => {
    // 不给它备用的目录：问到目录没了时，不能退回去读旧的那个。
    const port = createWorkspacePort({ client, cwd: "", deviceOnline });
    const fresh =
      <P extends { root: string }, R>(read: (params: P) => Promise<R>) =>
      async (params: P) =>
        read({ ...params, root: params.root || (await refreshCwd()) });
    return {
      listDir: fresh(port.listDir),
      searchFiles: fresh(port.searchFiles),
      gitChanges: fresh(port.gitChanges),
      gitState: fresh(port.gitState),
    };
  }, [client, deviceOnline, refreshCwd]);
}

/** 「变更」与「目录」共用的一份：离线时没有目录可读，换会话或换设备就是另一个来源。 */
export function useSessionWorkspace(session: ConsoleToolWindowSession) {
  const { conversation, device, deviceOnline, client, cwd, openFile } = session;
  const offline = deviceOnline === false || !client;
  const port = useSessionWorkspacePort(session);
  const fileActions = useMemo<WorkspaceRowFileActions>(() => {
    const open = (path: string) => void openFile(path);
    return { onPreview: open, onPreviewInNewTab: open };
  }, [openFile]);
  return {
    offline,
    cwd: offline ? undefined : cwd,
    sourceKey: `${conversation}:${device?.fingerprint ?? ""}`,
    port,
    fileActions,
  };
}

/** 窗口显示着而目录是空的：面板不会去取数，也就没人重问，这里替它问一次。 */
export function useAskMissingCwd(
  cwd: string | undefined,
  refreshCwd: ConsoleToolWindowSession["refreshCwd"],
) {
  useEffect(() => {
    if (cwd === "") void refreshCwd();
  }, [cwd, refreshCwd]);
}

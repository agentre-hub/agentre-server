import type { WorkspacePort } from "@agentre-hub/agentre-ui";
import { useEffect, useMemo } from "react";

import { createWorkspacePort } from "@/lib/workspacePort";

import type { ConsoleToolWindowSession } from "./session";

/** 读会话目录的窗口用的那一份：每次取数先确认目录，再按它读。 */
export function useSessionWorkspacePort({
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

/** 窗口显示着而目录是空的：面板不会去取数，也就没人重问，这里替它问一次。 */
export function useAskMissingCwd(
  cwd: string | undefined,
  refreshCwd: ConsoleToolWindowSession["refreshCwd"],
) {
  useEffect(() => {
    if (cwd === "") void refreshCwd();
  }, [cwd, refreshCwd]);
}

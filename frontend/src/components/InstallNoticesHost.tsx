/**
 * 市场安装的结果通知，挂在登录后的每一页：安装弹窗关了、离开了市场，也说得出装好没有。
 * 刷新或手机把页面收走之后，没做完的安装由这里按账号接着跟。
 */
import { useEffect, useMemo } from "react";
import { useNavigate } from "react-router-dom";
import { InstallNotices } from "@agentre-hub/agentre-ui";

import { appDetailPath } from "@/lib/appRoutes";
import { createConsoleAppsPort } from "@/lib/appsPort";
import { pluginSettingsPath } from "@/lib/pluginRoutes";
import { createConsolePluginsPort } from "@/lib/pluginsPort";

export function InstallNoticesHost({ account }: { account: number }) {
  const navigate = useNavigate();
  const ports = useMemo(() => {
    const apps = createConsoleAppsPort();
    return { apps, market: createConsolePluginsPort({ apps }) };
  }, []);
  useEffect(
    () => () => {
      ports.apps.dispose();
      ports.market.dispose();
    },
    [ports],
  );
  const resume = useMemo(
    () => ({
      storageKey: `agentre.console.installs.${account}`,
      port: ports.market,
    }),
    [account, ports],
  );
  return (
    <InstallNotices
      resume={resume}
      onOpen={({ appId, syncId }) => {
        if (appId) navigate(appDetailPath(appId));
        else if (syncId) navigate(pluginSettingsPath(syncId));
      }}
    />
  );
}

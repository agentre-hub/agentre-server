/**
 * 对话右侧应用面板的宿主端口（实现 `@agentre-hub/agentre-ui` 的 `AppPanelsPort`），以及它与
 * 应用页共用的程序应用内嵌端口（`AppFramePort`）。
 *
 * 应用清单、控制与日志沿用应用页的端口；程序应用经端口转发打开，转发域名与控制台同站时
 * 浏览器在内嵌框里自己走完转发登录，最终页面与取到的地址同源。
 */
import {
  createAppPanels,
  type AppFramePort,
  type AppPanels,
  type AppPanelsPort,
  type AppView,
  type PluginsPort,
} from "@agentre-hub/agentre-ui";

import { subscribeAccountChannel } from "@/hooks/use-account-channel";
import { refreshMe, type PortForwardStatus } from "@/hooks/use-me";
import i18n from "@/i18n";
import {
  AccountChannelDevicePresence,
  AccountChannelSyncVersion,
} from "@/lib/accountChannel";
import { createConsoleAppsPort, type ConsoleAppsPort } from "@/lib/appsPort";
import { browserStorage } from "@/lib/browserStorage";
import { onBusinessDataWiped } from "@/lib/localStore";
import { toPluginPortError } from "@/lib/pluginRpcErrors";
import { createConsolePluginsPort } from "@/lib/pluginsPort";
import { classifyPortForwardLinkError } from "@/lib/portForward";

/** 当前部署能不能在控制台里内嵌程序应用；还不知道时按能处理，打开失败会另行说明。 */
export function forwardingHosting(
  status: PortForwardStatus | undefined,
): AppPanelsPort["hosting"] {
  if (status === undefined) return undefined;
  if (!status.enabled) return "forwarding_disabled";
  return status.same_site ? undefined : "cross_site";
}

/** 把运行中的程序应用放进界面：地址每次现取，也能在新标签页打开。 */
export function createConsoleAppFramePort(
  apps: Pick<ConsoleAppsPort, "resolveProgramOpenUrl">,
): AppFramePort {
  const openUrl = async (app: AppView): Promise<string> => {
    try {
      return await apps.resolveProgramOpenUrl(app.id);
    } catch (err) {
      // 身份里的「转发已开启」过时了：重新核对后面板会改说没有开启。
      if (classifyPortForwardLinkError(err).kind === "unavailable") refreshMe();
      throw toPluginPortError(err, "app");
    }
  };

  return {
    async openApp(app) {
      return { kind: "page", url: await openUrl(app) };
    },

    externalTarget: "newTab",
    async openExternal(app) {
      // 等地址回来再开会被当成弹窗拦掉：点下去当场先开一个空白标签。
      const tab = window.open("", "_blank");
      if (tab) tab.opener = null;
      let url: string;
      try {
        url = await openUrl(app);
      } catch (err) {
        tab?.close();
        throw err;
      }
      if (tab) tab.location.href = url;
      else window.open(url, "_blank", "noopener,noreferrer");
    },
  };
}

/** `hosting` 与 `openForwardingSettings` 随登录的人变，由面板组件给。 */
export function createConsoleAppPanelsPort({
  apps,
  market,
}: {
  apps: ConsoleAppsPort;
  market: PluginsPort;
}): AppPanelsPort {
  /** 面板手上的清单，用来认慢设备晚到的应答有没有带来变化。 */
  let known = "";

  return {
    async listApps() {
      const list = await apps.listApps();
      known = JSON.stringify(list);
      return list;
    },
    listDevices: apps.listDevices,
    controlApp: apps.controlApp,
    getAppLog: apps.getAppLog,
    openExternalUrl: (url) => {
      window.open(url, "_blank", "noopener,noreferrer");
    },
    market,

    ...createConsoleAppFramePort(apps),

    onChanged(listener) {
      // 可能落后了的那种信号两路都到，失效要排在重读前面。
      const offWebApps = subscribeAccountChannel(
        [AccountChannelSyncVersion],
        () => apps.invalidateWebApps(),
      );
      const offChanged = subscribeAccountChannel(
        [AccountChannelSyncVersion, AccountChannelDevicePresence],
        listener,
      );
      // 重读会再问一遍慢设备，它答得还是一样就到此为止。
      apps.setOnLateAppsUpdate((late) => {
        if (JSON.stringify(late) !== known) listener();
      });
      return () => {
        offWebApps();
        offChanged();
        apps.setOnLateAppsUpdate(null);
      };
    },
  };
}

let current: {
  account: number;
  panels: AppPanels;
  dispose: () => void;
} | null = null;

function drop(): void {
  current?.dispose();
  current = null;
}
onBusinessDataWiped(drop);

/** 这个账号的应用面板：所有对话共用一份清单，加了哪些应用记在这个浏览器里。 */
export function consoleAppPanels(account: number): AppPanels {
  if (current?.account === account) return current.panels;
  drop();
  const apps = createConsoleAppsPort();
  const market = createConsolePluginsPort({
    apps,
    getOfficialSourceName: () => i18n.t("plugins.officialSourceName"),
  });
  const panels = createAppPanels({
    port: createConsoleAppPanelsPort({ apps, market }),
    storage: browserStorage(),
    storageKey: `agentre.console.appPanels.${account}`,
  });
  current = {
    account,
    panels,
    dispose: () => {
      apps.dispose();
      market.dispose();
    },
  };
  return panels;
}

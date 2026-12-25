import type { AppView, PluginsPort } from "@agentre-hub/agentre-ui";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { subscribeAccountChannel } from "@/hooks/use-account-channel";
import { refreshMe } from "@/hooks/use-me";
import { ApiError } from "@/lib/api";
import {
  consoleAppPanels,
  createConsoleAppPanelsPort,
  forwardingHosting,
} from "@/lib/appPanelsPort";
import type { AppsListMeta, ConsoleAppsPort } from "@/lib/appsPort";
import { resetLoadedBusinessCachesForTest } from "@/lib/localStore";

vi.mock("@/hooks/use-account-channel", () => ({
  subscribeAccountChannel: vi.fn(() => () => {}),
}));
vi.mock("@/hooks/use-me", () => ({ refreshMe: vi.fn() }));

const VNC: AppView = {
  id: "fp-1::vnc",
  name: "远程桌面",
  kind: "program",
  state: "running",
  deviceFingerprint: "fp-1",
  source: { type: "market" },
};
const URL_1 = "https://abcd1234efgh.fw.example.com/ui/";
const domainUnset = () => new ApiError(31200, "这个部署此刻提供不了", 503);

function setup(resolveProgramOpenUrl = vi.fn(async () => URL_1)) {
  let late: ((apps: AppView[], meta: AppsListMeta) => void) | null = null;
  const apps = {
    listApps: vi.fn(async () => [VNC]),
    listDevices: vi.fn(async () => []),
    controlApp: vi.fn(),
    getAppLog: vi.fn(),
    resolveProgramOpenUrl,
    invalidateWebApps: vi.fn(),
    setOnLateAppsUpdate: vi.fn((cb: typeof late) => {
      late = cb;
    }),
    dispose: vi.fn(),
  };
  const port = createConsoleAppPanelsPort({
    apps: apps as unknown as ConsoleAppsPort,
    market: {} as PluginsPort,
  });
  return {
    apps,
    port,
    answerLate: (list: AppView[]) =>
      late?.(list, { pendingDeviceFps: new Set() }),
  };
}

afterEach(() => void vi.restoreAllMocks());

describe("内嵌打开程序应用", () => {
  it("每次都现取转发地址，以页面加载完为到达", async () => {
    const { port, apps } = setup();
    await expect(port.openApp(VNC)).resolves.toEqual({
      kind: "page",
      url: URL_1,
    });
    await port.openApp(VNC);
    expect(apps.resolveProgramOpenUrl).toHaveBeenCalledTimes(2);
    expect(apps.resolveProgramOpenUrl).toHaveBeenCalledWith(VNC.id);
  });

  it("转发刚被关掉：重新核对身份，让面板改说「没有开启端口转发」，报出的错带原因码", async () => {
    const { port } = setup(vi.fn(() => Promise.reject(domainUnset())));
    await expect(port.openApp(VNC)).rejects.toMatchObject({
      code: "app_failed",
    });
    expect(refreshMe).toHaveBeenCalledOnce();
  });
});

describe("在新标签页打开", () => {
  const blankTab = () => ({
    opener: window as unknown,
    location: { href: "about:blank" },
    close: vi.fn(),
  });

  it("点下去当场就开空白标签，地址拿到再写进去，且那一页够不着控制台", async () => {
    let answer = (_url: string) => {};
    const { port } = setup(
      vi.fn(() => new Promise<string>((resolve) => (answer = resolve))),
    );
    const tab = blankTab();
    const open = vi
      .spyOn(window, "open")
      .mockReturnValue(tab as unknown as Window);
    const done = port.openExternal(VNC);
    expect(open).toHaveBeenCalledWith("", "_blank");
    expect(tab.opener).toBeNull();
    answer(URL_1);
    await done;
    expect(tab.location.href).toBe(URL_1);
    expect(open).toHaveBeenCalledOnce();
  });

  it("拿不到地址：关掉空白标签，报出带原因码的错", async () => {
    const { port } = setup(vi.fn(() => Promise.reject(domainUnset())));
    const tab = blankTab();
    vi.spyOn(window, "open").mockReturnValue(tab as unknown as Window);
    await expect(port.openExternal(VNC)).rejects.toMatchObject({
      code: "app_failed",
    });
    expect(tab.close).toHaveBeenCalledOnce();
  });

  it("空白标签被拦：拿到地址后直接再开一次", async () => {
    const { port } = setup();
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    await port.openExternal(VNC);
    expect(open).toHaveBeenLastCalledWith(
      URL_1,
      "_blank",
      "noopener,noreferrer",
    );
  });
});

describe("清单变化", () => {
  beforeEach(() => void vi.mocked(subscribeAccountChannel).mockClear());

  /** 按账号信号的分发规矩喊一次：null = 可能落后了，喊所有人。 */
  const signal = (type: string | null) => {
    for (const [types, refresh] of vi.mocked(subscribeAccountChannel).mock
      .calls) {
      if (type === null || types.includes(type)) refresh();
    }
  };

  it("设备上报变化就通知；账号同步或可能落后时，网页应用也重新读；每次只通知一遍", () => {
    const { port, apps } = setup();
    const changed = vi.fn();
    port.onChanged(changed);
    signal("device_presence");
    expect(changed).toHaveBeenCalledTimes(1);
    expect(apps.invalidateWebApps).not.toHaveBeenCalled();
    changed.mockImplementation(() =>
      expect(apps.invalidateWebApps).toHaveBeenCalled(),
    );
    signal("sync_version");
    expect(changed).toHaveBeenCalledTimes(2);
    signal(null);
    expect(changed).toHaveBeenCalledTimes(3);
  });

  it("应答慢的设备晚到时：内容真的变了才通知，不会来回重读", async () => {
    const { port, answerLate } = setup();
    const changed = vi.fn();
    const stop = port.onChanged(changed);
    await port.listApps();
    answerLate([{ ...VNC }]);
    expect(changed).not.toHaveBeenCalled();
    answerLate([{ ...VNC, state: "stopped" }]);
    expect(changed).toHaveBeenCalledOnce();
    stop();
    answerLate([]);
    expect(changed).toHaveBeenCalledOnce();
  });
});

describe("能不能内嵌", () => {
  it.each([
    [undefined, undefined],
    [{ enabled: false, same_site: false }, "forwarding_disabled"],
    [{ enabled: true, same_site: false }, "cross_site"],
    [{ enabled: true, same_site: true }, undefined],
  ])("%o → %s", (status, hosting) => {
    expect(forwardingHosting(status)).toBe(hosting);
  });
});

describe("每个账号一份", () => {
  beforeEach(() => localStorage.clear());

  it("同一账号共用一份；换账号看不到上一个账号加过的应用；登出后内存里不留清单，记忆还在", () => {
    const first = consoleAppPanels(1);
    first.add("free", { app: "web:notes" });
    expect(consoleAppPanels(1)).toBe(first);
    expect(consoleAppPanels(2).getState().entries).toEqual({});

    resetLoadedBusinessCachesForTest();
    const again = consoleAppPanels(1);
    expect(again).not.toBe(first);
    expect(again.getState().entries.free).toEqual([{ app: "web:notes" }]);
  });
});

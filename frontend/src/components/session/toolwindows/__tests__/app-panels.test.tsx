import {
  KeepAliveProvider,
  ToolWindowLayout,
  createAppPanels,
  createToolWindowLayoutStore,
  type AppPanels,
  type AppPanelsPort,
  type AppView,
  type PluginDeviceOption,
} from "@agentre-hub/agentre-ui";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { useState } from "react";
import { MemoryRouter, useLocation } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { makeDevice } from "@/__tests__/review-fixtures";
import { refreshMe, useMe, type Me } from "@/hooks/use-me";
import i18n from "@/i18n";
import { consoleAppPanels } from "@/lib/appPanelsPort";

import { CompactAppPicker, useAppPanels } from "../app-panels";
import { consoleToolWindowLayout } from "../layout";

vi.mock("@/hooks/use-me", () => ({ useMe: vi.fn(), refreshMe: vi.fn() }));
vi.mock("@/lib/appPanelsPort", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/appPanelsPort")>()),
  consoleAppPanels: vi.fn(),
}));
vi.mock("../layout", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../layout")>();
  return {
    ...actual,
    consoleToolWindowLayout: createToolWindowLayoutStore({
      storage: null,
      layoutKey: "test",
      defaults: { windows: [], shown: {} },
    }),
  };
});

const VNC_WINDOW = "app:program:vnc";
const DEVICE = makeDevice({ fingerprint: "fp-1", name: "构建机" });

const vnc = (over: Partial<AppView> = {}): AppView => ({
  id: "fp-1::vnc",
  name: "远程桌面",
  kind: "program",
  state: "running",
  deviceFingerprint: "fp-1",
  deviceName: "构建机",
  deviceOnline: true,
  source: { type: "market" },
  ...over,
});
const NOTES: AppView = {
  id: "notes",
  name: "便签",
  kind: "web",
  state: "running",
  html: "<p>便签内容</p>",
  source: { type: "agent" },
};

let apps: AppView[];
let devices: PluginDeviceOption[];
let port: AppPanelsPort;
let panels: AppPanels;

function signedInAs(me: Partial<Me> | null) {
  vi.mocked(useMe).mockReturnValue({
    me: me && ({ user_id: 7, is_admin: false, ...me } as Me),
    status: "ready",
    attempt: 0,
    inFlight: false,
    retry: () => {},
  });
}
const forwarding = (enabled: boolean, same_site: boolean) => ({
  port_forward: { enabled, same_site },
});

beforeEach(() => {
  void i18n.changeLanguage("zh-CN");
  vi.mocked(refreshMe).mockClear();
  consoleToolWindowLayout.setState(consoleToolWindowLayout.getInitialState());
  apps = [vnc(), NOTES];
  devices = [{ fingerprint: "fp-1", name: "构建机", online: true }];
  port = {
    listApps: async () => apps,
    listDevices: async () => devices,
    controlApp: vi.fn(),
    getAppLog: vi.fn(),
    openApp: vi.fn(async () => ({
      kind: "page" as const,
      url: "https://abcd1234efgh.fw.example.com/",
    })),
    openExternal: vi.fn(async () => {}),
    externalTarget: "newTab",
    onChanged: () => () => {},
  };
  panels = createAppPanels({ port, storage: null, storageKey: "k" });
  vi.mocked(consoleAppPanels).mockReturnValue(panels);
  signedInAs(forwarding(true, true));
});

const Where = () => {
  const { pathname, search, state } = useLocation();
  const { appTab } = (state ?? {}) as { appTab?: string };
  return (
    <output data-testid="where">
      {pathname + search + (appTab ? ` ${appTab}` : "")}
    </output>
  );
};

function Session({
  projectId,
  device = DEVICE,
}: {
  projectId: string | null | undefined;
  device?: typeof DEVICE | null;
}) {
  const { windows, addButton } = useAppPanels({ device, projectId });
  return (
    <ToolWindowLayout
      store={consoleToolWindowLayout}
      windows={windows}
      stripEnd={addButton}
    >
      <main />
    </ToolWindowLayout>
  );
}

async function renderSession(props: Parameters<typeof Session>[0]) {
  const view = render(
    <MemoryRouter initialEntries={["/chat/1"]}>
      <Where />
      <KeepAliveProvider>
        <Session {...props} />
      </KeepAliveProvider>
    </MemoryRouter>,
  );
  await act(async () => {});
  return view;
}
const added = (projectId: string | null, app = "program:vnc") => {
  panels.add(projectId ? `project:${projectId}` : "free", { app });
  consoleToolWindowLayout.getState().show(`app:${app}`);
};
const where = () => screen.getByTestId("where").textContent;
const body = () =>
  document.querySelector<HTMLElement>("[data-keep-alive-item]")!;

describe("在会话右侧添加应用", () => {
  it("从「+」选中就打开并拿到焦点，只加到这个项目", async () => {
    const view = await renderSession({ projectId: "p1" });
    fireEvent.click(screen.getByRole("button", { name: "添加应用" }));
    fireEvent.click(await screen.findByRole("button", { name: /远程桌面/ }));
    await waitFor(() =>
      expect(document.activeElement).toBe(
        screen.getByRole("region", { name: "远程桌面" }),
      ),
    );
    const frame =
      await screen.findByTitle<HTMLIFrameElement>("远程桌面 · 构建机");
    expect(frame.src).toBe("https://abcd1234efgh.fw.example.com/");
    expect(Object.keys(panels.getState().entries)).toEqual(["project:p1"]);
    view.unmount();

    await renderSession({ projectId: null });
    expect(screen.queryByRole("button", { name: "远程桌面" })).toBeNull();
  });

  it("「去市场找应用」打开应用市场", async () => {
    await renderSession({ projectId: null });
    fireEvent.click(screen.getByRole("button", { name: "添加应用" }));
    fireEvent.click(
      await screen.findByRole("button", { name: "去市场找应用" }),
    );
    expect(where()).toBe("/plugins?view=market&kind=app");
  });

  it("还不知道会话属于哪个项目，或还不知道是谁：不出应用，也不能添加", async () => {
    added(null);
    const view = await renderSession({ projectId: undefined });
    expect(screen.queryByRole("button", { name: "添加应用" })).toBeNull();
    expect(screen.queryByRole("button", { name: "远程桌面" })).toBeNull();
    view.unmount();
    signedInAs(null);
    await renderSession({ projectId: null });
    expect(screen.queryByRole("button", { name: "添加应用" })).toBeNull();
  });

  it("手机上从弹层里选：选中后交出窗口并收起", async () => {
    const onPick = vi.fn();
    function Phone() {
      const { renderPicker } = useAppPanels({
        device: DEVICE,
        projectId: "p1",
      });
      const [open, setOpen] = useState(true);
      return (
        <CompactAppPicker
          open={open}
          onClose={() => setOpen(false)}
          onPick={onPick}
          renderPicker={renderPicker}
        />
      );
    }
    render(
      <MemoryRouter>
        <Phone />
      </MemoryRouter>,
    );
    const sheet = screen.getByRole("dialog", { name: "添加应用" });
    fireEvent.click(await within(sheet).findByRole("button", { name: /便签/ }));
    await waitFor(() => expect(onPick).toHaveBeenCalledWith("app:web:notes"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(panels.getState().entries["project:p1"]).toHaveLength(1);
  });
});

describe("设备与转发的状态", () => {
  it("设备离线：程序应用说明离线，网页应用照常显示", async () => {
    devices = [{ ...devices[0], online: false }];
    apps = [vnc({ deviceOnline: false }), NOTES];
    added(null);
    const view = await renderSession({ projectId: null });
    expect(body().textContent).toContain("构建机 离线");
    expect(port.openApp).not.toHaveBeenCalled();
    view.unmount();

    act(() => added(null, "web:notes"));
    await renderSession({ projectId: null });
    expect(
      screen.getByTitle<HTMLIFrameElement>("便签").getAttribute("srcdoc"),
    ).toContain("便签内容");
  });

  it("会话所在设备已移除：说的是会话所在设备，不是一个空名字", async () => {
    added(null);
    await renderSession({ projectId: null, device: null });
    expect(body().textContent).toContain("会话所在设备 离线");
  });

  it("没有开启端口转发：管理员能去设置，其他人只看到说明；身份再核对一次", async () => {
    signedInAs(forwarding(false, false));
    added(null);
    const view = await renderSession({ projectId: null });
    expect(body().textContent).toContain("没有开启端口转发，请联系管理员。");
    expect(within(body()).queryByRole("button")).toBeNull();
    expect(port.openApp).not.toHaveBeenCalled();
    expect(refreshMe).toHaveBeenCalledOnce();
    view.unmount();

    signedInAs({ ...forwarding(false, false), is_admin: true });
    await renderSession({ projectId: null });
    fireEvent.click(within(body()).getByRole("button", { name: "去设置" }));
    expect(where()).toBe("/admin/settings?section=network");
  });

  it("没有加过应用时，不为转发状态多核对身份", async () => {
    signedInAs(forwarding(false, false));
    await renderSession({ projectId: null });
    expect(refreshMe).not.toHaveBeenCalled();
  });

  it("转发域名与控制台不同站：不内嵌，在新标签页打开", async () => {
    signedInAs(forwarding(true, false));
    added(null);
    await renderSession({ projectId: null });
    expect(port.openApp).not.toHaveBeenCalled();
    fireEvent.click(
      within(body()).getByRole("button", { name: "在新标签页打开" }),
    );
    expect(port.openExternal).toHaveBeenCalledWith(apps[0]);
  });

  it("设置没填完：直接去这个应用的设置", async () => {
    apps = [vnc({ state: "stopped", missingConfig: ["pw"] })];
    added(null);
    await renderSession({ projectId: null });
    fireEvent.click(within(body()).getByRole("button", { name: "去填写" }));
    expect(where()).toBe("/apps/fp-1%3A%3Avnc settings");
  });

  it("窗口声明了常驻：换到同设备的另一条会话时页面不重载", async () => {
    added(null);
    const view = await renderSession({ projectId: null });
    const frame = await screen.findByTitle("远程桌面 · 构建机");
    view.rerender(
      <MemoryRouter initialEntries={["/chat/1"]}>
        <Where />
        <KeepAliveProvider>
          <Session key="s2" projectId={null} />
        </KeepAliveProvider>
      </MemoryRouter>,
    );
    await act(async () => {});
    expect(screen.getByTitle("远程桌面 · 构建机")).toBe(frame);
    expect(consoleToolWindowLayout.getState().windowIds).toContain(VNC_WINDOW);
  });
});

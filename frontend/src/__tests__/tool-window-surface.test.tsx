/**
 * 停靠与占满一屏之间换来换去：常驻内容（内嵌页、终端）不重新加载；从窗口里去别处时，
 * 历史里窗口那一格先退掉。
 */
import {
  KeepAliveProvider,
  ThemeProvider,
  type ToolWindowDefinition,
} from "@agentre-hub/agentre-ui";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { ListTree } from "lucide-react";
import { useRef } from "react";
import {
  MemoryRouter,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { CompactToolWindows } from "@/components/session/toolwindows/CompactToolWindows";
import { ConsoleToolWindowLayout } from "@/components/session/toolwindows/ConsoleToolWindowLayout";
import { consoleToolWindowLayout } from "@/components/session/toolwindows/layout";
import { useToolWindowSurface } from "@/components/session/toolwindows/surface";
import i18n from "@/i18n";

let areaWidth = 0;
let remeasure: (() => void)[] = [];

function resize(width: number) {
  areaWidth = width;
  act(() => remeasure.forEach((cb) => cb()));
}

function Session() {
  const surface = useToolWindowSurface();
  const { areaRef, compact } = surface;
  const navigate = useNavigate();
  const triggerRef = useRef<HTMLButtonElement>(null);
  const windows: ToolWindowDefinition[] = [
    {
      id: "app:demo",
      label: "演示",
      icon: ListTree,
      keepAlive: { key: "app:demo", idleMs: 300_000 },
      content: <iframe title="demo" />,
    },
    {
      id: "outline",
      label: "大纲",
      icon: ListTree,
      content: (
        <button
          onClick={() =>
            surface.afterScreen(() => void navigate("/chat?file=a.ts"))
          }
        >
          open-file
        </button>
      ),
    },
  ];
  return (
    <div ref={areaRef} data-own-sheet="">
      <ConsoleToolWindowLayout
        windows={windows}
        projectId={null}
        docked={compact === false}
      >
        <button ref={triggerRef} onClick={() => surface.setSheetOpen(true)}>
          tools
        </button>
      </ConsoleToolWindowLayout>
      {compact ? (
        <CompactToolWindows
          windows={windows}
          surface={surface}
          renderAppPicker={null}
          onSelect={surface.reveal}
          triggerRef={triggerRef}
        />
      ) : null}
    </div>
  );
}

function Probe() {
  const { pathname, search } = useLocation();
  const navigate = useNavigate();
  return (
    <>
      <span data-testid="path">{pathname + search}</span>
      <button onClick={() => navigate(-1)}>system-back</button>
    </>
  );
}

function openAt(width: number) {
  areaWidth = width;
  render(
    <ThemeProvider>
      <MemoryRouter initialEntries={["/prev", "/chat"]} initialIndex={1}>
        <KeepAliveProvider>
          <Probe />
          <Routes>
            <Route path="/chat" element={<Session />} />
            <Route path="*" element={null} />
          </Routes>
        </KeepAliveProvider>
      </MemoryRouter>
    </ThemeProvider>,
  );
}

const frame = () => document.querySelector('iframe[title="demo"]');
const path = () => screen.getByTestId("path").textContent;
const back = () => fireEvent.click(screen.getByText("system-back"));
const sheet = () => screen.getByRole("dialog", { name: "工具" });

beforeEach(async () => {
  localStorage.clear();
  consoleToolWindowLayout.rehydrate();
  await i18n.changeLanguage("zh-CN");
  remeasure = [];
  vi.stubGlobal(
    "ResizeObserver",
    class {
      cb: () => void;
      constructor(cb: () => void) {
        this.cb = cb;
      }
      observe(el: Element) {
        if (el.matches("[data-own-sheet]")) remeasure.push(this.cb);
      }
      unobserve() {}
      disconnect() {
        remeasure = remeasure.filter((cb) => cb !== this.cb);
      }
    },
  );
  vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockImplementation(
    function (this: HTMLElement) {
      return this.hasAttribute("data-own-sheet") ? areaWidth : 0;
    },
  );
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("工具窗摆在哪", () => {
  it("切换、关闭再打开、跨过分界：还是同一个内嵌页；应用自成一组", async () => {
    openAt(500);
    fireEvent.click(screen.getByText("tools"));
    const apps = within(sheet()).getByRole("group", { name: "应用" });
    fireEvent.click(within(apps).getByRole("button", { name: "演示" }));
    const shown = await screen.findByRole("dialog", { name: "演示" });
    const first = frame();
    expect(first).toBeTruthy();

    fireEvent.click(within(shown).getByRole("button", { name: "切换窗口" }));
    fireEvent.click(within(sheet()).getByRole("button", { name: "大纲" }));
    const outline = await screen.findByRole("dialog", { name: "大纲" });
    expect(first!.isConnected).toBe(true);
    fireEvent.click(within(outline).getByRole("button", { name: "返回" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(first!.isConnected).toBe(true);

    fireEvent.click(screen.getByText("tools"));
    fireEvent.click(within(sheet()).getByRole("button", { name: "演示" }));
    await screen.findByRole("dialog", { name: "演示" });
    expect(frame()).toBe(first);

    resize(900);
    expect(
      document.querySelector('[data-tool-window="app:demo"]'),
    ).toBeTruthy();
    expect(frame()).toBe(first);
    resize(500);
    expect(first!.isConnected).toBe(true);
  });

  it("从窗口里打开文件：返回先回到对话，再离开会话", async () => {
    openAt(500);
    fireEvent.click(screen.getByText("tools"));
    fireEvent.click(within(sheet()).getByRole("button", { name: "大纲" }));
    await screen.findByRole("dialog", { name: "大纲" });
    fireEvent.click(screen.getByText("open-file"));
    await waitFor(() => expect(path()).toBe("/chat?file=a.ts"));
    expect(screen.queryByRole("dialog")).toBeNull();
    back();
    await waitFor(() => expect(path()).toBe("/chat"));
    expect(screen.queryByRole("dialog")).toBeNull();
    back();
    expect(path()).toBe("/prev");
  });
});

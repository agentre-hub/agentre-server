import { KeepAliveProvider } from "@agentre-hub/agentre-ui";
import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { Toaster } from "sonner";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { useConsoleToolWindows } from "@/components/session/toolwindows";
import { makeConsoleSession } from "@/components/session/toolwindows/__tests__/console-session";
import { useTerminalWindow } from "@/components/session/toolwindows/terminal";
import { useWebPreviewWindow } from "@/components/session/toolwindows/web-preview";
import i18n from "@/i18n";
import type { RelayClient } from "@/lib/relayClient";

describe("控制台终端与网页预览窗口", () => {
  beforeEach(() => void i18n.changeLanguage("zh-CN"));

  it("useConsoleToolWindows 登记了 terminal 和 webPreview，且 webPreview 声明 keepAlive", () => {
    let ids: string[] = [];
    let webPreviewKeepAlive: unknown;
    const session = makeConsoleSession();

    function Probe() {
      const { windows } = useConsoleToolWindows(session);
      ids = windows.map((w) => w.id);
      webPreviewKeepAlive = windows.find(
        (w) => w.id === "webPreview",
      )?.keepAlive;
      return null;
    }

    render(
      <MemoryRouter>
        <KeepAliveProvider>
          <Probe />
        </KeepAliveProvider>
      </MemoryRouter>,
    );

    expect(ids).toContain("terminal");
    expect(ids).toContain("webPreview");
    expect(webPreviewKeepAlive).toMatchObject({
      key: `webPreview:${session.conversation}`,
    });
  });

  it("终端窗口离线时显示离线提示且 running 为 false", () => {
    let running: boolean | undefined;

    function Probe() {
      const win = useTerminalWindow(
        makeConsoleSession({ deviceOnline: false, client: null }),
      );
      running = win.running;
      return <>{win.content}</>;
    }

    render(<Probe />);
    expect(running).toBe(false);
    expect(screen.getByRole("status")).toBeTruthy();
  });

  it("会话没有工作目录：新建终端只给出说明，不开标签", async () => {
    const refreshCwd = vi.fn(async () => "");
    const session = makeConsoleSession({
      client: { request: vi.fn() } as unknown as RelayClient,
      cwd: "/repo",
      refreshCwd,
    });
    function Probe() {
      return <>{useTerminalWindow(session).content}</>;
    }

    render(
      <>
        <Probe />
        <Toaster />
      </>,
    );
    const create = screen.getByRole("button", { name: "新建终端" });
    fireEvent.click(create);
    expect(await screen.findByText("这个会话没有工作目录")).toBeTruthy();
    expect(refreshCwd).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("tab")).toBeNull();
    expect(create.isConnected).toBe(true);
  });

  it("网页预览窗口离线时显示离线提示", async () => {
    function Probe() {
      const win = useWebPreviewWindow(
        makeConsoleSession({
          deviceOnline: false,
          client: null as RelayClient | null,
        }),
      );
      return <>{win.content}</>;
    }

    render(<Probe />);
    expect(await screen.findByRole("button")).toBeTruthy();
  });
});

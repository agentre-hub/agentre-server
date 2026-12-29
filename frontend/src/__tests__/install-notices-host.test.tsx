import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router-dom";
import { Toaster } from "sonner";
import { afterEach, expect, it, vi } from "vitest";

import { InstallNoticesHost } from "@/components/InstallNoticesHost";
import "@/i18n";

const { listAppsOn, install } = vi.hoisted(() => ({
  listAppsOn: vi.fn(async () => []),
  install: vi.fn(async () => ({ appId: "fp-desktop::panel" })),
}));
vi.mock("@/lib/appsPort", () => ({
  createConsoleAppsPort: () => ({
    listApps: async () => [],
    listAppsOn,
    dispose: () => {},
  }),
}));
vi.mock("@/lib/pluginsPort", () => ({
  createConsolePluginsPort: ({
    apps,
  }: {
    apps: { listAppsOn: (fp: string) => Promise<unknown> };
  }) => ({
    installFromMarket: install,
    listInstalledApps: (fp: string) => apps.listAppsOn(fp),
    dispose: () => {},
  }),
}));

function Path() {
  return <output data-testid="path">{useLocation().pathname}</output>;
}

afterEach(() => localStorage.clear());

it("接着跟刷新前没装完的应用，装好后通知里能打开它；别的账号留下的不碰", async () => {
  const unfinished = JSON.stringify([
    {
      item: {
        id: "__official__/apps/panel",
        kind: "app",
        appKind: "program",
        key: "panel",
        name: "Panel",
        description: "",
        version: "1.0.0",
      },
      deviceFingerprint: "fp-desktop",
      deviceName: "Home Mac",
      startedAt: Date.now() - 5_000,
    },
  ]);
  localStorage.setItem("agentre.console.installs.7", unfinished);
  localStorage.setItem("agentre.console.installs.8", unfinished);
  render(
    <MemoryRouter initialEntries={["/devices"]}>
      <InstallNoticesHost account={7} />
      <Path />
      <Toaster />
    </MemoryRouter>,
  );

  const open = await screen.findByRole("button", { name: /^Open$/i });
  expect(listAppsOn).toHaveBeenCalledWith("fp-desktop");
  expect(install).toHaveBeenCalledTimes(1);
  expect(localStorage.getItem("agentre.console.installs.7")).toBeNull();
  expect(localStorage.getItem("agentre.console.installs.8")).toBe(unfinished);

  await act(async () => {
    fireEvent.click(open);
  });
  await waitFor(() =>
    expect(decodeURIComponent(screen.getByTestId("path").textContent!)).toBe(
      "/apps/fp-desktop::panel",
    ),
  );
});

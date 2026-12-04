import { render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ThemeProvider } from "@agentre-hub/agentre-ui";

import { api } from "@/lib/api";
import * as accountChannel from "@/lib/accountChannel";
import i18n from "@/i18n";
import Org from "@/pages/Org";
import type { OrgChartResponse } from "@/pages/org/types";

/**
 * 审计第 10 项：Agent 详情里工具的控件在手机上太小。共享包的 OrgToolList 有 touch 档
 * （✕ 44×44、授权视觉 28px 点按区 44px），宿主在手机上要把它打开。
 * 桌面不传 touch，保持原样。
 */
vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn() };
});

const mockedApi = vi.mocked(api);
const mockedStartChannel = vi.mocked(accountChannel.startAccountChannel);

const chart: OrgChartResponse = {
  departments: [],
  agents: [
    {
      sync_id: "agent-alice",
      name: "Alice",
      sort_order: 0,
      engine: { exec_constraint: { mode: "any" } },
      effective_engine: { sync_id: "", name: "", runtime: "" },
      engine_source: "",
      inherited_engine: { sync_id: "", name: "", runtime: "" },
      engine_follows: true,
    },
  ],
};

const cls = (el: Element) => el.getAttribute("class")?.split(/\s+/) ?? [];

const originalMatchMedia = window.matchMedia;
function mockViewport(mobile: boolean) {
  window.matchMedia = ((query: string) => ({
    matches: mobile && query.includes("max-width: 767px"),
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
}

function renderAgent() {
  return render(
    <MemoryRouter initialEntries={["/org/agent/agent-alice"]}>
      <ThemeProvider>
        <Routes>
          <Route path="/org/:kind?/:syncId?" element={<Org />} />
        </Routes>
      </ThemeProvider>
    </MemoryRouter>,
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mockedApi.mockReset();
  mockedStartChannel.mockReset();
  mockedStartChannel.mockReturnValue({ stop: vi.fn() });
  mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
    if (path === "/v1/workspace/org" && (!init || init.method === undefined))
      return chart;
    if (path === "/v1/devices") return { devices: [] };
    if (init?.method === "POST") return { sync_id: "new", version: 1 };
    throw new Error(`unexpected request: ${path}`);
  });
});

afterEach(() => {
  window.matchMedia = originalMatchMedia;
});

describe("Agent / 部门详情：描述与系统提示词输入 16px（I3、F8）", () => {
  it("手机上系统提示词与描述都是 16px（iOS 聚焦不放大），桌面仍是 12px", async () => {
    mockViewport(true);
    const { unmount } = renderAgent();
    const prompt = await screen.findByRole("textbox", {
      name: "System prompt",
    });
    expect(cls(prompt)).toContain("text-base");
    expect(cls(prompt)).not.toContain("text-xs");
    const description = screen.getByRole("textbox", { name: "Description" });
    expect(cls(description)).toContain("text-base");
    unmount();

    mockViewport(false);
    renderAgent();
    const desktopPrompt = await screen.findByRole("textbox", {
      name: "System prompt",
    });
    expect(cls(desktopPrompt)).toContain("text-xs");
    expect(cls(desktopPrompt)).not.toContain("text-base");
    expect(cls(screen.getByRole("textbox", { name: "Description" }))).toContain(
      "text-xs",
    );
  });
});

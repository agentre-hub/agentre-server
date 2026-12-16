import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ThemeProvider } from "@agentre-hub/agentre-ui";

import { api } from "@/lib/api";
import * as accountChannel from "@/lib/accountChannel";
import i18n from "@/i18n";
import Org from "@/pages/Org";
import type { OrgChartResponse } from "@/pages/org/types";
import { edgeClasses } from "./helpers/edge-classes";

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
const originalMatchMedia = window.matchMedia;

function makeChart(uiEnabled?: boolean): OrgChartResponse {
  return {
    departments: [],
    agents: [
      {
        sync_id: "agent-alice",
        name: "Alice",
        sort_order: 0,
        ...(uiEnabled !== undefined ? { ui_enabled: uiEnabled } : {}),
        engine: { exec_constraint: { mode: "any" } },
        effective_engine: { sync_id: "", name: "", runtime: "" },
        engine_source: "",
        inherited_engine: { sync_id: "", name: "", runtime: "" },
        engine_follows: true,
      },
    ],
  };
}

function mockMobileViewport() {
  window.matchMedia = ((query: string) => ({
    matches: query.includes("max-width: 767px"),
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
}

function renderOrgAt(entry: string) {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <ThemeProvider>
        <Routes>
          <Route path="/org/:kind?/:syncId?" element={<Org />} />
        </Routes>
      </ThemeProvider>
    </MemoryRouter>,
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("zh-CN");
  mockedApi.mockReset();
  mockedStartChannel.mockReset();
  mockedStartChannel.mockReturnValue({ stop: vi.fn() });
});

afterEach(() => {
  window.matchMedia = originalMatchMedia;
});

function lastUpdateBody(): Record<string, unknown> {
  const calls = mockedApi.mock.calls.filter(
    ([path, init]) =>
      path === "/v1/workspace/org/agents/update" &&
      (init as RequestInit | undefined)?.method === "POST",
  );
  if (calls.length === 0) throw new Error("agents/update was not called");
  return JSON.parse(
    (calls[calls.length - 1][1] as RequestInit).body as string,
  ) as Record<string, unknown>;
}

describe("OrgAgentDetail 成员「画卡片」开关（ui_enabled）", () => {
  it("存量载荷缺失 ui_enabled 时默认开；关闭只提交 ui_enabled=false 不覆盖其他字段", async () => {
    let current = makeChart(undefined);
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/workspace/org" && (!init || init.method === undefined))
        return current;
      if (
        path === "/v1/workspace/org/agents/update" &&
        init?.method === "POST"
      ) {
        const body = JSON.parse(init.body as string) as {
          ui_enabled?: boolean;
        };
        current = makeChart(body.ui_enabled);
        return { sync_id: "agent-alice", version: 2 };
      }
      throw new Error(`unexpected request: ${path}`);
    });

    renderOrgAt("/org/agent/agent-alice");

    const toggle = await screen.findByRole("switch", {
      name: "需要时在对话里画卡片",
    });
    expect(toggle.getAttribute("aria-checked")).toBe("true");

    fireEvent.click(toggle);

    await waitFor(() =>
      expect(lastUpdateBody()).toEqual({
        sync_id: "agent-alice",
        ui_enabled: false,
      }),
    );
    await waitFor(() =>
      expect(toggle.getAttribute("aria-checked")).toBe("false"),
    );
    expect(edgeClasses(screen.getByTestId("app-sheet"))).toEqual([]);
  });

  it("服务端返回 ui_enabled=false 时显示关闭，再打开提交 ui_enabled=true", async () => {
    await i18n.changeLanguage("en");
    let current = makeChart(false);
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/workspace/org" && (!init || init.method === undefined))
        return current;
      if (
        path === "/v1/workspace/org/agents/update" &&
        init?.method === "POST"
      ) {
        const body = JSON.parse(init.body as string) as {
          ui_enabled?: boolean;
        };
        current = makeChart(body.ui_enabled);
        return { sync_id: "agent-alice", version: 2 };
      }
      throw new Error(`unexpected request: ${path}`);
    });

    renderOrgAt("/org/agent/agent-alice");

    const toggle = await screen.findByRole("switch", {
      name: /draw interactive cards/i,
    });
    expect(toggle.getAttribute("aria-checked")).toBe("false");

    fireEvent.click(toggle);

    await waitFor(() =>
      expect(lastUpdateBody()).toEqual({
        sync_id: "agent-alice",
        ui_enabled: true,
      }),
    );
    await waitFor(() =>
      expect(toggle.getAttribute("aria-checked")).toBe("true"),
    );
  });

  it("窄屏移动端同样渲染无边线的画卡片开关并可切换", async () => {
    mockMobileViewport();
    let current = makeChart(true);
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/workspace/org" && (!init || init.method === undefined))
        return current;
      if (
        path === "/v1/workspace/org/agents/update" &&
        init?.method === "POST"
      ) {
        const body = JSON.parse(init.body as string) as {
          ui_enabled?: boolean;
        };
        current = makeChart(body.ui_enabled);
        return { sync_id: "agent-alice", version: 2 };
      }
      throw new Error(`unexpected request: ${path}`);
    });

    renderOrgAt("/org/agent/agent-alice");

    const toggle = await screen.findByRole("switch", {
      name: "需要时在对话里画卡片",
    });
    expect(toggle.getAttribute("aria-checked")).toBe("true");
    fireEvent.click(toggle);

    await waitFor(() =>
      expect(lastUpdateBody()).toEqual({
        sync_id: "agent-alice",
        ui_enabled: false,
      }),
    );
    expect(edgeClasses(screen.getByTestId("org-detail-scroll"))).toEqual([]);
  });
});

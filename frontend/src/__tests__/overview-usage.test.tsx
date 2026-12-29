/**
 * 总览的四个视图（规格 2026-12-22-token-usage「控制台」）：地址与后退、接到账号用量 /
 * 账单 / 单价端点、未开启、未定价跳转、收到通知与每分钟更新、手机布局。视图本身的内容
 * 由共享包测，这里只验证接线。
 */
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter, useLocation, useNavigate } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ThemeProvider, TouchProvider } from "@agentre-hub/agentre-ui";

import * as accountChannel from "@/lib/accountChannel";
import { api, ApiError } from "@/lib/api";
import i18n from "@/i18n";
import Overview from "@/pages/Overview";
import {
  usageBillAnswer,
  usageNotEnabledAnswer,
  usageOverviewAnswer,
} from "./overview-usage-fixtures";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn(() => ({ stop: () => {} })) };
});

const mockedApi = vi.mocked(api);
const mockedStartChannel = vi.mocked(accountChannel.startAccountChannel);

const devices = [
  {
    id: 1,
    name: "Home NUC",
    kind: "agentred",
    fingerprint: "fp-1",
    online: true,
  },
];

const price = {
  input: 3,
  output: 15,
  cache_read: 0.3,
  cache_write_5m: null,
  cache_write_1h: null,
};

const priceList = {
  groups: [
    {
      provider: { key: "ds", kind: "", name: "Example models" },
      rows: [
        {
          name: "gpt-6.2-sol",
          series: false,
          covers: 0,
          source: "custom",
          priced_by: "",
          price,
          clearable: true,
          after_clear: "official",
        },
        {
          name: "example-preview",
          series: false,
          covers: 0,
          source: "unpriced",
          priced_by: "",
          price: null,
          clearable: false,
          after_clear: "",
        },
      ],
    },
  ],
};

const statsAnswer = {
  activity_stats_enabled: true,
  scope: "full",
  time_zone: "UTC",
  summary: {
    conversations: 1,
    conversations_total: 1,
    streak_days: 1,
    longest_streak_days: 1,
    active_days: 1,
    window_days: 30,
    devices_online: 1,
    devices_total: 1,
  },
  heatmap: { from: "2025-12-23", to: "2026-12-22", days: [] },
  agents: [],
  backends: [],
  models: [],
  projects: [],
};

type Handler = (path: string, init?: RequestInit) => unknown;

function serve(overrides: Record<string, unknown | Handler> = {}) {
  mockedApi.mockImplementation(async (path, init) => {
    const p = String(path);
    for (const [prefix, value] of Object.entries(overrides)) {
      if (p.startsWith(prefix)) {
        return typeof value === "function"
          ? (value as Handler)(p, init)
          : value;
      }
    }
    if (p.startsWith("/v1/usage/overview")) return usageOverviewAnswer;
    if (p.startsWith("/v1/usage/bill")) return usageBillAnswer;
    if (p.startsWith("/v1/model-prices/preview"))
      return {
        problem: "",
        applies: ["example-preview"],
        own_priced: [],
        other_series: [],
      };
    if (p.startsWith("/v1/model-prices")) return priceList;
    if (p.startsWith("/v1/stats/overview")) return statsAnswer;
    if (p === "/v1/devices") return { devices };
    if (p === "/v1/auth/me") return { user_id: 1, display_name: "Dev" };
    if (p.startsWith("/v1/agent-sessions")) return { total: 0, items: [] };
    if (p === "/v1/workspace/agents") return { agents: [] };
    if (p === "/v1/workspace/projects") return { projects: [] };
    if (p === "/v1/engine/providers") return { providers: [] };
    if (p === "/v1/engine/profiles") return { profiles: [] };
    throw new Error("unexpected call: " + p);
  });
}

function calls(prefix: string): string[] {
  return mockedApi.mock.calls
    .map(([path]) => String(path))
    .filter((p) => p.startsWith(prefix));
}

/** 地址栏与浏览器后退键的替身。 */
function LocationProbe() {
  const location = useLocation();
  const navigate = useNavigate();
  return (
    <>
      <output data-testid="address">
        {location.pathname + location.search}
      </output>
      <button type="button" data-testid="back" onClick={() => navigate(-1)} />
    </>
  );
}

const address = () => screen.getByTestId("address").textContent;
const goBack = () => fireEvent.click(screen.getByTestId("back"));

function renderAt(entry = "/home/stats", { phone = false } = {}) {
  if (phone) setViewport(true);
  return render(
    <ThemeProvider>
      <TouchProvider touch={phone}>
        <MemoryRouter initialEntries={[entry]}>
          <Overview />
          <LocationProbe />
        </MemoryRouter>
      </TouchProvider>
    </ThemeProvider>,
  );
}

function setViewport(mobile: boolean) {
  window.matchMedia = ((query: string) => ({
    matches: mobile && query.includes("max-width"),
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
}

const tab = (name: string) => screen.getByRole("tab", { name });

function deliver(signalType: string): void {
  const call = mockedStartChannel.mock.calls.at(-1);
  expect(call).toBeDefined();
  act(() => call![0].onRefresh(signalType));
}

let visibility: DocumentVisibilityState = "visible";
function setVisibility(next: DocumentVisibilityState) {
  visibility = next;
  act(() => {
    document.dispatchEvent(new Event("visibilitychange"));
  });
}

const realMatchMedia = window.matchMedia;

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mockedApi.mockReset();
  mockedStartChannel.mockClear();
  localStorage.clear();
  visibility = "visible";
  vi.spyOn(document, "visibilityState", "get").mockImplementation(
    () => visibility,
  );
});

afterEach(() => {
  window.matchMedia = realMatchMedia;
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("总览：视图与地址", () => {
  it("默认是会话视图，不读账号用量、账单与单价（读了就会让 server 去各台机器取数）", async () => {
    serve();
    renderAt();
    await screen.findByTestId("tile-conversations");

    expect(tab("Sessions").getAttribute("aria-selected")).toBe("true");
    expect(calls("/v1/usage/")).toEqual([]);
    expect(calls("/v1/model-prices")).toEqual([]);
  });

  it("带 view 的地址直接打开那个视图（刷新与分享）", async () => {
    serve();
    renderAt("/home/stats?view=tokens");

    expect(await screen.findByTestId("token-usage")).toBeTruthy();
    expect(tab("Tokens").getAttribute("aria-selected")).toBe("true");
    expect(screen.queryByTestId("overview-tiles")).toBeNull();
    expect(calls("/v1/usage/overview")).toEqual([
      "/v1/usage/overview?range=30d",
    ]);
  });

  it("认不出的 view 落在会话视图", async () => {
    serve();
    renderAt("/home/stats?view=nonsense");
    await screen.findByTestId("tile-conversations");
    expect(tab("Sessions").getAttribute("aria-selected")).toBe("true");
  });

  it("切视图写进地址，后退回到上一个视图", async () => {
    serve();
    renderAt();
    await screen.findByTestId("tile-conversations");

    fireEvent.click(tab("Tokens"));
    expect(address()).toBe("/home/stats?view=tokens");
    fireEvent.click(tab("Bill"));
    expect(address()).toBe("/home/stats?view=bill");
    goBack();
    expect(address()).toBe("/home/stats?view=tokens");
    expect(tab("Tokens").getAttribute("aria-selected")).toBe("true");
    fireEvent.click(tab("Sessions"));
    expect(address()).toBe("/home/stats");
  });

  it.each([
    [true, "range=7d", "month=2026-11"],
    [false, "range=30d", ""],
  ])(
    "切到别的页再回来（手机=%s）：手机上所选的范围与月份还在，桌面从默认开始",
    async (phone, range, month) => {
      serve();
      const tokens = renderAt("/home/stats?view=tokens", { phone });
      await screen.findByTestId("token-usage");
      fireEvent.click(screen.getByRole("tab", { name: "Last 7 days" }));
      await waitFor(() =>
        expect(calls("/v1/usage/overview").at(-1)).toContain("range=7d"),
      );
      tokens.unmount();
      mockedApi.mockClear();
      const again = renderAt("/home/stats?view=tokens", { phone });
      await waitFor(() =>
        expect(calls("/v1/usage/overview")[0]).toContain(range),
      );
      again.unmount();

      const bill = renderAt("/home/stats?view=bill", { phone });
      const previous = await screen.findByRole("button", {
        name: "Previous month",
      });
      await waitFor(() =>
        expect((previous as HTMLButtonElement).disabled).toBe(false),
      );
      fireEvent.click(previous);
      await waitFor(() =>
        expect(calls("/v1/usage/bill").at(-1)).toContain("month=2026-11"),
      );
      bill.unmount();
      mockedApi.mockClear();
      renderAt("/home/stats?view=bill", { phone });
      await waitFor(() =>
        expect(calls("/v1/usage/bill")[0]).toBe(
          `/v1/usage/bill${month ? `?${month}` : ""}`,
        ),
      );
    },
  );

  it("右上角的控件随视图变化：范围、月份、单价没有", async () => {
    serve();
    renderAt("/home/stats?view=tokens");
    await screen.findByTestId("token-usage");
    const banner = screen.getByRole("banner");

    fireEvent.click(within(banner).getByRole("tab", { name: "Last 7 days" }));
    await waitFor(() =>
      expect(calls("/v1/usage/overview")).toContain(
        "/v1/usage/overview?range=7d",
      ),
    );

    fireEvent.click(tab("Bill"));
    expect(within(banner).queryByRole("tablist")).toBeNull();
    const previous = await within(banner).findByRole("button", {
      name: "Previous month",
    });
    await waitFor(() =>
      expect((previous as HTMLButtonElement).disabled).toBe(false),
    );
    fireEvent.click(previous);
    await waitFor(() =>
      expect(calls("/v1/usage/bill")).toContain("/v1/usage/bill?month=2026-11"),
    );

    fireEvent.click(tab("Prices"));
    expect(within(banner).queryByRole("tablist")).toBeNull();
    expect(
      within(banner).queryByRole("button", { name: "Previous month" }),
    ).toBeNull();
  });
});

describe("总览：账号数据", () => {
  it("Token 视图画出整个账号的数字，带设备排行", async () => {
    serve();
    renderAt("/home/stats?view=tokens");
    const view = await screen.findByTestId("token-usage");

    expect(
      await within(view).findByRole("region", { name: "Devices" }),
    ).toBeTruthy();
    expect(within(view).getByText("示例笔记本")).toBeTruthy();
    // 缓存读取合计：蛇形字段要换成共享视图的驼峰字段，漏换就是 0。
    expect(
      within(view).getByRole("radio", { name: /Cache read/ }).textContent,
    ).toContain("114M");
  });

  it("同名的设备标出是桌面端还是 agentred", async () => {
    const answer = structuredClone(usageOverviewAnswer);
    answer.overview.devices.forEach((d) => (d.name = "coding"));
    serve({ "/v1/usage/overview": answer });
    renderAt("/home/stats?view=tokens");
    const card = await screen.findByRole("region", { name: "Devices" });

    expect(await within(card).findByText("coding (agentred)")).toBeTruthy();
  });

  it("账单视图画出金额与设备排行", async () => {
    serve();
    renderAt("/home/stats?view=bill");
    const view = await screen.findByTestId("usage-bill");

    expect(await within(view).findByText("$119.42")).toBeTruthy();
    expect(within(view).getByRole("region", { name: "Devices" })).toBeTruthy();
    expect(within(view).getAllByText("<$0.01").length).toBeGreaterThan(0);
  });

  it.each(["tokens", "bill"])(
    "没开启活跃统计（%s）：说明与「去开启」，进设置的隐私页签",
    async (view) => {
      serve({
        "/v1/usage/overview": usageNotEnabledAnswer,
        "/v1/usage/bill": usageNotEnabledAnswer,
      });
      renderAt(`/home/stats?view=${view}`);

      expect(
        await screen.findByText(
          "Turn on activity stats to see token usage and cost for your whole account.",
        ),
      ).toBeTruthy();
      fireEvent.click(screen.getByRole("button", { name: "Turn it on" }));
      expect(address()).toBe("/settings?section=privacy");
    },
  );

  it("单价视图不要求开启统计", async () => {
    serve({
      "/v1/usage/overview": usageNotEnabledAnswer,
      "/v1/usage/bill": usageNotEnabledAnswer,
    });
    renderAt("/home/stats?view=prices");

    const view = await screen.findByTestId("usage-prices");
    expect(await within(view).findByText("gpt-6.2-sol")).toBeTruthy();
  });

  it.each(["tokens", "bill"])(
    "没有登记设备（%s）：沿用「先登记一台设备」的提示",
    async (view) => {
      serve({ "/v1/devices": { devices: [] } });
      renderAt(`/home/stats?view=${view}`);
      const guide = await screen.findByTestId("stats-new-account");
      expect(
        within(guide)
          .getByRole("link", { name: "Go to devices" })
          .getAttribute("href"),
      ).toBe("/devices");
    },
  );

  it("账单的「未定价」跳到单价视图并展开那一行", async () => {
    serve();
    renderAt("/home/stats?view=bill");
    const bill = await screen.findByTestId("usage-bill");

    fireEvent.click(
      await within(bill).findByRole("button", {
        name: /example-preview/,
      }),
    );

    expect(address()).toBe("/home/stats?view=prices");
    const prices = await screen.findByTestId("usage-prices");
    expect(
      await within(prices).findByRole("button", { name: "Save" }),
    ).toBeTruthy();
    expect(
      within(prices).queryByRole("button", {
        name: "Edit prices for example-preview",
      }),
    ).toBeNull();
  });
});

describe("总览：单价读写", () => {
  async function editUnpriced() {
    renderAt("/home/stats?view=prices");
    fireEvent.click(
      await screen.findByRole("button", {
        name: "Edit prices for example-preview",
      }),
    );
    const inputs = screen.getAllByRole("textbox");
    fireEvent.change(inputs[0], { target: { value: "2" } });
    fireEvent.change(inputs[1], { target: { value: "8" } });
  }

  it("保存用接口的字段名，空着的缓存格送 null", async () => {
    let saved: unknown;
    serve({
      "/v1/model-prices": (p: string, init?: RequestInit) => {
        if (init?.method === "PUT") {
          saved = JSON.parse(String(init.body));
          return {};
        }
        return priceList;
      },
    });
    await editUnpriced();
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() =>
      expect(saved).toEqual({
        provider_key: "ds",
        name: "example-preview",
        add: false,
        input: 2,
        output: 8,
        cache_read: null,
        cache_write_5m: null,
        cache_write_1h: null,
      }),
    );
  });

  it("server 拒收时错误落在点名的那一格", async () => {
    serve({
      "/v1/model-prices": (p: string, init?: RequestInit) => {
        if (init?.method === "PUT") {
          throw new ApiError(31900, "rejected", 400, {
            errors: [{ field: "cache_write_1h", code: "out_of_range" }],
          });
        }
        return priceList;
      },
    });
    await editUnpriced();
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() =>
      expect(
        screen
          .getByRole("textbox", { name: "Write, 1 h" })
          .getAttribute("aria-invalid"),
      ).toBe("true"),
    );
  });

  it("恢复官方价按供应商与模型名删除", async () => {
    let deleted = "";
    serve({
      "/v1/model-prices": (p: string, init?: RequestInit) => {
        if (init?.method === "DELETE") {
          deleted = p;
          return {};
        }
        return priceList;
      },
    });
    renderAt("/home/stats?view=prices");
    fireEvent.click(
      await screen.findByRole("button", {
        name: "Restore list price for gpt-6.2-sol",
      }),
    );
    await waitFor(() =>
      expect(deleted).toBe("/v1/model-prices?provider_key=ds&name=gpt-6.2-sol"),
    );
  });

  it("系列预览带上正在编辑的那个模型", async () => {
    serve();
    await editUnpriced();
    fireEvent.click(screen.getByRole("tab", { name: "A series" }));

    await waitFor(() =>
      expect(calls("/v1/model-prices/preview").length).toBeGreaterThan(0),
    );
    const query = new URLSearchParams(
      calls("/v1/model-prices/preview").at(-1)!.split("?")[1],
    );
    expect(query.get("provider_key")).toBe("ds");
    expect(query.get("model")).toBe("example-preview");
    expect(query.get("pattern")).toContain("*");
  });
});

describe("总览：跟着更新", () => {
  it("用量通知重取用量；账号同步版本不动它", async () => {
    serve();
    renderAt("/home/stats?view=tokens");
    await screen.findByRole("region", { name: "Devices" });
    mockedApi.mockClear();

    deliver(accountChannel.AccountChannelSyncVersion);
    deliver(accountChannel.AccountChannelUsageUpdated);
    await waitFor(() => expect(calls("/v1/usage/overview").length).toBe(1), {
      timeout: 3000,
    });
  });

  it.each([
    ["AccountChannelUsageUpdated", "/v1/usage/bill"],
    ["AccountChannelSyncVersion", "/v1/usage/bill"],
    ["AccountChannelSyncVersion", "/v1/model-prices"],
  ] as const)("%s 到了，打开着的视图重取 %s", async (signal, path) => {
    serve();
    const view = path === "/v1/model-prices" ? "prices" : "bill";
    renderAt(`/home/stats?view=${view}`);
    await screen.findByTestId(view === "bill" ? "usage-bill" : "usage-prices");
    await waitFor(() => expect(calls(path).length).toBe(1));
    mockedApi.mockClear();

    deliver(accountChannel[signal]);
    await waitFor(() => expect(calls(path).length).toBe(1), { timeout: 3000 });
  });

  it("开着且看得见时每分钟取一次，页面藏起来不取", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    serve();
    renderAt("/home/stats?view=tokens");
    await screen.findByRole("region", { name: "Devices" });
    mockedApi.mockClear();

    await act(() => vi.advanceTimersByTimeAsync(62_000));
    expect(calls("/v1/usage/overview").length).toBe(1);

    setVisibility("hidden");
    mockedApi.mockClear();
    await act(() => vi.advanceTimersByTimeAsync(180_000));
    expect(calls("/v1/usage/overview")).toEqual([]);
  });

  it("离开视图之后不再取它", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    serve();
    renderAt("/home/stats?view=tokens");
    await screen.findByRole("region", { name: "Devices" });
    fireEvent.click(tab("Sessions"));
    mockedApi.mockClear();

    deliver(accountChannel.AccountChannelUsageUpdated);
    await act(() => vi.advanceTimersByTimeAsync(120_000));
    expect(calls("/v1/usage/")).toEqual([]);
  });
});

describe("总览：手机", () => {
  it("视图切换与时间控件在内容顶部各占一行，页头只剩标题，点按区 44px", async () => {
    serve();
    renderAt("/home/stats?view=tokens", { phone: true });
    await screen.findByTestId("token-usage");

    const header = screen.getByTestId("overview-mobile-header");
    expect(within(header).queryByRole("tablist")).toBeNull();
    const views = screen.getByRole("tablist", { name: "View" });
    const range = screen.getByRole("tablist", { name: "Time range" });
    expect(views.closest('[data-slot="phone-page-body"]')).not.toBeNull();
    expect(views.parentElement).not.toBe(range.parentElement);
    for (const el of within(views).getAllByRole("tab"))
      expect(el.className).toMatch(/\b(min-)?h-11\b/);
    for (const el of within(range).getAllByRole("tab"))
      expect(el.className).toMatch(/\b(min-)?h-11\b/);
  });
});

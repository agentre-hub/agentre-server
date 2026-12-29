import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter, useLocation, useNavigationType } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import Settings from "@/pages/Settings";
import i18n from "@/i18n";
import { api } from "@/lib/api";
import { ThemeProvider, TouchProvider } from "@agentre-hub/agentre-ui";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn(() => ({ stop: () => {} })) };
});

const mockedApi = vi.mocked(api);
const originalMatchMedia = window.matchMedia;

function setMobile(mobile: boolean) {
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

const agentred = {
  id: 2,
  name: "Builder",
  display_name: "Build box",
  kind: "agentred",
  platform: "linux",
  version: "1.0.0",
  fingerprint: "agentred-b",
  last_seen_at: 2,
  status: 1,
  online: true,
  is_this_device: false,
};

const session = {
  user_id: 1,
  email: "dev@agentre.dev",
  display_name: "Dev",
  avatar_url: "",
  github_login: "dev",
  csrf_token: "t",
};

const provider = {
  provider_key: "anthropic-main",
  name: "Anthropic",
  type: "anthropic",
  base_url: "https://api.anthropic.com",
  masked_tail: "1234",
  default_model_key: "sonnet",
  enabled: true,
  models: [
    {
      model_key: "sonnet",
      model_id: "claude-sonnet-4",
      name: "Sonnet",
      enabled: true,
      context_window: 200000,
      max_output: 8192,
    },
  ],
};

const profile = {
  sync_id: "profile-1",
  name: "My claude",
  type: "claudecode",
  provider_key: "",
  model_key: "",
  env_json: "{}",
  reasoning_effort: "",
  config: {},
  account_default: true,
  agent_count: 0,
};

function Where() {
  const { search } = useLocation();
  return <span data-testid="where">{search}</span>;
}

function NavType() {
  return <span data-testid="nav-type">{useNavigationType()}</span>;
}

function renderSettings(url = "/settings", touch = false) {
  return render(
    <MemoryRouter initialEntries={[url]}>
      <ThemeProvider>
        {/* 与 App.tsx 同一层：手机树整棵在 TouchProvider 里（useTouch 读它）。 */}
        <TouchProvider touch={touch}>
          <Settings />
          <Where />
        </TouchProvider>
      </ThemeProvider>
    </MemoryRouter>,
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  setMobile(true);
  mockedApi.mockReset();
  mockedApi.mockImplementation(async (path: string) => {
    if (path === "/v1/auth/me") return session;
    if (path.startsWith("/v1/agent-sessions?")) return { total: 0 };
    if (path === "/v1/devices") return { devices: [agentred] };
    if (path === "/v1/engine/providers") return { providers: [provider] };
    if (path === "/v1/engine/profiles") return { profiles: [profile] };
    if (path.startsWith("/v1/workspace/engine-profile-availability?"))
      return { devices: [] };
    throw new Error(`unexpected api call: ${path}`);
  });
});

afterEach(() => {
  window.matchMedia = originalMatchMedia;
});

describe("Settings on a phone", () => {
  it("底部菜单只在分类那一层出现，进了某一节就收起", async () => {
    renderSettings();
    const bar = () =>
      screen.queryByRole("navigation", { name: "Main navigation" });
    expect(bar()).toBeTruthy();
    cleanup();
    renderSettings("/settings?section=privacy");
    await screen.findByTestId("settings-header");
    expect(bar()).toBeNull();
  });

  it("opens on a grouped list instead of the segmented control", async () => {
    renderSettings();
    for (const name of [
      "LLM providers",
      "Engine profiles",
      "Privacy",
      // 外观与语言在行尾写着当前选的是哪个，不用点进去才知道。
      /^Appearance\s*System$/,
      /^Language\s*English$/,
    ]) {
      expect(await screen.findByRole("link", { name })).toBeTruthy();
    }
    expect(screen.queryByRole("tablist")).toBeNull();
  });

  it("pins a full-bleed phone header outside the scrolling body", async () => {
    renderSettings();
    await screen.findByRole("link", { name: /^Language/ });
    // 统一的手机页头（2026-11-20 第 5 / 14 项）：不落进主区内边距、不随正文滚走。
    const header = screen.getByTestId("settings-header");
    expect(header.getAttribute("data-slot")).toBe("phone-page-header");
    expect(header.closest('[data-slot="phone-page-body"]')).toBeNull();
    expect(
      screen
        .getByRole("link", { name: /^Language/ })
        .closest('[data-slot="phone-page-body"]'),
    ).not.toBeNull();
  });

  it("drills into the provider list and its detail page, and back out", async () => {
    renderSettings();
    fireEvent.click(await screen.findByRole("link", { name: "LLM providers" }));
    expect(screen.getByTestId("where").textContent).toBe("?section=providers");
    // 逐层进入的页面是「‹ · 标题 · 动作」：页面动作在页头里，不在正文顶上。
    const header = screen.getByTestId("settings-header");
    expect(
      await within(header).findByRole("button", { name: /New Provider/ }),
    ).toBeTruthy();

    fireEvent.click((await screen.findAllByText("Anthropic")).at(-1)!);
    await waitFor(() =>
      expect(screen.getByTestId("where").textContent).toContain("id="),
    );
    expect(await screen.findByText("claude-sonnet-4")).toBeTruthy();
    // 详情层的页头标题是供应商名，不再挂「新增供应商」（2026-11-20 第 5 项）。
    const detailHeader = screen.getByTestId("settings-header");
    expect(
      within(detailHeader).getByRole("heading", { name: "Anthropic" }),
    ).toBeTruthy();
    expect(
      within(detailHeader).queryByRole("button", { name: /New Provider/ }),
    ).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(screen.getByTestId("where").textContent).toBe("?section=providers");
    expect(
      within(screen.getByTestId("settings-header")).getByRole("heading", {
        name: "LLM providers",
      }),
    ).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(screen.getByTestId("where").textContent).toBe("");
    expect(screen.getByRole("link", { name: /^Language/ })).toBeTruthy();
  });

  it("going back up a level steps back through history instead of pushing the parent again", async () => {
    // 浏览器里 react-router 在 history.state.idx 记着位置：这里模拟「从列表点进来的」。
    window.history.replaceState({ idx: 1 }, "");
    try {
      render(
        <MemoryRouter
          initialEntries={["/settings", "/settings?section=providers"]}
          initialIndex={1}
        >
          <ThemeProvider>
            <Settings />
            <Where />
            <NavType />
          </ThemeProvider>
        </MemoryRouter>,
      );
      fireEvent.click((await screen.findAllByText("Anthropic")).at(-1)!);
      expect(await screen.findByText("claude-sonnet-4")).toBeTruthy();

      fireEvent.click(screen.getByRole("button", { name: "Back" }));

      expect(screen.getByTestId("where").textContent).toBe(
        "?section=providers",
      );
      expect(screen.getByTestId("nav-type").textContent).toBe("POP");
    } finally {
      window.history.replaceState(null, "");
    }
  });

  it("edits an engine profile on its own page rather than in a dialog", async () => {
    renderSettings("/settings?section=engine-profiles");
    fireEvent.click(
      await screen.findByRole("button", { name: "Edit My claude" }),
    );
    await waitFor(() =>
      expect(screen.getByTestId("where").textContent).toContain("id="),
    );
    await screen.findByRole("form");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  // 手机的一级参数 section 与桌面的 tab 同一个值（engine-profiles）；旧值 backends
  // 没有别名，跟任何不认识的值一样停在分组列表上，不进任何一节。
  it("opens engine profiles from ?section=engine-profiles and gives ?section=backends no alias", async () => {
    const direct = renderSettings("/settings?section=engine-profiles");
    expect(
      await screen.findByRole("button", { name: "Edit My claude" }),
    ).toBeTruthy();
    direct.unmount();

    renderSettings("/settings?section=backends");
    expect(
      await screen.findByRole("link", { name: "Engine profiles" }),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Edit My claude" })).toBeNull();
  });

  it("the empty provider list links to the engine profiles page", async () => {
    const answer = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, ...rest) =>
      path === "/v1/engine/providers"
        ? { providers: [] }
        : answer(path, ...rest),
    );
    renderSettings("/settings?section=providers");
    fireEvent.click(
      await screen.findByRole("button", { name: "Go to engine profiles" }),
    );
    expect(
      await screen.findByRole("button", { name: "Edit My claude" }),
    ).toBeTruthy();
    expect(screen.getByTestId("where").textContent).toBe(
      "?section=engine-profiles",
    );
  });

  it("switches language from the language page", async () => {
    renderSettings("/settings?section=language");
    fireEvent.click(await screen.findByRole("radio", { name: "简体中文" }));
    await waitFor(() => expect(i18n.resolvedLanguage).toBe("zh-CN"));
  });

  it("keeps the old ?tab=privacy deep link landing on privacy", async () => {
    renderSettings("/settings?tab=privacy");
    expect(
      await screen.findByRole("heading", { name: "Privacy" }),
    ).toBeTruthy();
  });
});

describe("Settings privacy on phone", () => {
  it("shows the cleanup section after the activity stats with a full-width action", async () => {
    setMobile(true);
    mockedApi.mockImplementation(async (path: string) => {
      const p = String(path);
      if (p === "/v1/saved-sessions/cleanup/preview")
        return { count: 3, retained: 0, machines: [], conversation_ids: ["a"] };
      if (p === "/v1/workspace/agents") return { agents: [] };
      if (p === "/v1/workspace/projects") return { projects: [] };
      if (p === "/v1/stats/settings")
        return { activity_stats_enabled: true, devices: [] };
      return {};
    });
    renderSettings("/settings?tab=privacy");
    const clean = await screen.findByRole("button", {
      name: /Clean up 3 conversations/,
    });
    expect(clean.className).toMatch(/\bw-full\b/);
  });

  it("updates the saved-conversation count after a cleanup completes", async () => {
    setMobile(true);
    let reads = 0;
    mockedApi.mockImplementation(async (path: string) => {
      const p = String(path);
      if (p === "/v1/saved-sessions/cleanup/preview")
        return {
          count: 2,
          retained: 0,
          machines: [],
          conversation_ids: ["a", "b"],
        };
      if (p === "/v1/saved-sessions/cleanup")
        return { deleted: 2, retained: 0, failed: [], pending: [] };
      if (p === "/v1/workspace/agents") return { agents: [] };
      if (p === "/v1/workspace/projects") return { projects: [] };
      if (p === "/v1/stats/settings") {
        reads += 1;
        return {
          activity_stats_enabled: true,
          devices: [],
          saved_conversations: reads === 1 ? 128 : 1,
        };
      }
      return {};
    });
    renderSettings("/settings?tab=privacy");
    const clean = await screen.findByRole("button", {
      name: /Clean up 2 conversations/,
    });
    await waitFor(() =>
      expect((clean as HTMLButtonElement).disabled).toBe(false),
    );
    expect(
      (await screen.findByTestId("privacy-saved-count")).textContent,
    ).toContain("128");
    fireEvent.click(clean);
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: /Delete 2/ }));
    await waitFor(() =>
      expect(screen.getByTestId("privacy-saved-count").textContent).toMatch(
        /^1 conversation/,
      ),
    );
    expect(screen.getByTestId("privacy-saved-count").textContent).not.toContain(
      "128",
    );
  });
});

describe("Settings on desktop", () => {
  it("still shows the segmented control", async () => {
    setMobile(false);
    renderSettings();
    expect(await screen.findByRole("tab", { name: "Privacy" })).toBeTruthy();
    expect(screen.queryByRole("link", { name: /^Appearance/ })).toBeNull();
  });
});

describe("Settings 供应商（W9、F10、F22）", () => {
  it("供应商读失败：出读失败提示 + 重试，不出「还没有配置任何供应商」空态，不露原始报错", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/engine/providers")
        throw new Error("request timed out after 15000ms");
      if (path === "/v1/devices") return { devices: [agentred] };
      if (path === "/v1/engine/profiles") return { profiles: [profile] };
      if (path === "/v1/auth/me") return session;
      return {};
    });
    renderSettings("/settings?section=providers", true);
    const notice = await screen.findByTestId("provider-load-failure");
    expect(notice.textContent).not.toMatch(/timed out after/);
    expect(screen.queryByText(/No LLM providers|no providers/i)).toBeNull();
    const retry = within(notice).getByRole("button", { name: /Retry/i });
    expect(retry.className).toMatch(/\bh-11\b|min-h-11|before:-inset/);
  });

  it("手机上供应商详情的开关是 44px 点按区；桌面不变", async () => {
    const sizes = async (touch: boolean) => {
      const view = renderSettings("/settings?section=providers", touch);
      fireEvent.click((await screen.findAllByText("Anthropic")).at(-1)!);
      await screen.findByText("claude-sonnet-4");
      const classes = screen.getAllByRole("switch").map((el) => el.className);
      view.unmount();
      return classes;
    };
    const phone = await sizes(true);
    const desktop = await sizes(false);
    expect(phone.length).toBeGreaterThan(0);
    for (const c of phone) expect(c).toMatch(/size-11|h-11|before:-inset/);
    for (const c of desktop)
      expect(c).not.toMatch(/size-11|h-11|before:-inset/);
  });
});

import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter, useLocation, useNavigate } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { edgeClasses } from "./helpers/edge-classes";
import { ActivityStatsPanel } from "@/components/settings/ActivityStatsPanel";
import Settings from "@/pages/Settings";
import i18n from "@/i18n";
import { ApiError, api } from "@/lib/api";
import { ThemeProvider } from "@agentre-hub/agentre-ui";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

const mockedApi = vi.mocked(api);

const session = {
  user_id: 1,
  email: "dev@agentre.dev",
  display_name: "Dev",
  avatar_url: "",
  github_login: "dev",
  csrf_token: "t",
};

const agentred = {
  id: 2,
  name: "mac-mini",
  kind: "agentred",
  platform: "darwin",
  version: "1.0.0",
  fingerprint: "fp-a",
  last_seen_at: 2,
  status: 1,
  online: true,
  is_this_device: false,
};

/**
 * 服务端的今天。夹具里它与那台机器的 reported_through 取同一个值 —— 判「已上报到今天」
 * 用的就是这两者相等，而不是浏览器自己的今天（跨时区差一天）。
 */
const SERVER_TODAY = "2026-08-28";

function settingsResponse(over: Record<string, unknown> = {}) {
  return {
    activity_stats_enabled: true,
    last_pull_at: Date.now() - 12 * 60_000,
    saved_conversations: 128,
    today: SERVER_TODAY,
    devices: [
      {
        device_id: 2,
        name: "mac-mini",
        online: true,
        reported_through: SERVER_TODAY,
      },
      {
        device_id: 3,
        name: "MacBook-Pro",
        online: false,
      },
    ],
    ...over,
  };
}

/** 默认接线；用例只覆写自己关心的那一条。 */
function serve(overrides: Record<string, unknown> = {}) {
  mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
    const p = String(path);
    const key = `${(init?.method ?? "GET").toUpperCase()} ${p}`;
    for (const [match, value] of Object.entries(overrides)) {
      if (key === match || p === match) {
        if (typeof value === "function")
          return (value as (p: string, i?: RequestInit) => unknown)(p, init);
        return value;
      }
    }
    if (p === "/v1/stats/settings") return settingsResponse();
    if (p === "/v1/auth/me") return session;
    if (p.startsWith("/v1/agent-sessions")) return { total: 0 };
    if (p === "/v1/devices") return { devices: [agentred] };
    if (p === "/v1/engine/providers") return { providers: [] };
    if (p === "/v1/engine/profiles") return { profiles: [] };
    throw new Error(`unexpected api call: ${key}`);
  });
}

function renderSettings(route = "/settings") {
  return render(
    <MemoryRouter initialEntries={[route]}>
      <ThemeProvider>
        <Settings />
      </ThemeProvider>
    </MemoryRouter>,
  );
}

/** 打开隐私页签。 */
async function openPrivacy() {
  fireEvent.click(await screen.findByRole("tab", { name: "Privacy" }));
  return screen.findByTestId("privacy-activity-panel");
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mockedApi.mockReset();
});

const CLEANUP_PREVIEW = {
  count: 3,
  retained: 0,
  machines: [],
  conversation_ids: ["c1", "c2", "c3"],
};

describe("设置 · 隐私", () => {
  it("活动统计之后是清理对话历史（控制台形态），并向 preview 端点计数", async () => {
    serve({
      "POST /v1/saved-sessions/cleanup/preview": CLEANUP_PREVIEW,
      "/v1/workspace/agents": { agents: [] },
      "/v1/workspace/projects": { projects: [] },
    });
    renderSettings("/settings?tab=privacy");

    const panel = await screen.findByTestId("privacy-activity-panel");
    const clean = await screen.findByRole("button", {
      name: /Clean up 3 conversations/,
    });
    expect(
      panel.compareDocumentPosition(clean) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(mockedApi).toHaveBeenCalledWith(
      "/v1/saved-sessions/cleanup/preview",
      expect.objectContaining({ method: "POST" }),
    );
  });

  it("活动统计的卡片是填充块：不画边与分隔线", async () => {
    serve();
    renderSettings("/settings?tab=privacy");
    const panel = await screen.findByTestId("privacy-activity-panel");
    const saved = screen.getByTestId("privacy-saved-conversations");
    for (const card of [panel, saved]) {
      // 共享包 Switch 自带 `border-transparent`（几何用，不可见），不是结构线。
      const clone = card.cloneNode(true) as HTMLElement;
      clone.querySelectorAll('[role="switch"]').forEach((el) => el.remove());
      const drawn = edgeClasses(clone);
      expect(drawn).toEqual([]);
      // 填充块：相对前景色的字段填充，与共享包的分组同一个 token。不是 bg-raised
      // ——抬起色在浅色下与内容页同为 #ffffff，落在内容页上等于没有底。
      expect(card.className).toMatch(/(^|\s)bg-field-fill(\s|$)/);
      expect(card.className).not.toMatch(/(^|\s)bg-raised(\s|$)/);
    }
  });

  it("是第三个页签，且只有打开它才去读统计设置", async () => {
    serve();
    renderSettings();

    await screen.findByRole("tab", { name: "LLM providers" });
    const privacy = screen.getByRole("tab", { name: "Privacy" });
    expect(privacy.getAttribute("aria-selected")).toBe("false");
    // 没打开就不读：别的两个页签不该为这一页多打一次后端。
    expect(
      mockedApi.mock.calls.some(([p]) => String(p) === "/v1/stats/settings"),
    ).toBe(false);

    await openPrivacy();
    expect(privacy.getAttribute("aria-selected")).toBe("true");
    await waitFor(() =>
      expect(
        mockedApi.mock.calls.filter(([p]) => String(p) === "/v1/stats/settings")
          .length,
      ).toBe(1),
    );
  });

  it("总览那两条链接直达这里：?tab=privacy 直接开在隐私上", async () => {
    serve();
    renderSettings("/settings?tab=privacy");

    expect(await screen.findByTestId("privacy-activity-panel")).toBeTruthy();
    expect(
      screen
        .getByRole("tab", { name: "Privacy" })
        .getAttribute("aria-selected"),
    ).toBe("true");
  });

  it("面板给出开关、逐台机器的上报状态和已保存的对话说明", async () => {
    serve();
    renderSettings("/settings?tab=privacy");

    const panel = await screen.findByTestId("privacy-activity-panel");
    expect(within(panel).getByText("Activity stats")).toBeTruthy();
    const toggle = within(panel).getByRole("switch", {
      name: "Activity stats",
    });
    expect(toggle.getAttribute("aria-checked")).toBe("true");

    const rows = screen.getAllByTestId("privacy-device-row");
    expect(rows.length).toBe(2);
    expect(within(rows[0]).getByText("mac-mini")).toBeTruthy();
    expect(within(rows[0]).getByText("Reported through today")).toBeTruthy();
    expect(within(rows[1]).getByText("MacBook-Pro")).toBeTruthy();
    expect(within(rows[1]).getByText("Offline")).toBeTruthy();

    const saved = screen.getByTestId("privacy-saved-conversations");
    expect(within(saved).getByText("Saved conversations")).toBeTruthy();
    expect(within(saved).getByText("128 conversations")).toBeTruthy();
  });

  it.each([true, false])(
    "开启与否（%s）都有「查看活跃统计」，去完整统计",
    async (enabled) => {
      serve({
        "/v1/stats/settings": settingsResponse({
          activity_stats_enabled: enabled,
        }),
      });
      renderSettings("/settings?section=privacy");
      const panel = await screen.findByTestId("privacy-activity-panel");
      expect(
        within(panel)
          .getByRole("link", { name: "View activity stats" })
          .getAttribute("href"),
      ).toBe("/home/stats");
    },
  );

  it("服务端没交出逐台进度时不画那一段，不摆一排「未知」", async () => {
    serve({ "/v1/stats/settings": settingsResponse({ devices: undefined }) });
    renderSettings("/settings?tab=privacy");

    await screen.findByTestId("privacy-activity-panel");
    expect(screen.queryAllByTestId("privacy-device-row").length).toBe(0);
  });

  it("已保存条数取不到就不画那一行数字，不编 0", async () => {
    serve({
      "/v1/stats/settings": settingsResponse({
        saved_conversations: undefined,
      }),
    });
    renderSettings("/settings?tab=privacy");

    const saved = await screen.findByTestId("privacy-saved-conversations");
    expect(within(saved).queryByTestId("privacy-saved-count")).toBeNull();
  });

  it("首屏不留白：正文位置先摆骨架，「在取」由容器说", async () => {
    let release: (v: unknown) => void = () => {};
    serve({
      "/v1/stats/settings": () => new Promise((r) => (release = r)),
    });
    renderSettings("/settings?tab=privacy");

    // 此前这一档整个返回 null：页签行和标题之下一个像素都没有，数据落地时两张卡
    // 一次性撑开；而且它和「这个账号没有隐私设置」长得一模一样。
    const holder = await screen.findByTestId("privacy-activity-loading");
    expect(holder.getAttribute("aria-busy")).toBe("true");
    // 骨架自己对读屏隐藏：几条灰条不必把「在取」再念一遍。
    expect(
      within(holder)
        .getByTestId("privacy-activity-skeleton")
        .getAttribute("aria-hidden"),
    ).toBe("true");
    // 骨架卡与落地后的卡同一种表面，数据到了不换底。
    for (const card of Array.from(
      screen.getByTestId("privacy-activity-skeleton").children,
    )) {
      expect(card.className).toMatch(/(^|\s)bg-field-fill(\s|$)/);
    }

    release({ ...settingsResponse(), code: 0 });
    await screen.findByTestId("privacy-activity-panel");
    expect(screen.queryByTestId("privacy-activity-loading")).toBeNull();
  });

  it("读失败给一条重试的路，按下去真的重取", async () => {
    let calls = 0;
    serve({
      "/v1/stats/settings": () => {
        calls += 1;
        if (calls === 1) throw new Error("stats settings unavailable");
        return settingsResponse();
      },
    });
    renderSettings("/settings?tab=privacy");

    // 读不到之后唯一的出路不该是「刷新整页」。
    fireEvent.click(await screen.findByRole("button", { name: "Retry" }));
    expect(await screen.findByTestId("privacy-activity-panel")).toBeTruthy();
    expect(calls).toBe(2);
  });

  it("读失败就说读失败，不给一个猜出来的开关状态", async () => {
    serve({
      "/v1/stats/settings": () => {
        throw new Error("stats settings unavailable");
      },
    });
    renderSettings("/settings?tab=privacy");

    expect(
      await screen.findByText("Could not load your stats settings."),
    ).toBeTruthy();
    expect(screen.queryByRole("switch")).toBeNull();
  });
});

describe("设置 · 隐私：开启", () => {
  it("开启前先摆出会 / 不会上报的对照与回填选择，默认勾上回填", async () => {
    serve({
      "/v1/stats/settings": settingsResponse({
        activity_stats_enabled: false,
        devices: undefined,
      }),
    });
    renderSettings("/settings?tab=privacy");

    const panel = await screen.findByTestId("privacy-activity-panel");
    fireEvent.click(
      within(panel).getByRole("switch", { name: "Activity stats" }),
    );

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("What is reported")).toBeTruthy();
    expect(within(dialog).getByText("What is never reported")).toBeTruthy();
    expect(
      within(dialog).getByText(
        "The date, and how many conversations you started that day",
      ),
    ).toBeTruthy();
    expect(
      within(dialog).getByText(
        "Token usage per model, main line and subagents separately",
      ),
    ).toBeTruthy();
    expect(within(dialog).getByText("File paths and cwd")).toBeTruthy();
    // 面板上的说明也要带上 token 用量与账单。
    expect(panel.textContent).toContain(
      "Each of your machines reports its conversation counts and token usage every day. Your activity stats and bills run on it.",
    );
    const backfill = within(dialog).getByRole("checkbox", {
      name: "Also backfill the history already on each machine",
    });
    expect(backfill.getAttribute("data-state")).toBe("checked");
    // 还没按「开启」之前不许有任何写请求飞出去。
    expect(
      mockedApi.mock.calls.some(([, init]) => init?.method === "PUT"),
    ).toBe(false);
  });

  it("确认后 PUT 出去的是 enabled + backfill，取消回填就带 false", async () => {
    const puts: unknown[] = [];
    serve({
      "PUT /v1/stats/settings": (_p: string, init?: RequestInit) => {
        puts.push(JSON.parse(String(init?.body)));
        return settingsResponse({ activity_stats_enabled: true });
      },
      "/v1/stats/settings": settingsResponse({
        activity_stats_enabled: false,
        devices: undefined,
      }),
    });
    renderSettings("/settings?tab=privacy");

    const panel = await screen.findByTestId("privacy-activity-panel");
    fireEvent.click(
      within(panel).getByRole("switch", { name: "Activity stats" }),
    );
    let dialog = await screen.findByRole("dialog");
    fireEvent.click(
      within(dialog).getByRole("checkbox", {
        name: "Also backfill the history already on each machine",
      }),
    );
    fireEvent.click(within(dialog).getByRole("button", { name: "Turn on" }));

    await waitFor(() => expect(puts.length).toBe(1));
    expect(puts[0]).toEqual({
      activity_stats_enabled: true,
      backfill: false,
    });
    // 写成功之后开关跟着服务端的回执走，不是本地乐观翻转。
    await waitFor(() =>
      expect(
        screen
          .getByRole("switch", { name: "Activity stats" })
          .getAttribute("aria-checked"),
      ).toBe("true"),
    );
    dialog = screen.queryByRole("dialog") as HTMLElement;
    expect(dialog).toBeNull();
  });

  it("写失败留在弹窗里说明，并且不翻转开关", async () => {
    serve({
      "PUT /v1/stats/settings": () => {
        throw new Error("write failed");
      },
      "/v1/stats/settings": settingsResponse({
        activity_stats_enabled: false,
        devices: undefined,
      }),
    });
    renderSettings("/settings?tab=privacy");

    const panel = await screen.findByTestId("privacy-activity-panel");
    fireEvent.click(
      within(panel).getByRole("switch", { name: "Activity stats" }),
    );
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Turn on" }));

    expect(
      await within(dialog).findByText("Could not save that. Please try again."),
    ).toBeTruthy();
    // 弹窗留在原地：写还没成功，关掉只会让人以为提交出去了。
    expect(screen.getByRole("dialog")).toBeTruthy();

    // 退出弹窗后开关仍在原位——状态跟服务端的回执走，不本地乐观翻转。
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(
      screen
        .getByRole("switch", { name: "Activity stats" })
        .getAttribute("aria-checked"),
    ).toBe("false");
  });
});

describe("设置 · 隐私：关闭并删除", () => {
  it("危险区那颗按钮先要一次确认，说清后果", async () => {
    serve();
    renderSettings("/settings?tab=privacy");

    await screen.findByTestId("privacy-activity-panel");
    const danger = screen.getByTestId("privacy-danger-zone");
    expect(within(danger).getByText("Turn off activity stats")).toBeTruthy();
    const consequences =
      "daily counts and token usage already on the server, which empties the bills. Your custom prices are kept.";
    expect(danger.textContent).toContain(consequences);
    fireEvent.click(
      within(danger).getByRole("button", { name: "Turn off and delete" }),
    );

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Turn off activity stats?")).toBeTruthy();
    expect(dialog.textContent).toContain(
      "the daily counts and token usage already on the server are deleted, so the bills are emptied. Your custom prices are kept.",
    );
    expect(
      within(dialog).getByText(
        "Your saved conversations themselves are not affected.",
      ),
    ).toBeTruthy();
  });

  it("确认之后 PUT 的 body 里没有 backfill：关闭没有回填这回事", async () => {
    const puts: unknown[] = [];
    serve({
      "PUT /v1/stats/settings": (_p: string, init?: RequestInit) => {
        puts.push(JSON.parse(String(init?.body)));
        return settingsResponse({
          activity_stats_enabled: false,
          devices: undefined,
        });
      },
    });
    renderSettings("/settings?tab=privacy");

    await screen.findByTestId("privacy-activity-panel");
    fireEvent.click(
      within(screen.getByTestId("privacy-danger-zone")).getByRole("button", {
        name: "Turn off and delete",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Turn off and delete" }),
    );

    await waitFor(() => expect(puts.length).toBe(1));
    expect(puts[0]).toEqual({ activity_stats_enabled: false });
    await waitFor(() =>
      expect(
        screen
          .getByRole("switch", { name: "Activity stats" })
          .getAttribute("aria-checked"),
      ).toBe("false"),
    );
  });

  it("开关往关的方向拨走的是同一条危险确认，不是静默关掉", async () => {
    serve();
    renderSettings("/settings?tab=privacy");

    const panel = await screen.findByTestId("privacy-activity-panel");
    fireEvent.click(
      within(panel).getByRole("switch", { name: "Activity stats" }),
    );

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Turn off activity stats?")).toBeTruthy();
    expect(
      mockedApi.mock.calls.some(([, init]) => init?.method === "PUT"),
    ).toBe(false);
  });

  it("关闭之后危险区收起来：已经关了就没有可关的了", async () => {
    serve({
      "/v1/stats/settings": settingsResponse({
        activity_stats_enabled: false,
        devices: undefined,
      }),
    });
    renderSettings("/settings?tab=privacy");

    await screen.findByTestId("privacy-activity-panel");
    expect(screen.queryByTestId("privacy-danger-zone")).toBeNull();
  });

  describe("清理完成后已保存对话数跟着刷新（问题 10）", () => {
    /** stats 设置按调用次序给：第一次 128，之后按 later 给。 */
    function serveCleanup(later: () => unknown) {
      let reads = 0;
      serve({
        "/v1/stats/settings": () => {
          reads += 1;
          if (reads === 1) return settingsResponse();
          return later();
        },
        "POST /v1/saved-sessions/cleanup/preview": {
          ...CLEANUP_PREVIEW,
          count: 2,
          conversation_ids: ["c1", "c2"],
        },
        "POST /v1/saved-sessions/cleanup": {
          deleted: 2,
          retained: 0,
          failed: [],
          pending: [],
        },
        "/v1/workspace/agents": { agents: [] },
        "/v1/workspace/projects": { projects: [] },
      });
    }

    async function runCleanup() {
      const clean = await screen.findByRole("button", {
        name: /Clean up 2 conversations/,
      });
      await waitFor(() =>
        expect((clean as HTMLButtonElement).disabled).toBe(false),
      );
      fireEvent.click(clean);
      const dialog = await screen.findByRole("dialog");
      fireEvent.click(within(dialog).getByRole("button", { name: /Delete 2/ }));
    }

    it("清理完成后卡片显示服务端新的数，且不闪掉活动统计面板", async () => {
      serveCleanup(() => settingsResponse({ saved_conversations: 1 }));
      renderSettings("/settings?tab=privacy");
      const panel = await screen.findByTestId("privacy-activity-panel");
      expect(screen.getByTestId("privacy-saved-count").textContent).toContain(
        "128",
      );

      await runCleanup();

      await waitFor(() =>
        expect(screen.getByTestId("privacy-saved-count").textContent).toMatch(
          /^1 conversation/,
        ),
      );
      expect(
        screen.getByTestId("privacy-saved-count").textContent,
      ).not.toContain("128");
      // 同一个节点：没有被骨架屏换掉再重建。
      expect(screen.getByTestId("privacy-activity-panel")).toBe(panel);
      expect(screen.queryByTestId("privacy-activity-loading")).toBeNull();
    });

    it("页面加载时那次读数比清理后的重读回来得晚，也不会把旧数盖回去", async () => {
      let releaseFirst: (v: unknown) => void = () => {};
      let reads = 0;
      serve({
        "/v1/stats/settings": () => {
          reads += 1;
          if (reads === 1)
            return new Promise((resolve) => {
              releaseFirst = resolve;
            });
          return settingsResponse({ saved_conversations: 1 });
        },
        "POST /v1/saved-sessions/cleanup/preview": {
          ...CLEANUP_PREVIEW,
          count: 2,
          conversation_ids: ["c1", "c2"],
        },
        "POST /v1/saved-sessions/cleanup": {
          deleted: 2,
          retained: 0,
          failed: [],
          pending: [],
        },
        "/v1/workspace/agents": { agents: [] },
        "/v1/workspace/projects": { projects: [] },
      });
      renderSettings("/settings?tab=privacy");

      await runCleanup();
      await screen.findByTestId("privacy-saved-count");
      releaseFirst(settingsResponse());
      await new Promise((r) => setTimeout(r, 0));

      expect(screen.getByTestId("privacy-saved-count").textContent).toMatch(
        /^1 conversation/,
      );
    });

    it("重读失败时保留原来的数，页面不报错", async () => {
      serveCleanup(() => {
        throw new Error("boom");
      });
      renderSettings("/settings?tab=privacy");
      await screen.findByTestId("privacy-activity-panel");

      await runCleanup();

      await waitFor(() =>
        expect(
          mockedApi.mock.calls.filter((c) => c[0] === "/v1/stats/settings"),
        ).toHaveLength(2),
      );
      // 发出去不等于落地：等那次失败的重读走完 catch，再看它有没有把面板换成报错。
      await new Promise((r) => setTimeout(r, 0));
      expect(screen.getByTestId("privacy-saved-count").textContent).toContain(
        "128",
      );
      expect(screen.getByTestId("privacy-activity-panel")).toBeTruthy();
      expect(screen.queryByRole("alert")).toBeNull();
    });

    it("清理后的重读比随后的开关回执回来得晚，也不会把开关翻回去", async () => {
      let releaseReread: (v: unknown) => void = () => {};
      let reads = 0;
      serve({
        "PUT /v1/stats/settings": settingsResponse({
          activity_stats_enabled: false,
          devices: undefined,
        }),
        "/v1/stats/settings": () => {
          reads += 1;
          if (reads === 1) return settingsResponse();
          return new Promise((resolve) => {
            releaseReread = resolve;
          });
        },
        "POST /v1/saved-sessions/cleanup/preview": {
          ...CLEANUP_PREVIEW,
          count: 2,
          conversation_ids: ["c1", "c2"],
        },
        "POST /v1/saved-sessions/cleanup": {
          deleted: 2,
          retained: 0,
          failed: [],
          pending: [],
        },
        "/v1/workspace/agents": { agents: [] },
        "/v1/workspace/projects": { projects: [] },
      });
      renderSettings("/settings?tab=privacy");
      await screen.findByTestId("privacy-activity-panel");

      await runCleanup();
      await waitFor(() => expect(reads).toBe(2));

      fireEvent.click(
        within(screen.getByTestId("privacy-danger-zone")).getByRole("button", {
          name: "Turn off and delete",
        }),
      );
      const dialog = await screen.findByRole("dialog");
      fireEvent.click(
        within(dialog).getByRole("button", { name: "Turn off and delete" }),
      );
      const toggle = () =>
        screen
          .getByRole("switch", { name: "Activity stats" })
          .getAttribute("aria-checked");
      await waitFor(() => expect(toggle()).toBe("false"));

      // 重读是在关掉之前发出的：它带回的「开着」已经过期。
      releaseReread(settingsResponse());
      await new Promise((r) => setTimeout(r, 0));

      expect(toggle()).toBe("false");
    });
  });
});

// ── 任务 30：ActivityStatsPanel 的读失败走 CardLoadError，触屏控件 44px ──
describe("设置 · 隐私：读失败与触屏点按区（任务 30）", () => {
  const originalMatchMedia = window.matchMedia;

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

  afterEach(() => {
    window.matchMedia = originalMatchMedia;
  });

  const tall = (el: HTMLElement) => /\bmin-h-11\b/.test(el.className);

  function renderPanel() {
    return render(
      <MemoryRouter initialEntries={["/settings?tab=privacy"]}>
        <ActivityStatsPanel />
      </MemoryRouter>,
    );
  }

  it("401：给「重新登录」链接（带 next），不给重试", async () => {
    setViewport(true);
    serve({
      "/v1/stats/settings": () => {
        throw new ApiError(30004, "未登录", 401);
      },
    });
    renderPanel();

    const alert = await screen.findByRole("alert");
    const link = within(alert).getByRole("link", { name: "Sign in again" });
    expect(link.getAttribute("href")).toBe(
      `/login?next=${encodeURIComponent("/settings?tab=privacy")}`,
    );
    expect(tall(link)).toBe(true);
    expect(within(alert).queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("其它失败：手机上「重试」44px，桌面不撑高；读不到不画开关", async () => {
    setViewport(true);
    serve({
      "/v1/stats/settings": () => {
        throw new Error("stats settings unavailable");
      },
    });
    const { unmount } = renderPanel();
    const retry = await screen.findByRole("button", { name: "Retry" });
    expect(tall(retry)).toBe(true);
    expect(screen.queryByRole("switch")).toBeNull();
    unmount();

    setViewport(false);
    renderPanel();
    expect(tall(await screen.findByRole("button", { name: "Retry" }))).toBe(
      false,
    );
  });

  it("手机：开关有 44px 点按区、危险区按钮 44px；桌面不变", async () => {
    setViewport(true);
    serve();
    const { unmount } = renderPanel();
    const sw = await screen.findByRole("switch");
    expect(sw.className).toMatch(/after:h-11/);
    expect(sw.className).toMatch(/after:w-11/);
    expect(
      tall(screen.getByRole("button", { name: "Turn off and delete" })),
    ).toBe(true);
    unmount();

    setViewport(false);
    renderPanel();
    const desktopSwitch = await screen.findByRole("switch");
    expect(desktopSwitch.className).not.toMatch(/after:h-11/);
    expect(
      tall(screen.getByRole("button", { name: "Turn off and delete" })),
    ).toBe(false);
  });
});

/**
 * 手机上的两个确认（规格 2026-11-25 D1、F3）：系统返回先关它、停在设置页；关闭并删除
 * 是危险确认，走底部 sheet（危险键在上、44px 满宽），桌面仍是对话框。
 */
describe("设置 · 隐私：手机上的确认与返回（D1、F3）", () => {
  const originalMatchMedia = window.matchMedia;
  beforeEach(() => {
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
  });
  afterEach(() => {
    window.matchMedia = originalMatchMedia;
  });

  function Probe() {
    const navigate = useNavigate();
    const { pathname } = useLocation();
    return (
      <>
        <span data-testid="where">{pathname}</span>
        <button data-testid="system-back" onClick={() => void navigate(-1)}>
          back
        </button>
      </>
    );
  }
  function renderPhone() {
    return render(
      <MemoryRouter
        initialEntries={["/prev", "/settings?tab=privacy"]}
        initialIndex={1}
      >
        <ThemeProvider>
          <Probe />
          <Settings />
        </ThemeProvider>
      </MemoryRouter>,
    );
  }
  const back = () => fireEvent.click(screen.getByTestId("system-back"));

  it("关闭并删除：底部确认 sheet，危险键在上；系统返回即取消、不发请求", async () => {
    serve();
    renderPhone();
    await screen.findByTestId("privacy-activity-panel");
    fireEvent.click(
      within(screen.getByTestId("privacy-danger-zone")).getByRole("button", {
        name: "Turn off and delete",
      }),
    );
    const sheet = await screen.findByTestId("confirm-sheet");
    const buttons = within(sheet).getAllByRole("button");
    expect(buttons[0].textContent).toBe("Turn off and delete");
    for (const b of buttons) expect(b.className).toContain("h-11");
    back();
    await waitFor(() =>
      expect(screen.queryByTestId("confirm-sheet")).toBeNull(),
    );
    expect(screen.getByTestId("where").textContent).toBe("/settings");
    expect(
      mockedApi.mock.calls.some(
        (c) => (c[1] as RequestInit | undefined)?.method === "PUT",
      ),
    ).toBe(false);
  });

  it("开启的说明框：系统返回关掉它、停在设置页", async () => {
    serve({
      "/v1/stats/settings": settingsResponse({
        activity_stats_enabled: false,
        devices: undefined,
      }),
    });
    renderPhone();
    const panel = await screen.findByTestId("privacy-activity-panel");
    fireEvent.click(
      within(panel).getByRole("switch", { name: "Activity stats" }),
    );
    await screen.findByRole("dialog");
    back();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByTestId("where").textContent).toBe("/settings");
  });
});

/**
 * 同名设备（规格 2026-11-30）：统计里的逐台行只有 device_id，类型与指纹从共享的
 * 设备名单补；名单没到、取失败或里面没有这台时照旧只写名字。
 */
describe("设置 · 隐私 · 同名设备", () => {
  const sameName = (over: Record<string, unknown>) => ({
    ...agentred,
    name: "build-box",
    display_name: "",
    ...over,
  });

  it("Given two same-name devices in the roster, When the activity rows render, Then each row shows its label", async () => {
    const { deviceRoster } = await import("@/lib/devices");
    deviceRoster.invalidate();
    const devices = [
      sameName({ id: 2, fingerprint: "sha256:aaaaaa1111" }),
      sameName({ id: 3, fingerprint: "sha256:bbbbbb2222" }),
    ];
    serve({
      "/v1/devices": { devices },
      "/v1/stats/settings": settingsResponse({
        devices: [
          {
            device_id: 2,
            name: "build-box",
            online: true,
            reported_through: SERVER_TODAY,
          },
          { device_id: 3, name: "build-box", online: false },
        ],
      }),
    });
    renderSettings("/settings?tab=privacy");

    const rows = await screen.findAllByTestId("privacy-device-row");
    expect(rows[0].textContent).toContain("build-box (agentred · aaaaaa)");
    expect(rows[1].textContent).toContain("build-box (agentred · bbbbbb)");
  });

  it("Given an agrctl sign-in with the same name, When the activity rows render, Then the machine keeps its plain name", async () => {
    const { deviceRoster } = await import("@/lib/devices");
    deviceRoster.invalidate();
    serve({
      "/v1/devices": {
        devices: [
          sameName({ id: 2, fingerprint: "sha256:aaaaaa1111" }),
          sameName({ id: 4, kind: "desktop", fingerprint: "fp-desk" }),
          sameName({ id: 5, name: "solo", fingerprint: "fp-solo" }),
          sameName({
            id: 6,
            name: "solo",
            kind: "cli",
            fingerprint: "fp-cli",
          }),
        ],
      },
      "/v1/stats/settings": settingsResponse({
        devices: [
          { device_id: 2, name: "build-box", online: true },
          { device_id: 5, name: "solo", online: true },
        ],
      }),
    });
    renderSettings("/settings?tab=privacy");

    const rows = await screen.findAllByTestId("privacy-device-row");
    await waitFor(() =>
      expect(rows[0].textContent).toContain("build-box (agentred)"),
    );
    expect(rows[1].textContent).toContain("solo");
    expect(rows[1].textContent).not.toContain("solo (");
  });

  it("Given the device roster fails, When the activity rows render, Then the page still shows the plain names", async () => {
    const { deviceRoster } = await import("@/lib/devices");
    deviceRoster.invalidate();
    serve({
      "/v1/devices": () => {
        throw new Error("roster unavailable");
      },
    });
    renderSettings("/settings?tab=privacy");

    const rows = await screen.findAllByTestId("privacy-device-row");
    expect(rows[0].textContent).toContain("mac-mini");
    expect(rows[1].textContent).toContain("MacBook-Pro");
    expect(screen.getByTestId("privacy-activity-panel")).toBeTruthy();
  });
});

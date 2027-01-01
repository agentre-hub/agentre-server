import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import { BrowserRouter, MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import AppShell from "@/components/AppShell";
import Issues from "@/pages/Issues";
import Reviews from "@/pages/Reviews";
import { makeHostedRange } from "./review-fixtures";

const apiMock = vi.fn();
vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return {
    ...actual,
    api: (...args: unknown[]) => apiMock(...args),
  };
});

let mockMobile = false;
vi.mock("@/components/use-is-mobile", () => ({
  useIsMobile: () => mockMobile,
}));

vi.mock("@/hooks/use-me", () => ({
  useMe: () => ({
    me: {
      id: 1,
      username: "alice",
      display_name: "Alice",
      avatar_url: "",
      is_admin: false,
    },
    status: "ok",
  }),
}));

vi.mock("@/hooks/use-account-channel", () => ({
  subscribeAccountChannel: () => () => {},
  useAccountChannel: () => {},
  useAccountChannelState: () => "connected",
  retryAccountChannel: () => {},
}));

vi.mock("@/lib/relayClientPool", () => ({
  withRelayClient: vi.fn(),
  relayClientPool: { subscribeSignals: () => () => {} },
}));

const REVIEW_LIST_ITEM = {
  sync_id: "rev-1",
  short_id: "rev1",
  project_sync_id: "proj-1",
  title: "重构登录流程",
  source_branch: "feat/login",
  base_branch: "main",
  has_code: true,
  origin_kind: "user",
  reviewers: [{ kind: "user" }],
  human_verdict_round: 0,
  host_kind: "server",
  issue_sync_id: "issue-1",
  status: "pending",
  round: 1,
  head_sha: "aaaaaaa1111111",
  createtime: 1700000000000,
  updatetime: 1700000005000,
  needs_me: true,
  unresolved_count: 1,
  draft_count: 0,
  unseen_count: 0,
  attachment_count: 0,
  checklist_count: 0,
};

function installApi() {
  apiMock.mockImplementation(async (path: string) => {
    if (path === "/v1/devices") return { devices: [] };
    if (path === "/v1/agent-sessions/attention-count") {
      return { needs_attention: 0, needs_attention_online: 0, unread: 0 };
    }
    if (path === "/v1/workspace/projects") {
      return {
        projects: [
          {
            sync_id: "proj-1",
            name: "Agentre",
            icon: "Folder",
            color: "#3b82f6",
            parent_sync_id: "",
            sort_order: 0,
            configured: true,
            members: [],
            default_device_fingerprint: "",
          },
        ],
      };
    }
    if (path === "/v1/workspace/agents") return { agents: [] };
    if (path === "/v1/git/repos") return { items: [] };
    if (path === "/v1/engine/catalog") {
      return { providers: [], profiles: [] };
    }
    if (path.startsWith("/v1/workspace/issues")) {
      return {
        issues: [
          {
            sync_id: "issue-1",
            title: "登录改版任务",
            stage: "review",
            position: 1000,
            project_sync_id: "proj-1",
            closed_at: 0,
            created_at: 1700000000000,
            updated_at: 1700000005000,
            labels: [],
          },
        ],
        labels: [],
        stage_counts: { review: 1 },
        stage_totals: { review: 1 },
        project_counts: [{ project_sync_id: "proj-1", count: 1 }],
      };
    }
    if (path === "/v1/reviews" || path.startsWith("/v1/reviews?")) {
      return {
        items: [REVIEW_LIST_ITEM],
        status_counts: { pending: 1 },
        needs_me_count: 1,
        open_count: 1,
      };
    }
    if (path === "/v1/reviews/rev-1") {
      return {
        review: REVIEW_LIST_ITEM,
        rounds: [
          {
            round: 1,
            at: 1700000000000,
            actor_kind: "user",
            note: "请审阅 **Markdown** 说明",
            attachments: [],
            manifest_diff: [],
            checklist: [],
            head_sha: "aaaaaaa1111111",
            base_sha: "bbbbbbb2222222",
            commits: [],
          },
        ],
        checklist: [],
        activities: [
          {
            sync_id: "act-1",
            review_sync_id: "rev-1",
            kind: "created",
            actor_kind: "user",
            at: 1700000000000,
            round: 1,
          },
        ],
        plain_comments: [],
        threads: [],
      };
    }
    return {};
  });
}

describe("审阅页面、侧栏角标与看板胶囊", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockMobile = false;
    installApi();
  });

  it("侧栏有「审阅」入口、不带数字；待我处理的算进「首页」", async () => {
    render(
      <ThemeProvider>
        <MemoryRouter initialEntries={["/reviews"]}>
          <AppShell title="审阅">
            <div>body</div>
          </AppShell>
        </MemoryRouter>
      </ThemeProvider>,
    );

    const link = await screen.findByRole("link", { name: /审阅|Reviews/i });
    expect(link.getAttribute("href")).toBe("/reviews");
    const home = screen.getByRole("link", { name: /首页|Home/i });
    await waitFor(() => {
      expect(home.textContent).toContain("1");
    });
    expect(link.textContent).not.toMatch(/\d/);
  });

  it("列表页与详情页正常渲染（含 TranscriptPortsProvider 内的 Markdown）", async () => {
    render(
      <ThemeProvider>
        <MemoryRouter initialEntries={["/reviews/rev-1"]}>
          <Routes>
            <Route path="/reviews/:id?" element={<Reviews />} />
          </Routes>
        </MemoryRouter>
      </ThemeProvider>,
    );

    expect(await screen.findByText("重构登录流程")).toBeTruthy();
    expect(await screen.findByText("Markdown")).toBeTruthy();
  });

  describe("带着 ?tab=files&file= 进来（对话侧边点开代码文件）", () => {
    const address = "/reviews/rev-1?tab=files&file=src%2Fb.ts";
    let scrolled: string[];
    let releaseRange: () => void;
    const originalScroll = Element.prototype.scrollIntoView;

    beforeEach(() => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      scrolled = [];
      Element.prototype.scrollIntoView = function (this: Element) {
        scrolled.push(this.getAttribute("data-review-file") ?? "");
      };
      const range = makeHostedRange({
        files: ["src/a.ts", "src/b.ts"].map((path) => ({
          path,
          status: "M",
          added: 1,
          deleted: 0,
          binary: false,
          old_size: 10,
          new_size: 12,
        })),
      });
      const gate = new Promise<void>((resolve) => (releaseRange = resolve));
      const base = apiMock.getMockImplementation()!;
      apiMock.mockImplementation(async (path: string, ...rest) => {
        if (path.startsWith("/v1/git/repos/proj-1/range")) {
          await gate;
          return range;
        }
        return base(path, ...rest);
      });
      render(
        <ThemeProvider>
          <MemoryRouter initialEntries={[address]}>
            <Routes>
              <Route path="/reviews/:id?" element={<Reviews />} />
            </Routes>
          </MemoryRouter>
        </ThemeProvider>,
      );
    });

    afterEach(() => {
      Element.prototype.scrollIntoView = originalScroll;
      vi.useRealTimers();
    });

    it("落在「文件」页签并滚到那个文件，差异取得慢也一样", async () => {
      await screen.findByText("重构登录流程");
      await act(() => vi.advanceTimersByTimeAsync(12_000));
      releaseRange();
      await waitFor(() => expect(scrolled).toContain("src/b.ts"));
      expect(scrolled).not.toContain("src/a.ts");
    });

    it("等的时候用户自己动了，就不再替他滚", async () => {
      await screen.findByText("重构登录流程");
      await act(() => vi.advanceTimersByTimeAsync(500));
      fireEvent.wheel(window);
      releaseRange();
      await waitFor(() =>
        expect(document.querySelector("[data-review-file]")).toBeTruthy(),
      );
      await act(() => vi.advanceTimersByTimeAsync(2_000));
      expect(scrolled).not.toContain("src/b.ts");
    });
  });

  it("移动端渲染自定义页头与导航抽屉按钮", async () => {
    mockMobile = true;
    render(
      <ThemeProvider>
        <MemoryRouter initialEntries={["/reviews"]}>
          <Routes>
            <Route path="/reviews/:id?" element={<Reviews />} />
          </Routes>
        </MemoryRouter>
      </ThemeProvider>,
    );

    expect(await screen.findByTestId("reviews-mobile-header")).toBeTruthy();
    expect(await screen.findByText("重构登录流程")).toBeTruthy();
  });

  it.each([false, true])(
    "页名已在页头上，列表里不再画一遍标题（手机=%s）",
    async (mobile) => {
      mockMobile = mobile;
      render(
        <ThemeProvider>
          <MemoryRouter initialEntries={["/reviews"]}>
            <Routes>
              <Route path="/reviews/:id?" element={<Reviews />} />
            </Routes>
          </MemoryRouter>
        </ThemeProvider>,
      );
      await screen.findByText("重构登录流程");
      expect(
        within(screen.getByTestId("app-sheet"))
          .queryAllByRole("heading", { level: 1 })
          .filter((h) => !h.closest("[data-slot=phone-page-header]")),
      ).toEqual([]);
    },
  );

  it.each([true, false])(
    "切到别的页再回来（手机=%s）：手机上筛选还在，桌面从「全部」开始",
    async (mobile) => {
      mockMobile = mobile;
      const renderList = () =>
        render(
          <ThemeProvider>
            <MemoryRouter initialEntries={["/reviews"]}>
              <Routes>
                <Route path="/reviews/:id?" element={<Reviews />} />
              </Routes>
            </MemoryRouter>
          </ThemeProvider>,
        );
      const first = renderList();
      await screen.findByText("重构登录流程");
      fireEvent.click(screen.getByTestId("review-filter-merged"));
      await waitFor(() =>
        expect(screen.queryByText("重构登录流程")).toBeNull(),
      );
      first.unmount();

      renderList();
      await waitFor(() =>
        expect(
          screen.getByTestId("review-filter-pending").textContent,
        ).toContain("1"),
      );
      expect(screen.queryByText("重构登录流程") === null).toBe(mobile);
    },
  );

  it("手机：详情只有页头一个返回，与系统返回同一条路，不再压一条列表", async () => {
    mockMobile = true;
    window.history.pushState(null, "", "/reviews");
    render(
      <ThemeProvider>
        <BrowserRouter>
          <Routes>
            <Route path="/reviews/:id?" element={<Reviews />} />
          </Routes>
        </BrowserRouter>
      </ThemeProvider>,
    );
    const entries = window.history.length;
    fireEvent.click(await screen.findByText("重构登录流程"));
    await waitFor(() =>
      expect(window.location.pathname).toBe("/reviews/rev-1"),
    );
    const page = screen.getByTestId("reviews-page");
    await waitFor(() =>
      expect(
        page.querySelectorAll(".lucide-arrow-left, .lucide-chevron-left"),
      ).toHaveLength(1),
    );
    fireEvent.click(
      within(screen.getByTestId("reviews-mobile-header")).getByRole("button", {
        name: /back|返回/i,
      }),
    );

    await waitFor(() => expect(window.location.pathname).toBe("/reviews"));
    expect(window.history.length).toBe(entries + 1);
    expect((window.history.state as { idx?: number }).idx).toBe(0);
  });

  it("看板单次请求附带审阅胶囊，点击胶囊跳转对应审阅", async () => {
    render(
      <ThemeProvider>
        <MemoryRouter initialEntries={["/issues"]}>
          <Routes>
            <Route path="/issues" element={<Issues />} />
            <Route
              path="/reviews/:id"
              element={<div data-testid="opened-review">opened</div>}
            />
          </Routes>
        </MemoryRouter>
      </ThemeProvider>,
    );

    const chip = await screen.findByTestId("board-card-review");
    expect(chip.getAttribute("data-review-id")).toBe("rev-1");

    fireEvent.click(chip);
    expect(await screen.findByTestId("opened-review")).toBeTruthy();
  });
});

/**
 * 控制台外壳：
 *   - 桌面 SideNav：Brand（logo + Agentre + 「控制台」副标）+
 *     10 个导航项（经由共享 ConsoleNavItem 渲染：首页 + 九个去处）+ 底部账号区。不包含审计：无后
 *     端。手机的底部菜单在 phone-menu.test.tsx。
 *   - 没有搜索框。
 *   - TopBar：title 槽（可选）+ right 槽（可选）+ AppControls；不传 title 时左侧空。
 *   - 锦上添花数据：/v1/devices、/v1/auth/me 取不到就隐藏对应元素，
 *     不阻塞整体渲染（无数据态）。对话导航不摆已保存总数，避免误读成未读数。
 */
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import AppShell from "@/components/AppShell";
import { edgeClasses } from "./helpers/edge-classes";
import * as accountChannel from "@/lib/accountChannel";
import { api } from "@/lib/api";
import i18n from "@/i18n";
import {
  fetchLiveSessionsMap,
  resetLiveSessionsCache,
  reviewListRoster,
  reviewNeedsMeRoster,
} from "@/lib/reviews";
import { makeDevice, makeMirrorRow, makeReviewItem } from "./review-fixtures";
import { agentreLogoUrl, ThemeProvider } from "@agentre-hub/agentre-ui";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn(() => ({ stop: () => {} })) };
});

// 等我回答的会话会去机器通道取问题原文；外壳测试里没有中继，取不到就不带原文。
vi.mock("@/lib/relayClientPool", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/relayClientPool")>();
  return {
    ...actual,
    withRelayClient: vi.fn(async () => {
      throw new Error("no relay in shell tests");
    }),
  };
});

const mockedApi = vi.mocked(api);
const mockedStartChannel = vi.mocked(accountChannel.startAccountChannel);

/** 把一条信号送进这个标签页共用的那条通道。 */
function deliver(signalType: string): void {
  const call = mockedStartChannel.mock.calls.at(-1);
  expect(call).toBeDefined();
  call![0].onRefresh(signalType);
}

const me = {
  user_id: 1,
  email: "dev@agentre.dev",
  display_name: "Dev User",
  avatar_url: "",
  github_login: "dev",
  csrf_token: "t",
};

const devices = [
  { id: 1, kind: "agentred", online: true },
  { id: 2, kind: "agentred", online: true },
  { id: 3, kind: "agentred", online: false },
];

const REAL_NAV = [
  "Home",
  "Chat",
  "Board",
  "Reviews",
  "Automations",
  "Devices",
  "Organization",
  "Plugins",
  "Apps",
  "Settings",
];

/** 侧栏「首页」那一项。 */
const home = () => screen.getByRole("link", { name: /^Home/ });
/** 等我处理的审阅一条都没有。 */
const noReviews = {
  items: [],
  status_counts: {},
  needs_me_count: 0,
  open_count: 0,
};

function renderShell(
  ui: React.ReactElement = <AppShell>page content</AppShell>,
) {
  return render(
    <MemoryRouter initialEntries={["/chat"]}>
      <ThemeProvider>{ui}</ThemeProvider>
    </MemoryRouter>,
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mockedApi.mockReset();
  // 默认：所有请求都失败 → 无数据态（接口不可用 / 未登录都不让外壳崩）。
  mockedApi.mockRejectedValue(new Error("network down"));
});

describe("桌面 SideNav", () => {
  it("Brand：logo + Agentre + 控制台副标", async () => {
    renderShell();
    expect(screen.getByText("Agentre")).toBeTruthy();
    expect(screen.getByText("Console")).toBeTruthy();
  });

  it("11 个导航项经由共享 ConsoleNavItem 渲染（文案在 item 内层 span，链接本身不带字阶）", async () => {
    renderShell();
    for (const label of REAL_NAV) {
      const link = screen.getByRole("link", { name: label });
      // ConsoleNavItem 把 13px 字阶放在内层 label span，而不是链接类上。
      expect(link.className).not.toContain("text-aux");
      expect(within(link).getByText(label).className).toContain("text-aux");
    }
  });

  it("导航顺序：首页打头，活跃统计与设置收尾", async () => {
    renderShell();
    const nav = screen.getByRole("navigation");
    const links = within(nav).getAllByRole("link");
    expect(links.map((link) => link.textContent?.trim())).toEqual(REAL_NAV);
    expect(home().getAttribute("href")).toBe("/home");
    expect(
      screen.getByRole("link", { name: "Organization" }).getAttribute("href"),
    ).toBe("/org");
    expect(
      screen.getByRole("link", { name: "Automations" }).getAttribute("href"),
    ).toBe("/automations");
    expect(
      screen.getByRole("link", { name: "Plugins" }).getAttribute("href"),
    ).toBe("/plugins");
    expect(
      screen.getByRole("link", { name: "Settings" }).getAttribute("href"),
    ).toBe("/settings");
  });

  it("无数据态：首页 Badge、设备 Meta、账号区全部隐藏，不阻塞渲染", async () => {
    renderShell();
    await screen.findByText("Console");
    expect(screen.queryByText("Personal · Free")).toBeNull();
    expect(screen.queryByText(/^\d+\/\d+$/)).toBeNull();
    expect(screen.queryByText("Dev User")).toBeNull();
    expect(screen.getByText("page content")).toBeTruthy();
  });

  it("有数据：首页挂「N 件事等你」，对话不带数字，设备 Meta 与账号区照常显示", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/auth/me") return me;
      if (path === "/v1/devices") return { devices };
      if (path === "/v1/agent-sessions/attention-count")
        return { needs_attention: 4, needs_attention_online: 3, unread: 1 };
      if (path === "/v1/reviews") return noReviews;
      throw new Error("unexpected: " + path);
    });
    renderShell();
    expect(await screen.findByText("2/3")).toBeTruthy(); // /v1/devices 在线/全部
    // 只数此刻处理得了的：设备离线的那 1 条与未读都不算。
    expect(await within(home()).findByText("3")).toBeTruthy();
    expect(within(home()).getByTitle("3 things need you")).toBeTruthy();
    expect(screen.getByRole("link", { name: "Chat" }).textContent).toBe("Chat");
    // 为了一个数字拉一整页索引是这条路径上最贵的一件事——它每次进任何页面都跑。
    expect(
      mockedApi.mock.calls.some(([path]) =>
        String(path).startsWith("/v1/agent-sessions?"),
      ),
    ).toBe(false);
    expect(screen.getByText("Dev User")).toBeTruthy(); // 账号名
    expect(screen.getByText("dev@agentre.dev")).toBeTruthy(); // 账号邮箱
    expect(screen.getByText("D")).toBeTruthy(); // 首字母头像
  });

  it("设备 Meta 与总览同一口径：桌面端也算，不另滤 web", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/auth/me") return me;
      if (path.startsWith("/v1/agent-sessions?")) {
        return { total: 0, groups: [] };
      }
      if (path === "/v1/devices") {
        return {
          devices: [
            { id: 1, kind: "desktop", online: true },
            { id: 2, kind: "agentred", online: false },
          ],
        };
      }
      throw new Error("unexpected: " + path);
    });
    renderShell();
    // /v1/devices 不返回 web。侧栏只数 agentred 的话，同一份列表会显示 0/1。
    expect(await screen.findByText("1/2")).toBeTruthy();
    expect(screen.queryByText("0/1")).toBeNull();
  });

  it("设备 Meta 与总览同一口径：agrctl 的 cli 设备不算在线、也不算台数", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/auth/me") return me;
      if (path.startsWith("/v1/agent-sessions?")) {
        return { total: 0, groups: [] };
      }
      if (path === "/v1/devices") {
        return {
          devices: [
            { id: 1, kind: "desktop", online: true },
            { id: 2, kind: "agentred", online: false },
            { id: 3, kind: "cli", online: false },
          ],
        };
      }
      throw new Error("unexpected: " + path);
    });
    renderShell();
    expect(await screen.findByText("1/2")).toBeTruthy();
    expect(screen.queryByText("1/3")).toBeNull();
  });

  it("桌面无汉堡按钮、无抽屉、无底部菜单", async () => {
    renderShell();
    expect(screen.queryByRole("button", { name: "Open menu" })).toBeNull();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(
      screen.queryByRole("navigation", { name: "Main navigation" }),
    ).toBeNull();
  });
});

describe("TopBar", () => {
  it("title 传入时渲染在标题槽", async () => {
    renderShell(<AppShell title="Page Title">body</AppShell>);
    expect(screen.getByText("Page Title")).toBeTruthy();
  });

  it("不传 title 时标题槽为空，右侧仍渲染 AppControls", async () => {
    renderShell();
    expect(screen.queryByText("Page Title")).toBeNull();
    expect(screen.getByRole("button", { name: /Language/i })).toBeTruthy();
  });

  it("right 槽位：传入的 ReactNode 渲染在 AppControls 旁", async () => {
    renderShell(
      <AppShell right={<button>Custom Action</button>}>body</AppShell>,
    );
    expect(screen.getByRole("button", { name: "Custom Action" })).toBeTruthy();
    expect(screen.getByRole("button", { name: /Language/i })).toBeTruthy();
  });
});

/**
 * 账号菜单：桌面侧栏与移动
 * TopBar 的账号块是同一个 UserMenu 组件的触发器，可键盘打开/关闭，
 * 选「登出」真的调用端点并落地登录页。逐项键盘行为在
 * __tests__/user-menu.test.tsx 单测；这里只确认 AppShell 把它接对了地方。
 */
describe("账号菜单", () => {
  it("桌面：账号区是可键盘打开的菜单，含账号与安全（去 /account）、登出", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/auth/me") return me;
      throw new Error("unexpected: " + path);
    });
    renderShell();
    const trigger = await screen.findByRole("button", {
      name: "Account menu",
    });

    fireEvent.keyDown(trigger, { key: "Enter" });
    const account = screen.getByRole("menuitem", {
      name: /Account & security/i,
    });
    expect(account.getAttribute("href")).toBe("/account");
    expect(screen.getByRole("menuitem", { name: /Sign out/i })).toBeTruthy();

    fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
    expect(screen.queryByRole("menu")).toBeNull();
  });
});

describe("控制台外壳：设备 Meta 跟着通道走", () => {
  beforeEach(() => {
    mockedStartChannel.mockClear();
  });

  // 侧栏那个「在线/全部」不能只在挂载时取一次：一台机器上线之后要整页刷新或者
  // 切一次路由才看得到。它只关心在线态这一类信号：别人发条消息不该让它重取。
  it("设备上线的信号一到就重取，不用刷新整页", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/auth/me") return me;
      if (path === "/v1/devices") return { devices };
      throw new Error("unexpected: " + path);
    });
    renderShell();
    expect(await screen.findByText("2/3")).toBeTruthy();

    // 第三台上线了。
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/auth/me") return me;
      if (path === "/v1/devices") {
        return { devices: devices.map((d) => ({ ...d, online: true })) };
      }
      throw new Error("unexpected: " + path);
    });
    deliver(accountChannel.AccountChannelDevicePresence);

    expect(await screen.findByText("3/3")).toBeTruthy();
  });

  // 侧栏只关心在线态。别人发了条消息、组织架构改了名，都不该让它重取一遍设备。
  it("与设备无关的信号不重取设备", async () => {
    // 数的是 /v1/devices 这一条，不是全部请求：外壳里不止一个订阅者，镜像那一类
    // 信号会让「等你处理」的角标重数一遍（见下面那一组），而那与设备无关。
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/auth/me") return me;
      if (path === "/v1/devices") return { devices };
      if (path === "/v1/agent-sessions/attention-count")
        return { needs_attention: 0, needs_attention_online: 0, unread: 0 };
      throw new Error("unexpected: " + path);
    });
    renderShell();
    await screen.findByText("2/3");
    const deviceCalls = () =>
      mockedApi.mock.calls.filter(([p]) => String(p) === "/v1/devices").length;
    const before = deviceCalls();

    deliver(accountChannel.AccountChannelMirrorChanged);
    deliver(accountChannel.AccountChannelSyncVersion);

    expect(deviceCalls()).toBe(before);
  });
});

// 每个页面各挂一份外壳，换页就是一次重新挂载。设备数与角标
// 问的是同一件事，10 秒内不该为一次换页再打一遍；但信号一到必须拿到新的。
describe("控制台外壳：设备数与角标共用名单取数", () => {
  beforeEach(() => {
    mockedStartChannel.mockClear();
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/auth/me") return me;
      if (path === "/v1/devices") return { devices };
      if (path === "/v1/agent-sessions/attention-count")
        return { needs_attention: 2, needs_attention_online: 2, unread: 0 };
      if (path === "/v1/reviews") return noReviews;
      throw new Error("unexpected: " + path);
    });
  });
  const calls = (path: string) =>
    mockedApi.mock.calls.filter(([p]) => String(p) === path).length;

  it("换页重新挂载时复用刚取回的设备与角标，不再各打一遍", async () => {
    const first = renderShell();
    await screen.findByText("2/3");
    await within(home()).findByText("2");
    first.unmount();

    renderShell();
    await screen.findByText("2/3");
    await within(home()).findByText("2");

    expect(calls("/v1/devices")).toBe(1);
    expect(calls("/v1/agent-sessions/attention-count")).toBe(1);
  });

  it("重连（null）作废全部：设备与角标都重取", async () => {
    renderShell();
    await screen.findByText("2/3");
    await within(home()).findByText("2");

    act(() => {
      mockedStartChannel.mock.calls.at(-1)![0].onRefresh(null);
    });

    await waitFor(() => expect(calls("/v1/devices")).toBe(2));
    await waitFor(() =>
      expect(calls("/v1/agent-sessions/attention-count")).toBe(2),
    );
  });
});

describe("侧栏「首页」角标（N 件事等你）", () => {
  function serve(counts: unknown, reviews: unknown = noReviews) {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/auth/me") return me;
      if (path === "/v1/devices") return { devices };
      if (path === "/v1/reviews") {
        if (reviews instanceof Error) throw reviews;
        return reviews;
      }
      if (path === "/v1/agent-sessions/attention-count") {
        if (counts instanceof Error) throw counts;
        return {
          needs_attention: 9,
          needs_attention_online: counts,
          unread: 7,
        };
      }
      throw new Error("unexpected: " + path);
    });
  }
  const attentionCalls = () =>
    mockedApi.mock.calls.filter(
      ([p]) => String(p) === "/v1/agent-sessions/attention-count",
    ).length;

  it("0 条时整个不画——那是「没人等你」，不是一个要显示的 0", async () => {
    serve(0);
    renderShell();

    await screen.findByText("2/3");
    await waitFor(() => expect(attentionCalls()).toBe(1));
    expect(within(home()).queryByText("0")).toBeNull();
  });

  // 一个编出来的 0、或只有一半的数，与真的数长得一模一样，而它是错的。
  it.each([
    ["对话", new Error("network down"), noReviews],
    ["审阅", 2, new Error("network down")],
  ])("%s那一半取不到时不画，也不画另一半", async (_which, counts, reviews) => {
    serve(counts, reviews);
    renderShell();

    await screen.findByText("2/3");
    await act(async () => {});
    expect(within(home()).queryByText(/^\d+$/)).toBeNull();
  });

  it("镜像变了就重数一遍——一个停在旧值上的角标比没有角标更糟", async () => {
    serve(3);
    renderShell();
    expect(await within(home()).findByText("3")).toBeTruthy();

    serve(1);
    act(() => deliver(accountChannel.AccountChannelMirrorChanged));

    expect(await within(home()).findByText("1")).toBeTruthy();
  });

  it("设备上线也重数：等我的那条会话因此变成此刻能处理的", async () => {
    serve(3);
    renderShell();
    await within(home()).findByText("3");

    serve(4);
    act(() => deliver(accountChannel.AccountChannelDevicePresence));

    expect(await within(home()).findByText("4")).toBeTruthy();
  });

  it("与它无关的信号不重数", async () => {
    serve(3);
    renderShell();
    await within(home()).findByText("3");
    const before = attentionCalls();

    act(() => deliver(accountChannel.AccountChannelSyncVersion));
    await act(async () => {});
    expect(attentionCalls()).toBe(before);
  });

  it("正在首页时不画：那一页的标题就是这个数", async () => {
    serve(3);
    render(
      <MemoryRouter initialEntries={["/home"]}>
        <ThemeProvider>
          <AppShell>page content</AppShell>
        </ThemeProvider>
      </MemoryRouter>,
    );
    await screen.findByText("2/3");
    await act(async () => {});
    expect(home().textContent).toBe("Home");
  });
});

// 「首页」的数里包含等我处理的审阅：审阅者会话转入等我回答时，那个数不能停在旧值上等下一次同步写入。
describe("「首页」的数跟住审阅会话的等我回答", () => {
  let waiting = false;
  beforeEach(() => {
    waiting = false;
    mockedStartChannel.mockClear();
    resetLiveSessionsCache();
    reviewListRoster.invalidate();
    reviewNeedsMeRoster.invalidate();
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/auth/me") return me;
      if (path === "/v1/devices") return { devices: [makeDevice()] };
      if (path === "/v1/agent-sessions/attention-count")
        return { needs_attention: 0, needs_attention_online: 0, unread: 0 };
      if (path === "/v1/reviews") {
        return {
          items: [
            makeReviewItem({
              status: "pending",
              needs_me: false,
              origin_kind: "user",
              origin_conversation: "",
            }),
          ],
          status_counts: { pending: 1 },
          needs_me_count: 0,
          open_count: 1,
        };
      }
      if (path === "/v1/agent-sessions/lookup") {
        return {
          items: [
            makeMirrorRow({
              conversation_id: "conv-rev-1",
              lifecycle_state: "running",
              waiting_for_input: waiting,
            }),
          ],
        };
      }
      throw new Error("unexpected: " + path);
    });
  });
  it("镜像会话转入等我回答（镜像信号）后，首页的数重数", async () => {
    renderShell();
    await screen.findByText("1/1");
    await waitFor(() =>
      expect(
        mockedApi.mock.calls.some(
          ([p]) => String(p) === "/v1/agent-sessions/lookup",
        ),
      ).toBe(true),
    );
    expect(within(home()).queryByText("1")).toBeNull();

    waiting = true;
    act(() => {
      deliver(accountChannel.AccountChannelMirrorChanged);
    });

    expect(await within(home()).findByText("1")).toBeTruthy();
  });

  it("审阅页的实时查询看到会话转入等我回答（只在桌面端的会话没有镜像信号），首页的数也跟上", async () => {
    renderShell();
    await screen.findByText("1/1");
    await waitFor(() =>
      expect(
        mockedApi.mock.calls.some(
          ([p]) => String(p) === "/v1/agent-sessions/lookup",
        ),
      ).toBe(true),
    );
    expect(within(home()).queryByText("1")).toBeNull();

    // 审阅页自己的实时轮询（这里直接调同一个查询）拿到了新状态，外壳没有收到任何账号信号。
    waiting = true;
    await act(async () => {
      await fetchLiveSessionsMap(["conv-rev-1"]);
    });

    expect(await within(home()).findByText("1")).toBeTruthy();
  });
});

/**
 * 侧栏收起。
 *
 * 224px 的带文字侧栏在 13" 笔电上要从对话页的转录里割走一整列——而那一列的信息
 * 在一次专注的会话里基本不变。收起之后它是一条 56px 的图标栏：**导航仍在**，
 * 只是文字让位。整条藏掉是另一回事，那会让「换个目的地」先要想起有个按钮。
 *
 * 三件事必须同时成立，缺一条这个开关就不该做：
 *   1. 收起后每个导航项仍是可达的链接，可访问名不变（图标不是名字）；
 *   2. 状态不因为收窄而消失——「等你处理」的角标照挂，设备的在线/全部收进
 *      悬浮说明，不是丢掉；
 *   3. 记得住：这是每次进控制台都要重来一遍的选择，不该只活一屏。
 *
 * 移动端没有这条侧栏（主导航是底部菜单），因此也不该有这个按钮。
 */
describe("桌面 SideNav 收起", () => {
  beforeEach(() => {
    localStorage.removeItem("agentre.console.navCollapsed");
  });
  afterEach(() => {
    localStorage.removeItem("agentre.console.navCollapsed");
  });

  function serveAll() {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/auth/me") return me;
      if (path === "/v1/devices") return { devices };
      if (path === "/v1/agent-sessions/attention-count")
        return { needs_attention: 2, needs_attention_online: 2, unread: 1 };
      if (path === "/v1/reviews") return noReviews;
      throw new Error("unexpected: " + path);
    });
  }

  it("默认展开：224px，导航文案与设备 Meta 都在明面上", async () => {
    serveAll();
    renderShell();

    expect(screen.getByRole("navigation").className).toContain("w-[224px]");
    expect(screen.getByText("Console")).toBeTruthy();
    expect(await screen.findByText("2/3")).toBeTruthy();
    expect(
      screen.getByRole("button", { name: "Collapse sidebar" }),
    ).toBeTruthy();
  });

  it("收起：侧栏收成 56px 图标栏，目的地一个不少", async () => {
    serveAll();
    renderShell();
    await screen.findByText("2/3");

    fireEvent.click(screen.getByRole("button", { name: "Collapse sidebar" }));

    const nav = screen.getByRole("navigation");
    expect(nav.className).toContain("w-[56px]");
    expect(nav.className).not.toContain("w-[224px]");
    // 图标不是名字：文字退成屏幕阅读器可见，链接的可访问名一个都没丢。
    for (const label of REAL_NAV) {
      expect(
        screen.getByRole("link", { name: new RegExp(`^${label}`) }),
      ).toBeTruthy();
    }
    // 品牌副标与设备 Meta 是「宽出来的」信息，收窄就该让位。
    expect(screen.queryByText("Console")).toBeNull();
    expect(screen.queryByText("2/3")).toBeNull();
    // 但在线/全部不是被丢掉，而是收进那一项的悬浮说明里。
    fireEvent.focus(screen.getByRole("link", { name: /^Devices/ }));
    expect(screen.getByRole("tooltip").textContent).toBe("Devices 2/3");
    // 「N 件事等你」照挂：它是这条栏上唯一会变的东西，收窄不该把它变没。
    expect(await within(home()).findByText("2")).toBeTruthy();
  });

  it("再点一次展开回来", async () => {
    serveAll();
    renderShell();

    fireEvent.click(screen.getByRole("button", { name: "Collapse sidebar" }));
    fireEvent.click(screen.getByRole("button", { name: "Expand sidebar" }));

    expect(screen.getByRole("navigation").className).toContain("w-[224px]");
    expect(screen.getByText("Console")).toBeTruthy();
  });

  it("记得住：下次进来还是收着的", async () => {
    serveAll();
    const first = renderShell();
    fireEvent.click(screen.getByRole("button", { name: "Collapse sidebar" }));
    first.unmount();

    renderShell();
    expect(screen.getByRole("navigation").className).toContain("w-[56px]");
    expect(screen.getByRole("button", { name: "Expand sidebar" })).toBeTruthy();
  });
});

/**
 * Brand 带里的那枚标。
 *
 * 用共享包持有的 Agentre 裸 mark，跟桌面端顶栏同一份（chrome.tsx 也是 agentreLogoUrl
 * 裸图无底板），不拿通用终端图标替品牌干活。
 *
 * 不给它套底板：mark 自带品牌蓝，再垫一层只会在深色侧栏里变成「盒中盒」，而且会把
 * 亮度重新抢回来。同目录的 logo-tile.svg 是给标签页、Dock 这些**没有**背景的位置用的。
 */
describe("桌面 SideNav Brand 标", () => {
  it("用共享包的 Agentre 裸 mark，而不是通用图标垫一块底板", () => {
    renderShell();

    const brand = screen.getByRole("navigation")
      .firstElementChild as HTMLElement;
    const mark = within(brand).getByRole("presentation", { hidden: true });

    expect(mark.tagName).toBe("IMG");
    expect(mark.getAttribute("src")).toBe(agentreLogoUrl);
    // 不许再有实心底板把亮度抢回去。
    expect(brand.innerHTML).not.toContain("bg-primary");
  });
});

/**
 * 收放按钮自己的落点。
 *
 * 它不能长在 brand 带里：收起时那一带改成上下排，从 40px 变成 72px，整列导航跟着
 * 下移——收放两次，眼睛要重新找两次开关，而它恰恰是那个「要能马上找回来」的。
 *
 * 所以是钉在右边框上的把手：它是 nav 自己的子元素，不进 brand 带，两态同一个落点。
 * 不配快捷键：⌘B 在浏览器里另有主人，在输入框里是加粗，为一条一天按不了两次的
 * 收放去抢它不值。
 */
describe("桌面 SideNav 收放按钮", () => {
  beforeEach(() => {
    localStorage.removeItem("agentre.console.navCollapsed");
  });
  afterEach(() => {
    localStorage.removeItem("agentre.console.navCollapsed");
  });

  it("两态同一个落点：开关是侧栏自己的子元素，不在 brand 带里", async () => {
    renderShell();

    const nav = screen.getByRole("navigation");
    expect(
      screen.getByRole("button", { name: "Collapse sidebar" }).parentElement,
    ).toBe(nav);
    // brand 带里一个按钮都没有了：收窄时它因此不必改排布。
    expect(
      within(nav.firstElementChild as HTMLElement).queryByRole("button"),
    ).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Collapse sidebar" }));

    expect(
      screen.getByRole("button", { name: "Expand sidebar" }).parentElement,
    ).toBe(nav);
    expect(
      within(nav.firstElementChild as HTMLElement).queryByRole("button"),
    ).toBeNull();
  });
});

describe("侧栏上的断线出路", () => {
  beforeEach(() => {
    localStorage.removeItem("agentre.console.navCollapsed");
  });
  afterEach(() => {
    localStorage.removeItem("agentre.console.navCollapsed");
  });

  /** 把一次状态变化送进共用的那条通道。 */
  function driveState(state: "connected" | "connecting" | "disconnected") {
    const call = mockedStartChannel.mock.calls.at(-1);
    expect(call).toBeDefined();
    act(() => call![0].onState?.(state));
  }

  it("断线：侧栏里出现一条说得出后果、点一下就重连的降级条", async () => {
    renderShell();
    driveState("disconnected");

    const escape = screen.getByRole("button", { name: /Reconnect/ });
    // 颜色不是唯一表达：那句「有多旧」就写在条上。
    expect(escape.textContent).toContain("Not connected · every 30s");

    // 重连 = 停掉旧的、起一条新的（见 hooks/use-account-channel 的 retry）。
    // 数增量而不是总数：那条通道是模块级单例，同一个文件里前面的用例也起过它。
    const before = mockedStartChannel.mock.calls.length;
    fireEvent.click(escape);
    expect(mockedStartChannel.mock.calls.length).toBe(before + 1);
  });

  it("收起成 56px 也还在：一枚警示按钮，名字里说得出是什么事", async () => {
    renderShell();
    fireEvent.click(screen.getByRole("button", { name: "Collapse sidebar" }));
    driveState("disconnected");

    const escape = screen.getByRole("button", { name: /Reconnect/ });
    expect(escape.getAttribute("aria-label")).toContain("Not connected");
  });

  it("稳态不多占一个像素：连着与正在连都没有这一块", async () => {
    renderShell();

    driveState("connected");
    expect(screen.queryByRole("button", { name: /Reconnect/ })).toBeNull();

    // 正在连是瞬态自愈：按一下只会打断它自己的退避节奏。
    driveState("connecting");
    expect(screen.queryByRole("button", { name: /Reconnect/ })).toBeNull();
  });
});

/**
 * 沉浸形态：移动端会话详情与新对话草稿
 * 只保留会话自己的一层头部，壳的顶栏与底部 tab 都不画；返回列表后两者恢复。
 */
describe("沉浸形态（immersive）", () => {
  const originalMatchMedia = window.matchMedia;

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

  afterEach(() => {
    window.matchMedia = originalMatchMedia;
  });

  it("移动端：顶栏与底部 tab 都不画，页面内容照常在", () => {
    mockMobileViewport();
    renderShell(<AppShell immersive>page content</AppShell>);

    expect(screen.getByText("page content")).toBeTruthy();
    expect(screen.queryByTestId("app-topbar")).toBeNull();
    expect(screen.queryByRole("navigation")).toBeNull();
    // 壳的两条都不在了，安全区只能由主区自己让：刘海与底部横条下不压内容。
    const main = screen.getByRole("main");
    expect(main.className).toContain("pt-[env(safe-area-inset-top,0px)]");
    expect(main.className).toContain("pb-[env(safe-area-inset-bottom,0px)]");
  });

  // 总览 / 设备 / 设置这些普通页（非 flush）只有 py-5：最后一行会压在 home indicator
  // 那条横条下面。底边留白至少让开安全区。
  it("移动端没有底部菜单的普通页：主区底边至少让开 home indicator 那条安全区", () => {
    mockMobileViewport();
    renderShell(<AppShell phoneMenu={false}>page content</AppShell>);

    const main = screen.getByRole("main");
    expect(main.className).toContain(
      "pb-[max(1.25rem,env(safe-area-inset-bottom,0px))]",
    );
    expect(main.className).not.toMatch(/(^|\s)py-5(\s|$)/);
  });

  // 外壳钉在视口上，文档自己从来不滚。放着不管的话 iOS 会在滚到头时让整页回弹（期间
  // 别处都滑不动），Android 的 Chrome 会当成下拉重载。
  it("移动端：文档不参与越界滚动，离开外壳后还原", () => {
    mockMobileViewport();
    const view = renderShell(<AppShell immersive>page content</AppShell>);
    const html = document.documentElement;

    expect(html.style.overscrollBehaviorY).toBe("none");
    view.unmount();
    expect(html.style.overscrollBehaviorY).toBeFalsy();
  });

  it("桌面：不动文档的越界滚动", () => {
    renderShell();

    expect(document.documentElement.style.overscrollBehaviorY).toBeFalsy();
  });

  it("移动端不传时顶栏与底部菜单照旧在（返回列表后恢复）", () => {
    mockMobileViewport();
    renderShell(<AppShell flush>page content</AppShell>);

    expect(screen.getByTestId("app-topbar")).toBeTruthy();
    expect(
      screen.getByRole("navigation", { name: "Main navigation" }),
    ).toBeTruthy();
    expect(screen.getByRole("main").className).not.toContain("safe-area");
  });
});

/**
 * iOS 软键盘：iOS 弹键盘时不缩布局视口，只把可视区往上推，
 * 钉在顶边、高 100dvh 的外壳根整个跟着被推上去，页头出了屏幕，输入框与键盘之间还
 * 空着底部横条那 34px。`interactive-widget=resizes-content` 只有 Android Chrome 认。
 * 外壳因此跟着 visualViewport 走：键盘弹着时根的高度与位置对齐到键盘以上那一块，
 * 并打上 data-keyboard="open"，让底部安全区留白收掉。
 */
describe("软键盘：外壳跟着 visualViewport 走", () => {
  class FakeViewport extends EventTarget {
    height = 768;
    offsetTop = 0;
    scale = 1;
  }
  const original = Object.getOwnPropertyDescriptor(window, "visualViewport");
  let vv: FakeViewport;

  beforeEach(() => {
    vv = new FakeViewport();
    Object.defineProperty(window, "visualViewport", {
      configurable: true,
      value: vv,
    });
  });
  afterEach(() => {
    if (original) Object.defineProperty(window, "visualViewport", original);
    else delete (window as { visualViewport?: unknown }).visualViewport;
  });

  function move(height: number, offsetTop: number, scale = 1) {
    act(() => {
      vv.height = height;
      vv.offsetTop = offsetTop;
      vv.scale = scale;
      vv.dispatchEvent(new Event("resize"));
      vv.dispatchEvent(new Event("scroll"));
    });
  }

  it("键盘弹起：根的高度与位置对齐到可视区，并标出 data-keyboard=open", () => {
    renderShell(<AppShell immersive>page content</AppShell>);
    const root = screen.getByTestId("app-shell");
    expect(root.dataset.keyboard).toBeUndefined();

    move(400, 300);

    expect(root.style.height).toBe("400px");
    expect(root.style.top).toBe("300px");
    expect(root.dataset.keyboard).toBe("open");
    // 顶边那个全宽 fixed 容器不能丢：iOS 顶部模糊的判定靠它（见根上的注释）。
    expect(root.className).toMatch(/(^|\s)fixed(\s|$)/);
  });

  it("键盘收起：回到 100dvh，不留内联尺寸", () => {
    renderShell(<AppShell immersive>page content</AppShell>);
    const root = screen.getByTestId("app-shell");
    move(400, 300);
    move(768, 0);

    expect(root.style.height).toBe("");
    expect(root.style.top).toBe("");
    expect(root.dataset.keyboard).toBeUndefined();
  });

  it("双指放大也会缩小可视区，那不是键盘：不动外壳", () => {
    renderShell(<AppShell immersive>page content</AppShell>);
    const root = screen.getByTestId("app-shell");
    move(384, 100, 2);

    expect(root.style.height).toBe("");
    expect(root.dataset.keyboard).toBeUndefined();
  });

  it("键盘弹着时沉浸页主区不再给底部横条留白", () => {
    renderShell(<AppShell immersive>page content</AppShell>);
    const root = screen.getByTestId("app-shell");
    expect(root.className).toMatch(/(^|\s)group\/shell(\s|$)/);
    expect(screen.getByRole("main").className).toContain(
      "group-data-[keyboard=open]/shell:pb-0",
    );
  });

  /**
   * iOS 26 起键盘上方那条 ∧ ∨ ✓ 浮在网页上。主屏幕 App 里 visualViewport 只扣键盘、不扣
   * 它，贴底的输入框会被盖住；Safari 标签页与更早的系统已经扣掉了，不能再让一次。
   */
  describe("键盘上方的系统工具条", () => {
    const IPHONE =
      "Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148";
    const ANDROID =
      "Mozilla/5.0 (Linux; Android 16; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36";

    function device({ ua = IPHONE, standalone = true, ios26 = true }) {
      vi.spyOn(navigator, "userAgent", "get").mockReturnValue(ua);
      Object.defineProperty(navigator, "standalone", {
        configurable: true,
        value: standalone,
      });
      vi.stubGlobal("CSS", { supports: () => ios26 });
    }
    afterEach(() => {
      vi.restoreAllMocks();
      vi.unstubAllGlobals();
      Reflect.deleteProperty(navigator, "standalone");
    });

    const sheetPadding = () =>
      screen.getByTestId("app-sheet").style.paddingBottom;

    it("iPhone 主屏幕 App：键盘弹着时内容让开 58px，收起后复原", () => {
      device({});
      renderShell(<AppShell immersive>page content</AppShell>);
      expect(sheetPadding()).toBe("");

      move(400, 300);
      // 外壳仍铺到键盘上沿：工具条是半透明的，底下要是同一张纸。
      expect(screen.getByTestId("app-shell").style.height).toBe("400px");
      expect(sheetPadding()).toBe("58px");

      move(768, 0);
      expect(sheetPadding()).toBe("");
    });

    it.each([
      ["Safari 标签页", { standalone: false }],
      ["iOS 26 之前", { ios26: false }],
      ["安卓", { ua: ANDROID }],
    ])("%s：不让", (_, where) => {
      device(where);
      renderShell(<AppShell immersive>page content</AppShell>);
      move(400, 300);
      expect(screen.getByTestId("app-shell").style.height).toBe("400px");
      expect(sheetPadding()).toBe("");
    });
  });

  it("没有 visualViewport 的浏览器照旧渲染", () => {
    delete (window as { visualViewport?: unknown }).visualViewport;
    renderShell(<AppShell immersive>page content</AppShell>);
    expect(screen.getByTestId("app-shell").style.height).toBe("");
  });
});

/**
 * 外框 + 内容页。
 *
 * 侧边导航、顶栏都落在外框色（chrome）上，彼此之间、与工作区
 * 之间不画线；工作区是一张内容页（sheet），桌面宽度下圆角、与外框留缝，手机上铺满。
 * 区块之间只靠色阶分开，所以每一块都断言「没画线」，而不只是「换了底色」。
 */
describe("外框 + 内容页", () => {
  const originalMatchMedia = window.matchMedia;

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

  function serveAll() {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/auth/me") return me;
      if (path === "/v1/devices") return { devices };
      if (path === "/v1/agent-sessions/attention-count")
        return { needs_attention: 2, needs_attention_online: 2, unread: 1 };
      if (path === "/v1/reviews") return noReviews;
      throw new Error("unexpected: " + path);
    });
  }

  /** 工作区那张内容页：main 的外层。 */
  function sheet(): HTMLElement {
    return screen.getByTestId("app-sheet");
  }

  beforeEach(() => {
    localStorage.removeItem("agentre.console.navCollapsed");
  });
  afterEach(() => {
    window.matchMedia = originalMatchMedia;
    localStorage.removeItem("agentre.console.navCollapsed");
  });

  it("桌面：侧边导航与顶栏在外框色上，整条都不画线", async () => {
    serveAll();
    const { container } = renderShell(
      <AppShell title="Page Title">body</AppShell>,
    );
    await screen.findByText("Dev User");

    const root = container.firstElementChild as HTMLElement;
    expect(root.className).toContain("bg-chrome");
    expect(root.className).not.toContain("bg-background");

    const nav = screen.getByRole("navigation");
    expect(nav.className).toContain("bg-chrome");
    expect(nav.className).not.toContain("bg-sidebar");
    // 账号区上方那条分隔线也去掉了：用留白分开。
    expect(edgeClasses(nav)).toEqual([]);

    const topbar = screen.getByTestId("app-topbar");
    expect(topbar.className).toContain("bg-chrome");
    expect(topbar.className).not.toContain("bg-card");
    expect(edgeClasses(topbar)).toEqual([]);
  });

  // iOS 主屏幕 App 的顶部系统模糊：WebKit 在顶边往里 4px 处命中测试，沿祖先链找第一个
  // fixed/sticky、宽度不小于视口九成的容器，找到才用实色替换模糊。各页的页头形态不一
  // （有的离顶 16px、有的没有底色），所以由壳的根来担这个容器：全屏 fixed 也算数。
  it("根是钉满视口的 fixed 容器，好让 iOS 把顶部的系统模糊换成实色", () => {
    serveAll();
    const { container } = renderShell(
      <AppShell title="Page Title">body</AppShell>,
    );

    const root = container.firstElementChild as HTMLElement;
    expect(root.className).toMatch(/(^|\s)fixed(\s|$)/);
    expect(root.className).toContain("inset-x-0");
    expect(root.className).toContain("top-0");
    expect(root.className).toContain("h-dvh");
  });

  it("当前导航项用抬起色，不是品牌浅底", () => {
    renderShell();
    const chat = screen.getByRole("link", { name: /^Chat/ });
    expect(chat.getAttribute("aria-current")).toBe("page");
    expect(chat.className).toContain("bg-raised");
  });

  it("折叠把手是一颗填充的小胶囊：不画边，键盘焦点环照旧", () => {
    renderShell();
    const toggle = screen.getByRole("button", { name: "Collapse sidebar" });
    expect(toggle.className).toContain("bg-button-fill");
    expect(toggle.className).toContain("hover:bg-button-fill-hover");
    expect(toggle.className).toContain("rounded-full");
    expect(toggle.className).not.toContain("bg-card");
    expect(edgeClasses(toggle)).toEqual([]);
    expect(toggle.className).toContain("focus-visible:focus-outline");
  });

  it("桌面：工作区是一张内容页（圆角、与外框留缝），主区在页里滚", () => {
    renderShell(<AppShell title="Page Title">body</AppShell>);

    expect(sheet().className).toContain("content-sheet");
    const main = screen.getByRole("main");
    expect(sheet().contains(main)).toBe(true);
    expect(main.className).toContain("overflow-y-auto");
    // 有顶栏时页的上沿贴着顶栏（顶栏本身就是外框），不再额外下推。
    expect(sheet().parentElement!.className).not.toMatch(/(^|\s)pt-2(\s|$)/);
    expect(screen.getByTestId("app-topbar").contains(sheet())).toBe(false);
    expect(screen.getByRole("navigation").contains(sheet())).toBe(false);
  });

  it("桌面：页面自己画内容页时，壳收回那张纸的底色、圆角、投影与缝；手机不受影响", () => {
    const own = "has-[[data-own-sheet]]:";
    renderShell(<AppShell flush>body</AppShell>);
    for (const cls of ["m-0", "bg-transparent", "rounded-none", "shadow-none"])
      expect(sheet().className).toContain(own + cls);
    expect(screen.getByRole("main").className).toContain(
      `${own}overflow-visible`,
    );
    cleanup();

    mockMobileViewport();
    renderShell(<AppShell flush>body</AppShell>);
    expect(sheet().className).not.toContain(own);
    expect(screen.getByRole("main").className).not.toContain(own);
  });

  it("手机：内容页铺满宽度，不留缝、不圆角；顶栏与内容页同一张白底、底部菜单悬浮在页上", () => {
    mockMobileViewport();
    renderShell();

    expect(sheet().className).toContain("bg-sheet");
    expect(sheet().className).not.toContain("content-sheet");
    expect(sheet().className).not.toMatch(/rounded/);
    expect(sheet().parentElement!.className).not.toMatch(/(^|\s)p[tx]?-\d/);

    expect(screen.getByTestId("app-topbar").className).toContain("bg-sheet");
    // 悬浮的一条，不占版面：内容页仍铺到屏幕底边。
    expect(screen.getByRole("navigation").className).toContain("absolute");
    // 「页面本身不滚、只有 main 滚」照旧。
    expect(screen.getByRole("main").className).toContain("overflow-y-auto");
  });

  describe("页面布局声明：index 槽", () => {
    it("不声明 = 整页内容页：外框上除了导航与顶栏没有别的列", () => {
      renderShell(<AppShell title="Page Title">body</AppShell>);
      expect(screen.queryByTestId("app-index")).toBeNull();
      expect(within(sheet()).getByText("body")).toBeTruthy();
    });

    it("声明 index = 索引列 + 内容页：索引列落在外框上、紧挨内容页左侧，详情在页里", () => {
      renderShell(
        <AppShell title="Org" flush index={<div>index column</div>}>
          detail pane
        </AppShell>,
      );

      const index = screen.getByTestId("app-index");
      expect(within(index).getByText("index column")).toBeTruthy();
      // 索引列不在内容页里，也不自己涂底：它直接坐在外框色上。
      expect(sheet().contains(index)).toBe(false);
      expect(index.className).not.toMatch(/(^|\s)bg-/);
      expect(edgeClasses(index)).toEqual([]);
      // 索引列与内容页同在一行：外壳给的上沿缝（如有）两边一起让。
      expect(index.parentElement).toBe(sheet().parentElement);
      expect(index.nextElementSibling).toBe(sheet());
      // 详情在内容页里。
      expect(within(sheet()).getByText("detail pane")).toBeTruthy();
      // 有顶栏的页：索引列在顶栏之下，与内容页同一行。
      expect(screen.getByTestId("app-topbar").contains(index)).toBe(false);
    });

    it("手机：没有并排的空间，外壳只摆 children，索引列交给页面自己决定这一屏摆什么", () => {
      mockMobileViewport();
      renderShell(
        <AppShell flush index={<div>index column</div>}>
          detail pane
        </AppShell>,
      );
      expect(screen.queryByTestId("app-index")).toBeNull();
      expect(screen.queryByText("index column")).toBeNull();
      expect(within(sheet()).getByText("detail pane")).toBeTruthy();
    });
  });

  describe("没有顶栏的页（ownHeader）", () => {
    it("桌面：内容页上沿也与外框留缝，索引列随同一行一起下移，两列的顶带仍对齐", () => {
      renderShell(
        <AppShell flush ownHeader index={<div>index column</div>}>
          detail pane
        </AppShell>,
      );
      expect(screen.queryByTestId("app-topbar")).toBeNull();
      // 缝给在索引列与内容页共用的那一行上：对话页左列顶行与右栏顶带（同为 56px）
      // 因此仍在同一条水平线上，而不是错开 8px。
      const row = sheet().parentElement!;
      expect(row.className).toMatch(/(^|\s)pt-2(\s|$)/);
      const index = screen.getByTestId("app-index");
      expect(index.parentElement).toBe(row);
      expect(index.className).not.toMatch(/(^|\s)(pt|mt)-/);
      expect(sheet().className).not.toMatch(/(^|\s)(pt|mt)-/);
    });

    it("桌面：语言 / 主题按钮落在侧边导航底部（外框上），不进内容页的角", () => {
      renderShell(
        <AppShell flush ownHeader index={<div>index column</div>}>
          detail pane
        </AppShell>,
      );
      const nav = screen.getByRole("navigation");
      const language = within(nav).getByRole("button", { name: /Language/i });
      expect(within(nav).getByRole("button", { name: /Theme/i })).toBeTruthy();
      expect(sheet().contains(language)).toBe(false);
      // 整个外壳只有这一组，不会和顶栏那组重复出现。
      expect(screen.getAllByRole("button", { name: /Language/i })).toHaveLength(
        1,
      );
    });

    it("收起成 56px 时两颗按钮竖着排，仍在侧栏里", () => {
      renderShell(
        <AppShell flush ownHeader>
          detail pane
        </AppShell>,
      );
      fireEvent.click(screen.getByRole("button", { name: "Collapse sidebar" }));

      const nav = screen.getByRole("navigation");
      expect(nav.className).toContain("w-[56px]");
      const language = within(nav).getByRole("button", { name: /Language/i });
      expect(language.parentElement!.className).toContain("flex-col");
    });

    it("有顶栏的页照旧把语言 / 主题放在顶栏，侧栏里不再摆一组", () => {
      renderShell(<AppShell title="Page Title">body</AppShell>);
      const topbar = screen.getByTestId("app-topbar");
      expect(
        within(topbar).getByRole("button", { name: /Language/i }),
      ).toBeTruthy();
      expect(
        within(screen.getByRole("navigation")).queryByRole("button", {
          name: /Language/i,
        }),
      ).toBeNull();
    });

    it("手机：没有侧栏，外壳不替页面摆这组按钮，页头由页面自己排", () => {
      mockMobileViewport();
      renderShell(
        <AppShell flush ownHeader>
          detail pane
        </AppShell>,
      );
      expect(screen.queryByTestId("app-topbar")).toBeNull();
      expect(screen.queryByRole("button", { name: /Language/i })).toBeNull();
      // 手机不留缝：没有顶栏也不下推。
      expect(sheet().parentElement!.className).not.toMatch(/(^|\s)pt-2/);
    });
  });
});

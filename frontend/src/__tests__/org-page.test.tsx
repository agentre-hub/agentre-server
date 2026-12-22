import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { agentColorOrder } from "@agentre-hub/agentre-ui";

import { api, ApiError } from "@/lib/api";
import * as accountChannel from "@/lib/accountChannel";
import i18n from "@/i18n";
import { agentRoster } from "@/lib/agents";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import Org from "@/pages/Org";
import type { OrgChartResponse } from "@/pages/org/types";
import { fetchSkillCatalog } from "@/lib/skillCatalog";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn() };
});

// 技能目录经中继问一台设备：只替那一次拨号，解析授权的纯函数照旧。
vi.mock("@/lib/skillCatalog", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/skillCatalog")>()),
  fetchSkillCatalog: vi.fn(),
}));

const mockedApi = vi.mocked(api);
const mockedSkillCatalog = vi.mocked(fetchSkillCatalog);
const mockedStartChannel = vi.mocked(accountChannel.startAccountChannel);

/**
 * server 组织面（任务 9，规格 2026-08-18「server 端的组织管理面」）：与桌面端
 * 同形的索引 + 详情，只是外壳换成 server 自己的 SideNav；浏览器仅凭自身就能建改删
 * 部门 / Agent，成员的「执行」栏与部门「成员默认引擎」（规格 2026-11-25）用共享组件。
 */
const chart: OrgChartResponse = {
  departments: [
    {
      sync_id: "dept-eng",
      name: "Engineering",
      sort_order: 0,
      inherited_engine: {
        sync_id: "p-claude",
        name: "Claude work",
        runtime: "claudecode",
      },
    },
    {
      sync_id: "dept-empty",
      name: "Empty Dept",
      sort_order: 1,
      inherited_engine: {
        sync_id: "p-claude",
        name: "Claude work",
        runtime: "claudecode",
      },
    },
  ],
  agents: [
    {
      sync_id: "agent-ceo",
      name: "CEO Agent",
      system_badge: "DEFAULT",
      sort_order: 0,
      engine: { exec_constraint: { mode: "any" } },
      effective_engine: { sync_id: "", name: "", runtime: "" },
      engine_source: "",
      inherited_engine: {
        sync_id: "p-claude",
        name: "Claude work",
        runtime: "claudecode",
      },
      engine_follows: true,
    },
    {
      sync_id: "agent-alice",
      name: "Alice",
      department_sync_id: "dept-eng",
      avatar_color: "agent-3",
      sort_order: 0,
      prompt_json: JSON.stringify(["You are Alice"]),
      tools_json: JSON.stringify([{ key: "org", enabled: true }]),
      engine: {
        engine_profile_sync_id: "p-claude",
        exec_constraint: { mode: "any" },
        skill_grants_runtime: "claudecode",
        skill_grants_json: JSON.stringify([{ id: "skill-1", enabled: true }]),
      },
      effective_engine: {
        sync_id: "p-claude",
        name: "Claude work",
        runtime: "claudecode",
      },
      engine_source: "member",
      inherited_engine: {
        sync_id: "p-codex",
        name: "Codex work",
        runtime: "codex",
      },
      engine_follows: false,
    },
  ],
};
// 部门默认（Engineering → Codex work）：Alice 改成「跟随」会落到它。
chart.departments[0].default_engine_profile_sync_id = "p-codex";

const engineProfiles = [
  {
    sync_id: "p-claude",
    name: "Claude work",
    type: "claudecode",
    provider_key: "",
    model_key: "",
    reasoning_effort: "",
    account_default: true,
    agent_count: 1,
  },
  {
    sync_id: "p-codex",
    name: "Codex work",
    type: "codex",
    provider_key: "",
    model_key: "",
    reasoning_effort: "high",
    account_default: false,
    agent_count: 0,
  },
];

/** Agent 名单（runnable 给「待配置」）：CEO 一份配置都解析不到，Alice 能跑。 */
const roster = [
  {
    sync_id: "agent-ceo",
    name: "CEO Agent",
    engine: { sync_id: "", name: "", runtime: "" },
    engine_follows: true,
    runnable: false,
  },
  {
    sync_id: "agent-alice",
    name: "Alice",
    engine: { sync_id: "p-claude", name: "Claude work", runtime: "claudecode" },
    engine_follows: false,
    runnable: true,
  },
];

const devicePrefs = [
  {
    device_id: 2,
    fingerprint: "fp-box",
    name: "Build box",
    kind: "agentred",
    labels: ["gpu"],
  },
  {
    device_id: 3,
    fingerprint: "fp-mac",
    name: "Mac",
    kind: "desktop",
    labels: [],
  },
];

const noReason = {
  code: "",
  last_seen: 0,
  runtime: "",
  labels: [],
  project: "",
  provider: "",
  engine: "",
};

/** 派发计划（不带项目）：Build box 能跑，Mac 离线。 */
const alicePlan = {
  agent_sync_id: "agent-alice",
  found: true,
  chosen_by: "account_order",
  engine: { sync_id: "p-claude", name: "Claude work", runtime: "claudecode" },
  devices: [
    {
      device_id: 2,
      device_fingerprint: "fp-box",
      device_name: "Build box",
      kind: "agentred",
      eligible: true,
      chosen: true,
      reason: noReason,
    },
    {
      device_id: 3,
      device_fingerprint: "fp-mac",
      device_name: "Mac",
      kind: "desktop",
      eligible: false,
      chosen: false,
      reason: { ...noReason, code: "offline", last_seen: 0 },
    },
  ],
  chosen: null,
  projects: [],
};

/** 组织面旁路的几份读：引擎配置、供应商、名单、设备顺序、派发计划。不认的回 undefined。 */
function sideApi(path: string): unknown {
  if (path === "/v1/engine/profiles") return { profiles: engineProfiles };
  if (path === "/v1/engine/providers") return { providers: [] };
  if (path === "/v1/workspace/agents") return { agents: roster };
  if (path === "/v1/workspace/plugins") return { plugins: [] };
  if (path === "/v1/workspace/plugin-sources") return { plugin_sources: [] };
  if (path === "/v1/devices" || path === "/v1/devices/facts")
    return { devices: [] };
  if (path === "/v1/engine/device-prefs") return { devices: devicePrefs };
  if (path.startsWith("/v1/workspace/dispatch-target?")) return alicePlan;
  return undefined;
}

function mockOrgApi(
  served: OrgChartResponse = chart,
  side: Record<string, unknown> = {},
) {
  mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
    if (path in side) return side[path];
    if (path === "/v1/workspace/org" && (!init || init.method === undefined))
      return served;
    const fallback = sideApi(path);
    if (fallback !== undefined) return fallback;
    if (init?.method === "POST") {
      return { sync_id: "new-sync-id", version: 1 };
    }
    throw new Error(`unexpected request: ${path}`);
  });
}

/** Alice 那一行的选择按钮：CEO 与 Alice 都有 org-row-select-*，按名字定位到具体那一行。 */
async function selectAlice() {
  // 「Alice」也出现在部门行的负责人皇冠后面，取索引行里的那一处。
  const nameNode = (await screen.findAllByText("Alice")).find((n) =>
    n.closest('[data-slot="org-index-row"]'),
  )!;
  const row = nameNode.closest('[data-slot="org-index-row"]') as HTMLElement;
  fireEvent.click(within(row).getByTestId(/^org-row-select-/));
}

/**
 * 选中哪一行写在地址里（Org.tsx：路由是选中态的真源，移动端下钻靠它让返回键有用），
 * 所以这里必须把那条路由摆上——只渲染 `<Org />` 的话 `useParams` 永远是空，任何
 * 「点一行然后看详情」的用例都选不中。路由形状与 App.tsx 逐字一致（可选段，一条）。
 */
/** 离开组织页的落点：把地址原样印出来，断言跳到了哪。 */
function LocationProbe() {
  const location = useLocation();
  return (
    <p data-testid="location">{`${location.pathname}${location.search}`}</p>
  );
}

function renderOrg() {
  return render(
    <MemoryRouter initialEntries={["/org"]}>
      <ThemeProvider>
        <Routes>
          <Route path="/org/:kind?/:syncId?" element={<Org />} />
          <Route path="/settings" element={<LocationProbe />} />
          <Route path="/devices" element={<LocationProbe />} />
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
  agentRoster.invalidate();
  mockedSkillCatalog.mockReset();
  mockedSkillCatalog.mockResolvedValue({
    packs: [
      {
        id: "skill-1",
        name: "Skill One",
        installed: true,
        globallyEnabled: false,
        enabled: true,
        skills: [],
      },
    ],
    discovery: "ok",
  } as never);
  mockOrgApi();
});

describe("组织页的非稳态", () => {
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

  it("深链接首屏：详情列摆骨架，不先画一次「没选中任何一行」", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/workspace/org") return new Promise(() => {});
      const side = sideApi(path);
      if (side !== undefined) return side;
      throw new Error(`unexpected request: ${path}`);
    });
    renderOrgAt("/org/agent/alice-sync");

    // 这条路径就是为深链接设计的，而 chart 还没到时详情列照样走到最后一档：
    // 「没选中任何一行，来新建吧」——一句在此刻确定为假的话。
    const holder = await screen.findByTestId("org-detail-loading");
    expect(holder.getAttribute("aria-busy")).toBe("true");
    expect(screen.queryByTestId("org-detail-empty")).toBeNull();
  });

  it("拉取失败：说没能加载并给重试，不伪装成「还没有任何部门」", async () => {
    let calls = 0;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (
        path === "/v1/workspace/org" &&
        (!init || init.method === undefined)
      ) {
        calls += 1;
        if (calls === 1) throw new Error("org unavailable");
        return chart;
      }
      const side = sideApi(path);
      if (side !== undefined) return side;
      throw new Error(`unexpected request: ${path}`);
    });
    renderOrgAt("/org");

    // 空的 models 画出来就是「还没有任何部门 / 新建一个部门开始」——用户可能据此
    // 去建一个已经存在的部门。
    const failed = await screen.findByTestId("org-index-failed");
    expect(screen.queryByTestId("org-index-empty-departments")).toBeNull();

    fireEvent.click(within(failed).getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Alice")).toBeTruthy();
    expect(calls).toBe(2);
  });
});

describe("组织索引：与桌面端同形（共享组件搭成）", () => {
  it("空部门照常摆组头，即使一个 Agent 都没有（决策 13）", async () => {
    renderOrg();
    await screen.findByText("Empty Dept");
    const header = screen
      .getByText("Empty Dept")
      .closest('[data-slot="org-group-header"]');
    expect(header).toBeTruthy();
  });

  // 决策 12「筛选不常驻占位」：顶栏只有搜索框与**一个**筛选入口，两维筛选都收在
  // 它里面。规格明确否决了「常驻两个下拉」，两端同形，这里与桌面端同一条判据。
  it("顶栏只有搜索框与一个筛选入口：两维不各占一个常驻下拉", async () => {
    renderOrg();
    await screen.findByText("Alice");

    expect(screen.getByTestId("org-filter-entry")).toBeTruthy();
    expect(screen.queryByTestId("org-filter-backend")).toBeNull();
    expect(screen.queryByTestId("org-filter-reportsTo")).toBeNull();

    fireEvent.keyDown(screen.getByTestId("org-filter-entry"), {
      key: "Enter",
    });
    expect(await screen.findByText("Filter by engine profile")).toBeTruthy();
    expect(screen.getByText("Filter by reports-to")).toBeTruthy();
  });

  // A5：不能对话的 Agent 行带待配置点，可读名带原因；筛选里的「待配置」只留这些。
  it("此刻没有设备能跑的 Agent 行有待配置点且可读名带原因，能跑的没有", async () => {
    renderOrg();
    const ceoRow = (await screen.findByText("CEO Agent")).closest(
      '[data-slot="org-index-row"]',
    ) as HTMLElement;
    const aliceRow = screen
      .getByText("Alice")
      .closest('[data-slot="org-index-row"]') as HTMLElement;

    expect(ceoRow.querySelector("[data-gap-dot]")).toBeTruthy();
    expect(
      within(ceoRow).getByRole("button", {
        name: "CEO Agent, No engine profile yet",
      }),
    ).toBeTruthy();
    expect(aliceRow.querySelector("[data-gap-dot]")).toBeNull();
    expect(
      within(aliceRow).queryByRole("button", { name: /^Alice, / }),
    ).toBeNull();
  });

  it("筛选「待配置」只显示缺口 Agent，chip 能清掉", async () => {
    renderOrg();
    await screen.findByText("Alice");
    fireEvent.keyDown(screen.getByTestId("org-filter-entry"), {
      key: "Enter",
    });
    fireEvent.click(await screen.findByTestId("org-filter-setup-option-1"));

    expect(screen.queryByText("Alice")).toBeNull();
    expect(screen.getByText("CEO Agent")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Clear Needs setup" }));
    expect(await screen.findByText("Alice")).toBeTruthy();
  });

  it("行是共享包的 OrgAgentRow（data-slot 能证明不是宿主自己重造的一份）", async () => {
    renderOrg();
    const aliceText = await screen.findByText("Alice");
    const row = aliceText.closest('[data-slot="org-index-row"]');
    expect(row).toBeTruthy();
    expect(row?.getAttribute("data-agent-id")).toBeTruthy();
  });

  it("系统 Agent 置顶，不挂在任何部门组头下", async () => {
    renderOrg();
    await screen.findByText("CEO Agent");
    const ceoRow = screen
      .getByText("CEO Agent")
      .closest('[data-slot="org-index-row"]');
    expect(ceoRow).toBeTruthy();
  });

  // 层级线索（桌面端 243ead0e）：索引里唯一的层级是「部门套部门」，部门里的行必须
  // 缩在自己的组头下一级 —— 与组头同级的话两者挤在同一条左缘，读不出归属。缩进量
  // 与竖线都在共享包里，宿主要负责的只有「传对 indent」这一件，所以钉在这里。
  it("部门里的行缩在组头下一级，不属于任何部门的行不缩", async () => {
    renderOrg();
    await screen.findByText("Alice");

    const aliceRow = screen
      .getByText("Alice")
      .closest('[data-slot="org-index-row"]');
    expect(aliceRow?.getAttribute("data-indent")).toBe("1");

    const ceoRow = screen
      .getByText("CEO Agent")
      .closest('[data-slot="org-index-row"]');
    expect(ceoRow?.getAttribute("data-indent")).toBe("0");
  });
});

/**
 * 预设头像（共享包 bf46e288，规格 2026-11-02「预置头像」）：`avatar_icon` / 部门
 * `icon` 里存的是 `preset:<组>-<名字>`。宿主只负责把持久化的 key 原样递下去 ——
 * 认 key、找素材、整格画图都在共享包里，所以这里钉的是「同一份数据两端画成同一张
 * 图」：索引行的 Agent 与归属那一格的部门记号都要换成预设图，而不是首字母。
 */
describe("预设头像：存 preset key 就画预设图", () => {
  const presetChart: OrgChartResponse = {
    departments: [
      {
        sync_id: "dept-dev",
        name: "Dev Team",
        icon: "preset:team-dev",
        sort_order: 0,
        inherited_engine: { sync_id: "", name: "", runtime: "" },
      },
    ],
    agents: [
      {
        sync_id: "agent-arch",
        name: "Architect",
        department_sync_id: "dept-dev",
        avatar_icon: "preset:agent-architect",
        sort_order: 0,
        engine: { exec_constraint: { mode: "any" } },
        effective_engine: { sync_id: "", name: "", runtime: "" },
        engine_source: "",
        inherited_engine: { sync_id: "", name: "", runtime: "" },
        engine_follows: true,
      },
    ],
  };

  beforeEach(() => {
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/workspace/org" && (!init || init.method === undefined))
        return presetChart;
      const side = sideApi(path);
      if (side !== undefined) return side;
      if (init?.method === "POST") return { sync_id: "new", version: 1 };
      throw new Error(`unexpected request: ${path}`);
    });
  });

  it("Given 部门存了预设，Then 详情头部的记号按钮画 team-dev，不画另一枚首字方块", async () => {
    renderOrg();
    const node = await screen.findByText("Dev Team");
    const row = node.closest('[data-slot="org-group-header"]') as HTMLElement;
    fireEvent.click(within(row).getByTestId(/^org-group-select-/));
    const header = screen.getByTestId("org-detail-header");
    const trigger = within(header).getByRole("button", { name: "Change icon" });
    expect(trigger.querySelector("img")?.getAttribute("src")).toContain(
      "team-dev",
    );
    expect(within(header).getAllByRole("img")).toHaveLength(1);
  });

  it("索引行画 agent-architect，归属那一格的部门记号画 team-dev", async () => {
    renderOrg();
    const row = (await screen.findByText("Architect")).closest(
      '[data-slot="org-index-row"]',
    ) as HTMLElement;
    expect(row.querySelector("img")?.getAttribute("src")).toContain(
      "agent-architect",
    );

    fireEvent.click(within(row).getByTestId(/^org-row-select-/));

    const placement = await screen.findByRole("combobox", {
      name: "Placement",
    });
    expect(placement.querySelector("img")?.getAttribute("src")).toContain(
      "team-dev",
    );
  });
});

/**
 * 筛空了的那一块（会话索引同一条：`session-index.test.tsx`「空态与失败的出路」）。
 *
 * 此前它是整栏垂直居中的两行：「未找到 Agent」+ 一行 mono 小字「命中条件：foo ·
 * 后端：Claude Code」。三处不对——「命中」说的是**没有命中**；那排条件在正上方的
 * 搜索框与 chip 里逐字重复了一遍；而同一个面板里「还没有任何部门」用的却是顶端的
 * 虚线卡片，同一个信息层级两种形。
 *
 * 改成与会话索引同一句式：标题说什么空了，正文说**外面还有多少**（读者据此知道东西
 * 还在），一条回程按钮。
 */
describe("组织索引：筛到一个都不剩时的那一块", () => {
  it("说没有匹配 + 组织里一共几个 Agent，不复述正上方就有的条件", async () => {
    renderOrg();
    await screen.findByText("Alice");

    fireEvent.change(screen.getByRole("searchbox", { name: "Search agents" }), {
      target: { value: "zzz" },
    });

    const empty = await screen.findByTestId("org-index-no-match");
    expect(empty.textContent).toContain("No agents match");
    // fixture 里是 CEO Agent + Alice。
    expect(empty.textContent).toContain("2");
    expect(empty.textContent).not.toContain("zzz");
  });

  it("「清除筛选」把行放回来", async () => {
    renderOrg();
    await screen.findByText("Alice");

    fireEvent.change(screen.getByRole("searchbox", { name: "Search agents" }), {
      target: { value: "zzz" },
    });
    await screen.findByTestId("org-index-no-match");

    fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));

    expect(await screen.findByText("Alice")).toBeTruthy();
    expect(screen.queryByTestId("org-index-no-match")).toBeNull();
  });
});

/**
 * 索引收敛（规格 2026-08-18「组织索引收敛」+ 共享包 commit 9e015b13）：行尾那枚
 * 机器名徽标、「无目标」、组头的收放与右侧动作，全部由宿主喂进共享包的呈现件。
 */
describe("索引收敛：行尾徽标、收放、一行工具条、组头动作", () => {
  /** 某个部门名对应的组头元素。 */
  async function groupHeaderOf(name: string) {
    const label = await screen.findByText(name);
    return label.closest('[data-slot="org-group-header"]') as HTMLElement;
  }

  it("行尾写成员生效的引擎配置名（规格 2026-11-25「组织索引」）", async () => {
    renderOrg();
    const aliceRow = (await screen.findByText("Alice")).closest(
      '[data-slot="org-index-row"]',
    ) as HTMLElement;
    expect(within(aliceRow).getByText("Claude work")).toBeTruthy();
  });

  it("一份引擎配置都解析不到的 Agent，行尾不写任何名字", async () => {
    renderOrg();
    const ceoRow = (await screen.findByText("CEO Agent")).closest(
      '[data-slot="org-index-row"]',
    ) as HTMLElement;
    expect(within(ceoRow).queryByText("Claude work")).toBeNull();
    expect(within(ceoRow).queryByText("No target")).toBeNull();
  });

  it("「按引擎配置」筛选只留生效配置是它的成员", async () => {
    renderOrg();
    await screen.findByText("Alice");
    fireEvent.keyDown(screen.getByTestId("org-filter-entry"), {
      key: "Enter",
    });
    fireEvent.click(await screen.findByText("Codex work"));

    await waitFor(() => expect(screen.queryByText("Alice")).toBeNull());
    expect(
      screen.getByRole("button", { name: /Clear Engine profile: Codex work/ }),
    ).toBeTruthy();
  });

  it("组头能收放，收起后这个组的行不渲染", async () => {
    renderOrg();
    const header = await groupHeaderOf("Engineering");
    expect(screen.getByText("Alice")).toBeTruthy();

    const toggle = within(header).getByTestId(/^org-group-toggle-/);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    fireEvent.click(toggle);

    expect(screen.queryByText("Alice")).toBeNull();
    expect(toggle.getAttribute("aria-expanded")).toBe("false");

    fireEvent.click(toggle);
    expect(screen.getByText("Alice")).toBeTruthy();
  });

  it("工具条收成一行：搜索框与筛选入口同排，且不再有常驻的「新建部门」", async () => {
    renderOrg();
    await screen.findByText("Alice");

    const toolbar = screen.getByTestId("org-index-toolbar");
    // 未筛选时只有那一行（命中后才会多出一行 chips，见 org-index-chips）。
    expect(toolbar.children.length).toBe(1);
    const row = toolbar.children[0] as HTMLElement;
    expect(within(row).getByLabelText("Search agents")).toBeTruthy();
    expect(within(row).getByTestId("org-filter-entry")).toBeTruthy();

    expect(
      within(toolbar).queryByRole("button", { name: "New department" }),
    ).toBeNull();
  });

  it("组头的 ＋ 建的 Agent 直接落在这个部门里", async () => {
    renderOrg();
    const header = await groupHeaderOf("Engineering");

    fireEvent.click(within(header).getByTestId(/^org-group-add-agent-/));
    fireEvent.change(screen.getByLabelText("Name"), {
      target: { value: "Bob" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create" }));

    await waitFor(() =>
      expect(mockedApi).toHaveBeenCalledWith(
        "/v1/workspace/org/agents",
        expect.objectContaining({ method: "POST" }),
      ),
    );
    const call = mockedApi.mock.calls.find(
      (c) => c[0] === "/v1/workspace/org/agents",
    )!;
    expect(JSON.parse((call[1] as RequestInit).body as string)).toEqual({
      name: "Bob",
      department_sync_id: "dept-eng",
    });
  });

  it("新建对话框里的部门也是 Select，改一下就跟着改所属", async () => {
    renderOrg();
    const header = await groupHeaderOf("Engineering");

    fireEvent.click(within(header).getByTestId(/^org-group-add-agent-/));
    fireEvent.change(screen.getByLabelText("Name"), {
      target: { value: "Bob" },
    });
    // 原生 <select> 在这一步就露馅：option 一直摆在 DOM 里，点了也不改值。
    fireEvent.click(screen.getByRole("combobox", { name: "Department" }));
    fireEvent.click(await screen.findByRole("option", { name: "Empty Dept" }));
    fireEvent.click(screen.getByRole("button", { name: "Create" }));

    await waitFor(() =>
      expect(mockedApi).toHaveBeenCalledWith(
        "/v1/workspace/org/agents",
        expect.objectContaining({
          method: "POST",
          body: JSON.stringify({
            name: "Bob",
            department_sync_id: "dept-empty",
          }),
        }),
      ),
    );
  });

  it("组头的 ⋮ 建的部门挂在这个部门下（parent_sync_id 指向它）", async () => {
    renderOrg();
    const header = await groupHeaderOf("Engineering");

    fireEvent.keyDown(within(header).getByTestId(/^org-group-more-/), {
      key: "Enter",
    });
    fireEvent.click(
      await screen.findByRole("menuitem", { name: "New department" }),
    );
    fireEvent.change(screen.getByLabelText("Name"), {
      target: { value: "Platform" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create" }));

    await waitFor(() =>
      expect(mockedApi).toHaveBeenCalledWith(
        "/v1/workspace/org/departments",
        expect.objectContaining({ method: "POST" }),
      ),
    );
    const call = mockedApi.mock.calls.find(
      (c) => c[0] === "/v1/workspace/org/departments",
    )!;
    expect(JSON.parse((call[1] as RequestInit).body as string)).toEqual({
      name: "Platform",
      parent_sync_id: "dept-eng",
    });
  });
});

describe.each([
  {
    kind: "agent",
    label: "Alice",
    syncId: "agent-alice",
    trigger: "Change avatar",
    iconKey: "avatar_icon",
    colorKey: "avatar_color",
    preset: "Architect",
    presetKey: "preset:agent-architect",
  },
  {
    kind: "department",
    label: "Engineering",
    syncId: "dept-eng",
    trigger: "Change icon",
    iconKey: "icon",
    colorKey: "accent_color",
    preset: "Engineering",
    presetKey: "preset:team-dev",
  },
])(
  "$kind 详情的共享身份区",
  ({ kind, label, syncId, trigger, iconKey, colorKey, preset, presetKey }) => {
    async function openDetail() {
      renderOrg();
      const node = await screen.findByText(label);
      const row = node.closest(
        kind === "agent"
          ? '[data-slot="org-index-row"]'
          : '[data-slot="org-group-header"]',
      ) as HTMLElement;
      fireEvent.click(
        within(row).getByTestId(
          kind === "agent" ? /^org-row-select-/ : /^org-group-select-/,
        ),
      );
      return screen.getByTestId("org-detail-header");
    }

    function updates() {
      return mockedApi.mock.calls
        .filter(
          ([path]) =>
            path ===
            `/v1/workspace/org/${kind === "agent" ? "agents" : "departments"}/update`,
        )
        .map(([, init]) => JSON.parse(init!.body as string));
    }

    it("Given 已选详情，Then 头部只有一份可编辑身份，正文没有另铺的名称、描述、色板或图标", async () => {
      const header = await openDetail();
      const col = screen.getByTestId("org-detail-col");
      expect(
        within(header).getAllByRole("textbox", { name: "Name" }),
      ).toHaveLength(1);
      expect(
        within(header).getAllByRole("textbox", { name: "Description" }),
      ).toHaveLength(1);
      expect(
        within(col).getAllByRole("textbox", { name: "Name" }),
      ).toHaveLength(1);
      expect(
        within(col).getAllByRole("textbox", { name: "Description" }),
      ).toHaveLength(1);
      expect(
        within(header).getAllByRole("button", { name: trigger }),
      ).toHaveLength(1);
      expect(within(col).queryByRole("radiogroup")).toBeNull();
      expect(within(col).queryByRole("group", { name: "Color" })).toBeNull();
      fireEvent.click(within(header).getByRole("button", { name: trigger }));
      expect(screen.queryByRole("tab", { name: "Image" })).toBeNull();
      expect(screen.queryByRole("button", { name: /upload/i })).toBeNull();
    });

    it("保存状态与失败重试保留在名称和描述之间，不占身份区右侧的动作位", async () => {
      let fail = true;
      mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
        if (path === "/v1/workspace/org" && !init?.method) return chart;
        const side = sideApi(path);
        if (side !== undefined) return side;
        if (path.endsWith("/update")) {
          if (fail) throw new ApiError(1001, "name already taken", 400);
          return { sync_id: syncId, version: 2 };
        }
        throw new Error(`unexpected request: ${path}`);
      });
      const header = await openDetail();
      const name = within(header).getByRole("textbox", { name: "Name" });
      const description = within(header).getByRole("textbox", {
        name: "Description",
      });
      const expectInMeta = (status: HTMLElement) => {
        expect(
          name.compareDocumentPosition(status) &
            Node.DOCUMENT_POSITION_FOLLOWING,
        ).toBeTruthy();
        expect(
          status.compareDocumentPosition(description) &
            Node.DOCUMENT_POSITION_FOLLOWING,
        ).toBeTruthy();
      };
      fireEvent.change(name, { target: { value: "Changed name" } });
      fireEvent.blur(name);
      const status = await screen.findByTestId("org-detail-save-status");
      await waitFor(() => expect(status.textContent).toContain("Save failed"));
      expectInMeta(status);
      expect(within(status).getByText("name already taken")).toBeTruthy();
      fail = false;
      fireEvent.click(within(status).getByRole("button", { name: "Retry" }));
      await waitFor(() =>
        expect(status.textContent).toContain("Saved · just now"),
      );
      expectInMeta(status);
      expect(updates()).toEqual([
        { sync_id: syncId, name: "Changed name" },
        { sync_id: syncId, name: "Changed name" },
      ]);
    });

    it.each(["Name", "Description"])(
      "Given %s 未改则失焦不发请求，When 改动后失焦，Then 只提交这个键",
      async (field) => {
        await openDetail();
        const input = screen.getByRole("textbox", { name: field });
        fireEvent.blur(input);
        expect(updates()).toEqual([]);
        fireEvent.change(input, { target: { value: "Changed value" } });
        expect(updates()).toEqual([]);
        fireEvent.blur(input);
        await waitFor(() =>
          expect(updates()).toEqual([
            { sync_id: syncId, [field.toLowerCase()]: "Changed value" },
          ]),
        );
      },
    );

    it("空白名称失焦恢复已有名称，不写入空身份", async () => {
      const header = await openDetail();
      const name = within(header).getByLabelText("Name");
      fireEvent.change(name, { target: { value: "   " } });
      fireEvent.blur(name);
      expect(name).toHaveProperty("value", label);
      expect(updates()).toEqual([]);
    });

    it("未编辑的身份跟随刷新，不在失焦时写回旧名称", async () => {
      const header = await openDetail();
      const previous = mockedApi.getMockImplementation()!;
      mockedApi.mockImplementation(async (path, init) => {
        if (path === "/v1/workspace/org") {
          const rename = <T extends { sync_id: string }>(row: T) =>
            row.sync_id === syncId ? { ...row, name: "Renamed" } : row;
          return {
            agents: chart.agents.map(rename),
            departments: chart.departments.map(rename),
          };
        }
        return previous(path, init);
      });
      await act(async () =>
        mockedStartChannel.mock.calls[0][0].onRefresh(null),
      );
      const name = within(header).getByLabelText("Name");
      fireEvent.blur(name);
      expect(updates()).toEqual([]);
      expect(name).toHaveProperty("value", "Renamed");
    });

    it("刷新后的记号使用服务端值，失败的选择不伪装成已保存", async () => {
      const header = await openDetail();
      const previous = mockedApi.getMockImplementation()!;
      mockedApi.mockImplementation(async (path, init) => {
        if (path === "/v1/workspace/org") {
          const change = <T extends { sync_id: string }>(row: T) =>
            row.sync_id === syncId
              ? { ...row, [iconKey]: presetKey, [colorKey]: agentColorOrder[4] }
              : row;
          return {
            agents: chart.agents.map(change),
            departments: chart.departments.map(change),
          };
        }
        if (path.endsWith("/update")) throw new Error("write rejected");
        return previous(path, init);
      });
      await act(async () =>
        mockedStartChannel.mock.calls[0][0].onRefresh(null),
      );
      const mark = within(header).getByRole("img", { name: label });
      expect(mark.querySelector("img")).not.toBeNull();
      fireEvent.click(within(header).getByRole("button", { name: trigger }));
      fireEvent.click(screen.getByRole("tab", { name: "Presets" }));
      fireEvent.click(screen.getByRole("button", { name: "Clear preset" }));
      await waitFor(() =>
        expect(within(header).getByText("write rejected")).toBeTruthy(),
      );
      expect(mark.querySelector("img")).not.toBeNull();
    });

    it("写入后的刷新不能被在途的旧快照覆盖", async () => {
      const header = await openDetail();
      const previous = mockedApi.getMockImplementation()!;
      let release!: () => void;
      let stale = true;
      mockedApi.mockImplementation(async (path, init) => {
        if (path === "/v1/workspace/org") {
          if (stale) {
            stale = false;
            return new Promise((resolve) => {
              release = () => resolve(chart);
            });
          }
          const rename = <T extends { sync_id: string }>(row: T) =>
            row.sync_id === syncId ? { ...row, name: "New name" } : row;
          return {
            agents: chart.agents.map(rename),
            departments: chart.departments.map(rename),
          };
        }
        return previous(path, init);
      });
      act(() => mockedStartChannel.mock.calls[0][0].onRefresh(null));
      const name = within(header).getByLabelText("Name");
      fireEvent.change(name, { target: { value: "New name" } });
      fireEvent.blur(name);
      await within(header).findByText("Saved · just now");
      await act(async () => release());
      expect(name).toHaveProperty("value", "New name");
    });

    function deferFirstUpdate() {
      let reject!: (error: Error) => void;
      const previous = mockedApi.getMockImplementation()!;
      let first = true;
      mockedApi.mockImplementation((path, init) => {
        if (first && path.endsWith("/update")) {
          first = false;
          return new Promise((_, fail) => {
            reject = fail;
          });
        }
        return previous(path, init);
      });
      return () => reject(new Error("duplicate name"));
    }

    it("有在途名称时重复失焦不重写，改回原名仍然提交", async () => {
      const fail = deferFirstUpdate();
      const header = await openDetail();
      const name = within(header).getByLabelText("Name");
      fireEvent.change(name, { target: { value: "Duplicate" } });
      fireEvent.blur(name);
      fireEvent.blur(name);
      fireEvent.change(name, { target: { value: label } });
      fireEvent.blur(name);
      await waitFor(() => expect(updates()).toHaveLength(1));
      await act(async () => fail());
      expect(updates()).toEqual([
        { sync_id: syncId, name: "Duplicate" },
        { sync_id: syncId, name: label },
      ]);
    });

    it("关闭重开同一详情，新名称仍然排在旧写入之后", async () => {
      const fail = deferFirstUpdate();
      let header = await openDetail();
      fireEvent.change(within(header).getByLabelText("Name"), {
        target: { value: "First" },
      });
      fireEvent.blur(within(header).getByLabelText("Name"));
      fireEvent.click(within(header).getByRole("button", { name: "Close" }));
      const row = screen
        .getByText(label)
        .closest(
          kind === "agent"
            ? '[data-slot="org-index-row"]'
            : '[data-slot="org-group-header"]',
        ) as HTMLElement;
      fireEvent.click(
        within(row).getByTestId(
          kind === "agent" ? /^org-row-select-/ : /^org-group-select-/,
        ),
      );
      header = screen.getByTestId("org-detail-header");
      fireEvent.change(within(header).getByLabelText("Name"), {
        target: { value: "Second" },
      });
      fireEvent.blur(within(header).getByLabelText("Name"));
      await waitFor(() => expect(updates()).toHaveLength(1));
      await act(async () => fail());
      expect(updates()).toEqual([
        { sync_id: syncId, name: "First" },
        { sync_id: syncId, name: "Second" },
      ]);
      expect(screen.getByRole("alert").textContent).toContain("duplicate name");
      fireEvent.change(within(header).getByLabelText("Name"), {
        target: { value: "Corrected" },
      });
      fireEvent.blur(within(header).getByLabelText("Name"));
      await within(header).findByText("Saved · just now");
      expect(screen.queryByRole("alert")).toBeNull();
    });

    it("名称提交期间选颜色不抢写，颜色成功也不会吞掉名称错误与重试", async () => {
      const fail = deferFirstUpdate();
      const header = await openDetail();
      const name = within(header).getByLabelText("Name");
      fireEvent.change(name, { target: { value: "Duplicate" } });
      fireEvent.blur(name);
      fireEvent.click(within(header).getByRole("button", { name: trigger }));
      fireEvent.click(
        within(screen.getByRole("group", { name: "Color" })).getByRole(
          "button",
          { name: agentColorOrder[4] },
        ),
      );
      await act(async () => {});
      const rename = { sync_id: syncId, name: "Duplicate" };
      expect(updates()).toEqual([rename]);
      await act(async () => fail());
      expect(updates()).toEqual([
        rename,
        { sync_id: syncId, [colorKey]: agentColorOrder[4] },
      ]);
      expect(within(header).getByText("duplicate name")).toBeTruthy();
      fireEvent.click(
        within(header).getByRole("button", { name: "Retry", hidden: true }),
      );
      await waitFor(() => expect(updates()).toHaveLength(3));
      expect(updates()[2]).toEqual(rename);
    });

    it("关闭详情后字段写入失败，错误仍在页面上", async () => {
      const fail = deferFirstUpdate();
      const header = await openDetail();
      const name = within(header).getByLabelText("Name");
      fireEvent.change(name, { target: { value: "Duplicate" } });
      fireEvent.blur(name);
      fireEvent.click(within(header).getByRole("button", { name: "Close" }));
      await waitFor(() => expect(updates()).toHaveLength(1));
      await act(async () => fail());
      expect(screen.getByRole("alert").textContent).toContain("duplicate name");
    });

    it("When 选择预设，Then 立即只提交记号键", async () => {
      const header = await openDetail();
      fireEvent.click(within(header).getByRole("button", { name: trigger }));
      fireEvent.click(screen.getByRole("tab", { name: "Presets" }));
      fireEvent.click(screen.getByRole("radio", { name: preset }));
      await waitFor(() =>
        expect(updates()).toEqual([{ sync_id: syncId, [iconKey]: presetKey }]),
      );
    });

    it("When 选择颜色，Then 立即只提交颜色键", async () => {
      const header = await openDetail();
      fireEvent.click(within(header).getByRole("button", { name: trigger }));
      const palette = screen.getByRole("group", { name: "Color" });
      expect(within(palette).getAllByRole("button")).toHaveLength(
        agentColorOrder.length,
      );
      fireEvent.click(
        within(palette).getByRole("button", { name: agentColorOrder[2] }),
      );
      await waitFor(() =>
        expect(updates()).toEqual([
          { sync_id: syncId, [colorKey]: agentColorOrder[2] },
        ]),
      );
    });

    it.each([
      ["Presets", "Clear preset"],
      ["Icons", "Clear icon"],
    ])("When 在 %s 档取消记号，Then 只提交空字符串", async (mode, clear) => {
      const header = await openDetail();
      fireEvent.click(within(header).getByRole("button", { name: trigger }));
      fireEvent.click(screen.getByRole("tab", { name: mode }));
      fireEvent.click(screen.getByRole("button", { name: clear }));
      await waitFor(() =>
        expect(updates()).toEqual([{ sync_id: syncId, [iconKey]: "" }]),
      );
    });
  },
);

describe("部门详情：图标与强调色是挑出来的，不是打出来的", () => {
  /** 选中「Engineering」这个部门，返回详情列。 */
  async function openEngineering() {
    renderOrg();
    const label = await screen.findByText("Engineering");
    const header = label.closest(
      '[data-slot="org-group-header"]',
    ) as HTMLElement;
    fireEvent.click(within(header).getByTestId(/^org-group-select-/));
    return screen.getByTestId("org-detail-col");
  }

  it("上级部门是共享包那颗 Select，挑一个只提交 parent_sync_id", async () => {
    const col = await openEngineering();

    // 原生 <select> 在这一步就露馅：option 一直摆在 DOM 里，点了也不改值。
    fireEvent.click(
      within(col).getByRole("combobox", { name: "Parent department" }),
    );
    fireEvent.click(await screen.findByRole("option", { name: "Empty Dept" }));

    await waitFor(() =>
      expect(mockedApi).toHaveBeenCalledWith(
        "/v1/workspace/org/departments/update",
        expect.objectContaining({
          method: "POST",
          body: JSON.stringify({
            sync_id: "dept-eng",
            parent_sync_id: "dept-empty",
          }),
        }),
      ),
    );
  });

  it("负责人同样是 Select，挑一个只提交 lead_agent_sync_id", async () => {
    const col = await openEngineering();

    fireEvent.click(within(col).getByRole("combobox", { name: "Lead" }));
    fireEvent.click(await screen.findByRole("option", { name: "Alice" }));

    await waitFor(() =>
      expect(mockedApi).toHaveBeenCalledWith(
        "/v1/workspace/org/departments/update",
        expect.objectContaining({
          method: "POST",
          body: JSON.stringify({
            sync_id: "dept-eng",
            lead_agent_sync_id: "agent-alice",
          }),
        }),
      ),
    );
  });

  it("Given 没有部门图标，Then 头部的可点击记号显示部门首字和强调色", async () => {
    const col = await openEngineering();
    const header = within(col).getByTestId("org-detail-header");
    const trigger = within(header).getByRole("button", { name: "Change icon" });
    const mark = within(trigger).getByRole("img", { name: "Engineering" });
    expect(mark.textContent).toBe("E");
    expect(mark.style.backgroundColor).toBe("var(--agent-1)");
  });

  it("挑一个图标只提交 icon 这一个键", async () => {
    const col = await openEngineering();
    fireEvent.click(within(col).getByRole("button", { name: "Change icon" }));
    fireEvent.click(screen.getByRole("tab", { name: "Icons" }));
    fireEvent.click(screen.getByRole("button", { name: "Launch" }));

    await waitFor(() =>
      expect(mockedApi).toHaveBeenCalledWith(
        "/v1/workspace/org/departments/update",
        expect.objectContaining({
          method: "POST",
          body: JSON.stringify({ sync_id: "dept-eng", icon: "rocket" }),
        }),
      ),
    );
  });

  it("Given 部门强调色已设置，Then 头部首字记号使用该颜色", async () => {
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/workspace/org" && !init?.method)
        return {
          ...chart,
          departments: chart.departments.map((d) => ({
            ...d,
            accent_color: "agent-5",
          })),
        };
      const side = sideApi(path);
      if (side !== undefined) return side;
      throw new Error(`unexpected request: ${path}`);
    });
    await openEngineering();
    const header = screen.getByTestId("org-detail-header");
    const mark = within(
      within(header).getByRole("button", { name: "Change icon" }),
    ).getByRole("img", { name: "Engineering" });
    expect(mark.style.backgroundColor).toBe("var(--agent-5)");
  });

  it("挑一个强调色只提交 accent_color 这一个键", async () => {
    const col = await openEngineering();
    fireEvent.click(within(col).getByRole("button", { name: "Change icon" }));
    fireEvent.click(screen.getByRole("button", { name: agentColorOrder[2] }));

    await waitFor(() =>
      expect(mockedApi).toHaveBeenCalledWith(
        "/v1/workspace/org/departments/update",
        expect.objectContaining({
          method: "POST",
          body: JSON.stringify({
            sync_id: "dept-eng",
            accent_color: agentColorOrder[2],
          }),
        }),
      ),
    );
  });
});

describe.each([
  {
    kind: "agent",
    trigger: "Change avatar",
    preset: "Architect",
    presetKey: "preset:agent-architect",
    iconKey: "avatar_icon",
    colorKey: "avatar_color",
    resource: "agents",
  },
  {
    kind: "department",
    trigger: "Change icon",
    preset: "Engineering",
    presetKey: "preset:team-dev",
    iconKey: "icon",
    colorKey: "accent_color",
    resource: "departments",
  },
])(
  "$kind 新建对话框的共享身份区",
  ({ kind, trigger, preset, presetKey, iconKey, colorKey, resource }) => {
    async function openCreate() {
      renderOrg();
      const label = await screen.findByText("Engineering");
      if (kind === "agent") {
        const header = label.closest(
          '[data-slot="org-group-header"]',
        ) as HTMLElement;
        fireEvent.click(within(header).getByTestId(/^org-group-add-agent-/));
      } else {
        fireEvent.click(
          within(screen.getByTestId("org-detail-col")).getByRole("button", {
            name: "New department",
          }),
        );
      }
      return screen.getByRole("dialog");
    }

    function creates() {
      return mockedApi.mock.calls.filter(
        ([path, init]) =>
          path === `/v1/workspace/org/${resource}` && init?.method === "POST",
      );
    }

    it("Given 空草稿，When 打开，Then 有名称、描述、默认记号且空名称不能创建", async () => {
      const dialog = await openCreate();
      expect(
        within(dialog).getByRole("textbox", { name: "Name" }),
      ).toBeTruthy();
      expect(
        within(dialog).getByRole("textbox", { name: "Description" }),
      ).toBeTruthy();
      expect(
        within(dialog).getByRole("button", { name: trigger }),
      ).toBeTruthy();
      fireEvent.change(within(dialog).getByLabelText("Name"), {
        target: { value: "   " },
      });
      expect(
        (
          within(dialog).getByRole("button", {
            name: "Create",
          }) as HTMLButtonElement
        ).disabled,
      ).toBe(true);
      expect(creates()).toHaveLength(0);
    });

    it("输入法确认名称候选不提前提交，普通回车提交最终草稿", async () => {
      const dialog = await openCreate();
      const name = within(dialog).getByLabelText("Name");
      fireEvent.change(name, { target: { value: "yan" } });
      fireEvent.keyDown(name, { key: "Enter", isComposing: true });
      expect(creates()).toHaveLength(0);
      fireEvent.change(name, { target: { value: "研发" } });
      fireEvent.keyDown(name, { key: "Enter" });
      await waitFor(() => expect(creates()).toHaveLength(1));
      expect(JSON.parse(creates()[0][1]!.body as string).name).toBe("研发");
    });

    it("取消后重开不带上次草稿；关窗后的创建失败在页面可见", async () => {
      const previous = mockedApi.getMockImplementation()!;
      mockedApi.mockImplementation(async (path, init) => {
        if (path === `/v1/workspace/org/${resource}` && init?.method === "POST")
          throw new Error("write rejected");
        return previous(path, init);
      });
      let dialog = await openCreate();
      fireEvent.change(within(dialog).getByLabelText("Name"), {
        target: { value: "Discard me" },
      });
      fireEvent.change(within(dialog).getByLabelText("Description"), {
        target: { value: "discarded description" },
      });
      fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
      fireEvent.click(
        within(screen.getByTestId("org-detail-col")).getByRole("button", {
          name: kind === "agent" ? "New agent" : "New department",
        }),
      );
      dialog = screen.getByRole("dialog");
      expect(within(dialog).getByLabelText("Name")).toHaveProperty("value", "");
      fireEvent.change(within(dialog).getByLabelText("Name"), {
        target: { value: "Fresh" },
      });
      fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
      expect(screen.queryByRole("dialog")).toBeNull();
      expect((await screen.findByRole("alert")).textContent).toBe(
        i18n.t("org.errors.generic"),
      );
      expect(JSON.parse(creates()[0][1]!.body as string)).toEqual({
        name: "Fresh",
      });
    });

    it("When 只填名称并创建，Then 请求保持旧形状且写入未完成时已关窗", async () => {
      let resolveWrite!: (value: unknown) => void;
      const previous = mockedApi.getMockImplementation()!;
      mockedApi.mockImplementation((path, init) => {
        if (
          path === `/v1/workspace/org/${resource}` &&
          init?.method === "POST"
        ) {
          return new Promise((resolve) => {
            resolveWrite = resolve;
          });
        }
        return previous(path, init);
      });
      const dialog = await openCreate();
      fireEvent.change(within(dialog).getByLabelText("Name"), {
        target: { value: "  New identity  " },
      });
      fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
      await waitFor(() => expect(creates()).toHaveLength(1));
      expect(JSON.parse(creates()[0][1]!.body as string)).toEqual({
        name: "New identity",
        ...(kind === "agent" ? { department_sync_id: "dept-eng" } : {}),
      });
      expect(screen.queryByRole("dialog")).toBeNull();
      resolveWrite({ sync_id: "new-sync-id", version: 1 });
      await waitFor(() =>
        expect(
          mockedApi.mock.calls.filter(([path]) => path === "/v1/workspace/org")
            .length,
        ).toBeGreaterThan(1),
      );
    });

    it("When 设置描述、预设与颜色，Then 草稿不写入且创建时一起提交", async () => {
      const dialog = await openCreate();
      fireEvent.change(within(dialog).getByLabelText("Name"), {
        target: { value: "New identity" },
      });
      fireEvent.change(within(dialog).getByLabelText("Description"), {
        target: { value: "  A description  " },
      });
      fireEvent.click(within(dialog).getByRole("button", { name: trigger }));
      expect(screen.queryByRole("tab", { name: "Image" })).toBeNull();
      fireEvent.click(
        within(screen.getByRole("group", { name: "Color" })).getByRole(
          "button",
          { name: agentColorOrder[2] },
        ),
      );
      fireEvent.click(screen.getByRole("tab", { name: "Presets" }));
      fireEvent.click(screen.getByRole("radio", { name: preset }));
      fireEvent.blur(within(dialog).getByLabelText("Description"));
      expect(creates()).toHaveLength(0);
      fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
      await waitFor(() => expect(creates()).toHaveLength(1));
      expect(JSON.parse(creates()[0][1]!.body as string)).toEqual({
        name: "New identity",
        description: "A description",
        [iconKey]: presetKey,
        [colorKey]: agentColorOrder[2],
        ...(kind === "agent" ? { department_sync_id: "dept-eng" } : {}),
      });
    });
  },
);

describe("浏览器仅凭自身建改删部门 / Agent", () => {
  it("新建部门：只经浏览器发一个 POST，不需要桌面端在线", async () => {
    renderOrg();
    await screen.findByText("Empty Dept");

    // 入口不再在索引工具条上（决策 12：顶栏只有搜索框与筛选入口）。没选中任何一行
    // 时详情区的空态里就有这一个，它建的是**顶层**部门（不带 parent_sync_id）。
    fireEvent.click(
      within(screen.getByTestId("org-detail-col")).getByRole("button", {
        name: "New department",
      }),
    );
    fireEvent.change(screen.getByLabelText("Name"), {
      target: { value: "QA" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create" }));

    await waitFor(() =>
      expect(mockedApi).toHaveBeenCalledWith(
        "/v1/workspace/org/departments",
        expect.objectContaining({
          method: "POST",
          body: JSON.stringify({ name: "QA" }),
        }),
      ),
    );
  });

  it("编辑 Agent 名称：只提交改动的那一个字段，不带上其余未涉及的键", async () => {
    renderOrg();
    await selectAlice();

    const nameInput = await screen.findByLabelText("Name", {
      selector: "input",
    });
    expect((nameInput as HTMLInputElement).value).toBe("Alice");
    fireEvent.change(nameInput, { target: { value: "Alice 2" } });
    fireEvent.blur(nameInput);

    await waitFor(() =>
      expect(mockedApi).toHaveBeenCalledWith(
        "/v1/workspace/org/agents/update",
        expect.objectContaining({ method: "POST" }),
      ),
    );
    const call = mockedApi.mock.calls.find(
      (c) => c[0] === "/v1/workspace/org/agents/update",
    )!;
    const body = JSON.parse((call[1] as RequestInit).body as string);
    expect(body).toEqual({ sync_id: "agent-alice", name: "Alice 2" });
  });
});

function lastUpdateBody(path: string): Record<string, unknown> {
  const call = mockedApi.mock.calls.filter((c) => c[0] === path).at(-1)!;
  return JSON.parse((call[1] as RequestInit).body as string);
}

describe("成员「执行」栏：引擎 / 技能 / 在哪跑 / 现在能跑在（共享组件）", () => {
  it("引擎卡画成员引用的那份；挑「跟随」只提交 engine.engine_profile_sync_id 为空串", async () => {
    renderOrg();
    await selectAlice();

    const engine = await screen.findByRole("region", { name: "Engine" });
    const card = within(engine).getByRole("button", { name: /Claude work/ });
    fireEvent.click(card);
    // 跟随那一项写出跟随谁、会落到哪份：Engineering 的成员默认是 Codex work。
    fireEvent.click(
      await screen.findByRole("menuitemradio", {
        name: /Follows Engineering · Codex work/,
      }),
    );

    await waitFor(() =>
      expect(lastUpdateBody("/v1/workspace/org/agents/update")).toEqual({
        sync_id: "agent-alice",
        engine: { engine_profile_sync_id: "" },
      }),
    );
  });

  it("「跟随」会落到哪份只看服务端给的值；引擎清单里没有它时照样写出名字", async () => {
    mockOrgApi({
      ...chart,
      agents: chart.agents.map((a) =>
        a.sync_id === "agent-alice"
          ? {
              ...a,
              inherited_engine: {
                sync_id: "p-late",
                name: "Late profile",
                runtime: "codex",
              },
            }
          : a,
      ),
    });
    renderOrg();
    await selectAlice();

    const engine = await screen.findByRole("region", { name: "Engine" });
    fireEvent.click(
      within(engine).getByRole("button", { name: /Claude work/ }),
    );
    expect(
      await screen.findByRole("menuitemradio", {
        name: /Follows Engineering · Late profile/,
      }),
    ).toBeTruthy();
  });

  it("成员跟随时，卡上带出清单里那份配置的推理档", async () => {
    const codex = { sync_id: "p-codex", name: "Codex work", runtime: "codex" };
    mockOrgApi({
      ...chart,
      agents: chart.agents.map((a) =>
        a.sync_id === "agent-alice"
          ? {
              ...a,
              engine: { exec_constraint: { mode: "any" } },
              effective_engine: codex,
              inherited_engine: codex,
              engine_source: "department" as const,
              engine_follows: true,
            }
          : a,
      ),
    });
    renderOrg();
    await selectAlice();

    const engine = await screen.findByRole("region", { name: "Engine" });
    const card = await within(engine).findByRole("button", {
      name: /Codex work.*Follows Engineering/,
    });
    await waitFor(() => expect(card.textContent).toContain("High · high"));
  });

  it("挑另一份配置写它的 sync_id", async () => {
    renderOrg();
    await selectAlice();

    const engine = await screen.findByRole("region", { name: "Engine" });
    fireEvent.click(
      within(engine).getByRole("button", { name: /Claude work/ }),
    );
    fireEvent.click(
      await screen.findByRole("menuitemradio", { name: /^Codex work/ }),
    );

    await waitFor(() =>
      expect(lastUpdateBody("/v1/workspace/org/agents/update")).toEqual({
        sync_id: "agent-alice",
        engine: { engine_profile_sync_id: "p-codex" },
      }),
    );
  });

  it("「新建引擎配置」去设置 › 引擎配置并打开新建", async () => {
    renderOrg();
    await selectAlice();

    const engine = await screen.findByRole("region", { name: "Engine" });
    fireEvent.click(
      within(engine).getByRole("button", { name: /Claude work/ }),
    );
    fireEvent.click(
      await screen.findByRole("menuitem", { name: "New engine profile" }),
    );

    expect((await screen.findByTestId("location")).textContent).toBe(
      "/settings?section=engine-profiles&create=1",
    );
  });

  it("在哪跑：带标签的候选来自账号设备的标签，挑一个整体写回约束", async () => {
    renderOrg();
    await selectAlice();

    const where = await screen.findByRole("region", { name: "Where it runs" });
    fireEvent.click(within(where).getByRole("tab", { name: "With labels" }));
    // 还没挑标签：不写（不完整的约束不保存）。
    expect(
      mockedApi.mock.calls.some(
        (c) => c[0] === "/v1/workspace/org/agents/update",
      ),
    ).toBe(false);
    fireEvent.click(within(where).getByRole("button", { name: "Label" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "gpu" }));

    await waitFor(() =>
      expect(lastUpdateBody("/v1/workspace/org/agents/update")).toEqual({
        sync_id: "agent-alice",
        engine: {
          exec_constraint: { mode: "labels", labels: ["gpu"], devices: [] },
        },
      }),
    );
  });

  it("在哪跑：指定设备里同名的两台按类型分开", async () => {
    mockOrgApi(chart, {
      "/v1/engine/device-prefs": {
        devices: devicePrefs.map((d) => ({ ...d, name: "Studio" })),
      },
    });
    renderOrg();
    await selectAlice();

    const where = await screen.findByRole("region", { name: "Where it runs" });
    fireEvent.click(
      within(where).getByRole("tab", { name: "Specific devices" }),
    );
    expect(
      await within(where).findByRole("button", {
        name: /^Studio\s*\(agentred\)$/,
      }),
    ).toBeTruthy();
    expect(
      within(where).getByRole("button", {
        name: /^Studio\s*\(Desktop\)$/,
      }),
    ).toBeTruthy();
  });

  it("现在能跑在：按派发计划逐台列出，第一台能跑的标默认，点一台去设备页并展开它", async () => {
    renderOrg();
    await selectAlice();

    const avail = await screen.findByRole("region", { name: "Can run now on" });
    await within(avail).findByText("Build box");
    expect(within(avail).getByText("Default")).toBeTruthy();
    expect(within(avail).getByText("Mac")).toBeTruthy();
    // 派发计划问的是这名成员、不带项目。
    expect(
      mockedApi.mock.calls.some(
        (c) =>
          c[0] === "/v1/workspace/dispatch-target?agent_sync_id=agent-alice",
      ),
    ).toBe(true);

    fireEvent.click(within(avail).getByText("Build box"));
    expect((await screen.findByTestId("location")).textContent).toBe(
      "/devices?device=fp-box",
    );
  });

  it("「调整顺序」去设备页", async () => {
    renderOrg();
    await selectAlice();

    const avail = await screen.findByRole("region", { name: "Can run now on" });
    await within(avail).findByText("Build box");
    fireEvent.click(within(avail).getByRole("button", { name: "Reorder" }));
    expect((await screen.findByTestId("location")).textContent).toBe(
      "/devices",
    );
  });

  it("技能：目录从第一台能跑它的设备、按生效运行时问；撤销一条授权整份写回并记下运行时", async () => {
    renderOrg();
    await selectAlice();

    await waitFor(() =>
      expect(mockedSkillCatalog).toHaveBeenCalledWith({
        fingerprint: "fp-box",
        backendType: "claudecode",
        authorized: [{ id: "skill-1", enabled: true }],
      }),
    );
    const skills = screen.getByRole("region", { name: "Skills" });
    fireEvent.click(
      await within(skills).findByRole("button", { name: /Remove Skill One/ }),
    );

    await waitFor(() =>
      expect(lastUpdateBody("/v1/workspace/org/agents/update")).toEqual({
        sync_id: "agent-alice",
        engine: { skill_grants_runtime: "claudecode", skill_grants_json: "[]" },
      }),
    );
  });

  it("对另一种运行时做的授权移除后，记下的是当前运行时", async () => {
    mockOrgApi({
      ...chart,
      agents: chart.agents.map((a) =>
        a.sync_id === "agent-alice"
          ? { ...a, engine: { ...a.engine, skill_grants_runtime: "codex" } }
          : a,
      ),
    });
    renderOrg();
    await selectAlice();

    const skills = screen.getByRole("region", { name: "Skills" });
    fireEvent.click(
      await within(skills).findByRole("button", {
        name: "Remove stale grants",
      }),
    );
    await waitFor(() =>
      expect(lastUpdateBody("/v1/workspace/org/agents/update")).toEqual({
        sync_id: "agent-alice",
        engine: { skill_grants_runtime: "claudecode", skill_grants_json: "[]" },
      }),
    );
  });

  it("没有生效引擎配置时授权照常显示、不算失效；撤销其中一条仍记着原来的运行时", async () => {
    mockOrgApi({
      ...chart,
      agents: chart.agents.map((a) =>
        a.sync_id === "agent-alice"
          ? {
              ...a,
              engine: {
                ...a.engine,
                skill_grants_json: JSON.stringify([
                  { id: "skill-1", enabled: true },
                  { id: "skill-2", enabled: true },
                ]),
              },
              effective_engine: { sync_id: "", name: "", runtime: "" },
              engine_source: "" as const,
              inherited_engine: { sync_id: "", name: "", runtime: "" },
              engine_follows: true,
            }
          : a,
      ),
    });
    renderOrg();
    await selectAlice();

    const skills = screen.getByRole("region", { name: "Skills" });
    await within(skills).findByRole("button", { name: /Remove skill-2/ });
    expect(
      within(skills).queryByRole("button", { name: "Remove stale grants" }),
    ).toBeNull();
    fireEvent.click(
      within(skills).getByRole("button", { name: /Remove skill-1/ }),
    );
    await waitFor(() =>
      expect(lastUpdateBody("/v1/workspace/org/agents/update")).toEqual({
        sync_id: "agent-alice",
        engine: {
          skill_grants_runtime: "claudecode",
          skill_grants_json: JSON.stringify([{ id: "skill-2", enabled: true }]),
        },
      }),
    );
  });

  it("运行时没有技能包时只写一行原因，不拨号", async () => {
    const piChart: OrgChartResponse = {
      ...chart,
      agents: chart.agents.map((a) =>
        a.sync_id === "agent-alice"
          ? {
              ...a,
              effective_engine: {
                sync_id: "p-pi",
                name: "Pi",
                runtime: "piagent",
              },
            }
          : a,
      ),
    };
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/workspace/org" && (!init || init.method === undefined))
        return piChart;
      const side = sideApi(path);
      if (side !== undefined) return side;
      if (init?.method === "POST") return { sync_id: "new", version: 1 };
      throw new Error(`unexpected request: ${path}`);
    });
    renderOrg();
    await selectAlice();

    expect(
      await screen.findByText(/Agentre does not grant skill packs per member/),
    ).toBeTruthy();
    expect(mockedSkillCatalog).not.toHaveBeenCalled();
  });
});

describe("部门「成员默认引擎」", () => {
  it("顶层部门的跟随写「跟随账号默认」，挑一份只提交 default_engine_profile_sync_id", async () => {
    renderOrg();
    const header = (await screen.findByText("Empty Dept")).closest(
      '[data-slot="org-group-header"]',
    ) as HTMLElement;
    fireEvent.click(within(header).getByTestId(/^org-group-select-/));

    const field = await screen.findByRole("region", {
      name: "Default engine for members",
    });
    fireEvent.click(
      within(field).getByRole("button", { name: /Follows account default/ }),
    );
    fireEvent.click(
      await screen.findByRole("menuitemradio", { name: /^Codex work/ }),
    );

    await waitFor(() =>
      expect(lastUpdateBody("/v1/workspace/org/departments/update")).toEqual({
        sync_id: "dept-empty",
        default_engine_profile_sync_id: "p-codex",
      }),
    );
  });

  it("部门跟随时，卡上带出清单里那份配置的推理档", async () => {
    mockOrgApi({
      ...chart,
      departments: chart.departments.map((d) =>
        d.sync_id === "dept-empty"
          ? {
              ...d,
              inherited_engine: {
                sync_id: "p-codex",
                name: "Codex work",
                runtime: "codex",
              },
            }
          : d,
      ),
    });
    renderOrg();
    const header = (await screen.findByText("Empty Dept")).closest(
      '[data-slot="org-group-header"]',
    ) as HTMLElement;
    fireEvent.click(within(header).getByTestId(/^org-group-select-/));

    const field = await screen.findByRole("region", {
      name: "Default engine for members",
    });
    const card = await within(field).findByRole("button", {
      name: /Codex work.*Follows account default/,
    });
    await waitFor(() => expect(card.textContent).toContain("High · high"));
  });

  it.each([
    ["清单里有", "p-codex", "Codex work"],
    ["清单里没有", "p-late", "Late profile"],
  ])(
    "「跟随上级」会落到哪份只看服务端给的值，不看部门自己的设置（%s）",
    async (_, syncId, name) => {
      mockOrgApi({
        ...chart,
        departments: chart.departments.map((d) =>
          d.sync_id === "dept-empty"
            ? {
                ...d,
                default_engine_profile_sync_id: "p-claude",
                inherited_engine: { sync_id: syncId, name, runtime: "codex" },
              }
            : d,
        ),
      });
      renderOrg();
      const header = (await screen.findByText("Empty Dept")).closest(
        '[data-slot="org-group-header"]',
      ) as HTMLElement;
      fireEvent.click(within(header).getByTestId(/^org-group-select-/));

      const field = await screen.findByRole("region", {
        name: "Default engine for members",
      });
      fireEvent.click(
        await within(field).findByRole("button", { name: /Claude work/ }),
      );
      expect(
        await screen.findByRole("menuitemradio", {
          name: `Follows account default · ${name}`,
        }),
      ).toBeTruthy();
    },
  );
});

describe("引擎配置在这一页只能被选用、不能就地新建或编辑（R19）", () => {
  it("整页没有编辑引擎配置的表单，也没有 cli_path / env_json", async () => {
    renderOrg();
    await selectAlice();
    await screen.findByRole("region", { name: "Engine" });

    expect(screen.queryByRole("button", { name: /edit backend/i })).toBeNull();
    expect(screen.queryByText(/cli_path/i)).toBeNull();
    expect(screen.queryByText(/env_json/i)).toBeNull();
  });
});

describe("通道整个关掉时组织面仍然正确（规格「账号级实时通道」头条验收）", () => {
  it("startAccountChannel 抛出也不妨碍索引照常渲染与可操作", async () => {
    mockedStartChannel.mockImplementation(() => {
      throw new Error("channel unavailable");
    });
    renderOrg();
    await screen.findByText("Alice");
    await screen.findByText("Empty Dept");
  });
});

describe("第 5 个导航项打开这个页面", () => {
  it("页面标题落在 AppShell 的 title 槽", async () => {
    renderOrg();
    await waitFor(() =>
      expect(
        within(screen.getByRole("banner")).getByText("Organization"),
      ).toBeTruthy(),
    );
  });
});

/**
 * 详情主区与 mockup（`.dev-kit/artifacts/2026-08-18-org-index-convergence/mockups/`
 * 的 `01-index-detail` / `06-detail-states` / `09-empty`）的四处偏差，逐条钉住。
 *
 * 头部那条「已保存」不是装饰：这一份表单是 onBlur 静默提交的，改完一个字段
 * 若没有任何反馈，用户无从知道到底落库没有——失败时尤其。
 */
describe("详情头部：谁在编辑、改动落没落库（mockup 的 mhead）", () => {
  /** dept-eng 的负责人改成 Alice：徽标只画真实算得出来的那一维。 */
  function mockLeadChart() {
    const led: OrgChartResponse = {
      ...chart,
      departments: chart.departments.map((d) =>
        d.sync_id === "dept-eng"
          ? { ...d, lead_agent_sync_id: "agent-alice" }
          : d,
      ),
    };
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/workspace/org" && (!init || init.method === undefined))
        return led;
      const side = sideApi(path);
      if (side !== undefined) return side;
      if (init?.method === "POST") return { sync_id: "new", version: 1 };
      throw new Error(`unexpected request: ${path}`);
    });
  }

  it("头部带头像、名字与真实角色徽标：是某部门负责人就标「部门长」，并标出所属部门", async () => {
    mockLeadChart();
    renderOrg();
    await selectAlice();

    const header = await screen.findByTestId("org-detail-header");
    expect(
      within(header).getByRole("textbox", { name: "Name" }),
    ).toHaveProperty("value", "Alice");
    expect(
      within(header).getByRole("button", { name: "Change avatar" }),
    ).toBeTruthy();
    expect(within(header).getByText("Department lead")).toBeTruthy();
    expect(within(header).getByText("Engineering")).toBeTruthy();
  });

  /**
   * 同一个 Agent 在同一屏里只能是一个颜色。左边那一列的行走共享包的 AgentAvatar，
   * 缺色退回 agent-1（调色板首色）；详情头部此前是就地手搓的一枚方块，缺色退的是
   * 中性灰 —— 于是「没设过颜色」的 Agent（同步载荷里根本没有 avatar_color，是常态）
   * 在列表里是蓝的、点开是灰的。
   */
  it("没设颜色的 Agent：详情头像与索引行同色，不是一枚中性灰方块", async () => {
    renderOrg();
    const nameNode = await screen.findByText("CEO Agent");
    const row = nameNode.closest('[data-slot="org-index-row"]') as HTMLElement;
    const rowGlyph = within(row).getByRole("img", { name: "CEO Agent" });
    fireEvent.click(within(row).getByTestId(/^org-row-select-/));

    const header = await screen.findByTestId("org-detail-header");
    const avatar = within(header).getByRole("img", { name: "CEO Agent" });
    expect(avatar.style.backgroundColor).toBe("var(--agent-1)");
    expect(avatar.style.backgroundColor).toBe(rowGlyph.style.backgroundColor);
  });

  it("不是负责人就不画「部门长」——徽标只画算得出来的那一维", async () => {
    renderOrg();
    await selectAlice();

    const header = await screen.findByTestId("org-detail-header");
    expect(within(header).queryByText("Department lead")).toBeNull();
  });

  it("onBlur 静默提交要有反馈：保存中 → 已保存 · 刚刚", async () => {
    let release!: () => void;
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/workspace/org" && (!init || init.method === undefined))
        return chart;
      const side = sideApi(path);
      if (side !== undefined) return side;
      if (path === "/v1/workspace/org/agents/update") {
        await gate;
        return { sync_id: "agent-alice", version: 2 };
      }
      if (init?.method === "POST") return { sync_id: "new", version: 1 };
      throw new Error(`unexpected request: ${path}`);
    });

    renderOrg();
    await selectAlice();
    const nameInput = await screen.findByLabelText("Name", {
      selector: "input",
    });
    fireEvent.change(nameInput, { target: { value: "Alice 2" } });
    fireEvent.blur(nameInput);

    const status = await screen.findByTestId("org-detail-save-status");
    await waitFor(() => expect(status.textContent).toContain("Saving"));

    release();
    await waitFor(() =>
      expect(
        screen.getByTestId("org-detail-save-status").textContent,
      ).toContain("Saved · just now"),
    );
  });

  it("保存失败就地报出服务端给的真实原因，并给一个重试", async () => {
    let fail = true;
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/v1/workspace/org" && (!init || init.method === undefined))
        return chart;
      const side = sideApi(path);
      if (side !== undefined) return side;
      if (path === "/v1/workspace/org/agents/update") {
        if (fail) throw new ApiError(1001, "name already taken", 400);
        return { sync_id: "agent-alice", version: 2 };
      }
      if (init?.method === "POST") return { sync_id: "new", version: 1 };
      throw new Error(`unexpected request: ${path}`);
    });

    renderOrg();
    await selectAlice();
    const nameInput = await screen.findByLabelText("Name", {
      selector: "input",
    });
    fireEvent.change(nameInput, { target: { value: "Alice 2" } });
    fireEvent.blur(nameInput);

    const status = await screen.findByTestId("org-detail-save-status");
    await waitFor(() => expect(status.textContent).toContain("Save failed"));
    expect(screen.getByText("name already taken")).toBeTruthy();

    fail = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() =>
      expect(
        screen.getByTestId("org-detail-save-status").textContent,
      ).toContain("Saved · just now"),
    );
  });

  it("删除收进 ⋮ 溢出菜单：不再常驻版面，但仍然找得到", async () => {
    renderOrg();
    await selectAlice();
    await screen.findByLabelText("Name", { selector: "input" });

    const header = screen.getByTestId("org-detail-header");
    expect(within(header).queryByRole("button", { name: "Delete" })).toBeNull();

    // Radix 的菜单开在 pointerdown 上，不是 click。
    fireEvent.pointerDown(
      within(header).getByRole("button", { name: "More actions" }),
      { button: 0, ctrlKey: false },
    );
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));

    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() =>
      expect(mockedApi).toHaveBeenCalledWith(
        "/v1/workspace/org/agents/delete",
        expect.objectContaining({
          method: "POST",
          body: JSON.stringify({ sync_id: "agent-alice" }),
        }),
      ),
    );
  });

  it("系统 Agent 禁删：连一个禁用的删除控件都不画", async () => {
    renderOrg();
    const ceo = await screen.findByText("CEO Agent");
    const row = ceo.closest('[data-slot="org-index-row"]') as HTMLElement;
    fireEvent.click(within(row).getByTestId(/^org-row-select-/));

    const header = await screen.findByTestId("org-detail-header");
    expect(within(header).queryByRole("button", { name: "Delete" })).toBeNull();
    expect(
      within(header).queryByRole("button", { name: "More actions" }),
    ).toBeNull();
  });
});

// mockup README 点名的第 3 处：「系统提示词挤在 150px 的框里 —— 它是这一屏最常改
// 的字段。加高到 232px，并给一个『展开编辑』入口」。
describe("系统提示词：字数 + 展开编辑", () => {
  it("区头写出字数，编辑框加高到 232px", async () => {
    renderOrg();
    await selectAlice();

    const textarea = await screen.findByLabelText("System prompt", {
      selector: "textarea",
    });
    expect(textarea.className).toContain("min-h-[232px]");
    // "You are Alice" = 13 字
    expect(screen.getByTestId("org-prompt-count").textContent).toContain("13");
  });

  it("展开编辑：弹层里改完保存，提交的仍然只有 prompt_json 这一个字段", async () => {
    renderOrg();
    await selectAlice();

    fireEvent.click(
      await screen.findByRole("button", { name: "Expand editor" }),
    );
    const dialog = await screen.findByRole("dialog");
    const big = within(dialog).getByLabelText("System prompt", {
      selector: "textarea",
    });
    expect((big as HTMLTextAreaElement).value).toBe("You are Alice");
    fireEvent.change(big, { target: { value: "You are Alice v2" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() =>
      expect(mockedApi).toHaveBeenCalledWith(
        "/v1/workspace/org/agents/update",
        expect.objectContaining({ method: "POST" }),
      ),
    );
    const call = mockedApi.mock.calls.find(
      (c) => c[0] === "/v1/workspace/org/agents/update",
    )!;
    expect(JSON.parse((call[1] as RequestInit).body as string)).toEqual({
      sync_id: "agent-alice",
      prompt_json: JSON.stringify(["You are Alice v2"]),
    });
  });
});

// 服务端的浏览器通道**没有**承载头像图片的字段：读端点 OrgAgentItem 只有
// avatar_color / avatar_icon，写端点 AgentFields 亦然（org.go 注释写明「头像正文也
// 不在」）。/v1/sync/avatars 有，但挂在 device JWT 组上、且组织读端点不带内容哈希，
// 浏览器既传不上去也显示不出来。所以这里不画「上传图片」，改成从图标里挑。
describe("头像：不伪造上传，改成图标选择器", () => {
  it("没有让用户手打字符串的图标 key 输入框", async () => {
    renderOrg();
    await selectAlice();
    await screen.findByLabelText("Name", { selector: "input" });

    expect(
      screen.queryByLabelText("Icon key", { selector: "input" }),
    ).toBeNull();
  });

  it("整页没有「上传图片」这种服务端接不住的动作", async () => {
    renderOrg();
    await selectAlice();
    await screen.findByLabelText("Name", { selector: "input" });

    expect(screen.queryByRole("button", { name: /upload/i })).toBeNull();
    expect(screen.queryByText(/upload/i)).toBeNull();
  });

  it("挑一个图标只提交 avatar_icon 这一个字段", async () => {
    renderOrg();
    await selectAlice();
    await screen.findByLabelText("Name", { selector: "input" });

    fireEvent.click(screen.getByRole("button", { name: "Change avatar" }));
    fireEvent.click(screen.getByRole("tab", { name: "Icons" }));
    fireEvent.click(screen.getByRole("button", { name: "Terminal" }));

    await waitFor(() =>
      expect(mockedApi).toHaveBeenCalledWith(
        "/v1/workspace/org/agents/update",
        expect.objectContaining({ method: "POST" }),
      ),
    );
    const call = mockedApi.mock.calls.find(
      (c) => c[0] === "/v1/workspace/org/agents/update",
    )!;
    expect(JSON.parse((call[1] as RequestInit).body as string)).toEqual({
      sync_id: "agent-alice",
      avatar_icon: "terminal",
    });
  });
});

describe("未选中时的详情区是带出路的空态（09-empty ①）", () => {
  it("图标 + 标题 + 正文 + 真实可达的两个动作", async () => {
    renderOrg();
    await screen.findByText("Alice");

    const empty = screen.getByTestId("org-detail-empty");
    expect(within(empty).getByTestId("empty-icon")).toBeTruthy();
    expect(within(empty).getByText("Nothing selected")).toBeTruthy();
    expect(
      within(empty).getByRole("button", { name: "New department" }),
    ).toBeTruthy();
    expect(
      within(empty).getByRole("button", { name: "New agent" }),
    ).toBeTruthy();
  });

  it("空态里的「新建部门」真的开建部门弹层，不是装饰", async () => {
    renderOrg();
    await screen.findByText("Alice");

    const empty = screen.getByTestId("org-detail-empty");
    fireEvent.click(
      within(empty).getByRole("button", { name: "New department" }),
    );
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("New department")).toBeTruthy();
  });
});

describe("组织面铺满主区（两栏顶到底）", () => {
  it("整块主区由壳交出（flush），页面不靠负 margin 抵消壳的 padding", async () => {
    renderOrg();
    await screen.findByText("Alice");

    // 负 margin 那套写法在真实布局里是错的：`h-full` 量的是 main 的**内容盒**
    // （已经扣掉了上下 padding），再用 `-my-*` 整块上移一个 padding，底边就落在
    // 内容区底部往上两个 padding 处——线上 1440×900 量到底部空出 48px 白条。
    // 唯一的正解与 Chat / Issues 相同：壳给 flush，页面自己铺满。
    const main = screen.getByRole("main");
    expect(main.className).toContain("overflow-hidden");
    expect(main.className).not.toMatch(/(^|\s)(md:)?p[xy]-\d/);
    expect(screen.getByTestId("org-layout").className).not.toMatch(/-m[xy]-/);
  });
});

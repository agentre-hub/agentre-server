import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { ThemeProvider } from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";
import { api } from "@/lib/api";
import { deviceCLIPath, listCLIModelsOn } from "@/lib/cliModels";
import type { EngineProvider } from "@/lib/engineCatalog";
import { fetchSkillCatalog } from "@/lib/skillCatalog";

import { buildOrgModels } from "./adapter";
import type { OrgEngineProfileItem } from "./engine";
import { OrgAgentDetail } from "./OrgAgentDetail";
import { OrgMemberExecution } from "./OrgMemberExecution";
import type {
  AgentEngineFields,
  OrgAgentItem,
  OrgDepartmentItem,
} from "./types";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

vi.mock("@/lib/cliModels", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/cliModels")>();
  return {
    ...actual,
    deviceCLIPath: vi.fn(),
    listCLIModelsOn: vi.fn(),
  };
});

vi.mock("@/lib/skillCatalog", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/skillCatalog")>()),
  fetchSkillCatalog: vi.fn(),
}));

const mockedApi = vi.mocked(api);
const mockedDeviceCLIPath = vi.mocked(deviceCLIPath);
const mockedListCLIModelsOn = vi.mocked(listCLIModelsOn);
const mockedSkillCatalog = vi.mocked(fetchSkillCatalog);

beforeAll(() => {
  Element.prototype.scrollIntoView ??= vi.fn();
  // Radix Select 在 jsdom 下会调 pointer capture
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.setPointerCapture ??= vi.fn();
  Element.prototype.releasePointerCapture ??= vi.fn();
});

const PROVIDERS: EngineProvider[] = [
  {
    provider_key: "prov-1",
    name: "Anthropic",
    type: "anthropic",
    default_model_key: "mk-sonnet",
    enabled: true,
    models: [
      {
        model_key: "mk-sonnet",
        model_id: "claude-sonnet-4-5",
        name: "Sonnet 4.5",
        enabled: true,
      },
      {
        model_key: "mk-opus",
        model_id: "claude-opus-4-5",
        name: "Opus 4.5",
        enabled: true,
      },
    ],
  },
  {
    provider_key: "prov-2",
    name: "Relay",
    type: "anthropic",
    default_model_key: "mk-haiku",
    enabled: true,
    models: [
      {
        model_key: "mk-haiku",
        model_id: "claude-haiku-4-5",
        name: "Haiku 4.5",
        enabled: true,
      },
    ],
  },
];

const PROFILES: OrgEngineProfileItem[] = [
  {
    sync_id: "ep-prov",
    name: "标准",
    type: "claudecode",
    provider_key: "prov-1",
    model_key: "mk-sonnet",
    reasoning_effort: "medium",
    account_default: true,
    agent_count: 1,
  },
  {
    sync_id: "ep-cli",
    name: "本机 Claude",
    type: "claudecode",
    provider_key: "",
    model_key: "",
    reasoning_effort: "high",
    account_default: false,
    agent_count: 1,
    env_json: "{}",
    config: { defaultModel: "claude-sonnet-4-5" },
  },
  {
    sync_id: "ep-openclaw",
    name: "OpenClaw",
    type: "openclaw",
    provider_key: "",
    model_key: "",
    reasoning_effort: "",
    account_default: false,
    agent_count: 0,
  },
  {
    sync_id: "ep-ag",
    name: "Antigravity",
    type: "antigravity",
    provider_key: "prov-1",
    model_key: "mk-sonnet",
    reasoning_effort: "",
    account_default: false,
    agent_count: 0,
  },
];

function makeAgent(overrides: Partial<OrgAgentItem> = {}): OrgAgentItem {
  return {
    sync_id: "agent-1",
    name: "Alice",
    department_sync_id: "dept-1",
    sort_order: 0,
    engine: {
      engine_profile_sync_id: "ep-prov",
      exec_constraint: { mode: "any" },
    },
    effective_engine: {
      sync_id: "ep-prov",
      name: "标准",
      runtime: "claudecode",
    },
    engine_source: "member",
    inherited_engine: {
      sync_id: "ep-prov",
      name: "标准",
      runtime: "claudecode",
    },
    engine_follows: false,
    model_override_applicable: false,
    reasoning_effort_override_applicable: false,
    // 生效配置 claudecode：两项覆盖都支持（后端按共享派发规则算好）。
    model_override_supported: true,
    reasoning_effort_override_supported: true,
    effective_model: {
      provider_key: "prov-1",
      model_key: "mk-sonnet",
      model_name: "Sonnet 4.5",
    },
    effective_reasoning_effort: "medium",
    ...overrides,
  };
}

const DEPT_MAP = new Map<string, OrgDepartmentItem>([
  [
    "dept-1",
    {
      sync_id: "dept-1",
      name: "Engineering",
      sort_order: 0,
      inherited_engine: {
        sync_id: "ep-prov",
        name: "标准",
        runtime: "claudecode",
      },
    },
  ],
]);

function mockExecApis() {
  mockedApi.mockImplementation((path: string) => {
    if (path.startsWith("/v1/workspace/dispatch-target")) {
      return Promise.resolve({
        agent_sync_id: "agent-1",
        found: true,
        engine: { sync_id: "ep-prov", name: "标准", runtime: "claudecode" },
        devices: [
          {
            device_id: 1,
            device_fingerprint: "fp-1",
            device_name: "Mac mini",
            kind: "agentred",
            eligible: true,
            chosen: true,
            reason: {
              code: "",
              last_seen: 0,
              runtime: "",
              labels: [],
              project: "",
              provider: "",
              engine: "",
            },
          },
        ],
        chosen: {
          device_fingerprint: "fp-1",
          device_id: 1,
          device_name: "Mac mini",
          kind: "agentred",
          engine_sync_id: "ep-prov",
          runtime: "claudecode",
        },
        projects: [],
      });
    }
    if (path === "/v1/engine/device-prefs") {
      return Promise.resolve({ devices: [] });
    }
    if (path === "/v1/engine/device-facts") {
      return Promise.resolve({ devices: [] });
    }
    return Promise.resolve({});
  });
  mockedSkillCatalog.mockResolvedValue({ discovery: "ok", packs: [] });
  mockedDeviceCLIPath.mockResolvedValue("");
  mockedListCLIModelsOn.mockResolvedValue({
    models: [
      {
        value: "claude-opus-4-7",
        label: "Claude Opus 4.7",
        modelId: "claude-opus-4-7",
      },
      {
        value: "claude-sonnet-4-5",
        label: "Claude Sonnet 4.5",
        modelId: "claude-sonnet-4-5",
      },
    ],
    effectiveValue: "claude-sonnet-4-5",
    effectiveModelId: "claude-sonnet-4-5",
  });
}

function renderExec(
  agent: OrgAgentItem,
  onSaveEngine: (fields: AgentEngineFields) => void = vi.fn(),
) {
  return render(
    <ThemeProvider>
      <MemoryRouter>
        <OrgMemberExecution
          agent={agent}
          departmentBySync={DEPT_MAP}
          engineProfiles={PROFILES}
          providers={PROVIDERS}
          onSaveEngine={onSaveEngine}
        />
      </MemoryRouter>
    </ThemeProvider>,
  );
}

describe("OrgMemberExecution: 模型与力度两行（规格 2026-12-10）", () => {
  beforeEach(async () => {
    vi.clearAllMocks();
    await i18n.changeLanguage("zh-CN");
    mockExecApis();
  });

  it("状态 1（跟随引擎配置）：渲染模型与力度两行，显示引擎配置的模型与力度并带跟随标记", () => {
    const { container } = renderExec(makeAgent());
    const strip = container.querySelector(
      '[data-slot="org-member-model-strip"]',
    );
    expect(strip).not.toBeNull();
    const modelBtn = within(strip as HTMLElement).getByRole("button", {
      name: "模型",
    });
    expect(modelBtn.textContent).toContain("Sonnet 4.5");
    expect(modelBtn.textContent).toContain("跟随引擎配置");

    const effortBtn = within(strip as HTMLElement).getByRole("combobox", {
      name: "力度",
    });
    expect(effortBtn.textContent).toContain("medium");
    expect(effortBtn.textContent).toContain("跟随");
  });

  it("状态 2（已覆盖）：显示成员覆盖的型号与力度，不再带跟随标记", () => {
    const { container } = renderExec(
      makeAgent({
        engine: {
          engine_profile_sync_id: "ep-prov",
          exec_constraint: { mode: "any" },
          model_override: {
            source: "provider",
            provider_key: "prov-1",
            model_key: "mk-opus",
          },
          reasoning_effort_override: "xhigh",
        },
        model_override_applicable: true,
        reasoning_effort_override_applicable: true,
        effective_model: {
          provider_key: "prov-1",
          model_key: "mk-opus",
          model_name: "Opus 4.5",
        },
        effective_reasoning_effort: "xhigh",
      }),
    );
    const strip = container.querySelector(
      '[data-slot="org-member-model-strip"]',
    ) as HTMLElement;
    const modelBtn = within(strip).getByRole("button", { name: "模型" });
    expect(modelBtn.textContent).toContain("Opus 4.5");
    expect(modelBtn.textContent).not.toContain("跟随引擎配置");

    const effortBtn = within(strip).getByRole("combobox", { name: "力度" });
    expect(effortBtn.textContent).toContain("xhigh");
    expect(effortBtn.textContent).not.toContain("跟随");
  });

  it("状态 3（CLI 登录来源）：从第一台可用设备拉取 CLI 模型目录并可选择 CLI 模型", async () => {
    const onSaveEngine = vi.fn();
    const { container } = renderExec(
      makeAgent({
        engine: {
          engine_profile_sync_id: "ep-cli",
          exec_constraint: { mode: "any" },
        },
        effective_engine: {
          sync_id: "ep-cli",
          name: "本机 Claude",
          runtime: "claudecode",
        },
        effective_model: { cli_model: "claude-sonnet-4-5" },
        effective_reasoning_effort: "high",
      }),
      onSaveEngine,
    );

    await waitFor(() => {
      expect(mockedListCLIModelsOn).toHaveBeenCalledWith(
        "fp-1",
        expect.objectContaining({ sync_id: "ep-cli", type: "claudecode" }),
        { refresh: false },
        "",
      );
    });

    const strip = container.querySelector(
      '[data-slot="org-member-model-strip"]',
    ) as HTMLElement;
    const modelBtn = within(strip).getByRole("button", { name: "模型" });
    fireEvent.click(modelBtn);

    const opusOption = await screen.findByText("Claude Opus 4.7");
    fireEvent.click(opusOption);

    expect(onSaveEngine).toHaveBeenCalledWith({
      model_override: {
        source: "cli",
        provider_key: "",
        model_key: "",
        runtime: "claudecode",
        cli_model: "claude-opus-4-7",
      },
    });
  });

  // 手动刷新只作用于那一次：之后引擎配置一改（换环境、换力度…）重新取目录时照常走缓存，而不是
  // 每次都强制在设备上重新起一遍 CLI。
  it("CLI 目录：点过一次刷新后，配置变了再取目录时不再强制刷新", async () => {
    const cliAgent = makeAgent({
      engine: {
        engine_profile_sync_id: "ep-cli",
        exec_constraint: { mode: "any" },
      },
      effective_engine: {
        sync_id: "ep-cli",
        name: "本机 Claude",
        runtime: "claudecode",
      },
      effective_model: { cli_model: "claude-sonnet-4-5" },
      effective_reasoning_effort: "high",
    });
    const view = (profiles: OrgEngineProfileItem[]) => (
      <ThemeProvider>
        <MemoryRouter>
          <OrgMemberExecution
            agent={cliAgent}
            departmentBySync={DEPT_MAP}
            engineProfiles={profiles}
            providers={PROVIDERS}
            onSaveEngine={vi.fn()}
          />
        </MemoryRouter>
      </ThemeProvider>
    );
    const { container, rerender } = render(view(PROFILES));
    await waitFor(() =>
      expect(mockedListCLIModelsOn).toHaveBeenLastCalledWith(
        "fp-1",
        expect.objectContaining({ sync_id: "ep-cli" }),
        { refresh: false },
        "",
      ),
    );

    const strip = container.querySelector(
      '[data-slot="org-member-model-strip"]',
    ) as HTMLElement;
    fireEvent.click(within(strip).getByRole("button", { name: "模型" }));
    fireEvent.click(
      await screen.findByRole("button", { name: "刷新 CLI 模型" }),
    );
    await waitFor(() =>
      expect(mockedListCLIModelsOn).toHaveBeenLastCalledWith(
        "fp-1",
        expect.objectContaining({ sync_id: "ep-cli" }),
        { refresh: true },
        "",
      ),
    );

    rerender(
      view(
        PROFILES.map((p) =>
          p.sync_id === "ep-cli" ? { ...p, env_json: '{"A":"1"}' } : p,
        ),
      ),
    );
    await waitFor(() =>
      expect(mockedListCLIModelsOn).toHaveBeenLastCalledWith(
        "fp-1",
        expect.objectContaining({ sync_id: "ep-cli", env_json: '{"A":"1"}' }),
        { refresh: false },
        "",
      ),
    );
  });

  it("状态 4（覆盖不适用）：模型选择器呈警告态，主行保留旧覆盖、副行提示当前实际运行的模型", () => {
    const { container } = renderExec(
      makeAgent({
        engine: {
          engine_profile_sync_id: "ep-prov",
          exec_constraint: { mode: "any" },
          model_override: {
            source: "provider",
            provider_key: "prov-2",
            model_key: "mk-haiku",
          },
        },
        model_override_applicable: false,
      }),
    );
    const strip = container.querySelector(
      '[data-slot="org-member-model-strip"]',
    ) as HTMLElement;
    const modelBtn = within(strip).getByRole("button", { name: "模型" });
    expect(modelBtn.textContent).toContain("Haiku 4.5");
    expect(strip.textContent).toContain("不适用于当前引擎");
    expect(strip.textContent).toContain("Sonnet 4.5");
  });

  it("失效目标：覆盖的固定模型已停用或删除时，模型行保留它并写「目标已失效」与现在跑的模型", () => {
    const { container } = renderExec(
      makeAgent({
        engine: {
          engine_profile_sync_id: "ep-prov",
          exec_constraint: { mode: "any" },
          model_override: {
            source: "provider",
            provider_key: "prov-1",
            model_key: "mk-haiku",
          },
        },
        model_override_applicable: false,
        model_override_unavailable: true,
      }),
    );
    const strip = container.querySelector(
      '[data-slot="org-member-model-strip"]',
    ) as HTMLElement;
    expect(strip.textContent).toContain("目标已失效");
    expect(strip.textContent).toContain("Sonnet 4.5");
    expect(strip.textContent).not.toContain("不适用于当前引擎");
  });

  it("antigravity 上存着力度覆盖：力度行保留它并标为不适用，而不是整行隐藏", () => {
    const { container } = renderExec(
      makeAgent({
        engine: {
          engine_profile_sync_id: "ep-ag",
          exec_constraint: { mode: "any" },
          reasoning_effort_override: "high",
        },
        effective_engine: {
          sync_id: "ep-ag",
          name: "Antigravity",
          runtime: "antigravity",
        },
        reasoning_effort_override_supported: false,
      }),
    );
    const strip = container.querySelector(
      '[data-slot="org-member-model-strip"]',
    ) as HTMLElement;
    expect(strip.textContent).toContain("high");
    expect(strip.textContent).toContain("不适用于当前引擎");
  });

  it("状态 5（不支持的运行时）：openclaw 不渲染两行；antigravity 只渲染模型行不渲染力度行", () => {
    const openclaw = renderExec(
      makeAgent({
        engine: {
          engine_profile_sync_id: "ep-openclaw",
          exec_constraint: { mode: "any" },
        },
        effective_engine: {
          sync_id: "ep-openclaw",
          name: "OpenClaw",
          runtime: "openclaw",
        },
        model_override_supported: false,
        reasoning_effort_override_supported: false,
      }),
    );
    expect(
      openclaw.container.querySelector('[data-slot="org-member-model-strip"]'),
    ).toBeNull();
    openclaw.unmount();

    const ag = renderExec(
      makeAgent({
        engine: {
          engine_profile_sync_id: "ep-ag",
          exec_constraint: { mode: "any" },
        },
        effective_engine: {
          sync_id: "ep-ag",
          name: "Antigravity",
          runtime: "antigravity",
        },
        reasoning_effort_override_supported: false,
      }),
    );
    const strip = ag.container.querySelector(
      '[data-slot="org-member-model-strip"]',
    ) as HTMLElement;
    expect(strip).not.toBeNull();
    expect(within(strip).getByRole("button", { name: "模型" })).toBeTruthy();
    expect(within(strip).queryByRole("combobox", { name: "力度" })).toBeNull();
  });

  it("立即写入：选定供应商模型、改回跟随（null）、选定力度与改回跟随（空串）均立即发出对应 engine 子键", async () => {
    const onSaveEngine = vi.fn();
    const { container, rerender } = renderExec(makeAgent(), onSaveEngine);
    const strip = container.querySelector(
      '[data-slot="org-member-model-strip"]',
    ) as HTMLElement;

    // 选择固定模型 Opus 4.5
    fireEvent.click(within(strip).getByRole("button", { name: "模型" }));
    fireEvent.click(await screen.findByText("Opus 4.5"));
    expect(onSaveEngine).toHaveBeenLastCalledWith({
      model_override: {
        source: "provider",
        provider_key: "prov-1",
        model_key: "mk-opus",
        runtime: "",
        cli_model: "",
      },
    });

    // 选择力度 xhigh
    fireEvent.click(within(strip).getByRole("combobox", { name: "力度" }));
    fireEvent.click(await screen.findByRole("option", { name: "xhigh" }));
    expect(onSaveEngine).toHaveBeenLastCalledWith({
      reasoning_effort_override: "xhigh",
    });

    // 切到已覆盖态后再改回跟随
    rerender(
      <ThemeProvider>
        <MemoryRouter>
          <OrgMemberExecution
            agent={makeAgent({
              engine: {
                engine_profile_sync_id: "ep-prov",
                exec_constraint: { mode: "any" },
                model_override: {
                  source: "provider",
                  provider_key: "prov-1",
                  model_key: "mk-opus",
                },
                reasoning_effort_override: "xhigh",
              },
              model_override_applicable: true,
              reasoning_effort_override_applicable: true,
            })}
            departmentBySync={DEPT_MAP}
            engineProfiles={PROFILES}
            providers={PROVIDERS}
            onSaveEngine={onSaveEngine}
          />
        </MemoryRouter>
      </ThemeProvider>,
    );

    fireEvent.click(within(strip).getByRole("button", { name: "模型" }));
    fireEvent.click(await screen.findByText("跟随引擎配置"));
    expect(onSaveEngine).toHaveBeenLastCalledWith({ model_override: null });

    fireEvent.click(within(strip).getByRole("combobox", { name: "力度" }));
    fireEvent.click(
      await screen.findByRole("option", { name: /跟随引擎配置/ }),
    );
    expect(onSaveEngine).toHaveBeenLastCalledWith({
      reasoning_effort_override: "",
    });
  });

  it("保存失败：沿用成员详情页头的失败提示与重试，且未落库时模型行保持原值", async () => {
    const onUpdate = vi.fn().mockRejectedValueOnce(new Error("模型不在该来源"));
    const agent = makeAgent();
    const models = buildOrgModels({
      departments: [DEPT_MAP.get("dept-1")!],
      agents: [agent],
    });

    const { container } = render(
      <ThemeProvider>
        <MemoryRouter>
          <OrgAgentDetail
            agent={agent}
            agentModel={models.agents[0]}
            agents={models.agents}
            departments={models.departments}
            departmentBySync={models.departmentBySync}
            engineProfiles={PROFILES}
            providers={PROVIDERS}
            maps={models.maps}
            onUpdate={onUpdate}
            onDelete={vi.fn()}
            onClose={vi.fn()}
          />
        </MemoryRouter>
      </ThemeProvider>,
    );

    const strip = container.querySelector(
      '[data-slot="org-member-model-strip"]',
    ) as HTMLElement;
    fireEvent.click(within(strip).getByRole("button", { name: "模型" }));
    fireEvent.click(await screen.findByText("Opus 4.5"));

    await waitFor(() => {
      expect(screen.getByText(/模型不在该来源/)).toBeTruthy();
    });
    // 失败未重拉：主行仍显示原值 Sonnet 4.5
    expect(
      within(strip).getByRole("button", { name: "模型" }).textContent,
    ).toContain("Sonnet 4.5");

    // 点页头重试：以同样的载荷重发
    onUpdate.mockResolvedValueOnce(undefined);
    fireEvent.click(screen.getByRole("button", { name: "重试" }));
    await waitFor(() => {
      expect(onUpdate).toHaveBeenCalledTimes(2);
    });
    expect(onUpdate).toHaveBeenLastCalledWith({
      engine: {
        model_override: {
          source: "provider",
          provider_key: "prov-1",
          model_key: "mk-opus",
          runtime: "",
          cli_model: "",
        },
      },
    });
  });
});

describe("OrgMemberExecution: 成员可用的插件", () => {
  const pluginRow = {
    sync_id: "plg-1",
    version: 3,
    payload: {
      key: "database",
      name: "数据库查询",
      enabled: true,
      source: { type: "git", url: "https://example.com/x", commit: "abc" },
      manifest: { id: "database", name: "数据库查询", version: "0.1.0" },
      placement: { mode: "session" },
      agent_sync_ids: [] as string[],
    },
  };

  beforeEach(async () => {
    vi.clearAllMocks();
    await i18n.changeLanguage("zh-CN");
    mockExecApis();
    const base = mockedApi.getMockImplementation();
    mockedApi.mockImplementation(((path: string, init?: RequestInit) =>
      path === "/v1/workspace/plugins"
        ? Promise.resolve({ plugins: [pluginRow] })
        : base?.(path, init)) as typeof api);
  });

  it("列出账号里的插件，勾选后把本成员写进插件的授权名单", async () => {
    const agent = makeAgent();
    renderExec(agent);
    const block = await screen.findByTestId("member-plugins-block");
    fireEvent.click(
      await within(block).findByRole("checkbox", { name: "数据库查询" }),
    );
    await waitFor(() => {
      const write = mockedApi.mock.calls.find(
        ([path, init]) =>
          path.startsWith("/v1/workspace/plugins") &&
          !!init?.method &&
          init.method !== "GET",
      );
      expect(String(write?.[1]?.body)).toContain(agent.sync_id);
    });
  });
});

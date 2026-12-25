import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter, useLocation, useNavigate } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { edgeClasses } from "./helpers/edge-classes";
import Settings from "@/pages/Settings";
import i18n from "@/i18n";
import * as accountChannel from "@/lib/accountChannel";
import { api } from "@/lib/api";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";

const relay = vi.hoisted(() => ({ request: vi.fn() }));

vi.mock("@/lib/relayTicket", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/relayTicket")>();
  return {
    ...actual,
    ensureRelayTicket: vi.fn(async () => ({
      accessToken: "ticket",
      expiresAt: Date.now() + 120_000,
      peerFingerprint: "browser-fp",
      clientName: "Browser",
    })),
  };
});
vi.mock("@/lib/relayClient", () => ({
  RelayClient: class {
    connect = vi.fn(async () => undefined);
    request = relay.request;
    close = vi.fn();
  },
}));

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

/** 把一条信号送进这个标签页共用的那条账号通道（同 overview.test.tsx 的写法）。 */
function deliver(signalType: string): void {
  const call = mockedStartChannel.mock.calls.at(-1);
  expect(call).toBeDefined();
  call![0].onRefresh(signalType);
}

/** 这一轮里 api() 被打了哪些路径。 */
function pathsCalled(): string[] {
  return mockedApi.mock.calls.map(([path]) => String(path));
}

// 一台真实登记的执行端设备（供应商测试与引擎配置的「各设备上」会问它）。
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
  name: "Builder",
  kind: "agentred",
  platform: "linux",
  version: "1.0.0",
  fingerprint: "agentred-b",
  last_seen_at: 2,
  status: 1,
  online: true,
  is_this_device: false,
};

function Probe() {
  const navigate = useNavigate();
  const { pathname, search } = useLocation();
  return (
    <>
      <span data-testid="where">{pathname + search}</span>
      <button type="button" onClick={() => void navigate(-1)}>
        browser-back
      </button>
    </>
  );
}

function renderSettings(path = "/settings") {
  return render(
    <MemoryRouter initialEntries={["/prev", path]} initialIndex={1}>
      <ThemeProvider>
        <Settings />
        <Probe />
      </ThemeProvider>
    </MemoryRouter>,
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mockedApi.mockReset();
  mockedApi.mockImplementation(async (path: string) => {
    if (path === "/v1/auth/me") return session;
    if (path.startsWith("/v1/agent-sessions?")) return { total: 0 };
    if (path === "/v1/devices") return { devices: [agentred] };
    if (path === "/v1/engine/providers") return { providers: [] };
    if (path === "/v1/engine/profiles") return { profiles: [] };
    throw new Error(`unexpected api call: ${path}`);
  });
});

describe("Settings", () => {
  it("renders the section row as a borderless segmented control that arrow keys operate", async () => {
    renderSettings();
    const providers = await screen.findByRole("tab", { name: "LLM providers" });
    const list = providers.closest('[role="tablist"]') as HTMLElement;
    expect(list.getAttribute("data-slot")).toBe("segmented-control");
    expect(edgeClasses(list)).toEqual([]);

    providers.focus();
    fireEvent.keyDown(providers, { key: "ArrowRight" });
    const profiles = screen.getByRole("tab", { name: "Engine profiles" });
    await waitFor(() =>
      expect(profiles.getAttribute("aria-selected")).toBe("true"),
    );
    expect(document.activeElement).toBe(profiles);
  });

  it("contains only the LLM provider and engine profile sections backed by shared panels", async () => {
    renderSettings();

    // 页名只在顶栏说一次，正文不再重复一个大标题。
    const topbar = await screen.findByTestId("app-topbar");
    expect(within(topbar).getByText("Settings")).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "Settings" })).toBeNull();
    const providers = screen.getByRole("tab", { name: "LLM providers" });
    const profiles = screen.getByRole("tab", { name: "Engine profiles" });
    expect(providers.getAttribute("aria-selected")).toBe("true");
    expect(await screen.findByText("Add First Provider")).toBeTruthy();

    fireEvent.click(profiles);
    await waitFor(() =>
      expect(profiles.getAttribute("aria-selected")).toBe("true"),
    );
    expect(await screen.findByText("Add First Profile")).toBeTruthy();

    expect(screen.queryByText(/Appearance/i)).toBeNull();
    expect(screen.queryByText(/Notifications/i)).toBeNull();
    expect(screen.queryByLabelText(/CLI path/i)).toBeNull();
  });

  // 透传环境变量表在控制台里编辑得动，与桌面端同一个编辑器（共享包的 EnvJsonField）。
  //
  // 它曾经被挡在外面：这张表不下发浏览器，读不到现有的键就不能整体保存——那会把用户
  // 自填的键连同密钥一起抹掉，而他还看不见。整表下发之后前提没了，同一份配置不该再
  // 因为入口不同而给出两种能力。
  //
  // builtin 是另一回事，仍然不给建：内置后端只跑在本机，控制台建出来的必然用不了。
  it("offers the same EnvJSON editor as the desktop in the console backend form", async () => {
    renderSettings();

    fireEvent.click(
      await screen.findByRole("tab", { name: "Engine profiles" }),
    );
    fireEvent.click(
      await screen.findByRole("button", { name: "Add First Profile" }),
    );
    const claudeCode = document.querySelector<HTMLButtonElement>(
      '[data-backend-type="claudecode"]',
    );
    expect(claudeCode).not.toBeNull();
    fireEvent.click(claudeCode!);

    expect(
      await screen.findByText("Advanced · Custom Environment Variables"),
    ).toBeTruthy();
    expect(document.querySelector('[data-backend-type="builtin"]')).toBeNull();
  });

  it("does not expose Hermes until the browser host can persist and authenticate it", async () => {
    renderSettings();

    fireEvent.click(
      await screen.findByRole("tab", { name: "Engine profiles" }),
    );
    fireEvent.click(
      await screen.findByRole("button", { name: "Add First Profile" }),
    );

    await waitFor(() =>
      expect(screen.queryByRole("radio", { name: /^Hermes/ })).toBeNull(),
    );

    // 从紧挨着 Hermes 的那一格出发：方向键要跳过隐藏的 Hermes（与 builtin）落到 OpenClaw。
    const beforeHermes = document.querySelector<HTMLButtonElement>(
      '[data-backend-type="antigravity"]',
    );
    expect(beforeHermes).not.toBeNull();
    fireEvent.click(beforeHermes!);
    fireEvent.keyDown(beforeHermes!, { key: "ArrowRight" });

    await waitFor(() =>
      expect(
        document
          .querySelector('[data-backend-type="openclaw"]')
          ?.getAttribute("aria-checked"),
      ).toBe("true"),
    );
    expect(screen.queryByTestId("hermes-fields")).toBeNull();
  });

  it("does not offer an existing Hermes row for editing through incomplete browser ports", async () => {
    const base = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, init) => {
      if (path === "/v1/engine/profiles") {
        return {
          profiles: [
            {
              sync_id: "profile-hermes",
              name: "Hidden Hermes backend",
              type: "hermes",
              provider_key: "",
              model_key: "",
              env_json: "{}",
              reasoning_effort: "",
              config: {},
              account_default: false,
              agent_count: 0,
            },
          ],
        };
      }
      return base(path, init);
    });
    renderSettings();

    fireEvent.click(
      await screen.findByRole("tab", { name: "Engine profiles" }),
    );

    expect(await screen.findByText("Add First Profile")).toBeTruthy();
    expect(screen.queryByText("Hidden Hermes backend")).toBeNull();
  });

  // 引擎配置编辑框里既没有 CLI 路径（那是设备上的覆盖，在设备页按设备设），也没有 Gateway
  // token（它只存在执行设备的本机安全存储里，浏览器既写不进也读不回）。
  it("offers neither a CLI path field nor a Gateway token field in the profile editor", async () => {
    renderSettings();

    fireEvent.click(
      await screen.findByRole("tab", { name: "Engine profiles" }),
    );
    fireEvent.click(
      await screen.findByRole("button", { name: "Add First Profile" }),
    );

    fireEvent.click(
      document.querySelector<HTMLButtonElement>(
        '[data-backend-type="claudecode"]',
      )!,
    );
    await screen.findByText("Advanced · Custom Environment Variables");
    expect(screen.queryByText("CLI Path")).toBeNull();
    expect(screen.queryByRole("button", { name: "Detect" })).toBeNull();

    fireEvent.click(
      document.querySelector<HTMLButtonElement>(
        '[data-backend-type="openclaw"]',
      )!,
    );
    expect(await screen.findByLabelText("Gateway WebSocket URL")).toBeTruthy();
    expect(screen.queryByLabelText("Gateway token")).toBeNull();
  });

  it("honestly explains that provider configuration can be saved before devices exist", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/auth/me") return session;
      if (path.startsWith("/v1/agent-sessions?")) return { total: 0 };
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/engine/providers") return { providers: [] };
      throw new Error(`unexpected api call: ${path}`);
    });
    renderSettings();

    expect(
      await screen.findByText(
        "Configuration stays in your account and will sync after you register a device.",
      ),
    ).toBeTruthy();
    expect(
      screen.getByText("Account configuration · synced to 0 devices"),
    ).toBeTruthy();
    // 供应商与机器无关，这一页照常可用。
    expect(await screen.findByText("Add First Provider")).toBeTruthy();
  });

  it("does not count an agrctl cli device as a device the configuration syncs to", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/auth/me") return session;
      if (path.startsWith("/v1/agent-sessions?")) return { total: 0 };
      if (path === "/v1/devices")
        return {
          devices: [{ id: 3, kind: "cli", name: "mac.local", online: false }],
        };
      if (path === "/v1/engine/providers") return { providers: [] };
      throw new Error(`unexpected api call: ${path}`);
    });
    renderSettings();

    expect(
      await screen.findByText("Account configuration · synced to 0 devices"),
    ).toBeTruthy();
    expect(
      screen.getByText(
        "Configuration stays in your account and will sync after you register a device.",
      ),
    ).toBeTruthy();
  });

  // 引擎配置不绑设备（规格 2026-11-25 决策 2）：账号里一台设备都没有也能先建好配置，
  // 设备登记后再按派发规则决定在哪跑。
  it("offers the create entry even before the account has any device", async () => {
    const base = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, init) => {
      if (path === "/v1/devices") return { devices: [] };
      return base(path, init);
    });
    renderSettings();

    fireEvent.click(
      await screen.findByRole("tab", { name: "Engine profiles" }),
    );

    expect(await screen.findByText("Add First Profile")).toBeTruthy();
    expect(screen.queryByText("Register a device first")).toBeNull();
  });

  // 组织页引擎选择弹层「新建引擎配置」落到这里：深链直接打开新建编辑框（选类型那一步），
  // 不让用户再点一次「新建」。
  it("opens the create editor straight away when linked with create=1", async () => {
    renderSettings("/settings?tab=engine-profiles&create=1");

    await waitFor(() =>
      expect(
        document.querySelector('[data-backend-type="claudecode"]'),
      ).not.toBeNull(),
    );
  });

  it("does not open the create editor on a plain engine-profiles link", async () => {
    renderSettings("/settings?tab=engine-profiles");

    expect(await screen.findByText("Add First Profile")).toBeTruthy();
    expect(
      document.querySelector('[data-backend-type="claudecode"]'),
    ).toBeNull();
  });

  // 规格 2026-12-18「自动添加 · 控制台」：账号从没有过引擎配置时，打开这一页就按在线设备
  // 已装的 CLI 建好；判断与默认值在共享包，这里只守「页面真的接上了」。
  it("Given an account without engine profiles and an online device with claude, When the page opens, Then a profile is created and the notice names the device", async () => {
    const base = mockedApi.getMockImplementation()!;
    const created: Array<Record<string, unknown>> = [];
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (path !== "/v1/engine/profiles") return base(path, init);
      if (init?.method !== "POST") return { profiles: created };
      const row = {
        ...JSON.parse(String(init.body)),
        sync_id: "ep-1",
        account_default: true,
        agent_count: 0,
      };
      created.push(row);
      return row;
    });
    relay.request.mockResolvedValue({
      items: [{ backendType: "claudecode", status: "recognized" }],
    });
    renderSettings("/settings?tab=engine-profiles");

    expect(
      await screen.findByText("Added Claude Code CLI from the scan of Builder"),
    ).toBeTruthy();
    expect(created).toHaveLength(1);
    expect(created[0]).toMatchObject({
      type: "claudecode",
      env_json: '{"IS_SANDBOX":"1"}',
      config: { defaultPermissionMode: "bypassPermissions" },
    });
    expect(screen.getByRole("button", { name: "Scan CLIs" })).toBeTruthy();
    relay.request.mockReset();
  });

  // 引擎配置那一节在 URL 里是 engine-profiles：页面里唯一由两个词拼成的分段值，
  // 页面内识别、URL 与 i18n 键三处同一个值。旧值 backends 没有别名，跟任何不认识的
  // 值一样落回默认那一节（供应商）。
  it("opens engine profiles from ?tab=engine-profiles and gives ?tab=backends no alias", async () => {
    const direct = renderSettings("/settings?tab=engine-profiles");
    const profiles = await screen.findByRole("tab", {
      name: "Engine profiles",
    });
    await waitFor(() =>
      expect(profiles.getAttribute("aria-selected")).toBe("true"),
    );
    direct.unmount();

    renderSettings("/settings?tab=backends");
    const providers = await screen.findByRole("tab", { name: "LLM providers" });
    await waitFor(() =>
      expect(providers.getAttribute("aria-selected")).toBe("true"),
    );
  });

  it("writes the section into the address the phone uses too, so reload and back land on the same section", async () => {
    const selected = () =>
      screen.getByRole("tab", { selected: true }).textContent;
    const first = renderSettings();
    await screen.findByRole("tab", { name: "LLM providers", selected: true });

    fireEvent.click(screen.getByRole("tab", { name: "Engine profiles" }));
    await waitFor(() => expect(selected()).toBe("Engine profiles"));
    const where = screen.getByTestId("where").textContent!;
    expect(where).toBe("/settings?section=engine-profiles");

    fireEvent.click(screen.getByText("browser-back"));
    await waitFor(() => expect(selected()).toBe("LLM providers"));
    first.unmount();

    renderSettings(where);
    expect(
      await screen.findByRole("tab", {
        name: "Engine profiles",
        selected: true,
      }),
    ).toBeTruthy();
  });

  it("the empty provider list links to the engine profiles section", async () => {
    renderSettings();
    fireEvent.click(
      await screen.findByRole("button", { name: "Go to engine profiles" }),
    );
    await waitFor(() =>
      expect(
        screen
          .getByRole("tab", { name: "Engine profiles" })
          .getAttribute("aria-selected"),
      ).toBe("true"),
    );
  });

  it("shows who can reach a provider with account device names and saves a narrowed reach through the provider PATCH", async () => {
    const calls: Array<{ path: string; init?: RequestInit }> = [];
    const provider = (reach: { mode: string; devices?: string[] }) => ({
      provider_key: "anthropic-main",
      name: "Anthropic",
      type: "anthropic",
      base_url: "",
      masked_tail: "1234",
      default_model_key: "",
      enabled: true,
      models: [],
      reach,
    });
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      calls.push({ path, init });
      if (path === "/v1/auth/me") return session;
      if (path.startsWith("/v1/agent-sessions?")) return { total: 0 };
      if (path === "/v1/devices") return { devices: [agentred] };
      if (path === "/v1/engine/providers") {
        return {
          providers: [provider({ mode: "devices", devices: ["fp-a", "fp-b"] })],
        };
      }
      if (path === "/v1/engine/device-prefs") {
        return {
          devices: [
            {
              device_id: 2,
              fingerprint: "fp-a",
              name: "Builder",
              kind: "agentred",
              labels: [],
            },
            {
              device_id: 3,
              fingerprint: "fp-b",
              name: "Studio",
              kind: "desktop",
              labels: [],
            },
          ],
        };
      }
      if (path === "/v1/engine/providers/anthropic-main") {
        return provider(JSON.parse(String(init?.body)).reach);
      }
      throw new Error(`unexpected api call: ${path}`);
    });
    renderSettings();

    const group = await screen.findByRole("group", { name: "Who can reach" });
    expect(await within(group).findByText("Studio")).toBeTruthy();

    fireEvent.click(
      within(group).getByRole("button", { name: "Remove Studio" }),
    );

    await waitFor(() => {
      const patch = calls.find((call) => call.init?.method === "PATCH");
      expect(JSON.parse(String(patch?.init?.body))).toEqual({
        reach: { mode: "devices", devices: ["fp-a"] },
      });
    });
  });

  it("shows the real no-online-agentred reason when a provider test cannot run", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/auth/me") return session;
      if (path.startsWith("/v1/agent-sessions?")) return { total: 0 };
      if (path === "/v1/devices") return { devices: [] };
      if (path === "/v1/engine/providers") {
        return {
          providers: [
            {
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
                },
              ],
            },
          ],
        };
      }
      throw new Error(`unexpected api call: ${path}`);
    });
    renderSettings();

    fireEvent.click(
      await screen.findByRole("button", { name: "Test Anthropic" }),
    );
    expect(
      await screen.findByText(
        /No online compute node is available\. Start or reconnect one of your devices and try again\./,
      ),
    ).toBeTruthy();
    expect(screen.queryByText(/connection succeeded/i)).toBeNull();
  });
});

// ── 跟着账号通道走（S5：Problem 9「陈旧页面整表覆盖」的另一半）──────────────
//
// 供应商/后端面板本身只在 refreshSignal 变化时重拉（共享包 D5 已经测过「重拉不
// 打断正在编辑的弹窗」）；这里只验证控制台把哪类信号接到了 refreshSignal 上。
describe("Settings: 跟着账号通道走", () => {
  it("同步版本信号让供应商面板重拉列表；设备上下线那一类不会", async () => {
    renderSettings();
    await screen.findByText("Add First Provider");
    mockedApi.mockClear();

    // 不认识的那一类（这里是设备上下线）不该让供应商列表重拉一遍。
    deliver(accountChannel.AccountChannelDevicePresence);
    await waitFor(() => expect(pathsCalled().length).toBeGreaterThan(0));
    expect(pathsCalled()).not.toContain("/v1/engine/providers");
    mockedApi.mockClear();

    deliver(accountChannel.AccountChannelSyncVersion);
    await waitFor(() =>
      expect(pathsCalled()).toContain("/v1/engine/providers"),
    );
  });

  it("同步版本信号让引擎配置面板重拉列表；设备上下线那一类不会", async () => {
    // 列表里要有一份：空列表会触发自动添加，它随后还要重读列表，会混进下面的断言。
    const base = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, init) =>
      path === "/v1/engine/profiles"
        ? {
            profiles: [
              {
                sync_id: "profile-codex",
                name: "My codex",
                type: "codex",
                provider_key: "",
                model_key: "",
                env_json: "{}",
                reasoning_effort: "",
                config: {},
                account_default: true,
                agent_count: 0,
              },
            ],
          }
        : base(path, init),
    );
    renderSettings();
    fireEvent.click(
      await screen.findByRole("tab", { name: "Engine profiles" }),
    );
    await screen.findByText("My codex");
    mockedApi.mockClear();

    deliver(accountChannel.AccountChannelDevicePresence);
    await waitFor(() => expect(pathsCalled().length).toBeGreaterThan(0));
    expect(pathsCalled()).not.toContain("/v1/engine/profiles");
    mockedApi.mockClear();

    deliver(accountChannel.AccountChannelSyncVersion);
    await waitFor(() => expect(pathsCalled()).toContain("/v1/engine/profiles"));
  });

  it("passes the CLI models port so a codex profile's editor lists models relayed from a device that can run it", async () => {
    relay.request.mockResolvedValue({
      models: [
        {
          value: "gpt-6-luna",
          displayName: "GPT-6 Luna",
          modelId: "gpt-6-luna",
          group: "",
          legacy: false,
        },
      ],
      effectiveValue: "gpt-6-luna",
      effectiveModelId: "gpt-6-luna",
    });
    const base = mockedApi.getMockImplementation()!;
    mockedApi.mockImplementation(async (path, init) => {
      if (path === "/v1/engine/profiles") {
        return {
          profiles: [
            {
              sync_id: "profile-codex",
              name: "My codex",
              type: "codex",
              provider_key: "",
              model_key: "",
              env_json: "{}",
              reasoning_effort: "",
              config: {},
              account_default: true,
              agent_count: 0,
            },
          ],
        };
      }
      if (
        path ===
        "/v1/workspace/engine-profile-availability?engine_sync_id=profile-codex"
      ) {
        return {
          devices: [
            {
              device_id: 2,
              device_fingerprint: "agentred-b",
              device_name: "Builder",
              kind: "agentred",
              eligible: true,
              chosen: false,
              version: "0.40.0",
              reason: { code: "", last_seen: 0, labels: [] },
            },
          ],
        };
      }
      if (path === "/v1/engine/device-cli-paths") return { cli_paths: [] };
      return base(path, init);
    });
    renderSettings();

    fireEvent.click(
      await screen.findByRole("tab", { name: "Engine profiles" }),
    );
    fireEvent.click(
      await screen.findByRole("button", { name: "Edit My codex" }),
    );

    await waitFor(() =>
      expect(relay.request).toHaveBeenCalledWith(
        rpcMethods.cliModelsList,
        expect.objectContaining({ backendType: "codex" }),
      ),
    );
    fireEvent.click(
      await screen.findByRole("button", { name: "Model binding" }),
    );
    expect(
      (await screen.findAllByRole("option", { name: /GPT-6 Luna/ })).length,
    ).toBeGreaterThan(0);
  });

  it("hides Fetch models in the Create Provider dialog and empty copy mentions only adding", async () => {
    renderSettings();

    fireEvent.click(
      await screen.findByRole("button", { name: "Add First Provider" }),
    );

    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).queryByRole("button", { name: /Fetch models/i }),
    ).toBeNull();
    expect(
      within(dialog).getByText(
        "No models yet. Use Add model to enter one manually.",
      ),
    ).toBeTruthy();
  });
});

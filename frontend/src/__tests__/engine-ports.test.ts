import type { EngineSettingsPorts } from "@agentre-hub/agentre-ui";
import {
  ErrCodeProviderLeaseUnavailable,
  rpcMethods,
} from "@agentre-hub/agentre-wire";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { api, ApiError, ApiTimeoutError, ApiUnavailableError } from "@/lib/api";
import i18n from "@/i18n";
import { relayClientPool } from "@/lib/relayClientPool";
import {
  createBrowserEngineSettingsPorts,
  SCAN_TIMEOUT_MS,
} from "@/lib/enginePorts";
import { ensureRelayTicket } from "@/lib/relayTicket";
import { syncVersionsDetails } from "./helpers/sync-versions";

const relay = vi.hoisted(() => ({
  connect: vi.fn(),
  request: vi.fn(),
  close: vi.fn(),
  targets: [] as string[],
}));

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

vi.mock("@/lib/relayTicket", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/relayTicket")>();
  return { ...actual, ensureRelayTicket: vi.fn() };
});

vi.mock("@/lib/relayClient", () => ({
  RelayClient: class {
    constructor(options: { target: string }) {
      relay.targets.push(options.target);
    }
    connect = relay.connect;
    request = relay.request;
    close = relay.close;
  },
}));

/**
 * 中继开到了哪台机器：通道声明的目标就是被检测的那一台。
 *
 * URL 上已经没有目标了（决策 10）——一个账号一条连接，目标由每条虚拟通道自己声明。
 */
function relayTargets(): string[] {
  return relay.targets.map((target) => target.replace(/^machine:/, ""));
}

const mockedApi = vi.mocked(api);
const mockedEnsureRelayTicket = vi.mocked(ensureRelayTicket);

function ports() {
  return createBrowserEngineSettingsPorts({
    noOnlineAgentredReason: "No online agentred is available.",
    builtinUnsupportedReason: "Built-in backends cannot be created here.",
    unsupportedBackendReason: "This backend type is unavailable here.",
    noRunnableDeviceReason: "No device can run this engine profile right now.",
    providerLeaseUnavailableReason:
      "Credential lease expired and the account server is unreachable.",
  });
}

beforeEach(() => {
  // 中继连接是池化的（relayClientPool）：不收掉的话，上一条用例建的那条会被下一条
  // 借走，于是「拨了哪几台」「建了几条」这些断言全部读到上一条的残留。
  relayClientPool.closeAll();
  mockedApi.mockReset();
  mockedEnsureRelayTicket.mockReset();
  relay.connect.mockReset();
  relay.request.mockReset();
  relay.close.mockReset();
  relay.targets.length = 0;
  relay.connect.mockResolvedValue(undefined);
  mockedEnsureRelayTicket.mockResolvedValue({
    accessToken: "ticket",
    expiresAt: Date.now() + 120_000,
    peerFingerprint: "browser-fp",
    clientName: "Browser",
  });
});

/** /v1/devices 的真实形状（server 契约）：一台离线桌面端、一台在线 agentred、一个浏览器。 */
function devicesResponse() {
  return {
    devices: [
      {
        id: 1,
        name: "Studio",
        kind: "desktop",
        platform: "darwin",
        version: "1.0.0",
        fingerprint: "desktop-a",
        last_seen_at: 1,
        status: 1,
        online: false,
        is_this_device: false,
      },
      {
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
      },
      {
        id: 3,
        name: "Chrome",
        kind: "web",
        platform: "web",
        version: "",
        fingerprint: "browser-c",
        last_seen_at: 3,
        status: 1,
        online: true,
        is_this_device: true,
      },
    ],
  };
}

/** /v1/engine/profiles 的一行（server 契约 internal/api/engine.EngineProfile）。 */
function profileDTO(fields: Record<string, unknown> & { sync_id: string }) {
  return {
    name: "Claude Code",
    type: "claudecode",
    provider_key: "",
    model_key: "",
    env_json: "",
    reasoning_effort: "",
    config: {},
    account_default: false,
    agent_count: 0,
    ...fields,
  };
}

const AVAILABILITY_PATH =
  "/v1/workspace/engine-profile-availability?engine_sync_id=";

/** 「各设备上」的应答：一台离线桌面端、一台能跑的 agentred（版本 2.1.0）。 */
function availabilityResponse() {
  return {
    devices: [
      {
        device_id: 1,
        device_fingerprint: "desktop-a",
        device_name: "Studio",
        kind: "desktop",
        eligible: false,
        chosen: false,
        version: "",
        reason: {
          code: "offline",
          last_seen: 1700,
          runtime: "",
          labels: [],
          project: "",
          provider: "",
          engine: "",
        },
      },
      {
        device_id: 2,
        device_fingerprint: "agentred-b",
        device_name: "Builder",
        kind: "agentred",
        eligible: true,
        chosen: false,
        version: "2.1.0",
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
  };
}

type Call = { path: string; init?: RequestInit };

/** 按路径应答；记下每一次调用，未知路径一律报错（漏改的旧端点在这里现形）。 */
function serve(
  routes: Record<string, (init?: RequestInit) => unknown>,
): Call[] {
  const calls: Call[] = [];
  mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
    calls.push({ path, init });
    const method = init?.method ?? "GET";
    const handler = routes[`${method} ${path}`];
    if (!handler) throw new Error(`unexpected api call: ${method} ${path}`);
    return handler(init);
  });
  return calls;
}

function bodyOf(calls: Call[], method: string, path: string): unknown {
  const call = calls.find(
    (c) => (c.init?.method ?? "GET") === method && c.path === path,
  );
  if (!call) throw new Error(`no ${method} ${path}`);
  return JSON.parse(String(call.init?.body));
}

describe("browser engine settings ports · engine profiles", () => {
  it("lists engine profiles as views with the account-default mark and member count, and nothing device-bound", async () => {
    const calls = serve({
      "GET /v1/engine/profiles": () => ({
        profiles: [
          profileDTO({
            sync_id: "eng-1",
            name: "Claude",
            provider_key: "anthropic-main",
            model_key: "sonnet",
            reasoning_effort: "high",
            env_json: '{"MY_TOKEN":"s3cret"}',
            config: {
              modelRoutes: {
                OPUS: { providerKey: "anthropic-main", modelKey: "sonnet" },
              },
              defaultPermissionMode: "acceptEdits",
              openclawGatewayUrl: "wss://gw",
            },
            account_default: true,
            agent_count: 3,
          }),
          profileDTO({ sync_id: "eng-2", type: "codex", config: null }),
        ],
      }),
      "GET /v1/engine/providers": () => ({
        providers: [
          {
            provider_key: "anthropic-main",
            name: "Anthropic",
            type: "anthropic",
            base_url: "",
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
      }),
    });

    const [first, second] = await ports().listEngineProfiles();

    expect(first).toMatchObject({
      syncId: "eng-1",
      name: "Claude",
      type: "claudecode",
      isAccountDefault: true,
      agentCount: 3,
      llmProviderName: "Anthropic",
      llmProviderModel: "Sonnet",
      llmProviderActive: true,
      reasoningEffort: "high",
      envJson: '{"MY_TOKEN":"s3cret"}',
      modelRoutes: {
        OPUS: { providerKey: "anthropic-main", modelKey: "sonnet" },
      },
      defaultPermissionMode: "acceptEdits",
      openClawGatewayUrl: "wss://gw",
    });
    // 没写过 config（null）的配置读作「没配」，不是崩溃。
    expect(second).toMatchObject({
      syncId: "eng-2",
      isAccountDefault: false,
      modelRoutes: {},
      defaultPermissionMode: "",
    });
    // 引擎配置没有设备：视图里不出现任何设备字段，也不去读设备表或按设备的旧端点。
    expect(Object.keys(first)).not.toContain("deviceId");
    expect(calls.map((c) => c.path)).toEqual(
      expect.not.arrayContaining([
        "/v1/devices",
        "/v1/engine/backends",
        "/v1/engine/cli-overlays",
      ]),
    );
  });

  it("creates a profile without any device and refuses built-in or unsupported types before transport", async () => {
    const calls = serve({
      "POST /v1/engine/profiles": () =>
        profileDTO({ sync_id: "eng-new", name: "Codex", type: "codex" }),
      "GET /v1/engine/providers": () => ({ providers: [] }),
    });
    const adapter = ports();

    const created = await adapter.createEngineProfile({
      type: "codex",
      name: "Codex",
      llmProviderKey: "openai-main",
      llmModelKey: "gpt-5",
      reasoningEffort: "high",
      envJson: "{}",
      defaultPermissionMode: "acceptEdits",
    });

    expect(created.syncId).toBe("eng-new");
    expect(bodyOf(calls, "POST", "/v1/engine/profiles")).toEqual({
      type: "codex",
      name: "Codex",
      provider_key: "openai-main",
      model_key: "gpt-5",
      env_json: "{}",
      reasoning_effort: "high",
      config: { defaultPermissionMode: "acceptEdits" },
    });

    await expect(
      adapter.createEngineProfile({ type: "builtin", name: "Built-in" }),
    ).rejects.toThrow("Built-in backends cannot be created here.");
    await expect(
      adapter.createEngineProfile({ type: "hermes", name: "Hermes" }),
    ).rejects.toThrow("This backend type is unavailable here.");
    expect(
      calls.filter((c) => c.init?.method === "POST").map((c) => c.path),
    ).toEqual(["/v1/engine/profiles"]);
  });

  it("patches only the changed fields, never the type or a device", async () => {
    const calls = serve({
      "GET /v1/engine/profiles": () => ({
        profiles: [profileDTO({ sync_id: "eng-1", name: "Old" })],
      }),
      "GET /v1/engine/providers": () => ({ providers: [] }),
      "PATCH /v1/engine/profiles/eng-1": () =>
        profileDTO({ sync_id: "eng-1", name: "New" }),
    });
    const adapter = ports();
    const [listed] = await adapter.listEngineProfiles();

    await adapter.updateEngineProfile(listed.id, {
      type: "claudecode",
      name: "New",
      changedFields: ["name"],
    });
    expect(bodyOf(calls, "PATCH", "/v1/engine/profiles/eng-1")).toEqual({
      name: "New",
    });

    calls.length = 0;
    await adapter.updateEngineProfile(listed.id, {
      type: "claudecode",
      name: "New",
      defaultPermissionMode: "",
      modelRoutes: {},
      changedFields: ["config.defaultPermissionMode"],
    });
    // config 带则整体替换：清空后发 {}，不是一包空串键。
    expect(bodyOf(calls, "PATCH", "/v1/engine/profiles/eng-1")).toEqual({
      config: {},
    });
  });

  it("deletes by sync id", async () => {
    const calls = serve({
      "GET /v1/engine/profiles": () => ({
        profiles: [profileDTO({ sync_id: "eng/1" })],
      }),
      "GET /v1/engine/providers": () => ({ providers: [] }),
      "DELETE /v1/engine/profiles/eng%2F1": () => ({
        references: { agents: [], departments: [] },
      }),
    });
    const adapter = ports();
    const [listed] = await adapter.listEngineProfiles();

    await adapter.deleteEngineProfile(listed.id);

    expect(calls.at(-1)).toMatchObject({
      path: "/v1/engine/profiles/eng%2F1",
      init: { method: "DELETE" },
    });
  });

  it("lists who references a profile and moves the account default", async () => {
    const calls = serve({
      "GET /v1/engine/profiles": () => ({
        profiles: [profileDTO({ sync_id: "eng-1" })],
      }),
      "GET /v1/engine/providers": () => ({ providers: [] }),
      "GET /v1/engine/profiles/eng-1/references": () => ({
        agents: [{ sync_id: "agent-1", name: "前端" }],
        departments: [{ sync_id: "dept-1", name: "研发部" }],
      }),
      "PUT /v1/engine/profiles/eng-1/account-default": () => ({}),
    });
    const adapter = ports();
    const [listed] = await adapter.listEngineProfiles();

    const refs = await adapter.engineProfiles.references(listed.id);
    expect(refs.agents.map((a) => a.name)).toEqual(["前端"]);
    expect(refs.departments.map((d) => d.name)).toEqual(["研发部"]);
    // 两类引用的 id 互不相撞（各自由同步标识派生）。
    expect(refs.agents[0].id).not.toBe(refs.departments[0].id);

    await adapter.engineProfiles.setAccountDefault(listed.id);
    expect(
      calls.some(
        (c) =>
          c.path === "/v1/engine/profiles/eng-1/account-default" &&
          c.init?.method === "PUT",
      ),
    ).toBe(true);
  });

  it("reads the per-device verdict from the server's dispatch evaluation", async () => {
    serve({
      "GET /v1/engine/profiles": () => ({
        profiles: [profileDTO({ sync_id: "eng-1" })],
      }),
      "GET /v1/engine/providers": () => ({ providers: [] }),
      [`GET ${AVAILABILITY_PATH}eng-1`]: () => availabilityResponse(),
    });
    const adapter = ports();
    const [listed] = await adapter.listEngineProfiles();

    const rows = await adapter.engineProfiles.deviceStatus(listed.id);

    expect(rows).toEqual([
      {
        fingerprint: "desktop-a",
        name: "Studio",
        kind: "desktop",
        version: undefined,
        eligible: false,
        reason: {
          code: "offline",
          lastSeen: 1700,
          runtime: "",
          labels: [],
          project: "",
          provider: "",
          engine: "",
        },
      },
      {
        fingerprint: "agentred-b",
        name: "Builder",
        kind: "agentred",
        version: "2.1.0",
        eligible: true,
        reason: undefined,
      },
    ]);
  });

  it("tests a saved profile on the first device that can run it, and refuses when none can", async () => {
    let availability = availabilityResponse();
    serve({
      "GET /v1/engine/profiles": () => ({
        profiles: [
          profileDTO({
            sync_id: "eng-1",
            provider_key: "anthropic-main",
            model_key: "sonnet",
          }),
        ],
      }),
      "GET /v1/engine/providers": () => ({ providers: [] }),
      [`GET ${AVAILABILITY_PATH}eng-1`]: () => availability,
    });
    relay.request.mockResolvedValue({ ok: true, message: "ok" });
    const adapter = ports();
    const [listed] = await adapter.listEngineProfiles();

    await expect(
      adapter.testEngineProfile!({
        id: listed.id,
        type: "claudecode",
        name: "x",
      }),
    ).resolves.toMatchObject({ ok: true });
    expect(relayTargets()).toEqual(["agentred-b"]);
    expect(relay.request).toHaveBeenCalledWith(rpcMethods.engineTest, {
      providerKey: "anthropic-main",
      modelKey: "sonnet",
    });

    relay.request.mockClear();
    availability = {
      devices: availabilityResponse().devices.map((d) => ({
        ...d,
        eligible: false,
      })),
    };
    await expect(
      adapter.testEngineProfile!({
        id: listed.id,
        type: "claudecode",
        name: "x",
      }),
    ).rejects.toThrow("No device can run this engine profile right now.");
    expect(relay.request).not.toHaveBeenCalled();
  });

  it("lists CLI models on the first runnable device with that device's CLI path for the runtime", async () => {
    let availability = availabilityResponse();
    serve({
      "GET /v1/engine/profiles": () => ({
        profiles: [
          profileDTO({
            sync_id: "eng-codex",
            type: "codex",
            reasoning_effort: "high",
            config: { defaultPermissionMode: "acceptEdits" },
          }),
        ],
      }),
      "GET /v1/engine/providers": () => ({ providers: [] }),
      [`GET ${AVAILABILITY_PATH}eng-codex`]: () => availability,
      "GET /v1/engine/device-cli-paths": () => ({
        cli_paths: [
          {
            runtime: "claudecode",
            fingerprint: "agentred-b",
            cli_path: "/x/claude",
          },
          {
            runtime: "codex",
            fingerprint: "desktop-a",
            cli_path: "/x/codex-other",
          },
          {
            runtime: "codex",
            fingerprint: "agentred-b",
            cli_path: "/custom/codex",
          },
        ],
      }),
    });
    relay.request.mockResolvedValue({
      models: [
        {
          value: "gpt-x",
          displayName: "GPT X",
          modelId: "gpt-x",
          group: "",
          legacy: false,
        },
      ],
    });
    const adapter = ports();
    const [listed] = await adapter.listEngineProfiles();

    const catalog = await adapter.engineProfiles.listCLIModels!({
      engineProfileId: listed.id,
      refresh: true,
    });

    expect(catalog.models[0].value).toBe("gpt-x");
    expect(relayTargets()).toEqual(["agentred-b"]);
    expect(relay.request).toHaveBeenCalledWith(
      rpcMethods.cliModelsList,
      expect.objectContaining({
        backendType: "codex",
        cliPath: "/custom/codex",
        reasoningEffort: "high",
        defaultPermissionMode: "acceptEdits",
      }),
    );

    relay.request.mockClear();
    availability = { devices: [] };
    await expect(
      adapter.engineProfiles.listCLIModels!({
        engineProfileId: listed.id,
        refresh: true,
      }),
    ).rejects.toThrow("No device can run this engine profile right now.");
    expect(relay.request).not.toHaveBeenCalled();
  });

  it("offers no device-local capabilities: a browser holds no credentials and has no PATH", () => {
    const adapter = ports();
    expect(adapter.hasLocalDevice).toBeFalsy();
    // 名字必须是端口上真有的：端口改了名而这里没跟上时，断言会一直成立却什么都没查。
    const deviceLocal = [
      "createOpenClawEngineProfile",
      "updateOpenClawEngineProfile",
      "testOpenClawEngineProfile",
      "listHermesAuthProviders",
      "loginHermes",
      "logoutHermes",
      "engineProfileCredentialStatus",
      "resolveBackendCLIPath",
    ] as const satisfies readonly (keyof EngineSettingsPorts)[];
    for (const name of deviceLocal) {
      expect(adapter[name], name).toBeUndefined();
    }
    expect(adapter.canEditEnvJSON).toBe(true);
  });
});

describe("browser engine settings ports · provider reach", () => {
  function providerDTO(
    reach: { mode: string; devices?: string[] } = { mode: "any" },
  ) {
    return {
      provider_key: "anthropic-main",
      name: "Anthropic",
      type: "anthropic",
      base_url: "",
      masked_tail: "1234",
      default_model_key: "",
      enabled: true,
      models: [],
      reach,
    };
  }

  it("reads reach from the provider", async () => {
    const stored: { reach: { mode: string; devices?: string[] } } = {
      reach: { mode: "any" },
    };
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/engine/providers") {
        return { providers: [providerDTO(stored.reach)] };
      }
      throw new Error(`unexpected api call: ${path}`);
    });
    const adapter = ports();
    const [provider] = await adapter.listProviders();

    expect(await adapter.providerReach!.get(provider.id)).toEqual({
      mode: "any",
      devices: [],
    });

    stored.reach = { mode: "devices", devices: ["fp-box"] };
    expect(await adapter.providerReach!.get(provider.id)).toEqual({
      mode: "devices",
      devices: ["fp-box"],
    });
  });

  // 空的或不认识的模式是坏数据，没有一台设备连得到（dispatch.Reachable）；界面也不能显示成
  // 「任何设备」——那样用户以为在用，其实每台都被拒绝。
  it.each(["", "everyone"])(
    "shows an unknown mode (%j) as only these devices with none selected",
    async (mode) => {
      mockedApi.mockImplementation(async (path: string) => {
        if (path === "/v1/engine/providers") {
          return { providers: [providerDTO({ mode, devices: ["fp-box"] })] };
        }
        throw new Error(`unexpected api call: ${path}`);
      });
      const adapter = ports();
      const [provider] = await adapter.listProviders();

      expect(await adapter.providerReach!.get(provider.id)).toEqual({
        mode: "devices",
        devices: [],
      });
    },
  );

  it("writes reach with a provider PATCH that carries nothing else and returns what the server stored", async () => {
    const calls: Array<{ path: string; init?: RequestInit }> = [];
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      calls.push({ path, init });
      if (path === "/v1/engine/providers" && !init) {
        return { providers: [providerDTO()] };
      }
      if (path === "/v1/engine/providers/anthropic-main") {
        return providerDTO({ mode: "devices", devices: ["fp-mac"] });
      }
      throw new Error(`unexpected api call: ${path}`);
    });
    const adapter = ports();
    const [provider] = await adapter.listProviders();

    const result = await adapter.providerReach!.set(provider.id, {
      mode: "devices",
      devices: ["fp-mac"],
    });

    const patch = calls.find((call) => call.init?.method === "PATCH");
    expect(JSON.parse(String(patch?.init?.body))).toEqual({
      reach: { mode: "devices", devices: ["fp-mac"] },
    });
    expect(result).toEqual({ mode: "devices", devices: ["fp-mac"] });
  });

  it("offers the account's dispatch devices in account order for the picker", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/engine/device-prefs") {
        return {
          devices: [
            {
              device_id: 2,
              fingerprint: "fp-box",
              name: "box",
              kind: "agentred",
              labels: [],
            },
            {
              device_id: 1,
              fingerprint: "fp-mac",
              name: "mac",
              kind: "desktop",
              labels: null,
            },
          ],
        };
      }
      throw new Error(`unexpected api call: ${path}`);
    });

    expect(await ports().providerReach!.devices()).toEqual([
      { fingerprint: "fp-box", name: "box", kind: "agentred" },
      { fingerprint: "fp-mac", name: "mac", kind: "desktop" },
    ]);
  });
});

describe("browser engine settings ports · providers", () => {
  it("never sends enabled when creating a provider", async () => {
    const calls: Array<{ path: string; init?: RequestInit }> = [];
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      calls.push({ path, init });
      if (path === "/v1/engine/providers") {
        return {
          provider_key: "anthropic-main",
          name: "Anthropic",
          type: "anthropic",
          base_url: "",
          masked_tail: "1234",
          default_model_key: "sonnet",
          enabled: false,
          models: [],
        };
      }
      throw new Error(`unexpected api call: ${path}`);
    });

    await ports().createProvider({
      name: "Anthropic",
      type: "anthropic",
      apiKey: "sk-secret",
      enabled: true,
      // 共享表单的形状：模型只有 modelId，默认模型按 modelId 指定。
      models: [{ modelId: "claude-sonnet-4", name: "Sonnet" }],
      defaultModelId: "claude-sonnet-4",
    } as never);

    const post = calls.find((call) => call.init?.method === "POST");
    expect(post?.path).toBe("/v1/engine/providers");
    const body = JSON.parse(String(post?.init?.body));
    expect(body).not.toHaveProperty("enabled");
    expect(body).toMatchObject({
      name: "Anthropic",
      type: "anthropic",
      api_key: "sk-secret",
      // 服务端据此启用新建的供应商：默认模型键必须就是这批模型里已启用的那一个。
      default_model_key: "claude-sonnet-4",
      models: [{ model_key: "claude-sonnet-4", enabled: true }],
    });
  });

  it("shows the server's refusal message when a create is rejected", async () => {
    mockedApi.mockRejectedValue(
      new ApiError(
        30923,
        "create the provider, add a model, then enable it",
        400,
      ),
    );

    await expect(
      ports().createProvider({
        name: "Anthropic",
        type: "anthropic",
        apiKey: "sk-secret",
      } as never),
    ).rejects.toThrow("create the provider, add a model, then enable it");
  });

  it("does not send the masked credential back when editing a provider", async () => {
    const calls: Array<{ path: string; init?: RequestInit }> = [];
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      calls.push({ path, init });
      if (path === "/v1/engine/providers" && !init) {
        return {
          providers: [
            {
              provider_key: "anthropic-main",
              name: "Anthropic",
              type: "anthropic",
              base_url: "https://api.anthropic.com",
              masked_tail: "1234",
              default_model_key: "",
              enabled: true,
              models: [],
            },
          ],
        };
      }
      if (path === "/v1/engine/providers/anthropic-main") {
        return {
          provider_key: "anthropic-main",
          name: "Anthropic Updated",
          type: "anthropic",
          base_url: "https://api.anthropic.com",
          masked_tail: "1234",
          default_model_key: "",
          enabled: true,
          models: [],
        };
      }
      throw new Error(`unexpected api call: ${path}`);
    });

    const adapter = ports();
    const [provider] = await adapter.listProviders();
    await adapter.updateProvider(provider.id, {
      type: "anthropic",
      name: "Anthropic Updated",
      baseUrl: "https://api.anthropic.com",
      apiKey: provider.maskedApiKey,
    });

    const patch = calls.find((call) => call.init?.method === "PATCH");
    expect(patch?.path).toBe("/v1/engine/providers/anthropic-main");
    expect(JSON.parse(String(patch?.init?.body))).not.toHaveProperty("api_key");
  });

  /**
   * 单模型写入端点（S3）：启停一个模型只经 PATCH .../models/:model_key，请求体
   * 只带 {enabled}，绝不把整份 models 数组经供应商 PATCH 带回去——那条路正是
   * Problem 9「陈旧页面整表覆盖」的根：浏览器缓存的模型列表一旦过期，回发整表
   * 会把其它设备并发加的/改的模型悄悄撤回。
   */
  it("toggles one model through the single-model PATCH endpoint, never the whole models list", async () => {
    const calls: Array<{ path: string; init?: RequestInit }> = [];
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      calls.push({ path, init });
      if (path === "/v1/engine/providers" && !init) {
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
                {
                  model_key: "haiku",
                  model_id: "claude-haiku",
                  name: "Haiku",
                  enabled: true,
                },
              ],
            },
          ],
        };
      }
      if (path === "/v1/engine/providers/anthropic-main/models/haiku") {
        return {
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
            {
              model_key: "haiku",
              model_id: "claude-haiku",
              name: "Haiku",
              enabled: false,
            },
          ],
        };
      }
      throw new Error(`unexpected api call: ${path}`);
    });

    const adapter = ports();
    const [provider] = await adapter.listProviders();
    const models = await adapter.listModels(provider.id);
    const haiku = models.find((model) => model.modelKey === "haiku")!;
    await adapter.setModelEnabled(haiku.id, false);

    const modelPatch = calls.find(
      (call) => call.init?.method === "PATCH" && call.path.includes("/models/"),
    );
    expect(modelPatch?.path).toBe(
      "/v1/engine/providers/anthropic-main/models/haiku",
    );
    expect(JSON.parse(String(modelPatch?.init?.body))).toEqual({
      enabled: false,
    });
    // 整份供应商 PATCH（不带 /models/ 的那条）绝不该发生——那才是旧的
    // mutateModels 整表回发路径。
    expect(
      calls.some(
        (call) =>
          call.init?.method === "PATCH" && !call.path.includes("/models/"),
      ),
    ).toBe(false);
  });

  it("adds and deletes a model through the single-model POST/DELETE endpoints", async () => {
    const calls: Array<{ path: string; init?: RequestInit }> = [];
    const providerBase = {
      provider_key: "anthropic-main",
      name: "Anthropic",
      type: "anthropic",
      base_url: "https://api.anthropic.com",
      masked_tail: "1234",
      default_model_key: "",
      enabled: true,
    };
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      calls.push({ path, init });
      if (path === "/v1/engine/providers" && !init) {
        return { providers: [{ ...providerBase, models: [] }] };
      }
      if (
        path === "/v1/engine/providers/anthropic-main/models" &&
        init?.method === "POST"
      ) {
        return {
          ...providerBase,
          models: [
            {
              model_key: "claude-opus-4",
              model_id: "claude-opus-4",
              name: "Opus",
              enabled: true,
            },
          ],
        };
      }
      if (
        path === "/v1/engine/providers/anthropic-main/models/claude-opus-4" &&
        init?.method === "DELETE"
      ) {
        return { ...providerBase, models: [] };
      }
      throw new Error(`unexpected api call: ${path}`);
    });

    const adapter = ports();
    const [provider] = await adapter.listProviders();
    const [created] = await adapter.createModels(provider.id, [
      { modelId: "claude-opus-4", name: "Opus" },
    ]);

    const post = calls.find(
      (call) => call.init?.method === "POST" && call.path.endsWith("/models"),
    );
    expect(post?.path).toBe("/v1/engine/providers/anthropic-main/models");
    expect(JSON.parse(String(post?.init?.body))).toMatchObject({
      model_key: "claude-opus-4",
    });

    await adapter.deleteModel(created.id);

    const del = calls.find((call) => call.init?.method === "DELETE");
    expect(del?.path).toBe(
      "/v1/engine/providers/anthropic-main/models/claude-opus-4",
    );
    expect(del?.init?.body).toBeUndefined();
  });

  it("fails device actions visibly when no agentred is online, without minting a relay ticket", async () => {
    mockedApi.mockResolvedValue({
      devices: [
        { kind: "agentred", online: false, fingerprint: "offline" },
        { kind: "web", online: true, fingerprint: "browser" },
      ],
    });

    await expect(ports().testProvider!("anthropic-main")).rejects.toThrow(
      "No online agentred is available.",
    );
    expect(mockedEnsureRelayTicket).not.toHaveBeenCalled();
    expect(relay.request).not.toHaveBeenCalled();
  });

  it("routes provider test and discovery through RelayClient engine RPCs", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return devicesResponse();
      if (path === "/v1/engine/providers") return { providers: [] };
      throw new Error(`unexpected api call: ${path}`);
    });
    relay.request
      .mockResolvedValueOnce({ ok: true, message: "connection succeeded" })
      .mockResolvedValueOnce({
        models: [{ modelId: "claude-sonnet-4", name: "Sonnet" }],
      });

    const adapter = ports();
    await expect(
      adapter.testProvider!("anthropic-main", "sonnet"),
    ).resolves.toMatchObject({ ok: true });
    await expect(adapter.discoverModels!("anthropic-main")).resolves.toEqual([
      {
        id: "claude-sonnet-4",
        name: "Sonnet",
        vendor: "",
        contextWindow: 0,
        maxOutput: 0,
      },
    ]);

    expect(relay.request).toHaveBeenNthCalledWith(1, rpcMethods.engineTest, {
      providerKey: "anthropic-main",
      modelKey: "sonnet",
    });
    expect(relay.request).toHaveBeenNthCalledWith(
      2,
      rpcMethods.engineDiscover,
      {
        providerKey: "anthropic-main",
      },
    );
    // 两次调用打在同一台机器上，因此共用池子里那**一条**连接，而且谁都不关它
    // （关连接的权力只在 relayClientPool 手里，见它的 release/空闲宽限）。
    expect(relayTargets()).toEqual(["agentred-b"]);
    expect(relay.close).not.toHaveBeenCalled();
  });
});

describe("凭据租约拿不到", () => {
  it("Given agentred answers the lease-unavailable RPC code, When testing or discovering, Then the console reports the spec's reason instead of the English wire text", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return devicesResponse();
      if (path === "/v1/engine/providers") return { providers: [] };
      throw new Error(`unexpected api call: ${path}`);
    });
    const leaseError = Object.assign(
      new Error(
        "provider credential lease expired and the account server is unreachable",
      ),
      { code: ErrCodeProviderLeaseUnavailable },
    );
    relay.request.mockRejectedValue(leaseError);

    const adapter = ports();
    await expect(
      adapter.testProvider!("anthropic-main"),
    ).resolves.toMatchObject({
      ok: false,
      message:
        "Credential lease expired and the account server is unreachable.",
    });
    await expect(adapter.discoverModels!("anthropic-main")).rejects.toThrow(
      "Credential lease expired and the account server is unreachable.",
    );
  });

  it("Given another relay failure, When testing, Then it propagates unchanged", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return devicesResponse();
      throw new Error(`unexpected api call: ${path}`);
    });
    relay.request.mockRejectedValue(
      Object.assign(new Error("boom"), { code: -32603 }),
    );
    await expect(ports().testProvider!("anthropic-main")).rejects.toThrow(
      "boom",
    );
  });
});

describe("写失败的说法", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("zh-CN");
  });

  it("新建供应商超时：说「网络超时，可能已经建好了」，不露 timed out", async () => {
    mockedApi.mockRejectedValue(
      new ApiTimeoutError("/v1/engine/providers", 15000),
    );
    const err = await ports()
      .createProvider({ name: "x" } as never)
      .catch((e: unknown) => e);
    expect((err as Error).message).toContain("网络超时");
    expect((err as Error).message).toContain("可能已经建好了");
    expect((err as Error).message).not.toMatch(/timed out|\/v1\//);
  });

  it("删除供应商遇到 502 门户页：说服务暂时不可用（502），不露 non-JSON", async () => {
    mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
      if (init?.method === "DELETE")
        throw new ApiUnavailableError(path, 502, "<html>");
      return {
        providers: [
          {
            provider_key: "p1",
            name: "P",
            type: "anthropic",
            base_url: "",
            masked_tail: "",
            enabled: true,
            default_model_key: "",
            models: [],
          },
        ],
      };
    });
    const p = ports();
    const [provider] = await p.listProviders();
    const err = await p.deleteProvider(provider.id).catch((e: unknown) => e);
    expect((err as Error).message).toContain("502");
    expect((err as Error).message).not.toMatch(/non-JSON|\/v1\//);
  });
});

/**
 * -32009（agentred 与 server 的同步版本不一致）：供应商测试与模型发现同一句话，
 * 两端版本都写出来；读不出版本就只说版本不一致，不露线上的英文原文。
 */
describe("同步版本不一致（-32009）", () => {
  function mismatched(details?: Uint8Array) {
    return Object.assign(new Error("sync version mismatch"), {
      code: -32009,
      ...(details ? { raw: details } : {}),
    });
  }

  it("Given both versions, When testing or discovering, Then both report the same sentence with both versions", async () => {
    await i18n.changeLanguage("en");
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return devicesResponse();
      if (path === "/v1/engine/providers") return { providers: [] };
      throw new Error(`unexpected api call: ${path}`);
    });
    relay.request.mockRejectedValue(
      mismatched(
        syncVersionsDetails({
          server_version: "0.2.0",
          agentred_version: "0.1.0",
        }),
      ),
    );
    const sentence =
      "agentred and the server use different versions: the server uses 0.2.0, agentred uses 0.1.0. Both sides must use the same version.";

    const adapter = ports();
    await expect(
      adapter.testProvider!("anthropic-main"),
    ).resolves.toMatchObject({ ok: false, message: sentence });
    await expect(adapter.discoverModels!("anthropic-main")).rejects.toThrow(
      sentence,
    );
  });

  it("Given no readable versions, When testing, Then the sentence shows no empty version", async () => {
    await i18n.changeLanguage("en");
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/devices") return devicesResponse();
      if (path === "/v1/engine/providers") return { providers: [] };
      throw new Error(`unexpected api call: ${path}`);
    });
    relay.request.mockRejectedValue(mismatched());

    const adapter = ports();
    await expect(
      adapter.testProvider!("anthropic-main"),
    ).resolves.toMatchObject({
      ok: false,
      message:
        "agentred and the server use different versions. Both sides must use the same version.",
    });
  });
});

describe("模型图片输入能力（text_only ↔ textOnly）", () => {
  it("listModels 把 REST text_only 映射成 textOnly（缺省为 false）", async () => {
    serve({
      "GET /v1/engine/providers": () => ({
        providers: [
          {
            provider_key: "p1",
            name: "DeepSeek",
            type: "openai",
            base_url: "https://api.deepseek.com",
            masked_tail: "1234",
            default_model_key: "m-text",
            enabled: true,
            reach: { mode: "any" },
            models: [
              {
                model_key: "m-text",
                model_id: "deepseek-r1",
                name: "DeepSeek R1",
                enabled: true,
                text_only: true,
              },
              {
                model_key: "m-vl",
                model_id: "deepseek-vl",
                name: "DeepSeek VL",
                enabled: true,
              },
            ],
          },
        ],
      }),
    });

    const adapter = ports();
    const [provider] = await adapter.listProviders();
    const models = await adapter.listModels(provider.id);

    expect(models).toEqual([
      expect.objectContaining({ modelKey: "m-text", textOnly: true }),
      expect.objectContaining({ modelKey: "m-vl", textOnly: false }),
    ]);
  });

  it("createProvider 与 createModels 把 textOnly 映射成 text_only", async () => {
    const calls = serve({
      "POST /v1/engine/providers": () => ({
        provider_key: "p-new",
        name: "Relay",
        type: "openai",
        base_url: "",
        masked_tail: "9999",
        default_model_key: "r1",
        enabled: true,
        reach: { mode: "any" },
        models: [
          {
            model_key: "r1",
            model_id: "r1",
            name: "R1",
            enabled: true,
            text_only: true,
          },
          {
            model_key: "vl",
            model_id: "vl",
            name: "VL",
            enabled: true,
            text_only: false,
          },
        ],
      }),
      "POST /v1/engine/providers/p-new/models": (init) => {
        const body = JSON.parse(String(init?.body ?? "{}")) as Record<
          string,
          unknown
        >;
        return {
          provider_key: "p-new",
          name: "Relay",
          type: "openai",
          base_url: "",
          masked_tail: "9999",
          default_model_key: "r1",
          enabled: true,
          reach: { mode: "any" },
          models: [
            {
              model_key: String(body.model_key),
              model_id: String(body.model_id),
              name: String(body.name),
              enabled: true,
              text_only: Boolean(body.text_only),
            },
          ],
        };
      },
    });

    const adapter = ports();
    const created = await adapter.createProvider({
      name: "Relay",
      type: "openai",
      baseUrl: "",
      apiKey: "sk-test",
      defaultModelKey: "r1",
      models: [
        { modelId: "r1", name: "R1", textOnly: true },
        { modelId: "vl", name: "VL", textOnly: false },
        { modelId: "plain", name: "Plain" },
      ],
    });

    const createProviderBody = JSON.parse(
      String(calls[0].init?.body ?? "{}"),
    ) as { models: Record<string, unknown>[] };
    expect(createProviderBody.models[0].text_only).toBe(true);
    expect(createProviderBody.models[1].text_only).toBe(false);
    expect("text_only" in createProviderBody.models[2]).toBe(false);

    const added = await adapter.createModels(created.id, [
      { modelId: "r2", name: "R2", textOnly: true },
    ]);
    const createModelBody = JSON.parse(
      String(calls[1].init?.body ?? "{}"),
    ) as Record<string, unknown>;
    expect(createModelBody.text_only).toBe(true);
    expect(added[0].textOnly).toBe(true);
  });

  it("updateModel 仅在传入 textOnly 时发送 text_only，未触碰时不带该键", async () => {
    let storedTextOnly = true;
    const calls = serve({
      "GET /v1/engine/providers": () => ({
        providers: [
          {
            provider_key: "p1",
            name: "DeepSeek",
            type: "openai",
            base_url: "",
            masked_tail: "1234",
            default_model_key: "m1",
            enabled: true,
            reach: { mode: "any" },
            models: [
              {
                model_key: "m1",
                model_id: "deepseek-r1",
                name: "DeepSeek R1",
                enabled: true,
                text_only: storedTextOnly,
              },
            ],
          },
        ],
      }),
      "PATCH /v1/engine/providers/p1/models/m1": (init) => {
        const body = JSON.parse(String(init?.body ?? "{}")) as Record<
          string,
          unknown
        >;
        if (typeof body.text_only === "boolean") {
          storedTextOnly = body.text_only;
        }
        return {
          provider_key: "p1",
          name: "DeepSeek",
          type: "openai",
          base_url: "",
          masked_tail: "1234",
          default_model_key: "m1",
          enabled: true,
          reach: { mode: "any" },
          models: [
            {
              model_key: "m1",
              model_id: "deepseek-r1",
              name: String(body.name ?? "DeepSeek R1"),
              enabled: true,
              text_only: storedTextOnly,
            },
          ],
        };
      },
    });

    const adapter = ports();
    const [provider] = await adapter.listProviders();
    const [model] = await adapter.listModels(provider.id);

    // 只改名称不碰 textOnly：PATCH 请求体不得带 text_only。
    const renamed = await adapter.updateModel(model.id, {
      name: "DeepSeek R1 Renamed",
    });
    const renameBody = JSON.parse(
      String(calls[1].init?.body ?? "{}"),
    ) as Record<string, unknown>;
    expect("text_only" in renameBody).toBe(false);
    expect(renamed.textOnly).toBe(true);

    // 显式切为支持图片：发送 text_only: false。
    const turnedOn = await adapter.updateModel(model.id, { textOnly: false });
    const turnOnBody = JSON.parse(
      String(calls[2].init?.body ?? "{}"),
    ) as Record<string, unknown>;
    expect(turnOnBody.text_only).toBe(false);
    expect(turnedOn.textOnly).toBe(false);

    // 显式切为仅文本：发送 text_only: true。
    const turnedOff = await adapter.updateModel(model.id, { textOnly: true });
    const turnOffBody = JSON.parse(
      String(calls[3].init?.body ?? "{}"),
    ) as Record<string, unknown>;
    expect(turnOffBody.text_only).toBe(true);
    expect(turnedOff.textOnly).toBe(true);
  });

  it("discoverModels 不带能力位，且浏览器宿主不实现 previewModels / lookupModel", async () => {
    serve({
      "GET /v1/devices": () => devicesResponse(),
    });
    relay.request.mockResolvedValue({
      models: [{ modelId: "deepseek-r1", name: "DeepSeek R1" }],
    });

    const adapter = ports();
    expect(adapter.previewModels).toBeUndefined();
    expect(adapter.lookupModel).toBeUndefined();

    const discovered = await adapter.discoverModels!("p1");
    expect(discovered).toEqual([
      {
        id: "deepseek-r1",
        name: "DeepSeek R1",
        vendor: "",
        contextWindow: 0,
        maxOutput: 0,
      },
    ]);
    expect(discovered[0].textOnly).toBeUndefined();
  });
});

/**
 * 规格 2026-12-18「扫描 CLI」控制台一侧：控制台没有本机，经中继问账号下能跑会话的在线
 * 设备。判断建哪些、写什么默认值都在共享包，这里只把各台的答复映射过去。
 */
describe("scanCLIs", () => {
  function devices(...rows: Array<Record<string, unknown>>) {
    mockedApi.mockImplementation(async (path) => {
      if (path === "/v1/devices") return { devices: rows };
      throw new Error(`unexpected ${String(path)}`);
    });
  }
  const device = (over: Record<string, unknown>) => ({
    ...devicesResponse().devices[1],
    display_name: "",
    ...over,
  });

  it("Given online, offline and broken devices, When scanning, Then each reports its own state and browsers are left out", async () => {
    devices(
      device({
        kind: "desktop",
        fingerprint: "a",
        name: "host",
        display_name: "studio",
      }),
      device({ fingerprint: "b", name: "build-01" }),
      device({ fingerprint: "c", name: "laptop", online: false }),
      devicesResponse().devices[2],
    );
    // 按设备顺序发出：第一台答，第二台断。
    relay.request
      .mockResolvedValueOnce({
        items: [
          { backendType: "claudecode", status: "recognized" },
          { backendType: "codex", status: "unchecked" },
        ],
      })
      .mockRejectedValueOnce(new Error("relay closed"));

    expect(await ports().scanCLIs?.()).toEqual([
      { name: "studio", status: "scanned", clis: [{ type: "claudecode" }] },
      { name: "build-01", status: "failed", clis: [] },
      { name: "laptop", status: "offline", clis: [] },
    ]);
    expect(relayTargets()).toEqual(["a", "b"]);
    expect(relay.request.mock.calls[0][0]).toBe(rpcMethods.engineScan);
  });

  it("Given a device that never answers, When scanning, Then it is given up on and the rest is still returned", async () => {
    vi.useFakeTimers();
    try {
      devices(device({ fingerprint: "a", name: "stuck" }));
      relay.connect.mockReturnValue(new Promise(() => {}));
      const pending = ports().scanCLIs?.();
      await vi.advanceTimersByTimeAsync(SCAN_TIMEOUT_MS);
      expect(await pending).toEqual([
        { name: "stuck", status: "failed", clis: [] },
      ]);
    } finally {
      vi.useRealTimers();
    }
  });

  it("Given two machines with the same name, When scanning, Then their names can be told apart", async () => {
    devices(
      device({
        id: 11,
        kind: "desktop",
        fingerprint: "a",
        name: "mac",
        online: false,
      }),
      device({
        id: 12,
        kind: "agentred",
        fingerprint: "b",
        name: "mac",
        online: false,
      }),
    );

    const names = (await ports().scanCLIs?.())?.map((d) => d.name) ?? [];
    expect(new Set(names).size).toBe(2);
  });

  it("Given nobody is online, When scanning, Then no relay ticket is minted", async () => {
    devices(device({ online: false, name: "laptop" }));

    expect(await ports().scanCLIs?.()).toEqual([
      { name: "laptop", status: "offline", clis: [] },
    ]);
    expect(mockedEnsureRelayTicket).not.toHaveBeenCalled();
  });
});

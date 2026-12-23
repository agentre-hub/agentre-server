import {
  ErrCodeProviderLeaseUnavailable,
  rpcMethods,
  type AnyRpcMethod,
} from "@agentre-hub/agentre-wire";
import type {
  BackendType,
  CLIScanDeviceView,
  EngineDeviceStatusView,
  EngineID,
  EngineProfileView,
  EngineSettingsPorts,
  ModelView,
  ProviderReachView,
  ProviderView,
} from "@agentre-hub/agentre-ui";

import { deviceLabelText } from "@agentre-hub/agentre-ui";
import { AGENTRE_UI_NAMESPACE } from "@agentre-hub/agentre-ui/i18n";

import i18n from "@/i18n";
import { fetchContextWindows } from "@/lib/engineCatalog";
import { api } from "@/lib/api";
import { localizeTransportFailure } from "@/lib/writeFailure";
import { deviceCLIPath, listCLIModelsOn } from "@/lib/cliModels";
import {
  fetchDevices,
  machineLabelLookup,
  runsSessions,
  type DeviceItem,
} from "@/lib/devices";
import { fetchDevicePrefs } from "@/lib/devicePrefs";
import { withRelayClient } from "@/lib/relayClientPool";
import { machineTarget } from "@/lib/relayTarget";
import {
  isSyncVersionMismatch,
  syncVersionMismatchText,
  syncVersionsOf,
} from "@/lib/syncVersionMismatch";

type ProviderDTO = {
  provider_key: string;
  name: string;
  type: string;
  base_url: string;
  masked_tail: string;
  default_model_key: string;
  enabled: boolean;
  models: ModelDTO[];
  /** 「谁能连到」。 */
  reach: ReachDTO;
};

type ReachDTO = { mode: string; devices?: string[] | null };

type ModelDTO = {
  model_key: string;
  model_id: string;
  name: string;
  enabled: boolean;
  context_window?: number;
  catalog_context_window?: number;
  max_output?: number;
  text_only?: boolean;
};

/**
 * 引擎配置的单类型独占设置对象。键表归 syncwire.EngineProfileConfig：camelCase，但
 * openclaw 四个键在契约里是全小写前缀 `openclaw*`（不是共享包 EngineProfileView /
 * EngineProfileInput 上的 `openClaw*`），映射两侧时这一处大小写必须显式换。
 */
type ProfileConfigDTO = {
  modelRoutes?: Record<string, { providerKey: string; modelKey: string }>;
  sandbox?: string;
  approval?: string;
  defaultPermissionMode?: string;
  defaultModel?: string;
  openclawGatewayUrl?: string;
  openclawAgentId?: string;
  openclawDefaultModel?: string;
  openclawSessionMode?: string;
  hermesUrl?: string;
  hermesAuthProvider?: string;
  hermesUserId?: string;
};

/**
 * /v1/engine/profiles 的一行（server internal/api/engine.EngineProfile）。引擎配置没有
 * 设备：在哪跑由派发规则按设备情况决定，CLI 路径是设备上的覆盖（/v1/engine/device-cli-paths）。
 */
type ProfileDTO = {
  sync_id: string;
  name: string;
  type: string;
  provider_key: string;
  model_key: string;
  env_json: string;
  reasoning_effort: string;
  // 没写过时可能是 JSON null：当「没配」，不当错误。
  config: ProfileConfigDTO | null;
  account_default: boolean;
  agent_count: number;
};

type ProfileRefDTO = { sync_id: string; name: string };

/** /v1/workspace/engine-profile-availability 的一台设备：共享派发函数的逐台判定。 */
type AvailabilityDeviceDTO = {
  device_fingerprint: string;
  device_name: string;
  kind: string;
  eligible: boolean;
  version: string;
  reason: {
    code: string;
    last_seen: number;
    runtime: string;
    labels: string[] | null;
    project: string;
    provider: string;
    engine: string;
  };
};

/**
 * 共享派发函数的一台设备判定 → 共享包「各设备上 / 现在能跑在」的行视图。引擎配置编辑框
 * （/v1/workspace/engine-profile-availability）与组织页成员（/v1/workspace/dispatch-target）
 * 读的是同一个形状，映射只有这一份。
 */
export function deviceStatusView(device: {
  device_fingerprint: string;
  device_name: string;
  kind: string;
  eligible: boolean;
  version?: string;
  reason?: AvailabilityDeviceDTO["reason"] | null;
}): EngineDeviceStatusView {
  const reason = device.reason;
  return {
    fingerprint: device.device_fingerprint,
    name: device.device_name,
    kind: device.kind,
    version: device.version || undefined,
    eligible: device.eligible,
    reason:
      device.eligible || !reason?.code
        ? undefined
        : {
            code: reason.code,
            lastSeen: reason.last_seen,
            runtime: reason.runtime,
            labels: reason.labels ?? [],
            project: reason.project,
            provider: reason.provider,
            engine: reason.engine,
          },
  };
}

const BROWSER_BACKEND_TYPES = [
  "claudecode",
  "codex",
  "piagent",
  "openclaw",
  // antigravity 与 claudecode / codex 同一套读写：绑 gemini 供应商、env_json；不在名单上的
  // 类型整行都不显示，账号里已有的 antigravity 配置就会凭空消失。
  "antigravity",
] as const satisfies readonly BackendType[];
const BROWSER_BACKEND_TYPE_SET = new Set<string>(BROWSER_BACKEND_TYPES);

function assertSupportedBackendType(type: string, reason: string): void {
  if (!BROWSER_BACKEND_TYPE_SET.has(type)) {
    throw new Error(reason);
  }
}

type EngineRPCResult = {
  ok: boolean;
  message: string;
  latencyMs?: number;
};

type EngineDiscoverResult = {
  models: Array<{ modelId: string; name?: string }>;
};

/** 同名设备标签的后缀文案归共享包（agentreUi 命名空间）。 */
const uiT = i18n.getFixedT(null, AGENTRE_UI_NAMESPACE);

/** 一台设备最多等这么久（建连接 + 应答），免得一台卡住的设备拖住整次扫描。 */
export const SCAN_TIMEOUT_MS = 10_000;

/** engine.scan 的应答；status 只有这两种说法（agentre internal/pkg/wireinbound）。 */
type EngineScanResult = {
  items: Array<{ backendType: string; status: "recognized" | "unchecked" }>;
};

export interface BrowserEngineSettingsMessages {
  noOnlineAgentredReason: string;
  builtinUnsupportedReason: string;
  unsupportedBackendReason: string;
  /**
   * 测试连接与 CLI 模型目录都要一台能跑这份配置的设备（派发规则逐台判，取第一台通过的）；
   * 一台都没有时就地说清楚，不随便挑一台在线的去问。
   */
  noRunnableDeviceReason: string;
  /**
   * agentred 拿不到这个供应商的凭据租约（ErrCodeProviderLeaseUnavailable）：供应商测试与
   * 模型发现报规格「凭据」一节的同一句原因，不露线上的英文原文。
   */
  providerLeaseUnavailableReason: string;
}

function isProviderLeaseUnavailable(err: unknown): boolean {
  return (
    typeof err === "object" &&
    err !== null &&
    (err as { code?: unknown }).code === ErrCodeProviderLeaseUnavailable
  );
}

class IdentityMap {
  private readonly keyByID = new Map<EngineID, string>();
  private readonly idByKey = new Map<string, EngineID>();

  id(key: string): EngineID {
    const existing = this.idByKey.get(key);
    if (existing !== undefined) return existing;

    // EngineSettingsPorts currently uses numeric IDs for dialog state while the
    // account REST contract correctly uses stable string sync IDs. Keep that
    // mismatch at this adapter boundary; never send this synthetic number over HTTP.
    let id = hashID(key);
    while (this.keyByID.has(id) && this.keyByID.get(id) !== key) id += 1;
    this.keyByID.set(id, key);
    this.idByKey.set(key, id);
    return id;
  }

  key(id: EngineID): string {
    const key = this.keyByID.get(id);
    if (!key) throw new Error(`Unknown engine item: ${id}`);
    return key;
  }

  /** 查得到就给，查不到不是错误 —— 新建草稿的 id 0 本来就没有对应的行。 */
  find(id: EngineID): string | undefined {
    return this.keyByID.get(id);
  }
}

function hashID(value: string): EngineID {
  let hash = 2166136261;
  for (let i = 0; i < value.length; i += 1) {
    hash ^= value.charCodeAt(i);
    hash = Math.imul(hash, 16777619);
  }
  return hash >>> 0 || 1;
}

function maskedKey(tail: string): string | undefined {
  const trimmed = tail.trim();
  return trimmed ? `••••${trimmed}` : undefined;
}

function providerBody(
  input: Record<string, unknown>,
  includeEnabled: boolean,
): Record<string, unknown> {
  const models = Array.isArray(input.models)
    ? input.models.map((model) => modelBody(model as Record<string, unknown>))
    : undefined;
  const defaultModelKey = stringValue(
    input.defaultModelKey ?? input.defaultModelId,
  );
  return compact({
    name: input.name,
    type: input.type,
    base_url: input.baseUrl,
    api_key: input.apiKey,
    default_model_key: defaultModelKey,
    models,
    // 新建时不能要求启用（服务端会拒绝）：带了已启用的默认模型，服务端会自动启用。
    enabled: includeEnabled ? input.enabled : undefined,
  });
}

function modelBody(input: Record<string, unknown>): ModelDTO {
  const modelID = stringValue(input.modelId);
  return {
    model_key: stringValue(input.modelKey) || modelID,
    model_id: modelID,
    name: stringValue(input.name) || modelID,
    enabled: typeof input.enabled === "boolean" ? input.enabled : true,
    context_window: numberValue(input.contextWindow),
    max_output: numberValue(input.maxOutput),
    ...(typeof input.textOnly === "boolean"
      ? { text_only: input.textOnly }
      : {}),
  };
}

/**
 * 单模型 PATCH（S3 端点）只带调用方实际给了的那几个字段——服务端按「带则替换、
 * 缺省保留」处理，其它模型与这一个模型未提的字段都不受影响。不再像旧
 * `updateModelBody` 那样拿当前值补全整条：那是给「发一整条 ModelDTO」这件事
 * 准备的，单模型端点不需要。
 */
function modelPatchBody(
  input: Record<string, unknown>,
): Record<string, unknown> {
  return compact({
    model_id:
      input.modelId === undefined ? undefined : stringValue(input.modelId),
    name: input.name === undefined ? undefined : stringValue(input.name),
    enabled: typeof input.enabled === "boolean" ? input.enabled : undefined,
    context_window:
      input.contextWindow === undefined
        ? undefined
        : numberValue(input.contextWindow),
    max_output:
      input.maxOutput === undefined ? undefined : numberValue(input.maxOutput),
    text_only: typeof input.textOnly === "boolean" ? input.textOnly : undefined,
  });
}

function parseModelRoutes(
  value: unknown,
): Record<string, { providerKey: string; modelKey: string }> {
  if (!value || typeof value !== "object" || Array.isArray(value)) return {};
  return Object.fromEntries(
    Object.entries(value as Record<string, unknown>).flatMap(
      ([tier, target]) => {
        if (!target || typeof target !== "object" || Array.isArray(target))
          return [];
        const record = target as Record<string, unknown>;
        const providerKey = stringValue(record.providerKey);
        if (!providerKey) return [];
        return [
          [tier, { providerKey, modelKey: stringValue(record.modelKey) }],
        ];
      },
    ),
  );
}

/**
 * 编辑器草稿的 config.* 字段 → syncwire.EngineProfileConfig 那张键表。整个对象
 * 一起发：config 是「带则整体替换」，缺一个键就是把它悄悄清空，所以哪怕只改了
 * 其中一格,也要把这个类型用得上的全部格子重新收一遍——共享编辑器 已经把
 * 用不上的格子清成 ""，不会有跨类型串值。空值键按契约省略，全空即 {}。
 */
function configBody(input: Record<string, unknown>): Record<string, unknown> {
  const rawRoutes = input.modelRoutes;
  const routes =
    typeof rawRoutes === "string"
      ? (JSON.parse(rawRoutes || "{}") as unknown)
      : rawRoutes;
  const modelRoutes =
    routes && typeof routes === "object" && !Array.isArray(routes)
      ? (routes as Record<string, unknown>)
      : undefined;
  const config: Record<string, unknown> = {
    ...(modelRoutes && Object.keys(modelRoutes).length > 0
      ? { modelRoutes }
      : {}),
    sandbox: stringValue(input.sandbox),
    approval: stringValue(input.approval),
    defaultPermissionMode: stringValue(input.defaultPermissionMode),
    defaultModel: stringValue(input.defaultModel),
    openclawGatewayUrl: stringValue(input.openClawGatewayUrl),
    openclawAgentId: stringValue(input.openClawAgentId),
    openclawDefaultModel: stringValue(input.openClawDefaultModel),
    // 会话映射是桌面端 entity 的硬校验：不是 per-agentre-session 就整条判非法。
    // 漏发它等于在账号里存下一条同步下去必被拒的引擎配置。
    openclawSessionMode: stringValue(input.openClawSessionMode),
  };
  return Object.fromEntries(
    Object.entries(config).filter(([, value]) => value !== ""),
  );
}

/**
 * 新建：整份草稿已填好的字段照实发；config 只在这个类型确有独占设置时才带——全空即缺席，
 * 服务端新建行本来就以 {} 起手（engine_svc.newProfileDoc）。引擎配置没有设备与 CLI 路径
 * （规格 2026-11-25 决策 2）。
 */
function createProfileBody(
  input: Record<string, unknown>,
): Record<string, unknown> {
  const config = configBody(input);
  return compact({
    type: input.type,
    name: input.name,
    provider_key: input.llmProviderKey,
    model_key: input.llmModelKey,
    env_json: input.envJson,
    reasoning_effort: input.reasoningEffort,
    config: Object.keys(config).length === 0 ? undefined : config,
  });
}

/**
 * 编辑：只发 changedFields 点名的字段——共享编辑器把「用户这次真改过什么」算好放在
 * input.changedFields 里，顶层键逐个发，任一 `config.*` 命中就把 config 整个带上（服务端
 * 带则整体替换）。type 不在这里：类型只在新建时给，修改请求里没有这个字段。
 */
const TOP_LEVEL_FIELD_TO_BODY_KEY: Record<string, string> = {
  name: "name",
  llmProviderKey: "provider_key",
  llmModelKey: "model_key",
  envJson: "env_json",
  reasoningEffort: "reasoning_effort",
};

function updateProfileBody(
  input: Record<string, unknown>,
): Record<string, unknown> {
  const changedFields = Array.isArray(input.changedFields)
    ? (input.changedFields as unknown[])
    : [];
  const body: Record<string, unknown> = {};
  let touchesConfig = false;
  for (const field of changedFields) {
    if (typeof field !== "string") continue;
    if (field.startsWith("config.")) {
      touchesConfig = true;
      continue;
    }
    const key = TOP_LEVEL_FIELD_TO_BODY_KEY[field];
    if (key) body[key] = input[field];
  }
  if (touchesConfig) body.config = configBody(input);
  return body;
}

function compact(input: Record<string, unknown>): Record<string, unknown> {
  return Object.fromEntries(
    Object.entries(input).filter(([, value]) => value !== undefined),
  );
}

function stringValue(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function numberValue(value: unknown): number | undefined {
  return typeof value === "number" ? value : undefined;
}

/**
 * 「谁能连到」→ 界面。空的或不认识的模式没有一台设备连得到，显示成「只有这些设备」且一台
 * 都没选，不能当成「任何设备」（与桌面端同一口径）。
 */
function reachView(reach: ReachDTO): ProviderReachView {
  if (reach.mode === "any") return { mode: "any", devices: [] };
  return {
    mode: "devices",
    devices: reach.mode === "devices" ? [...(reach.devices ?? [])] : [],
  };
}

/** Browser REST + browser→relay adapter for the shared engine panels. */
export function createBrowserEngineSettingsPorts(
  messages: BrowserEngineSettingsMessages,
): EngineSettingsPorts {
  const providerIDs = new IdentityMap();
  const modelIDs = new IdentityMap();
  const profileIDs = new IdentityMap();
  // 引用方（成员 / 部门）的展示 id：两类各自按同步标识派生，互不相撞。
  const referenceIDs = new IdentityMap();
  const providerDTOs = new Map<string, ProviderDTO>();
  const modelLocation = new Map<
    EngineID,
    { providerKey: string; modelKey: string }
  >();
  const profileDTOs = new Map<string, ProfileDTO>();

  function modelView(provider: ProviderDTO, model: ModelDTO): ModelView {
    const id = modelIDs.id(`${provider.provider_key}:${model.model_key}`);
    modelLocation.set(id, {
      providerKey: provider.provider_key,
      modelKey: model.model_key,
    });
    return {
      id,
      providerId: providerIDs.id(provider.provider_key),
      providerKey: provider.provider_key,
      modelKey: model.model_key,
      modelId: model.model_id,
      name: model.name,
      contextWindow: model.context_window ?? 0,
      catalogContextWindow: model.catalog_context_window ?? 0,
      maxOutput: model.max_output ?? 0,
      textOnly: Boolean(model.text_only),
      enabled: model.enabled,
      isDefault: provider.default_model_key === model.model_key,
    };
  }

  function providerView(provider: ProviderDTO): ProviderView {
    providerDTOs.set(provider.provider_key, provider);
    return {
      id: providerIDs.id(provider.provider_key),
      providerKey: provider.provider_key,
      name: provider.name,
      type: provider.type,
      baseUrl: provider.base_url,
      maskedApiKey: maskedKey(provider.masked_tail),
      hasApiKey: provider.masked_tail.trim() !== "",
      enabled: provider.enabled,
      defaultModelKey: provider.default_model_key,
      modelCount: provider.models.length,
    };
  }

  async function fetchProviders(): Promise<ProviderDTO[]> {
    const response = await api<{ providers: ProviderDTO[] }>(
      "/v1/engine/providers",
    );
    for (const provider of response.providers ?? []) providerView(provider);
    return response.providers ?? [];
  }

  async function providerForID(id: EngineID): Promise<ProviderDTO> {
    const key = providerIDs.key(id);
    const cached = providerDTOs.get(key);
    if (cached) return cached;
    await fetchProviders();
    const provider = providerDTOs.get(key);
    if (!provider) throw new Error(`Provider is unavailable: ${key}`);
    return provider;
  }

  async function patchProvider(
    provider: ProviderDTO,
    fields: Record<string, unknown>,
  ): Promise<ProviderDTO> {
    const updated = await api<ProviderDTO>(
      `/v1/engine/providers/${encodeURIComponent(provider.provider_key)}`,
      {
        method: "PATCH",
        body: JSON.stringify(fields),
      },
    );
    providerView(updated);
    return updated;
  }

  /**
   * 单模型写入端点（S3）。每一个都返回整个供应商，调用方据此刷新缓存——但请求体
   * 只带这一个模型的字段，绝不带同供应商其它模型的数组（规格「模型开关」：启停/
   * 编辑单个模型只影响该模型，其它模型，含页面打开后其它设备新增或改动的，保持
   * 服务端当前值）。
   */
  async function createProviderModel(
    providerKey: string,
    fields: Record<string, unknown>,
  ): Promise<ProviderDTO> {
    const updated = await api<ProviderDTO>(
      `/v1/engine/providers/${encodeURIComponent(providerKey)}/models`,
      { method: "POST", body: JSON.stringify(fields) },
    );
    providerView(updated);
    return updated;
  }

  async function patchProviderModel(
    providerKey: string,
    modelKey: string,
    fields: Record<string, unknown>,
  ): Promise<ProviderDTO> {
    const updated = await api<ProviderDTO>(
      `/v1/engine/providers/${encodeURIComponent(providerKey)}/models/${encodeURIComponent(modelKey)}`,
      { method: "PATCH", body: JSON.stringify(fields) },
    );
    providerView(updated);
    return updated;
  }

  async function deleteProviderModel(
    providerKey: string,
    modelKey: string,
  ): Promise<ProviderDTO> {
    const updated = await api<ProviderDTO>(
      `/v1/engine/providers/${encodeURIComponent(providerKey)}/models/${encodeURIComponent(modelKey)}`,
      { method: "DELETE" },
    );
    providerView(updated);
    return updated;
  }

  // 供应商测试与发现不属于哪份引擎配置：问账号里第一台在线的 agentred（它只认供应商）。
  async function onlineAgentred(): Promise<DeviceItem> {
    const device = (await fetchDevices()).find(
      (item) => item.kind === "agentred" && item.online && item.fingerprint,
    );
    if (!device) throw new Error(messages.noOnlineAgentredReason);
    return device;
  }

  async function relayRequest<T>(
    method: AnyRpcMethod,
    params: object = {},
  ): Promise<T> {
    return relayCall<T>((await onlineAgentred()).fingerprint, method, params);
  }

  /**
   * 供应商测试与模型发现共用的失败映射：这两类是「用户读得懂的一句话」，认得的码
   * 换成本站文案，其余原样抛出。
   *
   * - 租约拿不到（-32008）：账号服务够不着 / 还没发租约，等它恢复再试。
   * - 同步版本不一致（-32009）：agentred 与 server 不是同一版本，换版本之前再试无效。
   */
  function providerFailureReason(err: unknown): string | null {
    if (isProviderLeaseUnavailable(err)) {
      return messages.providerLeaseUnavailableReason;
    }
    if (isSyncVersionMismatch(err)) {
      return syncVersionMismatchText(syncVersionsOf(err));
    }
    return null;
  }

  // 测试连接的结果是「用户读得懂的一句话」：这两种失败同样作为一次失败的测试报回，
  // 其它失败照旧抛出。
  async function leaseAware(
    pending: Promise<EngineRPCResult>,
  ): Promise<EngineRPCResult> {
    try {
      return await pending;
    } catch (err) {
      const reason = providerFailureReason(err);
      if (reason !== null) {
        return { ok: false, message: reason } as EngineRPCResult;
      }
      throw err;
    }
  }

  async function relayCall<T>(
    fingerprint: string,
    method: AnyRpcMethod,
    params: object = {},
  ): Promise<T> {
    return withRelayClient(
      machineTarget(fingerprint),
      async (client) => (await client.request(method, params as never)) as T,
    );
  }

  async function scanDevice(
    device: DeviceItem,
    name: string,
  ): Promise<CLIScanDeviceView> {
    if (!device.online || !device.fingerprint) {
      return { name, status: "offline", clis: [] };
    }
    let expire: ReturnType<typeof setTimeout> | undefined;
    try {
      const result = await Promise.race([
        relayCall<EngineScanResult>(device.fingerprint, rpcMethods.engineScan),
        new Promise<never>((_, reject) => {
          expire = setTimeout(
            () => reject(new Error("engine scan timed out")),
            SCAN_TIMEOUT_MS,
          );
        }),
      ]);
      return {
        name,
        status: "scanned",
        clis: result.items
          .filter((item) => item.status === "recognized")
          .map((item) => ({ type: item.backendType })),
      };
    } catch (err) {
      console.warn("engine scan failed", err);
      return { name, status: "failed", clis: [] };
    } finally {
      clearTimeout(expire);
    }
  }

  async function fetchProfiles(): Promise<ProfileDTO[]> {
    const response = await api<{ profiles: ProfileDTO[] }>(
      "/v1/engine/profiles",
    );
    for (const profile of response.profiles ?? []) {
      profileDTOs.set(profile.sync_id, profile);
      profileIDs.id(profile.sync_id);
    }
    return response.profiles ?? [];
  }

  async function profileForID(id: EngineID): Promise<ProfileDTO> {
    const key = profileIDs.key(id);
    const cached = profileDTOs.get(key);
    if (cached) return cached;
    await fetchProfiles();
    const profile = profileDTOs.get(key);
    if (!profile) throw new Error(`Engine profile is unavailable: ${key}`);
    return profile;
  }

  function profilePath(syncID: string): string {
    return `/v1/engine/profiles/${encodeURIComponent(syncID)}`;
  }

  function profileView(
    profile: ProfileDTO,
    providers: ProviderDTO[],
  ): EngineProfileView {
    profileDTOs.set(profile.sync_id, profile);
    const provider = providers.find(
      (item) => item.provider_key === profile.provider_key,
    );
    const model = provider?.models.find(
      (item) => item.model_key === profile.model_key,
    );
    const config = profile.config ?? {};
    return {
      id: profileIDs.id(profile.sync_id),
      syncId: profile.sync_id,
      name: profile.name,
      type: profile.type,
      isAccountDefault: profile.account_default,
      llmProviderKey: profile.provider_key,
      llmModelKey: profile.model_key,
      llmProviderName: provider?.name,
      llmProviderType: provider?.type,
      llmProviderModel: model?.name || model?.model_id,
      llmProviderActive:
        profile.provider_key === ""
          ? true
          : Boolean(
              provider?.enabled && (profile.model_key === "" || model?.enabled),
            ),
      modelRoutes: parseModelRoutes(config.modelRoutes),
      sandbox: config.sandbox ?? "",
      approval: config.approval ?? "",
      envJson: profile.env_json,
      reasoningEffort: profile.reasoning_effort,
      defaultPermissionMode: config.defaultPermissionMode ?? "",
      defaultModel: config.defaultModel ?? "",
      openClawGatewayUrl: config.openclawGatewayUrl ?? "",
      openClawAgentId: config.openclawAgentId ?? "",
      openClawDefaultModel: config.openclawDefaultModel ?? "",
      agentCount: profile.agent_count,
    };
  }

  /** 这份配置在每台参与派发的设备上能不能跑：判定只有服务端那一份（共享派发函数）。 */
  async function availability(
    syncID: string,
  ): Promise<AvailabilityDeviceDTO[]> {
    const response = await api<{ devices: AvailabilityDeviceDTO[] }>(
      `/v1/workspace/engine-profile-availability?engine_sync_id=${encodeURIComponent(syncID)}`,
    );
    return response.devices ?? [];
  }

  /** 第一台能跑它的设备（派发顺序）；一台都没有时就地拒绝，不挑一台在线的凑数。 */
  async function runnableDevice(syncID: string): Promise<string> {
    const device = (await availability(syncID)).find((item) => item.eligible);
    if (!device) throw new Error(messages.noRunnableDeviceReason);
    return device.device_fingerprint;
  }

  function assertWritableType(type: string): void {
    if (type === "builtin") throw new Error(messages.builtinUnsupportedReason);
    assertSupportedBackendType(type, messages.unsupportedBackendReason);
  }

  const ports: EngineSettingsPorts = {
    // 整张 env 表随引擎配置下发，控制台用的是共享包里桌面端那套编辑器：读进 entries、改完
    // 整体保存；一键补 IS_SANDBOX 也走「改本地 entries」那条路。
    canEditEnvJSON: true,
    canCreateBuiltin: false,
    supportedBackendTypes: BROWSER_BACKEND_TYPES,
    async listProviders() {
      return (await fetchProviders()).map(providerView);
    },

    async listModels(providerID) {
      const provider = await providerForID(providerID);
      return provider.models.map((model) => modelView(provider, model));
    },

    async createProvider(input) {
      const created = await api<ProviderDTO>("/v1/engine/providers", {
        method: "POST",
        body: JSON.stringify(providerBody(input, false)),
      });
      return providerView(created);
    },

    async updateProvider(id, input) {
      const provider = await providerForID(id);
      const body = providerBody(input, true);
      if (input.apiKey === maskedKey(provider.masked_tail)) delete body.api_key;
      const updated = await patchProvider(provider, body);
      return providerView(updated);
    },

    // 「谁能连到」与供应商同一行载荷：读时重拉一次（别的端可能刚改过），写只带 reach 一个键，
    // 其余字段原样留在服务端。收窄时作废已发出的租约是服务端的事。
    providerReach: {
      async get(id) {
        await fetchProviders();
        return reachView((await providerForID(id)).reach);
      },
      async set(id, reach) {
        const provider = await providerForID(id);
        const updated = await patchProvider(provider, {
          reach:
            reach.mode === "devices"
              ? { mode: "devices", devices: reach.devices }
              : { mode: "any" },
        });
        return reachView(updated.reach);
      },
      async devices() {
        return (await fetchDevicePrefs()).map((device) => ({
          fingerprint: device.fingerprint,
          name: device.name,
          kind: device.kind,
        }));
      },
    },

    async deleteProvider(id) {
      const key = providerIDs.key(id);
      await api(`/v1/engine/providers/${encodeURIComponent(key)}`, {
        method: "DELETE",
      });
      providerDTOs.delete(key);
    },

    async setProviderEnabled(id, enabled) {
      const provider = await providerForID(id);
      return providerView(await patchProvider(provider, { enabled }));
    },

    async setModelEnabled(id, enabled) {
      const location = modelLocation.get(id);
      if (!location) throw new Error(`Unknown model: ${id}`);
      const updated = await patchProviderModel(
        location.providerKey,
        location.modelKey,
        { enabled },
      );
      const model = updated.models.find(
        (item) => item.model_key === location.modelKey,
      );
      if (!model) throw new Error(`Model is unavailable: ${location.modelKey}`);
      return modelView(updated, model);
    },

    async createModels(providerID, inputs) {
      const provider = await providerForID(providerID);
      const createdKeys = new Set<string>();
      let updated = provider;
      // 一次只经单模型端点新增一个：批量导入发现的模型时，同供应商其它模型
      // （含页面打开后其它设备并发加的）不该被任何一次写入带着重编一遍。
      for (const input of inputs) {
        const fields = modelBody(input as Record<string, unknown>);
        createdKeys.add(fields.model_key);
        updated = await createProviderModel(provider.provider_key, fields);
      }
      return updated.models
        .filter((model) => createdKeys.has(model.model_key))
        .map((model) => modelView(updated, model));
    },

    async updateModel(id, input) {
      const location = modelLocation.get(id);
      if (!location) throw new Error(`Unknown model: ${id}`);
      const updated = await patchProviderModel(
        location.providerKey,
        location.modelKey,
        modelPatchBody(input as Record<string, unknown>),
      );
      const model = updated.models.find(
        (item) => item.model_key === location.modelKey,
      );
      if (!model) throw new Error(`Model is unavailable: ${location.modelKey}`);
      return modelView(updated, model);
    },

    async deleteModel(id) {
      const location = modelLocation.get(id);
      if (!location) throw new Error(`Unknown model: ${id}`);
      await deleteProviderModel(location.providerKey, location.modelKey);
      modelLocation.delete(id);
    },

    async setDefaultModel(providerID, modelID) {
      const provider = await providerForID(providerID);
      const model = provider.models.find(
        (item) =>
          modelIDs.id(`${provider.provider_key}:${item.model_key}`) === modelID,
      );
      if (!model) throw new Error(`Unknown default model: ${modelID}`);
      return providerView(
        await patchProvider(provider, { default_model_key: model.model_key }),
      );
    },

    async listEngineProfiles() {
      const [profiles, providers] = await Promise.all([
        fetchProfiles(),
        fetchProviders(),
      ]);
      return profiles.map((profile) => profileView(profile, providers));
    },

    async createEngineProfile(input) {
      assertWritableType(stringValue(input.type));
      const created = await api<ProfileDTO>("/v1/engine/profiles", {
        method: "POST",
        body: JSON.stringify(createProfileBody(input)),
      });
      return profileView(created, await fetchProviders());
    },

    async updateEngineProfile(id, input) {
      const profile = await profileForID(id);
      const updated = await api<ProfileDTO>(profilePath(profile.sync_id), {
        method: "PATCH",
        body: JSON.stringify(updateProfileBody(input)),
      });
      return profileView(updated, await fetchProviders());
    },

    // 控制台没有本机，所以不看 localOnly：问账号下每一台能跑会话的在线设备。
    async scanCLIs() {
      const devices = await fetchDevices();
      const machines = devices.filter(runsSessions);
      // 同名的机器带上后缀，否则「没有回应」分不清说的是哪台。
      const labels = machineLabelLookup(devices);
      return Promise.all(
        machines.map((device) =>
          scanDevice(device, deviceLabelText(labels.partsOf(device), uiT)),
        ),
      );
    },

    async deleteEngineProfile(id) {
      const key = profileIDs.key(id);
      await api(profilePath(key), { method: "DELETE" });
      profileDTOs.delete(key);
    },

    engineProfiles: {
      async references(id) {
        const response = await api<{
          agents: ProfileRefDTO[] | null;
          departments: ProfileRefDTO[] | null;
        }>(`${profilePath(profileIDs.key(id))}/references`);
        return {
          agents: (response.agents ?? []).map((ref) => ({
            id: referenceIDs.id(`agent:${ref.sync_id}`),
            name: ref.name,
          })),
          departments: (response.departments ?? []).map((ref) => ({
            id: referenceIDs.id(`department:${ref.sync_id}`),
            name: ref.name,
          })),
        };
      },

      async setAccountDefault(id) {
        await api(`${profilePath(profileIDs.key(id))}/account-default`, {
          method: "PUT",
        });
      },

      async deviceStatus(id) {
        return (await availability(profileIDs.key(id))).map(deviceStatusView);
      },

      // 编辑器的 CLI 模型段：问第一台能跑这份配置的设备，带上那台设备对这种运行时配的
      // CLI 路径（没配为空 = CLI 按 PATH 找）。
      async listCLIModels({ engineProfileId, refresh }) {
        const profile = await profileForID(engineProfileId);
        const fingerprint = await runnableDevice(profile.sync_id);
        return listCLIModelsOn(
          fingerprint,
          profile,
          { refresh },
          await deviceCLIPath(fingerprint, profile.type),
        );
      },
    },

    async testProvider(providerKey, modelKey) {
      const result = await leaseAware(
        relayRequest<EngineRPCResult>(rpcMethods.engineTest, {
          providerKey,
          ...(modelKey ? { modelKey } : {}),
        }),
      );
      return {
        ...result,
        openClawAgents: [],
        openClawModels: [],
        grantedScopes: [],
      };
    },

    // 表单占位用：这一端只知道长度，其余元数据一概没有（known: false）。
    async lookupModel(modelId) {
      const windows = await fetchContextWindows([modelId]);
      return {
        id: modelId,
        vendor: "",
        contextWindow: windows[modelId] ?? 0,
        maxOutput: 0,
        known: false,
      };
    },

    async discoverModels(providerKey) {
      let result: EngineDiscoverResult;
      try {
        result = await relayRequest<EngineDiscoverResult>(
          rpcMethods.engineDiscover,
          { providerKey },
        );
      } catch (err) {
        const reason = providerFailureReason(err);
        if (reason !== null) throw new Error(reason, { cause: err });
        throw err;
      }
      const models = result.models ?? [];
      // 长度只来自 server 的模型资料；查不到不挡发现模型。
      const windows = await fetchContextWindows(
        models.map((model) => model.modelId),
      ).catch((): Record<string, number> => ({}));
      return models.map((model) => ({
        id: model.modelId,
        name: model.name,
        vendor: "",
        contextWindow: windows[model.modelId] ?? 0,
        maxOutput: 0,
      }));
    },

    // 测的是这份配置将来真正会跑的那台设备（派发顺序里第一台能跑的）；还没保存的草稿
    // 没有可判的配置，只能问一台在线的 agentred 供应商连不连得上。
    async testEngineProfile(input) {
      const key =
        input.id === undefined ? undefined : profileIDs.find(input.id);
      const profile = key === undefined ? undefined : profileDTOs.get(key);
      assertSupportedBackendType(
        stringValue(input.type) || profile?.type || "",
        messages.unsupportedBackendReason,
      );
      const providerKey =
        stringValue(input.llmProviderKey) || profile?.provider_key || "";
      const modelKey =
        stringValue(input.llmModelKey) || profile?.model_key || "";
      const params = { providerKey, ...(modelKey ? { modelKey } : {}) };
      const result = await leaseAware(
        profile
          ? relayCall<EngineRPCResult>(
              await runnableDevice(profile.sync_id),
              rpcMethods.engineTest,
              params,
            )
          : relayRequest<EngineRPCResult>(rpcMethods.engineTest, params),
      );
      return {
        ...result,
        openClawAgents: [],
        openClawModels: [],
        grantedScopes: [],
      };
    },
  };

  // 写失败不露英文原文（规格 F5、G2）：超时、非 JSON 响应、断网换成当前语言的一句话，
  // 原值挂在 cause 上；服务端给的业务原因（ApiError）照旧原样交给包。
  for (const name of WRITE_PORTS) {
    const original = ports[name] as (...args: unknown[]) => Promise<unknown>;
    (ports as unknown as Record<string, unknown>)[name] = async (
      ...args: unknown[]
    ) => {
      try {
        return await original.apply(ports, args);
      } catch (err) {
        throw localizeTransportFailure(err, {
          create: name.startsWith("create"),
        });
      }
    };
  }

  return ports;
}

/** 会写东西的端口（读与探测不在此列：读失败由包的原位失败说明处理）。 */
const WRITE_PORTS = [
  "createProvider",
  "updateProvider",
  "deleteProvider",
  "setProviderEnabled",
  "setModelEnabled",
  "createModels",
  "updateModel",
  "deleteModel",
  "setDefaultModel",
  "createEngineProfile",
  "updateEngineProfile",
  "deleteEngineProfile",
] as const satisfies readonly (keyof EngineSettingsPorts)[];

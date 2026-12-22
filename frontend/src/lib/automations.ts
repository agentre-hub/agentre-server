/**
 * 自动化的网页端数据层（规格 2026-12-10-automation「网页端差异」）。
 *
 * 三段：
 *
 * 1. **线上形状**——`GET /v1/workspace/automations` 那一族、运行记录与 Webhook 三条，
 *    字段逐字照搬 server 的 JSON（`internal/api/workspace/automation.go`、
 *    `internal/api/automation/*.go`）。这里不发明字段，也不改名字。
 * 2. **HTTP**——`lib/api` 上的薄封装。写通道与看板 / 组织面同一条：账号取自会话，
 *    请求体里没有身份字段。
 * 3. **换算**——线上形状 ↔ 共享呈现件吃的 `AutomationDraft` / `AutomationView`。
 *    共享件按数字认项目、Agent 与引擎配置（桌面端本地表的自增主键），账号这一侧只有
 *    同步标识，所以借用看板那一本 `SyncIdRegistry` 发本页代号；保存时**只发用户改过
 *    的键**（指针语义：没动过的旧引用不挡保存，别人改的另一个字段也不会被盖回去）。
 *
 * 密钥环境变量的值只存在执行设备上：读回来是空的，写回去时永远不带值。
 */
import type {
  AutomationAgentIdentity,
  AutomationDraft,
  AutomationEnvRow,
  AutomationEditorField,
  AutomationExecDeviceView,
  AutomationFieldErrors,
  AutomationRunStatus,
  AutomationRunView,
  AutomationSourceDraft,
  AutomationTrigger,
  AutomationView,
} from "@agentre-hub/agentre-ui";

import { api } from "@/lib/api";
import type { SyncIdRegistry } from "@/lib/boardWire";
import { nextCronRun } from "@/lib/cronNext";
import { deviceDisplayName, type DeviceItem } from "@/lib/devices";
import { AUTOMATION_CODES } from "@/lib/errorCodes";
import { errorText } from "@/lib/errorText";
import { transportFailureText } from "@/lib/writeFailure";

/**
 * 自动化这一族端点的路径。路径的权威在 server 的 `mux.Meta`（`internal/api/`），
 * 这里只照抄；`__tests__/automations-contract.test.ts` 读那几份 Go 源逐条比对。
 */
export const AUTOMATION_PATHS = {
  list: "/v1/workspace/automations",
  detail: "/v1/workspace/automations/detail",
  create: "/v1/workspace/automations",
  update: "/v1/workspace/automations/update",
  delete: "/v1/workspace/automations/delete",
  toggle: "/v1/workspace/automations/toggle",
  runs: "/v1/automations/runs",
  lastRuns: "/v1/automations/last-runs",
  run: "/v1/automations/run",
  webhook: "/v1/automations/webhook",
  webhookRotate: "/v1/automations/webhook/rotate",
  webhookSecret: "/v1/automations/webhook/secret",
} as const;

/** 一条自动化定义（GET /v1/workspace/automations 的一行）。 */
export interface AutomationItem {
  sync_id: string;
  name: string;
  enabled: boolean;
  execution_device_fingerprint: string;
  schedule_enabled: boolean;
  schedule_cron: string;
  schedule_timezone: string;
  webhook_enabled: boolean;
  source_enabled: boolean;
  source_interpreter: string;
  source_interpreter_path: string;
  source_script: string;
  source_env: AutomationEnvItem[];
  project_sync_id?: string;
  agent_sync_id?: string;
  engine_profile_sync_id?: string;
  session_device_fingerprint: string;
  llm_provider_key?: string;
  llm_model_key?: string;
  permission_mode?: string;
  prompt: string;
}

/** 定义里的一行环境变量。密钥行没有值。 */
export interface AutomationEnvItem {
  key: string;
  value?: string;
  secret: boolean;
}

/** 环境变量行（写）：密钥行只允许缺席 / 空串的值。 */
export interface AutomationEnvFields {
  key: string;
  value?: string;
  secret: boolean;
}

/**
 * 浏览器能写的键。**指针 = 这次请求提到了这个键**：省略与清空是两件不同的事
 * （与组织面 / 看板同一口径）。
 */
export interface AutomationFields {
  name?: string;
  enabled?: boolean;
  execution_device_fingerprint?: string;
  schedule_enabled?: boolean;
  schedule_cron?: string;
  schedule_timezone?: string;
  webhook_enabled?: boolean;
  source_enabled?: boolean;
  source_interpreter?: string;
  source_interpreter_path?: string;
  source_script?: string;
  source_env?: AutomationEnvFields[];
  project_sync_id?: string;
  agent_sync_id?: string;
  engine_profile_sync_id?: string;
  session_device_fingerprint?: string;
  llm_provider_key?: string;
  llm_model_key?: string;
  permission_mode?: string;
  prompt?: string;
}

/** 写响应对（组织面那条写响应，七条写端点共用）。 */
export interface AutomationWriteResponse {
  sync_id: string;
  version: number;
}

/** 一条运行记录（POST /v1/automations/runs 与 GET 的同形）。 */
export interface AutomationRunReport {
  run_uid: string;
  revision: number;
  automation_sync_id: string;
  status: string;
  trigger: string;
  fired_at: number;
  started_at: number;
  finished_at: number;
  duration_ms: number;
  item_count: number;
  items: { title: string; dedupe_key?: string }[];
  prompt: string;
  reason: string;
  conversation_id: string;
  session_title: string;
  session_device_fingerprint: string;
  session_device_name: string;
}

/** 某条自动化最近一次运行的状态与触发时刻（GET /v1/automations/last-runs）。 */
export interface AutomationLastRun {
  automation_sync_id: string;
  status: string;
  fired_at: number;
}

/** 远程立即运行的应答：接收这次运行的执行设备。 */
export interface AutomationRunResult {
  event_id: string;
  device: { fingerprint: string; name: string; online: boolean };
}

/** Webhook 管理界面的那一份数据：地址一直可见，密钥本身从不下发。 */
export interface AutomationWebhookInfo {
  url: string;
  has_secret: boolean;
}

/** 读取一条自动化的运行记录上限：与 server 的保留条数一致。 */
export const AUTOMATION_RUNS_LIMIT = 200;

/** 解释器候选：server 的 allowlist（`automation_svc.ValidAutomationInterpreters`）。 */
const INTERPRETERS = [
  "bash",
  "sh",
  "node",
  "python",
  "pwsh",
  "powershell",
  "cmd",
] as const;

function post<T>(path: string, body: unknown): Promise<T> {
  return api<T>(path, { method: "POST", body: JSON.stringify(body) });
}

export async function fetchAutomations(): Promise<AutomationItem[]> {
  const res = await api<{ automations?: AutomationItem[] }>(
    AUTOMATION_PATHS.list,
  );
  return res.automations ?? [];
}

export async function fetchAutomation(syncId: string): Promise<AutomationItem> {
  const res = await api<{ automation: AutomationItem }>(
    `${AUTOMATION_PATHS.detail}?sync_id=${encodeURIComponent(syncId)}`,
  );
  return res.automation;
}

export function createAutomation(
  fields: AutomationFields,
): Promise<AutomationWriteResponse> {
  return post(AUTOMATION_PATHS.create, fields);
}

export function updateAutomation(
  syncId: string,
  fields: AutomationFields,
): Promise<AutomationWriteResponse> {
  return post(AUTOMATION_PATHS.update, { sync_id: syncId, ...fields });
}

export function deleteAutomation(
  syncId: string,
): Promise<AutomationWriteResponse> {
  return post(AUTOMATION_PATHS.delete, { sync_id: syncId });
}

export function toggleAutomation(
  syncId: string,
  enabled: boolean,
): Promise<AutomationWriteResponse> {
  return post(AUTOMATION_PATHS.toggle, { sync_id: syncId, enabled });
}

/** 读一条自动化的运行记录（新的在前）。 */
export async function fetchAutomationRuns(
  syncId: string,
  limit = AUTOMATION_RUNS_LIMIT,
): Promise<AutomationRunReport[]> {
  const query = new URLSearchParams({
    automation_sync_id: syncId,
    limit: String(limit),
  });
  const res = await api<{ runs?: AutomationRunReport[] }>(
    `${AUTOMATION_PATHS.runs}?${query.toString()}`,
  );
  return res.runs ?? [];
}

/** 账号下每条自动化最近一次运行的状态（列表按它着色，不必逐条各查一次）。 */
export async function fetchAutomationLastRuns(): Promise<AutomationLastRun[]> {
  const res = await api<{ runs?: AutomationLastRun[] }>(
    AUTOMATION_PATHS.lastRuns,
  );
  return res.runs ?? [];
}

/** 立即运行：server 把它写成一条 remote 收件箱事件，交给执行设备。 */
export function requestAutomationRun(
  syncId: string,
): Promise<AutomationRunResult> {
  return post(AUTOMATION_PATHS.run, { automation_sync_id: syncId });
}

/** 查看 / 开启 Webhook 地址（第一次调用时 server 生成地址）。 */
export function openAutomationWebhook(
  syncId: string,
): Promise<AutomationWebhookInfo> {
  return post(AUTOMATION_PATHS.webhook, { automation_sync_id: syncId });
}

/** 重新生成地址：旧地址立即失效。 */
export function rotateAutomationWebhook(
  syncId: string,
): Promise<AutomationWebhookInfo> {
  return post(AUTOMATION_PATHS.webhookRotate, { automation_sync_id: syncId });
}

/** 设置 / 清除签名密钥（空串 = 清除）。 */
export function setAutomationWebhookSecret(
  syncId: string,
  secret: string,
): Promise<AutomationWebhookInfo> {
  return post(AUTOMATION_PATHS.webhookSecret, {
    automation_sync_id: syncId,
    secret,
  });
}

// ── 换算 ────────────────────────────────────────────────────────────────────

/** 取本机 IANA 时区，取不到时退回 server 的默认值（Asia/Shanghai）。 */
export function resolveDefaultTimezone(): string {
  try {
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone;
    if (tz && tz.trim().length > 0) return tz;
  } catch {
    // 某些精简运行环境不提供时区。
  }
  return "Asia/Shanghai";
}

/** 模型目标字符串：供应商 key 在前、模型 key 在后（与 server 的两格对齐）。 */
export function encodeModelTarget(
  providerKey?: string,
  modelKey?: string,
): string {
  const provider = (providerKey ?? "").trim();
  const model = (modelKey ?? "").trim();
  if (!provider) return "";
  return model ? `${provider}/${model}` : provider;
}

/** 按首个 `/` 拆开模型目标（模型名自己可能带 `/`）。 */
export function decodeModelTarget(modelTarget: string): {
  providerKey: string;
  modelKey: string;
} {
  const raw = modelTarget.trim();
  if (!raw) return { providerKey: "", modelKey: "" };
  const slash = raw.indexOf("/");
  if (slash === -1) return { providerKey: raw, modelKey: "" };
  return {
    providerKey: raw.slice(0, slash),
    modelKey: raw.slice(slash + 1),
  };
}

/** 新建草稿：默认解释器 bash、工作日 9 点、本机时区，执行设备默认本机（网页端无本机）。 */
export function createEmptyDraft(opts: {
  defaultAgentId: number | null;
  defaultProjectId?: number | null;
  defaultExecDeviceFingerprint?: string;
}): AutomationDraft {
  return {
    name: "",
    execDeviceFingerprint: opts.defaultExecDeviceFingerprint ?? "",
    schedule: {
      enabled: true,
      cron: "0 9 * * 1-5",
      timezone: resolveDefaultTimezone(),
    },
    webhookEnabled: false,
    source: null,
    projectId: opts.defaultProjectId ?? null,
    agentId: opts.defaultAgentId,
    engineProfileId: null,
    deviceFingerprint: "",
    modelTarget: "",
    permissionMode: "",
    prompt: "",
  };
}

/** 线上定义 → 编辑器草稿。 */
export function automationToDraft(
  item: AutomationItem,
  ids: SyncIdRegistry,
): AutomationDraft {
  return {
    name: item.name ?? "",
    execDeviceFingerprint: item.execution_device_fingerprint ?? "",
    schedule: {
      enabled: Boolean(item.schedule_enabled),
      cron: item.schedule_cron ?? "",
      timezone: item.schedule_timezone || resolveDefaultTimezone(),
    },
    webhookEnabled: Boolean(item.webhook_enabled),
    // 草稿里有没有数据源看的是**有没有内容**，不是开没开：关掉之后脚本、解释器、
    // 路径与环境变量都留着，再打开时不用重填（`enabled` 才是那个开关）。
    source: hasSourceContent(item)
      ? {
          enabled: Boolean(item.source_enabled),
          interpreter: item.source_enabled
            ? item.source_interpreter || "bash"
            : (item.source_interpreter ?? ""),
          commandPath: item.source_interpreter_path ?? "",
          script: item.source_script ?? "",
          // 密钥行在 server 上只有键与标记：值读不回来，也不冒充「执行设备上缺值」。
          env: (item.source_env ?? []).map((row) => ({
            key: row.key,
            value: row.secret ? "" : (row.value ?? ""),
            secret: Boolean(row.secret),
          })),
        }
      : null,
    projectId: item.project_sync_id ? ids.idOf(item.project_sync_id) : null,
    agentId: item.agent_sync_id ? ids.idOf(item.agent_sync_id) : null,
    engineProfileId: item.engine_profile_sync_id
      ? ids.idOf(item.engine_profile_sync_id)
      : null,
    deviceFingerprint: item.session_device_fingerprint ?? "",
    modelTarget: encodeModelTarget(item.llm_provider_key, item.llm_model_key),
    permissionMode: item.permission_mode ?? "",
    prompt: item.prompt ?? "",
  };
}

/** 这条定义里到底有没有数据源：开关或任何一格内容都算。 */
function hasSourceContent(item: AutomationItem): boolean {
  return (
    Boolean(item.source_enabled) ||
    Boolean(item.source_interpreter) ||
    Boolean(item.source_interpreter_path) ||
    Boolean(item.source_script) ||
    (item.source_env?.length ?? 0) > 0
  );
}

/** 没有数据源时的空草稿：只用于逐字段比较，不会被画出来。 */
const EMPTY_SOURCE: AutomationSourceDraft = {
  enabled: false,
  interpreter: "",
  commandPath: "",
  script: "",
  env: [],
};

function envFields(env: AutomationEnvRow[]): AutomationEnvFields[] {
  return env.map((row) => {
    const key = row.key.trim();
    // 密钥行永远不带值：值只存在执行设备上，带值会被 server 拒绝（31716）。
    return row.secret
      ? { key, secret: true }
      : { key, value: row.value, secret: false };
  });
}

function sameEnv(a: AutomationEnvRow[], b: AutomationEnvRow[]): boolean {
  return (
    a.length === b.length &&
    a.every((row, index) => {
      const other = b[index];
      return (
        row.key === other.key &&
        row.value === other.value &&
        Boolean(row.secret) === Boolean(other.secret)
      );
    })
  );
}

/** 两份草稿内容逐字段相等：决定当前是否处于未保存的脏态。 */
export function draftsEqual(a: AutomationDraft, b: AutomationDraft): boolean {
  if (
    a.name !== b.name ||
    a.execDeviceFingerprint !== b.execDeviceFingerprint ||
    a.schedule.enabled !== b.schedule.enabled ||
    a.schedule.cron !== b.schedule.cron ||
    a.schedule.timezone !== b.schedule.timezone ||
    a.webhookEnabled !== b.webhookEnabled ||
    a.projectId !== b.projectId ||
    a.agentId !== b.agentId ||
    a.engineProfileId !== b.engineProfileId ||
    a.deviceFingerprint !== b.deviceFingerprint ||
    a.modelTarget !== b.modelTarget ||
    a.permissionMode !== b.permissionMode ||
    a.prompt !== b.prompt
  ) {
    return false;
  }
  const sourceA = a.source ?? EMPTY_SOURCE;
  const sourceB = b.source ?? EMPTY_SOURCE;
  return (
    sourceA.enabled === sourceB.enabled &&
    sourceA.interpreter === sourceB.interpreter &&
    sourceA.commandPath === sourceB.commandPath &&
    sourceA.script === sourceB.script &&
    sameEnv(sourceA.env, sourceB.env)
  );
}

/**
 * 把草稿摊成一次写请求：**只提用户改过的键**（`baseline` 为 null = 新建，全发）。
 *
 * 只发改过的键是服务端指针语义的另一半：服务端只校验这次提到的引用，所以一条自动化
 * 里没动过的旧引用不会挡住保存；同一个账号里别处改的另一个字段也不会被这次写盖回去。
 */
export function draftToFields(
  draft: AutomationDraft,
  baseline: AutomationDraft | null,
  ids: SyncIdRegistry,
): AutomationFields {
  const fields: AutomationFields = {};
  const fresh = baseline === null;

  if (fresh || draft.name !== baseline.name) fields.name = draft.name;
  if (fresh || draft.execDeviceFingerprint !== baseline.execDeviceFingerprint) {
    fields.execution_device_fingerprint = draft.execDeviceFingerprint;
  }

  const s = draft.schedule;
  if (fresh || s.enabled !== baseline.schedule.enabled) {
    fields.schedule_enabled = s.enabled;
  }
  if (fresh || s.cron !== baseline.schedule.cron) fields.schedule_cron = s.cron;
  if (fresh || s.timezone !== baseline.schedule.timezone) {
    fields.schedule_timezone = s.timezone;
  }

  if (fresh || draft.webhookEnabled !== baseline.webhookEnabled) {
    fields.webhook_enabled = draft.webhookEnabled;
  }

  const source = draft.source;
  const baseSource = baseline?.source ?? null;
  if (fresh || (source === null) !== (baseSource === null)) {
    // 「从来没有数据源」与「有一份」之间：整组说清楚（新建一份脚本，或整块删掉）。
    fields.source_enabled = source?.enabled ?? false;
    fields.source_interpreter = source?.interpreter ?? "";
    fields.source_interpreter_path = source?.commandPath ?? "";
    fields.source_script = source?.script ?? "";
    fields.source_env = source ? envFields(source.env) : [];
  } else if (source && baseSource) {
    // 开关与内容是两件事：关掉数据源只是 `source_enabled: false`，脚本留在原处
    // （服务端没被提到的那几个键原样保留），再打开时不用重填。
    if (source.enabled !== baseSource.enabled) {
      fields.source_enabled = source.enabled;
    }
    if (source.interpreter !== baseSource.interpreter) {
      fields.source_interpreter = source.interpreter;
    }
    if (source.commandPath !== baseSource.commandPath) {
      fields.source_interpreter_path = source.commandPath;
    }
    if (source.script !== baseSource.script) {
      fields.source_script = source.script;
    }
    if (!sameEnv(source.env, baseSource.env)) {
      fields.source_env = envFields(source.env);
    }
  }

  const putRef = (
    key: "project_sync_id" | "agent_sync_id" | "engine_profile_sync_id",
    next: number | null,
    prev: number | null,
  ) => {
    if (fresh || next !== prev) {
      fields[key] = next ? ids.syncIdOf(next) : "";
    }
  };
  putRef("project_sync_id", draft.projectId, baseline?.projectId ?? null);
  putRef("agent_sync_id", draft.agentId, baseline?.agentId ?? null);
  putRef(
    "engine_profile_sync_id",
    draft.engineProfileId,
    baseline?.engineProfileId ?? null,
  );

  if (fresh || draft.deviceFingerprint !== baseline.deviceFingerprint) {
    fields.session_device_fingerprint = draft.deviceFingerprint;
  }

  if (fresh || draft.modelTarget !== baseline.modelTarget) {
    const { providerKey, modelKey } = decodeModelTarget(draft.modelTarget);
    fields.llm_provider_key = providerKey;
    fields.llm_model_key = modelKey;
  }

  if (fresh || draft.permissionMode !== baseline.permissionMode) {
    fields.permission_mode = draft.permissionMode;
  }
  if (fresh || draft.prompt !== baseline.prompt) fields.prompt = draft.prompt;

  return fields;
}

/**
 * 后端拒绝码 → 编辑器字段。数值出处：`internal/pkg/code/code.go`（31704–31721）。
 *
 * 每一条拒绝都有自己的码与本地化文案，界面据此把话说在出错的那个字段下面；
 * 认不出的失败落到页面级提示（`form`），绝不吞掉。
 */
const FIELD_BY_ERROR_CODE: Readonly<Record<number, AutomationEditorField>> = {
  [AUTOMATION_CODES.AutomationNameRequired]: "name",
  [AUTOMATION_CODES.AutomationNameDuplicated]: "name",
  [AUTOMATION_CODES.AutomationAgentRequired]: "agent",
  [AUTOMATION_CODES.AutomationAgentNotFound]: "agent",
  [AUTOMATION_CODES.AutomationPromptRequired]: "prompt",
  [AUTOMATION_CODES.AutomationExecutionDeviceRequired]: "execDevice",
  [AUTOMATION_CODES.AutomationExecutionDeviceInvalid]: "execDevice",
  [AUTOMATION_CODES.AutomationInvalidSchedule]: "cron",
  [AUTOMATION_CODES.AutomationInvalidTimezone]: "timezone",
  [AUTOMATION_CODES.AutomationInvalidInterpreter]: "interpreter",
  [AUTOMATION_CODES.AutomationScriptRequired]: "script",
  [AUTOMATION_CODES.AutomationInvalidEnv]: "env",
  [AUTOMATION_CODES.AutomationSecretValueRefused]: "env",
  // 会话设备、项目、引擎配置、供应商与模型没有自己的字段：它们那一排 pill 谁都不
  // 独占一格，说在整张表单下面比指错一个更准。
  [AUTOMATION_CODES.AutomationSessionDeviceInvalid]: "form",
  [AUTOMATION_CODES.AutomationProjectNotFound]: "form",
  [AUTOMATION_CODES.AutomationEngineProfileNotFound]: "form",
  [AUTOMATION_CODES.AutomationProviderNotFound]: "form",
  [AUTOMATION_CODES.AutomationModelNotFound]: "form",
};

/**
 * 一次保存失败 → 字段错误。
 *
 * 认得出码就落到那个字段、带 server 那句话（它的文案已经按请求语言本地化过）；
 * 认不出（传输层失败、服务不可用、别的段位）落到 `form`——那是编辑器底部的页面级
 * 提示，用户至少看得到失败，而不是按钮转了一圈什么都没发生。
 */
export function mapAutomationSaveError(err: unknown): AutomationFieldErrors {
  const coded = err instanceof Error ? err : null;
  const code = (err as { code?: unknown } | null)?.code;
  const message = coded?.message?.trim() ?? "";
  if (typeof code === "number") {
    const field = FIELD_BY_ERROR_CODE[code];
    const text = message || errorText(err);
    return field ? { [field]: text } : { form: text };
  }
  return { form: transportFailureText(err) ?? errorText(err) };
}

const VALID_RUN_STATUSES = new Set<string>([
  "queued",
  "running",
  "waiting",
  "completed",
  "failed",
  "stopped",
  "skipped",
  "no_items",
  "script_failed",
  "dispatch_failed",
  "expired",
]);
const VALID_TRIGGERS = new Set<string>([
  "schedule",
  "manual",
  "remote",
  "webhook",
]);

function normalizeRunStatus(raw: string | undefined): AutomationRunStatus {
  return raw && VALID_RUN_STATUSES.has(raw)
    ? (raw as AutomationRunStatus)
    : "failed";
}

function normalizeTrigger(raw: string | undefined): AutomationTrigger {
  return raw && VALID_TRIGGERS.has(raw) ? (raw as AutomationTrigger) : "manual";
}

/** 一条运行记录 → 运行记录页签的视图。 */
export function runToView(run: AutomationRunReport): AutomationRunView {
  const conversationId = run.conversation_id ?? "";
  return {
    id: run.run_uid,
    status: normalizeRunStatus(run.status),
    trigger: normalizeTrigger(run.trigger),
    firedAt: run.fired_at,
    durationMs: run.duration_ms ?? 0,
    itemCount: run.item_count ?? run.items?.length ?? 0,
    items: (run.items ?? []).map((entry) => ({
      title: entry.title,
      dedupeKey: entry.dedupe_key ?? "",
    })),
    prompt: run.prompt ?? "",
    reason: run.reason ?? "",
    // 网页端按对话标识打开会话（`/chat/:conversationId`）；没有标识就没有可开的东西。
    session: conversationId
      ? {
          title: run.session_title ?? "",
          deviceName: run.session_device_name ?? "",
          openable: true,
        }
      : null,
  };
}

/** 未收尾的运行状态：只有它们值得轮询。 */
export function isRunInFlight(status: string): boolean {
  return status === "queued" || status === "running" || status === "waiting";
}

/** 账号里的桌面端 → 执行设备候选（agentred 不能做执行设备）。 */
export function execDeviceOptions(
  devices: readonly DeviceItem[],
): AutomationExecDeviceView[] {
  return devices
    .filter((device) => device.kind === "desktop")
    .map((device) => ({
      fingerprint: device.fingerprint,
      name: deviceDisplayName(device),
      online: Boolean(device.online),
      isCurrent: Boolean(device.is_this_device),
    }));
}

/** 解释器候选（网页端无从探测执行设备，安装态一律未知 → 不置灰）。 */
export function interpreterOptions() {
  return INTERPRETERS.map((key) => ({ key, path: "", installed: true }));
}

/** 一条自动化 → 列表项 / 头部视图。 */
export function automationToView(
  item: AutomationItem,
  opts: {
    ids: SyncIdRegistry;
    agentBySyncId?: ReadonlyMap<string, AgentFace>;
    lastRun?: { status: string; fired_at: number } | null;
    execDevices?: readonly AutomationExecDeviceView[] | null;
    /** 「下次」从这一刻起算。 */
    now: number;
  },
): AutomationView {
  const agentSyncId = item.agent_sync_id ?? "";
  const fingerprint = item.execution_device_fingerprint;
  const device = opts.execDevices?.find(
    (candidate) => candidate.fingerprint === fingerprint,
  );
  return {
    id: item.sync_id,
    name: item.name,
    enabled: Boolean(item.enabled),
    // 没读到设备清单（null / 未传）就不说设备的事；读到了而里面找不到它，才是
    // 「执行设备已从账号移除」，名字空着交给共享包明说。
    execDevice:
      !fingerprint || opts.execDevices == null
        ? null
        : {
            fingerprint,
            name: device?.name ?? "",
            online: Boolean(device?.online),
            isCurrent: Boolean(device?.isCurrent),
          },
    schedule: {
      enabled: Boolean(item.schedule_enabled),
      cron: item.schedule_cron ?? "",
      timezone: item.schedule_timezone ?? "",
      // server 上只有 cron 与上次运行，下次触发时刻按执行设备那套规则在这里算。
      nextRunAt: item.schedule_enabled
        ? nextCronRun(
            item.schedule_cron ?? "",
            item.schedule_timezone ?? "",
            opts.now,
          )
        : 0,
    },
    webhookEnabled: Boolean(item.webhook_enabled),
    source: item.source_enabled
      ? {
          enabled: true,
          interpreter: item.source_interpreter,
          lastCheckedAt: 0,
        }
      : { enabled: false },
    agent: agentSyncId
      ? withAgentId(agentSyncId, opts.agentBySyncId?.get(agentSyncId))
      : null,
    lastRun: opts.lastRun
      ? {
          status: normalizeRunStatus(opts.lastRun.status),
          at: opts.lastRun.fired_at,
        }
      : null,
  };
}

/** 草稿照现在的写法存下去之后，下一次什么时候触发；没开定时或算不出时为 0。 */
export function draftNextRunAt(draft: AutomationDraft, now: number): number {
  return draft.schedule.enabled
    ? nextCronRun(draft.schedule.cron, draft.schedule.timezone, now)
    : 0;
}

/** 新建未保存草稿在详情区的预览视图（不进左侧列表）。 */
export function draftToPreviewView(
  draft: AutomationDraft,
  opts: {
    ids: SyncIdRegistry;
    agentBySyncId?: ReadonlyMap<string, AgentFace>;
    execDevices?: readonly AutomationExecDeviceView[] | null;
    now: number;
  },
): AutomationView {
  const fingerprint = draft.execDeviceFingerprint.trim();
  let execDevice: AutomationExecDeviceView | null = null;
  if (opts.execDevices != null) {
    if (fingerprint) {
      // 清单里找不到就是已移除：不能退化成「这台设备」。
      execDevice = opts.execDevices.find(
        (device) => device.fingerprint === fingerprint,
      ) ?? { fingerprint, name: "", online: false, isCurrent: false };
    } else {
      execDevice = opts.execDevices.find((device) => device.isCurrent) ?? null;
    }
  }
  const agentSyncId = draft.agentId ? opts.ids.syncIdOf(draft.agentId) : "";
  return {
    id: DRAFT_AUTOMATION_ID,
    name: draft.name,
    enabled: true,
    execDevice,
    schedule: {
      enabled: draft.schedule.enabled,
      cron: draft.schedule.cron,
      timezone: draft.schedule.timezone,
      nextRunAt: draftNextRunAt(draft, opts.now),
    },
    webhookEnabled: draft.webhookEnabled,
    source: draft.source?.enabled
      ? { enabled: true, interpreter: draft.source.interpreter }
      : { enabled: false },
    agent: agentSyncId
      ? withAgentId(agentSyncId, opts.agentBySyncId?.get(agentSyncId))
      : null,
    lastRun: null,
  };
}

/** 宿主那份 Agent 名单只带画脸要的几格：标识由同步标识补上。 */
type AgentFace = Omit<AutomationAgentIdentity, "id">;

/** 共享件按 `id` 认 Agent：标识在这里补上。 */
function withAgentId(
  id: string,
  agent: AgentFace | undefined,
): AutomationAgentIdentity | null {
  return agent ? { ...agent, id } : null;
}

/** 未保存的新建草稿在详情区用的临时标识（绝不放进左侧列表）。 */
export const DRAFT_AUTOMATION_ID = "__draft__";

// ── 5 段 cron 表达式的即时校验 ──────────────────────────────────────────────

const MONTH_NAMES = new Set([
  "jan",
  "feb",
  "mar",
  "apr",
  "may",
  "jun",
  "jul",
  "aug",
  "sep",
  "oct",
  "nov",
  "dec",
]);
const DOW_NAMES = new Set(["sun", "mon", "tue", "wed", "thu", "fri", "sat"]);

/** 一个 cron 字段：逗号分隔的若干项，每项可带 `/步长`。 */
function cronFieldValid(
  field: string,
  min: number,
  max: number,
  names?: ReadonlySet<string>,
): boolean {
  if (!field) return false;
  return field.split(",").every((part) => {
    const [range, step, ...rest] = part.split("/");
    if (rest.length > 0) return false;
    if (step !== undefined && (!/^\d+$/.test(step) || Number(step) === 0)) {
      return false;
    }
    if (range === "*" || range === "?") return true;
    const single = (token: string): boolean => {
      const lower = token.toLowerCase();
      if (names?.has(lower)) return true;
      if (!/^\d+$/.test(token)) return false;
      const value = Number(token);
      return value >= min && value <= max;
    };
    if (range.includes("-")) {
      const bounds = range.split("-");
      if (bounds.length !== 2) return false;
      if (!single(bounds[0]) || !single(bounds[1])) return false;
      return true;
    }
    return single(range);
  });
}

/**
 * 5 段（分 时 日 月 周）cron 表达式看起来是否成立。
 *
 * 只给编辑器的副标题用：权威校验在 server（`AutomationInvalidSchedule`，31711），
 * 那一条连「2 月 30 日这类永远不触发」都算进去了。共享包刻意不引入 cron 解析库
 * （`AutomationEditorProps.cronValid` 的注释写明由宿主算），所以这一段是宿主的。
 */
export function isCronExpression(expr: string): boolean {
  const fields = expr.trim().split(/\s+/);
  if (fields.length !== 5) return false;
  return (
    cronFieldValid(fields[0], 0, 59) &&
    cronFieldValid(fields[1], 0, 23) &&
    cronFieldValid(fields[2], 1, 31) &&
    cronFieldValid(fields[3], 1, 12, MONTH_NAMES) &&
    cronFieldValid(fields[4], 0, 7, DOW_NAMES)
  );
}

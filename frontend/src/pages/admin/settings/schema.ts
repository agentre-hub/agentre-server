/**
 * 设置页的字段表：分节顺序、JSON 字段名、标签键、单位与取值范围。
 *
 * 只放事实，不放 JSX。字段的 JSON 名字与 `internal/pkg/runtimesettings` 的契约一致；
 * 标签键全写在字面量里，语言包的「没有读者」守卫才认得出每一栏都还有人用。
 */
import { formatBytes } from "@/components/admin/format";

export type Section =
  "registration" | "auth" | "rate_limit" | "network" | "release" | "git";

export const SECTIONS: readonly Section[] = [
  "registration",
  "auth",
  "rate_limit",
  "network",
  "release",
  "git",
];

export type DurationUnit = "second" | "minute" | "hour" | "day";

export const UNIT_SECONDS: Record<DurationUnit, number> = {
  second: 1,
  minute: 60,
  hour: 3_600,
  day: 86_400,
};

export type FieldKey =
  | "registration_open"
  | "allowed_email_domains"
  | "session_ttl"
  | "access_ttl"
  | "refresh_ttl"
  | "device_code_ttl"
  | "poll_interval"
  | "passkey_max"
  | "authorize_per_ip"
  | "github_authorize_per_ip"
  | "github_callback_per_ip"
  | "passkey_register_per_ip"
  | "passkey_register_per_account"
  | "passkey_login_per_ip"
  | "introspect_per_account"
  | "engine_lease_per_device"
  | "automation_hook_per_ip"
  | "automation_hook_per_token"
  | "trusted_proxies"
  | "port_forward_domain"
  | "release_enabled"
  | "release_base_url"
  | "release_cache_ttl"
  | "git_quota_bytes";

export type RateLimitField =
  | "authorize_per_ip"
  | "github_authorize_per_ip"
  | "github_callback_per_ip"
  | "passkey_register_per_ip"
  | "passkey_register_per_account"
  | "passkey_login_per_ip"
  | "introspect_per_account"
  | "engine_lease_per_device"
  | "automation_hook_per_ip"
  | "automation_hook_per_token";

export const RATE_LIMIT_FIELDS: readonly RateLimitField[] = [
  "authorize_per_ip",
  "github_authorize_per_ip",
  "github_callback_per_ip",
  "passkey_register_per_ip",
  "passkey_register_per_account",
  "passkey_login_per_ip",
  "introspect_per_account",
  "engine_lease_per_device",
  "automation_hook_per_ip",
  "automation_hook_per_token",
];

export interface SettingsValues {
  registration: {
    registration_open: boolean;
    allowed_email_domains: string[];
  };
  auth: {
    session_ttl: number;
    access_ttl: number;
    refresh_ttl: number;
    device_code_ttl: number;
    poll_interval: number;
    passkey_max: number;
  };
  rate_limit: Record<RateLimitField, number>;
  network: {
    trusted_proxies: string[];
    port_forward_domain: string;
  };
  release: {
    release_enabled: boolean;
    release_base_url: string;
    release_cache_ttl: number;
  };
  git: {
    git_quota_bytes: number;
  };
}

export interface SettingsResponse {
  values: SettingsValues;
  defaults: SettingsValues;
  request: { remote: string; xff: string };
}

export interface DurationInput {
  value: string;
  unit: DurationUnit;
}

export interface SettingsDraft {
  registration: {
    registration_open: boolean;
    allowed_email_domains: string[];
  };
  auth: {
    session_ttl: DurationInput;
    access_ttl: DurationInput;
    refresh_ttl: DurationInput;
    device_code_ttl: DurationInput;
    poll_interval: DurationInput;
    passkey_max: string;
  };
  rate_limit: Record<RateLimitField, string>;
  network: {
    trusted_proxies: string[];
    port_forward_domain: string;
  };
  release: {
    release_enabled: boolean;
    release_base_url: string;
    release_cache_ttl: DurationInput;
  };
  git: {
    git_quota_bytes: string;
  };
}

export const SECTION_LABEL_KEYS: Record<Section, string> = {
  registration: "adminSettings.sections.registration",
  auth: "adminSettings.sections.auth",
  rate_limit: "adminSettings.sections.rate_limit",
  network: "adminSettings.sections.network",
  release: "adminSettings.sections.release",
  git: "adminSettings.sections.git",
};

export const FIELD_LABEL_KEYS: Record<FieldKey, string> = {
  registration_open: "adminSettings.fields.registration_open",
  allowed_email_domains: "adminSettings.fields.allowed_email_domains",
  session_ttl: "adminSettings.fields.session_ttl",
  access_ttl: "adminSettings.fields.access_ttl",
  refresh_ttl: "adminSettings.fields.refresh_ttl",
  device_code_ttl: "adminSettings.fields.device_code_ttl",
  poll_interval: "adminSettings.fields.poll_interval",
  passkey_max: "adminSettings.fields.passkey_max",
  authorize_per_ip: "adminSettings.fields.authorize_per_ip",
  github_authorize_per_ip: "adminSettings.fields.github_authorize_per_ip",
  github_callback_per_ip: "adminSettings.fields.github_callback_per_ip",
  passkey_register_per_ip: "adminSettings.fields.passkey_register_per_ip",
  passkey_register_per_account:
    "adminSettings.fields.passkey_register_per_account",
  passkey_login_per_ip: "adminSettings.fields.passkey_login_per_ip",
  introspect_per_account: "adminSettings.fields.introspect_per_account",
  engine_lease_per_device: "adminSettings.fields.engine_lease_per_device",
  automation_hook_per_ip: "adminSettings.fields.automation_hook_per_ip",
  automation_hook_per_token: "adminSettings.fields.automation_hook_per_token",
  trusted_proxies: "adminSettings.fields.trusted_proxies",
  port_forward_domain: "adminSettings.fields.port_forward_domain",
  release_enabled: "adminSettings.fields.release_enabled",
  release_base_url: "adminSettings.fields.release_base_url",
  release_cache_ttl: "adminSettings.fields.release_cache_ttl",
  git_quota_bytes: "adminSettings.fields.git_quota_bytes",
};

export const UNIT_LABEL_KEYS: Record<
  DurationUnit | "count" | "perMinute" | "gigabyte",
  string
> = {
  second: "adminSettings.units.second",
  minute: "adminSettings.units.minute",
  hour: "adminSettings.units.hour",
  day: "adminSettings.units.day",
  count: "adminSettings.units.count",
  perMinute: "adminSettings.units.perMinute",
  gigabyte: "adminSettings.units.gigabyte",
};

export const SECTION_FIELDS: Record<Section, readonly FieldKey[]> = {
  registration: ["registration_open", "allowed_email_domains"],
  auth: [
    "session_ttl",
    "access_ttl",
    "refresh_ttl",
    "device_code_ttl",
    "poll_interval",
    "passkey_max",
  ],
  rate_limit: RATE_LIMIT_FIELDS,
  network: ["trusted_proxies", "port_forward_domain"],
  release: ["release_enabled", "release_base_url", "release_cache_ttl"],
  git: ["git_quota_bytes"],
};

export const RENDERED_FIELDS: Record<Section, readonly FieldKey[]> = {
  registration: SECTION_FIELDS.registration,
  auth: SECTION_FIELDS.auth,
  rate_limit: SECTION_FIELDS.rate_limit,
  network: SECTION_FIELDS.network,
  release: SECTION_FIELDS.release,
  git: SECTION_FIELDS.git,
};

type FieldMeta =
  | { kind: "toggle" }
  | {
      kind: "duration";
      units: readonly DurationUnit[];
      min: number;
      max: number;
    }
  | { kind: "number"; unit: "count" | "perMinute"; min: number; max: number }
  | { kind: "bytes"; unit: "gigabyte"; min: number; max: number }
  | { kind: "tags"; maxItems: number }
  | { kind: "text" };

export const FIELD_META: Record<FieldKey, FieldMeta> = {
  registration_open: { kind: "toggle" },
  allowed_email_domains: { kind: "tags", maxItems: 100 },
  session_ttl: {
    kind: "duration",
    units: ["hour", "day"],
    min: 3_600,
    max: 90 * 86_400,
  },
  access_ttl: {
    kind: "duration",
    units: ["minute", "hour"],
    min: 300,
    max: 86_400,
  },
  refresh_ttl: {
    kind: "duration",
    units: ["hour", "day"],
    min: 86_400,
    max: 365 * 86_400,
  },
  device_code_ttl: {
    kind: "duration",
    units: ["minute"],
    min: 60,
    max: 3_600,
  },
  poll_interval: {
    kind: "duration",
    units: ["second"],
    min: 1,
    max: 60,
  },
  passkey_max: { kind: "number", unit: "count", min: 1, max: 100 },
  authorize_per_ip: {
    kind: "number",
    unit: "perMinute",
    min: 1,
    max: 10_000,
  },
  github_authorize_per_ip: {
    kind: "number",
    unit: "perMinute",
    min: 1,
    max: 10_000,
  },
  github_callback_per_ip: {
    kind: "number",
    unit: "perMinute",
    min: 1,
    max: 10_000,
  },
  passkey_register_per_ip: {
    kind: "number",
    unit: "perMinute",
    min: 1,
    max: 10_000,
  },
  passkey_register_per_account: {
    kind: "number",
    unit: "perMinute",
    min: 1,
    max: 10_000,
  },
  passkey_login_per_ip: {
    kind: "number",
    unit: "perMinute",
    min: 1,
    max: 10_000,
  },
  introspect_per_account: {
    kind: "number",
    unit: "perMinute",
    min: 1,
    max: 10_000,
  },
  engine_lease_per_device: {
    kind: "number",
    unit: "perMinute",
    min: 1,
    max: 10_000,
  },
  automation_hook_per_ip: {
    kind: "number",
    unit: "perMinute",
    min: 1,
    max: 10_000,
  },
  automation_hook_per_token: {
    kind: "number",
    unit: "perMinute",
    min: 1,
    max: 10_000,
  },
  trusted_proxies: { kind: "tags", maxItems: 50 },
  port_forward_domain: { kind: "text" },
  release_enabled: { kind: "toggle" },
  release_base_url: { kind: "text" },
  release_cache_ttl: {
    kind: "duration",
    units: ["minute", "hour"],
    min: 300,
    max: 86_400,
  },
  // 服务端的原始上下界（字节）与 `runtimesettings` 一致：先换算成 GB 再比较，于是
  // 输入框里的整数 GB 与它会拒绝的值永远同一条线。
  git_quota_bytes: {
    kind: "bytes",
    unit: "gigabyte",
    min: 1024 ** 2,
    max: 1024 ** 4,
  },
};

const LESS_THAN: Partial<Record<FieldKey, FieldKey>> = {
  access_ttl: "refresh_ttl",
  poll_interval: "device_code_ttl",
};

/** GB 输入框与字节口径共用这一个 1024 进制换算。 */
const GIB = 1024 ** 3;

const DOMAIN_RE = /^(?!-)[a-z0-9-]+(\.[a-z0-9-]+)+$/i;
/** 端口转发域名还可以写成 `*-后缀.域名`：前缀与后缀同在一段，`*.域名` 的证书就能覆盖。 */
const FORWARD_DOMAIN_RE =
  /^(\*-[a-z0-9]|(?!-)[a-z0-9-])[a-z0-9-]*(\.[a-z0-9-]+)+$/i;
const IPV4 =
  /^(25[0-5]|2[0-4]\d|1?\d?\d)(\.(25[0-5]|2[0-4]\d|1?\d?\d)){3}(\/(3[0-2]|[12]?\d))?$/;
const IPV6 = /^[0-9a-f:]+:[0-9a-f:]*(\/(12[0-8]|1[01]\d|\d?\d))?$/i;

type Translate = (key: string, options?: Record<string, unknown>) => string;

function formatNumber(value: number): string {
  return Number(value.toFixed(3)).toString();
}

/** 最大的、能整除这个秒数的单位；都不整除时退回最小单位（保留小数）。 */
export function durationInput(
  seconds: number,
  units: readonly DurationUnit[],
): DurationInput {
  const fallback = units[0];
  if (!Number.isFinite(seconds)) return { value: "", unit: fallback };
  for (let index = units.length - 1; index >= 0; index -= 1) {
    const unit = units[index];
    const size = UNIT_SECONDS[unit];
    if (seconds % size === 0) {
      return { value: String(seconds / size), unit };
    }
  }
  return {
    value: formatNumber(seconds / UNIT_SECONDS[fallback]),
    unit: fallback,
  };
}

export function durationSeconds(input: DurationInput): number {
  if (input.value.trim() === "") return Number.NaN;
  const value = Number(input.value);
  if (!Number.isFinite(value)) return Number.NaN;
  return value * UNIT_SECONDS[input.unit];
}

function numberFromInput(value: string): number {
  if (value.trim() === "") return Number.NaN;
  return Number(value);
}

function formatDuration(
  seconds: number,
  units: readonly DurationUnit[],
  t: Translate,
): string {
  const input = durationInput(seconds, units);
  return `${input.value} ${t(UNIT_LABEL_KEYS[input.unit])}`;
}

function rangeText(field: FieldKey, t: Translate): string {
  const meta = FIELD_META[field];
  if (meta.kind === "duration") {
    return t("adminSettings.errors.outOfRange", {
      min: formatDuration(meta.min, meta.units, t),
      max: formatDuration(meta.max, meta.units, t),
    });
  }
  if (meta.kind === "number") {
    const unit = t(UNIT_LABEL_KEYS[meta.unit]);
    return t("adminSettings.errors.outOfRange", {
      min: `${meta.min} ${unit}`,
      max: `${meta.max} ${unit}`,
    });
  }
  if (meta.kind === "bytes") {
    return t("adminSettings.errors.outOfRange", {
      min: formatBytes(meta.min),
      max: formatBytes(meta.max),
    });
  }
  return t("adminSettings.errors.invalid");
}

function lessThanText(field: FieldKey, t: Translate): string {
  const other = LESS_THAN[field];
  return t("adminSettings.errors.mustBeLessThan", {
    field: other ? t(FIELD_LABEL_KEYS[other]) : "",
  });
}

export function formatFieldValue(
  field: FieldKey,
  value: unknown,
  t: Translate,
): string {
  const meta = FIELD_META[field];
  if (meta.kind === "toggle") {
    return t(value ? "adminSettings.on" : "adminSettings.off");
  }
  if (meta.kind === "duration") {
    return formatDuration(value as number, meta.units, t);
  }
  if (meta.kind === "number") {
    return `${value} ${t(UNIT_LABEL_KEYS[meta.unit])}`;
  }
  if (meta.kind === "bytes") {
    return `${formatNumber((value as number) / GIB)} ${t(UNIT_LABEL_KEYS[meta.unit])}`;
  }
  if (meta.kind === "tags") {
    const items = value as string[];
    if (items.length > 0) return items.join(", ");
    return t(
      field === "allowed_email_domains"
        ? "adminSettings.values.anyDomain"
        : "adminSettings.values.none",
    );
  }
  const text = String(value ?? "");
  return text === "" ? t("adminSettings.values.empty") : text;
}

export function draftValueFromApi(field: FieldKey, value: unknown): unknown {
  const meta = FIELD_META[field];
  if (meta.kind === "duration") {
    return durationInput(value as number, meta.units);
  }
  if (meta.kind === "number") return String(value);
  if (meta.kind === "bytes") return formatNumber((value as number) / GIB);
  if (meta.kind === "tags") return [...(value as string[])];
  return value;
}

function apiValueFromDraft(field: FieldKey, value: unknown): unknown {
  const meta = FIELD_META[field];
  if (meta.kind === "duration") return durationSeconds(value as DurationInput);
  if (meta.kind === "number") return numberFromInput(value as string);
  if (meta.kind === "bytes") return numberFromInput(value as string) * GIB;
  return value;
}

function sameValue(a: unknown, b: unknown): boolean {
  if (Array.isArray(a) && Array.isArray(b)) {
    return a.length === b.length && a.every((item, index) => item === b[index]);
  }
  return a === b;
}

export function draftFieldValue(
  draft: SettingsDraft,
  section: Section,
  field: FieldKey,
): unknown {
  return (draft[section] as Record<string, unknown>)[field];
}

export function isFieldDirty(
  section: Section,
  field: FieldKey,
  draft: SettingsDraft,
  baseline: SettingsValues,
): boolean {
  const draftValue = apiValueFromDraft(
    field,
    draftFieldValue(draft, section, field),
  );
  const baselineValue = (baseline[section] as Record<string, unknown>)[field];
  return !sameValue(draftValue, baselineValue);
}

export function toDraft(values: SettingsValues): SettingsDraft {
  return {
    registration: {
      registration_open: values.registration.registration_open,
      allowed_email_domains: [...values.registration.allowed_email_domains],
    },
    auth: {
      session_ttl: durationInput(
        values.auth.session_ttl,
        FIELD_META.session_ttl.kind === "duration"
          ? FIELD_META.session_ttl.units
          : [],
      ),
      access_ttl: durationInput(
        values.auth.access_ttl,
        FIELD_META.access_ttl.kind === "duration"
          ? FIELD_META.access_ttl.units
          : [],
      ),
      refresh_ttl: durationInput(
        values.auth.refresh_ttl,
        FIELD_META.refresh_ttl.kind === "duration"
          ? FIELD_META.refresh_ttl.units
          : [],
      ),
      device_code_ttl: durationInput(
        values.auth.device_code_ttl,
        FIELD_META.device_code_ttl.kind === "duration"
          ? FIELD_META.device_code_ttl.units
          : [],
      ),
      poll_interval: durationInput(
        values.auth.poll_interval,
        FIELD_META.poll_interval.kind === "duration"
          ? FIELD_META.poll_interval.units
          : [],
      ),
      passkey_max: String(values.auth.passkey_max),
    },
    rate_limit: Object.fromEntries(
      RATE_LIMIT_FIELDS.map((field) => [
        field,
        String(values.rate_limit[field]),
      ]),
    ) as Record<RateLimitField, string>,
    network: {
      trusted_proxies: [...values.network.trusted_proxies],
      port_forward_domain: values.network.port_forward_domain,
    },
    release: {
      release_enabled: values.release.release_enabled,
      release_base_url: values.release.release_base_url,
      release_cache_ttl: durationInput(
        values.release.release_cache_ttl,
        FIELD_META.release_cache_ttl.kind === "duration"
          ? FIELD_META.release_cache_ttl.units
          : [],
      ),
    },
    git: {
      git_quota_bytes: formatNumber(
        values.git.git_quota_bytes / (1024 * 1024 * 1024),
      ),
    },
  };
}

export function sectionValues(
  section: Section,
  draft: SettingsDraft,
): SettingsValues[Section] {
  switch (section) {
    case "registration":
      return {
        registration_open: draft.registration.registration_open,
        allowed_email_domains: [...draft.registration.allowed_email_domains],
      };
    case "auth":
      return {
        session_ttl: durationSeconds(draft.auth.session_ttl),
        access_ttl: durationSeconds(draft.auth.access_ttl),
        refresh_ttl: durationSeconds(draft.auth.refresh_ttl),
        device_code_ttl: durationSeconds(draft.auth.device_code_ttl),
        poll_interval: durationSeconds(draft.auth.poll_interval),
        passkey_max: numberFromInput(draft.auth.passkey_max),
      };
    case "rate_limit":
      return Object.fromEntries(
        RATE_LIMIT_FIELDS.map((field) => [
          field,
          numberFromInput(draft.rate_limit[field]),
        ]),
      ) as Record<RateLimitField, number>;
    case "network":
      return {
        trusted_proxies: [...draft.network.trusted_proxies],
        port_forward_domain: draft.network.port_forward_domain,
      };
    case "release":
      return {
        release_enabled: draft.release.release_enabled,
        release_base_url: draft.release.release_base_url,
        release_cache_ttl: durationSeconds(draft.release.release_cache_ttl),
      };
    case "git":
      return {
        git_quota_bytes: numberFromInput(draft.git.git_quota_bytes) * GIB,
      };
  }
}

function validateDuration(
  field: FieldKey,
  input: DurationInput,
  t: Translate,
  errors: Record<string, string>,
): void {
  const meta = FIELD_META[field];
  if (meta.kind !== "duration") return;
  const seconds = durationSeconds(input);
  if (!Number.isFinite(seconds) || !Number.isInteger(seconds)) {
    errors[field] = t("adminSettings.errors.integer");
    return;
  }
  if (seconds < meta.min || seconds > meta.max) {
    errors[field] = rangeText(field, t);
  }
}

function validateNumber(
  field: FieldKey,
  value: string,
  t: Translate,
  errors: Record<string, string>,
): void {
  const meta = FIELD_META[field];
  if (meta.kind !== "number") return;
  const number = numberFromInput(value);
  if (!Number.isInteger(number)) {
    errors[field] = t("adminSettings.errors.integer");
    return;
  }
  if (number < meta.min || number > meta.max) {
    errors[field] = rangeText(field, t);
  }
}

function validateBytes(
  field: FieldKey,
  value: string,
  t: Translate,
  errors: Record<string, string>,
): void {
  const meta = FIELD_META[field];
  if (meta.kind !== "bytes") return;
  const gigabytes = numberFromInput(value);
  if (!Number.isInteger(gigabytes)) {
    errors[field] = t("adminSettings.errors.integer");
    return;
  }
  const bytes = gigabytes * GIB;
  if (bytes < meta.min || bytes > meta.max) {
    errors[field] = rangeText(field, t);
  }
}

function validateProxy(value: string, t: Translate): string | null {
  if (value === "0.0.0.0/0" || value === "::/0") {
    return t("adminSettings.errors.trustAll");
  }
  if (IPV4.test(value) || IPV6.test(value)) return null;
  return t("adminSettings.errors.cidr");
}

export function tagError(
  field: FieldKey,
  value: string,
  t: Translate,
): string | null {
  if (field === "allowed_email_domains") {
    return DOMAIN_RE.test(value) ? null : t("adminSettings.errors.domain");
  }
  if (field === "trusted_proxies") return validateProxy(value, t);
  return null;
}

export function validateSection(
  section: Section,
  draft: SettingsDraft,
  t: Translate,
): Record<string, string> {
  const errors: Record<string, string> = {};

  if (section === "registration") {
    const domains = draft.registration.allowed_email_domains;
    if (domains.length > 100) {
      errors.allowed_email_domains = t("adminSettings.errors.tooMany", {
        max: 100,
      });
    } else if (domains.some((domain) => !DOMAIN_RE.test(domain))) {
      errors.allowed_email_domains = t("adminSettings.errors.domain");
    }
  }

  if (section === "auth") {
    validateDuration("session_ttl", draft.auth.session_ttl, t, errors);
    validateDuration("access_ttl", draft.auth.access_ttl, t, errors);
    validateDuration("refresh_ttl", draft.auth.refresh_ttl, t, errors);
    validateDuration("device_code_ttl", draft.auth.device_code_ttl, t, errors);
    validateDuration("poll_interval", draft.auth.poll_interval, t, errors);
    validateNumber("passkey_max", draft.auth.passkey_max, t, errors);

    if (
      !errors.access_ttl &&
      !errors.refresh_ttl &&
      durationSeconds(draft.auth.access_ttl) >=
        durationSeconds(draft.auth.refresh_ttl)
    ) {
      errors.access_ttl = lessThanText("access_ttl", t);
    }
    if (
      !errors.poll_interval &&
      !errors.device_code_ttl &&
      durationSeconds(draft.auth.poll_interval) >=
        durationSeconds(draft.auth.device_code_ttl)
    ) {
      errors.poll_interval = lessThanText("poll_interval", t);
    }
  }

  if (section === "rate_limit") {
    for (const field of RATE_LIMIT_FIELDS) {
      validateNumber(field, draft.rate_limit[field], t, errors);
    }
  }

  if (section === "network") {
    const proxies = draft.network.trusted_proxies;
    if (proxies.length > 50) {
      errors.trusted_proxies = t("adminSettings.errors.tooMany", { max: 50 });
    } else {
      const bad = proxies.find((proxy) => validateProxy(proxy, t) !== null);
      if (bad !== undefined) {
        errors.trusted_proxies = validateProxy(bad, t) ?? "";
      }
    }
    const domain = draft.network.port_forward_domain.trim();
    if (domain !== "" && !FORWARD_DOMAIN_RE.test(domain)) {
      errors.port_forward_domain = t("adminSettings.errors.domain");
    }
  }

  if (section === "release") {
    const url = draft.release.release_base_url.trim();
    if (url !== "" && !isHttpUrl(url)) {
      errors.release_base_url = t("adminSettings.errors.url");
    }
    validateDuration(
      "release_cache_ttl",
      draft.release.release_cache_ttl,
      t,
      errors,
    );
  }

  if (section === "git") {
    validateBytes("git_quota_bytes", draft.git.git_quota_bytes, t, errors);
  }

  return errors;
}

function isHttpUrl(value: string): boolean {
  try {
    const url = new URL(value);
    return url.protocol === "http:" || url.protocol === "https:";
  } catch {
    return false;
  }
}

export function serverFieldError(
  field: FieldKey,
  code: string,
  t: Translate,
): string {
  switch (code) {
    case "out_of_range":
      return rangeText(field, t);
    case "must_be_less_than":
      return lessThanText(field, t);
    case "too_many": {
      const meta = FIELD_META[field];
      return t("adminSettings.errors.tooMany", {
        max: meta.kind === "tags" ? meta.maxItems : "",
      });
    }
    case "trust_all":
      return t("adminSettings.errors.trustAll");
    case "same_as_public_host":
      return t("adminSettings.errors.sameAsPublicHost");
    case "unknown_section":
      return t("adminSettings.errors.unknownSection");
    case "invalid":
      return t("adminSettings.errors.invalid");
    default:
      return t("adminSettings.errors.invalid");
  }
}

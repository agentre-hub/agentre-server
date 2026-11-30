// E2E 配置的单一来源：示例模板是唯一一份完整配置，CI 只覆盖地址。
import { parse as parseYaml, stringify as stringifyYaml } from "yaml";

export const CI_CONFIG_OVERRIDES = Object.freeze({
  "http.address": ["127.0.0.1:5199"],
  "server.public_url": "http://127.0.0.1:5199",
  "server.webauthn.origins": ["http://localhost:5199", "http://127.0.0.1:5199"],
  "db.dsn":
    "agentre_e2e:agentre_e2e@tcp(127.0.0.1:3306)/agentre_e2e_ci?charset=utf8mb4&parseTime=True&loc=Local&interpolateParams=true&timeout=5s&readTimeout=60s&writeTimeout=60s",
});

export function configMapping(text, label = "config") {
  const value = parseYaml(text);
  if (value === null || typeof value !== "object" || Array.isArray(value)) {
    throw new Error(`${label} must be a YAML mapping`);
  }
  return value;
}

export function flattenConfig(value, prefix = "", out = new Map()) {
  if (Array.isArray(value)) {
    value.forEach((item, index) =>
      flattenConfig(item, `${prefix}[${index}]`, out),
    );
    return out;
  }
  if (value && typeof value === "object") {
    for (const [key, child] of Object.entries(value)) {
      flattenConfig(child, prefix ? `${prefix}.${key}` : key, out);
    }
    return out;
  }
  out.set(prefix, JSON.stringify(value));
  return out;
}

function readPath(config, path) {
  let value = config;
  for (const key of path.split(".")) {
    if (!value || typeof value !== "object" || !(key in value)) {
      return { found: false };
    }
    value = value[key];
  }
  return { found: true, value };
}

function writePath(config, path, value) {
  const keys = path.split(".");
  let target = config;
  for (const key of keys.slice(0, -1)) {
    if (!target[key] || typeof target[key] !== "object") {
      throw new Error(`CI override path ${path} is not in the example config`);
    }
    target = target[key];
  }
  target[keys.at(-1)] = value;
}

export function renderCIConfig(exampleText) {
  const parsed = parseYaml(exampleText);
  if (parsed === null || typeof parsed !== "object" || Array.isArray(parsed)) {
    throw new Error("E2E example must be a YAML mapping");
  }
  const config = structuredClone(parsed);
  for (const [path, value] of Object.entries(CI_CONFIG_OVERRIDES)) {
    if (!readPath(config, path).found) {
      throw new Error(`CI override path ${path} is not in the example config`);
    }
    writePath(config, path, value);
  }
  return stringifyYaml(config, { lineWidth: 0 });
}

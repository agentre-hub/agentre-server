import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

import { expect, test } from "@playwright/test";

import {
  CI_CONFIG_OVERRIDES,
  configMapping,
  flattenConfig,
  renderCIConfig,
} from "../lib/e2e-config.mjs";
import { readRunnerConfig } from "../run.mjs";

const root = resolve(import.meta.dirname, "../..");
const examplePath = resolve(root, "configs/config.e2e.example.yaml");
const example = readFileSync(examplePath, "utf8");
const workflow = readFileSync(
  resolve(root, ".github/workflows/ci.yml"),
  "utf8",
);

function overridePaths() {
  return new Set(
    Object.entries(CI_CONFIG_OVERRIDES).flatMap(([path, value]) =>
      Array.isArray(value)
        ? value.map((_, index) => `${path}[${index}]`)
        : [path],
    ),
  );
}

test("example and generated CI config have the same nested keys and only addresses differ", () => {
  const exampleFlat = flattenConfig(configMapping(example, "example"));
  const ciFlat = flattenConfig(
    configMapping(renderCIConfig(example), "CI config"),
  );

  expect([...ciFlat.keys()].sort()).toEqual([...exampleFlat.keys()].sort());

  const drifted = [...exampleFlat].flatMap(([key, value]) =>
    ciFlat.get(key) === value ? [] : [key],
  );
  const allowed = overridePaths();
  expect(drifted.filter((key) => !allowed.has(key))).toEqual([]);
  expect(drifted.sort()).toEqual([...allowed].sort());
});

test("the runner accepts both the example and the generated CI config", () => {
  const dir = mkdtempSync(join(tmpdir(), "e2e-config-contract-"));
  const copy = (name, text) => {
    const path = join(dir, name);
    writeFileSync(path, text);
    return path;
  };

  expect(readRunnerConfig(copy("example.yaml", example))).toMatchObject({
    database: "agentre_e2e",
    http: { host: "127.0.0.1", port: 18443 },
  });
  expect(
    readRunnerConfig(copy("ci.yaml", renderCIConfig(example))),
  ).toMatchObject({
    database: "agentre_e2e_ci",
    http: { host: "127.0.0.1", port: 5199 },
  });
});

test("CI writes its E2E config from the example with the renderer", () => {
  expect(workflow).toContain(
    "node e2e/render-ci-config.mjs > configs/config.e2e.yaml",
  );
  expect(workflow).not.toContain("cat > configs/config.e2e.yaml");
});

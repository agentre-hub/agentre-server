#!/usr/bin/env node
import { readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import { renderCIConfig } from "./lib/e2e-config.mjs";

const here = dirname(fileURLToPath(import.meta.url));
const example = readFileSync(
  resolve(here, "..", "configs", "config.e2e.example.yaml"),
  "utf8",
);
process.stdout.write(renderCIConfig(example));

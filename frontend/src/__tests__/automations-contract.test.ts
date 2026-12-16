import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import { describe, expect, it } from "vitest";

import { AUTOMATION_PATHS } from "@/lib/automations";

/**
 * 自动化端点契约守卫（规格 2026-12-10-automation「网页端差异」）。
 *
 * 网页端这七条读写与三条 Webhook、三条运行记录端点的路径在 Go 那边是 `mux.Meta` 的
 * 字面量，前端只能用字符串。改一边不会让另一边编译不过——它只会让整页安静地 404。
 * 所以这里直接读 server 的那几份源文件，把 `path:"…"` 取出来逐条比对。
 *
 * 手法与 `error-code-contract.test.ts` 相同：读权威源，逐条比对。
 */
const REPO_ROOT = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "../../..",
);

const API_FILES = [
  "internal/api/workspace/automation.go",
  "internal/api/automation/inbox.go",
  "internal/api/automation/runs.go",
  "internal/api/automation/webhook.go",
];

/** Go 那几份文件里声明过的全部自动化端点路径。 */
function goPaths(): Set<string> {
  const paths = new Set<string>();
  for (const file of API_FILES) {
    const source = fs.readFileSync(path.join(REPO_ROOT, file), "utf8");
    for (const match of source.matchAll(/path:"([^"]+)"/g)) {
      paths.add(match[1]);
    }
  }
  return paths;
}

describe("自动化端点路径契约", () => {
  it("前端声明的每条路径都在 server 的 mux.Meta 里逐字存在", () => {
    const declared = goPaths();
    for (const [name, value] of Object.entries(AUTOMATION_PATHS)) {
      expect(
        declared.has(value),
        `${name} = ${value} 在 server 上没有对应路由`,
      ).toBe(true);
    }
  });

  it("server 上自动化这一族的每条路由前端都有去处（执行设备那几条除外）", () => {
    const declared = new Set<string>(Object.values(AUTOMATION_PATHS));
    // 收件箱的认领 / 确认只给执行设备（桌面端）取事件；网页端不发这两条，也不该发
    // ——server 在鉴权组上就把浏览器会话挡在外面。运行记录的上报同理。
    const desktopOnly = new Set([
      "/v1/automations/inbox/claim",
      "/v1/automations/inbox/ack",
    ]);
    for (const value of goPaths()) {
      if (desktopOnly.has(value)) continue;
      expect(
        declared.has(value),
        `server 声明了 ${value}，网页端没有一条请求打到它`,
      ).toBe(true);
    }
  });
});

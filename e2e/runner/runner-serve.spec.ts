import { test, expect } from "@playwright/test";
import { EventEmitter } from "node:events";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

import {
  applyRunSettings,
  cleanupHasResidue,
  cleanupThenRemoveHandoff,
  installChildCompletion,
  decodeToolResult,
  installSignalHandlers,
  parseRunnerArgs,
  prepareStaleHandoff,
  rateLimitClientIP,
  runtimePaths,
  runTool,
  serveEnvPayload,
  startServerWithSettings,
  stopManagedChild,
} from "../run.mjs";

// 限流是运行设置（存库），不再是配置文件里的键：写在启动之前才算数，启动后再写对
// 本轮已经装载过的设置无效。
test("启动正式 server 前先把 e2e 限流写进库", () => {
  const order: string[] = [];
  const proc = startServerWithSettings(
    "run-123",
    () => {
      order.push("spawn");
      return { pid: 4242 };
    },
    (id: string) => {
      order.push(`settings:${id}`);
    },
  );
  expect(proc).toEqual({ pid: 4242 });
  expect(order).toEqual(["settings:run-123", "spawn"]);
});

test("settings 子命令走 fixture 注入缝，失败时给出清楚的错误", () => {
  let captured: { command: string; args: string[] } | undefined;
  const result = applyRunSettings(
    "run-123",
    {
      tool: "/tmp/webe2e",
      dsn: "u:p@tcp(127.0.0.1:3306)/agentre_e2e",
      redis: { addr: "127.0.0.1:6379", password: "", db: 9 },
    },
    (command, args) => {
      captured = { command, args };
      return '{"section":"rate_limit","values":{"authorize_per_ip":30}}';
    },
  );
  expect(captured).toMatchObject({
    command: "/tmp/webe2e",
    args: ["settings", "--redis-db", "9", "--run-id", "run-123"],
  });
  expect(result.section).toBe("rate_limit");

  expect(() =>
    applyRunSettings(
      "run-123",
      {
        tool: "/tmp/webe2e",
        dsn: "u:p@tcp(127.0.0.1:3306)/agentre_e2e",
        redis: { addr: "127.0.0.1:6379", password: "", db: 9 },
      },
      () => {
        throw new Error("Table 'agentre_e2e.server_settings' doesn't exist");
      },
    ),
  ).toThrow(/rate limits.*doesn't exist/);
});

test("默认跑 spec，--serve 只切换模式且不漏给 Playwright", () => {
  expect(parseRunnerArgs([])).toEqual({ mode: "spec", playwrightArgs: [] });
  expect(parseRunnerArgs(["--serve"])).toEqual({
    mode: "serve",
    playwrightArgs: [],
  });
  expect(parseRunnerArgs(["-g", "device flow"])).toEqual({
    mode: "spec",
    playwrightArgs: ["-g", "device flow"],
  });
});

test("每个 run 使用独立保留 IP，让 authorize 限流键可精确清理", () => {
  expect(rateLimitClientIP("run-123")).toMatch(/^198\.18\.\d+\.\d+$/);
  expect(rateLimitClientIP("run-123")).not.toBe(rateLimitClientIP("run-124"));
});

test("fixture CLI 从环境接收 DSN 与 Redis 口令，秘密不进入进程 argv", () => {
  let captured:
    | {
        command: string;
        args: string[];
        options: { env: Record<string, string> };
      }
    | undefined;
  runTool(
    "seed",
    "run-123",
    {
      tool: "/tmp/webe2e",
      dsn: "u:p@tcp(127.0.0.1:3306)/agentre_e2e",
      redis: { addr: "127.0.0.1:6379", password: "secret", db: 9 },
    },
    (command, args, options) => {
      captured = { command, args, options };
      return '{"run_id":"run-123","residue":{"users":0}}';
    },
  );
  expect(captured).toMatchObject({
    command: "/tmp/webe2e",
    args: ["seed", "--redis-db", "9", "--run-id", "run-123"],
    options: {
      env: expect.objectContaining({
        WEBE2E_DSN: "u:p@tcp(127.0.0.1:3306)/agentre_e2e",
        WEBE2E_REDIS_ADDR: "127.0.0.1:6379",
        WEBE2E_REDIS_PASSWORD: "secret",
      }),
    },
  });
  expect(captured!.args.join(" ")).not.toContain("u:p");
  expect(captured!.args.join(" ")).not.toContain("secret");
});

test("孤儿 cleanup 使用旧 handoff 的依赖且非零退出仍解码 residue", () => {
  let captured: unknown;
  const result = runTool(
    "cleanup",
    "run-stale",
    {
      tool: "/tmp/webe2e",
      dsn: "old:secret@tcp(127.0.0.1:3306)/old_e2e",
      redis: { addr: "127.0.0.1:6380", password: "old-secret", db: 8 },
    },
    (command, args, options) => {
      captured = { command, args, options };
      const error = Object.assign(new Error("command exited 1"), {
        stdout: '{"run_id":"run-stale","residue":{"users":1}}',
      });
      throw error;
    },
  );
  expect(result.residue.users).toBe(1);
  expect(captured).toMatchObject({
    command: "/tmp/webe2e",
    args: ["cleanup", "--redis-db", "8", "--run-id", "run-stale"],
    options: {
      env: expect.objectContaining({
        WEBE2E_DSN: "old:secret@tcp(127.0.0.1:3306)/old_e2e",
        WEBE2E_REDIS_ADDR: "127.0.0.1:6380",
        WEBE2E_REDIS_PASSWORD: "old-secret",
      }),
    },
  });
});

test("runtime、日志、handoff 和 cleanup 结果都在 gitignored 本轮目录", () => {
  const paths = runtimePaths("/repo/e2e", "run-123");
  expect(paths.root).toBe("/repo/e2e/runtime/run-123");
  expect(paths.serverLog).toBe("/repo/e2e/runtime/run-123/server.log");
  expect(paths.seed).toBe("/repo/e2e/runtime/run-123/seed.json");
  expect(paths.cleanup).toBe("/repo/e2e/runtime/run-123/cleanup.json");
  expect(paths.handoff).toBe("/repo/e2e/.drive/serve-env.json");
});

test("serve handoff 带齐同源登录和只读 oracle 所需字段", () => {
  const payload = serveEnvPayload({
    serverURL: "http://127.0.0.1:41234",
    cookieName: "server_session",
    sid: "seeded-sid",
    csrfToken: "csrf-secret",
    dsn: "u:p@tcp(127.0.0.1:3306)/agentre_e2e",
    redis: { addr: "127.0.0.1:6379", password: "", db: 9 },
    runID: "run-123",
    userID: 42,
    serverLog: "/tmp/run/server.log",
  });
  expect(payload).toMatchObject({
    serverURL: "http://127.0.0.1:41234",
    cookieName: "server_session",
    sid: "seeded-sid",
    csrfToken: "csrf-secret",
    dsn: "u:p@tcp(127.0.0.1:3306)/agentre_e2e",
    runID: "run-123",
    userID: 42,
  });
});

test("缺 sid 或 csrf 的 handoff 当场失败", () => {
  const base = {
    serverURL: "http://127.0.0.1:41234",
    cookieName: "server_session",
    dsn: "u:p@tcp(127.0.0.1:3306)/agentre_e2e",
    redis: { addr: "127.0.0.1:6379", password: "", db: 9 },
    runID: "run-123",
    userID: 42,
    serverLog: "/tmp/run/server.log",
  };
  expect(() => serveEnvPayload({ ...base, csrfToken: "csrf" })).toThrow(/sid/);
  expect(() => serveEnvPayload({ ...base, sid: "sid" })).toThrow(/csrf/i);
});

test("失效 handoff 只有在孤儿 cleanup 成功后才删除", async () => {
  const dir = mkdtempSync(join(tmpdir(), "e2e-handoff-stale-"));
  const path = join(dir, "serve-env.json");
  writeFileSync(
    path,
    JSON.stringify({
      serverURL: "http://127.0.0.1:1",
      runID: "run-stale",
      dsn: "old:secret@tcp(127.0.0.1:3306)/old_e2e",
      redis: { addr: "127.0.0.1:6380", password: "old-secret", db: 8 },
    }),
  );

  await expect(
    prepareStaleHandoff(
      path,
      async () => false,
      () => {
        throw new Error("cleanup unavailable");
      },
    ),
  ).rejects.toThrow(/cleanup unavailable/);
  expect(JSON.parse(readFileSync(path, "utf8"))).toMatchObject({
    runID: "run-stale",
  });

  await expect(
    prepareStaleHandoff(
      path,
      async () => false,
      (handoff) => {
        expect(handoff).toMatchObject({
          runID: "run-stale",
          dsn: "old:secret@tcp(127.0.0.1:3306)/old_e2e",
          redis: { addr: "127.0.0.1:6380", password: "old-secret", db: 8 },
        });
        return { residue: { users: 0, session: 0 } };
      },
    ),
  ).resolves.toBeUndefined();
  expect(() => readFileSync(path, "utf8")).toThrow();
});

test("malformed handoff 不可归属，保留文件并要求人工处理", async () => {
  const dir = mkdtempSync(join(tmpdir(), "e2e-handoff-malformed-"));
  const path = join(dir, "serve-env.json");
  writeFileSync(path, "not-json");

  await expect(
    prepareStaleHandoff(
      path,
      async () => false,
      () => {
        throw new Error("cleanup must not run without an owned run ID");
      },
    ),
  ).rejects.toThrow(/malformed|manual/i);
  expect(readFileSync(path, "utf8")).toBe("not-json");
  rmSync(path, { force: true });
});

test("cleanup 即使命令因 residue 返回非零，也保留结构化结果供收尾判定", () => {
  const result = decodeToolResult(
    '{"run_id":"run-123","residue":{"users":1}}',
    new Error("command exited 1"),
  );
  expect(result).toEqual({ run_id: "run-123", residue: { users: 1 } });
  expect(cleanupHasResidue(result.residue)).toBe(true);
});

test("Playwright 子进程启动失败或退出都只触发一次收尾", async () => {
  const target = new EventEmitter();
  const codes: number[] = [];
  installChildCompletion(target, async (code) => codes.push(code));

  target.emit("error", new Error("spawn pnpm ENOENT"));
  target.emit("exit", 0);
  await Promise.resolve();

  expect(codes).toEqual([1]);
});

test("无法 spawn 的子进程不会让收尾空等超时", async () => {
  const target = Object.assign(new EventEmitter(), {
    pid: undefined,
    exitCode: null as number | null,
    kill() {
      throw new Error("kill must not run without a child pid");
    },
  });

  await stopManagedChild(target, 10);
});

test("信号收尾先终止仍在运行的 Playwright 子进程", async () => {
  const target = Object.assign(new EventEmitter(), {
    pid: 123,
    exitCode: null as number | null,
    kill(signal: NodeJS.Signals) {
      expect(signal).toBe("SIGTERM");
      this.exitCode = 143;
      this.emit("exit", 143);
      return true;
    },
  });

  await stopManagedChild(target, 10);

  expect(target.exitCode).toBe(143);
});

test("cleanup 失败或仍有 residue 时保留 handoff 供下一轮重试", async () => {
  const dir = mkdtempSync(join(tmpdir(), "e2e-handoff-cleanup-"));
  const path = join(dir, "serve-env.json");
  writeFileSync(path, JSON.stringify({ runID: "run-owned" }));

  await expect(
    cleanupThenRemoveHandoff(path, true, async () => {
      throw new Error("redis unavailable");
    }),
  ).rejects.toThrow(/redis unavailable/);
  expect(readFileSync(path, "utf8")).toContain("run-owned");

  await expect(
    cleanupThenRemoveHandoff(path, true, async () => ({
      residue: { session: 1 },
    })),
  ).resolves.toMatchObject({ residue: { session: 1 } });
  expect(readFileSync(path, "utf8")).toContain("run-owned");

  await expect(
    cleanupThenRemoveHandoff(path, true, async () => ({
      residue: { session: 0 },
    })),
  ).resolves.toMatchObject({ residue: { session: 0 } });
  expect(() => readFileSync(path, "utf8")).toThrow();
});

test("serve 收到正常终止信号只执行一次成功 cleanup", async () => {
  const target = new EventEmitter();
  const codes: number[] = [];
  installSignalHandlers(target, "serve", async (code) => codes.push(code));

  target.emit("SIGINT");
  target.emit("SIGTERM");
  await Promise.resolve();

  expect(codes).toEqual([0]);
});

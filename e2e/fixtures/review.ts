import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";

import type { BrowserContext, Page } from "@playwright/test";

import {
  exchangeDeviceCode,
  expect,
  expectSuccessfulEnvelope,
  readHandoff,
  revokeDeviceFromBrowserSession,
} from "./app";

export interface IsolatedAccount {
  runID: string;
  userID: number;
  sid: string;
  csrfToken: string;
  cleanup: () => void;
}

/**
 * 为单条审阅用例建立独立的隔离账号与浏览器会话，并在收尾调用 webe2e cleanup
 * 复点零残留，避免与 smoke.spec.ts 共用主种子账号产生顺序耦合。
 */
export async function seedIsolatedAccount(
  context: BrowserContext,
  label: string,
): Promise<IsolatedAccount> {
  const handoff = readHandoff();
  const runtimeDir = process.env.E2E_RUNTIME_DIR;
  if (!runtimeDir) {
    throw new Error("E2E_RUNTIME_DIR is required; run through the E2E runner");
  }
  const tool = join(runtimeDir, "webe2e");
  const subRunID = `${handoff.runID}-${label}-${randomUUID().slice(0, 6)}`;
  const toolEnv = sanitizedEnv({
    WEBE2E_DSN: handoff.dsn,
    WEBE2E_REDIS_ADDR: handoff.redis.addr,
    WEBE2E_REDIS_PASSWORD: handoff.redis.password,
    WEBE2E_GIT_DATA_DIR: process.env.E2E_GIT_DATA_DIR ?? "",
  });

  const seedOut = execFileSync(
    tool,
    ["seed", "--redis-db", String(handoff.redis.db), "--run-id", subRunID],
    { encoding: "utf8", env: toolEnv, timeout: 120_000 },
  );
  const seeded = JSON.parse(seedOut) as {
    run_id: string;
    user_id: number;
    session: { sid: string; csrf_token: string };
  };

  const hostname = new URL(handoff.serverURL).hostname;
  await context.addCookies([
    {
      name: handoff.cookieName,
      value: seeded.session.sid,
      domain: hostname,
      path: "/",
      httpOnly: true,
      sameSite: "Lax",
      secure: false,
    },
  ]);

  return {
    runID: seeded.run_id,
    userID: seeded.user_id,
    sid: seeded.session.sid,
    csrfToken: seeded.session.csrf_token,
    cleanup: () => {
      execFileSync(
        tool,
        [
          "cleanup",
          "--redis-db",
          String(handoff.redis.db),
          "--run-id",
          subRunID,
        ],
        { encoding: "utf8", env: toolEnv, timeout: 120_000 },
      );
    },
  };
}

// 有效的最小 1x1 PNG（67 字节），能通过服务端字节嗅探并按 image/png 内联返回。
export const SAMPLE_PNG_BYTES = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=",
  "base64",
);

// 另一张内容不同的有效 1x1 PNG（纯红色像素），用于第二轮替换图片并触发旧图标点过时与并排对比。
export const SAMPLE_PNG_V2_BYTES = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFBQIAX8jx0gAAAABJRU5ErkJggg==",
  "base64",
);

// 有效的最小空 ZIP 归档（22 字节 EOCD 头），用于整文件评论与第二轮移除场景。
export const SAMPLE_ZIP_BYTES = Buffer.from(
  "504b0506000000000000000000000000000000000000",
  "hex",
);

export const SAMPLE_PNG_SHA256 = createHash("sha256")
  .update(SAMPLE_PNG_BYTES)
  .digest("hex");

/** 通过真实 PUT /v1/attachments/:sha256 上传附件字节，返回真实 64 位 sha256 与字节数。 */
export async function uploadAttachmentBytes(
  page: Page,
  accessToken: string,
  bytes: Buffer,
): Promise<{ sha256: string; size: number }> {
  const sha256 = createHash("sha256").update(bytes).digest("hex");
  const resp = await page.request.put(`/v1/attachments/${sha256}`, {
    headers: {
      Authorization: `Bearer ${accessToken}`,
      "Content-Type": "application/octet-stream",
    },
    data: bytes,
  });
  expect(resp.status()).toBe(200);
  const body = (await resp.json()) as { sha256: string; size: number };
  expect(body.sha256).toBe(sha256);
  expect(body.size).toBe(bytes.length);
  return body;
}

/** 通过 /v1/sync/pull 拉取某个同步对象当前的 version，供后续同步更新传入正确的 base_version。 */
export async function pullSyncItemVersion(
  page: Page,
  accessToken: string,
  kind: string,
  syncID: string,
): Promise<number> {
  const syncVersion = await fetchSyncVersion(page);
  const resp = await page.request.get("/v1/sync/pull?cursor=0&limit=500", {
    headers: {
      Authorization: `Bearer ${accessToken}`,
      "X-Agentre-Sync-Version": syncVersion,
    },
  });
  const body = expectSuccessfulEnvelope<{
    items: Array<{ kind: string; sync_id: string; version: number }>;
  }>(resp, await resp.json());
  const found = body.items.find(
    (it) => it.kind === kind && it.sync_id === syncID,
  );
  if (!found) {
    throw new Error(`sync item ${kind}/${syncID} not found in pull`);
  }
  return found.version;
}

export function sanitizedEnv(
  extra: Record<string, string> = {},
): NodeJS.ProcessEnv {
  const out: NodeJS.ProcessEnv = {};
  for (const [key, value] of Object.entries(process.env)) {
    if (value === undefined) continue;
    if (
      key.startsWith("AGENTRE_CTL_") ||
      key.startsWith("AGENTRE_GATEWAY_") ||
      key === "AGENTRE_SESSION" ||
      key.startsWith("ANTHROPIC_") ||
      key.startsWith("CLAUDE_CODE_")
    ) {
      continue;
    }
    out[key] = value;
  }
  return { ...out, ...extra };
}

export interface DesktopDevice {
  deviceID: number;
  fingerprint: string;
  accessToken: string;
  revoke: () => Promise<void>;
}

/** 通过真实的 RFC 8628 设备授权流程创建一台独立指纹的桌面端设备并换取 access_token。 */
export async function authorizeDesktopDevice(
  page: Page,
  label: string,
  csrfToken?: string,
): Promise<DesktopDevice> {
  const fingerprint = `webe2e-${label}-${randomUUID().slice(0, 8)}`;
  const authResp = await page.request.post("/v1/oauth/device/authorize", {
    headers: {
      "X-Forwarded-For": process.env.E2E_RATE_LIMIT_IP ?? "198.18.0.1",
    },
    data: {
      device_kind: "desktop",
      fingerprint,
      platform: "linux",
      version: "e2e",
    },
  });
  const authorization = expectSuccessfulEnvelope<{
    device_code: string;
    user_code: string;
    verification_uri_complete: string;
  }>(authResp, await authResp.json());

  await page.goto(authorization.verification_uri_complete);
  await page.getByRole("button", { name: /允许授权|Allow access/i }).click();
  await expect(
    page.getByRole("heading", { name: /设备已授权|Device authorized/i }),
  ).toBeVisible();

  const exchanged = await exchangeDeviceCode(page, authorization.device_code);
  if (!exchanged.token) {
    throw new Error(
      `exchange device token failed: ${JSON.stringify(exchanged.body)}`,
    );
  }
  const { device_id: deviceID, access_token: accessToken } = exchanged.token;
  return {
    deviceID,
    fingerprint,
    accessToken,
    revoke: async () => {
      if (csrfToken) {
        const res = await page.request.post("/v1/oauth/token/revoke", {
          headers: {
            "X-CSRF-Token": csrfToken,
            "Sec-Fetch-Site": "same-origin",
          },
          data: { device_id: deviceID },
        });
        expectSuccessfulEnvelope(res, await res.json());
        return;
      }
      await revokeDeviceFromBrowserSession(page, deviceID);
    },
  };
}

export async function fetchSyncVersion(page: Page): Promise<string> {
  const resp = await page.request.get("/v1/healthz");
  const health = expectSuccessfulEnvelope<{ sync_version: string }>(
    resp,
    await resp.json(),
  );
  if (!health.sync_version) {
    throw new Error("healthz did not report sync_version");
  }
  return health.sync_version;
}

export interface SyncPushItem {
  kind: string;
  sync_id: string;
  base_version?: number;
  updated_at?: number;
  payload: Record<string, unknown>;
}

/** 通过正式 /v1/sync/push 通道以桌面设备身份写入同步对象，并断言全部被接收。 */
export async function pushSyncItems(
  page: Page,
  accessToken: string,
  items: SyncPushItem[],
): Promise<Array<{ sync_id: string; kind: string; version: number }>> {
  const syncVersion = await fetchSyncVersion(page);
  const now = Date.now();
  const resp = await page.request.post("/v1/sync/push", {
    headers: {
      Authorization: `Bearer ${accessToken}`,
      "X-Agentre-Sync-Version": syncVersion,
    },
    data: {
      items: items.map((item) => ({
        kind: item.kind,
        sync_id: item.sync_id,
        base_version: item.base_version ?? 0,
        updated_at: item.updated_at ?? now,
        payload: item.payload,
      })),
    },
  });
  const body = expectSuccessfulEnvelope<{
    results: Array<{
      sync_id: string;
      kind: string;
      version: number;
      status: string;
      reason?: string;
    }>;
  }>(resp, await resp.json());
  for (const r of body.results) {
    if (r.status !== "accepted") {
      throw new Error(
        `sync push rejected ${r.kind}/${r.sync_id}: ${r.status} (${r.reason ?? ""})`,
      );
    }
  }
  return body.results;
}

/** 通过正式 /v1/saved-sessions 登记承载某条对话的机器，供中继按 conversation:<id> 路由。 */
export async function registerSavedSession(
  page: Page,
  accessToken: string,
  deviceFingerprint: string,
  conversationID: string,
): Promise<void> {
  const resp = await page.request.post("/v1/saved-sessions", {
    headers: { Authorization: `Bearer ${accessToken}` },
    data: {
      device_fingerprint: deviceFingerprint,
      conversation_id: conversationID,
    },
  });
  expectSuccessfulEnvelope(resp, await resp.json());
}

export interface TempGitRepo {
  dir: string;
  baseBranch: string;
  sourceBranch: string;
  baseSHA: string;
  headSHA: string;
  filePath: string;
  cleanup: () => void;
}

export function runGit(
  cwd: string,
  args: string[],
  extraEnv: Record<string, string> = {},
): string {
  return execFileSync("git", args, {
    cwd,
    encoding: "utf8",
    env: sanitizedEnv({
      GIT_AUTHOR_NAME: "Agentre E2E",
      GIT_AUTHOR_EMAIL: "e2e@agentre.invalid",
      GIT_COMMITTER_NAME: "Agentre E2E",
      GIT_COMMITTER_EMAIL: "e2e@agentre.invalid",
      GIT_TERMINAL_PROMPT: "0",
      GIT_ASKPASS: "",
      ...extraEnv,
    }),
    timeout: 60_000,
  }).trim();
}

/** 创建包含 main 与特性分支的真实本地 git 仓库，供假机器经 gitkit 应答 diff/file/merge。 */
export function createTempReviewRepo(
  branchName = "feat/e2e-review",
): TempGitRepo {
  const dir = mkdtempSync(join(tmpdir(), "agentre-e2e-repo-"));
  const filePath = "src/greet.ts";
  runGit(dir, ["init", "-b", "main"]);
  runGit(dir, ["config", "user.name", "Agentre E2E"]);
  runGit(dir, ["config", "user.email", "e2e@agentre.invalid"]);

  const srcDir = join(dir, "src");
  execFileSync("mkdir", ["-p", srcDir], { env: sanitizedEnv() });
  writeFileSync(
    join(dir, filePath),
    [
      "export function greet(name: string): string {",
      "  return `hello ${name}`;",
      "}",
      "",
    ].join("\n"),
  );
  runGit(dir, ["add", filePath]);
  runGit(dir, ["commit", "-m", "initial greet"]);
  const baseSHA = runGit(dir, ["rev-parse", "HEAD"]);

  runGit(dir, ["checkout", "-b", branchName]);
  writeFileSync(
    join(dir, filePath),
    [
      "export function greet(name: string): string {",
      "  const clean = name.trim();",
      "  return `hello ${clean || 'world'}`;",
      "}",
      "",
    ].join("\n"),
  );
  runGit(dir, ["add", filePath]);
  runGit(dir, ["commit", "-m", "trim greeting input"]);
  const headSHA = runGit(dir, ["rev-parse", "HEAD"]);

  return {
    dir,
    baseBranch: "main",
    sourceBranch: branchName,
    baseSHA,
    headSHA,
    filePath,
    cleanup: () => {
      rmSync(dir, { recursive: true, force: true });
    },
  };
}

export interface RecordedMachineMessage {
  kind: string;
  conversation_id: string;
  text: string;
  queued_id?: string;
  mode?: string;
  change_mode?: boolean;
  images?: number;
}

export interface FakeSessionSpec {
  conversation_id: string;
  agent_sync_id: string;
  title: string;
  user_text: string;
}

export interface FakeApp {
  id: string;
  name: string;
  running: boolean;
}

export interface FakeMachineHandle {
  controlURL: string;
  /** 打开一条运行中的会话；不打开时假机器只记录投递。 */
  openSession: (spec: FakeSessionSpec) => Promise<void>;
  /** 让那条会话当前这一轮正常结束，还排着的消息随即由机器自开一轮送出。 */
  finishTurn: () => Promise<void>;
  /** 换掉那台机器上装着的程序应用。 */
  setApps: (apps: FakeApp[]) => Promise<void>;
  messages: () => Promise<RecordedMachineMessage[]>;
  stop: () => Promise<void>;
}

/** 启动 e2e/fakemachine 并等待它连上 /v1/relay/daemon 就绪；只杀自己拉起的 PID。 */
export async function startFakeMachine(opts: {
  accessToken: string;
  fingerprint: string;
  repoDir: string;
}): Promise<FakeMachineHandle> {
  const bin = process.env.E2E_FAKEMACHINE_BIN;
  if (!bin) {
    throw new Error(
      "E2E_FAKEMACHINE_BIN is required; run through the E2E runner",
    );
  }
  const serverURL = readHandoff().serverURL;
  const child: ChildProcess = spawn(
    bin,
    [
      "--server-url",
      serverURL,
      "--fingerprint",
      opts.fingerprint,
      "--repo-dir",
      opts.repoDir,
    ],
    {
      env: sanitizedEnv({ FAKEMACHINE_ACCESS_TOKEN: opts.accessToken }),
      stdio: ["ignore", "pipe", "pipe"],
    },
  );

  let stderrBuf = "";
  child.stderr?.on("data", (chunk) => {
    stderrBuf += String(chunk);
  });

  const controlURL = await new Promise<string>((resolvePromise, reject) => {
    const timer = setTimeout(() => {
      reject(
        new Error(
          `fakemachine did not become ready within 15s (stderr: ${stderrBuf})`,
        ),
      );
    }, 15_000);
    child.once("exit", (code) => {
      clearTimeout(timer);
      reject(
        new Error(
          `fakemachine exited prematurely with code ${code} (stderr: ${stderrBuf})`,
        ),
      );
    });
    const rl = createInterface({ input: child.stdout! });
    rl.once("line", (line) => {
      clearTimeout(timer);
      rl.close();
      try {
        const parsed = JSON.parse(line) as {
          ready?: boolean;
          control_url?: string;
        };
        if (!parsed.ready || !parsed.control_url) {
          reject(new Error(`unexpected fakemachine ready line: ${line}`));
          return;
        }
        resolvePromise(parsed.control_url);
      } catch (err) {
        reject(err);
      }
    });
  });

  const control = async (path: string, body?: unknown) => {
    const res = await fetch(`${controlURL}${path}`, {
      method: "POST",
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    if (!res.ok) throw new Error(`fakemachine ${path} HTTP ${res.status}`);
  };

  return {
    controlURL,
    openSession: (spec) => control("/session", spec),
    finishTurn: () => control("/session/finish-turn"),
    setApps: (apps) => control("/apps", apps),
    messages: async () => {
      const res = await fetch(`${controlURL}/messages`);
      if (!res.ok) throw new Error(`fakemachine /messages HTTP ${res.status}`);
      const data = (await res.json()) as {
        messages: RecordedMachineMessage[];
      };
      return data.messages ?? [];
    },
    stop: async () => {
      if (child.exitCode !== null) return;
      child.kill("SIGTERM");
      await Promise.race([
        new Promise<void>((r) => child.once("exit", () => r())),
        new Promise<void>((r) => setTimeout(r, 5000)),
      ]);
      if (child.exitCode === null) {
        child.kill("SIGKILL");
      }
    },
  };
}

/** 构造带 Basic 短期凭据的 git 环境变量（通过 http.<url>.extraHeader，绝不进 URL 或 argv）。 */
export function gitAuthEnv(
  serverURL: string,
  username: string,
  password: string,
): Record<string, string> {
  const basic = Buffer.from(`${username}:${password}`).toString("base64");
  return {
    GIT_CONFIG_COUNT: "1",
    GIT_CONFIG_KEY_0: `http.${serverURL}.extraHeader`,
    GIT_CONFIG_VALUE_0: `Authorization: Basic ${basic}`,
  };
}

export function uniqueID(prefix: string): string {
  return `${prefix}-${randomUUID().slice(0, 12)}`;
}

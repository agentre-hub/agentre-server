import { execFileSync, spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import { createServer, type AddressInfo } from "node:net";
import { join } from "node:path";

import type { BrowserContext, Page } from "@playwright/test";
import { parse, stringify } from "yaml";

import { expect, expectSuccessfulEnvelope, readHandoff } from "./app";
import { seedMirroredConversation } from "./plugins";
import {
  authorizeDesktopDevice,
  createTempReviewRepo,
  fetchSyncVersion,
  pushSyncItems,
  registerSavedSession,
  sanitizedEnv,
  seedIsolatedAccount,
  startFakeMachine,
  uniqueID,
  type FakeMachineHandle,
} from "./review";

function requiredEnv(name: string): string {
  const value = process.env[name];
  if (!value)
    throw new Error(`${name} is required; run through the E2E runner`);
  return value;
}

export interface SameSiteConsole {
  /** `http://console.agentre.test:<端口>`，与它的转发域同站。 */
  origin: string;
  stop: () => Promise<void>;
}

/** 只有带着 RESOLVE_TO_LOOPBACK 启动的浏览器解析得了这个域名。 */
const SITE = "agentre.test";
export const RESOLVE_TO_LOOPBACK = `--host-resolver-rules=MAP *.${SITE} 127.0.0.1`;

/** 写进专库的转发域；server 只在启动时读它，已经在跑的那个不受影响。 */
function writePortForwardDomain(domain: string) {
  const { dsn, redis, runID } = readHandoff();
  execFileSync(
    join(requiredEnv("E2E_RUNTIME_DIR"), "webe2e"),
    ["settings", "--redis-db", String(redis.db), "--run-id", runID],
    {
      env: sanitizedEnv({
        WEBE2E_DSN: dsn,
        WEBE2E_REDIS_ADDR: redis.addr,
        WEBE2E_REDIS_PASSWORD: redis.password,
        WEBE2E_PORT_FORWARD_DOMAIN: domain,
      }),
      timeout: 120_000,
    },
  );
}

/**
 * 启动正式 server 的第二个副本，控制台与转发域同站。
 *
 * 共用的那个 server 只经 127.0.0.1 访问，与任何域名都不同站（localhost 与 *.localhost 也
 * 不是），程序应用因此不内嵌。副本是同一个可执行文件、同一份配置，只换监听端口、public_url
 * 与转发域。
 */
export async function startSameSiteConsole(): Promise<SameSiteConsole> {
  const port = await freePort();
  const config = parse(readFileSync(requiredEnv("E2E_CONFIG_PATH"), "utf8"));
  config.http.address = [`127.0.0.1:${port}`];
  config.server.public_url = `http://console.${SITE}:${port}`;
  config.server.webauthn.origins = [config.server.public_url];
  const path = join(
    requiredEnv("E2E_RUNTIME_DIR"),
    `same-site-console-${port}.yaml`,
  );
  writeFileSync(path, stringify(config), { mode: 0o600 });

  writePortForwardDomain(`fw.${SITE}`);

  // 与共用的 server 同一个工作目录：加密密钥放在它下面的 data/ 里。
  const root = new URL("../../", import.meta.url).pathname;
  const child = spawn(join(root, "bin", "server"), ["--config", path], {
    cwd: root,
    env: sanitizedEnv({
      AGENTRE_SERVER_GIT_DATA_DIR: requiredEnv("E2E_GIT_DATA_DIR"),
    }),
    stdio: "ignore",
  });
  const exited = new Promise<void>((done) => child.once("exit", () => done()));
  const stop = async () => {
    writePortForwardDomain("");
    if (child.exitCode !== null || child.signalCode !== null) return;
    child.kill("SIGTERM");
    const timer = setTimeout(() => child.kill("SIGKILL"), 5_000);
    await exited;
    clearTimeout(timer);
  };

  try {
    await expect
      .poll(
        () =>
          fetch(`http://127.0.0.1:${port}/v1/healthz`).then(
            (r) => r.ok,
            () => false,
          ),
        { timeout: 60_000 },
      )
      .toBe(true);
  } catch (error) {
    await stop();
    throw error;
  }
  return { origin: config.server.public_url, stop };
}

function freePort(): Promise<number> {
  return new Promise((done, reject) => {
    const server = createServer();
    server.once("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const { port } = server.address() as AddressInfo;
      server.close(() => done(port));
    });
  });
}

export const PROGRAM_APP = "远程桌面";
export const WEB_APP = "便签";

export interface AppPanelsRig {
  console: SameSiteConsole;
  machine: FakeMachineHandle;
  /** 开在那台机器上的对话。 */
  live: { id: string; title: string };
  /** 只有镜像、机器不在账号里的对话。 */
  saved: { id: string; title: string };
  stop: () => Promise<void>;
}

/** 一个账号：一台在线设备装着没启动的程序应用，账号里还有一个网页应用。 */
export async function setUpAppPanels(
  context: BrowserContext,
  page: Page,
  label: string,
): Promise<AppPanelsRig> {
  const undo: Array<() => unknown> = [];
  const stop = async () => {
    for (const step of undo.reverse()) await step();
  };
  try {
    const account = await seedIsolatedAccount(context, label);
    undo.push(account.cleanup);
    const site = await startSameSiteConsole();
    undo.push(site.stop);
    await context.addCookies([
      {
        name: readHandoff().cookieName,
        value: account.sid,
        domain: `console.${SITE}`,
        path: "/",
        httpOnly: true,
        sameSite: "Lax",
      },
    ]);

    const device = await authorizeDesktopDevice(page, label, account.csrfToken);
    const agentID = uniqueID("agent");
    await pushSyncItems(page, device.accessToken, [
      {
        kind: "agent",
        sync_id: agentID,
        payload: {
          name: "E2E Coder",
          memory_enabled: false,
          engine: { exec_constraint: { mode: "none" } },
        },
      },
      {
        kind: "web_app",
        sync_id: uniqueID("webapp"),
        payload: {
          name: WEB_APP,
          html: "<!doctype html><h1>便签内容</h1><button onclick=\"this.textContent='记下了'\">记一笔</button>",
        },
      },
    ]);
    // 设备离线之后，控制台按它最后一次上报列出应用。
    const reported = await page.request.post("/v1/devices/facts", {
      headers: {
        Authorization: `Bearer ${device.accessToken}`,
        "X-Agentre-Sync-Version": await fetchSyncVersion(page),
      },
      data: {
        collected_at: Date.now(),
        apps: [
          {
            id: "vnc",
            name: PROGRAM_APP,
            kind: "program",
            state: "running",
            entry: "/",
          },
        ],
      },
    });
    expectSuccessfulEnvelope(reported, await reported.json());

    const repo = createTempReviewRepo();
    undo.push(repo.cleanup);
    const machine = await startFakeMachine({
      accessToken: device.accessToken,
      fingerprint: device.fingerprint,
      repoDir: repo.dir,
    });
    undo.push(machine.stop);
    await machine.setApps([{ id: "vnc", name: PROGRAM_APP, running: false }]);

    const live = { id: randomUUID(), title: "在远程桌面里看效果" };
    await machine.openSession({
      conversation_id: live.id,
      agent_sync_id: agentID,
      title: live.title,
      user_text: "打开远程桌面看看",
    });
    await registerSavedSession(
      page,
      device.accessToken,
      device.fingerprint,
      live.id,
    );
    const saved = { id: randomUUID(), title: "重构登录页" };
    seedMirroredConversation(account.runID, {
      conversation_id: saved.id,
      title: saved.title,
      turns: [{ user: "先看看登录页的结构", assistant: "看完了。" }],
    });
    return { console: site, machine, live, saved, stop };
  } catch (error) {
    await stop();
    throw error;
  }
}

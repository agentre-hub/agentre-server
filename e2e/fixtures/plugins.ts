import { execFileSync, spawn } from "node:child_process";
import { createInterface } from "node:readline";

import type { BrowserContext, Locator, Page } from "@playwright/test";

import { expect, expectSuccessfulEnvelope, readHandoff } from "./app";
import { sanitizedEnv } from "./review";

function requiredEnv(name: string): string {
  const value = process.env[name];
  if (!value)
    throw new Error(`${name} is required; run through the E2E runner`);
  return value;
}

export interface MirroredConversation {
  conversation_id: string;
  title: string;
  turns: Array<{ user: string; assistant: string }>;
}

/** 给本轮账号写入一条已镜像的对话，承载它的机器不在账号里；交回对话 id。 */
export function seedMirroredConversation(
  runID: string,
  conversation: MirroredConversation,
): string {
  const { dsn, redis } = readHandoff();
  execFileSync(
    `${requiredEnv("E2E_RUNTIME_DIR")}/webe2e`,
    ["conversation", "--redis-db", String(redis.db), "--run-id", runID],
    {
      input: JSON.stringify(conversation),
      encoding: "utf8",
      env: sanitizedEnv({
        WEBE2E_DSN: dsn,
        WEBE2E_REDIS_ADDR: redis.addr,
        WEBE2E_REDIS_PASSWORD: redis.password,
      }),
      timeout: 120_000,
    },
  );
  return conversation.conversation_id;
}

export interface PluginReplica {
  /** 副本的地址，只接安装预览与确认。 */
  baseURL: string;
  /** 插件仓库的地址；只有副本能连上它。 */
  sourceURL: string;
  stop: () => Promise<void>;
}

/** 启动 e2e/pluginreplica 并等它就绪；只结束自己拉起的进程。 */
export async function startPluginReplica(): Promise<PluginReplica> {
  const child = spawn(
    requiredEnv("E2E_PLUGIN_REPLICA_BIN"),
    [
      "--config",
      requiredEnv("E2E_CONFIG_PATH"),
      "--plugin",
      new URL("./plugins/diagram.tar.gz", import.meta.url).pathname,
    ],
    {
      env: sanitizedEnv({
        AGENTRE_SERVER_GIT_DATA_DIR: requiredEnv("E2E_GIT_DATA_DIR"),
      }),
      stdio: ["ignore", "pipe", "pipe"],
    },
  );
  let output = "";
  const keep = (chunk: unknown) => {
    output = (output + String(chunk)).slice(-4000);
  };
  child.stderr.on("data", keep);

  const stop = async () => {
    if (child.exitCode !== null || child.signalCode !== null) return;
    const exited = new Promise<void>((done) =>
      child.once("exit", () => done()),
    );
    child.kill("SIGTERM");
    const timer = setTimeout(() => child.kill("SIGKILL"), 5_000);
    await exited;
    clearTimeout(timer);
  };

  try {
    const ready = await new Promise<{ base_url: string; source_url: string }>(
      (done, reject) => {
        const timer = setTimeout(
          () =>
            reject(new Error(`plugin replica did not become ready: ${output}`)),
          30_000,
        );
        child.once("exit", (code) => {
          clearTimeout(timer);
          reject(new Error(`plugin replica exited with ${code}: ${output}`));
        });
        createInterface({ input: child.stdout }).on("line", (line) => {
          keep(`${line}\n`);
          if (!line.startsWith('{"ready"')) return;
          clearTimeout(timer);
          done(JSON.parse(line));
        });
      },
    );
    return { baseURL: ready.base_url, sourceURL: ready.source_url, stop };
  } catch (error) {
    await stop();
    throw error;
  }
}

/**
 * 把「预览」与「确认安装」交给副本，其余请求仍由正式 server 应答——与多副本部署里负载均衡把
 * 请求分到另一个副本上是一回事。正式 server 按设计连不上本机的插件来源。
 */
export async function routePluginSourcesToReplica(
  context: BrowserContext,
  replica: PluginReplica,
) {
  await context.route(
    /\/v1\/plugins\/(preview|install)$/,
    async (route, request) => {
      const response = await route.fetch({
        url: replica.baseURL + new URL(request.url()).pathname,
        // 浏览器是向同源发的，负载均衡转发时原样带着；拦截点上还看不到这个头。
        headers: {
          ...(await request.allHeaders()),
          "sec-fetch-site": "same-origin",
        },
        timeout: 60_000,
      });
      await route.fulfill({ response });
    },
  );
}

export async function expectNoDevices(page: Page) {
  const response = await page.request.get("/v1/devices");
  const { devices } = expectSuccessfulEnvelope<{ devices: unknown[] }>(
    response,
    await response.json(),
  );
  expect(devices).toEqual([]);
}

/** 账号里现有插件的标识。 */
export async function installedPluginKeys(page: Page): Promise<string[]> {
  const response = await page.request.get("/v1/workspace/plugins");
  const { plugins } = expectSuccessfulEnvelope<{
    plugins: Array<{ payload: { key: string } }>;
  }>(response, await response.json());
  return plugins.map((plugin) => plugin.payload.key);
}

/** 在插件页填入仓库地址与子目录，停在安装确认那一步。 */
export async function installPluginDialog(
  page: Page,
  sourceURL: string,
  subdir: string,
): Promise<Locator> {
  await page
    .getByRole("button", { name: /^(添加插件|Add plugin)$/ })
    .first()
    .click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel(/^(仓库地址|Repository URL)$/).fill(sourceURL);
  await dialog.getByLabel(/^(子目录|Subdirectory)/).fill(subdir);
  await dialog.getByRole("button", { name: /^(下一步|Next)$/ }).click();
  return dialog;
}

/** 对话里由插件显示的一段内容，如 `fence:mermaid`。 */
export function surface(page: Page, name: string) {
  return page.locator(`[data-surface="${name}"]`);
}

/** 插件自己的网页：外层是宿主的隔离框，里层才是它。 */
export function surfaceFrame(page: Page, name: string) {
  return surface(page, name)
    .frameLocator("iframe")
    .frameLocator("#agentre-sandbox-inner");
}

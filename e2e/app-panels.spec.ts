import type { Page } from "@playwright/test";

import { expect, test } from "./fixtures/app";
import {
  PROGRAM_APP,
  RESOLVE_TO_LOOPBACK,
  setUpAppPanels,
  WEB_APP,
  type AppPanelsRig,
} from "./fixtures/app-panels";

test.use({ launchOptions: { args: [RESOLVE_TO_LOOPBACK] } });

const ADD_APP = /^(添加应用|Add app)$/;
const START = /^(启动|Start)$/;
const TOOLS = /^(工具|Tools)$/;
const MINUTE = 60_000;

const programFrame = (page: Page) =>
  page.frameLocator(`iframe[title^="${PROGRAM_APP} · "]`);
/** 应用页面每次载入一个新编号；没重新加载就还是原来那个。 */
const loadID = (page: Page) =>
  programFrame(page).getByRole("status").textContent();
const webAppFrame = (page: Page) =>
  page
    .frameLocator(`iframe[title="${WEB_APP}"]`)
    .frameLocator("#agentre-sandbox-inner");

async function openConversation(page: Page, { id }: AppPanelsRig["live"]) {
  await page.locator(`a[href$="/chat/${id}"]`).first().click();
  await expect(page).toHaveURL(new RegExp(`/chat/${id}$`));
}

test("宽屏上加程序应用：内嵌并自动登录，换对话或离开几分钟都不重新加载；设备离线时网页应用照常", async ({
  context,
  page,
}) => {
  // 其中一分钟左右是在等断开的机器下线。
  test.setTimeout(240_000);
  const rig = await setUpAppPanels(context, page, "app-panels-wide");
  try {
    await page.clock.install();
    await page.goto(`${rig.console.origin}/chat/${rig.live.id}`);
    const strip = page.getByTestId("tool-window-strip");
    const icon = (name: string) => strip.getByRole("button", { name });

    await strip.getByRole("button", { name: ADD_APP }).click();
    await page
      .getByRole("dialog")
      .getByRole("button", { name: PROGRAM_APP })
      .click();
    await page.getByRole("button", { name: START }).click();
    await expect(
      programFrame(page).getByRole("heading", { name: PROGRAM_APP }),
    ).toBeVisible();
    const first = await loadID(page);
    const note = programFrame(page).getByRole("textbox", { name: "便条" });
    await note.fill("写到一半");

    await openConversation(page, rig.saved);
    await openConversation(page, rig.live);
    await expect(note).toHaveValue("写到一半");
    expect(await loadID(page)).toBe(first);

    const away = async (ms: number) => {
      await page.locator('a[href="/apps"]').first().click();
      await expect(page).toHaveURL(/\/apps$/);
      await page.clock.fastForward(ms);
      await page.goBack();
    };
    await away(4 * MINUTE);
    await expect(note).toHaveValue("写到一半");
    expect(await loadID(page)).toBe(first);
    await away(6 * MINUTE);
    await expect(note).toHaveValue("");
    expect(await loadID(page)).not.toBe(first);

    await strip.getByRole("button", { name: ADD_APP }).click();
    await page
      .getByRole("dialog")
      .getByRole("button", { name: WEB_APP })
      .click();
    await expect(
      webAppFrame(page).getByRole("heading", { name: "便签内容" }),
    ).toBeVisible();

    await rig.machine.stop();
    await icon(PROGRAM_APP).click();
    // 机器断开后，它的在线登记要等到期才算下线。
    await expect(
      page.getByText(/^webe2e-.*(离线|is offline)/).last(),
    ).toBeVisible({ timeout: 90_000 });
    await page.reload();
    await icon(WEB_APP).click();
    await webAppFrame(page).getByRole("button", { name: "记一笔" }).click();
    await expect(
      webAppFrame(page).getByRole("button", { name: "记下了" }),
    ).toBeVisible();
  } finally {
    await rig.stop();
  }
});

test("@mobile 手机上从「工具」加应用：整屏打开，返回键先关窗口再离开对话，长按可移除", async ({
  context,
  page,
}) => {
  const rig = await setUpAppPanels(context, page, "app-panels-phone");
  try {
    const inConversation = new RegExp(`/chat/${rig.live.id}$`);
    await page.goto(`${rig.console.origin}/settings`);
    await page.goto(`${rig.console.origin}/chat/${rig.live.id}`);
    const sheet = page.getByRole("dialog", { name: TOOLS });
    const program = page.getByRole("dialog", { name: PROGRAM_APP });

    await page.getByRole("button", { name: TOOLS }).click();
    await sheet.getByRole("button", { name: ADD_APP }).click();
    await page
      .getByRole("dialog", { name: ADD_APP })
      .getByRole("button", { name: PROGRAM_APP })
      .click();
    await expect(program).toBeVisible();
    // 窗口从右侧滑入，等它停稳再量。
    await expect
      .poll(() => program.boundingBox())
      .toMatchObject({ x: 0, y: 0, ...page.viewportSize() });
    await page.getByRole("button", { name: START }).click();
    await expect(
      programFrame(page).getByRole("heading", { name: PROGRAM_APP }),
    ).toBeVisible();

    await page.goBack();
    await expect(program).toHaveCount(0);
    await expect(page).toHaveURL(inConversation);
    await page.getByRole("button", { name: TOOLS }).click();
    const added = sheet.getByRole("button", { name: PROGRAM_APP, exact: true });
    await expect(added).toBeVisible();

    // Playwright 的 click 是鼠标，长按只认手指，所以直接发触摸事件。
    // 弹层从底部滑入，trial 只等图标停稳、不点它。
    await added.click({ trial: true });
    const tile = (await added.boundingBox())!;
    const touch = await context.newCDPSession(page);
    await touch.send("Input.dispatchTouchEvent", {
      type: "touchStart",
      touchPoints: [
        { x: tile.x + tile.width / 2, y: tile.y + tile.height / 2 },
      ],
    });
    const remove = page.getByRole("menuitem", {
      name: /^(从右侧移除|Remove from side)$/,
    });
    await expect(remove).toBeVisible();
    await touch.send("Input.dispatchTouchEvent", {
      type: "touchEnd",
      touchPoints: [],
    });
    await expect(program).toHaveCount(0);
    await remove.click();
    await expect(added).toHaveCount(0);
    await expect(sheet).toBeVisible();
    await page.goBack();
    await expect(sheet).toHaveCount(0);
    await page.goBack();
    await expect(page).toHaveURL(/\/settings/);
  } finally {
    await rig.stop();
  }
});

test("@mobile 手机上打开应用页：程序应用直接显示在页面里并自动登录，不用开新标签页", async ({
  context,
  page,
}) => {
  const rig = await setUpAppPanels(context, page, "apps-page-phone");
  try {
    await page.goto(`${rig.console.origin}/apps`);
    await page.getByRole("button", { name: PROGRAM_APP }).first().click();
    await page.getByRole("button", { name: START }).first().click();

    const app = page.frameLocator(`iframe[title="${PROGRAM_APP}"]`);
    await expect(app.getByRole("heading", { name: PROGRAM_APP })).toBeVisible();
    await app.getByRole("textbox", { name: "便条" }).fill("能输入");
    // 占满页头以下的整块，左右不留白。
    const box = (await page
      .locator(`iframe[title="${PROGRAM_APP}"]`)
      .boundingBox())!;
    const viewport = page.viewportSize()!;
    expect(box.width).toBe(viewport.width);
    expect(box.height).toBeGreaterThan(viewport.height / 2);
    expect(context.pages()).toHaveLength(1);
  } finally {
    await rig.stop();
  }
});

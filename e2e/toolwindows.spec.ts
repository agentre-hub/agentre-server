import { randomUUID } from "node:crypto";

import type { Page } from "@playwright/test";

import { expect, test } from "./fixtures/app";
import { seedMirroredConversation } from "./fixtures/plugins";
import { seedIsolatedAccount } from "./fixtures/review";

const TOOLS = /^(工具|Tools)$/;
const OUTLINE = /^(大纲|Outline)$/;
const SESSION_INFO = /^(会话信息|Session info)$/;
const BACK = /^(返回|Back)$/;
const SWITCH = /^(切换窗口|Switch window)$/;

const FIRST = "先看看登录页的结构";
const LAST = "再把表单拆成两步";
const LAST_REPLY = "拆好了：先填账号，再填验证码。";

/** 一条已保存的对话，长到第一轮在可视范围之外；它的设备不在账号里。 */
function seedLongConversation(runID: string): string {
  const filler = Array.from({ length: 40 }, (_, i) => `第 ${i + 1} 处改动`);
  return seedMirroredConversation(runID, {
    conversation_id: randomUUID(),
    title: "重构登录页",
    turns: [
      { user: FIRST, assistant: filler.join("\n\n") },
      { user: LAST, assistant: LAST_REPLY },
    ],
  });
}

const transcript = (page: Page) => page.getByTestId("session-detail-scroll");

test("宽屏上从图标条打开大纲，点一轮把对话滚过去，刷新后窗口还在", async ({
  context,
  page,
}) => {
  const account = await seedIsolatedAccount(context, "tools-wide");
  try {
    await page.goto(`/chat/${seedLongConversation(account.runID)}`);
    await expect(transcript(page).getByText(LAST_REPLY)).toBeInViewport();
    await expect(page.getByRole("button", { name: TOOLS })).toHaveCount(0);

    const strip = page.getByTestId("tool-window-strip");
    const outline = page.locator('[data-tool-window="outline"]');
    await expect(outline).toHaveCount(0);
    await strip.getByRole("button", { name: OUTLINE }).click();
    await outline.getByText(FIRST).click();
    await expect(
      transcript(page).getByText(FIRST, { exact: true }),
    ).toBeInViewport();

    await page.reload();
    await expect(outline.getByText(FIRST)).toBeVisible();
    await expect(transcript(page).getByText(LAST_REPLY)).toBeVisible();

    await strip.getByRole("button", { name: OUTLINE }).click();
    await expect(outline).toHaveCount(0);

    // 会话区放不下可读的对话加一个窗口：图标条让给页头的「工具」。
    await page.setViewportSize({ width: 800, height: 800 });
    await expect(strip).toHaveCount(0);
    await expect(page.getByRole("button", { name: TOOLS })).toBeVisible();
  } finally {
    account.cleanup();
  }
});

test("@mobile 手机上从「工具」打开整屏窗口，直接换窗口，返回键先关窗口再离开对话", async ({
  context,
  page,
}) => {
  const account = await seedIsolatedAccount(context, "tools-phone");
  try {
    const conversationID = seedLongConversation(account.runID);
    const inConversation = new RegExp(`/chat/${conversationID}$`);
    const sheet = page.getByRole("dialog", { name: TOOLS });
    const outline = page.getByRole("dialog", { name: OUTLINE });
    const info = page.getByRole("dialog", { name: SESSION_INFO });

    await page.goto("/settings");
    await page.goto(`/chat/${conversationID}`);
    await expect(transcript(page).getByText(LAST_REPLY)).toBeVisible();

    await page.getByRole("button", { name: TOOLS }).click();
    await sheet.getByRole("button", { name: OUTLINE }).click();
    await expect(outline.getByText(FIRST)).toBeVisible();
    // 窗口从右侧滑入，等它停稳再量。
    await expect
      .poll(() => outline.boundingBox())
      .toMatchObject({ x: 0, y: 0, ...page.viewportSize() });

    await outline.getByRole("button", { name: SWITCH }).click();
    await sheet.getByRole("button", { name: SESSION_INFO }).click();
    await expect(info).toBeVisible();
    await expect(outline).toHaveCount(0);

    // 弹层开着时先收弹层，再收窗口，对话一直在底下。
    await info.getByRole("button", { name: SWITCH }).click();
    await expect(sheet).toBeVisible();
    await page.goBack();
    await expect(sheet).toHaveCount(0);
    await expect(info).toBeVisible();
    await page.goBack();
    await expect(info).toHaveCount(0);
    await expect(page).toHaveURL(inConversation);

    // 前进不会把窗口叫回来，也不多留一格。
    await page.goForward();
    await expect(page.getByRole("dialog")).toHaveCount(0);

    await page.getByRole("button", { name: TOOLS }).click();
    await sheet.getByRole("button", { name: OUTLINE }).click();
    await outline.getByText(FIRST).click();
    await expect(outline).toHaveCount(0);
    await expect(
      transcript(page).getByText(FIRST, { exact: true }),
    ).toBeInViewport();

    await page.getByRole("button", { name: TOOLS }).click();
    await sheet.getByRole("button", { name: SESSION_INFO }).click();
    await info.getByRole("button", { name: BACK }).click();
    await expect(info).toHaveCount(0);

    // 窗口开着时刷新：回到对话，再返回一次就离开。
    await page.getByRole("button", { name: TOOLS }).click();
    await sheet.getByRole("button", { name: OUTLINE }).click();
    await expect(outline).toBeVisible();
    await page.reload();
    await expect(transcript(page).getByText(LAST_REPLY)).toBeVisible();
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await page.goBack();
    await expect(page).toHaveURL(/\/settings/);
  } finally {
    account.cleanup();
  }
});

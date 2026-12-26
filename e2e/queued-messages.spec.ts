import { randomUUID } from "node:crypto";

import { expect, test } from "./fixtures/app";
import {
  authorizeDesktopDevice,
  createTempReviewRepo,
  pushSyncItems,
  registerSavedSession,
  SAMPLE_PNG_BYTES,
  seedIsolatedAccount,
  startFakeMachine,
  uniqueID,
} from "./fixtures/review";

test("运行中发的图文先排队，刷新后还在，可改时机、撤回；这一轮结束后由机器自开一轮送出", async ({
  context,
  page,
}) => {
  const account = await seedIsolatedAccount(context, "queued");
  const device = await authorizeDesktopDevice(
    page,
    "queued",
    account.csrfToken,
  );
  const repo = createTempReviewRepo(`feat/queued-${randomUUID().slice(0, 6)}`);
  const machine = await startFakeMachine({
    accessToken: device.accessToken,
    fingerprint: device.fingerprint,
    repoDir: repo.dir,
  });

  try {
    const agentID = uniqueID("agent");
    const convID = randomUUID();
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
    ]);
    await machine.openSession({
      conversation_id: convID,
      agent_sync_id: agentID,
      title: "重构登录页",
      user_text: "先看看登录页的结构",
    });

    // 先有会话再登记：服务端登记那一刻就去那台机器上取它的摘要。
    await registerSavedSession(
      page,
      device.accessToken,
      device.fingerprint,
      convID,
    );

    await page.goto(`/chat/${convID}`);
    await expect(page.getByText("先看看登录页的结构").first()).toBeVisible();

    const composer = page.getByTestId("session-detail-composer");
    const editor = composer.locator(".ProseMirror");
    const queue = page.getByRole("region", {
      name: /排队中的消息|Queued messages/i,
    });
    const row = (text: string) =>
      queue.getByRole("listitem").filter({ hasText: text });
    const steers = async () =>
      (await machine.messages()).filter((m) => m.kind === "steer");

    // 图文：没有任何选择，直接进排队条。
    await editor.fill("对照这张图改");
    await composer.locator('input[type="file"]').first().setInputFiles({
      name: "shot.png",
      mimeType: "image/png",
      buffer: SAMPLE_PNG_BYTES,
    });
    await editor.press("Enter");
    await expect(
      row("对照这张图改").getByRole("img", { name: /1 张图片|1 image/i }),
    ).toBeVisible();
    await expect.poll(async () => (await steers()).at(-1)?.images).toBe(1);

    // 改时机：插入当前轮 → 完成后发送。
    await editor.fill("顺便改下标题");
    await editor.press("Enter");
    await row("顺便改下标题")
      .getByRole("button", {
        name: /点击改为完成后发送|Click to send after it finishes/i,
      })
      .click();
    await expect
      .poll(async () => {
        const last = (await steers()).at(-1);
        return [last?.change_mode, last?.mode];
      })
      .toEqual([true, "after_turn"]);

    // 刷新：队列由机器给回来，改过的时机也在。
    await page.reload();
    await expect(
      row("对照这张图改").getByRole("img", { name: /1 张图片|1 image/i }),
    ).toBeVisible();
    await expect(
      row("顺便改下标题").getByRole("button", {
        name: /点击改为插入当前轮|Click to insert into this turn/i,
      }),
    ).toBeVisible();

    // 撤回：原文回输入框，条上那一行消失。
    await editor.fill("别改配色");
    await editor.press("Enter");
    await row("别改配色")
      .getByRole("button", { name: /撤回到输入框|Move back to input/i })
      .click();
    await expect(editor).toContainText("别改配色");
    await expect(row("别改配色")).toHaveCount(0);
    await editor.fill("");

    // 立即：打断当前一轮，只送这一条，其余继续排着。
    await row("顺便改下标题")
      .getByRole("button", {
        name: /停止当前步骤并发送|Stop this step and send/i,
      })
      .click();
    await expect(row("顺便改下标题")).toHaveCount(0);
    await expect(page.getByText("顺便改下标题")).toHaveCount(1);
    await expect(row("对照这张图改")).toBeVisible();

    // 轮末：机器为剩下的那条自开一轮，条清空，图文按普通用户消息出现一次。
    await machine.finishTurn();
    await expect(queue).toBeHidden();
    await expect(page.getByText("对照这张图改")).toHaveCount(1);

    // 停止：还排着的不送出去，也不丢；刷新之后仍能从机器领回输入框。
    await editor.fill("停之前排的一句");
    await editor.press("Enter");
    await expect(row("停之前排的一句")).toBeVisible();
    await composer
      .getByRole("button", { name: /^(停止|Stop)$/i })
      .last()
      .click();
    const restore = page.getByRole("button", {
      name: /恢复为草稿|Restore as draft/i,
    });
    await expect(restore).toBeVisible();
    await page.reload();
    await restore.click();
    await expect(editor).toContainText("停之前排的一句");
    await expect(restore).toHaveCount(0);
  } finally {
    await machine.stop();
    repo.cleanup();
    await device.revoke();
    account.cleanup();
  }
});

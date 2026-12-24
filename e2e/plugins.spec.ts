import { randomUUID } from "node:crypto";

import { expect, test } from "./fixtures/app";
import {
  expectNoDevices,
  installedPluginKeys,
  installPluginDialog,
  routePluginSourcesToReplica,
  seedMirroredConversation,
  startPluginReplica,
  surface,
  surfaceFrame,
} from "./fixtures/plugins";
import { seedIsolatedAccount } from "./fixtures/review";

/**
 * 带界面的插件在控制台里的两条旅程，账号名下都没有任何设备：
 * 1. 新账号已经带着预装的插件，对话里它接管的标签与代码块直接画出来；
 * 2. 按地址安装一个插件 → 已有对话里的代码块由它显示 → 卸载后变回代码。
 *
 * 预装的是官方插件的构建产物，按地址安装的是 fixtures/plugins 里的演示插件；都在正式的
 * 隔离框里运行。
 */
test("没有设备的新账号带着预装插件，对话里它接管的标签与代码块直接画出来", async ({
  context,
  page,
}) => {
  const account = await seedIsolatedAccount(context, "plugin-bundled");
  try {
    const conversationID = seedMirroredConversation(account.runID, {
      conversation_id: randomUUID(),
      title: "估算存储成本",
      turns: [
        {
          user: "每月存储要花多少钱？",
          assistant: [
            "拖动数量就能看到合计。",
            "",
            '<card title="存储成本估算">',
            '<slider name="n" label="数量" default="20" />',
            '<calc name="cost" value="{n*2}" />',
            '<stat label="合计" value="{cost}" />',
            "</card>",
            "",
            "```mermaid",
            "flowchart TD",
            "  A[提交申请] --> B[主管审批]",
            "```",
            "",
            "以上按每份 2 元计算。",
          ].join("\n"),
        },
      ],
    });

    await page.goto("/plugins");
    await expectNoDevices(page);
    await page.getByRole("button", { name: /卡片与流程图/ }).click();
    await expect(
      page.getByRole("switch", { name: /^(启用|Enable) 卡片与流程图$/ }),
    ).toBeChecked();

    await page.goto(`/chat/${conversationID}`);
    await expect(page.getByText("以上按每份 2 元计算。")).toBeVisible();
    const card = surfaceFrame(page, "tag:card");
    await expect(card.getByText("存储成本估算")).toBeVisible();
    await expect(card.locator(".hc-stat-value")).toHaveText("40");
    // 插件自己的脚本在跑，而不只是一张画好的图。
    await card.getByRole("slider").press("ArrowRight");
    await expect(card.locator(".hc-stat-value")).not.toHaveText("40");
    await expect(page.getByText("<slider")).toHaveCount(0);

    const figure = surfaceFrame(page, "fence:mermaid").locator(
      ".siu-mmd[data-state='ready'] .siu-mmd-stage svg",
    );
    await expect(figure).toContainText("提交申请");
    await expect(figure).toContainText("主管审批");
  } finally {
    account.cleanup();
  }
});

test("没有设备时按地址安装插件，已有对话的代码块由它显示，卸载后变回代码", async ({
  context,
  page,
}) => {
  const account = await seedIsolatedAccount(context, "plugin-install");
  const replica = await startPluginReplica();
  try {
    await routePluginSourcesToReplica(context, replica);
    const conversationID = seedMirroredConversation(account.runID, {
      conversation_id: randomUUID(),
      title: "列出审批步骤",
      turns: [
        {
          user: "审批有哪些步骤？",
          assistant: [
            "步骤如下：",
            "",
            "```checklist",
            "- [x] 提交申请",
            "- [ ] 主管审批",
            "```",
            "",
            "超出预算时由主管处理。",
          ].join("\n"),
        },
      ],
    });
    const source = page.getByText("- [x] 提交申请");
    const drawn = surface(page, "fence:checklist");

    await test.step("没有插件接管时是代码", async () => {
      await page.goto(`/chat/${conversationID}`);
      await expect(page.getByText("超出预算时由主管处理。")).toBeVisible();
      await expect(source).toBeVisible();
      await expect(drawn).toHaveCount(0);
    });

    await test.step("按地址安装，确认里列出它接管的内容", async () => {
      await page.goto("/plugins");
      await expectNoDevices(page);
      const dialog = await installPluginDialog(
        page,
        replica.sourceURL,
        "demo-checklist",
      );
      await expect(
        dialog.getByRole("heading", { name: /「演示清单」|"演示清单"/ }),
      ).toBeVisible();
      for (const name of ["checklist", "todo"]) {
        await expect(
          dialog.getByRole("listitem").filter({
            has: page.locator("code", { hasText: new RegExp(`^${name}$`) }),
          }),
        ).toContainText(/代码块|code blocks/);
      }
      // 预览只核对：确认之前账号里没有它。
      expect(await installedPluginKeys(page)).not.toContain("demo-checklist");
      await dialog.getByRole("button", { name: /^(安装|Install)$/ }).click();
      await expect(dialog).toBeHidden();
      expect(await installedPluginKeys(page)).toContain("demo-checklist");
    });

    await test.step("已有对话的代码块由它显示", async () => {
      const served = page.waitForResponse(
        (response) =>
          /\/v1\/plugins\/files\/[0-9a-f]{64}$/.test(response.url()) &&
          response.ok(),
      );
      await page.goto(`/chat/${conversationID}`);
      await served;
      await expect(
        surfaceFrame(page, "fence:checklist").getByRole("listitem"),
      ).toHaveText(["提交申请", "主管审批"]);
      await expect(source).toHaveCount(0);
    });

    await test.step("卸载后变回代码", async () => {
      await page.goto("/plugins");
      await page.getByRole("button", { name: /演示清单/ }).click();
      await page
        .getByRole("button", { name: /^(更多操作|More actions)$/ })
        .click();
      await page.getByRole("menuitem", { name: /^(卸载|Uninstall)$/ }).click();
      const confirm = page.getByRole("dialog");
      await expect(confirm).toContainText(/会变成原文|original text/);
      await confirm.getByRole("button", { name: /^(卸载|Uninstall)$/ }).click();
      await expect(confirm).toBeHidden();

      await page.goto(`/chat/${conversationID}`);
      await expect(page.getByText("超出预算时由主管处理。")).toBeVisible();
      await expect(source).toBeVisible();
      await expect(drawn).toHaveCount(0);
    });
  } finally {
    await replica.stop();
    account.cleanup();
  }
});

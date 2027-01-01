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

const CARD_AND_DIAGRAM = [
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
].join("\n");

/**
 * 带界面的插件在控制台里的三条旅程，账号名下都没有任何设备：
 * 1. 新账号已经带着预装的插件，对话里它接管的标签与代码块直接画出来；
 * 2. 按地址安装一个插件 → 已有对话里的代码块由它显示 → 卸载后变回代码；
 * 3. 再装一个只接管流程图的插件 → 只有流程图改由它显示，卡片照旧 → 可以拿回来，卸载后还回去。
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
          assistant: CARD_AND_DIAGRAM,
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

test("再装一个只接管流程图的插件，只有流程图改由它显示，可以拿回来，卸载后还回去", async ({
  context,
  page,
}) => {
  const account = await seedIsolatedAccount(context, "plugin-takeover");
  const replica = await startPluginReplica();
  try {
    await routePluginSourcesToReplica(context, replica);
    const conversationID = seedMirroredConversation(account.runID, {
      conversation_id: randomUUID(),
      title: "估算存储成本",
      turns: [{ user: "每月存储要花多少钱？", assistant: CARD_AND_DIAGRAM }],
    });
    const expectDrawnBy = async (diagram: "预装的插件" | "演示步骤图") => {
      await page.goto(`/chat/${conversationID}`);
      await expect(
        surfaceFrame(page, "tag:card").locator(".hc-stat-value"),
      ).toHaveText("40");
      const figure = surfaceFrame(page, "fence:mermaid");
      if (diagram === "演示步骤图") {
        await expect(figure.getByRole("listitem")).toHaveText([
          "提交申请",
          "主管审批",
        ]);
      } else {
        await expect(
          figure.locator(".siu-mmd[data-state='ready'] .siu-mmd-stage svg"),
        ).toContainText("主管审批");
      }
    };
    const openPlugin = async (name: RegExp) => {
      await page.goto("/plugins");
      await page.getByRole("button", { name }).first().click();
    };
    const shownBy = page.getByText(
      /现由「演示步骤图」显示|Currently displayed by "演示步骤图"/,
    );

    await test.step("确认里写明流程图从谁那里改由它显示", async () => {
      await page.goto("/plugins");
      const dialog = await installPluginDialog(
        page,
        replica.sourceURL,
        "demo-steps",
      );
      await expect(
        dialog.getByRole("listitem").filter({ hasText: "卡片与流程图" }),
      ).toContainText("mermaid");
      await dialog.getByRole("button", { name: /^(安装|Install)$/ }).click();
      await expect(dialog).toBeHidden();
    });

    await test.step("只有流程图改由它显示，原来的插件仍然启用", async () => {
      await expectDrawnBy("演示步骤图");
      await openPlugin(/卡片与流程图/);
      await expect(
        page.getByRole("switch", { name: /^(启用|Enable) 卡片与流程图$/ }),
      ).toBeChecked();
      await expect(shownBy).toHaveCount(1);
    });

    await test.step("原来的插件可以把流程图拿回来", async () => {
      await page
        .getByRole("button", {
          name: /^(改由本插件显示|Display with this plugin)$/,
        })
        .click();
      await expect(shownBy).toHaveCount(0);
      await expectDrawnBy("预装的插件");
    });

    await test.step("再启用一次改由它显示，卸载后还回去", async () => {
      await openPlugin(/演示步骤图/);
      const takeOver = page.getByRole("button", {
        name: /^(改由本插件显示|Display with this plugin)$/,
      });
      await takeOver.click();
      // 按钮消失才说明已经保存；直接换页会中断还在途中的请求。
      await expect(takeOver).toHaveCount(0);
      await expectDrawnBy("演示步骤图");
      await openPlugin(/演示步骤图/);
      await page
        .getByRole("button", { name: /^(更多操作|More actions)$/ })
        .click();
      await page.getByRole("menuitem", { name: /^(卸载|Uninstall)$/ }).click();
      const confirm = page.getByRole("dialog");
      await confirm.getByRole("button", { name: /^(卸载|Uninstall)$/ }).click();
      await expect(confirm).toBeHidden();
      await expectDrawnBy("预装的插件");
    });
  } finally {
    await replica.stop();
    account.cleanup();
  }
});

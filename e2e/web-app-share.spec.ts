import {
  authenticate,
  authorizeDevice,
  exchangeDeviceCode,
  expect,
  readHandoff,
  revokeDeviceFromBrowserSession,
  test,
} from "./fixtures/app";

/**
 * 网页应用分享到匿名访客的端到端旅程：
 * 1. 通过真实设备授权 + `/v1/sync/push` 写入一条 `kind=web_app` 同步对象；
 * 2. 登录控制台在 `/apps` 打开该网页应用，在分享窗口设密码并开启分享；
 * 3. 打开全新的无登录态浏览器上下文访问分享链接：
 *    - 拦截在密码页；
 *    - 输入错误密码看到拒绝提示；
 *    - 输入正确密码进入应用，看见页面内容，点击 `window.ui.sendMessage` 按钮看到「访客不能使用」提示；
 * 4. 回到控制台关闭分享；
 * 5. 访客再次访问该链接看到 404 不可用页面。
 *
 * 放在手机 project：两个 project 各有一个独立账号，桌面那边的冒烟断言全新账号的设备授权记录，
 * 最后还会登出唯一的种子会话，这条用例放前放后都会互相影响。
 */
test("@mobile 网页应用分享后访客经密码校验打开、sendMessage 被拦截、关闭后失效", async ({
  browser,
  context,
  page,
}) => {
  const handoff = readHandoff();
  await authenticate(context);

  const authorization = await authorizeDevice(page);
  await page.goto(authorization.verification_uri_complete);
  await page.getByRole("button", { name: /允许授权|Allow access/i }).click();
  await expect(
    page.getByRole("heading", { name: /设备已授权|Device authorized/i }),
  ).toBeVisible();

  const exchanged = await exchangeDeviceCode(page, authorization.device_code);
  const accessToken = exchanged.token!.access_token;
  const deviceID = exchanged.token!.device_id;

  const visitorContext = await browser.newContext();
  try {
    const healthResp = await page.request.get("/v1/healthz");
    expect(healthResp.ok()).toBe(true);
    const health = (await healthResp.json()).data as { sync_version: string };
    expect(health.sync_version).toBeTruthy();

    const webAppSyncID = `webe2e-webapp-${handoff.runID}`;
    const webAppName = `Share Demo ${handoff.runID.slice(-6)}`;
    const html = [
      "<!DOCTYPE html>",
      "<html><head><meta charset='utf-8'><title>Share Demo</title></head>",
      "<body>",
      `<h1>${webAppName} Visitor Content</h1>`,
      "<button id='send-btn' type='button'>Send to Agent</button>",
      "<script>",
      "document.getElementById('send-btn').addEventListener('click', function () {",
      "  window.ui.sendMessage('hello from visitor');",
      "});",
      "</script>",
      "</body></html>",
    ].join("");

    const pushResp = await page.request.post("/v1/sync/push", {
      headers: {
        Authorization: `Bearer ${accessToken}`,
        "X-Agentre-Sync-Version": health.sync_version,
      },
      data: {
        items: [
          {
            kind: "web_app",
            sync_id: webAppSyncID,
            base_version: 0,
            updated_at: Date.now(),
            payload: {
              name: webAppName,
              html,
            },
          },
        ],
      },
    });
    expect(pushResp.ok()).toBe(true);
    const pushBody = await pushResp.json();
    expect(pushBody.code).toBe(0);
    expect(pushBody.data.results[0]).toMatchObject({
      sync_id: webAppSyncID,
      kind: "web_app",
      status: "accepted",
    });

    // 在控制台应用页打开该网页应用并开启带密码的分享。
    await page.goto("/apps");
    await expect(page.getByText(webAppName)).toBeVisible();
    await page.getByText(webAppName).click();
    await expect(page).toHaveURL(new RegExp(`/apps/${webAppSyncID}$`));

    await page.getByRole("button", { name: /^(分享|Share)$/ }).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog).toBeVisible();

    const sharePassword = `pass-${handoff.runID.slice(-6)}`;
    await dialog.locator("#app-share-password").fill(sharePassword);
    await dialog
      .getByRole("button", { name: /^(开启分享|Enable sharing)$/ })
      .click();

    const urlInput = dialog.locator("#app-share-url");
    await expect(urlInput).toBeVisible();
    const shareURL = await urlInput.inputValue();
    expect(shareURL).toMatch(/^http:\/\/s-[a-z2-7]{20}\.fw\.localhost:\d+\/$/);

    // 独立无登录态访客上下文访问分享链接。
    const visitorPage = await visitorContext.newPage();
    const initialResp = await visitorPage.goto(shareURL);
    expect(initialResp?.status()).toBe(401);
    await expect(
      visitorPage.getByRole("heading", {
        name: /需要密码才能访问|Password required/,
      }),
    ).toBeVisible();

    // 先输错密码，验证被拒并显示错误提示。
    await visitorPage.locator('input[name="password"]').fill("wrong-password");
    await visitorPage.locator('button[type="submit"]').click();
    await expect(visitorPage.getByRole("alert")).toContainText(
      /密码不正确|Incorrect password/,
    );

    // 输入正确密码，看到网页应用内容。
    await visitorPage.locator('input[name="password"]').fill(sharePassword);
    await visitorPage.locator('button[type="submit"]').click();
    await expect(
      visitorPage.getByRole("heading", {
        name: `${webAppName} Visitor Content`,
      }),
    ).toBeVisible();

    // 网页应用调用 window.ui.sendMessage 时提示访客不能使用。
    await visitorPage.locator("#send-btn").click();
    await expect(visitorPage.getByRole("status")).toContainText(
      /访客不能使用|Not available to visitors/,
    );

    // 回到控制台关闭分享。
    await dialog
      .getByRole("button", { name: /^(关闭分享|Stop sharing)$/ })
      .click();
    await expect(urlInput).toBeHidden();

    // 访客再次打开同一分享链接，返回 404 不可用页面。
    const closedResp = await visitorPage.goto(shareURL);
    expect(closedResp?.status()).toBe(404);
    await expect(
      visitorPage.getByRole("heading", {
        name: /这个分享不可用|This share is unavailable/,
      }),
    ).toBeVisible();
  } finally {
    await visitorContext.close();
    await revokeDeviceFromBrowserSession(page, deviceID);
  }
});

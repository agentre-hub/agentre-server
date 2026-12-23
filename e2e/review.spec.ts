import { randomUUID } from "node:crypto";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

import {
  expect,
  expectSuccessfulEnvelope,
  horizontalOverflow,
  readHandoff,
  test,
} from "./fixtures/app";
import {
  authorizeDesktopDevice,
  createTempReviewRepo,
  gitAuthEnv,
  pushSyncItems,
  pullSyncItemVersion,
  registerSavedSession,
  runGit,
  SAMPLE_PNG_BYTES,
  SAMPLE_PNG_SHA256,
  SAMPLE_PNG_V2_BYTES,
  SAMPLE_ZIP_BYTES,
  seedIsolatedAccount,
  startFakeMachine,
  uniqueID,
  uploadAttachmentBytes,
} from "./fixtures/review";

test("审阅同步写入后展示列表与详情，逐行评论并提交需修改时消息到达假机器", async ({
  context,
  page,
}) => {
  const account = await seedIsolatedAccount(context, "rev-changes");
  const device = await authorizeDesktopDevice(
    page,
    "rev-changes",
    account.csrfToken,
  );
  const repo = createTempReviewRepo(`feat/changes-${randomUUID().slice(0, 6)}`);
  const machine = await startFakeMachine({
    accessToken: device.accessToken,
    fingerprint: device.fingerprint,
    repoDir: repo.dir,
  });

  try {
    const projectID = uniqueID("proj");
    const agentID = uniqueID("agent");
    const reviewID = uniqueID("rev");
    const actID = uniqueID("act");
    const convID = randomUUID();
    const title = `E2E 机器审阅 ${reviewID}`;
    const now = Date.now();

    await registerSavedSession(
      page,
      device.accessToken,
      device.fingerprint,
      convID,
    );
    await pushSyncItems(page, device.accessToken, [
      {
        kind: "project",
        sync_id: projectID,
        payload: {
          name: `E2E Project ${projectID}`,
          default_device_fingerprint: device.fingerprint,
        },
      },
      {
        kind: "agent",
        sync_id: agentID,
        payload: {
          name: "E2E Coder",
          memory_enabled: false,
          engine: {
            exec_constraint: { mode: "none" },
          },
        },
      },
      {
        kind: "review",
        sync_id: reviewID,
        payload: {
          project_sync_id: projectID,
          title,
          source_branch: repo.sourceBranch,
          base_branch: repo.baseBranch,
          origin_kind: "session",
          origin_agent_sync_id: agentID,
          origin_conversation: convID,
          origin_title: "实现问候函数",
          origin_device_fingerprint: device.fingerprint,
          reviewers: [{ kind: "user" }],
          host_kind: "machine",
          host_device_fingerprint: device.fingerprint,
          host_path: repo.dir,
          status: "pending",
          round: 1,
          head_sha: repo.headSHA,
          createtime: now,
          updatetime: now,
        },
      },
      {
        kind: "review_activity",
        sync_id: actID,
        payload: {
          review_sync_id: reviewID,
          kind: "created",
          actor_kind: "agent",
          actor_agent_sync_id: agentID,
          at: now,
          round: 1,
          note: "请审阅 greet.ts 的输入裁剪改动。",
          head_sha: repo.headSHA,
          base_sha: repo.baseSHA,
          commits: [{ sha: repo.headSHA, subject: "trim greeting input" }],
        },
      },
    ]);

    await page.goto("/reviews");
    await expect(page.getByTestId("review-list-page")).toBeVisible();
    const row = page.getByTestId("review-row").filter({ hasText: title });
    await expect(row).toBeVisible();
    await row.click();

    await expect(page).toHaveURL(new RegExp(`/reviews/${reviewID}`));
    await expect(page.getByTestId("review-detail-page")).toBeVisible();
    await expect(page.getByText(title).first()).toBeVisible();

    // 切到「文件」页签，验证假机器经中继返回的 diff 渲染出来。
    await page.getByTestId("review-tab-files").click();
    const fileSection = page.getByTestId(
      `review-file-section-${repo.filePath}`,
    );
    await expect(fileSection).toBeVisible();

    // 点代码第 2 行行号（Playwright 自动穿透 open shadow DOM）写入行评论草稿。
    const lineNum = fileSection.locator('[data-column-number="2"]').first();
    await expect(lineNum).toBeVisible();
    await lineNum.click();

    const editor = page.getByTestId("review-comment-editor");
    await expect(editor).toBeVisible();
    const lineCommentText = `第 2 行请补充空字符串边界说明 (${reviewID})`;
    await editor.locator("textarea").fill(lineCommentText);
    await editor.getByTestId("comment-editor-submit").click();
    await expect(page.getByText(lineCommentText)).toBeVisible();

    // 在「文件」页签打开提交面板，填写总结并点「需修改」。
    await page.getByTestId("review-submit-open").click();
    const form = page.getByTestId("submit-form");
    await expect(form).toBeVisible();
    const summaryText = `请处理行评论并重提 (${reviewID})`;
    await form.locator("textarea").fill(summaryText);
    await form.getByTestId("review-request-changes").click();

    // 验证「需修改」消息经中继到达假机器的原始会话。
    await expect(async () => {
      const msgs = await machine.messages();
      expect(msgs).toContainEqual(
        expect.objectContaining({
          conversation_id: convID,
          text: expect.stringContaining(lineCommentText),
        }),
      );
    }).toPass({ timeout: 20_000 });
  } finally {
    await machine.stop();
    repo.cleanup();
    await device.revoke();
    account.cleanup();
  }
});

test("审阅评论支持图片附件，超过 25 MB 的附件上传被原地拒绝", async ({
  context,
  page,
}) => {
  const account = await seedIsolatedAccount(context, "rev-attach");
  const device = await authorizeDesktopDevice(
    page,
    "rev-attach",
    account.csrfToken,
  );

  try {
    const projectID = uniqueID("proj");
    const reviewID = uniqueID("rev");
    const actID = uniqueID("act");
    const title = `E2E 附件审阅 ${reviewID}`;
    const now = Date.now();

    await pushSyncItems(page, device.accessToken, [
      {
        kind: "project",
        sync_id: projectID,
        payload: {
          name: `E2E Attach Project ${projectID}`,
          default_device_fingerprint: "",
        },
      },
      {
        kind: "review",
        sync_id: reviewID,
        payload: {
          project_sync_id: projectID,
          title,
          origin_kind: "user",
          reviewers: [{ kind: "user" }],
          status: "pending",
          round: 1,
          createtime: now,
          updatetime: now,
        },
      },
      {
        kind: "review_activity",
        sync_id: actID,
        payload: {
          review_sync_id: reviewID,
          kind: "created",
          actor_kind: "user",
          at: now,
          round: 1,
          note: "无代码交付物审阅，验证图片附件与 25 MB 限制。",
        },
      },
    ]);

    await page.goto(`/reviews/${reviewID}`);
    await expect(page.getByTestId("review-detail-page")).toBeVisible();

    const composer = page.getByTestId("review-composer");
    await expect(composer).toBeVisible();
    const fileInput = composer.getByTestId("attachment-file-input");

    // 先传一个超过 25 MiB 的文件，验证原地给出错误提示且不入列表。
    await fileInput.setInputFiles({
      name: "too-large.bin",
      mimeType: "application/octet-stream",
      buffer: Buffer.alloc(25 * 1024 * 1024 + 1),
    });
    await expect(composer.getByTestId("attachment-error")).toBeVisible();
    await expect(composer.getByTestId("attachment-thumb")).toHaveCount(0);

    // 同步核对服务端对超 25 MiB 的 PUT /v1/attachments/:sha256 也返回 413。
    const overHash = "a".repeat(64);
    const serverRefusal = await page.request.put(
      `/v1/attachments/${overHash}`,
      {
        headers: {
          "X-CSRF-Token": account.csrfToken,
          "Sec-Fetch-Site": "same-origin",
          "Content-Type": "application/octet-stream",
        },
        data: Buffer.alloc(25 * 1024 * 1024 + 1),
      },
    );
    expect(serverRefusal.status()).toBe(413);

    // 再上传一张真实 PNG 图片附件并随评论一起发送。
    await fileInput.setInputFiles({
      name: "proof.png",
      mimeType: "image/png",
      buffer: SAMPLE_PNG_BYTES,
    });
    await expect(composer.getByTestId("attachment-thumb")).toBeVisible();

    const commentText = `附带截图说明 (${reviewID})`;
    await composer.locator("textarea").fill(commentText);
    await composer.getByTestId("review-comment").click();

    // 评论先出现、输入框随后才清空，按整页找会撞上两处。
    await expect(
      page.getByTestId("conversation-comment").getByText(commentText),
    ).toBeVisible();
    await expect(composer.locator("textarea")).toHaveValue("");
    await page.reload();
    await expect(page.getByText(commentText)).toBeVisible();

    // 验证附件按 64 位 sha256 可下载且带齐安全响应头（nosniff + sandbox CSP）。
    const downloadResp = await page.request.get(
      `/v1/attachments/${SAMPLE_PNG_SHA256}?name=proof.png`,
    );
    expect(downloadResp.status()).toBe(200);
    expect(downloadResp.headers()["x-content-type-options"]).toBe("nosniff");
    expect(downloadResp.headers()["content-security-policy"]).toContain(
      "sandbox",
    );
    expect(downloadResp.headers()["content-type"]).toBe("image/png");
  } finally {
    await device.revoke();
    account.cleanup();
  }
});

test("审阅可以直接提交通过并在刷新后保持已通过状态", async ({
  context,
  page,
}) => {
  const account = await seedIsolatedAccount(context, "rev-approve");
  const device = await authorizeDesktopDevice(
    page,
    "rev-approve",
    account.csrfToken,
  );

  try {
    const projectID = uniqueID("proj");
    const reviewID = uniqueID("rev");
    const actID = uniqueID("act");
    const title = `E2E 通过审阅 ${reviewID}`;
    const now = Date.now();

    await pushSyncItems(page, device.accessToken, [
      {
        kind: "project",
        sync_id: projectID,
        payload: {
          name: `E2E Approve Project ${projectID}`,
          default_device_fingerprint: "",
        },
      },
      {
        kind: "review",
        sync_id: reviewID,
        payload: {
          project_sync_id: projectID,
          title,
          origin_kind: "user",
          reviewers: [{ kind: "user" }],
          status: "pending",
          round: 1,
          createtime: now,
          updatetime: now,
        },
      },
      {
        kind: "review_activity",
        sync_id: actID,
        payload: {
          review_sync_id: reviewID,
          kind: "created",
          actor_kind: "user",
          at: now,
          round: 1,
          note: "文档已核对，可以验收通过。",
        },
      },
    ]);

    await page.goto(`/reviews/${reviewID}`);
    await expect(page.getByTestId("review-detail-page")).toBeVisible();

    const composer = page.getByTestId("review-composer");
    await composer.getByTestId("review-approve").click();

    await expect(page.getByTestId("review-status-box")).toContainText(
      /已通过|Approved/i,
    );
    await expect(composer.getByTestId("review-approve")).toHaveCount(0);
    await page.reload();
    await expect(page.getByTestId("review-status-box")).toContainText(
      /已通过|Approved/i,
    );

    const detailResp = await page.request.get(`/v1/reviews/${reviewID}`);
    const detail = expectSuccessfulEnvelope<{ review: { status: string } }>(
      detailResp,
      await detailResp.json(),
    );
    expect(detail.review.status).toBe("approved");
  } finally {
    await device.revoke();
    account.cleanup();
  }
});

test("托管项目经真实 git 客户端使用短期凭据 clone/push/fetch 后在页面通过并合并", async ({
  context,
  page,
}) => {
  const account = await seedIsolatedAccount(context, "rev-hosted");
  const device = await authorizeDesktopDevice(
    page,
    "rev-hosted",
    account.csrfToken,
  );
  const workDir = mkdtempSync(join(tmpdir(), "agentre-e2e-hosted-"));

  try {
    const handoff = readHandoff();
    const projectID = uniqueID("proj");
    const reviewID = uniqueID("rev");
    const actID = uniqueID("act");
    const branch = `feat/hosted-${randomUUID().slice(0, 6)}`;
    const title = `E2E 托管合并 ${reviewID}`;
    const now = Date.now();

    await pushSyncItems(page, device.accessToken, [
      {
        kind: "project",
        sync_id: projectID,
        payload: {
          name: `E2E Hosted Project ${projectID}`,
          default_device_fingerprint: "",
        },
      },
    ]);

    // 启用项目 git 托管。
    const enableResp = await page.request.put(`/v1/git/repos/${projectID}`, {
      headers: { Authorization: `Bearer ${device.accessToken}` },
      data: { upstream_url: "" },
    });
    const repoInfo = expectSuccessfulEnvelope<{
      project_sync_id: string;
      url: string;
      enabled: boolean;
    }>(enableResp, await enableResp.json());
    expect(repoInfo.enabled).toBe(true);
    expect(repoInfo.url).toContain("/git/");

    // 换取短期 git 凭据。
    const credResp = await page.request.post("/v1/git/credentials", {
      headers: { Authorization: `Bearer ${device.accessToken}` },
      data: {},
    });
    const cred = expectSuccessfulEnvelope<{
      username: string;
      password: string;
      expires_at: number;
    }>(credResp, await credResp.json());
    const authEnv = gitAuthEnv(handoff.serverURL, cred.username, cred.password);

    // 用真实 git 客户端走 /git/* 做 clone → push main → push 特性分支 → fetch。
    const cloneDir = join(workDir, "client");
    runGit(workDir, ["clone", repoInfo.url, cloneDir], authEnv);
    runGit(cloneDir, ["checkout", "-b", "main"], authEnv);
    writeFileSync(join(cloneDir, "README.md"), "# Hosted E2E\nline 1\n");
    runGit(cloneDir, ["add", "README.md"], authEnv);
    runGit(cloneDir, ["commit", "-m", "init hosted main"], authEnv);
    const baseSHA = runGit(cloneDir, ["rev-parse", "HEAD"], authEnv);
    runGit(cloneDir, ["push", "-u", "origin", "main"], authEnv);

    runGit(cloneDir, ["checkout", "-b", branch], authEnv);
    writeFileSync(
      join(cloneDir, "README.md"),
      "# Hosted E2E\nline 1\nmerged feature line\n",
    );
    runGit(cloneDir, ["add", "README.md"], authEnv);
    runGit(cloneDir, ["commit", "-m", "add hosted feature line"], authEnv);
    const headSHA = runGit(cloneDir, ["rev-parse", "HEAD"], authEnv);
    runGit(cloneDir, ["push", "-u", "origin", branch], authEnv);

    // 验证真实 git fetch 同样走通 /git/*。
    runGit(cloneDir, ["fetch", "origin"], authEnv);
    expect(runGit(cloneDir, ["rev-parse", `origin/${branch}`], authEnv)).toBe(
      headSHA,
    );

    // 写入指向 server 托管宿主的审阅对象。
    await pushSyncItems(page, device.accessToken, [
      {
        kind: "review",
        sync_id: reviewID,
        payload: {
          project_sync_id: projectID,
          title,
          source_branch: branch,
          base_branch: "main",
          origin_kind: "user",
          reviewers: [{ kind: "user" }],
          host_kind: "server",
          status: "pending",
          round: 1,
          head_sha: headSHA,
          createtime: now,
          updatetime: now,
        },
      },
      {
        kind: "review_activity",
        sync_id: actID,
        payload: {
          review_sync_id: reviewID,
          kind: "created",
          actor_kind: "user",
          at: now,
          round: 1,
          note: "托管仓库分支审阅与合并。",
          head_sha: headSHA,
          base_sha: baseSHA,
          commits: [{ sha: headSHA, subject: "add hosted feature line" }],
        },
      },
    ]);

    await page.goto(`/reviews/${reviewID}`);
    await expect(page.getByTestId("review-detail-page")).toBeVisible();

    // 验证「文件」页签能从托管仓库读出 diff。
    await page.getByTestId("review-tab-files").click();
    await expect(
      page.getByTestId("review-file-section-README.md"),
    ).toBeVisible();

    // 回到「概览」提交通过，再点合并。
    await page.getByTestId("review-tab-overview").click();
    await page
      .getByTestId("review-composer")
      .getByTestId("review-approve")
      .click();

    const mergeBtn = page.getByTestId("review-merge");
    await expect(mergeBtn).toBeVisible();
    await mergeBtn.click();

    // 等待合并完成并校验远端托管仓库的 main 分支推进到合并提交。
    await expect(async () => {
      const detailResp = await page.request.get(`/v1/reviews/${reviewID}`);
      const detail = expectSuccessfulEnvelope<{
        review: { status: string; merged_sha: string };
      }>(detailResp, await detailResp.json());
      expect(detail.review.status).toBe("merged");
      expect(detail.review.merged_sha).toBeTruthy();
    }).toPass({ timeout: 20_000 });

    runGit(cloneDir, ["fetch", "origin", "main"], authEnv);
    const mergedContent = runGit(
      cloneDir,
      ["show", "origin/main:README.md"],
      authEnv,
    );
    expect(mergedContent).toContain("merged feature line");
  } finally {
    rmSync(workDir, { recursive: true, force: true });
    await device.revoke();
    account.cleanup();
  }
});

test("机器宿主离线时展示离线原因与重试，概览与既有对话串仍可用，上线后点重试恢复 diff", async ({
  context,
  page,
}) => {
  const account = await seedIsolatedAccount(context, "rev-offline");
  const device = await authorizeDesktopDevice(
    page,
    "rev-offline",
    account.csrfToken,
  );
  const repo = createTempReviewRepo(`feat/offline-${randomUUID().slice(0, 6)}`);
  let machine: Awaited<ReturnType<typeof startFakeMachine>> | null = null;

  try {
    const projectID = uniqueID("proj");
    const reviewID = uniqueID("rev");
    const actID = uniqueID("act");
    const threadID = uniqueID("thrd");
    const commentID = uniqueID("comm");
    const title = `E2E 离线审阅 ${reviewID}`;
    const existingThreadBody = `离线前写下的既有代码评论 (${reviewID})`;
    const now = Date.now();

    // 注意：此时尚未启动 fakemachine，因此该机器在服务端处于离线态。
    await pushSyncItems(page, device.accessToken, [
      {
        kind: "project",
        sync_id: projectID,
        payload: {
          name: `E2E Offline Project ${projectID}`,
          default_device_fingerprint: device.fingerprint,
        },
      },
      {
        kind: "review",
        sync_id: reviewID,
        payload: {
          project_sync_id: projectID,
          title,
          source_branch: repo.sourceBranch,
          base_branch: repo.baseBranch,
          origin_kind: "user",
          reviewers: [{ kind: "user" }],
          host_kind: "machine",
          host_device_fingerprint: device.fingerprint,
          host_path: repo.dir,
          status: "pending",
          round: 1,
          head_sha: repo.headSHA,
          createtime: now,
          updatetime: now,
        },
      },
      {
        kind: "review_activity",
        sync_id: actID,
        payload: {
          review_sync_id: reviewID,
          kind: "created",
          actor_kind: "user",
          at: now,
          round: 1,
          note: "机器离线时的概览内容依然可读。",
          head_sha: repo.headSHA,
          base_sha: repo.baseSHA,
          commits: [{ sha: repo.headSHA, subject: "trim greeting input" }],
        },
      },
      {
        kind: "review_thread",
        sync_id: threadID,
        payload: {
          review_sync_id: reviewID,
          round: 1,
          anchor: "code",
          path: repo.filePath,
          side: "source",
          start_line: 2,
          end_line: 2,
          snippet: "  const clean = name.trim();",
          resolved: false,
          draft: false,
          createtime: now + 1,
          updatetime: now + 1,
        },
      },
      {
        kind: "review_comment",
        sync_id: commentID,
        payload: {
          review_sync_id: reviewID,
          thread_sync_id: threadID,
          actor_kind: "user",
          body: existingThreadBody,
          createtime: now + 2,
        },
      },
    ]);

    await page.goto(`/reviews/${reviewID}`);
    await expect(page.getByTestId("review-overview")).toBeVisible();
    await expect(
      page.getByText("机器离线时的概览内容依然可读。"),
    ).toBeVisible();
    await expect(page.getByText(existingThreadBody)).toBeVisible();

    // 概览在机器离线时仍可发表评论。
    const offlineComment = `离线期间补充的概览评论 (${reviewID})`;
    const composer = page.getByTestId("review-composer");
    await composer.locator("textarea").fill(offlineComment);
    await composer.getByTestId("review-comment").click();
    await expect(page.getByText(offlineComment)).toBeVisible();

    // 切到「文件」页签：展示宿主离线提示、重试按钮，且既有对话串仍可见。
    await page.getByTestId("review-tab-files").click();
    await expect(page.getByTestId("review-host-unavailable")).toBeVisible();
    await expect(page.getByTestId("review-host-retry")).toBeVisible();
    await expect(page.getByText(existingThreadBody)).toBeVisible();

    // 启动假机器上线后点击重试，diff 立即恢复展示。
    machine = await startFakeMachine({
      accessToken: device.accessToken,
      fingerprint: device.fingerprint,
      repoDir: repo.dir,
    });
    await page.getByTestId("review-host-retry").click();
    await expect(
      page.getByTestId(`review-file-section-${repo.filePath}`),
    ).toBeVisible();
  } finally {
    if (machine) await machine.stop();
    repo.cleanup();
    await device.revoke();
    account.cleanup();
  }
});

test("无代码交付物在文件页签写 Markdown 行评、图片标点与 zip 整文件评论，需修改送达假机器并在第 2 轮标为已过时/已移除", async ({
  context,
  page,
}) => {
  const account = await seedIsolatedAccount(context, "rev-deliv");
  const device = await authorizeDesktopDevice(
    page,
    "rev-deliv",
    account.csrfToken,
  );
  // 假机器承载 origin_conversation，用于接收「需修改」投递消息。
  const repo = createTempReviewRepo(`feat/deliv-${randomUUID().slice(0, 6)}`);
  const machine = await startFakeMachine({
    accessToken: device.accessToken,
    fingerprint: device.fingerprint,
    repoDir: repo.dir,
  });

  try {
    const projectID = uniqueID("proj");
    const agentID = uniqueID("agent");
    const reviewID = uniqueID("rev");
    const act1ID = uniqueID("act1");
    const act2ID = uniqueID("act2");
    const convID = randomUUID();
    const title = `E2E 交付物评论 ${reviewID}`;
    const now = Date.now();

    const mdLine2V1 = "旧方案第二行：直接轮询数据库。";
    const mdV1Bytes = Buffer.from(
      ["# 交付说明", mdLine2V1, "第三行保持不变。", ""].join("\n"),
      "utf8",
    );
    const mdV2Bytes = Buffer.from(
      [
        "# 交付说明",
        "新方案第二行：改为事件驱动推送。",
        "第三行保持不变。",
        "",
      ].join("\n"),
      "utf8",
    );

    // 第 1 轮交付物先经真实 /v1/attachments/:sha256 上传字节，再写入同步对象。
    const [mdV1, pngV1, zipV1] = await Promise.all([
      uploadAttachmentBytes(page, device.accessToken, mdV1Bytes),
      uploadAttachmentBytes(page, device.accessToken, SAMPLE_PNG_BYTES),
      uploadAttachmentBytes(page, device.accessToken, SAMPLE_ZIP_BYTES),
    ]);

    const mdAttV1 = {
      sha256: mdV1.sha256,
      name: "report.md",
      mime: "text/markdown",
      size: mdV1.size,
    };
    const pngAttV1 = {
      sha256: pngV1.sha256,
      name: "shot.png",
      mime: "image/png",
      size: pngV1.size,
      width: 1,
      height: 1,
    };
    const zipAttV1 = {
      sha256: zipV1.sha256,
      name: "archive.zip",
      mime: "application/zip",
      size: zipV1.size,
    };

    await registerSavedSession(
      page,
      device.accessToken,
      device.fingerprint,
      convID,
    );
    await pushSyncItems(page, device.accessToken, [
      {
        kind: "project",
        sync_id: projectID,
        payload: {
          name: `E2E Deliverable Project ${projectID}`,
          default_device_fingerprint: device.fingerprint,
        },
      },
      {
        kind: "agent",
        sync_id: agentID,
        payload: {
          name: "E2E Writer",
          memory_enabled: false,
          engine: { exec_constraint: { mode: "none" } },
        },
      },
      {
        kind: "review",
        sync_id: reviewID,
        payload: {
          project_sync_id: projectID,
          title,
          origin_kind: "session",
          origin_agent_sync_id: agentID,
          origin_conversation: convID,
          origin_title: "整理交付报告",
          origin_device_fingerprint: device.fingerprint,
          reviewers: [{ kind: "user" }],
          status: "pending",
          round: 1,
          createtime: now,
          updatetime: now,
        },
      },
      {
        kind: "review_activity",
        sync_id: act1ID,
        payload: {
          review_sync_id: reviewID,
          kind: "created",
          actor_kind: "agent",
          actor_agent_sync_id: agentID,
          at: now,
          round: 1,
          note: "第一轮交付文档、截图与归档包。",
          attachments: [mdAttV1, pngAttV1, zipAttV1],
        },
      },
    ]);

    await page.goto(`/reviews/${reviewID}`);
    await expect(page.getByTestId("review-detail-page")).toBeVisible();
    await page.getByTestId("review-tab-files").click();
    await expect(page.getByTestId("review-files")).toBeVisible();

    // 1. Markdown 卡片切到源码视图，对第 2 行写行评论。
    const mdCard = page.locator('[data-deliverable-kind="markdown"]');
    await expect(mdCard).toBeVisible();
    await mdCard.locator('[data-testid^="doc-view-source-"]').click();
    const mdLine2 = mdCard.locator('[data-column-number="2"]').first();
    await expect(mdLine2).toBeVisible();
    await mdLine2.click();

    const mdComment = `Markdown 第 2 行请改用推送方案 (${reviewID})`;
    const mdEditor = mdCard.getByTestId("review-comment-editor");
    await expect(mdEditor).toBeVisible();
    await mdEditor.locator("textarea").fill(mdComment);
    await mdEditor.getByTestId("comment-editor-submit").click();
    await expect(mdCard.getByText(mdComment)).toBeVisible();

    // 2. PNG 卡片上标点评论。
    const imgCard = page.locator('[data-deliverable-kind="image"]');
    await expect(imgCard).toBeVisible();
    const canvas = imgCard.getByTestId("image-pin-canvas");
    await expect(canvas).toBeVisible();
    await canvas.click();

    const pinComment = `截图此处对比度偏低 (${reviewID})`;
    const imgEditor = imgCard.getByTestId("review-comment-editor");
    await expect(imgEditor).toBeVisible();
    await imgEditor.locator("textarea").fill(pinComment);
    await imgEditor.getByTestId("comment-editor-submit").click();
    await expect(imgCard.getByText(pinComment)).toBeVisible();

    // 3. zip 卡片写整文件评论。
    const zipCard = page.locator('[data-deliverable-kind="file"]');
    await expect(zipCard).toBeVisible();
    await zipCard.getByTestId("deliverable-file-comment-btn").click();

    const zipComment = `归档包请附带校验清单 (${reviewID})`;
    const zipEditor = zipCard.getByTestId("review-comment-editor");
    await expect(zipEditor).toBeVisible();
    await zipEditor.locator("textarea").fill(zipComment);
    await zipEditor.getByTestId("comment-editor-submit").click();
    await expect(zipCard.getByText(zipComment)).toBeVisible();

    // 4. 在文件页签提交「需修改」，校验假机器收到的消息包含文件名、行号、Markdown 原行摘录与三条评论。
    await page.getByTestId("review-submit-open").click();
    const form = page.getByTestId("submit-form");
    await expect(form).toBeVisible();
    await form.locator("textarea").fill(`请按三条交付物意见修改 (${reviewID})`);
    await form.getByTestId("review-request-changes").click();

    await expect(async () => {
      const msgs = await machine.messages();
      const hit = msgs.find((m) => m.conversation_id === convID);
      expect(hit).toBeDefined();
      const text = hit!.text;
      expect(text).toContain("report.md:2");
      expect(text).toContain("shot.png");
      expect(text).toContain("archive.zip");
      expect(text).toContain(mdLine2V1);
      expect(text).toContain(mdComment);
      expect(text).toContain(pinComment);
      expect(text).toContain(zipComment);
    }).toPass({ timeout: 20_000 });

    // 5. 推送第 2 轮：新 Markdown（第 2 行已改）、新 PNG、zip 移除。
    const [mdV2, pngV2] = await Promise.all([
      uploadAttachmentBytes(page, device.accessToken, mdV2Bytes),
      uploadAttachmentBytes(page, device.accessToken, SAMPLE_PNG_V2_BYTES),
    ]);
    const mdAttV2 = {
      sha256: mdV2.sha256,
      name: "report.md",
      mime: "text/markdown",
      size: mdV2.size,
    };
    const pngAttV2 = {
      sha256: pngV2.sha256,
      name: "shot.png",
      mime: "image/png",
      size: pngV2.size,
      width: 1,
      height: 1,
    };

    const currentReviewVersion = await pullSyncItemVersion(
      page,
      device.accessToken,
      "review",
      reviewID,
    );
    const now2 = Date.now();
    await pushSyncItems(page, device.accessToken, [
      {
        kind: "review",
        sync_id: reviewID,
        base_version: currentReviewVersion,
        updated_at: now2,
        payload: {
          project_sync_id: projectID,
          title,
          origin_kind: "session",
          origin_agent_sync_id: agentID,
          origin_conversation: convID,
          origin_title: "整理交付报告",
          origin_device_fingerprint: device.fingerprint,
          reviewers: [{ kind: "user" }],
          status: "pending",
          round: 2,
          createtime: now,
          updatetime: now2,
        },
      },
      {
        kind: "review_activity",
        sync_id: act2ID,
        updated_at: now2,
        payload: {
          review_sync_id: reviewID,
          kind: "pushed",
          actor_kind: "agent",
          actor_agent_sync_id: agentID,
          at: now2,
          round: 2,
          note: "第二轮已更新文档与截图，并移除旧归档包。",
          attachments: [mdAttV2, pngAttV2],
        },
      },
    ]);

    // 6. 打开概览：三条评论在概览里仍然完整可读。
    await page.goto(`/reviews/${reviewID}`);
    await expect(page.getByTestId("review-overview")).toBeVisible();
    await expect(page.getByText(mdComment)).toBeVisible();
    await expect(page.getByText(pinComment)).toBeVisible();
    await expect(page.getByText(zipComment)).toBeVisible();

    // 7. 切到文件页签：核对已过时 / 原行摘录 / 新图无标点 + 点击旧轮并排对比 / zip 已移除。
    await page.getByTestId("review-tab-files").click();
    await expect(page.getByTestId("review-files")).toBeVisible();

    // Markdown 行评论标为「已过时」且显示第 1 轮原始行内容。
    const mdCardR2 = page.locator('[data-deliverable-kind="markdown"]');
    await mdCardR2.locator('[data-testid^="doc-view-source-"]').click();
    const mdThreadR2 = mdCardR2
      .getByTestId("review-thread")
      .filter({ hasText: mdComment });
    await expect(mdThreadR2).toBeVisible();
    await expect(mdThreadR2).toContainText(/已过时|Outdated/i);
    await expect(
      mdThreadR2.getByTestId("thread-outdated-snippet"),
    ).toContainText(mdLine2V1);

    // PNG 新图上没有标点，标点在讨论列表里标为「已过时」；点旧轮按钮后左右并排展示且标点落在旧图。
    const imgCardR2 = page.locator('[data-deliverable-kind="image"]');
    await expect(
      imgCardR2.getByTestId("image-pin-canvas").getByTestId("image-pin"),
    ).toHaveCount(0);
    const pinThreadR2 = imgCardR2
      .getByTestId("review-thread")
      .filter({ hasText: pinComment });
    await expect(pinThreadR2).toBeVisible();
    await expect(pinThreadR2).toContainText(/已过时|Outdated/i);
    await pinThreadR2.getByTestId("image-pin-old-round-btn").click();

    const compare = imgCardR2.getByTestId("image-compare");
    await expect(compare).toBeVisible();
    await expect(
      compare.getByTestId("image-compare-prev").getByTestId("image-pin"),
    ).toHaveCount(1);
    await expect(
      compare.getByTestId("image-compare-curr").getByTestId("image-pin"),
    ).toHaveCount(0);

    // zip 已被移除，其整文件评论标为「已移除」。
    const zipCardR2 = page.locator('[data-deliverable-kind="file"]');
    const zipThreadR2 = zipCardR2
      .getByTestId("review-thread")
      .filter({ hasText: zipComment });
    await expect(zipThreadR2).toBeVisible();
    await expect(zipThreadR2).toContainText(/已移除|Removed/i);
  } finally {
    await machine.stop();
    repo.cleanup();
    await device.revoke();
    account.cleanup();
  }
});

test("@mobile 手机端审阅列表与详情展示底部提交栏与文件树抽屉", async ({
  context,
  page,
}) => {
  const account = await seedIsolatedAccount(context, "rev-mobile");
  const device = await authorizeDesktopDevice(
    page,
    "rev-mobile",
    account.csrfToken,
  );
  const repo = createTempReviewRepo(`feat/mobile-${randomUUID().slice(0, 6)}`);
  const machine = await startFakeMachine({
    accessToken: device.accessToken,
    fingerprint: device.fingerprint,
    repoDir: repo.dir,
  });

  try {
    const projectID = uniqueID("proj");
    const reviewID = uniqueID("rev");
    const actID = uniqueID("act");
    const title = `E2E 手机审阅 ${reviewID}`;
    const now = Date.now();

    await pushSyncItems(page, device.accessToken, [
      {
        kind: "project",
        sync_id: projectID,
        payload: {
          name: `E2E Mobile Project ${projectID}`,
          default_device_fingerprint: device.fingerprint,
        },
      },
      {
        kind: "review",
        sync_id: reviewID,
        payload: {
          project_sync_id: projectID,
          title,
          source_branch: repo.sourceBranch,
          base_branch: repo.baseBranch,
          origin_kind: "user",
          reviewers: [{ kind: "user" }],
          host_kind: "machine",
          host_device_fingerprint: device.fingerprint,
          host_path: repo.dir,
          status: "pending",
          round: 1,
          head_sha: repo.headSHA,
          createtime: now,
          updatetime: now,
        },
      },
      {
        kind: "review_activity",
        sync_id: actID,
        payload: {
          review_sync_id: reviewID,
          kind: "created",
          actor_kind: "user",
          at: now,
          round: 1,
          note: "手机端窄屏布局验证。",
          head_sha: repo.headSHA,
          base_sha: repo.baseSHA,
          commits: [{ sha: repo.headSHA, subject: "trim greeting input" }],
        },
      },
    ]);

    await page.goto("/reviews");
    await expect(page.getByTestId("reviews-mobile-header")).toBeVisible();
    await expect(page.getByTestId("review-list-page")).toBeVisible();
    expect(await horizontalOverflow(page)).toBeLessThanOrEqual(0);

    const row = page.getByTestId("review-row").filter({ hasText: title });
    await expect(row).toBeVisible();
    await row.click();

    await expect(page).toHaveURL(new RegExp(`/reviews/${reviewID}`));
    await expect(page.getByTestId("review-detail-page")).toBeVisible();

    // 切到「文件」页签，验证手机端底部提交栏与文件树抽屉。
    await page.getByTestId("review-tab-files").click();
    await expect(
      page.getByTestId(`review-file-section-${repo.filePath}`),
    ).toBeVisible();
    await expect(page.getByTestId("review-action-bar")).toBeVisible();

    // 打开文件树抽屉并验证其中列出变更文件。
    await page.getByRole("button", { name: /文件树|File tree/i }).click();
    const drawer = page.getByTestId("review-tree-drawer");
    await expect(drawer).toBeVisible();
    await expect(drawer.getByTestId("review-file-row")).toContainText(
      "greet.ts",
    );
  } finally {
    await machine.stop();
    repo.cleanup();
    await device.revoke();
    account.cleanup();
  }
});

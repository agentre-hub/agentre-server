/**
 * 自动化页宿主那一半的**纯翻译层**（规格 2026-12-10-automation「网页端差异」）。
 *
 * 线上说的是同步标识与 snake_case，共享呈现件说的是 `AutomationDraft` / `AutomationView`；
 * 两者之间的换算、以及「这次请求到底提到了哪些键」全在这里。没有一行 React：指针语义
 * （只发用户改过的键）、密钥值不出网页、拒绝码落到哪个字段，都靠这一个文件说得清。
 */
import { describe, expect, it, vi } from "vitest";

import { AUTOMATION_CODES } from "@/lib/errorCodes";
import { ApiError } from "@/lib/api";
import { createSyncIdRegistry } from "@/lib/boardWire";
import {
  automationToDraft,
  automationToView,
  createEmptyDraft,
  draftsEqual,
  draftToFields,
  draftToPreviewView,
  execDeviceOptions,
  isCronExpression,
  isRunInFlight,
  mapAutomationSaveError,
  runToView,
  type AutomationItem,
  type AutomationRunReport,
} from "@/lib/automations";

/** GET /v1/workspace/automations 的一行（与黄金样本同形）。 */
function item(over: Partial<AutomationItem> = {}): AutomationItem {
  return {
    sync_id: "auto-1",
    name: "review",
    enabled: true,
    execution_device_fingerprint: "fp-desktop-01",
    schedule_enabled: true,
    schedule_cron: "0 9 * * 1-5",
    schedule_timezone: "Asia/Shanghai",
    webhook_enabled: true,
    source_enabled: true,
    source_interpreter: "bash",
    source_interpreter_path: "",
    source_script: "echo hi",
    source_env: [
      { key: "BRANCH", value: "main", secret: false },
      { key: "TOKEN", secret: true },
    ],
    project_sync_id: "proj-web",
    agent_sync_id: "agent-alice",
    session_device_fingerprint: "",
    llm_provider_key: "anthropic",
    llm_model_key: "claude-x",
    permission_mode: "",
    prompt: "review {{items}}",
    ...over,
  };
}

function draftOf(over: Partial<AutomationItem> = {}) {
  const ids = createSyncIdRegistry();
  const wire = item(over);
  return { ids, wire, draft: automationToDraft(wire, ids) };
}

/**
 * 把「本机时区」钉成固定值：默认值来自运行环境，CI 跑在 UTC、开发机在 +08:00，
 * 直接断言「Asia/Shanghai」等于把断言绑在机器上。用完必须 restore。
 */
function stubRuntimeZone(zone: string) {
  const real = Intl.DateTimeFormat().resolvedOptions();
  return vi
    .spyOn(Intl.DateTimeFormat.prototype, "resolvedOptions")
    .mockReturnValue({ ...real, timeZone: zone });
}

describe("线上定义 → 编辑器草稿", () => {
  it("同步标识换成这页的代号，模型目标拼成「供应商/模型」", () => {
    const { ids, draft } = draftOf();
    expect(draft.name).toBe("review");
    expect(draft.execDeviceFingerprint).toBe("fp-desktop-01");
    expect(draft.schedule).toEqual({
      enabled: true,
      cron: "0 9 * * 1-5",
      timezone: "Asia/Shanghai",
    });
    expect(draft.webhookEnabled).toBe(true);
    expect(draft.projectId).toBe(ids.idOf("proj-web"));
    expect(draft.agentId).toBe(ids.idOf("agent-alice"));
    expect(draft.engineProfileId).toBeNull();
    expect(draft.deviceFingerprint).toBe("");
    expect(draft.modelTarget).toBe("anthropic/claude-x");
    expect(draft.prompt).toBe("review {{items}}");
  });

  it("数据源的内容与「开没开」是两件事：关掉之后脚本与解释器都还在", () => {
    const off = draftOf({ source_enabled: false });
    expect(off.draft.source).toEqual({
      enabled: false,
      interpreter: "bash",
      commandPath: "",
      script: "echo hi",
      env: [
        { key: "BRANCH", value: "main", secret: false },
        { key: "TOKEN", value: "", secret: true },
      ],
    });

    // 从来没有过数据源的定义：草稿里就是 null（共享件据此不画脚本区）。
    expect(
      draftOf({
        source_enabled: false,
        source_interpreter: "",
        source_script: "",
        source_env: [],
      }).draft.source,
    ).toBeNull();

    const { draft } = draftOf();
    expect(draft.source).toEqual({
      enabled: true,
      interpreter: "bash",
      commandPath: "",
      script: "echo hi",
      env: [
        { key: "BRANCH", value: "main", secret: false },
        // 密钥行在 server 上只有键与标记：网页端既看不到值，也不冒充「缺值」。
        { key: "TOKEN", value: "", secret: true },
      ],
    });
  });

  it("空引用落成 null / 空串，时区缺失退回本机时区", () => {
    const zone = stubRuntimeZone("Europe/Berlin");
    try {
      const { draft } = draftOf({
        project_sync_id: "",
        agent_sync_id: "",
        schedule_timezone: "",
        llm_provider_key: "",
        llm_model_key: "",
      });
      expect(draft.projectId).toBeNull();
      expect(draft.agentId).toBeNull();
      // 线上没给时区：草稿用的是这台机器/这个浏览器所在的时区，而不是某个写死的值。
      expect(draft.schedule.timezone).toBe("Europe/Berlin");
      expect(draft.modelTarget).toBe("");
    } finally {
      zone.mockRestore();
    }
  });

  it("线上给了时区就照着线上，不去读本机时区", () => {
    const zone = stubRuntimeZone("Europe/Berlin");
    try {
      expect(draftOf().draft.schedule.timezone).toBe("Asia/Shanghai");
    } finally {
      zone.mockRestore();
    }
  });
});

describe("保存请求只提到用户改过的键（指针语义）", () => {
  it("只改提示词时，定时、触发与引用一个键都不发", () => {
    const { ids, wire, draft } = draftOf();
    const fields = draftToFields(
      { ...draft, prompt: "new prompt" },
      draft,
      ids,
    );
    expect(Object.keys(fields)).toEqual(["prompt"]);
    expect(fields.prompt).toBe("new prompt");
    // 没动过的旧引用不该出现在请求里：服务端只校验这次提到的键。
    expect(wire.agent_sync_id).toBe("agent-alice");
  });

  it("新建没有基线：定义的那一组键全部发出", () => {
    const ids = createSyncIdRegistry();
    const draft = createEmptyDraft({
      defaultAgentId: ids.idOf("agent-alice"),
      defaultExecDeviceFingerprint: "fp-desktop-01",
    });
    const fields = draftToFields(draft, null, ids);
    expect(fields.name).toBe("");
    expect(fields.execution_device_fingerprint).toBe("fp-desktop-01");
    expect(fields.agent_sync_id).toBe("agent-alice");
    expect(fields.source_enabled).toBe(false);
    expect(fields.webhook_enabled).toBe(false);
    expect(fields.schedule_cron).toBe(draft.schedule.cron);
  });

  it("清空一个引用：空串要发出去（省略与清空是两件事）", () => {
    const { ids, draft } = draftOf();
    const fields = draftToFields(
      { ...draft, projectId: null, agentId: null },
      draft,
      ids,
    );
    expect(fields.project_sync_id).toBe("");
    expect(fields.agent_sync_id).toBe("");
  });

  it("密钥环境变量只发键与标记，值永远不出网页", () => {
    const { ids, draft } = draftOf();
    const env = [
      { key: "BRANCH", value: "main", secret: false },
      { key: "TOKEN", value: "", secret: true },
      { key: "NEW_TOKEN", value: "typed-but-secret", secret: true },
    ];
    const fields = draftToFields(
      { ...draft, source: { ...draft.source!, env } },
      draft,
      ids,
    );
    expect(fields.source_env).toEqual([
      { key: "BRANCH", value: "main", secret: false },
      { key: "TOKEN", secret: true },
      { key: "NEW_TOKEN", secret: true },
    ]);
  });

  it("关掉数据源只发开关：脚本、解释器、路径与环境变量一个字都不发", () => {
    const { ids, draft } = draftOf();
    const fields = draftToFields(
      { ...draft, source: { ...draft.source!, enabled: false } },
      draft,
      ids,
    );
    expect(fields).toEqual({ source_enabled: false });
  });

  it("关掉再打开、内容没动过：同样只发开关", () => {
    const { ids, draft } = draftOf({ source_enabled: false });
    const fields = draftToFields(
      { ...draft, source: { ...draft.source!, enabled: true } },
      draft,
      ids,
    );
    expect(fields).toEqual({ source_enabled: true });
  });

  it("从没有数据源到开启：整组键一起发（新建一份脚本）", () => {
    const { ids, draft } = draftOf({
      source_enabled: false,
      source_interpreter: "",
      source_script: "",
      source_env: [],
    });
    expect(draft.source).toBeNull();
    const fields = draftToFields(
      {
        ...draft,
        source: {
          enabled: true,
          interpreter: "bash",
          commandPath: "",
          script: "echo hi",
          env: [],
        },
      },
      draft,
      ids,
    );
    expect(fields).toEqual({
      source_enabled: true,
      source_interpreter: "bash",
      source_interpreter_path: "",
      source_script: "echo hi",
      source_env: [],
    });
  });
});

describe("脏态判定", () => {
  it("逐字段相等才算没改", () => {
    const { draft } = draftOf();
    expect(draftsEqual(draft, { ...draft })).toBe(true);
    expect(draftsEqual(draft, { ...draft, prompt: "x" })).toBe(false);
    expect(
      draftsEqual(draft, {
        ...draft,
        schedule: { ...draft.schedule, cron: "0 10 * * *" },
      }),
    ).toBe(false);
    expect(
      draftsEqual(draft, {
        ...draft,
        source: { ...draft.source!, script: "echo bye" },
      }),
    ).toBe(false);
    expect(
      draftsEqual(draft, {
        ...draft,
        source: {
          ...draft.source!,
          env: [{ key: "TOKEN", value: "", secret: false }],
        },
      }),
    ).toBe(false);
    expect(draftsEqual(draft, { ...draft, webhookEnabled: false })).toBe(false);
    // 只是把数据源关掉、内容一字未改：也是未保存的修改。
    expect(
      draftsEqual(draft, {
        ...draft,
        source: { ...draft.source!, enabled: false },
      }),
    ).toBe(false);
  });
});

describe("保存被拒 → 字段", () => {
  const FIELDS: Record<number, string> = {
    31704: "name",
    31705: "name",
    31706: "agent",
    31707: "agent",
    31708: "prompt",
    31709: "execDevice",
    31710: "execDevice",
    31711: "cron",
    31712: "timezone",
    31713: "interpreter",
    31714: "script",
    31715: "env",
    31716: "env",
    31717: "form",
    31718: "form",
    31719: "form",
    31720: "form",
    31721: "form",
  };

  it.each(Object.entries(FIELDS))(
    "码 %s 落到 %s，带服务端那句话",
    (code, field) => {
      const errors = mapAutomationSaveError(
        new ApiError(Number(code), "服务端说：名称已被占用", 422),
      );
      expect(errors[field as keyof typeof errors]).toBe(
        "服务端说：名称已被占用",
      );
      expect(Object.keys(errors)).toEqual([field]);
    },
  );

  it("认不出的失败落到页面级提示，绝不吞掉", () => {
    expect(mapAutomationSaveError(new ApiError(30000, "boom", 500))).toEqual({
      form: "boom",
    });
    expect(mapAutomationSaveError(new Error("network down"))).toEqual({
      form: "network down",
    });
  });

  it("码表覆盖 server 那一段的全部拒绝码（31704–31721 一个不漏）", () => {
    const declared = Object.values(AUTOMATION_CODES).filter(
      (code) => code >= 31704 && code <= 31721,
    );
    expect(declared).toHaveLength(18);
    for (const code of declared) {
      const errors = mapAutomationSaveError(new ApiError(code, "x", 422));
      expect(Object.keys(errors), `码 ${code} 没有落点`).toHaveLength(1);
    }
  });
});

describe("运行记录映射", () => {
  function run(over: Partial<AutomationRunReport> = {}): AutomationRunReport {
    return {
      run_uid: "run-1",
      revision: 2,
      automation_sync_id: "auto-1",
      status: "completed",
      trigger: "webhook",
      fired_at: 1_700_000_000_000,
      started_at: 1_700_000_001_000,
      finished_at: 1_700_000_008_000,
      duration_ms: 7_000,
      item_count: 1,
      items: [{ title: "PR #41", dedupe_key: "gh-41" }],
      prompt: "review these",
      reason: "",
      conversation_id: "conv-1",
      session_title: "review · 12-14",
      session_device_fingerprint: "fp-desktop-02",
      session_device_name: "nuc",
      ...over,
    };
  }

  it("会话有对话标识就可打开；条目、提示词与原因原样摊开", () => {
    const view = runToView(run());
    expect(view.id).toBe("run-1");
    expect(view.status).toBe("completed");
    expect(view.trigger).toBe("webhook");
    expect(view.itemCount).toBe(1);
    expect(view.items).toEqual([{ title: "PR #41", dedupeKey: "gh-41" }]);
    expect(view.session).toEqual({
      title: "review · 12-14",
      deviceName: "nuc",
      openable: true,
    });
  });

  it("没有会话就没有会话那一块；只有设备、没有对话标识时打不开", () => {
    expect(runToView(run({ conversation_id: "" })).session).toBeNull();
    expect(
      runToView(run({ conversation_id: "conv-1", session_title: "" })).session,
    ).toEqual({ title: "", deviceName: "nuc", openable: true });
    expect(
      runToView(run({ conversation_id: "", session_device_name: "" })).session,
    ).toBeNull();
  });

  it("认不出的状态与来源各自兜底成出错 / 手动，不把词表漂移画成空白", () => {
    expect(runToView(run({ status: "exploded" })).status).toBe("failed");
    expect(runToView(run({ trigger: "cron" })).trigger).toBe("manual");
  });

  it("未收尾的三种状态才值得轮询", () => {
    expect(isRunInFlight("queued")).toBe(true);
    expect(isRunInFlight("running")).toBe(true);
    expect(isRunInFlight("waiting")).toBe(true);
    expect(isRunInFlight("completed")).toBe(false);
    expect(isRunInFlight("expired")).toBe(false);
  });
});

const NOW = Date.parse("2026-12-22T00:59:00Z");

describe("列表与头部的视图", () => {
  it("最近一次运行按同步标识并进列表项", () => {
    const ids = createSyncIdRegistry();
    const agents = new Map([
      [
        "agent-alice",
        { name: "Alice", color: "agent-3", iconKey: "bot", avatarDataUrl: "" },
      ],
    ]);
    const view = automationToView(item(), {
      ids,
      now: NOW,
      agentBySyncId: agents,
      lastRun: { status: "running", fired_at: 1_700_000_000_000 },
    });
    expect(view.id).toBe("auto-1");
    expect(view.agent).toEqual({
      id: "agent-alice",
      name: "Alice",
      color: "agent-3",
      iconKey: "bot",
      avatarDataUrl: "",
    });
    expect(view.lastRun).toEqual({
      status: "running",
      at: 1_700_000_000_000,
    });
    expect(view.source).toEqual({
      enabled: true,
      interpreter: "bash",
      lastCheckedAt: 0,
    });
    // 工作日 9:00（上海）：周二 08:59 起算就是一分钟后。
    expect(view.schedule.nextRunAt).toBe(Date.parse("2026-12-22T01:00:00Z"));
    // 没传设备清单 = 还不知道有哪些桌面端：不说设备的事，而不是说「名字为空」。
    expect(view.execDevice).toBeNull();
  });

  it("设备清单没读到就说不知道，读到了却没有那台才是已移除", () => {
    const ids = createSyncIdRegistry();
    expect(
      automationToView(item(), { ids, now: NOW, execDevices: null }).execDevice,
    ).toBeNull();

    const removed = automationToView(item(), {
      ids,
      now: NOW,
      execDevices: [
        {
          fingerprint: "fp-other",
          name: "Mac Studio",
          online: true,
          isCurrent: false,
        },
      ],
    });
    expect(removed.execDevice).toEqual({
      fingerprint: "fp-desktop-01",
      name: "",
      online: false,
      isCurrent: false,
    });

    const present = automationToView(item(), {
      ids,
      now: NOW,
      execDevices: [
        {
          fingerprint: "fp-desktop-01",
          name: "Mac mini",
          online: true,
          isCurrent: true,
        },
      ],
    });
    expect(present.execDevice).toEqual({
      fingerprint: "fp-desktop-01",
      name: "Mac mini",
      online: true,
      isCurrent: true,
    });
  });
});

describe("cron 即时校验（权威校验在 server）", () => {
  it.each([
    "0 9 * * 1-5",
    "*/5 * * * *",
    "0 0 1,15 * *",
    "30 8 * * mon-fri",
    "0 9 * jan-mar *",
    "15 3 ? * ?",
  ])("%s 看起来成立", (expr) => {
    expect(isCronExpression(expr)).toBe(true);
  });

  it.each([
    "",
    "0 9 * *",
    "0 9 * * 1-5 extra",
    "60 * * * *",
    "* 24 * * *",
    "* * 0 * *",
    "* * * 13 *",
    "* * * * 8",
    // 执行端的 robfig/cron 周只认 0–6、区间不能倒写：这里放行，保存就会被拒。
    "0 9 * * 7",
    "0 9 * * 1-7",
    "0 9 * * 5-1",
    "*/0 * * * *",
    "0 9 * * 1-",
    "0 9 * * L",
  ])("%s 被判无效", (expr) => {
    expect(isCronExpression(expr)).toBe(false);
  });
});

describe("新建草稿的预览视图", () => {
  it("数据源那一格按 enabled 说，不看草稿里有没有脚本", () => {
    const ids = createSyncIdRegistry();
    const draft = {
      ...createEmptyDraft({ defaultAgentId: null }),
      source: {
        enabled: false,
        interpreter: "bash",
        commandPath: "",
        script: "echo hi",
        env: [],
      },
    };
    expect(draftToPreviewView(draft, { ids, now: NOW }).source).toEqual({
      enabled: false,
    });
    expect(
      draftToPreviewView(
        { ...draft, source: { ...draft.source, enabled: true } },
        { ids, now: NOW },
      ).source,
    ).toEqual({ enabled: true, interpreter: "bash" });
  });

  it("清单里找不到草稿的执行设备：显示为已移除，不能退化成这台设备", () => {
    const ids = createSyncIdRegistry();
    const draft = {
      ...createEmptyDraft({ defaultAgentId: null }),
      execDeviceFingerprint: "fp-gone",
    };
    const current = {
      fingerprint: "fp-this",
      name: "MacBook",
      online: true,
      isCurrent: true,
    };

    expect(
      draftToPreviewView(draft, { ids, now: NOW, execDevices: [current] })
        .execDevice,
    ).toEqual({
      fingerprint: "fp-gone",
      name: "",
      online: false,
      isCurrent: false,
    });
    expect(
      draftToPreviewView(draft, { ids, now: NOW, execDevices: null })
        .execDevice,
    ).toBeNull();
  });
});

describe("执行设备候选", () => {
  it("只列账号里的桌面端，带在线态与账号显示名", () => {
    const options = execDeviceOptions([
      {
        id: 1,
        name: "mac-mini",
        display_name: "书房那台",
        kind: "desktop",
        platform: "darwin",
        version: "1.0.0",
        fingerprint: "fp-1",
        last_seen_at: 0,
        status: 1,
        online: true,
        is_this_device: false,
        protocol_mismatch: false,
        daemon_commit: "",
        daemon_build_known: false,
      },
      {
        id: 2,
        name: "builder",
        display_name: "",
        kind: "agentred",
        platform: "linux",
        version: "1.0.0",
        fingerprint: "fp-2",
        last_seen_at: 0,
        status: 1,
        online: true,
        is_this_device: false,
        protocol_mismatch: false,
        daemon_commit: "",
        daemon_build_known: false,
      },
      {
        id: 3,
        name: "old-mac",
        display_name: "",
        kind: "desktop",
        platform: "darwin",
        version: "1.0.0",
        fingerprint: "fp-3",
        last_seen_at: 0,
        status: 1,
        online: false,
        is_this_device: false,
        protocol_mismatch: false,
        daemon_commit: "",
        daemon_build_known: false,
      },
    ]);
    expect(options).toEqual([
      {
        fingerprint: "fp-1",
        name: "书房那台",
        online: true,
        isCurrent: false,
      },
      {
        fingerprint: "fp-3",
        name: "old-mac",
        online: false,
        isCurrent: false,
      },
    ]);
  });
});

/**
 * 失败分类（规格 2026-11-05-ux-polish W5）。
 *
 * 一次失败给用户的是三样东西：一句说得出事实的话、一个对的出口、以及一份只进剪贴板
 * 的原文。这里钉的是「认的是结构化信号」——ApiError 的码 / 状态、RelayError 的 wire 码、
 * 派发那两个错误类——只在没有结构化信号的地方（浏览器的 fetch TypeError）才看 message。
 */
import {
  ErrCodeEngineProfileUnavailable,
  ErrCodeMethodNotFound,
  ErrCodeProtocolVersion,
  ErrCodeUnauthorized,
  ErrCodeUnsupported,
} from "@agentre-hub/agentre-wire";
import { afterEach, describe, expect, it, vi } from "vitest";

import i18n from "@/i18n";
import { ApiError, ApiTimeoutError, ApiUnavailableError } from "@/lib/api";
import { describeFailure } from "@/lib/describeFailure";
import { DispatchConnectionError, DispatchRunError } from "@/lib/dispatch";
import { RelayError } from "@/lib/relayClient";
import { syncVersionsDetails } from "./helpers/sync-versions";

const zh = i18n.getFixedT("zh-CN");
const en = i18n.getFixedT("en");

const zhCtx = { t: zh, what: "看板没取回来", machine: "build-box-01" };
const enCtx = {
  t: en,
  what: "Couldn't load the board",
  machine: "build-box-01",
};

afterEach(() => {
  vi.unstubAllGlobals();
});

/** 可见的那一句里不许出现原文的任何一段。 */
function expectNoRaw(message: string, raw: string) {
  expect(message).not.toContain(raw);
}

describe("describeFailure · 离线 / 断网", () => {
  it("浏览器自己的 fetch 失败：网络好像断了，给重试", () => {
    const f = describeFailure(new TypeError("Failed to fetch"), zhCtx);
    expect(f.category).toBe("offline");
    expect(f.exit).toBe("retry");
    expect(f.message).toBe("看板没取回来，网络好像断了。");
    expect(f.diagnostic).toContain("Failed to fetch");
  });

  it("REST 请求 15 秒超时：与断网同一种呈现，给重试", () => {
    const f = describeFailure(new ApiTimeoutError("/v1/x", 15000), zhCtx);
    expect(f.category).toBe("offline");
    expect(f.exit).toBe("retry");
    expect(f.message).toBe("看板没取回来，网络好像断了。");
  });

  it("浏览器报离线时，哪怕错误本身说不清，也是断网", () => {
    vi.stubGlobal("navigator", { ...navigator, onLine: false });
    const f = describeFailure(new Error("whatever"), zhCtx);
    expect(f.category).toBe("offline");
    expect(f.exit).toBe("retry");
  });

  it("代码缺陷的 TypeError 不是断网", () => {
    const f = describeFailure(
      new TypeError("Cannot read properties of undefined (reading 'x')"),
      zhCtx,
    );
    expect(f.category).toBe("unknown");
  });

  it("中继自己造的 -1（连接未就绪 / 断线 / 超时）：连不到那台机器", () => {
    const f = describeFailure(new RelayError(-1, "relay: 连接未就绪"), zhCtx);
    expect(f.category).toBe("offline");
    expect(f.exit).toBe("retry");
    expect(f.message).toContain("build-box-01");
    expectNoRaw(f.message, "relay: 连接未就绪");
  });

  it("派发连不上（DispatchConnectionError）同属离线，不论原因说了什么", () => {
    const f = describeFailure(
      new DispatchConnectionError(new Error("dial tcp: i/o timeout")),
      zhCtx,
    );
    expect(f.category).toBe("offline");
    expect(f.exit).toBe("retry");
    expect(f.diagnostic).toContain("dial tcp: i/o timeout");
  });

  it("服务端说那台设备离线（业务码 RelayDaemonOffline）", () => {
    const f = describeFailure(new ApiError(30401, "设备离线", 409), zhCtx);
    expect(f.category).toBe("offline");
    expect(f.exit).toBe("retry");
    expectNoRaw(f.message, "设备离线");
  });
});

describe("describeFailure · 服务暂时不可用（G2）", () => {
  it("非 JSON 响应：说服务暂时不可用并带状态码，给重试，不露解析报错", () => {
    const raw = "Unexpected token '<'";
    const f = describeFailure(
      new ApiUnavailableError("/v1/x", 502, raw),
      zhCtx,
    );
    expect(f.category).toBe("offline");
    expect(f.exit).toBe("retry");
    expect(f.message).toBe("看板没取回来，服务暂时不可用（502）。");
    expectNoRaw(f.message, raw);
    expect(f.diagnostic).toContain("502");
  });

  it("英文界面整句英文", () => {
    const f = describeFailure(
      new ApiUnavailableError("/v1/x", 200, "x"),
      enCtx,
    );
    expect(f.message).toBe(
      "Couldn't load the board — the service is temporarily unavailable (200).",
    );
  });
});

describe("describeFailure · 两端版本不一致", () => {
  it.each([
    ["4.5.6", "1.2.3"],
    ["1.2.3", "4.5.6"],
  ])(
    "两个版本都摆出来，只说要用同一版本，不判断谁旧（页面 %s / 机器 %s）",
    (page, machine) => {
      const detail = `peer speaks wire protocol version "${page}", this build speaks "${machine}"; both sides must use the same version`;
      const f = describeFailure(
        new RelayError(ErrCodeProtocolVersion, detail),
        zhCtx,
      );
      expect(f.category).toBe("versionMismatch");
      expect(f.exit).toBe("devices");
      expect(f.message).toBe(
        `看板没取回来，这个页面的协议版本是 ${page}，build-box-01 上的 agentred 是 ${machine}。两端需要使用同一版本。`,
      );
      expect(f.diagnostic).toContain(detail);
    },
  );

  it("读不出版本号：照样只说两端需要使用同一版本", () => {
    const f = describeFailure(
      new RelayError(ErrCodeProtocolVersion, "protocol version mismatch"),
      enCtx,
    );
    expect(f.category).toBe("versionMismatch");
    expect(f.exit).toBe("devices");
    expect(f.message).toBe(
      "Couldn't load the board — this page and the agentred on build-box-01 run different versions. Both sides must use the same version.",
    );
  });

  it("那台机器不认这个方法（MethodNotFound）：两端不是同一版本，不说它旧", () => {
    const f = describeFailure(
      new DispatchRunError(
        new RelayError(ErrCodeMethodNotFound, "method not found"),
      ),
      zhCtx,
    );
    expect(f.category).toBe("versionMismatch");
    expect(f.exit).toBe("devices");
    expect(f.message).toBe(
      "看板没取回来，这个页面与 build-box-01 上的 agentred 版本不一致。两端需要使用同一版本。",
    );
  });
});

describe("describeFailure · 权限", () => {
  it.each([
    ["HTTP 403 / Forbidden", new ApiError(30005, "无权限", 403)],
    ["那台机器不认凭据", new RelayError(ErrCodeUnauthorized, "unauthorized")],
  ])("%s → 权限，没有出口", (_name, err) => {
    const f = describeFailure(err, zhCtx);
    expect(f.category).toBe("permission");
    expect(f.exit).toBe("none");
    expectNoRaw(f.message, (err as Error).message);
  });
});

describe("describeFailure · 登录失效（G1）", () => {
  it("HTTP 401：出口是「重新登录」，不是没有出口", () => {
    const err = new ApiError(30004, "未登录", 401);
    const f = describeFailure(err, zhCtx);
    expect(f.category).toBe("permission");
    expect(f.exit).toBe("signIn");
    expectNoRaw(f.message, err.message);
  });
});

describe("describeFailure · 对端拒绝", () => {
  it("那台机器明确拒绝（wire 码，非内部错误）：说是它拒绝的，不给重试", () => {
    const f = describeFailure(
      new DispatchRunError(new RelayError(ErrCodeUnsupported, "unsupported")),
      zhCtx,
    );
    expect(f.category).toBe("peerRefused");
    expect(f.exit).toBe("none");
    expect(f.message).toContain("build-box-01");
    expectNoRaw(f.message, "unsupported");
  });
});

describe("describeFailure · 设备上没有引擎配置", () => {
  it("agentred 回 -32017：说清这台设备没有这个会话的引擎配置，请从桌面端继续", () => {
    const f = describeFailure(
      new DispatchRunError(
        new RelayError(
          ErrCodeEngineProfileUnavailable,
          "engine profile unavailable",
        ),
      ),
      zhCtx,
    );
    expect(f.category).toBe("peerRefused");
    expect(f.exit).toBe("none");
    expect(f.message).toBe(
      "看板没取回来，build-box-01 上没有这个会话的引擎配置，请从桌面端继续。",
    );
    expectNoRaw(f.message, "engine profile unavailable");
  });
});

describe("describeFailure · 未知", () => {
  it("对端内部错误：事实句 + 重试，原文与码只进诊断", () => {
    const raw = 'exec: "claude": executable file not found in $PATH';
    const f = describeFailure(
      new DispatchRunError(new RelayError(-32603, raw)),
      zhCtx,
    );
    expect(f.category).toBe("unknown");
    expect(f.exit).toBe("retry");
    expect(f.message).toBe("看板没取回来。");
    expect(f.diagnostic).toContain(raw);
    expect(f.diagnostic).toContain("-32603");
    expect(f.diagnostic).toContain("DispatchRunError");
  });

  it("认不出的业务码：不贴服务端那句中文 msg", () => {
    const f = describeFailure(new ApiError(30000, "操作失败", 400), enCtx);
    expect(f.category).toBe("unknown");
    expect(f.exit).toBe("retry");
    expect(f.message).toBe("Couldn't load the board.");
    expect(f.diagnostic).toContain("操作失败");
    expect(f.diagnostic).toContain("30000");
    expect(f.diagnostic).toContain("400");
  });

  it.each([
    ["字符串", "boom", "boom"],
    ["普通对象", { reason: "weird" }, "weird"],
    ["undefined", undefined, "undefined"],
    ["null", null, "null"],
  ])("非 Error 的抛出物（%s）归未知，诊断仍有内容", (_name, thrown, inDiag) => {
    const f = describeFailure(thrown, zhCtx);
    expect(f.category).toBe("unknown");
    expect(f.exit).toBe("retry");
    expect(f.message).toBe("看板没取回来。");
    expect(f.diagnostic).toContain(inDiag);
  });

  it("循环的 cause 链不会让诊断死循环", () => {
    const a = new Error("a");
    const b = new Error("b", { cause: a });
    (a as Error & { cause?: unknown }).cause = b;
    const f = describeFailure(b, zhCtx);
    expect(f.category).toBe("unknown");
    expect(f.diagnostic).toContain("b");
  });
});

describe("describeFailure · 两种语言", () => {
  it("英文界面整句英文，不夹中文", () => {
    const f = describeFailure(new TypeError("Failed to fetch"), enCtx);
    expect(f.message).toBe(
      "Couldn't load the board — the network seems to be down.",
    );
    expect(f.message).not.toMatch(/[一-鿿]/);
  });

  it("不给机器名时句子说「那台机器」，不留空洞", () => {
    const f = describeFailure(new RelayError(-1, "x"), {
      t: zh,
      what: "看板没取回来",
    });
    expect(f.message).toContain("那台机器");
    expect(f.message).not.toContain("{{");
  });
});

/**
 * agentred 与 server 的同步契约版本不一致（-32009）：说的是两端（不是这个页面），
 * 两句都摆出来；版本读不出来就只说「版本不一致」。
 */
describe("describeFailure · 同步版本不一致", () => {
  async function mismatch(details: Uint8Array) {
    return new RelayError(-32009, "sync version mismatch", details);
  }

  it("Given both versions in the details, When classified, Then the message names both and goes to devices", async () => {
    const f = describeFailure(
      await mismatch(
        syncVersionsDetails({
          server_version: "0.2.0",
          agentred_version: "0.1.0",
        }),
      ),
      zhCtx,
    );
    expect(f.category).toBe("versionMismatch");
    expect(f.exit).toBe("devices");
    expect(f.message).toBe(
      "看板没取回来，agentred 与 server 版本不一致：server 使用 0.2.0，agentred 使用 0.1.0。两端需要使用同一版本。",
    );
    expect(f.message).not.toContain("这个页面");
  });

  it("Given an empty server version, When classified, Then the sentence shows no empty version", async () => {
    const f = describeFailure(
      await mismatch(
        syncVersionsDetails({ server_version: "", agentred_version: "0.1.0" }),
      ),
      enCtx,
    );
    expect(f.message).toBe(
      "Couldn't load the board — agentred and the server use different versions. Both sides must use the same version.",
    );
  });

  it("Given damaged or missing details, When classified, Then the versions stay unknown instead of failing", async () => {
    for (const details of [new Uint8Array([0xff]), new Uint8Array()]) {
      const f = describeFailure(await mismatch(details), enCtx);
      expect(f.category).toBe("versionMismatch");
      expect(f.message).toContain(
        "agentred and the server use different versions",
      );
      expect(f.message).not.toContain("agentred uses");
    }
  });

  it("Given another wire code carrying the same details, When classified, Then it is not a version mismatch", async () => {
    const f = describeFailure(
      new RelayError(
        1 as never,
        "x",
        syncVersionsDetails({
          server_version: "0.2.0",
          agentred_version: "0.1.0",
        }),
      ),
      zhCtx,
    );
    expect(f.category).not.toBe("versionMismatch");
  });
});

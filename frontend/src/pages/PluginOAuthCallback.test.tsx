import { StrictMode } from "react";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  ErrCodeAccountServerUnreachable,
  rpcMethods,
} from "@agentre-hub/agentre-wire";

import { ThemeProvider } from "@agentre-hub/agentre-ui";
import i18n from "@/i18n";
import { ApiError, ApiTimeoutError } from "@/lib/api";
import { FAILURE_CODES } from "@/lib/errorCodes";
import {
  disconnected,
  RelayError,
  relayRequestTimeoutError,
} from "@/lib/relayClient";
import { withRelayClient } from "@/lib/relayClientPool";
import { machineTarget } from "@/lib/relayTarget";
import PluginOAuthCallback from "@/pages/PluginOAuthCallback";
import {
  PLUGIN_OAUTH_CALLBACK_PATH,
  PLUGIN_OAUTH_CHANNEL_NAME,
  registerPendingPluginOAuthResponder,
  savePendingPluginOAuth,
} from "@/pages/pluginOAuthPending";

vi.mock("@/lib/relayClientPool", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/relayClientPool")>();
  return { ...actual, withRelayClient: vi.fn() };
});

const mockedWithRelayClient = vi.mocked(withRelayClient);

// jsdom 里的简易 BroadcastChannel 假实现，便于测试跨标签页握手与广播校验。
class FakeBroadcastChannel {
  static channels = new Map<string, Set<FakeBroadcastChannel>>();
  readonly name: string;
  private listeners = new Set<(event: MessageEvent) => void>();
  onmessage: ((event: MessageEvent) => void) | null = null;

  constructor(name: string) {
    this.name = name;
    let group = FakeBroadcastChannel.channels.get(name);
    if (!group) {
      group = new Set();
      FakeBroadcastChannel.channels.set(name, group);
    }
    group.add(this);
  }

  addEventListener(_type: string, fn: (event: MessageEvent) => void) {
    this.listeners.add(fn);
  }

  removeEventListener(_type: string, fn: (event: MessageEvent) => void) {
    this.listeners.delete(fn);
  }

  postMessage(data: unknown) {
    const group = FakeBroadcastChannel.channels.get(this.name);
    if (!group) return;
    for (const peer of group) {
      if (peer === this) continue;
      const evt = { data } as MessageEvent;
      peer.onmessage?.(evt);
      for (const fn of peer.listeners) fn(evt);
    }
  }

  close() {
    FakeBroadcastChannel.channels.get(this.name)?.delete(this);
    this.listeners.clear();
  }
}

function encodeDetails(obj: Record<string, unknown>): Uint8Array {
  return new TextEncoder().encode(JSON.stringify(obj));
}

function renderCallback(search: string, options?: { strict?: boolean }) {
  window.history.replaceState(
    null,
    "",
    `${PLUGIN_OAUTH_CALLBACK_PATH}${search}`,
  );
  const tree = (
    <ThemeProvider>
      <MemoryRouter initialEntries={[`${PLUGIN_OAUTH_CALLBACK_PATH}${search}`]}>
        <PluginOAuthCallback />
      </MemoryRouter>
    </ThemeProvider>
  );
  return render(options?.strict ? <StrictMode>{tree}</StrictMode> : tree);
}

describe("PluginOAuthCallback", () => {
  const origBC = globalThis.BroadcastChannel;
  const origOpener = Object.getOwnPropertyDescriptor(window, "opener");
  const origHistoryLength = Object.getOwnPropertyDescriptor(
    window.history,
    "length",
  );

  function setWindowOpener(value: unknown) {
    Object.defineProperty(window, "opener", {
      configurable: true,
      writable: true,
      value,
    });
  }

  function setHistoryLength(length: number) {
    Object.defineProperty(window.history, "length", {
      configurable: true,
      value: length,
    });
  }

  beforeEach(async () => {
    await i18n.changeLanguage("en");
    sessionStorage.clear();
    FakeBroadcastChannel.channels.clear();
    globalThis.BroadcastChannel =
      FakeBroadcastChannel as unknown as typeof BroadcastChannel;
    mockedWithRelayClient.mockReset();
    setWindowOpener(null);
    setHistoryLength(1);
  });

  afterEach(() => {
    globalThis.BroadcastChannel = origBC;
    if (origOpener) {
      Object.defineProperty(window, "opener", origOpener);
    }
    if (origHistoryLength) {
      Object.defineProperty(window.history, "length", origHistoryLength);
    }
    vi.restoreAllMocks();
  });

  it("strips code/state from address bar immediately, sends PLUGIN_OAUTH_FINISH via relay, and shows only Close window when script-opened", async () => {
    savePendingPluginOAuth("state-ok", {
      fingerprint: "fp-device-1",
      pluginSyncId: "plug-sync-1",
    });

    const request = vi.fn().mockResolvedValue({});
    mockedWithRelayClient.mockImplementation(async (_target, fn) =>
      fn({ request } as never),
    );
    const replaceSpy = vi.spyOn(window.history, "replaceState");
    const closeSpy = vi.spyOn(window, "close").mockImplementation(() => {});

    renderCallback("?code=secret-code-1&state=state-ok");

    expect(replaceSpy).toHaveBeenCalledWith(
      window.history.state,
      "",
      PLUGIN_OAUTH_CALLBACK_PATH,
    );
    expect(window.location.search).toBe("");

    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: /authorization complete/i }),
      ).toBeTruthy();
    });

    expect(mockedWithRelayClient).toHaveBeenCalledWith(
      machineTarget("fp-device-1"),
      expect.any(Function),
    );
    expect(request).toHaveBeenCalledWith(rpcMethods.pluginOAuthFinish, {
      pluginSyncId: "plug-sync-1",
      state: "state-ok",
      code: "secret-code-1",
      error: "",
    });

    // 脚本打开的标签页只展示「关闭窗口」，不展示「返回控制台」。
    expect(
      screen.queryByRole("link", { name: /return to console/i }),
    ).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /close window/i }));
    expect(closeSpy).toHaveBeenCalledTimes(1);
  });

  it("shows only Return to console when not script-opened (no opener and history.length > 1)", async () => {
    setWindowOpener(null);
    setHistoryLength(3);
    savePendingPluginOAuth("state-nav", {
      fingerprint: "fp-device-1",
      pluginSyncId: "plug-sync-1",
    });

    const request = vi.fn().mockResolvedValue({});
    mockedWithRelayClient.mockImplementation(async (_target, fn) =>
      fn({ request } as never),
    );

    renderCallback("?code=code-nav&state=state-nav");

    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: /authorization complete/i }),
      ).toBeTruthy();
    });

    expect(screen.queryByRole("button", { name: /close window/i })).toBeNull();
    expect(
      screen
        .getByRole("link", { name: /return to console/i })
        .getAttribute("href"),
    ).toBe("/home");
  });

  it("completes normally under React StrictMode without double-sending", async () => {
    savePendingPluginOAuth("state-strict", {
      fingerprint: "fp-strict",
      pluginSyncId: "plug-strict",
    });

    const request = vi.fn().mockResolvedValue({});
    mockedWithRelayClient.mockImplementation(async (_target, fn) =>
      fn({ request } as never),
    );

    renderCallback("?code=code-strict&state=state-strict", { strict: true });

    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: /authorization complete/i }),
      ).toBeTruthy();
    });
    expect(request).toHaveBeenCalledTimes(1);
  });

  it("resolves pending login via BroadcastChannel and ignores malformed channel messages", async () => {
    const stopResponder = registerPendingPluginOAuthResponder("state-bc", {
      fingerprint: "fp-bc-2",
      pluginSyncId: "plug-bc-2",
    });

    // 注入各种畸形消息，验证监听方按运行时结构校验且不抛异常。
    const probe = new BroadcastChannel(PLUGIN_OAUTH_CHANNEL_NAME);
    const responderSeen: unknown[] = [];
    probe.addEventListener("message", (evt) => {
      responderSeen.push(evt.data);
    });
    probe.postMessage(null);
    probe.postMessage("malformed");
    probe.postMessage(123);
    probe.postMessage({ type: "lookup", state: 42 });
    probe.postMessage({ type: "found", state: "state-bc", pending: null });
    expect(responderSeen).toHaveLength(0);

    const request = vi.fn().mockResolvedValue({});
    mockedWithRelayClient.mockImplementation(async (_target, fn) =>
      fn({ request } as never),
    );

    try {
      renderCallback("?code=code-bc&state=state-bc");

      await waitFor(() => {
        expect(
          screen.getByRole("heading", { name: /authorization complete/i }),
        ).toBeTruthy();
      });

      expect(mockedWithRelayClient).toHaveBeenCalledWith(
        machineTarget("fp-bc-2"),
        expect.any(Function),
      );
      expect(request).toHaveBeenCalledWith(rpcMethods.pluginOAuthFinish, {
        pluginSyncId: "plug-bc-2",
        state: "state-bc",
        code: "code-bc",
        error: "",
      });
    } finally {
      probe.close();
      stopResponder();
    }
  });

  it("shows cancelled state for error=access_denied and failed without pasting raw error_description for other OAuth errors", async () => {
    savePendingPluginOAuth("state-cancel", {
      fingerprint: "fp-device-1",
      pluginSyncId: "plug-sync-1",
    });
    const request = vi.fn().mockResolvedValue({});
    mockedWithRelayClient.mockImplementation(async (_target, fn) =>
      fn({ request } as never),
    );

    const { unmount } = renderCallback(
      "?error=access_denied&state=state-cancel",
    );

    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: /authorization cancelled/i }),
      ).toBeTruthy();
    });
    expect(request).toHaveBeenCalledWith(rpcMethods.pluginOAuthFinish, {
      pluginSyncId: "plug-sync-1",
      state: "state-cancel",
      code: "",
      error: "access_denied",
    });
    unmount();

    // 非 access_denied 的 OAuth 错误一律展示自有失败文案，不把第三方 error_description 贴到页面或广播里。
    const completedMessages: unknown[] = [];
    const listener = new BroadcastChannel(PLUGIN_OAUTH_CHANNEL_NAME);
    listener.addEventListener("message", (evt) => {
      completedMessages.push(evt.data);
    });

    savePendingPluginOAuth("state-err", {
      fingerprint: "fp-device-1",
      pluginSyncId: "plug-sync-1",
    });
    try {
      renderCallback(
        "?error=server_error&error_description=RAW_THIRD_PARTY_TEXT&state=state-err",
      );

      await waitFor(() => {
        expect(
          screen.getByRole("heading", { name: /authorization failed/i }),
        ).toBeTruthy();
      });
      expect(screen.queryByText(/RAW_THIRD_PARTY_TEXT/)).toBeNull();
      expect(completedMessages).toContainEqual({
        type: "completed",
        state: "state-err",
        status: "failed",
      });
    } finally {
      listener.close();
    }
  });

  it("classifies device RPC codes (-32094, -32090, -32091) and relay offline codes structurally without leaking raw text", async () => {
    // -32094 + {"reason":"expired"} → expired
    savePendingPluginOAuth("state-32094-exp", {
      fingerprint: "fp-1",
      pluginSyncId: "plug-1",
    });
    mockedWithRelayClient.mockRejectedValueOnce(
      new RelayError(
        -32094,
        "RAW_GO_OAUTH_EXPIRED",
        encodeDetails({ reason: "expired" }),
      ),
    );
    const r1 = renderCallback("?code=c1&state=state-32094-exp");
    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: /authorization expired/i }),
      ).toBeTruthy();
    });
    expect(screen.queryByText(/RAW_GO_OAUTH_EXPIRED/)).toBeNull();
    r1.unmount();

    // -32090 → plugin not found on device
    savePendingPluginOAuth("state-32090", {
      fingerprint: "fp-1",
      pluginSyncId: "plug-1",
    });
    mockedWithRelayClient.mockRejectedValueOnce(
      new RelayError(-32090, "RAW_PLUGIN_MISSING", null),
    );
    const r2 = renderCallback("?code=c2&state=state-32090");
    await waitFor(() => {
      expect(
        screen.getByText(/not installed on the target device/i),
      ).toBeTruthy();
    });
    expect(screen.queryByText(/RAW_PLUGIN_MISSING/)).toBeNull();
    r2.unmount();

    // -32091 → plugin unavailable
    savePendingPluginOAuth("state-32091", {
      fingerprint: "fp-1",
      pluginSyncId: "plug-1",
    });
    mockedWithRelayClient.mockRejectedValueOnce(
      new RelayError(-32091, "RAW_PLUGIN_DOWN", null),
    );
    const r3 = renderCallback("?code=c3&state=state-32091");
    await waitFor(() => {
      expect(
        screen.getByText(/unavailable on the target device/i),
      ).toBeTruthy();
    });
    expect(screen.queryByText(/RAW_PLUGIN_DOWN/)).toBeNull();
    r3.unmount();

    // Relay unreachable / ApiError RelayDaemonOffline → offline
    savePendingPluginOAuth("state-unreachable", {
      fingerprint: "fp-1",
      pluginSyncId: "plug-1",
    });
    mockedWithRelayClient.mockRejectedValueOnce(
      new RelayError(ErrCodeAccountServerUnreachable, "RAW_UNREACHABLE", null),
    );
    const r4 = renderCallback("?code=c4&state=state-unreachable");
    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: /device offline/i }),
      ).toBeTruthy();
    });
    r4.unmount();

    savePendingPluginOAuth("state-api-offline", {
      fingerprint: "fp-1",
      pluginSyncId: "plug-1",
    });
    mockedWithRelayClient.mockRejectedValueOnce(
      new ApiError(FAILURE_CODES.RelayDaemonOffline, "RAW_API_OFFLINE", 503),
    );
    const r5 = renderCallback("?code=c5&state=state-api-offline");
    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: /device offline/i }),
      ).toBeTruthy();
    });
    r5.unmount();

    // 普通 Error 即使含英文 "offline" 子串也不靠字符串猜测，归为 failed 且不透出原文。
    savePendingPluginOAuth("state-plain-err", {
      fingerprint: "fp-1",
      pluginSyncId: "plug-1",
    });
    mockedWithRelayClient.mockRejectedValueOnce(
      new Error("target device is offline RAW_PLAIN_TEXT"),
    );
    const r6 = renderCallback("?code=c6&state=state-plain-err");
    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: /authorization failed/i }),
      ).toBeTruthy();
    });
    expect(screen.queryByText(/RAW_PLAIN_TEXT/)).toBeNull();
    r6.unmount();
  });

  it("offers Retry on offline state using in-memory code/state without persisting code, and stops retrying after expiry", async () => {
    savePendingPluginOAuth("state-retry", {
      fingerprint: "fp-offline",
      pluginSyncId: "plug-sync-1",
    });

    const request = vi.fn().mockResolvedValue({});
    mockedWithRelayClient
      .mockRejectedValueOnce(disconnected())
      .mockImplementationOnce(async (_target, fn) => fn({ request } as never));

    const { unmount } = renderCallback(
      "?code=secret-retry-code&state=state-retry",
    );

    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: /device offline/i }),
      ).toBeTruthy();
    });

    // code 不得写入任何持久化存储。
    expect(sessionStorage.length).toBe(0);
    for (let i = 0; i < localStorage.length; i++) {
      const k = localStorage.key(i);
      if (k) expect(localStorage.getItem(k)).not.toContain("secret-retry-code");
    }

    fireEvent.click(screen.getByRole("button", { name: /^retry$/i }));

    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: /authorization complete/i }),
      ).toBeTruthy();
    });
    expect(request).toHaveBeenCalledWith(rpcMethods.pluginOAuthFinish, {
      pluginSyncId: "plug-sync-1",
      state: "state-retry",
      code: "secret-retry-code",
      error: "",
    });
    unmount();

    // 超过有效期后点重试应进入过期态，不再调用中继。
    const nowSpy = vi.spyOn(Date, "now");
    const t0 = 1_700_000_000_000;
    nowSpy.mockReturnValue(t0);
    savePendingPluginOAuth("state-retry-exp", {
      fingerprint: "fp-offline",
      pluginSyncId: "plug-sync-1",
      expiresAt: t0 + 5_000,
    });
    mockedWithRelayClient.mockReset();
    mockedWithRelayClient.mockRejectedValueOnce(disconnected());

    renderCallback("?code=code-exp&state=state-retry-exp");
    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: /device offline/i }),
      ).toBeTruthy();
    });

    nowSpy.mockReturnValue(t0 + 10_000);
    fireEvent.click(screen.getByRole("button", { name: /^retry$/i }));

    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: /authorization expired/i }),
      ).toBeTruthy();
    });
    expect(mockedWithRelayClient).toHaveBeenCalledTimes(1);
  });

  it("shows expired state when pending login is missing or expired", async () => {
    savePendingPluginOAuth("state-old", {
      fingerprint: "fp-device-1",
      pluginSyncId: "plug-sync-1",
      expiresAt: Date.now() - 1000,
    });

    renderCallback("?code=code-old&state=state-old");

    expect(window.location.search).toBe("");

    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: /authorization expired/i }),
      ).toBeTruthy();
    });
    expect(mockedWithRelayClient).not.toHaveBeenCalled();
  });

  it("does not misreport request timeouts as device offline", async () => {
    savePendingPluginOAuth("state-timeout-rpc", {
      fingerprint: "fp-1",
      pluginSyncId: "plug-1",
    });
    mockedWithRelayClient.mockRejectedValueOnce(relayRequestTimeoutError());
    const r1 = renderCallback("?code=c-t1&state=state-timeout-rpc");
    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: /authorization failed/i }),
      ).toBeTruthy();
    });
    expect(
      screen.queryByRole("heading", { name: /device offline/i }),
    ).toBeNull();
    r1.unmount();

    savePendingPluginOAuth("state-timeout-api", {
      fingerprint: "fp-1",
      pluginSyncId: "plug-1",
    });
    mockedWithRelayClient.mockRejectedValueOnce(
      new ApiTimeoutError("/v1/relay", 5000),
    );
    const r2 = renderCallback("?code=c-t2&state=state-timeout-api");
    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: /authorization failed/i }),
      ).toBeTruthy();
    });
    expect(
      screen.queryByRole("heading", { name: /device offline/i }),
    ).toBeNull();
    r2.unmount();
  });
});

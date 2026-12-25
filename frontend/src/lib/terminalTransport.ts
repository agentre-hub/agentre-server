/**
 * 控制台侧的 `TerminalTransport` 与 `SessionTerminalsPort` 实现：
 * 经中继调用会话所在设备的 `terminal.*` RPC，接收原始二进制输出通知，
 * 供共享包里的 `SessionTerminalWindow` 使用。
 *
 * 约定：
 * - 新标签开在会话此刻的目录（先问一次设备），之后不再跟着变；没有目录就不开。支持多标签。
 * - 输出保持 `Uint8Array` 原始字节，绝不转成文本。
 * - 桌面端未开启「允许控制台使用终端」返回 `-32090`（`ErrCodeTerminalNotAllowed`）时，
 *   切换到共享包的 `terminal_disabled` 说明态，不作为错误弹窗。
 * - 断线 / 设备离线时结束所有活跃终端并显示离线；重连后不假装旧终端还在。
 * - 关闭标签、卸载或关闭页面时发送 `terminalClose` 并在设备侧随连接结束。
 */
import type {
  SessionTerminalsPort,
  SessionTerminalsSnapshot,
  SessionTerminalTab,
  SessionTerminalUnavailable,
  TerminalExit,
  TerminalSubscriber,
  TerminalTransport,
  TerminalUnsubscribe,
} from "@agentre-hub/agentre-ui";
import {
  ErrCodeTerminalNotAllowed,
  rpcMethods,
  type RpcNotificationBody,
} from "@agentre-hub/agentre-wire";

import { randomId } from "@/lib/randomId";
import {
  RelayError,
  type RelayCaller,
  type RelayClient,
} from "@/lib/relayClient";

export type TerminalRelayClient = RelayCaller &
  Pick<RelayClient, "onNotification" | "onDisconnect">;

export interface ConsoleSessionTerminalsDeps {
  conversationId: string;
  /** 会话此刻的目录，来自设备；空串 = 没有工作目录。 */
  refreshCwd: () => Promise<string>;
  /** 要新开终端，但会话没有工作目录。 */
  onMissingCwd?: () => void;
  deviceName?: string;
  deviceOnline: boolean | null;
  client: TerminalRelayClient | null;
  onRetry?: () => void;
}

export interface ConsoleSessionTerminalsController extends SessionTerminalsPort {
  update(deps: ConsoleSessionTerminalsDeps): void;
  dispose(): void;
}

const textEncoder = new TextEncoder();

type TerminalExitReason = TerminalExit["reason"];

const VALID_EXIT_REASONS = new Set<TerminalExitReason>([
  "natural",
  "killed",
  "connection_lost",
  "daemon_shutdown",
  "error",
]);

function normalizeExitReason(reason: string): TerminalExitReason {
  return VALID_EXIT_REASONS.has(reason as TerminalExitReason)
    ? (reason as TerminalExitReason)
    : "error";
}

function isOfflineRelayError(err: unknown): boolean {
  return (
    err instanceof RelayError &&
    (err.code === -1 || err.timedOut || err.notSent)
  );
}

function makeTerminalId(seq: number): string {
  const rand = randomId().replace(/-/g, "").slice(0, 12);
  return `ct_${seq}_${rand}`;
}

export function createConsoleSessionTerminals(
  initial: ConsoleSessionTerminalsDeps,
): ConsoleSessionTerminalsController {
  let deps = { ...initial };
  let tabs: SessionTerminalTab[] = [];
  let activeId: string | null = null;
  let unavailable: SessionTerminalUnavailable | null =
    !deps.client || deps.deviceOnline === false ? { reason: "offline" } : null;
  let nextSeq = 1;

  const storeListeners = new Set<() => void>();
  const subscribers = new Map<string, Set<TerminalSubscriber>>();
  const liveIds = new Set<string>();
  /** 每个标签开在哪个目录。 */
  const cwdOf = new Map<string, string>();
  /** 正在问目录的那一次新建：连点只开一个。 */
  let creating: Promise<void> | null = null;

  let unsubNotif: (() => void) | null = null;
  let unsubDisconnect: (() => void) | null = null;
  let boundClient: TerminalRelayClient | null = null;

  let snapshot: SessionTerminalsSnapshot = { tabs, activeId, unavailable };

  function emitSnapshot() {
    snapshot = { tabs, activeId, unavailable };
    for (const listener of [...storeListeners]) {
      listener();
    }
  }

  function removeTab(id: string) {
    const idx = tabs.findIndex((t) => t.id === id);
    if (idx === -1) return;
    cwdOf.delete(id);
    const nextTabs = tabs.filter((t) => t.id !== id);
    tabs = nextTabs;
    if (activeId === id) {
      activeId = nextTabs[Math.min(idx, nextTabs.length - 1)]?.id ?? null;
    }
  }

  function markTabExited(id: string) {
    let changed = false;
    tabs = tabs.map((t) => {
      if (t.id !== id || t.exited) return t;
      changed = true;
      return { ...t, exited: true };
    });
    if (changed) emitSnapshot();
  }

  function notifySubscribersExit(id: string, exit: TerminalExit) {
    const set = subscribers.get(id);
    if (!set) return;
    for (const sub of [...set]) {
      sub.onExit(exit);
    }
  }

  function handleDisconnect() {
    const hadLive = liveIds.size > 0;
    const currentLive = [...liveIds];
    liveIds.clear();
    for (const id of currentLive) {
      notifySubscribersExit(id, { code: -1, reason: "connection_lost" });
    }
    const hadTabs = tabs.length > 0;
    tabs = [];
    cwdOf.clear();
    activeId = null;
    if (unavailable?.reason !== "offline" || hadLive || hadTabs) {
      unavailable = { reason: "offline" };
      emitSnapshot();
    }
  }

  function handleNotification(n: RpcNotificationBody) {
    if (n.case === "terminalDataNotification") {
      const set = subscribers.get(n.terminalId);
      if (!set) return;
      for (const sub of [...set]) {
        sub.onData(n.data);
      }
      return;
    }
    if (n.case !== "terminalExitNotification") return;
    liveIds.delete(n.terminalId);
    const exit: TerminalExit = {
      code: n.code,
      reason: normalizeExitReason(n.reason),
      ...(n.message ? { msg: n.message } : {}),
    };
    markTabExited(n.terminalId);
    notifySubscribersExit(n.terminalId, exit);
  }

  function bindClient(client: TerminalRelayClient | null) {
    if (client === boundClient) return;
    unsubNotif?.();
    unsubDisconnect?.();
    unsubNotif = null;
    unsubDisconnect = null;
    boundClient = client;
    if (client) {
      unsubNotif = client.onNotification(handleNotification);
      unsubDisconnect = client.onDisconnect(handleDisconnect);
    }
  }

  async function sendClose(id: string): Promise<void> {
    if (!liveIds.has(id)) return;
    liveIds.delete(id);
    const client = deps.client;
    if (!client) return;
    try {
      await client.request(rpcMethods.terminalClose, {
        terminalId: id,
        cancelPendingOpen: true,
      });
    } catch {
      // 终端已退出或连接已断时关停是无害的。
    }
  }

  const transport: TerminalTransport = {
    subscribe(
      terminalId: string,
      subscriber: TerminalSubscriber,
    ): TerminalUnsubscribe {
      let set = subscribers.get(terminalId);
      if (!set) {
        set = new Set();
        subscribers.set(terminalId, set);
      }
      set.add(subscriber);
      return () => {
        const cur = subscribers.get(terminalId);
        if (!cur) return;
        cur.delete(subscriber);
        if (cur.size === 0) subscribers.delete(terminalId);
      };
    },

    async open({ terminalId, cols, rows }): Promise<void> {
      const client = deps.client;
      if (!client || deps.deviceOnline === false) {
        removeTab(terminalId);
        unavailable = { reason: "offline" };
        emitSnapshot();
        return;
      }
      liveIds.add(terminalId);
      try {
        await client.request(rpcMethods.terminalOpen, {
          terminalId,
          conversationId: deps.conversationId,
          cwd: cwdOf.get(terminalId) ?? "",
          shell: "",
          command: "",
          env: [],
          cols,
          rows,
        });
      } catch (err: unknown) {
        liveIds.delete(terminalId);
        const notAllowed =
          err instanceof RelayError && err.code === ErrCodeTerminalNotAllowed;
        // 整个窗口换成说明会把别的终端一起关掉：还有别的标签时，只报给打不开的这一个。
        if (!notAllowed && tabs.length > 1) {
          notifySubscribersExit(terminalId, { code: -1, reason: "error" });
          removeTab(terminalId);
          emitSnapshot();
          return;
        }
        removeTab(terminalId);
        if (notAllowed) {
          unavailable = {
            reason: "terminal_disabled",
            ...(deps.deviceName ? { deviceName: deps.deviceName } : {}),
          };
        } else if (isOfflineRelayError(err)) {
          unavailable = { reason: "offline" };
        } else {
          unavailable = { reason: "error" };
        }
        emitSnapshot();
      }
    },

    async close(terminalId: string): Promise<void> {
      await sendClose(terminalId);
    },

    async write(terminalId: string, data: string): Promise<void> {
      const client = deps.client;
      if (!client || !liveIds.has(terminalId)) return;
      await client.request(rpcMethods.terminalWrite, {
        terminalId,
        data: textEncoder.encode(data),
      });
    },

    async resize(
      terminalId: string,
      cols: number,
      rows: number,
    ): Promise<void> {
      const client = deps.client;
      if (!client || !liveIds.has(terminalId)) return;
      await client.request(rpcMethods.terminalResize, {
        terminalId,
        cols,
        rows,
      });
    },
  };

  function isOffline(): boolean {
    return !deps.client || deps.deviceOnline === false;
  }

  async function createTab(): Promise<void> {
    const asked = deps.client;
    const cwd = await deps.refreshCwd();
    // 问的途中断了线、换了连接或离开了会话。
    if (deps.client !== asked || isOffline()) return;
    if (!cwd) {
      deps.onMissingCwd?.();
      return;
    }
    const seq = nextSeq++;
    const id = makeTerminalId(seq);
    cwdOf.set(id, cwd);
    tabs = [...tabs, { id, seq, exited: false }];
    activeId = id;
    unavailable = null;
    // 有标签了才需要听输出与断线。
    bindClient(deps.client);
    emitSnapshot();
  }

  return {
    getSnapshot() {
      return snapshot;
    },

    subscribe(listener: () => void) {
      storeListeners.add(listener);
      return () => {
        storeListeners.delete(listener);
      };
    },

    create() {
      if (isOffline()) {
        unavailable = { reason: "offline" };
        emitSnapshot();
        return Promise.resolve();
      }
      creating ??= createTab().finally(() => {
        creating = null;
      });
      return creating;
    },

    async close(id: string) {
      removeTab(id);
      emitSnapshot();
      await sendClose(id);
    },

    activate(id: string) {
      if (activeId === id) return;
      if (!tabs.some((t) => t.id === id)) return;
      activeId = id;
      emitSnapshot();
    },

    getTransport(id: string) {
      return tabs.some((t) => t.id === id) ? transport : null;
    },

    retry() {
      if (deps.client && deps.deviceOnline !== false) {
        if (unavailable !== null) {
          unavailable = null;
          emitSnapshot();
        }
        return;
      }
      deps.onRetry?.();
    },

    update(next: ConsoleSessionTerminalsDeps) {
      const prevClient = deps.client;
      deps = { ...next };

      if (next.client !== prevClient) {
        if (prevClient && liveIds.size > 0) {
          handleDisconnect();
        }
      }
      if (boundClient) bindClient(next.client);

      if (isOffline()) {
        if (liveIds.size > 0 || tabs.length > 0) {
          handleDisconnect();
        } else if (unavailable?.reason !== "offline") {
          unavailable = { reason: "offline" };
          emitSnapshot();
        }
        return;
      }

      if (unavailable?.reason === "offline") {
        unavailable = null;
        emitSnapshot();
      }
    },

    dispose() {
      const openIds = [...liveIds];
      for (const id of openIds) {
        void sendClose(id);
      }
      unsubNotif?.();
      unsubDisconnect?.();
      unsubNotif = null;
      unsubDisconnect = null;
      boundClient = null;
      subscribers.clear();
      deps = { ...deps, client: null };
    },
  };
}

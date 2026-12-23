/**
 * 控制台的界面插件宿主接入（`SurfacesPort`）：
 * - 登记表委托共享包 `createSurfaceRegistrySource`，拉取 `GET /v1/plugins/ui` 并按
 *   账号信号 `AccountChannelSyncVersion` 与重连刷新；
 * - 仅保留 `ui.api <= SUPPORTED_SURFACE_API_VERSION` 的条目，并在拉取行中记录
 *   `key → sync_id` 供 `openCall` 填表（绝不取自页面）；
 * - 文件加载只按内容哈希请求 `GET /v1/plugins/files/:sha256`（绝不传路径）并校验 ok 状态；
 * - 登出或切换账号时丢弃登记表与文件缓存、结束所有在途调用（`ui_closed`）并换用新端口对象；
 * - 单会话 `openCall` 由 `createScopedConsoleSurfacesPort` 绑定到该会话的 `RelayClient`。
 */
import { useSyncExternalStore } from "react";
import {
  createSurfaceRegistrySource,
  type OpenSurfaceCallInput,
  type SurfaceCallEnd,
  type SurfaceCallHandle,
  type SurfaceCallMessage,
  type SurfacePluginRow,
  type SurfacesPort,
} from "@agentre-hub/agentre-ui";
import {
  openPluginCall,
  type PluginCallHandle,
} from "@agentre-hub/agentre-wire";

import { subscribeAccountChannel } from "@/hooks/use-account-channel";
import { AccountChannelSyncVersion } from "@/lib/accountChannel";
import { api } from "@/lib/api";
import { onBusinessDataWiped } from "@/lib/localStore";
import {
  decodePluginCallResultJson,
  surfaceCallErrors,
  toSurfaceCallSendError,
} from "@/lib/pluginCallErrors";
import { getPluginCallConnection, type RelayClient } from "@/lib/relayClient";

/** 与 `pkg/syncwire/plugin_ui.go` 的 `PluginUIAPIVersion` 一致。 */
export const SUPPORTED_SURFACE_API_VERSION = 1;

export interface PluginUIFileDTO {
  path: string;
  sha256: string;
  size: number;
}

export interface PluginUIClaimDTO {
  placement: string;
  name: string;
}

export interface PluginManifestUIDTO {
  api: number;
  entry: PluginUIFileDTO;
  assets?: PluginUIFileDTO[];
  claims?: PluginUIClaimDTO[];
  actions?: string[];
  domains?: string[];
}

export interface EnabledPluginUIDTO {
  sync_id: string;
  key: string;
  name: string;
  version: string;
  ui: PluginManifestUIDTO;
  config?: Record<string, string>;
}

export interface PluginUIListDTO {
  plugins?: EnabledPluginUIDTO[];
}

const SYNC_ID_LOOKUP = Symbol("consoleSurfaceSyncIdLookup");
const ON_BASE_DISPOSE = Symbol("consoleSurfaceOnBaseDispose");

export interface DisposableSurfacesPort extends SurfacesPort {
  dispose(): void;
}

interface ConsoleSurfacesPortInternal extends DisposableSurfacesPort {
  [SYNC_ID_LOOKUP]?: (pluginKey: string) => string | undefined;
  [ON_BASE_DISPOSE]?: (listener: () => void) => () => void;
}

function toSurfacePluginRows(
  rows: readonly EnabledPluginUIDTO[] | null | undefined,
): SurfacePluginRow[] {
  if (!rows?.length) return [];
  const out: SurfacePluginRow[] = [];
  for (const row of rows) {
    if (!row) continue;
    out.push({
      key: row.key,
      version: row.version,
      entryHash: row.ui?.entry?.sha256 ?? "",
      claims: row.ui?.claims,
      actions: row.ui?.actions,
      domains: row.ui?.domains,
      assets: row.ui?.assets,
      config: row.config,
      apiVersion: row.ui?.api,
    });
  }
  return out;
}

/** 构造一份控制台 `SurfacesPort`。登出或换账号时调用 `dispose()` 使在途应答与调用全部作废。 */
export function createConsoleSurfacesPort(): DisposableSurfacesPort {
  let disposed = false;
  const syncIdByKey = new Map<string, string>();
  const disposeListeners = new Set<() => void>();

  const registry = createSurfaceRegistrySource({
    maxApiVersion: SUPPORTED_SURFACE_API_VERSION,
    async fetchRows() {
      const res = await api<PluginUIListDTO>("/v1/plugins/ui");
      if (disposed) return [];
      const rows = res?.plugins ?? [];
      for (const row of rows) {
        if (row?.key && row?.sync_id) {
          syncIdByKey.set(row.key, row.sync_id);
        }
      }
      return toSurfacePluginRows(rows);
    },
    subscribeChanges(refresh) {
      return subscribeAccountChannel([AccountChannelSyncVersion], refresh);
    },
  });

  const port: ConsoleSurfacesPortInternal = {
    registry,
    async loadFile(_plugin, hash) {
      if (disposed) {
        throw new Error("surface port disposed");
      }
      if (!hash) {
        throw new Error("missing plugin file hash");
      }
      const res = await fetch(`/v1/plugins/files/${encodeURIComponent(hash)}`, {
        credentials: "include",
      });
      if (disposed) {
        throw new Error("surface port disposed");
      }
      if (!res.ok) {
        throw new Error(`plugin file fetch failed (${res.status})`);
      }
      const buf = await res.arrayBuffer();
      if (disposed) {
        throw new Error("surface port disposed");
      }
      return buf;
    },
    dispose() {
      if (disposed) return;
      disposed = true;
      registry.dispose();
      syncIdByKey.clear();
      const listeners = [...disposeListeners];
      disposeListeners.clear();
      for (const listener of listeners) {
        listener();
      }
    },
    [SYNC_ID_LOOKUP]: (pluginKey) => syncIdByKey.get(pluginKey),
    [ON_BASE_DISPOSE]: (listener) => {
      disposeListeners.add(listener);
      return () => {
        disposeListeners.delete(listener);
      };
    },
  };

  return port;
}

function createImmediateEndHandle(
  end: Extract<SurfaceCallEnd, { ok: false }>,
): SurfaceCallHandle {
  let delivered = false;
  return {
    onMessage() {},
    onEnd(listener) {
      if (delivered) return;
      delivered = true;
      listener(end);
    },
    send() {
      return Promise.reject(surfaceCallErrors.sendError("call_not_open"));
    },
    close() {},
  };
}

function adaptWireCallHandle(
  wireHandle: PluginCallHandle,
  onFinished: () => void,
): SurfaceCallHandle {
  let ended = false;
  let endListener: ((end: SurfaceCallEnd) => void) | null = null;
  let pendingEnd: SurfaceCallEnd | null = null;

  const deliverEnd = (end: SurfaceCallEnd) => {
    if (ended) return;
    ended = true;
    onFinished();
    if (endListener) {
      const listener = endListener;
      endListener = null;
      listener(end);
    } else {
      pendingEnd = end;
    }
  };

  wireHandle.onEnd((end) => {
    if (end.reason === "result") {
      const decoded = decodePluginCallResultJson(end.resultJson);
      deliverEnd({ ok: true, result: decoded ?? null });
    } else {
      deliverEnd(surfaceCallErrors.end(end.reason));
    }
  });

  return {
    onMessage(listener) {
      wireHandle.onMessage((message) => {
        if (ended) return;
        const msg: SurfaceCallMessage = { type: "text", data: message.data };
        listener(msg);
      });
    },
    onEnd(listener) {
      if (pendingEnd) {
        const end = pendingEnd;
        pendingEnd = null;
        listener(end);
        return;
      }
      if (ended) return;
      endListener = listener;
    },
    async send(message) {
      if (ended) {
        throw surfaceCallErrors.sendError("call_not_open");
      }
      try {
        await wireHandle.send(message);
      } catch (error) {
        throw toSurfaceCallSendError(error);
      }
    },
    close(reason = "canceled") {
      if (ended) return;
      wireHandle.close(reason);
    },
  };
}

export interface ScopedConsoleSurfacesOptions {
  conversationId: string;
  getClient: () => RelayClient | null;
}

/**
 * 为单条会话派生带 `openCall` 的 `SurfacesPort`：
 * - 复用会话所在设备的中继连接（`getClient()`），离线或未就绪时立即以 `device_offline` 结束；
 * - `pluginSyncId` 取自登记表拉取到的行，绝不采信页面传入；
 * - 切换账号（`base.dispose()`）时以 `ui_closed` 结束所有在途调用。
 *
 * `endCalls()` 供卸载或切换会话时调用，只结束在途调用、不作废端口：React 严格模式会先跑一次
 * 清理再继续用同一个端口。
 */
export function createScopedConsoleSurfacesPort(
  base: SurfacesPort,
  options: ScopedConsoleSurfacesOptions,
): { port: SurfacesPort; endCalls: () => void } {
  const internal = base as ConsoleSurfacesPortInternal;
  const active = new Set<PluginCallHandle>();
  let unsubBaseDispose: (() => void) | undefined;

  const endCalls = () => {
    for (const handle of [...active]) {
      handle.close("ui_closed");
    }
  };

  // 只在有在途调用时监听账号端口作废，免得每打开一条会话就在全局端口上留一个监听。
  const track = (handle: PluginCallHandle) => {
    active.add(handle);
    unsubBaseDispose ??= internal[ON_BASE_DISPOSE]?.(endCalls);
  };
  const untrack = (handle: PluginCallHandle) => {
    active.delete(handle);
    if (active.size > 0) return;
    unsubBaseDispose?.();
    unsubBaseDispose = undefined;
  };

  const openCall = (input: OpenSurfaceCallInput): SurfaceCallHandle => {
    const conversationId = options.conversationId.trim();
    const pluginSyncId =
      internal[SYNC_ID_LOOKUP]?.(input.plugin.pluginKey)?.trim() ?? "";
    if (!conversationId || !pluginSyncId) {
      return createImmediateEndHandle(surfaceCallErrors.end("unavailable"));
    }
    const client = options.getClient();
    if (!client || client.state !== "connected") {
      return createImmediateEndHandle(surfaceCallErrors.end("device_offline"));
    }
    const wireHandle = openPluginCall(getPluginCallConnection(client), {
      conversationId,
      pluginSyncId,
      tool: input.tool,
      arguments: input.arguments ?? {},
      origin: {
        kind: "surface",
        placement: input.surface.placement,
        name: input.surface.name,
        contentId: input.surface.contentId,
        userActivated: input.userActivated,
      },
    });
    // 参数过大等情况下调用在这里已经结束，适配时会当场回调，所以先登记。
    track(wireHandle);
    return adaptWireCallHandle(wireHandle, () => untrack(wireHandle));
  };

  const port: SurfacesPort = {
    registry: base.registry,
    loadFile: (plugin, hash) => base.loadFile(plugin, hash),
    openCall,
  };

  return { port, endCalls };
}

let currentPort: DisposableSurfacesPort = createConsoleSurfacesPort();
const portListeners = new Set<() => void>();

/** 全控制台共用的稳定端口实例（所有会话只拉一次登记表、共享文件缓存）。 */
export function getConsoleSurfacesPort(): SurfacesPort {
  return currentPort;
}

/** 登出或换账号时作废旧端口并换用新对象，丢弃登记表与文件缓存。 */
export function resetConsoleSurfaces(): void {
  const prev = currentPort;
  currentPort = createConsoleSurfacesPort();
  prev.dispose();
  for (const listener of [...portListeners]) listener();
}

onBusinessDataWiped(resetConsoleSurfaces);

function subscribePort(listener: () => void): () => void {
  portListeners.add(listener);
  return () => {
    portListeners.delete(listener);
  };
}

/** 订阅当前账号对应的 `SurfacesPort`；换账号后自动切到新对象。 */
export function useConsoleSurfacesPort(): SurfacesPort {
  return useSyncExternalStore(
    subscribePort,
    getConsoleSurfacesPort,
    getConsoleSurfacesPort,
  );
}

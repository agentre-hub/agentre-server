/**
 * 控制台的界面插件宿主接入（`SurfacesPort`）：
 * - 登记表取自 `GET /v1/plugins/ui`，按账号信号 `AccountChannelSyncVersion` 与重连刷新；
 * - 内容未变时保持同一个 `SurfaceRegistry` 实例且不触发通知；
 * - 只保留当前构建支持的接口版本（`ui.api <= SUPPORTED_SURFACE_API_VERSION`）；
 * - 刷新失败时保留上一份可用登记表，晚到的过期响应一律忽略；
 * - 文件加载只按内容哈希请求 `GET /v1/plugins/files/:sha256`（绝不传路径）并校验 ok 状态；
 * - 登出或切换账号时丢弃登记表与文件缓存并换用新的端口对象，忽略旧账号晚到的应答；
 * - 本阶段不提供 `openCall`，共享包会自动拒绝页面的调用请求。
 */
import { useSyncExternalStore } from "react";
import {
  SurfaceRegistry,
  type SurfaceAction,
  type SurfaceClaim,
  type SurfacePlugin,
  type SurfacePluginInput,
  type SurfacesPort,
} from "@agentre-hub/agentre-ui";

import { subscribeAccountChannel } from "@/hooks/use-account-channel";
import { AccountChannelSyncVersion } from "@/lib/accountChannel";
import { api } from "@/lib/api";
import { onBusinessDataWiped } from "@/lib/localStore";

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

const VALID_SURFACE_ACTIONS = new Set<SurfaceAction>([
  "message",
  "open-link",
  "call",
  "expand",
  "draft",
  "text",
]);

function isSurfaceAction(value: string): value is SurfaceAction {
  return VALID_SURFACE_ACTIONS.has(value as SurfaceAction);
}

function isSurfaceClaim(
  claim: PluginUIClaimDTO | undefined,
): claim is SurfaceClaim {
  return Boolean(
    claim &&
    (claim.placement === "tag" || claim.placement === "fence") &&
    claim.name,
  );
}

function sortedEntries(
  record: Record<string, string> | undefined,
): Record<string, string> {
  if (!record) return {};
  const keys = Object.keys(record).sort();
  const out: Record<string, string> = {};
  for (const key of keys) {
    out[key] = record[key]!;
  }
  return out;
}

function sortedAssets(
  assets: readonly PluginUIFileDTO[] | undefined,
): Record<string, string> {
  if (!assets?.length) return {};
  const pairs: Array<[string, string]> = [];
  for (const item of assets) {
    if (item?.path && item?.sha256) {
      pairs.push([item.path, item.sha256]);
    }
  }
  pairs.sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
  const out: Record<string, string> = {};
  for (const [path, sha256] of pairs) {
    out[path] = sha256;
  }
  return out;
}

function toSurfaceInputs(
  rows: readonly EnabledPluginUIDTO[] | null | undefined,
): SurfacePluginInput<SurfacePlugin>[] {
  if (!rows?.length) return [];
  const inputs: SurfacePluginInput<SurfacePlugin>[] = [];
  for (const row of rows) {
    if (!row || !row.key || !row.ui || !row.ui.entry?.sha256) continue;
    if (
      typeof row.ui.api !== "number" ||
      row.ui.api > SUPPORTED_SURFACE_API_VERSION
    ) {
      continue;
    }
    const claims: SurfaceClaim[] = (row.ui.claims ?? [])
      .filter(isSurfaceClaim)
      .map((c) => ({ placement: c.placement, name: c.name }));
    if (claims.length === 0) continue;

    inputs.push({
      pluginKey: row.key,
      version: row.version,
      entryHash: row.ui.entry.sha256,
      enabled: true,
      claims,
      ref: {
        actions: (row.ui.actions ?? []).filter(isSurfaceAction),
        domains: [...(row.ui.domains ?? [])],
        assets: sortedAssets(row.ui.assets),
        config: sortedEntries(row.config),
      },
    });
  }
  return inputs;
}

export interface DisposableSurfacesPort extends SurfacesPort {
  dispose(): void;
}

/** 构造一份控制台 `SurfacesPort`。登出或换账号时调用 `dispose()` 使在途应答全部作废。 */
export function createConsoleSurfacesPort(): DisposableSurfacesPort {
  let snapshot: SurfaceRegistry<SurfacePlugin> =
    SurfaceRegistry.empty<SurfacePlugin>();
  let fingerprint = "[]";
  let seq = 0;
  let disposed = false;
  let unsubChannel: (() => void) | null = null;
  const listeners = new Set<() => void>();

  const load = async () => {
    if (disposed) return;
    const current = ++seq;
    let res: PluginUIListDTO;
    try {
      res = await api<PluginUIListDTO>("/v1/plugins/ui");
    } catch {
      return;
    }
    if (disposed || current !== seq) return;
    const inputs = toSurfaceInputs(res?.plugins);
    const nextFingerprint = JSON.stringify(inputs);
    if (nextFingerprint === fingerprint) return;
    fingerprint = nextFingerprint;
    snapshot =
      inputs.length === 0
        ? SurfaceRegistry.empty<SurfacePlugin>()
        : SurfaceRegistry.fromPlugins<SurfacePlugin>(inputs);
    for (const listener of [...listeners]) listener();
  };

  const detachChannel = () => {
    unsubChannel?.();
    unsubChannel = null;
  };

  return {
    registry: {
      getSnapshot: () => snapshot,
      subscribe(listener) {
        if (disposed) return () => {};
        listeners.add(listener);
        if (!unsubChannel) {
          unsubChannel = subscribeAccountChannel(
            [AccountChannelSyncVersion],
            () => {
              void load();
            },
          );
          void load();
        }
        return () => {
          listeners.delete(listener);
          if (listeners.size === 0) {
            detachChannel();
          }
        };
      },
    },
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
      seq += 1;
      detachChannel();
      listeners.clear();
      snapshot = SurfaceRegistry.empty<SurfacePlugin>();
      fingerprint = "[]";
    },
  };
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

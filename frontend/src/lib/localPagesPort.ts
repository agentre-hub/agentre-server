/**
 * 控制台侧的 `LocalPagesPort` 实现：
 * - `list()` 经中继调用 `runtimeListSessionProcesses` 取会话进程的监听端口；
 * - `resolve(url)` 经现有端口转发接口（`lib/portForward.ts`）复用或创建映射并申请子域网址；
 * - 端口转发未开启时返回 `port_forward_disabled`；转发域与控制台不同站时不内嵌，返回
 *   `not_same_site` 并附带在新标签页打开的网址；不做桌面端预检，加载超时由共享组件处理。
 */
import type {
  LocalPageEntry,
  LocalPageResolveResult,
  LocalPagesPort,
} from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";

import type { PortForwardStatus } from "@/hooks/use-me";
import {
  allocatePortForwardLink,
  classifyPortForwardError,
  classifyPortForwardLinkError,
  createPortForward,
  listPortForwards,
  setPortForwardEnabled,
  type PortForwardDeclaration,
  type PortForwardLink,
} from "@/lib/portForward";
import { RelayError, type RelayCaller } from "@/lib/relayClient";

export interface LocalPagesPortOps {
  listPortForwards: (fingerprint: string) => Promise<PortForwardDeclaration[]>;
  createPortForward: (
    fingerprint: string,
    target: string,
    name: string,
    insecure: boolean,
  ) => Promise<PortForwardDeclaration>;
  setPortForwardEnabled: (
    fingerprint: string,
    id: string,
    enabled: boolean,
  ) => Promise<PortForwardDeclaration>;
  allocatePortForwardLink: (
    deviceId: number,
    mappingId: string,
  ) => Promise<PortForwardLink>;
}

export interface LocalPagesPortDeps {
  conversationId: string;
  device: { id: number; fingerprint: string } | null;
  deviceOnline: boolean | null;
  client: RelayCaller | null;
  portForward?: PortForwardStatus;
  ops?: LocalPagesPortOps;
}

const DEFAULT_OPS: LocalPagesPortOps = {
  listPortForwards,
  createPortForward,
  setPortForwardEnabled,
  allocatePortForwardLink,
};

function offlineError(): Error & { kind: "offline" } {
  return Object.assign(new Error("device offline"), {
    kind: "offline" as const,
  });
}

function isOfflineRelayError(err: unknown): boolean {
  return (
    err instanceof RelayError &&
    (err.code === -1 || err.timedOut || err.notSent)
  );
}

function isLoopbackHost(host: string): boolean {
  const h = host.toLowerCase();
  return h === "127.0.0.1" || h === "localhost" || h === "::1" || h === "[::1]";
}

function normalizedTarget(u: URL): { target: string; port: number } {
  const port = u.port ? Number(u.port) : u.protocol === "https:" ? 443 : 80;
  const host = isLoopbackHost(u.hostname) ? "127.0.0.1" : u.hostname;
  return {
    target: `${u.protocol}//${host}:${port}`,
    port,
  };
}

function findMatchingMapping(
  list: readonly PortForwardDeclaration[],
  target: string,
  port: number,
  loopback: boolean,
): PortForwardDeclaration | undefined {
  const exact = list.find((m) => m.target === target);
  if (exact) return exact;
  if (loopback) {
    return list.find((m) => {
      if (m.port !== port) return false;
      try {
        const parsed = new URL(m.target);
        return isLoopbackHost(parsed.hostname);
      } catch {
        return false;
      }
    });
  }
  return undefined;
}

function joinForwardUrl(baseUrl: string, parsed: URL): string {
  const base = new URL(baseUrl);
  base.pathname = parsed.pathname;
  base.search = parsed.search;
  base.hash = parsed.hash;
  return base.toString();
}

export function createLocalPagesPort(deps: LocalPagesPortDeps): LocalPagesPort {
  const ops = deps.ops ?? DEFAULT_OPS;

  return {
    async list(): Promise<readonly LocalPageEntry[]> {
      if (!deps.client || deps.deviceOnline === false) {
        throw offlineError();
      }
      try {
        const raw = await deps.client.request(
          rpcMethods.runtimeListSessionProcesses,
          {
            conversationId: deps.conversationId,
            peerFingerprint: "",
          },
        );
        const seen = new Set<number>();
        const entries: LocalPageEntry[] = [];
        for (const proc of raw?.processes ?? []) {
          for (const port of proc.ports ?? []) {
            if (seen.has(port)) continue;
            seen.add(port);
            entries.push({ port, command: proc.command });
          }
        }
        return entries;
      } catch (err: unknown) {
        if (isOfflineRelayError(err)) {
          throw offlineError();
        }
        throw err;
      }
    },

    async resolve(rawUrl: string): Promise<LocalPageResolveResult> {
      if (deps.portForward && !deps.portForward.enabled) {
        return { ok: false, kind: "port_forward_disabled" };
      }
      if (!deps.device || !deps.client || deps.deviceOnline === false) {
        return { ok: false, kind: "offline" };
      }

      let parsed: URL;
      try {
        parsed = new URL(rawUrl);
        if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
          return { ok: false, kind: "unreachable" };
        }
      } catch {
        return { ok: false, kind: "unreachable" };
      }

      const { target, port } = normalizedTarget(parsed);
      const loopback = isLoopbackHost(parsed.hostname);

      let mapping: PortForwardDeclaration | undefined;
      try {
        const existing = await ops.listPortForwards(deps.device.fingerprint);
        mapping = findMatchingMapping(existing, target, port, loopback);
        if (!mapping) {
          try {
            mapping = await ops.createPortForward(
              deps.device.fingerprint,
              target,
              "",
              false,
            );
          } catch (createErr: unknown) {
            if (classifyPortForwardError(createErr).kind === "targetTaken") {
              const refreshed = await ops.listPortForwards(
                deps.device.fingerprint,
              );
              mapping = findMatchingMapping(refreshed, target, port, loopback);
            } else {
              throw createErr;
            }
          }
        }
        if (mapping && !mapping.enabled) {
          mapping = await ops.setPortForwardEnabled(
            deps.device.fingerprint,
            mapping.id,
            true,
          );
        }
      } catch (err: unknown) {
        const failure = classifyPortForwardError(err);
        if (failure.kind === "disconnected") {
          return { ok: false, kind: "offline" };
        }
        return { ok: false, kind: "forward_failed", forwarded: true };
      }

      if (!mapping) {
        return { ok: false, kind: "forward_failed", forwarded: true };
      }

      let link: PortForwardLink;
      try {
        link = await ops.allocatePortForwardLink(deps.device.id, mapping.id);
      } catch (err: unknown) {
        const failure = classifyPortForwardLinkError(err);
        if (failure.kind === "unavailable") {
          return { ok: false, kind: "port_forward_disabled" };
        }
        return { ok: false, kind: "forward_failed", forwarded: true };
      }

      const fullUrl = joinForwardUrl(link.url, parsed);
      if (deps.portForward && !deps.portForward.same_site) {
        return {
          ok: false,
          kind: "not_same_site",
          openUrl: fullUrl,
          forwarded: true,
        };
      }

      return {
        ok: true,
        url: fullUrl,
        openUrl: fullUrl,
        forwarded: true,
      };
    },
  };
}

import { rpcMethods } from "@agentre-hub/agentre-wire";
import { describe, expect, it, vi } from "vitest";

import { ApiError } from "@/lib/api";
import { createLocalPagesPort } from "@/lib/localPagesPort";
import type { PortForwardDeclaration } from "@/lib/portForward";
import { RelayError, type RelayCaller } from "@/lib/relayClient";

function fakeCaller(
  impl: (method: string, params: unknown) => Promise<unknown>,
): RelayCaller {
  return {
    request: vi.fn((method, params) => impl(method.name, params) as never),
  };
}

describe("createLocalPagesPort", () => {
  it("list() 用 runtimeListSessionProcesses 取会话进程端口并去重", async () => {
    const caller = fakeCaller(async (method) => {
      if (method === rpcMethods.runtimeListSessionProcesses.name) {
        return {
          processes: [
            { pid: 10, command: "vite", ports: [5173, 5174] },
            { pid: 11, command: "node", ports: [5173, 3000] },
          ],
        };
      }
      return {};
    });

    const port = createLocalPagesPort({
      conversationId: "conv-1",
      askOrigin: async () => "fp-desktop",
      device: { id: 7, fingerprint: "fp-1" },
      deviceOnline: true,
      client: caller,
      portForward: { enabled: true, same_site: true },
    });

    const entries = await port.list();
    expect(entries).toEqual([
      { port: 5173, command: "vite" },
      { port: 5174, command: "vite" },
      { port: 3000, command: "node" },
    ]);
    expect(caller.request).toHaveBeenCalledWith(
      rpcMethods.runtimeListSessionProcesses,
      { conversationId: "conv-1", peerFingerprint: "fp-desktop" },
    );
  });

  it("设备离线时 list() 抛 offline 错误，resolve() 返回 offline", async () => {
    const port = createLocalPagesPort({
      conversationId: "conv-1",
      askOrigin: async () => "fp-desktop",
      device: { id: 7, fingerprint: "fp-1" },
      deviceOnline: false,
      client: null,
      portForward: { enabled: true, same_site: true },
    });

    await expect(port.list()).rejects.toMatchObject({ kind: "offline" });
    await expect(port.resolve("http://127.0.0.1:5173")).resolves.toEqual({
      ok: false,
      kind: "offline",
    });
  });

  it("端口转发未开启时 resolve() 返回 port_forward_disabled", async () => {
    const port = createLocalPagesPort({
      conversationId: "conv-1",
      askOrigin: async () => "fp-desktop",
      device: { id: 7, fingerprint: "fp-1" },
      deviceOnline: true,
      client: fakeCaller(async () => ({})),
      portForward: { enabled: false, same_site: false },
    });

    await expect(port.resolve("http://127.0.0.1:5173")).resolves.toEqual({
      ok: false,
      kind: "port_forward_disabled",
    });
  });

  it("同站时经端口转发复用或创建映射并返回可内嵌网址（保留路径与查询）", async () => {
    const listPortForwards = vi
      .fn<() => Promise<PortForwardDeclaration[]>>()
      .mockResolvedValue([]);
    const createPortForward = vi
      .fn<() => Promise<PortForwardDeclaration>>()
      .mockResolvedValue({
        id: "42",
        port: 5173,
        target: "http://127.0.0.1:5173",
        name: "",
        enabled: true,
      });
    const setPortForwardEnabled = vi.fn();
    const allocatePortForwardLink = vi.fn().mockResolvedValue({
      prefix: "abc123def456",
      url: "https://abc123def456.fw.example.com",
    });

    const port = createLocalPagesPort({
      conversationId: "conv-1",
      askOrigin: async () => "fp-desktop",
      device: { id: 7, fingerprint: "fp-1" },
      deviceOnline: true,
      client: fakeCaller(async () => ({})),
      portForward: { enabled: true, same_site: true },
      ops: {
        listPortForwards,
        createPortForward,
        setPortForwardEnabled,
        allocatePortForwardLink,
      },
    });

    const res = await port.resolve("http://127.0.0.1:5173/app?tab=1#top");
    expect(res).toEqual({
      ok: true,
      url: "https://abc123def456.fw.example.com/app?tab=1#top",
      openUrl: "https://abc123def456.fw.example.com/app?tab=1#top",
      forwarded: true,
    });
    expect(createPortForward).toHaveBeenCalledWith(
      "fp-1",
      "http://127.0.0.1:5173",
      "",
      false,
    );
    expect(allocatePortForwardLink).toHaveBeenCalledWith(7, "42");
  });

  it("不同站时不内嵌，返回 not_same_site 并给出新标签页打开的网址", async () => {
    const listPortForwards = vi
      .fn<() => Promise<PortForwardDeclaration[]>>()
      .mockResolvedValue([
        {
          id: "99",
          port: 3000,
          target: "http://127.0.0.1:3000",
          name: "dev",
          enabled: true,
        },
      ]);
    const allocatePortForwardLink = vi.fn().mockResolvedValue({
      prefix: "zzz999yyy888",
      url: "https://zzz999yyy888.other-domain.test",
    });

    const port = createLocalPagesPort({
      conversationId: "conv-1",
      askOrigin: async () => "fp-desktop",
      device: { id: 7, fingerprint: "fp-1" },
      deviceOnline: true,
      client: fakeCaller(async () => ({})),
      portForward: { enabled: true, same_site: false },
      ops: {
        listPortForwards,
        createPortForward: vi.fn(),
        setPortForwardEnabled: vi.fn(),
        allocatePortForwardLink,
      },
    });

    const res = await port.resolve("http://127.0.0.1:3000/hello");
    expect(res).toEqual({
      ok: false,
      kind: "not_same_site",
      openUrl: "https://zzz999yyy888.other-domain.test/hello",
      forwarded: true,
    });
  });

  it("分配链接返回 503 时归类为 port_forward_disabled；中继断线归类为 offline", async () => {
    const port503 = createLocalPagesPort({
      conversationId: "conv-1",
      askOrigin: async () => "fp-desktop",
      device: { id: 7, fingerprint: "fp-1" },
      deviceOnline: true,
      client: fakeCaller(async () => ({})),
      portForward: { enabled: true, same_site: true },
      ops: {
        listPortForwards: vi.fn().mockResolvedValue([
          {
            id: "1",
            port: 3000,
            target: "http://127.0.0.1:3000",
            name: "",
            enabled: true,
          },
        ]),
        createPortForward: vi.fn(),
        setPortForwardEnabled: vi.fn(),
        allocatePortForwardLink: vi
          .fn()
          .mockRejectedValue(new ApiError(50300, "disabled", 503)),
      },
    });
    await expect(port503.resolve("http://127.0.0.1:3000")).resolves.toEqual({
      ok: false,
      kind: "port_forward_disabled",
    });

    const portOffline = createLocalPagesPort({
      conversationId: "conv-1",
      askOrigin: async () => "fp-desktop",
      device: { id: 7, fingerprint: "fp-1" },
      deviceOnline: true,
      client: fakeCaller(async () => {
        throw new RelayError(-1, "disconnected");
      }),
      portForward: { enabled: true, same_site: true },
      ops: {
        listPortForwards: vi
          .fn()
          .mockRejectedValue(new RelayError(-1, "disconnected")),
        createPortForward: vi.fn(),
        setPortForwardEnabled: vi.fn(),
        allocatePortForwardLink: vi.fn(),
      },
    });
    await expect(portOffline.list()).rejects.toMatchObject({ kind: "offline" });
    await expect(portOffline.resolve("http://127.0.0.1:3000")).resolves.toEqual(
      { ok: false, kind: "offline" },
    );
  });
});

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "@/lib/api";
import { AccountChannelSyncVersion } from "@/lib/accountChannel";
import {
  createConsoleSurfacesPort,
  getConsoleSurfacesPort,
  resetConsoleSurfaces,
  type EnabledPluginUIDTO,
  type PluginUIListDTO,
} from "@/lib/consoleSurfaces";
import { wipeBusinessData } from "@/lib/localStore";

const signalListeners = new Set<(signalType: string | null) => void>();

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

vi.mock("@/hooks/use-account-channel", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("@/hooks/use-account-channel")>();
  return {
    ...actual,
    subscribeAccountChannel: vi.fn(
      (types: readonly string[], refresh: () => void) => {
        const typeSet = new Set(types);
        const handler = (signalType: string | null) => {
          if (signalType === null || typeSet.has(signalType)) refresh();
        };
        signalListeners.add(handler);
        return () => {
          signalListeners.delete(handler);
        };
      },
    ),
  };
});

const mockedApi = vi.mocked(api);

function emitChannel(signalType: string | null) {
  for (const listener of [...signalListeners]) listener(signalType);
}

function sampleList(overrides?: Partial<EnabledPluginUIDTO>): PluginUIListDTO {
  return {
    plugins: [
      {
        sync_id: "plg-demo",
        key: "demo-surface",
        name: "Demo Surface",
        version: "1.0.0",
        ui: {
          api: 1,
          entry: { path: "index.html", sha256: "hash-entry-1", size: 128 },
          assets: [{ path: "bundle.js", sha256: "hash-asset-1", size: 256 }],
          claims: [{ placement: "tag", name: "demo-box" }],
          actions: ["message", "draft"],
          domains: ["https://example.com"],
        },
        config: { mode: "compact" },
        ...(overrides ?? {}),
      },
    ],
  };
}

async function flushMicrotasks() {
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
}

describe("consoleSurfaces", () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    signalListeners.clear();
    mockedApi.mockReset();
    resetConsoleSurfaces();
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
    resetConsoleSurfaces();
  });

  it("loads supported plugins from /v1/plugins/ui, filters unsupported api versions, and omits openCall", async () => {
    mockedApi.mockResolvedValue({
      plugins: [
        ...sampleList().plugins!,
        {
          sync_id: "plg-future",
          key: "future-surface",
          name: "Future",
          version: "2.0.0",
          ui: {
            api: 2,
            entry: { path: "index.html", sha256: "hash-future", size: 64 },
            claims: [{ placement: "tag", name: "future-box" }],
            actions: ["message"],
          },
        },
      ],
    });

    const port = createConsoleSurfacesPort();
    expect(port.openCall).toBeUndefined();

    const onChange = vi.fn();
    const unsub = port.registry.subscribe(onChange);
    await flushMicrotasks();

    expect(mockedApi).toHaveBeenCalledWith("/v1/plugins/ui");
    expect(onChange).toHaveBeenCalledTimes(1);
    const reg = port.registry.getSnapshot();
    const entry = reg.get("tag", "demo-box");
    expect(entry).toBeDefined();
    expect(entry?.pluginKey).toBe("demo-surface");
    expect(entry?.entryHash).toBe("hash-entry-1");
    expect(entry?.ref.assets).toEqual({ "bundle.js": "hash-asset-1" });
    expect(entry?.ref.actions).toEqual(["message", "draft"]);
    expect(entry?.ref.config).toEqual({ mode: "compact" });
    expect(reg.get("tag", "future-box")).toBeUndefined();

    unsub();
  });

  it("refreshes on AccountChannelSyncVersion (disable then enable) and on reconnect", async () => {
    mockedApi
      .mockResolvedValueOnce(sampleList())
      .mockResolvedValueOnce({ plugins: [] })
      .mockResolvedValueOnce(sampleList());

    const port = createConsoleSurfacesPort();
    const onChange = vi.fn();
    const unsub = port.registry.subscribe(onChange);
    await flushMicrotasks();
    expect(port.registry.getSnapshot().get("tag", "demo-box")).toBeDefined();

    // Disable plugin via sync_version signal
    emitChannel(AccountChannelSyncVersion);
    await flushMicrotasks();
    expect(port.registry.getSnapshot().get("tag", "demo-box")).toBeUndefined();

    // Re-enable picked up after reconnect (null signal)
    emitChannel(null);
    await flushMicrotasks();
    expect(port.registry.getSnapshot().get("tag", "demo-box")).toBeDefined();
    expect(onChange).toHaveBeenCalledTimes(3);

    unsub();
  });

  it("keeps the exact same registry object identity when refresh content is unchanged", async () => {
    mockedApi
      .mockResolvedValueOnce(sampleList())
      .mockResolvedValueOnce(sampleList());

    const port = createConsoleSurfacesPort();
    const onChange = vi.fn();
    const unsub = port.registry.subscribe(onChange);
    await flushMicrotasks();
    const first = port.registry.getSnapshot();

    emitChannel(AccountChannelSyncVersion);
    await flushMicrotasks();
    expect(port.registry.getSnapshot()).toBe(first);
    expect(onChange).toHaveBeenCalledTimes(1);

    unsub();
  });

  it("keeps the last good registry when refresh fails", async () => {
    mockedApi
      .mockResolvedValueOnce(sampleList())
      .mockRejectedValueOnce(new Error("network down"));

    const port = createConsoleSurfacesPort();
    const onChange = vi.fn();
    const unsub = port.registry.subscribe(onChange);
    await flushMicrotasks();
    const good = port.registry.getSnapshot();

    emitChannel(AccountChannelSyncVersion);
    await flushMicrotasks();
    expect(port.registry.getSnapshot()).toBe(good);
    expect(onChange).toHaveBeenCalledTimes(1);

    unsub();
  });

  it("ignores stale out-of-order refresh responses", async () => {
    let resolveFirst!: (val: PluginUIListDTO) => void;
    let resolveSecond!: (val: PluginUIListDTO) => void;
    mockedApi
      .mockImplementationOnce(
        () => new Promise<PluginUIListDTO>((r) => (resolveFirst = r)),
      )
      .mockImplementationOnce(
        () => new Promise<PluginUIListDTO>((r) => (resolveSecond = r)),
      );

    const port = createConsoleSurfacesPort();
    const unsub = port.registry.subscribe(() => {});

    // Trigger second refresh before first finishes
    emitChannel(AccountChannelSyncVersion);

    resolveSecond({ plugins: [] });
    await flushMicrotasks();
    expect(port.registry.getSnapshot().get("tag", "demo-box")).toBeUndefined();

    // Late first response must be ignored
    resolveFirst(sampleList());
    await flushMicrotasks();
    expect(port.registry.getSnapshot().get("tag", "demo-box")).toBeUndefined();

    unsub();
  });

  it("drops registry and swaps port object on logout/account switch, ignoring late answers from previous account", async () => {
    let resolveOld!: (val: PluginUIListDTO) => void;
    mockedApi.mockImplementationOnce(
      () => new Promise<PluginUIListDTO>((r) => (resolveOld = r)),
    );

    const oldPort = getConsoleSurfacesPort();
    const oldListener = vi.fn();
    const unsubOld = oldPort.registry.subscribe(oldListener);

    await wipeBusinessData();
    const newPort = getConsoleSurfacesPort();
    expect(newPort).not.toBe(oldPort);

    // Late answer for previous account must be ignored
    resolveOld(sampleList());
    await flushMicrotasks();
    expect(
      oldPort.registry.getSnapshot().get("tag", "demo-box"),
    ).toBeUndefined();
    expect(
      newPort.registry.getSnapshot().get("tag", "demo-box"),
    ).toBeUndefined();
    expect(oldListener).not.toHaveBeenCalled();

    unsubOld();
  });

  it("loadFile fetches by hash only and rejects on 404", async () => {
    const htmlBytes = new TextEncoder().encode("<html>demo</html>").buffer;
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(htmlBytes, { status: 200 }))
      .mockResolvedValueOnce(new Response("not found", { status: 404 }));
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    const port = createConsoleSurfacesPort();
    const fakePlugin = {
      pluginKey: "demo-surface",
      version: "1.0.0",
      entryHash: "abc123",
      enabled: true,
      claims: [{ placement: "tag" as const, name: "demo-box" }],
      ref: { actions: [], domains: [], assets: {}, config: {} },
    };

    const buf = await port.loadFile(fakePlugin, "abc123");
    expect(new TextDecoder().decode(buf)).toBe("<html>demo</html>");
    expect(fetchMock).toHaveBeenCalledWith(
      "/v1/plugins/files/abc123",
      expect.objectContaining({ credentials: "include" }),
    );

    await expect(port.loadFile(fakePlugin, "missing-hash")).rejects.toThrow();
  });
});

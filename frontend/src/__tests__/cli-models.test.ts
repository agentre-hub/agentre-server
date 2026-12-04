import { rpcMethods } from "@agentre-hub/agentre-wire";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "@/lib/api";
import {
  deviceCLIPath,
  listCLIModelsOn,
  resetCLIModelsCache,
} from "@/lib/cliModels";
import { relayClientPool } from "@/lib/relayClientPool";
import { ensureRelayTicket } from "@/lib/relayTicket";

const relay = vi.hoisted(() => ({
  connect: vi.fn(),
  request: vi.fn(),
  close: vi.fn(),
}));

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("@/lib/relayTicket", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/relayTicket")>();
  return { ...actual, ensureRelayTicket: vi.fn() };
});
vi.mock("@/lib/relayClient", () => ({
  RelayClient: class {
    connect = relay.connect;
    request = relay.request;
    close = relay.close;
  },
}));

const mockedApi = vi.mocked(api);

const profile = {
  sync_id: "b-codex",
  type: "codex",
  env_json: '{"A":"1"}',
  reasoning_effort: "high",
  config: { defaultPermissionMode: "plan" },
};

const wireResponse = {
  models: [
    {
      value: "gpt-x",
      displayName: "GPT X",
      modelId: "gpt-x-1",
      group: "g",
      legacy: true,
    },
  ],
  effectiveValue: "gpt-x",
  effectiveModelId: "gpt-x-1",
};

beforeEach(() => {
  relayClientPool.closeAll();
  resetCLIModelsCache();
  mockedApi.mockReset();
  relay.connect.mockReset().mockResolvedValue(undefined);
  relay.request.mockReset().mockResolvedValue(wireResponse);
  relay.close.mockReset();
  vi.mocked(ensureRelayTicket).mockResolvedValue({
    accessToken: "t",
    expiresAt: Date.now() + 120_000,
    peerFingerprint: "browser-fp",
    clientName: "Browser",
  });
});

describe("listCLIModelsOn", () => {
  it("encodes the request and maps the response to a catalog", async () => {
    const catalog = await listCLIModelsOn(
      "fp-1",
      profile,
      { refresh: false },
      "/opt/codex",
    );

    expect(relay.request).toHaveBeenCalledWith(rpcMethods.cliModelsList, {
      backendType: "codex",
      cliPath: "/opt/codex",
      envJson: '{"A":"1"}',
      defaultPermissionMode: "plan",
      reasoningEffort: "high",
    });
    expect(catalog).toEqual({
      models: [
        {
          value: "gpt-x",
          label: "GPT X",
          modelId: "gpt-x-1",
          group: "g",
          legacy: true,
        },
      ],
      effectiveValue: "gpt-x",
      effectiveModelId: "gpt-x-1",
    });
  });

  it("serves repeat calls from cache and lets refresh bypass and replace it", async () => {
    const call = (refresh: boolean) =>
      listCLIModelsOn("fp-1", profile, { refresh }, "");
    await call(false);
    await call(false);
    expect(relay.request).toHaveBeenCalledTimes(1);

    relay.request.mockResolvedValue({ ...wireResponse, models: [] });
    const refreshed = await call(true);
    expect(relay.request).toHaveBeenCalledTimes(2);
    expect(refreshed.models).toEqual([]);
    expect((await call(false)).models).toEqual([]);
    expect(relay.request).toHaveBeenCalledTimes(2);
  });

  it("keys the cache by device and profile", async () => {
    await listCLIModelsOn("fp-1", profile, { refresh: false }, "");
    await listCLIModelsOn("fp-2", profile, { refresh: false }, "");
    expect(relay.request).toHaveBeenCalledTimes(2);
  });

  // 规格「模型列表与解析的获取」：引擎配置变化（CLI 路径、环境变量、绑定）使缓存失效。
  it.each([
    ["the CLI path", { ...profile }, "/other/codex"],
    ["the environment", { ...profile, env_json: '{"A":"2"}' }, ""],
    ["the binding", { ...profile, provider_key: "prov-1" }, ""],
  ])(
    "Given a cached catalog, When %s changes, Then the next list asks the CLI again",
    async (_what, changed, cliPath) => {
      await listCLIModelsOn("fp-1", profile, { refresh: false }, "");
      relay.request.mockResolvedValue({ ...wireResponse, models: [] });

      const next = await listCLIModelsOn(
        "fp-1",
        changed,
        { refresh: false },
        cliPath,
      );

      expect(relay.request).toHaveBeenCalledTimes(2);
      expect(next.models).toEqual([]);
    },
  );

  it("passes relay errors through unchanged and does not cache them", async () => {
    relay.request.mockRejectedValueOnce(new Error("cli exploded"));
    await expect(
      listCLIModelsOn("fp-1", profile, { refresh: false }, ""),
    ).rejects.toThrow("cli exploded");
    await expect(
      listCLIModelsOn("fp-1", profile, { refresh: false }, ""),
    ).resolves.toBeTruthy();
  });
});

describe("deviceCLIPath", () => {
  it("picks the override for that runtime on that device, and empty when none is set", async () => {
    mockedApi.mockResolvedValue({
      cli_paths: [
        { runtime: "codex", fingerprint: "fp-other", cli_path: "/other/codex" },
        { runtime: "claudecode", fingerprint: "fp-1", cli_path: "/x/claude" },
        { runtime: "codex", fingerprint: "fp-1", cli_path: "/custom/codex" },
      ],
    });

    await expect(deviceCLIPath("fp-1", "codex")).resolves.toBe("/custom/codex");
    await expect(deviceCLIPath("fp-1", "piagent")).resolves.toBe("");
    expect(mockedApi).toHaveBeenCalledWith("/v1/engine/device-cli-paths");
  });

  it("propagates a failed read instead of treating it as no override", async () => {
    mockedApi.mockRejectedValue(new Error("read failed"));
    await expect(deviceCLIPath("fp-1", "codex")).rejects.toThrow("read failed");
  });
});

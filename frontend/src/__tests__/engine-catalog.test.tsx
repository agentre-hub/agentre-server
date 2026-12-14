import { renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "@/lib/api";
import { useEngineCatalog } from "@/lib/engineCatalog";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

const mockedApi = vi.mocked(api);

beforeEach(() => {
  mockedApi.mockReset();
});

// 账号侧的引擎目录：供应商 + 引擎配置（规格 2026-11-25 决策 2）。
describe("useEngineCatalog", () => {
  it("reads providers and engine profiles, never the removed per-device endpoint", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/engine/providers")
        return {
          providers: [
            {
              provider_key: "p1",
              name: "Anthropic",
              type: "anthropic",
              default_model_key: "m-text",
              enabled: true,
              models: [
                {
                  model_key: "m-text",
                  model_id: "deepseek-r1",
                  name: "DeepSeek R1",
                  enabled: true,
                  text_only: true,
                },
                {
                  model_key: "m-vl",
                  model_id: "claude-sonnet",
                  name: "Claude Sonnet",
                  enabled: true,
                },
              ],
            },
          ],
        };
      if (path === "/v1/engine/profiles")
        return {
          profiles: [
            {
              sync_id: "eng-1",
              name: "Claude",
              type: "claudecode",
              provider_key: "p1",
              model_key: "",
              env_json: "{}",
              reasoning_effort: "high",
              config: {},
              account_default: true,
              agent_count: 0,
            },
          ],
        };
      throw new Error(`unexpected api call: ${path}`);
    });

    const { result } = renderHook(() => useEngineCatalog());

    await waitFor(() => expect(result.current.providers).toHaveLength(1));
    expect(result.current.profiles.map((b) => b.sync_id)).toEqual(["eng-1"]);
    expect(result.current.profiles[0].reasoning_effort).toBe("high");
    expect(result.current.catalog[0].providerKey).toBe("p1");
    expect(result.current.catalog[0].models).toEqual([
      expect.objectContaining({ modelKey: "m-text", textOnly: true }),
      expect.objectContaining({ modelKey: "m-vl", textOnly: undefined }),
    ]);
    expect(result.current.catalog[0].defaultModel?.textOnly).toBe(true);
    expect(mockedApi).not.toHaveBeenCalledWith("/v1/engine/backends");
  });
});

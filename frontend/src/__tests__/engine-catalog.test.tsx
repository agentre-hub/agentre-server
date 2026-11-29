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

// 账号侧的引擎目录：供应商 + 引擎配置（规格 2026-11-25 决策 2，旧的按设备后端端点已删）。
describe("useEngineCatalog", () => {
  it("reads providers and engine profiles, never the removed backend endpoint", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/v1/engine/providers")
        return {
          providers: [
            {
              provider_key: "p1",
              name: "Anthropic",
              type: "anthropic",
              default_model_key: "",
              enabled: true,
              models: [],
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
    expect(result.current.backends.map((b) => b.sync_id)).toEqual(["eng-1"]);
    expect(result.current.backends[0].reasoning_effort).toBe("high");
    expect(result.current.catalog[0].providerKey).toBe("p1");
    expect(mockedApi).not.toHaveBeenCalledWith("/v1/engine/backends");
  });
});

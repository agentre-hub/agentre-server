import { afterEach, expect, it, vi } from "vitest";

import { api } from "@/lib/api";
import { consolePluginNames } from "@/lib/pluginNames";
import { createServerTranscriptPorts } from "@/lib/transcriptPorts";

vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  api: vi.fn(),
}));

vi.mock("@/lib/accountChannel", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/accountChannel")>()),
  startAccountChannel: vi.fn(() => ({ stop: () => {} })),
}));

afterEach(() => vi.clearAllMocks());

it("转录里第一处用到插件名时才读账号的插件，按插件键给出显示名", async () => {
  vi.mocked(api).mockResolvedValue({
    plugins: [
      { sync_id: "p1", version: 1, payload: { key: "gh", name: "GitHub" } },
    ],
  });
  const ports = createServerTranscriptPorts({
    submitToolPermission: vi.fn(),
    submitAnswer: vi.fn(),
    submitToolApproval: vi.fn(),
  });
  expect(ports.pluginNames).toBe(consolePluginNames);
  expect(api).not.toHaveBeenCalled();

  const stop = ports.pluginNames!.subscribe(() => {});
  await vi.waitFor(() =>
    expect(ports.pluginNames!.getSnapshot().get("gh")).toBe("GitHub"),
  );
  expect(vi.mocked(api).mock.calls.map(([path]) => path)).toEqual([
    "/v1/workspace/plugins",
  ]);
  stop();
});

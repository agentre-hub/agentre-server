import { beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "@/lib/api";
import { attentionRoster, fetchAttentionCounts } from "@/lib/attentionCount";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

const mockedApi = vi.mocked(api);

beforeEach(() => {
  mockedApi.mockReset();
  attentionRoster.invalidate();
});

describe("在线等待数", () => {
  it("解析 needs_attention_online", async () => {
    mockedApi.mockResolvedValueOnce({
      needs_attention: 3,
      needs_attention_online: 2,
      unread: 1,
    });

    await expect(fetchAttentionCounts()).resolves.toEqual({
      needsAttention: 3,
      needsAttentionOnline: 2,
      unread: 1,
    });
  });
});

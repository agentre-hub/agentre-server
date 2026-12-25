import { IDBFactory, IDBKeyRange } from "fake-indexeddb";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "@/lib/api";
import { attentionRoster, fetchAttentionCounts } from "@/lib/attentionCount";
import { accountStore, bindAccount } from "@/lib/localStore";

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
  it("解析后端新增的 needs_attention_online", async () => {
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

  it("旧版后端没有这一格时回落到 needs_attention", async () => {
    mockedApi.mockResolvedValueOnce({ needs_attention: 3, unread: 1 });

    await expect(fetchAttentionCounts()).resolves.toEqual({
      needsAttention: 3,
      needsAttentionOnline: 3,
      unread: 1,
    });
  });
});

describe("本机存储里的旧计数", () => {
  const g = globalThis as Record<string, unknown>;

  beforeEach(() => {
    g.indexedDB = new IDBFactory();
    g.IDBKeyRange = IDBKeyRange;
    bindAccount(1);
  });

  afterEach(() => {
    bindAccount(null);
    delete g.indexedDB;
    delete g.IDBKeyRange;
  });

  it("没有 needsAttentionOnline 的旧值不会产出 undefined/NaN", async () => {
    await accountStore.put("roster-attention", "latest", {
      needsAttention: 2,
      unread: 1,
    });

    const stored = await attentionRoster.stored();

    expect(stored).toEqual({
      needsAttention: 2,
      needsAttentionOnline: 2,
      unread: 1,
    });
    expect(Number.isNaN(stored!.needsAttentionOnline)).toBe(false);
  });
});

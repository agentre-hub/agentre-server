import { beforeEach, describe, expect, it, vi } from "vitest";
import { MAX_SURFACE_VALUES_BYTES } from "@agentre-hub/agentre-ui";

import {
  clearAllLocalDrafts,
  loadLocalDraft,
  MAX_LOCAL_DRAFTS,
  saveLocalDraft,
} from "@/lib/localDrafts";
import {
  clearConversationSurfaceDrafts,
  createConsoleSurfaceDraftsPort,
} from "@/lib/surfaceDrafts";
import { wipeBusinessData } from "@/lib/localStore";

const idA = { message: 1, surface: "tag:demo-box", index: 0, digest: "d1" };
const idB = { message: 1, surface: "tag:demo-box", index: 1, digest: "d2" };

describe("console surface drafts (localStorage + LRU)", () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it("isolates drafts per conversation id even with constant sessionId, and clears on null or empty", () => {
    const portA = createConsoleSurfaceDraftsPort("conv-a");
    const portB = createConsoleSurfaceDraftsPort("conv-b");

    portA.save(1, idA, { count: 4 });
    portB.save(1, idA, { count: 9 });

    expect(portA.load(1, idA)).toEqual({ count: 4 });
    expect(portB.load(1, idA)).toEqual({ count: 9 });

    portA.save(1, idA, null);
    expect(portA.load(1, idA)).toBeUndefined();
    expect(portB.load(1, idA)).toEqual({ count: 9 });

    portB.save(1, idA, {});
    expect(portB.load(1, idA)).toBeUndefined();
  });

  it("clears only the deleted conversation's drafts", () => {
    const portA = createConsoleSurfaceDraftsPort("conv-a");
    const portB = createConsoleSurfaceDraftsPort("conv-b");

    portA.save(1, idA, { a: 1 });
    portA.save(1, idB, { a: 2 });
    portB.save(1, idA, { b: 1 });

    clearConversationSurfaceDrafts("conv-a");

    expect(portA.load(1, idA)).toBeUndefined();
    expect(portA.load(1, idB)).toBeUndefined();
    expect(portB.load(1, idA)).toEqual({ b: 1 });
  });

  it("clears all drafts on logout/account switch while preserving unrelated localStorage keys", async () => {
    localStorage.setItem("theme", "dark");
    const portA = createConsoleSurfaceDraftsPort("conv-a");
    portA.save(1, idA, { x: 1 });
    saveLocalDraft("review-input:r1", { body: "note" });

    await wipeBusinessData();

    expect(portA.load(1, idA)).toBeUndefined();
    expect(loadLocalDraft("review-input:r1")).toBeUndefined();
    expect(localStorage.getItem("theme")).toBe("dark");
  });

  it("enforces MAX_SURFACE_VALUES_BYTES size cap and LRU eviction at MAX_LOCAL_DRAFTS", () => {
    const port = createConsoleSurfaceDraftsPort("conv-cap");
    const oversized = { text: "x".repeat(MAX_SURFACE_VALUES_BYTES + 10) };
    port.save(1, idA, oversized);
    expect(port.load(1, idA)).toBeUndefined();

    // Fill MAX_LOCAL_DRAFTS entries, touch entry 0, then add one more -> entry 1 evicted, entry 0 kept
    for (let i = 0; i < MAX_LOCAL_DRAFTS; i += 1) {
      saveLocalDraft(`k:${i}`, { i });
    }
    expect(loadLocalDraft("k:0")).toEqual({ i: 0 });
    saveLocalDraft("k:overflow", { i: -1 });

    expect(loadLocalDraft("k:0")).toEqual({ i: 0 });
    expect(loadLocalDraft("k:1")).toBeUndefined();
    expect(loadLocalDraft("k:overflow")).toEqual({ i: -1 });
  });

  it("degrades silently on corrupt JSON or storage errors", () => {
    localStorage.setItem("agentre:local-draft:bad", "{corrupt");
    expect(loadLocalDraft("bad")).toBeUndefined();

    const getSpy = vi
      .spyOn(Storage.prototype, "getItem")
      .mockImplementation(() => {
        throw new Error("SecurityError");
      });
    const setSpy = vi
      .spyOn(Storage.prototype, "setItem")
      .mockImplementation(() => {
        throw new Error("QuotaExceededError");
      });
    try {
      expect(loadLocalDraft("any")).toBeUndefined();
      expect(() => saveLocalDraft("any", { a: 1 })).not.toThrow();
      expect(() => clearAllLocalDrafts()).not.toThrow();
    } finally {
      getSpy.mockRestore();
      setSpy.mockRestore();
    }
  });
});

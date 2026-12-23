import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  API_TIMEOUT_MS,
  ApiError,
  ApiTimeoutError,
  api,
  setCsrfToken,
  setUnauthorizedHandler,
} from "@/lib/api";

beforeEach(() => {
  setCsrfToken("csrf-1");
  setUnauthorizedHandler(null);
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  setCsrfToken(null);
  setUnauthorizedHandler(null);
});

describe("api()", () => {
  it("times out after default API_TIMEOUT_MS when no timeoutMs override is given", async () => {
    vi.useFakeTimers();
    vi.spyOn(globalThis, "fetch").mockImplementation(
      (_input, init) =>
        new Promise((_resolve, reject) => {
          init?.signal?.addEventListener("abort", () => {
            reject(init.signal?.reason ?? new Error("aborted"));
          });
        }),
    );

    const req = api("/v1/slow");
    const caught = req.catch((e: unknown) => e);
    await vi.advanceTimersByTimeAsync(API_TIMEOUT_MS + 10);
    const err = await caught;
    expect(err).toBeInstanceOf(ApiTimeoutError);
    expect((err as ApiTimeoutError).timeoutMs).toBe(API_TIMEOUT_MS);
  });

  it("honours a custom per-request timeoutMs longer than the default and aborts if exceeded", async () => {
    vi.useFakeTimers();
    let resolveFetch!: (res: Response) => void;
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockImplementationOnce(
        () =>
          new Promise<Response>((resolve) => {
            resolveFetch = resolve;
          }),
      )
      .mockImplementationOnce(
        (_input, init) =>
          new Promise((_resolve, reject) => {
            init?.signal?.addEventListener("abort", () => {
              reject(init.signal?.reason ?? new Error("aborted"));
            });
          }),
      );

    // 1. Succeeds after 125s when timeoutMs is 180s
    const longReq = api<{ ok: boolean }>("/v1/plugins/install", {
      method: "POST",
      body: JSON.stringify({ key: "demo" }),
      timeoutMs: 180_000,
    });
    await vi.advanceTimersByTimeAsync(125_000);
    resolveFetch(
      new Response(JSON.stringify({ code: 0, msg: "ok", data: { ok: true } }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );
    await expect(longReq).resolves.toEqual({ ok: true });
    // timeoutMs must not be forwarded as a fetch option
    expect("timeoutMs" in (fetchSpy.mock.calls[0][1] ?? {})).toBe(false);

    // 2. Aborts after custom timeoutMs (180s)
    const timedOutReq = api("/v1/plugins/install", {
      method: "POST",
      body: JSON.stringify({ key: "demo" }),
      timeoutMs: 180_000,
    });
    const caught = timedOutReq.catch((e: unknown) => e);
    await vi.advanceTimersByTimeAsync(180_010);
    const err = await caught;
    expect(err).toBeInstanceOf(ApiTimeoutError);
    expect((err as ApiTimeoutError).timeoutMs).toBe(180_000);
  });

  it("invokes unauthorizedHandler on 401 even when custom timeoutMs is set", async () => {
    const onUnauth = vi.fn();
    setUnauthorizedHandler(onUnauth);
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(JSON.stringify({ code: 30004, msg: "unauthorized" }), {
        status: 401,
        headers: { "Content-Type": "application/json" },
      }),
    );

    await expect(
      api("/v1/plugins/install", { method: "POST", timeoutMs: 180_000 }),
    ).rejects.toBeInstanceOf(ApiError);
    expect(onUnauth).toHaveBeenCalledTimes(1);
  });
});

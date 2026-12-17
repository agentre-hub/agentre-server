import { afterEach, describe, expect, it, vi } from "vitest";

import { uploadReviewAttachment } from "@/lib/reviews";

/** 最小的 XHR 替身：send 时按预设状态码与响应体回 onload。 */
function stubXhr(status: number, responseText: string) {
  class FakeXhr {
    status = 0;
    responseText = "";
    upload = {};
    withCredentials = false;
    onload: (() => void) | null = null;
    onerror: (() => void) | null = null;
    onabort: (() => void) | null = null;
    open() {}
    setRequestHeader() {}
    send() {
      this.status = status;
      this.responseText = responseText;
      queueMicrotask(() => this.onload?.());
    }
  }
  vi.stubGlobal("XMLHttpRequest", FakeXhr);
}

describe("uploadReviewAttachment", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("服务端 507 quota：以 reason=quotaFull 拒绝，界面才会显示「托管空间已满」", async () => {
    stubXhr(507, JSON.stringify({ error: "quota", used: 10, limit: 10 }));
    const file = new File(["hello"], "a.txt", { type: "text/plain" });
    const err = await uploadReviewAttachment(file).then(
      () => null,
      (e: unknown) => e,
    );
    expect(err).toMatchObject({ reason: "quotaFull" });
  });

  it("其他失败不带 quotaFull", async () => {
    stubXhr(400, JSON.stringify({ error: "hash_mismatch" }));
    const file = new File(["hello"], "a.txt", { type: "text/plain" });
    const err = await uploadReviewAttachment(file).then(
      () => null,
      (e: unknown) => e,
    );
    expect(err).toBeInstanceOf(Error);
    expect((err as { reason?: unknown }).reason).toBeUndefined();
  });
});

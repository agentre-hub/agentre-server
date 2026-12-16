import { createHash } from "node:crypto";
import { describe, expect, it } from "vitest";

import { sha256Hex } from "@/lib/sha256";

describe("sha256Hex", () => {
  it("matches NIST FIPS 180-4 test vectors and UTF-8 HTML", () => {
    expect(sha256Hex("")).toBe(
      "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
    );
    expect(sha256Hex("abc")).toBe(
      "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
    );
    expect(
      sha256Hex("abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq"),
    ).toBe("248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1");
    // UTF-8 中文 HTML 必须按 UTF-8 字节编码，与服务端 sha256.Sum256([]byte(html)) 逐字节一致。
    const utf8Html = "<h1>你好，世界</h1><p>🚀</p>";
    expect(sha256Hex(utf8Html)).toBe(
      createHash("sha256").update(utf8Html, "utf8").digest("hex"),
    );
  });
});

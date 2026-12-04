import { describe, expect, it } from "vitest";

import { ErrCodeProviderLeaseUnavailable } from "@agentre-hub/agentre-wire";

import i18n from "@/i18n";
import { RelayError } from "@/lib/relayClient";
import {
  readSyncVersions,
  syncVersionMismatchText,
  syncVersionsOf,
} from "@/lib/syncVersionMismatch";
import { syncVersionsDetails } from "./helpers/sync-versions";

/**
 * -32009：agentred 与 server 的同步契约版本不一致。details 是一个
 * `google.protobuf.Struct`，两端各自报自己的版本；读不出来就说「版本未知」，
 * 从不解析那句 message。
 */

describe("readSyncVersions", () => {
  it("Given both versions in the details, When read, Then both come out", () => {
    expect(
      readSyncVersions(
        syncVersionsDetails({
          server_version: "0.2.0",
          agentred_version: "0.1.0",
        }),
      ),
    ).toEqual({ server: "0.2.0", agentred: "0.1.0" });
  });

  it("Given an empty server version, When read, Then the versions are unknown", () => {
    expect(
      readSyncVersions(
        syncVersionsDetails({ server_version: "", agentred_version: "0.1.0" }),
      ),
    ).toBeNull();
  });

  it("Given missing details, When read, Then the versions are unknown", () => {
    expect(readSyncVersions(undefined)).toBeNull();
    expect(readSyncVersions(null)).toBeNull();
    expect(readSyncVersions(new Uint8Array())).toBeNull();
  });

  it("Given damaged bytes, When read, Then the versions are unknown instead of throwing", () => {
    expect(readSyncVersions(new Uint8Array([0xff, 0x00, 0x12]))).toBeNull();
  });

  it("Given a field that is not a string, When read, Then the versions are unknown", () => {
    expect(
      readSyncVersions(
        syncVersionsDetails({ server_version: 2, agentred_version: "0.1.0" }),
      ),
    ).toBeNull();
  });
});

describe("syncVersionsOf", () => {
  it("Given a -32009 RelayError, When read, Then the two versions come from its details", () => {
    const err = new RelayError(
      -32009,
      "sync version mismatch",
      syncVersionsDetails({
        server_version: "0.2.0",
        agentred_version: "0.1.0",
      }),
    );
    expect(syncVersionsOf(err)).toEqual({ server: "0.2.0", agentred: "0.1.0" });
  });

  it("Given another code carrying the same details, When read, Then it is not a sync version mismatch", () => {
    const err = new RelayError(
      ErrCodeProviderLeaseUnavailable,
      "lease unavailable",
      syncVersionsDetails({
        server_version: "0.2.0",
        agentred_version: "0.1.0",
      }),
    );
    expect(syncVersionsOf(err)).toBeNull();
  });
});

describe("syncVersionMismatchText", () => {
  it("Given both versions, When translated, Then the sentence names both and says they must match, in both languages", async () => {
    await i18n.changeLanguage("en");
    expect(
      syncVersionMismatchText({ server: "0.2.0", agentred: "0.1.0" }),
    ).toBe(
      "agentred and the server use different versions: the server uses 0.2.0, agentred uses 0.1.0. Both sides must use the same version.",
    );

    await i18n.changeLanguage("zh-CN");
    expect(
      syncVersionMismatchText({ server: "0.2.0", agentred: "0.1.0" }),
    ).toBe(
      "agentred 与 server 版本不一致：server 使用 0.2.0，agentred 使用 0.1.0。两端需要使用同一版本。",
    );
  });

  it("Given unknown versions, When translated, Then no empty version is shown, in both languages", async () => {
    await i18n.changeLanguage("en");
    expect(syncVersionMismatchText(null)).toBe(
      "agentred and the server use different versions. Both sides must use the same version.",
    );

    await i18n.changeLanguage("zh-CN");
    expect(syncVersionMismatchText(null)).toBe(
      "agentred 与 server 版本不一致。两端需要使用同一版本。",
    );
  });
});

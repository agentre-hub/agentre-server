import { fromBinary } from "@bufbuild/protobuf";
import { StructSchema, type Struct } from "@bufbuild/protobuf/wkt";
import { ErrCodeSyncVersionMismatch } from "@agentre-hub/agentre-wire";

import i18n from "@/i18n";

/**
 * -32009：agentred 与 server 的同步契约版本不一致（规格 2026-11-30「协议与同步版本」）。
 *
 * agentred 在需要账号数据的那一步才答它（一轮对话、供应商测试、模型发现），再试一次
 * 不会换个答案 —— 只会在两端都换到同一版本之后成功。
 *
 * 两端的版本在 `RelayError.raw` 的 details 里：一个 `google.protobuf.Struct`，字段
 * `server_version` / `agentred_version`（空串 = 那一端没报）。**从不解析 message**：
 * 那是给诊断看的英文原文，措辞的主人不在本仓。
 *
 * 缺 details、空 details、解不开、字段不是字符串或为空，一律按「版本未知」处理 ——
 * 界面上只说两端不一致，绝不印一个空版本号。
 */
export interface SyncVersions {
  server: string;
  agentred: string;
}

function stringField(details: Struct, key: string): string | null {
  const kind = details.fields[key]?.kind;
  return kind?.case === "stringValue" && kind.value.trim() !== ""
    ? kind.value
    : null;
}

export function readSyncVersions(raw: unknown): SyncVersions | null {
  if (!(raw instanceof Uint8Array)) return null;
  let details: Struct;
  try {
    details = fromBinary(StructSchema, raw);
  } catch {
    return null;
  }
  const server = stringField(details, "server_version");
  const agentred = stringField(details, "agentred_version");
  if (server === null || agentred === null) return null;
  return { server, agentred };
}

/** 这条失败是不是 -32009；别的码带着同样的 details 不算。 */
export function isSyncVersionMismatch(err: unknown): boolean {
  return (
    typeof err === "object" &&
    err !== null &&
    (err as { code?: unknown }).code === ErrCodeSyncVersionMismatch
  );
}

/** 失败里的两端版本；不是这个码或读不出来时是 null。 */
export function syncVersionsOf(err: unknown): SyncVersions | null {
  if (!isSyncVersionMismatch(err)) return null;
  return readSyncVersions((err as { raw?: unknown }).raw);
}

/** 给用户的那一句：两端都报出了版本才写版本号，否则只说版本不一致。 */
export function syncVersionMismatchText(versions: SyncVersions | null): string {
  return versions
    ? i18n.t("common.syncVersionMismatch.known", {
        serverVersion: versions.server,
        agentredVersion: versions.agentred,
      })
    : i18n.t("common.syncVersionMismatch.unknown");
}

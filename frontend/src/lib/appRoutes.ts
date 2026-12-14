/**
 * 控制台应用页路由与跨设备程序应用键编码。
 *
 * 多台设备可能安装相同本地 id 的程序应用（如 `status-panel`），
 * 因此程序应用在控制台视图里以 `<deviceFingerprint>::<rawAppId>` 唯一标识；
 * 同步网页应用使用账号内唯一的 `sync_id`。
 */

const PROGRAM_APP_SEPARATOR = "::";

export function encodeProgramAppId(
  deviceFingerprint: string,
  rawAppId: string,
): string {
  return `${deviceFingerprint}${PROGRAM_APP_SEPARATOR}${rawAppId}`;
}

export function decodeProgramAppId(
  compositeId: string,
): { deviceFingerprint: string; rawAppId: string } | null {
  const idx = compositeId.indexOf(PROGRAM_APP_SEPARATOR);
  if (idx <= 0) return null;
  const deviceFingerprint = compositeId.slice(0, idx);
  const rawAppId = compositeId.slice(idx + PROGRAM_APP_SEPARATOR.length);
  if (!deviceFingerprint || !rawAppId) return null;
  return { deviceFingerprint, rawAppId };
}

export function appDetailPath(appId: string): string {
  const id = appId.trim();
  return id ? `/apps/${encodeURIComponent(id)}` : "/apps";
}

export function webAppViewerPath(syncId: string): string {
  const id = syncId.trim();
  return id ? `/apps/web/${encodeURIComponent(id)}` : "/apps";
}

/**
 * 控制台应用页的路由路径。
 *
 * 程序应用的 id 是共享包 `encodeProgramAppId` 的 `<设备指纹>::<本地 id>` 组合键
 * （多台设备可能装有同名应用）；网页应用用账号内唯一的 `sync_id`。
 */

export function appDetailPath(appId: string): string {
  const id = appId.trim();
  return id ? `/apps/${encodeURIComponent(id)}` : "/apps";
}

export function webAppViewerPath(syncId: string): string {
  const id = syncId.trim();
  return id ? `/apps/web/${encodeURIComponent(id)}` : "/apps";
}

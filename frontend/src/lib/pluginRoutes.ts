/**
 * 打开指定插件设置页的深链路径（转录中「插件没接上」提示条的处理入口）。
 *
 * 与 `/chat/:conversationId?`、`/org/:kind?/:syncId?` 保持同一路径段约定；
 * syncId 缺席或空白时落回插件列表根路径。
 */
export function pluginSettingsPath(pluginSyncId: string): string {
  const id = pluginSyncId.trim();
  return id ? `/plugins/${encodeURIComponent(id)}` : "/plugins";
}

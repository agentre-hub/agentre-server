import { createPluginNameSource } from "@agentre-hub/agentre-ui";

import { subscribeAccountChannel } from "@/hooks/use-account-channel";
import { AccountChannelSyncVersion } from "@/lib/accountChannel";
import { api } from "@/lib/api";

/** 账号里装了哪些插件：转录按键认名字，写成「插件名 · 工具名」。 */
export const consolePluginNames = createPluginNameSource({
  list: async () => {
    const res = await api<{
      plugins?: { payload: { key: string; name: string } }[];
    }>("/v1/workspace/plugins");
    return (res.plugins ?? []).map((row) => row.payload);
  },
  onChanged: (listener) =>
    subscribeAccountChannel([AccountChannelSyncVersion], listener),
});

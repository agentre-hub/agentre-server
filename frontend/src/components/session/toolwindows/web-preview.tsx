import {
  WebPreviewWindow,
  type ToolWindowDefinition,
} from "@agentre-hub/agentre-ui";
import { Globe } from "lucide-react";
import { useCallback, useMemo } from "react";
import { useTranslation } from "react-i18next";

import { useMe } from "@/hooks/use-me";
import { deviceDisplayName } from "@/lib/devices";
import { createLocalPagesPort } from "@/lib/localPagesPort";

import type { ConsoleToolWindowSession } from "./session";

/** 换会话后保留 5 分钟不重载 iframe；停靠/浮动/最大化不重载；标签关闭即结束。 */
const WEB_PREVIEW_KEEP_ALIVE_IDLE_MS = 300_000;

/** 「网页预览」：经端口转发在会话右侧预览会话进程监听的本地网页。 */
export function useWebPreviewWindow({
  conversation,
  device,
  deviceOnline,
  client,
  askOrigin,
}: ConsoleToolWindowSession): ToolWindowDefinition {
  const { t } = useTranslation();
  const { me } = useMe();
  const portForward = me?.port_forward;

  const port = useMemo(
    () =>
      createLocalPagesPort({
        conversationId: conversation,
        askOrigin,
        device: device
          ? { id: device.id, fingerprint: device.fingerprint }
          : null,
        deviceOnline,
        client,
        portForward,
      }),
    [conversation, askOrigin, device, deviceOnline, client, portForward],
  );

  const handleOpenExternal = useCallback((url: string) => {
    window.open(url, "_blank", "noopener,noreferrer");
  }, []);

  const deviceName = device ? deviceDisplayName(device) : "";

  return useMemo(
    () => ({
      id: "webPreview",
      label: t("session.toolWindows.webPreview"),
      icon: Globe,
      keepAlive: {
        key: `webPreview:${conversation}`,
        idleMs: WEB_PREVIEW_KEEP_ALIVE_IDLE_MS,
      },
      content: (
        <WebPreviewWindow
          port={port}
          remote
          deviceName={deviceName}
          onOpenExternal={handleOpenExternal}
          openExternalVariant="newTab"
        />
      ),
    }),
    [t, conversation, port, deviceName, handleOpenExternal],
  );
}

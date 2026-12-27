import {
  SessionTerminalWindow,
  useUiTranslation,
  type ToolWindowDefinition,
} from "@agentre-hub/agentre-ui";
import { SquareTerminal } from "lucide-react";
import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  useSyncExternalStore,
} from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { deviceDisplayName } from "@/lib/devices";
import {
  createConsoleSessionTerminals,
  type ConsoleSessionTerminalsController,
} from "@/lib/terminalTransport";

import type { ConsoleToolWindowSession } from "./session";

function TerminalContent({
  controller,
}: {
  controller: ConsoleSessionTerminalsController;
}) {
  // 页面关闭时主动发 terminalClose（设备侧也会随连接断开收尾）。
  useEffect(() => {
    const onPageHide = () => {
      controller.dispose();
    };
    window.addEventListener("pagehide", onPageHide);
    return () => {
      window.removeEventListener("pagehide", onPageHide);
    };
  }, [controller]);

  return <SessionTerminalWindow port={controller} />;
}

/**
 * 「终端」：经中继在会话所在设备上打开终端，新标签开在会话此刻的目录。
 * - 运行中状态点口径与桌面端一致：本会话至少有一条未退出的终端进程。
 * - 关掉标签页或离开会话卸载时关停终端；桌面端未开开关时由共享组件提示去哪里打开。
 */
export function useTerminalWindow({
  conversation,
  device,
  deviceOnline,
  client,
  refreshCwd,
}: ConsoleToolWindowSession): ToolWindowDefinition {
  const { t } = useTranslation();
  const { t: uiT } = useUiTranslation();
  const deviceName = device ? deviceDisplayName(device) : "";
  const onMissingCwd = useCallback(
    () => void toast.error(uiT("workspace.directory.noCwd")),
    [uiT],
  );

  const [entry, setEntry] = useState<{
    conversation: string;
    controller: ConsoleSessionTerminalsController;
  }>(() => ({
    conversation,
    controller: createConsoleSessionTerminals({
      conversationId: conversation,
      refreshCwd,
      onMissingCwd,
      deviceName,
      deviceOnline,
      client,
    }),
  }));

  if (entry.conversation !== conversation) {
    setEntry({
      conversation,
      controller: createConsoleSessionTerminals({
        conversationId: conversation,
        refreshCwd,
        onMissingCwd,
        deviceName,
        deviceOnline,
        client,
      }),
    });
  }

  const controller = entry.controller;

  useEffect(() => {
    controller.update({
      conversationId: conversation,
      refreshCwd,
      onMissingCwd,
      deviceName,
      deviceOnline,
      client,
    });
  }, [
    controller,
    conversation,
    refreshCwd,
    onMissingCwd,
    deviceName,
    deviceOnline,
    client,
  ]);

  useEffect(() => {
    return () => {
      controller.dispose();
    };
  }, [controller]);

  const snapshot = useSyncExternalStore(
    controller.subscribe,
    controller.getSnapshot,
    controller.getSnapshot,
  );
  const running = snapshot.tabs.some((tab) => !tab.exited);

  return useMemo(
    () => ({
      id: "terminal",
      label: t("session.toolWindows.terminal"),
      icon: SquareTerminal,
      running,
      keepAlive: {
        key: `terminal:${conversation}`,
      },
      content: <TerminalContent controller={controller} />,
    }),
    [t, running, conversation, controller],
  );
}

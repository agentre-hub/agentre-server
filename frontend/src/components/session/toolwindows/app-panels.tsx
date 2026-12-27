import {
  AppPanel,
  AppPanelAddButton,
  AppPanelPicker,
  DialogShell,
  DialogShellBody,
  DialogShellHeader,
  useAppPanelWindows,
  type AppPanelProps,
  type ToolWindowDefinition,
} from "@agentre-hub/agentre-ui";
import { useCallback, useEffect, useMemo, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";

import { useBackDismiss } from "@/hooks/use-back-dismiss";
import { refreshMe, useMe } from "@/hooks/use-me";
import { consoleAppPanels, forwardingHosting } from "@/lib/appPanelsPort";
import { appDetailPath, type AppLinkState } from "@/lib/appRoutes";
import { deviceDisplayName } from "@/lib/devices";

import { consoleToolWindowLayout } from "./layout";
import type { ConsoleToolWindowSession } from "./session";

export type RenderPicker = (onPick: (windowId: string) => void) => ReactNode;

export interface ConsoleAppPanels {
  /** 加到这条会话右侧的应用。 */
  windows: ToolWindowDefinition[];
  /** 停靠时图标条末尾的「添加应用」。 */
  addButton: ReactNode;
  /** 选一个应用加上，再交出它的窗口 id；null = 还不知道该加到哪个项目。 */
  renderPicker: RenderPicker | null;
}

/**
 * 会话右侧的应用：加了哪些、放在哪、看哪台设备按项目记，没有项目的会话合用一份。
 */
export function useAppPanels({
  device,
  projectId,
}: Pick<ConsoleToolWindowSession, "device" | "projectId">): ConsoleAppPanels {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const { me } = useMe();
  const account = me?.user_id ?? 0;
  const panels = useMemo(() => consoleAppPanels(account), [account]);
  const scope =
    account === 0 || projectId === undefined
      ? null
      : projectId === null
        ? "free"
        : `project:${projectId}`;

  const fingerprint = device?.fingerprint ?? "";
  const name = device
    ? deviceDisplayName(device)
    : t("apps.panel.sessionDevice");
  const sessionDevice = useMemo(
    () => ({ fingerprint, name }),
    [fingerprint, name],
  );
  const windows = useAppPanelWindows({
    panels,
    scope,
    sessionDevice,
    layout: consoleToolWindowLayout,
    renderPanel,
  });

  // 管理员可能刚去开启了转发：再打开会话时核对一次，不用等刷新页面。
  const recheck =
    windows.length > 0 &&
    forwardingHosting(me?.port_forward) === "forwarding_disabled";
  useEffect(() => {
    if (recheck) refreshMe();
  }, [recheck]);

  const renderPicker = useMemo<RenderPicker | null>(
    () =>
      scope === null
        ? null
        : (onPick) => (
            <AppPanelPicker
              panels={panels}
              scope={scope}
              sessionDevice={sessionDevice}
              onPick={onPick}
              onOpenMarket={() =>
                void navigate("/plugins?view=market&kind=app")
              }
            />
          ),
    [panels, scope, sessionDevice, navigate],
  );

  return {
    windows,
    renderPicker,
    addButton: renderPicker && (
      <AppPanelAddButton>
        {(close) =>
          renderPicker((id) => {
            const { show, requestFocus } = consoleToolWindowLayout.getState();
            show(id);
            requestFocus(id);
            close();
          })
        }
      </AppPanelAddButton>
    ),
  };
}

/** 窄的会话区里的「添加应用」：从「工具」弹层进，选中后打开它的窗口。 */
export function CompactAppPicker({
  open,
  onClose,
  onPick,
  renderPicker,
}: {
  open: boolean;
  onClose: () => void;
  onPick: (windowId: string) => void;
  renderPicker: RenderPicker | null;
}) {
  const { t } = useTranslation();
  // 只在窄的会话区里挂出来，桌面宽度的窄窗口也要能用返回键收起。
  useBackDismiss(open, onClose, true);
  return (
    <DialogShell
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
      size="sm"
      dirty={false}
    >
      <DialogShellHeader title={t("apps.panel.add")} onClose={onClose} />
      <DialogShellBody>
        {renderPicker?.((id) => {
          onPick(id);
          onClose();
        })}
      </DialogShellBody>
    </DialogShell>
  );
}

const renderPanel = (props: Omit<AppPanelProps, "onOpenSettings">) => (
  <ConsoleAppPanel {...props} />
);

/** 渲染在常驻层里、读不到会话页：身份与路由都从全局取。 */
function ConsoleAppPanel({
  panels,
  ...props
}: Omit<AppPanelProps, "onOpenSettings">) {
  const navigate = useNavigate();
  const { me } = useMe();
  const hosting = forwardingHosting(me?.port_forward);
  const isAdmin = me?.is_admin ?? false;
  const ours = useMemo(
    () => ({
      ...panels,
      port: {
        ...panels.port,
        hosting,
        openForwardingSettings: isAdmin
          ? () => void navigate("/admin/settings?section=network")
          : undefined,
      },
    }),
    [panels, hosting, isAdmin, navigate],
  );
  const openSettings = useCallback<AppPanelProps["onOpenSettings"]>(
    (app) =>
      void navigate(appDetailPath(app.id), {
        state: { appTab: "settings" } satisfies AppLinkState,
      }),
    [navigate],
  );
  return <AppPanel {...props} panels={ours} onOpenSettings={openSettings} />;
}

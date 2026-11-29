/**
 * 任务表单执行段的**设备**那一颗（规格 2026-11-25「看板任务」）：可选，不选 = 按派发规则
 * 选；从任务开会话时它就是手动指定的那台，之后跑不了时回落到自动结果（同新会话）。候选与
 * 能不能跑取自服务端的共享派发函数（`/v1/workspace/dispatch-target`，带任务的成员、项目与
 * 引擎配置）。跑不了的设备**留在列表里并写原因**：藏掉的话，用户只会得出「那台设备不存在」
 * 这个错误结论。
 */
import * as React from "react";
import { Monitor, Server } from "lucide-react";
import { useTranslation } from "react-i18next";

import {
  Popover,
  PopoverContent,
  PopoverTrigger,
  cn,
  engineDeviceReasonText,
  useUiTranslation,
} from "@agentre-hub/agentre-ui";

import { useAliveEffect } from "@/hooks/use-alive-effect";
import { useBackDismiss } from "@/hooks/use-back-dismiss";
import { fetchDispatchPlan, type DispatchDevice } from "@/lib/dispatch";
import { deviceStatusView } from "@/lib/enginePorts";

export interface BoardDevicePillProps {
  /** 共享包递过来的 pill 形状；一排触发器必须是同一串。 */
  className: string;
  agentSyncId: string;
  /** 空 = 未归属；设备上这个项目的路径靠它算。 */
  projectSyncId: string;
  /** 任务选的引擎配置；空 = 跟随成员。哪台设备能跑要看它。 */
  engineSyncId: string;
  /** 设备指纹；空串 = 自动。 */
  value: string;
  onChange: (fingerprint: string) => void;
  disabled?: boolean;
}

function DeviceIcon({ kind }: { kind: string }) {
  const Comp = kind === "agentred" ? Server : Monitor;
  return <Comp className="size-3 shrink-0" aria-hidden="true" />;
}

export function BoardDevicePill({
  className,
  agentSyncId,
  projectSyncId,
  engineSyncId,
  value,
  onChange,
  disabled,
}: BoardDevicePillProps) {
  const { t } = useTranslation();
  const { t: tu } = useUiTranslation();
  const [open, setOpen] = React.useState(false);
  // 手机任务页上的弹层：系统返回先关它，任务页留着（D1）。
  useBackDismiss(open, () => setOpen(false));
  const [devices, setDevices] = React.useState<DispatchDevice[]>([]);

  useAliveEffect(
    (alive) => {
      void fetchDispatchPlan({
        agentSyncId,
        projectSyncId: projectSyncId || undefined,
        engineSyncId: engineSyncId || undefined,
      })
        .then((plan) => {
          if (alive()) setDevices(plan.devices);
        })
        // 算不出来就只剩「自动」：任务照样存得下，开会话时由派发兜底。
        .catch(() => {
          if (alive()) setDevices([]);
        });
    },
    [agentSyncId, projectSyncId, engineSyncId],
  );

  const selected = value
    ? devices.find((d) => d.device_fingerprint === value)
    : undefined;

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          data-testid="board-device-pill"
          disabled={disabled}
          className={className}
          aria-label={t("issues.exec.deviceAria")}
        >
          {selected ? <DeviceIcon kind={selected.kind} /> : null}
          <span className={cn("truncate", !value && "text-muted-foreground")}>
            {selected
              ? selected.device_name || selected.device_fingerprint
              : value || t("issues.exec.deviceAuto")}
          </span>
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-72 p-0">
        <div className="px-3 pt-2 pb-1 text-2xs font-semibold">
          {t("issues.exec.devicePickerTitle")}
        </div>
        <div className="flex max-h-64 flex-col gap-0.5 overflow-y-auto p-1">
          <button
            type="button"
            data-testid="board-device-row-auto"
            onClick={() => {
              onChange("");
              setOpen(false);
            }}
            className={cn(
              "flex w-full cursor-pointer items-center gap-2 rounded-md px-2 py-2 text-left text-xs transition-colors hover:bg-accent focus-visible:focus-outline",
              !value && "bg-button-fill",
            )}
          >
            {t("issues.exec.deviceAuto")}
          </button>
          {devices.map((device) => {
            const view = deviceStatusView(device);
            return (
              <button
                key={device.device_fingerprint}
                type="button"
                data-testid={`board-device-row-${device.device_fingerprint}`}
                disabled={!device.eligible}
                onClick={() => {
                  onChange(device.device_fingerprint);
                  setOpen(false);
                }}
                className={cn(
                  "flex w-full items-start gap-2 rounded-md px-2 py-2 text-left focus-visible:focus-outline",
                  device.eligible
                    ? "cursor-pointer hover:bg-accent"
                    : "cursor-not-allowed opacity-60",
                  device.device_fingerprint === value && "bg-button-fill",
                )}
              >
                <span className="mt-0.5 text-muted-foreground">
                  <DeviceIcon kind={device.kind} />
                </span>
                <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="truncate text-xs font-semibold">
                    {device.device_name || device.device_fingerprint}
                  </span>
                  {view.reason ? (
                    <span className="truncate text-2xs text-status-waiting-text">
                      {engineDeviceReasonText(view.reason, tu)}
                    </span>
                  ) : null}
                </span>
              </button>
            );
          })}
        </div>
      </PopoverContent>
    </Popover>
  );
}

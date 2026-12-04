/**
 * 任务表单执行段的**设备**那一颗（规格 2026-11-25「看板任务」）：可选，不选 = 按派发规则
 * 选；从任务开会话时它就是手动指定的那台，之后跑不了时回落到自动结果（同新会话）。候选与
 * 能不能跑取自服务端的共享派发函数（`/v1/workspace/dispatch-target`，带任务的成员、项目与
 * 引擎配置）。
 *
 * 胶囊本身是共享包的 BoardDevicePill（跑不了的设备留在列表里并写原因）；这里只拉派发计划、
 * 换成它的候选，并把弹层挂到系统返回上（D1）。
 */
import * as React from "react";

import {
  BoardDevicePill as SharedBoardDevicePill,
  type BoardDeviceOption,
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

export function BoardDevicePill({
  className,
  agentSyncId,
  projectSyncId,
  engineSyncId,
  value,
  onChange,
  disabled,
}: BoardDevicePillProps) {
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

  const options = React.useMemo<BoardDeviceOption[]>(
    () =>
      devices.map((device) => ({
        fingerprint: device.device_fingerprint,
        name: device.device_name,
        kind: device.kind,
        eligible: device.eligible,
        reason: deviceStatusView(device).reason,
      })),
    [devices],
  );

  return (
    <SharedBoardDevicePill
      className={className}
      devices={options}
      value={value}
      onChange={onChange}
      disabled={disabled}
      open={open}
      onOpenChange={setOpen}
    />
  );
}

/**
 * 会话索引轴清单（宿主持有的那一半）。
 *
 * 轴投影纯函数 `buildAxisGroups` 与组的形状契约（`IndexGroup` / `IndexGroupRow` /
 * `GroupKind` / `AxisInput` / `IndexRow` 等）在共享包 `@agentre-hub/agentre-ui`：组怎么分、怎么
 * 排、兜底组摆在哪，两端只该有一份答案，调用方从包里直接 import。
 *
 * **可选轴清单不在包里**：桌面端只 offer 项目 / Agent / 时间三档，
 * server 控制台四档全给——这一条各端自己说了算，因此是宿主自己的一份。
 */
import type { IndexAxis } from "@agentre-hub/agentre-ui";
import type { DeviceLabelParts, MachineInfo } from "@agentre-hub/agentre-ui";

export type {
  IndexAxis,
  IndexGroup,
  IndexGroupRow,
  IndexRow,
  MachineInfo,
  ProjectNode,
} from "@agentre-hub/agentre-ui";

/**
 * 控制台自己的机器行。共享的 `MachineInfo` 只带 deviceId / name / online（组要按它
 * 排序、搜索），同名设备要用的类型、指纹与算好的标签留在这一份里。
 */
export interface ChatMachineInfo extends MachineInfo {
  kind?: string;
  fingerprint?: string;
  label?: DeviceLabelParts;
}

/**
 * 四个轴，按选择器里摆的顺序。**只有这一份**：宿主要拿它校验 URL 上的 `?axis=`，
 * 选择器要拿它摆选项，两边各写一遍就会漂——多出来的那个轴写得进地址栏却选不着，
 * 或者选得着却被宿主当非法值悄悄退回默认轴。
 */
export const INDEX_AXES: IndexAxis[] = ["project", "agent", "time", "machine"];

// 组织页引擎选择弹层「新建引擎配置」的落点：设置 › 引擎配置，打开新建编辑框（共享面板的
// createRequest）。设置页桌面认 ?tab=，手机的一级参数 ?section= 缺席时同样认 ?tab=。
export const ENGINE_CREATE_PARAM = "create";

export function engineProfileCreatePath(): string {
  return `/settings?${new URLSearchParams({ section: "engine-profiles", [ENGINE_CREATE_PARAM]: "1" }).toString()}`;
}

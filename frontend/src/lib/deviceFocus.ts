// 「打开设备页并展开那一台」的深链：引擎配置「各设备上」、组织页「现在能跑在」等处点一台
// 设备时走它。设备页在设置之外（顶层 /devices），所以用一个查询参数带上指纹。
const FOCUS_PARAM = "device";

export function devicePagePath(fingerprint: string): string {
  return `/devices?${new URLSearchParams({ [FOCUS_PARAM]: fingerprint }).toString()}`;
}

/** 地址里点名要展开的那台设备的指纹；没有为 null。 */
export function focusedDevice(search: URLSearchParams): string | null {
  const value = search.get(FOCUS_PARAM);
  return value ? value : null;
}

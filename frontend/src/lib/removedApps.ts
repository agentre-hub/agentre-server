/**
 * 刚从设备上删掉的程序应用。
 *
 * 设备确认删除之后，server 手上那份上报、以及删除之前就发出的 APP_LIST，都还会说它在；
 * 照着画，删掉的应用就会在列表里再闪一下。离开应用页再回来会换一个端口实例，所以这份
 * 记录放在模块里，不跟着端口走。
 */

/** 设备状态一变就上报，用不了这么久；过了这个时间就不再替它挡。 */
const KEEP_MS = 60_000;

const removedAt = new Map<string, number>();

export function markAppRemoved(appId: string): void {
  removedAt.set(appId, Date.now());
}

/** 又装上了：不必等设备应答就可以显示。 */
export function clearAppRemoved(appId: string): void {
  removedAt.delete(appId);
}

/**
 * 这份说「它在」的数据是不是删除之前的旧话。`askedAt` 是问设备的时刻；上报没有这个时刻
 * （它的时间来自别的时钟，不拿来和本机的比），传 null，一律当旧话。
 */
export function isRemovedAppEcho(
  appId: string,
  askedAt: number | null,
): boolean {
  const at = removedAt.get(appId);
  if (at === undefined) return false;
  if (Date.now() - at >= KEEP_MS || (askedAt !== null && askedAt > at)) {
    removedAt.delete(appId);
    return false;
  }
  return true;
}

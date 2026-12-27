/** 读 `localStorage` 这个属性本身就可能抛（浏览器禁用了存储）：那时交回 null，只在内存里记。 */
export function browserStorage(): Storage | null {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

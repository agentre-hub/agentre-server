/**
 * 换页之后仍留着的页面状态（规格 2026-12-23「切换」：各页的筛选在切换后保留）。
 *
 * 只在这一次打开里记着，不落存储：刷新是重新开始。`key` 为 null 时就是普通的 useState
 * ——桌面宽度每次进页仍从默认开始。
 */
import { useEffect, useState, type Dispatch, type SetStateAction } from "react";

const kept = new Map<string, unknown>();

export function useKeptState<T>(
  key: string | null,
  initial: () => T,
): [T, Dispatch<SetStateAction<T>>] {
  const [value, setValue] = useState<T>(() =>
    key !== null && kept.has(key) ? (kept.get(key) as T) : initial(),
  );
  useEffect(() => {
    if (key !== null) kept.set(key, value);
  }, [key, value]);
  return [value, setValue];
}

/** 测试用：模块级的记忆不能从上一条用例带进下一条。 */
export function resetKeptState(): void {
  kept.clear();
}

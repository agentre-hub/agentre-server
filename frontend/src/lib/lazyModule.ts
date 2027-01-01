/**
 * 按需取一份分包，全站只取一次：预热与渲染谁先来谁发起，另一个搭同一趟车。
 */
export interface LazyModule<T> {
  /** 已经取到的那份；还没有就是 null。 */
  current: () => T | null;
  /**
   * 取一次，取不到给 `null`。
   *
   * 失败在这里就收敛掉，不往外抛：留着这条拒绝，每个调用方都要各写一遍同样的 catch，
   * 漏掉哪一处都会变成用户什么都没做却冒出来的未处理拒绝。
   *
   * 失败也不进缓存：chunk 没拉到多半是网络抖动或刚好撞上换版本，把那次结果留着，
   * 之后每一次都会搭上它、永远等不到模块。
   */
  fetch: () => Promise<T | null>;
}

export function lazyModule<T>(load: () => Promise<T>): LazyModule<T> {
  let loaded: T | null = null;
  let inflight: Promise<T | null> | null = null;
  return {
    current: () => loaded,
    fetch: () => {
      if (loaded) return Promise.resolve(loaded);
      inflight ??= load().then(
        (m) => {
          loaded = m;
          return m;
        },
        () => {
          inflight = null;
          return null;
        },
      );
      return inflight;
    },
  };
}

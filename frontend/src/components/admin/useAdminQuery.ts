import { useCallback, useState, type DependencyList } from "react";

import { useAliveEffect } from "@/hooks/use-alive-effect";

export interface AdminQuery<T> {
  data: T | null;
  error: unknown;
  loading: boolean;
  reload: () => void;
}

/**
 * 管理页的取数壳：首次加载、失败、重试三态。
 *
 * 与 `useAliveEffect` 同一条规矩——上一轮结果回来时若已经不算数（卸载、依赖变了、
 * 又按了一次重试），不写状态。`fetcher` 由页面自己给（通常是 `lib/adminApi` 的
 * 一行），依赖变化就重新取；`reload` 用于失败后的重试与写操作之后的刷新。
 */
export function useAdminQuery<T>(
  fetcher: () => Promise<T>,
  deps: DependencyList,
): AdminQuery<T> {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [loading, setLoading] = useState(true);
  const [nonce, setNonce] = useState(0);

  useAliveEffect(
    (alive) => {
      setLoading(true);
      setError(null);
      fetcher()
        .then((result) => {
          if (!alive()) return;
          setData(result);
          setLoading(false);
        })
        .catch((cause: unknown) => {
          if (!alive()) return;
          setError(cause);
          setLoading(false);
        });
    },
    [...deps, nonce],
  );

  const reload = useCallback(() => setNonce((n) => n + 1), []);

  return { data, error, loading, reload };
}

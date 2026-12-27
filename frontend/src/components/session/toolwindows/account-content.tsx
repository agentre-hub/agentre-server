import { useSyncExternalStore, type ReactNode } from "react";

import { onBusinessDataWiped } from "@/lib/localStore";

let wipes = 0;
const listeners = new Set<() => void>();
onBusinessDataWiped(() => {
  wipes += 1;
  for (const listener of [...listeners]) listener();
});

/** 本机业务数据被清空过几次（登出、401、换成另一个账号）。 */
export function accountEpoch(): number {
  return wipes;
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

/**
 * 常驻层在路由之上，里面的内容离开画面后还会留几分钟：`epoch` 那一刻的账号登出或被换掉
 * 就立刻撤下，不留给下一个账号。
 */
export function AccountContent({
  epoch,
  children,
}: {
  epoch: number;
  children: ReactNode;
}) {
  return useSyncExternalStore(subscribe, accountEpoch) === epoch
    ? children
    : null;
}

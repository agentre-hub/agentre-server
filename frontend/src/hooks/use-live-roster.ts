import { whileVisible } from "@agentre-hub/agentre-ui";
import { useCallback, useEffect, useRef, useState } from "react";

import { useAccountChannel } from "@/hooks/use-account-channel";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { useRetryOnRecovery } from "@/hooks/use-retry-on-recovery";
import type { Roster } from "@/lib/rosterFetch";

export interface LiveRoster<T> {
  /** 还没读到过是 null。 */
  value: T | null;
  /** 为假 = 摆着的是本机存的上一份。 */
  live: boolean;
  /** 最近一次没取到的原因；手上那份仍留着。 */
  error: unknown;
  reload: () => void;
}

/**
 * 一份共享名单此刻的样子：先铺本机存的上一份，再读新的；有信号、网络恢复时重读。
 *
 * `active` 为假时不读，手上那份留着；`poll` 给没有账号信号的数据，页面看得见时每分钟
 * 再读一次。
 */
export function useLiveRoster<T>(
  roster: Pick<Roster<T>, "fresh" | "stored">,
  signals: readonly string[],
  { active = true, poll = false }: { active?: boolean; poll?: boolean } = {},
): LiveRoster<T> {
  const [state, setState] = useState<Omit<LiveRoster<T>, "reload">>({
    value: null,
    live: false,
    error: null,
  });
  const asked = useRef(0);
  const landed = useRef(0);
  const reload = useCallback(() => {
    const mine = ++asked.current;
    // 只按先后收：信号一直来时不能等到「最后一次」才落地，那样弱网下永远没有内容。
    const land = (next: (prev: typeof state) => typeof state) => {
      if (mine < landed.current) return;
      landed.current = mine;
      setState(next);
    };
    roster.fresh().then(
      (value) => land(() => ({ value, live: true, error: null })),
      (error: unknown) =>
        land((prev) => ({ ...prev, error: error ?? new Error("load failed") })),
    );
  }, [roster]);

  useAliveEffect(
    (alive) => {
      if (!active) return;
      void roster.stored().then((stored) => {
        if (!alive() || stored === undefined) return;
        setState((prev) =>
          prev.value === null ? { ...prev, value: stored } : prev,
        );
      });
      reload();
    },
    [roster, active, reload],
  );
  useAccountChannel(signals, () => {
    if (active) reload();
  });
  useEffect(
    () => (active && poll ? whileVisible(reload) : undefined),
    [active, poll, reload],
  );
  useRetryOnRecovery(active && state.error, reload);

  return { ...state, reload };
}

import type { SteerDeliveryProfile } from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";
import { useCallback, useEffect, useRef, useState } from "react";

import type { RelayClient } from "@/lib/relayClient";
import { decodeDeliveryProfile } from "@/lib/steerDelivery";

/**
 * 这条会话运行中发的消息能怎么送达（执行端自报）。
 *
 * 只在一轮跑起来时问：它随会话此刻的情形变（claudecode 要等 CLI 起来才知道版本），闲着的
 * 时候也用不上。每发出一条、每改一次送达方式由调用方经 `load` 再问一次 —— 「立即」会不会
 * 中止命令说错了，用户会停掉不想停的。
 */
export function useSessionDelivery({
  sid,
  client,
  backendType,
  turnActive,
}: {
  sid: string;
  /** 连上时的客户端；没连上为 null。 */
  client: RelayClient | null;
  backendType: string | undefined;
  turnActive: boolean;
}): {
  delivery: SteerDeliveryProfile | null;
  load: () => Promise<SteerDeliveryProfile | null>;
} {
  const [known, setKnown] = useState<{
    sid: string;
    profile: SteerDeliveryProfile | null;
  } | null>(null);
  const latest = useRef(known);
  // 每问一次加一：先问的后到时作废。
  const asked = useRef(0);

  const load = useCallback(async () => {
    const last = () =>
      latest.current?.sid === sid ? latest.current.profile : null;
    if (!client || !backendType) return last();
    const generation = ++asked.current;
    try {
      const profile = decodeDeliveryProfile(
        await client.request(rpcMethods.runtimeCapabilities, {
          backendType,
          conversationId: sid,
        }),
      );
      if (generation === asked.current) {
        latest.current = { sid, profile };
        setKnown(latest.current);
      }
      return profile;
    } catch {
      return last();
    }
  }, [backendType, client, sid]);

  useEffect(() => {
    if (turnActive) void load();
  }, [load, turnActive]);

  return { delivery: known?.sid === sid ? known.profile : null, load };
}

/** 账号通道认得「用量有新数据」这一种信号：不认得的种类会被静默丢掉。 */
import { ProtobufAccountChannelCodec } from "@agentre-hub/agentre-wire";
import { expect, it, vi } from "vitest";

import {
  AccountChannelUsageUpdated,
  startAccountChannel,
  type AccountSignalSource,
} from "@/lib/accountChannel";

it("用量更新信号按种类交给订阅者", async () => {
  vi.useFakeTimers();
  let receive: (payload: Uint8Array) => void = () => {};
  const source: AccountSignalSource = {
    subscribeSignals: (onSignal) => {
      receive = onSignal;
      return () => {};
    },
  };
  const onRefresh = vi.fn();
  const handle = startAccountChannel({ source, onRefresh });

  receive(
    ProtobufAccountChannelCodec.encode({
      type: AccountChannelUsageUpdated,
      version: 0,
    }),
  );
  await vi.advanceTimersByTimeAsync(5_000);

  expect(onRefresh).toHaveBeenCalledWith(AccountChannelUsageUpdated);
  handle.stop();
  vi.useRealTimers();
});

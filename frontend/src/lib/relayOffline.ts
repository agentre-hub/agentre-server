import { RelayError } from "@/lib/relayClient";

/** 这次调用没走到设备：通道断了、没发出去，或等到超时。右侧工具窗一律说成「设备离线」。 */
export function isDeviceUnreachable(err: unknown): boolean {
  return (
    err instanceof RelayError &&
    (err.code === -1 || err.timedOut || err.notSent)
  );
}

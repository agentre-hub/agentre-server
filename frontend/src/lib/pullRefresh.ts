/**
 * 手机上的下拉刷新要做的事：让此刻在场的各页把数据重读一遍，读完再收起指示。
 *
 * 大多数页已经认账号通道「你可能落后了」那一路（重连、兜底轮询），这里走的是同一路，
 * 不另写取数。没有订通道的页（看板）用 `subscribePullRefresh` 自己登记。
 */
import { refreshAccountData } from "@/hooks/use-account-channel";
import { apiInFlight } from "@/lib/api";
import { noteRecovery } from "@/lib/recoverySignal";

const listeners = new Set<() => void>();

/** 指示至少转这么久：一闪而过看不出刷新过没有。 */
const MIN_MS = 500;
/** 有请求一直不回来时也要收起，别转个没完。 */
const MAX_MS = 8_000;
const POLL_MS = 100;

export function subscribePullRefresh(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

const wait = (ms: number) => new Promise((done) => setTimeout(done, ms));

export async function pullRefresh(): Promise<void> {
  refreshAccountData();
  // 停在「读取失败」上的那几处不听通道，它们等的是恢复信号。
  noteRecovery();
  for (const listener of [...listeners]) listener();
  await wait(MIN_MS);
  for (let waited = MIN_MS; waited < MAX_MS; waited += POLL_MS) {
    if (apiInFlight() === 0) return;
    await wait(POLL_MS);
  }
}

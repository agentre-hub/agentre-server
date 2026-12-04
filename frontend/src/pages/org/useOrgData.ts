/**
 * 组织面的取数：一次拿全 GET /v1/workspace/org（部门 + Agent，Agent 带执行设置与生效的
 * 引擎配置），外加「执行」栏与部门「成员默认引擎」要挑的引擎配置（/v1/engine/profiles）
 * 与它们绑定的供应商名（/v1/engine/providers），以及「待配置」要的 Agent 名单
 * （/v1/workspace/agents 的 engine：一份生效配置都没有才算待配置）。后三份是旁路：读不到
 * 只是引擎卡没有选项、索引没有待配置标记，组织面本身照常。外加账号级实时通道
 * （规格「账号级实时通道」）——收到 `sync_version` 推进、每一次建连/重连都重拉一次。
 *
 * **通道整个连不上时组织面必须照样正确**：初次加载走的是这里的 `reload()`，
 * 不等通道的 onopen；通道只是在它能连上的时候把 30 秒轮询提前触发。
 * `useAccountChannel` 自己已经把「连不上就退回轮询」「起不来也不抛给页面」这两条
 * 焊死了，这里只需要说清楚自己关心哪一类信号。
 */
import * as React from "react";

import { useAccountChannel } from "@/hooks/use-account-channel";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { AccountChannelSyncVersion } from "@/lib/accountChannel";
import { agentRoster } from "@/lib/agents";
import { api } from "@/lib/api";
import type { EngineProvider } from "@/lib/engineCatalog";
import type { NewConvAgent } from "@/components/session/newconv/types";

import type { OrgEngineProfileItem } from "./engine";
import type { OrgChartResponse } from "./types";
import { errorText } from "@/lib/errorText";

export interface UseOrgDataResult {
  chart: OrgChartResponse | null;
  engineProfiles: OrgEngineProfileItem[];
  providers: EngineProvider[];
  /** Agent 名单（有无生效配置给「待配置」）；没取到为空。 */
  roster: NewConvAgent[];
  loading: boolean;
  error: string | null;
  /** 最近一次读失败的原值（给 describeFailure 分类：原因与出口）；成功后清空。 */
  failure: unknown;
  reload: () => Promise<void>;
}

export function useOrgData(): UseOrgDataResult {
  const [chart, setChart] = React.useState<OrgChartResponse | null>(null);
  const [engineProfiles, setEngineProfiles] = React.useState<
    OrgEngineProfileItem[]
  >([]);
  const [providers, setProviders] = React.useState<EngineProvider[]>([]);
  const [roster, setRoster] = React.useState<NewConvAgent[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [error, setError] = React.useState<string | null>(null);
  const [failure, setFailure] = React.useState<unknown>(null);

  const reloadSequence = React.useRef(0);
  const reload = React.useCallback(async () => {
    const sequence = ++reloadSequence.current;
    // 旁路三份各读各的：失败只让对应那一块空着，不拖累组织面。
    void api<{ profiles?: OrgEngineProfileItem[] }>("/v1/engine/profiles")
      .then((res) => {
        if (sequence === reloadSequence.current) {
          setEngineProfiles(res.profiles ?? []);
        }
      })
      .catch(() => {});
    void api<{ providers?: EngineProvider[] }>("/v1/engine/providers")
      .then((res) => {
        if (sequence === reloadSequence.current) {
          setProviders(res.providers ?? []);
        }
      })
      .catch(() => {});
    void agentRoster
      .get()
      .then((agents) => {
        if (sequence === reloadSequence.current) setRoster(agents);
      })
      .catch(() => {});
    try {
      const chartRes = await api<OrgChartResponse>("/v1/workspace/org");
      // 字段写后刷新与通道刷新可能重叠；旧快照不能把刚保存的身份回滚。
      if (sequence !== reloadSequence.current) return;
      setChart(chartRes);
      setError(null);
      setFailure(null);
    } catch (err) {
      if (sequence === reloadSequence.current) {
        setError(errorText(err));
        setFailure(err);
      }
    } finally {
      if (sequence === reloadSequence.current) setLoading(false);
    }
  }, []);

  // 首次加载走 reload：它的同步前缀不 setState（setState 都在 await 之后），
  // 因此与上面那条「不在 effect 体的同步部分调会 setState 的本地函数」不冲突。
  useAliveEffect(() => {
    void reload();
  }, []);

  // 只订同步版本：组织架构、Agent、引擎配置都是 sync_objects 上的东西。别人发了
  // 条消息、一台机器上线，都与这一页无关，不该让它把两条请求重打一遍。
  //
  // 通道起不来时这一页照常正确（起不来的处理在 useAccountChannel 里）：首次加载走
  // 的是上面那个 effect，不等通道。
  useAccountChannel([AccountChannelSyncVersion], () => void reload());

  return {
    chart,
    engineProfiles,
    providers,
    roster,
    loading,
    error,
    failure,
    reload,
  };
}

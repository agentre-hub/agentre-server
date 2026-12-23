import type { PickerProvider } from "@agentre-hub/agentre-ui";
import { useEffect, useState } from "react";

import { useAliveEffect } from "@/hooks/use-alive-effect";
import { api } from "@/lib/api";
import { subscribeRecovery } from "@/lib/recoverySignal";

/**
 * 账号侧的引擎目录（供应商 + 引擎配置），以及把它翻成模型选择器认得的形状。
 *
 * 包里也有一对 `buildPickerCatalog` / `useModelTargetCatalog`，但那两个够不着这一
 * 端：它们经 `port-bridge` 依赖桌面端 Wails 生成的 `llm_provider_svc` DTO。本站的
 * 目录来自 REST，形状不同，所以映射留在宿主 —— 这正是「宿主保留自己的适配层」
 * 那条分工。真正共享的是**推导**（`resolveProviderPillState`）与呈现件。
 */

/** GET /v1/engine/providers 的一行。 */
export interface EngineProvider {
  provider_key: string;
  name: string;
  /** 供应商类型（anthropic / openai / …）。选择器按它过滤与后端不兼容的供应商。 */
  type: string;
  default_model_key: string;
  enabled: boolean;
  models: {
    model_key: string;
    model_id?: string;
    name: string;
    enabled: boolean;
    context_window?: number;
    /** 模型资料里的长度；`context_window` 留空时用它。 */
    catalog_context_window?: number;
    max_output?: number;
    text_only?: boolean;
  }[];
}

/**
 * GET /v1/engine/profiles 的一行：引擎配置绑定的供应商 / 模型 / 默认档位（规格 2026-11-25
 * 决策 2）。字段名与 syncwire.EngineProfilePayload 一致。
 */
export interface EngineProfile {
  sync_id: string;
  /** 引擎配置名（模型胶囊「引擎配置」一节与「这次改用」那一句显示它）。 */
  name?: string;
  /** 运行时类型（claudecode / codex / piagent / …）。CLI 自带模型段按它判定出不出现。 */
  type?: string;
  /** 引擎配置的环境变量 JSON；向承载机查询 CLI 模型目录时原样带过去。 */
  env_json?: string;
  provider_key: string;
  model_key: string;
  /**
   * 单类型独占设置对象（键表归 syncwire.EngineProfileConfig）；没有时服务端给 {}。
   *
   * `defaultModel` 是 CLI 登录态下这份引擎配置绑定的 CLI 模型（空 = 跟随 CLI 默认）——
   * 会话「跟随 Agent 绑定」时这一轮跑的就是它。
   */
  config?: {
    defaultPermissionMode?: string;
    defaultModel?: string;
    /** Codex 的沙箱档（`read-only` / `workspace-write` / …）。 */
    sandbox?: string;
  } | null;
  /**
   * 这份引擎配置的思考力度（六档，空 = 没配）。会话没自己钉一档时，composer 那颗
   * 力度控件用它兜底显示「→ 跟随引擎配置 · <档位>」。
   */
  reasoning_effort: string;
}

/**
 * 目录映射。停用的供应商与模型照旧交出去，由选择器自己置灰并说明 —— 悄悄滤掉
 * 会让用户看不见「我钉的那个东西被停用了」。
 */
export function toPickerCatalog(providers: EngineProvider[]): PickerProvider[] {
  return providers.map((provider, index) => {
    const models = provider.models.map((m) => ({
      modelKey: m.model_key,
      // model_id 缺席时退回 key：脸上宁可写一串引用键，也不写空。
      modelId: m.model_id ?? m.model_key,
      name: m.name,
      enabled: m.enabled,
      contextWindow: m.context_window || m.catalog_context_window,
      maxOutput: m.max_output,
      textOnly: m.text_only,
    }));
    return {
      providerKey: provider.provider_key,
      id: index + 1,
      name: provider.name,
      type: provider.type,
      enabled: provider.enabled,
      defaultModel:
        models.find((m) => m.modelKey === provider.default_model_key) ?? null,
      models,
    };
  });
}

export interface EngineCatalogState {
  providers: EngineProvider[];
  profiles: EngineProfile[];
  catalog: PickerProvider[];
  /**
   * 两份清单是否真的拉回来过：「拉过了」与「拉回来是空的」要分得开，没拉到之前不能判定
   * 某个钉住的引擎配置已经不在账号里（看板任务的引擎配置 pill 据此清掉死指向）。
   */
  loaded: boolean;
}

/** 开着的会话多久重读一次上下文长度：管理员改了资料，不刷新页面也看得到。 */
export const ContextWindowRefreshMs = 60_000;

/** 一次问多少个模型名（server 上限 200）。 */
const ContextWindowBatch = 100;

/** 按模型名向 server 查模型资料里的上下文长度；资料里没有的名字不在结果里。 */
export async function fetchContextWindows(
  models: readonly string[],
): Promise<Record<string, number>> {
  const out: Record<string, number> = {};
  const names = [...new Set(models.filter(Boolean))];
  for (let i = 0; i < names.length; i += ContextWindowBatch) {
    const query = new URLSearchParams(
      names.slice(i, i + ContextWindowBatch).map((name) => ["model", name]),
    );
    const response = await api<{ context_windows?: Record<string, number> }>(
      `/v1/engine/context-windows?${query}`,
    );
    Object.assign(out, response.context_windows);
  }
  return out;
}

/**
 * 「该重读了」的轮次号：页面可见时每 `refreshMs` 加一，回到前台 / 网络恢复时也加一。
 * 不给 `refreshMs` 恒为 0。
 */
function useRefreshRound(refreshMs?: number): number {
  const [round, setRound] = useState(0);
  useEffect(() => {
    if (!refreshMs) return;
    const bump = () => {
      if (document.visibilityState !== "hidden") setRound((n) => n + 1);
    };
    const timer = setInterval(bump, refreshMs);
    const unsubscribe = subscribeRecovery(bump);
    return () => {
      clearInterval(timer);
      unsubscribe();
    };
  }, [refreshMs]);
  return round;
}

/** `models` 在 server 模型资料里的上下文长度；取不到时保留上一次的。 */
export function useContextWindows(
  models: readonly string[],
  refreshMs?: number,
): Record<string, number> {
  const [windows, setWindows] = useState<Record<string, number>>({});
  const round = useRefreshRound(refreshMs);
  const wanted = JSON.stringify(models);
  useAliveEffect(
    (alive) => {
      const names = JSON.parse(wanted) as string[];
      if (names.length === 0) return;
      void fetchContextWindows(names)
        .then((found) => {
          if (!alive()) return;
          setWindows((previous) => {
            // 问过的名字以这次的答复为准：管理员清空了长度，旧数字不能留着。
            const next = { ...previous };
            for (const name of names) delete next[name];
            return { ...next, ...found };
          });
        })
        .catch(() => {});
    },
    [wanted, round],
  );
  return windows;
}

/**
 * 取账号侧的引擎目录（给了 `refreshMs` 就按它重读）。取不到就空着：模型控件会退回
 * 「还不知道」那一态（什么都不写），而不是编一个目录出来。
 */
export function useEngineCatalog({
  refreshMs,
}: { refreshMs?: number } = {}): EngineCatalogState {
  const [providers, setProviders] = useState<EngineProvider[]>([]);
  const [profiles, setProfiles] = useState<EngineProfile[]>([]);
  const [loaded, setLoaded] = useState(false);
  const round = useRefreshRound(refreshMs);
  useAliveEffect(
    (alive) => {
      void Promise.all([
        api<{ providers?: EngineProvider[] }>("/v1/engine/providers"),
        api<{ profiles?: EngineProfile[] }>("/v1/engine/profiles"),
      ])
        .then(([providerResult, profileResult]) => {
          if (!alive()) return;
          setProviders(providerResult.providers ?? []);
          setProfiles(profileResult.profiles ?? []);
          setLoaded(true);
        })
        .catch(() => {});
    },
    [round],
  );
  return { providers, profiles, catalog: toPickerCatalog(providers), loaded };
}

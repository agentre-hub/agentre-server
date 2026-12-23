/**
 * 共享界面包「用量」三个视图在控制台这一侧的数据端口（规格 2026-12-22-token-usage「控制台」）。
 * 范围固定是整个账号；数字、名字、排序与金额全部由 server 算好，这里只把接口的蛇形字段换成
 * 视图的字段，并说明什么时候该重取：页面看得见时每分钟一次，加上账号通道送来的变化。
 *
 * 端口必须是模块级常量：共享包把换了引用当作换了数据来源。
 */
import {
  whileVisible,
  type BillPort,
  type CostRankRow,
  type ModelPrice,
  type PriceList,
  type PriceProblem,
  type PricePort,
  type PriceSaveResult,
  type UsageBill,
  type UsageDataPort,
  type UsageDay,
  type UsageMoney,
  type UsageOverview,
  type UsageRankIdentity,
  type UsageTokens,
} from "@agentre-hub/agentre-ui";

import { subscribeAccountChannel } from "@/hooks/use-account-channel";
import {
  AccountChannelSyncVersion,
  AccountChannelUsageUpdated,
} from "@/lib/accountChannel";
import { api, ApiError } from "@/lib/api";
import { MODEL_PRICE_CODES } from "@/lib/errorCodes";

const PRICES_PATH = "/v1/model-prices";

interface WireTokens {
  input: number;
  output: number;
  cache_read: number;
  cache_write: number;
}
interface WireDay {
  day: string;
  main: WireTokens;
  subagent: WireTokens;
}
interface WireMoney {
  usd: string;
  cents: number;
  under_one_cent: boolean;
}
interface WireRank {
  key: string;
  kind: UsageRankIdentity["kind"];
  name: string;
  avatar_color?: string;
  avatar_icon?: string;
  device?: { kind: string; online: boolean; reported_through: string };
}
type WireTokenRank = WireRank & { tokens: WireTokens };
type WireCostRank = WireRank & { cost: WireMoney };

interface WireOverview {
  empty: boolean;
  today: string;
  from: string;
  heatmap: WireDay[];
  days: WireDay[];
  agents: WireTokenRank[];
  projects: WireTokenRank[];
  models: WireTokenRank[];
  devices: WireTokenRank[];
}

interface WireBill {
  month: string;
  this_month: string;
  first_month: string;
  from: string;
  to: string;
  total: WireMoney;
  providers: WireMoney;
  unbound: WireMoney;
  days: { day: string; providers: WireMoney; unbound: WireMoney }[];
  groups: {
    provider: { key: string; kind: "" | "none" | "deleted"; name: string };
    cost: WireMoney;
    rows: {
      model: string;
      tokens: WireTokens;
      cost: WireMoney;
      source: "custom" | "official" | "unpriced";
      series: string;
    }[];
  }[];
  agents: WireCostRank[];
  projects: WireCostRank[];
  devices: WireCostRank[];
}

/** 两条读取共用的外形：数据，或者「没开启活跃统计」。其余一律当失败。 */
type Answer<K extends string, T> = { status: string } & { [key in K]?: T };

function unwrap<K extends string, T>(
  answer: Answer<K, T>,
  key: K,
): T | { notEnabled: true } {
  const data = answer[key] as T | undefined;
  if (answer.status === "ready" && data) return data;
  if (answer.status === "not_enabled" && !data) return { notEnabled: true };
  throw new Error(`usage answer: unexpected status ${answer.status}`);
}

const tokens = (t: WireTokens): UsageTokens => ({
  input: t.input,
  output: t.output,
  cacheRead: t.cache_read,
  cacheWrite: t.cache_write,
});
const day = (d: WireDay): UsageDay => ({
  day: d.day,
  main: tokens(d.main),
  subagent: tokens(d.subagent),
});
const money = (m: WireMoney): UsageMoney => ({
  usd: m.usd,
  cents: m.cents,
  underOneCent: m.under_one_cent,
});
const identity = (r: WireRank): UsageRankIdentity => ({
  key: r.key,
  kind: r.kind,
  name: r.name,
  avatarColor: r.avatar_color,
  avatarIcon: r.avatar_icon,
  device: r.device && {
    kind: r.device.kind,
    online: r.device.online,
    reportedThrough: r.device.reported_through,
  },
});
const tokenRank = (r: WireTokenRank) => ({
  ...identity(r),
  tokens: tokens(r.tokens),
});
const costRank = (r: WireCostRank): CostRankRow => ({
  ...identity(r),
  cost: money(r.cost),
});

const toOverview = (o: WireOverview): UsageOverview => ({
  empty: o.empty,
  today: o.today,
  from: o.from,
  heatmap: o.heatmap.map(day),
  days: o.days.map(day),
  agents: o.agents.map(tokenRank),
  projects: o.projects.map(tokenRank),
  models: o.models.map(tokenRank),
  devices: o.devices.map(tokenRank),
});

const toBill = (b: WireBill): UsageBill => ({
  month: b.month,
  thisMonth: b.this_month,
  firstMonth: b.first_month,
  from: b.from,
  to: b.to,
  total: money(b.total),
  providers: money(b.providers),
  unbound: money(b.unbound),
  days: b.days.map((d) => ({
    day: d.day,
    providers: money(d.providers),
    unbound: money(d.unbound),
  })),
  groups: b.groups.map((g) => ({
    provider: g.provider,
    cost: money(g.cost),
    rows: g.rows.map((r) => ({
      model: r.model,
      tokens: tokens(r.tokens),
      cost: money(r.cost),
      source: r.source,
      series: r.series,
    })),
  })),
  agents: b.agents.map(costRank),
  projects: b.projects.map(costRank),
  devices: b.devices.map(costRank),
});

const liveOn = (signals: string[]) => (onChange: () => void) =>
  whileVisible(onChange, (changed) =>
    subscribeAccountChannel(signals, changed),
  );

export const usagePort: UsageDataPort = {
  loadOverview: async (range) => {
    const got = unwrap(
      await api<Answer<"overview", WireOverview>>(
        `/v1/usage/overview?range=${range}`,
      ),
      "overview",
    );
    return "notEnabled" in got ? got : toOverview(got);
  },
  subscribe: liveOn([AccountChannelUsageUpdated]),
};

export const billPort: BillPort = {
  loadBill: async (month) => {
    const query = month ? `?month=${encodeURIComponent(month)}` : "";
    const got = unwrap(
      await api<Answer<"bill", WireBill>>(`/v1/usage/bill${query}`),
      "bill",
    );
    return "notEnabled" in got ? got : toBill(got);
  },
  // 单价随账号同步：别处改了单价，账单要跟着重算。
  subscribe: liveOn([AccountChannelUsageUpdated, AccountChannelSyncVersion]),
};

interface WirePrice {
  input: number;
  output: number;
  cache_read: number | null;
  cache_write_5m: number | null;
  cache_write_1h: number | null;
}

interface WirePriceRow {
  name: string;
  series: boolean;
  covers: number;
  source: "custom" | "official" | "unpriced";
  priced_by: string;
  price: WirePrice | null;
  clearable: boolean;
  after_clear: "" | "custom" | "official" | "unpriced";
}

const toPrice = (p: WirePrice): ModelPrice => ({
  input: p.input,
  output: p.output,
  cacheRead: p.cache_read,
  cacheWrite5m: p.cache_write_5m,
  cacheWrite1h: p.cache_write_1h,
});

/** 接口的字段名 → 视图的格子。认不出的字段不指给任何一格。 */
const PRICE_FIELDS: Record<string, PriceProblem["field"]> = {
  name: "name",
  input: "input",
  output: "output",
  cache_read: "cacheRead",
  cache_write_5m: "cacheWrite5m",
  cache_write_1h: "cacheWrite1h",
};

/**
 * 写入没成功时能说什么：server 点名了字段就指到那一格；它给的业务错误句子是写给人看的；
 * 断网、超时与网关页没有这样一句话，交给视图的通用说法。
 */
function writeFailure(err: unknown): PriceSaveResult {
  if (!(err instanceof ApiError)) return { ok: false };
  if (err.code === MODEL_PRICE_CODES.ModelPriceInvalid) {
    const first = (
      err.data as { errors?: { field: string; code: string }[] } | undefined
    )?.errors?.[0];
    const field = first && PRICE_FIELDS[first.field];
    if (field) return { ok: false, problem: { field, reason: first.code } };
  }
  return { ok: false, message: err.message };
}

async function write(
  path: string,
  init: RequestInit,
): Promise<PriceSaveResult> {
  try {
    await api(path, init);
    return { ok: true };
  } catch (err) {
    return writeFailure(err);
  }
}

export const pricePort: PricePort = {
  loadPrices: async (): Promise<PriceList> => {
    const got = await api<{
      groups: {
        provider: { key: string; kind: "" | "none" | "deleted"; name: string };
        rows: WirePriceRow[];
      }[];
    }>(PRICES_PATH);
    return {
      groups: got.groups.map((g) => ({
        provider: g.provider,
        rows: g.rows.map((r) => ({
          name: r.name,
          series: r.series,
          covers: r.covers,
          source: r.source,
          pricedBy: r.priced_by,
          price: r.price && toPrice(r.price),
          clearable: r.clearable,
          afterClear: r.after_clear,
        })),
      })),
    };
  },
  previewSeries: async (providerKey, pattern, model) => {
    const query = new URLSearchParams({
      provider_key: providerKey,
      pattern,
      model,
    });
    const got = await api<{
      problem: string;
      applies: string[] | null;
      own_priced: string[] | null;
      other_series: string[] | null;
    }>(`${PRICES_PATH}/preview?${query}`);
    return {
      problem: got.problem,
      applies: got.applies ?? [],
      ownPriced: got.own_priced ?? [],
      otherSeries: got.other_series ?? [],
    };
  },
  savePrice: ({ providerKey, name, add, price }) =>
    write(PRICES_PATH, {
      method: "PUT",
      body: JSON.stringify({
        provider_key: providerKey,
        name,
        add,
        input: price.input,
        output: price.output,
        cache_read: price.cacheRead,
        cache_write_5m: price.cacheWrite5m,
        cache_write_1h: price.cacheWrite1h,
      }),
    }),
  clearPrice: (providerKey, name) =>
    write(
      `${PRICES_PATH}?${new URLSearchParams({ provider_key: providerKey, name })}`,
      { method: "DELETE" },
    ),
  subscribe: liveOn([AccountChannelSyncVersion]),
};

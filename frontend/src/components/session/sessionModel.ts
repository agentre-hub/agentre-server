import {
  EventContextWindowUpdated,
  EventDone,
  EventUsage,
  EventUsageRecorded,
} from "@agentre-hub/agentre-wire";
import type {
  PickerProvider,
  TranscriptMessage,
} from "@agentre-hub/agentre-ui";

/**
 * 「这条会话此刻算作用哪个模型、它的上下文窗口多大」。
 *
 * 取值顺序（agentre spec「上下文长度」）：后端实测（> 0）→ 供应商模型里填的 →
 * 模型资料 → 不知道。wire 上 `context_window_updated` 的 `tokens: 0` 带模型 =
 * 后端没有自己的数字、此刻在跑的是这个模型，之前报过的作废。
 *
 * 模型名与系列的匹配归 server（`/v1/engine/context-windows` 与供应商列表上的
 * `catalog_context_window`），浏览器只按模型 ID 原样取数，不自己匹配。
 *
 * 纯函数，不碰任何宿主设施：目录怎么来（REST 的 `/v1/engine/providers`，见
 * `lib/engineCatalog`）由调用方解决，这里只认共享包的 `PickerProvider`。
 */

/**
 * 这条会话**上一次真的用过**的模型 ID；一条都没报过时是空串。
 *
 * 从后往前找第一条报得出模型的**助手**消息，与桌面端 `latestAssistantModel` 逐条
 * 同义 —— 特别是「末条助手消息的 `model` 还是空」时要继续往前找，而不是就此认输：
 * 正在跑的那一轮就是这个形状（消息已经开了，模型要等终态帧才填进来）。
 *
 * 空串是一个诚实的答案，调用方据此整块不摆。绝不退回「配置里写的那个模型」——
 * 那是**下一轮**会用的，不是这条会话用过的。
 */
export function lastUsedModelId(
  messages: readonly TranscriptMessage[],
): string {
  for (let i = messages.length - 1; i >= 0; i--) {
    const message = messages[i];
    if (message.role !== "assistant") continue;
    if (message.model) return message.model;
  }
  return "";
}

/** 换模型选择的那两种持久 notice（换供应商目标 / 换 CLI 自带模型）。 */
const MODEL_SWITCH_NOTICE_KINDS = new Set(["switch", "cli_model"]);

/**
 * `lastUsedModelId` 报出模型的那一轮之后，会话的模型选择又换过没有。
 *
 * 切换 notice 落在报出模型的那条助手消息里或更后面 = 选择是在那一轮开跑之后才换的
 * （轮中挂起或轮后空闲切换），那一轮报的是旧选择跑出来的历史，不是下一轮会跑的。
 * 页内这一点由 pill 自己记着；刷新之后能证明它的只剩转录里的这条 notice。
 * 一条报出模型的消息都没有时是 false（没有可作废的报告）。
 */
export function modelChoiceChangedSinceLastUse(
  messages: readonly TranscriptMessage[],
): boolean {
  for (let i = messages.length - 1; i >= 0; i--) {
    const message = messages[i];
    if (
      message.blocks?.some(
        (b) =>
          b.type === "notice" &&
          MODEL_SWITCH_NOTICE_KINDS.has(b.noticeKind ?? ""),
      )
    )
      return messages
        .slice(0, i + 1)
        .some((m) => m.role === "assistant" && !!m.model);
    if (message.role === "assistant" && message.model) return false;
  }
  return false;
}

export interface SessionContextReport {
  /** 后端实测的窗口；0 = 没有。 */
  window: number;
  /** 事件流里最后说出的在跑模型；空串 = 没说过。 */
  model: string;
}

/**
 * 从事件流里取实测窗口与在跑的模型。模型的来路按先后：`context_window_updated`
 * 带的、记账帧 `usage_recorded`（只算主线；轮中打开时预览帧早已过去，靠它）、终态
 * 帧 `done`。
 *
 * `silentDoneVoids`（Claude Code）：它的实测值只来自用户自己的 CLI 设置，每轮终态
 * 帧都会带上；一轮收尾没带，说明没有 —— 以前版本按查表结果落下的数字随之作废。
 */
export function sessionContextReport(
  frames: readonly { event?: unknown }[],
  silentDoneVoids = false,
): SessionContextReport {
  let window = 0;
  let model = "";
  let reportedThisTurn = false;
  for (const frame of frames) {
    const event = (frame.event ?? {}) as {
      kind?: string;
      tokens?: number;
      contextWindow?: number;
      model?: string;
      subagent?: boolean;
    };
    switch (event.kind) {
      case EventContextWindowUpdated:
        if (event.tokens && event.tokens > 0) {
          window = event.tokens;
          reportedThisTurn = true;
        } else if (event.model) window = 0;
        if (event.model) model = event.model;
        break;
      case EventUsage:
        if (event.contextWindow && event.contextWindow > 0) {
          window = event.contextWindow;
          reportedThisTurn = true;
        }
        break;
      case EventUsageRecorded:
        if (!event.subagent && event.model) model = event.model;
        break;
      case EventDone:
        if (event.model) {
          model = event.model;
          if (silentDoneVoids && !reportedThisTurn) window = 0;
        }
        reportedThisTurn = false;
        break;
      default:
        break;
    }
  }
  return { window, model };
}

export interface ContextWindowInput {
  /** 后端实测的窗口（`sessionContextReport`）。0 = 没有。 */
  runtimeWindow: number;
  /** 引擎目录（`toPickerCatalog`：每个模型的数字是「填的，留空取资料」）。 */
  catalog: readonly PickerProvider[];
  /** 这条会话此刻生效的供应商；同一个模型 ID 在几家都有时以它为准。 */
  providerKey?: string;
  /** 此刻在跑的模型，没有时是上一次真的用过的（`lastUsedModelId`）。 */
  lastUsedModelId: string;
  /** 这条会话此刻钉着 / 跟随解析到的模型（底栏那颗 pill 的 `modelId`）。 */
  pinnedModelId: string;
  /** 目录里没有的模型名在 server 模型资料里查到的长度。 */
  catalogWindows?: Readonly<Record<string, number>>;
}

/** 目录里叫这个 ID 的那个模型上的数字；会话自己的供应商优先。 */
function providerModelWindow(
  input: ContextWindowInput,
  modelId: string,
): number {
  const own = input.catalog.find((p) => p.providerKey === input.providerKey);
  const mine = own?.models.find((m) => m.modelId === modelId);
  if (mine) return mine.contextWindow ?? 0;
  for (const provider of input.catalog) {
    const model = provider.models.find((m) => m.modelId === modelId);
    if (model?.contextWindow) return model.contextWindow;
  }
  return 0;
}

/**
 * 这条会话该按多大的窗口画进度条；答不出是 0（整块不摆）。
 *
 * 实测值优先，然后是供应商模型上的数字，最后才按模型名查资料。每一级都先看在跑（或上一次
 * 用过）的模型，再看会话钉着的：后端报的名字可能带日期后缀，在供应商里对不上，这时用户在
 * 钉着的那个模型上填的数字仍然优先于资料，与桌面端相同。查不到就是 0，不编一个分母出来。
 */
export function resolveContextWindow(input: ContextWindowInput): number {
  if (input.runtimeWindow > 0) return input.runtimeWindow;
  const models = [input.lastUsedModelId, input.pinnedModelId].filter(Boolean);
  for (const model of models) {
    const window = providerModelWindow(input, model);
    if (window > 0) return window;
  }
  for (const model of models) {
    const window = input.catalogWindows?.[model];
    if (window) return window;
  }
  return 0;
}

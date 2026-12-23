import type { TranscriptTurnOrigin } from "@agentre-hub/agentre-ui";
import { rpcMethods } from "@agentre-hub/agentre-wire";
import type {
  AnyRpcMethod,
  DurableNotification,
  SessionSummary,
} from "@agentre-hub/agentre-wire";
import type { MessageInitShape } from "@bufbuild/protobuf";

import {
  toTranscriptFrame,
  type SessionEventFrame,
} from "@/components/session/transcriptFrame";
import { turnDoneFrames } from "@/components/session/turnDone";
import { api } from "@/lib/api";
import { applyDurableFrames } from "@/lib/relayClient";
import { withRelayClient } from "@/lib/relayClientPool";
import { machineTarget } from "@/lib/relayTarget";

/**
 * GET /v1/agent-sessions 的一行。第一列是身份（`conversation_id`，决策 1），其余是
 * 这条对话在**账号**里记着的样子 —— 机器离线时中继给不出摘要，头部认得出这条对话
 * 全靠它。
 *
 * cwd 不在这里，而且永远不会在（R19：路径不下行），所以由它派生的摘要上没有 cwd。
 */
export interface MirrorSessionItem {
  conversation_id: string;
  /** 发起这条对话那一端的指纹。留作来源标注与授权，不再是身份的一半。 */
  peer_fingerprint: string;
  /** 当前承载这条对话的机器；与发起端可以不同。 */
  device_fingerprint: string;
  title?: string;
  agent_sync_id?: string;
  /**
   * 这条对话归哪个项目。服务端按镜像的 cwd 与账号项目树上的路径就地判定（决策 12），
   * 配不上时留空 —— 路径本身永不下行（R19），所以这里能拿到的只有这个标识。
   *
   * 它是 agentred 那种自己不记项目的发起端唯一说得出项目的来路：中继摘要上那一格
   * 是发起端自己报的，两处各答各的。
   */
  project_sync_id?: string;
  backend_type?: string;
  lifecycle_state?: string;
  waiting_for_input?: boolean;
  /** 主对话那一轮之外还有 AI 在干活。 */
  bg_running?: boolean;
  last_message_at?: number;
  /**
   * 这条对话自己钉的 ModelTarget（两者皆空 = 跟随 Agent 绑定）。镜像自发起端那两列，
   * 机器离线时模型那一格据此仍显示得出——这正是「已保存」承诺的一部分。
   */
  provider_key?: string;
  model_key?: string;
  /** CLI 自带模型选择（空 = 跟随 Agent 绑定；"cli-default" | "fixed"）及其模型 id。 */
  cli_model_mode?: string;
  cli_model?: string;
  /** 外部应用或插件发起这条会话时的来源标注；由人直接发起时省略。 */
  origin?: TranscriptTurnOrigin;
  /**
   * 承载这条对话的设备已从账号移除。**只有按 conversation_id 精确查这一行时才有**：
   * 列表、组骨架与别的读端都不带它。名字是设备最后的称呼，可能为空（控制台自己显示
   * 指纹前 12 位）。
   */
  removed_device?: { name: string };
}

/** 已移除的设备：指纹是寻址与悬停用的那一格，name 是最后的称呼（可能为空）。 */
export interface RemovedDevice {
  fingerprint: string;
  name: string;
}

/**
 * 一行镜像 → 已移除设备。没有 removed_device 这一格时交回 undefined。
 *
 * 指纹取 row 上承载设备那一格：服务端只在设备确实已移除时才填 removed_device，
 * 两者因此是同一个事实的两半。
 */
export function removedDeviceOf(
  row: MirrorSessionItem,
): RemovedDevice | undefined {
  if (!row.removed_device) return undefined;
  return {
    fingerprint: row.device_fingerprint,
    name: row.removed_device.name ?? "",
  };
}

/**
 * GET /v1/agent-sessions/transcript 的一页。frames 是 wire.DurableNotification 原样，
 * 因此解得动它的是与实时流同一条路径（applyDurableFrames）。
 *
 * cursor 是**这一次读到哪**，不是这条对话的最新 seq —— 机器在线时实时流还在往前跑，
 * 拿它当「到此为止都读完了」会把后面的实时帧全判成重复。这里只用它翻下一页。
 */
export interface MirrorTranscriptPage {
  frames?: DurableNotification[];
  cursor: number;
  has_more: boolean;
  /** 反向读那一页里最老那条的 seq —— 往上翻的下一次入参。 */
  oldest_seq?: number;
  /** 还有没有更早的。 */
  has_before?: boolean;
}

/**
 * 取这条对话在账号镜像里的那一行。
 *
 * 从前这里有一整段**猜**：身份是 (发起端指纹, 那一端的会话号) 一对，而 URL 上只有
 * 会话号，于是要按「索引行给了发起端就认那一行、否则先认这台机器自己发起的、再否则
 * 认账号里唯一一条同号的」逐级退让。`conversation_id` 全局唯一之后没有可猜的余地：
 * 按它精确查，至多命中一行（服务端 `SavedSessionsRequest.conversation_id` 那条路
 * 不分组、不分页）。
 *
 * 交回的是整行：标题、Agent 身份、模型目标都在这一行上，而机器离线时中继根本给不出
 * 摘要，头部要认得出这条对话就只剩这一条来路；`device_fingerprint` 同时是「该连
 * 哪台机器」的答案。
 *
 * 读不到（端点失败 / 没有这一行）时交回 undefined 而不抛：调用方手里可能已经有索引
 * 行传下来的东西，转录照读得到，不该被这一次取数失败连坐。
 */
export async function fetchMirrorRow(
  conversationId: string,
): Promise<MirrorSessionItem | undefined> {
  try {
    return await readMirrorRow(conversationId);
  } catch {
    return undefined;
  }
}

/**
 * 同一次精确认领，但**失败照抛**：undefined 只表示「账号里没有这一行」。
 *
 * 按地址打开会话时要靠这一行认出承载机器（规格 2026-09-17-chat-session-url），
 * 那里「没有这一行」会落到 `?device=` 或「找不到」，而端点抖了一下只该让人重试——
 * 两者混成一个 undefined，一次网络失败就会被说成这条对话不存在。
 */
export async function readMirrorRow(
  conversationId: string,
): Promise<MirrorSessionItem | undefined> {
  const res = await api<{ items?: MirrorSessionItem[] }>(
    `/v1/agent-sessions?conversation_id=${encodeURIComponent(conversationId)}`,
  );
  return (res.items ?? []).find((r) => r.conversation_id === conversationId);
}

/**
 * 账号镜像那一行 → 详情头部认得动的摘要。
 *
 * 它是**离线时的替补**，不是中继摘要的等价物：latestSeq 只有承载这条会话的执行端
 * 才知道（这里填 0，补齐的游标另有 mirrorSeqRef 一路），cwd 则永不下行（R19）。
 * 缺的字段一律如实留空，不猜、不填占位。
 */
export function mirrorRowToSummary(row: MirrorSessionItem): SessionSummary {
  return {
    conversationId: row.conversation_id,
    peerFingerprint: row.peer_fingerprint,
    title: row.title,
    agentSyncId: row.agent_sync_id,
    projectSyncId: row.project_sync_id,
    backendType: row.backend_type,
    lifecycleState: row.lifecycle_state ?? "",
    waitingForInput: row.waiting_for_input,
    // 账号里只记「有没有」，摘要上那一格是计数；读者也只问有没有。
    ...(row.bg_running ? { backgroundWork: { agents: 1 } } : {}),
    // `lastMessageAt` 才是 `SessionSummary` 上那一格（头部的最后活动时间读它）。
    // 此前这里写的是 `updatedAt` —— 索引那一行的叫法，摘要上没有这个键，而
    // `WireObject` 的索引签名让它连个类型错误都不报：多出来的键静静躺着没人读，
    // 于是切对话时这一段要等中继的摘要回来才出现，机器离线时则永远不出现。
    lastMessageAt: row.last_message_at,
    latestSeq: 0,
    providerKey: row.provider_key,
    modelKey: row.model_key,
    cliModelMode: row.cli_model_mode,
    cliModel: row.cli_model,
    ...(row.origin?.kind && row.origin?.name
      ? {
          origin: {
            kind: row.origin.kind,
            name: row.origin.name,
            person: row.origin.person ?? "",
          },
        }
      : {}),
  };
}

/**
 * 把模型目标也写到**发起端**那一台。
 *
 * 承载连接的那台未必是发起这条对话的那台，而两边各有一份自己的会话行。这里向池子借
 * 一条到发起端**机器**的通道写一次，写完还回去——它不是这个页面的长连接，没有事件要收。
 * 走 `machine:` 而不是 `conversation:`：目标就是「那一台」，而服务端按对话解析出的是
 * **承载**机器，正是这里要绕开的那一台。
 *
 * 够不着（那台离线等）时**抛出**，由调用方折进「只写成一台」：
 * 这一次选择在承载者上确实生效了，回滚掉是在说一句假话。
 */
export async function writeModelTargetToOrigin(
  origin: string,
  params: { conversationId: string; providerKey: string; modelKey: string },
): Promise<void> {
  await writeToOriginMachine(origin, rpcMethods.setModelTarget, {
    ...params,
    peerFingerprint: origin,
  });
}

/**
 * 把这条会话的思考力度也写到**发起端**那一台（规格 2026-09-01）。
 *
 * 与上面那一跳逐字同构，理由也同一条：两边各有一份自己的会话行，只写承载者的话，
 * 用户在发起端打开会看到旧档位。`reasoningEffort` 空串是**要写下去的值**（改回
 * 跟随引擎配置），不是「不改」，所以这里不做任何空值省略。
 *
 * 够不着时**抛出**，由调用方折进「只写成一台」：承载者上那一次确实生效了，回滚掉
 * 是在说一句假话。
 */
export async function writeReasoningEffortToOrigin(
  origin: string,
  params: { conversationId: string; reasoningEffort: string },
): Promise<void> {
  await writeToOriginMachine(origin, rpcMethods.setSessionReasoningEffort, {
    ...params,
    peerFingerprint: origin,
  });
}

/**
 * 把这条会话的 CLI 自带模型选择也写到**发起端**那一台（规格 2026-10-26）。
 *
 * 与上面两跳同构：`mode` 空串是「跟随 Agent 绑定」，同样是要写下去的值。够不着时
 * **抛出**，由调用方折进「只写成一台」。
 */
export async function writeCLIModelToOrigin(
  origin: string,
  params: { conversationId: string; mode: string; value: string },
): Promise<void> {
  await writeToOriginMachine(origin, rpcMethods.setSessionCLIModel, {
    ...params,
    peerFingerprint: origin,
  });
}

/**
 * writeToOriginMachine 是上面三跳共用的那一段：向池子借一条到发起端**机器**的通道
 * 写一次，写完还回去。走 `machine:` 而不是 `conversation:`：目标就是「那一台」，而
 * 服务端按对话解析出的是**承载**机器，正是这里要绕开的那一台。
 */
async function writeToOriginMachine<M extends AnyRpcMethod>(
  origin: string,
  method: M,
  params: MessageInitShape<M["request"]>,
): Promise<void> {
  await withRelayClient(machineTarget(origin), async (client) => {
    await client.request(method, params);
  });
}

/**
 * 从 server 镜像取这条对话**最后那一段**（规格 2026-08-21-transcript-tail-loading）。
 *
 * beforeSeq=0 是首屏（从最新往回）；往上滚续读时传手上最老那条的 seq，服务端按它
 * 作排他上界再给一页。一页有多大由服务端的预算说了算，这边不传 limit。
 *
 * 入参只有 `conversation_id`：端点的身份键换成它之后不再需要发起端指纹——那正是
 * 从前那段猜测存在的理由。
 *
 * 交回的 lastSeq 是这一页里**最新**那条原始行的 seq（服务端的 cursor，按原始行算，
 * 与投影削掉了多少无关）：首屏拿它预置中继游标，实时流从它之后接上。
 */
export async function loadMirrorTail(
  conversationId: string,
  beforeSeq: number,
): Promise<{
  events: SessionEventFrame[];
  lastSeq: number;
  oldestSeq: number;
  hasBefore: boolean;
  frameCount: number;
}> {
  const events: SessionEventFrame[] = [];
  const query = new URLSearchParams({
    conversation_id: conversationId,
    direction: "backward",
    cursor: String(beforeSeq),
  });
  const page = await api<MirrorTranscriptPage>(
    `/v1/agent-sessions/transcript?${query.toString()}`,
  );
  applyDurableFrames(page.frames ?? [], {
    onEvent: (f, at) => events.push(toTranscriptFrame(f, at)),
    // 轮次结束在转录里是一条分隔标记，同时是这一轮 meta（模型 / 耗时 / 首字 /
    // 速率）的唯一来路 —— 见 doneEventFrame。实时那条还兼着翻「这一轮在不在跑」
    // 并刷新待决策，那两件事回放教不了（见 turnActiveRef），这里只有标记这一半。
    onRunResultDone: (frame, at) =>
      events.push(...turnDoneFrames(conversationId, frame, at)),
  });
  return {
    events,
    // 用服务端交回的 cursor 而不是 applyDurableFrames 的返回值：后者是**投影后**
    // 那些帧里的最大 seq，而窗口最末那帧可能正好被投影丢掉了。差这一格，随后每条
    // 实时帧都会被判成跳号。
    lastSeq: page.cursor ?? 0,
    oldestSeq: page.oldest_seq ?? 0,
    hasBefore: !!page.has_before,
    frameCount: (page.frames ?? []).length,
  };
}

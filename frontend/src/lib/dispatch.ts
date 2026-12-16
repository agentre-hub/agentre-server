import { rpcMethods } from "@agentre-hub/agentre-wire";
/**
 * R15 / R16 的派发逻辑（从 web 发起新对话）。
 *
 *   - 计划由服务端的共享派发函数按设备判定（见 DispatchTargetResponse），chosen 为
 *     null = 没有设备通过，界面逐台渲染原因，不静默失败；
 *   - R16：runtime.run 成功后立刻把这条对话保存进账号（POST /v1/saved-sessions），
 *     于是它不经手动保存就出现在「对话」页——发起即保存（2026-08-18-server-session-
 *     mirror 决策 2），镜像随即对它开始，account 持有的是完整的标题与转录。
 *   - R17：不注入 mcpServers（org / subagent / hook 的真身在桌面端），发起前由
 *     界面说明（见 newconv/DraftSession 里那条 R17 说明）。
 *
 * 路径（Cwd）随确认派发阶段的计划到达浏览器，供屏幕 25 呈现与派发 runtime.run——
 * 这是 R19 红线在主动派活场景下的唯一例外（见 workspace_svc.WebDispatchChoice）。
 */
import { runAckFromProtobuf, type RunParams } from "@agentre-hub/agentre-wire";
import type {
  ChatImageAttachment,
  NewSessionPlanView,
} from "@agentre-hub/agentre-ui";

import { api } from "@/lib/api";
import { deviceStatusView } from "@/lib/enginePorts";
import { randomId } from "@/lib/randomId";
import { RelayClient, RelayError } from "@/lib/relayClient";
import { newConversationId } from "@/lib/conversationId";
import { acquireRelayClient, type RelayLease } from "@/lib/relayClientPool";
import { machineTarget } from "@/lib/relayTarget";
import { browserDisplayName, type RelayTicket } from "@/lib/relayTicket";
import { encodeUserBlocks } from "@/lib/userBlocks";

/**
 * GET /v1/workspace/dispatch-target 的应答（Go 侧 api/workspace.DispatchTargetResponse）：
 * 共享派发函数（agentre pkg/syncwire/dispatch）对每台参与设备的判定，按派发顺序。
 * agrctl 的账号模式读的是同一个应答。
 */
export interface DispatchReason {
  /** dispatch.ReasonCode；设备通过时为空串。 */
  code: string;
  /** 上次在线（Unix 毫秒），不知道为 0。 */
  last_seen: number;
  runtime: string;
  labels: string[];
  project: string;
  provider: string;
  engine: string;
}

export interface DispatchDevice {
  device_id: number;
  device_fingerprint: string;
  device_name: string;
  /** desktop / agentred。 */
  kind: string;
  eligible: boolean;
  chosen: boolean;
  reason: DispatchReason;
}

export interface DispatchTargetResponse {
  agent_sync_id: string;
  found: boolean;
  /** manual / project_default / account_order；没选中时缺席。 */
  chosen_by?: string;
  engine: { sync_id: string; name: string; runtime: string };
  devices: DispatchDevice[];
  chosen: {
    device_fingerprint: string;
    device_id: number;
    device_name: string;
    kind: string;
    cwd?: string;
    /** 这一轮跑的引擎配置：执行端按它从账号引擎快照补全整份配置。 */
    engine_sync_id: string;
    runtime: string;
  } | null;
  projects: { sync_id: string; name: string; configured: boolean }[];
  /** 新会话「跟随 Agent」实际跑的模型与力度（规格 2026-12-10）：用成员生效配置时叠上成员覆盖。 */
  effective_model?: {
    provider_key?: string;
    model_key?: string;
    model_name?: string;
    cli_model?: string;
  };
  effective_reasoning_effort?: string;
}

/**
 * 派发计划就是服务端的应答本身：草稿页把它交给共享包的设备芯片（经
 * `toNewSessionPlanView`），派发时取 `chosen`。
 */
export type DispatchPlan = DispatchTargetResponse;

export interface DispatchPlanQuery {
  agentSyncId: string;
  /** 空 = 不挑项目，一条不钉项目的自由会话（服务端据此不做项目路径判定）。 */
  projectSyncId?: string;
  /**
   * 「只影响这一次」手动指定的设备指纹，作为 ?device= 送给服务端。空 = 由服务端按派发
   * 顺序挑。手动那台跑不了时服务端按共享派发函数的规则退回下一级（chosen_by 如实说明）。
   *
   * 挑设备只能由服务端重算：cwd 只在 chosen 上（R19 的例外只开给选中的那台）。
   */
  device?: string;
  /** 本会话换用的引擎配置（模型胶囊的「引擎配置」一节）；空 = 成员生效的那份。 */
  engineSyncId?: string;
}

/** 取某成员（+ 可选项目 + 可选手动指定设备 + 可选换用的引擎配置）的派发计划。
 *
 * 入参是结构体而不是并排几个 string：几个标识挨着传，写颠倒了 TypeScript 一句话都不会
 * 说（都是 string），跑起来却会派到另一台机器上。 */
export async function fetchDispatchPlan(
  input: DispatchPlanQuery,
): Promise<DispatchPlan> {
  const qs = new URLSearchParams({ agent_sync_id: input.agentSyncId });
  if (input.projectSyncId) qs.set("project_sync_id", input.projectSyncId);
  if (input.device) qs.set("device", input.device);
  if (input.engineSyncId) qs.set("engine_sync_id", input.engineSyncId);
  return api<DispatchTargetResponse>(
    `/v1/workspace/dispatch-target?${qs.toString()}`,
  );
}

/**
 * 派发计划 → 共享包「将在 [设备] 上运行」的视图。设备顺序与原因原样过去（文案由共享包按
 * 原因码写）；项目路径只有选中的那台有——服务端也只给它（R19）。
 * `providerName` 是这份引擎配置绑定的供应商名（空 = 原生登录），应答里没有，由调用方从
 * 账号引擎目录翻出来。
 */
export function toNewSessionPlanView(
  plan: DispatchPlan,
  engine: { providerName?: string } = {},
): NewSessionPlanView {
  const chosen = plan.chosen;
  return {
    found: plan.found && chosen !== null,
    chosen: chosen?.device_fingerprint ?? "",
    chosenBy: chosen ? (plan.chosen_by ?? "") : "",
    engine: {
      name: plan.engine.name,
      ...(engine.providerName ? { providerName: engine.providerName } : {}),
    },
    devices: plan.devices.map((device) => ({
      ...deviceStatusView(device),
      chosen: device.chosen,
      ...(chosen && device.device_fingerprint === chosen.device_fingerprint
        ? { projectPath: chosen.cwd || undefined }
        : {}),
    })),
  };
}

/** 标题派生：首行 + 视觉截断（镜像桌面端 sessionTitleFromFirstMessage）。 */
export function deriveTitle(text: string): string {
  const first = text.trim().split("\n")[0]?.trim() ?? "";
  return first.length > 60 ? `${first.slice(0, 60)}…` : first;
}

export interface DispatchedSession {
  /** 这条对话的身份（决策 1）。发起端——也就是这个浏览器——在这里铸出来。 */
  conversationId: string;
  deviceId: number;
  deviceFingerprint: string;
  /**
   * 这条对话的标题 —— `deriveTitle(第一句话)`，就是这一次送给 daemon 的那一份。
   *
   * 交出来是为了落地那一屏的**第一帧**就说得出这条对话叫什么：`session.list` 要
   * 等中继票 + WS + attach，账号镜像那一行要等一次 HTTP，两条都没落地时详情头部
   * 只能退回 `#<会话号>`。而这个名字派发那一刻就在手里，没有理由让用户先看一串
   * 十六位数字。它不是猜的，也不会与落库那一份不一致 —— 同一个函数算的同一件事。
   */
  title: string;
  /**
   * 送过线的**那一句**（`userText`，与上面的 `title` 出自同一段文字，只是没截断）。
   *
   * 交出来的理由与 `title` 逐字同构，只是它填的是转录那一带而不是头部：草稿页在派发
   * 在飞时已经把这句话与三点画出来了（`DraftPending`），而落地那一屏从**空事件表**
   * 起手 —— 转录的两条来路（账号镜像的一次 HTTP、中继的票 + WS + attach + 补齐）
   * 都要往返，期间那一带只剩一片骨架。用户刚说完话就眼看着自己的话消失、界面重搭
   * 一遍，而那正是他最想知道「开起来了没有」的时候。
   *
   * 只是**接力**，不是一条真消息：转录一有内容它就让位（见 SessionDetailView 的
   * `initialUserText`），也从不进 `events`。
   */
  userText: string;
  /**
   * 这条对话的**发起端**指纹 —— 就是这个浏览器的中继标识（`sourceClient.peerFingerprint`），
   * 与承载它的 `deviceFingerprint` 不是一回事。
   *
   * 落地那一屏（右栏 / 移动端下钻）拿它去问镜像的历史、去记「已读」，而账号里这条
   * 对话的身份键正是 (发起端指纹, 会话号)（决策 17，与上面那次保存报的完全一致）。
   * 交出机器指纹的话两处问的都是一个账号里不存在的身份：转录一帧都读不回来，
   * 「已读」也记在一条不存在的对话上。
   */
  peerFingerprint: string;
  /**
   * 这条对话钉住模型目标了没有。
   *
   * 跟随 Agent 绑定（没什么可钉）时恒为真。假只有一种含义：用户**选了**一个模型、
   * 第一轮也确实按它跑了，但那台机器没能把它记下来 —— 于是后续轮次会回到跟随
   * 绑定。这句话必须传出去，否则详情页会对着一条其实没钉住的对话显示「跟随
   * Agent 绑定」，而用户明明选过。
   */
  modelPinned: boolean;
  /**
   * 这条对话钉住思考力度了没有。语义与上面那一格逐字同构：没选（跟随引擎配置）时
   * 恒为真；假只有一种含义 —— 用户选了一档、第一轮也确实按它跑了，但那台机器没能
   * 把它记下来，于是后续轮次回到引擎配置。不说出来的话，详情页会对着一条其实没钉
   * 住的对话显示「默认」，而用户明明选过。
   */
  reasoningEffortPinned: boolean;
  /**
   * 这条对话存进账号了没有（R16 的发起即保存）。
   *
   * 真 = 账号里有它了，左栏下一轮取数就列得出。假只有一种含义：会话**已经在那台
   * 机器上跑起来了**，但账号里没有它 —— 于是左栏列不出它，右栏却开着，看上去和
   * 「派发根本没成功」一模一样。这句话必须传出去，否则用户手里只剩一个自己无法
   * 证伪的矛盾画面（server 的 500 只落在服务端日志里，浏览器这头什么都没有）。
   *
   * 与上面两格钉住同构：都不参与派发的成败判定，都必须如实回报。
   */
  savedToAccount: boolean;
}

export interface DispatchInput {
  plan: DispatchPlan;
  message: string;
  sourceClient: RelayTicket;
  /**
   * 已经建好的连接。草稿页开局就连上了选中那台机器（问权限档位用的正是它），
   * 给进来就复用：再开一条等于同一台机器上两条会话连接，而第一条的失败信息会被
   * 第二条覆盖。这次派发不负责关它 —— 不是这次建的。
   */
  client?: RelayClient;
  /**
   * 这一轮的权限档位。空 = 不带，由执行端按后端预设解析。
   *
   * 调用方必须先确认该后端**报出了**非空的档位集合再给：daemon 在 piagent 那一路
   * 把这个字段当远端 generation token 比对（`internal/daemon/handlers/runtime.go`），
   * 塞一个真档位进去会让那一轮被判成 stale。
   */
  permissionMode?: string;
  /**
   * 这条对话钉的模型目标。两格皆空 = 跟随 Agent 绑定：既不带过线也不去钉。
   */
  modelTarget?: { providerKey: string; modelKey: string };
  /**
   * 这条对话选定的 CLI 自带模型（规格 2026-10-26），与 `cli_model_mode` / `cli_model`
   * 两列逐字同义。`mode` 空 = 跟随 Agent 绑定：既不带过线也不去钉（硬不变量 2）。
   *
   * 与供应商目标互斥：执行端拒收两者并存的 run，所以给了供应商目标就只带供应商
   * 目标 —— 这条互斥归派发这一处边界，不留给每个调用方各自记得。
   */
  cliModel?: { mode: string; value: string };
  /**
   * 这条对话选定的思考力度（六档，空 = 跟随引擎配置）。空时既不带过线也不去钉:
   * 带一个空值等于浏览器在主张「这条会话显式选了默认档」，执行端据此会把引擎配置
   * 整个丢掉（规格 2026-09-01 硬不变量 6）。
   */
  reasoningEffort?: string;
  /**
   * 第一句话里贴的图。空 / 省略 = 这一轮没有附件,不带 `userBlocks` 过线。
   *
   * 与 `message` 同属**用户这一次说的话**,所以走同一次 `runtime.run`:分两次发的话
   * 图会落成另一条用户消息,而它本来是这一句的一部分。
   */
  images?: readonly ChatImageAttachment[];
}

/**
 * 送过线的 runtime.run 参数：领域 RunParams 里的那些格，外加引擎配置的身份
 * （RuntimeRunRequest.engine_profile，只有 type 与 sync_id）。
 */
type DispatchRunParams = Partial<RunParams> &
  Pick<RunParams, "agentId" | "conversationId"> & {
    engineProfile: { type: string; syncId: string };
  };

export class DispatchConnectionError extends Error {
  constructor(cause: unknown) {
    super(cause instanceof Error ? cause.message : String(cause), { cause });
    this.name = "DispatchConnectionError";
  }
}

/**
 * 等 runtime.run 的应答超时：请求可能已经送达，那条对话也许已经在那台机器上开起来了。
 * 与「连不上」分开成一类——界面据此说「可能已经开始了」并引导去列表看，而不是给「重试」
 * （重试会铸一个新编号，一条变两条）。
 */
export class DispatchTimeoutError extends Error {
  constructor(cause: unknown) {
    super(cause instanceof Error ? cause.message : String(cause), { cause });
    this.name = "DispatchTimeoutError";
  }
}

/**
 * 这是中继客户端的「等应答超时」（码 -1、帧已交出去，带 `timedOut` 记号）。
 * 码 -1 还被未就绪 / 断开共用，只有这一种既「可能已送达」又有人在等它的回执。
 */
export function isRelayRequestTimeout(error: unknown): error is RelayError {
  return error instanceof RelayError && error.timedOut;
}

export class DispatchRunError extends Error {
  constructor(cause: unknown) {
    super(cause instanceof Error ? cause.message : String(cause), { cause });
    this.name = "DispatchRunError";
  }
}

export type PiHandshakeStep = "register" | "prepare" | "start";

/**
 * agentred 上跑 Pi 时，runtime.run 必须走三步握手（注册 → 准备 → 启动），
 * 三步在 permissionMode 里携带同一个 generation owner token，启动步再带上准备步
 * 返回的 providerSessionId。桌面端自管 Pi，保持单次普通 run。
 */
export function isAgentredPiRun(
  deviceKind: string | undefined,
  backendType: string | undefined,
): boolean {
  return deviceKind === "agentred" && backendType === "piagent";
}

export async function runAgentredPiHandshake<
  TParams extends {
    conversationId: string;
    peerFingerprint?: string;
    permissionMode?: string;
    providerSessionId?: string;
  },
>(input: {
  params: TParams;
  requestRun: (
    runParams: TParams,
    step: PiHandshakeStep,
  ) => Promise<Parameters<typeof runAckFromProtobuf>[0]>;
  abort: (params: {
    conversationId: string;
    peerFingerprint?: string;
  }) => Promise<unknown>;
}): Promise<ReturnType<typeof runAckFromProtobuf>> {
  const generationOwner = `web-pi-generation-${randomId()}`;
  const piParams: TParams = {
    ...input.params,
    permissionMode: generationOwner,
  };
  let registered = false;
  try {
    const registration = runAckFromProtobuf(
      await input.requestRun(piParams, "register"),
    );
    registered = true;
    if (registration.conversationId !== input.params.conversationId) {
      throw new DispatchRunError(
        new Error("Pi registration acknowledged a different session"),
      );
    }
    const prepared = runAckFromProtobuf(
      await input.requestRun(piParams, "prepare"),
    );
    const providerSessionId = prepared.providerSessionId?.trim() ?? "";
    if (
      prepared.conversationId !== input.params.conversationId ||
      providerSessionId === ""
    ) {
      throw new DispatchRunError(
        new Error("Pi preparation returned an invalid session identity"),
      );
    }
    const ack = runAckFromProtobuf(
      await input.requestRun(
        {
          ...piParams,
          providerSessionId,
        },
        "start",
      ),
    );
    if (
      ack.conversationId !== input.params.conversationId ||
      ack.providerSessionId?.trim() !== providerSessionId
    ) {
      throw new DispatchRunError(
        new Error("Pi start acknowledged a different prepared generation"),
      );
    }
    return ack;
  } catch (error: unknown) {
    if (registered) {
      try {
        await input.abort({
          conversationId: input.params.conversationId,
          ...(input.params.peerFingerprint
            ? { peerFingerprint: input.params.peerFingerprint }
            : {}),
        });
      } catch {
        // 原始派发/发送错误才是用户需要处理的事实；清理失败不能把它盖掉。
      }
    }
    throw error;
  }
}

/**
 * 发起：连到选中的那台 agentred → runtime.run（新会话）→ 立刻保存进账号（R16）。
 * 连接失败 / 派发失败都会抛错，由界面就地说明，不静默。
 */
export async function dispatchNewConversation(
  input: DispatchInput,
): Promise<DispatchedSession> {
  const choice = input.plan.chosen;
  if (!choice) throw new Error("no available device");
  const pinTarget =
    input.modelTarget && input.modelTarget.providerKey !== ""
      ? input.modelTarget
      : null;
  const pinEffort = input.reasoningEffort?.trim() || "";
  const pinCLIModel =
    !pinTarget && input.cliModel && input.cliModel.mode !== ""
      ? input.cliModel
      : null;
  // 交出去与送过线的是同一个值，不是各算一次：`RunParams.title` 在生成的类型上是
  // 可选的，取回来会是 `string | undefined`。
  const title = deriveTitle(input.message);
  // 同上：送过线的与交回去的是同一个值，不是各 trim 一次。
  const userText = input.message.trim();
  const userBlocks = encodeUserBlocks(input.images);
  const params: DispatchRunParams = {
    // 号在**发起端**铸：不向 server 要，那会让新建对话需要联网 + 登录。
    conversationId: newConversationId(),
    title,
    // agentId 是**桌面端本地**自增主键，浏览器没有也不该编一个：账号级归属由
    // agentSyncId（决策 3 的 ULID）表达。Go 侧 RunParams.AgentID 没有 omitempty，
    // 生成的类型因此是必填 —— 显式 0 与此前省略这个键在 daemon 上解出的值相同。
    agentId: 0,
    agentSyncId: input.plan.agent_sync_id,
    cwd: choice.cwd ?? "",
    userText,
    // 贴了图才带这一维:空数组等于在主张「这一轮有附件」,而没贴图本来就是不主张
    // （与下面档位 / 模型键那几行同一条规矩）。
    ...(userBlocks ? { userBlocks } : {}),
    // 这一轮跑的引擎配置只带**非敏感身份**：运行时类型与同步标识。执行端按
    // engine_profile_sync_id 从账号引擎快照（agentred）或本机同步来的那份（桌面端，复核
    // 派发后照此钉住）补全整份配置。ACP 启动身份是一段任意 argv，可能夹带凭据，绝不随
    // 浏览器数据过线。
    engineProfile: { type: choice.runtime, syncId: choice.engine_sync_id },
    engineProfileSyncId: choice.engine_sync_id,
    sourceDevice: input.sourceClient.peerFingerprint,
    sourceDeviceName: browserDisplayName(),
    // 档位与模型只在**用户真的定了**时才带：空串与省略在 daemon 上解出的值相同,
    // 但带一个空值等于浏览器在主张「就用空的」,而跟随绑定本来就是不主张。
    ...(input.permissionMode ? { permissionMode: input.permissionMode } : {}),
    ...(pinTarget
      ? {
          llmProviderKey: pinTarget.providerKey,
          llmModelKey: pinTarget.modelKey,
        }
      : {}),
    // CLI 自带模型与供应商目标互斥（见 DispatchInput.cliModel），空 mode 不主张。
    ...(pinCLIModel
      ? { cliModelMode: pinCLIModel.mode, cliModel: pinCLIModel.value }
      : {}),
    // 力度是**单列**过线的（RunParams.reasoningEffort），不是塞在引擎配置负载里:
    // 浏览器发的是只有身份的空壳引擎配置，塞进去那条路上恒为空。
    ...(pinEffort ? { reasoningEffort: pinEffort } : {}),
    // R17：不注入 mcpServers —— org / subagent / hook 是真身在桌面端的内置工具，
    // web 发起的对话用不了它们（发起前已由界面说明）。
  };
  // 调用方给了连接就用它；没给就向池子借一条——详情页 / 新建弹窗开着的时候，
  // 借到的通常就是它们已经握好手的那一条。
  let borrowed: RelayLease | null = null;
  if (!input.client) {
    try {
      // 新建对话按**机器**寻址（决策 11）：这条对话还不存在，服务端解析不出承载
      // 它的机器，而机器正是用户刚在派发计划里选定的那一台。
      borrowed = await acquireRelayClient(
        machineTarget(choice.device_fingerprint),
      );
    } catch (error: unknown) {
      throw new DispatchConnectionError(error);
    }
  }
  const client = input.client ?? borrowed!.client;
  try {
    const requestRun = async (runParams: DispatchRunParams) => {
      try {
        return await client.request(rpcMethods.runtimeRun, {
          ...runParams,
          agentId: BigInt(runParams.agentId),
        } as never);
      } catch (error: unknown) {
        if (isRelayRequestTimeout(error)) {
          throw new DispatchTimeoutError(error);
        }
        if (error instanceof RelayError && error.code === -1) {
          throw new DispatchConnectionError(error);
        }
        throw new DispatchRunError(error);
      }
    };
    let ack;
    if (isAgentredPiRun(choice.kind, choice.runtime)) {
      ack = await runAgentredPiHandshake({
        params,
        requestRun,
        abort: (abortParams) =>
          client.request(rpcMethods.runtimeAbort, abortParams),
      });
    } else {
      const raw = await requestRun({
        ...params,
      });
      ack = runAckFromProtobuf(raw);
    }
    // R16 的发起即保存是派发**成功之后**的收尾:ack 一到手,那台机器上就已经真真切切
    // 多了一条会话。保存写失败只是这条不会自动出现在「对话」页(用户仍能在会话详情
    // 里手动保存),把它报成派发失败会让界面说「联系不上这台机器,请重试」——用户一
    // 重试就凭空再开一条真会话,第一条还留在机器上跑。因此这一步不参与成败判定。
    //
    // 身份的两半分开报，因为对 web 派发它们不是同一个值：
    //   device_fingerprint 是**承载**它的那台机器（镜像据它决定去连谁）；
    //   peer_fingerprint 是**发起**它的那一端 —— 就是这个浏览器。它不再是身份的
    //   一半（身份就是 conversation_id），但仍是来源标注与授权的依据。
    //
    // 这里曾经只报机器、并说「这台机器刚刚建出这条会话，它自己就是 peer」——
    // 那句话对桌面端成立（会话在本机 daemon 上建，不带 origin），对 web 派发不
    // 成立。混作一谈的后果是这条对话在镜像里永远匹配不上，账号里明明保存了，
    // 左栏却一行都没有。
    //
    // 「不参与成败判定」不等于「不必说」：这一格与下面那两格钉住走同一条规矩 ——
    // 不算派发失败，**但要如实回报**。此前这里是个空 catch，写失败之后界面一声不吭，
    // 用户看到的是右栏开着这条对话、左栏一行都没有 —— 与「这条对话根本没开起来」
    // 长得一模一样，而它其实开起来了，正在那台机器上跑。
    let savedToAccount = true;
    try {
      await api("/v1/saved-sessions", {
        method: "POST",
        body: JSON.stringify({
          device_fingerprint: choice.device_fingerprint,
          peer_fingerprint: input.sourceClient.peerFingerprint,
          conversation_id: ack.conversationId,
        }),
      });
    } catch {
      // 保存没写上:会话已经建起来了,交给调用方照常跳转 —— 只是要带着这个事实。
      savedToAccount = false;
    }
    // 钉住力度与钉住模型是同一件事的两半（都是「过线只管当轮，会话行得另写一次」），
    // 所以排在同一处、走同一条规矩：钉不住不算派发失败，但要如实回报。
    const reasoningEffortPinned = pinEffort
      ? await pinReasoningEffort(client, ack.conversationId, pinEffort)
      : true;
    return {
      conversationId: ack.conversationId,
      deviceId: choice.device_id,
      deviceFingerprint: choice.device_fingerprint,
      title,
      userText,
      peerFingerprint: input.sourceClient.peerFingerprint,
      modelPinned: pinTarget
        ? await pinModelTarget(client, ack.conversationId, pinTarget)
        : pinCLIModel
          ? await pinCLIModelChoice(client, ack.conversationId, pinCLIModel)
          : true,
      reasoningEffortPinned,
      savedToAccount,
    };
  } finally {
    // 只还自己借的那份:复用进来的连接还归调用方用。还回去不是关掉 —— 池子里
    // 可能还有别人（详情页）正靠着同一条收事件。
    borrowed?.release();
  }
}

/**
 * 把这条对话钉的模型目标写到它自己身上。
 *
 * 为什么 run 带过一次还要再写一次：daemon 的 `runtime.run` 按轮 `resolveTarget`,
 * **不**写 `daemon_sessions` 的 provider_key / model_key（那两列由
 * `202608230001` 迁移引入,只有 `runtime.setModelTarget` 写）。只过线不钉住,用户选的
 * 模型第一轮生效、随后打开详情页却读回空 = 「跟随 Agent 绑定」——一句用户无法证伪
 * 的假话,正是 2026-08-23 那轮规格在治的东西。
 *
 * 派发时选中的那一台既是发起端也是承载者（这条对话就是这一刻由这条连接在它上面
 * 建出来的）,所以只写它一台,不做详情页那套「两台都写」。
 *
 * 写不上不抛错:派发已经成功,那台机器上真真切切多了一条按所选模型跑起来的会话。
 * 把它报成派发失败,用户一重试就凭空再开一条。
 */
async function pinModelTarget(
  client: RelayClient,
  conversationId: string,
  target: { providerKey: string; modelKey: string },
): Promise<boolean> {
  try {
    await client.request(rpcMethods.setModelTarget, {
      conversationId,
      providerKey: target.providerKey,
      modelKey: target.modelKey,
    });
    return true;
  } catch {
    return false;
  }
}

/**
 * 把这条对话选的 CLI 自带模型钉在它自己身上。理由与 pinModelTarget 逐字同构:
 * run 上的 cliModelMode / cliModel 只管首轮，会话行那两列只有
 * `setSessionCLIModel` 一条写路；写不上不抛错，交回 false 让界面说
 * （第一轮仍按所选模型跑了，后续轮次回到跟随 Agent 绑定）。
 */
async function pinCLIModelChoice(
  client: RelayClient,
  conversationId: string,
  choice: { mode: string; value: string },
): Promise<boolean> {
  try {
    await client.request(rpcMethods.setSessionCLIModel, {
      conversationId,
      mode: choice.mode,
      value: choice.value,
    });
    return true;
  } catch {
    return false;
  }
}

/**
 * 把这条对话选定的思考力度钉在它自己身上。
 *
 * 与 pinModelTarget 同一条理由:`runtime.run` 上的力度只管**这一轮**（daemon 按轮
 * 取 run 参数），会话行那一格只有 `runtime.setSessionReasoningEffort` 一条写路。
 * 只过线不钉住，用户选的档位第一轮生效、随后打开详情页却读回「跟随引擎配置」——
 * 一句用户无法证伪的假话。
 *
 * 派发时选中的那一台既是发起端也是承载者，所以只写它一台，不做详情页那套「两台都
 * 写」。写不上不抛错:派发已经成功，报成失败用户一重试就凭空再开一条。
 */
async function pinReasoningEffort(
  client: RelayClient,
  conversationId: string,
  reasoningEffort: string,
): Promise<boolean> {
  try {
    await client.request(rpcMethods.setSessionReasoningEffort, {
      conversationId,
      reasoningEffort,
    });
    return true;
  } catch {
    // 钉不住:第一轮仍按所选档位跑了，后续轮次回到引擎配置 —— 交回去让界面说。
    return false;
  }
}

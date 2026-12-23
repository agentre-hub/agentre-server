import {
  SessionLifecycle,
  type TranscriptTurnOrigin,
} from "@agentre-hub/agentre-ui";
import { type SessionSummary } from "@agentre-hub/agentre-wire";

import type { DeviceItem } from "@/lib/devices";
import type { LiveTurn } from "@/lib/liveSessions";
import type { IndexGroup, IndexGroupRow, IndexRow } from "@/lib/sessionAxes";
import { groupKeyOfScope } from "@/lib/sessionScope";
import {
  matchesSessionFilter,
  sessionTitle,
  type SessionFilter,
} from "@/lib/sessionView";
import type { ResolvedMachine } from "@/pages/chat/useMachineReachability";

/**
 * 「对话」页的行投影：线上载荷 → 索引的行，以及由那些行算出来的分组、计数与视图。
 *
 * 整族是**纯函数**（不闭包捕获任何组件状态），页面里只留一层 `useMemo` /
 * `useCallback` 包装。这一族要么被索引本身用、要么被「查看全部 N」弹层用、要么被
 * 机器那一档用，三处必须给出同一种行。
 */

/** 一条账号镜像里的会话（线上载荷形状，下划线键）。 */
export interface MirroredSession {
  /**
   * 这条对话的身份，全局唯一（决策 1）。索引行、URL、转录、标记已读、删除都拿它
   * 寻址——从前的身份是 (发起端指纹, 那一端的会话号) 一对。
   */
  conversation_id: string;
  /**
   * 发起这条对话那一端的设备指纹。它**不再是身份的一半**，留作来源标注与授权
   * （某些 wire 请求要点名发起端，见 ResolveSessionPeer）。
   */
  peer_fingerprint: string;
  /** 承载这条对话、详情实际要连接的账号设备；与发起端可以不同。 */
  device_fingerprint: string;
  title?: string;
  agent_sync_id?: string;
  project_sync_id?: string;
  backend_type?: string;
  lifecycle_state?: string;
  waiting_for_input?: boolean;
  /** 主对话那一轮之外还有 AI 在干活。 */
  bg_running?: boolean;
  last_message_at?: number;
  /** 这个账号最后一次打开它的时刻（Unix 毫秒），从没打开过时缺省。 */
  last_read_at?: number;
  /** 外部应用或插件发起这条会话时的来源标注；由人直接发起时省略。 */
  origin?: TranscriptTurnOrigin;
}

/**
 * 索引行加两维：这条对话的**身份**，以及「读到哪了」。
 *
 * `conversationId` 是本站行的真身份（决策 1）。共享包的 `IndexRow` 上仍有一格
 * `sessionId: number`——那是它按旧身份（各端本地自增的会话号）留下的一列，本宿主
 * 的每一行都填 0 并且**从不读它**：本站的行身份是 `key` / `conversationId`。轴投影
 * （`buildAxisGroups`）不看这一格，共享的 SessionRow 认的是宿主给的 `id`（= key），
 * 所以填 0 不会让任何两行并成一行。包那一侧的重键在另一轮里做。
 *
 * `lastReadAt` 是本站账号镜像独有的：机器轴那一档要在**本地**判「未读」——那份清单
 * 是机器实时报的，没经过服务端的筛选。其余三个轴由服务端筛，用不到它。
 */
export type MirrorIndexRow = IndexRow & {
  conversationId: string;
  /** 主对话那一轮之外还有 AI 在干活：算「运行中」。 */
  bgRunning?: boolean;
  lastReadAt?: number;
  /** 承载机器的指纹；与对话发起端 fingerprint 可能不同。 */
  machineFingerprint: string;
  /**
   * 保存时记为承载端的那台账号设备的指纹；缺省 = 记列出它的那台机器。只有机器轴上
   * 那些「列出它的机器并不是执行它的机器」的行带它（桌面端列出的 agentred 会话）。
   * 它**不是**路由用的：读写仍连 machineFingerprint 那台。
   */
  carrierFingerprint?: string;
  /** 外部应用或插件发起这条会话时的来源标注；由人直接发起时省略。 */
  origin?: TranscriptTurnOrigin;
};

/**
 * 轴投影之后的行 / 组。共享包的 `buildAxisGroups` 用 `...row` 原样把行摊进去，所以
 * 宿主自己加的那两维照样在，只是包的类型说不出它们——投影那一步在这里收窄回来，
 * 索引层因此照旧读得到 `conversationId`，不必逐处断言。
 */
export type MirrorIndexGroupRow = IndexGroupRow & {
  conversationId: string;
  lastReadAt?: number;
  machineFingerprint: string;
  origin?: TranscriptTurnOrigin;
};

export type MirrorIndexGroup = Omit<IndexGroup, "rows"> & {
  rows: MirrorIndexGroupRow[];
};

/** GET /v1/agent-sessions 的一组：组的身份、它在当前范围下的真数、先给的那几条。 */
export interface IndexGroupPayload {
  scope: string;
  total: number;
  items?: MirroredSession[];
  cursor?: string;
  has_more?: boolean;
}

/**
 * 一次索引读取的应答（规格 2026-08-19「索引读到什么」）。groups 与 items 互斥：
 * 不带 scope 时给组骨架，带 scope 时给那一组的行。total 是**当前搜索与筛选下**
 * 账号里的条数，与已加载多少无关。
 */
export interface IndexResponse {
  groups?: IndexGroupPayload[];
  items?: MirroredSession[];
  cursor?: string;
  has_more?: boolean;
  total: number;
}

/** `sessionTitle` 认的那一种 t：这里只是把它传下去，不额外要求 i18next 的全貌。 */
type Translate = (key: string, opts?: Record<string, unknown>) => string;

/**
 * 机器那一档先列几条。与其余轴的每组条数同一个量级（规格决策 4）：这一档同样是
 * 「一台机器 = 一组」，没有理由比项目组铺得更开。
 */
const MACHINE_PAGE_SIZE = 5;

/**
 * 账号里一条对话的身份：`conversation_id` 一个值（决策 1）。
 *
 * 从前是（发起端指纹, 那一端的会话号）一对，因为会话号是各端本地自增的。现在这个
 * 值全局唯一，所以键就是它本身——留一层函数是为了让「行的身份是什么」只有一处答案。
 */
export function rowKey(conversationId: string): string {
  return conversationId;
}

/** 规范化对端或服务端给出的外部发起来源，非法种类或空名称返回 undefined。 */
function normalizeOrigin(
  raw?: { kind?: string; name?: string; person?: string } | null,
): TranscriptTurnOrigin | undefined {
  if (!raw) return undefined;
  const kind = raw.kind?.trim();
  const name = raw.name?.trim();
  if ((kind !== "app" && kind !== "plugin") || !name) return undefined;
  const person = kind === "plugin" ? raw.person?.trim() : "";
  return person ? { kind, name, person } : { kind, name };
}

/**
 * 账号镜像里的一条 → 索引的一行。机器认不出来时机器那一维空着，行照常在。
 *
 * 提到 view 之外是因为它有**三个**用处：索引本身、「查看全部 N」弹层里翻回来的
 * 那些行，以及机器那一档里「账号已经有」的那些。三处各写一份就会长出三种行。
 */
export function toMirrorRow(
  s: MirroredSession,
  devicesByFp: Map<string, DeviceItem>,
  t: Translate,
): MirrorIndexRow {
  const device = devicesByFp.get(s.device_fingerprint);
  const origin = normalizeOrigin(s.origin);
  return {
    key: rowKey(s.conversation_id),
    conversationId: s.conversation_id,
    // 见 MirrorIndexRow：共享包那一格旧身份本宿主一律不读。
    sessionId: 0,
    deviceId: device?.id,
    fingerprint: s.peer_fingerprint,
    machineFingerprint: s.device_fingerprint,
    agentSyncId: s.agent_sync_id?.trim() ?? "",
    projectSyncId: s.project_sync_id?.trim() ?? "",
    updatedAt: s.last_message_at ?? 0,
    title: sessionTitle(
      {
        title: s.title,
        backendType: s.backend_type,
        lifecycleState: s.lifecycle_state ?? "",
      },
      t,
    ),
    lifecycleState: s.lifecycle_state ?? "",
    waitingForInput: s.waiting_for_input,
    bgRunning: s.bg_running,
    lastReadAt: s.last_read_at ?? 0,
    ...(origin ? { origin } : {}),
    saved: true,
  };
}

/**
 * 这条会话在账号里的**发起端**指纹。
 *
 * `session.list` 只在「发起端不是调用方自己」时才交出 `peerFingerprint`
 * （daemon 的 session_catchup.List：`row.PeerFingerprint != peer` 才写）。因此空值
 * 的语义是「就是本次调用的这一端」——在控制台这里，那是**这个浏览器**的中继标识，
 * 不是承载它的那台机器。
 *
 * 兜底成机器指纹的话，从控制台派发出去的每一条对话都会算出一个账号里不存在的身份：
 * 机器轴上它们永远挂着「保存」（镜像明明有），按下去写进去的是一条以机器指纹冒充
 * 发起端的假记录，而转录与「已读」也会拿这个假身份去问 server，回来的是 0 帧。
 *
 * 连接还没交出 ticket 时才退到机器指纹：那一档本来就列不出任何行。
 */
export function machineRowOrigin(
  s: SessionSummary,
  device: DeviceItem,
  localFingerprint: string | undefined,
): string {
  return (
    s.peerFingerprint?.trim() || localFingerprint?.trim() || device.fingerprint
  );
}

/** 选中的那台机器上报的一条（还没进账号的那些）→ 索引的一行。 */
export function toMachineRow(
  device: DeviceItem,
  s: SessionSummary,
  t: Translate,
  localFingerprint?: string,
  devicesByFp?: ReadonlyMap<string, DeviceItem>,
): MirrorIndexRow {
  const origin = machineRowOrigin(s, device, localFingerprint);
  // 执行端只在它是本账号的设备时才算数（未知 / 已移除的仍记列出它的那台）。
  const carrier = s.carrierFingerprint?.trim();
  const carrierFingerprint =
    carrier && devicesByFp?.has(carrier) ? carrier : undefined;
  const sessionOrigin = normalizeOrigin(s.origin);
  return {
    key: rowKey(s.conversationId),
    conversationId: s.conversationId,
    sessionId: 0,
    // 这一档看的就是这台机器，行因此挂在它下面（读写都要连到它）。
    deviceId: device.id,
    fingerprint: origin,
    // 该列表只包含本机承载的会话。
    machineFingerprint: device.fingerprint,
    ...(carrierFingerprint ? { carrierFingerprint } : {}),
    agentSyncId: s.agentSyncId?.trim() ?? "",
    // 项目归属由服务端在镜像上判（决策 12）：还没保存的对话 server 手里没有
    // 它的任何东西，因此这一维如实空着，而不是拿 cwd 在浏览器里猜一个。
    projectSyncId: "",
    updatedAt: s.lastMessageAt ?? 0,
    title: sessionTitle(s, t),
    lifecycleState: s.lifecycleState,
    waitingForInput: s.waitingForInput,
    bgRunning: (s.backgroundWork?.agents ?? 0) > 0,
    ...(sessionOrigin ? { origin: sessionOrigin } : {}),
    saved: false,
  };
}

/**
 * 把这个浏览器亲眼看到的那一轮叠在镜像的行上（见 `@/lib/liveSessions`）。
 *
 * 叠在**行**上而不是画出来的那一刻：状态点、`running` / `unread` 两个 chip、组头上
 * 的计数、以及行的排序读的全是这一行的 `lifecycleState` / `updatedAt`。只改画出来的
 * 那一处，同一条会话会一边亮着绿点一边被「运行中」筛掉。
 *
 * **只做加法**（见 liveSessions 的文件头）：
 *
 *   - 在跑 → 生命周期改 `running`。反过来说不出「没在跑」—— 覆盖层敢说 idle 的话，
 *     一条被 server 判成 `failed` 的会话会被它悄悄洗白；
 *   - 时间取两者的大者，只前移不倒退。镜像可能比这一屏看到的还新（别的端刚说过话，
 *     服务端在轮次边界已经前移过 `last_message_at`），往回写等于把它踢下去；
 *   - 「等你处理」一个字都不碰：轮次边界说不出这一维（它是 daemon 应答时现算的实时
 *     叠加），覆盖层不替它回答。
 *
 * 没有亲眼所见时**原样交回同一个引用**：绝大多数行任何时候都落在这一档，换一个新
 * 对象只会让下游按引用比的 memo 全部失效。
 */
export function overlayLiveRow(
  row: MirrorIndexRow,
  live: LiveTurn | undefined,
): MirrorIndexRow {
  if (!live) return row;
  return {
    ...row,
    lifecycleState: live.running
      ? SessionLifecycle.running
      : row.lifecycleState,
    updatedAt: Math.max(row.updatedAt, live.at),
  };
}

/**
 * 这一轮范围下服务端给出的全部行：组骨架里各组先给的那几条，加上「加载更多」
 * 追加的页。按身份去重——分组轴上同一条对话只可能出现在一个组里，去重防的是
 * 追加页与骨架在边界上撞车。
 */
export function mergeMirrorRows(input: {
  indexGroups: IndexGroupPayload[];
  appended: MirroredSession[];
  optimisticSaved: MirroredSession[];
  optimisticRemoved: string[];
  /**
   * 「刚打开过」的那几条各自的已读时刻（键同 rowKey）。
   *
   * 打开一条对话就把它标成已读，而服务端把新的已读时刻原样回给了客户端
   * （MarkSessionReadResponse.last_read_at「供客户端就地覆盖那一行」）。盖在这里
   * 而不是重取一遍索引：重取拿回来的是同一份行，只是多两条请求，而这条路是
   * **每次点进一条对话**都要走的。
   *
   * 与另外两层覆盖同寿：活到下一次取数为止，那时服务端的真值把它整份换掉。
   */
  optimisticRead?: ReadonlyMap<string, number>;
}): MirroredSession[] {
  const byKey = new Map<string, MirroredSession>();
  for (const group of input.indexGroups) {
    for (const item of group.items ?? []) {
      byKey.set(rowKey(item.conversation_id), item);
    }
  }
  for (const item of input.appended) {
    byKey.set(rowKey(item.conversation_id), item);
  }
  for (const item of input.optimisticSaved) {
    byKey.set(rowKey(item.conversation_id), item);
  }
  for (const key of input.optimisticRemoved) byKey.delete(key);
  for (const [key, lastReadAt] of input.optimisticRead ?? []) {
    const row = byKey.get(key);
    // 只盖在场的那一行。覆盖层里可能留着已经不在这一轮范围里的键（换了搜索词、
    // 换了轴），那时它什么都不该凭空造出来。
    if (!row) continue;
    // 取大的那个：服务端交出来的行可能比这次点击还新（另一端刚打开过同一条）。
    // 往回退等于把一条已经读过的对话重新标成未读。
    byKey.set(key, {
      ...row,
      last_read_at: Math.max(row.last_read_at ?? 0, lastReadAt),
    });
  }
  return [...byKey.values()];
}

/**
 * 一台机器交出来的**一页**会话 → 索引的行。
 *
 * 首屏那一页与「查看全部 N」里翻出来的每一页都走这里：两处各写一份就会长出两种行
 * （键不同、已保存标记不同），而它们要出现在同一个列表里。
 */
export function toMachineRows(input: {
  device: DeviceItem;
  sessions: readonly SessionSummary[];
  localFingerprint: string | undefined;
  mirrorRows: MirroredSession[];
  fromMirrorRow: (s: MirroredSession) => MirrorIndexRow;
  fromMachineRow: (
    device: DeviceItem,
    s: SessionSummary,
    localFingerprint: string | undefined,
  ) => MirrorIndexRow;
  filter: SessionFilter;
}): MirrorIndexRow[] {
  const savedByKey = new Map(
    input.mirrorRows.map((s) => [rowKey(s.conversation_id), s]),
  );
  const rows: MirrorIndexRow[] = input.sessions.map((s) => {
    // 空 origin = 「这条连接的这一端」，也就是本浏览器（见 machineRowOrigin）。
    const origin = machineRowOrigin(s, input.device, input.localFingerprint);
    const mirroredRow = savedByKey.get(rowKey(s.conversationId));
    const machineRow = input.fromMachineRow(
      input.device,
      s,
      input.localFingerprint,
    );
    // 机器轴问的是「这台机器此刻有什么」，所以生命周期、等待状态、标题与活动时间
    // 都以 daemon 的实时快照为准。账号镜像只补它独有的能力和归属；否则两边同步
    // 窗口里会把 daemon 已 running 的行按镜像 idle 丢掉，或反过来误留旧 running。
    const mirrorRow = mirroredRow
      ? input.fromMirrorRow(mirroredRow)
      : undefined;
    const row = mirrorRow
      ? {
          ...machineRow,
          projectSyncId: mirrorRow.projectSyncId,
          // 摘要里的最后活动时间可能是 0（没有过消息）；只有这时才退回镜像。
          // 非零值属于 daemon 权威快照，不能被同步窗口里的镜像时间覆盖。
          updatedAt: machineRow.updatedAt || mirrorRow.updatedAt,
          lastReadAt: mirrorRow.lastReadAt,
          saved: true,
        }
      : machineRow;
    // 账号身份仍是 origin + session；但机器轴会让多台机器各自报告同一条
    // 会话。渲染/键盘导航的行身份还必须包含报告机器，否则两行会共用一个
    // React key 和 data-nav-target，ArrowDown 永远把焦点送回第一行。
    return {
      ...row,
      // 自己报告自己的常规行保留账号身份键（行尾动作与已有选择状态都认它）；
      // 只有代另一发起端报告时才补报告机器维度，这正是会发生重复的分支。
      key:
        origin === input.device.fingerprint
          ? row.key
          : `${input.device.id}:${row.key}`,
    };
  });
  // 搜索**不在这里**过：关键词随 session.list 下推给机器了，这份清单已经是命中项。
  // 在这里再按标题筛一遍会把机器按 agent 名 / 项目名命中的那些丢掉（桌面端手上有
  // 这些名字，agentred 只有标题——见 wire 里 SessionListRequest.keyword 的注释）。
  //
  // chips 仍要就地过：它判的是运行态与未读，机器上报的那一份没有这些口径，判据
  // 与服务端逐字一致——两处不一样的话，同一个 chip 在这一档筛出的就是另一批。
  if (input.filter === "all") return rows;
  return rows.filter((r) => matchesSessionFilter(r, input.filter));
}

/**
 * 机器轴上每台在线机器**手上那一页**（规格 2026-08-21 决策 1，口径沿用
 * 2026-08-19 决策 11 / 12，只是从「选中的那一台」扩到「每一台」）。
 *
 * 在线的机器以它自己上报的那份为准：镜像里发起自这台机器、但机器本地已经没有了的
 * 那些不在其中——它们不在这个问题的答案里（其余三个轴上照常在）。离线的机器压根
 * 不在这张表里：它答不出，一行都不列。
 *
 * 这里是**第一页**而不是整份:机器上可能有几千条,整份拉回来再一次画出来正是机器轴
 * 卡住的原因。其余的走「查看全部 N」按游标续取(见 useMachineReachability 的
 * loadMachinePage)。
 */
export function buildMachineRows(input: {
  onlineMachines: DeviceItem[];
  resolved: Record<string, ResolvedMachine>;
  mirrorRows: MirroredSession[];
  fromMirrorRow: (s: MirroredSession) => MirrorIndexRow;
  fromMachineRow: (
    device: DeviceItem,
    s: SessionSummary,
    localFingerprint: string | undefined,
  ) => MirrorIndexRow;
  filter: SessionFilter;
}): Map<number, MirrorIndexRow[]> {
  const byDevice = new Map<number, MirrorIndexRow[]>();
  for (const device of input.onlineMachines) {
    const machine = input.resolved[device.fingerprint];
    byDevice.set(
      device.id,
      toMachineRows({
        device,
        sessions: machine?.sessions ?? [],
        localFingerprint: machine?.localFingerprint,
        mirrorRows: input.mirrorRows,
        fromMirrorRow: input.fromMirrorRow,
        fromMachineRow: input.fromMachineRow,
        filter: input.filter,
      }),
    );
  }
  return byDevice;
}

/**
 * 组键 → 这一组在当前范围下的真数（决策 6）。服务端按**它自己的**组身份说话
 * （`agent:<id>` / `machine:<指纹>`…），索引按客户端的组键分组，这里是两套词汇
 * 唯一的翻译处。认不出机器的那些行在客户端并成一组，因此它们的数要相加。
 */
export function buildGroupTotals(input: {
  indexGroups: IndexGroupPayload[];
  devicesByFp: Map<string, DeviceItem>;
  machineRowsByDevice: Map<number, MirrorIndexRow[]> | null;
  /**
   * 机器自己报的总数（设备标识 → 条数）。手上那一份只是第一页，数它会让一台有
   * 3500 条会话的机器写着「查看全部 20」。
   *
   * 缺一台就退回那一台手上的条数：不认得分页的老机器不报总数，而它交出来的本来
   * 就是整份；调用方按当前筛选给不出总数时（chips 生效那一档）同理。
   */
  machineTotals?: Record<number, number>;
}): Record<string, number> {
  const totals: Record<string, number> = {};
  // 机器那一档的数不来自服务端：那台机器自己才数得出。
  if (input.machineRowsByDevice) {
    for (const [deviceId, rows] of input.machineRowsByDevice) {
      totals[`device-${deviceId}`] =
        input.machineTotals?.[deviceId] ?? rows.length;
    }
    return totals;
  }
  for (const group of input.indexGroups) {
    const key = groupKeyOfScope(
      group.scope,
      (fingerprint) => input.devicesByFp.get(fingerprint)?.id,
    );
    if (!key) continue;
    totals[key] = (totals[key] ?? 0) + group.total;
  }
  return totals;
}

/** 索引这一刻列出来的行，外加「这一份是不是被搜索/筛选收窄过」。 */
export interface IndexView {
  rows: MirrorIndexRow[];
  narrowed: boolean;
}

export function buildView(input: {
  machineRowsByDevice: Map<number, MirrorIndexRow[]> | null;
  mirrorRows: MirroredSession[];
  fromMirrorRow: (s: MirroredSession) => MirrorIndexRow;
  search: string;
  filter: SessionFilter;
}): IndexView {
  const narrowed = !!input.search || input.filter !== "all";
  if (input.machineRowsByDevice) {
    // 机器那一档：每台机器的整份都在手，因此各自先只列几条、其余走
    // 「查看全部 N」，N 是那台机器的真数。离线的机器不在这张表里，一行都不列。
    return {
      rows: [...input.machineRowsByDevice.values()].flatMap((rows) =>
        rows.slice(0, MACHINE_PAGE_SIZE),
      ),
      narrowed,
    };
  }
  return { rows: input.mirrorRows.map(input.fromMirrorRow), narrowed };
}

/**
 * 右栏正开着的那一条在这一份行里的键（列不出来时 null）。
 *
 * 身份是 conversation_id；机器轴上同一条对话可能被两台机器同时报上来，那时优先认
 * `deviceId` 那一台（宿主按「承载者优先、`?device=` 兜底」给出）。
 */
export function findSelectedKey(
  rows: MirrorIndexRow[],
  conversationId: string | null,
  deviceId?: number | null,
): string | null {
  if (!conversationId) return null;
  const same = rows.filter((r) => r.conversationId === conversationId);
  return (same.find((r) => r.deviceId === deviceId) ?? same[0])?.key ?? null;
}

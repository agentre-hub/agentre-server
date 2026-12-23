import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";

import { useAccountChannel } from "@/hooks/use-account-channel";
import { useRetryOnRecovery } from "@/hooks/use-retry-on-recovery";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { useTargetGuard } from "@/hooks/use-target-guard";
import { AccountChannelMirrorChanged } from "@/lib/accountChannel";
import { attentionReasonOf } from "@/lib/attentionAdapter";
import { api } from "@/lib/api";
import { clearConversationSurfaceDrafts } from "@/lib/surfaceDrafts";
import type { DeviceItem } from "@/lib/devices";
import { accountStore } from "@/lib/localStore";
import type { IndexAxis } from "@/lib/sessionAxes";
import type { SessionFilter } from "@/lib/sessionView";
import {
  mergeMirrorRows,
  rowKey,
  type IndexGroupPayload,
  type IndexResponse,
  type MirroredSession,
  type MirrorIndexRow,
} from "@/pages/chat/chatRows";

/**
 * 机器轴上向镜像要的每组条数（服务端上限，超了它自己夹住）。
 *
 * 这一档的镜像行**不渲染**，只用来回答「这条在账号里有没有」与补项目归属
 * （规格 2026-08-21 决策 8）。默认那 5 条不够回答它：一台机器上保存过的第 6 条起
 * 会被标成「还没保存」、行尾多出一颗「保存」。按上限要过来，代价只是这一档的
 * 响应体大一点——它本来就不上屏。
 */
const MIRROR_MAX_PER_GROUP = "50";

/**
 * 列表在本机存储里的类别名（规格 2026-11-25 决策 A1）：键是范围键，值是 `StoredRange`。
 * 每个看过的「范围 + 筛选 + 搜索词」各存一份第一页；带搜索词的只留最近的若干份
 * （`persistRange`）。
 */
const STORE_KIND = "session-index";

/** 索引数据层要向页面借的东西。 */
export interface SessionIndexInput {
  /** 当前轴：范围的一部分，一变位置就回到起点。 */
  axis: IndexAxis;
  /** 设备名单：保存一条时要按设备标识回查它的指纹。 */
  devices: DeviceItem[];
  /** 筛选 chip：同样是范围的一部分。它归索引外壳管，因此是借的。 */
  filter: SessionFilter;
  /**
   * 把整份索引收到端点上的**一组**（`agent:<同步标识>` 这类 scope，须与 `axis` 相符）。
   * 手机首页「只看这个 Agent」用它：那一页要的是这一组按时间平铺、能往下翻的整份，
   * 而不是组骨架里每组先给的那几条。不给就是今天的组骨架。
   */
  scope?: string;
  /** 删掉一条之后：右栏正开着它的话要收起来——那是右栏的事，不是索引的事。 */
  onDeleted: (row: MirrorIndexRow) => void;
  /**
   * 一条对话真的写进账号之后（应答回来，不是乐观那一刻）：右栏正开着它的话，地址上
   * 那个只给未保存会话用的 `?device=` 该去掉了——同样是右栏的事。行尾保存与发起即
   * 保存的重试两条路都报，因此只交身份。
   */
  onSaved?: (conversationId: string) => void;
  /**
   * 此刻历史上的浮层层数，由住在 Router 里的宿主读出来给（backDismissLayerOf(location.state)）。
   * 删成之后要等它回 0（确认 sheet 的历史记号退干净）才通知 onDeleted。
   * 本 hook 不碰 Router；不给就按 0，即不等。
   */
  overlayLayer?: number;
}

/**
 * 一条对话没能存进账号这件事，连同把它重做一遍的那条路。
 *
 * 两条来路合流到同一格：行尾按下的「保存」（kind: "manual"），以及从这一端派发
 * 新对话时的发起即保存（kind: "onStart"，R16）。两者的**后果**是同一个——账号里
 * 没有它，于是左栏列不出它——所以只该有一处说明和一颗重试，而不是两套。
 *
 * 两者说的话仍要分开：手动保存那条路，用户知道自己刚点了什么；发起即保存那条路，
 * 用户看到的是右栏正开着一条对话、左栏却一行都没有，得先告诉他会话**真的**跑起来了。
 *
 * 它只带**数据**，不带那颗重试的闭包：重试是 `retrySave`，由这只 hook 自己按
 * `kind` 分派。装一个闭包进来的话，造它的地方（doSave 的 catch）就得反过来引用
 * doSave 自己，那是个自引用的环。
 */
export type SaveFailure = {
  conversationId: string;
  /** 说给用户听的那个名字。 */
  title: string;
} & (
  | {
      kind: "manual";
      /** 行尾那条路：重做就是拿这一行再走一遍 doSave。 */
      row: MirrorIndexRow;
    }
  | {
      kind: "onStart";
      /** 发起即保存那条路：没有行可拿，重做就是原样再发一遍这份载荷。 */
      machineFingerprint: string;
      peerFingerprint: string;
    }
);

/**
 * 一个范围（轴 + scope + 搜索词 + 筛选）上一次取回来的结果，按范围键存在本页内存里
 * （决策 6）：切回看过的组合时先摆它，同时后台静默重取。只存第一页——翻页出来的
 * 那几页属于那一次浏览，不属于这个范围。
 */
interface RangeSnapshot {
  groups: IndexGroupPayload[];
  unreadTotal: number;
  /**
   * 这一份是从本机存储读回来的（决策 A5）时，它当初取回的时刻；本页内存里取回的
   * 没有这一格。有它就是「新数据到达之前的旧样子」：实时标记置灰、标「同步中」。
   */
  savedAt?: number;
  /** 从存储读回时一并带回的账号总数（本页还没问出来之前先用它）。 */
  accountTotal?: number;
}

/** 落进本机存储的那一份：取回的时刻是必填的，读回来才分得清有多旧。 */
interface StoredRange {
  groups: IndexGroupPayload[];
  unreadTotal: number;
  accountTotal: number;
  savedAt: number;
}

/** 「对话」页与索引数据层之间的全部契约。 */
export interface SessionIndexData {
  /** 服务端按当前轴给的组骨架（不带 scope 那一次的应答）。 */
  indexGroups: IndexGroupPayload[];
  /** 这一轮范围下的全部镜像行（骨架 + 追加页 + 乐观增删）。 */
  mirrorRows: MirroredSession[];
  /** 账号里一共保存过几条（不带任何搜索与筛选）；还没问出来时 null。 */
  accountTotal: number | null;
  /** 「未读」chip 上那个数。 */
  unreadTotal: number;
  /** 这一次取数成功过没有（或者手上已有从本机存储读回的这一范围，见 `stale`）。 */
  loaded: boolean;
  /**
   * 摆着的是从本机存储读回来的这一范围（规格 2026-11-25 决策 A5）：这一遍取数还没
   * 落地，行上的实时标记（等你 / 运行中 / 出错）说的是上次的样子。落地即为假；取数
   * 失败时仍为真（旧样子还在屏上）。机器轴恒为假：那一档不落盘。
   */
  stale: boolean;
  /** `stale` 时那一份当初取回的时刻（离线副行用它）；否则 null。 */
  freshAt: number | null;
  /**
   * 当前范围这一遍的取数还没落地；旧范围不能参与机器快照 reconciliation。
   *
   * 它为真时手上的行可能是两种之一：本页看过这一组合时的那份缓存（照常显示，见
   * `refreshing`），或者上一范围留下的旧行。
   */
  rangePending: boolean;
  /**
   * 换了范围、新的还没回来，手上摆的是**上一范围**的旧行（弱网规格 2026-11-20
   * 决策 5）：它们留在原位变淡、列表 aria-busy、筛选条下出进度条，新数据到了整体
   * 替换。本页看过的组合不算（直接显示缓存）；新范围失败了也不算（旧行恢复正常，
   * 由失败横幅说，决策 7）。机器轴恒为假：那一档的行来自机器快照，另有一套呈现。
   */
  refreshing: boolean;
  /** 这一次取数的错。设备名单那一路取数失败也落在同一条横幅上，因此可写。 */
  loadError: unknown;
  setLoadError: (err: unknown) => void;
  /** 范围没变、但账号里的会话集合变了：重跑取数那一遍。 */
  refetch: () => void;
  /**
   * 打开一条对话之后把它就地标成已读（时刻由服务端在 /read 的应答里给）。
   * 不重取：改的只是那一行上的一列，见实现处。
   */
  markRead: (conversationId: string, lastReadAt: number) => void;
  /**
   * 按身份取回**原始**的那一行（线上载荷形状）。点一行进右栏时把它整个递给详情，
   * 详情因此不必回头再向服务端认领一次。
   *
   * 交回原始行而不是投影后的 IndexRow：详情的替补摘要要用到 provider_key /
   * model_key，机器离线时模型那一格全靠它们，投影里没有这两列。
   *
   * 与 markRead 一样**引用恒定**（行走 ref）：它会进 onSelect 的依赖，而 onSelect
   * 造出来的行又喂给整片列表。
   */
  mirrorRowOf: (conversationId: string) => MirroredSession | undefined;

  /** 搜索框里的原文，与它防抖之后真正拿去问服务端的那一份。 */
  searchQuery: string;
  setSearchQuery: (q: string) => void;
  debouncedSearch: string;

  /** 平铺那一档还有没有下一页，以及翻它的那一路。 */
  hasMore: boolean;
  loadingMore: boolean;
  loadMoreFailed: boolean;
  loadMore: () => void;
  /** 翻某一组的下一页（服务端那一半；机器那一档整份在页面手里）。 */
  fetchGroupPage: (
    scope: string,
    cursor: string | null,
  ) => Promise<{
    items: MirroredSession[];
    cursor: string | null;
    hasMore: boolean;
  }>;

  /**
   * 上一次保存没写成的那一条（两条来路合流，见 SaveFailure）。null = 没有。
   * 下一次写成、或者用户把它关掉时清空。
   */
  saveFailure: SaveFailure | null;
  /** 把上一次没写成的那次保存重做一遍（两条来路各按自己的方式重做）。 */
  retrySave: () => void;
  /**
   * 从这一端派发出去的新对话没能存进账号（dispatch 的 savedToAccount 为假）。
   *
   * 由页面报进来而不是由这只 hook 自己发现：那一次写是派发流程的收尾，发生在
   * `dispatchNewConversation` 里，索引这一层看不见它。
   */
  reportUnsavedOnStart: (session: {
    conversationId: string;
    title: string;
    machineFingerprint: string;
    peerFingerprint: string;
  }) => void;

  /** 行尾「保存」。第一次保存要先把说明弹层摆出来，因此不是直接写。 */
  onSave: (row: MirrorIndexRow) => void;
  /** 第一次保存的说明弹层挡着的那一条。 */
  pendingSave: MirrorIndexRow | null;
  cancelSave: () => void;
  confirmSave: () => void;

  /** 删除确认挡着的那一条。 */
  pendingDelete: MirrorIndexRow | null;
  askDelete: (row: MirrorIndexRow) => void;
  cancelDelete: () => void;
  deleting: boolean;
  confirmDelete: () => Promise<void>;
}

/**
 * 上一次删除没成功的原因（规格 2026-11-25 F2）。确认层（`DeleteSessionDialog`）在页面里
 * 与这只 hook 隔着一层，原因经这一格流过去：同一时刻只有一个删除确认挡着，不会串。
 * 开始删除 / 取消 / 成功都清空；确认层留在原地、按钮恢复可点，原因写在层内一行。
 */
let deleteFailure: unknown = null;
const deleteFailureListeners = new Set<() => void>();

function emitDeleteFailure(next: unknown) {
  deleteFailure = next;
  deleteFailureListeners.forEach((l) => l());
}

export function setDeleteFailure(err: unknown): void {
  emitDeleteFailure(err ?? new Error("delete failed"));
}

export function clearDeleteFailure(): void {
  if (deleteFailure !== null) emitDeleteFailure(null);
}

export function useDeleteFailure(): unknown {
  return useSyncExternalStore(
    (l) => {
      deleteFailureListeners.add(l);
      return () => {
        deleteFailureListeners.delete(l);
      };
    },
    () => deleteFailure,
    () => deleteFailure,
  );
}

/**
 * 索引的数据层：取数、分页、计数，以及保存 / 删除那两个乐观动作。
 *
 * 四件事合成一个 hook 是**故意**的，它们共用同一批状态：保存 / 删除要把服务端在完整
 * 集合上数出来的那几个计数跟着搬一格，而下一次取数又会用真数把推算整份盖掉、顺手清空
 * 乐观覆盖层。拆成两个的话，两边就得互相递 setter。
 */
export function useSessionIndex({
  axis,
  devices,
  filter,
  scope,
  onDeleted,
  onSaved,
  overlayLayer = 0,
}: SessionIndexInput): SessionIndexData {
  /** 服务端按当前轴给的组骨架（不带 scope 那一次的应答）。 */
  const [indexGroups, setIndexGroups] = useState<IndexGroupPayload[]>([]);
  /**
   * 索引重取的计数器。范围（轴 / 搜索 / 筛选）没变、但账号里的会话集合变了时，
   * 加一下让取数那一遍重跑——现在只有「新对话派发成功」这一处用得上它。
   */
  const [indexNonce, setIndexNonce] = useState(0);
  /** 时间轴上「加载更多」追加进来的页。分组轴的溢出走各组自己的入口（任务 4）。 */
  const [appended, setAppended] = useState<MirroredSession[]>([]);
  /** 「未读」chip 上那个数，同样是服务端在完整集合上数出来的。 */
  const [unreadTotal, setUnreadTotal] = useState(0);
  /** 平铺那一档的翻页位置。null = 没有下一页。 */
  const [nextCursor, setNextCursor] = useState<string | null>(null);
  const [loadingMore, setLoadingMore] = useState(false);
  /** 取下一页失败：已列出的行留在原地，就地给一条可重试的提示（决策 16）。 */
  const [loadMoreFailed, setLoadMoreFailed] = useState(false);
  /** 上一次保存没写成的那一条（两条来路合流，见 SaveFailure）。 */
  const [saveFailure, setSaveFailure] = useState<SaveFailure | null>(null);
  /**
   * 保存 / 删除的乐观覆盖层。行本身来自服务端的组骨架，因此这两个动作不能直接改
   * 那份数据——它下一次取数就会被覆盖。覆盖层活到下一次取数为止，行尾那个动作
   * 因此立刻有反馈，又不会跟服务端各说各话。
   */
  const [optimisticSaved, setOptimisticSaved] = useState<MirroredSession[]>([]);
  const [optimisticRemoved, setOptimisticRemoved] = useState<string[]>([]);
  /**
   * 「刚打开过」的那几条各自的已读时刻。与上面两层同寿，下一次取数清空。
   *
   * 与另外两层不同的是它**不改集合**，只改行上的一列：打开一条对话既不会把它加进
   * 账号也不会拿走，只是这一行从此不算未读。
   */
  const [optimisticRead, setOptimisticRead] = useState<Map<string, number>>(
    () => new Map(),
  );
  /**
   * 账号里一共保存过几条（不带任何搜索与筛选）。第一次保存的说明弹层认的是
   * 「一条都还没保存过」，那件事不能拿收窄过的计数去判——搜不到不等于没有。
   */
  const [accountTotal, setAccountTotal] = useState<number | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [loadError, setLoadError] = useState<unknown>(null);
  const [loadErrorRangeKey, setLoadErrorRangeKey] = useState<string | null>(
    null,
  );
  /** 第一次保存的说明弹层挡着的那一条（确认之后才真的写）。 */
  const [pendingSave, setPendingSave] = useState<MirrorIndexRow | null>(null);
  /** 删除确认挡着的那一条。 */
  const [pendingDelete, setPendingDelete] = useState<MirrorIndexRow | null>(
    null,
  );
  const [deleting, setDeleting] = useState(false);
  /**
   * 删成了、等确认层的历史记号退干净再通知宿主的那一条。手机上确认 sheet 开着时在历史里
   * 压了一条同地址的记号；宿主的删后导航（退回列表 / replace，D3）必须在记号退掉之后
   * 才跑，否则它们会和记号抢退格，落到错的一页。见下面的 effect。
   */
  const deletedRef = useRef<MirrorIndexRow | null>(null);
  // 搜索词：真实过滤索引里的行，不是假交互。
  const [searchQuery, setSearchQuery] = useState("");

  /**
   * 每个范围上一次的结果（决策 6）。本页内存里的这一份是快路；本机存储里的那一份
   * （决策 A1）只在内存里还没有这一范围时读回来补上，并带着 savedAt 标成旧的。
   * 放 state 而不是 ref：切回看过的范围时渲染就要读它。
   */
  const [rangeCache, setRangeCache] = useState<Map<string, RangeSnapshot>>(
    () => new Map(),
  );

  /**
   * 这一范围有一轮取数在飞，以及它在飞期间有没有人要过重取。
   *
   * 重取（镜像变更的信号、回前台补齐、横幅上的重试）**不作废**在飞的那一轮（弱网
   * 规格 2026-11-20 决策 4）：此前它直接加 indexNonce，effect 的依赖一变那一轮当场
   * 作废、再重发一遍。信号在一轮对话跑着时一秒一条，弱网下一轮往返比一秒长，列表
   * 于是可能永远落不了地。现在在飞期间的重取只记一笔，那一轮回来后补取**一次**。
   * 换范围照旧作废旧的那一轮——问的已经是另一批了。
   */
  const roundInFlightRef = useRef(false);
  const followUpRef = useRef(false);
  const refetch = useCallback(() => {
    if (roundInFlightRef.current) {
      followUpRef.current = true;
      return;
    }
    setIndexNonce((n) => n + 1);
  }, []);

  // 这一页是最容易撞见「没实时同步」的地方：索引此前只在范围（轴 / 搜索 / 筛选）
  // 变化或本端派发之后才重取，别的端跑出来的新消息一律要刷新整页才看得到。
  //
  // 三份数据各订各的那一类。重取走 indexNonce 而不是另开一条取数路径：范围、分页
  // 游标、乐观增删那一整套状态都挂在那一个 effect 上（见下面 rangeParams 那一带），
  // 绕开它重取会把它们各复制一份。
  useAccountChannel([AccountChannelMirrorChanged], refetch);

  /**
   * 搜索词打字时不逐个字符去问服务端：**范围一变位置就得回到起点**，每敲一下都
   * 重来一次既吵又慢。停下来再发。
   */
  const [debouncedSearch, setDebouncedSearch] = useState("");
  useEffect(() => {
    const timer = setTimeout(() => setDebouncedSearch(searchQuery.trim()), 250);
    return () => clearTimeout(timer);
  }, [searchQuery]);

  /** 一次索引读取的范围：轴 + 搜索词 + 筛选。它一变，位置就回到起点。 */
  const rangeParams = useCallback(
    (extra?: Record<string, string>) => {
      const params = new URLSearchParams({ axis });
      if (axis === "machine") params.set("per_group", MIRROR_MAX_PER_GROUP);
      if (debouncedSearch && axis !== "machine") {
        params.set("q", debouncedSearch);
      }
      // 机器轴的生命周期来自 daemon 实时快照；账号镜像只补 saved、last_read_at
      // 与项目归属。按镜像生命周期先筛会让两侧短暂不同步时漏行或误列。
      if (axis !== "machine" && filter !== "all") {
        params.set("filter", filter);
      }
      if (scope) params.set("scope", scope);
      for (const [k, v] of Object.entries(extra ?? {})) params.set(k, v);
      return params;
    },
    [axis, debouncedSearch, filter, scope],
  );

  /**
   * 上一遍取数**落地时**的范围。
   *
   * 这只 effect 有两种来路，它们要的位置行为相反：
   *
   *   - 换范围（轴 / 搜索 / 筛选）：问的是另一批了，位置回到起点；
   *   - 就地重取（`indexNonce`：镜像变更的信号、本端派发）：说的只是「这一份变了，
   *     该拉了」，位置一步都不该动。
   *
   * 而那条信号在一轮对话跑起来之后是**每秒一条**（服务端按账号攒批，见
   * mirror_svc/notify.go）。不分开的话，agent 一开口，用户往下翻出来的页每秒被扔
   * 一次、位置跟着弹回顶上 —— 正是「等回复的时候界面自己在重搭」。
   */
  const appliedRangeRef = useRef<string | null>(null);
  const [appliedRangeKey, setAppliedRangeKey] = useState<string | null>(null);
  const rangeKey = `${axis}|${scope ?? ""}|${debouncedSearch}|${filter}`;
  /** 平铺那一档的组身份：收了 scope 就是那一组，否则是时间轴那唯一的一组。 */
  const flatScope = scope ?? "time";

  // 本机存储里这一范围上次的样子（决策 A1、A5）：内存里还没有它时读回来先摆上，不等
  // 这一遍取数。网络先回来了就不要它（内存里已有这一范围、且是新的）。存储不可用、
  // 换了账号时读到的是 undefined，照旧骨架等网络（A6）。机器轴不读：那一档不落盘。
  useEffect(() => {
    if (axis === "machine") return;
    let current = true;
    const key = rangeKey;
    void accountStore.get<StoredRange>(STORE_KIND, key).then((stored) => {
      if (!current || !stored) return;
      setRangeCache((prev) =>
        prev.has(key) ? prev : new Map(prev).set(key, stored),
      );
    });
    return () => {
      current = false;
    };
  }, [axis, rangeKey]);
  // pending 必须与这一次 render 的范围同步，不能等 passive effect 再补一拍；否则
  // 新控件会短暂配上旧行，A→B→A 也可能被 B 留下的布尔状态永久卡住。
  const rangePending = appliedRangeKey !== rangeKey;
  const visibleLoadError = loadErrorRangeKey === rangeKey ? loadError : null;
  // 网络恢复 / 回前台 / 通道重连时，取不出来的这一范围自己再取一次（规格 2026-11-25
  // K3）。已有一轮在飞就让它答：它答完会清掉（或换上）这条失败。
  useRetryOnRecovery(visibleLoadError, () => {
    if (!roundInFlightRef.current) refetch();
  });
  // 切回本页看过的组合：这一遍落地之前先摆上一次的结果（决策 6）。机器轴不用它，
  // 那一档的行等这一遍的镜像落地后才与机器快照对账，行为保持原样。
  const cached =
    rangePending && axis !== "machine" ? rangeCache.get(rangeKey) : undefined;
  const refreshing =
    rangePending &&
    axis !== "machine" &&
    cached === undefined &&
    loaded &&
    visibleLoadError === null;
  /**
   * 在这一范围里往下翻过没有。只有翻过的才需要护住游标 —— 没翻过时「还有没有
   * 下一页」本来就该以这一遍第一页的说法为准，护着一个旧游标只会留下一颗翻出
   * 空页的「加载更多」。
   */
  const pagedRef = useRef(false);
  /**
   * 在途翻页的范围守卫。
   *
   * 取数那一遍由 `useAliveEffect` 的 `alive()` 管着（换范围就是换依赖，那一轮当场
   * 作废），而「加载更多」是用户点出来的，没有清理函数可挂：点完再点一颗筛选
   * chip，过期的那一页会追加到新范围的列表下面，`nextCursor` 从此翻的也是错的
   * 那一批。
   */
  const guardRange = useTargetGuard(rangeKey);

  useAliveEffect(
    (alive) => {
      // 这一轮起跑：它之前攒下的重取由它自己回答，不再另补一次。
      roundInFlightRef.current = true;
      followUpRef.current = false;
      /** 这一轮落地（成功或失败）：在飞期间有人要过重取的话，现在补取一次。 */
      const settleRound = () => {
        roundInFlightRef.current = false;
        if (followUpRef.current) {
          followUpRef.current = false;
          setIndexNonce((n) => n + 1);
        }
      };
      // 「未读」那个数要的是完整集合上的真数，因此单独问一次：它跟当前选中哪个
      // chip 无关，本地在已加载的行里数只会随滚动往上爬。
      // 收了 scope 时数的是那一组里的未读（端点要求 axis 与 scope 相符）。
      const unreadParams = new URLSearchParams({
        axis: scope ? axis : "time",
        filter: "unread",
        per_group: "1",
      });
      if (scope) unreadParams.set("scope", scope);
      if (debouncedSearch && axis !== "machine") {
        unreadParams.set("q", debouncedSearch);
      }
      const pagePromise = api<IndexResponse>(
        `/v1/agent-sessions?${rangeParams().toString()}`,
      ).then(async (page) => {
        // 带 scope 时端点给的是那一组的行而不是组骨架：包成唯一的一组，下游
        // （合并、平铺翻页、组计数）因此与时间轴那一档走同一条路。
        if (scope) {
          return {
            ...page,
            groups: [
              {
                scope,
                total: page.total ?? 0,
                items: page.items ?? [],
                cursor: page.cursor,
                has_more: page.has_more,
              },
            ],
          };
        }
        if (axis !== "machine") return page;

        // 机器清单与账号镜像的排序和生命周期来自不同快照。无论选了哪个 chip，
        // 都要补齐服务端返回的镜像组，保证 daemon 后页也能正确识别 saved/read/project。
        // 设备名单不能参与这条请求的身份：presence 更新只该重取设备本身。
        const groups = await Promise.all(
          (page.groups ?? []).map(async (group) => {
            const items = [...(group.items ?? [])];
            let cursor = group.cursor ?? "";
            let hasMore = !!group.has_more;
            const requestedCursors = new Set<string>();
            while (hasMore) {
              if (!cursor || requestedCursors.has(cursor)) {
                throw new Error(`invalid mirror cursor for ${group.scope}`);
              }
              if (!alive()) return group;
              const requestedCursor = cursor;
              requestedCursors.add(requestedCursor);
              const params = rangeParams({
                scope: group.scope,
                cursor: requestedCursor,
              });
              const next = await api<IndexResponse>(
                `/v1/agent-sessions?${params.toString()}`,
              );
              if (!alive()) return group;
              items.push(...(next.items ?? []));
              hasMore = !!next.has_more;
              cursor = next.cursor ?? "";
            }
            return {
              ...group,
              items,
              cursor: undefined,
              has_more: false,
            };
          }),
        );
        return { ...page, groups };
      });
      // 账号总数：只有不带搜索、筛选与 scope 的那一页本身就是它，其余另问一次。
      const accountTotalPromise =
        !debouncedSearch && filter === "all" && !scope
          ? pagePromise
          : api<IndexResponse>("/v1/agent-sessions?axis=time&per_group=1");
      Promise.all([
        pagePromise,
        api<IndexResponse>(`/v1/agent-sessions?${unreadParams.toString()}`),
        accountTotalPromise,
      ])
        .then(([page, unread, account]) => {
          if (!alive()) return;
          const groups = page.groups ?? [];
          setIndexGroups(groups);
          const rangeChanged = appliedRangeRef.current !== rangeKey;
          appliedRangeRef.current = rangeKey;
          setAppliedRangeKey(rangeKey);
          if (rangeChanged) {
            // 换范围：翻页那一套整份作废，位置回到起点。
            setAppended([]);
            pagedRef.current = false;
          } else {
            // 就地重取：翻出来的页留在原地，只把这一遍也报了的那几条交还给它 ——
            // 这一遍比翻页那次新，同一条对话不该由旧的那份说了算（合并按 key 去重，
            // 见 mergeMirrorRows）。
            const fresh = new Set(
              groups.flatMap((g) =>
                (g.items ?? []).map((item) => rowKey(item.conversation_id)),
              ),
            );
            setAppended((prev) =>
              prev.filter((row) => !fresh.has(rowKey(row.conversation_id))),
            );
          }
          setAccountTotal(account.total ?? 0);
          setOptimisticSaved([]);
          setOptimisticRemoved([]);
          setOptimisticRead(new Map());
          setUnreadTotal(unread.total ?? 0);
          // 平铺那一档（时间轴只有一个组）才有「接着往下翻」这回事。
          const flat =
            groups.length === 1 && groups[0].scope === flatScope
              ? groups[0]
              : null;
          // 游标同理：翻过页之后它指的是「已经翻到哪儿了」，而这一遍报的是第一页
          // 的末尾 —— 拿它盖上去等于把接着往下翻这件事也退回起点。
          if (rangeChanged || !pagedRef.current) {
            setNextCursor(flat?.has_more ? (flat.cursor ?? null) : null);
          }
          setLoadMoreFailed(false);
          setLoaded(true);
          // 这一遍成功了，上一次失败留下的那条红横幅就该收起来。不清的话，一次
          // 网络抖动之后它会挂在一份**正确**的列表上方直到整页刷新
          // （设备页的 applyList 早就是这么写的）。
          setLoadError(null);
          setLoadErrorRangeKey(null);
          setRangeCache((prev) =>
            new Map(prev).set(rangeKey, {
              groups,
              unreadTotal: unread.total ?? 0,
            }),
          );
          // 下一次冷启动先摆这一份（决策 A1）。机器轴的行来自机器快照，不落盘。
          if (axis !== "machine") {
            void persistRange(rangeKey, {
              groups,
              unreadTotal: unread.total ?? 0,
              accountTotal: account.total ?? 0,
              savedAt: Date.now(),
            });
          }
          settleRound();
        })
        .catch((e: unknown) => {
          if (!alive()) return;
          // 新范围没取回来时**不清**服务端给过的旧行（决策 7）：清掉之后用户既看不到
          // 旧的也看不到新的。旧行恢复正常显示（refreshing 随错误落下），由失败横幅说。
          //
          // 但上一范围的翻页那一套不跟过来：游标与「下一页失败」的重试指的都是旧
          // 范围，挂在新控件下就是一颗翻错范围（或根本没有游标）的死重试。还没被
          // 服务端吸收的乐观保存行同理——它是「上一范围多出这一条」，不是旧行。
          //
          // 机器轴照旧整份清掉：那一档不摆旧行（行来自机器快照），上一范围的镜像组
          // 只会被拿去配这一档的组计数。
          if (appliedRangeRef.current !== rangeKey) {
            setNextCursor(null);
            setLoadMoreFailed(false);
            pagedRef.current = false;
            setOptimisticSaved([]);
            if (axis === "machine") {
              setIndexGroups([]);
              setAppended([]);
              setOptimisticRemoved([]);
              setOptimisticRead(new Map());
            }
          }
          setLoadErrorRangeKey(rangeKey);
          setLoadError(e);
          settleRound();
        });
    },
    [
      rangeParams,
      debouncedSearch,
      filter,
      axis,
      scope,
      flatScope,
      indexNonce,
      rangeKey,
    ],
  );

  /**
   * 取下一页。失败时**不动**已经列出来的行，只把失败说出来——把它们清掉等于用一次
   * 网络抖动抹掉用户正在看的东西，静默停住则会被读成「到底了」。
   */
  const loadMore = useCallback(() => {
    if (!nextCursor || loadingMore) return;
    // 这一页是**当前这个范围**的下一页。范围变了它就整页作废：追加上去等于把上一
    // 个筛选的行摆进新列表，而那个游标接着往下翻的也仍是旧范围。
    const sameRange = guardRange();
    setLoadingMore(true);
    setLoadMoreFailed(false);
    api<IndexResponse>(
      `/v1/agent-sessions?${rangeParams({ scope: flatScope, cursor: nextCursor }).toString()}`,
    )
      .then((page) => {
        if (!sameRange()) return;
        setAppended((prev) => [...prev, ...(page.items ?? [])]);
        setNextCursor(page.has_more ? (page.cursor ?? null) : null);
        pagedRef.current = true;
      })
      .catch(() => sameRange() && setLoadMoreFailed(true))
      // 「在飞」这一格**不**守：它是这只 hook 唯一的一份，而 loadMore 自己按它上
      // 闩。守住的话换范围之后没人再放它下来，那颗「加载更多」就此按不动了。
      .finally(() => setLoadingMore(false));
  }, [nextCursor, loadingMore, rangeParams, guardRange, flatScope]);

  /**
   * 翻某一组的下一页（「查看全部 N」那条路）。范围参数一并带上——弹层里翻的必须
   * 还是同一个搜索与筛选下的那一组，否则数说的是一件事、翻出来的是另一件。
   */
  const fetchGroupPage = useCallback(
    async (scope: string, cursor: string | null) => {
      const params = rangeParams({ scope });
      if (cursor) params.set("cursor", cursor);
      const page = await api<IndexResponse>(
        `/v1/agent-sessions?${params.toString()}`,
      );
      return {
        items: page.items ?? [],
        cursor: page.cursor ?? null,
        hasMore: !!page.has_more,
      };
    },
    [rangeParams],
  );

  /**
   * 摆在屏上的那一份组：命中缓存时是缓存，否则是最近一次落地的结果（范围在途时
   * 就是上一范围的旧行）。追加页与「刚保存」那一层属于上一范围，缓存上不叠它们；
   * 「删掉」「读过」说的是那一条对话本身，哪个范围下都成立。
   */
  const shownGroups = cached ? cached.groups : indexGroups;
  const mirrorRows = useMemo(
    () =>
      mergeMirrorRows({
        indexGroups: shownGroups,
        appended: cached ? [] : appended,
        optimisticSaved: cached ? [] : optimisticSaved,
        optimisticRemoved,
        optimisticRead,
      }),
    [
      shownGroups,
      cached,
      appended,
      optimisticSaved,
      optimisticRemoved,
      optimisticRead,
    ],
  );
  /**
   * 当前这批行的一份 ref。markRead 要回答「这一条本来算不算未读」，答案就在这批行
   * 里，但它**不能**因此把 mirrorRows 钉进依赖数组——那个回调会一路传到
   * SessionDetailView，落进它那条「session.list + attach + 补齐」effect 的依赖里。
   * 行一变它就换一次引用，正开着的那条对话于是每次索引重取都重跑一遍 attach 与补齐：
   * 本轮是来省请求的，那样反而给它添了往返。
   *
   * 所以行走 ref，回调本身恒定（依赖数组是空的）。它只在事件回调里被调用，那时提交
   * 早已结束，ref 里就是最新的一批。
   */
  const mirrorRowsRef = useRef<MirroredSession[]>([]);
  useEffect(() => {
    mirrorRowsRef.current = mirrorRows;
  });

  /** 按身份取回原始那一行。见 SessionIndexData.mirrorRowOf。 */
  const mirrorRowOf = useCallback((conversationId: string) => {
    return mirrorRowsRef.current.find(
      (r) => r.conversation_id === conversationId,
    );
  }, []);

  /**
   * 「打开即已读」落到索引这一侧：把那一行的已读时刻就地盖上，未读徽标跟着搬一格。
   *
   * 这条路此前是 refetch()——重取一遍整页索引外加一次完整集合上的未读数探测，两条
   * 请求，而**每次点进一条对话**都会走一遍。服务端已经把新的已读时刻回给了客户端
   * （MarkSessionReadResponse.last_read_at「供客户端就地覆盖那一行」），够改这一行了。
   *
   * 徽标只在这一条**本来算未读**时才减：重复标记同一条不会连着减两次（第一次盖上
   * 之后它就不算未读了）。行不在这一轮列出来的范围里时不动徽标——那时判不出它算不算
   * 未读，宁可让它多留一格到下一次取数，也不去猜一个会往下错的数。
   */
  const markRead = useCallback((conversationId: string, lastReadAt: number) => {
    if (!conversationId || lastReadAt <= 0) return;
    const key = rowKey(conversationId);
    const row = mirrorRowsRef.current.find(
      (r) => r.conversation_id === conversationId,
    );
    // 「本来算不算未读」不在这里判：判据是共享包 computeAttention 那一档，服务端
    // 数这个徽标时用的也是它（attentionExpr）。此前这里自写了一遍两列相比，于是
    // 打开一条**在跑的**对话会把徽标减一——而它压根就没被数进去。
    const wasUnread =
      row !== undefined &&
      attentionReasonOf({
        lifecycleState: row.lifecycle_state ?? "",
        waitingForInput: row.waiting_for_input,
        bgRunning: row.bg_running,
        updatedAt: row.last_message_at ?? 0,
        lastReadAt: row.last_read_at ?? 0,
      }) === "unread";
    setOptimisticRead((prev) => {
      const next = new Map(prev);
      next.set(key, Math.max(prev.get(key) ?? 0, lastReadAt));
      return next;
    });
    if (wasUnread) setUnreadTotal((n) => Math.max(0, n - 1));
  }, []);

  /**
   * 保存 / 删除之后把那几个计数跟着搬一格。
   *
   * 行来自服务端的组骨架、由乐观覆盖层就地增删，而计数是服务端在**完整集合**上另外
   * 数出来的一份东西：两者不一起动的话，那几个数会跟列出来的行各说各的，而
   * 「账号里一条都还没保存过」在第一条存进去之后仍然成立——第一次保存的说明因此每
   * 保存一条就再来一遍，删光了主空态也回不来。下一次取数会用服务端的真数把这里的
   * 推算整份盖掉。
   */
  const shiftTotals = useCallback((row: MirrorIndexRow, delta: number) => {
    // 不越过 0：推算只在两次取数之间生效，负数在界面上没有意义。
    const bump = (n: number) => Math.max(0, n + delta);
    setAccountTotal((prev) => (prev === null ? prev : bump(prev)));
    // 「未读」那个徽标数的是同一批对话里没读过、且没有更强理由的那些。判据同样走
    // attentionReasonOf——刚保存进来的那条未必进得了这个徽标（它可能正在跑），而
    // 删掉的那条只在它本来就被数进去时才跟着下来。
    //
    // `saved: true` 是**故意**盖上的：这两个动作的两端各在账号里的一侧（保存后进、
    // 删除前在），而机器轴上那些还没保存的行带的是 saved=false，照原样问会一律得到
    // null，保存进来的第一条永远不进徽标。
    if (attentionReasonOf({ ...row, saved: true }) === "unread") {
      setUnreadTotal(bump);
    }
  }, []);

  /**
   * 把一条对话保存进账号（决策 5）：镜像随即对它开始。本地乐观更新，失败即回滚
   * ——行尾那个动作不能说谎。
   */
  const doSave = useCallback(
    async (row: MirrorIndexRow) => {
      // 承载端：摘要说明执行它的是账号里另一台设备时（carrierFingerprint）记那一台；
      // 否则是列出它的那台机器——「保存」只出现在机器轴上那些账号里还没有的行，它们
      // 恒挂着那台机器（fromMachineRow 的 deviceId）。取不到时退回行的身份指纹 ——
      // 对在本机开的对话两者本来就同值。乐观行与写请求用同一个值。
      const deviceFingerprint =
        row.carrierFingerprint ??
        devices.find((d) => d.id === row.deviceId)?.fingerprint ??
        row.fingerprint;
      const entry: MirroredSession = {
        conversation_id: row.conversationId,
        peer_fingerprint: row.fingerprint,
        device_fingerprint: deviceFingerprint,
        title: row.title,
        agent_sync_id: row.agentSyncId || undefined,
        project_sync_id: row.projectSyncId || undefined,
        lifecycle_state: row.lifecycleState,
        waiting_for_input: row.waitingForInput,
        bg_running: row.bgRunning,
        last_message_at: row.updatedAt,
        ...(row.origin ? { origin: row.origin } : {}),
      };
      setOptimisticSaved((prev) => [...prev, entry]);
      shiftTotals(row, 1);
      try {
        await api("/v1/saved-sessions", {
          method: "POST",
          body: JSON.stringify({
            device_fingerprint: deviceFingerprint,
            // 行的身份指纹就是发起端（IndexRow.fingerprint 的定义）。
            peer_fingerprint: row.fingerprint,
            conversation_id: row.conversationId,
          }),
        });
        // 这一次写成了：上一次失败留下的那条横幅就该收起来，否则它会挂在一份
        // **已经正确**的列表上方（与取数那一路的 setLoadError(null) 同一条规矩）。
        setSaveFailure((prev) =>
          prev?.conversationId === row.conversationId ? null : prev,
        );
        onSaved?.(row.conversationId);
      } catch {
        setOptimisticSaved((prev) =>
          prev.filter((s) => s.conversation_id !== row.conversationId),
        );
        shiftTotals(row, -1);
        // 回滚是对的（账号里确实没有它），但只回滚就成了一次无声的失败：行闪一下
        // 消失，与「我大概没点中」长得一模一样。说出来，并把重试挂在同一条写上 ——
        // 让用户回去重新找到那一行再点一次是纯粹的额外劳动。
        setSaveFailure({
          conversationId: row.conversationId,
          title: row.title,
          kind: "manual",
          row,
        });
      }
    },
    [devices, shiftTotals, onSaved],
  );

  /**
   * 发起即保存那一路没写成（R16）：只记下事实，重做交给 retrySave。
   */
  const reportUnsavedOnStart = useCallback(
    (session: {
      conversationId: string;
      title: string;
      machineFingerprint: string;
      peerFingerprint: string;
    }) => setSaveFailure({ ...session, kind: "onStart" }),
    [],
  );

  /**
   * 把上一次没写成的那一次保存重做一遍。
   *
   * 两条来路在这里才分岔，因为它们的**重做**不一样：手动保存那条有行，照原路再走
   * 一遍 doSave（乐观行、计数、成功后收横幅全都跟着走）；发起即保存那条没有行可拿
   * ——这条对话从来没进过任何一份列表——所以直接发那份载荷，写成之后 refetch 让它
   * 作为一条真行落进左栏，而不是只把横幅收掉、留下一份仍然看不见它的列表。
   */
  const retrySave = useCallback(() => {
    if (!saveFailure) return;
    if (saveFailure.kind === "manual") {
      void doSave(saveFailure.row);
      return;
    }
    void (async () => {
      try {
        await api("/v1/saved-sessions", {
          method: "POST",
          body: JSON.stringify({
            device_fingerprint: saveFailure.machineFingerprint,
            peer_fingerprint: saveFailure.peerFingerprint,
            conversation_id: saveFailure.conversationId,
          }),
        });
        setSaveFailure(null);
        refetch();
        onSaved?.(saveFailure.conversationId);
      } catch {
        // 还是没写成：横幅留在原地，那颗重试照常按得动。
      }
    })();
  }, [saveFailure, doSave, onSaved, refetch]);

  const onSave = useCallback(
    (row: MirrorIndexRow) => {
      // 账号里一条都还没保存过 = 还没同意过：先把「内容会被存下来」说清楚。
      if (accountTotal === 0) {
        setPendingSave(row);
        return;
      }
      void doSave(row);
    },
    [accountTotal, doSave],
  );

  const cancelSave = useCallback(() => setPendingSave(null), []);
  const confirmSave = useCallback(() => {
    const row = pendingSave;
    setPendingSave(null);
    if (row) void doSave(row);
  }, [pendingSave, doSave]);

  const askDelete = useCallback((row: MirrorIndexRow) => {
    clearDeleteFailure();
    setPendingDelete(row);
  }, []);
  const cancelDelete = useCallback(() => {
    clearDeleteFailure();
    setPendingDelete(null);
  }, []);

  /**
   * 删除（决策 6）：账号那份当场清掉，执行端那份由服务端负责（在线即删、离线记
   * 待办）。应答一到手这条对话在界面上就没了——不留「已删除但还在」的中间态。
   */
  const confirmDelete = useCallback(async () => {
    const row = pendingDelete;
    if (!row) return;
    setDeleting(true);
    clearDeleteFailure();
    try {
      await api("/v1/saved-sessions/delete", {
        method: "POST",
        body: JSON.stringify({ conversation_id: row.conversationId }),
      });
      setOptimisticRemoved((prev) => [...prev, rowKey(row.conversationId)]);
      // 别的范围的缓存里也可能有它：整份作废，免得切过去时删掉的那条又闪回来。
      // 本机存储里各范围的那几份同理，从里面摘掉这一条（下次冷启动不闪回）。
      setRangeCache(new Map());
      void forgetStored(row.conversationId);
      clearConversationSurfaceDrafts(row.conversationId);
      shiftTotals(row, -1);
      // 先收确认层（它的历史记号随之退掉），宿主的删后导航等层数回 0 再跑。
      deletedRef.current = row;
      setPendingDelete(null);
    } catch (err) {
      // 删除没成功：确认层留在原地、按钮重新可按，那条对话也还在列表里——
      // 界面不装作它没了；原因写进确认层（见 deleteFailure）。
      setDeleteFailure(err);
    } finally {
      setDeleting(false);
    }
  }, [pendingDelete, shiftTotals]);

  useEffect(() => {
    const row = deletedRef.current;
    if (!row || pendingDelete !== null || overlayLayer > 0) return;
    deletedRef.current = null;
    onDeleted(row);
  }, [pendingDelete, overlayLayer, onDeleted]);

  const stale = cached?.savedAt !== undefined;

  return {
    indexGroups: shownGroups,
    mirrorRows,
    accountTotal: accountTotal ?? cached?.accountTotal ?? null,
    unreadTotal: cached ? cached.unreadTotal : unreadTotal,
    loaded: loaded || stale,
    stale,
    freshAt: cached?.savedAt ?? null,
    rangePending,
    refreshing,
    loadError: visibleLoadError,
    setLoadError,
    refetch,
    markRead,
    mirrorRowOf,

    searchQuery,
    setSearchQuery,
    debouncedSearch,

    // 范围还没落地时手上的游标属于别的范围（或者根本没有），不给翻。
    hasMore: !rangePending && !!nextCursor,
    loadingMore,
    loadMoreFailed,
    loadMore,
    fetchGroupPage,

    saveFailure,
    retrySave,
    reportUnsavedOnStart,

    onSave,
    pendingSave,
    cancelSave,
    confirmSave,

    pendingDelete,
    askDelete,
    cancelDelete,
    deleting,
    confirmDelete,
  };
}

/** 带搜索词的范围在本机最多留这么多份（最近存的优先）。 */
export const SEARCH_RANGES_KEPT = 20;

/** 范围键（`轴|scope|搜索词|筛选`）里的搜索词；搜索词自己可能含 `|`，取中间那几段。 */
function searchOfRangeKey(key: string): string {
  return key.split("|").slice(2, -1).join("|");
}

/**
 * 存一个范围的第一页（键见 `rangeKey`）。带搜索词的范围每停手一次就是一个新键：存完把
 * 超出 `SEARCH_RANGES_KEPT` 的最老那几份删掉，本机存储不随搜索次数无限长下去。不带搜索
 * 词的（范围 × 筛选，有限个）不在此列。
 */
export async function persistRange(
  key: string,
  value: StoredRange,
): Promise<void> {
  await accountStore.put<StoredRange>(STORE_KIND, key, value);
  if (!searchOfRangeKey(key)) return;
  const searched = (await accountStore.list<StoredRange>(STORE_KIND))
    .filter((entry) => searchOfRangeKey(entry.key) !== "")
    .sort((a, b) => (b.value.savedAt ?? 0) - (a.value.savedAt ?? 0));
  await Promise.all(
    searched
      .slice(SEARCH_RANGES_KEPT)
      .map((entry) => accountStore.delete(STORE_KIND, entry.key)),
  );
}

/** 把一条删掉的对话从本机存储里每个范围的那一份里摘掉。 */
async function forgetStored(conversationId: string): Promise<void> {
  const entries = await accountStore.list<StoredRange>(STORE_KIND);
  await Promise.all(
    entries.map(({ key, value }) =>
      accountStore.put<StoredRange>(STORE_KIND, key, {
        ...value,
        groups: value.groups.map((g) => ({
          ...g,
          items: (g.items ?? []).filter(
            (item) => item.conversation_id !== conversationId,
          ),
        })),
      }),
    ),
  );
}

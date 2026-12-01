import { rpcMethods } from "@agentre-hub/agentre-wire";
import {
  sessionListFromProtobuf,
  type SessionSummary,
} from "@agentre-hub/agentre-wire";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";

import { useRelayChannel } from "@/hooks/use-relay";
import { machineTarget } from "@/lib/relayTarget";
import {
  deviceDisplayName,
  machineLabelLookup,
  runsSessions,
  type DeviceItem,
} from "@/lib/devices";
import type { ChatMachineInfo, IndexAxis } from "@/lib/sessionAxes";
import type { SessionFilter } from "@/lib/sessionView";

/** 一台机器的解析状态。连不上与「还没连上」是两回事，不能共用一个转圈。 */
export type MachineState = "connecting" | "connected" | "unreachable";

/**
 * 解析出来的一台机器 = 机器交回来的一页会话，外加一条连接级身份：**这条连接**在
 * daemon 眼里的对端指纹（中继 ticket 的 peerFingerprint）。清单里省略
 * `peerFingerprint` 的那些会话，说的就是「发起端是这一端」——不记下它，调用方只能
 * 拿机器指纹去顶，而那是另一个身份（见 chatRows.machineRowOrigin）。
 */
export interface ResolvedMachine extends MachineSessionPage {
  localFingerprint: string;
}

/**
 * 每台机器首屏要几条。
 *
 * 比索引里一台机器摆的行数（chatRows 的 MACHINE_PAGE_SIZE = 5）大一截是有意的：
 * 「查看全部」弹层的第一页直接用这一份，不必为了打开弹层再跑一次往返。再大就没有
 * 意义了——那台机器上剩下的几千条，用户滚到那儿再要。
 */
export const MACHINE_LIST_PAGE_SIZE = 20;

/**
 * 机器「不可达」要持续这么久才对外说（规格 E5）。重连抖动时 relay 在 reconnecting 与
 * connected 之间来回，每一下都翻一次组头、读屏每次都播报；说得晚一点，抖动就只是
 * 一次「还在连」。恢复是立刻的——只对「出问题」这一头去抖。
 */
export const UNREACHABLE_DEBOUNCE_MS = 3_000;

/** 机器交回来的一页。翻页的两端（首屏解析器与「查看全部」弹层）用同一个形状。 */
export interface MachineSessionPage {
  sessions: SessionSummary[];
  cursor: string;
  hasMore: boolean;
  /**
   * 这台机器上匹配当前关键词的**总数**。组头的「查看全部 N」写它，而不是写
   * `sessions.length`——手上这份只是第一页。不认得分页的老机器不报这一格，那时
   * 它交出来的就是整份，条数即总数。
   */
  total: number;
}

/** 向一台机器要一页会话。connected 之后才有；断开时不存在。 */
export type MachinePageLoader = (cursor: string) => Promise<MachineSessionPage>;

/**
 * 一台在线目标机器的会话解析器：在那条共用的账号级中继连接上开一条到这台机器的
 * 通道，连上后 session.list，把那台机器上的会话回传。只有机器轴选中一台机器时才挂——
 * 「那台机器上有什么」只有机器自己知道（决策 11）。
 *
 * 每台机器一个解析器，但**不是**每台机器一条 socket：它们共用同一条连接，各占一条
 * 虚拟通道（决策 10）。
 *
 * `keyword` 随请求下推给机器，由机器自己筛：机器上有几千条对话时，整份拉回来再在
 * 浏览器里按标题过滤，等于把几千份摘要送过线，其中绝大多数与搜索无关。命中口径的
 * 保底是标题子串；桌面端另外匹配 agent 名与项目名（它手上有这些名字，agentred 存的
 * 是 sync id）——所以这一档不再在客户端重筛一遍，重筛会把机器按名字命中的那些丢掉。
 */
function MachineSessionResolver({
  fingerprint,
  keyword,
  filter,
  onResolved,
  onState,
  onLoader,
}: {
  fingerprint: string;
  keyword: string;
  filter: SessionFilter;
  onResolved: (fp: string, resolved: ResolvedMachine) => void;
  onState: (fp: string, state: MachineState) => void;
  /** 交出「向这台机器再要一页」的入口；断开时交 null。 */
  onLoader: (fp: string, loader: MachinePageLoader | null) => void;
}) {
  // 机器轴按**机器**寻址（决策 11）：这一档列的是这台机器实时报的整份 session.list，
  // 其中未保存的对话是大多数，服务端解析不出它们的承载机器；而机器是用户刚选的，
  // 本来就在上下文里。N 台机器 = 同一条 socket 上的 N 条通道（决策 10）。
  const { client, relayState, relayTicket } = useRelayChannel(
    machineTarget(fingerprint),
  );
  const localFingerprint = relayTicket?.peerFingerprint ?? "";
  // 记的是「已经按哪个关键词与筛选解析过」而不是一个布尔：任一范围变化都得重问，
  // 而连接本身没有断，不该整个重挂。null = 本次连接还没解析过。
  const resolvedForRef = useRef<string | null>(null);
  // 范围字符串会重复（running → unread → running）。单看字符串时，第一轮 running
  // 的迟到响应会被第三轮重新认成当前结果；每次真正发请求都要有不可复用的身份。
  const requestGenerationRef = useRef(0);
  const requestKey = `${keyword}\u0000${filter}`;

  useEffect(() => {
    const state: MachineState =
      relayState === "connected" && resolvedForRef.current !== null
        ? "connected"
        : relayState === "reconnecting"
          ? "unreachable"
          : "connecting";
    onState(fingerprint, state);
  }, [relayState, fingerprint, onState]);

  useEffect(() => {
    if (relayState !== "connected" || !client) {
      // 掉线/重连中：清掉「本次连接已解析」的标记。断连期间那条对话可能跑完了、
      // 也可能停下来等审批，连回来必须重新解析一次，否则页面一直挂着断线前那一刻
      // 的状态。标记记的是「解析过没有」而不是状态字符串本身 —— 拿状态跟它自己比
      // 恒成立（这个 effect 只在 connected 时走到这里），重连后一次也不会再解析。
      resolvedForRef.current = null;
      requestGenerationRef.current += 1;
      return;
    }
    if (resolvedForRef.current === requestKey) return;
    resolvedForRef.current = requestKey;
    const generation = requestGenerationRef.current + 1;
    requestGenerationRef.current = generation;
    const isCurrent = () => requestGenerationRef.current === generation;
    // 已交出的清单只属于上一范围；新范围完整答完前不能把它显示成 connected，
    // 否则本地筛选会先发布一个确定性的空态。
    onState(fingerprint, "connecting");
    void (async () => {
      const raw = await client.request(rpcMethods.sessionList, {
        keyword,
        limit: MACHINE_LIST_PAGE_SIZE,
      });
      if (!isCurrent()) return;

      const first = sessionListFromProtobuf(raw);
      const sessionsById = new Map(
        first.sessions.map((session) => [session.conversationId, session]),
      );
      let cursor = first.cursor ?? "";
      let hasMore = first.hasMore ?? false;

      // `all` 保留首屏 + 按需翻页。运行中/未读必须先拿齐 daemon 的候选集，再由
      // 宿主按与镜像相同的口径过滤，否则首屏零命中会被误判成整台机器零命中。
      if (filter !== "all") {
        const requestedCursors = new Set<string>();
        while (hasMore) {
          if (!cursor || requestedCursors.has(cursor)) {
            throw new Error("invalid machine session cursor");
          }
          const requestedCursor = cursor;
          requestedCursors.add(requestedCursor);
          const pageRaw = await client.request(rpcMethods.sessionList, {
            keyword,
            limit: MACHINE_LIST_PAGE_SIZE,
            cursor: requestedCursor,
          });
          if (!isCurrent()) return;

          const page = sessionListFromProtobuf(pageRaw);
          for (const session of page.sessions) {
            sessionsById.set(session.conversationId, session);
          }
          cursor = page.cursor ?? "";
          hasMore = page.hasMore ?? false;
        }
        cursor = "";
        hasMore = false;
      }

      if (!isCurrent()) return;
      const sessions = [...sessionsById.values()];
      onResolved(fingerprint, {
        sessions,
        localFingerprint,
        // 老机器不报总数：它交出来的就是整份，条数即总数。
        total: first.total ?? sessions.length,
        cursor,
        hasMore,
      });
      onState(fingerprint, "connected");
    })().catch(() => {
      if (!isCurrent()) return;
      // 这一次没答上来：清掉标记，关键词、筛选再变或重连时还会再问。
      resolvedForRef.current = null;
      onState(fingerprint, "unreachable");
    });
    return () => {
      if (requestGenerationRef.current === generation) {
        requestGenerationRef.current += 1;
        resolvedForRef.current = null;
      }
    };
  }, [
    relayState,
    client,
    fingerprint,
    keyword,
    filter,
    requestKey,
    localFingerprint,
    onResolved,
    onState,
  ]);

  // 「再要一页」的入口跟着连接走：连着时交给页面，断了就收回。弹层拿它翻页，
  // 而翻页与首屏解析共用同一条通道 —— 不为翻页另开连接。
  useEffect(() => {
    if (relayState !== "connected" || !client) {
      onLoader(fingerprint, null);
      return;
    }
    const loader: MachinePageLoader = async (cursor) => {
      const raw = await client.request(rpcMethods.sessionList, {
        keyword,
        limit: MACHINE_LIST_PAGE_SIZE,
        cursor,
      });
      const res = sessionListFromProtobuf(raw);
      const nextCursor = res.cursor ?? "";
      const hasMore = res.hasMore ?? false;
      // 普通 all 模式由弹层按需翻页，也必须遵守与完整扫描相同的进度合同。
      // daemon 若声称还有下一页却不给新游标，继续请求只会重复这一页。
      if (hasMore && (!nextCursor || nextCursor === cursor)) {
        throw new Error("invalid machine session cursor");
      }
      return {
        sessions: res.sessions,
        cursor: nextCursor,
        hasMore,
        total: res.total ?? res.sessions.length,
      };
    };
    onLoader(fingerprint, loader);
    return () => onLoader(fingerprint, null);
  }, [relayState, client, fingerprint, keyword, onLoader]);

  return null;
}

/** 机器可达性这一族要向页面借的东西。设备名单只有页面那一处取数与重取。 */
export interface MachineReachabilityInput {
  /** 账号下的设备名单（含离线的）。 */
  devices: DeviceItem[];
  /** 当前轴：只有机器轴才真的去连那些机器。 */
  axis: IndexAxis;
  /**
   * 机器轴收到哪一台上（`?machine=<设备标识>`），不收范围时是 null。
   *
   * `/devices/:deviceId/sessions`（「查看这台机器的对话」）重定向过来时带着它：
   * 那句话说的是**一台**机器，因此这一档下只有它成组、也只问它一台。
   */
  machineScope?: number | null;
  /** 已去抖的搜索词。随 session.list 下推给机器，由机器自己筛。 */
  keyword: string;
  /** 运行中 / 未读由宿主过滤，因此这两档必须先取尽 daemon 的候选页。 */
  filter: SessionFilter;
}

/** 「对话」页与机器可达性那一族之间的全部契约。 */
export interface MachineReachability {
  /** 指纹 → 设备。行的机器维、删除确认、保存都按指纹回查这一份。 */
  devicesByFp: Map<string, DeviceItem>;
  /** 可下钻的目标：能跑会话的机器（agentred / desktop）。 */
  machines: ChatMachineInfo[];
  /** 机器轴上此刻要同时去问的那些机器；不在这一轴上时是空的。 */
  onlineMachines: DeviceItem[];
  /** 每台在线机器此刻的连接档位，按**设备标识**说话。 */
  machineStates: Record<number, MachineState>;
  /** 每台机器交出来的那份清单，按指纹。 */
  resolved: Record<string, ResolvedMachine>;
  /** 离线机器组头上的「最后在线」。 */
  machineNotes: Record<number, { lastSeenAt?: number }>;
  /** 「重新问一次这台机器」：把那一台的解析器整个重挂。 */
  retryMachine: (deviceId: number) => void;
  /** 忘掉已经答上来的那些清单：离开机器轴时用。 */
  forgetResolved: () => void;
  /**
   * 向某台机器再要一页（「查看全部 N」翻页那条路）。走的是这台机器首屏解析用的
   * 那条通道，不另开连接；机器不在线时抛错，由调用方原样报出去。
   */
  loadMachinePage: (
    fingerprint: string,
    cursor: string,
  ) => Promise<MachineSessionPage>;
  /** 每台在线机器一条中继连接。由页面决定什么时候把它挂上去。 */
  resolvers: ReactNode;
}

/**
 * 「哪些机器在、够不够得着、它们上面有什么」这一族：中继连接、每台的解析状态、
 * 重试，以及由设备名单派生的那几份表。
 *
 * 与索引数据层分开住：索引回答「账号里有哪些对话」，这里回答「机器此刻是什么样」，
 * 两件事只在设备名单这一份数据上碰头。
 */
export function useMachineReachability({
  devices,
  axis,
  machineScope = null,
  keyword,
  filter,
}: MachineReachabilityInput): MachineReachability {
  /**
   * 「重新问一次这台机器」的计数器，按指纹。加一下让那一台的 resolver 整个重挂
   * ——它的连接与 `session.list` 都在 hook 里，重挂是重来一次的唯一入口
   * （规格 2026-08-21-connection-failure-ux 决策 9）。
   *
   * 一台一台地重挂，不牵动别的机器：它们本来就是并行去问的，一台连不上没有理由
   * 让已经答上来的那几台也重来。
   */
  const [machineNonce, setMachineNonce] = useState<Record<string, number>>({});
  const [resolved, setResolved] = useState<Record<string, ResolvedMachine>>({});
  const [machineState, setMachineState] = useState<
    Record<string, MachineState>
  >({});
  /**
   * 哪几台的「不可达」已经持续满 UNREACHABLE_DEBOUNCE_MS（规格 E5），按指纹。去抖是
   * **一台一台**算的：一台已经确认连不上，不该让另一台刚抖的那一下跟着立刻报出来。
   */
  const [unreachableConfirmed, setUnreachableConfirmed] = useState<
    Record<string, true>
  >({});
  const unreachableTimersRef = useRef<
    Record<string, ReturnType<typeof setTimeout>>
  >({});
  useEffect(() => {
    const timers = unreachableTimersRef.current;
    return () => {
      for (const handle of Object.values(timers)) clearTimeout(handle);
    };
  }, []);

  const devicesByFp = useMemo(
    () => new Map(devices.map((d) => [d.fingerprint, d])),
    [devices],
  );

  /**
   * 标签按**整份**能跑会话的设备算，先于 `machineScope` 收窄：收了范围的那一档
   * 只剩一台机器，但它的名字里仍要留着「和谁同名」那半句。
   */
  const machineLabels = useMemo(() => machineLabelLookup(devices), [devices]);

  /**
   * 可下钻的目标：能跑会话的机器（agentred / desktop）。收了范围就只剩那一台——
   * 组头由这一份摆出来，它不收窄的话，「这台机器的对话」落地仍会列出别的机器
   * （离线那些正是只靠组头存在的）。
   */
  const machines = useMemo<ChatMachineInfo[]>(
    () =>
      devices
        .filter(runsSessions)
        .filter((d) => machineScope === null || d.id === machineScope)
        .map((d) => ({
          deviceId: d.id,
          name: deviceDisplayName(d),
          online: d.online,
          kind: d.kind,
          fingerprint: d.fingerprint,
          label: machineLabels.partsOf(d),
        })),
    [devices, machineScope, machineLabels],
  );

  /**
   * 机器轴上要**同时**去问的那些机器（规格 2026-08-21 决策 1）：能跑会话且此刻
   * 在线的都在其中。离线的不问——它答不出「上面有什么」，组头上说清楚就够了。
   * 收了范围（`machineScope`）时这里只剩那一台。
   */
  const onlineMachines = useMemo(
    () =>
      axis === "machine"
        ? devices.filter(
            (d) =>
              runsSessions(d) &&
              d.online &&
              // 范围之外的机器连问都不问：多开的每条中继通道都是真往那台机器上
              // 发的 session.list，而它的答案这一屏根本不会列。
              (machineScope === null || d.id === machineScope),
          )
        : [],
    [axis, devices, machineScope],
  );

  /**
   * 每台在线机器此刻的连接档位，按**设备标识**说话（索引的组按设备标识分）。
   * `connected` 判的是「已经交出清单」而不只是中继连上了：连上了、清单还在路上的
   * 那一段里，这一组同样答不出「上面有什么」。
   *
   * **「连不上」压过「交出过清单」**：`resolved` 只增不减（只有离开机器轴时
   * forgetResolved 才清），拿它当第一判据的话，一台答过一次的机器此后永远显示
   * 「已连接」——agentred 之后挂了，那一组仍摆着一份陈旧清单，组头上连重试入口
   * 都出不来（那颗按钮只在 unreachable 这一档渲染）。清单陈旧但仍读得，所以行
   * 留着；说谎的是状态。
   */
  // 那一台持续不可达满 3 秒才算数；期间它按「没有这个信号」落到下面的
  // 已交出清单 → connected、否则 connecting，不闪。
  const machineStates = useMemo(() => {
    const states: Record<number, MachineState> = {};
    for (const device of onlineMachines) {
      states[device.id] =
        machineState[device.fingerprint] === "unreachable" &&
        unreachableConfirmed[device.fingerprint]
          ? "unreachable"
          : machineState[device.fingerprint] === "connecting"
            ? "connecting"
            : resolved[device.fingerprint]
              ? "connected"
              : "connecting";
    }
    return states;
  }, [onlineMachines, resolved, machineState, unreachableConfirmed]);

  const onResolved = useCallback((fp: string, machine: ResolvedMachine) => {
    setResolved((prev) => ({ ...prev, [fp]: machine }));
  }, []);

  /** 撤掉这一台的去抖：排着的确认作废，已确认的收回。 */
  const clearUnreachable = useCallback((fp: string) => {
    const timers = unreachableTimersRef.current;
    if (timers[fp] !== undefined) {
      clearTimeout(timers[fp]);
      delete timers[fp];
    }
    setUnreachableConfirmed((prev) => {
      if (!prev[fp]) return prev;
      const next = { ...prev };
      delete next[fp];
      return next;
    });
  }, []);

  const onState = useCallback(
    (fp: string, state: MachineState) => {
      setMachineState((prev) =>
        prev[fp] === state ? prev : { ...prev, [fp]: state },
      );
      if (state !== "unreachable") {
        clearUnreachable(fp);
        return;
      }
      const timers = unreachableTimersRef.current;
      if (timers[fp] !== undefined) return;
      timers[fp] = setTimeout(() => {
        delete timers[fp];
        setUnreachableConfirmed((prev) =>
          prev[fp] ? prev : { ...prev, [fp]: true },
        );
      }, UNREACHABLE_DEBOUNCE_MS);
    },
    [clearUnreachable],
  );

  /**
   * 每台机器「再要一页」的入口。放 ref 而不是 state：它变的时候没有任何东西要重画，
   * 进 state 会让整棵索引跟着每条连接的起落重渲一遍。
   */
  const loadersRef = useRef<Record<string, MachinePageLoader>>({});
  const onLoader = useCallback(
    (fp: string, loader: MachinePageLoader | null) => {
      if (loader) loadersRef.current[fp] = loader;
      else delete loadersRef.current[fp];
    },
    [],
  );

  const loadMachinePage = useCallback(
    async (
      fingerprint: string,
      cursor: string,
    ): Promise<MachineSessionPage> => {
      const loader = loadersRef.current[fingerprint];
      // 连接不在了就说出来,而不是回一页空的 —— 空页与「翻完了」无法区分,弹层会
      // 把一台刚掉线的机器显示成「就这些」。
      if (!loader) throw new Error("machine is not connected");
      return loader(cursor);
    },
    [],
  );

  // 机器交出的清单只对当前 relay 连接成立。离开机器轴会卸载解析器；下次
  // 回来必须重新问，不能拿上一条连接的答案顶在新的连接上。
  const forgetResolved = useCallback(() => {
    setResolved({});
    setMachineState({});
    const timers = unreachableTimersRef.current;
    for (const fp of Object.keys(timers)) {
      clearTimeout(timers[fp]);
      delete timers[fp];
    }
    setUnreachableConfirmed({});
  }, []);

  const retryMachine = useCallback(
    (deviceId: number) => {
      const device = devices.find((d) => d.id === deviceId);
      if (!device) return;
      clearUnreachable(device.fingerprint);
      setMachineState((prev) => ({
        ...prev,
        [device.fingerprint]: "connecting",
      }));
      setMachineNonce((prev) => ({
        ...prev,
        [device.fingerprint]: (prev[device.fingerprint] ?? 0) + 1,
      }));
    },
    [devices, clearUnreachable],
  );

  /**
  /** 离线机器在自己的组头显示最后在线时间。 */
  const machineNotes = useMemo(() => {
    const notes: Record<number, { lastSeenAt?: number }> = {};
    for (const device of devices) {
      if (device.kind !== "agentred" && device.kind !== "desktop") continue;
      if (!device.last_seen_at) continue;
      notes[device.id] = {
        // 在线的机器不摆「最后在线」：它此刻就在线，那个数说的是另一件事。
        ...(device.online ? {} : { lastSeenAt: device.last_seen_at }),
      };
    }
    return notes;
  }, [devices]);

  /* 机器轴上对**每台在线机器**各连一条中继：只有机器自己答得出「它上面
     有什么」。离开这个轴（或离开页面）时它们一并卸载、连接随之关闭。 */
  const resolvers = onlineMachines.map((device) => (
    <MachineSessionResolver
      key={`${device.fingerprint}:${machineNonce[device.fingerprint] ?? 0}`}
      fingerprint={device.fingerprint}
      keyword={keyword}
      filter={filter}
      onResolved={onResolved}
      onState={onState}
      onLoader={onLoader}
    />
  ));

  return {
    devicesByFp,
    machines,
    onlineMachines,
    machineStates,
    resolved,
    machineNotes,
    retryMachine,
    forgetResolved,
    loadMachinePage,
    resolvers,
  };
}

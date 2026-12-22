/**
 * `/automations` 的状态与取数编排（规格 2026-12-10-automation「网页端差异」）。
 *
 * 壳与编辑器都是共享包的（`AutomationPage` / `AutomationEditor`），这一层只做宿主那
 * 一段：五条读（列表 / 详情 / 运行记录 / 最近一次运行 / Webhook 地址）、七条写（建 /
 * 改 / 启停 / 删 / 立即运行 / 换地址 / 签名密钥），全都经会话与 CSRF 打 server 的
 * HTTP 端点（`lib/automations.ts`）。
 *
 * 与桌面端那份 `use-automations-page` 对齐的几条保证（那边过过评审，这里一条不少）：
 *
 * - **迟到的响应丢掉**：列表 / 运行记录 / Webhook 各有一个请求代号，切走之后回来的
 *   结果不许写状态；
 * - **后台刷新不覆盖未保存的编辑**，也不把已经显示出来的运行记录换成错误态；
 * - **删除清掉草稿**：删掉正在编辑的那条之后，详情区落到下一条（或空态），不会把已删
 *   定义的草稿留在屏幕上；
 * - **别处开始的运行会结束加载态**：用户正在等的那次加载被一次静默刷新顶掉时，静默
 *   那次接过结果责任（失败也要交失败态），否则运行记录会永远停在「加载中」；
 * - **别处删掉了正在编辑的那条**：告知用户，再切走，不静默丢编辑。
 *
 * 未保存的修改有两道闸：切条目 / 新建走共享的放弃确认框；离开这一页（点别的导航项、
 * 刷新、关标签页）由本层拦下——地址栏导航是 `<a href>`，在捕获阶段挡住它，确认之后
 * 才 `navigate`。
 */
import * as React from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { toast } from "sonner";

import type {
  AutomationDiscardConfirm,
  AutomationDraft,
  AutomationDryRunPort,
  AutomationExecDeviceView,
  AutomationFieldErrors,
  AutomationLoadError,
  AutomationLoadState,
  AutomationRunsState,
  AutomationRunView,
  AutomationTab,
  AutomationView,
  AutomationWebhookPort,
} from "@agentre-hub/agentre-ui";

import { useAccountChannel } from "@/hooks/use-account-channel";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import {
  AccountChannelDevicePresence,
  AccountChannelSyncVersion,
} from "@/lib/accountChannel";
import { ApiError } from "@/lib/api";
import {
  automationToDraft,
  automationToView,
  createAutomation,
  createEmptyDraft,
  deleteAutomation,
  draftToFields,
  draftToPreviewView,
  draftsEqual,
  execDeviceOptions,
  fetchAutomation,
  fetchAutomationLastRuns,
  fetchAutomations,
  fetchAutomationRuns,
  isRunInFlight,
  mapAutomationSaveError,
  openAutomationWebhook,
  requestAutomationRun,
  rotateAutomationWebhook,
  runToView,
  setAutomationWebhookSecret,
  toggleAutomation,
  updateAutomation,
  type AutomationItem,
  type AutomationLastRun,
  type AutomationRunReport,
  type AutomationWebhookInfo,
} from "@/lib/automations";
import type { SyncIdRegistry } from "@/lib/boardWire";
import { deviceRoster } from "@/lib/devices";
import { describeFailure } from "@/lib/describeFailure";
import { AUTOMATION_CODES } from "@/lib/errorCodes";
import { errorText } from "@/lib/errorText";

/** 运行记录页签一次读多少条：与 server 的保留条数一致。 */
const RUNS_LIMIT = 200;

/** 有未收尾的运行记录时，隔多久再读一次（规格「按运行状态轮询」）。 */
const RUN_POLL_MS = 5_000;

/**
 * 刚把一次运行交给在线的执行设备之后，盯运行记录的时长。
 *
 * 运行记录是追加型日志、不走同步，server 也不会为它发账号信号：只靠「已经有未收尾
 * 的记录才轮询」的话，这次运行要等用户自己刷新才看得见。所以发出去之后盯一阵，
 * 新记录一出现就交给上面那条「未收尾」的轮询（或者就此停下）。
 */
const RUN_WATCH_MS = 2 * 60 * 1000;

/** 「下次」的时钟多久走一格；它只显示到分钟。 */
const CLOCK_TICK_MS = 30_000;

interface RunWatch {
  automationId: string;
  /** 这次请求发出的时刻：不早于它的记录才算「新的那一条」。 */
  since: number;
  until: number;
}

/** 等确认的「离开」：切条目、新建、或者离开这一页。 */
type PendingLeave =
  | { kind: "select"; id: string }
  | { kind: "create" }
  | { kind: "list" }
  | { kind: "route"; href: string };

interface WebhookState {
  status: "loading" | "ready" | "failed";
  url?: string;
  hasSecret?: boolean;
  error?: AutomationLoadError | null;
  busy?: boolean;
}

export interface UseAutomationsPageOptions {
  /** 账号的 Agent 名单：列表 / 头部那个头像与默认 Agent 从这里来。 */
  agents: readonly {
    sync_id: string;
    name: string;
    avatar_color?: string;
    avatar_icon?: string;
  }[];
  /** 本页这一次生命周期里的代号册（共享件按数字认项目 / Agent / 引擎配置）。 */
  ids: SyncIdRegistry;
  /**
   * 首屏是否自动选中第一条。桌面端要（左栏 + 详情同屏），窄屏不要——那一屏先给列表，
   * 点一行才进详情（`/org`、`/devices` 同一套）。
   */
  autoSelect?: boolean;
}

export function useAutomationsPage({
  agents,
  ids,
  autoSelect = true,
}: UseAutomationsPageOptions) {
  const { t } = useTranslation();
  const navigate = useNavigate();

  const [items, setItems] = React.useState<AutomationItem[]>([]);
  const [lastRuns, setLastRuns] = React.useState<
    Map<string, AutomationLastRun>
  >(() => new Map());
  const [loadState, setLoadState] =
    React.useState<AutomationLoadState>("loading");
  const [loadError, setLoadError] = React.useState<AutomationLoadError | null>(
    null,
  );
  const [loadAttempt, setLoadAttempt] = React.useState(0);
  const [execDevices, setExecDevices] = React.useState<
    AutomationExecDeviceView[] | null
  >(null);
  const [deviceLoadFailed, setDeviceLoadFailed] = React.useState(false);

  const [selectedId, setSelectedId] = React.useState<string | null>(null);
  const [creating, setCreating] = React.useState(false);
  const [draft, setDraft] = React.useState<AutomationDraft | null>(null);
  /**
   * 草稿起步时的那一份快照：脏态与「这次改了哪些键」都拿它比。
   *
   * **它不跟着列表走**：后台刷新带来的是服务端的新状态（可能是别人改的），拿它当
   * 基线就会把别人改的字段算成「我改的」，保存时再把旧值写回去。只有草稿没动过
   * （或被显式要求同步）时才跟着换。
   */
  const [baselineDraft, setBaselineDraft] =
    React.useState<AutomationDraft | null>(null);
  const [fieldErrors, setFieldErrors] = React.useState<AutomationFieldErrors>(
    {},
  );
  const [tab, setTab] = React.useState<AutomationTab>("settings");
  const [query, setQuery] = React.useState("");
  const [pendingLeave, setPendingLeave] = React.useState<PendingLeave | null>(
    null,
  );

  const [saving, setSaving] = React.useState(false);
  const savingRef = React.useRef(false);
  const [busy, setBusy] = React.useState(false);
  const [running, setRunning] = React.useState(false);
  const [runWatch, setRunWatch] = React.useState<RunWatch | null>(null);

  const [runsStatus, setRunsStatus] =
    React.useState<AutomationLoadState>("ready");
  const [runsItems, setRunsItems] = React.useState<AutomationRunView[]>([]);
  const [runsRawById, setRunsRawById] = React.useState<
    Map<string, AutomationRunReport>
  >(() => new Map());
  const [runsError, setRunsError] = React.useState<AutomationLoadError | null>(
    null,
  );

  const [webhookState, setWebhookState] = React.useState<WebhookState>({
    status: "loading",
  });

  const selectedIdRef = React.useRef<string | null>(null);
  const selectedNameRef = React.useRef("");
  const creatingRef = React.useRef(false);
  const dirtyRef = React.useRef(false);
  /** 本页刚删掉的标识：刷新时它「消失了」是预期内的，不该当成别处删除。 */
  const locallyDeletedRef = React.useRef<Set<string>>(new Set());
  const listReqRef = React.useRef(0);
  // 已经落屏的那一期列表代号：更新的响应先到之后，迟到的旧响应（包括首屏那次）不能把它盖回去。
  const listAppliedRef = React.useRef(0);
  // 首屏还没进过 ready：首屏请求与接管它的后台刷新谁先成功，谁负责把首屏收尾。
  const initialPendingRef = React.useRef(true);
  const initialReqRef = React.useRef(0);
  const lastRunsReqRef = React.useRef(0);
  const runsReqRef = React.useRef(0);
  // 数着「用户正等着结果」的运行记录加载：静默刷新顶掉这样一次加载时，它接过那次
  // 加载的结果责任，失败时也必须交出失败态（见 loadRuns）。
  const runsEagerRef = React.useRef(0);
  const webhookReqRef = React.useRef(0);

  const selectedItem = React.useMemo(
    () => items.find((item) => item.sync_id === selectedId) ?? null,
    [items, selectedId],
  );

  const baseline = baselineDraft;

  const dirty =
    draft !== null && baseline !== null && !draftsEqual(draft, baseline);

  const agentBySyncId = React.useMemo(() => {
    const map = new Map<
      string,
      { name: string; color?: string; iconKey?: string }
    >();
    for (const agent of agents) {
      map.set(agent.sync_id, {
        name: agent.name,
        color: agent.avatar_color,
        iconKey: agent.avatar_icon,
      });
    }
    return map;
  }, [agents]);

  const selectedDisplayName = selectedItem?.name || draft?.name || "";
  React.useEffect(() => {
    selectedIdRef.current = selectedId;
    selectedNameRef.current = selectedDisplayName;
    creatingRef.current = creating;
    dirtyRef.current = dirty;
  }, [creating, dirty, selectedDisplayName, selectedId]);

  /**
   * 读失败 → 共享提示件要的那一句。
   *
   * **只给分类过的那句话**：原文（错误类名、码、cause 链）不上屏，与看板 / 总览同一
   * 条规矩（`describeFailure` 的 diagnostic 只进「复制诊断信息」）。
   */
  const failureOf = React.useCallback(
    (cause: unknown, what: string): AutomationLoadError => {
      const failure = describeFailure(cause, { t, what });
      return {
        // 标题已经说了「没读到」；认不出原因时不拿同一句话再说一遍。
        message: failure.category === "unknown" ? "" : failure.message,
        detail: failure.diagnostic,
      };
    },
    [t],
  );

  const loadDevices = React.useCallback(async () => {
    try {
      const list = await deviceRoster.get();
      setExecDevices(execDeviceOptions(list));
      setDeviceLoadFailed(false);
    } catch {
      // 读不到**保留上一次那份**（第一次就失败时仍是 null）：换成空数组等于谎报
      // 「这个账号没有桌面端」，而下拉会因此被禁用且一个字都不说。
      setDeviceLoadFailed(true);
    }
  }, []);

  const refreshLastRuns = React.useCallback(async () => {
    const req = ++lastRunsReqRef.current;
    try {
      const list = await fetchAutomationLastRuns();
      if (req !== lastRunsReqRef.current) return;
      setLastRuns(
        new Map(list.map((run) => [run.automation_sync_id, run] as const)),
      );
    } catch {
      // 「最近一次运行」是锦上添花：读不到就不着色，不打扰用户。
    }
  }, []);

  const loadRuns = React.useCallback(
    async (
      automationId: string,
      opts?: { silent?: boolean },
    ): Promise<AutomationRunView[] | null> => {
      const req = ++runsReqRef.current;
      const ownsResult = !opts?.silent || runsEagerRef.current > 0;
      if (ownsResult) runsEagerRef.current += 1;
      if (!opts?.silent) {
        setRunsStatus("loading");
        setRunsError(null);
      }
      const stale = () =>
        req !== runsReqRef.current ||
        selectedIdRef.current !== automationId ||
        creatingRef.current;
      try {
        const list = await fetchAutomationRuns(automationId, RUNS_LIMIT);
        if (stale()) return null;
        const raw = new Map<string, AutomationRunReport>();
        const views = list.map((run) => {
          raw.set(run.run_uid, run);
          return runToView(run);
        });
        setRunsRawById(raw);
        setRunsItems(views);
        setRunsError(null);
        setRunsStatus("ready");
        return views;
      } catch (err) {
        if (stale()) return null;
        // 静默后台刷新失败不覆盖屏幕上已有的运行记录，只有用户主动等待的加载（或
        // 接过它结果责任的那次静默刷新）才进入错误态。
        if (!ownsResult) return null;
        setRunsError(failureOf(err, t("automation.runsFailedWhat")));
        setRunsStatus("failed");
        return null;
      } finally {
        if (ownsResult) runsEagerRef.current -= 1;
      }
    },
    [failureOf, t],
  );

  const loadWebhook = React.useCallback(
    async (automationId: string) => {
      const req = ++webhookReqRef.current;
      setWebhookState({ status: "loading" });
      const stale = () =>
        req !== webhookReqRef.current ||
        selectedIdRef.current !== automationId ||
        creatingRef.current;
      try {
        const hook = await openAutomationWebhook(automationId);
        if (stale()) return;
        setWebhookState({
          status: "ready",
          url: hook.url,
          hasSecret: Boolean(hook.has_secret),
        });
      } catch (err) {
        if (stale()) return;
        setWebhookState({
          status: "failed",
          error: { message: webhookErrorText(err, t) },
        });
      }
    },
    [t],
  );

  const clearSelection = React.useCallback(() => {
    selectedIdRef.current = null;
    selectedNameRef.current = "";
    creatingRef.current = false;
    dirtyRef.current = false;
    runsReqRef.current += 1;
    webhookReqRef.current += 1;
    setCreating(false);
    setSelectedId(null);
    setDraft(null);
    setBaselineDraft(null);
    setRunWatch(null);
    setFieldErrors({});
    setPendingLeave(null);
    setRunsItems([]);
    setRunsRawById(new Map());
    setRunsError(null);
    setRunsStatus("ready");
  }, []);

  /** 切到某一条：草稿从它重新起步（基线 = 同一份快照），运行记录重读。 */
  const enterSelect = React.useCallback(
    (item: AutomationItem) => {
      const next = automationToDraft(item, ids);
      selectedIdRef.current = item.sync_id;
      selectedNameRef.current = item.name;
      creatingRef.current = false;
      dirtyRef.current = false;
      setCreating(false);
      setSelectedId(item.sync_id);
      setDraft(next);
      setBaselineDraft(next);
      setRunWatch(null);
      setFieldErrors({});
      void loadRuns(item.sync_id);
      if (item.webhook_enabled) void loadWebhook(item.sync_id);
      else {
        webhookReqRef.current += 1;
        setWebhookState({ status: "loading" });
      }
      // 上一次没读到（或还没读过）执行设备：编辑器再次打开时补一次。
      if (execDevices === null || deviceLoadFailed) void loadDevices();
    },
    [deviceLoadFailed, execDevices, ids, loadDevices, loadRuns, loadWebhook],
  );

  const enterCreate = React.useCallback(() => {
    const fresh = createEmptyDraft({
      defaultAgentId: agents[0] ? ids.idOf(agents[0].sync_id) : null,
      defaultProjectId: null,
      defaultExecDeviceFingerprint:
        execDevices?.find((device) => device.isCurrent)?.fingerprint ??
        execDevices?.[0]?.fingerprint ??
        "",
    });
    setBaselineDraft(fresh);
    selectedIdRef.current = null;
    selectedNameRef.current = "";
    creatingRef.current = true;
    dirtyRef.current = false;
    runsReqRef.current += 1;
    webhookReqRef.current += 1;
    setCreating(true);
    setSelectedId(null);
    setDraft(fresh);
    setRunWatch(null);
    setFieldErrors({});
    setPendingLeave(null);
    setTab("settings");
    setRunsItems([]);
    setRunsRawById(new Map());
    setRunsError(null);
    setRunsStatus("ready");
    if (execDevices === null || deviceLoadFailed) void loadDevices();
  }, [agents, deviceLoadFailed, execDevices, ids, loadDevices]);

  /**
   * 静默重读列表（信号、操作之后共用），绝不覆盖正在编辑的未保存草稿。
   *
   * `preferId` 是「这次操作之后应该选中谁」：保存之后是刚保存的那条，删除之后是 null
   * （落到第一条）。它只在**当前选中已经不在**或显式要求时才换草稿。
   */
  const refreshList = React.useCallback(
    async (opts?: { preferId?: string | null; forceSyncDraft?: boolean }) => {
      const req = ++listReqRef.current;
      try {
        const list = await fetchAutomations();
        if (req !== listReqRef.current) return null;
        if (req < listAppliedRef.current) return null;
        listAppliedRef.current = req;
        setItems(list);
        if (initialPendingRef.current) {
          // 首屏列表还没回来（或失败了）时这次刷新先到了：由它把首屏收尾，
          // 否则首屏请求被自己顶掉后就永远停在加载态。
          initialPendingRef.current = false;
          setLoadError(null);
          setLoadState("ready");
          void loadDevices();
          void refreshLastRuns();
        }

        if (opts?.preferId !== undefined) {
          const target =
            opts.preferId !== null
              ? (list.find((item) => item.sync_id === opts.preferId) ??
                (autoSelect ? (list[0] ?? null) : null))
              : autoSelect
                ? (list[0] ?? null)
                : null;
          if (target) {
            // 目标就是当前选中、且有未保存编辑：保住草稿（保存与删除之外的写操作
            // 不该顺手把用户正在写的东西刷掉）。
            const sameSelection = selectedIdRef.current === target.sync_id;
            if (!(sameSelection && dirtyRef.current && !opts.forceSyncDraft)) {
              enterSelect(target);
            }
          } else if (opts.preferId === null) clearSelection();
          // 刚保存的那条还不在列表里（列表读到了写入之前的那一版）：保住当前草稿，
          // 下一次刷新就带上它了。别把刚建好的东西从屏幕上抹掉。
          return list;
        }

        // 正在新建未保存草稿时不动当前编辑态。
        if (creatingRef.current) return list;

        const currentId = selectedIdRef.current;
        const current =
          currentId !== null
            ? (list.find((item) => item.sync_id === currentId) ?? null)
            : null;
        if (current) {
          // 选中项仍在且有未保存编辑时不动草稿，避免覆盖用户输入。
          if (dirtyRef.current && !opts?.forceSyncDraft) return list;
          // 草稿没动过：跟着服务端走，基线一起换（这两份永远是同一个快照）。
          const next = automationToDraft(current, ids);
          setDraft(next);
          setBaselineDraft(next);
          if (current.webhook_enabled) void loadWebhook(current.sync_id);
          return list;
        }

        // 选中项在本次刷新里消失了：若不是本页刚删的且带着未保存编辑，先告知再切走。
        if (
          currentId !== null &&
          dirtyRef.current &&
          !locallyDeletedRef.current.has(currentId)
        ) {
          const name = selectedNameRef.current.trim();
          toast.info(
            name
              ? t("automation.toast.deletedElsewhere", { name })
              : t("automation.toast.deletedElsewhereUnknown"),
          );
        }
        if (currentId !== null) locallyDeletedRef.current.delete(currentId);
        if (list[0] && autoSelect) enterSelect(list[0]);
        else clearSelection();
        return list;
      } catch {
        return null;
      }
    },
    [
      autoSelect,
      clearSelection,
      enterSelect,
      ids,
      loadDevices,
      loadWebhook,
      refreshLastRuns,
      t,
    ],
  );

  // 首次加载（以及失败之后点重试）。
  useAliveEffect(
    (alive) => {
      const req = ++listReqRef.current;
      const attempt = ++initialReqRef.current;
      const lastReq = ++lastRunsReqRef.current;
      void (async () => {
        try {
          const [list, last] = await Promise.all([
            fetchAutomations(),
            fetchAutomationLastRuns().catch(() => [] as AutomationLastRun[]),
          ]);
          if (!alive() || attempt !== initialReqRef.current) return;
          // 等待期间已有更新的列表响应落屏（例如账号信号触发的刷新）：旧的首屏
          // 不能把它盖回去，只补完首屏还没做完的收尾。
          const superseded = listAppliedRef.current >= req;
          if (!superseded) {
            listAppliedRef.current = req;
            setItems(list);
          }
          if (lastReq === lastRunsReqRef.current) {
            setLastRuns(
              new Map(
                last.map((run) => [run.automation_sync_id, run] as const),
              ),
            );
          }
          if (superseded) {
            if (initialPendingRef.current) {
              initialPendingRef.current = false;
              setLoadError(null);
              setLoadState("ready");
              void loadDevices();
            }
            return;
          }
          // 用户在这份名单回来之前就点了「新建」：别拿刚读到的那条覆盖他的草稿，
          // 也别把他的新建态关掉（窄屏上点「＋」之后会看起来什么都没发生）。
          if (creatingRef.current) {
            initialPendingRef.current = false;
            setLoadState("ready");
            return;
          }
          const keep =
            selectedIdRef.current !== null
              ? (list.find((item) => item.sync_id === selectedIdRef.current) ??
                null)
              : null;
          const target = keep ?? (autoSelect ? (list[0] ?? null) : null);
          if (target) enterSelect(target);
          else clearSelection();
          initialPendingRef.current = false;
          setLoadState("ready");
          void loadDevices();
        } catch (err) {
          if (!alive() || attempt !== initialReqRef.current) return;
          // 更新的刷新已经把列表落屏：首屏这次失败不能把页面按成失败态。
          if (listAppliedRef.current > req) return;
          setLoadError(failureOf(err, t("automation.loadFailedWhat")));
          setLoadState("failed");
        }
      })();
    },
    [autoSelect, loadAttempt],
  );

  const retryLoad = React.useCallback(() => {
    setLoadState("loading");
    setLoadError(null);
    setLoadAttempt((attempt) => attempt + 1);
  }, []);

  // 选中项开着 Webhook 时读地址与「设没设签名密钥」：跟着选中与保存一起发生
  // （见 enterSelect / refreshList / save），不在 effect 里补一次——那样每次渲染都要
  // 先多走一轮，也说不清「用户刚切走的那条回来的地址」该不该画。
  const selectedWebhookEnabled = Boolean(selectedItem?.webhook_enabled);

  // 账号通道说「工作区变了」就静默重读；设备上下线只重读执行设备那一栏。
  const refreshFromSignal = React.useCallback(() => {
    void refreshList();
    void refreshLastRuns();
    if (selectedIdRef.current !== null && !creatingRef.current) {
      void loadRuns(selectedIdRef.current, { silent: true });
    }
  }, [loadRuns, refreshLastRuns, refreshList]);
  useAccountChannel([AccountChannelSyncVersion], refreshFromSignal);
  useAccountChannel([AccountChannelDevicePresence], () => {
    void loadDevices();
  });

  // 有未收尾的运行记录时才轮询：记录一收尾就停，不在空转上花请求。
  const hasUnfinishedRun =
    runsItems.some((run) => isRunInFlight(run.status)) ||
    (selectedItem?.sync_id !== undefined &&
      isRunInFlight(lastRuns.get(selectedItem.sync_id)?.status ?? ""));
  useAliveEffect(
    (alive) => {
      if (!hasUnfinishedRun || selectedIdRef.current === null) return;
      const timer = window.setInterval(() => {
        const current = selectedIdRef.current;
        if (current === null) return;
        if (!alive()) return;
        void loadRuns(current, { silent: true });
        void refreshLastRuns();
      }, RUN_POLL_MS);
      return () => window.clearInterval(timer);
    },
    [hasUnfinishedRun, refreshLastRuns, loadRuns],
  );

  /*
    刚交给在线执行设备的那一次运行：盯到新记录出现（或两分钟到点）为止。
    切条目 / 新建 / 回列表都会把它清掉，卸载时 effect 自己收摊。
  */
  useAliveEffect(
    (alive) => {
      const watch = runWatch;
      if (!watch) return;
      if (selectedIdRef.current !== watch.automationId) return;
      const timer = window.setInterval(() => {
        if (!alive()) return;
        if (Date.now() >= watch.until) {
          setRunWatch(null);
          return;
        }
        void (async () => {
          const views = await loadRuns(watch.automationId, { silent: true });
          void refreshLastRuns();
          if (views?.some((run) => run.firedAt >= watch.since)) {
            // 新的那一条到了：接下来交给「未收尾」的轮询（若它还在跑）。
            setRunWatch(null);
          }
        })();
      }, RUN_POLL_MS);
      return () => window.clearInterval(timer);
    },
    [runWatch, loadRuns, refreshLastRuns],
  );

  /*
    回到前台：静默重读运行记录与「最近一次运行」。别的时候这条连接可能在后台被
    浏览器掐过，回来时手上那份可能已经旧了几分钟（`use-me` / `use-update-available`
    同一套判据：看 `document.visibilityState`，不看窗口焦点）。
  */
  useAliveEffect(
    (alive) => {
      const onVisibility = () => {
        if (document.visibilityState === "hidden") return;
        if (!alive()) return;
        void refreshLastRuns();
        const current = selectedIdRef.current;
        if (current !== null && !creatingRef.current) {
          void loadRuns(current, { silent: true });
        }
      };
      document.addEventListener("visibilitychange", onVisibility);
      return () =>
        document.removeEventListener("visibilitychange", onVisibility);
    },
    [loadRuns, refreshLastRuns],
  );

  const performLeave = React.useCallback(
    (target: PendingLeave) => {
      if (target.kind === "route") {
        navigate(target.href);
        return;
      }
      if (target.kind === "list") {
        clearSelection();
        return;
      }
      if (target.kind === "create") {
        enterCreate();
        return;
      }
      const item = items.find((candidate) => candidate.sync_id === target.id);
      if (item) enterSelect(item);
    },
    [clearSelection, enterCreate, enterSelect, items, navigate],
  );

  const handleSelect = React.useCallback(
    (id: string) => {
      if (!creating && id === selectedId) return;
      if (dirty) {
        setPendingLeave({ kind: "select", id });
        return;
      }
      const item = items.find((candidate) => candidate.sync_id === id);
      if (item) enterSelect(item);
    },
    [creating, dirty, enterSelect, items, selectedId],
  );

  const handleCreate = React.useCallback(() => {
    if (creating && !dirty) return;
    if (dirty) setPendingLeave({ kind: "create" });
    else enterCreate();
  }, [creating, dirty, enterCreate]);

  /** 切到运行记录页签：重读一次，不靠上一轮留下的那一份。 */
  const handleTabChange = React.useCallback(
    (next: AutomationTab) => {
      setTab(next);
      const current = selectedIdRef.current;
      if (next === "runs" && current !== null && !creatingRef.current) {
        void loadRuns(current);
      }
    },
    [loadRuns],
  );

  /** 窄屏从详情回列表：有未保存修改时先问（与切条目同一道确认）。 */
  const handleBack = React.useCallback(() => {
    if (dirty) {
      setPendingLeave({ kind: "list" });
      return;
    }
    clearSelection();
  }, [clearSelection, dirty]);

  const handleDraftChange = React.useCallback((next: AutomationDraft) => {
    setDraft(next);
    setFieldErrors({});
  }, []);

  /*
    离开这一页的两道闸。地址栏导航（侧栏、抽屉、返回）是 `<a href>`，在捕获阶段挡住
    它，确认之后才 navigate；刷新与关标签页只能问浏览器（beforeunload）。
  */
  React.useEffect(() => {
    if (!dirty) return;
    const onBeforeUnload = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      // 老浏览器只认 returnValue；新浏览器忽略它，但保留它才不会有控制台警告。
      event.returnValue = "";
    };
    const onClick = (event: MouseEvent) => {
      if (
        event.defaultPrevented ||
        event.button !== 0 ||
        event.metaKey ||
        event.ctrlKey ||
        event.shiftKey ||
        event.altKey
      ) {
        return;
      }
      const anchor = (event.target as Element | null)?.closest?.("a[href]");
      if (!(anchor instanceof HTMLAnchorElement)) return;
      if (anchor.target && anchor.target !== "_self") return;
      const href = anchor.getAttribute("href") ?? "";
      if (!href.startsWith("/") || href.startsWith("/automations")) return;
      event.preventDefault();
      event.stopPropagation();
      setPendingLeave({ kind: "route", href });
    };
    window.addEventListener("beforeunload", onBeforeUnload);
    document.addEventListener("click", onClick, true);
    return () => {
      window.removeEventListener("beforeunload", onBeforeUnload);
      document.removeEventListener("click", onClick, true);
    };
  }, [dirty]);

  /**
   * 保存草稿，成功时交回落库后的同步标识。
   *
   * 写成功与「读得回来」是两件事：写响应只有一个同步标识，读回完整定义那一步失败
   * **不能**报成保存失败（用户再点一次会撞上「名称已被占用」）。所以写一成功就退出
   * 新建态、选中它；读不回来就留着刚写下去的草稿当基线，再去刷列表——列表也刷不到
   * 时才说一句「已保存，但没能刷新」。
   */
  const save = React.useCallback(async (): Promise<string | null> => {
    if (!draft || savingRef.current) return null;
    savingRef.current = true;
    setSaving(true);
    setFieldErrors({});
    try {
      const fields = draftToFields(draft, creating ? null : baseline, ids);
      let syncId: string;
      if (creating || selectedId === null) {
        // 网页端新建出来的是**启用**的：服务端缺省是停用，与桌面端不一致。
        const written = await createAutomation({ ...fields, enabled: true });
        syncId = written.sync_id;
        toast.success(t("automation.toast.created", { name: draft.name }));
      } else {
        await updateAutomation(selectedId, fields);
        syncId = selectedId;
        toast.success(t("automation.toast.updated", { name: draft.name }));
      }

      // 到这儿写已经成功了。先退出新建态、选中它——后面哪一步失败都不再是「没保存」。
      selectedIdRef.current = syncId;
      creatingRef.current = false;
      dirtyRef.current = false;
      setCreating(false);
      setSelectedId(syncId);

      let saved: AutomationItem | null = null;
      try {
        saved = await fetchAutomation(syncId);
      } catch {
        saved = null;
      }

      if (saved) {
        const next = automationToDraft(saved, ids);
        selectedNameRef.current = saved.name;
        setDraft(next);
        setBaselineDraft(next);
        setItems((prev) =>
          prev.some((item) => item.sync_id === saved!.sync_id)
            ? prev.map((item) =>
                item.sync_id === saved!.sync_id ? saved! : item,
              )
            : [saved!, ...prev],
        );
        void loadRuns(saved.sync_id);
        if (saved.webhook_enabled) void loadWebhook(saved.sync_id);
        else {
          webhookReqRef.current += 1;
          setWebhookState({ status: "loading" });
        }
      } else {
        // 草稿原样留着（它就是刚写下去的那一份），基线跟它对齐：不再显示「未保存」。
        setBaselineDraft(draft);
      }

      const refreshed = await refreshList({
        preferId: syncId,
        forceSyncDraft: true,
      });
      if (
        saved &&
        refreshed &&
        !refreshed.some((item) => item.sync_id === saved!.sync_id)
      ) {
        // 列表读到了写入之前的那一版（刚建的那条还不在里面）：把它补回去，别让刚
        // 保存好的东西从屏幕上消失。下一次刷新就带上它了。
        setItems([saved, ...refreshed]);
      }
      if (!refreshed) {
        toast.warning(t("automation.toast.savedButNotRefreshed"));
      }
      void refreshLastRuns();
      return syncId;
    } catch (err) {
      setFieldErrors(mapAutomationSaveError(err));
      setTab("settings");
      return null;
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  }, [
    baseline,
    creating,
    draft,
    ids,
    loadRuns,
    loadWebhook,
    refreshLastRuns,
    refreshList,
    selectedId,
    t,
  ]);

  const handleRunNow = React.useCallback(async () => {
    setRunning(true);
    try {
      // 有未保存修改时「保存并运行」：先落库，运行的是刚保存的那一份。选中的那条
      // 可能还不在列表里（写成功、列表没刷到），所以这里只认同步标识。
      let targetId = selectedId;
      if (dirty || creating) {
        const savedId = await save();
        if (!savedId) return;
        targetId = savedId;
      }
      if (targetId === null) return;
      const requestedAt = Date.now();
      try {
        const result = await requestAutomationRun(targetId);
        const device = result.device?.name || t("automation.unknownDevice");
        if (result.device?.online) {
          toast.success(t("automation.toast.runSent", { device }));
          // 运行记录是追加型日志、不走同步：盯一阵，新的那一条出现就交给「未收尾」
          // 的轮询（或者就此停下）。设备离线时没有东西可等。since 取在发请求之前，
          // 避免执行设备在 HTTP 往返途中就已经开跑、fired_at 略早于收到响应的时刻。
          setRunWatch({
            automationId: targetId,
            since: requestedAt,
            until: requestedAt + RUN_WATCH_MS,
          });
        } else {
          toast.info(t("automation.toast.runOffline"));
        }
      } catch (err) {
        if (
          err instanceof ApiError &&
          err.code === AUTOMATION_CODES.AutomationInboxFull
        ) {
          toast.error(t("automation.toast.inboxFull"));
        } else {
          toast.error(t("automation.toast.runFailed"));
        }
        return;
      }
      // 立刻重读列表与运行记录：运行记录多半还是「排队中」，轮询会把它跟到底。
      void refreshList();
      void refreshLastRuns();
      void loadRuns(targetId, { silent: true });
    } finally {
      setRunning(false);
    }
  }, [
    creating,
    dirty,
    loadRuns,
    refreshLastRuns,
    refreshList,
    save,
    selectedId,
    t,
  ]);

  const handleToggle = React.useCallback(
    async (id: string, nextEnabled: boolean) => {
      setBusy(true);
      try {
        await toggleAutomation(id, nextEnabled);
        toast.success(
          nextEnabled
            ? t("automation.toast.enabled")
            : t("automation.toast.disabled"),
        );
        await refreshList();
      } catch {
        toast.error(t("automation.toast.toggleFailed"));
      } finally {
        setBusy(false);
      }
    },
    [refreshList, t],
  );

  const handleDelete = React.useCallback(
    async (id: string) => {
      const target = items.find((item) => item.sync_id === id);
      const wasSelected = selectedIdRef.current === id;
      setBusy(true);
      locallyDeletedRef.current.add(id);
      try {
        await deleteAutomation(id);
      } catch {
        locallyDeletedRef.current.delete(id);
        toast.error(t("automation.toast.deleteFailed"));
        setBusy(false);
        return;
      }
      toast.success(
        t("automation.toast.deleted", { name: target?.name ?? "" }),
      );
      // 先同步清掉已删项与脏态，避免并发的那次刷新抢先把已删自动化的未保存草稿与
      // 选中态留下来。
      setItems((prev) => prev.filter((item) => item.sync_id !== id));
      if (wasSelected) clearSelection();
      await refreshList({
        preferId: wasSelected ? null : selectedIdRef.current,
      });
      locallyDeletedRef.current.delete(id);
      setBusy(false);
    },
    [clearSelection, items, refreshList, t],
  );

  const handleOpenSession = React.useCallback(
    (run: AutomationRunView) => {
      const raw = runsRawById.get(run.id);
      const conversationId = raw?.conversation_id ?? "";
      if (!conversationId) return;
      // 与侧栏打开会话同一条地址：会话本身由对话页解析，设备离线 / 已移除那些
      // 情况它自己会说（`ResolvedSessionDetail`）。
      navigate(`/chat/${conversationId}`);
    },
    [navigate, runsRawById],
  );

  const writeWebhook = React.useCallback(
    async (
      automationId: string,
      request: () => Promise<AutomationWebhookInfo>,
      successText: string,
      failureText: string,
    ) => {
      const req = ++webhookReqRef.current;
      setWebhookState((prev) => ({ ...prev, busy: true }));
      const stale = () =>
        req !== webhookReqRef.current ||
        selectedIdRef.current !== automationId ||
        creatingRef.current;
      try {
        const hook = await request();
        if (stale()) return;
        setWebhookState({
          status: "ready",
          url: hook.url,
          hasSecret: Boolean(hook.has_secret),
        });
        toast.success(successText);
      } catch {
        if (stale()) return;
        setWebhookState((prev) => ({ ...prev, busy: false }));
        toast.error(failureText);
      }
    },
    [],
  );

  const handleRegenerateWebhook = React.useCallback(async () => {
    if (selectedId === null) return;
    await writeWebhook(
      selectedId,
      () => rotateAutomationWebhook(selectedId),
      t("automation.toast.webhookRotated"),
      t("automation.toast.webhookRotateFailed"),
    );
  }, [selectedId, t, writeWebhook]);

  const handleSetWebhookSecret = React.useCallback(
    async (secret: string) => {
      if (selectedId === null) return;
      await writeWebhook(
        selectedId,
        () => setAutomationWebhookSecret(selectedId, secret),
        secret
          ? t("automation.toast.webhookSecretSaved")
          : t("automation.toast.webhookSecretCleared"),
        t("automation.toast.webhookSecretFailed"),
      );
    },
    [selectedId, t, writeWebhook],
  );

  const webhookPort = React.useMemo<AutomationWebhookPort>(() => {
    // 地址只在**已保存**的定义开着 Webhook 时存在：草稿里刚打开的那一下先提示保存。
    if (creating || selectedId === null || !selectedWebhookEnabled) {
      return { status: "unsaved" };
    }
    return {
      status: webhookState.status,
      url: webhookState.url,
      hasSecret: webhookState.hasSecret,
      error: webhookState.error,
      busy: webhookState.busy,
      onRetry: () => {
        if (selectedId !== null) void loadWebhook(selectedId);
      },
      onRegenerate: handleRegenerateWebhook,
      onSetSecret: handleSetWebhookSecret,
      onClearSecret: () => handleSetWebhookSecret(""),
    };
  }, [
    creating,
    handleRegenerateWebhook,
    handleSetWebhookSecret,
    loadWebhook,
    selectedId,
    selectedWebhookEnabled,
    webhookState,
  ]);

  const dryRunPort = React.useMemo<AutomationDryRunPort>(
    () => ({
      // 网页端没有执行设备上的脚本执行器：试运行只在执行设备上成立。
      available: false,
      unavailableReason: t("automation.dryRun.executionDeviceOnly"),
      onRun: () => {},
    }),
    [t],
  );

  // 「下次」过了点就得换成再下一次：每半分钟走一格。
  const [now, setNow] = React.useState(() => Date.now());
  React.useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), CLOCK_TICK_MS);
    return () => window.clearInterval(timer);
  }, []);

  const automationViews = React.useMemo<AutomationView[]>(
    () =>
      items.map((item) =>
        automationToView(item, {
          ids,
          agentBySyncId,
          lastRun: lastRuns.get(item.sync_id) ?? null,
          execDevices,
          now,
        }),
      ),
    [agentBySyncId, execDevices, ids, items, lastRuns, now],
  );

  const activeAutomation = React.useMemo<AutomationView | null>(() => {
    if (!draft) return null;
    // 新建草稿，或者「刚写成功、列表还没刷到」的那一条：都按草稿画，别退回空态。
    const unlisted =
      selectedId !== null && !items.some((item) => item.sync_id === selectedId);
    if (!creating && !unlisted) return null;
    return draftToPreviewView(draft, { ids, agentBySyncId, execDevices, now });
  }, [
    agentBySyncId,
    creating,
    draft,
    execDevices,
    ids,
    items,
    now,
    selectedId,
  ]);

  /**
   * 「立即运行」能不能按。
   *
   * 共享页按「这条在不在列表里」判（`persisted`），而网页端有一种列表还没刷到、
   * 但**已经在服务端**的状态（写成功、读回或列表失败）：那时按钮必须还能按，
   * 按下去跑的是那个同步标识。
   */
  const canRunNow =
    !saving &&
    !running &&
    !busy &&
    draft !== null &&
    draft.name.trim().length > 0;

  const runsState = React.useMemo<AutomationRunsState>(
    () => ({
      status: runsStatus,
      items: runsItems,
      error: runsError,
      onRetry:
        selectedId !== null ? () => void loadRuns(selectedId) : undefined,
    }),
    [loadRuns, runsError, runsItems, runsStatus, selectedId],
  );

  const confirmLeave = React.useCallback(() => {
    const next = pendingLeave;
    setPendingLeave(null);
    if (next) performLeave(next);
  }, [pendingLeave, performLeave]);
  const cancelLeave = React.useCallback(() => setPendingLeave(null), []);
  const discardConfirm = React.useMemo<AutomationDiscardConfirm | null>(() => {
    if (!pendingLeave) return null;
    return {
      open: true,
      name: draft?.name || undefined,
      // 放弃确认只在**对话框按下那一刻**跑（事件回调），不在渲染期：它要清掉选中、
      // 草稿与几个请求代号。react-hooks/refs 是传递分析，看不穿这层间接。
      // eslint-disable-next-line react-hooks/refs
      onConfirm: confirmLeave,
      onCancel: cancelLeave,
    };
  }, [cancelLeave, confirmLeave, draft?.name, pendingLeave]);

  return {
    loadState,
    loadError,
    retryLoad,
    automations: automationViews,
    selectedId,
    selectedItem,
    activeAutomation,
    draft,
    setDraft: handleDraftChange,
    fieldErrors,
    tab,
    setTab: handleTabChange,
    query,
    setQuery,
    dirty,
    saving,
    busy,
    running,
    creating,
    canRunNow,
    execDevices,
    deviceLoadFailed,
    runsState,
    webhookPort,
    dryRunPort,
    discardConfirm,
    now,
    /** 上面那道确认问的是「离开这一页」（点了站内链接），不是切条目或回列表。 */
    leavingPage: pendingLeave?.kind === "route",
    onCreate: handleCreate,
    onSelect: handleSelect,
    onBack: handleBack,
    onSave: () => void save(),
    onRunNow: () => void handleRunNow(),
    onToggle: (id: string, nextEnabled: boolean) =>
      void handleToggle(id, nextEnabled),
    onDelete: (id: string) => void handleDelete(id),
    onOpenSession: handleOpenSession,
  };
}

/**
 * Webhook 读 / 写失败的一句话。31701 是这个部署发不出地址（没配公网地址或没装加密
 * 密钥），换成当前语言的一句；其余用服务端那句话（它已按请求语言本地化）。
 */
function webhookErrorText(err: unknown, t: (key: string) => string): string {
  if (
    err instanceof ApiError &&
    err.code === AUTOMATION_CODES.AutomationWebhookUnavailable
  ) {
    return t("automation.webhookUnavailable");
  }
  return errorText(err);
}

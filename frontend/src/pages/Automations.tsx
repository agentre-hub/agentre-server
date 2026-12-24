/**
 * 网页控制台的 `/automations`（规格 2026-12-10-automation「界面」「网页端差异」）。
 *
 * 壳、左栏、头部、运行记录页签与设置编辑器**全部**是 `@agentre-hub/agentre-ui` 的
 * `AutomationPage` / `AutomationEditor`：与桌面端渲染同一份。这一页只做宿主那一段——
 * 把 HTTP 取数（`pages/automations/useAutomationsPage`）、账号里的 Agent / 项目 /
 * 引擎配置 / 设备 / 模型五颗 pill、以及 `/chat/:conversationId` 的会话打开接进去。
 *
 * 与桌面端的三处**功能**差别，都在这里说清楚：
 *
 * 1. 试运行不可用（脚本只在执行设备上跑）；
 * 2. 「立即运行」经 server 的收件箱转给执行设备，提示「已发送给 <设备名>」或
 *    「设备离线，上线后执行（24 小时内）」；
 * 3. 密钥环境变量的值不可见也不可编辑，只能改键与「是否密钥」。
 *
 * 窄屏沿用别页的做法：一屏只放一件东西——列表（共享左栏铺满）或详情，返回键回列表。
 */
import * as React from "react";
import { AlertCircle, ChevronLeft, Plus } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useLocation } from "react-router-dom";

import {
  AutomationEditor,
  AutomationPage,
  cn,
  useUiTranslation,
  type AutomationExecDeviceView,
  type BoardAgentOption,
  type ExecPillContext,
  type ModelTarget,
  type PermissionMode,
  type ScopeProjectNode,
} from "@agentre-hub/agentre-ui";

import AppShell from "@/components/AppShell";
import { MobileNavButton } from "@/components/console";
import {
  PhoneHeaderButton,
  PhonePageHeader,
} from "@/components/PhonePageHeader";
import { useIsMobile } from "@/components/use-is-mobile";
import { orderProjectTree } from "@/components/session/newconv/ProjectAgentPane";
import type { NewConvAgent } from "@/components/session/newconv/types";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { backDismissLayerOf, useBackDismiss } from "@/hooks/use-back-dismiss";
import { fetchAgents } from "@/lib/agents";
import {
  decodeModelTarget,
  draftNextRunAt,
  encodeModelTarget,
  interpreterOptions,
  isCronExpression,
} from "@/lib/automations";
import { createSyncIdRegistry } from "@/lib/boardWire";
import { useEngineCatalog } from "@/lib/engineCatalog";
import { fetchProjects, type ProjectNode } from "@/lib/projects";

import { boardModelBinding } from "./issues/boardModelBinding";
import { BoardDevicePill } from "./issues/DevicePill";
import { BoardEnginePill } from "./issues/EnginePill";
import { BoardModelPill } from "./issues/ModelPill";
import { useAutomationsPage } from "./automations/useAutomationsPage";

export default function Automations() {
  const { t } = useTranslation();
  // 页头「＋」的名字是共享包的文案（编辑器那一族），经 `useUiTranslation` 取。
  const { t: tUi } = useUiTranslation();
  const isMobile = useIsMobile();
  // 代号本只在本页这一次生命周期里有效：懒初始化一次，列表、详情与三颗 pill 从同一
  // 本册子里认号。
  const [ids] = React.useState(createSyncIdRegistry);

  const [agents, setAgents] = React.useState<NewConvAgent[]>([]);
  const [projects, setProjects] = React.useState<ProjectNode[]>([]);
  const {
    catalog,
    profiles: engineProfiles,
    loaded: engineProfilesLoaded,
  } = useEngineCatalog();

  // 三份账号级材料只在进页时取一次：它们不随选中项变，跟着每次保存重拉是白花的三次
  // 往返。取不到就空着——编辑器照画，缺的是选择器里的候选。
  useAliveEffect((alive) => {
    Promise.all([fetchProjects(), fetchAgents()])
      .then(([projectList, agentList]) => {
        if (!alive()) return;
        setProjects(projectList);
        setAgents(agentList);
      })
      .catch(() => {});
  }, []);

  const page = useAutomationsPage({ agents, ids, autoSelect: !isMobile });
  // 打开的那条运行记录，连同它属于哪条自动化一起记：换一条看就作废。只有它还在列表里、
  // 且正看着「运行记录」时才算开着——刷新后没了的那条不该再吃掉一次返回。
  const [pickedRun, setPickedRun] = React.useState<{
    automationId: string;
    runId: string;
  } | null>(null);
  const runId =
    pickedRun?.automationId === page.selectedId ? pickedRun.runId : null;
  const runOpen =
    page.tab === "runs" &&
    page.runsState.status === "ready" &&
    page.runsState.items.some((run) => run.id === runId);
  const closeRun = () => setPickedRun(null);
  const draft = page.draft;
  const setDraft = page.setDraft;

  /**
   * 详情区是否占着这一屏：选了一条，或者正在新建一条。窄屏上「新建」也是详情
   * （编辑器），不是列表——否则点「＋」看起来什么都没发生。
   */
  const detailOpen = !isMobile || page.creating || page.selectedId !== null;

  // 窄屏：详情打开时系统返回先回列表，而不是退出这一页（与看板任务页同一条做法）。
  //
  // 有未保存的修改时返回只弹确认、详情留着，但那一格记号已经被返回键用掉了：等确认收起、
  // 历史落回原页（layer 为 0）再补压一条，否则下一次返回会直接离开这一页、修改全丢。
  // 补压前 `armed` 为假，不与确认框自己那条记号抢同一个层数。
  const confirming = page.discardConfirm !== null;
  const [markerLost, setMarkerLost] = React.useState(false);
  const layer = backDismissLayerOf(useLocation().state);
  if (markerLost && !confirming && layer === 0) setMarkerLost(false);
  const armed = !(markerLost && (confirming || layer > 0));
  useBackDismiss(isMobile && detailOpen && armed, () => {
    if (page.dirty) setMarkerLost(true);
    page.onBack();
  });
  // 手机上开着一条运行记录：返回先回记录列表。
  useBackDismiss(isMobile && detailOpen && runOpen, closeRun);
  // 确认框开着时返回只收起它。问的是离开这一页时不进历史：放弃后马上要跳走，退记号的那
  // 一步会把刚跳的页退回来。
  useBackDismiss(confirming && !page.leavingPage, () =>
    page.discardConfirm?.onCancel(),
  );

  const agentOptions = React.useMemo<BoardAgentOption[]>(
    () =>
      agents.map((agent) => ({
        id: ids.idOf(agent.sync_id),
        name: agent.name,
        color: agent.avatar_color,
        avatarIcon: agent.avatar_icon,
      })),
    [agents, ids],
  );

  const scopeProjects = React.useMemo<ScopeProjectNode[]>(
    () =>
      orderProjectTree(
        projects.map((project) => ({
          sync_id: project.syncId,
          name: project.name,
          color: project.color,
          icon: project.icon,
          parent_sync_id: project.parentSyncId,
          sort_order: project.sortOrder,
        })),
      ).map((row) => ({
        id: ids.idOf(row.project.sync_id),
        name: row.project.name,
        depth: row.depth,
        color: row.project.color,
        icon: row.project.icon,
        unfinished: 0,
      })),
    [ids, projects],
  );

  const selectedEngineSyncId = draft?.engineProfileId
    ? ids.syncIdOf(draft.engineProfileId)
    : "";
  const selectedProfile = engineProfiles.find(
    (profile) => profile.sync_id === selectedEngineSyncId,
  );
  const draftAgentId = draft?.agentId ?? null;

  // 「跟随引擎配置」时实际生效的默认权限模式：选定的引擎配置优先，其次成员生效的那份。
  const defaultPermissionMode = React.useMemo<
    PermissionMode | undefined
  >(() => {
    const fromProfile = (value: unknown): PermissionMode | undefined =>
      typeof value === "string" && value
        ? (value as PermissionMode)
        : undefined;
    const own = fromProfile(selectedProfile?.config?.defaultPermissionMode);
    if (own) return own;
    const agentSyncId = draftAgentId ? ids.syncIdOf(draftAgentId) : "";
    const agentEngineSyncId =
      agents.find((agent) => agent.sync_id === agentSyncId)?.engine?.sync_id ??
      "";
    const memberProfile = engineProfiles.find(
      (profile) => profile.sync_id === agentEngineSyncId,
    );
    return fromProfile(memberProfile?.config?.defaultPermissionMode);
  }, [agents, draftAgentId, engineProfiles, ids, selectedProfile]);

  const enginePort = React.useCallback(
    (ctx: ExecPillContext) => {
      if (!draft) return null;
      return (
        <BoardEnginePill
          className={ctx.className}
          profiles={engineProfiles}
          profilesLoaded={engineProfilesLoaded}
          value={selectedEngineSyncId}
          onChange={(syncId) =>
            setDraft({
              ...draft,
              engineProfileId: syncId ? ids.idOf(syncId) : null,
            })
          }
          disabled={ctx.disabled}
        />
      );
    },
    [
      draft,
      engineProfiles,
      engineProfilesLoaded,
      ids,
      selectedEngineSyncId,
      setDraft,
    ],
  );

  const devicePort = React.useCallback(
    (ctx: ExecPillContext) => {
      if (!draft) return null;
      return (
        <BoardDevicePill
          className={ctx.className}
          agentSyncId={ids.syncIdOf(ctx.agentId)}
          projectSyncId={ids.syncIdOf(ctx.projectId ?? 0)}
          engineSyncId={selectedEngineSyncId}
          value={draft.deviceFingerprint}
          onChange={(deviceFingerprint) =>
            setDraft({ ...draft, deviceFingerprint })
          }
          disabled={ctx.disabled}
        />
      );
    },
    [draft, ids, selectedEngineSyncId, setDraft],
  );

  const target = React.useMemo<ModelTarget>(() => {
    const { providerKey, modelKey } = decodeModelTarget(
      draft?.modelTarget ?? "",
    );
    return { providerKey, modelKey };
  }, [draft?.modelTarget]);

  const modelTargetPort = React.useCallback(
    (ctx: ExecPillContext) => {
      if (!draft) return null;
      const agentSyncId = ids.syncIdOf(ctx.agentId);
      const bound = boardModelBinding(
        selectedProfile,
        selectedEngineSyncId,
        agents.find((agent) => agent.sync_id === agentSyncId),
      );
      return (
        <BoardModelPill
          className={ctx.className}
          backendType={selectedProfile?.type ?? ""}
          boundProviderKey={bound.boundProviderKey}
          boundModelKey={bound.boundModelKey}
          catalog={catalog}
          target={target}
          onChange={(next) =>
            setDraft({
              ...draft,
              modelTarget: encodeModelTarget(
                next.providerKey ?? "",
                next.modelKey ?? "",
              ),
            })
          }
          disabled={ctx.disabled}
        />
      );
    },
    [
      agents,
      catalog,
      draft,
      ids,
      selectedEngineSyncId,
      selectedProfile,
      setDraft,
      target,
    ],
  );

  const scheduleEnabled = draft?.schedule.enabled ?? false;
  const scheduleCron = draft?.schedule.cron ?? "";
  const cronValid = React.useMemo(
    () => !scheduleEnabled || isCronExpression(scheduleCron),
    [scheduleCron, scheduleEnabled],
  );

  const selectedName =
    page.selectedItem?.name || draft?.name || t("nav.automations");

  return (
    <AppShell
      title={t("nav.automations")}
      flush
      ownHeader={isMobile}
      ownStrip={isMobile}
      phoneMenu={!detailOpen}
    >
      <div
        data-testid="automations-page"
        className="flex h-full min-h-0 min-w-0 flex-col"
      >
        {isMobile ? (
          <PhonePageHeader
            testId="automations-mobile-header"
            leading={
              detailOpen ? (
                <PhoneHeaderButton
                  edge="start"
                  aria-label={t("appShell.drawer.back")}
                  onClick={() => (runOpen ? closeRun() : page.onBack())}
                >
                  <ChevronLeft className="size-5" aria-hidden="true" />
                </PhoneHeaderButton>
              ) : (
                <MobileNavButton />
              )
            }
            title={
              page.selectedId !== null ? selectedName : t("nav.automations")
            }
            titleAs="span"
            trailing={
              <PhoneHeaderButton
                edge="end"
                aria-label={tUi("automation.list.create")}
                onClick={() => page.onCreate()}
              >
                <Plus className="size-5" aria-hidden="true" />
              </PhoneHeaderButton>
            }
          />
        ) : null}

        {/*
          窄屏一屏只放一件东西：没选中时把共享页的详情区藏掉、左栏铺满；选中时反过来。
          两处都是宿主这一层的排版，共享包一行不改（它没有窄屏形态，见交付报告）。
        */}
        <div
          data-mobile-view={
            isMobile ? (detailOpen ? "detail" : "list") : undefined
          }
          className={cn(
            "flex min-h-0 min-w-0 flex-1",
            isMobile && "[&_aside]:w-full",
            isMobile && !detailOpen && "[&_main]:hidden",
            isMobile && detailOpen && "[&_aside]:hidden",
          )}
        >
          <AutomationPage
            loadState={page.loadState}
            loadError={page.loadError}
            onRetryLoad={page.retryLoad}
            automations={page.automations}
            selectedId={page.selectedId}
            activeAutomation={page.activeAutomation}
            query={page.query}
            onQueryChange={page.setQuery}
            onCreate={page.onCreate}
            onSelect={page.onSelect}
            onRunNow={page.onRunNow}
            onToggle={page.onToggle}
            onDelete={page.onDelete}
            onOpenSession={page.onOpenSession}
            tab={page.tab}
            onTabChange={page.setTab}
            runs={page.runsState}
            runId={runId}
            onRunIdChange={(next) =>
              setPickedRun(
                next !== null && page.selectedId !== null
                  ? { automationId: page.selectedId, runId: next }
                  : null,
              )
            }
            // 手机上名字、返回与「＋」都在页头。
            hideRunBack={isMobile}
            hideListHeader={isMobile}
            hideDetailTitle={isMobile}
            onSave={page.onSave}
            saving={page.saving}
            dirty={page.dirty}
            running={page.running}
            busy={page.busy}
            canRunNow={page.canRunNow}
            discardConfirm={page.discardConfirm}
            renderSettings={() =>
              draft ? (
                <>
                  <DeviceNotice
                    failed={page.deviceLoadFailed}
                    devices={page.execDevices}
                  />
                  <AutomationEditor
                    draft={draft}
                    onChange={setDraft}
                    onSave={page.onSave}
                    saving={page.saving}
                    busy={page.busy || page.running}
                    errors={page.fieldErrors}
                    execDevices={page.execDevices}
                    cronValid={cronValid}
                    interpreters={interpreterOptions()}
                    projects={scopeProjects}
                    agentOptions={agentOptions}
                    enginePort={enginePort}
                    devicePort={devicePort}
                    modelTargetPort={modelTargetPort}
                    defaultPermissionMode={defaultPermissionMode}
                    webhook={page.webhookPort}
                    dryRun={page.dryRunPort}
                    // 密钥值只存在执行设备上：网页端只能改键与「是否密钥」。
                    secretsEditable={false}
                    nextRunAt={draftNextRunAt(draft, page.now)}
                    lastCheckedAt={0}
                  />
                </>
              ) : null
            }
          />
        </div>
      </div>
    </AppShell>
  );
}

/**
 * 执行设备那一栏的宿主提示。
 *
 * 下拉的候选来自 `/v1/devices`：读不到时**不能**把它当成「这个账号没有桌面端」——
 * 那样下拉会被禁用，而界面上一个字都不说为什么选不了。两种事实各说各的：
 * 读不到就说正在重试（上一次那份仍画着），真的没有桌面端就说清自动化需要一台。
 * 共享包这一块没有 Port，所以这句话是宿主的（不改共享包）。
 */
function DeviceNotice({
  failed,
  devices,
}: {
  failed: boolean;
  devices: AutomationExecDeviceView[] | null;
}) {
  const { t } = useTranslation();
  const empty = devices !== null && devices.length === 0;
  if (!failed && !empty) return null;
  return (
    <p
      role="status"
      data-testid="automation-device-notice"
      className="mb-3 flex items-start gap-1.5 rounded-md bg-status-waiting-bg px-3 py-2 text-2xs text-status-waiting-text"
    >
      <AlertCircle className="mt-px size-3.5 shrink-0" aria-hidden="true" />
      <span className="min-w-0">
        {failed
          ? t("automation.execDevice.loadFailed")
          : t("automation.execDevice.none")}
      </span>
    </p>
  );
}

/**
 * 成员详情「执行」栏的控制台宿主（规格 2026-11-25「成员详情『执行』栏」）：自上而下 引擎 /
 * 技能 / 插件 / 在哪跑 / 现在能跑在，五块呈现件都在共享包。这里只管取数与写：
 *
 *   · 引擎卡的选项来自 /v1/engine/profiles；「跟随」会落到哪份取服务端算好的
 *     inherited_engine。
 *   · 在哪跑的候选（标签、设备）来自账号设备顺序 /v1/engine/device-prefs——只有桌面端与
 *     agentred，与派发的设备来源同一集合。
 *   · 现在能跑在 = 派发计划（/v1/workspace/dispatch-target，不带项目）的逐台判定，服务端
 *     跑的是共享派发函数，成员的约束已经算进去。
 *   · 技能目录从第一台能跑它的设备问（派发顺序），见 OrgMemberSkills。
 *   · 插件勾选直接改插件自己的授权名单，不经 onSaveEngine。
 *
 * 每一块改动立刻经 onSaveEngine 写回成员的 engine 子键（服务端只覆盖提到的子键），写完
 * 页面重拉组织面，这一栏随 refreshKey 重读判定。控制台没有「这台电脑」：设备行点开的是
 * 设备页（/devices?device=），「调整顺序」去设备页。
 */
import * as React from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";

import {
  MemberPluginsBlock,
  OrgEngineField,
  OrgExecConstraintField,
  OrgMemberAvailability,
  OrgMemberModelStrip,
  supportsCLIModel,
  useCLIModels,
  type BackendType,
  type OrgAvailabilityState,
  type OrgEngineProfileOption,
  type OrgExecConstraint,
  type OrgMemberModelOverride,
} from "@agentre-hub/agentre-ui";

import { useAccountChannel } from "@/hooks/use-account-channel";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { AccountChannelSyncVersion } from "@/lib/accountChannel";
import { api } from "@/lib/api";
import { deviceCLIPath, listCLIModelsOn } from "@/lib/cliModels";
import { devicePagePath } from "@/lib/deviceFocus";
import { fetchDevicePrefs, type DevicePref } from "@/lib/devicePrefs";
import type { DispatchDevice, DispatchTargetResponse } from "@/lib/dispatch";
import { toPickerCatalog, type EngineProvider } from "@/lib/engineCatalog";
import { pluginSettingsPath } from "@/lib/pluginRoutes";
import { createConsolePluginsPort } from "@/lib/pluginsPort";

import {
  buildEngineOptions,
  inheritedOption,
  memberAvailabilityView,
  memberConstraintOf,
  memberFollow,
  memberModelOverrideOf,
  memberModelProfile,
  type OrgEngineProfileItem,
} from "./engine";
import { engineProfileCreatePath } from "@/lib/engineProfileCreate";
import { OrgMemberSkills } from "./OrgMemberSkills";
import type {
  AgentEngineFields,
  OrgAgentItem,
  OrgDepartmentItem,
} from "./types";

export interface OrgMemberExecutionProps {
  agent: OrgAgentItem;
  departmentBySync: ReadonlyMap<string, OrgDepartmentItem>;
  engineProfiles: readonly OrgEngineProfileItem[];
  providers: readonly EngineProvider[];
  onSaveEngine: (fields: AgentEngineFields) => void;
}

const NO_DEVICES: DispatchDevice[] = [];

interface MemberPlan {
  /** 第一台能跑它的设备（技能目录从它问）；没有为空串。 */
  sourceFingerprint: string;
  sourceName: string;
  runtime: string;
  /** 派发顺序里的逐台判定：技能一块据此标出哪台能跑的设备没装授权包。 */
  devices: DispatchDevice[];
}

export function OrgMemberExecution({
  agent,
  departmentBySync,
  engineProfiles,
  providers,
  onSaveEngine,
}: OrgMemberExecutionProps) {
  const { t } = useTranslation();
  const navigate = useNavigate();

  const engine = React.useMemo(
    () => buildEngineOptions(engineProfiles, providers),
    [engineProfiles, providers],
  );
  const effective = agent.effective_engine;
  const optionOf = (syncId: string): OrgEngineProfileOption | null => {
    const id = engine.idOf(syncId);
    return id > 0 ? (engine.options[id - 1] ?? null) : null;
  };
  const value = engine.idOf(agent.engine.engine_profile_sync_id);
  const inherited = inheritedOption(engine, agent.inherited_engine);
  const effectiveSyncId = effective?.sync_id ?? "";
  const effectiveOption = effectiveSyncId ? optionOf(effectiveSyncId) : null;
  const effectiveProfile = React.useMemo(
    () =>
      effectiveSyncId
        ? (engineProfiles.find((p) => p.sync_id === effectiveSyncId) ?? null)
        : null,
    [engineProfiles, effectiveSyncId],
  );
  const pickerCatalog = React.useMemo(
    () => toPickerCatalog([...providers]),
    [providers],
  );
  const modelOverride = React.useMemo(
    () => memberModelOverrideOf(agent),
    [agent],
  );

  // 派发判定随「谁、用哪份、约束」变：组织面重拉后这几样任一变了就重读。
  const refreshKey = [
    agent.sync_id,
    effective?.sync_id ?? "",
    JSON.stringify(agent.engine.exec_constraint),
  ].join("|");
  const [attempt, setAttempt] = React.useState(0);
  const [availability, setAvailability] = React.useState<{
    key: string;
    state: OrgAvailabilityState;
    plan: MemberPlan | null;
  } | null>(null);
  const answerKey = `${refreshKey}#${attempt}`;
  useAliveEffect(
    (alive) => {
      const qs = new URLSearchParams({ agent_sync_id: agent.sync_id });
      void api<DispatchTargetResponse>(
        `/v1/workspace/dispatch-target?${qs.toString()}`,
      )
        .then((res) => {
          if (!alive()) return;
          const source = (res.devices ?? []).find((d) => d.eligible);
          setAvailability({
            key: answerKey,
            state: {
              kind: "ready",
              devices: memberAvailabilityView(res.devices ?? []),
            },
            plan: {
              sourceFingerprint: source?.device_fingerprint ?? "",
              sourceName: source?.device_name ?? "",
              runtime: res.engine?.runtime ?? "",
              devices: res.devices ?? [],
            },
          });
        })
        .catch(() => {
          if (alive()) {
            setAvailability({
              key: answerKey,
              state: { kind: "failed" },
              plan: null,
            });
          }
        });
    },
    [agent.sync_id, answerKey],
  );
  const settled = availability?.key === answerKey ? availability : null;
  const availabilityState: OrgAvailabilityState = settled?.state ?? {
    kind: "loading",
  };

  const [devices, setDevices] = React.useState<DevicePref[]>([]);
  useAliveEffect((alive) => {
    void fetchDevicePrefs()
      .then((list) => {
        if (alive()) setDevices(list);
      })
      // 设备清单只给约束提供候选；读不到就是没有候选。
      .catch(() => {});
  }, []);
  const labelCandidates = React.useMemo(() => {
    const seen = new Set<string>();
    for (const d of devices) for (const l of d.labels ?? []) seen.add(l);
    return [...seen];
  }, [devices]);

  // 插件授权与插件页「授权」页签是同一份名单：他端改了（sync_version）就地重读。
  const pluginsPort = React.useMemo(() => createConsolePluginsPort(), []);
  React.useEffect(() => () => pluginsPort.dispose(), [pluginsPort]);
  const [pluginsRefreshKey, setPluginsRefreshKey] = React.useState(0);
  useAccountChannel([AccountChannelSyncVersion], () =>
    setPluginsRefreshKey((n) => n + 1),
  );

  const constraint = memberConstraintOf(agent);
  const runtime = effective?.runtime ?? "";
  const sourceFingerprint = settled?.plan?.sourceFingerprint ?? "";
  const cli = useMemberCLIModels(effectiveProfile, sourceFingerprint);

  const setModelOverride = (next: OrgMemberModelOverride | null) =>
    onSaveEngine({
      model_override: next
        ? {
            source: next.source,
            provider_key: next.providerKey,
            model_key: next.modelKey,
            runtime: next.runtime,
            cli_model: next.cliModel,
          }
        : null,
    });

  const setEffortOverride = (next: string) =>
    onSaveEngine({ reasoning_effort_override: next });

  const setConstraint = (next: OrgExecConstraint) =>
    onSaveEngine({
      exec_constraint: {
        mode: next.mode,
        labels: next.mode === "labels" ? next.labels : [],
        devices: next.mode === "devices" ? next.devices : [],
      },
    });

  return (
    <section
      aria-label={t("org.detail.columns.execution")}
      data-slot="org-detail-col-execution"
      className="flex min-w-0 flex-col gap-5"
    >
      <h3 className="font-mono text-2xs font-semibold uppercase tracking-wide text-muted-foreground">
        {t("org.detail.columns.execution")}
      </h3>
      {/* 布局 B：两行贴着引擎卡的下沿（1px 缝），读作卡的一部分（规格 2026-12-10）。 */}
      <div className="flex min-w-0 flex-col gap-px">
        <OrgEngineField
          scope="member"
          value={value}
          profiles={engine.options}
          inherited={inherited}
          follow={memberFollow(agent, departmentBySync)}
          onChange={(id) =>
            onSaveEngine({ engine_profile_sync_id: engine.syncOf(id) })
          }
          onCreateProfile={() => navigate(engineProfileCreatePath())}
        />
        <OrgMemberModelStrip
          profile={effectiveProfile && memberModelProfile(effectiveProfile)}
          modelOverrideSupported={agent.model_override_supported ?? false}
          reasoningEffortOverrideSupported={
            agent.reasoning_effort_override_supported ?? false
          }
          modelOverride={modelOverride}
          modelOverrideApplicable={agent.model_override_applicable ?? false}
          modelOverrideUnavailable={agent.model_override_unavailable ?? false}
          reasoningEffortOverride={agent.engine.reasoning_effort_override ?? ""}
          catalog={pickerCatalog}
          cliCatalog={cli.catalog}
          cliCatalogLoading={cli.loading}
          onRefreshCliModels={cli.refresh}
          onModelChange={setModelOverride}
          onReasoningEffortChange={setEffortOverride}
        />
      </div>
      <OrgMemberSkills
        agent={agent}
        runtime={runtime}
        sourceFingerprint={sourceFingerprint}
        sourceName={settled?.plan?.sourceName ?? ""}
        devices={settled?.plan?.devices ?? NO_DEVICES}
        planSettled={settled !== null}
        onSaveEngine={onSaveEngine}
      />
      <MemberPluginsBlock
        port={pluginsPort}
        agentSyncId={agent.sync_id}
        refreshKey={pluginsRefreshKey}
        onOpenPlugin={(syncId) => navigate(pluginSettingsPath(syncId))}
      />
      <OrgExecConstraintField
        value={constraint}
        labelCandidates={labelCandidates}
        devices={devices.map((d) => ({
          fingerprint: d.fingerprint,
          name: d.name,
          kind: d.kind,
        }))}
        onChange={setConstraint}
      />
      <OrgMemberAvailability
        state={availabilityState}
        providerName={effectiveOption?.providerName}
        onOpenDevice={(fingerprint) => navigate(devicePagePath(fingerprint))}
        onReorder={() => navigate("/devices")}
        onRetry={() => setAttempt((n) => n + 1)}
      />
    </section>
  );
}

/**
 * 生效引擎配置走 CLI 自身登录时，从派发顺序里第一台能跑它的设备拉 CLI 模型目录（规格
 * 2026-12-10「控制台」）：与会话模型胶囊用同一条 `deviceCLIPath` + `listCLIModelsOn` 通路。
 */
function useMemberCLIModels(
  profile: OrgEngineProfileItem | null,
  sourceFingerprint: string,
) {
  const enabled =
    !!profile &&
    profile.provider_key === "" &&
    supportsCLIModel(profile.type as BackendType) &&
    sourceFingerprint !== "";

  // 取目录、换配置时清空、刷新只作用于那一次，都交给共享的 useCLIModels（与会话模型胶囊、
  // 引擎配置编辑框同一个 hook）；这里只给出「在哪台设备上、按这份配置」取目录的那一步。配置
  // 或设备一变，listCLIModels 换引用，hook 就按缓存重取一次。
  const listCLIModels = React.useCallback(
    async ({ refresh }: { refresh: boolean }) => {
      if (!profile) return { models: [] };
      const cliPath = await deviceCLIPath(sourceFingerprint, profile.type);
      return listCLIModelsOn(
        sourceFingerprint,
        {
          sync_id: profile.sync_id,
          type: profile.type,
          env_json: profile.env_json ?? "",
          reasoning_effort: profile.reasoning_effort ?? "",
          config: profile.config ?? null,
          provider_key: profile.provider_key,
          model_key: profile.model_key,
        },
        { refresh },
        cliPath,
      );
    },
    [profile, sourceFingerprint],
  );
  // 共享 hook 认的是数字引擎配置 id；本站按 sync_id 寻址，换配置时 listCLIModels 换引用
  // 就会重取，这里只需要一个非零的占位。
  const directory = useCLIModels({
    engineProfileId: enabled ? 1 : undefined,
    enabled,
    listCLIModels,
  });

  return {
    catalog: enabled ? directory.catalog : undefined,
    loading: enabled && directory.loading,
    refresh: directory.refresh,
  };
}

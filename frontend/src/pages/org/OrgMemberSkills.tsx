/**
 * 成员「技能」一块的控制台宿主（规格 2026-11-25「成员详情『执行』栏」2）：芯片由共享包
 * `OrgSkillGrants` 画；目录与管理弹层归这里。
 *
 * 目录按成员**生效引擎配置的运行时**、从派发顺序里**第一台能跑它的设备**问（经中继的
 * `skills.catalog`，与旧的按执行目标问同一条协议，只是问哪台由派发计划决定）。授权按
 * 「继承全局 / 强制开 / 强制关」三态，每次改动整份写回 engine.skill_grants_json，并记下
 * 授权时的运行时（engine.skill_grants_runtime）——换到另一种运行时的配置时，那批授权
 * 显示为失效、可一键移除。
 *
 * 「<设备名> 未装」逐台比对的是 server 持久化的各设备最后一份上报（技能包按运行时），只看
 * 派发判定里能跑这名成员的那几台；没上报过的设备不下结论（与桌面端同一判据）。
 *
 * 什么时候**不**拨号，都是「不做一次必然失败的往返」：
 *   · 运行时没有技能包（白名单之外）——共享件只写一行原因；
 *   · 现在没有一台能跑它的设备——直接说明，已授权的照常列得出、移得掉。
 */
import * as React from "react";
import { useTranslation } from "react-i18next";

import {
  Button,
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
  OrgSkillGrants,
  buildOrgSkillChips,
  cn,
  orgRuntimeLabel,
  useUiTranslation,
} from "@agentre-hub/agentre-ui";

import { useAliveEffect } from "@/hooks/use-alive-effect";
import { useBackDismiss } from "@/hooks/use-back-dismiss";
import { fetchDeviceFacts, type DeviceFactsItem } from "@/lib/devicePrefs";
import type { DispatchDevice } from "@/lib/dispatch";
import {
  fetchSkillCatalog,
  serializeSkillAuthorizations,
  setSkillTriState,
  skillTriState,
  type SkillAuthorization,
  type SkillPack as SkillPackSummary,
  type SkillTriState,
} from "@/lib/skillCatalog";

import { memberMissingSkillPacks, memberSkillGrantsOf } from "./engine";
import type { AgentEngineFields, OrgAgentItem } from "./types";

// 有技能包这一说的运行时（桌面端各运行时声明的 CapSkills）。白名单而不是黑名单：日后多一种
// 运行时，这一侧默认「不支持」，最多少一个入口，而不是拨一次号换来一句空话。拨通之后
// `discovery: "unsupported"` 仍有最终发言权（白名单猜错的那一侧）。
const RUNTIMES_WITH_SKILLS = new Set(["claudecode", "codex"]);

export interface OrgMemberSkillsProps {
  agent: OrgAgentItem;
  /** 生效引擎配置的运行时；空 = 一份都解析不到。 */
  runtime: string;
  /** 第一台能跑它的设备指纹；空 = 现在没有。 */
  sourceFingerprint: string;
  sourceName: string;
  /** 派发计划的逐台判定（按派发顺序）：只有能跑的那几台参与「未装」比对。 */
  devices: readonly DispatchDevice[];
  /** 派发计划回来了没有：回来之前不下「没有设备」的结论。 */
  planSettled: boolean;
  onSaveEngine: (fields: AgentEngineFields) => void;
}

export function OrgMemberSkills({
  agent,
  runtime,
  sourceFingerprint,
  sourceName,
  devices,
  planSettled,
  onSaveEngine,
}: OrgMemberSkillsProps) {
  const { t } = useTranslation();
  const { t: tUi } = useUiTranslation();
  const [open, setOpen] = React.useState(false);
  useBackDismiss(open, () => setOpen(false));

  const { grants, invalid } = memberSkillGrantsOf(agent, runtime);
  const supported = runtime === "" || RUNTIMES_WITH_SKILLS.has(runtime);
  const dialable = supported && runtime !== "" && sourceFingerprint !== "";
  const catalog = useSkillCatalog(dialable, sourceFingerprint, runtime, grants);
  const facts = useDeviceFacts(supported && runtime !== "");

  const write = (next: SkillAuthorization[]) =>
    onSaveEngine({
      // 没有生效的配置时只能撤销：剩下的那些仍是对原来的运行时做的。
      skill_grants_runtime:
        runtime || (agent.engine.skill_grants_runtime ?? ""),
      skill_grants_json: serializeSkillAuthorizations(next),
    });

  const chips = buildOrgSkillChips({
    grants,
    packs: catalog.packs.map((p) => ({
      id: p.id,
      name: p.name,
      count: p.skills?.length,
      globallyEnabled: p.installed !== false && p.globallyEnabled,
    })),
    missing: memberMissingSkillPacks({ grants, runtime, devices, facts }),
  });

  const status: React.ReactNode =
    !supported || runtime === "" ? null : !planSettled ? null : !dialable ? (
      <p className="text-2xs text-muted-foreground">
        {t("org.detail.skills.noDevice")}
      </p>
    ) : catalog.status === "unreachable" || catalog.status === "unavailable" ? (
      <div className="flex items-center gap-2 text-2xs">
        <span className="text-muted-foreground">
          {t(`org.detail.skills.${catalog.status}`)}
        </span>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="ml-auto h-6 px-2 text-2xs"
          onClick={catalog.retry}
        >
          {t("org.detail.skills.retry")}
        </Button>
      </div>
    ) : null;

  return (
    <>
      <OrgSkillGrants
        chips={chips}
        invalid={invalid.map((g) => ({
          id: g.id,
          label: g.id.split("@")[0] || g.id,
        }))}
        unsupportedRuntime={supported ? undefined : runtime}
        onRemove={(id) => write(setSkillTriState(grants, id, "inherit"))}
        onManage={() => setOpen(true)}
        manageDisabled={!dialable}
        // 失效的那批是对另一种运行时做的：移除 = 当前运行时上从零开始（live 那批此时为空）。
        onRemoveInvalid={() => write(grants)}
      >
        {status}
      </OrgSkillGrants>

      <DialogShell
        open={open}
        onOpenChange={(o) => !o && setOpen(false)}
        size="lg"
      >
        <DialogShellHeader
          title={t("org.detail.skills.dialogTitle", { name: agent.name })}
          subtitle={t("org.detail.skills.dialogSubtitle", {
            runtime: runtime ? orgRuntimeLabel(runtime, tUi) : "",
            device: sourceName,
          })}
          onClose={() => setOpen(false)}
        />
        <DialogShellBody>
          <SkillCatalogBody
            catalog={catalog}
            authorized={grants}
            onSetState={(id, next) => write(setSkillTriState(grants, id, next))}
          />
        </DialogShellBody>
        <DialogShellFooter>
          <DialogShellSubmit size="sm" onClick={() => setOpen(false)}>
            {t("org.detail.skills.done")}
          </DialogShellSubmit>
        </DialogShellFooter>
      </DialogShell>
    </>
  );
}

/** 目录问出来的那一态。三态各自成一态，一条都不合并（见 `lib/skillCatalog`）。 */
type SkillCatalogOutcome = "ok" | "unavailable" | "unsupported" | "unreachable";

interface SkillCatalogHandle {
  /** `not-dialable` = 压根没拨号；`loading` = 这一轮的答复还没回来。 */
  status: "not-dialable" | "loading" | SkillCatalogOutcome;
  packs: SkillPackSummary[];
  retry: () => void;
}

/**
 * 拨一次号问目录。授权集是请求参数（那台设备上没有组织库，谁掌握授权谁报进去），但它一变
 * 就重问没有意义——目录行上的态度本地就算得出来。所以报进去的是**拨号那一刻**的授权集。
 * 换了设备 / 运行时、或者按了「再问一次」，答复自带的 key 对不上，界面回到 loading。
 */
function useSkillCatalog(
  dialable: boolean,
  fingerprint: string,
  runtime: string,
  authorized: SkillAuthorization[],
): SkillCatalogHandle {
  const [attempt, setAttempt] = React.useState(0);
  const [answer, setAnswer] = React.useState<{
    key: string;
    outcome: SkillCatalogOutcome;
    packs: SkillPackSummary[];
  } | null>(null);
  const key = `${attempt} ${fingerprint} ${runtime}`;

  const authorizedRef = React.useRef(authorized);
  React.useEffect(() => {
    authorizedRef.current = authorized;
  });

  React.useEffect(() => {
    if (!dialable) return;
    let cancelled = false;
    void fetchSkillCatalog({
      fingerprint,
      backendType: runtime,
      authorized: authorizedRef.current,
    })
      .then((res) => {
        if (!cancelled) {
          setAnswer({ key, outcome: res.discovery, packs: res.packs });
        }
      })
      .catch(() => {
        if (!cancelled) setAnswer({ key, outcome: "unreachable", packs: [] });
      });
    return () => {
      cancelled = true;
    };
  }, [dialable, fingerprint, runtime, key]);

  const settled = answer?.key === key ? answer : null;
  return {
    status: !dialable ? "not-dialable" : (settled?.outcome ?? "loading"),
    packs: settled?.outcome === "ok" ? settled.packs : [],
    retry: () => setAttempt((n) => n + 1),
  };
}

/** 三个分组的次序：先能立刻用上的，再是要先装的。 */
const SKILL_GROUPS = ["inherited", "enableable", "installable"] as const;

type SkillGroup = (typeof SKILL_GROUPS)[number];

function groupOf(pack: SkillPackSummary): SkillGroup {
  if (!pack.installed) return "installable";
  return pack.globallyEnabled ? "inherited" : "enableable";
}

/** 目录本体：一态一说法，`ok` 才画得出可挑的列表。 */
function SkillCatalogBody({
  catalog,
  authorized,
  onSetState,
}: {
  catalog: SkillCatalogHandle;
  authorized: SkillAuthorization[];
  onSetState: (id: string, next: SkillTriState) => void;
}) {
  const { t } = useTranslation();

  if (catalog.status === "not-dialable") {
    return (
      <p className="text-2xs text-muted-foreground">
        {t("org.detail.skills.noDevice")}
      </p>
    );
  }
  if (catalog.status === "loading") {
    return (
      <p className="text-2xs text-muted-foreground">
        {t("org.detail.skills.loading")}
      </p>
    );
  }
  if (catalog.status !== "ok") {
    // unsupported 是稳定答案（再问一次结果一样），因此不给「再问一次」。
    return (
      <div className="flex flex-col items-start gap-1">
        <p className="text-2xs text-muted-foreground">
          {t(`org.detail.skills.${catalog.status}`)}
        </p>
        {catalog.status !== "unsupported" && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="h-6 px-2 text-2xs"
            onClick={catalog.retry}
          >
            {t("org.detail.skills.retry")}
          </Button>
        )}
      </div>
    );
  }
  if (catalog.packs.length === 0) {
    return (
      <p className="text-2xs text-muted-foreground">
        {t("org.detail.skills.catalogEmpty")}
      </p>
    );
  }

  return (
    <div className="flex min-w-0 flex-col gap-2">
      {SKILL_GROUPS.map((group) => {
        const packs = catalog.packs.filter((p) => groupOf(p) === group);
        if (packs.length === 0) return null;
        return (
          <div key={group} className="flex min-w-0 flex-col gap-1">
            <p className="font-mono text-2xs uppercase tracking-wide text-muted-foreground">
              {t(`org.detail.skills.group.${group}`)}
            </p>
            {packs.map((pack) => (
              <SkillPackRow
                key={pack.id}
                pack={pack}
                state={skillTriState(authorized, pack.id)}
                onSetState={(next) => onSetState(pack.id, next)}
              />
            ))}
          </div>
        );
      })}
    </div>
  );
}

const TRI_STATES: SkillTriState[] = ["inherit", "on", "off"];

const TRI_STATE_LABEL_KEY: Record<SkillTriState, string> = {
  inherit: "org.detail.skills.setInherit",
  on: "org.detail.skills.setOn",
  off: "org.detail.skills.setOff",
};

/** 目录里的一行：名字、条数、一句说明，右侧三态。没装的行只能看不能挑。 */
function SkillPackRow({
  pack,
  state,
  onSetState,
}: {
  pack: SkillPackSummary;
  state: SkillTriState;
  onSetState: (next: SkillTriState) => void;
}) {
  const { t } = useTranslation();
  const locked = pack.installed === false;
  return (
    <div className="flex min-w-0 items-start gap-2">
      <div className="flex min-w-0 flex-1 flex-col">
        <span className="flex min-w-0 items-center gap-1">
          <span className="truncate text-2xs font-semibold">{pack.name}</span>
          {pack.skills && pack.skills.length > 0 && (
            <span className="shrink-0 rounded bg-secondary px-1 font-mono text-2xs text-muted-foreground">
              {pack.skills.length}
            </span>
          )}
        </span>
        <span
          className="truncate font-mono text-2xs text-muted-foreground"
          title={pack.id}
        >
          {locked
            ? t("org.detail.skills.needInstall")
            : (pack.description ?? pack.id)}
        </span>
      </div>
      <div
        role="radiogroup"
        aria-label={t("org.detail.skills.stateFor", { name: pack.name })}
        className="flex shrink-0 overflow-hidden rounded-md bg-field-fill"
      >
        {TRI_STATES.map((option) => (
          <button
            key={option}
            type="button"
            role="radio"
            aria-checked={state === option}
            aria-label={t(TRI_STATE_LABEL_KEY[option], { name: pack.name })}
            disabled={locked}
            onClick={() => onSetState(option)}
            className={cn(
              "px-1.5 py-0.5 font-mono text-2xs",
              state === option
                ? "bg-primary-soft text-primary-text"
                : "text-muted-foreground",
              locked ? "cursor-not-allowed opacity-50" : "hover:bg-accent",
            )}
          >
            {t(`org.detail.skills.state.${option}`)}
          </button>
        ))}
      </div>
    </div>
  );
}

/** 各设备最后一份上报（只读技能包一项）；读不到就是不知道——不画「未装」。 */
function useDeviceFacts(enabled: boolean): DeviceFactsItem[] {
  const [facts, setFacts] = React.useState<DeviceFactsItem[]>([]);
  useAliveEffect(
    (alive) => {
      if (!enabled) return;
      void fetchDeviceFacts()
        .then((list) => {
          if (alive()) setFacts(list);
        })
        .catch(() => {});
    },
    [enabled],
  );
  return enabled ? facts : [];
}

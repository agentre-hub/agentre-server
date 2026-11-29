/**
 * 任务表单执行段的**引擎配置**那一颗（规格 2026-11-25「看板任务」，取代执行目标胶囊）：可选，
 * 不选 = 跟随成员生效的那份；从任务开会话时它就是本会话的引擎配置。候选是账号里的引擎配置
 * （`/v1/engine/profiles`，与设置 › 引擎配置同一份）。
 */
import * as React from "react";
import { Cpu } from "lucide-react";
import { useTranslation } from "react-i18next";

import {
  AgentBackendLogo,
  Popover,
  PopoverContent,
  PopoverTrigger,
  cn,
} from "@agentre-hub/agentre-ui";

import { useBackDismiss } from "@/hooks/use-back-dismiss";
import type { EngineBackend } from "@/lib/engineCatalog";

export interface BoardEnginePillProps {
  /** 共享包递过来的 pill 形状；一排触发器必须是同一串。 */
  className: string;
  profiles: EngineBackend[];
  /** 上面那份清单是否真的拉回来过；没拉到时不判死任何一份。 */
  profilesLoaded: boolean;
  /** 引擎配置同步标识；空串 = 跟随成员。 */
  value: string;
  onChange: (syncId: string) => void;
  disabled?: boolean;
}

export function BoardEnginePill({
  className,
  profiles,
  profilesLoaded,
  value,
  onChange,
  disabled,
}: BoardEnginePillProps) {
  const { t } = useTranslation();
  const [open, setOpen] = React.useState(false);
  // 手机任务页上的弹层：系统返回先关它，任务页留着（D1）。
  useBackDismiss(open, () => setOpen(false));
  const selected = profiles.find((p) => p.sync_id === value);

  // 钉住的那份已经不在账号里（在别处删掉了）：退回「跟随成员」，不留一个死指向——保存时
  // 服务端按引用核对直接拒（OrgObjectNotFound），而界面上没有字段能让用户改正。只在清单
  // **真的拉过**之后才判：还没拉到时清单同样是空的，此刻清掉等于悄悄换掉用户的选择。
  React.useEffect(() => {
    if (!profilesLoaded || !value) return;
    if (!profiles.some((p) => p.sync_id === value)) onChange("");
  }, [profiles, profilesLoaded, onChange, value]);

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          data-testid="board-engine-pill"
          disabled={disabled}
          className={className}
          aria-label={t("issues.exec.engineAria")}
        >
          {selected ? (
            <AgentBackendLogo
              backendType={selected.type ?? ""}
              className="size-3 shrink-0 rounded-sm"
            />
          ) : (
            <Cpu className="size-3 shrink-0" aria-hidden="true" />
          )}
          <span
            className={cn("truncate", !selected && "text-muted-foreground")}
          >
            {selected
              ? selected.name || selected.sync_id
              : t("issues.exec.followMember")}
          </span>
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-72 p-0">
        <div className="px-3 pt-2 pb-1 text-2xs font-semibold">
          {t("issues.exec.enginePickerTitle")}
        </div>
        <div className="flex max-h-64 flex-col gap-0.5 overflow-y-auto p-1">
          <button
            type="button"
            data-testid="board-engine-row-follow"
            onClick={() => {
              onChange("");
              setOpen(false);
            }}
            className={cn(
              "flex w-full cursor-pointer items-center gap-2 rounded-md px-2 py-2 text-left text-xs transition-colors hover:bg-accent focus-visible:focus-outline",
              !value && "bg-button-fill",
            )}
          >
            {t("issues.exec.followMember")}
          </button>
          {profiles.map((profile) => (
            <button
              key={profile.sync_id}
              type="button"
              data-testid={`board-engine-row-${profile.sync_id}`}
              onClick={() => {
                onChange(profile.sync_id);
                setOpen(false);
              }}
              className={cn(
                "flex w-full cursor-pointer items-center gap-2 rounded-md px-2 py-2 text-left text-xs transition-colors hover:bg-accent focus-visible:focus-outline",
                profile.sync_id === value && "bg-button-fill",
              )}
            >
              <AgentBackendLogo
                backendType={profile.type ?? ""}
                className="size-3.5 shrink-0 rounded-sm"
              />
              <span className="truncate font-semibold">
                {profile.name || profile.sync_id}
              </span>
            </button>
          ))}
        </div>
      </PopoverContent>
    </Popover>
  );
}

/**
 * 任务表单执行段的**引擎配置**那一颗（规格 2026-11-25「看板任务」，取代执行目标胶囊）：可选，
 * 不选 = 跟随成员生效的那份；从任务开会话时它就是本会话的引擎配置。候选是账号里的引擎配置
 * （`/v1/engine/profiles`，与设置 › 引擎配置同一份）。
 *
 * 胶囊本身是共享包的 BoardEnginePill；这里只把本站的引擎配置换成它的候选，并把弹层挂到
 * 系统返回上（D1）。
 */
import * as React from "react";

import {
  BoardEnginePill as SharedBoardEnginePill,
  type BoardEngineOption,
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
  const [open, setOpen] = React.useState(false);
  // 手机任务页上的弹层：系统返回先关它，任务页留着（D1）。
  useBackDismiss(open, () => setOpen(false));
  const options = React.useMemo<BoardEngineOption[]>(
    () =>
      profiles.map((p) => ({
        id: p.sync_id,
        name: p.name ?? "",
        type: p.type ?? "",
      })),
    [profiles],
  );

  return (
    <SharedBoardEnginePill
      className={className}
      profiles={options}
      loaded={profilesLoaded}
      value={value}
      onChange={onChange}
      disabled={disabled}
      open={open}
      onOpenChange={setOpen}
    />
  );
}

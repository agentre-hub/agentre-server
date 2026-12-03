/**
 * 连接两页共用的小件：表头 / 正文的字阶（与账号、设备、审计同一套密度）、行尾动作格
 * 与加载骨架。业务内容留在各自的面板里。
 */
import type { ReactNode } from "react";

import { Skeleton, TableCell } from "@agentre-hub/agentre-ui";

export const TH = "h-9 px-3 text-xs font-medium text-muted-foreground";
export const TD = "px-3 py-2.5 text-xs text-foreground";

/** 行尾动作格：窄、右对齐；动作是 ghost 的小按钮，与设备页的行内动作同一档。 */
export function ActionCell({ children }: { children: ReactNode }) {
  return (
    <TableCell className="w-24 px-2 py-1 text-right">{children}</TableCell>
  );
}

/** 首次加载的占位行，列宽大致对上真实表格。 */
export function ConnectionsSkeleton({
  testId,
  rows = 4,
}: {
  testId: string;
  rows?: number;
}) {
  return (
    <div
      aria-hidden="true"
      data-testid={testId}
      className="flex flex-col gap-1"
    >
      {Array.from({ length: rows }, (_, row) => (
        <div key={row} className="flex items-center gap-4 px-2 py-2.5">
          <Skeleton className="h-3 w-48 shrink-0" />
          <Skeleton className="size-7 shrink-0 rounded-full" />
          <Skeleton className="h-3 w-20 shrink-0" />
          <Skeleton className="h-3 w-24 shrink-0" />
          <Skeleton className="h-3 flex-1" />
        </div>
      ))}
    </div>
  );
}

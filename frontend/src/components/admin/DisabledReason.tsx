import type { ReactNode } from "react";
import { Info } from "lucide-react";

/**
 * 禁用动作 + 原因：动作本身变淡，原因保持正常字色。
 *
 * 共享包的菜单项禁用时整项 50% 透明，原因行跟着一起淡到读不清；这里把原因摆在
 * 动作外面，禁用改变的是可点性，不是「为什么不能点」的可读性。
 */
export function DisabledReason({
  children,
  reason,
  testId,
}: {
  children: ReactNode;
  reason: ReactNode;
  testId?: string;
}) {
  return (
    <div data-testid={testId} className="flex min-w-0 flex-col gap-1">
      <div aria-disabled="true" className="min-w-0 opacity-50">
        {children}
      </div>
      <p className="flex min-w-0 items-start gap-1.5 px-2 text-2xs leading-snug text-muted-foreground">
        <Info className="mt-0.5 size-3 shrink-0" aria-hidden="true" />
        <span className="min-w-0">{reason}</span>
      </p>
    </div>
  );
}

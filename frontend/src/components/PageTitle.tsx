import type { ReactNode } from "react";

import { cn } from "@agentre-hub/agentre-ui";

/**
 * 页面的一级标题。
 *
 * 字号是设计系统里的一档，不是每个页面自己的选择。各页各写一遍这串 class 的话，
 * 改一档漏掉的那几页就和别人不一样，而且没人会发现——page-title.test.tsx 盯着
 * 不许有第二处。
 *
 * 留 className 是为了外边距这类**位置**上的差异（它属于摆它的那个页面），
 * 字号与颜色不该从这里覆盖。
 */
export default function PageTitle({
  children,
  className,
}: {
  children: ReactNode;
  className?: string;
}) {
  return (
    <h1 className={cn("text-2xl font-semibold text-foreground", className)}>
      {children}
    </h1>
  );
}

import { cn } from "@agentre-hub/agentre-ui";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";

import { FailureNotice } from "@/components/console";
import { HOME_PATH } from "@/components/console/navDestinations";
import { phoneOpenedFrom } from "@/components/console/phoneNav";
import { describeFailure } from "@/lib/describeFailure";

/** 首页去别处的链接都带上它：手机上标记留在首页，那一页的页头给返回。 */
export const FROM_HOME = phoneOpenedFrom(HOME_PATH);

/** 标题右侧（手机在列表末尾）的去处。`label` 说清是什么的「全部」。 */
export function HomeLink({
  to,
  label,
  className,
  children,
}: {
  to: string;
  label?: string;
  className?: string;
  children: ReactNode;
}) {
  return (
    <Link
      to={to}
      state={FROM_HOME}
      aria-label={label}
      className={cn(
        "shrink-0 rounded text-xs text-muted-foreground outline-none hover:text-foreground focus-visible:focus-outline",
        className,
      )}
    >
      {children}
    </Link>
  );
}

/** 桌面宽度的一块：标题、数、去处，下面是内容。 */
export function HomeSection({
  title,
  count,
  link,
  card = false,
  children,
}: {
  title: string;
  count?: ReactNode;
  link?: ReactNode;
  /** 内容落在一张底色卡上。 */
  card?: boolean;
  children: ReactNode;
}) {
  return (
    <section
      aria-label={title}
      className={cn("flex min-w-0 flex-col", card && "flex-1 gap-1.5")}
    >
      <div className="flex h-7 items-center gap-2 px-4">
        <h2 className="truncate text-sm font-semibold">{title}</h2>
        {count != null ? <HomeCount>{count}</HomeCount> : null}
        <span className="flex-1" />
        {link}
      </div>
      {card ? (
        <div className="rounded-xl bg-field-fill p-2">{children}</div>
      ) : (
        children
      )}
    </section>
  );
}

export function HomeCount({ children }: { children: ReactNode }) {
  return (
    <span className="shrink-0 text-xs font-normal text-muted-foreground tabular-nums">
      {children}
    </span>
  );
}

/** 一块没取到：说明原因，能重试的给重试。别的块不受影响。 */
export function HomeFailure({
  error,
  what,
  onRetry,
  testId,
  className,
}: {
  error: unknown;
  what: string;
  onRetry: () => void;
  testId?: string;
  className?: string;
}) {
  const { t } = useTranslation();
  return (
    <div
      data-testid={testId}
      className={cn(
        "flex flex-wrap items-center gap-2 py-1.5 text-xs text-muted-foreground",
        className,
      )}
    >
      <FailureNotice
        failure={describeFailure(error, { t, what })}
        onRetry={onRetry}
      />
    </div>
  );
}

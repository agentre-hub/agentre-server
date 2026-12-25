import { Skeleton, cn } from "@agentre-hub/agentre-ui";
import { ChevronDown } from "lucide-react";
import { useId } from "react";
import { useTranslation } from "react-i18next";

import {
  SessionLine,
  type SessionLineView,
} from "@/components/session/SessionLine";
import type { LiveRoster } from "@/hooks/use-live-roster";
import { useKeptState } from "@/lib/keptState";
import { sessionAddress } from "@/lib/sessionAddress";

import {
  FROM_HOME,
  HomeCount,
  HomeFailure,
  HomeLink,
  HomeSection,
} from "./HomeSection";

const DESKTOP_ROWS = 3;
const PHONE_ROWS = 5;
const SKELETON_WIDTHS = ["w-1/2", "w-2/5"];

/** 这一块此刻画不画：确知没有才不画。 */
export function sessionBlockShown(
  lines: readonly SessionLineView[],
  source: LiveRoster<unknown>,
): boolean {
  return lines.length > 0 || source.value === null || source.error !== null;
}

/** 「新结果」与「进行中」。手机上可以收起，收起后有出错的写出几条。 */
export function SessionBlock({
  name,
  title,
  allLabel,
  allTo,
  failedWhat,
  lines,
  source,
  phone,
  now,
}: {
  /** 收起与否按它记。 */
  name: string;
  title: string;
  allLabel: string;
  allTo: string;
  failedWhat: string;
  lines: readonly SessionLineView[];
  source: LiveRoster<unknown>;
  phone: boolean;
  now: number;
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useKeptState(`home.open.${name}`, () => true);
  const bodyId = useId();
  if (!sessionBlockShown(lines, source)) return null;

  const max = phone ? PHONE_ROWS : DESKTOP_ROWS;
  const more = lines.length > max;
  const body = (
    <>
      {source.error !== null ? (
        <HomeFailure
          error={source.error}
          what={failedWhat}
          onRetry={source.reload}
          className="px-4"
        />
      ) : source.value === null ? (
        <SessionLinesSkeleton />
      ) : null}
      {lines.slice(0, max).map((line) => (
        <SessionLine
          key={line.id}
          line={line}
          to={sessionAddress(line.id)}
          linkState={FROM_HOME}
          compact={phone}
          now={now}
        />
      ))}
    </>
  );
  const all = more ? (
    <HomeLink to={allTo} label={allLabel}>
      {t("home.all")}
    </HomeLink>
  ) : null;
  const count = lines.length > 0 ? lines.length : null;

  if (!phone)
    return (
      <HomeSection title={title} count={count} link={all}>
        <div className="flex flex-col">{body}</div>
      </HomeSection>
    );

  const failed = lines.filter((l) => l.state === "failed").length;
  return (
    <section aria-label={title} className="flex min-w-0 flex-col">
      <h2>
        <button
          type="button"
          aria-expanded={open}
          aria-controls={bodyId}
          onClick={() => setOpen(!open)}
          className="flex min-h-12 w-full items-center gap-2 rounded-xl px-4 text-left text-sm font-semibold outline-none hover:bg-field-fill focus-visible:focus-outline-inset"
        >
          <span className="truncate">{title}</span>
          {count !== null ? <HomeCount>{count}</HomeCount> : null}
          <span className="flex-1" />
          {!open && failed > 0 ? (
            <span className="shrink-0 text-xs font-normal text-destructive-text">
              {t("home.failedCount", { count: failed })}
            </span>
          ) : null}
          <ChevronDown
            className={cn(
              "size-4 shrink-0 text-muted-foreground transition-transform motion-reduce:transition-none",
              open && "rotate-180",
            )}
            aria-hidden="true"
          />
        </button>
      </h2>
      <div id={bodyId} hidden={!open}>
        {open ? (
          <div className="flex flex-col">
            {body}
            {all}
          </div>
        ) : null}
      </div>
    </section>
  );
}

/** 「最近对话」：上面几块内容少时补位，不能收起。`columns` = 只剩这一块，分两列。 */
export function RecentBlock({
  lines,
  columns,
  phone,
  now,
}: {
  lines: readonly SessionLineView[];
  columns: boolean;
  phone: boolean;
  now: number;
}) {
  const { t } = useTranslation();
  if (lines.length === 0) return null;
  return (
    <HomeSection
      title={t("home.recent.title")}
      link={
        <HomeLink to="/chat" label={t("home.recent.all")}>
          {t("home.all")}
        </HomeLink>
      }
    >
      <div
        className={cn(
          "grid grid-cols-[minmax(0,1fr)]",
          columns && "lg:grid-cols-2 lg:gap-x-5",
        )}
      >
        {lines.map((line) => (
          <SessionLine
            key={line.id}
            line={line}
            to={sessionAddress(line.id)}
            linkState={FROM_HOME}
            compact={phone}
            now={now}
          />
        ))}
      </div>
    </HomeSection>
  );
}

export function SessionLinesSkeleton() {
  return (
    <div aria-hidden="true" className="flex flex-col">
      {SKELETON_WIDTHS.map((width) => (
        <div key={width} className="flex h-12 items-center gap-3 px-4">
          <Skeleton className="size-6 shrink-0 rounded-md" />
          <Skeleton className={cn("h-3.5", width)} />
        </div>
      ))}
    </div>
  );
}

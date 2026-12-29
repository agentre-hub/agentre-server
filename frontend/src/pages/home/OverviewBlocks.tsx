import { DeviceLabel, Skeleton, StatusMark, cn } from "@agentre-hub/agentre-ui";
import { Clock } from "lucide-react";
import { useMemo, type ReactNode } from "react";
import { useTranslation } from "react-i18next";

import { useLiveRoster, type LiveRoster } from "@/hooks/use-live-roster";
import { AccountChannelSyncVersion } from "@/lib/accountChannel";
import { machineLabelLookup, type DeviceItem } from "@/lib/devices";
import { automationsToday, homeAutomationsRoster } from "@/lib/homeSources";
import type { MirroredSession } from "@/pages/chat/chatRows";
import { attentionReasonOf } from "@/lib/attentionAdapter";

import { HomeFailure, HomeLink, HomeSection } from "./HomeSection";

const MAX_ROWS = 5;
const SKELETON_WIDTHS = ["w-1/2", "w-2/5"];

function CardRow({
  mark,
  name,
  note,
  muted,
}: {
  mark: ReactNode;
  name: ReactNode;
  note: string;
  muted?: boolean;
}) {
  return (
    <li className="flex h-9 min-w-0 items-center gap-2.5 px-2 text-sm">
      {mark}
      <span
        className={cn(
          "min-w-0 flex-1 truncate",
          muted && "text-muted-foreground",
        )}
      >
        {name}
      </span>
      <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
        {note}
      </span>
    </li>
  );
}

function RowsSkeleton() {
  return (
    <div aria-hidden="true">
      {SKELETON_WIDTHS.map((width) => (
        <div key={width} className="flex h-9 items-center px-2">
          <Skeleton className={cn("h-3.5", width)} />
        </div>
      ))}
    </div>
  );
}

/** 这台设备上有几条对话在跑，与「进行中」同一条判据。 */
function runningByDevice(
  sessions: readonly MirroredSession[] | null,
): Map<string, number> {
  const counts = new Map<string, number>();
  for (const s of sessions ?? []) {
    const reason = attentionReasonOf({
      lifecycleState: s.lifecycle_state ?? "",
      waitingForInput: s.waiting_for_input,
      bgRunning: s.bg_running,
      updatedAt: s.last_message_at,
      lastReadAt: s.last_read_at,
    });
    if (reason !== "running" && reason !== "bg_running") continue;
    const fp = s.device_fingerprint;
    counts.set(fp, (counts.get(fp) ?? 0) + 1);
  }
  return counts;
}

export function DevicesBlock({
  source,
  machines,
  sessions,
}: {
  source: LiveRoster<DeviceItem[]>;
  machines: DeviceItem[];
  sessions: readonly MirroredSession[] | null;
}) {
  const { t } = useTranslation();
  const running = useMemo(() => runningByDevice(sessions), [sessions]);
  const labels = useMemo(() => machineLabelLookup(machines), [machines]);
  const online = machines.filter((d) => d.online);
  const rows = [...online, ...machines.filter((d) => !d.online)].slice(
    0,
    MAX_ROWS,
  );
  const note = (d: DeviceItem) => {
    if (!d.online) return t("home.device.offline");
    const count = running.get(d.fingerprint) ?? 0;
    return count > 0
      ? t("home.device.running", { count })
      : t("home.device.online");
  };
  return (
    <HomeSection
      card
      title={t("nav.devices")}
      count={machines.length > 0 ? `${online.length}/${machines.length}` : null}
      link={
        <HomeLink to="/devices" label={t("home.device.all")}>
          {t("home.all")}
        </HomeLink>
      }
    >
      {source.error !== null ? (
        <HomeFailure
          error={source.error}
          what={t("home.device.failedWhat")}
          onRetry={source.reload}
          className="px-2"
        />
      ) : source.value === null ? (
        <RowsSkeleton />
      ) : null}
      <ul>
        {rows.map((d) => (
          <CardRow
            key={d.fingerprint}
            mark={
              <span
                aria-hidden="true"
                className={cn(
                  "size-2 shrink-0 rounded-full",
                  d.online ? "bg-status-running" : "bg-status-idle",
                )}
              />
            }
            name={<DeviceLabel parts={labels.partsOf(d)} />}
            note={note(d)}
            muted={!d.online}
          />
        ))}
      </ul>
    </HomeSection>
  );
}

const SYNC = [AccountChannelSyncVersion];

/** 今天跑过的与今天还要跑的；没有时不画。 */
export function AutomationsBlock({ now }: { now: number }) {
  const { t, i18n } = useTranslation();
  // 运行记录没有账号信号，靠每分钟再读一次。
  const source = useLiveRoster(homeAutomationsRoster, SYNC, { poll: true });
  const rows = useMemo(
    () => automationsToday(source.value ?? [], now, MAX_ROWS),
    [source.value, now],
  );
  const clock = useMemo(
    () =>
      new Intl.DateTimeFormat(i18n.language, {
        hour: "2-digit",
        minute: "2-digit",
        hourCycle: "h23",
      }),
    [i18n.language],
  );
  if (rows.length === 0 && source.value !== null && source.error === null)
    return null;
  return (
    <HomeSection
      card
      title={t("home.automation.title")}
      link={
        <HomeLink to="/automations" label={t("home.automation.all")}>
          {t("home.all")}
        </HomeLink>
      }
    >
      {source.error !== null ? (
        <HomeFailure
          error={source.error}
          what={t("home.automation.failedWhat")}
          onRetry={source.reload}
          className="px-2"
        />
      ) : source.value === null ? (
        <RowsSkeleton />
      ) : null}
      <ul>
        {rows.map((row) => (
          <CardRow
            key={row.key}
            mark={
              row.mark === "next" ? (
                <Clock
                  role="img"
                  aria-label={t("home.automation.next")}
                  className="size-3.5 shrink-0 text-muted-foreground"
                />
              ) : (
                <StatusMark state={row.mark} className="shrink-0" />
              )
            }
            name={row.name}
            note={clock.format(row.at)}
          />
        ))}
      </ul>
    </HomeSection>
  );
}

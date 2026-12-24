import { useTranslation } from "react-i18next";
import { ChevronRight } from "lucide-react";
import { Link, Navigate } from "react-router-dom";
import { Button, cn } from "@agentre-hub/agentre-ui";

import AppControls from "@/components/AppControls";
import AppShell from "@/components/AppShell";
import {
  ACCOUNT_PATH,
  DESTINATIONS,
  HOME_PATH,
  MENU_EDIT_PATH,
  MORE_PATH,
  type Destination,
} from "@/components/console/navDestinations";
import { NavBadge } from "@/components/console/NavBadge";
import { phoneHref, phoneOpenedFrom } from "@/components/console/phoneNav";
import { useIsMobile } from "@/components/use-is-mobile";
import { useMe } from "@/hooks/use-me";
import { useShellNavCounts } from "@/hooks/use-nav-counts";
import { usePhoneMenu } from "@/lib/phoneMenu";

const CARD = "flex flex-col rounded-xl bg-field-fill p-1";
const ROW =
  "flex min-w-0 items-center gap-3 rounded-lg px-3 outline-none hover:bg-field-fill-hover focus-visible:focus-outline-inset";
const FROM_MORE = phoneOpenedFrom(MORE_PATH);

/** 手机「更多」：账号、没放上底部菜单的页、主题与语言（规格 2026-12-23）。 */
export default function More() {
  const { t } = useTranslation();
  if (!useIsMobile()) return <Navigate to={HOME_PATH} replace />;
  return (
    <AppShell
      title={t("nav.more")}
      right={
        <Button
          asChild
          variant="ghost"
          className="-mr-2 h-11 shrink-0 px-3 text-sm"
        >
          <Link to={MENU_EDIT_PATH} state={FROM_MORE}>
            {t("appShell.phoneMenu.edit")}
          </Link>
        </Button>
      }
    >
      <MoreList />
    </AppShell>
  );
}

function MoreList() {
  const { t } = useTranslation();
  const { me } = useMe();
  const menu = usePhoneMenu();
  const groups = ([1, 2, 3] as const)
    .map((group) =>
      DESTINATIONS.filter((d) => d.group === group && !menu.includes(d.key)),
    )
    .filter((group) => group.length > 0);

  return (
    <div className="flex flex-col gap-3">
      {me ? (
        <div className={CARD}>
          <Link
            to={ACCOUNT_PATH}
            state={FROM_MORE}
            className={cn(ROW, "min-h-14")}
          >
            <span className="flex size-9 shrink-0 items-center justify-center rounded-full bg-primary-soft text-sm font-semibold text-primary-text">
              {me.display_name.charAt(0)}
            </span>
            <span className="min-w-0 flex-1">
              <span className="block truncate text-sm font-medium text-foreground">
                {me.display_name}
              </span>
              <span className="block truncate text-xs text-muted-foreground">
                {me.email}
              </span>
            </span>
            <Chevron />
          </Link>
        </div>
      ) : null}
      {groups.map((group) => (
        <div key={group[0].group} className={CARD}>
          {group.map((entry) => (
            <Link
              key={entry.key}
              to={phoneHref(entry.to)}
              state={FROM_MORE}
              className={cn(ROW, "min-h-12")}
            >
              <entry.Icon
                className="size-5 shrink-0 text-muted-foreground"
                aria-hidden="true"
              />
              <span className="min-w-0 flex-1 truncate text-sm text-foreground">
                {t(entry.labelKey)}
              </span>
              <EntryNote entryKey={entry.key} />
              <Chevron />
            </Link>
          ))}
        </div>
      ))}
      <div className={CARD}>
        <div className="flex min-h-12 items-center gap-3 px-3">
          <span className="min-w-0 flex-1 truncate text-sm text-foreground">
            {t("appShell.phoneMenu.appearance")}
          </span>
          <AppControls />
        </div>
      </div>
    </div>
  );
}

/** 行尾的数：几条待审、几台在线、几个应用等授权；没有或取不到时不写。 */
function EntryNote({ entryKey }: { entryKey: Destination["key"] }) {
  const { t } = useTranslation();
  const counts = useShellNavCounts();
  if (entryKey === "reviews" && counts.reviews) {
    return (
      <span className="shrink-0 text-xs text-status-waiting-text">
        {t("appShell.phoneMenu.reviewsWaiting", { count: counts.reviews })}
      </span>
    );
  }
  if (entryKey === "devices" && counts.devices) {
    return (
      <span className="shrink-0 text-xs text-muted-foreground">
        {t("appShell.phoneMenu.devicesOnline", counts.devices)}
      </span>
    );
  }
  if (entryKey === "apps" && counts.apps) {
    return (
      <NavBadge
        count={counts.apps}
        label={t("appShell.nav.appAccessBadge", { count: counts.apps })}
      />
    );
  }
  return null;
}

function Chevron() {
  return (
    <ChevronRight
      className="size-4 shrink-0 text-muted-foreground"
      aria-hidden="true"
    />
  );
}

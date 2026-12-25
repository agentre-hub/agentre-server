import { useRef, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ArrowUp, Minus, Plus } from "lucide-react";
import { Navigate } from "react-router-dom";
import { Button } from "@agentre-hub/agentre-ui";

import AppShell from "@/components/AppShell";
import {
  DESTINATIONS,
  HOME_PATH,
  type Destination,
  type DestinationKey,
} from "@/components/console/navDestinations";
import { useIsMobile } from "@/components/use-is-mobile";
import {
  PHONE_MENU_DEFAULT,
  PHONE_MENU_MAX,
  usePhoneMenu,
  writePhoneMenu,
} from "@/lib/phoneMenu";

const CARD = "flex flex-col rounded-xl bg-field-fill p-1";

/** 手机「编辑菜单」：选底部菜单中间放哪几页。改动立即写下，下方的菜单当场跟着变。 */
export default function EditMenu() {
  const { t } = useTranslation();
  const menu = usePhoneMenu();
  const listRef = useRef<HTMLDivElement>(null);
  if (!useIsMobile()) return <Navigate to={HOME_PATH} replace />;

  const shown = menu.map((key) => DESTINATIONS.find((d) => d.key === key)!);
  const rest = DESTINATIONS.filter((d) => !menu.includes(d.key));
  const full = menu.length >= PHONE_MENU_MAX;
  const isDefault = menu.join() === PHONE_MENU_DEFAULT.join();

  /**
   * 写下新的顺序；动过的那一行可能换了位置或换了组，焦点跟着它走。落在行里第一颗按钮上：
   * 上移之后还是上移（到顶就没有了），连按不会按成移走。
   */
  const put = (next: readonly DestinationKey[], moved: DestinationKey) => {
    writePhoneMenu(next);
    requestAnimationFrame(() => {
      listRef.current
        ?.querySelector<HTMLElement>(`[data-key="${moved}"] button`)
        ?.focus();
    });
  };
  const moveUp = (index: number) => {
    const next = [...menu];
    [next[index - 1], next[index]] = [next[index], next[index - 1]];
    put(next, menu[index]);
  };

  return (
    <AppShell
      title={t("appShell.phoneMenu.edit")}
      right={
        <Button
          variant="ghost"
          className="-mr-2 h-11 shrink-0 px-3 text-sm"
          disabled={isDefault}
          onClick={() => writePhoneMenu(PHONE_MENU_DEFAULT)}
        >
          {t("appShell.phoneMenu.reset")}
        </Button>
      }
    >
      <div ref={listRef} className="flex flex-col gap-5">
        <section className="flex flex-col gap-1.5">
          <h2 className="px-4 text-sm font-semibold text-foreground">
            {t("appShell.phoneMenu.shown")}
            <span className="ml-2 text-xs font-normal text-muted-foreground tabular-nums">
              {`${menu.length}/${PHONE_MENU_MAX}`}
            </span>
          </h2>
          {shown.length > 0 ? (
            <div className={CARD}>
              {shown.map((entry, index) => {
                const name = t(entry.labelKey);
                return (
                  <Row key={entry.key} entry={entry} name={name}>
                    {index > 0 ? (
                      <RowButton
                        label={t("appShell.phoneMenu.moveUp", { name })}
                        onClick={() => moveUp(index)}
                      >
                        <ArrowUp aria-hidden="true" />
                      </RowButton>
                    ) : null}
                    <RowButton
                      label={t("appShell.phoneMenu.remove", { name })}
                      onClick={() =>
                        put(
                          menu.filter((key) => key !== entry.key),
                          entry.key,
                        )
                      }
                    >
                      <Minus aria-hidden="true" />
                    </RowButton>
                  </Row>
                );
              })}
            </div>
          ) : (
            <p className="px-4 text-sm text-muted-foreground">
              {t("appShell.phoneMenu.none")}
            </p>
          )}
        </section>
        <section className="flex flex-col gap-1.5">
          <h2 className="px-4 text-sm font-semibold text-foreground">
            {t("appShell.phoneMenu.underMore")}
          </h2>
          <div className={CARD}>
            {rest.map((entry) => {
              const name = t(entry.labelKey);
              return (
                <Row key={entry.key} entry={entry} name={name}>
                  <RowButton
                    label={
                      full
                        ? t("appShell.phoneMenu.addFull", {
                            name,
                            max: PHONE_MENU_MAX,
                          })
                        : t("appShell.phoneMenu.add", { name })
                    }
                    disabled={full}
                    onClick={() => put([...menu, entry.key], entry.key)}
                  >
                    <Plus aria-hidden="true" />
                  </RowButton>
                </Row>
              );
            })}
          </div>
        </section>
      </div>
    </AppShell>
  );
}

function Row({
  entry,
  name,
  children,
}: {
  entry: Destination;
  name: string;
  children: ReactNode;
}) {
  return (
    <div
      data-key={entry.key}
      className="flex min-h-12 min-w-0 items-center gap-3 pr-1 pl-3"
    >
      <entry.Icon
        className="size-5 shrink-0 text-muted-foreground"
        aria-hidden="true"
      />
      <span className="min-w-0 flex-1 truncate text-sm text-foreground">
        {name}
      </span>
      {children}
    </div>
  );
}

function RowButton({
  label,
  disabled,
  onClick,
  children,
}: {
  label: string;
  disabled?: boolean;
  onClick: () => void;
  children: ReactNode;
}) {
  return (
    <Button
      variant="ghost"
      size="icon"
      className="size-11 rounded-full"
      aria-label={label}
      disabled={disabled}
      onClick={onClick}
    >
      {children}
    </Button>
  );
}

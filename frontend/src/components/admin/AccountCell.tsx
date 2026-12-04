import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";

import { cn } from "@agentre-hub/agentre-ui";

/** 账号格：头像、名字、邮箱，自己带「· 你」。整格可点进详情时传 `to`。 */
export function AccountCell({
  name,
  email,
  avatarUrl,
  to,
  self = false,
}: {
  name: string;
  email: string;
  avatarUrl?: string;
  to?: string;
  self?: boolean;
}) {
  const { t } = useTranslation();
  const body = (
    <span className="flex min-w-0 items-center gap-2.5">
      {avatarUrl ? (
        <img
          src={avatarUrl}
          alt=""
          aria-hidden="true"
          className="size-7 shrink-0 rounded-full object-cover"
          draggable={false}
        />
      ) : (
        <span
          aria-hidden="true"
          className={cn(
            "flex size-7 shrink-0 items-center justify-center rounded-full",
            "bg-primary-soft text-xs font-semibold text-primary-text",
          )}
        >
          {name.charAt(0)}
        </span>
      )}
      <span className="flex min-w-0 flex-col">
        <span className="flex min-w-0 items-center gap-1.5">
          <span className="truncate text-aux font-semibold text-foreground">
            {name}
          </span>
          {self ? (
            <span className="shrink-0 text-2xs text-muted-foreground">
              {t("adminShell.common.self")}
            </span>
          ) : null}
        </span>
        <span className="truncate text-2xs text-muted-foreground">{email}</span>
      </span>
    </span>
  );

  if (!to) return body;
  return (
    <Link
      to={to}
      className="block min-w-0 cursor-pointer rounded-sm outline-none hover:underline focus-visible:focus-outline"
    >
      {body}
    </Link>
  );
}

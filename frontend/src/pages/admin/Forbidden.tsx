import { ShieldAlert } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";

import { Button } from "@agentre-hub/agentre-ui";
import AppShell from "@/components/AppShell";
import { EmptyState } from "@/components/console";

/**
 * 非管理员进 /admin：留在控制台外壳里，给一个 403 空态和回控制台的按钮。
 * 不画管理导航（规格「管理员与入口」）。
 */
export default function Forbidden() {
  const { t } = useTranslation();
  return (
    <AppShell title={t("adminShell.forbidden.title")}>
      <div className="mx-auto flex w-full max-w-[1200px] flex-col pt-16">
        <EmptyState
          testId="admin-forbidden"
          icon={ShieldAlert}
          tone="warn"
          title={t("adminShell.forbidden.title")}
          body={t("adminShell.forbidden.body")}
          action={
            <Button asChild>
              <Link to="/overview">{t("adminShell.forbidden.action")}</Link>
            </Button>
          }
        />
      </div>
    </AppShell>
  );
}

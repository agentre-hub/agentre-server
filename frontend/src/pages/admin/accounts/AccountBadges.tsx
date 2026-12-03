import { useTranslation } from "react-i18next";

import { StatusMark } from "@/components/console";

/** 账号状态标记：列表与详情共用同一条，避免两处各写一份文案映射。 */
export function StatusBadge({ status }: { status: "active" | "banned" }) {
  const { t } = useTranslation();
  return (
    <StatusMark
      tone={status === "banned" ? "error" : "running"}
      label={t(
        status === "banned"
          ? "adminAccounts.status.banned"
          : "adminAccounts.status.active",
      )}
    />
  );
}

/** 管理员标记（Pencil 的角色胶囊）。非管理员不占位。 */
export function AdminBadge() {
  const { t } = useTranslation();
  return (
    <span className="rounded-md bg-primary-soft px-1.5 py-0.5 text-2xs font-semibold text-primary-text">
      {t("adminAccounts.role.admin")}
    </span>
  );
}

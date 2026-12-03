import { useTranslation } from "react-i18next";

import AdminShell from "./AdminShell";

/** 审计日志（占位）：后续任务在这里接 /v1/admin/audit。 */
export default function Audit() {
  const { t } = useTranslation();
  return <AdminShell title={t("adminAudit.title")} />;
}

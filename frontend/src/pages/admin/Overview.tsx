import { useTranslation } from "react-i18next";

import AdminShell from "./AdminShell";

/** 概览（占位）：后续任务在这里接 /v1/admin/overview/*。 */
export default function Overview() {
  const { t } = useTranslation();
  return <AdminShell title={t("adminOverview.title")} />;
}

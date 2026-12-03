import { useTranslation } from "react-i18next";

import AdminShell from "./AdminShell";

/** 用量（占位）：合计与占用最多的账号由后续任务接进来。 */
export default function Usage() {
  const { t } = useTranslation();
  return <AdminShell title={t("adminUsage.title")} />;
}

import { useTranslation } from "react-i18next";

import AdminShell from "../AdminShell";

/** 设置（占位）：五个分节由后续任务接在 settings/ 下。 */
export default function Settings() {
  const { t } = useTranslation();
  return <AdminShell title={t("adminSettings.title")} />;
}

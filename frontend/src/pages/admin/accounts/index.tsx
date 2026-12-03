import { useTranslation } from "react-i18next";

import AdminShell from "../AdminShell";

/** 账号（占位）：列表与详情由后续任务接在 accounts/ 下。 */
export default function Accounts() {
  const { t } = useTranslation();
  return <AdminShell title={t("adminAccounts.title")} />;
}

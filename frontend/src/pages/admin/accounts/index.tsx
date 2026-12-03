import { useTranslation } from "react-i18next";
import { useParams } from "react-router-dom";

import AdminShell from "../AdminShell";
import AccountsList from "./AccountsList";

/** 账号页：列表先落地；详情与操作由后续任务接在右侧面板里。 */
export default function Accounts() {
  const { t } = useTranslation();
  const { id } = useParams<{ id?: string }>();
  const selectedId =
    id !== undefined && Number.isFinite(Number(id)) ? Number(id) : null;

  return (
    <AdminShell title={t("adminAccounts.title")}>
      <AccountsList selectedId={selectedId} />
    </AdminShell>
  );
}

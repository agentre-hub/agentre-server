import { useTranslation } from "react-i18next";

import AdminShell from "./AdminShell";

/** 连接（占位）：端口转发与个人令牌由后续任务接进来。 */
export default function Connections() {
  const { t } = useTranslation();
  return <AdminShell title={t("adminConnections.title")} />;
}

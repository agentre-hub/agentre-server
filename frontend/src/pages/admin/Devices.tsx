import { useTranslation } from "react-i18next";

import AdminShell from "./AdminShell";

/** 设备（占位）：后续任务在这里接 /v1/admin/devices。 */
export default function Devices() {
  const { t } = useTranslation();
  return <AdminShell title={t("adminDevices.title")} />;
}

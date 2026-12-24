import { useTranslation } from "react-i18next";

import AppShell from "@/components/AppShell";

/** 控制台首页（规格 2026-12-23「首页」）。各块内容尚未接上，先只有壳与标题。 */
export default function Home() {
  const { t } = useTranslation();
  return <AppShell title={t("nav.home")}>{null}</AppShell>;
}

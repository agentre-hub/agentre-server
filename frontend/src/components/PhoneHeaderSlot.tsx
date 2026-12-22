/**
 * 手机页头的插槽：共享页面（审阅、应用、插件、市场）只说页头里有什么——名字、有没有上一层、
 * 右侧操作——由这里统一画成 `PhonePageHeader`。桌面宽度不给插槽，页面照旧在正文里画。
 *
 * 用它的页面给 `AppShell` 传 `ownHeader` 与 `ownStrip`（只在手机上），否则会有两条页头。
 */
import * as React from "react";
import { ChevronLeft } from "lucide-react";
import { useTranslation } from "react-i18next";
import {
  PageHeaderSlotProvider,
  type PageHeaderSlotProps,
} from "@agentre-hub/agentre-ui";

import { IdentityUnstableStrip } from "@/components/AppShell";
import { MobileNavButton } from "@/components/console";
import {
  PhoneHeaderButton,
  PhonePageHeader,
} from "@/components/PhonePageHeader";
import { useIsMobile } from "@/components/use-is-mobile";
import { useMe } from "@/hooks/use-me";

interface PhoneSlotHeaderProps extends PageHeaderSlotProps {
  testId?: string;
  /** 页头正下方、滚动区之外的内容（宿主自己的提示条）。 */
  below?: React.ReactNode;
}

/** 共享页面自己还没画出来时（等目标加载），宿主直接用它占住页头。 */
export function PhoneSlotHeader({
  title,
  onBack,
  actions,
  testId,
  below,
}: PhoneSlotHeaderProps) {
  const { t } = useTranslation();
  const { status } = useMe();
  return (
    <>
      <PhonePageHeader
        testId={testId}
        leading={
          onBack ? (
            <PhoneHeaderButton
              edge="start"
              aria-label={t("appShell.drawer.back")}
              onClick={onBack}
            >
              <ChevronLeft className="size-5" aria-hidden="true" />
            </PhoneHeaderButton>
          ) : (
            <MobileNavButton />
          )
        }
        title={title}
        trailing={actions}
      />
      {status === "unstable" ? <IdentityUnstableStrip /> : null}
      {below}
    </>
  );
}

export function PhoneHeaderSlot({
  testId,
  below,
  children,
}: {
  testId?: string;
  below?: React.ReactNode;
  children: React.ReactNode;
}) {
  const isMobile = useIsMobile();
  return (
    <PageHeaderSlotProvider
      render={
        isMobile
          ? (header) => (
              <PhoneSlotHeader {...header} testId={testId} below={below} />
            )
          : null
      }
    >
      {children}
    </PageHeaderSlotProvider>
  );
}

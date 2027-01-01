import { Button } from "@agentre-hub/agentre-ui";
import { RotateCw, TriangleAlert } from "lucide-react";
import { useTranslation } from "react-i18next";

import { reloadPage } from "@/hooks/use-update-available";

/**
 * 输入框分包不在手上时摆在它位置上的那一条。
 *
 * 还在路上：与空输入框等高的占位（手机是 48px 的胶囊），否则那一带会先塌下去再弹回来。没取到：说清楚并给
 * 「重新加载」。重新加载而不是原地重取，理由同 `lazyPage`：多半是撞上了换版本，旧外壳
 * 引用的分包已经不在了。写到一半的草稿存在本机，重新加载不丢。
 */
export function ComposerFallback({ failed }: { failed: boolean }) {
  const { t } = useTranslation();
  if (!failed) {
    return (
      <div
        aria-hidden="true"
        data-testid="composer-loading"
        className="h-12 rounded-3xl bg-field-fill md:h-[86px] md:rounded-lg"
      />
    );
  }
  return (
    <div
      role="alert"
      className="flex min-h-12 items-center gap-2 rounded-3xl bg-field-fill py-1 pr-1 pl-3.5 text-sm md:min-h-[86px] md:rounded-lg md:pr-3.5"
    >
      <TriangleAlert
        aria-hidden="true"
        className="size-4 shrink-0 text-status-waiting-text"
      />
      <span className="min-w-0 flex-1">{t("session.compose.loadFailed")}</span>
      <Button
        type="button"
        variant="outline"
        className="h-11 shrink-0 rounded-3xl px-4 md:rounded-md"
        onClick={reloadPage}
      >
        <RotateCw aria-hidden="true" className="size-4" />
        {t("common.reload")}
      </Button>
    </div>
  );
}

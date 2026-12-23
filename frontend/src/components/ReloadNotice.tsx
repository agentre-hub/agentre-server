import { RotateCw, TriangleAlert } from "lucide-react";
import { useTranslation } from "react-i18next";

import { Button, cn } from "@agentre-hub/agentre-ui";
import { EmptyState } from "@/components/console";
import { reloadPage } from "@/hooks/use-update-available";

/**
 * 「只能重新加载」的那一屏，三处共用、长得一样：页面渲染出错、整个界面出错、按路由切
 * 出去的分包没取到。原始错误（英文、组件名）不直接贴出来，收在可展开的详情里。
 */
export function ReloadNotice({
  title,
  body,
  detail,
  fullScreen = false,
}: {
  title: string;
  body?: string;
  detail?: string;
  /** 外面没有外壳时铺满视口。 */
  fullScreen?: boolean;
}) {
  const { t } = useTranslation();
  return (
    <div
      role="alert"
      className={cn(
        "flex flex-col items-center justify-center",
        fullScreen
          ? "fixed inset-0 overflow-y-auto bg-sheet px-6"
          : "min-h-full",
      )}
    >
      <EmptyState
        icon={TriangleAlert}
        tone="warn"
        title={title}
        body={body}
        action={
          <Button type="button" className="h-11 px-5" onClick={reloadPage}>
            <RotateCw className="size-4" aria-hidden="true" />
            {t("common.reload")}
          </Button>
        }
      />
      {detail ? (
        <details className="w-full max-w-xl text-xs text-muted-foreground">
          <summary className="flex min-h-11 cursor-pointer items-center justify-center rounded-md outline-none hover:text-foreground focus-visible:focus-outline">
            {t("common.crash.detail")}
          </summary>
          <pre className="max-h-60 overflow-auto rounded-lg bg-field-fill p-3 text-left font-mono text-2xs break-words whitespace-pre-wrap text-foreground">
            {detail}
          </pre>
        </details>
      ) : null}
    </div>
  );
}

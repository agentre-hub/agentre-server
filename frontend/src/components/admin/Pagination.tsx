import { ChevronLeft, ChevronRight } from "lucide-react";
import { useTranslation } from "react-i18next";

import { Button } from "@agentre-hub/agentre-ui";

/**
 * 服务端分页的底栏：一段范围 + 上一页 / 下一页。
 *
 * 没有页号跳转——页号已经在中间显示，但账号、设备这些列表一次只翻前几页的规模；
 * 少一个输入框就少一处要校验的状态。
 */
export function Pagination({
  page,
  pageSize,
  total,
  onPage,
}: {
  page: number;
  pageSize: number;
  total: number;
  onPage: (page: number) => void;
}) {
  const { t } = useTranslation();
  const pages = Math.max(1, Math.ceil(total / pageSize));
  const from = total === 0 ? 0 : (page - 1) * pageSize + 1;
  const to = Math.min(total, page * pageSize);

  return (
    <nav
      aria-label={t("adminShell.pagination.label")}
      className="flex items-center justify-end gap-2 px-1 pt-3"
    >
      <span className="text-xs text-muted-foreground">
        {t("adminShell.pagination.range", { from, to, total })}
      </span>
      <Button
        variant="ghost"
        size="icon-sm"
        disabled={page <= 1}
        onClick={() => onPage(page - 1)}
        aria-label={t("adminShell.pagination.prev")}
      >
        <ChevronLeft aria-hidden="true" />
      </Button>
      <span className="min-w-12 text-center font-mono text-xs text-foreground">
        {page} / {pages}
      </span>
      <Button
        variant="ghost"
        size="icon-sm"
        disabled={page >= pages}
        onClick={() => onPage(page + 1)}
        aria-label={t("adminShell.pagination.next")}
      >
        <ChevronRight aria-hidden="true" />
      </Button>
    </nav>
  );
}

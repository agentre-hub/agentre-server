/**
 * 控制台的审阅页面（`/reviews` 与 `/reviews/:id`）。
 *
 * 与桌面端共用 `@agentre-hub/agentre-ui` 的 `ReviewListPage` / `ReviewDetailPage`：
 * - 外面包 `ReviewHost`（机器显示为设备名、Markdown 的转录端口），与对话侧边同一层；
 * - 窄屏的页头由共享页面交代内容，这里经 `PhoneHeaderSlot` 画。
 */
import * as React from "react";
import { useTranslation } from "react-i18next";
import { useParams, useSearchParams } from "react-router-dom";
import {
  ReviewDetailPage,
  ReviewListPage,
  type ReviewListFilters,
} from "@agentre-hub/agentre-ui";

import AppShell from "@/components/AppShell";
import { useMobileBack } from "@/components/console";
import { PhoneHeaderSlot } from "@/components/PhoneHeaderSlot";
import { ReviewHost, useReviewNav } from "@/components/reviews/ReviewHost";
import { useIsMobile } from "@/components/use-is-mobile";
import { useKeptState } from "@/lib/keptState";
import { createWebReviewPorts } from "@/lib/reviewPorts";

/** 差异从别的机器经中继取回来，可能要等上一阵；超过这么久就不再等。 */
const FILE_WAIT_MS = 60_000;
/** 找到之后上面的内容还会陆续撑开，位置稳住这么几拍才算滚到。 */
const FILE_CALM_TICKS = 5;

/**
 * 带着 `?file=` 进来（对话侧边点开一个代码文件）：等那个文件画出来，滚到它。
 * 用户自己动了（滚、按、点）就作罢。
 */
function useScrollToReviewFile(id: string | undefined, file: string | null) {
  React.useEffect(() => {
    if (!id || !file) return;
    const selector = `[data-review-file="${CSS.escape(file)}"]`;
    const until = Date.now() + FILE_WAIT_MS;
    const events = ["wheel", "pointerdown", "keydown", "touchstart"] as const;
    let calm = 0;
    let last = Number.NaN;
    const timer = window.setInterval(() => {
      if (Date.now() >= until) return stop();
      const el = document.querySelector(selector);
      if (!el) return;
      calm = Math.abs(el.getBoundingClientRect().top - last) < 1 ? calm + 1 : 0;
      if (calm === 0) el.scrollIntoView({ block: "start" });
      last = el.getBoundingClientRect().top;
      if (calm >= FILE_CALM_TICKS) stop();
    }, 100);
    function stop() {
      window.clearInterval(timer);
      for (const ev of events) window.removeEventListener(ev, stop, true);
    }
    for (const ev of events)
      window.addEventListener(ev, stop, { capture: true, passive: true });
    return stop;
  }, [id, file]);
}

export default function Reviews() {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  // 手机上切到别的页再回来，筛选还在；桌面每次从「全部」开始。
  const filterState = useKeptState<ReviewListFilters>(
    isMobile ? "reviews.filters" : null,
    () => ({ status: "all", projectId: null }),
  );
  const { id } = useParams<{ id?: string }>();
  const [searchParams] = useSearchParams();
  const fileParam = searchParams.get("file");
  const initialTab =
    searchParams.get("tab") === "files" || Boolean(fileParam)
      ? "files"
      : "overview";

  useScrollToReviewFile(id, fileParam);

  const ports = React.useMemo(() => createWebReviewPorts(), []);

  const baseNav = useReviewNav();
  const back = useMobileBack();
  // 手机上页头的返回与系统返回同一条路：退一格，不再压一条列表。
  const nav = React.useMemo(
    () => (isMobile ? { ...baseNav, toList: () => back("/reviews") } : baseNav),
    [back, baseNav, isMobile],
  );

  return (
    <AppShell
      title={t("reviews.title")}
      flush
      ownHeader={isMobile}
      ownStrip={isMobile}
    >
      <ReviewHost>
        <div
          data-testid="reviews-page"
          className="flex h-full min-h-0 min-w-0 flex-col"
        >
          <PhoneHeaderSlot testId="reviews-mobile-header">
            <div className="min-h-0 min-w-0 flex-1 overflow-hidden">
              {id ? (
                <ReviewDetailPage
                  key={`${id}:${initialTab}:${fileParam ?? ""}`}
                  id={id}
                  ports={ports}
                  nav={nav}
                  initialTab={initialTab}
                  className="h-full"
                />
              ) : (
                <ReviewListPage
                  ports={ports}
                  nav={nav}
                  filterState={filterState}
                  // 页名已经在页头上（桌面顶栏、手机页头都有）。
                  hideTitle
                  className="h-full"
                />
              )}
            </div>
          </PhoneHeaderSlot>
        </div>
      </ReviewHost>
    </AppShell>
  );
}

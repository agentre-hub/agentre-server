/**
 * 控制台的审阅页面（`/reviews` 与 `/reviews/:id`）。
 *
 * 与桌面端共用 `@agentre-hub/agentre-ui` 的 `ReviewListPage` / `ReviewDetailPage`：
 * - 包一层 `ReviewViewerContext`（`localIsViewer: false`，把桌面机器显示为设备名而非「本机」）；
 * - 包一层 `TranscriptPortsProvider`（审阅详情中的 Markdown 渲染依赖它）；
 * - 窄屏使用 `PhonePageHeader` + `MobileNavButton`（参照 `pages/Issues.tsx`）。
 */
import * as React from "react";
import { useTranslation } from "react-i18next";
import { useNavigate, useParams } from "react-router-dom";
import {
  ReviewDetailPage,
  ReviewListPage,
  ReviewViewerContext,
  TranscriptPortsProvider,
  type ReviewNav,
  type TranscriptPorts,
} from "@agentre-hub/agentre-ui";

import AppShell, { IdentityUnstableStrip } from "@/components/AppShell";
import { MobileNavButton } from "@/components/console";
import { PhonePageHeader } from "@/components/PhonePageHeader";
import { useIsMobile } from "@/components/use-is-mobile";
import { useMe } from "@/hooks/use-me";
import { createWebReviewPorts } from "@/lib/reviewPorts";
import { createServerTranscriptPorts } from "@/lib/transcriptPorts";

const REVIEW_VIEWER = { localIsViewer: false };

const REVIEW_TRANSCRIPT_PORTS: TranscriptPorts = createServerTranscriptPorts({
  submitToolPermission: () => {
    throw new Error("Review markdown rendered read-only");
  },
  submitAnswer: () => {
    throw new Error("Review markdown rendered read-only");
  },
  submitToolApproval: () => {
    throw new Error("Review markdown rendered read-only");
  },
});

export default function Reviews() {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  const { status: identityStatus } = useMe();
  const navigate = useNavigate();
  const { id } = useParams<{ id?: string }>();

  const ports = React.useMemo(() => createWebReviewPorts(), []);

  const nav = React.useMemo<ReviewNav>(
    () => ({
      toList: () => navigate("/reviews"),
      toDetail: (reviewId) =>
        navigate(`/reviews/${encodeURIComponent(reviewId)}`),
      openSession: (sessionId) =>
        navigate(`/chat/${encodeURIComponent(sessionId)}`),
      openTask: (taskId) =>
        navigate(`/issues?task=${encodeURIComponent(taskId)}`),
    }),
    [navigate],
  );

  return (
    <AppShell
      title={t("reviews.title")}
      flush
      ownHeader={isMobile}
      ownStrip={isMobile}
    >
      <ReviewViewerContext.Provider value={REVIEW_VIEWER}>
        <TranscriptPortsProvider ports={REVIEW_TRANSCRIPT_PORTS}>
          <div
            data-testid="reviews-page"
            className="flex h-full min-h-0 min-w-0 flex-col"
          >
            {isMobile ? (
              <>
                <PhonePageHeader
                  testId="reviews-mobile-header"
                  leading={<MobileNavButton />}
                  title={t("reviews.title")}
                />
                {identityStatus === "unstable" ? (
                  <IdentityUnstableStrip />
                ) : null}
              </>
            ) : null}

            <div className="min-h-0 min-w-0 flex-1 overflow-hidden">
              {id ? (
                <ReviewDetailPage
                  id={id}
                  ports={ports}
                  nav={nav}
                  className="h-full"
                />
              ) : (
                <ReviewListPage
                  ports={ports}
                  nav={nav}
                  hideTitle={!isMobile}
                  className="h-full"
                />
              )}
            </div>
          </div>
        </TranscriptPortsProvider>
      </ReviewViewerContext.Provider>
    </AppShell>
  );
}

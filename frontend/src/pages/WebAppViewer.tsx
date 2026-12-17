/**
 * 网页应用的独立新标签页隔离查看器（`/apps/web/:appId`）。
 *
 * 在共享 `SandboxFrame`（两层无同源权限隔离框）中全视口渲染已同步的网页应用；
 * 网页内按钮触发 `sendMessage` 时写入新对话草稿并跳转到 `/chat`，由用户选 Agent 后发送。
 */
import * as React from "react";
import { ArrowLeft } from "lucide-react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { Button, SandboxFrame, Skeleton } from "@agentre-hub/agentre-ui";

import { appDetailPath } from "@/lib/appRoutes";
import { fetchWorkspaceWebApps, type WorkspaceWebAppRow } from "@/lib/appsPort";
import { draftStore, NEW_CONVERSATION_DRAFT_KEY } from "@/lib/drafts";

export default function WebAppViewer() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const { appId } = useParams<{ appId: string }>();

  const [reloadTick, setReloadTick] = React.useState(0);
  const [loadedKey, setLoadedKey] = React.useState<string | null>(null);
  const [app, setApp] = React.useState<WorkspaceWebAppRow | null>(null);
  const [error, setError] = React.useState(false);

  const requestKey = `${appId ?? ""}#${reloadTick}`;

  React.useEffect(() => {
    let cancelled = false;
    void fetchWorkspaceWebApps()
      .then((rows) => {
        if (cancelled) return;
        const found = rows.find((r) => r.sync_id === appId) ?? null;
        setApp(found);
        setError(false);
        setLoadedKey(requestKey);
      })
      .catch(() => {
        if (cancelled) return;
        setError(true);
        setLoadedKey(requestKey);
      });
    return () => {
      cancelled = true;
    };
  }, [appId, requestKey]);

  const loading = loadedKey !== requestKey;

  const handleMessage = React.useCallback(
    async (text: string) => {
      const sourceName = (app?.payload.name || appId || "").trim();
      const existing = await draftStore.get(NEW_CONVERSATION_DRAFT_KEY);
      const nextText = existing?.text ? `${existing.text}\n${text}` : text;
      await draftStore.put(NEW_CONVERSATION_DRAFT_KEY, {
        text: nextText,
        images: existing?.images ?? [],
        ...(sourceName ? { source: sourceName } : {}),
      });
      toast.info(
        t("apps.webViewer.composerFilled", {
          name: sourceName,
        }),
      );
      navigate("/chat?compose=1");
    },
    [app, appId, navigate, t],
  );

  return (
    <div className="flex h-dvh min-h-0 w-full flex-col bg-sheet text-foreground">
      <header className="flex h-12 shrink-0 items-center gap-3 bg-chrome px-4">
        <Button asChild size="sm" variant="ghost" className="h-8 text-xs">
          <Link to={app ? appDetailPath(app.sync_id) : "/apps"}>
            <ArrowLeft className="size-3.5" aria-hidden="true" />
            {t("apps.webViewer.backToApps")}
          </Link>
        </Button>
        <h1 className="min-w-0 flex-1 truncate text-sm font-semibold">
          {app?.payload.name || ""}
        </h1>
      </header>

      <main className="flex min-h-0 flex-1 flex-col overflow-y-auto px-4 py-4 sm:px-6">
        {loading ? (
          <div
            aria-busy="true"
            className="mx-auto flex w-full max-w-[920px] flex-col gap-3"
          >
            <Skeleton className="h-6 w-48" />
            <Skeleton className="h-64 w-full rounded-lg" />
          </div>
        ) : error ? (
          <div
            role="alert"
            className="mx-auto flex max-w-md flex-col items-center gap-3 py-16 text-center text-xs text-destructive-text"
          >
            <p>{t("apps.webViewer.loadFailed")}</p>
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => setReloadTick((n) => n + 1)}
            >
              {t("apps.webViewer.retry")}
            </Button>
          </div>
        ) : !app ? (
          <div className="mx-auto flex max-w-md flex-col items-center gap-3 py-16 text-center text-xs text-muted-foreground">
            <p>{t("apps.webViewer.notFound")}</p>
            <Button asChild size="sm" variant="outline">
              <Link to="/apps">{t("apps.webViewer.backToApps")}</Link>
            </Button>
          </div>
        ) : (
          <SandboxFrame
            html={app.payload.html ?? ""}
            title={app.payload.name || app.sync_id}
            minHeight={320}
            className="flex w-full flex-[1_0_auto] flex-col [&>iframe]:flex-[1_0_auto]"
            onMessage={(text) => void handleMessage(text)}
            onOpenLink={(url) => {
              window.open(url, "_blank", "noopener,noreferrer");
            }}
          />
        )}
      </main>
    </div>
  );
}

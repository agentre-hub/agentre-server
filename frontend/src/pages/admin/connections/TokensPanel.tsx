import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import { KeyRound } from "lucide-react";
import { toast } from "sonner";

import {
  Button,
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
  cn,
} from "@agentre-hub/agentre-ui";

import {
  AccountCell,
  Pagination,
  formatDate,
  formatRelativeTime,
  useAdminQuery,
} from "@/components/admin";
import { CardLoadError, EmptyState } from "@/components/console";

import {
  fetchTokens,
  revokeToken,
  type PersonalTokenItem,
  type TokensResponse,
} from "./api";
import { ActionCell, ConnectionsSkeleton, TD, TH } from "./table";

const PAGE_SIZE = 20;

/**
 * 连接 · 个人令牌（规格「连接」）：名称、账号、创建、最后使用、到期；「撤销」让正在
 * 用这枚令牌的客户端立刻失去访问权限。从未使用与不过期各有一句诚实的说法，不显示
 * 空单元格。
 */
export default function TokensPanel({
  page,
  onPage,
}: {
  page: number;
  onPage: (page: number) => void;
}) {
  const { t, i18n } = useTranslation();
  const fetcher = useCallback(() => fetchTokens(page, PAGE_SIZE), [page]);
  const { data, error, loading, reload } = useAdminQuery<TokensResponse>(
    fetcher,
    [fetcher],
  );

  const [revoking, setRevoking] = useState<PersonalTokenItem | null>(null);
  const [busy, setBusy] = useState(false);
  const [revokeError, setRevokeError] = useState<string | null>(null);

  const openRevoke = useCallback((item: PersonalTokenItem) => {
    setRevokeError(null);
    setRevoking(item);
  }, []);

  const dismissRevoke = useCallback(() => {
    if (busy) return;
    setRevoking(null);
    setRevokeError(null);
  }, [busy]);

  const submitRevoke = async () => {
    if (!revoking) return;
    setBusy(true);
    setRevokeError(null);
    const name = revoking.name;
    try {
      await revokeToken(revoking.id);
      toast.success(t("adminConnections.tokens.revoked", { name }));
      setRevoking(null);
      reload();
    } catch {
      setRevokeError(t("adminConnections.tokens.revokeFailed"));
    } finally {
      setBusy(false);
    }
  };

  if (error) {
    return (
      <CardLoadError
        error={error}
        what={t("adminConnections.tokens.loadFailed")}
        onRetry={reload}
        retryDisabled={loading}
      />
    );
  }

  if (!data) {
    return <ConnectionsSkeleton testId="tokens-skeleton" />;
  }

  const items = data.items;

  return (
    <div aria-busy={loading || undefined} className="flex flex-col gap-1">
      {items.length === 0 ? (
        <div className="rounded-lg bg-field-fill">
          <EmptyState
            icon={KeyRound}
            testId="tokens-empty"
            title={t("adminConnections.tokens.empty.title")}
            body={t("adminConnections.tokens.empty.body")}
          />
        </div>
      ) : (
        <Table data-testid="tokens-table">
          <TableHeader>
            <TableRow>
              <TableHead className={TH}>
                {t("adminConnections.tokens.columns.name")}
              </TableHead>
              <TableHead className={TH}>
                {t("adminConnections.tokens.columns.account")}
              </TableHead>
              <TableHead className={TH}>
                {t("adminConnections.tokens.columns.created")}
              </TableHead>
              <TableHead className={TH}>
                {t("adminConnections.tokens.columns.lastUsed")}
              </TableHead>
              <TableHead className={TH}>
                {t("adminConnections.tokens.columns.expires")}
              </TableHead>
              <TableHead className={cn(TH, "w-24")} />
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map((item) => (
              <TableRow key={item.id} data-testid={`token-row-${item.id}`}>
                <TableCell className={cn(TD, "max-w-[260px]")}>
                  <span className="flex min-w-0 items-center gap-2">
                    <KeyRound
                      aria-hidden="true"
                      className="size-3.5 shrink-0 text-decorative-foreground"
                    />
                    <span className="truncate font-mono font-medium text-foreground">
                      {item.name}
                    </span>
                  </span>
                </TableCell>
                <TableCell className={cn(TD, "max-w-[220px]")}>
                  <AccountCell
                    name={item.account.name}
                    email={item.account.email}
                    to={`/admin/accounts/${item.account.id}`}
                  />
                </TableCell>
                <TableCell className={cn(TD, "text-muted-foreground")}>
                  {formatDate(item.created_at, i18n.language)}
                </TableCell>
                <TableCell className={cn(TD, "text-muted-foreground")}>
                  {item.last_used_at > 0
                    ? formatRelativeTime(item.last_used_at, i18n.language)
                    : t("adminConnections.tokens.neverUsed")}
                </TableCell>
                <TableCell className={cn(TD, "text-muted-foreground")}>
                  {item.expires_at > 0
                    ? formatDate(item.expires_at, i18n.language)
                    : t("adminConnections.tokens.neverExpires")}
                </TableCell>
                <ActionCell>
                  <Button
                    variant="ghost"
                    size="xs"
                    className="text-destructive-text"
                    onClick={() => openRevoke(item)}
                  >
                    {t("adminConnections.tokens.revoke")}
                  </Button>
                </ActionCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}

      {items.length > 0 ? (
        <Pagination
          page={page}
          pageSize={PAGE_SIZE}
          total={data.total}
          onPage={onPage}
        />
      ) : null}

      <DialogShell
        open={revoking !== null}
        onOpenChange={(next) => (next ? undefined : dismissRevoke())}
        size="sm"
        danger
        busy={busy}
      >
        <DialogShellHeader
          title={
            revoking
              ? t("adminConnections.tokens.revokeTitle", {
                  name: revoking.name,
                })
              : ""
          }
          danger
          onClose={dismissRevoke}
          busy={busy}
        />
        <DialogShellBody>
          <p className="text-aux leading-relaxed text-muted-foreground">
            {t("adminConnections.tokens.revokeBody")}
          </p>
        </DialogShellBody>
        <DialogShellFooter error={revokeError}>
          <Button variant="outline" disabled={busy} onClick={dismissRevoke}>
            {t("common.cancel")}
          </Button>
          <DialogShellSubmit
            variant="destructive"
            busy={busy}
            onClick={submitRevoke}
            data-testid="token-revoke-confirm"
          >
            {t("adminConnections.tokens.revokeConfirm")}
          </DialogShellSubmit>
        </DialogShellFooter>
      </DialogShell>
    </div>
  );
}

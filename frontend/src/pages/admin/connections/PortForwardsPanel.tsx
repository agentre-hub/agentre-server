import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { ArrowRightLeft } from "lucide-react";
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
  useAdminQuery,
} from "@/components/admin";
import { CardLoadError, EmptyState } from "@/components/console";

import {
  closePortForward,
  fetchPortForwards,
  type PortForwardItem,
  type PortForwardsResponse,
} from "./api";
import { ActionCell, ConnectionsSkeleton, TD, TH } from "./table";

const PAGE_SIZE = 20;

/** 转发域有两种写法：`fw.example.com` 与 `*-fw.example.com`（前缀顶替星号）。 */
function addressOf(item: PortForwardItem, baseDomain: string): string {
  return baseDomain.startsWith("*")
    ? `${item.prefix}${baseDomain.slice(1)}`
    : `${item.prefix}.${baseDomain}`;
}

/**
 * 连接 · 端口转发（规格「连接」）：地址 `<前缀>.<转发域>`、账号、设备、创建时间；
 * 「关闭」删掉这条链接，已打开的转发页随之失效。转发域未设置时整页只说「端口转发
 * 未开启」，并给出去网络设置的入口——那时取回来的清单一定是空的。
 */
export default function PortForwardsPanel({
  page,
  onPage,
}: {
  page: number;
  onPage: (page: number) => void;
}) {
  const { t, i18n } = useTranslation();
  const fetcher = useCallback(() => fetchPortForwards(page, PAGE_SIZE), [page]);
  const { data, error, loading, reload } = useAdminQuery<PortForwardsResponse>(
    fetcher,
    [fetcher],
  );

  const [closing, setClosing] = useState<PortForwardItem | null>(null);
  const [busy, setBusy] = useState(false);
  const [closeError, setCloseError] = useState<string | null>(null);

  const openClose = useCallback((item: PortForwardItem) => {
    setCloseError(null);
    setClosing(item);
  }, []);

  const dismissClose = useCallback(() => {
    if (busy) return;
    setClosing(null);
    setCloseError(null);
  }, [busy]);

  const submitClose = async () => {
    if (!closing) return;
    setBusy(true);
    setCloseError(null);
    const address = addressOf(closing, data?.base_domain ?? "");
    try {
      await closePortForward(closing.id);
      toast.success(t("adminConnections.forwards.closed", { address }));
      setClosing(null);
      reload();
    } catch {
      setCloseError(t("adminConnections.forwards.closeFailed"));
    } finally {
      setBusy(false);
    }
  };

  if (error) {
    return (
      <CardLoadError
        error={error}
        what={t("adminConnections.forwards.loadFailed")}
        onRetry={reload}
        retryDisabled={loading}
      />
    );
  }

  if (!data) {
    return <ConnectionsSkeleton testId="portforwards-skeleton" />;
  }

  if (!data.enabled) {
    return (
      <div
        className="rounded-lg bg-field-fill"
        data-testid="portforwards-disabled"
      >
        <EmptyState
          icon={ArrowRightLeft}
          tone="warn"
          title={t("adminConnections.forwards.disabled.title")}
          body={t("adminConnections.forwards.disabled.body")}
          action={
            <Button asChild>
              <Link to="/admin/settings?section=network">
                {t("adminConnections.forwards.disabled.action")}
              </Link>
            </Button>
          }
        />
      </div>
    );
  }

  const items = data.items;
  const baseDomain = data.base_domain;

  return (
    <div aria-busy={loading || undefined} className="flex flex-col gap-1">
      {items.length === 0 ? (
        <div className="rounded-lg bg-field-fill">
          <EmptyState
            icon={ArrowRightLeft}
            testId="portforwards-empty"
            title={t("adminConnections.forwards.empty.title")}
            body={t("adminConnections.forwards.empty.body")}
          />
        </div>
      ) : (
        <Table data-testid="portforwards-table">
          <TableHeader>
            <TableRow>
              <TableHead className={TH}>
                {t("adminConnections.forwards.columns.address")}
              </TableHead>
              <TableHead className={TH}>
                {t("adminConnections.forwards.columns.account")}
              </TableHead>
              <TableHead className={TH}>
                {t("adminConnections.forwards.columns.device")}
              </TableHead>
              <TableHead className={TH}>
                {t("adminConnections.forwards.columns.created")}
              </TableHead>
              <TableHead className={cn(TH, "w-24")} />
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map((item) => {
              const address = addressOf(item, baseDomain);
              return (
                <TableRow key={item.id} data-testid={`forward-row-${item.id}`}>
                  <TableCell className={TD}>
                    <span className="font-mono text-foreground">{address}</span>
                  </TableCell>
                  <TableCell className={cn(TD, "max-w-[220px]")}>
                    <AccountCell
                      name={item.account.name}
                      email={item.account.email}
                      to={`/admin/accounts/${item.account.id}`}
                    />
                  </TableCell>
                  <TableCell className={TD}>
                    <span className="font-medium text-foreground">
                      {item.device.name}
                    </span>
                  </TableCell>
                  <TableCell className={cn(TD, "text-muted-foreground")}>
                    {formatDate(item.created_at, i18n.language)}
                  </TableCell>
                  <ActionCell>
                    <Button
                      variant="ghost"
                      size="xs"
                      className="text-destructive-text"
                      onClick={() => openClose(item)}
                    >
                      {t("adminConnections.forwards.close")}
                    </Button>
                  </ActionCell>
                </TableRow>
              );
            })}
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
        open={closing !== null}
        onOpenChange={(next) => (next ? undefined : dismissClose())}
        size="sm"
        danger
        busy={busy}
      >
        <DialogShellHeader
          title={
            closing
              ? t("adminConnections.forwards.closeTitle", {
                  address: addressOf(closing, baseDomain),
                })
              : ""
          }
          danger
          onClose={dismissClose}
          busy={busy}
        />
        <DialogShellBody>
          <p className="text-aux leading-relaxed text-muted-foreground">
            {t("adminConnections.forwards.closeBody")}
          </p>
        </DialogShellBody>
        <DialogShellFooter error={closeError}>
          <Button variant="outline" disabled={busy} onClick={dismissClose}>
            {t("common.cancel")}
          </Button>
          <DialogShellSubmit
            variant="destructive"
            busy={busy}
            onClick={submitClose}
            data-testid="forward-close-confirm"
          >
            {t("adminConnections.forwards.closeConfirm")}
          </DialogShellSubmit>
        </DialogShellFooter>
      </DialogShell>
    </div>
  );
}

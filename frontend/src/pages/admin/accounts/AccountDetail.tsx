import { useCallback, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Github, KeyRound, UserX, X } from "lucide-react";
import { toast } from "sonner";

import { Button, Skeleton, cn } from "@agentre-hub/agentre-ui";

import {
  formatBytes,
  formatDate,
  formatRelativeTime,
  useAdminQuery,
} from "@/components/admin";
import { CardLoadError, InlineEmpty } from "@/components/console";
import { useIsMobile } from "@/components/use-is-mobile";
import { ApiError } from "@/lib/api";
import { deviceKindLabel } from "@/lib/deviceKind";

import { AdminBadge, StatusBadge } from "./AccountBadges";
import AccountActions from "./AccountActions";
import ConfirmAction from "./ConfirmAction";
import {
  endAccountSession,
  fetchAccountDetail,
  revokeAccountDevice,
  revokeAccountToken,
  type AccountData,
  type AccountDevice,
  type AccountDetailResponse,
  type AccountSession,
  type AccountToken,
} from "./api";

/** 网页登录与令牌的 meta 连接符，和账号页其它地方同一份。 */
const META_SEP = " · ";

/**
 * 账号详情（task 34）：头部身份 + 登录方式 / 设备 / 网页登录 / 个人令牌 / 数据五节。
 *
 * 头部动作（封禁 / 解封、退出所有登录）由 `AccountActions` 接在动作条里（task 35），
 * ⋯ 菜单（设为 / 取消管理员、删除账号）也在那里（task 36）；设备、网页登录、个人
 * 令牌三节的每一行尾部各有一个逐条撤销（task 37，先确认再写）。
 * 写成功之后详情自己重取，`onChanged` 把列表那一行也交给上层刷新。桌面是列表右侧的
 * 面板（`onClose` 给关闭 ✕），手机是独立页（返回由外壳的页头给）。
 */
export default function AccountDetail({
  id,
  onClose,
  onBack,
  onChanged,
}: {
  id: number;
  /** 桌面面板的关闭：回到列表并保留地址栏里的筛选。 */
  onClose?: () => void;
  /** 404 的出路：回到账号列表。 */
  onBack?: () => void;
  /** 动作写成功之后：列表那一行也要重新取。 */
  onChanged?: () => void;
}) {
  const { t, i18n } = useTranslation();
  const fetcher = useCallback(() => fetchAccountDetail(id), [id]);
  const { data, error, loading, reload } = useAdminQuery<AccountDetailResponse>(
    fetcher,
    [fetcher],
  );
  const changed = useCallback(() => {
    reload();
    onChanged?.();
  }, [reload, onChanged]);
  // 删除成功之后这个账号已经不存在：回到列表并让它重新取一次。
  const deleted = useCallback(() => {
    onChanged?.();
    (onClose ?? onBack)?.();
  }, [onChanged, onClose, onBack]);

  if (error instanceof ApiError && error.status === 404) {
    return (
      <div data-testid="account-detail-not-found">
        <InlineEmpty
          icon={UserX}
          className="m-0"
          title={t("adminAccounts.detail.notFound")}
          action={
            onBack ? (
              <Button variant="outline" size="sm" onClick={onBack}>
                {t("adminAccounts.detail.back")}
              </Button>
            ) : null
          }
        />
      </div>
    );
  }

  if (error) {
    return (
      <CardLoadError
        error={error}
        what={t("adminAccounts.detail.loadFailed")}
        onRetry={reload}
        retryDisabled={loading}
      />
    );
  }

  // 契约里 account 必在；取回半份数据时停在骨架上，不拿 undefined 去渲染。
  if (!data?.account) return <DetailSkeleton />;

  const { account, data: usage } = data;

  return (
    <div data-testid="account-detail" className="flex flex-col gap-6">
      <header className="flex items-start gap-3">
        <Avatar name={account.name} url={account.avatar_url} />
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <h2 className="truncate text-prose font-semibold text-foreground">
              {account.name}
            </h2>
            {account.self ? (
              <span className="text-2xs text-muted-foreground">
                {t("adminShell.common.self")}
              </span>
            ) : null}
          </div>
          <span className="truncate text-xs text-muted-foreground">
            {account.email}
          </span>
          <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
            <StatusBadge status={account.status} />
            {account.is_admin ? <AdminBadge /> : null}
            <span className="text-2xs text-muted-foreground">
              {t("adminAccounts.detail.joined", {
                date: formatDate(account.created_at, i18n.language),
              })}
            </span>
          </div>
        </div>
        {onClose ? (
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t("adminAccounts.detail.close")}
            onClick={onClose}
          >
            <X aria-hidden="true" />
          </Button>
        ) : null}
      </header>

      {/* 动作条：封禁 / 解封、退出所有登录（task 35），⋯ 菜单（task 36）。 */}
      <div
        data-slot="account-detail-actions"
        data-testid="account-detail-actions"
        className="empty:hidden"
      >
        <AccountActions detail={data} onChanged={changed} onDeleted={deleted} />
      </div>

      <Section title={t("adminAccounts.detail.sections.login")}>
        <ul className="flex flex-col">
          <Line>
            <span className="flex items-center gap-2 text-xs text-foreground">
              <Github
                className="size-3.5 text-decorative-foreground"
                aria-hidden="true"
              />
              {t("adminAccounts.detail.github", {
                login: data.github_login,
              })}
            </span>
          </Line>
          <Line>
            <span className="flex items-center gap-2 text-xs text-foreground">
              <KeyRound
                className="size-3.5 text-decorative-foreground"
                aria-hidden="true"
              />
              {t("adminAccounts.detail.passkeys")}
              <span className="text-muted-foreground">
                {t("adminAccounts.detail.passkeysValue", {
                  count: data.passkey_count,
                })}
              </span>
            </span>
          </Line>
        </ul>
      </Section>

      <Section
        title={t("adminAccounts.detail.sections.devices")}
        count={data.devices.length}
      >
        {data.devices.length === 0 ? (
          <Empty>{t("adminAccounts.detail.noDevices")}</Empty>
        ) : (
          <ul className="flex flex-col">
            {data.devices.map((device) => (
              <DeviceLine key={device.id} device={device} onRevoked={changed} />
            ))}
          </ul>
        )}
      </Section>

      <Section
        title={t("adminAccounts.detail.sections.sessions")}
        count={data.sessions.length}
      >
        {data.sessions.length === 0 ? (
          <Empty>{t("adminAccounts.detail.noSessions")}</Empty>
        ) : (
          <ul className="flex flex-col">
            {data.sessions.map((session) => (
              <SessionLine
                key={session.handle}
                accountId={account.id}
                session={session}
                onEnded={changed}
              />
            ))}
          </ul>
        )}
      </Section>

      <Section
        title={t("adminAccounts.detail.sections.tokens")}
        count={data.tokens.length}
      >
        {data.tokens.length === 0 ? (
          <Empty>{t("adminAccounts.detail.noTokens")}</Empty>
        ) : (
          <ul className="flex flex-col">
            {data.tokens.map((token) => (
              <TokenLine key={token.id} token={token} onRevoked={changed} />
            ))}
          </ul>
        )}
      </Section>

      <Section title={t("adminAccounts.detail.sections.data")}>
        <DataGrid data={usage} />
      </Section>
    </div>
  );
}

function Avatar({ name, url }: { name: string; url: string }) {
  if (url) {
    return (
      <img
        src={url}
        alt=""
        aria-hidden="true"
        className="size-12 shrink-0 rounded-full object-cover"
        draggable={false}
      />
    );
  }
  return (
    <span
      aria-hidden="true"
      className="flex size-12 shrink-0 items-center justify-center rounded-full bg-primary-soft text-prose font-semibold text-primary-text"
    >
      {name.charAt(0)}
    </span>
  );
}

function Section({
  title,
  count,
  children,
}: {
  title: string;
  count?: number;
  children: ReactNode;
}) {
  return (
    <section className="flex min-w-0 flex-col gap-1.5">
      <h3 className="flex items-baseline gap-2 text-aux font-bold text-foreground">
        {title}
        {count === undefined ? null : (
          <span className="text-2xs font-normal text-muted-foreground">
            {count}
          </span>
        )}
      </h3>
      {children}
    </section>
  );
}

/** 一行：正文 + 右侧动作槽（撤销设备 / 退出网页登录 / 撤销令牌，task 37）。 */
function Line({
  children,
  action,
}: {
  children: ReactNode;
  action?: ReactNode;
}) {
  return (
    <li className="flex min-h-9 min-w-0 items-center gap-3">
      <div className="flex min-w-0 flex-1 flex-col">{children}</div>
      <span data-slot="account-detail-row-action" className="shrink-0">
        {action}
      </span>
    </li>
  );
}

function Empty({ children }: { children: ReactNode }) {
  return <p className="py-1.5 text-xs text-muted-foreground">{children}</p>;
}

/**
 * 一行的尾部动作（task 37）：文字按钮 → 一句后果的确认 → 写 → 成功刷新详情并
 * 弹 toast。失败的原因就在确认框里，关了它才算放弃。
 */
function RowRevoke({
  label,
  title,
  body,
  confirmLabel,
  done,
  request,
  onDone,
  testId,
}: {
  label: string;
  title: string;
  body: string;
  confirmLabel: string;
  /** 成功后的 toast。 */
  done: string;
  request: () => Promise<unknown>;
  /** 写成功：详情与列表重新取。 */
  onDone: () => void;
  testId: string;
}) {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const close = () => {
    if (busy) return;
    setOpen(false);
    setError(null);
  };

  const submit = async () => {
    setBusy(true);
    setError(null);
    try {
      await request();
      setOpen(false);
      toast.success(done);
      onDone();
    } catch {
      setError(t("adminAccounts.detail.rowFailed"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <Button
        variant="ghost"
        size="xs"
        className={isMobile ? "min-h-11" : undefined}
        onClick={() => setOpen(true)}
        data-testid={testId}
      >
        {label}
      </Button>
      <ConfirmAction
        open={open}
        title={title}
        body={body}
        confirmLabel={confirmLabel}
        danger
        busy={busy}
        error={error}
        onConfirm={submit}
        onCancel={close}
        testId={`${testId}-confirm`}
      />
    </>
  );
}

function DeviceLine({
  device,
  onRevoked,
}: {
  device: AccountDevice;
  onRevoked: () => void;
}) {
  const { t, i18n } = useTranslation();
  return (
    <Line
      action={
        <RowRevoke
          label={t("adminAccounts.detail.revoke")}
          title={t("adminAccounts.detail.revokeDeviceTitle", {
            name: device.name,
          })}
          body={t("adminAccounts.detail.revokeDeviceBody")}
          confirmLabel={t("adminAccounts.detail.revokeDeviceConfirm")}
          done={t("adminAccounts.detail.revokeDeviceDone", {
            name: device.name,
          })}
          request={() => revokeAccountDevice(device.id)}
          onDone={onRevoked}
          testId={`account-device-revoke-${device.id}`}
        />
      }
    >
      <div className="flex min-w-0 items-center gap-2">
        <span
          aria-hidden="true"
          className={cn(
            "size-1.5 shrink-0 rounded-full",
            device.online ? "bg-status-running" : "bg-status-idle",
          )}
        />
        <span className="truncate text-xs font-medium text-foreground">
          {device.name}
        </span>
        <span className="shrink-0 rounded-md bg-button-fill px-1.5 py-0.5 text-2xs font-medium text-muted-foreground">
          {deviceKindLabel(device.kind, t)}
        </span>
        {device.version ? (
          <span className="truncate font-mono text-2xs text-muted-foreground">
            {device.version}
          </span>
        ) : null}
      </div>
      <div className="pl-3.5 text-2xs text-muted-foreground">
        {device.online
          ? t("adminAccounts.online")
          : t("adminAccounts.detail.lastSeen", {
              when: formatRelativeTime(device.last_seen_at, i18n.language),
            })}
      </div>
    </Line>
  );
}

function SessionLine({
  accountId,
  session,
  onEnded,
}: {
  accountId: number;
  session: AccountSession;
  onEnded: () => void;
}) {
  const { t, i18n } = useTranslation();
  return (
    <Line
      action={
        // 管理员自己正在用的那一条服务端会拒绝，页面上从不提供：只标「当前」。
        session.current ? (
          <span
            data-testid="account-session-current"
            className="rounded-md bg-button-fill px-1.5 py-0.5 text-2xs font-medium text-muted-foreground"
          >
            {t("adminAccounts.detail.current")}
          </span>
        ) : (
          <RowRevoke
            label={t("adminAccounts.detail.signOut")}
            title={t("adminAccounts.detail.endSessionTitle")}
            body={t("adminAccounts.detail.endSessionBody")}
            confirmLabel={t("adminAccounts.detail.endSessionConfirm")}
            done={t("adminAccounts.detail.endSessionDone")}
            request={() => endAccountSession(accountId, session.handle)}
            onDone={onEnded}
            testId={`account-session-end-${session.handle}`}
          />
        )
      }
    >
      <div
        title={session.user_agent}
        className="truncate font-mono text-2xs text-foreground"
      >
        {session.user_agent}
      </div>
      <div className="text-2xs text-muted-foreground">
        <span className="font-mono">{session.ip}</span>
        {META_SEP}
        <span>
          {t("adminAccounts.detail.createdAt", {
            when: formatDate(session.created_at, i18n.language),
          })}
        </span>
        {META_SEP}
        <span>
          {t("adminAccounts.detail.activeAt", {
            when: formatRelativeTime(session.last_active_at, i18n.language),
          })}
        </span>
      </div>
    </Line>
  );
}

function TokenLine({
  token,
  onRevoked,
}: {
  token: AccountToken;
  onRevoked: () => void;
}) {
  const { t, i18n } = useTranslation();
  return (
    <Line
      action={
        <RowRevoke
          label={t("adminAccounts.detail.revoke")}
          title={t("adminAccounts.detail.revokeTokenTitle", {
            name: token.name,
          })}
          body={t("adminAccounts.detail.revokeTokenBody")}
          confirmLabel={t("adminAccounts.detail.revokeTokenConfirm")}
          done={t("adminAccounts.detail.revokeTokenDone", {
            name: token.name,
          })}
          request={() => revokeAccountToken(token.id)}
          onDone={onRevoked}
          testId={`account-token-revoke-${token.id}`}
        />
      }
    >
      <div className="truncate font-mono text-xs font-medium text-foreground">
        {token.name}
      </div>
      <div className="text-2xs text-muted-foreground">
        <span>
          {t("adminAccounts.detail.createdAt", {
            when: formatDate(token.created_at, i18n.language),
          })}
        </span>
        {META_SEP}
        <span>
          {token.last_used_at
            ? t("adminAccounts.detail.lastUsed", {
                when: formatRelativeTime(token.last_used_at, i18n.language),
              })
            : t("adminAccounts.detail.neverUsed")}
        </span>
      </div>
      <div className="text-2xs text-muted-foreground">
        {token.expires_at
          ? t("adminAccounts.detail.expiresAt", {
              when: formatDate(token.expires_at, i18n.language),
            })
          : t("adminAccounts.detail.neverExpires")}
      </div>
    </Line>
  );
}

function DataGrid({ data }: { data: AccountData }) {
  const { t } = useTranslation();
  const cells: Array<[string, string]> = [
    [t("adminAccounts.detail.data.sync"), formatBytes(data.sync_bytes)],
    [
      t("adminAccounts.detail.data.saved"),
      t("adminAccounts.detail.data.savedValue", {
        count: data.saved_sessions,
        size: formatBytes(data.saved_session_bytes),
      }),
    ],
    [
      t("adminAccounts.detail.data.providers"),
      t("adminAccounts.detail.data.providersValue", { count: data.providers }),
    ],
  ];
  return (
    <dl className="grid grid-cols-2 gap-2">
      {cells.map(([label, value]) => (
        <div
          key={label}
          className="flex min-w-0 flex-col gap-0.5 rounded-md bg-field-fill px-3 py-2"
        >
          <dt className="truncate text-2xs text-muted-foreground">{label}</dt>
          <dd className="truncate text-xs font-semibold text-foreground">
            {value}
          </dd>
        </div>
      ))}
    </dl>
  );
}

function DetailSkeleton() {
  return (
    <div
      aria-hidden="true"
      aria-busy="true"
      data-testid="account-detail-skeleton"
      className="flex flex-col gap-5"
    >
      <div className="flex items-center gap-3">
        <Skeleton className="size-12 rounded-full" />
        <span className="flex flex-1 flex-col gap-2">
          <Skeleton className="h-4 w-32" />
          <Skeleton className="h-3 w-44" />
        </span>
      </div>
      {[0, 1, 2].map((index) => (
        <div key={index} className="flex flex-col gap-2">
          <Skeleton className="h-3 w-20" />
          <Skeleton className="h-8 w-full" />
          <Skeleton className="h-8 w-full" />
        </div>
      ))}
    </div>
  );
}

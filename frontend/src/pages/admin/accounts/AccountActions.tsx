import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import {
  Ban,
  LogOut,
  MoreHorizontal,
  ShieldCheck,
  ShieldOff,
  Trash2,
  Undo2,
} from "lucide-react";
import { toast } from "sonner";

import {
  Button,
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  Input,
  Label,
  Textarea,
  cn,
} from "@agentre-hub/agentre-ui";

import { DisabledReason, formatBytes } from "@/components/admin";
import { ConfirmSheet } from "@/components/console/ConfirmSheet";
import { useIsMobile } from "@/components/use-is-mobile";
import { ApiError } from "@/lib/api";
import { ADMIN_CODES } from "@/lib/errorCodes";

import {
  banAccount,
  deleteAccount,
  grantAdminAccount,
  revokeAdminAccount,
  signOutAllAccount,
  unbanAccount,
  type AccountDetailResponse,
  type AccountProfile,
} from "./api";

/** 封禁原因的字符上限（与 internal/service/admin_svc/ban.go 同一条）。 */
const MAX_BAN_REASON = 500;

type ActionDialog =
  | "ban"
  | "unban"
  | "signOutAll"
  | "signOutOthers"
  | "grantAdmin"
  | "revokeAdmin"
  | "delete";

/**
 * 账号详情的动作条（task 35）：封禁 / 解封、退出所有登录；⋯ 菜单（task 36）：
 * 设为 / 取消管理员、删除账号。
 *
 * 不能做的情形就地写原因（规格「账号」）：自己「不能对自己操作」、别的管理员
 * 「先取消管理员」、最后一位管理员「至少要保留一位管理员」。封禁带可选原因，
 * 原因只进审计；删除要原样输入该账号的邮箱。成功之后详情与列表都由
 * `onChanged` 重新取；撤销自己的管理员之后不再是管理员，落回控制台。
 * 失败留在确认框里，关掉它才算放弃。
 */
export default function AccountActions({
  detail,
  onChanged,
  onDeleted,
}: {
  detail: AccountDetailResponse;
  /** 写成功之后：详情重新取，列表那一行也重新取。 */
  onChanged: () => void;
  /** 删除成功之后：回到账号列表并刷新它。 */
  onDeleted: () => void;
}) {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  const navigate = useNavigate();
  const account: AccountProfile = detail.account;
  const [dialog, setDialog] = useState<ActionDialog | null>(null);
  const [reason, setReason] = useState("");
  /** 删除确认：要原样抄一遍的邮箱。 */
  const [typedEmail, setTypedEmail] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const banned = account.status === "banned";
  const self = account.self;
  const guard = self
    ? t("adminAccounts.actions.reasonSelf")
    : account.is_admin
      ? t("adminAccounts.actions.reasonAdmin")
      : null;
  // 最后一位管理员不能取消自己，否则后台就再没人能进（规格决策 5）。
  const lastAdmin = account.is_admin && detail.admin_count <= 1;
  const tall = isMobile ? "min-h-11 flex-1" : undefined;
  const deleteEnabled =
    typedEmail.trim().toLowerCase() === account.email.trim().toLowerCase();

  const open = (next: ActionDialog) => {
    setError(null);
    setDialog(next);
  };
  const close = () => {
    if (busy) return;
    setDialog(null);
    setError(null);
    setReason("");
    setTypedEmail("");
  };

  /** 服务端的业务码翻成本地文案；服务端那句中文不进界面。 */
  const messageOf = (cause: unknown): string => {
    if (cause instanceof ApiError) {
      switch (cause.code) {
        case ADMIN_CODES.AdminSelf:
          return t("adminAccounts.actions.reasonSelf");
        case ADMIN_CODES.AdminTarget:
          return t("adminAccounts.actions.reasonAdmin");
        case ADMIN_CODES.AdminLastAdmin:
          return t("adminAccounts.detail.reasonLastAdmin");
        case ADMIN_CODES.AdminBannedTarget:
          return t("adminAccounts.dialogs.bannedTarget");
        case ADMIN_CODES.AdminConfirmMismatch:
          return t("adminAccounts.dialogs.confirmMismatch");
      }
    }
    return t("adminAccounts.actions.failed");
  };

  /**
   * 一次写：成功后收尾（toast + 关框 + 收尾动作），失败留下原因并让框继续开着。
   * 收尾默认是刷新详情与列表；删除要回列表、撤销自己的管理员要离开后台。
   */
  const run = async (
    request: () => Promise<void>,
    after: () => void = onChanged,
  ) => {
    setBusy(true);
    setError(null);
    try {
      await request();
      setDialog(null);
      setReason("");
      setTypedEmail("");
      after();
    } catch (cause) {
      setError(messageOf(cause));
    } finally {
      setBusy(false);
    }
  };

  const submitBan = () =>
    run(async () => {
      await banAccount(account.id, reason);
      toast.success(t("adminAccounts.actions.banned", { name: account.name }));
    });

  const submitUnban = () =>
    run(async () => {
      await unbanAccount(account.id);
      toast.success(
        t("adminAccounts.actions.unbanned", { name: account.name }),
      );
    });

  const submitSignOut = () =>
    run(async () => {
      const result = await signOutAllAccount(account.id);
      toast.success(
        t(
          self
            ? "adminAccounts.actions.signedOutOthers"
            : "adminAccounts.actions.signedOut",
          {
            count: result.ended_sessions,
          },
        ),
      );
    });

  const submitGrant = () =>
    run(async () => {
      await grantAdminAccount(account.id);
      toast.success(t("adminAccounts.actions.granted", { name: account.name }));
    });

  // 撤销自己的管理员之后就不再是管理员：留在后台只会看到 403，直接回控制台。
  const submitRevoke = () =>
    run(
      async () => {
        await revokeAdminAccount(account.id);
        toast.success(
          t("adminAccounts.actions.revoked", { name: account.name }),
        );
      },
      self ? () => navigate("/overview") : undefined,
    );

  const submitDelete = () =>
    run(async () => {
      await deleteAccount(account.id, typedEmail.trim());
      toast.success(t("adminAccounts.dialogs.deleted", { name: account.name }));
    }, onDeleted);

  /**
   * 删除框要列的六条数量（规格「删除账号」）。设备从详情的设备列表数，同步数据给
   * 大小，其余给条数。
   */
  const deleteItems: Array<[string, string]> = [
    [
      "devices",
      t("adminAccounts.dialogs.deleteItems.devices", {
        count: detail.devices.length,
      }),
    ],
    [
      "sync",
      t("adminAccounts.dialogs.deleteItems.sync", {
        size: formatBytes(detail.data.sync_bytes),
      }),
    ],
    [
      "saved",
      t("adminAccounts.dialogs.deleteItems.saved", {
        count: detail.data.saved_sessions,
      }),
    ],
    [
      "providers",
      t("adminAccounts.dialogs.deleteItems.providers", {
        count: detail.data.providers,
      }),
    ],
    [
      "passkeys",
      t("adminAccounts.dialogs.deleteItems.passkeys", {
        count: detail.passkey_count,
      }),
    ],
    [
      "tokens",
      t("adminAccounts.dialogs.deleteItems.tokens", {
        count: detail.tokens.length,
      }),
    ],
  ];

  const banButton = guard ? (
    <DisabledReason reason={guard} testId="account-ban-disabled-reason">
      <Button
        variant="outline"
        size="sm"
        className={cn(tall, "text-destructive-text")}
        disabled
        data-testid="account-ban"
      >
        <Ban aria-hidden="true" />
        {t("adminAccounts.actions.ban")}
      </Button>
    </DisabledReason>
  ) : (
    <Button
      variant="outline"
      size="sm"
      className={cn(tall, "text-destructive-text")}
      onClick={() => open("ban")}
      data-testid="account-ban"
    >
      <Ban aria-hidden="true" />
      {t("adminAccounts.actions.ban")}
    </Button>
  );

  return (
    <>
      <div className="flex flex-wrap items-start gap-2">
        {banned ? (
          <Button
            variant="outline"
            size="sm"
            className={tall}
            onClick={() => open("unban")}
            data-testid="account-unban"
          >
            <Undo2 aria-hidden="true" />
            {t("adminAccounts.actions.unban")}
          </Button>
        ) : (
          banButton
        )}
        <Button
          variant="outline"
          size="sm"
          className={tall}
          disabled={banned}
          onClick={() => open(self ? "signOutOthers" : "signOutAll")}
          data-testid="account-sign-out"
        >
          <LogOut aria-hidden="true" />
          {t(
            self
              ? "adminAccounts.actions.signOutOthers"
              : "adminAccounts.actions.signOutAll",
          )}
        </Button>
        <DropdownMenu modal={false}>
          <DropdownMenuTrigger asChild>
            <Button
              variant="outline"
              size="icon-sm"
              className={isMobile ? "size-11" : undefined}
              aria-label={t("adminAccounts.detail.more")}
              data-testid="account-more"
            >
              <MoreHorizontal aria-hidden="true" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-60">
            {account.is_admin ? (
              // 原因行要读得清：共享菜单项禁用时整项 50% 透明，这里把透明度抵消掉，
              // 只让标题变淡。
              <DropdownMenuItem
                disabled={lastAdmin}
                onSelect={() => open("revokeAdmin")}
                data-testid="account-remove-admin"
                className="items-start data-[disabled]:opacity-100"
              >
                <ShieldOff className="mt-0.5" aria-hidden="true" />
                <span className="flex min-w-0 flex-col">
                  <span
                    className={lastAdmin ? "text-muted-foreground" : undefined}
                  >
                    {t("adminAccounts.detail.removeAdmin")}
                  </span>
                  {lastAdmin ? (
                    <span className="text-2xs text-muted-foreground">
                      {t("adminAccounts.detail.reasonLastAdmin")}
                    </span>
                  ) : null}
                </span>
              </DropdownMenuItem>
            ) : (
              <DropdownMenuItem
                onSelect={() => open("grantAdmin")}
                data-testid="account-make-admin"
              >
                <ShieldCheck aria-hidden="true" />
                {t("adminAccounts.detail.makeAdmin")}
              </DropdownMenuItem>
            )}
            <DropdownMenuSeparator />
            <DropdownMenuItem
              variant={guard ? "default" : "destructive"}
              disabled={guard !== null}
              onSelect={() => open("delete")}
              data-testid="account-delete"
              className="items-start data-[disabled]:opacity-100"
            >
              <Trash2 className="mt-0.5" aria-hidden="true" />
              <span className="flex min-w-0 flex-col">
                <span className={guard ? "text-muted-foreground" : undefined}>
                  {t("adminAccounts.detail.delete")}
                </span>
                {guard ? (
                  <span className="text-2xs text-muted-foreground">
                    {guard}
                  </span>
                ) : null}
              </span>
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>

      <DialogShell
        open={dialog === "ban"}
        onOpenChange={(next) => (next ? undefined : close())}
        size="sm"
        danger
        busy={busy}
      >
        <DialogShellHeader
          title={t("adminAccounts.dialogs.banTitle", { name: account.name })}
          danger
          onClose={close}
          busy={busy}
        />
        <DialogShellBody>
          <div className="flex flex-col gap-3">
            <p className="text-aux leading-relaxed text-muted-foreground">
              {t("adminAccounts.dialogs.banBody")}
            </p>
            <div className="flex flex-col gap-1.5">
              <div className="flex items-baseline justify-between gap-2">
                <Label htmlFor="account-ban-reason">
                  {t("adminAccounts.dialogs.banReason")}
                </Label>
                <span className="shrink-0 text-2xs tabular-nums text-muted-foreground">
                  {t("adminAccounts.dialogs.banReasonCount", {
                    count: reason.length,
                    max: MAX_BAN_REASON,
                  })}
                </span>
              </div>
              <Textarea
                id="account-ban-reason"
                rows={3}
                maxLength={MAX_BAN_REASON}
                value={reason}
                onChange={(event) => setReason(event.target.value)}
              />
              <p className="text-2xs text-muted-foreground">
                {t("adminAccounts.dialogs.banReasonHint")}
              </p>
            </div>
          </div>
        </DialogShellBody>
        <DialogShellFooter error={error}>
          <Button variant="outline" disabled={busy} onClick={close}>
            {t("common.cancel")}
          </Button>
          <DialogShellSubmit
            variant="destructive"
            busy={busy}
            onClick={submitBan}
            data-testid="account-ban-confirm"
          >
            {t("adminAccounts.dialogs.banConfirm")}
          </DialogShellSubmit>
        </DialogShellFooter>
      </DialogShell>

      <ActionConfirm
        open={dialog === "unban"}
        title={t("adminAccounts.dialogs.unbanTitle", { name: account.name })}
        body={t("adminAccounts.dialogs.unbanBody")}
        confirmLabel={t("adminAccounts.dialogs.unbanConfirm")}
        busy={busy}
        error={error}
        onConfirm={submitUnban}
        onCancel={close}
        testId="account-unban-confirm"
      />

      <ActionConfirm
        open={dialog === "signOutAll"}
        title={t("adminAccounts.dialogs.signOutAllTitle", {
          name: account.name,
        })}
        body={t("adminAccounts.dialogs.signOutAllBody")}
        confirmLabel={t("adminAccounts.dialogs.signOutAllConfirm")}
        busy={busy}
        error={error}
        onConfirm={submitSignOut}
        onCancel={close}
        testId="account-sign-out-confirm"
      />

      <ActionConfirm
        open={dialog === "signOutOthers"}
        title={t("adminAccounts.dialogs.signOutOthersTitle")}
        body={t("adminAccounts.dialogs.signOutOthersBody")}
        confirmLabel={t("adminAccounts.dialogs.signOutOthersConfirm")}
        busy={busy}
        error={error}
        onConfirm={submitSignOut}
        onCancel={close}
        testId="account-sign-out-confirm"
      />

      <ActionConfirm
        open={dialog === "grantAdmin"}
        title={t("adminAccounts.dialogs.makeAdminTitle", {
          name: account.name,
        })}
        body={t("adminAccounts.dialogs.makeAdminBody")}
        confirmLabel={t("adminAccounts.dialogs.makeAdminConfirm")}
        busy={busy}
        error={error}
        onConfirm={submitGrant}
        onCancel={close}
        testId="account-grant-admin-confirm"
      />

      <ActionConfirm
        open={dialog === "revokeAdmin"}
        title={t("adminAccounts.dialogs.removeAdminTitle", {
          name: account.name,
        })}
        body={t("adminAccounts.dialogs.removeAdminBody")}
        confirmLabel={t("adminAccounts.dialogs.removeAdminConfirm")}
        busy={busy}
        error={error}
        onConfirm={submitRevoke}
        onCancel={close}
        testId="account-revoke-admin-confirm"
      />

      {/*
        删除框带输入字段，两端都用 DialogShell（手机 640px 以下它本身就是底部 sheet，
        ConfirmSheet 放不下字段）。只有逐字抄对邮箱，红色按钮才可点。
      */}
      <DialogShell
        open={dialog === "delete"}
        onOpenChange={(next) => (next ? undefined : close())}
        size="sm"
        danger
        busy={busy}
      >
        <DialogShellHeader
          title={t("adminAccounts.dialogs.deleteTitle", {
            name: account.name,
          })}
          danger
          onClose={close}
          busy={busy}
        />
        <DialogShellBody>
          <div className="flex flex-col gap-4">
            <div className="flex flex-col gap-2">
              <p className="text-aux leading-relaxed text-muted-foreground">
                {t("adminAccounts.dialogs.deleteBody")}
              </p>
              <ul className="grid grid-cols-2 gap-x-4 gap-y-1 text-xs text-foreground">
                {deleteItems.map(([key, label]) => (
                  <li key={key} className="flex items-center gap-2">
                    <span
                      aria-hidden="true"
                      className="size-1 shrink-0 rounded-full bg-destructive"
                    />
                    {label}
                  </li>
                ))}
              </ul>
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="account-delete-email">
                {t("adminAccounts.dialogs.deleteTypeLabel", {
                  email: account.email,
                })}
              </Label>
              <Input
                id="account-delete-email"
                value={typedEmail}
                onChange={(event) => setTypedEmail(event.target.value)}
                placeholder={account.email}
                autoComplete="off"
                spellCheck={false}
                className="font-mono"
              />
            </div>
          </div>
        </DialogShellBody>
        <DialogShellFooter error={error}>
          <Button variant="outline" disabled={busy} onClick={close}>
            {t("common.cancel")}
          </Button>
          <DialogShellSubmit
            variant="destructive"
            busy={busy}
            disabled={!deleteEnabled}
            onClick={submitDelete}
            data-testid="account-delete-confirm"
          >
            {t("adminAccounts.dialogs.deleteConfirm")}
          </DialogShellSubmit>
        </DialogShellFooter>
      </DialogShell>
    </>
  );
}

/**
 * 一句后果的确认：桌面是 DialogShell 的小卡，手机是底部确认 sheet（design.md
 * 「Dialogs」）。封禁带字段，走它自己的 DialogShell，不经过这里。
 */
function ActionConfirm({
  open,
  title,
  body,
  confirmLabel,
  busy,
  error,
  onConfirm,
  onCancel,
  testId,
}: {
  open: boolean;
  title: string;
  body: string;
  confirmLabel: string;
  busy: boolean;
  error: string | null;
  onConfirm: () => void;
  onCancel: () => void;
  testId: string;
}) {
  const { t } = useTranslation();
  const isMobile = useIsMobile();

  if (isMobile) {
    return (
      <ConfirmSheet
        open={open}
        title={title}
        description={body}
        error={error}
        onCancel={onCancel}
        actions={[
          {
            label: confirmLabel,
            disabled: busy,
            onSelect: onConfirm,
            testId,
          },
          {
            label: t("common.cancel"),
            variant: "secondary",
            onSelect: onCancel,
          },
        ]}
      />
    );
  }

  return (
    <DialogShell
      open={open}
      onOpenChange={(next) => (next ? undefined : onCancel())}
      size="sm"
      busy={busy}
    >
      <DialogShellHeader title={title} onClose={onCancel} busy={busy} />
      <DialogShellBody>
        <p className="text-aux leading-relaxed text-muted-foreground">{body}</p>
      </DialogShellBody>
      <DialogShellFooter error={error}>
        <Button variant="outline" disabled={busy} onClick={onCancel}>
          {t("common.cancel")}
        </Button>
        <DialogShellSubmit busy={busy} onClick={onConfirm} data-testid={testId}>
          {confirmLabel}
        </DialogShellSubmit>
      </DialogShellFooter>
    </DialogShell>
  );
}

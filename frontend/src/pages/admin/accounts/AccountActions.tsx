import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Ban, LogOut, Undo2 } from "lucide-react";
import { toast } from "sonner";

import {
  Button,
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
  Label,
  Textarea,
  cn,
} from "@agentre-hub/agentre-ui";

import { DisabledReason } from "@/components/admin";
import { ConfirmSheet } from "@/components/console/ConfirmSheet";
import { useIsMobile } from "@/components/use-is-mobile";
import { ApiError } from "@/lib/api";

import {
  banAccount,
  signOutAllAccount,
  unbanAccount,
  type AccountProfile,
} from "./api";

/** 封禁原因的字符上限（与 internal/service/admin_svc/ban.go 同一条）。 */
const MAX_BAN_REASON = 500;

/** 服务端 code.AdminSelf / code.AdminTarget（internal/pkg/code/code.go）。 */
const ADMIN_SELF = 31403;
const ADMIN_TARGET = 31404;

type ActionDialog = "ban" | "unban" | "signOutAll" | "signOutOthers";

/**
 * 账号详情的动作条（task 35）：封禁 / 解封、退出所有登录。
 *
 * 不能做的两种情形就地写原因（规格「账号」）：自己「不能对自己操作」、别的管理员
 * 「先取消管理员」。封禁带可选原因，原因只进审计；成功之后详情与列表都由
 * `onChanged` 重新取。失败留在确认框里，关掉它才算放弃。
 */
export default function AccountActions({
  account,
  onChanged,
}: {
  account: AccountProfile;
  /** 写成功之后：详情重新取，列表那一行也重新取。 */
  onChanged: () => void;
}) {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  const [dialog, setDialog] = useState<ActionDialog | null>(null);
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const banned = account.status === "banned";
  const self = account.self;
  const guard = self
    ? t("adminAccounts.actions.reasonSelf")
    : account.is_admin
      ? t("adminAccounts.actions.reasonAdmin")
      : null;
  const tall = isMobile ? "min-h-11 flex-1" : undefined;

  const open = (next: ActionDialog) => {
    setError(null);
    setDialog(next);
  };
  const close = () => {
    if (busy) return;
    setDialog(null);
    setError(null);
    setReason("");
  };

  /** 服务端的业务码翻成本地文案；服务端那句中文不进界面。 */
  const messageOf = (cause: unknown): string => {
    if (cause instanceof ApiError) {
      if (cause.code === ADMIN_SELF)
        return t("adminAccounts.actions.reasonSelf");
      if (cause.code === ADMIN_TARGET)
        return t("adminAccounts.actions.reasonAdmin");
    }
    return t("adminAccounts.actions.failed");
  };

  /** 一次写：成功后收尾（toast + 关框 + 刷新），失败留下原因并让框继续开着。 */
  const run = async (request: () => Promise<void>) => {
    setBusy(true);
    setError(null);
    try {
      await request();
      setDialog(null);
      setReason("");
      onChanged();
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

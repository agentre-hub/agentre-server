import { useTranslation } from "react-i18next";

import {
  Button,
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
} from "@agentre-hub/agentre-ui";

import { ConfirmSheet } from "@/components/console/ConfirmSheet";
import { useIsMobile } from "@/components/use-is-mobile";

/**
 * 一句后果的确认：桌面是 DialogShell 的小卡，手机是底部确认 sheet（design.md
 * 「Dialogs」）。带输入字段的确认（封禁原因、删除邮箱）走各自的 DialogShell，
 * 不经过这里。失败的原因留在框里，关掉它才算放弃。
 */
export default function ConfirmAction({
  open,
  title,
  body,
  confirmLabel,
  danger = false,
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
  /** 危险动作：红键 + danger 外壳（撤销设备 / 令牌、删除）。 */
  danger?: boolean;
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
            variant: danger ? "destructive" : "default",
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
      danger={danger}
      busy={busy}
    >
      <DialogShellHeader
        title={title}
        danger={danger}
        onClose={onCancel}
        busy={busy}
      />
      <DialogShellBody>
        <p className="text-aux leading-relaxed text-muted-foreground">{body}</p>
      </DialogShellBody>
      <DialogShellFooter error={error}>
        <Button variant="outline" disabled={busy} onClick={onCancel}>
          {t("common.cancel")}
        </Button>
        <DialogShellSubmit
          variant={danger ? "destructive" : "default"}
          busy={busy}
          onClick={onConfirm}
          data-testid={testId}
        >
          {confirmLabel}
        </DialogShellSubmit>
      </DialogShellFooter>
    </DialogShell>
  );
}

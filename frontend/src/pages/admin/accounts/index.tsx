import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate, useParams, useSearchParams } from "react-router-dom";

import { useIsMobile } from "@/components/use-is-mobile";

import AdminShell from "../AdminShell";
import AccountDetail from "./AccountDetail";
import AccountsList from "./AccountsList";

/**
 * 账号页：桌面是列表 + 右侧详情面板（关闭回到列表），手机是列表进详情逐层下钻。
 * 详情里的动作（封禁 / 解封 / 退出登录）写成功后，详情重取自己那份，列表那一行也
 * 跟着重取（`listVersion`）。
 */
export default function Accounts() {
  const { t } = useTranslation();
  const { id } = useParams<{ id?: string }>();
  const isMobile = useIsMobile();
  const navigate = useNavigate();
  const [params] = useSearchParams();
  // 详情的写操作成功后加一，列表据此重新取。
  const [listVersion, setListVersion] = useState(0);
  const refreshList = useCallback(() => setListVersion((n) => n + 1), []);
  const selectedId =
    id !== undefined && Number.isFinite(Number(id)) ? Number(id) : null;
  const search = params.toString() ? `?${params.toString()}` : "";
  const close = useCallback(
    () => navigate(`/admin/accounts${search}`),
    [navigate, search],
  );

  if (isMobile && selectedId !== null) {
    return (
      <AdminShell title={t("adminAccounts.title")}>
        <AccountDetail id={selectedId} onBack={close} onChanged={refreshList} />
      </AdminShell>
    );
  }

  return (
    <AdminShell title={t("adminAccounts.title")}>
      {selectedId === null ? (
        <AccountsList selectedId={null} />
      ) : (
        <div className="mx-auto flex w-full max-w-[1200px] items-start gap-5">
          <div className="min-w-0 flex-1">
            <AccountsList selectedId={selectedId} refreshKey={listVersion} />
          </div>
          <aside
            aria-label={t("adminAccounts.detail.title")}
            className="sticky top-0 max-h-[calc(100dvh-108px)] w-[400px] shrink-0 overflow-y-auto rounded-lg bg-field-fill p-5"
          >
            <AccountDetail
              key={selectedId}
              id={selectedId}
              onClose={close}
              onBack={close}
              onChanged={refreshList}
            />
          </aside>
        </div>
      )}
    </AdminShell>
  );
}

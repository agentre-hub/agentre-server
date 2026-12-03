import { useMe } from "@/hooks/use-me";
import Forbidden from "./Forbidden";

/**
 * /admin/* 的入口：先按身份分流，非管理员只看到 403。管理外壳与各页由后续任务
 * 接在这里（规格「管理员与入口」）。
 */
export default function AdminApp() {
  const { me } = useMe();
  if (!me?.is_admin) return <Forbidden />;
  return <div data-testid="admin-root" />;
}

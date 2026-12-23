import { Navigate, Route, Routes } from "react-router-dom";

import { useMe } from "@/hooks/use-me";
import Forbidden from "./Forbidden";
import Overview from "./Overview";
import Accounts from "./accounts";
import Devices from "./Devices";
import Connections from "./Connections";
import Usage from "./Usage";
import Models from "./models";
import Settings from "./settings";
import Audit from "./Audit";

/**
 * /admin/* 的入口：先按身份分流，非管理员只看到 403。管理员落到八页的管理外壳里；
 * `/admin` 本身没有内容，换成 `/admin/overview`（导航项的是前缀匹配，/admin 会在
 * 每个子页上亮）。
 */
export default function AdminApp() {
  const { me } = useMe();
  if (!me?.is_admin) return <Forbidden />;
  return (
    <div data-testid="admin-root">
      <Routes>
        <Route path="/" element={<Navigate to="/admin/overview" replace />} />
        <Route path="overview" element={<Overview />} />
        <Route path="accounts/:id?" element={<Accounts />} />
        <Route path="devices" element={<Devices />} />
        <Route path="connections" element={<Connections />} />
        <Route path="usage" element={<Usage />} />
        <Route path="models" element={<Models />} />
        <Route path="settings" element={<Settings />} />
        <Route path="audit" element={<Audit />} />
      </Routes>
    </div>
  );
}

package api

import (
	"github.com/cago-frame/cago/server/mux"

	"github.com/agentre-hub/agentre-server/internal/controller/admin_ctr"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
)

// bindAdmin 挂管理后台的路由组（规格 2026-12-03「管理员与入口」「隐私与安全」）：
// 浏览器会话 + CSRF + 管理员身份，三层缺一不可。
//
// 这里刻意不用 SessionOrDeviceAuth 或任何接受 Bearer 的中间件（决策 7）：管理操作
// 只从浏览器发起，被偷的 agrctl / 个人令牌不能变成管理员权限。新增一条后台路由
// 必须同时进 internal/api/router_admin_test.go 的守卫表。
func (r *RouterDeps) bindAdmin(g *mux.Router, consoleOrigins []string) {
	admin := admin_ctr.New(admin_svc.Admin())
	g.Group("/",
		middleware.SessionAuth(),
		middleware.CSRF(consoleOrigins),
		middleware.RequireAdmin(),
	).Bind(
		admin.Audit,
	)
}

package api

import (
	"github.com/cago-frame/cago/server/mux"

	apiadmin "github.com/agentre-hub/agentre-server/internal/api/admin"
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
	group := g.Group("/",
		middleware.SessionAuth(),
		middleware.CSRF(consoleOrigins),
		middleware.RequireAdmin(),
	)
	group.Bind(
		admin.Accounts,
		admin.AccountDetail,
		admin.Devices,
		admin.PortForwards,
		admin.ClosePortForward,
		admin.Tokens,
		admin.RevokeToken,
		admin.BanAccount,
		admin.UnbanAccount,
		admin.SignOutAll,
		admin.GrantAdmin,
		admin.RevokeAdmin,
		admin.RevokeDevice,
		admin.EndSession,
		admin.Audit,
		admin.Settings,
		admin.Usage,
	)
	// 保存设置的 400 要在 data.errors 里逐字段给原因，mux 的错误信封没有 data，所以它是
	// 一条自己写信封的裸处理器（与 /v1/ctl/resources 同类）。鉴权、CSRF 与审计都不变。
	group.PUT(apiadmin.SettingsPath, admin.SaveSettings)
	// 删除账号的确认邮箱在 JSON 正文里，而 mux 的绑定对 DELETE 只读查询串：同样是一条
	// 自己写信封的裸处理器。鉴权、CSRF 与审计都不变。
	group.DELETE(apiadmin.AccountPath, admin.DeleteAccount)
}

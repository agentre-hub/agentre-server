// Package admin_ctr 是管理后台的 HTTP 入口。控制器只做「请求 → 服务 → 响应」的
// 映射，权限判定在 middleware.RequireAdmin，审计写入在各写操作的服务方法里。
package admin_ctr

import "github.com/agentre-hub/agentre-server/internal/service/admin_svc"

// Admin 是后台控制器的集合：后台的各个端点都是它上面的方法，服务实现由组合根注入。
type Admin struct {
	svc admin_svc.AdminSvc
	// serviceEnv 是概览「服务」块要的两格部署期事实（公开地址、GitHub 是否配好）：它们
	// 留在配置文件里，由路由装配时从 ServerConfig 交进来。OAuth 凭据与密钥本身不经过这里。
	serviceEnv admin_svc.ServiceEnv
}

func New(svc admin_svc.AdminSvc) *Admin { return &Admin{svc: svc} }

// SetServiceEnv 交进概览服务块要的部署期事实（见 Admin.serviceEnv）。
func (a *Admin) SetServiceEnv(env admin_svc.ServiceEnv) { a.serviceEnv = env }

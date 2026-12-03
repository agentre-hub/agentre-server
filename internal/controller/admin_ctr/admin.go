// Package admin_ctr 是管理后台的 HTTP 入口。控制器只做「请求 → 服务 → 响应」的
// 映射，权限判定在 middleware.RequireAdmin，审计写入在各写操作的服务方法里。
package admin_ctr

import "github.com/agentre-hub/agentre-server/internal/service/admin_svc"

// Admin 是后台控制器的集合：后台的各个端点都是它上面的方法，服务实现由组合根注入。
type Admin struct {
	svc admin_svc.AdminSvc
}

func New(svc admin_svc.AdminSvc) *Admin { return &Admin{svc: svc} }

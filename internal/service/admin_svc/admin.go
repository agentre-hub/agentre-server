// Package admin_svc 是管理后台的服务层：控制器只认识这里的窄接口，数据由各领域的
// 服务与仓储提供（规格 2026-12-03「管理员与入口」、决策 7/17）。按功能分文件，
// 每加一个后台端点就在对应文件里加一个方法。
package admin_svc

import (
	"context"

	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
)

//go:generate mockgen -source admin.go -destination mock_admin_svc/mock_admin.go

// AdminSvc 是后台的写读入口。控制器因此不必认识 audit_svc、user_svc 这些实现，
// 测试也能注入一份桩。
type AdminSvc interface {
	// AuditList 交出审计日志的一页、过滤后的总数与筛选下拉的操作者。
	AuditList(ctx context.Context, q AuditQuery) (AuditPage, error)
}

type adminSvc struct {
	audit audit_svc.AuditSvc
}

var defaultAdmin AdminSvc = New(audit_svc.Audit())

// Admin 是服务单例。
func Admin() AdminSvc { return defaultAdmin }

// SetDefault 换掉默认实现，供控制器测试注入桩。
func SetDefault(s AdminSvc) { defaultAdmin = s }

// New 构造一个后台服务；审计读写交给注入的那一份。
func New(audit audit_svc.AuditSvc) AdminSvc { return &adminSvc{audit: audit} }

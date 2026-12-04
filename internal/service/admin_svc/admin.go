// Package admin_svc 是管理后台的服务层：控制器只认识这里的窄接口，数据由各领域的
// 服务与仓储提供（规格 2026-12-03「管理员与入口」、决策 7/17）。按功能分文件，
// 每加一个后台端点就在对应文件里加一个方法。
package admin_svc

import (
	"context"
	"encoding/json"

	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	"github.com/agentre-hub/agentre-server/internal/service/setting_svc"
)

//go:generate mockgen -source admin.go -destination mock_admin_svc/mock_admin.go

// AdminSvc 是后台的写读入口。控制器因此不必认识 audit_svc、user_svc 这些实现，
// 测试也能注入一份桩。
type AdminSvc interface {
	// AuditList 交出审计日志的一页、过滤后的总数与筛选下拉的操作者。
	AuditList(ctx context.Context, q AuditQuery) (AuditPage, error)
	// Settings 交出运行设置每一节的当前值与代码缺省值。
	Settings(ctx context.Context) SettingsView
	// SaveSettings 保存一个分节；校验失败时交回字段错误（HTTP 400）而不是 error。
	SaveSettings(
		ctx context.Context, actor setting_svc.Actor, section string, values json.RawMessage,
	) (SettingsSave, error)
	// Accounts 交出后台账号清单的一页（搜索、状态/角色筛选、分页）。
	Accounts(ctx context.Context, actorID int64, q AccountQuery) (AccountPage, error)
	// AccountDetail 交出一个账号的详情（设备、网页登录、令牌、数据量与计数）。
	AccountDetail(ctx context.Context, q AccountDetailQuery) (AccountDetail, error)
	// Devices 交出全站设备清单的一页，外加版本分布与最新发布（规格 2026-12-03
	// 「设备」「概览 · 客户端版本」）。
	Devices(ctx context.Context, q DeviceQuery) (DevicePage, error)
	// PortForwards 交出全站端口转发链接的一页（规格 2026-12-03「连接」）。
	PortForwards(ctx context.Context, q PortForwardQuery) (PortForwardPage, error)
	// ClosePortForward 关闭一条端口转发链接：删除与审计同一事务，已打开的转发页随之
	// 失效。
	ClosePortForward(ctx context.Context, actor Actor, linkID int64) error
	// Tokens 交出全站个人令牌清单的一页（规格 2026-12-03「连接」）。
	Tokens(ctx context.Context, q TokenQuery) (TokenPage, error)
	// RevokeToken 吊销一枚个人令牌：审计与删除同一事务，效果与所有者自己吊销相同。
	RevokeToken(ctx context.Context, actor Actor, tokenID int64) error
	// Ban 封禁账号：状态与审计同一事务，提交后立即断掉网页登录与全部设备令牌。
	Ban(ctx context.Context, actor Actor, accountID int64, reason string) error
	// Unban 解封账号：状态与审计同一事务，提交后清掉闸门缓存。
	Unban(ctx context.Context, actor Actor, accountID int64) error
	// SignOutAll 让账号退出所有登录；对自己的账号只结束别的网页登录（返回结束的条数）。
	SignOutAll(ctx context.Context, actor Actor, currentSID string, accountID int64) (int, error)
	// RevokeDevice 撤销一台设备：效果与所有者在控制台撤销相同，审计先写。
	RevokeDevice(ctx context.Context, actor Actor, deviceID int64) error
	// EndSession 结束一个账号的一条网页登录；管理员自己正在用的那一条被拒绝。
	EndSession(ctx context.Context, actor Actor, currentSID string, accountID int64, handle string) error
	// DeleteAccount 永久删除账号及其全部数据；确认邮箱必须与账号邮箱一致。
	DeleteAccount(ctx context.Context, actor Actor, accountID int64, confirmEmail string) error
	// GrantAdmin 授予管理员身份；已是管理员时是空操作（不开事务、不写审计）。
	GrantAdmin(ctx context.Context, actor Actor, accountID int64) error
	// RevokeAdmin 撤销管理员身份；至少保留一位，最后一位被拒绝。
	RevokeAdmin(ctx context.Context, actor Actor, accountID int64) error
	// Usage 交出全站存储合计与占用最多的账号（按需计算，最多缓存 10 分钟）。
	Usage(ctx context.Context) (UsageView, error)
	// Stats 交出概览的四个统计（规格 2026-12-03「概览」）。
	Stats(ctx context.Context) (OverviewStats, error)
	// Versions 交出概览的客户端版本分布与最新发布。
	Versions(ctx context.Context) (OverviewVersions, error)
	// Service 交出概览的服务状态；部署期事实（公开地址、GitHub 是否配好）由调用方传入。
	Service(ctx context.Context, env ServiceEnv) OverviewService
}

type adminSvc struct {
	audit   audit_svc.AuditSvc
	setting setting_svc.SettingSvc
}

var defaultAdmin AdminSvc = New(audit_svc.Audit(), nil)

// Admin 是服务单例。
func Admin() AdminSvc { return defaultAdmin }

// SetDefault 换掉默认实现，供控制器测试注入桩。
func SetDefault(s AdminSvc) { defaultAdmin = s }

// New 构造一个后台服务；审计读写交给注入的那一份，设置读写交给 setting（nil 表示
// 每次调用现取设置服务的单例）。
func New(audit audit_svc.AuditSvc, setting setting_svc.SettingSvc) AdminSvc {
	return &adminSvc{audit: audit, setting: setting}
}

// settingSvc 在未注入时取**调用时**的单例：组合根在包初始化之后才换上带着公开地址的
// 那一份，初始化时抓住的旧值会让「端口转发域名不能等于公开地址」这条校验失效。
func (s *adminSvc) settingSvc() setting_svc.SettingSvc {
	if s.setting != nil {
		return s.setting
	}
	return setting_svc.Setting()
}

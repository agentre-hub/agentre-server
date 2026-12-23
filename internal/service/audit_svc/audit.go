// Package audit_svc 是管理后台的审计日志服务：每一次管理员写操作在调用方的事务里落一条，
// 清单按操作者、操作类型、时间与对象文本筛选并分页（规格 2026-12-03「审计日志」、决策 17）。
package audit_svc

import (
	"context"
	"strings"
	"time"

	"github.com/agentre-hub/agentre-server/internal/model/entity/audit_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/audit_repo"
)

const (
	// DefaultPageSize 是没给每页条数时的条数。
	DefaultPageSize = 50
	// MaxPageSize 是每页条数的上限：再大就是一次全表扫描加一坨 JSON。
	MaxPageSize = 100
)

// Entry 是一条待写入 / 已读出的审计记录。
type Entry = audit_entity.Entry

// 操作类型与对象类型直接沿用实体里的字面量，调用方只需认识本包。
const (
	ActionBan            = audit_entity.ActionBan
	ActionUnban          = audit_entity.ActionUnban
	ActionDeleteAccount  = audit_entity.ActionDeleteAccount
	ActionGrantAdmin     = audit_entity.ActionGrantAdmin
	ActionRevokeAdmin    = audit_entity.ActionRevokeAdmin
	ActionSignOutAll     = audit_entity.ActionSignOutAll
	ActionRevokeDevice   = audit_entity.ActionRevokeDevice
	ActionEndSession     = audit_entity.ActionEndSession
	ActionRevokeToken    = audit_entity.ActionRevokeToken
	ActionCloseForward   = audit_entity.ActionCloseForward
	ActionUpdateSettings = audit_entity.ActionUpdateSettings

	ActionAddModel           = audit_entity.ActionAddModel
	ActionRepriceModel       = audit_entity.ActionRepriceModel
	ActionCorrectModelPrice  = audit_entity.ActionCorrectModelPrice
	ActionChangeModelContext = audit_entity.ActionChangeModelContext
	ActionRestoreModel       = audit_entity.ActionRestoreModel
	ActionDeleteModel        = audit_entity.ActionDeleteModel

	ObjectAccount     = audit_entity.ObjectAccount
	ObjectDevice      = audit_entity.ObjectDevice
	ObjectSession     = audit_entity.ObjectSession
	ObjectToken       = audit_entity.ObjectToken
	ObjectPortForward = audit_entity.ObjectPortForward
	ObjectSettings    = audit_entity.ObjectSettings
	ObjectModel       = audit_entity.ObjectModel
)

var (
	ErrActionInvalid = audit_entity.ErrActionInvalid
	ErrActorMissing  = audit_entity.ErrActorMissing
)

// Filter 是清单的筛选条件与分页。Page 从 1 开始；Size 为 0 取 DefaultPageSize，
// 超过 MaxPageSize 按 MaxPageSize。
type Filter struct {
	ActorID int64
	Action  string
	SinceMs int64
	// Q 匹配对象名称或对象 ID。
	Q    string
	Page int
	Size int
}

// Actor 是筛选下拉里的一个操作者。
type Actor struct {
	ID   int64
	Name string
}

// AuditSvc 是审计日志服务。
type AuditSvc interface {
	// Record 在调用方的数据库事务里写一条记录：context 必须带着那个事务
	// （db.WithContextDB），错误原样交回，由调用方回滚整个操作。
	Record(ctx context.Context, e Entry) error
	// List 按时间倒序交出当前一页与过滤后的总数。
	List(ctx context.Context, f Filter) ([]Entry, int64, error)
	// Actors 列出日志里出现过的操作者。
	Actors(ctx context.Context) ([]Actor, error)
}

type auditSvc struct{}

var defaultAudit AuditSvc = &auditSvc{}

// Audit 是服务单例。
func Audit() AuditSvc { return defaultAudit }

func (s *auditSvc) Record(ctx context.Context, e Entry) error {
	if err := e.Check(); err != nil {
		return err
	}
	// 写入时刻由服务端定：调用方给的 createtime 不可信，也不能靠客户端补。
	e.Createtime = time.Now().UnixMilli()
	return audit_repo.Audit().Create(ctx, &e)
}

func (s *auditSvc) List(ctx context.Context, f Filter) ([]Entry, int64, error) {
	page, size := f.Page, f.Size
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = DefaultPageSize
	}
	if size > MaxPageSize {
		size = MaxPageSize
	}
	rows, total, err := audit_repo.Audit().List(ctx, audit_repo.ListQuery{
		ActorID: f.ActorID,
		Action:  f.Action,
		SinceMs: f.SinceMs,
		Q:       strings.TrimSpace(f.Q),
		Offset:  (page - 1) * size,
		Limit:   size,
	})
	if err != nil {
		return nil, 0, err
	}
	entries := make([]Entry, 0, len(rows))
	for _, row := range rows {
		entries = append(entries, *row)
	}
	return entries, total, nil
}

func (s *auditSvc) Actors(ctx context.Context) ([]Actor, error) {
	rows, err := audit_repo.Audit().Actors(ctx)
	if err != nil {
		return nil, err
	}
	actors := make([]Actor, 0, len(rows))
	for _, row := range rows {
		actors = append(actors, Actor{ID: row.ID, Name: row.Name})
	}
	return actors, nil
}

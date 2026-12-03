// Package audit_repo 是 admin_audit_logs 的数据访问。
package audit_repo

import (
	"context"
	"strings"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/model/entity/audit_entity"
)

//go:generate mockgen -source audit.go -destination mock_audit_repo/mock_audit.go

// ListQuery 是审计清单的过滤条件与分页窗口。零值表示不过滤；Offset/Limit 由服务层
// 夹好，仓储按收到的值原样下推。
type ListQuery struct {
	ActorID int64
	Action  string
	SinceMs int64
	// Q 按对象名称或对象 ID 模糊匹配（LIKE，通配符会被转义成字面量）。
	Q      string
	Offset int
	Limit  int
}

// Actor 是审计清单里出现过的一个操作者（筛选下拉的选项）。
type Actor struct {
	ID   int64  `gorm:"column:actor_id"`
	Name string `gorm:"column:actor_name"`
}

// AuditRepo 是 admin_audit_logs 的数据访问。写入走调用方的事务：db.Ctx(ctx) 认
// db.WithContextDB 放进去的那条连接，所以这里不再自己开事务。
type AuditRepo interface {
	Create(ctx context.Context, e *audit_entity.Entry) error
	// List 按 createtime 倒序交出当前一页，并给出过滤后的总数。
	List(ctx context.Context, q ListQuery) ([]*audit_entity.Entry, int64, error)
	// Actors 列出日志里出现过的操作者，每个账号一行。
	Actors(ctx context.Context) ([]Actor, error)
}

var defaultAudit AuditRepo

func Audit() AuditRepo          { return defaultAudit }
func RegisterAudit(i AuditRepo) { defaultAudit = i }
func NewAudit() AuditRepo       { return &repo{} }

type repo struct{}

func (r *repo) Create(ctx context.Context, e *audit_entity.Entry) error {
	return db.Ctx(ctx).Create(e).Error
}

func (r *repo) List(ctx context.Context, q ListQuery) ([]*audit_entity.Entry, int64, error) {
	var total int64
	if err := r.scoped(ctx, q).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	tx := r.scoped(ctx, q).Order("createtime DESC, id DESC")
	if q.Limit > 0 {
		tx = tx.Limit(q.Limit)
	}
	if q.Offset > 0 {
		tx = tx.Offset(q.Offset)
	}
	var out []*audit_entity.Entry
	if err := tx.Find(&out).Error; err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

func (r *repo) Actors(ctx context.Context) ([]Actor, error) {
	var out []Actor
	// 一个账号在日志里可能换过名字：按账号分组、取字典序最大的那个，保证下拉里一个
	// 账号只有一个选项（历史名字留在各自的记录行里）。
	err := db.Ctx(ctx).Model(&audit_entity.Entry{}).
		Select("actor_id, MAX(actor_name) AS actor_name").
		Group("actor_id").Order("actor_id").Scan(&out).Error
	if err != nil {
		return nil, err
	}
	return out, nil
}

// scoped 把过滤条件拼成同一段 WHERE，List 的计数与取行因此永远看同一批行。
func (r *repo) scoped(ctx context.Context, q ListQuery) *gorm.DB {
	tx := db.Ctx(ctx).Model(&audit_entity.Entry{})
	if q.ActorID > 0 {
		tx = tx.Where("actor_id = ?", q.ActorID)
	}
	if q.Action != "" {
		tx = tx.Where("action = ?", q.Action)
	}
	if q.SinceMs > 0 {
		tx = tx.Where("createtime >= ?", q.SinceMs)
	}
	if q.Q != "" {
		// MySQL 的 LIKE 默认以反斜杠为转义符：先把用户输入里的 \ % _ 变成字面量，
		// 搜索框里敲的 % 才是「百分号」而不是「匹配任何东西」。
		pattern := "%" + escapeLike(q.Q) + "%"
		tx = tx.Where("object_name LIKE ? OR object_id LIKE ?", pattern, pattern)
	}
	return tx
}

// escapeLike 转义 LIKE 里三个有特殊含义的字符；反斜杠必须先转，否则会把后面刚加上
// 的转义符再转一遍。
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

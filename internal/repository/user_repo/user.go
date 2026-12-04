// Package user_repo 维护 users 表读写。
package user_repo

import (
	"context"
	"strings"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
)

//go:generate mockgen -source user.go -destination mock_user_repo/mock_user.go

type UserRepo interface {
	Create(ctx context.Context, u *user_entity.User) error
	Find(ctx context.Context, id int64) (*user_entity.User, error)
	// FindIgnoreStatus 按 id 取账号行且不过滤状态：封禁 / 其它非 ACTIVE 状态的行也会被
	// 取回，交给 user_entity.Check 判定，而不是被 Find 的 status=ACTIVE 过滤成 (nil, nil)。
	FindIgnoreStatus(ctx context.Context, id int64) (*user_entity.User, error)
	FindByEmail(ctx context.Context, email string) (*user_entity.User, error)
	// WebAuthnHandle 取该账号的 WebAuthn user handle；从未生成过时返回空。
	//
	// handle 不在 user_entity.User 上：那个结构体是 Save 的写入面，多一个字段就意味着
	// 每一次账号更新都会连带重写这一列，而它一旦发出去就绝不能变（可发现凭证把它存进了
	// 认证器）。单独一对读写方法把它圈在这里。
	WebAuthnHandle(ctx context.Context, id int64) ([]byte, error)
	// SetWebAuthnHandleIfEmpty 只在该列仍为空时写入，返回是否由本次写入落定。
	// 多副本同时首次注册通行密钥时，由数据库裁决谁先写成，竞败方拿 false 回头再读一次。
	SetWebAuthnHandleIfEmpty(ctx context.Context, id int64, handle []byte) (bool, error)
	// ListForAdmin 交出后台账号清单的一页与过滤后的总数（规格 2026-12-03「账号」）。
	ListForAdmin(ctx context.Context, q ListQuery) ([]*user_entity.User, int64, error)
	// CountsForAdmin 交出概览的账号三格：总数、sinceMs 之后注册的（createtime 是毫秒）
	// 与已封禁数，一条查询读完。
	CountsForAdmin(ctx context.Context, sinceMs int64) (AdminUserCounts, error)
	// SetStatus 改账号状态（封禁/解封）。封禁的账号不在 Find 的结论里，所以这个写入口
	// 不能顺带过滤状态，否则解封就再也写不回去。
	SetStatus(ctx context.Context, id int64, status int) error
}

// ListQuery 是后台账号清单的筛选条件与分页窗口。零值表示不过滤；Offset/Limit 由
// 服务层夹好，仓储按收到的值原样下推。
type ListQuery struct {
	// Q 按名字或邮箱模糊匹配（LIKE，通配符会被转义成字面量）。
	Q string
	// Status 是 users.status 的取值，0 表示不按状态过滤。
	Status int
	// AdminOnly 只看管理员。
	AdminOnly bool
	Offset    int
	Limit     int
}

// AdminUserCounts 是概览「账号」一格的三个数字（规格 2026-12-03「概览」）。
type AdminUserCounts struct {
	Total  int64 `gorm:"column:total"`
	New7d  int64 `gorm:"column:new_7d"`
	Banned int64 `gorm:"column:banned"`
}

var defaultUser UserRepo

func User() UserRepo          { return defaultUser }
func RegisterUser(i UserRepo) { defaultUser = i }
func NewUser() UserRepo       { return &userRepo{} }

type userRepo struct{}

func (u *userRepo) Create(ctx context.Context, e *user_entity.User) error {
	return db.Ctx(ctx).Create(e).Error
}

func (u *userRepo) Find(ctx context.Context, id int64) (*user_entity.User, error) {
	return dbutil.FindOne[user_entity.User](db.Ctx(ctx).Where("id=? AND status=?", id, consts.ACTIVE))
}

func (u *userRepo) FindIgnoreStatus(ctx context.Context, id int64) (*user_entity.User, error) {
	return dbutil.FindOne[user_entity.User](db.Ctx(ctx).Where("id=?", id))
}

func (u *userRepo) FindByEmail(ctx context.Context, email string) (*user_entity.User, error) {
	return dbutil.FindOne[user_entity.User](db.Ctx(ctx).Where("email=? AND status=?", email, consts.ACTIVE))
}

func (u *userRepo) SetStatus(ctx context.Context, id int64, status int) error {
	return db.Ctx(ctx).Model(&user_entity.User{}).Where("id=?", id).Update("status", status).Error
}

func (u *userRepo) WebAuthnHandle(ctx context.Context, id int64) ([]byte, error) {
	var row struct {
		WebAuthnHandle []byte `gorm:"column:webauthn_handle"`
	}
	if err := db.Ctx(ctx).Model(&user_entity.User{}).Select("webauthn_handle").
		Where("id=?", id).Limit(1).Scan(&row).Error; err != nil {
		return nil, err
	}
	return row.WebAuthnHandle, nil
}

func (u *userRepo) SetWebAuthnHandleIfEmpty(ctx context.Context, id int64, handle []byte) (bool, error) {
	res := db.Ctx(ctx).Model(&user_entity.User{}).
		Where("id=? AND (webauthn_handle IS NULL OR webauthn_handle='')", id).
		Update("webauthn_handle", handle)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// ListForAdmin 按注册时间倒序交出后台账号清单的一页。计数与取行走同一段 WHERE
// （scoped），因此 total 永远是「这批筛选条件下有多少账号」而不是本页条数。
func (u *userRepo) ListForAdmin(ctx context.Context, q ListQuery) ([]*user_entity.User, int64, error) {
	var total int64
	if err := u.scoped(ctx, q).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	tx := u.scoped(ctx, q).Order("createtime DESC, id DESC")
	if q.Limit > 0 {
		tx = tx.Limit(q.Limit)
	}
	if q.Offset > 0 {
		tx = tx.Offset(q.Offset)
	}
	var out []*user_entity.User
	if err := tx.Find(&out).Error; err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// CountsForAdmin 一条查询读出概览的账号三格：总数、sinceMs 之后注册的、已封禁的。
// createtime 是 Unix 毫秒，7 天边界由调用方算好传进来（仓储不认「7 天」这件事）。
func (u *userRepo) CountsForAdmin(ctx context.Context, sinceMs int64) (AdminUserCounts, error) {
	var out AdminUserCounts
	err := db.Ctx(ctx).Raw(
		"SELECT COUNT(*) AS total, "+
			"COALESCE(SUM(createtime >= ?),0) AS new_7d, "+
			"COALESCE(SUM(status = ?),0) AS banned FROM users",
		sinceMs, consts.BAN,
	).Scan(&out).Error
	if err != nil {
		return AdminUserCounts{}, err
	}
	return out, nil
}

// scoped 把筛选条件拼成同一段 WHERE。
func (u *userRepo) scoped(ctx context.Context, q ListQuery) *gorm.DB {
	tx := db.Ctx(ctx).Model(&user_entity.User{})
	if q.Q != "" {
		// MySQL 的 LIKE 默认以反斜杠为转义符：先把用户输入里的 \ % _ 变成字面量，
		// 搜索框里敲的 % 才是「百分号」而不是「匹配任何东西」。
		pattern := "%" + escapeLike(q.Q) + "%"
		tx = tx.Where("display_name LIKE ? OR email LIKE ?", pattern, pattern)
	}
	if q.Status != 0 {
		tx = tx.Where("status=?", q.Status)
	}
	if q.AdminOnly {
		// 只筛管理员，不 JOIN：user_admins 上 user_id 唯一，EXISTS 与内连接同义，
		// 而它不会把 users 的行复制一份。
		tx = tx.Where("EXISTS (SELECT 1 FROM user_admins WHERE user_admins.user_id = users.id)")
	}
	return tx
}

// escapeLike 转义 LIKE 里三个有特殊含义的字符；反斜杠必须先转，否则会把后面刚加上
// 的转义符再转一遍。
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

package admin_svc

import (
	"context"
	"strconv"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
)

// GrantAdmin 授予管理员身份（规格 2026-12-03「账号」、决策 5）。本身已是管理员的
// 账号再授予一次是空操作：不开事务、不写审计。已封禁的账号不能当管理员，先解封。
func (s *adminSvc) GrantAdmin(ctx context.Context, actor Actor, accountID int64) error {
	target, err := s.roleTarget(ctx, accountID)
	if err != nil {
		return err
	}
	if target.Status == consts.BAN {
		return i18n.NewForbiddenError(ctx, code.AdminBannedTarget)
	}
	isAdmin, err := user_repo.Admin().IsAdmin(ctx, accountID)
	if err != nil {
		return err
	}
	if isAdmin {
		return nil
	}
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		if err := user_repo.Admin().Grant(txCtx, target.ID); err != nil {
			return err
		}
		return s.audit.Record(txCtx, roleEntry(actor, target, audit_svc.ActionGrantAdmin))
	})
}

// RevokeAdmin 撤销管理员身份。至少保留一位：在事务里对 user_admins 加锁计数，锁住
// 之后才判「撤掉这一个还有没有别人」，两个并发撤销不会都通过。自己不是最后一位时
// 可以撤销自己。本来就不是管理员时是空操作。
func (s *adminSvc) RevokeAdmin(ctx context.Context, actor Actor, accountID int64) error {
	target, err := s.roleTarget(ctx, accountID)
	if err != nil {
		return err
	}
	isAdmin, err := user_repo.Admin().IsAdmin(ctx, accountID)
	if err != nil {
		return err
	}
	if !isAdmin {
		return nil
	}
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		// 加锁读与删行在同一个事务里：锁到提交才放掉，后到的那一笔等它提交后再数，
		// 看到的就是真实的剩余人数。
		n, err := user_repo.Admin().CountForUpdate(txCtx)
		if err != nil {
			return err
		}
		if n <= 1 {
			return i18n.NewForbiddenError(txCtx, code.AdminLastAdmin)
		}
		if err := user_repo.Admin().Revoke(txCtx, target.ID); err != nil {
			return err
		}
		return s.audit.Record(txCtx, roleEntry(actor, target, audit_svc.ActionRevokeAdmin))
	})
}

// roleTarget 校验这次操作的对象：账号要存在。
func (s *adminSvc) roleTarget(ctx context.Context, accountID int64) (*user_entity.User, error) {
	u, err := user_repo.User().FindIgnoreStatus(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, i18n.NewNotFoundError(ctx, code.UserNotFound)
	}
	return u, nil
}

// roleEntry 是授予 / 撤销管理员那条审计：对象是账号，名字记当时的邮箱。
func roleEntry(actor Actor, target *user_entity.User, action string) audit_svc.Entry {
	return audit_svc.Entry{
		ActorID:    actor.ID,
		ActorName:  actor.Name,
		ActorEmail: actor.Email,
		IP:         actor.IP,
		Action:     action,
		ObjectType: audit_svc.ObjectAccount,
		ObjectID:   strconv.FormatInt(target.ID, 10),
		ObjectName: target.Email,
	}
}

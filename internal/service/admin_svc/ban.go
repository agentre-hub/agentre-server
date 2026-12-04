package admin_svc

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/setting_svc"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
)

// maxBanReasonRunes 是封禁原因的字符上限（规格 2026-12-03「账号」）。
const maxBanReasonRunes = 500

// Actor 是一次管理操作的操作者。审计里记的是当时的名字与邮箱，不是之后回查的值。
// 它与保存设置的操作者是同一个类型（setting_svc 是后台写操作里唯一不经本包的那一条），
// 控制器只做一次从请求上下文到它的转换。
type Actor = setting_svc.Actor

// Ban 封禁账号（规格 2026-12-03 决策 15）。状态变更与审计在同一个事务里，提交之后才
// 做三件立即生效的收尾：清闸门缓存、结束全部网页登录、作废全部设备令牌；最后叫每个
// 副本立即复查这个账号已经建好的中继与端口转发连接。
//
// 对已经封禁的账号再封一次是幂等的：状态照写、审计照记、收尾再做一遍——管理员重试
// 一次失败的收尾时，不该先解封再封禁。
func (s *adminSvc) Ban(ctx context.Context, actor Actor, accountID int64, reason string) error {
	reason = strings.TrimSpace(reason)
	if utf8.RuneCountInString(reason) > maxBanReasonRunes {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	target, err := s.actionTarget(ctx, actor, accountID)
	if err != nil {
		return err
	}
	detail := json.RawMessage(nil)
	if reason != "" {
		detail, _ = json.Marshal(map[string]string{"reason": reason})
	}
	if err := s.setStatusAudited(ctx, actor, target, consts.BAN, audit_svc.ActionBan, detail); err != nil {
		return err
	}

	// 事务已提交。三件事彼此独立，任何一件失败都要交回给管理员（他可以重试），但
	// 其余两件仍要尽力做完：停在第一件失败上会留下另一半还能用的凭据。
	var sideEffects []error
	if err := user_svc.InvalidateGate(ctx, accountID); err != nil {
		sideEffects = append(sideEffects, err)
	}
	if auth := auth_svc.Default(); auth != nil {
		if _, err := auth.EndOtherSessions(ctx, accountID, ""); err != nil {
			sideEffects = append(sideEffects, err)
		}
	}
	if err := device_svc.RevokeAllTokens(ctx, accountID); err != nil {
		sideEffects = append(sideEffects, err)
	}
	// 排在清闸门缓存之后：各副本收到就去问闸门，必须问到封禁之后的结论。发不出去只记录、
	// 不交回管理员——已经建好的连接仍会在下一次心跳复查时断开。
	accountchan_svc.RecheckConnectionsBestEffort(ctx, accountID)
	return errors.Join(sideEffects...)
}

// Unban 解封账号：只恢复登录能力。设备令牌已经作废，设备需要在设备上重新登录；网页
// 登录已经结束，不在这里恢复。
func (s *adminSvc) Unban(ctx context.Context, actor Actor, accountID int64) error {
	target, err := s.actionTarget(ctx, actor, accountID)
	if err != nil {
		return err
	}
	if err := s.setStatusAudited(ctx, actor, target, consts.ACTIVE, audit_svc.ActionUnban, nil); err != nil {
		return err
	}
	return user_svc.InvalidateGate(ctx, accountID)
}

// actionTarget 校验这次操作的对象：账号要存在，不能是自己，也不能是另一个管理员
// （决策 5：要操作管理员先取消他的管理员身份）。
func (s *adminSvc) actionTarget(ctx context.Context, actor Actor, accountID int64) (*user_entity.User, error) {
	u, err := user_repo.User().FindIgnoreStatus(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, i18n.NewNotFoundError(ctx, code.UserNotFound)
	}
	if actor.ID == accountID {
		return nil, i18n.NewForbiddenError(ctx, code.AdminSelf)
	}
	isAdmin, err := user_repo.Admin().IsAdmin(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if isAdmin {
		return nil, i18n.NewForbiddenError(ctx, code.AdminTarget)
	}
	return u, nil
}

// setStatusAudited 在一个事务里改状态并写审计：审计写不进去就回滚，状态不会变。
func (s *adminSvc) setStatusAudited(
	ctx context.Context, actor Actor, target *user_entity.User,
	status int, action string, detail json.RawMessage,
) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		if err := user_repo.User().SetStatus(txCtx, target.ID, status); err != nil {
			return err
		}
		return s.audit.Record(txCtx, audit_svc.Entry{
			ActorID:    actor.ID,
			ActorName:  actor.Name,
			ActorEmail: actor.Email,
			IP:         actor.IP,
			Action:     action,
			ObjectType: audit_svc.ObjectAccount,
			ObjectID:   strconv.FormatInt(target.ID, 10),
			ObjectName: target.Email,
			Detail:     string(detail),
		})
	})
}

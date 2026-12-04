package admin_svc

import (
	"context"
	"strconv"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/i18n"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
)

// maxSessionNameRunes 是审计对象名称里 User-Agent 的字符上限：UA 由客户端决定，
// 原样进审计会把一条记录撑到 512 字节（会话的存储宽度）。
const maxSessionNameRunes = 120

// RevokeDevice 撤销一台设备（规格 2026-12-03「设备」）：效果与所有者在控制台里
// 撤销同一台设备相同。审计先在一个事务里写下，提交之后才真正撤销——记不下就不撤。
func (s *adminSvc) RevokeDevice(ctx context.Context, actor Actor, deviceID int64) error {
	d, err := device_repo.Device().Find(ctx, deviceID)
	if err != nil {
		return err
	}
	if d == nil {
		return i18n.NewNotFoundError(ctx, code.DeviceNotFound)
	}
	// 封禁的账号照样可以撤销它的设备：后台要管的就是这些账号。设备行还在，账号
	// 就应当还在；查不到只能如实报 404，不能编一个空的邮箱进审计。
	owner, err := user_repo.User().FindIgnoreStatus(ctx, d.UserID)
	if err != nil {
		return err
	}
	if owner == nil {
		return i18n.NewNotFoundError(ctx, code.UserNotFound)
	}
	// 先确认撤销方已装配：审计写下之后才发现撤不了，会留下一条与实际结果不符的记录。
	devices := device_svc.Default()
	if devices == nil {
		return i18n.NewInternalError(ctx, code.ServerError)
	}
	if err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return s.audit.Record(db.WithContextDB(ctx, tx), audit_svc.Entry{
			ActorID:    actor.ID,
			ActorName:  actor.Name,
			ActorEmail: actor.Email,
			IP:         actor.IP,
			Action:     audit_svc.ActionRevokeDevice,
			ObjectType: audit_svc.ObjectDevice,
			ObjectID:   strconv.FormatInt(d.ID, 10),
			ObjectName: d.EffectiveName() + " · " + owner.Email,
		})
	}); err != nil {
		return err
	}
	return devices.Revoke(ctx, deviceID)
}

// EndSession 结束一个账号的一条网页登录（规格 2026-12-03「账号」）：按句柄找回
// 那一条会话，审计提交之后才删除。管理员自己正在用的那一条拒绝——那等于当场把
// 自己登出后台，页面上也从不提供这一项。
func (s *adminSvc) EndSession(
	ctx context.Context, actor Actor, currentSID string, accountID int64, handle string,
) error {
	target, err := user_repo.User().FindIgnoreStatus(ctx, accountID)
	if err != nil {
		return err
	}
	if target == nil {
		return i18n.NewNotFoundError(ctx, code.UserNotFound)
	}
	auth := auth_svc.Default()
	if auth == nil {
		return i18n.NewInternalError(ctx, code.ServerError)
	}
	info, ok, err := auth.FindSessionByHandle(ctx, accountID, handle)
	if err != nil {
		return err
	}
	if !ok {
		return i18n.NewNotFoundError(ctx, code.NotFound)
	}
	if accountID == actor.ID && currentSID != "" && info.SID == currentSID {
		return i18n.NewError(ctx, code.AdminCurrentSession)
	}
	if err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return s.audit.Record(db.WithContextDB(ctx, tx), audit_svc.Entry{
			ActorID:    actor.ID,
			ActorName:  actor.Name,
			ActorEmail: actor.Email,
			IP:         actor.IP,
			Action:     audit_svc.ActionEndSession,
			ObjectType: audit_svc.ObjectSession,
			ObjectID:   handle,
			ObjectName: truncateRunes(info.UserAgent, maxSessionNameRunes) + " · " + target.Email,
		})
	}); err != nil {
		return err
	}
	return auth.EndSession(ctx, info.SID)
}

// truncateRunes 按字符数截断，落刀点在字符边界上：按字节切会切出半个 rune，审计
// 里就多一段乱码尾巴。
func truncateRunes(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit])
}

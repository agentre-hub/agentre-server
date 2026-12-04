package admin_svc

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/i18n"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
)

// SignOutAll 让一个账号退出所有登录（规格 2026-12-03「账号」）：结束它全部网页登录
// 并作废它全部设备令牌，设备本身留在列表里，个人令牌不受影响。
//
// 对自己是「退出其它登录」：只结束自己别的网页登录，当前这次保留，设备令牌一枚都
// 不动。审计先在一个事务里写下，提交之后才做收尾——记不下就不执行。
func (s *adminSvc) SignOutAll(ctx context.Context, actor Actor, currentSID string, accountID int64) (int, error) {
	target, err := user_repo.User().FindIgnoreStatus(ctx, accountID)
	if err != nil {
		return 0, err
	}
	if target == nil {
		return 0, i18n.NewNotFoundError(ctx, code.UserNotFound)
	}

	self := accountID == actor.ID
	var detail json.RawMessage
	if self {
		detail, _ = json.Marshal(map[string]bool{"self": true})
	}
	if err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return s.audit.Record(db.WithContextDB(ctx, tx), audit_svc.Entry{
			ActorID:    actor.ID,
			ActorName:  actor.Name,
			ActorEmail: actor.Email,
			IP:         actor.IP,
			Action:     audit_svc.ActionSignOutAll,
			ObjectType: audit_svc.ObjectAccount,
			ObjectID:   strconv.FormatInt(target.ID, 10),
			ObjectName: target.Email,
			Detail:     string(detail),
		})
	}); err != nil {
		return 0, err
	}

	// 事务已提交。两件收尾彼此独立，任何一件失败都要交回管理员（他可以重试），但
	// 另一件仍要尽力做完。
	current := ""
	if self {
		current = currentSID
	}
	ended := 0
	var sideEffects []error
	if auth := auth_svc.Default(); auth != nil {
		n, err := auth.EndOtherSessions(ctx, accountID, current)
		if err != nil {
			sideEffects = append(sideEffects, err)
		} else {
			ended = n
		}
	}
	if !self {
		if err := device_svc.RevokeAllTokens(ctx, accountID); err != nil {
			sideEffects = append(sideEffects, err)
		}
	}
	return ended, errors.Join(sideEffects...)
}

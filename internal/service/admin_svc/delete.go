package admin_svc

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/i18n"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/admin_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	"github.com/agentre-hub/agentre-server/internal/service/attachment_svc"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/git_repo_svc"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
)

// DeleteAccount 永久删除一个账号及其全部数据（规格 2026-12-03「账号」删除账号）。
//
// 删除不可撤销，所以请求必须带上这个账号的邮箱（不区分大小写、两侧空白裁掉）：管理
// 员抄错一个字母就不删。自己与别的管理员仍然拒绝——先撤销管理员身份。
//
// 审计与全部数据行在同一个事务里删（决策 17：记不下就不执行）。审计日志本身活过
// 账号，保留当时的邮箱作为对象名。提交之后才结束它的网页登录、清掉闸门缓存，最后叫
// 每个副本立即复查这个账号已经建好的中继与端口转发连接（规格「断开其全部连接」）：
// 它们读的是同一道闸门，闸门一清、信号一到就断，心跳复查只是兜底。
func (s *adminSvc) DeleteAccount(ctx context.Context, actor Actor, accountID int64, confirmEmail string) error {
	target, err := s.actionTarget(ctx, actor, accountID)
	if err != nil {
		return err
	}
	// 空确认邮箱永远不算抄对了（邮箱列非空，但「没输入」不能等于「是的，就是它」）。
	confirm := strings.TrimSpace(confirmEmail)
	if confirm == "" || !strings.EqualFold(confirm, strings.TrimSpace(target.Email)) {
		return i18n.NewError(ctx, code.AdminConfirmMismatch)
	}

	if err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		if err := s.audit.Record(txCtx, audit_svc.Entry{
			ActorID:    actor.ID,
			ActorName:  actor.Name,
			ActorEmail: actor.Email,
			IP:         actor.IP,
			Action:     audit_svc.ActionDeleteAccount,
			ObjectType: audit_svc.ObjectAccount,
			ObjectID:   strconv.FormatInt(target.ID, 10),
			ObjectName: target.Email,
		}); err != nil {
			return err
		}
		return admin_repo.Account().PurgeAccount(txCtx, accountID)
	}); err != nil {
		return err
	}

	// 事务已提交。两件收尾彼此独立，任何一件失败都要交回管理员（他可以重试），但
	// 另一件仍要尽力做完：停在第一件失败上会留下一个还能用的网页登录。
	var sideEffects []error
	if err := user_svc.InvalidateGate(ctx, accountID); err != nil {
		sideEffects = append(sideEffects, err)
	}
	if auth := auth_svc.Default(); auth != nil {
		if _, err := auth.EndOtherSessions(ctx, accountID, ""); err != nil {
			sideEffects = append(sideEffects, err)
		}
	}
	if gitSvc := git_repo_svc.Default(); gitSvc != nil {
		if err := gitSvc.PurgeUserDir(ctx, accountID); err != nil {
			sideEffects = append(sideEffects, err)
		}
	}
	if attSvc := attachment_svc.Default(); attSvc != nil {
		if err := attSvc.PurgeAccountDir(ctx, accountID); err != nil {
			sideEffects = append(sideEffects, err)
		}
	}
	if uiSvc := plugin_ui_svc.Default(); uiSvc != nil {
		if err := uiSvc.PurgeAccountDir(ctx, accountID); err != nil {
			sideEffects = append(sideEffects, err)
		}
	}
	// 排在清闸门缓存之后：各副本收到就去问闸门，必须问到删除之后的结论。发不出去只记录、
	// 不交回管理员——已经建好的连接仍会在下一次心跳复查时断开。
	accountchan_svc.RecheckConnectionsBestEffort(ctx, accountID)
	return errors.Join(sideEffects...)
}

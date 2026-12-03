package admin_svc

import (
	"context"
	"strconv"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/i18n"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/personal_token_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	"github.com/agentre-hub/agentre-server/internal/service/personal_token_svc"
)

// 后台「连接 · 个人令牌」两件事（规格 2026-12-03「连接」）：全站令牌的一页清单，以及
// 吊销一枚令牌。
//
// 吊销走所有者那条吊销的同一个结果（personal_token_svc.RevokeByID）：删掉那一行之后
// ResolveBearer 的下一次查询就查不到它，中继连接心跳的 WatchRelayCredential 也随之判定
// 撤销——个人令牌没有缓存，所以「立即失效」就是删掉这一行本身。

// TokenQuery 是后台个人令牌清单的分页窗口。Page 从 1 开始；Size 为 0 取缺省（50），
// 超过上限（100）按上限。
type TokenQuery struct {
	Page int
	Size int
}

// TokenAccount 是令牌所属账号的三格身份事实。
type TokenAccount struct {
	ID    int64
	Name  string
	Email string
}

// AdminTokenItem 是个人令牌清单的一行：令牌可展示的事实（名称、创建、最后使用、到期）
// 与所属账号。密钥摘要与范围不进这份形状（Hard invariant）。
type AdminTokenItem struct {
	ID         int64
	Name       string
	Account    TokenAccount
	CreatedAt  int64
	LastUsedAt int64
	ExpiresAt  int64
}

// TokenPage 是清单的一页与整张表的条数。
type TokenPage struct {
	Items []AdminTokenItem
	Total int64
}

const (
	defaultTokenPageSize = 50
	maxTokenPageSize     = 100
)

// Tokens 交出后台个人令牌清单的一页（规格 2026-12-03「连接 · 个人令牌」），创建时间
// 倒序。
func (s *adminSvc) Tokens(ctx context.Context, q TokenQuery) (TokenPage, error) {
	page, size := tokenPaging(q.Page, q.Size)
	rows, total, err := personal_token_repo.PersonalToken().ListForAdmin(ctx, personal_token_repo.AdminTokenQuery{
		Offset: (page - 1) * size,
		Limit:  size,
	})
	if err != nil {
		return TokenPage{}, err
	}
	out := TokenPage{Items: make([]AdminTokenItem, 0, len(rows)), Total: total}
	for _, row := range rows {
		out.Items = append(out.Items, AdminTokenItem{
			ID:   row.ID,
			Name: row.Name,
			Account: TokenAccount{
				ID: row.UserID, Name: row.OwnerName, Email: row.OwnerEmail,
			},
			CreatedAt:  row.Createtime,
			LastUsedAt: row.LastUsedAt,
			ExpiresAt:  row.ExpiresAt,
		})
	}
	return out, nil
}

// RevokeToken 吊销任意账号的一枚令牌（规格 2026-12-03「连接」）：效果与所有者在控制台
// 吊销相同。审计与删除在同一个事务里（决策 17：记不下就不删）；并发下另一次吊销已经把
// 行删掉时删除是 0 行，事务回滚、这次答 404——不为一次没有发生的吊销留一条日志。
func (s *adminSvc) RevokeToken(ctx context.Context, actor Actor, tokenID int64) error {
	row, err := personal_token_repo.PersonalToken().Find(ctx, tokenID)
	if err != nil {
		return err
	}
	if row == nil {
		return i18n.NewNotFoundError(ctx, code.NotFound)
	}
	// 审计的对象名要「令牌名 · 所有者邮箱」；账号行可能已被封禁，所以读不受状态过滤的
	// 那一份。
	owner, err := user_repo.User().FindIgnoreStatus(ctx, row.UserID)
	if err != nil {
		return err
	}
	email := ""
	if owner != nil {
		email = owner.Email
	}
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		if err := s.audit.Record(txCtx, audit_svc.Entry{
			ActorID:    actor.ID,
			ActorName:  actor.Name,
			ActorEmail: actor.Email,
			IP:         actor.IP,
			Action:     audit_svc.ActionRevokeToken,
			ObjectType: audit_svc.ObjectToken,
			ObjectID:   strconv.FormatInt(row.ID, 10),
			ObjectName: tokenAuditName(row.Name, email),
		}); err != nil {
			return err
		}
		if _, err := personal_token_svc.RevokeByID(txCtx, row.ID); err != nil {
			return err
		}
		return nil
	})
}

// tokenAuditName 拼出审计对象名：令牌名 · 所有者邮箱（规格 2026-12-03「审计日志」）。
func tokenAuditName(name, email string) string { return name + " · " + email }

func tokenPaging(page, size int) (int, int) {
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = defaultTokenPageSize
	}
	if size > maxTokenPageSize {
		size = maxTokenPageSize
	}
	return page, size
}

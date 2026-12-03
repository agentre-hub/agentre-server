package personal_token_repo

import (
	"context"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/model/entity/personal_token_entity"
)

// 后台个人令牌清单（规格 2026-12-03「连接 · 个人令牌」）：管理员要在一页里看到全站
// 每枚令牌的名字、所属账号、创建、最后使用与到期，所以账号的身份事实在同一条 SQL 里
// JOIN 出来，不按行回查。
//
// 只取这几格：密钥摘要与范围不进这一份形状，也就不可能顺着答复漏出去（Hard
// invariant）。LEFT JOIN 而不是 INNER：漏掉一行就等于那枚令牌在后台永远吊销不掉。

// AdminTokenQuery 是后台个人令牌清单的分页窗口。Offset/Limit 由服务层夹好，仓储按收
// 到的值原样下推。
type AdminTokenQuery struct {
	Offset int
	Limit  int
}

// AdminToken 是后台个人令牌清单的一行：令牌可展示的事实加上所属账号的名字与邮箱。
type AdminToken struct {
	ID         int64
	Name       string
	UserID     int64
	Createtime int64
	LastUsedAt int64
	ExpiresAt  int64
	OwnerName  string
	OwnerEmail string
}

const adminTokenColumns = "personal_tokens.id, personal_tokens.name, " +
	"personal_tokens.user_id, personal_tokens.createtime, " +
	"personal_tokens.last_used_at, personal_tokens.expires_at, " +
	"COALESCE(users.display_name,'') AS owner_name, " +
	"COALESCE(users.email,'') AS owner_email"

func adminTokenScoped(ctx context.Context) *gorm.DB {
	return db.Ctx(ctx).Model(&personal_token_entity.PersonalToken{}).
		Joins("LEFT JOIN users ON users.id = personal_tokens.user_id")
}

// ListForAdmin 按创建时间倒序交出后台个人令牌清单的一页与整张表的条数。id 是次级排序，
// 同一毫秒创建的两枚不会让分页在两次请求间换行。
func (r *repo) ListForAdmin(ctx context.Context, q AdminTokenQuery) ([]*AdminToken, int64, error) {
	var total int64
	if err := adminTokenScoped(ctx).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	tx := adminTokenScoped(ctx).
		Select(adminTokenColumns).
		Order("personal_tokens.createtime DESC, personal_tokens.id DESC")
	if q.Limit > 0 {
		tx = tx.Limit(q.Limit)
	}
	if q.Offset > 0 {
		tx = tx.Offset(q.Offset)
	}
	var out []*AdminToken
	if err := tx.Scan(&out).Error; err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

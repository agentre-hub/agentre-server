package attachment_repo

import (
	"context"

	"github.com/cago-frame/cago/database/db"
)

// UsageRepo 提供按账号聚合附件字节数的只读接口，供配额核算与后台用量页共用。
type UsageRepo interface {
	SumSizeByAccount(ctx context.Context, accountID int64) (int64, error)
	StorageBytesByAllAccounts(ctx context.Context) (map[int64]int64, error)
}

const storageBytesAllAccountsSQL = "SELECT account_id, COALESCE(SUM(size),0) AS bytes " +
	"FROM review_attachments GROUP BY account_id"

// Usage 返回附件用量聚合。生产上注册的 AttachmentRepo 直接满足该接口；
// 若尚未注册（例如只测 git 仓库或用量的单测未装配附件仓储），返回 nil 让调用方按 0 计。
func Usage() UsageRepo {
	if u, ok := defaultRepo.(UsageRepo); ok {
		return u
	}
	return nil
}

// StorageBytesByAllAccounts 一次 GROUP BY 读出全站附件占用（按 account_id 分组）。
func (r *repo) StorageBytesByAllAccounts(ctx context.Context) (map[int64]int64, error) {
	var rows []struct {
		AccountID int64 `gorm:"column:account_id"`
		Bytes     int64 `gorm:"column:bytes"`
	}
	if err := db.Ctx(ctx).Raw(storageBytesAllAccountsSQL).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, row := range rows {
		out[row.AccountID] = row.Bytes
	}
	return out, nil
}

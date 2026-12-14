package git_repo_repo

import (
	"context"

	"github.com/cago-frame/cago/database/db"
)

// UsageRepo 是后台用量页需要的只读聚合：每个账号的托管仓库占用。
type UsageRepo interface {
	// StorageBytesByAllUsers 交出全部账号的仓库占用（字节，按 user_id 分组）。
	StorageBytesByAllUsers(ctx context.Context) (map[int64]int64, error)
}

// storageBytesAllUsersSQL 是全站仓库占用的唯一一条聚合语句。停用的仓库仍占磁盘，
// 与启用的仓库同样计入；size_bytes 是推送后按目录重算的已核算值。
const storageBytesAllUsersSQL = "SELECT user_id, COALESCE(SUM(size_bytes),0) AS bytes " +
	"FROM git_repos GROUP BY user_id"

// Usage 返回仓库用量聚合。生产上注册的 GitRepoRepo（*repo）就实现它，于是与推送
// 记账读写同一个仓储；测试注入的仓储桩只要也实现这一格，就会被这里选中。
func Usage() UsageRepo {
	if u, ok := defaultRepo.(UsageRepo); ok {
		return u
	}
	// 组合根还没注册（或注册的是别的实现）时仍给出可用的默认实现：用量页不能因为
	// 少一次注册就 panic。
	return &repo{}
}

// StorageBytesByAllUsers 一次 GROUP BY 读出全站仓库占用，不按账号逐条查。
func (r *repo) StorageBytesByAllUsers(ctx context.Context) (map[int64]int64, error) {
	var rows []struct {
		UserID int64 `gorm:"column:user_id"`
		Bytes  int64 `gorm:"column:bytes"`
	}
	if err := db.Ctx(ctx).Raw(storageBytesAllUsersSQL).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, row := range rows {
		out[row.UserID] = row.Bytes
	}
	return out, nil
}

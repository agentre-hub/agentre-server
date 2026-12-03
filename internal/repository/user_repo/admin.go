package user_repo

import (
	"context"
	"time"

	"github.com/cago-frame/cago/database/db"

	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
)

//go:generate mockgen -source admin.go -destination mock_user_repo/mock_admin.go

// AdminRepo 维护 user_admins / admin_bootstrap 两张表。
type AdminRepo interface {
	IsAdmin(ctx context.Context, userID int64) (bool, error)
	Count(ctx context.Context) (int64, error)
	// CountForUpdate 在调用方的事务里对 user_admins 加锁计数。撤销管理员时用它：
	// 两个并发撤销都在没有锁的读上看到「还有 2 位」，各自删掉一位，最后一位管理员
	// 就被无声地删没了。FOR UPDATE 让后到的那一笔等前一笔提交后再读。
	CountForUpdate(ctx context.Context) (int64, error)
	// Grant 幂等：已经是管理员时再授予一次不算错误。
	Grant(ctx context.Context, userID int64) error
	Revoke(ctx context.Context, userID int64) error
	ListIDs(ctx context.Context) ([]int64, error)
	// ClaimBootstrap 用 INSERT IGNORE 认领「第一个账号」这个席位，返回是否由本次写入落定。
	// 席位主键恒为 1，所以并发首次建号也只有一方拿到 true。
	ClaimBootstrap(ctx context.Context, userID int64) (bool, error)
}

var defaultAdmin AdminRepo

func Admin() AdminRepo          { return defaultAdmin }
func RegisterAdmin(i AdminRepo) { defaultAdmin = i }
func NewAdmin() AdminRepo       { return &adminRepo{} }

type adminRepo struct{}

func (a *adminRepo) IsAdmin(ctx context.Context, userID int64) (bool, error) {
	ids := make([]int64, 0, 1)
	err := db.Ctx(ctx).Model(&user_entity.Admin{}).
		Where("user_id=?", userID).Limit(1).Pluck("user_id", &ids).Error
	if err != nil {
		return false, err
	}
	return len(ids) > 0, nil
}

func (a *adminRepo) Count(ctx context.Context) (int64, error) {
	var n int64
	err := db.Ctx(ctx).Model(&user_entity.Admin{}).Count(&n).Error
	return n, err
}

func (a *adminRepo) CountForUpdate(ctx context.Context) (int64, error) {
	var n int64
	err := db.Ctx(ctx).Raw("SELECT COUNT(*) FROM user_admins FOR UPDATE").Scan(&n).Error
	return n, err
}

func (a *adminRepo) Grant(ctx context.Context, userID int64) error {
	// 用 upsert 而不是 INSERT IGNORE：只吞「已经是管理员」这一个重复键，
	// 其它写入错误照常上抛。
	return db.Ctx(ctx).Exec(
		"INSERT INTO user_admins (user_id, createtime) VALUES (?,?) "+
			"ON DUPLICATE KEY UPDATE user_id=user_id",
		userID, time.Now().UnixMilli(),
	).Error
}

func (a *adminRepo) Revoke(ctx context.Context, userID int64) error {
	return db.Ctx(ctx).Where("user_id=?", userID).Delete(&user_entity.Admin{}).Error
}

func (a *adminRepo) ListIDs(ctx context.Context) ([]int64, error) {
	ids := make([]int64, 0)
	err := db.Ctx(ctx).Model(&user_entity.Admin{}).Pluck("user_id", &ids).Error
	return ids, err
}

func (a *adminRepo) ClaimBootstrap(ctx context.Context, userID int64) (bool, error) {
	res := db.Ctx(ctx).Exec(
		"INSERT IGNORE INTO admin_bootstrap (id,user_id,createtime) VALUES (1,?,?)",
		userID, time.Now().UnixMilli(),
	)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

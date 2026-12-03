// Package keycheck_repo 是 server_key_checks 的数据访问。
package keycheck_repo

import (
	"context"
	"time"

	"github.com/cago-frame/cago/database/db"

	"github.com/agentre-hub/agentre-server/internal/model/entity/keycheck_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
)

//go:generate mockgen -source keycheck.go -destination mock_keycheck_repo/mock_keycheck.go

// KeyCheckRepo 是加密密钥校验值的数据访问。一个用途一行。
type KeyCheckRepo interface {
	// Get 按用途取校验值。没有行 = 还没写过校验值，交回 (nil, nil)，不是错误。
	Get(ctx context.Context, purpose string) (*keycheck_entity.KeyCheck, error)
	// Insert 写入首次使用时算出的校验值。撞唯一键时把库的错误原样交回去，由调用方
	// 决定怎么处理冲突。
	Insert(ctx context.Context, row *keycheck_entity.KeyCheck) error
	// Update 把某一行的校验值换成新密钥算出的值（轮换时唯一会做的写入）。
	Update(ctx context.Context, id int64, checkValue string) error
}

var defaultKeyCheck KeyCheckRepo

func KeyCheck() KeyCheckRepo          { return defaultKeyCheck }
func RegisterKeyCheck(i KeyCheckRepo) { defaultKeyCheck = i }
func NewKeyCheck() KeyCheckRepo       { return &keyCheckRepo{} }

type keyCheckRepo struct{}

func (r *keyCheckRepo) Get(ctx context.Context, purpose string) (*keycheck_entity.KeyCheck, error) {
	return dbutil.FindOne[keycheck_entity.KeyCheck](db.Ctx(ctx).Where("purpose=?", purpose))
}

func (r *keyCheckRepo) Insert(ctx context.Context, row *keycheck_entity.KeyCheck) error {
	now := time.Now().UnixMilli()
	row.Createtime, row.Updatetime = now, now
	return db.Ctx(ctx).Create(row).Error
}

func (r *keyCheckRepo) Update(ctx context.Context, id int64, checkValue string) error {
	now := time.Now().UnixMilli()
	return db.Ctx(ctx).Model(&keycheck_entity.KeyCheck{}).Where("id=?", id).
		Updates(&keycheck_entity.KeyCheck{CheckValue: checkValue, Updatetime: now}).Error
}

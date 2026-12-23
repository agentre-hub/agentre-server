// Package model_catalog_repo 是 model_catalog_adjustments 的数据访问。
package model_catalog_repo

import (
	"context"
	"errors"

	"github.com/cago-frame/cago/database/db"

	"github.com/agentre-hub/agentre-server/internal/model/entity/model_catalog_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/dberr"
)

//go:generate mockgen -source adjustment.go -destination mock_model_catalog_repo/mock_adjustment.go

// ErrNameTaken 表示这个名字已经有一行：另一次保存先落库了。
var ErrNameTaken = errors.New("model catalog adjustment name taken")

const nameIndex = "uk_model_catalog_adjustments_name"

// AdjustmentRepo 是后台对模型资料的调整。写入都用在调用方的事务里（与审计同一个事务），
// 并发由数据库裁决：新建靠名字的唯一键，修改与删除靠 WHERE 里的版本号。
type AdjustmentRepo interface {
	// ListAll 交回全部调整；一行都没有是正常状态（全部跟随内置）。
	ListAll(ctx context.Context) ([]*model_catalog_entity.Adjustment, error)
	// Create 新建一行并填上它的 ID；名字已被占用时返回 ErrNameTaken。
	Create(ctx context.Context, a *model_catalog_entity.Adjustment) error
	// Update 只在库里仍是 a.Version 时写入，写入后库里的版本是 a.Version+1；返回是否写入。
	Update(ctx context.Context, a *model_catalog_entity.Adjustment) (bool, error)
	// Delete 只在库里仍是 version 时删除；返回是否删除。
	Delete(ctx context.Context, id, version int64) (bool, error)
}

var defaultAdjustment AdjustmentRepo

func Adjustment() AdjustmentRepo          { return defaultAdjustment }
func RegisterAdjustment(i AdjustmentRepo) { defaultAdjustment = i }
func NewAdjustment() AdjustmentRepo       { return &adjustmentRepo{} }

type adjustmentRepo struct{}

func (r *adjustmentRepo) ListAll(ctx context.Context) ([]*model_catalog_entity.Adjustment, error) {
	var out []*model_catalog_entity.Adjustment
	if err := db.Ctx(ctx).Order("id").Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *adjustmentRepo) Create(ctx context.Context, a *model_catalog_entity.Adjustment) error {
	err := db.Ctx(ctx).Create(a).Error
	if dberr.IsDuplicateKey(err, nameIndex) {
		return ErrNameTaken
	}
	return err
}

func (r *adjustmentRepo) Update(ctx context.Context, a *model_catalog_entity.Adjustment) (bool, error) {
	res := db.Ctx(ctx).Model(&model_catalog_entity.Adjustment{}).
		Where("id=? AND version=?", a.ID, a.Version).
		Updates(map[string]any{
			"vendor":             a.Vendor,
			"prices":             a.Prices,
			"context_length":     a.ContextLength,
			"context_source_url": a.ContextSourceURL,
			"context_checked_on": a.ContextCheckedOn,
			"version":            a.Version + 1,
			"updated_by":         a.UpdatedBy,
			"updatetime":         a.Updatetime,
		})
	return res.RowsAffected > 0, res.Error
}

func (r *adjustmentRepo) Delete(ctx context.Context, id, version int64) (bool, error) {
	res := db.Ctx(ctx).Where("id=? AND version=?", id, version).
		Delete(&model_catalog_entity.Adjustment{})
	return res.RowsAffected > 0, res.Error
}

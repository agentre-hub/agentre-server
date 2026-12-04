// Package setting_repo 是 server_settings 的数据访问。
package setting_repo

import (
	"context"
	"encoding/json"
	"time"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm/clause"

	"github.com/agentre-hub/agentre-server/internal/model/entity/setting_entity"
)

//go:generate mockgen -source setting.go -destination mock_setting_repo/mock_setting.go

// SettingRepo 是 server_settings 的数据访问。一个分节一行，没有行 = 该分节取缺省值。
type SettingRepo interface {
	// ListAll 交回全部已保存的分节；一行都没有是首次部署的正常状态，不是错误。
	ListAll(ctx context.Context) ([]*setting_entity.Setting, error)
	// Upsert 按 section 唯一键写入一个分节的 JSON 与保存者。调用方负责事务：
	// db.Ctx(ctx) 认 db.WithContextDB 放进去的那条连接。
	Upsert(ctx context.Context, section string, value json.RawMessage, updatedBy int64) error
}

var defaultSetting SettingRepo

func Setting() SettingRepo          { return defaultSetting }
func RegisterSetting(i SettingRepo) { defaultSetting = i }
func NewSetting() SettingRepo       { return &settingRepo{} }

type settingRepo struct{}

func (r *settingRepo) ListAll(ctx context.Context) ([]*setting_entity.Setting, error) {
	var out []*setting_entity.Setting
	if err := db.Ctx(ctx).Order("id").Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// Upsert 用 ON DUPLICATE KEY UPDATE 而不是先查后写：section 上只有一个唯一键，
// 两个副本同时保存同一分节时由数据库裁决，而不是双双查空、竞败方撞唯一键。
func (r *settingRepo) Upsert(ctx context.Context, section string, value json.RawMessage, updatedBy int64) error {
	now := time.Now().UnixMilli()
	return db.Ctx(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "section"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "updated_by", "updatetime"}),
	}).Create(&setting_entity.Setting{
		Section:    section,
		Value:      string(value),
		UpdatedBy:  updatedBy,
		Updatetime: now,
	}).Error
}

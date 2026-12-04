// Package device_facts_repo 存每台设备最后一份情况上报（device_facts，一台设备一行）。
package device_facts_repo

import (
	"context"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm/clause"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_facts_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
)

//go:generate mockgen -source device_facts.go -destination mock_device_facts_repo/mock_device_facts.go

type DeviceFactsRepo interface {
	// Upsert 用这一份整体替换该设备的上一份：report、reported_at 与 updatetime 换新，
	// createtime 与 user_id 留着首次那一份（设备不会换账号）。
	Upsert(ctx context.Context, f *device_facts_entity.DeviceFacts) error
	// FindByDevice 取一台设备最后一份上报；还没上报过返回 (nil, nil)。
	FindByDevice(ctx context.Context, deviceID int64) (*device_facts_entity.DeviceFacts, error)
	// ListByUser 取账号下全部设备的最后一份上报。设备是否仍在用由调用方按 devices 判。
	ListByUser(ctx context.Context, userID int64) ([]*device_facts_entity.DeviceFacts, error)
	// DeleteByDevice 删掉一台设备的上报（撤销设备时）。device_id 是全局自增主键，
	// 天然只属于一个账号，不需要再传 user_id。
	DeleteByDevice(ctx context.Context, deviceID int64) error
}

var defaultRepo DeviceFactsRepo

func DeviceFacts() DeviceFactsRepo          { return defaultRepo }
func RegisterDeviceFacts(i DeviceFactsRepo) { defaultRepo = i }
func NewDeviceFacts() DeviceFactsRepo       { return &repo{} }

type repo struct{}

// Upsert 走 uk_device_facts_device 的 ON DUPLICATE KEY UPDATE，由数据库原子裁决：
// 同一台设备的两份上报并发到达时不会双双 INSERT 撞唯一键，后落库的那一份留下。
// device_facts 上只有这一个唯一键，所以这条语句命中的必然是它。
func (r *repo) Upsert(ctx context.Context, f *device_facts_entity.DeviceFacts) error {
	return db.Ctx(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "device_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"report", "reported_at", "updatetime"}),
	}).Create(f).Error
}

func (r *repo) FindByDevice(ctx context.Context, deviceID int64) (*device_facts_entity.DeviceFacts, error) {
	return dbutil.FindOne[device_facts_entity.DeviceFacts](db.Ctx(ctx).Where("device_id=?", deviceID))
}

func (r *repo) ListByUser(ctx context.Context, userID int64) ([]*device_facts_entity.DeviceFacts, error) {
	var out []*device_facts_entity.DeviceFacts
	if err := db.Ctx(ctx).Where("user_id=?", userID).Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *repo) DeleteByDevice(ctx context.Context, deviceID int64) error {
	return db.Ctx(ctx).Where("device_id=?", deviceID).Delete(&device_facts_entity.DeviceFacts{}).Error
}
